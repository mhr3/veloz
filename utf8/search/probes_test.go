//go:build (arm64 || amd64) && !noasm

package search

import (
	"math/rand"
	"slices"
	"strings"
	"testing"
	stdutf8 "unicode/utf8"
)

// spellings are the characters that fold to a run of runes under a folding,
// by the run: one rune, with the rune itself among them, or what a character
// folds to that folds to more runes than one.
func spellings(simple bool) map[string][]rune {
	classes := make(map[string][]rune)
	add := func(source rune, folded []rune) {
		classes[string(folded)] = append(classes[string(folded)], source)
		for _, r := range folded {
			if !slices.Contains(classes[string(r)], r) {
				classes[string(r)] = append(classes[string(r)], r)
			}
		}
	}
	if simple {
		for _, mapping := range unicodeSimpleFold {
			add(rune(mapping.source), []rune{rune(mapping.target)})
		}
		return classes
	}
	for source, mapping := range unicodeFullFold {
		var folded []rune
		for _, r := range mapping.runes[:mapping.count] {
			folded = append(folded, rune(r))
		}
		add(source, folded)
	}
	return classes
}

// spell writes folded runes as characters that fold to them: any of the ones
// that fold to the next rune, or to the next two or three.
func spell(rnd *rand.Rand, classes map[string][]rune, folded []rune) string {
	var text []rune
	for len(folded) > 0 {
		length := min(1+rnd.Intn(3), len(folded))
		class := classes[string(folded[:length])]
		if len(class) == 0 {
			length = 1
			class = append(classes[string(folded[:1])], folded[0])
		}
		text = append(text, class[rnd.Intn(len(class))])
		folded = folded[length:]
	}
	return string(text)
}

// The probe kernel against the searches in Go, on what its choice of a run
// has to get right: a needle that is a part of a folded text, cut at any
// rune of it, in the text spelled with other characters that fold to the
// same. The characters that fold to more runes than one are all over both,
// and so are the ones that fold to a rune of another number of bytes. Around
// the text there is the start of the needle again and again, which makes
// the search leave the probe kernel, or nothing of it.
//
// The texts are spelled under each of the foldings, as the characters that
// are equal are not the same under them, and searched under both.
func TestIndexProbesSpellings(t *testing.T) {
	t.Run("full", func(t *testing.T) { checkProbesSpellings(t, false) })
	t.Run("simple", func(t *testing.T) { checkProbesSpellings(t, true) })
}

func checkProbesSpellings(t *testing.T, simple bool) {
	rnd := rand.New(rand.NewSource(5))
	classes := spellings(simple)
	reference := fallbackFull
	if simple {
		reference = fallbackSimple
	}

	// What a text is made of: all the folds to more runes than one, the
	// runes others fold to, and some without a case
	var units [][]rune
	for folded := range classes {
		units = append(units, []rune(folded))
	}
	slices.SortFunc(units, func(a, b []rune) int { return slices.Compare(a, b) })
	var expansions, letters [][]rune
	for _, unit := range units {
		if len(unit) > 1 {
			expansions = append(expansions, unit)
		} else if unit[0] < 0x600 {
			letters = append(letters, unit)
		}
	}
	caseless := []rune("0 9-_.؈م日")

	rounds := 300000
	if testing.Short() {
		rounds = 30000
	}
	probed, found := 0, 0
	for range rounds {
		var folded []rune
		for range 2 + rnd.Intn(7) {
			kind := rnd.Intn(8)
			if len(expansions) == 0 {
				kind = max(kind, 2)
			}
			switch kind {
			case 0, 1:
				folded = append(folded, expansions[rnd.Intn(len(expansions))]...)
			case 2:
				folded = append(folded, units[rnd.Intn(len(units))]...)
			case 3:
				folded = append(folded, caseless[rnd.Intn(len(caseless))])
			case 4:
				// The letters the characters of another number of bytes
				// fold to
				folded = append(folded, []rune("skåωвдостъ")[rnd.Intn(10)])
			default:
				// Letters of one script, for a run of them
				block := letters[rnd.Intn(len(letters))][0] &^ 0x1F
				for range 1 + rnd.Intn(4) {
					if r := block + rune(rnd.Intn(32)); len(classes[string(r)]) > 0 {
						folded = append(folded, r)
					}
				}
			}
		}

		if len(folded) == 0 {
			continue
		}
		from := rnd.Intn(len(folded))
		to := from + 1 + rnd.Intn(len(folded)-from)
		needle := spell(rnd, classes, folded[from:to])

		filler := strings.Repeat("0123456789 ", rnd.Intn(30))
		if rnd.Intn(3) == 0 {
			// The start of the needle, without the rest of it
			start := spell(rnd, classes, folded[from:from+1+rnd.Intn(to-from)])
			filler = strings.Repeat(start+" ", rnd.Intn(60))
		}
		text := spell(rnd, classes, folded)
		haystacks := []string{
			filler + text + filler[:rnd.Intn(len(filler)+1)],
			text + filler,
			filler + text,
			filler,
		}

		checkPattern(t, needle, haystacks...)
		checkIndex(t, haystacks[0], needle)
		if _, _, ok := pickStableProbes(needle, simple); ok {
			probed++
		}
		if start, _ := reference(haystacks[0], needle); start >= 0 {
			found++
		}
	}
	t.Logf("%d needles, %d of them with probes, %d in their text", rounds, probed, found)
	if probed < rounds/5 {
		t.Errorf("%d of %d needles have probes: the test is not one of the probe kernel", probed, rounds)
	}
}

