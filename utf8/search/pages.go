package search

import (
	"sync"
	stdutf8 "unicode/utf8"
)

// foldedRunes is what a character folds to: up to three runes of 21 bits
// each, the first one in the low bits. A rune is kept as one more than it is,
// so that none is zero, and zero is the end of the runes. A byte that starts
// no character is a rune of its own past the last one of Unicode: it is equal
// to the same byte and to nothing else.
type foldedRunes uint64

const (
	runeBits = 21
	runeMask = 1<<runeBits - 1
)

// first returns the first of the runes, as it is kept.
func (runes foldedRunes) first() foldedRunes {
	return runes & runeMask
}

// reversed returns the runes with the last one first.
func (runes foldedRunes) reversed() foldedRunes {
	var reversed foldedRunes
	for ; runes != 0; runes >>= runeBits {
		reversed = reversed<<runeBits | runes.first()
	}
	return reversed
}

// foldPages is a case folding in pages of 256 runes, which is faster to
// look up than a map or a sorted table.
type foldPages struct {
	once sync.Once
	// The page of a rune below pagesEnd, by its bits above the low
	// eight. Page 0 is the one of the runes that fold to themselves.
	pages [pagesEnd >> 8]uint16
	// What a rune folds to, and zero for one that folds to itself
	entries [][256]foldedRunes
}

const pagesEnd = 0x20000

// The two foldings of Unicode: the full one, in which a character can fold to
// more runes than one, and the simple one, in which it folds to one. They are
// made when the first search needs them.
var fullPages, simplePages foldPages

// fullFold returns unicodeFullFold in pages.
func fullFold() *foldPages {
	fullPages.once.Do(func() {
		for r, mapping := range unicodeFullFold {
			var runes foldedRunes
			for i := int(mapping.count) - 1; i >= 0; i-- {
				runes = runes<<runeBits | foldedRunes(mapping.runes[i]+1)
			}
			fullPages.set(uint32(r), runes)
		}
	})
	return &fullPages
}

// simpleFold returns unicodeSimpleFold in pages.
func simpleFold() *foldPages {
	simplePages.once.Do(func() {
		for _, mapping := range unicodeSimpleFold {
			simplePages.set(mapping.source, foldedRunes(mapping.target)+1)
		}
	})
	return &simplePages
}

func (pages *foldPages) set(r uint32, runes foldedRunes) {
	if r >= pagesEnd {
		panic("search: a rune with a case fold is past the end of the pages")
	}
	if pages.entries == nil {
		pages.entries = make([][256]foldedRunes, 1)
	}
	if pages.pages[r>>8] == 0 {
		pages.pages[r>>8] = uint16(len(pages.entries))
		pages.entries = append(pages.entries, [256]foldedRunes{})
	}
	pages.entries[pages.pages[r>>8]][r&0xFF] = runes
}

// rune returns what a rune folds to.
func (pages *foldPages) rune(r rune) foldedRunes {
	if uint32(r) < pagesEnd {
		if runes := pages.entries[pages.pages[r>>8]][r&0xFF]; runes != 0 {
			return runes
		}
	}
	return foldedRunes(r) + 1
}

// first folds the first character of text, which is not empty, and returns
// how many bytes it has.
func (pages *foldPages) first(text string) (foldedRunes, int) {
	if text[0] < stdutf8.RuneSelf {
		return foldByte(text[0]), 1
	}
	r, size := stdutf8.DecodeRuneInString(text)
	if r == stdutf8.RuneError && size == 1 {
		return stdutf8.MaxRune + 1 + foldedRunes(text[0]), 1
	}
	return pages.rune(r), size
}

// last is first for the last character of text, with the last of its runes
// first.
func (pages *foldPages) last(text string) (foldedRunes, int) {
	last := text[len(text)-1]
	if last < stdutf8.RuneSelf {
		return foldByte(last), 1
	}
	r, size := stdutf8.DecodeLastRuneInString(text)
	if r == stdutf8.RuneError && size == 1 {
		return stdutf8.MaxRune + 1 + foldedRunes(last), 1
	}
	return pages.rune(r).reversed(), size
}

