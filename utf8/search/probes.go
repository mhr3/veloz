//go:build (arm64 || amd64) && !noasm

package search

import (
	"encoding/binary"
	"math/bits"
	"sync"
	stdutf8 "unicode/utf8"
	"unsafe"
)

// The search with the probe kernel, which folds nothing.
//
// The cases of most characters differ in a bit or two of one byte: 'd' and
// 'D' in 0x20 of the one they have, 'д' and 'Д' in 0x20 of their second one,
// 'ą' and 'Ą' in 0x01 of it. A byte of the needle with those bits left out is
// the same in the haystack whatever the case is there. The kernel looks for
// three such bytes, each at its place and under its mask, and the needle is
// compared at the candidates in Go, one folded rune at a time. That is all of
// it: it has no fold of a script and no alarm, and it finds more candidates
// that are no match than a kernel that folds.
//
// What it needs of the needle is a run of stable runes for the bytes to be
// taken from. A folded rune of the needle is stable if a match has one
// character of the haystack for it, with as many bytes as it has:
//
//   - all the characters that fold to it have as many bytes as it has: not a
//     'k', which the Kelvin sign folds to, and not an 's', for the long s
//   - no character that folds to more runes than one can have it among them
//     where it is in the needle: not the 'i' of "fi", for the ligature, and
//     not an 'n' the needle starts with, for 'ŉ'
//
// In a match, the haystack has the runs of the needle byte for byte in the
// bits of the masks. So the candidates are all the places a match can have
// the run at.
//
// The kernel is the same for the two foldings, and what is stable is not:
// under the simple one no character folds to more runes than one, so the
// second of the two is no limit there, and the 'i' of "fi" is as good as any.
// The characters that fold to a rune are not the same either: 'ẞ' folds to
// 'ß' under the simple folding alone.

// maskedProbes is what the probe kernel looks for: three bytes at their
// places from where the run starts, each in the bits of its mask. The kernels
// read it, as index_fold_masked_probes_t.
type maskedProbes struct {
	offsets [3]uint8
	bytes   [3]uint8
	masks   [3]uint8
	// The last of the places
	reach uint8
}

// The kernels have the same 10 bytes.
var (
	_ [10 - unsafe.Sizeof(maskedProbes{})]byte
	_ [unsafe.Sizeof(maskedProbes{}) - 10]byte
)

// The folded runes of a needle that are looked at for a run, and the bytes of
// a run the probes are taken from.
const (
	probeRunes = 64
	probeBytes = 64
)

// expansion is a fold to more runes than one, and the place of a rune in it.
type expansion struct {
	runes [3]uint32
	count uint8
	place uint8
}

// stability is what the choice of a run knows of a folding, made when the
// first needle is compiled under it.
type stability struct {
	once sync.Once
	// For a rune other runes fold to: the bits that its bytes have in common
	// with the bytes of all of them, the first byte in the low bits, or zero
	// if one of them has another number of bytes
	masks map[uint32]uint32
	// For a rune in a fold to more runes than one: those folds. The simple
	// folding has none.
	expansions map[uint32][]expansion
}

var fullStability, simpleStability stability

// folds takes a character that folds to one rune into the masks.
func (s *stability) folds(source rune, target uint32) {
	mask, seen := s.masks[target]
	if !seen {
		mask = ^uint32(0)
	}
	var from, to [4]byte
	if stdutf8.EncodeRune(from[:], source) != stdutf8.EncodeRune(to[:], rune(target)) {
		mask = 0
	}
	mask &^= binary.LittleEndian.Uint32(from[:]) ^ binary.LittleEndian.Uint32(to[:])
	s.masks[target] = mask
}

// stabilityOf returns the stability of the full folding, or of the simple
// one.
func stabilityOf(simple bool) *stability {
	if simple {
		simpleStability.once.Do(func() {
			simpleStability.masks = make(map[uint32]uint32)
			for _, mapping := range unicodeSimpleFold {
				simpleStability.folds(rune(mapping.source), mapping.target)
			}
		})
		return &simpleStability
	}

	fullStability.once.Do(func() {
		fullStability.masks = make(map[uint32]uint32)
		fullStability.expansions = make(map[uint32][]expansion)

		for source, mapping := range unicodeFullFold {
			if mapping.count == 1 {
				fullStability.folds(source, mapping.runes[0])
				continue
			}

		places:
			for place := range mapping.count {
				r := mapping.runes[place]
				added := expansion{runes: mapping.runes, count: mapping.count, place: place}
				for _, known := range fullStability.expansions[r] {
					if known == added {
						continue places
					}
				}
				fullStability.expansions[r] = append(fullStability.expansions[r], added)
			}
		}
	})
	return &fullStability
}

