//go:build (!arm64 && !amd64) || noasm

package search

// compiled is what a search has to know of its needle: nothing, without a
// kernel.
type compiled struct{}

func (p *Pattern) compile() {}

// indexOnce is the search for a needle that is not compiled.
func indexOnce(haystack, needle string, simple bool) (start, end int) {
	return indexSerial(haystack, needle, simple)
}

// index is the search for the needle under its folding.
func (p *Pattern) index(haystack string) (start, end int) {
	return indexSerial(haystack, p.needle, p.simple)
}
