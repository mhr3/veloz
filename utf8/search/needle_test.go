//go:build (arm64 || amd64) && !noasm

package search

import (
	"math/rand/v2"
	"testing"
	stdutf8 "unicode/utf8"

	"github.com/mhr3/veloz/ascii"
)

func curatedNeedles() []string {
	var needles []string

	// Each ASCII letter with special rules at start, middle, and end (both cases).
	specialLetters := []string{
		"k", "s", "i", "j", "n", "l", "f", "a", "h", "w", "y", "t",
		"K", "S", "I", "J", "N", "L", "F", "A", "H", "W", "Y", "T",
	}
	for _, ch := range specialLetters {
		needles = append(needles,
			ch,
			ch+"b",
			"b"+ch,
			"b"+ch+"c",
			ch+"bcde",
			"bc"+ch+"de",
			"bcde"+ch,
			ch+ch,
			"b"+ch+ch+"c",
			ch+"b"+ch,
			"\x00"+ch+"b",
			"b"+ch+"\x00",
			"é"+ch+"b",
			"b"+ch+"é",
		)
	}

	// Specific contextual interactions (ff/fi/fl/ffi/ffl, ss/st, s at pos 0/1/N-2/N-1).
	needles = append(needles,
		"ff", "fi", "fl", "ffi", "ffl", "afb", "affb", "afib", "aflb", "bfig", "bflg",
		"ss", "st", "ts", "sss", "sstra", "ass", "ssa", "tesst", "masse", "ast", "bsta", "bstb",
		"bsss", "sssb", "asssb", "abss", "ssab", "abssb", "bsab", "babs",
		"abcde", "ABCDE", "12345", "a1b2c3", "___a___",
		"k", "kk", "akb", "akbcde", "bcdek",
		"n", "nn", "anb", "anbcde", "ʼn", "aʼn", "ʼnb",
		"i", "ii", "aib", "fib", "aibcde", "fi", "if",
		"l", "ll", "alb", "flb", "albcde",
		"t", "tt", "atb", "stb", "atbcde", "st", "ts",
		"a", "aa", "bab", "babcde", "aʾ",
		"h", "hh", "bhb", "bhbcde", "ẖ",
		"j", "jj", "bjb", "bjbcde", "ǰ",
		"w", "ww", "bwb", "bwbcde", "ẘ",
		"y", "yy", "byb", "bybcde", "ẙ",
	)

	// Expanding characters: ß ẞ ŉ ǰ İ ſ K Å ﬀ..ﬆ ΐ ΰ ẖ..ẚ
	expanding := []string{
		"ß", "ẞ", "ŉ", "ǰ", "İ", "ſ", "K", "Å",
		"ﬀ", "ﬁ", "ﬂ", "ﬃ", "ﬄ", "ﬅ", "ﬆ",
		"ΐ", "ΰ",
		"ẖ", "ẗ", "ẘ", "ẙ", "ẚ",
		"µ", "å", "Å",
	}
	for _, ex := range expanding {
		needles = append(needles,
			ex,
			ex+"abc",
			"abc"+ex,
			"abc"+ex+"def",
			ex+ex,
			"é"+ex+"é",
			"α"+ex+"β",
			"а"+ex+"б",
		)
	}

	// Final sigma and Greek variants.
	needles = append(needles,
		"ς", "σ", "Σ", "ςα", "ας", "αςβ", "σςΣ",
		"Ελλάδα", "ΑΒΓΔΕΖΗΘΙΚΛΜΝΞΟΠΡΣΤΥΦΧΨΩ",
		"άέήίόύώ", "ΆΈΉΊΌΎΏ", "ΪΫϊϋ",
		"µαβγ", "αµβγ", "ΐαβγ", "ΰαβγ",
		"ἀἁἂἃἄἅἆἇ", "ἈἉἊἋἌἍἎἏ",
	)

	// Western Europe (Latin-1 Supplement).
	needles = append(needles,
		"é", "É", "café", "CAFÉ", "über", "ÜBER", "Straße", "STRASSE",
		"naïve", "résumé", "Ångström", "ångström", "µm", "×÷",
		"ÀÁÂÃÄÅÆÇÈÉÊËÌÍÎÏ", "àáâãäåæçèéêëìíîï",
	)

	// Central Europe (Latin Extended-A/B).
	needles = append(needles,
		"Łódź", "Gdańsk", "Český", "Žluťoučký", "Škoda",
		"ĀāĂăĄąĆćĈĉĊċČčĎď", "İzmir", "ŉEeDlE_WITH_LONG_SUFFIX", "ſtring",
	)

	// Cyrillic (basic D0/D1 and extended D2/D3).
	needles = append(needles,
		"Привет", "МОСКВА", "Ёжик", "ёжик", "АБВГДЕЖЗИЙКЛМНОПРСТУФХЦЧШЩЪЫЬЭЮЯ",
		"абвгдежзийклмнопрстуфхцчшщъыьэюя",
		"Қазақстан", "Ғалым", "Өзбекстан", "Һава", "ПриветҚазақ",
	)

	// Armenian including ligatures U+FB13..U+FB17 and U+0587, and all constrained letters.
	needles = append(needles,
		"Երևան", "Հայաստան", "ԱԲԳԴԵԶԷԸԹԺԻԼԽԾԿՀՁՂՃՄՅՆՇՈՉՊՋՌՍՎՏՐՑՒՓՔՕՖ",
		"աբգդեզէըթժիլխծկհձղճմյնշոչպջռսվտրցւփքօֆ",
		"ե", "ւ", "մ", "ն", "ի", "վ", "խ", "Ե", "Մ", "Ն", "Ի", "Վ", "Խ",
		"եւ", "մն", "մե", "մի", "մխ", "վն",
		"աեբ", "աւբ", "ամգ", "անբ", "աիբ", "ավբ", "ախբ",
		"և", "ﬓ", "ﬔ", "ﬕ", "ﬖ", "ﬗ",
		"աևբ", "աﬓբ", "աﬔբ", "աﬕբ", "աﬖբ", "աﬗբ",
		"աnբ", "աNբ", "abnա", "աբnգ",
	)

	// Vietnamese (Latin Extended Additional U+1E00..U+1EFF and Latin Extended-B C6).
	needles = append(needles,
		"Tiếng Việt", "Đà Nẵng", "Hà Nội", "phở", "nước", "ơưƠƯ",
		"ẠạẢảẤấẦầẨẩẪẫẬậẮắ", "ḀḁḂḃḄḅḆḇ",
		"ẕẖẗẘẙẚẛẜẝẞẟ", "aẛb", "aẞb",
	)

	// Georgian (Asomtavruli U+10A0.., Mkhedruli U+10D0.., Mtavruli U+1C90..).
	needles = append(needles,
		"თბილისი", "საქართველო", "ა", "აბგდევზთიკლმნოპჟრსტუფქღყშჩცძწჭხჯჰ",
		"ႠႡႢႣႤ", "ᲐᲑᲒᲓᲔ", "Ⴀთბილისი", "Ათბილისი", "თბილისიn", "abnთბილისი",
	)

	// 4-byte characters (Deseret, emoji, etc.), CJK, mixed scripts, and malformed UTF-8.
	needles = append(needles,
		"𐐀𐐁𐐂𐐃", "𐐨𐐩𐐪𐐫", "a𐐀b", "😀a😀", "中文A文字", "日本語bテスト",
		"😀😁😂😃a", "𐐀😀abc",
		"\x80a", "a\x80", "a\xC0\xAFb", "a\xE0\x80\x80b", "a\xED\xA0\x80b",
		"a\xF0\x80\x80\x80b", "a\xF4\x90\x80\x80b", "a\xF5\x80\x80\x80b",
		"a\xC2", "a\xE1\x80", "a\xF0\x90\x80", "\xFFa",
	)

	// Long needles (>16 bytes) and multi-byte probe diversity edge cases.
	needles = append(needles,
		"aaaaaaaaaaaaaaaaaaaa",
		"abababababababababab",
		"sssseeeeeeeeffffffff",
		"ββββββββ",
		"αβαβαβ",
		"аб", "аба", "абаб", "абаба",
		"𐐨", "中文", "中文a", "😀a",
		"ааааааааа", "бббб", "ääää", "öö", "ööö",
	)

	return needles
}

