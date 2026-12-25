package search

import (
	"math/rand"
	"strings"
	"testing"
	"unicode"
	stdutf8 "unicode/utf8"
)

func TestIndexSimple(t *testing.T) {
	tests := []struct {
		name             string
		haystack, needle string
		want             int
	}{
		{name: "empty", haystack: "anything", needle: "", want: 0},
		{name: "empty haystack", haystack: "", needle: "a", want: -1},
		{name: "ASCII", haystack: "Hello, WORLD!", needle: "world", want: 7},
		{name: "ASCII miss", haystack: "Hello", needle: "planet", want: -1},
		{name: "sharp s does not expand", haystack: "Straße", needle: "STRASSE", want: -1},
		{name: "skip full-only sharp s candidate", haystack: "Straße—STRASSE", needle: "strasse", want: 10},
		{name: "skip expansion before simple sharp s", haystack: "ssss—ß", needle: "ẞ", want: 7},
		{
			name:     "bounded full-only candidate rejection",
			haystack: strings.Repeat("Straße—", 6) + "STRASSE",
			needle:   "strasse",
			want:     60,
		},
		{name: "capital sharp s", haystack: "Straße", needle: "STRAẞE", want: 0},
		{name: "capital sharp s reverse", haystack: "ẞ", needle: "ß", want: 0},
		{name: "ligature does not expand", haystack: "ofﬁce", needle: "office", want: -1},
		{name: "Greek sigma", haystack: "κόσμος", needle: "ΣΜΟΣ", want: 4},
		{name: "final sigma", haystack: "ς", needle: "σ", want: 0},
		{name: "Kelvin", haystack: "10K", needle: "k", want: 2},
		{name: "Kelvin reverse byte width", haystack: "k", needle: "K", want: 0},
		{name: "long s", haystack: "miſs", needle: "MISS", want: 0},
		{name: "malformed equal", haystack: "a\xffb", needle: "\xffB", want: 1},
		{name: "malformed unequal", haystack: "\xff", needle: "\xfe", want: -1},
		{name: "malformed distinct from rune", haystack: "\xfc", needle: "ü", want: -1},
		{name: "malformed needle not inside rune", haystack: "䀙", needle: "\x80", want: -1},
		{name: "replacement rune", haystack: "a�b", needle: "�B", want: 1},
		{
			name:     "over rolling window",
			haystack: strings.Repeat("prefix-", 12) + strings.Repeat("αΒγΔ", 12),
			needle:   strings.Repeat("ΑβΓδ", 12),
			want:     84,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := indexSimple(test.haystack, test.needle); got != test.want {
				t.Fatalf("indexSimple(%q, %q) = %d, want %d", test.haystack, test.needle, got, test.want)
			}
			if got := indexSimpleBytes(test.haystack, test.needle); got != test.want {
				t.Fatalf("indexSimpleBytes(%q, %q) = %d, want %d", test.haystack, test.needle, got, test.want)
			}
			if got, _ := fallbackSimple(test.haystack, test.needle); got != test.want {
				t.Fatalf("fallback(%q, %q) = %d, want %d", test.haystack, test.needle, got, test.want)
			}
		})
	}
}

func TestIndexSimpleUnicodeMappings(t *testing.T) {
	for _, mapping := range unicodeSimpleFold {
		source := string(rune(mapping.source))
		target := string(rune(mapping.target))
		for _, test := range []struct {
			haystack string
			needle   string
		}{
			{haystack: "\x00" + source + "\x00", needle: target},
			{haystack: "\x00" + target + "\x00", needle: source},
		} {
			if got := indexSimple(test.haystack, test.needle); got != 1 {
				t.Fatalf("U+%04X -> U+%04X: indexSimple(%q, %q) = %d, want 1",
					mapping.source, mapping.target, test.haystack, test.needle, got)
			}
			if got, _ := fallbackSimple(test.haystack, test.needle); got != 1 {
				t.Fatalf("U+%04X -> U+%04X: fallback(%q, %q) = %d, want 1",
					mapping.source, mapping.target, test.haystack, test.needle, got)
			}
		}
	}
}

func TestIndexSimpleUnicodeMappingBoundaries(t *testing.T) {
	// A script anchor keeps the needle on a SIMD path while every C/S source
	// mapping is moved across both 16-byte registers and successive 32-byte
	// chunks. This specifically exercises each kernel's rare-mapping alarms.
	for _, mapping := range unicodeSimpleFold {
		anchor, ok := simpleFoldTestAnchor(mapping.target)
		if !ok {
			continue
		}
		source := string(rune(mapping.source))
		target := string(rune(mapping.target))
		needle := target + anchor
		for offset := 0; offset <= 34; offset++ {
			haystack := strings.Repeat("_", offset) + source + anchor + "_"
			if got := indexSimple(haystack, needle); got != offset {
				t.Fatalf("U+%04X -> U+%04X at offset %d: indexSimple(%q, %q) = %d, want %d",
					mapping.source, mapping.target, offset, haystack, needle, got, offset)
			}
		}
	}
}

