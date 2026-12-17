package ast_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

func FuzzParseAndLower(f *testing.F) {
	seeds := []string{
		"",
		"function main() { const x = 1i32 + 2i32; }\n",
		"type S struct { x: Int32\n y: Bool }\n",
		"macro m!(a: Expr) { quote { a } }\n",
		"function f() { defer { x(); } errdefer { y(); } const z = call(a: 1i32)?; }\n",
		"function broken(x: , ) { for (;;) { break 'outer; } }\n",
	}

	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		fileSet := source.NewFileSet()
		file := fileSet.Add("fuzz.tmznr", input)
		bag := diag.NewBag()

		tree, parseErr := parser.Parse(file, bag)
		if parseErr != nil {
			t.Fatalf("Parse unexpected error: %v", parseErr)
		}

		astFile, lowerErr := ast.Lower(tree, bag)
		if lowerErr != nil {
			t.Fatalf("ast.Lower unexpected error: %v", lowerErr)
		}

		if astFile == nil {
			t.Fatal("ast.Lower returned nil file")
		}
	})
}
