package mono_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func FuzzMono(f *testing.F) {
	f.Add("function id<T>(x: T): T { return x; }\nfunction main() { const a = id(x: 1i32); const b = id(x: true); }")
	f.Add(`type Box<T> struct { v: T }
function wrap<T>(x: T): Box<T> { return Box<T>(v: x); }
function main() { const b = wrap(x: 42i64); }`)
	f.Add(`trait Show { function val(self: Self): Int32; }
implement Show for Int32 { function val(self: Int32): Int32 { return self; } }
function run<T>(x: T): Int32 where T: Show { return x.val(); }
function main() { const r = run(x: 7i32); }`)
	f.Add("type Option<T> enum { Some(T)\n None }\nfunction main() { const o = Option<Int32>.Some(1i32); }")

	f.Fuzz(func(_ *testing.T, src string) {
		const maxFuzzSrcBytes = 8192
		if len(src) > maxFuzzSrcBytes {
			return
		}

		fileSet := source.NewFileSet()
		srcFile := fileSet.Add("mono_fuzz.tmznr", src)
		bag := diag.NewBag()

		tree, parseErr := parser.Parse(srcFile, bag)
		if parseErr != nil || tree == nil {
			return
		}

		astFile, lowerErr := ast.Lower(tree, bag)
		if lowerErr != nil || astFile == nil {
			return
		}

		prog, semaErr := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
			Loader:          nil,
			EntryModulePath: "main",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		})
		if semaErr != nil || bag.HasErrors() {
			return
		}

		_, monoErr := mono.Collect(prog)
		if monoErr != nil {
			return
		}
	})
}
