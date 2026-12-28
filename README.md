# veloz

[![Go Reference](https://pkg.go.dev/badge/github.com/mhr3/veloz.svg)](https://pkg.go.dev/github.com/mhr3/veloz)
[![Test](https://github.com/mhr3/veloz/actions/workflows/test.yml/badge.svg?branch=main)](https://github.com/mhr3/veloz/actions/workflows/test.yml?query=branch%3Amain)

Veloz is a high-performance SIMD-accelerated library for ASCII and UTF-8 string operations in Go. It provides fast validation and case-insensitive string matching, leveraging SIMD instructions on supported architectures for significant performance improvements over standard library implementations.

While amd64 SIMD optimizations are becoming common in the Go ecosystem, arm64 (NEON) support is often overlooked. Veloz focuses on providing first-class SIMD acceleration for arm64, making it ideal for deployment on ARM-based servers like AWS Graviton, Apple Silicon, and other ARM platforms.

Another motivation for veloz is maintainability. Many Go packages rely on hand-rolled assembly for performance-critical code, which is notoriously difficult to maintain, debug, and extend. By writing SIMD implementations in C and transpiling them to Go assembly using [gocc](https://github.com/mhr3/gocc), veloz keeps the source code readable and maintainable while still delivering native performance.

## Features

- High-speed ASCII string validation
- Case-insensitive ASCII string comparison (`EqualFold`)
- Case-insensitive ASCII substring search (`IndexFold`)
- Fast UTF-8 validation
- Case-insensitive UTF-8 substring search and comparison, under the full and the simple case folding of Unicode (`utf8/search`)
- SIMD support for amd64 (AVX-512, AVX2, SSE4.1) and arm64 (NEON)
- Pure Go fallback for other architectures

## Installation

To install the library, use `go get`:

```sh
go get github.com/mhr3/veloz
```

## Usage

### ASCII Operations

The `ascii` package provides functions for validating and searching ASCII text. A function takes
its text as a `[]byte`, as the ones of the standard `bytes` package do, and has a form with a
`String` suffix for strings:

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

    // The same for a []byte
    fmt.Println(ascii.IndexFold([]byte("Hello, World!"), []byte("WORLD")))  // 7
}
```

### UTF-8 Validation

The `utf8` package provides fast UTF-8 validation, of strings and of byte slices:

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

The `utf8/search` package finds a string in UTF-8 text without regard to case. Its interface is the
one of `golang.org/x/text/search`, with the case foldings of Unicode in place of the collation of a
language:

```go
package main

import (
    "fmt"

    "github.com/mhr3/veloz/utf8/search"
)

func main() {
    // Under the full case folding a character can match more than one: ß matches "ss"
    m := search.New(search.IgnoreCase)
    fmt.Println(m.IndexString("Die Straße", "STRASSE"))  // 4 11
    fmt.Println(m.EqualString("Straße", "STRASSE"))      // true

    // Under the simple case folding a character matches one character
    simple := search.New(search.SimpleFold)
    fmt.Println(simple.IndexString("Die Straße", "STRASSE"))  // -1 -1
    fmt.Println(simple.IndexString("Die Straße", "STRAẞE"))   // 4 11

    // A pattern that is searched for more than once is compiled
    p := m.CompileString("strasse")
    fmt.Println(p.IndexString("Die Straße"))           // 4 11
    fmt.Println(p.Index([]byte("Die STRASSE")))        // 4 11
}
```

## Benchmarks

| Function           | CPU        | naive (MB/s) | veloz (MB/s) | Speedup |
|--------------------|------------|--------------|--------------|---------|
| ascii.ValidString  | AMD Zen 3  | 8,905        | 119,152      | 13.4x   |
| ascii.EqualFold    | AMD Zen 3  | 2,268        | 33,342       | 14.7x   |
| ascii.IndexFold    | AMD Zen 3  | 6,359        | 45,606       | 7.2x    |
| ascii.IndexAny     | AMD Zen 3  | 3,305        | 26,172       | 7.9x    |
| utf8.ValidString   | AMD Zen 3  | 1,535        | 14,387       | 9.4x    |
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
| search.IndexString | Graviton 4 |   141        | 14,787       | 104.9x  |
| ascii.ValidString  | Apple M2   | 12,187       | 90,323       | 7.4x    |
| ascii.EqualFold    | Apple M2   | 1,950        | 31,952       | 16.4x   |
| ascii.IndexFold    | Apple M2   | 7,251        | 41,168       | 5.7x    |
| ascii.IndexAny     | Apple M2   | 2,852        | 25,595       | 9.0x    |
| utf8.ValidString   | Apple M2   | 2,000        | 12,558       | 6.3x    |

The `search.IndexString` rows are a compiled pattern under the full case folding on 4 KB of Cyrillic
text without the needle (`BenchmarkPattern/Cyrillic/Miss/Full`), and naive is the search of the
package in Go alone, a build with `-tags noasm`. On ASCII text that search is about twice as fast,
and the kernels are as fast as on Cyrillic.
