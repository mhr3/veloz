//go:build (arm64 || amd64) && !noasm

package search

import (
	"math/rand"
	"strings"
	"testing"
	"unicode"
)

// The foldings, with the search of each in Go alone.
var testFoldings = []struct {
	name      string
	m         *Matcher
	reference func(haystack, needle string) (start, end int)
}{
	{"full", fullMatcher, fallbackFull},
	{"simple", simpleMatcher, fallbackSimple},
}

// checkIndex compares the searches on one input with the ones in Go, under
// both foldings: where the match starts and where it ends.
func checkIndex(t testing.TB, haystack, needle string) {
	t.Helper()
	for _, folding := range testFoldings {
		start, end := folding.m.IndexString(haystack, needle)
		if wantStart, wantEnd := folding.reference(haystack, needle); start != wantStart || end != wantEnd {
			var window needleWindow
			analyzeNeedle(needle, &window)
			t.Fatalf("IndexString(%q, %q) under the %s folding = %d, %d, want %d, %d (window %+v)",
				haystack, needle, folding.name, start, end, wantStart, wantEnd, window)
		}
	}
}

// checkPattern is checkIndex for a needle that is compiled once and searched
// for in more texts than one, short ones too.
func checkPattern(t testing.TB, needle string, haystacks ...string) {
	t.Helper()
	for _, folding := range testFoldings {
		pattern := folding.m.CompileString(needle)
		for _, haystack := range haystacks {
			start, end := pattern.IndexString(haystack)
			if wantStart, wantEnd := folding.reference(haystack, needle); start != wantStart || end != wantEnd {
				t.Fatalf("the pattern %q in %q under the %s folding = %d, %d, want %d, %d",
					needle, haystack, folding.name, start, end, wantStart, wantEnd)
			}
		}
	}
}

// Every rune that can have a case, with a letter of each script around it so
// that each kernel gets it in its window or next to it: in a haystack of its
// own, against what it folds to, and against the runes at the distances the
// folds of the kernels move a rune by. A rune a fold gets wrong and one an
// alarm does not know are found here.
func TestIndexKernelsEveryRune(t *testing.T) {
	contexts := []string{"b_", "sink", "é", "ą", "я", "λ", "հ", "ế", "ბ"}
	distances := []rune{1, 0x10, 0x20}
	full, simple := fullFold(), simpleFold()

	step := rune(1)
	if testing.Short() {
		step = 7
	}
	for r := rune(0x80); r < 0x10000; r += step {
		// The blocks with letters that have a case, and what is next to them
		switch {
		case r < 0x3000, 0xA640 <= r && r < 0xA800, 0xAB30 <= r && r < 0xABC0, 0xFB00 <= r && r < 0xFB18, 0xFF00 <= r && r < 0xFF60:
		default:
			continue
		}

		others := []rune{r}
		for _, distance := range distances {
			others = append(others, r+distance, r-distance)
		}
		if folded := full.rune(r); folded>>runeBits == 0 {
			others = append(others, rune(folded-1))
		}
		others = append(others, rune(simple.rune(r)-1))

		// At another place in a chunk from one rune to the next
		padding := strings.Repeat("-", minHaystack+int(r)%scanChunk)
		for _, context := range contexts {
			for _, other := range others {
				// Each of the two in the haystack, and the other one in the needle
				checkIndex(t, padding+context+string(r)+context+padding, context+string(other)+context)
				checkIndex(t, padding+context+string(other)+context+padding, context+string(r)+context)
			}
		}
	}
}

// A match right behind a character that is cut off: a lead byte by itself,
// or the first two bytes of a longer character. A fold that takes the byte
// behind a lead byte for a byte of its character changes the match.
func TestIndexKernelsBehindBrokenCharacter(t *testing.T) {
	var broken []string
	for lead := 0xC0; lead <= 0xFF; lead++ {
		broken = append(broken, string([]byte{byte(lead)}))
	}
	if !testing.Short() {
		for lead := 0xE0; lead <= 0xF4; lead++ {
			for second := 0x80; second <= 0xBF; second++ {
				broken = append(broken, string([]byte{byte(lead), byte(second)}))
			}
		}
	}

	padding := strings.Repeat("-", minHaystack)
	for _, script := range testScripts {
		letters := []rune(script)
		// A letter of the script behind the first character of the needle,
		// for the kernel of the script to be the one that looks for it
		letter := string(letters[len(letters)/2])
		for _, first := range append([]rune(testScripts[0]), letters...) {
			needle := string(first) + letter
			for _, start := range broken {
				checkIndex(t, padding+start+needle+padding, needle)
			}
		}
	}
}