// A haystack of every length around a step of the kernel, with the needle at
// every place in it: the kernel has its last step over the one before it, and
// has a text shorter than a step sixteen places at a time.
func TestIndexProbesEveryPlace(t *testing.T) {
	for _, needle := range []string{"Größe", "ПРИЁМ", "ab", "xΑΒΓΔΕΖΗΘ.", "Ǆungla dž", "queue length exceeded: 4096 bytes"} {
		for _, simple := range []bool{false, true} {
			if _, _, ok := pickStableProbes(needle, simple); !ok {
				t.Fatalf("the needle %q has no probes, simple folding: %v", needle, simple)
			}
		}
		match := strings.ToLower(needle)
		for _, folding := range testFoldings {
			pattern := folding.m.CompileString(needle)
			for length := 0; length < 3*probeStep; length++ {
				padding := strings.Repeat("-", length)
				if start, end := pattern.IndexString(padding); start != -1 || end != -1 {
					t.Fatalf("the pattern %q in %d bytes without it = %d, %d", needle, length, start, end)
				}
				for at := 0; at <= length; at += 1 + length/40 {
					haystack := padding[:at] + match + padding[at:]
					if start, end := pattern.IndexString(haystack); start != at || end != at+len(match) {
						t.Fatalf("the pattern %q at %d of %d bytes = %d, %d", needle, at, len(haystack), start, end)
					}
				}
			}
		}
	}
}

// The kernel finds the places that have the three bytes and no other ones,
// in texts of every length, and leaves fewer than sixteen of them.
func TestProbeKernelEveryCandidate(t *testing.T) {
	if !hasProbeKernel() {
		t.Skip("no probe kernel")
	}
	random := rand.New(rand.NewSource(1))
	for _, needle := range []string{"ab", "queue length exceeded: 4096 bytes", "\u041f\u0420\u0418\u0401\u041c"} {
		probes, _, ok := pickStableProbes(needle, true)
		if !ok {
			t.Fatalf("the needle %q has no probes", needle)
		}
		reach := int(probes.reach)
		// The three bytes, one of them in the bits its mask leaves out too,
		// and a byte that is none of them
		letters := []byte{probes.bytes[0], probes.bytes[1], probes.bytes[2], probes.bytes[0] | ^probes.masks[0], '-'}
		for length := range 3 * probeStep {
			text := make([]byte, length)
			for i := range text {
				text[i] = letters[random.Intn(len(letters))]
			}
			candidate := func(at int) bool {
				for i, offset := range probes.offsets {
					if text[at+int(offset)]&probes.masks[i] != probes.bytes[i] {
						return false
					}
				}
				return true
			}

			for position := 0; ; position++ {
				result := scanProbes(string(text[position:]), &probes)
				found := position + result>>2
				for ; position < found; position++ {
					if candidate(position) {
						t.Fatalf("the probes of %q in %q: the kernel went over the candidate at %d", needle, text, position)
					}
				}
				if result&3 == resultEnd {
					if left := length - reach - found; left >= 16 {
						t.Fatalf("the probes of %q in %q: the kernel left %d places", needle, text, left)
					}
					break
				}
				if !candidate(found) {
					t.Fatalf("the probes of %q in %q: no candidate at %d", needle, text, found)
				}
			}
		}
	}
}

