package search

import (
	"strings"
	stdutf8 "unicode/utf8"
)

const fallbackRingCapacity = 32

const malformedRuneTag = uint32(0x80000000)

type foldMapping struct {
	runes [3]uint32
	count uint8
}

type casedRange struct {
	low, high rune
}

// unicodeCasedRanges are the runes that can be in a match with other runes
// than themselves, in whole blocks, as StringZilla has them
// (sz_rune_is_uncased_). A needle with none of them is found by its bytes.
var unicodeCasedRanges = []casedRange{
	{low: 0x41, high: 0x5A},
	{low: 0x61, high: 0x7A},
	{low: 0xB5, high: 0xB5},
	{low: 0xC0, high: 0x52F},
	{low: 0x531, high: 0x587},
	{low: 0x10A0, high: 0x10FF},
	{low: 0x13A0, high: 0x13FD},
	{low: 0x1C80, high: 0x1CBF},
	{low: 0x1D79, high: 0x1D79},
	{low: 0x1D7D, high: 0x1D7D},
	{low: 0x1D8E, high: 0x1D8E},
	{low: 0x1E00, high: 0x1FFF},
	{low: 0x2126, high: 0x2126},
	{low: 0x212A, high: 0x212B},
	{low: 0x2132, high: 0x2132},
	{low: 0x214E, high: 0x214E},
	{low: 0x2160, high: 0x217F},
	{low: 0x2183, high: 0x2184},
	{low: 0x24B6, high: 0x24E9},
	{low: 0x2C00, high: 0x2D2F},
	{low: 0x2DE0, high: 0x2DFF},
	{low: 0xA640, high: 0xA69F},
	{low: 0xA720, high: 0xA7FF},
	{low: 0xAB30, high: 0xABBF},
	{low: 0xFB00, high: 0xFB06},
	{low: 0xFB13, high: 0xFB17},
	{low: 0xFF21, high: 0xFF5A},
	{low: 0x10400, high: 0x1044F},
	{low: 0x104B0, high: 0x104FF},
	{low: 0x10570, high: 0x105BF},
	{low: 0x10780, high: 0x107BF},
	{low: 0x10C80, high: 0x10CFF},
	{low: 0x10D50, high: 0x10D65},
	{low: 0x10D70, high: 0x10D85},
	{low: 0x118A0, high: 0x118FF},
	{low: 0x16E40, high: 0x16EB8},
	{low: 0x16EBB, high: 0x16ED3},
	{low: 0x1DF00, high: 0x1E08F},
	{low: 0x1E900, high: 0x1E95F},
}

// fallbackFull is the search under the full folding in Go alone, after
// sz_utf8_uncased_search_serial of StringZilla. It searches the folded rune
// stream without materializing either folded string. It returns where the
// match starts and where it ends, or -1, -1.
func fallbackFull(haystack, needle string) (start, end int) {
	if needle == "" {
		return 0, 0
	}

	if len(haystack) == 0 {
		return -1, -1
	}

	if isFoldInvariant(needle) {
		return foundAt(strings.Index(haystack, needle), len(needle))
	}

	if len(needle) <= 12 {
		var folded [4]uint32
		iterator := newFallbackIterator(needle)
		foldedCount := 0
		for foldedCount < len(folded) {
			value, _, _, ok := iterator.next()
			if !ok {
				break
			}
			folded[foldedCount] = value
			foldedCount++
		}
		if foldedCount >= 1 && foldedCount <= 3 {
			return fallbackShort(haystack, folded[:foldedCount])
		}
	}

	return fallbackRolling(haystack, needle)
}

// isFoldInvariant reports whether a needle is found by a search for its
// bytes: it has no character with another case, and it is valid UTF-8. A
// byte of a needle that starts no character is not equal to a byte inside a
// character of the haystack, as it is to a search for bytes.
func isFoldInvariant(needle string) bool {
	for offset := 0; offset < len(needle); {
		r, size := stdutf8.DecodeRuneInString(needle[offset:])
		if r == stdutf8.RuneError && size == 1 || isCasedRune(r) {
			return false
		}
		offset += size
	}
	return true
}

func isCasedRune(r rune) bool {
	for _, candidate := range unicodeCasedRanges {
		if r < candidate.low {
			return false
		}
		if r <= candidate.high {
			return true
		}
	}
	return false
}

// fallbackIterator streams full case-folded runes while retaining
// the source byte offset and position within a one-to-many expansion.
type fallbackIterator struct {
	value  string
	offset int

	pending       [3]uint32
	pendingCount  uint8
	pendingIndex  uint8
	pendingSource int
}

func newFallbackIterator(value string) fallbackIterator {
	return fallbackIterator{value: value}
}

// next returns a folded rune, its source byte offset, and the number of
// earlier folded runes emitted from that source rune.
func (iterator *fallbackIterator) next() (
	value uint32, sourceStart, expansionOffset int, ok bool,
) {
	if iterator.pendingIndex < iterator.pendingCount {
		expansionOffset = int(iterator.pendingIndex)
		value = iterator.pending[iterator.pendingIndex]
		iterator.pendingIndex++
		return value, iterator.pendingSource, expansionOffset, true
	}

	if iterator.offset >= len(iterator.value) {
		return 0, 0, 0, false
	}

	sourceStart = iterator.offset
	lead := iterator.value[iterator.offset]
	if lead < stdutf8.RuneSelf {
		iterator.offset++
		if lead >= 'A' && lead <= 'Z' {
			lead += 'a' - 'A'
		}
		iterator.pendingCount = 0
		iterator.pendingIndex = 0
		return uint32(lead), sourceStart, 0, true
	}

	r, size := stdutf8.DecodeRuneInString(iterator.value[iterator.offset:])
	if r == stdutf8.RuneError && size == 1 {
		iterator.offset++
		iterator.pendingCount = 0
		iterator.pendingIndex = 0
		return malformedRuneTag | uint32(lead), sourceStart, 0, true
	}

	iterator.offset += size
	mapping, mapped := unicodeFullFold[r]
	if !mapped {
		iterator.pendingCount = 0
		iterator.pendingIndex = 0
		return uint32(r), sourceStart, 0, true
	}

	iterator.pending = mapping.runes
	iterator.pendingCount = mapping.count
	iterator.pendingIndex = 1
	iterator.pendingSource = sourceStart
	return iterator.pending[0], sourceStart, 0, true
}

