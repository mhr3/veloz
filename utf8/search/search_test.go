package search

import (
	"math/rand"
	"strings"
	"sync"
	"testing"
	"unicode"
	stdutf8 "unicode/utf8"

	"golang.org/x/text/language"
	xsearch "golang.org/x/text/search"
)

// The matchers of no folding and of the two foldings.
var (
	exactMatcher  = New()
	fullMatcher   = New(IgnoreCase)
	simpleMatcher = New(SimpleFold)
)

// indexFull returns where the first match under the full folding starts.
func indexFull(haystack, needle string) int {
	start, _ := fullMatcher.IndexString(haystack, needle)
	return start
}

// indexSimple is indexFull for the simple folding.
func indexSimple(haystack, needle string) int {
	start, _ := simpleMatcher.IndexString(haystack, needle)
	return start
}

func indexFullBytes(haystack, needle string) int {
	start, _ := fullMatcher.Index([]byte(haystack), []byte(needle))
	return start
}

func indexSimpleBytes(haystack, needle string) int {
	start, _ := simpleMatcher.Index([]byte(haystack), []byte(needle))
	return start
}

// The characters of each script a kernel folds, and the ones that are not
// what they seem: they fold to more runes than one, or to a rune of another
// length. The ASCII letters by themselves that one of those folds to are for
// the ASCII kernel with an alarm.
var testScripts = []string{
	"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_; ",
	"afhijklnstwyAFHIJKLNSTWY ",
	"ÀÁÂÃÄÆÇÈÉÊËÌÍÎÏÐÑÒÓÔÕÖØÙÚÛÜÝÞàáâãäæçèéêëìíîïðñòóôõöøùúûüýþÿ",
	"ĄĆČĐĘŁŃŐŘŚŠŤŹŻŽąćčđęłńőřśšťźżžĀāĒēĪīŌōŪūŊŋ",
	"АБВГДЕЖЗИЙКЛМНОПРСТУФХЦЧШЩЫЭЮЯабвгдежзийклмнопрстуфхцчшщыэюяЁёЂђЄєІіЇїҐґ",
	"ΑΒΓΔΕΖΗΘΙΚΛΜΝΞΟΠΡΣΤΥΦΧΨΩαβγδεζηθικλμνξοπρστυφχψωςάέήίόύώΆΈΉΊΌΎΏ",
	"ԱԲԳԴԵԶԷԸԹԺԻԼԽԾԿՀՁՂՃՄՅՆՇՈՉՊՋՌՍՎՏՐՑՒՓՔՕՖաբգդեզէըթժիլխծկհձղճմյնշոչպջռսվտրցւփքօֆ",
	"ĂÂĐÊÔƠƯẢÃẠẮẰẲẴẶẤẦẨẪẬẺẼẸẾỀỂỄỆỈĨỊỎỌỐỒỔỖỘỚỜỞỠỢỦŨỤỨỪỬỮỰỲỶỸỴăâđêôơưảãạắằẳẵặấầẩẫậẻẽẹếềểễệỉĩịỏọốồổỗộớờởỡợủũụứừửữựỳỷỹỵ",
	"აბგდევზთიკლმნოპჟრსტუფქღყშჩცძწჭხჯჰᲐᲑᲒᲓᲔႠႡႢႣႤⴀⴁⴂⴃⴄ",
}

const testSpecials = "ßẞŉǰİıſ\u212a\u212bﬀﬁﬂﬃﬄﬅﬆΐΰẖẗẘẙẚևﬓﬔﬕﬖﬗµŸſſssSSfiFFIstST" +
	"ᾳᾼᾈῼῳ΅ͅΙιͺĿŀǅǆǄǈǉǇΆἈἀᾀᾈ\u0345\u0307\u030c\u0331\u02be\u02bc" +
	// With another fold under the simple folding, or one of another length
	"\u1fd3\u1fe3\u2126\u023a\u2c65\u023e\u2c66ωåk"

// testText returns text of a script, with some ASCII, special characters and
// bytes that are no character in it.
func testText(rnd *rand.Rand, script []rune, specials []rune, runes int) string {
	var b strings.Builder
	for range runes {
		switch n := rnd.Intn(40); {
		case n == 0:
			b.WriteRune(specials[rnd.Intn(len(specials))])
		case n == 1:
			// A byte that is no character
			b.WriteByte(byte(0x80 + rnd.Intn(0x80)))
		case n < 8:
			b.WriteByte("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789 "[rnd.Intn(63)])
		default:
			b.WriteRune(script[rnd.Intn(len(script))])
		}
	}
	return b.String()
}