// What the probes are taken from: the runs of stable runes, by needle and by
// folding.
func TestPickStableProbes(t *testing.T) {
	for _, test := range []struct {
		needle string
		// The run the probes are of under the full folding and under the
		// simple one, or nothing for a needle without them
		full, simple string
	}{
		{"hello", "hello", "hello"},
		{"HELLO", "HELLO", "HELLO"},
		// A 'k' has the Kelvin sign and an 's' the long s, of other lengths.
		// The first of two runs that have as many bytes is the one.
		{"basket", "ba", "ba"},
		{"skins", "in", "in"},
		// A ligature can have the first letter of a needle as its last one,
		// and a letter with a mark the last letter as its first one. There
		// are none under the simple folding.
		{"lina", "in", "lina"},
		{"which", "whic", "which"},
		// "st" and "fi" inside a needle are ligatures too, a 't' behind
		// another letter is not
		{"postfix", "po", "tfix"},
		{"gate", "gate", "gate"},
		// The cases of a character differ in a bit, or the characters that
		// fold to it are of as many bytes
		{"ÉCOLE", "ÉCOLE", "ÉCOLE"},
		{"ŻÓŁW", "ŻÓŁW", "ŻÓŁW"},
		{"привет", "при", "при"},
		// The run with the most bytes, which is not the first one: the bytes
		// of a run are the further apart the longer it is
		{"sit aspernatur therx", "pernatur therx", "pernatur therx"},
		{"привет мир", " мир", " мир"},
		{"ΚΌΣΜΟΣ", "ΚΌΣΜΟΣ", "ΚΌΣΜΟΣ"},
		{"ჯანმრთელობა", "ჯანმრთელობა", "ჯანმრთელობა"},
		// 'ß' folds to two runes, and an 's' is not stable next to another.
		// Under the simple folding it is a rune of the needle, which 'ẞ' of
		// three bytes folds to.
		{"Straße", "ra", "tra"},
		// An 'α' in front of an 'ι' can be of a letter with an iota below it
		{"και", "", "κα"},
		// Nothing to look for
		{"is", "", ""},
		{"ss", "", ""},
		{"x", "", ""},
		{"\xffab", "", ""},
	} {
		for _, folding := range []struct {
			simple bool
			run    string
			fold   *foldPages
		}{{false, test.full, fullFold()}, {true, test.simple, simpleFold()}} {
			probes, anchor, ok := pickStableProbes(test.needle, folding.simple)
			if !ok {
				if folding.run != "" {
					t.Errorf("the needle %q has no probes, want them of %q (simple folding: %v)", test.needle, folding.run, folding.simple)
				}
				continue
			}
			at := strings.Index(test.needle, folding.run)
			if folding.run == "" || anchor != at || int(probes.reach) >= len(folding.run) {
				t.Errorf("the needle %q has probes %+v from %d on, want them of %q (simple folding: %v)", test.needle, probes, anchor, folding.run, folding.simple)
				continue
			}
			// The bytes are the ones the run folds to, under their masks
			var folded []byte
			for _, r := range folding.run {
				var buffer [12]byte
				folded = append(folded, buffer[:folding.fold.encode(buffer[:], r)]...)
			}
			for i, offset := range probes.offsets {
				if probes.bytes[i] != folded[offset]&probes.masks[i] || folding.run[offset]&probes.masks[i] != probes.bytes[i] {
					t.Errorf("the needle %q: probe %d of %+v is not the byte at its place in %q", test.needle, i, probes, folding.run)
				}
			}
		}
	}
}

