package search_test

import (
	"fmt"

	"github.com/mhr3/veloz/utf8/search"
)

func ExampleMatcher_IndexString() {
	// Under the full case folding a character can match more than one
	m := search.New(search.IgnoreCase)
	fmt.Println(m.IndexString("Die Straße", "STRASSE"))
	// A match has all of a character it has a part of
	fmt.Println(m.IndexString("groß", "s"))

	// Under the simple case folding a character matches one character
	simple := search.New(search.SimpleFold)
	fmt.Println(simple.IndexString("Die Straße", "STRASSE"))
	fmt.Println(simple.IndexString("Die Straße", "STRAẞE"))
	// Output:
	// 4 11
	// 3 5
	// -1 -1
	// 4 11
}

func ExampleMatcher_EqualString() {
	m := search.New(search.IgnoreCase)
	fmt.Println(m.EqualString("Straße", "STRASSE"))
	fmt.Println(search.New(search.SimpleFold).EqualString("Straße", "STRASSE"))
	// Output:
	// true
	// false
}

func ExamplePattern() {
	// A pattern that is searched for more than once is compiled
	p := search.New(search.IgnoreCase).CompileString("strasse")
	for _, text := range []string{"Die Straße", "Die STRASSE", "Der Weg"} {
		fmt.Println(p.IndexString(text))
	}
	// Output:
	// 4 11
	// 4 11
	// -1 -1
}
