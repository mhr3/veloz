//go:build (arm64 || amd64) && !noasm

package search

import (
	"encoding/binary"
	"strings"
	stdutf8 "unicode/utf8"
	"unsafe"

	"github.com/mhr3/veloz/ascii"
)

// The search for a needle under Unicode case folding, with its control flow
// here and the SIMD in small kernels.
//
// A kernel knows the fold of one script, for the characters that fold to as
// many bytes as they have. analyzeNeedle picks the kernel and a
// window of the needle for it: up to 16 bytes of the folded needle that are
// made of such characters alone. The kernel finds the places where the folded
// haystack has the bytes of the window, which are the candidates. What the
// needle has in front of its window and behind it is compared here, one
// folded rune at a time.
//
// The haystack can have characters the fold of the kernel does not do: the
// ones that fold to another number of bytes. A kernel has an alarm for them
// and stops at a chunk that has one. Such a chunk is searched here, one
// character at a time.
//
// A kernel is not believed about a match: all of the needle is compared here
// before a candidate is one. What a kernel has to be right about is where
// there is no match.
//
// The kernels and the choice of the window are for the full folding, in which
// a character can fold to more runes than one. The simple folding, in which
// it folds to one, is searched with them as well: two characters that are
// equal under the simple folding are equal under the full one, so a match
// under the simple folding is at a candidate or in a chunk with an alarm. It
// is the comparison here that is done under the simple folding then.
//
// A needle without a character that has another case is in the haystack byte
// for byte under both foldings. It has a kernel of its own, which folds
// nothing and has no window: it looks for three bytes of the needle
// (pickProbes), and the needle is compared here where it finds them.

// What a scan kernel returns in the two low bits of its result. The rest of
// the result is a position in the haystack it was given.
const (
	// No whole chunk is left at the position, and nothing was found before it
	resultEnd = 0
	// The folded haystack has the window at the position
	resultCandidate = 1
	// The chunk at the position has a character the fold does not do
	resultDanger = 2
)

// The bytes a kernel folds at a time
const scanChunk = 32

// needleWindow is the window of a needle: the part of the needle a kernel
// looks for. The kernels read it, as index_fold_window_t.
type needleWindow struct {
	// The part of the needle the window is made of
	start, length uint64
	// What the part folds to, in the first foldedLength bytes
	folded       [16]byte
	foldedLength uint8
	// The places of two bytes of it that a kernel looks at first, with the
	// first byte and the last one
	probeSecond, probeThird uint8
	// The kernel, one of scriptASCII and the ones behind it, or
	// scriptSerial if there is no kernel for the needle
	script scriptID
	// What the alarm of the kernel goes off for. The kernel of a script has
	// characters that need it under the full folding alone: all ones is with
	// them, zero is without. For the ASCII kernel with an alarm it is the
	// characters that fold to one of the window (asciiAlarms).
	alarms uint32
}

// The kernels have the same 40 bytes.
var (
	_ [40 - unsafe.Sizeof(needleWindow{})]byte
	_ [unsafe.Sizeof(needleWindow{}) - 40]byte
)

// needleProbes is what the kernel for a needle without a case looks for:
// three bytes of the needle, each with its place in it. The kernels read it,
// as index_fold_probes_t.
type needleProbes struct {
	offsets [3]uint8
	bytes   [3]uint8
	// The last of the places
	reach uint8
}

// searchKind is how a needle is searched for.
type searchKind uint8

const (
	// By its bytes, without regard to the case of the ASCII letters
	kindBytes searchKind = iota + 1
	// By its bytes as they are, with the kernel for a needle without a case
	kindCaseless
	// In Go alone
	kindSerial
	// With the kernel of a script
	kindKernel
)

// compiled is what a search has to know of its needle.
type compiled struct {
	kind searchKind
	// The kernel has an alarm, and the haystack can have a match that is not
	// a candidate
	alarm bool
	// The folding the runes are compared under
	fold *foldPages
	// The needle in front of its window, from the start of its window on, and
	// behind the part of it the window was made of
	head, fromWindow, tail string

	window       needleWindow
	windowLength int
	// The first rune the needle folds to from its window on
	pivot foldedRunes
	// The bytes the kernel for a needle without a case looks for
	probes needleProbes

	// The search starts with the probe kernel, which looks for masked. The
	// needle in front of the run the probes are of, and from the run on.
	probed           bool
	masked           maskedProbes
	runHead, fromRun string
	// The candidates that can be no match, as a shift of the bytes gone
	// through (probeFailureShift)
	failureShift uint8
}