func simpleFoldTestAnchor(target uint32) (string, bool) {
	switch {
	case target <= 0xFF:
		return "ç", true
	case target <= 0x17F:
		return "ż", true
	case 0x370 <= target && target <= 0x3FF:
		return "Σ", true
	case 0x400 <= target && target <= 0x45F:
		return "Ж", true
	case 0x530 <= target && target <= 0x58F:
		return "Հ", true
	case target == 0x1A0 || target == 0x1A1 || target == 0x1AF || target == 0x1B0 ||
		0x1E00 <= target && target <= 0x1EFF:
		return "ế", true
	case 0x10A0 <= target && target <= 0x10FF || 0x1C90 <= target && target <= 0x1CBF:
		return "ა", true
	default:
		return "", false
	}
}

func TestIndexSimpleNEONBoundaries(t *testing.T) {
	for needleLength := 1; needleLength <= 65; needleLength++ {
		needle := strings.Repeat("a", needleLength-1) + "Z"
		for offset := 0; offset <= 65; offset++ {
			haystack := strings.Repeat("_", offset) + strings.Repeat("A", needleLength-1) + "z" +
				strings.Repeat("_", 65-offset)
			if got := indexSimple(haystack, needle); got != offset {
				t.Fatalf("needle length %d, offset %d: got %d", needleLength, offset, got)
			}
		}
	}
}

func TestIndexSimpleAgainstGo4(t *testing.T) {
	// go4.org/strutil uses unicode.SimpleFold. Restrict the corpus to scripts
	// present in Go's Unicode 15 tables; the implementation itself follows the
	// repository's Unicode 17 CaseFolding.txt.
	alphabet := []rune("abcXYZ09-ÀÉÖøſKΑΒΓΣςαβγσАБВЯабвяԱԲԳաբգ")
	random := rand.New(rand.NewSource(1))
	for iteration := 0; iteration != 4000; iteration++ {
		haystackRunes := make([]rune, random.Intn(80))
		needleRunes := make([]rune, random.Intn(12))
		for i := range haystackRunes {
			haystackRunes[i] = alphabet[random.Intn(len(alphabet))]
		}
		for i := range needleRunes {
			needleRunes[i] = alphabet[random.Intn(len(alphabet))]
		}
		haystack, needle := string(haystackRunes), string(needleRunes)
		want := simpleReference(haystack, needle)
		if got := indexSimple(haystack, needle); got != want {
			t.Fatalf("iteration %d: indexSimple(%q, %q) = %d, go4.org/strutil = %d",
				iteration, haystack, needle, got, want)
		}
	}
}

func FuzzIndexSimple(f *testing.F) {
	for _, seed := range []struct{ haystack, needle string }{
		{haystack: "Hello, WORLD!", needle: "world"},
		{haystack: "Straße and STRASSE", needle: "STRAẞE"},
		{haystack: "κόσμος", needle: "ΣΜΟΣ"},
		{haystack: "10K and miſs", needle: "K"},
		{haystack: "a\xffb\xf0\x80", needle: "\xffB"},
		{haystack: strings.Repeat("αΒγΔ", 12), needle: strings.Repeat("ΑβΓδ", 12)},
	} {
		f.Add(seed.haystack, seed.needle)
	}
	f.Fuzz(func(t *testing.T, haystack, needle string) {
		if len(haystack) > 4096 || len(needle) > 512 {
			t.Skip()
		}
		want, _ := fallbackSimple(haystack, needle)
		if got := indexSimple(haystack, needle); got != want {
			t.Fatalf("indexSimple(%q, %q) = %d, fallback = %d", haystack, needle, got, want)
		}
	})
}

func simpleReference(haystack, needle string) int {
	if needle == "" {
		return 0
	}
	for offset := range haystack {
		if hasPrefixFoldSimpleReference(haystack[offset:], needle) {
			return offset
		}
	}
	return -1
}

// These two helpers are the algorithm used by go4.org/strutil. Keeping the
// small oracle local avoids raising this module's minimum Go version merely
// for a test dependency.
func hasPrefixFoldSimpleReference(haystack, needle string) bool {
	for _, needleRune := range needle {
		if haystack == "" {
			return false
		}
		haystackRune, size := stdutf8.DecodeRuneInString(haystack)
		if haystackRune == stdutf8.RuneError {
			return false
		}
		haystack = haystack[size:]
		if !equalFoldRuneReference(haystackRune, needleRune) {
			return false
		}
	}
	return true
}

func equalFoldRuneReference(left, right rune) bool {
	if left == right {
		return true
	}
	if right < left {
		left, right = right, left
	}
	if right < stdutf8.RuneSelf && 'A' <= left && left <= 'Z' {
		return right == left+'a'-'A'
	}
	folded := unicode.SimpleFold(left)
	for folded != left && folded < right {
		folded = unicode.SimpleFold(folded)
	}
	return folded == right
}

var simpleBenchmarkSink int

func BenchmarkIndexSimple(b *testing.B) {
	cases := []struct {
		name             string
		haystack, needle string
	}{
		{name: "ASCII match", haystack: strings.Repeat("0123456789abcdef", 256) + "FindMe", needle: "findme"},
		{name: "ASCII miss", haystack: strings.Repeat("0123456789abcdef", 256), needle: "absent"},
		{name: "Greek match", haystack: strings.Repeat("αβγδεζηθικλμνξοπρ", 128) + "κόσμος", needle: "ΚΌΣΜΟΣ"},
	}
	for _, test := range cases {
		b.Run(test.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(test.haystack)))
			for range b.N {
				simpleBenchmarkSink = indexSimple(test.haystack, test.needle)
			}
		})
	}
}