// encode writes what a rune folds to as UTF-8, and returns the number of
// bytes. They are 12 at most.
func (pages *foldPages) encode(to []byte, r rune) int {
	if r < stdutf8.RuneSelf {
		to[0] = byte(foldByte(byte(r)) - 1)
		return 1
	}

	length := 0
	for runes := pages.rune(r); runes != 0; runes >>= runeBits {
		length += stdutf8.EncodeRune(to[length:], rune(runes.first()-1))
	}
	return length
}

// foldByte returns what an ASCII character folds to, which is the same
// in both foldings.
func foldByte(b byte) foldedRunes {
	if 'A' <= b && b <= 'Z' {
		b += 'a' - 'A'
	}
	return foldedRunes(b) + 1
}

// twoBytes returns the character that two bytes are, if they are one.
func twoBytes(lead, second byte) (rune, bool) {
	return rune(lead&0x1F)<<6 | rune(second&0x3F), isLeadOfTwo(lead) && second&0xC0 == 0x80
}

// isLeadOfTwo reports whether a byte is the first of a character of two.
func isLeadOfTwo(b byte) bool {
	return b-0xC2 < 0xE0-0xC2
}

// equalPrefix compares what two texts start with one character for one,
// where both have an ASCII character or both one of two bytes: most of the
// text of the scripts that have cases, in one loop and without the runes of
// each fold one by one. It returns how many bytes it compared, and whether
// they are equal. It stops in front of two characters that are not for it,
// which the comparison of runes has, and behind two that are not equal.
func (pages *foldPages) equalPrefix(a, b string) (int, bool) {
	n := 0
	for n < len(a) && n < len(b) {
		x, y := a[n], b[n]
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
		r, one := twoBytes(x, a[n+1])
		s, other := twoBytes(y, b[n+1])
		if !one || !other {
			break
		}
		if r != s {
			switch folded, unlike := pages.rune(r), pages.rune(s); {
			case folded == unlike:
			case (folded|unlike)>>runeBits == 0:
				return n + 2, false
			default:
				// A fold to more runes than one can be equal to what the
				// other text has from here on
				return n, true
			}
		}
		n += 2
	}
	return n, true
}

// equalFold reports whether two texts fold to the same runes.
func equalFold(fold *foldPages, a, b string) bool {
	var left, right foldedRunes
	var size int

	for {
		if left == 0 && len(a) != 0 {
			left, size = fold.first(a)
			a = a[size:]
		}
		if right == 0 && len(b) != 0 {
			right, size = fold.first(b)
			b = b[size:]
		}
		// One of them has no more runes: they are equal if the other one
		// has none
		if left == 0 || right == 0 {
			return left == right
		}

		if left.first() != right.first() {
			return false
		}
		left >>= runeBits
		right >>= runeBits
	}
}

// matchForward reports whether the folded text starts with the folded
// needle, and how many bytes of the text the match takes: the whole of a
// character that it has runes of. ahead are folded runes the text has in
// front of it, of a character that was folded already. Without a match the
// bytes are the ones that were compared.
func matchForward(fold *foldPages, needle, text string, ahead foldedRunes) (int, bool) {
	var want foldedRunes
	var size int
	length := len(text)

	for {
		// Whole characters are left on both sides, and the first two are of
		// the ones equalPrefix compares: it is not called for nothing
		if want == 0 && ahead == 0 && len(needle) != 0 && len(text) != 0 &&
			(needle[0]|text[0] < stdutf8.RuneSelf || isLeadOfTwo(needle[0]) && isLeadOfTwo(text[0])) {
			compared, equal := fold.equalPrefix(needle, text)
			if !equal {
				return length - len(text) + compared, false
			}
			needle, text = needle[compared:], text[compared:]
		}
		if want == 0 {
			if len(needle) == 0 {
				return length - len(text), true
			}
			want, size = fold.first(needle)
			needle = needle[size:]
		}
		if ahead == 0 {
			if len(text) == 0 {
				return length, false
			}
			ahead, size = fold.first(text)
			text = text[size:]
		}

		if want.first() != ahead.first() {
			return length - len(text), false
		}
		want >>= runeBits
		ahead >>= runeBits
	}
}
