package utf8

import (
	"bytes"
	"strings"
	"testing"
	stdlib "unicode/utf8"
	"unsafe"

	"github.com/stretchr/testify/assert"
)

var valid1k = bytes.Repeat([]byte("0123456789日本語日本語日本語日abcdefghijklmnopqrstuvwx"), 16)
var valid1M = bytes.Repeat(valid1k, 1024)
var someutf8 = []byte("\xF4\x8F\xBF\xBF")

type byteRange struct {
	Low  byte
	High byte
}

func one(b byte) byteRange {
	return byteRange{b, b}
}

func genExamples(current string, ranges []byteRange) []string {
	if len(ranges) == 0 {
		return []string{string(current)}
	}
	r := ranges[0]
	var all []string

	elements := []byte{r.Low, r.High}

	mid := (r.High + r.Low) / 2
	if mid != r.Low && mid != r.High {
		elements = append(elements, mid)
	}

	for _, x := range elements {
		s := current + string(x)
		all = append(all, genExamples(s, ranges[1:])...)
		if x == r.High {
			break
		}
	}
	return all
}

// bothValid returns ValidString(s), having checked that Valid says the same
// of the bytes of s.
func bothValid(t testing.TB, kernel, s string) bool {
	t.Helper()

	got := ValidString(s)
	if ofBytes := Valid(unsafe.Slice(unsafe.StringData(s), len(s))); ofBytes != got {
		t.Fatalf("%s: Valid(%q) = %v, ValidString of it = %v", kernel, s, ofBytes, got)
	}
	return got
}

func TestValid(t *testing.T) {
	var examples = []string{
		// Tests copied from the stdlib
		"",
		"a",
		"abc",
		"Ж",
		"ЖЖ",
		"брэд-ЛГТМ",
		"☺☻☹",

		// overlong
		"\xE0\x80",
		// unfinished continuation
		"aa\xE2",

		string([]byte{66, 250}),

		string([]byte{66, 250, 67}),

		"a\uFFFDb",

		"\xF4\x8F\xBF\xBF", // U+10FFFF

		"\xF4\x90\x80\x80", // U+10FFFF+1; out of range
		"\xF7\xBF\xBF\xBF", // 0x1FFFFF; out of range

		"\xFB\xBF\xBF\xBF\xBF", // 0x3FFFFFF; out of range

		"\xc0\x80",     // U+0000 encoded in two bytes: incorrect
		"\xed\xa0\x80", // U+D800 high surrogate (sic)
		"\xed\xbf\xbf", // U+DFFF low surrogate (sic)

		// valid at boundary
		strings.Repeat("a", 32+28) + "☺☻☹",
		strings.Repeat("a", 32+29) + "☺☻☹",
		strings.Repeat("a", 32+30) + "☺☻☹",
		strings.Repeat("a", 32+31) + "☺☻☹",
		// invalid at boundary
		strings.Repeat("a", 32+31) + "\xE2a",
		strings.Repeat("a", 14) + "☺" + strings.Repeat("a", 13) + "\xE2",

		// same inputs as benchmarks
		"0123456789",
		"日本語日本語日本語日",
		"\xF4\x8F\xBF\xBF",

		// bugs found with fuzzing
		"0000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000\xc60",
		"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000\xc300",
		"߀0000000000000000000000000000訨",
		"0000000000000000000000000000000˂00000000000000000000000000000000",
	}

	any := byteRange{0, 0xFF}
	ascii := byteRange{0, 0x7F}
	cont := byteRange{0x80, 0xBF}

	rangesToTest := [][]byteRange{
		{one(0x20), ascii, ascii, ascii},

		// 2-byte sequences
		{one(0xC2)},
		{one(0xC2), ascii},
		{one(0xC2), cont},
		{one(0xC2), {0xC0, 0xFF}},
		{one(0xC2), cont, cont},
		{one(0xC2), cont, cont, cont},

		// 3-byte sequences
		{one(0xE1)},
		{one(0xE1), cont},
		{one(0xE1), cont, cont},
		{one(0xE1), cont, cont, ascii},
		{one(0xE1), cont, ascii},
		{one(0xE1), cont, cont, cont},

		// 4-byte sequences
		{one(0xF1)},
		{one(0xF1), cont},
		{one(0xF1), cont, cont},
		{one(0xF1), cont, cont, cont},
		{one(0xF1), cont, cont, ascii},
		{one(0xF1), cont, cont, cont, ascii},

		// overlong
		{{0xC0, 0xC1}, any},
		{{0xC0, 0xC1}, any, any},
		{{0xC0, 0xC1}, any, any, any},
		{one(0xE0), {0x0, 0x9F}, cont},
		{one(0xE0), {0xA0, 0xBF}, cont},
	}

	for _, r := range rangesToTest {
		examples = append(examples, genExamples("", r)...)
	}

	for _, i := range []int{300, 316} {
		d := bytes.Repeat(someutf8, i/len(someutf8))
		examples = append(examples, string(d))
	}

	for _, tt := range examples {
		t.Run(tt, func(t *testing.T) {
			expected := stdlib.ValidString(tt)
			forEachKernel(func(kernel string) {
				assert.Equal(t, expected, bothValid(t, kernel, tt), kernel)
			})
		})
	}
}