type runePool struct {
	runes []rune
}

func buildRunePools() []runePool {
	makeRange := func(ranges ...[2]rune) runePool {
		var rs []rune
		for _, rg := range ranges {
			for r := rg[0]; r <= rg[1]; r++ {
				rs = append(rs, r)
			}
		}
		return runePool{runes: rs}
	}

	return []runePool{
		// 0: ASCII letters, digits, punctuation, NUL
		makeRange([2]rune{0, 0}, [2]rune{' ', '~'}),
		// 1: Latin-1 Supplement
		makeRange([2]rune{0x0080, 0x00FF}),
		// 2: Latin Extended-A/B
		makeRange([2]rune{0x0100, 0x024F}),
		// 3: Latin Extended Additional (Vietnamese / U+1E00..U+1EFF)
		makeRange([2]rune{0x1E00, 0x1EFF}),
		// 4: Greek and Greek Extended
		makeRange([2]rune{0x0370, 0x03FF}, [2]rune{0x1F00, 0x1FFF}),
		// 5: Cyrillic and its extensions
		makeRange([2]rune{0x0400, 0x052F}, [2]rune{0x1C80, 0x1C8F}, [2]rune{0x2DE0, 0x2DFF}, [2]rune{0xA640, 0xA69F}),
		// 6: Armenian including ligatures U+FB13..U+FB17 and U+0587
		makeRange([2]rune{0x0530, 0x058F}, [2]rune{0xFB13, 0xFB17}),
		// 7: Georgian (Asomtavruli, Mkhedruli, Mtavruli, Nuskhuri)
		makeRange([2]rune{0x10A0, 0x10FF}, [2]rune{0x1C90, 0x1CBF}, [2]rune{0x2D00, 0x2D2F}),
		// 8: 4-byte characters (Deseret, Osage, Adlam, emoji) + Latin ligatures/specials
		makeRange([2]rune{0x10400, 0x1044F}, [2]rune{0x1F600, 0x1F620}, [2]rune{0xFB00, 0xFB06}, [2]rune{0x2126, 0x212B}),
	}
}

