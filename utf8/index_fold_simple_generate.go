package utf8

// The simple-fold generator is deliberately separate from generate.go: these
// inputs and outputs can be moved into their own Go package without bringing
// along any full-fold source or generated assembly.

//go:generate go run csrc/gen_index_fold_simple.go
//go:generate go run github.com/mhr3/gocc/cmd/gocc@v0.31.1 csrc/index_fold_simple_neon.c -l -p utf8 -o ./ -a arm64 -O3 --with-internal-functions