// probeKernel is whether a needle with a run for the probe kernel is
// searched for with it. The tests and the benchmarks turn it off for the
// search without it.
var probeKernel = true

// indexOnce is the search for a needle that is not compiled, and not empty.
func indexOnce(haystack, needle string, simple bool) (start, end int) {
	if simple && isBytewise(needle) {
		return foundAt(ascii.IndexFoldString(haystack, needle), len(needle))
	}
	// The choice of a window costs more than a kernel saves on it
	if len(haystack) < minHaystack {
		return indexSerial(haystack, needle, simple)
	}

	// A pattern for this haystack alone, which does not leave the stack. It
	// has its window picked if the search needs it.
	p := Pattern{needle: needle, ignoreCase: true, simple: simple}
	p.compileProbes()
	return p.index(haystack)
}

// compile picks how the needle is searched for, which is not empty.
func (p *Pattern) compile() {
	if p.compileProbes(); p.kind == 0 {
		p.compileWindow()
	}
}

// compileProbes picks the search for a needle that has one without a
// window: by its bytes, or with the probe kernel. The kind of another one is
// left zero.
func (p *Pattern) compileProbes() {
	needle := p.needle
	// Under the simple folding the Kelvin sign and the long s are all that
	// folds to an ASCII character, so an ASCII needle without a k and an s
	// is found by its bytes
	if p.simple && isBytewise(needle) {
		p.kind = kindBytes
		return
	}
	// A needle that is valid UTF-8 without a character that has another
	// case is found as it is. Without the kernel for it, it goes to the ASCII
	// search without regard to case: it has no ASCII letter, so that is a
	// search for its bytes, and a faster one than strings.Index on text of a
	// script with a lead byte in every character.
	if isFoldInvariant(needle) {
		p.kind = kindBytes
		if hasCaselessKernel() {
			p.kind = kindCaseless
			p.probes = pickProbes(needle)
		}
		return
	}

	p.fold = fullFold()
	if p.simple {
		p.fold = simpleFold()
	}
	if probeKernel && hasProbeKernel() {
		var anchor int
		if p.masked, anchor, p.probed = pickStableProbes(needle, p.simple); p.probed {
			p.runHead, p.fromRun = needle[:anchor], needle[anchor:]
			p.failureShift = probeFailureShift
			if p.masked.bytes[0]|p.masked.bytes[1]|p.masked.bytes[2] < stdutf8.RuneSelf {
				p.failureShift = probeFailureShiftASCII
			}
		}
	}
}

// compileWindow picks the kernel of a script and the window for it, or the
// search in Go alone.
func (p *Pattern) compileWindow() {
	needle := p.needle
	p.kind = kindSerial
	analyzeNeedle(needle, &p.window)
	if !hasScanKernel(p.window.script) {
		return
	}
	p.kind = kindKernel

	offset := int(p.window.start)
	p.head = needle[:offset]
	p.fromWindow = needle[offset:]
	p.tail = needle[offset+int(p.window.length):]
	p.windowLength = int(p.window.foldedLength)
	p.alarm = p.window.script != scriptASCII

	p.window.alarms = ^uint32(0)
	if p.simple {
		p.window.alarms = 0
	}
	if p.window.script == scriptASCIIAlarm {
		p.window.alarms = asciiAlarms(p.window.folded[:p.windowLength], p.simple)
	}
	first, _ := p.fold.first(p.fromWindow)
	p.pivot = first.first()
}

// index is the search for the needle under its folding. The kernel has the
// window picked for it, so it is worth it on a short haystack too.
func (p *Pattern) index(haystack string) (start, end int) {
	switch p.kind {
	case kindBytes:
		return foundAt(ascii.IndexFoldString(haystack, p.needle), len(p.needle))
	case kindCaseless:
		return p.indexCaseless(haystack)
	}
	if p.probed {
		return p.indexProbes(haystack)
	}
	return p.indexFolded(haystack, 0)
}

// indexFolded is the search with the kernel of a script, or in Go alone
// without one, for the matches that have their window from a position on.
func (p *Pattern) indexFolded(haystack string, position int) (start, end int) {
	// The pattern of indexOnce, which is of one search
	if p.kind == 0 {
		p.compileWindow()
	}
	if p.kind == kindSerial {
		return indexSerial(haystack, p.needle, p.simple)
	}
	spent := spending{at: position}
	start, end, _ = p.scan(haystack, position, len(haystack), &spent)
	return start, end
}