// An empty string does not have to point at anything: the kernels get a nil
// pointer for one that never had data.
func TestValidEmpty(t *testing.T) {
	var noData []byte

	for _, s := range []string{"", string(noData), "a"[:0]} {
		forEachKernel(func(kernel string) {
			if !bothValid(t, kernel, s) {
				t.Fatalf("%s: ValidString(%q) = false, want true", kernel, s)
			}
		})
	}

	for _, p := range [][]byte{nil, {}, []byte("a")[:0]} {
		forEachKernel(func(kernel string) {
			if !Valid(p) {
				t.Fatalf("%s: Valid(%#v) = false, want true", kernel, p)
			}
		})
	}
}

// A []byte ends at its length. What the capacity has after that is not part
// of the input: it does not make the input invalid, and it does not complete
// a character the input ends in the middle of.
func TestValidCapacity(t *testing.T) {
	forEachKernel(func(kernel string) {
		for n := 0; n <= 200; n++ {
			front := strings.Repeat("a", n%2) + strings.Repeat("é", n/2)

			p := []byte(front + "\xff")[:n]
			if !Valid(p) {
				t.Fatalf("%s: Valid(%q) = false with \\xff after its end, want true", kernel, p)
			}

			p = []byte(front + "日")[:n+2]
			if Valid(p) {
				t.Fatalf("%s: Valid(%q) = true with the rest of its last character after its end, want false", kernel, p)
			}
		}
	})
}

// The kernels take the input in blocks and carry what a block ends with over
// to the next one, and they step over ASCII at the start of the input. Put
// every kind of sequence at every place in the blocks, behind ASCII and
// behind longer characters, with nothing, a little and a lot of ASCII after
// it. All of that with a character in front as well, for the ASCII not to be
// the start of the input.
func TestValidBlocks(t *testing.T) {
	sequences := []string{
		"é", "日", "😀",
		// cut short, or without a lead byte
		"\x80", "\xc2", "\xe6\x97", "\xf0\x9f\x98",
		// never valid
		"\xc0\x80", "\xe0\x9f\xbf", "\xed\xa0\x80", "\xf4\x90\x80\x80", "\xff",
	}

	forEachKernel(func(kernel string) {
		for _, start := range []string{"é", ""} {
			for _, filler := range []string{"a", "é", "日"} {
				for at := 0; at < 800; at++ {
					front := start + strings.Repeat("a", at%len(filler)) + strings.Repeat(filler, at/len(filler))

					for _, seq := range sequences {
						for _, after := range []int{0, 9, 150} {
							s := front + seq + strings.Repeat("a", after)
							if got, want := bothValid(t, kernel, s), stdlib.ValidString(s); got != want {
								t.Fatalf("%s: ValidString(%q) = %v, want %v", kernel, s, got, want)
							}
						}
					}
				}
			}
		}
	})
}

