//go:build (!amd64 && !arm64) || noasm

package utf8

import stdlib "unicode/utf8"

func Valid(p []byte) bool {
	return stdlib.Valid(p)
}

func ValidString(s string) bool {
	return stdlib.ValidString(s)
}