// The bytes a step of the probe kernel looks at
const probeStep = 64

// How many candidates of the probe kernel can be no match for the search to
// stay with it: these, and one more for every 1<<probeFailureShift bytes it
// has gone through. A candidate that is no match costs as much as the kernel
// of a script takes for a hundred bytes or two, where the haystack has the
// needle up to a rune or two behind its run. With more of them the kernel of
// the script has the next probeStretch bytes. A text is searched as fast
// with twice and with half as many: it has few such places, or is full of
// them.
//
// A run of ASCII characters is one the ASCII kernels have a window in, and
// they take a quarter of the time the kernel of a script does: a candidate
// that is no match costs four times the bytes.
const (
	probeFailures          = 2
	probeFailureShift      = 8
	probeFailureShiftASCII = 10
	probeStretch           = 4096
)

// indexHashed is the search by the hash of the needle, for the matches that
// start at a place of the haystack or behind it: from the character the
// place is in.
func (p *Pattern) indexHashed(haystack string, from int) (start, end int) {
	return indexRabinKarp(p.fold, haystack, p.needle, charStart(haystack, from))
}

// charStart returns where the character starts that a byte of a text is in:
// the byte itself, if it starts one or is in none.
func charStart(text string, at int) int {
	if at == len(text) || stdutf8.RuneStart(text[at]) {
		return at
	}
	// A character has three bytes behind its first one at most
	for start := at - 1; start >= 0 && start >= at-3; start-- {
		if stdutf8.RuneStart(text[start]) {
			if _, size := stdutf8.DecodeRuneInString(text[start:]); start+size > at {
				return start
			}
			break
		}
	}
	return at
}

// indexProbes is the search with the probe kernel. The kernel finds the
// places where the haystack has three bytes of a run of the needle, in the
// bits no fold changes, and the needle is compared at them here. A stretch
// of the haystack that has those all over it without the needle is left to
// the search that folds, and one that has most of the needle all over it to
// the search by its hash.
func (p *Pattern) indexProbes(haystack string) (start, end int) {
	// Where the kernel goes on, and the candidates that were no match since
	// it came back
	position, since, failures := 0, 0, 0
	var spent spending
	for {
		result := scanProbes(haystack[position:], &p.masked)
		at := position + result>>2
		if result&3 == resultEnd {
			return p.probesEnd(haystack, at)
		}

		start, end, compared, ok := p.verifyRun(haystack, at)
		if ok {
			return start, end
		}
		position = at + 1
		behind := spent.add(at, compared, p.needle)
		if failures++; !behind && failures <= probeFailures+(at-since)>>p.failureShift {
			continue
		}

		// The start of a match, and its window, are no more bytes from its
		// run than twelve for each byte the needle has between them: a
		// character has four bytes at most, and folds to three runes. So the
		// matches with their run from here on start and have their window
		// from there on, and the ones with their window behind the stretch
		// have their run from there on.
		from := max(0, position-12*len(p.runHead))
		if behind {
			return p.indexHashed(haystack, from)
		}
		// The pattern of indexOnce has no window yet
		if p.kind == 0 {
			p.compileWindow()
		}
		if p.kind != kindKernel {
			return indexSerial(haystack, p.needle, p.simple)
		}
		// The probe kernel comes back as far in front of the end of the
		// stretch as the window can be from the run, so the stretch is twice
		// that at the least: the search gets further by half of it
		stretch := max(probeStretch, 24*int(p.window.start))
		start, end, next := p.scan(haystack, from, position+stretch, &spent)
		if start >= 0 || next == len(haystack) {
			return start, end
		}
		position = max(position, next-12*int(p.window.start))
		since, failures = position, 0
	}
}

// probesEnd looks at the places the kernel left, which are less than a step
// of it: the kernel takes them in a buffer that has zeros behind the text.
func (p *Pattern) probesEnd(haystack string, at int) (start, end int) {
	rest := haystack[at:]
	reach := int(p.masked.reach)
	// The last place the text has the three bytes from
	last := len(rest) - reach - 1
	if last < 0 {
		return -1, -1
	}

	var buffer [2*probeStep + probeBytes]byte
	copy(buffer[:], rest)
	for position := 0; position <= last; {
		result := scanProbes(asString(buffer[position:last+1+reach+probeStep]), &p.masked)
		found := position + result>>2
		// Past the last place there are the zeros
		if result&3 == resultEnd || found > last {
			break
		}
		if start, end, _, ok := p.verifyRun(haystack, at+found); ok {
			return start, end
		}
		position = found + 1
	}
	return -1, -1
}

