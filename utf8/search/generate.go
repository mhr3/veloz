//go:generate go run github.com/mhr3/gocc/cmd/gocc@v0.31.1 csrc/scan_avx2.c -l -p search -o ./ -a avx2 -O3
//go:generate go run github.com/mhr3/gocc/cmd/gocc@v0.31.1 csrc/scan_neon.c -l -p search -o ./ -a arm64 -O3
//go:generate go run csrc/gen_fold_tables.go

package search
