//go:build (arm64 || amd64) && !noasm

package search

import (
	"math/bits"
	stdutf8 "unicode/utf8"

	"github.com/mhr3/veloz/utf8"
)

// The choice of the kernel for a needle, and of the window of the needle the
// kernel looks for. The rules for the runes a script can have in its window
// are after the ones of StringZilla (include/stringzilla/utf8_uncased/serial.h,
// Apache-2.0), with some of them changed.
//
// Portions derived from StringZilla v5.0.5
// https://github.com/ashvardanian/StringZilla

// scriptID is a kernel, or what the analysis has for a rune that is of no
// script and for a needle without a window. There is a kernel for each
// script, and one more for ASCII characters, which has an alarm.
type scriptID uint8

const (
	scriptASCII scriptID = iota + 1
	scriptWesternEurope
	scriptCentralEurope
	scriptCyrillic
	scriptGreek
	scriptArmenian
	scriptVietnamese
	scriptGeorgian
	scriptASCIIAlarm
	scriptInvariant
	scriptSerial scriptID = 255
)

// runeSafetyProfile mirrors sz_utf8_uncased_rune_safety_profile_.
// Returns (primaryScript, safetyMask) for r given its UTF-8 byte length and neighbor context.
// 0 marks a boundary (start/end of needle); NUL is treated identically to a boundary.
func runeSafetyProfile(
	r uint32, runeBytes int,
	prevRune, nextRune, prevPrevRune, nextNextRune uint32,
) (scriptID, uint32) {
	var safety uint32

	const (
		westernGroup     uint32 = 1 << scriptWesternEurope
		centralVietGroup uint32 = (1 << scriptCentralEurope) | (1 << scriptVietnamese)
		strictASCIIGroup uint32 = (1 << scriptASCII) |
			(1 << scriptCyrillic) |
			(1 << scriptGreek) |
			(1 << scriptArmenian) |
			(1 << scriptGeorgian)
	)

	lower := r
	if r >= 'A' && r <= 'Z' {
		lower = r + 0x20
	}
	lowerPrev := prevRune
	if prevRune >= 'A' && prevRune <= 'Z' {
		lowerPrev = prevRune + 0x20
	}
	lowerNext := nextRune
	if nextRune >= 'A' && nextRune <= 'Z' {
		lowerNext = nextRune + 0x20
	}

	prevASCII := prevRune != 0 && prevRune < 0x80
	nextASCII := nextRune != 0 && nextRune < 0x80
	atStart := prevRune == 0
	atEnd := nextRune == 0

	// Position 1 and N-2 detection for the 's' rule (mid-ß-expansion avoidance in Western profile).
	atPos1 := prevRune != 0 && prevPrevRune == 0
	atPosNMinus2 := nextRune != 0 && nextNextRune == 0

	// ASCII character (1-byte UTF-8)
	if r < 0x80 {
		if lower >= 'a' && lower <= 'z' {
			switch lower {
			case 'b', 'c', 'd', 'e', 'g', 'm', 'o', 'p', 'q', 'r', 'u', 'v', 'x', 'z':
				// Unconditionally safe for all profiles.
				safety |= strictASCIIGroup | centralVietGroup | westernGroup

			case 'k':
				// Strict: unsafe ('K' U+212A → 'k'). Western/Central/Viet detect Kelvin sign.
				safety |= centralVietGroup | westernGroup

			case 'a':
				// Strict/Central/Viet: can't be last or precede non-ASCII ('ẚ' → "aʾ"). Western detects it.
				if !atEnd && nextASCII {
					safety |= strictASCIIGroup | centralVietGroup
				}
				safety |= westernGroup

			case 'h':
				// Strict/Central/Viet: can't be last or precede non-ASCII ('ẖ' → "ẖ"). Western detects it.
				if !atEnd && nextASCII {
					safety |= strictASCIIGroup | centralVietGroup
				}
				safety |= westernGroup

			case 'j':
				// All profiles: can't be last or precede non-ASCII ('ǰ' → "ǰ").
				if !atEnd && nextASCII {
					safety |= strictASCIIGroup | centralVietGroup | westernGroup
				}

			case 'w':
				// Strict/Central/Viet: can't be last or precede non-ASCII ('ẘ' → "ẘ"). Western detects it.
				if !atEnd && nextASCII {
					safety |= strictASCIIGroup | centralVietGroup
				}
				safety |= westernGroup

			case 'y':
				// Strict/Central/Viet: can't be last or precede non-ASCII ('ẙ' → "ẙ"). Western detects it.
				if !atEnd && nextASCII {
					safety |= strictASCIIGroup | centralVietGroup
				}
				safety |= westernGroup

			case 'n':
				// Can't be first or follow non-ASCII ('ŉ' → "ʼn"). Armenian excluded (and Georgian omitted in C).
				if !atStart && prevASCII {
					safety |= (1 << scriptASCII) |
						(1 << scriptCyrillic) |
						(1 << scriptGreek)
					safety |= centralVietGroup | westernGroup
				}

			case 'i':
				// All profiles: can't be first/last, follow 'f', or precede non-ASCII ('İ' → "i̇", 'ﬁ' → "fi").
				if !atStart && !atEnd && nextASCII && lowerPrev != 'f' {
					safety |= strictASCIIGroup | centralVietGroup | westernGroup
				}

			case 'l':
				// Strict/Central/Viet: can't be first or follow 'f' ('ﬂ' → "fl"). Western detects ligatures.
				if !atStart && lowerPrev != 'f' {
					safety |= strictASCIIGroup | centralVietGroup
				}
				safety |= westernGroup

			case 't':
				// Strict/Central/Viet: can't be first/last, follow 's', or precede non-ASCII ('ﬅ'/'ﬆ' → "st", 'ẗ' → "ẗ").
				if !atStart && !atEnd && nextASCII && lowerPrev != 's' {
					safety |= strictASCIIGroup | centralVietGroup
				}
				safety |= westernGroup

			case 'f':
				// Strict/Central/Viet: can't be first/last, follow 'f', or precede 'f'/'i'/'l' (ff/fi/fl/ffi/ffl ligatures).
				if !atStart && !atEnd && prevASCII && nextASCII &&
					lowerPrev != 'f' && lowerNext != 'f' && lowerNext != 'i' && lowerNext != 'l' {
					safety |= strictASCIIGroup | centralVietGroup
				}
				safety |= westernGroup

			case 's':
				// Strict: unsafe ('ſ' → 's').
				// Central/Viet: can't be first/last or adjacent to 's'/'t' ('ß'→"ss", 'ﬅ'/'ﬆ'→"st", 'ſ'→'s').
				if !atStart && !atEnd && prevASCII && nextASCII &&
					lowerPrev != 's' && lowerNext != 's' && lowerNext != 't' {
					safety |= centralVietGroup
				}
				// Western: ban pos 0, pos 1 if prev='s', pos N-1, pos N-2 if next='s' (mid-ß-expansion avoidance).
				if !atStart && !atEnd &&
					!(atPos1 && lowerPrev == 's') &&
					!(atPosNMinus2 && lowerNext == 's') {
					safety |= westernGroup
				}

			default:
				safety |= strictASCIIGroup | centralVietGroup | westernGroup
			}
		} else {
			// Non-letters (digits, punctuation, whitespace) - always safe for all profiles.
			safety |= strictASCIIGroup | centralVietGroup | westernGroup
		}

		return scriptASCII, safety
	}

	// 2-byte UTF-8 (U+0080 to U+07FF)
	if runeBytes == 2 {
		lead := byte((r >> 6) | 0xC0)
		second := byte((r & 0x3F) | 0x80)

		// Latin-1 Supplement (C2/C3): exclude 'å' (Angstrom), allow 'ß' only in Western, 'µ' only in Greek.
		if lead == 0xC2 || lead == 0xC3 {
			if r == 0x00E5 {
				// 'å' excluded from all Latin profiles due to Angstrom sign 'Å' (U+212B)
			} else if r == 0x00DF {
				safety |= westernGroup
			} else if r == 0x00B5 {
				// 'µ' (U+00B5) → 'μ' (U+03BC)
				safety |= 1 << scriptGreek
			} else {
				safety |= westernGroup | centralVietGroup
			}
		}

		// Latin Extended-A (C4/C5) for Central Europe; exclude İ, ŉ, ſ.
		//
		// Vietnamese has the letters of Vietnamese alone, of this block and of Latin Extended-B
		// (C6), as its fold knows no others in them: it takes Latin Extended-A for pairs of an
		// even capital and an odd small letter, which it is not all over, and of Latin
		// Extended-B it folds 'Ơ' and 'Ư' alone. With another letter of the blocks in its
		// window it would not find a haystack that is the needle.
		if lead == 0xC4 || lead == 0xC5 {
			if r != 0x0130 && r != 0x0149 && r != 0x017F {
				safety |= 1 << scriptCentralEurope
			}
		}
		switch r {
		case 0x0102, 0x0103, 0x0110, 0x0111, 0x0128, 0x0129, 0x0168, 0x0169, // ă đ ĩ ũ
			0x01A0, 0x01A1, 0x01AF, 0x01B0: // ơ ư
			safety |= 1 << scriptVietnamese
		}

		// Cyrillic: D0 80-BF (U+0400-U+043F) and D1 80-9F (U+0440-U+045F).
		if (lead == 0xD0 && second >= 0x80 && second <= 0xBF) ||
			(lead == 0xD1 && second >= 0x80 && second <= 0x9F) {
			safety |= 1 << scriptCyrillic
		}

		// Greek: CE 86-BF (minus gaps 87, 8B, 8D and expanding 90 'ΐ', B0 'ΰ'), CF 80-8E.
		if lead == 0xCE {
			if (second >= 0x86 && second <= 0x8F) && second != 0x87 && second != 0x8B && second != 0x8D && second != 0x90 {
				safety |= 1 << scriptGreek
			}
			// Not CE A2: no character is there, and the fold takes it for a capital
			if second >= 0x91 && second <= 0xA9 && second != 0xA2 {
				safety |= 1 << scriptGreek
			}
			if second >= 0xAA && second <= 0xAB {
				safety |= 1 << scriptGreek
			}
			if second >= 0xAC && second <= 0xAF {
				safety |= 1 << scriptGreek
			}
			if second >= 0xB1 && second <= 0xBF {
				safety |= 1 << scriptGreek
			}
		}
		if lead == 0xCF {
			if second >= 0x80 && second <= 0x89 {
				safety |= 1 << scriptGreek
			}
			if second >= 0x8A && second <= 0x8E {
				safety |= 1 << scriptGreek
			}
		}

		// Armenian: D4 B1-BF, D5 80-96, D5 A1-BF, D6 80-86 with ligature boundary constraints.
		{
			isArmenianRange := false
			armenianSafe := true

			if (lead == 0xD4 && second >= 0xB1 && second <= 0xBF) ||
				(lead == 0xD5 && second >= 0x80 && second <= 0x96) ||
				(lead == 0xD5 && second >= 0xA1 && second <= 0xBF) ||
				(lead == 0xD6 && second >= 0x80 && second <= 0x86) {
				isArmenianRange = true

				lowerPrevArm := prevRune
				lowerNextArm := nextRune
				if prevRune >= 0x0531 && prevRune <= 0x0556 {
					lowerPrevArm = prevRune + 0x30
				}
				if nextRune >= 0x0531 && nextRune <= 0x0556 {
					lowerNextArm = nextRune + 0x30
				}

				switch r {
				case 0x0565, 0x0535: // ech: can't be first, follow men, or precede yiwn
					if atStart || lowerPrevArm == 0x0574 || lowerNextArm == 0x0582 {
						armenianSafe = false
					}
				case 0x0582: // yiwn: can't be first/last or follow ech (ligature և U+0587 → ech+yiwn)
					if atStart || atEnd || lowerPrevArm == 0x0565 {
						armenianSafe = false
					}
				case 0x0574, 0x0544: // men: can't be last or precede now, ech, ini, xeh
					if atEnd || lowerNextArm == 0x0576 || lowerNextArm == 0x0565 ||
						lowerNextArm == 0x056B || lowerNextArm == 0x056D {
						armenianSafe = false
					}
				case 0x0576, 0x0546: // now: can't be first or follow men, vew
					if atStart || lowerPrevArm == 0x0574 || lowerPrevArm == 0x057E {
						armenianSafe = false
					}
				case 0x056B, 0x053B: // ini: can't be first or follow men
					if atStart || lowerPrevArm == 0x0574 {
						armenianSafe = false
					}
				case 0x057E, 0x054E: // vew: can't be last or precede now
					if atEnd || lowerNextArm == 0x0576 {
						armenianSafe = false
					}
				case 0x056D, 0x053D: // xeh: can't be first or follow men
					if atStart || lowerPrevArm == 0x0574 {
						armenianSafe = false
					}
				}
			}

			if isArmenianRange && armenianSafe {
				safety |= 1 << scriptArmenian
			}
		}

		// Case-invariant non-ASCII runes can use the ASCII kernel.
		if !isCasedRune(rune(r)) {
			safety |= 1 << scriptASCII
		}
		if r >= 0x0080 && r <= 0x00FF {
			return scriptWesternEurope, safety
		}
		if r >= 0x0100 && r <= 0x024F {
			return scriptCentralEurope, safety
		}
		if r >= 0x0370 && r <= 0x03FF {
			return scriptGreek, safety
		}
		if r >= 0x0400 && r <= 0x04FF {
			return scriptCyrillic, safety
		}
		if r >= 0x0530 && r <= 0x058F {
			return scriptArmenian, safety
		}
		return scriptInvariant, safety
	}

	// 3-byte UTF-8 (U+0800 to U+FFFF)
	if runeBytes == 3 {
		lead := byte((r >> 12) | 0xE0)
		second := byte(((r >> 6) & 0x3F) | 0x80)
		third := byte((r & 0x3F) | 0x80)

		// Vietnamese / Latin Extended Additional (E1 B8-BB), excluding U+1E96-U+1E9F (E1 BA 96-9F).
		if lead == 0xE1 && second >= 0xB8 && second <= 0xBB {
			if second == 0xBA && third >= 0x96 && third <= 0x9F {
				// Excluded: expansions or irregulars
			} else {
				safety |= 1 << scriptVietnamese
			}
		}

		// Georgian Mkhedruli (E1 83 90-BF, U+10D0-U+10FF).
		if lead == 0xE1 && second == 0x83 && third >= 0x90 {
			safety |= 1 << scriptGeorgian
		}

		if !isCasedRune(rune(r)) {
			safety |= 1 << scriptASCII
		}
		if r >= 0x10D0 && r <= 0x10FF {
			return scriptGeorgian, safety
		}
		if r >= 0x1E00 && r <= 0x1EFF {
			return scriptVietnamese, safety
		}
		return scriptInvariant, safety
	}

	// 4-byte UTF-8: no script fast paths, but case-invariant runes can use the ASCII kernel.
	if !isCasedRune(rune(r)) {
		safety |= 1 << scriptASCII
	}
	return scriptInvariant, safety
}