// verifyRun checks a candidate of the probe kernel: a place where a match
// would have the run the probes are of. It returns where the match starts
// and where it ends, or how many bytes it compared to find that there is
// none.
func (p *Pattern) verifyRun(haystack string, at int) (start, end, compared int, ok bool) {
	if start = at - len(p.runHead); sameBytes(haystack, p.needle, start) {
		return start, start + len(p.needle), 0, true
	}
	length, ok := matchForward(p.fold, p.fromRun, haystack[at:], 0)
	if !ok {
		return 0, 0, length, false
	}
	before, ok := matchBackward(p.fold, p.runHead, haystack[:at], 0)
	return at - before, at + length, length + before, ok
}

// sameBytes reports whether a haystack has a needle at a place byte for
// byte, but for the case of its ASCII letters. That is a match under both
// foldings, and most matches are that: it takes one comparison of the bytes
// to find, where the folds take one of each rune. The needle is valid UTF-8,
// so a character of the haystack starts at the place and one ends where the
// match does.
//
// Most candidates are no match, and the comparison is not called for them:
// eight bytes of the two are looked at here first, which can differ in the
// bit of the case, in an ASCII character. A needle has to have four.
func sameBytes(haystack, needle string, start int) bool {
	const caseBits, high = 0x2020202020202020, 0x8080808080808080
	end := start + len(needle)
	if len(needle) < 4 || start < 0 || end > len(haystack) {
		return false
	}
	have := eightBytes(haystack[start:end])
	differ := have ^ eightBytes(needle)
	return differ&^caseBits == 0 && differ<<2&have&high == 0 &&
		ascii.EqualFoldString(haystack[start:end], needle)
}

// eightBytes returns eight bytes of a text that has four or more: the first
// eight, or the first four and the last four of a shorter one.
func eightBytes(text string) uint64 {
	bytes := unsafe.Slice(unsafe.StringData(text), len(text))
	if len(bytes) >= 8 {
		return binary.LittleEndian.Uint64(bytes)
	}
	return uint64(binary.LittleEndian.Uint32(bytes)) | uint64(binary.LittleEndian.Uint32(bytes[len(bytes)-4:]))<<32
}

// indexCaseless is the search for a needle without a case, which is in the
// haystack byte for byte. The kernel finds the places with three bytes of the
// needle, and the needle is compared at them here.
func (p *Pattern) indexCaseless(haystack string) (start, end int) {
	needle := p.needle
	if len(needle) == 1 {
		return foundAt(strings.IndexByte(haystack, needle[0]), 1)
	}

	position, failures := 0, 0
	for {
		result := scanCaseless(haystack[position:], &p.probes)
		at := position + result>>2
		// The kernel stops where the needle does not fit any more, or at the
		// start of a haystack too short for it. And one that has the three
		// bytes all over it without the needle is not for the kernel. The
		// ASCII search without regard to case is a search for the bytes of
		// such a needle, which that does not slow down.
		if result&3 == resultEnd || failures > 4+at>>4 {
			found := ascii.IndexFoldString(haystack[at:], needle)
			if found < 0 {
				return -1, -1
			}
			return at + found, at + found + len(needle)
		}

		if end := at + len(needle); end <= len(haystack) && haystack[at:end] == needle {
			return at, end
		}
		failures++
		position = at + 1
	}
}

// isBytewise reports whether a needle is made of ASCII characters
// that no other character folds to under the simple folding.
func isBytewise(needle string) bool {
	for i := 0; i < len(needle); i++ {
		if b := needle[i] | 0x20; b >= stdutf8.RuneSelf || b == 'k' || b == 's' {
			return false
		}
	}
	return true
}