// checkMatch checks what all the forms of a search return: with the pattern
// as it is and compiled, in a string and in bytes.
func checkMatch(t *testing.T, m *Matcher, haystack, needle string, wantStart, wantEnd int) {
	t.Helper()
	check := func(form string, start, end int) {
		t.Helper()
		if start != wantStart || end != wantEnd {
			t.Errorf("%s of %q in %q = %d, %d, want %d, %d", form, needle, haystack, start, end, wantStart, wantEnd)
		}
	}

	start, end := m.IndexString(haystack, needle)
	check("Matcher.IndexString", start, end)
	start, end = m.Index([]byte(haystack), []byte(needle))
	check("Matcher.Index", start, end)
	start, end = m.CompileString(needle).IndexString(haystack)
	check("Pattern.IndexString", start, end)
	start, end = m.Compile([]byte(needle)).Index([]byte(haystack))
	check("Pattern.Index", start, end)
}

func TestIndex(t *testing.T) {
	type match struct{ start, end int }
	none := match{-1, -1}

	tests := []struct {
		name                string
		haystack, needle    string
		full, simple, exact match
	}{
		{"empty", "anything", "", match{0, 0}, match{0, 0}, match{0, 0}},
		{"empty haystack", "", "a", none, none, none},
		{"as it is", "Hello, WORLD!", "WORLD", match{7, 12}, match{7, 12}, match{7, 12}},
		{"ASCII", "Hello, WORLD!", "world", match{7, 12}, match{7, 12}, none},
		{"ASCII miss", "Hello", "planet", none, none, none},
		{"ASCII vector block", "0123456789abcdef0123456789ABCDEFindMe", "findme", match{31, 37}, match{31, 37}, none},
		{"sharp s expansion", "Die Straße", "STRASSE", match{4, 11}, none, none},
		{"capital sharp s", "Die Straße", "STRAẞE", match{4, 11}, match{4, 11}, none},
		{"inside expansion", "groß", "s", match{3, 5}, none, none},
		{"ligature", "ofﬁce", "FFI", match{1, 5}, none, none},
		{"inside ligature", "ofﬁce", "I", match{2, 5}, none, none},
		{"shorter than the needle", "ofﬁce", "FFICE", match{1, 7}, none, none},
		{"dotted capital i", "İstanbul", "i\u0307STANBUL", match{0, 9}, none, none},
		{"Greek sigma", "κόσμος", "ΣΜΟΣ", match{4, 12}, match{4, 12}, none},
		{"Kelvin", "10\u212a", "k", match{2, 5}, match{2, 5}, none},
		{"malformed equal", "a\xffb", "\xffB", match{1, 3}, match{1, 3}, none},
		{"malformed distinct from rune", "\xfc", "ü", none, none, none},
		{"not normalized", "caf\u00e9", "cafe\u0301", none, none, none},
		// A needle that is not valid UTF-8: a byte of it is not equal to a
		// byte inside a character
		{"stray byte inside a character", "\u00e9", "\xa9", none, none, none},
		{"lead byte of a character", "a\u00e9", "\xc3", none, none, none},
		{"stray byte behind a character with it", "\u00e9\xa9", "\xa9", match{2, 3}, match{2, 3}, match{2, 3}},
		{"stray byte by itself", "a\xa9b", "\xa9", match{1, 2}, match{1, 2}, match{1, 2}},
		{"cut-off character inside a whole one", "\u4e2d", "\xe4\xb8", none, none, none},
		{"cut-off character", "x\xe4\xb8", "\xe4\xb8", match{1, 3}, match{1, 3}, match{1, 3}},
		{"letter and lead byte of a character", "a\u00e9", "a\xc3", none, none, none},
		{"letter and stray byte", "a\xc3b", "A\xc3", match{0, 2}, match{0, 2}, none},
		{"last byte of a character of four", "\U0001f600", "\x80", none, none, none},
		{"first bytes of a character of four", "\U0001f600", "\xf0\x9f\x98", none, none, none},
		{"stray byte behind a character of four", "\U0001f600\x80", "\x80", match{4, 5}, match{4, 5}, match{4, 5}},
	}

	// In a haystack by itself, and behind enough of one for the kernels
	padding := strings.Repeat(".", minHaystack+22)
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			for _, folding := range []struct {
				m    *Matcher
				want match
			}{{fullMatcher, test.full}, {simpleMatcher, test.simple}, {exactMatcher, test.exact}} {
				checkMatch(t, folding.m, test.haystack, test.needle, folding.want.start, folding.want.end)
				want := folding.want
				if want != none && test.needle != "" {
					want = match{want.start + len(padding), want.end + len(padding)}
				}
				checkMatch(t, folding.m, padding+test.haystack, test.needle, want.start, want.end)
			}
		})
	}
}

