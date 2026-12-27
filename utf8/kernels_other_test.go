//go:build (!amd64 && !arm64) || noasm

package utf8

// forEachKernel calls fn for every kernel of ValidString this CPU can run:
// there is none here, and ValidString is the one of the standard library.
func forEachKernel(fn func(kernel string)) {
	fn("go")
}