// asciiAlarms is what the alarm of the ASCII kernel that has one
// goes off for, with a window: the characters that fold to a letter of the
// window, or to more runes with one among them. Such a character can have a
// part in a match that the kernel does not see. The bits are the ones of
// csrc/scan_neon.c.
func asciiAlarms(window []byte, simple bool) uint32 {
	const (
		sharpS    = 0x01 // 'ß' → "ss"
		dotted    = 0x02 // 'İ' → 'i' and a dot above, 'ǰ' → 'j' and a caron
		nApos     = 0x04 // 'ŉ' → an apostrophe and 'n'
		additions = 0x08 // 'ẖ' 'ẗ' 'ẘ' 'ẙ' 'ẚ' → the letter and a mark, 'ẞ' → "ss"
		kelvin    = 0x10 // the Kelvin sign → 'k'
		ligatures = 0x20 // 'ﬀ' 'ﬁ' 'ﬂ' 'ﬃ' 'ﬄ' 'ﬅ' 'ﬆ'
		longS     = 0x40 // 'ſ' → 's'
	)

	var alarms uint32
	for _, b := range window {
		switch b {
		case 'a', 'h', 'w', 'y':
			alarms |= additions
		case 'f', 'l':
			alarms |= ligatures
		case 'i':
			alarms |= dotted | ligatures
		case 'j':
			alarms |= dotted
		case 'k':
			alarms |= kelvin
		case 'n':
			alarms |= nApos
		case 's':
			alarms |= sharpS | additions | ligatures | longS
		case 't':
			alarms |= additions | ligatures
		}
	}
	// Under the simple folding the Kelvin sign and the long s alone fold to
	// an ASCII character
	if simple {
		alarms &= kelvin | longS
	}
	return alarms
}

// scan goes through the haystack with the kernel, and deals with what the
// kernel stops at: for the matches that have their window from a position on
// and in front of another. next is how far it got without a match, which is
// the end of the haystack if that is where it was to stop, and can be short
// of where it was to stop if it is not. A haystack that has most of the
// needle all over it is left to the search by its hash, to its end: spent is
// what the search has compared so far, here and in front of here.
func (p *Pattern) scan(haystack string, position, to int, spent *spending) (start, end, next int) {
	// The kernel has the chunks that the last of the places is in
	bound := min(len(haystack), to+3*scanChunk)
	for position < to {
		result := scanKernel(p.window.script, haystack[position:bound], &p.window)
		at := position + result>>2

		var compared int
		var ok bool
		switch {
		case result&3 == resultEnd:
			if bound < len(haystack) {
				return -1, -1, at
			}
			start, end = p.scanEnd(haystack, at)
			return start, end, len(haystack)

		case at >= to:
			return -1, -1, to

		case result&3 == resultCandidate:
			start, end, compared, ok = p.verifyWindow(haystack, at)
			position = at + 1

		default:
			// The kernel looked at none of the places in the chunk
			position = at + scanChunk
			start, end, compared, ok = p.searchZone(haystack, at, position)
		}
		if ok {
			return start, end, at
		}
		if spent.add(at, compared, p.needle) {
			// A match starts no more bytes from its window than twelve for
			// each byte the needle has in front of it
			start, end = p.indexHashed(haystack, max(0, position-12*len(p.head)))
			return start, end, len(haystack)
		}
	}
	return -1, -1, to
}

// scanEnd searches what the haystack has from at on, which is less than a
// chunk.
func (c *compiled) scanEnd(haystack string, at int) (start, end int) {
	rest := haystack[at:]
	// The places in front of it are done
	done := at

	// The places where the window fits: the kernel takes them in a buffer
	// that has zeros behind the text
	if last := len(rest) - c.windowLength; last >= 0 {
		var buffer [2 * scanChunk]byte
		copy(buffer[:], rest)

		for position := 0; position <= last; {
			result := scanKernel(c.window.script, asString(buffer[position:]), &c.window)
			found := position + result>>2
			// Past the last place there are the zeros
			if result&3 == resultEnd || found > last {
				break
			}

			if result&3 == resultCandidate {
				if start, end, _, ok := c.verifyWindow(haystack, at+found); ok {
					return start, end
				}
				position = found + 1
				continue
			}

			zoneEnd := min(found+scanChunk, len(rest))
			if start, end, _, ok := c.searchZone(haystack, at+found, at+zoneEnd); ok {
				return start, end
			}
			position = zoneEnd
			done = at + zoneEnd
		}
		done = max(done, at+last+1)
	}

	// The places the window does not fit at. A match can start there where
	// the haystack has a character that folds to more bytes than it has.
	if c.alarm {
		if start, end, _, ok := c.searchZone(haystack, done, len(haystack)); ok {
			return start, end
		}
	}
	return -1, -1
}