// The search under the simple folding looks for its matches among the ones
// of the full folding. That holds if two runes that are equal under the
// simple one are equal under the full one: if a rune and what it folds to
// under the simple one fold to the same under the full one.
func TestSimpleRefinesFull(t *testing.T) {
	full := fullFold()
	for _, mapping := range unicodeSimpleFold {
		if full.rune(rune(mapping.source)) != full.rune(rune(mapping.target)) {
			t.Errorf("%U folds to %U under the simple folding, and to something else under the full one", mapping.source, mapping.target)
		}
	}
}

// Every character that folds to an ASCII letter, or to more runes with one
// among them. The ASCII kernel with an alarm has to know each: by its bytes
// in the alarm, and by the letter in asciiAlarms. Next to a "-" the
// window is the letter and the "-", and the alarm is the one of the letter.
func TestIndexKernelsFoldsToASCII(t *testing.T) {
	characters := 0
	for _, pages := range []*foldPages{fullFold(), simpleFold()} {
		for r := rune(0x80); r <= unicode.MaxRune; r++ {
			var folded []rune
			letters := 0
			for rest := pages.rune(r); rest != 0; rest >>= runeBits {
				folded = append(folded, rune(rest.first()-1))
				if folded[len(folded)-1] < 0x80 {
					letters++
				}
			}
			if letters == 0 {
				continue
			}
			characters++

			// At every place in a chunk
			for shift := range scanChunk {
				padding := strings.Repeat(".", minHaystack+shift)
				for i, letter := range folded {
					if letter >= 0x80 {
						continue
					}
					// The letter with what the character has behind it, and
					// with what it has in front of it
					checkIndex(t, padding+string(r)+"-"+padding, string(folded[i:])+"-")
					checkIndex(t, padding+"-"+string(r)+padding, "-"+string(folded[:i+1]))
				}
			}
		}
	}
	// 19 under the full folding, and the Kelvin sign and the long s under
	// the simple one
	if characters != 21 {
		t.Errorf("%d characters fold to an ASCII letter, and the alarm of the ASCII kernel is for 21", characters)
	}
}

