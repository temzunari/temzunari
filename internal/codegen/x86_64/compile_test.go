package x86_64_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const codegenSampleSrc = `function fib(n: Int32): Int32 {
    if (n <= 1i32) {
        return n;
    }
    var a = 0i32;
    var b = 1i32;
    for (var i = 2i32; i <= n; i++) {
        const next = a + b;
        a = b;
        b = next;
    }
    return b;
}

function main() {
    const res = fib(n: 20i32);
    if (res != 6765i32) {
        return;
    }
}
`

func buildIRForCodegen(tb testing.TB, src string, mode mir.BuildMode) *ir.Module {
	tb.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("codegen_test.tmznr", src)
	bag := diag.NewBag()

	tree, parseErr := parser.Parse(srcFile, bag)
	if parseErr != nil {
		tb.Fatalf("parse failed: %v", parseErr)
	}

	astFile, lowerErr := ast.Lower(tree, bag)
	if lowerErr != nil {
		tb.Fatalf("ast lower failed: %v", lowerErr)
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
		tb.Fatalf("sema failed: err=%v diags=%v", semaErr, bag.Diagnostics())
	}

	unit, monoErr := mono.Collect(prog)
	if monoErr != nil {
		tb.Fatalf("mono failed: %v", monoErr)
	}

	layouts := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, mirErr := mir.Build(unit, layouts, mode)
	if mirErr != nil {
		tb.Fatalf("mir build failed: %v", mirErr)
	}

	irMod, irErr := ir.LowerFromMIR(mirProg, layouts)
	if irErr != nil {
		tb.Fatalf("ir lower failed: %v", irErr)
	}

	if mode != mir.ModeDebug {
		optErr := ir.OptimizeAndVerify(irMod, ir.OptRelease)
		if optErr != nil {
			tb.Fatalf("ir optimize failed: %v", optErr)
		}
	}

	return irMod
}

func TestCompileIRModule(t *testing.T) {
	t.Parallel()

	modes := []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast}

	for _, mode := range modes {
		t.Run(mode.String(), func(t *testing.T) {
			t.Parallel()

			irMod := buildIRForCodegen(t, codegenSampleSrc, mode)

			compiled, err := x86_64.Compile(irMod)
			if err != nil {
				t.Fatalf("x86_64.Compile(%s) failed: %v", mode.String(), err)
			}

			if len(compiled.Text) == 0 {
				t.Fatalf("expected non-empty machine code for mode %s", mode.String())
			}

			if compiled.EntrySymbol != "_start" {
				t.Fatalf("entry symbol = %q, want _start", compiled.EntrySymbol)
			}

			if !strings.Contains(compiled.AsmText, ".globl _start") {
				t.Fatalf("asm output missing .globl _start:\n%s", compiled.AsmText)
			}

			if !strings.Contains(compiled.AsmText, "tmznr__main__main:") {
				t.Fatalf("asm output missing main symbol:\n%s", compiled.AsmText)
			}
		})
	}
}

func BenchmarkCompileX86_64(b *testing.B) {
	modes := []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseFast}

	for _, mode := range modes {
		irMod := buildIRForCodegen(b, codegenSampleSrc, mode)

		b.Run(mode.String(), func(b *testing.B) {
			b.ReportAllocs()

			totalBytes := 0

			for b.Loop() {
				compiled, err := x86_64.Compile(irMod)
				if err != nil {
					b.Fatalf("x86_64.Compile failed: %v", err)
				}

				totalBytes += len(compiled.Text)
			}

			if totalBytes == 0 {
				b.Fatal("expected non-zero encoded text size")
			}
		})
	}
}
