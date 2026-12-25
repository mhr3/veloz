//go:build unix && (arm64 || amd64) && !noasm

package search

import (
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

// The probe kernel reads eight bytes of the haystack at a place that has the
// three bytes. A haystack that ends where a page does, with no page behind
// it, has them all in it.
func TestIndexProbesAtPageEnd(t *testing.T) {
	pageSize := syscall.Getpagesize()
	pages, err := syscall.Mmap(-1, 0, 2*pageSize, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		t.Skipf("no pages: %v", err)
	}
	defer syscall.Munmap(pages)
	if err := syscall.Mprotect(pages[pageSize:], syscall.PROT_NONE); err != nil {
		t.Skipf("no page without access: %v", err)
	}

	for _, needle := range []string{"ab", "Größe", "ПРИЁМ", "queue length exceeded"} {
		for _, folding := range testFoldings {
			pattern := folding.m.CompileString(needle)
			// Under the simple folding the first of them is found by its bytes
			if !pattern.probed && pattern.kind != kindBytes && hasProbeKernel() {
				t.Fatalf("the needle %q has no probes", needle)
			}
			// The needle at the end, and its start without the rest of it
			for _, ending := range []string{needle, needle[:len(needle)-1], needle[:2]} {
				for length := len(ending); length < 4*probeStep; length++ {
					text := pages[pageSize-length : pageSize]
					copy(text, strings.Repeat("-", length-len(ending))+ending)
					haystack := unsafe.String(&text[0], length)

					start, end := pattern.IndexString(haystack)
					if wantStart, wantEnd := folding.reference(haystack, needle); start != wantStart || end != wantEnd {
						t.Fatalf("the pattern %q in %q = %d, %d, want %d, %d", needle, haystack, start, end, wantStart, wantEnd)
					}
				}
			}
		}
	}
}
