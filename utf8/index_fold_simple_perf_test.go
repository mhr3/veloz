//go:build (arm64 || amd64) && !noasm

package utf8

import (
	"os"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestIndexFoldSimpleScriptPerformance is opt-in because performance gates are
// inappropriate on shared CI workers. Run it on an otherwise idle target with:
//
//	VELOZ_INDEX_FOLD_SIMPLE_PERF=1 go test ./utf8 -run TestIndexFoldSimpleScriptPerformance -v
func TestIndexFoldSimpleScriptPerformance(t *testing.T) {
	if os.Getenv("VELOZ_INDEX_FOLD_SIMPLE_PERF") != "1" {
		t.Skip("set VELOZ_INDEX_FOLD_SIMPLE_PERF=1 to run the per-script 90% throughput gate")
	}

	oldProcs := runtime.GOMAXPROCS(1)
	defer runtime.GOMAXPROCS(oldProcs)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	for _, script := range indexFoldScriptBenchmarks {
		repeat := 4096/len(script.body) + 1
		body := strings.Repeat(script.body, repeat)
		for _, workload := range []struct {
			name     string
			haystack string
		}{
			{name: "Match", haystack: body + script.match},
			{name: "Miss", haystack: body},
		} {
			t.Run(script.name+"/"+workload.name, func(t *testing.T) {
				ratios := make([]float64, 5)
				for sample := range ratios {
					var full, simple float64
					if sample&1 == 0 {
						full = measureIndexFold(IndexFold, workload.haystack, script.needle)
						simple = measureIndexFold(IndexFoldSimple, workload.haystack, script.needle)
					} else {
						simple = measureIndexFold(IndexFoldSimple, workload.haystack, script.needle)
						full = measureIndexFold(IndexFold, workload.haystack, script.needle)
					}
					ratios[sample] = full / simple
				}
				sort.Float64s(ratios)
				ratio := ratios[len(ratios)/2]
				t.Logf("simple/full throughput: %.1f%%", ratio*100)
				if ratio < 0.90 {
					t.Fatalf("simple folding reached %.1f%% of full-fold throughput; want at least 90%%", ratio*100)
				}
			})
		}
	}
}

func measureIndexFold(fn func(string, string) int, haystack, needle string) float64 {
	iterations := 1
	for {
		start := time.Now()
		for range iterations {
			indexFoldSimpleBenchmarkSink = fn(haystack, needle)
		}
		elapsed := time.Since(start)
		if elapsed >= 15*time.Millisecond {
			return float64(elapsed) / float64(iterations)
		}
		if elapsed == 0 {
			iterations *= 100
			continue
		}
		scale := int((15*time.Millisecond)/elapsed) + 1
		if scale < 2 {
			scale = 2
		}
		iterations *= scale
	}
}
