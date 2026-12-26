package search

import (
	"math/rand"
	"strings"
	"testing"
	"time"
)

// The search by the hash of the needle against the plainest one, under both
// foldings: texts of all scripts with characters that fold to more runes
// than one and bytes that are no character, and texts that are one thing
// over and over. The needles are parts of them, as they are and in another
// case, with another end, and texts of their own. The searches in Go alone
// have the same to find.
func TestIndexRabinKarp(t *testing.T) {
	rnd := rand.New(rand.NewSource(11))
	specials := []rune(testSpecials)
	units := []string{"bc", "sk", "ß", "ss", "бв", "ﬁ", "İi", "é\x80", "\xf0\x90\x80\x80\x80", "ǆ", "aB\u212a"}
	foldings := []struct {
		m         *Matcher
		fold      *foldPages
		reference func(haystack, needle string) (start, end int)
	}{
		{fullMatcher, fullFold(), fallbackFull},
		{simpleMatcher, simpleFold(), fallbackSimple},
	}

	rounds := 20000
	if testing.Short() {
		rounds = 2000
	}
	for range rounds {
		var haystack string
		if rnd.Intn(3) == 0 {
			haystack = strings.Repeat(units[rnd.Intn(len(units))], 1+rnd.Intn(120))
			if rnd.Intn(2) == 0 {
				haystack += units[rnd.Intn(len(units))] + strings.Repeat(units[rnd.Intn(len(units))], rnd.Intn(40))
			}
		} else {
			haystack = testText(rnd, []rune(testScripts[rnd.Intn(len(testScripts))]), specials, 1+rnd.Intn(300))
		}

		// A part of the haystack, from the start of a character on in most,
		// and to any byte
		from := rnd.Intn(len(haystack))
		to := from + 1 + rnd.Intn(min(len(haystack)-from, 1+rnd.Intn(400)))
		for from > 0 && haystack[from]&0xC0 == 0x80 && rnd.Intn(8) != 0 {
			from--
		}
		needle := haystack[from:to]
		switch rnd.Intn(6) {
		case 0:
			needle = strings.ToUpper(needle)
		case 1:
			needle = strings.ToLower(needle)
		case 2:
			needle += string(specials[rnd.Intn(len(specials))])
		case 3:
			needle = units[rnd.Intn(len(units))] + needle
		case 4:
			needle = testText(rnd, []rune(testScripts[rnd.Intn(len(testScripts))]), specials, 1+rnd.Intn(60))
		}
		if needle == "" {
			continue
		}

		for _, folding := range foldings {
			wantStart, wantEnd := naiveIndex(haystack, needle, folding.m)
			if start, end := indexRabinKarp(folding.fold, haystack, needle, 0); start != wantStart || end != wantEnd {
				t.Fatalf("indexRabinKarp of %q in %q = %d, %d, want %d, %d", needle, haystack, start, end, wantStart, wantEnd)
			}
			if start, end := folding.reference(haystack, needle); start != wantStart || end != wantEnd {
				t.Fatalf("the search in Go alone for %q in %q = %d, %d, want %d, %d", needle, haystack, start, end, wantStart, wantEnd)
			}
		}
	}
}

