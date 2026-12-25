//go:build ignore

// gen_fold_tables makes fold_tables_generated.go, the case foldings of
// Unicode, from CaseFolding.txt: the full one of its C and F records, and the
// simple one of its C and S records. It is run in the directory of the
// package.
package main

import (
	"bufio"
	"bytes"
	"fmt"
	"go/format"
	"os"
	"strconv"
	"strings"
)

type mapping struct {
	source  uint64
	targets []uint64
}

func main() {
	in, err := os.Open("csrc/CaseFolding.txt")
	check(err)
	defer in.Close()

	// The version of Unicode the file is of, from its first line
	var version string
	var full, simple []mapping
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		if version == "" {
			if _, err := fmt.Sscanf(scanner.Text(), "# CaseFolding-%s", &version); err != nil {
				panic("CaseFolding.txt does not start with its name: " + scanner.Text())
			}
			version = strings.TrimSuffix(version, ".txt")
		}
		line, _, _ := strings.Cut(scanner.Text(), "#")
		fields := strings.Split(line, ";")
		if len(fields) < 3 {
			continue
		}
		source, err := strconv.ParseUint(strings.TrimSpace(fields[0]), 16, 32)
		check(err)
		record := mapping{source: source}
		for _, field := range strings.Fields(fields[2]) {
			target, err := strconv.ParseUint(field, 16, 32)
			check(err)
			record.targets = append(record.targets, target)
		}

		// The records of the Turkic languages, T, are in neither folding
		status := strings.TrimSpace(fields[1])
		if status == "C" || status == "F" {
			if len(record.targets) > 3 {
				panic("a rune folds to more than three: " + line)
			}
			full = append(full, record)
		}
		if status == "C" || status == "S" {
			if len(record.targets) != 1 {
				panic("a rune does not fold to one under the simple folding: " + line)
			}
			if len(simple) != 0 && simple[len(simple)-1].source >= source {
				panic("CaseFolding.txt is not in the order of the runes")
			}
			simple = append(simple, record)
		}
	}
	check(scanner.Err())

	// What a rune folds to under the simple folding folds to itself
	folds := make(map[uint64]bool, len(simple))
	for _, record := range simple {
		folds[record.source] = true
	}
	for _, record := range simple {
		if folds[record.targets[0]] {
			panic(fmt.Sprintf("U+%04X folds to U+%04X, which folds on", record.source, record.targets[0]))
		}
	}

	var out bytes.Buffer
	fmt.Fprintln(&out, "// Code generated from csrc/CaseFolding.txt by csrc/gen_fold_tables.go; DO NOT EDIT.")
	fmt.Fprintln(&out)
	fmt.Fprintln(&out, "package search")
	fmt.Fprintln(&out)
	fmt.Fprintln(&out, "// UnicodeVersion is the Unicode version from which the tables in this package are derived.")
	fmt.Fprintf(&out, "const UnicodeVersion = %q\n", version)
	fmt.Fprintln(&out)
	fmt.Fprintln(&out, "// unicodeFullFold is the full case folding: the C and F records.")
	fmt.Fprintln(&out, "var unicodeFullFold = map[rune]foldMapping{")
	for _, record := range full {
		targets := [3]uint64{}
		copy(targets[:], record.targets)
		fmt.Fprintf(&out, "0x%X: {runes: [3]uint32{0x%X, 0x%X, 0x%X}, count: %d},\n",
			record.source, targets[0], targets[1], targets[2], len(record.targets))
	}
	fmt.Fprintln(&out, "}")
	fmt.Fprintln(&out)
	fmt.Fprintln(&out, "// unicodeSimpleFold is the simple case folding: the C and S records, in the")
	fmt.Fprintln(&out, "// order of the runes.")
	fmt.Fprintln(&out, "var unicodeSimpleFold = [...]simpleFoldMapping{")
	for _, record := range simple {
		fmt.Fprintf(&out, "{source: 0x%X, target: 0x%X},\n", record.source, record.targets[0])
	}
	fmt.Fprintln(&out, "}")

	formatted, err := format.Source(out.Bytes())
	check(err)
	check(os.WriteFile("fold_tables_generated.go", formatted, 0o644))
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
