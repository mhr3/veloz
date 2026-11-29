//go:build ignore

// gen_index_fold_simple converts the Unicode CaseFolding.txt C and S records
// into the compact one-to-one tables shared by the C and Go implementations.
package main

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type mapping struct {
	source uint64
	target uint64
}

func main() {
	in, err := os.Open("csrc/CaseFolding.txt")
	check(err)
	defer in.Close()

	var mappings []mapping
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || line[0] == '#' {
			continue
		}
		fields := strings.Split(line, ";")
		if len(fields) < 3 {
			continue
		}
		status := strings.TrimSpace(fields[1])
		if status != "C" && status != "S" {
			continue
		}
		targets := strings.Fields(fields[2])
		if len(targets) != 1 {
			panic("simple case-fold record is not one-to-one: " + line)
		}
		source, err := strconv.ParseUint(strings.TrimSpace(fields[0]), 16, 32)
		check(err)
		target, err := strconv.ParseUint(targets[0], 16, 32)
		check(err)
		if len(mappings) != 0 && mappings[len(mappings)-1].source >= source {
			panic("CaseFolding.txt is not ordered by source code point")
		}
		mappings = append(mappings, mapping{source: source, target: target})
	}
	check(scanner.Err())
	sources := make(map[uint64]bool, len(mappings))
	for _, mapping := range mappings {
		sources[mapping.source] = true
	}
	for _, mapping := range mappings {
		if sources[mapping.target] {
			panic(fmt.Sprintf("simple fold mapping is not canonical: U+%04X -> U+%04X", mapping.source, mapping.target))
		}
	}

	writeC(mappings)
	writeGo(mappings)
}

func writeC(mappings []mapping) {
	out, err := os.Create("csrc/index_fold_simple_table.inc")
	check(err)

	fmt.Fprintln(out, "/* Code generated from CaseFolding.txt by gen_index_fold_simple.go; DO NOT EDIT. */")
	fmt.Fprintln(out, "static const uint32_t simple_fold_sources[] = {")
	for i, m := range mappings {
		if i%8 == 0 {
			fmt.Fprint(out, "    ")
		}
		fmt.Fprintf(out, "0x%Xu,", m.source)
		if i%8 == 7 || i == len(mappings)-1 {
			fmt.Fprintln(out)
		} else {
			fmt.Fprint(out, " ")
		}
	}
	fmt.Fprintln(out, "};")
	fmt.Fprintln(out, "static const uint32_t simple_fold_targets[] = {")
	for i, m := range mappings {
		if i%8 == 0 {
			fmt.Fprint(out, "    ")
		}
		fmt.Fprintf(out, "0x%Xu,", m.target)
		if i%8 == 7 || i == len(mappings)-1 {
			fmt.Fprintln(out)
		} else {
			fmt.Fprint(out, " ")
		}
	}
	fmt.Fprintln(out, "};")
	check(out.Close())
}

func writeGo(mappings []mapping) {
	out, err := os.Create("index_fold_simple_table_generated.go")
	check(err)

	fmt.Fprintln(out, "// Code generated from csrc/CaseFolding.txt by gen_index_fold_simple.go; DO NOT EDIT.")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "package utf8")
	fmt.Fprintln(out)
	fmt.Fprintln(out, "var unicodeSimpleFold = [...]simpleFoldMapping{")
	for _, m := range mappings {
		fmt.Fprintf(out, "\t{source: 0x%X, target: 0x%X},\n", m.source, m.target)
	}
	fmt.Fprintln(out, "}")
	check(out.Close())
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}