// The masks leave out the bits the characters that fold to a rune differ in,
// and a rune one of them has another number of bytes than has none.
func TestStabilityMasks(t *testing.T) {
	// The characters that fold to one rune, under each of the foldings
	folds := map[bool]map[rune]rune{false: {}, true: {}}
	for source, mapping := range unicodeFullFold {
		if mapping.count == 1 {
			folds[false][source] = rune(mapping.runes[0])
		}
	}
	for _, mapping := range unicodeSimpleFold {
		folds[true][rune(mapping.source)] = rune(mapping.target)
	}
	for simple, pairs := range folds {
		checkStabilityMasks(t, stabilityOf(simple).masks, pairs)
	}

	for _, check := range []struct {
		simple bool
		r      rune
		mask   uint32
	}{
		{false, 'a', 0xFFFFFFDF}, {false, 'k', 0}, {false, 's', 0}, {false, 'é', 0xFFFFDFFF},
		{false, 'я', 0xFFFFDFFE}, {false, 'в', 0}, {false, 'ą', 0xFFFFFEFF},
		{true, 'a', 0xFFFFFFDF}, {true, 'k', 0}, {true, 's', 0}, {true, 'в', 0},
		// 'ẞ' folds to it under the simple folding, and to "ss" under the full one
		{true, 'ß', 0},
	} {
		if mask := stabilityOf(check.simple).masks[uint32(check.r)]; mask != check.mask {
			t.Errorf("the mask of %q is %08x, want %08x (simple folding: %v)", check.r, mask, check.mask, check.simple)
		}
	}
	if _, has := stabilityOf(false).masks['ß']; has {
		t.Errorf("'ß' has a mask under the full folding, under which nothing folds to it")
	}
	if expansions := stabilityOf(true).expansions; len(expansions) != 0 {
		t.Errorf("the simple folding has %d runes in folds to more runes than one", len(expansions))
	}
}

func checkStabilityMasks(t *testing.T, masks map[uint32]uint32, folds map[rune]rune) {
	for source, target := range folds {
		var from, to [4]byte
		same := stdutf8.EncodeRune(from[:], source) == stdutf8.EncodeRune(to[:], target)
		mask := masks[uint32(target)]
		if !same {
			if mask != 0 {
				t.Errorf("%U folds to %U of another number of bytes, and the mask of that is %08x", source, target, mask)
			}
			continue
		}
		for i := range from {
			if mask != 0 && (from[i]^to[i])&byte(mask>>(8*i)) != 0 {
				t.Errorf("%U folds to %U, and the mask %08x has a bit they differ in", source, target, mask)
			}
		}
	}
}

// The search leaves the probe kernel at a place that has the run in the bits
// of its masks without the needle, and a match can have that place in front
// of its run: "тит" has the bytes of "ђиђ" in them. The search that folds has
// its window there, and starts far enough in front of the place for it.
func TestIndexProbesLeavesKernel(t *testing.T) {
	if !hasProbeKernel() {
		t.Skip("there is no probe kernel")
	}
	needle := "титsђиђ"
	for _, simple := range []bool{false, true} {
		if probes, anchor, ok := pickStableProbes(needle, simple); !ok || needle[anchor:] != "ђиђ" {
			t.Fatalf("the needle %q has probes %+v from %d on, want them of its end", needle, probes, anchor)
		}
	}
	var window needleWindow
	if analyzeNeedle(needle, &window); window.start != 0 || !hasScanKernel(window.script) {
		t.Fatalf("the needle %q has the window %+v, want one at its start", needle, window)
	}

	padding := strings.Repeat("-", 3*probeStep)
	for fillers := range 3 * probeFailures {
		for _, match := range []string{needle, "ТИТSЂИЂ", "тит\u017fЂиђ"} {
			haystack := strings.Repeat("тит ", fillers) + match + padding
			checkPattern(t, needle, haystack, padding+haystack)
		}
	}

	// And the search comes back to the probe kernel behind a stretch, where
	// a match can have its run in the stretch and its window behind it
	needle = "приskводаводавода"
	analyzeNeedle(needle, &window)
	for _, simple := range []bool{false, true} {
		if probes, anchor, ok := pickStableProbes(needle, simple); !ok || anchor != 0 || window.start == 0 || !hasScanKernel(window.script) {
			t.Fatalf("the needle %q has probes %+v from %d on and the window %+v, want the window behind the run", needle, probes, anchor, window)
		}
	}
	starts := strings.Repeat("при ", probeFailures+1)
	for length := probeStretch - 2*probeStep; length < probeStretch+2*probeStep; length++ {
		for _, match := range []string{needle, "ПРИ\u017f\u212aВОДАВОДАВОДА"} {
			checkPattern(t, needle, starts+strings.Repeat("-", length)+match+padding)
		}
	}
}