func TestNewOptions(t *testing.T) {
	tests := []struct {
		name                 string
		m                    *Matcher
		ignoresCase, expands bool
	}{
		{"none", New(), false, false},
		{"IgnoreCase", New(IgnoreCase), true, true},
		{"SimpleFold", New(SimpleFold), true, false},
		{"IgnoreCase, SimpleFold", New(IgnoreCase, SimpleFold), true, false},
		{"SimpleFold, IgnoreCase", New(SimpleFold, IgnoreCase), true, false},
	}
	for _, test := range tests {
		if got := test.m.EqualString("a", "A"); got != test.ignoresCase {
			t.Errorf("New(%s): \"a\" is equal to \"A\": %v, want %v", test.name, got, test.ignoresCase)
		}
		if got := test.m.EqualString("ß", "ss"); got != test.expands {
			t.Errorf("New(%s): \"ß\" is equal to \"ss\": %v, want %v", test.name, got, test.expands)
		}
	}
}

func TestEqual(t *testing.T) {
	tests := []struct {
		a, b                string
		full, simple, exact bool
	}{
		{"", "", true, true, true},
		{"abc", "abc", true, true, true},
		{"abc", "ABC", true, true, false},
		{"abc", "abcd", false, false, false},
		{"abc", "", false, false, false},
		{"Straße", "STRASSE", true, false, false},
		{"Straße", "STRAẞE", true, true, false},
		{"ß", "s", false, false, false},
		{"ss", "ß", true, false, false},
		{"sß", "ßs", true, false, false},
		{"ofﬁce", "OFFICE", true, false, false},
		{"ﬃ", "fﬁ", true, false, false},
		{"İ", "i\u0307", true, false, false},
		{"κόσμος", "ΚΌΣΜΟΣ", true, true, false},
		{"\u212a", "k", true, true, false},
		{"a\xff", "A\xff", true, true, false},
		{"\xfc", "ü", false, false, false},
		{"\xc3", "\xc3\xa9", false, false, false},
		{"\u00e9", "e\u0301", false, false, false},
	}
	for _, test := range tests {
		for _, folding := range []struct {
			name string
			m    *Matcher
			want bool
		}{{"full", fullMatcher, test.full}, {"simple", simpleMatcher, test.simple}, {"no", exactMatcher, test.exact}} {
			// Either way around, as strings and as bytes
			for _, pair := range [][2]string{{test.a, test.b}, {test.b, test.a}} {
				if got := folding.m.EqualString(pair[0], pair[1]); got != folding.want {
					t.Errorf("EqualString(%q, %q) under the %s folding = %v, want %v", pair[0], pair[1], folding.name, got, folding.want)
				}
				if got := folding.m.Equal([]byte(pair[0]), []byte(pair[1])); got != folding.want {
					t.Errorf("Equal(%q, %q) under the %s folding = %v, want %v", pair[0], pair[1], folding.name, got, folding.want)
				}
			}
		}
	}
}

// foldedFull returns the runes a text folds to under the full folding, as the
// search in Go alone has them.
func foldedFull(text string) []uint32 {
	var folded []uint32
	for iterator := newFallbackIterator(text); ; {
		value, _, _, ok := iterator.next()
		if !ok {
			return folded
		}
		folded = append(folded, value)
	}
}

// foldedSimple is foldedFull for the simple folding.
func foldedSimple(text string) []uint32 {
	var folded []uint32
	for len(text) != 0 {
		value, size := simpleFoldDecode(text)
		folded = append(folded, value)
		text = text[size:]
	}
	return folded
}