var malformedSnippets = []string{
	"\x80", "\xBF", "\xC0\xAF", "\xC1\x80", "\xC2", "\xE0\x80\x80",
	"\xED\xA0\x80", "\xF0\x80\x80\x80", "\xF4\x90\x80\x80", "\xF5", "\xFF",
}

func generateRandomNeedles(seed uint64, count int) []string {
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	pools := buildRunePools()
	needles := make([]string, count)

	var buf []byte
	for i := range count {
		buf = buf[:0]
		numRunes := 1 + rng.IntN(40)
		mode := rng.IntN(10)
		basePool := rng.IntN(len(pools))
		secondPool := rng.IntN(len(pools))

		for range numRunes {
			// Occasionally inject a malformed byte sequence (~0.5% per rune).
			if rng.IntN(200) == 0 {
				buf = append(buf, malformedSnippets[rng.IntN(len(malformedSnippets))]...)
				continue
			}

			var poolIdx int
			switch {
			case mode < 5:
				// Single pool
				poolIdx = basePool
			case mode < 8:
				// Mix two pools (frequently with ASCII)
				if rng.IntN(2) == 0 {
					poolIdx = basePool
				} else if mode == 5 {
					poolIdx = 0
				} else {
					poolIdx = secondPool
				}
			default:
				// Completely mixed across all pools
				poolIdx = rng.IntN(len(pools))
			}

			pool := pools[poolIdx].runes
			r := pool[rng.IntN(len(pool))]
			buf = appendRuneUTF8(buf, r)
		}
		needles[i] = string(buf)
	}
	return needles
}

func appendRuneUTF8(dst []byte, r rune) []byte {
	return stdutf8.AppendRune(dst, r)
}