func TestIndexKernels(t *testing.T) {
	tests := []struct {
		name             string
		haystack, needle string
	}{
		{"ASCII", "Hello, WORLD!", "world"},
		{"ASCII miss", "Hello", "planet"},
		{"sharp s expansion", "Straße", "STRASSE"},
		{"inside expansion", "groß", "s"},
		{"ligature", "ofﬁce", "FFI"},
		{"ligature whole", "ofﬁce", "OFFICE"},
		{"Greek sigma", "κόσμος", "ΣΜΟΣ"},
		{"Kelvin", "10\u212a", "k"},
		{"malformed equal", "a\xffb", "\xffB"},
		{"malformed distinct from rune", "\xfc", "ü"},
		{"Western Europe", "àéö", "ÀÉÖ"},
		{"Central Europe", "\u0105\u010d\u0119\u017e", "\u0104\u010c\u0118\u017d"},
		{"Cyrillic", "привет", "ПРИВЕТ"},
		{"Greek", "κόσμος", "ΚΌΣΜΟΣ"},
		{"Armenian", "աբգդ", "ԱԲԳԴ"},
		{"Vietnamese", "ắệơư", "ẮỆƠƯ"},
		{"Georgian", "Sაბგდ", "sაბგდ"},
		{"capital sharp s", "STRAẞE", "strasse"},
		{"long s", "Waſſer", "WASSER"},
		{"n with apostrophe", "ŉ", "\u02bcN"},
		{"needle longer than the text it matches", "ΐ", "\u03b9\u0308\u0301"},
		{"iota subscript", "ᾳ", "ΑΙ"},
		{"capital sharp s and sharp s", "Maße", "MAẞE"},
		{"sharp s and two s", "Masse", "MAßE"},
		{"capital with iota subscript", "ᾈ", "ᾀ"},
		{"two ligatures of s and t", "ﬅ", "ﬆ"},
		{"two iotas with dialytika and tonos", "\u1fd3", "\u0390"},
		{"dotted capital i", "İstanbul", "i\u0307STANBUL"},
		// The characters with an alarm under the full folding alone, in the
		// window of each kernel that has one for them and next to it
		{"sharp s in a Western window", "Maße", "MAßE"},
		{"sharp s at the start of a Western window", "0ß0", "ß0"},
		{"sharp s next to a Central window", "ąßčß", "ĄßČß"},
		{"sharp s next to a Vietnamese window", "ếßệß", "ẾßỆß"},
		{"dotted capital i next to a Central window", "İşçİ", "İŞÇİ"},
		{"ech and yiwn next to an Armenian window", "հայերևհայ", "ՀԱՅԵՐևՀԱՅ"},
		// The ASCII kernel with an alarm: needles the rules for the edges of
		// a window leave with one byte of one, or with none
		{"alarmed ASCII", "Thisisit", "ISIT"},
		{"alarmed ASCII miss", "Thisisit", "ITIS"},
		{"sharp s for an alarmed window", "Ißist", "ISSIST"},
		{"capital sharp s for an alarmed window", "IẞT", "isst"},
		{"inside a ligature for an alarmed window", "ofﬁn", "IN"},
		{"Kelvin for an alarmed window", "in \u212ain", "KIN"},
		{"long s for an alarmed window", "in ſin", "SIN"},
		{"n with apostrophe for an alarmed window", "aŉa", "NA"},
		{"dotted capital i for an alarmed window", "tİ\u0307n", "TI\u0307\u0307N"},
		{"h with line below for an alarmed window", "ẖ", "H\u0331"},
		// A character the alarm is for behind one it is not for, with a
		// window that has a letter of the one alone
		{"Kelvin behind a ligature for an alarmed window", "ﬁ \u212a-", "k-"},
		{"n with apostrophe behind a long s for an alarmed window", "ſ ŉ-", "N-"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			// At every place in the chunks of a kernel, and with every
			// number of bytes behind it up to more than a chunk
			for _, filler := range []string{"!", "é", "я"} {
				for before := 0; before < 70; before++ {
					for after := 0; after < 70; after += 1 + after/8 {
						haystack := strings.Repeat(filler, 130+before) + test.haystack + strings.Repeat(filler, after)
						checkIndex(t, haystack, test.needle)
						checkIndex(t, haystack, test.needle+"\x01")
					}
				}
				// A compiled needle has its kernel on a short haystack too
				for before := 0; before < 40; before++ {
					start := strings.Repeat(filler, before) + test.haystack
					checkPattern(t, test.needle, start, start+filler, start+strings.Repeat(filler, 33))
				}
			}
		})
	}
}

func TestIndexKernelsMatchesFallback(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	specials := []rune(testSpecials)
	rounds := 200000
	if testing.Short() {
		rounds = 20000
	}

	found := 0
	for round := range rounds {
		script := []rune(testScripts[rnd.Intn(len(testScripts))])
		haystack := testText(rnd, script, specials, 70+rnd.Intn(300))
		for len(haystack) < minHaystack {
			haystack += haystack
		}

		var needle string
		if round%3 == 0 {
			needle = testText(rnd, script, specials, 1+rnd.Intn(8))
		} else {
			// A part of the haystack in another case, cut at any byte
			from := rnd.Intn(len(haystack))
			to := min(len(haystack), from+1+rnd.Intn(40))
			needle = haystack[from:to]
			switch rnd.Intn(4) {
			case 0:
				needle = strings.ToUpper(needle)
			case 1:
				needle = strings.ToLower(needle)
			case 2:
				needle = strings.Map(func(r rune) rune {
					if rnd.Intn(2) == 0 {
						return unicode.ToUpper(r)
					}
					return unicode.ToLower(r)
				}, needle)
			}
		}
		if needle == "" {
			continue
		}

		checkIndex(t, haystack, needle)
		// The same needle compiled, in the text, in a short start of it and
		// in what is behind that
		cut := rnd.Intn(len(haystack))
		checkPattern(t, needle, haystack, haystack[:cut], haystack[cut:], haystack[:min(cut, minHaystack-1)])
		if start, _ := fallbackFull(haystack, needle); start >= 0 {
			found++
		}
	}
	t.Logf("%d inputs, the needle is in %d of them", rounds, found)
}