// pickStableProbes picks what the probe kernel looks for under a folding:
// the run of stable runes of the needle that has the most bytes, the first
// of them if there are more, and three bytes of it, from its start to its
// end. A text has parts of a needle more often than all of it, and the
// further apart the three are, the more of the needle a place has that has
// them. anchor is where the run starts in the needle. There is none for a
// needle that is not valid UTF-8, and for one without a run that is worth a
// search.
func pickStableProbes(needle string, simple bool) (probes maskedProbes, anchor int, ok bool) {
	stable := stabilityOf(simple)
	masks, expansions := stable.masks, stable.expansions
	fold := fullFold()
	if simple {
		fold = simpleFold()
	}

	// What the needle folds to, with where the character of each rune starts
	// in it
	var (
		runes   [probeRunes]uint32
		offsets [probeRunes]uint16
		count   int
	)
	for offset := 0; offset < len(needle) && count < probeRunes; {
		r, size := stdutf8.DecodeRuneInString(needle[offset:])
		if r == stdutf8.RuneError && size == 1 {
			return maskedProbes{}, 0, false
		}
		for rest := fold.rune(r); rest != 0 && count < probeRunes; rest >>= runeBits {
			runes[count] = uint32(rest.first() - 1)
			offsets[count] = uint16(offset)
			count++
		}
		offset += size
	}
	// The rune the needle goes on with, if it has more of them, is not known:
	// it counts as any rune, as the end of the needle does

	longest := 0
	for i := 0; i < count; {
		// The bytes of the run that starts here, and their masks
		var text, mask [probeBytes + stdutf8.UTFMax]byte
		length := 0
		start := i
		for ; i < count && length < probeBytes; i++ {
			r := runes[i]
			bitsOf, cased := masks[r]
			if !cased {
				bitsOf = ^uint32(0)
			}
			// A rune of a character of the needle that folds to more of them
			// is one a character of the haystack can have among its own
			if bitsOf == 0 || coverable(runes[:count], i, expansions[r]) {
				break
			}
			size := stdutf8.EncodeRune(text[length:], rune(r))
			binary.LittleEndian.PutUint32(mask[length:], bitsOf)
			length += size
		}
		if i == start {
			i++
			continue
		}
		length = min(length, probeBytes)

		// The three bytes of a longer run are further apart, and a place that
		// has them has more of the needle around it
		if length > longest {
			if picked, worth := pickMasked(text[:length], mask[:length]); worth >= minProbeWorth {
				probes, anchor, longest = picked, int(offsets[start]), length
			}
		}
	}
	return probes, anchor, longest != 0
}

// coverable reports whether a character that folds to more runes than one
// can have the rune at a place of the folded needle among them. The runes it
// would have in front of the needle and behind it can be any.
func coverable(runes []uint32, at int, expansions []expansion) bool {
next:
	for _, e := range expansions {
		first := at - int(e.place)
		for i := range int(e.count) {
			if place := first + i; place >= 0 && place < len(runes) && runes[place] != e.runes[i] {
				continue next
			}
		}
		return true
	}
	return false
}

// What three probes have to be worth for a search with them: two bytes that
// tell a character from the others of its script, at the least. And what
// they are worth at the most.
const (
	minProbeWorth = 6
	maxProbeWorth = 12
)

// pickMasked picks three bytes of a run with the masks of its bytes, and
// returns what they are worth together: more for the ones that tell more of
// where the run is in a text (maskedWorth). They are apart from each other,
// and no two of them the same where the run has that many: one from the end
// of the run back, one from its start and one from its middle on.
func pickMasked(text, mask []byte) (probes maskedProbes, worth int) {
	var places [3]int
	var picked [3]int
	for i, from := range [3]int{len(text) - 1, 0, len(text) / 2} {
		step := 1
		if i == 0 {
			step = len(text) - 1
		}
		best, bestWorth := from, -1
		for at, left := from, len(text); left > 0 && bestWorth < maxProbeWorth/3; left-- {
			value := maskedWorth(text, mask, at)
			for _, other := range picked[:i] {
				if other == int(text[at]&mask[at]) {
					value = -1
				}
			}
			if value > bestWorth {
				best, bestWorth = at, value
			}
			if at += step; at >= len(text) {
				at -= len(text)
			}
		}
		places[i], picked[i] = best, int(text[best]&mask[best])
		worth += max(bestWorth, 0)
	}

	for i, place := range places {
		probes.offsets[i] = uint8(place)
		probes.bytes[i] = text[place] & mask[place]
		probes.masks[i] = mask[place]
	}
	probes.reach = uint8(max(places[0], places[1], places[2]))
	return probes, worth
}

// maskedWorth is how much a byte of a run tells of where the run is in a
// text, under its mask. The last byte of a character tells it from the others
// of its script, and an ASCII character is rare in the text of another
// script: 4, or 3 with two bits or more left out of it. A space is all over
// any text: 2. The bytes a character starts with are the same for most of a
// script: 1 for the ones inside it and 0 for the first.
func maskedWorth(text, mask []byte, i int) int {
	switch b := text[i]; {
	case b >= 0xC0:
		return 0
	case b >= stdutf8.RuneSelf && i+1 < len(text) && text[i+1]&0xC0 == 0x80:
		return 1
	case b == ' ':
		return 2
	case bits.OnesCount8(mask[i]) < 7:
		return 3
	}
	return 4
}