// Two texts are equal if they fold to the same runes. The texts are random
// ones of all scripts, each with one made of it: in another case, with what
// its characters fold to in place of them, cut short, or with a character
// that is another one.
func TestEqualMatchesFolded(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	specials := []rune(testSpecials)
	rounds := 200000
	if testing.Short() {
		rounds = 20000
	}

	equal := 0
	for range rounds {
		script := []rune(testScripts[rnd.Intn(len(testScripts))])
		a := testText(rnd, script, specials, rnd.Intn(24))

		var other strings.Builder
		for i, r := range a {
			if r == stdutf8.RuneError {
				other.WriteByte(a[i])
				continue
			}
			switch rnd.Intn(8) {
			case 0:
				other.WriteRune(unicode.ToUpper(r))
			case 1:
				other.WriteRune(unicode.ToLower(r))
			case 2:
				for _, folded := range foldedFull(string(r)) {
					other.WriteRune(rune(folded))
				}
			case 3:
				other.WriteRune(rune(foldedSimple(string(r))[0]))
			default:
				other.WriteRune(r)
			}
		}
		b := other.String()
		switch rnd.Intn(12) {
		case 0:
			b = b[:rnd.Intn(len(b)+1)]
		case 1:
			b += string(script[rnd.Intn(len(script))])
		case 2:
			b = testText(rnd, script, specials, rnd.Intn(24))
		}

		wantFull := slicesEqual(foldedFull(a), foldedFull(b))
		wantSimple := slicesEqual(foldedSimple(a), foldedSimple(b))
		for _, pair := range [][2]string{{a, b}, {b, a}} {
			if got := fullMatcher.EqualString(pair[0], pair[1]); got != wantFull {
				t.Fatalf("EqualString(%q, %q) under the full folding = %v, want %v", pair[0], pair[1], got, wantFull)
			}
			if got := simpleMatcher.EqualString(pair[0], pair[1]); got != wantSimple {
				t.Fatalf("EqualString(%q, %q) under the simple folding = %v, want %v", pair[0], pair[1], got, wantSimple)
			}
			if got := exactMatcher.EqualString(pair[0], pair[1]); got != (a == b) {
				t.Fatalf("EqualString(%q, %q) under no folding = %v, want %v", pair[0], pair[1], got, a == b)
			}
		}
		// The simple folding is the one of the standard library, while it
		// is of the same Unicode
		if unicode.Version == UnicodeVersion && stdutf8.ValidString(a) && stdutf8.ValidString(b) {
			if want := strings.EqualFold(a, b); wantSimple != want {
				t.Fatalf("%q and %q are equal under the simple folding: %v, and strings.EqualFold has %v", a, b, wantSimple, want)
			}
		}
		if wantFull {
			equal++
		}
	}
	t.Logf("%d pairs, %d of them equal under the full folding", rounds, equal)
}