// A search goes on by the hash of the needle where the haystack has most of
// the needle over and over. With a kernel, that is from in front of where
// the kernel was, at a character: the haystacks are of characters of all
// lengths, of ones that fold to more runes than one, and of bytes that are
// no character, with the needle in them or not.
func TestIndexSpent(t *testing.T) {
	rnd := rand.New(rand.NewSource(13))
	units := []string{"bc", "sk", "ß", "ss", "бв", "ﬁ", "fi", "İi", "é\x80", "\xf0\x90\x80\x80\x80", "\x80", "ǆ", "aB\u212a", "ΐ", "ὗ"}

	specials := []rune(testSpecials)
	for round := range 600 {
		unit := units[rnd.Intn(len(units))]
		other := units[rnd.Intn(len(units))]
		// A long text over and over: the needle is at few places in the
		// haystack then, and takes long to compare at each
		switch round % 10 {
		case 0:
			unit = testText(rnd, []rune(testScripts[rnd.Intn(len(testScripts))]), specials, 100+rnd.Intn(100))
		case 5:
			// With an end like no other part of it
			unit = strings.Repeat(unit, 20+rnd.Intn(30)) + "egmopqruvxz"[:1+rnd.Intn(11)]
		}
		needle := strings.Repeat(unit, max(2, (100+rnd.Intn(300))/len(unit)))
		switch rnd.Intn(6) {
		case 0:
			needle += other
		case 1:
			needle = other + needle
		case 2:
			needle = strings.ToUpper(needle) + other
		case 3:
			// Its first and its last character are where the haystack has
			// them, all over it
			needle += other + needle
		case 4:
			// It is not what the haystack has from near its start on, and
			// from its end on
			needle = unit + other + needle + other
		}

		haystack := strings.Repeat(unit, max(40, (2000+rnd.Intn(4000))/len(unit)))
		switch rnd.Intn(4) {
		case 0:
			haystack += other + haystack[:rnd.Intn(len(haystack))]
		case 1:
			haystack = strings.Repeat("-", rnd.Intn(200)) + haystack + needle + other
		case 2:
			haystack = strings.ToUpper(haystack) + other + strings.Repeat(unit, 1+200/len(unit))
		}

		for _, folding := range []struct {
			m         *Matcher
			reference func(haystack, needle string) (start, end int)
		}{{fullMatcher, fallbackFull}, {simpleMatcher, fallbackSimple}} {
			wantStart, wantEnd := naiveIndex(haystack, needle, folding.m)
			checkMatch(t, folding.m, haystack, needle, wantStart, wantEnd)
			if start, end := folding.reference(haystack, needle); start != wantStart || end != wantEnd {
				t.Errorf("the search in Go alone for %q in %q = %d, %d, want %d, %d", needle, haystack, start, end, wantStart, wantEnd)
			}
		}
	}
}

// The needle right behind the place a search goes on by its hash at: at the
// character behind the last one it was not at. The haystacks have it one
// character further on each time, with a character over and over in front of
// it that the needle starts with and ends with.
func TestIndexSpentNext(t *testing.T) {
	for _, test := range []struct {
		unit, other string
	}{{"a", "b"}, {"s", "k"}, {"д", "ж"}, {"ß", "x"}, {"\x80", "é"}, {"ﬁ", "!"}} {
		const inNeedle = 150
		needle := strings.Repeat(test.unit, inNeedle) + test.other + strings.Repeat(test.unit, inNeedle)
		for before := range 48 {
			haystack := strings.Repeat(test.unit, before) + needle + test.other
			for _, folding := range []struct {
				m         *Matcher
				reference func(haystack, needle string) (start, end int)
			}{{fullMatcher, fallbackFull}, {simpleMatcher, fallbackSimple}} {
				wantStart, wantEnd := naiveIndex(haystack, needle, folding.m)
				checkMatch(t, folding.m, haystack, needle, wantStart, wantEnd)
				if start, end := folding.reference(haystack, needle); start != wantStart || end != wantEnd {
					t.Errorf("the search in Go alone for the needle of %q behind %d of them = %d, %d, want %d, %d", test.unit, before, start, end, wantStart, wantEnd)
				}
			}
		}
	}
}

