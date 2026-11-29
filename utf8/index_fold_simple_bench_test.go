package utf8

import (
	"strings"
	"testing"
)

type indexFoldScriptBenchmark struct {
	name   string
	body   string
	match  string
	needle string
}

var indexFoldScriptBenchmarks = []indexFoldScriptBenchmark{
	{name: "ASCII", body: "0123456789abcdef_", match: "FindMe42", needle: "fINDmE42"},
	{name: "Western_Europe", body: "àéîöüñçøþ", match: "garçon", needle: "GARÇON"},
	{name: "Central_Europe", body: "ąćęłńóśźżčř", match: "żółw", needle: "ŻÓŁW"},
	{name: "Cyrillic", body: "абвгдежзийклмнопрстуфхцчшщыэюя", match: "привет", needle: "ПРИВЕТ"},
	{name: "Greek", body: "αβγδεζηθικλμνξοπρστυφχψω", match: "κόσμος", needle: "ΚΌΣΜΟΣ"},
	{name: "Armenian", body: "աբգդեզէըթժիլխծկհձղճմյնշոչպջռսվտրցւփքօֆ", match: "հայեր", needle: "ՀԱՅԵՐ"},
	{name: "Vietnamese", body: "ăâđêôơưáàảãạắằẳẵặấầẩẫậ", match: "tiếng", needle: "TIẾNG"},
	{name: "Georgian", body: "აბგდევზთიკლმნოპჟრსტუფქღყშჩცძწჭხჯჰ", match: "sაბგდ", needle: "Sაბგდ"},
}

func BenchmarkIndexFoldScriptComparison(b *testing.B) {
	for _, script := range indexFoldScriptBenchmarks {
		repeat := 4096/len(script.body) + 1
		body := strings.Repeat(script.body, repeat)
		for _, workload := range []struct {
			name     string
			haystack string
			want     int
		}{
			{name: "Match", haystack: body + script.match, want: len(body)},
			{name: "Miss", haystack: body, want: -1},
		} {
			b.Run(script.name+"/"+workload.name, func(b *testing.B) {
				for _, implementation := range []struct {
					name string
					fn   func(string, string) int
				}{
					{name: "Full", fn: IndexFold},
					{name: "Simple", fn: IndexFoldSimple},
				} {
					b.Run(implementation.name, func(b *testing.B) {
						if got := implementation.fn(workload.haystack, script.needle); got != workload.want {
							b.Fatalf("result = %d, want %d", got, workload.want)
						}
						b.ReportAllocs()
						b.SetBytes(int64(len(workload.haystack)))
						for range b.N {
							indexFoldSimpleBenchmarkSink = implementation.fn(workload.haystack, script.needle)
						}
					})
				}
			})
		}
	}
}
