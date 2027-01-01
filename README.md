# veloz

[![Go Reference](https://pkg.go.dev/badge/github.com/mhr3/veloz.svg)](https://pkg.go.dev/github.com/mhr3/veloz)
[![Test](https://github.com/mhr3/veloz/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/mhr3/veloz/actions/workflows/test.yml?query=branch%3Amain)

Veloz is a Go library of SIMD-accelerated string operations for ASCII and UTF-8 text: validation,
case-insensitive comparison, and case-insensitive substring search. It is several times faster than
the standard library on the same inputs; see the [benchmarks](#benchmarks).

**arm64 comes first.** SIMD code in the Go ecosystem is mostly written for amd64, and arm64 is often
left with the scalar fallback. Every kernel in veloz has a NEON version, which makes it a good fit
for AWS Graviton, Apple Silicon and other ARM platforms. amd64 is covered too.

**No hand-written assembly.** Hand-rolled assembly is hard to maintain, debug and extend. The
kernels in veloz are written in C with intrinsics and translated to Go assembly by
[gocc](https://github.com/mhr3/gocc), so the source stays readable and the build needs no cgo.

## Features

- High-speed ASCII string validation
- Case-insensitive ASCII string comparison (`EqualFold`)
- Case-insensitive ASCII substring search (`IndexFold`)
- Search for any byte of a set in ASCII text (`IndexAny`)
- Fast UTF-8 validation
- Case-insensitive UTF-8 substring search and comparison, under the full and the simple case folding of Unicode (`utf8/search`)
- SIMD support for amd64 (AVX-512, AVX2, SSE4.1) and arm64 (NEON)
- Pure Go fallback for other architectures

## Installation

```sh
go get github.com/mhr3/veloz
```

## Usage

### ASCII Operations

The `ascii` package validates, compares and searches ASCII text. Its functions take `[]byte`, like
those of the standard `bytes` package, and each has a variant with a `String` suffix that takes
strings:

```go
package main

import (
    "fmt"

    "github.com/mhr3/veloz/ascii"
)

func main() {
    // Check if a string contains only ASCII characters
    fmt.Println(ascii.ValidString("Hello, World!"))  // true
    fmt.Println(ascii.ValidString("Hello, 世界!"))   // false

    // Case-insensitive string comparison
    fmt.Println(ascii.EqualFoldString("Hello", "HELLO"))   // true
    fmt.Println(ascii.EqualFoldString("Hello", "World"))   // false

    // Case-insensitive substring search
    fmt.Println(ascii.IndexFoldString("Hello, World!", "WORLD"))  // 7
    fmt.Println(ascii.IndexFoldString("Hello, World!", "foo"))    // -1

    // First byte that is one of a set
    fmt.Println(ascii.IndexAnyString("key = value", "=:"))  // 4

    // The same for a []byte
    fmt.Println(ascii.IndexFold([]byte("Hello, World!"), []byte("WORLD")))  // 7
}
```

The package also has `HasPrefixFold` and `HasSuffixFold`, `IndexNonASCII`, `ContainsAny`, and
`ByteSet`, a set of bytes that is built once and searched for many times. Its `Inverted` method
gives the set of all other bytes, which finds the first byte that is not in a set.

### UTF-8 Validation

The `utf8` package validates UTF-8, in strings and in byte slices:

```go
package main

import (
    "fmt"

    "github.com/mhr3/veloz/utf8"
)

func main() {
    // Validate UTF-8 strings
    fmt.Println(utf8.ValidString("Hello, 世界!"))           // true
    fmt.Println(utf8.ValidString("Valid UTF-8 string"))    // true
    fmt.Println(utf8.ValidString("\xff"))                  // false (invalid UTF-8)

    // The same for a []byte
    fmt.Println(utf8.Valid([]byte("Hello, 世界!")))         // true
}
```

### UTF-8 Search

The `utf8/search` package finds a string in UTF-8 text regardless of case. Its API mirrors
`golang.org/x/text/search`, but it matches by Unicode case folding rather than by the collation
rules of a language:

```go
package main

import (
    "fmt"

    "github.com/mhr3/veloz/utf8/search"
)

func main() {
    // Full case folding: a character can match several, so ß matches "ss"
    m := search.New(search.IgnoreCase)
    fmt.Println(m.IndexString("Die Straße", "STRASSE"))  // 4 11
    fmt.Println(m.EqualString("Straße", "STRASSE"))      // true

    // Simple case folding: a character matches exactly one character
    simple := search.New(search.SimpleFold)
    fmt.Println(simple.IndexString("Die Straße", "STRASSE"))  // -1 -1
    fmt.Println(simple.IndexString("Die Straße", "STRAẞE"))   // 4 11

    // Compile a pattern that is searched for more than once
    p := m.CompileString("strasse")
    fmt.Println(p.IndexString("Die Straße"))           // 4 11
    fmt.Println(p.Index([]byte("Die STRASSE")))        // 4 11
}
```

A few things to know:

- A search returns the start and the end of the match as byte offsets, or `-1, -1`. The end is
  needed because a match can be shorter or longer than the pattern: "ß" is two bytes and matches
  "ss", and "SS".
- `IgnoreCase` is the full case folding of Unicode, and `SimpleFold` the simple one, which is what
  `strings.EqualFold` uses. The tables are those of Unicode 17.0.0.
- Text is not normalized: a precomposed "é" does not match an "e" followed by a combining acute
  accent. Bytes that are not valid UTF-8 match only themselves.
- A search does not allocate, and a compiled `Pattern` is safe for concurrent use.
- If ASCII case folding is all you need, use `ascii.IndexFold`: it has no setup to do for a
  pattern, and it is faster, most of all on short text.

## Benchmarks

Throughput on one core. *naive* is what you would use without veloz: the standard library where it
has the function (`strings.EqualFold`, `strings.IndexAny`, `unicode/utf8.ValidString`), and a Go
implementation without SIMD where it has none.

| Function           | CPU        | naive (MB/s) | veloz (MB/s) | Speedup |
|--------------------|------------|--------------|--------------|---------|
| ascii.ValidString  | AMD Zen 3  | 8,905        | 119,152      | 13.4x   |
| ascii.EqualFold    | AMD Zen 3  | 2,268        | 33,342       | 14.7x   |
| ascii.IndexFold    | AMD Zen 3  | 6,359        | 45,606       | 7.2x    |
| ascii.IndexAny     | AMD Zen 3  | 3,305        | 26,172       | 7.9x    |
| utf8.ValidString   | AMD Zen 3  | 1,535        | 14,387       | 9.4x    |
| search.IndexString | AMD Zen 3  |   131        | 38,387       | 293.0x  |
| ascii.ValidString  | AMD Zen 5  | 11,899       | 185,774      | 15.6x   |
| ascii.EqualFold    | AMD Zen 5  | 3,344        | 51,082       | 15.3x   |
| ascii.IndexFold    | AMD Zen 5  | 9,007        | 68,491       | 7.6x    |
| ascii.IndexAny     | AMD Zen 5  | 3,874        | 41,099       | 10.6x   |
| utf8.ValidString   | AMD Zen 5  | 2,338        | 78,415       | 33.5x   |
| search.IndexString | AMD Zen 5  |   252        | 58,625       | 232.6x  |
| ascii.ValidString  | Graviton 2 | 5,330        | 33,768       | 6.3x    |
| ascii.EqualFold    | Graviton 2 |   708        | 10,963       | 15.5x   |
| ascii.IndexFold    | Graviton 2 | 2,638        | 12,250       | 4.6x    |
| ascii.IndexAny     | Graviton 2 | 1,203        | 8,896        | 7.4x    |
| utf8.ValidString   | Graviton 2 |   678        | 4,514        | 6.7x    |
| search.IndexString | Graviton 2 |    56        | 6,216        | 111.0x  |
| ascii.ValidString  | Apple M2   | 12,187       | 90,323       | 7.4x    |
| ascii.EqualFold    | Apple M2   | 1,950        | 31,952       | 16.4x   |
| ascii.IndexFold    | Apple M2   | 7,251        | 41,168       | 5.7x    |
| ascii.IndexAny     | Apple M2   | 2,852        | 25,595       | 9.0x    |
| utf8.ValidString   | Apple M2   | 2,000        | 12,558       | 6.3x    |
| search.IndexString | Apple M2   |   172        | 22,621       | 131.5x  |

The `search.IndexString` rows search 4 KB of Cyrillic text for a pattern that is not in it, with a
compiled pattern under the full case folding (`BenchmarkPattern/Cyrillic/Miss/Full`). The standard
library has no such search, so naive is the package's own Go implementation, a build with
`-tags noasm`. On ASCII text the Go implementation is about twice as fast, and the kernels are as
fast as they are on Cyrillic.

## Acknowledgements

The search approach of `utf8/search`, and the case folds in its SIMD kernels, come from
[StringZilla](https://github.com/ashvardanian/StringZilla).