// A haystack that has a long needle over and over, but for the end of it: a
// search that compares the needle at each of those places takes minutes for
// one of these. With the needle whole behind them, it is found there.
func TestIndexRepeated(t *testing.T) {
	if testing.Short() {
		t.Skip("the haystacks are megabytes")
	}
	// What is over and over can be long too: the needle is then at few
	// places, and takes long to compare at each
	rnd := rand.New(rand.NewSource(17))
	letters := func(alphabet string, count int) string {
		runes := []rune(alphabet)
		var b strings.Builder
		for range count {
			b.WriteRune(runes[rnd.Intn(len(runes))])
		}
		return b.String()
	}

	for _, test := range []struct {
		unit, last       string
		haystack, needle int
	}{
		// The run of the probe kernel, the window of the kernel of a script,
		// one of ASCII characters that others fold to, and what the kernels
		// leave to Go
		{"bc", "c", 1 << 20, 1 << 16},
		{"бв", "в", 1 << 20, 1 << 16},
		{"sk", "k", 1 << 20, 1 << 16},
		{"ß", "x", 1 << 20, 1 << 16},
		{"\u212a\u017f", "\u017f", 1 << 20, 1 << 16},
		{letters("абвгдежзийклмнопрстуфхцчшщыэюя", 150), "!", 8 << 20, 1 << 20},
		{letters("abcdefghijklmnopqrstuvwxyz", 1100), "!", 16 << 20, 2 << 20},
		// A needle with an end that has the hash of what is over and over,
		// for a hash of 32 bits with the multiplier 16777619: a search by
		// such a hash compares the needle at each place it is at but for
		// that end
		{"c\U00030000", "\u0163\U00016d00", 2 << 20, 1 << 17},
	} {
		repeated := strings.Repeat(test.unit, test.haystack/len(test.unit))
		inNeedle := test.needle / len(test.unit)
		needle := strings.Repeat(test.unit, inNeedle) + test.last
		for _, haystack := range []string{repeated, repeated + test.last + repeated} {
			wantStart, wantEnd := -1, -1
			if len(haystack) > len(repeated) {
				wantStart, wantEnd = len(repeated)-inNeedle*len(test.unit), len(repeated)+len(test.last)
			}
			for _, m := range []*Matcher{fullMatcher, simpleMatcher} {
				checkInAMinute(t, m, haystack, needle, wantStart, wantEnd)
			}
		}
	}
}

// checkInAMinute checks what a search returns, compiled and not, and that it
// is done in a minute.
func checkInAMinute(t *testing.T, m *Matcher, haystack, needle string, wantStart, wantEnd int) {
	t.Helper()
	type result struct{ start, end, compiledStart, compiledEnd int }
	done := make(chan result, 1)
	go func() {
		var r result
		r.start, r.end = m.IndexString(haystack, needle)
		r.compiledStart, r.compiledEnd = m.CompileString(needle).IndexString(haystack)
		done <- r
	}()
	select {
	case r := <-done:
		if r.start != wantStart || r.end != wantEnd || r.compiledStart != wantStart || r.compiledEnd != wantEnd {
			t.Errorf("the search for %.20q... of %d bytes in %.20q... of %d bytes = %d, %d and %d, %d compiled, want %d, %d",
				needle, len(needle), haystack, len(haystack), r.start, r.end, r.compiledStart, r.compiledEnd, wantStart, wantEnd)
		}
	case <-time.After(time.Minute):
		t.Fatalf("the search for %.20q... of %d bytes in %.20q... of %d bytes is not done in a minute", needle, len(needle), haystack, len(haystack))
	}
}

// A haystack of blocks that end like no other part of them, and a needle
// that is a part of it, but for a character near its start and its last
// one. The haystack has the start of the needle all over it, which is turned
// down in a few bytes each time, and the needle up to its end at each block.
// The two are not at the same place of the needle, nor found by the same
// kernel, and what they cost is one count: with a needle that starts at a
// block the end of a block is far in it, and with one that starts in front
// of the end of a block each stretch of the kernel that folds has a few of
// them.
func TestIndexRepeatedBlocks(t *testing.T) {
	if testing.Short() {
		t.Skip("the haystacks are megabytes")
	}
	for _, test := range []struct {
		units, blocks, inNeedle, fromEnd int
	}{
		{1361, 256, 64, 0},
		{455, 8192, 2048, 77},
	} {
		block := strings.Repeat("bcd", test.units) + "egmopqruvxz"
		haystack := strings.Repeat(block, test.blocks)
		start := (len(block) - test.fromEnd) % len(block)
		part := haystack[start : start+test.inNeedle*len(block)]
		needle := part[:3] + "d" + part[4:len(part)-1] + "b"
		for _, m := range []*Matcher{fullMatcher, simpleMatcher} {
			checkInAMinute(t, m, haystack, needle, -1, -1)
			checkInAMinute(t, m, haystack+needle+block, needle, len(haystack), len(haystack)+len(needle))
		}
	}
}