// needleRune is what the analysis keeps of a rune of the needle.
type needleRune struct {
	// The bytes it has in the needle, and the ones it folds to
	size         uint8
	foldedLength uint8
	folded       [12]byte
	// The scripts it is safe for and the one it is of. Both depend on the
	// runes in front of it that are in the window too: none, one, or more.
	safe   [3]uint32
	script [3]scriptID
}

// needlePart is a part of the needle a kernel could look for.
type needlePart struct {
	start, length int
	// The bytes the part folds to, and how many of them differ
	foldedLength, distinct int
}

// analyzeNeedle picks the kernel for a needle and the window of the
// needle the kernel looks for. Among the kernels of the scripts the choice is
// the one StringZilla makes (sz_utf8_uncased_needle_metadata_).
//
// A window starts at a rune of the needle and takes the runes behind it
// while they are safe for the script and fold to 16 bytes at most. A script
// can have a window that has a rune of the script. The best window of a
// script is the one with the most distinct bytes, then the longest, then the
// first. The kernel is the ASCII one if its window has four distinct bytes,
// and the one of the script with the most distinct bytes if not.
//
// The rules leave many a short needle with a window of one byte, or with
// none: "in", "list". The ASCII kernel with an alarm has any ASCII characters
// for its window (asciiPart). It is the one if no script has a
// window of two distinct bytes and its own has more of them. With two, the
// kernel of the script is the faster one in a text that is not ASCII, where
// the alarm has to look at the chunks.
//
// With no window at all, and with a needle that is not valid UTF-8, the
// search is left to fallbackFull.
func analyzeNeedle(needle string, window *needleWindow) {
	*window = needleWindow{script: scriptSerial}
	if len(needle) == 0 || !utf8.ValidString(needle) {
		return
	}
	full := fullFold()

	const allScripts = 1<<(scriptGeorgian+1) - 2
	var (
		best [scriptGeorgian + 1]needlePart
		// The last runes of the needle that were looked at, by their number.
		// A part has 16 runes at most, and one more ends it.
		runes [32]needleRune
		// How many runes were looked at, the bytes they have, and the last
		// two of them
		loaded, loadedBytes int
		previous, previous2 uint32
	)

	for start, first := 0, 0; start < len(needle); first++ {
		// The windows of all scripts that start here are one run of runes,
		// and differ in where they end
		var seen [4]uint64
		part := needlePart{start: start}
		alive, applicable := uint32(allScripts), uint32(0)

		for i := first; alive != 0; i++ {
			var next *needleRune
			var place int
			take := uint32(0)

			if i == loaded && loadedBytes < len(needle) {
				rest := needle[loadedBytes:]
				r, size := stdutf8.DecodeRuneInString(rest)
				// The two runes behind it. A zero is the end of the needle.
				after, afterSize := stdutf8.DecodeRuneInString(rest[size:])
				after2 := rune(0)
				if afterSize == 0 {
					after = 0
				} else if after != 0 {
					if after2, afterSize = stdutf8.DecodeRuneInString(rest[size+afterSize:]); afterSize == 0 {
						after2 = 0
					}
				}

				loading := &runes[loaded%len(runes)]
				loading.size = uint8(size)
				loading.foldedLength = uint8(full.encode(loading.folded[:], r))
				loading.script[0], loading.safe[0] = runeSafetyProfile(uint32(r), size, 0, uint32(after), 0, uint32(after2))
				loading.script[1], loading.safe[1] = runeSafetyProfile(uint32(r), size, previous, uint32(after), 0, uint32(after2))
				loading.script[2], loading.safe[2] = runeSafetyProfile(uint32(r), size, previous, uint32(after), previous2, uint32(after2))

				previous2, previous = previous, uint32(r)
				loaded++
				loadedBytes += size
			}
			if i < loaded {
				next = &runes[i%len(runes)]
				place = min(i-first, 2)
				if part.foldedLength+int(next.foldedLength) <= len(window.folded) {
					take = alive & next.safe[place]
				}
			}

			// The scripts that do not take the rune have their part
			for ended := alive &^ take & applicable; ended != 0; ended &= ended - 1 {
				script := bits.TrailingZeros32(ended)
				if part.distinct > best[script].distinct ||
					part.distinct == best[script].distinct && part.foldedLength > best[script].foldedLength {
					best[script] = part
				}
			}
			alive = take
			if alive == 0 {
				break
			}

			applicable |= alive & (1 << next.script[place])
			for _, b := range next.folded[:next.foldedLength] {
				if seen[b>>6]&(1<<(b&63)) == 0 {
					seen[b>>6] |= 1 << (b & 63)
					part.distinct++
				}
			}
			part.foldedLength += int(next.foldedLength)
			part.length += int(next.size)
		}

		start += int(runes[first%len(runes)].size)
	}

	var chosen scriptID
	var part needlePart
	if ascii := best[scriptASCII]; ascii.foldedLength >= 4 && ascii.distinct >= 4 {
		chosen, part = scriptASCII, ascii
	} else {
		for script := range best {
			if best[script].distinct > part.distinct {
				chosen, part = scriptID(script), best[script]
			}
		}
		if part.distinct < 2 {
			if alarmed := asciiPart(needle); alarmed.distinct > part.distinct {
				chosen, part = scriptASCIIAlarm, alarmed
			}
		}
	}
	if chosen == 0 {
		return
	}

	window.script = chosen
	window.start = uint64(part.start)
	window.length = uint64(part.length)
	window.foldedLength = uint8(part.foldedLength)

	var folded [len(window.folded) + 12]byte
	length := 0
	for _, r := range needle[part.start : part.start+part.length] {
		length += full.encode(folded[length:], r)
	}
	copy(window.folded[:], folded[:length])

	window.probeSecond, window.probeThird = windowProbes(window.folded[:length])
}