func TestIndexKernelsAllocs(t *testing.T) {
	haystack := strings.Repeat("Съешь же ещё этих мягких французских булок, да выпей чаю. ", 20) + "Straße"
	for _, needle := range []string{"БУЛОК", "strasse", "ЧАЮ. STRASSE", "STRAẞE", "nothing like it", "ist", "in"} {
		full, simple := fullMatcher.CompileString(needle), simpleMatcher.CompileString(needle)
		haystackBytes, needleBytes := []byte(haystack), []byte(needle)
		allocs := testing.AllocsPerRun(100, func() {
			fullMatcher.IndexString(haystack, needle)
			simpleMatcher.IndexString(haystack, needle)
			fullMatcher.Index(haystackBytes, needleBytes)
			full.IndexString(haystack)
			simple.Index(haystackBytes)
			fullMatcher.EqualString(haystack, needle)
			simpleMatcher.Equal(needleBytes, needleBytes)
		})
		if allocs != 0 {
			t.Errorf("the searches with the needle %q allocate %v times", needle, allocs)
		}
	}
}

func BenchmarkAnalyzeNeedle(b *testing.B) {
	for _, needle := range []string{"fINDmE42", "ПРИВЕТ", "TIẾNG", "a needle that is quite a bit longer than the window"} {
		b.Run(needle, func(b *testing.B) {
			var window needleWindow
			for range b.N {
				analyzeNeedle(needle, &window)
			}
		})
	}
}

func FuzzIndexKernels(f *testing.F) {
	f.Add("0123456789ABCDEF needle", "NEEDLE", uint8(0))
	f.Add("Straße und Waſſer", "strasse", uint8(3))
	f.Add("ofﬁce", "FFI", uint8(40))
	f.Add("κόσμος ΐ", "ΚΌΣΜΟΣ \u03b9\u0308\u0301", uint8(9))
	f.Add("привет", "ПРИВЕТ", uint8(31))
	f.Add("a\xffb\xe2\x84", "\xffB", uint8(1))
	f.Add("0000000000000", "ß0", uint8(253))
	f.Add("\xc5", "10Ở", uint8(0))
	f.Add("in the Straße, İstanbul ofﬁce", "IN", uint8(5))
	f.Add("Maß ist", "MASS IST", uint8(27))

	// Needles without a case
	f.Add("\u0645\u062f\u0631\u0633\u0629 \u062c\u062f\u064a\u062f\u0629", "\u062c\u062f\u064a\u062f", uint8(7))
	f.Add("\u0928\u092e\u0938\u094d\u0924\u0947 \u0926\u0941\u0928\u093f\u092f\u093e", "\u0926\u0941\u0928\u093f", uint8(40))
	f.Add("2024-01-31 12:00", "01-31", uint8(63))

	f.Fuzz(func(t *testing.T, text, needle string, before uint8) {
		if needle == "" {
			return
		}
		// Long enough for the kernels, and the text at any place in a chunk
		haystack := strings.Repeat("é", int(before)) + text
		for len(haystack) < minHaystack+int(before) {
			haystack += " " + text
		}
		checkIndex(t, haystack, needle)
		checkIndex(t, haystack+needle, strings.ToUpper(needle))
		// Compiled, the needle has its kernel on the text by itself too
		checkPattern(t, needle, text, haystack, text+needle)
	})
}

// The search by the hash starts at a character, wherever the kernel was: a
// needle of bytes that are no character is not in the bytes of one.
func TestIndexHashedStart(t *testing.T) {
	p := fullMatcher.CompileString("\x80\x80")
	characters := strings.Repeat("\U00010000", 8)
	haystack := characters + "\x80\x80"
	for position := range len(characters) + 1 {
		if start, end := p.indexHashed(haystack, position); start != len(characters) || end != len(haystack) {
			t.Errorf("indexHashed from %d on = %d, %d, want %d, %d", position, start, end, len(characters), len(haystack))
		}
	}
}

