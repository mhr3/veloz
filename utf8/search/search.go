// Package search finds a string in UTF-8 text, with or without regard to
// case. Its interface is the one of golang.org/x/text/search, with the case
// foldings of Unicode in place of the collation of a language.
//
// A match is made of whole characters of the text. Under the full case
// folding a character can fold to more than one, "ß" to "ss", and a match
// that has a part of what it folds to has all of the character: "s" is in
// "groß" from 3 to 5.
//
// Text is not normalized: "é" is not equal to an "e" with a combining acute
// accent. Bytes that are not valid UTF-8 are equal to themselves alone.
package search

import (
	"strings"
	stdutf8 "unicode/utf8"
	"unsafe"

	"github.com/mhr3/veloz/ascii"
)

// A haystack shorter than this is searched in Go if the needle is not
// compiled: the choice of a window costs more than a kernel saves on it.
const minHaystack = 128

// A Matcher implements string matching under one case folding of Unicode, or
// under none.
type Matcher struct {
	ignoreCase, simple bool
}

// An Option configures a Matcher.
type Option func(*Matcher)

var (
	// IgnoreCase enables case-insensitive search, under the full case
	// folding of Unicode: a character can fold to more than one, and "ß"
	// matches "ss".
	IgnoreCase Option = withIgnoreCase

	// SimpleFold enables case-insensitive search under the simple case
	// folding of Unicode, in which a character folds to one: "ẞ" matches
	// "ß", and "ß" does not match "ss". It is the folding of
	// strings.EqualFold.
	SimpleFold Option = withSimpleFold
)

func withIgnoreCase(m *Matcher) {
	m.ignoreCase = true
}

func withSimpleFold(m *Matcher) {
	m.ignoreCase, m.simple = true, true
}

// New returns a new Matcher for the given options. Without one it matches
// text as it is.
func New(opts ...Option) *Matcher {
	m := &Matcher{}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Compile compiles and returns a pattern that can be used for faster
// searching.
func (m *Matcher) Compile(b []byte) *Pattern {
	return m.CompileString(string(b))
}

// CompileString compiles and returns a pattern that can be used for faster
// searching.
func (m *Matcher) CompileString(s string) *Pattern {
	p := &Pattern{needle: s, ignoreCase: m.ignoreCase, simple: m.simple}
	if p.ignoreCase && s != "" {
		p.compile()
	}
	return p
}

// Equal reports whether a and b are equivalent.
func (m *Matcher) Equal(a, b []byte) bool {
	return m.EqualString(asString(a), asString(b))
}

// EqualString reports whether a and b are equivalent.
func (m *Matcher) EqualString(a, b string) bool {
	if !m.ignoreCase {
		return a == b
	}
	// Strings that differ in the case of ASCII letters alone are equal, and
	// most strings that are equal are such
	if len(a) == len(b) && ascii.EqualFoldString(a, b) {
		return true
	}
	if m.simple {
		return equalFold(simpleFold(), a, b)
	}
	return equalFold(fullFold(), a, b)
}

// Index reports the start and end position of the first occurrence of pat in
// b or -1, -1 if pat is not present. An empty pat is at 0, 0.
func (m *Matcher) Index(b, pat []byte) (start, end int) {
	return m.IndexString(asString(b), asString(pat))
}

// IndexString reports the start and end position of the first occurrence of
// pat in s or -1, -1 if pat is not present. An empty pat is at 0, 0.
func (m *Matcher) IndexString(s, pat string) (start, end int) {
	switch {
	case pat == "":
		return 0, 0
	case !m.ignoreCase:
		return indexExact(s, pat)
	}
	return indexOnce(s, pat, m.simple)
}

// A Pattern is a compiled search string. It is safe for concurrent use.
type Pattern struct {
	needle             string
	ignoreCase, simple bool
	compiled
}

// Index reports the start and end position of the first occurrence of p in b
// or -1, -1 if p is not present.
func (p *Pattern) Index(b []byte) (start, end int) {
	return p.IndexString(asString(b))
}

// IndexString reports the start and end position of the first occurrence of
// p in s or -1, -1 if p is not present.
func (p *Pattern) IndexString(s string) (start, end int) {
	switch {
	case p.needle == "":
		return 0, 0
	case !p.ignoreCase:
		return indexExact(s, p.needle)
	}
	return p.index(s)
}

// indexSerial is the search under a folding in Go alone.
func indexSerial(haystack, needle string, simple bool) (start, end int) {
	if simple {
		return fallbackSimple(haystack, needle)
	}
	return fallbackFull(haystack, needle)
}

// indexExact is the search for a needle as it is: for its bytes, where they
// are whole characters of the haystack. The bytes of a needle that is valid
// UTF-8 are that wherever they are. A needle that is not can have its bytes
// inside a character: a stray "\xa9" in the "\xc3\xa9" of an "é".
func indexExact(haystack, needle string) (start, end int) {
	for from := 0; ; from = start + 1 {
		at := strings.Index(haystack[from:], needle)
		if at < 0 {
			return -1, -1
		}
		start, end = from+at, from+at+len(needle)
		if isBoundary(haystack, start) && isBoundary(haystack, end) {
			return start, end
		}
	}
}

// isBoundary reports whether a character of the text starts at a place, or
// the text ends there.
func isBoundary(text string, at int) bool {
	// A byte that is not one of 80 to BF starts a character wherever it is
	return at == len(text) || text[at]&0xC0 != 0x80 || !isInsideCharacter(text, at)
}

// isInsideCharacter reports whether a character of the text that starts in
// front of a place has the place inside it.
func isInsideCharacter(text string, at int) bool {
	// Such a character starts at one of the three bytes in front of the
	// place, with bytes of 80 to BF alone between the two
	for i := at - 1; i >= 0 && i >= at-3; i-- {
		switch b := text[i]; {
		case b < stdutf8.RuneSelf:
			return false
		case b >= 0xC0:
			_, size := stdutf8.DecodeRuneInString(text[i:])
			return i+size > at
		}
	}
	return false
}

// foundAt returns the start and the end of a match of length bytes, or -1, -1
// for a start that is none.
func foundAt(start, length int) (int, int) {
	if start < 0 {
		return -1, -1
	}
	return start, start + length
}

// asString returns the bytes as a string, without a copy. A search does not
// keep the string, and nothing writes to the bytes while it runs.
func asString(b []byte) string {
	return unsafe.String(unsafe.SliceData(b), len(b))
}