func slicesEqual(a, b []uint32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A compiled pattern is searched for in many texts, from many goroutines.
func TestPatternConcurrent(t *testing.T) {
	texts := []string{
		"Die Straße",
		strings.Repeat("Die Gasse und der Weg. ", 20) + "Die Straße",
		strings.Repeat("Съешь же ещё этих мягких французских булок. ", 9) + "STRASSE",
		strings.Repeat("no such thing here ", 30),
	}
	for _, m := range []*Matcher{exactMatcher, fullMatcher, simpleMatcher} {
		for _, needle := range []string{"STRASSE", "straße", "булок", "in", "thing here no"} {
			pattern := m.CompileString(needle)
			var wait sync.WaitGroup
			for range 8 {
				wait.Add(1)
				go func() {
					defer wait.Done()
					for range 50 {
						for _, text := range texts {
							wantStart, wantEnd := m.IndexString(text, needle)
							if start, end := pattern.IndexString(text); start != wantStart || end != wantEnd {
								t.Errorf("the pattern %q in %q = %d, %d, want %d, %d", needle, text, start, end, wantStart, wantEnd)
								return
							}
						}
					}
				}()
			}
			wait.Wait()
		}
	}
}

// testRune is a rune of a text as a search has it, with the bytes of its
// character.
type testRune struct {
	value      uint32
	start, end int
}

// testRunes returns the runes of a text for a matcher: as they are, or what
// they fold to. A byte that is no character is a rune of its own.
func testRunes(text string, m *Matcher) []testRune {
	var runes []testRune
	if m == fullMatcher {
		for iterator := newFallbackIterator(text); ; {
			value, start, _, ok := iterator.next()
			if !ok {
				return runes
			}
			runes = append(runes, testRune{value, start, iterator.offset})
		}
	}
	for at := 0; at < len(text); {
		value, size := simpleFoldDecode(text[at:])
		if r, _ := stdutf8.DecodeRuneInString(text[at:]); m == exactMatcher && (r != stdutf8.RuneError || size != 1) {
			value = uint32(r)
		}
		runes = append(runes, testRune{value, at, at + size})
		at += size
	}
	return runes
}

// naiveIndex is the search at its plainest: the runes of the needle at every
// place among the runes of the haystack.
func naiveIndex(haystack, needle string, m *Matcher) (start, end int) {
	if needle == "" {
		return 0, 0
	}
	text, want := testRunes(haystack, m), testRunes(needle, m)
	for i := 0; i+len(want) <= len(text); i++ {
		same := 0
		for same < len(want) && text[i+same].value == want[same].value {
			same++
		}
		if same == len(want) {
			return text[i].start, text[i+len(want)-1].end
		}
	}
	return -1, -1
}

// Needles that are not valid UTF-8, in texts with bytes that are no
// character: a part of the text cut at any byte, a stray byte, a part with
// one in front of it or behind it. A byte of a needle that starts no
// character is equal to such a byte of the text, and to none inside a
// character.
func TestIndexMalformedNeedles(t *testing.T) {
	rnd := rand.New(rand.NewSource(3))
	// With characters of four bytes, with a case and without one
	specials := []rune(testSpecials + "\U0001f600\U00010400\U00010428")
	rounds := 100000
	if testing.Short() {
		rounds = 10000
	}

	malformed, found := 0, 0
	for range rounds {
		script := []rune(testScripts[rnd.Intn(len(testScripts))])
		haystack := testText(rnd, script, specials, 4+rnd.Intn(120))

		from := rnd.Intn(len(haystack))
		needle := haystack[from:min(len(haystack), from+1+rnd.Intn(12))]
		stray := string([]byte{byte(0x80 + rnd.Intn(0x80))})
		switch rnd.Intn(6) {
		case 0:
			needle = stray
		case 1:
			needle = stray + needle
		case 2:
			needle += stray
		case 3:
			needle = strings.ToUpper(needle)
		}
		if !stdutf8.ValidString(needle) {
			malformed++
		}

		for _, folding := range []struct {
			name string
			m    *Matcher
		}{{"no", exactMatcher}, {"full", fullMatcher}, {"simple", simpleMatcher}} {
			wantStart, wantEnd := naiveIndex(haystack, needle, folding.m)
			if start, end := folding.m.IndexString(haystack, needle); start != wantStart || end != wantEnd {
				t.Fatalf("IndexString(%q, %q) under %s folding = %d, %d, want %d, %d", haystack, needle, folding.name, start, end, wantStart, wantEnd)
			}
			if start, end := folding.m.CompileString(needle).IndexString(haystack); start != wantStart || end != wantEnd {
				t.Fatalf("the pattern %q in %q under %s folding = %d, %d, want %d, %d", needle, haystack, folding.name, start, end, wantStart, wantEnd)
			}
			if wantStart >= 0 {
				found++
			}
		}
	}
	t.Logf("%d needles, %d of them not valid UTF-8, %d matches", rounds, malformed, found)
}

// caselessScripts returns the runes of scripts without a case, where a needle
// is in a text byte for byte: Arabic, Devanagari, Hebrew, Han, emoji of four
// bytes, and ASCII without a letter.
func caselessScripts() [][]rune {
	var scripts [][]rune
	for _, block := range [][2]rune{{0x0627, 0x064A}, {0x0905, 0x094D}, {0x05D0, 0x05EA}, {0x4E00, 0x4E40}, {0x1F600, 0x1F620}, {'!', '@'}} {
		var script []rune
		for r := block[0]; r <= block[1]; r++ {
			script = append(script, r)
		}
		scripts = append(scripts, script)
	}
	return scripts
}

// Needles without a case, which have a kernel of their own: in texts of any
// length, a part of the text, a part with another character in it, and one
// the text ends inside of. They are where strings.Index has them.
func TestIndexCaseless(t *testing.T) {
	rnd := rand.New(rand.NewSource(11))
	scripts := caselessScripts()
	matchers := []*Matcher{fullMatcher, simpleMatcher}
	rounds := 20000
	if testing.Short() {
		rounds = 2000
	}

	check := func(haystack, needle string) bool {
		t.Helper()
		if !isFoldInvariant(needle) {
			t.Fatalf("the needle %q has a case", needle)
		}
		wantStart, wantEnd := foundAt(strings.Index(haystack, needle), len(needle))
		for _, m := range matchers {
			checkMatch(t, m, haystack, needle, wantStart, wantEnd)
		}
		if t.Failed() {
			t.FailNow()
		}
		return wantStart >= 0
	}

	found := 0
	for range rounds {
		script := scripts[rnd.Intn(len(scripts))]
		// Short texts, ones the kernel has a step or two in, and longer ones
		runes := make([]rune, rnd.Intn(4)*rnd.Intn(60)+rnd.Intn(8))
		for i := range runes {
			runes[i] = script[rnd.Intn(len(script))]
			if rnd.Intn(6) == 0 {
				runes[i] = ' '
			}
		}
		haystack := string(runes)

		from := rnd.Intn(len(runes) + 1)
		part := append([]rune(nil), runes[from:min(len(runes), from+1+rnd.Intn(14))]...)
		switch other := script[rnd.Intn(len(script))]; rnd.Intn(4) {
		case 0:
			if len(part) > 0 {
				part[rnd.Intn(len(part))] = other
			}
		case 1:
			part = append(append([]rune(nil), runes[from:]...), other)
		}
		if needle := string(part); needle != "" && check(haystack, needle) {
			found++
		}
	}

	// The bytes of the needle all over the text, and the needle at its end,
	// cut off at its end, or nowhere
	for _, periodic := range []struct{ body, needle string }{
		{"\u0627", strings.Repeat("\u0627", 20) + "\u0628"},
		{"\u0915\u093e", strings.Repeat("\u0915\u093e", 12) + "\u0916"},
		{"12", strings.Repeat("12", 30) + "3"},
	} {
		body := strings.Repeat(periodic.body, 3000/len(periodic.body))
		check(body, periodic.needle)
		check(body+periodic.needle, periodic.needle)
		check(body+periodic.needle[:len(periodic.needle)-1], periodic.needle)
	}

	// Every text of ten of two digits with every needle of three to six: a
	// place that has the three bytes without the needle can be next to one
	// that has the needle
	digits := func(bits, length int) string {
		text := make([]byte, length)
		for i := range text {
			text[i] = '1' + byte(bits>>i&1)
		}
		return string(text)
	}
	padding := strings.Repeat("-", 100)
	for text := range 1 << 10 {
		haystack := padding[:70] + digits(text, 10) + padding
		for length := 3; length <= 6; length++ {
			for needle := range 1 << length {
				check(haystack, digits(needle, length))
			}
		}
	}
	t.Logf("%d needles, %d of them in their text", rounds, found)
}

func FuzzIndex(f *testing.F) {
	// x/text/search uses Unicode 6.2 collation tables. Keep the generated
	// strings to long-established letters for which IgnoreCase has the same
	// full-folding semantics as indexFull, while still covering every SIMD
	// script classifier.
	alphabets := []string{
		"abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_;",
		"ÀÁÂÃÄÆÇÈÉÊËÌÍÎÏÐÑÒÓÔÕÖØÙÚÛÜÝÞàáâãäæçèéêëìíîïðñòóôõöøùúûüýþ",
		"ĄĆČĐĘŁŃŐŘŚŠŤŹŻŽąćčđęłńőřśšťźżž",
		"АБВГДЕЖЗИЙКЛМНОПРСТУФХЦЧШЩЫЭЮЯабвгдежзийклмнопрстуфхцчшщыэюя",
		"ΑΒΓΔΕΖΗΘΙΚΛΜΝΞΟΠΡΣΤΥΦΧΨΩαβγδεζηθικλμνξοπρστυφχψω",
		"ԱԲԳԴԵԶԷԸԹԺԻԼԽԾԿՀՁՂՃՄՅՆՇՈՉՊՋՌՍՎՏՐՑՒՓՔՕՖաբգդեզէըթժիլխծկհձղճմյնշոչպջռսվտրցւփքօֆ",
		"ĂÂĐÊÔƠƯÁÀẢÃẠẮẰẲẴẶẤẦẨẪẬÉÈẺẼẸẾỀỂỄỆÍÌỈĨỊÓÒỎÕỌỐỒỔỖỘỚỜỞỠỢÚÙỦŨỤỨỪỬỮỰÝỲỶỸỴăâđêôơưáàảãạắằẳẵặấầẩẫậéèẻẽẹếềểễệíìỉĩịóòỏõọốồổỗộớờởỡợúùủũụứừửữựýỳỷỹỵ",
		"აბგდევზთიკლმნოპჟრსტუფქღყშჩცძწჭხჯჰ",
	}

	seeds := []struct {
		script, control  byte
		haystack, needle string
	}{
		{0, 0, strings.Repeat("0123456789ABCDEF", 12) + "needle", "NEEDLE"},
		{1, 1, strings.Repeat("àéîöü", 28), "GARÇON"},
		{2, 2, strings.Repeat("ąćęłń", 28) + "żółw", "ŻÓŁW"},
		{3, 3, strings.Repeat("абвгде", 24), "ПРИВЕТ"},
		{4, 4, strings.Repeat("αβγδεζ", 24) + "κόσμος", "ΚΌΣΜΟΣ"},
		{5, 5, strings.Repeat("աբգդեզ", 24), "ՀԱՅԵՐ"},
		{6, 6, strings.Repeat("ắằẳẵặ", 24) + "tiếng", "TIẾNG"},
		{7, 7, strings.Repeat("აბგდევ", 24), "ქართული"},
	}
	for _, seed := range seeds {
		f.Add(seed.script, seed.control, []byte(seed.haystack), []byte(seed.needle))
	}

	reference := xsearch.New(language.Und, xsearch.IgnoreCase)
	f.Fuzz(func(t *testing.T, script, control byte, haystackData, needleData []byte) {
		alphabet := []rune(alphabets[int(script)%len(alphabets)])
		haystack := mapBytesToAlphabet(haystackData, alphabet, 512)
		needle := mapBytesToAlphabet(needleData, alphabet, 32)
		if needle == "" {
			needle = string(alphabet[int(script)%len(alphabet)])
		}
		const fuzzMinHaystackBytes = 192
		for len(haystack) < fuzzMinHaystackBytes {
			haystack += haystack
			if haystack == "" {
				haystack = strings.Repeat(string(alphabet[0]), fuzzMinHaystackBytes)
			}
		}
		if control&1 != 0 {
			haystackRunes := []rune(haystack)
			match := []rune(needle)
			if int(script)%len(alphabets) != len(alphabets)-1 {
				for i, r := range match {
					if (int(control)+i)&2 == 0 {
						match[i] = unicode.ToLower(r)
					} else {
						match[i] = unicode.ToUpper(r)
					}
				}
			}
			at := int(control>>1) % (len(haystackRunes) + 1)
			haystackRunes = append(haystackRunes, make([]rune, len(match))...)
			copy(haystackRunes[at+len(match):], haystackRunes[at:])
			copy(haystackRunes[at:], match)
			haystack = string(haystackRunes)
		}

		wantStart, wantEnd := reference.IndexString(haystack, needle)
		if start, end := fallbackFull(haystack, needle); start != wantStart || end != wantEnd {
			t.Fatalf("fallbackFull(%q, %q) = %d, %d, x/text/search = %d, %d", haystack, needle, start, end, wantStart, wantEnd)
		}
		if start, end := fullMatcher.IndexString(haystack, needle); start != wantStart || end != wantEnd {
			t.Fatalf("IndexString(%q, %q) = %d, %d, x/text/search = %d, %d", haystack, needle, start, end, wantStart, wantEnd)
		}
	})
}

func mapBytesToAlphabet(data []byte, alphabet []rune, limit int) string {
	if len(data) > limit {
		data = data[:limit]
	}
	var b strings.Builder
	for _, value := range data {
		b.WriteRune(alphabet[int(value)%len(alphabet)])
	}
	return b.String()
}