// asciiPart is the best window a needle has for the ASCII kernel
// with an alarm: 16 ASCII characters at most, any of them.
func asciiPart(needle string) needlePart {
	var best needlePart
	for start := 0; start < len(needle); start++ {
		var seen [2]uint64
		part := needlePart{start: start}
		for part.length < len(needleWindow{}.folded) && start+part.length < len(needle) {
			b := needle[start+part.length]
			if b >= stdutf8.RuneSelf {
				break
			}
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if seen[b>>6]&(1<<(b&63)) == 0 {
				seen[b>>6] |= 1 << (b & 63)
				part.distinct++
			}
			part.length++
		}
		part.foldedLength = part.length

		if part.distinct > best.distinct || part.distinct == best.distinct && part.length > best.length {
			best = part
		}
		// The ones that start behind it and end where it does have no more
		if part.length < len(needleWindow{}.folded) {
			start += part.length
		}
	}
	return best
}

// windowProbes picks the two bytes of a window, with its first and its
// last, that a kernel looks at before it compares the whole of it.
func windowProbes(window []byte) (second, third uint8) {
	// The last bytes of the characters
	var ends [16]uint8
	characters := 0
	for i := range window {
		if i+1 == len(window) || window[i+1]&0xC0 != 0x80 {
			ends[characters] = uint8(i)
			characters++
		}
	}

	// With four characters, the ends of the second and the third: the last
	// byte of a character is the one that tells it from the others
	if characters >= 4 {
		return ends[1], ends[2]
	}
	if len(window) <= 3 {
		if len(window) > 1 {
			return 1, 1
		}
		return 0, 0
	}

	// Few characters of many bytes: the first bytes inside that differ from
	// the ones looked at already
	first, last := window[0], window[len(window)-1]
	inside := window[:len(window)-1]

	probeSecond := len(window) / 3
	for i := 1; i < len(inside); i++ {
		if inside[i] != first && inside[i] != last {
			probeSecond = i
			break
		}
	}
	probeThird := len(window) * 2 / 3
	for i := probeSecond + 1; i < len(inside); i++ {
		if inside[i] != first && inside[i] != last && inside[i] != window[probeSecond] {
			probeThird = i
			break
		}
	}

	probeSecond = max(probeSecond, 1)
	probeThird = min(probeThird, len(window)-2)
	if probeThird <= probeSecond && probeSecond+1 < len(window)-1 {
		probeThird = probeSecond + 1
	}
	return uint8(probeSecond), uint8(probeThird)
}