// A kernel takes the ASCII at the start of the input in steps of 64 and of 8
// bytes, and what is left of it in one go, where it reads some of the bytes
// twice and some of a short input not at all if it gets that wrong. Put
// every kind of sequence at every place of every short input, with ASCII
// around it.
func TestValidShort(t *testing.T) {
	sequences := []string{
		"", "é", "日", "😀",
		// cut short, or without a lead byte
		"\x80", "\xc2", "\xe6\x97", "\xf0\x9f\x98",
		// never valid
		"\xc0\x80", "\xe0\x9f\xbf", "\xed\xa0\x80", "\xf4\x90\x80\x80", "\xff",
	}

	forEachKernel(func(kernel string) {
		for n := range 90 {
			for _, seq := range sequences {
				for at := 0; at+len(seq) <= n; at++ {
					s := strings.Repeat("a", at) + seq + strings.Repeat("a", n-at-len(seq))
					if got, want := bothValid(t, kernel, s), stdlib.ValidString(s); got != want {
						t.Fatalf("%s: ValidString(%q) = %v, want %v", kernel, s, got, want)
					}
				}
			}
		}
	})
}

// The kernels step over ASCII in the middle of the input as well, 64 bytes
// at a time: the NEON and the AVX2 one after a block that ends in ASCII, the
// AVX-512 one after 1024 bytes of blocks that do, each of them only with
// enough of the input left, and none of them once ASCII was looked for and
// little of it found. Put a sequence in front of a run of ASCII and one
// behind it, at every place in the blocks, for runs that are not stepped
// over, that are, and that are long enough for the steps to go on from a
// multiple of 64. With a character in front, and with text in front that
// has too little ASCII in a row to be worth looking for.
func TestValidSkip(t *testing.T) {
	sequences := []string{
		"é", "日", "😀",
		// cut short, or without a lead byte
		"\x80", "\xc2", "\xe6\x97", "\xf0\x9f\x98",
		// never valid
		"\xc0\x80", "\xe0\x9f\xbf", "\xed\xa0\x80", "\xf4\x90\x80\x80", "\xff",
	}
	mixed := strings.Repeat("é"+strings.Repeat("a", 20), 60)

	forEachKernel(func(kernel string) {
		for _, start := range []string{"é", mixed} {
			for at := range 1100 {
				// every place in a block, and some of the ones in 1024 bytes
				if at >= 200 && at%7 != 0 {
					continue
				}
				front := start + strings.Repeat("a", at)

				for _, run := range []int{70, 300, 1100, 13000} {
					ascii := strings.Repeat("a", run)

					for _, seq := range sequences {
						for _, s := range []string{
							front + seq + ascii + "é" + ascii[:70],
							front + "é" + ascii + seq + ascii[:70],
							front + "é" + ascii + seq,
						} {
							if got, want := bothValid(t, kernel, s), stdlib.ValidString(s); got != want {
								t.Fatalf("%s: ValidString(%q) = %v, want %v", kernel, s, got, want)
							}
						}
					}
				}
			}
		}
	})
}

// What the AVX-512 kernel reads of a short input, and of the end of a longer
// one, depends on where the page ends. Put inputs up against the end of a
// page and across it.
func TestValidPageEnd(t *testing.T) {
	const page = 4096
	buf := make([]byte, 3*page)
	// the end of a page that has a page of buf in front of it and one after it
	end := 2*page - int(uintptr(unsafe.Pointer(unsafe.SliceData(buf)))%page)

	sequences := []string{"a", "é", "日", "😀", "\xc2", "\xe6\x97", "\xf0\x9f\x98", "\xed\xa0\x80"}

	forEachKernel(func(kernel string) {
		for _, seq := range sequences {
			for _, front := range []string{"", "é"} {
				for n := len(front) + len(seq); n <= 140; n++ {
					for at := end - 140; at <= end; at++ {
						in := buf[at : at+n]
						for i := range in {
							in[i] = 'a'
						}
						copy(in, front)
						copy(in[n-len(seq):], seq)

						s := unsafe.String(unsafe.SliceData(in), n)
						if got, want := bothValid(t, kernel, s), stdlib.ValidString(s); got != want {
							t.Fatalf("%s: ValidString(%q) = %v, want %v, %d bytes in front of the end of the page", kernel, s, got, want, end-at)
						}
					}
				}
			}
		}
	})
}