// fallbackShort is the hash-free path used for needles that fold to
// one, two, or three runes.
func fallbackShort(haystack string, needle []uint32) (start, end int) {
	var window [3]uint32
	var sources [3]int
	windowCount := 0
	iterator := newFallbackIterator(haystack)

	for {
		value, source, _, ok := iterator.next()
		if !ok {
			return -1, -1
		}

		if windowCount < len(needle) {
			window[windowCount] = value
			sources[windowCount] = source
			windowCount++
		} else {
			copy(window[:len(needle)-1], window[1:len(needle)])
			copy(sources[:len(needle)-1], sources[1:len(needle)])
			window[len(needle)-1] = value
			sources[len(needle)-1] = source
		}

		if windowCount != len(needle) {
			continue
		}
		matched := true
		for index := range needle {
			if window[index] != needle[index] {
				matched = false
				break
			}
		}
		if matched {
			// The iterator is behind the character of the last rune
			return sources[0], iterator.offset
		}
	}
}

func fallbackRolling(haystack, needle string) (start, end int) {
	var needleRunes [fallbackRingCapacity]uint32
	needleIterator := newFallbackIterator(needle)
	needlePrefixCount := 0
	needleHash := uint64(0)
	for needlePrefixCount < len(needleRunes) {
		value, _, _, ok := needleIterator.next()
		if !ok {
			break
		}
		needleRunes[needlePrefixCount] = value
		needleHash = needleHash*257 + uint64(value)
		needlePrefixCount++
	}
	needleTotalCount := needlePrefixCount
	for {
		_, _, _, ok := needleIterator.next()
		if !ok {
			break
		}
		needleTotalCount++
	}
	if needlePrefixCount == 0 {
		return -1, -1
	}

	hashMultiplier := uint64(1)
	for index := 1; index < needlePrefixCount; index++ {
		hashMultiplier *= 257
	}

	var windowRunes [fallbackRingCapacity]uint32
	var windowSources [fallbackRingCapacity]int
	var windowSkipCounts [fallbackRingCapacity]uint8
	windowHash := uint64(0)
	windowCount := 0
	haystackIterator := newFallbackIterator(haystack)
	for windowCount < needlePrefixCount {
		value, source, expansionOffset, ok := haystackIterator.next()
		if !ok {
			return -1, -1
		}
		windowRunes[windowCount] = value
		windowSources[windowCount] = source
		windowSkipCounts[windowCount] = uint8(expansionOffset)
		windowHash = windowHash*257 + uint64(value)
		windowCount++
	}

	ringHead := 0
	var spent spending
	for {
		if windowHash == needleHash &&
			fallbackWindowEqual(&windowRunes, ringHead, needleRunes[:needlePrefixCount]) {
			windowStart := windowSources[ringHead]
			// The iterator is behind the character of the last rune of the
			// window, which is all of a needle that fits in it
			if needleTotalCount <= fallbackRingCapacity {
				return windowStart, haystackIterator.offset
			}
			length, ok := fallbackVerifyLong(
				haystack[windowStart:], needle, int(windowSkipCounts[ringHead]),
			)
			if ok {
				return windowStart, windowStart + length
			}
			// The haystack has the first runes of the needle over and over,
			// with more of it behind them
			if spent.add(windowStart, length, needle) {
				return indexRabinKarp(fullFold(), haystack, needle, windowStart)
			}
		}

		value, source, expansionOffset, ok := haystackIterator.next()
		if !ok {
			return -1, -1
		}
		windowHash -= uint64(windowRunes[ringHead]) * hashMultiplier
		windowHash = windowHash*257 + uint64(value)
		windowRunes[ringHead] = value
		windowSources[ringHead] = source
		windowSkipCounts[ringHead] = uint8(expansionOffset)
		ringHead++
		if ringHead == needlePrefixCount {
			ringHead = 0
		}
	}
}

func fallbackWindowEqual(
	window *[fallbackRingCapacity]uint32,
	ringHead int,
	needle []uint32,
) bool {
	firstSegment := len(needle) - ringHead
	for index := 0; index < firstSegment; index++ {
		if window[ringHead+index] != needle[index] {
			return false
		}
	}
	for index := 0; index < ringHead; index++ {
		if window[index] != needle[firstSegment+index] {
			return false
		}
	}
	return true
}

// fallbackVerifyLong reports whether the haystack, without its first
// skipRunes folded runes, starts with the needle, and how many of its bytes
// the match takes. Without a match the bytes are the ones that were
// compared.
func fallbackVerifyLong(haystack, needle string, skipRunes int) (int, bool) {
	haystackIterator := newFallbackIterator(haystack)
	for range skipRunes {
		if _, _, _, ok := haystackIterator.next(); !ok {
			return 0, false
		}
	}

	needleIterator := newFallbackIterator(needle)
	for {
		needleRune, _, _, haveNeedle := needleIterator.next()
		if !haveNeedle {
			return haystackIterator.offset, true
		}
		haystackRune, _, _, haveHaystack := haystackIterator.next()
		if !haveHaystack || needleRune != haystackRune {
			return haystackIterator.offset, false
		}
	}
}
