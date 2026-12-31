package search

// The search by a hash of what the needle folds to, after Rabin and Karp.
//
// A search that compares the needle at each place it could be at takes as
// long as the needle is for one of them, and a haystack can have such places
// all over it without the needle: "bcbc" on and on, for a needle that is the
// same with a "c" behind it. This search goes through the haystack once,
// whatever is in it. It is no faster than a search in Go alone at its best,
// so the other searches come to it where their candidates have cost them
// more than that (spending).

// The multiplier of the hash: the prime of the FNV hash of 64 bits, as the
// Rabin-Karp search of Go (internal/bytealg) has the one of 32 bits for its
// hash of bytes. The hash is of runes, which have 21 bits: in 32 bits two
// texts of two runes can have the same hash, and a haystack the hash of the
// needle at each place that has most of the needle. In 64 bits it takes
// texts that are worked out for the multiplier.
const primeRK = 1099511628211

// indexRabinKarp is the search for a needle, which is not empty, under a
// folding: for the runes it folds to, among the ones the haystack folds to
// from a place on, which a character starts at. The hash of the runes of the
// needle is compared with the one of as many runes of the haystack, the
// window, which takes a rune and leaves its first one at each step. The
// needle is compared where the two are the same.
func indexRabinKarp(fold *foldPages, haystack, needle string, from int) (start, end int) {
	// The hash of the needle, and the multiplier to the number of its runes:
	// what the first rune of a window is taken out of the hash with
	var want, power uint64 = 0, 1
	runes := 0
	for rest := needle; len(rest) != 0; {
		folded, size := fold.first(rest)
		rest = rest[size:]
		for ; folded != 0; folded >>= runeBits {
			want = want*primeRK + uint64(folded.first())
			power *= primeRK
			runes++
		}
	}

	// The haystack is folded up to a place, and ahead are the runes of the
	// character in front of it that the window has not taken yet
	var hash uint64
	var ahead foldedRunes
	var size int
	folded := from
	for range runes {
		if ahead == 0 {
			if folded == len(haystack) {
				return -1, -1
			}
			ahead, size = fold.first(haystack[folded:])
			folded += size
		}
		hash = hash*primeRK + uint64(ahead.first())
		ahead >>= runeBits
	}

	// The window starts in the character at start, which ends at end, with
	// the first of the runes in first
	var first foldedRunes
	end = from
	for {
		if first == 0 {
			start = end
			first, size = fold.first(haystack[start:])
			end = start + size
		}
		if hash == want {
			if length, ok := matchForward(fold, needle, haystack[end:], first); ok {
				return start, end + length
			}
		}

		if ahead == 0 {
			if folded == len(haystack) {
				return -1, -1
			}
			ahead, size = fold.first(haystack[folded:])
			folded += size
		}
		hash = hash*primeRK + uint64(ahead.first()) - power*uint64(first.first())
		ahead >>= runeBits
		first >>= runeBits
	}
}

// spending is what a search has compared at the candidates that were no
// match, in bytes, less one for each byte of the haystack it has got further
// by since. A candidate takes a rune or two to turn down in most texts, and as
// much as the needle is long in one that has the needle over and over
// without its end: there the search is the faster one that takes the
// haystack once (indexRabinKarp), and what has been spent is how far behind
// that one the search is.
type spending struct {
	bytes, at int
}

// A search can be behind by a few needles compared whole, and by what the
// candidates of a short needle take in passing.
const (
	spendingNeedles = 4
	spendingSlack   = 1024
)

// add takes what was compared at a candidate at a place of the haystack,
// and reports whether the search is too far behind for its needle. A place
// the search has been past already is no further.
func (s *spending) add(at, compared int, needle string) bool {
	if at > s.at {
		s.bytes = max(0, s.bytes-(at-s.at))
		s.at = at
	}
	s.bytes += compared
	return s.bytes > spendingNeedles*len(needle)+spendingSlack
}
