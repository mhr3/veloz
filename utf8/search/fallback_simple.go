package search

import (
	"strings"
	stdutf8 "unicode/utf8"
)

const simpleFoldMalformedTag = uint32(0x80000000)

type simpleFoldMapping struct {
	source uint32
	target uint32
}

// simpleFoldValue returns the canonical Unicode 17.0 simple-fold value of r.
// CaseFolding.txt guarantees that every C/S mapping has exactly one target.
func simpleFoldValue(r uint32) uint32 {
	if r <= stdutf8.RuneSelf-1 {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}

	// Keep the most common non-ASCII scripts out of the table search.
	if r-0x00C0 <= 0x16 || r-0x00D8 <= 0x06 {
		return r + 0x20
	}
	if r-0x00DF <= 0x17 || r-0x00F8 <= 0x06 {
		return r
	}
	if r-0x0391 <= 0x10 || r-0x03A3 <= 0x08 {
		return r + 0x20
	}
	if r == 0x03C2 {
		return 0x03C3
	}
	if r-0x03B1 <= 0x18 {
		return r
	}
	if r-0x0410 <= 0x1F {
		return r + 0x20
	}
	if r-0x0400 <= 0x0F {
		return r + 0x50
	}
	if r-0x0430 <= 0x1F || r-0x0450 <= 0x0F {
		return r
	}
	if r-0x0531 <= 0x25 {
		return r + 0x30
	}
	if r-0x0561 <= 0x26 {
		return r
	}

	low, high := 0, len(unicodeSimpleFold)
	for low < high {
		middle := low + (high-low)/2
		if unicodeSimpleFold[middle].source < r {
			low = middle + 1
		} else {
			high = middle
		}
	}
	if low != len(unicodeSimpleFold) && unicodeSimpleFold[low].source == r {
		return unicodeSimpleFold[low].target
	}
	return r
}

func simpleFoldDecode(value string) (folded uint32, size int) {
	r, size := stdutf8.DecodeRuneInString(value)
	if r == stdutf8.RuneError && size == 1 {
		return simpleFoldMalformedTag | uint32(value[0]), 1
	}
	return simpleFoldValue(uint32(r)), size
}

// hasPrefixFoldSimple reports whether the haystack starts with the needle,
// and how many of its bytes the match takes. Without a match the bytes are
// the ones that were compared.
func hasPrefixFoldSimple(haystack, needle string) (int, bool) {
	length := len(haystack)
	for len(needle) != 0 {
		if len(haystack) == 0 {
			return length, false
		}
		haystackRune, haystackSize := simpleFoldDecode(haystack)
		needleRune, needleSize := simpleFoldDecode(needle)
		if haystackRune != needleRune {
			return length - len(haystack), false
		}
		haystack = haystack[haystackSize:]
		needle = needle[needleSize:]
	}
	return length - len(haystack), true
}

func simpleFoldASCIIByte(value byte) byte {
	if 'A' <= value && value <= 'Z' {
		return value + 'a' - 'A'
	}
	return value
}

func simpleFoldIsASCII(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i]&0x80 != 0 {
			return false
		}
	}
	return true
}

// simpleFoldASCIIIndex is the search for a needle of ASCII characters in a
// haystack of them: for its first and its last character, and for the rest
// of it where the haystack has those.
func simpleFoldASCIIIndex(haystack, needle string) int {
	if len(needle) > len(haystack) {
		return -1
	}
	last := len(needle) - 1
	firstByte := simpleFoldASCIIByte(needle[0])
	lastByte := simpleFoldASCIIByte(needle[last])
	var spent spending
	for offset := 0; offset <= len(haystack)-len(needle); offset++ {
		if simpleFoldASCIIByte(haystack[offset]) != firstByte || simpleFoldASCIIByte(haystack[offset+last]) != lastByte {
			continue
		}
		same := 0
		for same < len(needle) && simpleFoldASCIIByte(haystack[offset+same]) == simpleFoldASCIIByte(needle[same]) {
			same++
		}
		if same == len(needle) {
			return offset
		}
		// The haystack has most of the needle over and over
		if spent.add(offset, same, needle) {
			start, _ := indexRabinKarp(simpleFold(), haystack, needle, offset+1)
			return start
		}
	}
	return -1
}

// fallbackSimple is the search under the simple folding in Go alone. It
// returns where the match starts and where it ends, or -1, -1.
func fallbackSimple(haystack, needle string) (start, end int) {
	if needle == "" {
		return 0, 0
	}
	if haystack == "" {
		return -1, -1
	}
	// The runes with a case under the full folding include those with one
	// under the simple folding
	if isFoldInvariant(needle) {
		return foundAt(strings.Index(haystack, needle), len(needle))
	}
	if simpleFoldIsASCII(haystack) && simpleFoldIsASCII(needle) {
		return foundAt(simpleFoldASCIIIndex(haystack, needle), len(needle))
	}

	firstRune, _ := simpleFoldDecode(needle)
	var spent spending
	for offset := 0; offset < len(haystack); {
		r, size := simpleFoldDecode(haystack[offset:])
		if r == firstRune {
			length, ok := hasPrefixFoldSimple(haystack[offset:], needle)
			if ok {
				return offset, offset + length
			}
			// The haystack has most of the needle over and over
			if spent.add(offset, length, needle) {
				return indexRabinKarp(simpleFold(), haystack, needle, offset+size)
			}
		}
		offset += size
	}
	return -1, -1
}