// checkWindow checks the window of a needle for what a kernel and
// the search take it to be.
func checkWindow(t testing.TB, needle string) {
	t.Helper()
	var window needleWindow
	analyzeNeedle(needle, &window)
	if window.script == scriptSerial {
		if window != (needleWindow{script: scriptSerial}) {
			t.Fatalf("needle %q: no kernel, and a window all the same: %+v", needle, window)
		}
		return
	}
	if !stdutf8.ValidString(needle) {
		t.Fatalf("needle %q is not valid UTF-8, and has a kernel: %+v", needle, window)
	}
	if window.script < scriptASCII || window.script > scriptASCIIAlarm {
		t.Fatalf("needle %q: no kernel is of the script of %+v", needle, window)
	}

	// The window is made of whole characters of the needle
	start, end := int(window.start), int(window.start+window.length)
	if start >= end || end > len(needle) || !stdutf8.RuneStart(needle[start]) ||
		(end < len(needle) && !stdutf8.RuneStart(needle[end])) {
		t.Fatalf("needle %q: the window is no part of it: %+v", needle, window)
	}

	// It is what they fold to, with zeros behind it
	var folded [16]byte
	length := 0
	for _, r := range needle[start:end] {
		var one [12]byte
		size := fullFold().encode(one[:], r)
		if length+size > len(folded) {
			t.Fatalf("needle %q: the window folds to more than 16 bytes: %+v", needle, window)
		}
		length += copy(folded[length:], one[:size])
	}
	if folded != window.folded || length != int(window.foldedLength) {
		t.Fatalf("needle %q: the window is not what its part folds to, %q: %+v", needle, folded[:length], window)
	}
	// The kernel with an alarm folds ASCII characters and no others
	if window.script == scriptASCIIAlarm && !ascii.Valid(folded[:length]) {
		t.Fatalf("needle %q: the window of the ASCII kernel has more than ASCII characters: %+v", needle, window)
	}

	// A kernel looks at the bytes of it the probes point at
	if int(window.probeSecond) >= length || int(window.probeThird) >= length {
		t.Fatalf("needle %q: a probe is past the window: %+v", needle, window)
	}
}

func TestAnalyzeNeedle(t *testing.T) {
	for _, needle := range curatedNeedles() {
		checkWindow(t, needle)
	}
	for _, needle := range generateRandomNeedles(0x5eed123456789abc, 100_000) {
		checkWindow(t, needle)
	}
}

func FuzzAnalyzeNeedle(f *testing.F) {
	for _, needle := range curatedNeedles() {
		f.Add(needle)
	}
	f.Fuzz(func(t *testing.T, needle string) {
		checkWindow(t, needle)
	})
}

func TestPickProbes(t *testing.T) {
	// Where a needle has them, the three are last bytes of characters or
	// ASCII ones that are no space, and no two are the same
	for _, needle := range []string{
		"\u0939\u093f\u0928\u094d\u0926\u0940",
		"\u0645\u062f\u0631\u0633\u0629",
		"\u4e2d\u6587\u5b57",
		"\U0001f600\U0001f601\U0001f602",
		"2024-01-31",
		"1 2 3 4",
		"\u0627\u0644 \u0628\u064a\u062a",
	} {
		probes := pickProbes(needle)
		seen := map[byte]bool{}
		for _, offset := range probes.offsets {
			b := needle[offset]
			last := int(offset)+1 == len(needle) || needle[offset+1]&0xC0 != 0x80
			if !last || b >= 0xC0 || b == ' ' || seen[b] {
				t.Errorf("needle %q: the byte %#x at %d is no good one to look for: %+v", needle, b, offset, probes)
			}
			seen[b] = true
		}
	}

	// Any needle: the places are among its first 32 bytes, the bytes are the
	// ones at them, and the reach is the last of the places
	rnd := rand.New(rand.NewPCG(5, 5))
	scripts := caselessScripts()
	for range 20000 {
		script := scripts[rnd.IntN(len(scripts))]
		runes := make([]rune, 1+rnd.IntN(30))
		for i := range runes {
			runes[i] = script[rnd.IntN(1+rnd.IntN(len(script)))]
		}
		needle := string(runes)

		probes := pickProbes(needle)
		reach := uint8(0)
		for n, offset := range probes.offsets {
			if int(offset) >= min(len(needle), 32) || probes.bytes[n] != needle[offset] {
				t.Fatalf("needle %q: the byte %d is not one of the needle at its place: %+v", needle, n, probes)
			}
			reach = max(reach, offset)
		}
		if probes.reach != reach {
			t.Fatalf("needle %q: the reach is %d, the last of the places is %d", needle, probes.reach, reach)
		}
	}
}

func TestAnalyzeNeedleAllocs(t *testing.T) {
	samples := []string{
		"hello world",
		"Straße und Café",
		"Привет мир",
		"Ελλάδα",
		"Երևան",
		"Tiếng Việt",
		"თბილისი",
		"ŉEeDlE_WITH_LONG_SUFFIX",
		"a\x80b",
	}
	var meta needleWindow
	allocs := testing.AllocsPerRun(100, func() {
		for _, needle := range samples {
			meta = needleWindow{}
			analyzeNeedle(needle, &meta)
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs, got %v", allocs)
	}
}