// The start of the character a byte is in, with bytes that are in none.
func TestCharStart(t *testing.T) {
	for _, test := range []struct {
		text string
		want []int
	}{
		{"aé€\U00010000z", []int{0, 1, 1, 3, 3, 3, 6, 6, 6, 6, 10, 11}},
		// A byte behind a character, and bytes with no first one in front
		{"\U00010000\x80\x80", []int{0, 0, 0, 0, 4, 5, 6}},
		{"\x80\x80\x80\x80\x80", []int{0, 1, 2, 3, 4, 5}},
		// A character that is cut off is bytes of their own
		{"\xe2\x82a\xf0\x90\x80", []int{0, 1, 2, 3, 4, 5, 6}},
		{"é\x80\xc3", []int{0, 0, 2, 3, 4}},
	} {
		for at, want := range test.want {
			if got := charStart(test.text, at); got != want {
				t.Errorf("charStart(%q, %d) = %d, want %d", test.text, at, got, want)
			}
		}
	}
}

// foldedText is what a text folds to, one rune at a time, with where the
// character of each rune starts in the text and where it ends.
type foldedText struct {
	runes        []foldedRunes
	starts, ends []int
}

func foldText(fold *foldPages, text string) (folded foldedText) {
	for at := 0; at < len(text); {
		runes, size := fold.first(text[at:])
		for ; runes != 0; runes >>= runeBits {
			folded.runes = append(folded.runes, runes.first())
			folded.starts = append(folded.starts, at)
			folded.ends = append(folded.ends, at+size)
		}
		at += size
	}
	return folded
}

// matchForward and matchBackward compare most characters without the runes
// they fold to. Against a comparison of the runes alone: every two characters
// of a set that has the ones they tell apart, in needles and texts of two of
// them, so that each is in front of and behind one that is compared the
// other way.
func TestMatchEveryPair(t *testing.T) {
	characters := []string{
		"a", "A", "b", "k", "\u212a", "s", "\u017f", "ss", "\u00df", "\u1e9e", " ",
		"\u00e9", "\u00c9", "\u0434", "\u0414", "\u0441", "\u0421", "\u1c83",
		"\u03c3", "\u03c2", "\u03a3", "\u00b5", "\u03bc", "\u01c6", "\u01c5", "\u01c4",
		"i", "\u0130", "\u0131", "fi", "\ufb01", "\u10d0", "\u1c90", "\U0001f600",
		// Bytes that are no character: a lead byte alone, a second byte alone,
		// two bytes for an 'a' and for an 'A', which have one, and no byte of
		// UTF-8
		"\xc3", "\xa9", "\xc1\xa1", "\xc1\x81", "\xff",
	}
	var texts []string
	for _, first := range characters {
		texts = append(texts, first)
		for _, second := range characters {
			texts = append(texts, first+second)
		}
	}

	for _, fold := range []*foldPages{fullFold(), simpleFold()} {
		folded := make([]foldedText, len(texts))
		for i, text := range texts {
			folded[i] = foldText(fold, text)
		}

		for i, needle := range texts {
			want := folded[i].runes
			for j, text := range texts {
				have := folded[j]

				// Forward: the runes of the needle in front of the ones of the
				// text, up to the end of the character the last one is of
				equal := 0
				for equal < len(want) && equal < len(have.runes) && want[equal] == have.runes[equal] {
					equal++
				}
				length, ok := len(text), equal == len(want)
				if equal < len(have.runes) {
					length = have.ends[equal]
				}
				if ok {
					length = 0
					if equal != 0 {
						length = have.ends[equal-1]
					}
				}
				if got, gotOK := matchForward(fold, needle, text, 0); got != length || gotOK != ok {
					t.Fatalf("matchForward(%q, %q) = %d, %v, want %d, %v", needle, text, got, gotOK, length, ok)
				}

				// Backward: the same from the ends
				equal = 0
				for equal < len(want) && equal < len(have.runes) && want[len(want)-1-equal] == have.runes[len(have.runes)-1-equal] {
					equal++
				}
				length, ok = len(text), equal == len(want)
				if equal < len(have.runes) {
					length = len(text) - have.starts[len(have.runes)-1-equal]
				}
				if ok {
					length = 0
					if equal != 0 {
						length = len(text) - have.starts[len(have.runes)-equal]
					}
				}
				if got, gotOK := matchBackward(fold, needle, text, 0); got != length || gotOK != ok {
					t.Fatalf("matchBackward(%q, %q) = %d, %v, want %d, %v", needle, text, got, gotOK, length, ok)
				}
			}
		}
	}
}
