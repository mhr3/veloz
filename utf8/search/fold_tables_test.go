package search

import (
	"testing"
	"unicode"
)

// The foldings against the simple folding of the standard library, which is
// made from its own copy of CaseFolding.txt. The standard library is of the
// Unicode of its Go release, so there is something to compare with only
// while that is the Unicode of the tables.
func TestFoldTablesMatchUnicodePackage(t *testing.T) {
	if unicode.Version != UnicodeVersion {
		t.Skipf("the tables are of Unicode %s and the standard library is of %s: "+
			"to move the tables on, put the CaseFolding.txt of that version in csrc, run go generate, "+
			"and look at what the kernels and the windows take for a rune without a case",
			UnicodeVersion, unicode.Version)
	}

	// Two runes are in an orbit of the standard library if they are equal
	// under the simple folding
	inOrbit := func(r, other rune) bool {
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			if next == other {
				return true
			}
		}
		return r == other
	}

	// What the tables fold together is in one orbit. Under the full folding
	// that is for the runes that fold to one rune: the standard library has
	// nothing for the ones that fold to more.
	for _, mapping := range unicodeSimpleFold {
		if !inOrbit(rune(mapping.source), rune(mapping.target)) {
			t.Errorf("simple folding: %U folds to %U, which is in another orbit", mapping.source, mapping.target)
		}
	}
	for source, mapping := range unicodeFullFold {
		if mapping.count == 1 && !inOrbit(source, rune(mapping.runes[0])) {
			t.Errorf("full folding: %U folds to %U, which is in another orbit", source, mapping.runes[0])
		}
	}

	// And an orbit is what the simple folding folds together
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if next := unicode.SimpleFold(r); simpleFoldValue(uint32(r)) != simpleFoldValue(uint32(next)) {
			t.Errorf("%U and %U are in one orbit, and the simple folding has %U and %U for them",
				r, next, simpleFoldValue(uint32(r)), simpleFoldValue(uint32(next)))
		}
	}
}

// A needle with no rune of unicodeCasedRanges is found by its bytes under
// both foldings, so every rune a folding changes or folds to is in them.
func TestCasedRangesCoverFoldTables(t *testing.T) {
	check := func(folding string, r uint32) {
		t.Helper()
		if !isCasedRune(rune(r)) {
			t.Errorf("%s folding: %U is not in unicodeCasedRanges", folding, r)
		}
	}
	for _, mapping := range unicodeSimpleFold {
		check("simple", mapping.source)
		check("simple", mapping.target)
	}
	for source, mapping := range unicodeFullFold {
		check("full", uint32(source))
		for _, target := range mapping.runes[:mapping.count] {
			check("full", target)
		}
	}
	// The runes the simple folding has without the table
	for r := uint32(0); r <= unicode.MaxRune; r++ {
		if folded := simpleFoldValue(r); folded != r {
			check("simple", r)
			check("simple", folded)
		}
	}
}