// pickProbes picks the three bytes of a needle without a case that the
// kernel looks for, among the first 32 of the needle: ones that are rare in
// a text, apart from each other, and no two the same where the needle has
// that many.
//
// StringZilla keeps away from the first byte of a character
// (sz_locate_needle_anomalies_), which is the same all over the text of a
// script. Here the bytes inside a character are next to it, and a space.
func pickProbes(needle string) needleProbes {
	part := needle[:min(len(needle), 32)]

	// One from the end of the part back, one from its start and one from its
	// middle on
	last := pickProbe(needle, part, len(part)-1, len(part)-1, -1, -1)
	first := pickProbe(needle, part, 0, 1, int(part[last]), -1)
	middle := pickProbe(needle, part, len(part)/2, 1, int(part[last]), int(part[first]))

	return needleProbes{
		offsets: [3]uint8{uint8(last), uint8(first), uint8(middle)},
		bytes:   [3]uint8{part[last], part[first], part[middle]},
		reach:   uint8(max(last, first, middle)),
	}
}

// pickProbe returns the place of a byte to look for: the first one from a
// place on that tells the most and is neither of the two that are looked for
// already, each of which is -1 if there is none. A step of one less than the
// part has goes back through it.
func pickProbe(needle, part string, from, step, picked, other int) int {
	best, bestWorth := from, -1
	for i, left := from, len(part); left > 0 && bestWorth < 3; left-- {
		worth := probeWorth(needle, i)
		if b := int(part[i]); b == picked || b == other {
			worth = -1
		}
		if worth > bestWorth {
			best, bestWorth = i, worth
		}
		if i += step; i >= len(part) {
			i -= len(part)
		}
	}
	return best
}

// probeWorth is how much a byte of a needle tells of where the needle is in
// a text. The last byte of a character tells it from the others of its
// script, and an ASCII character is rare in the text of another script: 3. A
// space is all over any text: 2. The bytes a character starts with are the
// same for most of a script: 1 for the ones inside it and 0 for the first.
func probeWorth(needle string, i int) int {
	switch b := needle[i]; {
	case b >= 0xC0:
		return 0
	case b >= stdutf8.RuneSelf && i+1 < len(needle) && needle[i+1]&0xC0 == 0x80:
		return 1
	case b == ' ':
		return 2
	}
	return 3
}
