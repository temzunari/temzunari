package parser_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

func FuzzParse(f *testing.F) {
	seeds := []string{
		"",
		"function main() {}\n",
		"import std.fmt;\ntype Pair<T> struct { a: T, b: T }\n",
		"function f(x: Int32): Int32 { switch (x) { case 0i32: return 1i32; default: return x; } }\n",
		"function broken( { var x = [1, 2, ; switch ( }",
		"type E enum { A(x: Int32), B }\nimplement<T> E where T: Ord { function g(self: *const Self) {} }\n",
		"(((((({{{{{{[[[[[[",
	}

	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		fileSet := source.NewFileSet()
		file := fileSet.Add("fuzz.tmznr", input)
		bag := diag.NewBag()

		tree, err := parser.Parse(file, bag)
		if err != nil {
			t.Fatalf("Parse returned unexpected internal error: %v", err)
		}

		if tree == nil || tree.Root() == nil {
			t.Fatal("Parse returned nil tree or root")
		}

		got, textErr := tree.Text()
		if textErr != nil {
			t.Fatalf("tree.Text unexpected error: %v", textErr)
		}

		if got != input {
			t.Fatalf("lossless CST invariant violated: got len=%d, want len=%d", len(got), len(input))
		}
	})
}