// verifyWindow checks a candidate: a place where the haystack has the window
// of the needle, as the kernel folds it. It returns where the match starts
// and where it ends, or how many bytes it compared to find that there is
// none.
func (c *compiled) verifyWindow(haystack string, at int) (start, end, compared int, ok bool) {
	// A match has the window in as many bytes as the window has, so what is
	// behind the window is known without the window: most candidates that
	// are no match are found out here
	behind, ok := matchForward(c.fold, c.tail, haystack[at+c.windowLength:], 0)
	if !ok {
		return 0, 0, behind, false
	}
	before, ok := matchBackward(c.fold, c.head, haystack[:at], 0)
	if !ok {
		return 0, 0, behind + before, false
	}
	length, ok := matchForward(c.fold, c.fromWindow, haystack[at:], 0)
	return at - before, at + length, behind + before + length, ok
}

// searchZone looks for a match that has the start of the window in a
// character that starts in haystack[from:to], one character at a time. It
// finds what the kernel cannot: a match in which a character folds to more
// runes than one, or to another number of bytes. Without a match it returns
// how many bytes it compared at the places one could start at.
func (c *compiled) searchZone(haystack string, from, to int) (start, end, compared int, ok bool) {
	for at := from; ; {
		// The ASCII characters the window does not start with, in a loop of
		// their own: it is most of the zone, and has nothing to keep count of
		for at < to && haystack[at] < stdutf8.RuneSelf && foldByte(haystack[at]) != c.pivot {
			at++
		}
		if at >= to {
			return 0, 0, compared, false
		}

		folded, size := c.fold.first(haystack[at:])
		// The runes of the character in front of the one looked at, the last
		// one first
		var before foldedRunes
		for rest := folded; rest != 0; rest >>= runeBits {
			if rest.first() == c.pivot {
				// The window starts with this rune of the character. The
				// runes in front of it belong to the head of the needle.
				consumed, ok := matchBackward(c.fold, c.head, haystack[:at], before)
				compared += consumed
				if ok {
					length, ok := matchForward(c.fold, c.fromWindow, haystack[at+size:], rest)
					if ok {
						return at - consumed, at + size + length, 0, true
					}
					compared += length
				}
			}
			before = before<<runeBits | rest.first()
		}
		at += size
	}
}

// equalSuffix is equalPrefix for what two texts end with.
func (pages *foldPages) equalSuffix(a, b string) (int, bool) {
	n := 0
	for n < len(a) && n < len(b) {
		x, y := a[len(a)-1-n], b[len(b)-1-n]
		if x|y < stdutf8.RuneSelf {
			if foldByte(x) != foldByte(y) {
				return n + 1, false
			}
			n++
			continue
		}
		if n+1 >= len(a) || n+1 >= len(b) {
			break
		}
		r, one := twoBytes(a[len(a)-2-n], x)
		s, other := twoBytes(b[len(b)-2-n], y)
		if !one || !other {
			break
		}
		if r != s {
			switch folded, unlike := pages.rune(r), pages.rune(s); {
			case folded == unlike:
			case (folded|unlike)>>runeBits == 0:
				return n + 2, false
			default:
				return n, true
			}
		}
		n += 2
	}
	return n, true
}

// matchBackward reports whether the folded text ends with the
// folded needle, and how many bytes of the text the match takes: the whole of
// a character that it has runes of. before are folded runes the text has
// behind it, the last one first, of a character that was folded already.
// Without a match the bytes are the ones that were compared.
func matchBackward(fold *foldPages, needle, text string, before foldedRunes) (int, bool) {
	var want foldedRunes
	var size int
	end := len(text)

	for {
		// Whole characters are left on both sides, and the last two can be
		// of the ones equalSuffix compares: both are ASCII or neither is
		if want == 0 && before == 0 && len(needle) != 0 && end != 0 &&
			needle[len(needle)-1]^text[end-1] < stdutf8.RuneSelf {
			compared, equal := fold.equalSuffix(needle, text[:end])
			if !equal {
				return len(text) - end + compared, false
			}
			needle = needle[:len(needle)-compared]
			end -= compared
		}
		if want == 0 {
			if len(needle) == 0 {
				return len(text) - end, true
			}
			want, size = fold.last(needle)
			needle = needle[:len(needle)-size]
		}
		if before == 0 {
			if end == 0 {
				return len(text), false
			}
			before, size = fold.last(text[:end])
			end -= size
		}

		if want.first() != before.first() {
			return len(text) - end, false
		}
		want >>= runeBits
		before >>= runeBits
	}
}