func FuzzValidString(f *testing.F) {
	f.Add("0123456789日本語日本語日本語日abcdefghijklmnopqrstuvwx", uint16(0), uint16(0))
	f.Add("\xf4\x8f\xbf\xbf0123456789abcdef\xed\xa0\x80", uint16(61), uint16(70))
	f.Add("\xe6\x97", uint16(60), uint16(700))

	f.Fuzz(func(t *testing.T, s string, before, between uint16) {
		// the input as it is, and twice in a longer text, with ASCII in front
		// of it and in between: at any place in the blocks of the kernels,
		// and with ASCII for them to skip, behind a character and at the
		// start
		long := "é" + strings.Repeat("a", int(before%1000)) + s + strings.Repeat("a", int(between%1000)) + s

		for _, in := range []string{s, long, long[len("é"):]} {
			want := stdlib.ValidString(in)
			forEachKernel(func(kernel string) {
				if got := bothValid(t, kernel, in); got != want {
					t.Fatalf("%s: ValidString(%q) = %v, want %v", kernel, in, got, want)
				}
			})
		}
	})
}

var ascii100000 = strings.Repeat("0123456789", 10000)
var longStringMostlyASCII string // ~100KB, ~97% ASCII
var longStringJapanese string    // ~100KB, non-ASCII

func init() {
	const japanese = "日本語日本語日本語日"
	var b strings.Builder
	for i := 0; b.Len() < 100_000; i++ {
		if i%100 == 0 {
			b.WriteString(japanese)
		} else {
			b.WriteString("0123456789")
		}
	}
	longStringMostlyASCII = b.String()
	longStringJapanese = strings.Repeat(japanese, 100_000/len(japanese))
}

func BenchmarkValidStringTenASCIIChars(b *testing.B) {
	b.Run("std", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			stdlib.ValidString("0123456789")
		}
	})

	b.Run("simd", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			ValidString("0123456789")
		}
	})
}

func BenchmarkValidString100KASCIIChars(b *testing.B) {
	b.Run("std", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			stdlib.ValidString(ascii100000)
		}
	})

	b.Run("simd", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			ValidString(ascii100000)
		}
	})
}

func BenchmarkValidStringTenJapaneseChars(b *testing.B) {
	b.Run("std", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			stdlib.ValidString("日本語日本語日本語日")
		}
	})

	b.Run("simd", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			ValidString("日本語日本語日本語日")
		}
	})
}

func BenchmarkValidStringLongMostlyASCII(b *testing.B) {
	b.Run("std", func(b *testing.B) {
		b.SetBytes(int64(len(longStringMostlyASCII)))
		for i := 0; i < b.N; i++ {
			stdlib.ValidString(longStringMostlyASCII)
		}
	})

	b.Run("simd", func(b *testing.B) {
		b.SetBytes(int64(len(longStringMostlyASCII)))
		for i := 0; i < b.N; i++ {
			ValidString(longStringMostlyASCII)
		}
	})
}

func BenchmarkValidStringLongJapanese(b *testing.B) {
	b.Run("std", func(b *testing.B) {
		b.SetBytes(int64(len(longStringJapanese)))
		for i := 0; i < b.N; i++ {
			stdlib.ValidString(longStringJapanese)
		}
	})

	b.Run("simd", func(b *testing.B) {
		b.SetBytes(int64(len(longStringJapanese)))
		for i := 0; i < b.N; i++ {
			ValidString(longStringJapanese)
		}
	})
}

func BenchmarkInvalidStringLong(b *testing.B) {
	invalidLongString := "\xe2" + longStringMostlyASCII

	b.Run("std", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			stdlib.ValidString(invalidLongString)
		}
	})

	b.Run("simd", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			ValidString(invalidLongString)
		}
	})
}
