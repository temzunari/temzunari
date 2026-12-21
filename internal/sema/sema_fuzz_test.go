package sema_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func FuzzSema(f *testing.F) {
	f.Add("function main() {}")
	f.Add("type Pair<T> struct { a: T\n b: T }\nfunction main() { const p = Pair<Int32>(a: 1i32, b: 2i32); }")
	f.Add(`type E enum {
    A(Int32)
    B
}
function f(e: E): Int32 {
    return switch (e) {
    case E.A(x): x
    case E.B: 0i32
    };
}
function main() {}`)
	f.Add("macro id($x: expr) { return $x; }\nfunction main() { const v = id!(1i32 + 2i32); }")
	f.Add(`comptime function fib(n: Int32): Int32 {
    if (n <= 1i32) { return n; }
    return fib(n: n - 1i32) + fib(n: n - 2i32);
}
function main() { const x = fib(n: 5i32); }`)
	f.Add("function main() { var x = 1i32; defer { return; } x += 1i32; }")

	f.Fuzz(func(_ *testing.T, src string) {
		const maxFuzzSrcBytes = 8192
		if len(src) > maxFuzzSrcBytes {
			return
		}

		fileSet := source.NewFileSet()
		srcFile := fileSet.Add("fuzz.tmznr", src)
		bag := diag.NewBag()

		tree, parseErr := parser.Parse(srcFile, bag)
		if parseErr != nil || tree == nil {
			return
		}

		astFile, lowerErr := ast.Lower(tree, bag)
		if lowerErr != nil || astFile == nil {
			return
		}

		_, semaErr := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
			Loader:          nil,
			EntryModulePath: "",
			RequireMain:     false,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		})
		if semaErr != nil {
			return
		}
	})
}
