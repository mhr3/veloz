package search

import (
	"strings"
	"testing"
)

type benchWorkload struct {
	name             string
	haystack, needle string
}

// The texts are of 4 KB, but for the short one and the lines.
func benchWorkloads() []benchWorkload {
	var workloads []benchWorkload

	// Text of one script, with the needle behind it or not in it
	for _, script := range []struct {
		name, body, match, needle string
	}{
		{"ASCII", "0123456789abcdef_", "FindMe42", "fINDmE42"},
		// A needle for the ASCII kernel with an alarm, in a text the alarm
		// has nothing to look at in and in one it has
		{"ASCII_Alarm", "0123456789abcdef_", "lina", "LINA"},
		{"ASCII_Alarm_Cyrillic", "абвгдежзийклмнопрстуфхцчшщыэюя", "lina", "LINA"},
		{"Western_Europe", "àéîöüñçøþ", "garçon", "GARÇON"},
		{"Central_Europe", "ąćęłńóśźżčř", "żółw", "ŻÓŁW"},
		{"Cyrillic", "абвгдежзийклмнопрстуфхцчшщыэюя", "привет", "ПРИВЕТ"},
		{"Greek", "αβγδεζηθικλμνξοπρστυφχψω", "κόσμος", "ΚΌΣΜΟΣ"},
		{"Armenian", "աբգդեզէըթժիլխծկհձղճմյնշոչպջռսվտրցւփքօֆ", "հայեր", "ՀԱՅԵՐ"},
		{"Vietnamese", "ăâđêôơưáàảãạắằẳẵặấầẩẫậ", "tiếng", "TIẾNG"},
		{"Georgian", "აბგდევზთიკლმნოპჟრსტუფქღყშჩცძწჭხჯჰ", "sაბგდ", "Sაბგდ"},
		// Scripts without a case, where the needle is in the text byte for byte
		{"Arabic", "ابتثجحخدذرزسشصضطظعغفقكلمنهوي", "سلام", "سلام"},
		{"Devanagari", "अआइईउऊएऐओऔकखगघङचछजझञटठडढणतथदधनपफबभमयरलवशषसह", "नमस", "नमस"},
	} {
		body := strings.Repeat(script.body, 4096/len(script.body)+1)
		workloads = append(workloads,
			benchWorkload{script.name + "/Match", body + script.match, script.needle},
			benchWorkload{script.name + "/Miss", body, script.needle},
		)
	}

	// Text with characters a kernel leaves to the search in Go: behind a
	// needle the ASCII kernel takes, which has no alarm, and behind ones the
	// alarm of which goes off in most chunks under the full folding, of the
	// kernel of a script and of the ASCII one. Then text with the start of
	// the needle all over it, one with the window of the needle far behind
	// that start, and a short one. Then lines with a long needle in another
	// case, where most of the search is the comparison of the needle at the
	// place it is found.
	german := strings.Repeat("Die Straße ist groß und weiß, der Fluß fließt außen am Haus vorbei. ", 60)
	russian := strings.Repeat("Привет, приветливый привередливый приватный привод. ", 45)
	return append(workloads,
		benchWorkload{"Expansions/Match", german + "Fußball", "FUSSBALL"},
		benchWorkload{"Expansions/Miss", german, "FUSSBALL"},
		benchWorkload{"Alarms/Match", german + "Grüße", "GRÜSSE"},
		benchWorkload{"Alarms/Miss", german, "GRÜSSE"},
		benchWorkload{"Alarms_ASCII/Match", german + "isst", "ISST"},
		benchWorkload{"Alarms_ASCII/Miss", german, "ISST"},
		benchWorkload{"FalseStarts/Match", russian + "привет мир", "ПРИВЕТ МИР"},
		benchWorkload{"FalseStarts/Miss", russian, "ПРИВЕТ МИР"},
		benchWorkload{"FalseStarts_Deep/Miss", strings.Repeat("bcd", 1<<16), "bcddcd" + strings.Repeat("bcd", 1359) + "egmopqruvxz"},
		benchWorkload{"Short/Match", german[:160] + "Fahrrad", "FAHRRAD"},
		benchWorkload{"Short/Miss", german[:160], "FAHRRAD"},
		benchWorkload{"Line_ASCII/Match", "2026-12-31T23:59:58Z api[17]: connection reset by peer while reading upstream", "CONNECTION RESET BY PEER WHILE READING"},
		benchWorkload{"Line_Cyrillic/Match", "2026-12-31T23:59:58Z api[17]: ошибка подключения к базе данных кластера", "ОШИБКА ПОДКЛЮЧЕНИЯ К БАЗЕ ДАННЫХ"},
	)
}

// The foldings, with the search of each in Go alone.
var benchFoldings = []struct {
	name      string
	m         *Matcher
	reference func(haystack, needle string) (start, end int)
}{
	{"Full", fullMatcher, fallbackFull},
	{"Simple", simpleMatcher, fallbackSimple},
}

// Under the simple folding a sharp s is not two s, so the needles with two s
// are in none of the texts.
func BenchmarkIndex(b *testing.B) {
	for _, workload := range benchWorkloads() {
		for _, folding := range benchFoldings {
			b.Run(workload.name+"/"+folding.name, func(b *testing.B) {
				start, end := folding.m.IndexString(workload.haystack, workload.needle)
				if wantStart, wantEnd := folding.reference(workload.haystack, workload.needle); start != wantStart || end != wantEnd {
					b.Fatalf("result = %d, %d, want %d, %d", start, end, wantStart, wantEnd)
				}
				b.ReportAllocs()
				b.SetBytes(int64(len(workload.haystack)))
				for range b.N {
					simpleBenchmarkSink, _ = folding.m.IndexString(workload.haystack, workload.needle)
				}
			})
		}
	}
}

// BenchmarkIndex with the needle compiled once.
func BenchmarkPattern(b *testing.B) {
	for _, workload := range benchWorkloads() {
		for _, folding := range benchFoldings {
			b.Run(workload.name+"/"+folding.name, func(b *testing.B) {
				pattern := folding.m.CompileString(workload.needle)
				b.ReportAllocs()
				b.SetBytes(int64(len(workload.haystack)))
				for range b.N {
					simpleBenchmarkSink, _ = pattern.IndexString(workload.haystack)
				}
			})
		}
	}
}

func BenchmarkEqual(b *testing.B) {
	german := strings.Repeat("Die Straße ist groß und weiß, der Fluß fließt außen am Haus vorbei. ", 60)
	for _, workload := range []struct{ name, a, b string }{
		{"ASCII_Case", strings.ToLower(german), strings.ToUpper(strings.ToLower(german))},
		{"Expansions", german, strings.ReplaceAll(german, "ß", "SS")},
		{"Cyrillic_Case", strings.Repeat("Привет, приветливый мир. ", 100), strings.Repeat("ПРИВЕТ, ПРИВЕТЛИВЫЙ МИР. ", 100)},
	} {
		for _, folding := range benchFoldings {
			b.Run(workload.name+"/"+folding.name, func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(workload.a)))
				for range b.N {
					equalBenchmarkSink = folding.m.EqualString(workload.a, workload.b)
				}
			})
		}
	}
}

var equalBenchmarkSink bool
