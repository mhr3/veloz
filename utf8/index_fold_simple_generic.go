//go:build !arm64 || noasm

package utf8

// IndexFoldSimple returns the byte index of the first Unicode simple-case-
// folded match of needle in haystack. Unlike IndexFold, one rune never matches
// multiple runes: for example, "ß" does not match "ss", while "ẞ" matches
// "ß". Malformed UTF-8 bytes compare losslessly byte-for-byte.
func IndexFoldSimple(haystack, needle string) int {
	return indexFoldSimpleFallback(haystack, needle)
}
