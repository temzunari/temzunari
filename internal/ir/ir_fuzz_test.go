package ir_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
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

func FuzzMIRAndIR(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8})
	f.Add([]byte{0, 5, 10, 15, 20, 25})
	f.Add([]byte{7, 3, 1, 9, 2, 4, 8, 6})
	f.Add([]byte{12, 0, 3, 6, 9, 12, 15, 18})

	f.Fuzz(func(t *testing.T, seed []byte) {
		if len(seed) == 0 {
			return
		}

		src := generateFuzzIRProgram(seed)

		mirProg, layouts := buildFuzzMIR(t, src, mir.ModeReleaseFast)
		if mirProg == nil {
			return
		}

		unoptMod, err := ir.LowerFromMIR(mirProg, layouts)
		if err != nil {
			t.Fatalf("LowerFromMIR(unopt) failed: %v\nsrc:\n%s", err, src)
		}

		err = ir.Verify(unoptMod)
		if err != nil {
			t.Fatalf("ir.Verify(unopt) failed: %v\nsrc:\n%s", err, src)
		}

		optMod, err := ir.LowerFromMIR(mirProg, layouts)
		if err != nil {
			t.Fatalf("LowerFromMIR(opt) failed: %v", err)
		}

		err = ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
		if err != nil {
			t.Fatalf("OptimizeAndVerifyPerPass failed: %v\nsrc:\n%s", err, src)
		}

		unoptRes, unoptErr := newIRInterpreter(unoptMod).run()
		optRes, optErr := newIRInterpreter(optMod).run()

		if unoptErr != nil || optErr != nil {
			t.Fatalf("interp error: unopt=%v opt=%v\nsrc:\n%s", unoptErr, optErr, src)
		}

		compareExecResults(t, "fuzz_mir_ir", unoptRes, optRes)
	})
}

func generateFuzzIRProgram(seed []byte) string {
	const (
		maxStmts   = 6
		maxLoopCnt = 8
		opCount    = 5
		valMod     = 11
	)

	var builder strings.Builder

	builder.WriteString("import std.fmt;\nimport std.io;\n\n")
	builder.WriteString("function helper(a: Int32, b: Int32): Int32 {\n")
	builder.WriteString("    var x = a;\n")
	builder.WriteString("    var y = b;\n")

	stmtCount := int(seed[0]%maxStmts) + 1
	for idx := range stmtCount {
		b := seed[idx%len(seed)]
		immStr := strconv.Itoa(int(b%valMod) + 1)

		switch b % opCount {
		case 0:
			builder.WriteString("    x = x + " + immStr + "i32;\n")
		case 1:
			builder.WriteString("    y = y - " + immStr + "i32;\n")
		case 2:
			builder.WriteString("    x = x ^ y;\n")
		case 3:
			builder.WriteString("    if (x > y) { x = x - 1i32; } else { y = y + 1i32; }\n")
		default:
			builder.WriteString("    x = (x + y) + " + immStr + "i32;\n")
		}
	}

	builder.WriteString("    return x + y;\n}\n\n")

	trip := strconv.Itoa(int(seed[len(seed)-1]%maxLoopCnt) + 1)
	initA := strconv.Itoa(int(seed[0]%valMod) + 1)
	initB := strconv.Itoa(int(seed[len(seed)/2]%valMod) + 2)

	builder.WriteString("function main() {\n")
	builder.WriteString("    var arr: [8usize]Int32;\n")
	builder.WriteString("    var acc = " + initA + "i32;\n")
	builder.WriteString("    for (var i = 0usize; i < " + trip + "usize; i++) {\n")
	builder.WriteString("        const v = helper(a: acc, b: Int32.truncate(value: i) + " + initB + "i32);\n")
	builder.WriteString("        arr[i] = v;\n")
	builder.WriteString("        acc = acc + arr[i];\n")
	builder.WriteString("    }\n")
	builder.WriteString("    const out = io.stdout();\n")
	builder.WriteString("    fmt.write(to: out, format: \"{}\\n\", value: acc);\n")
	builder.WriteString("}\n")

	return builder.String()
}

func buildFuzzMIR(t *testing.T, src string, mode mir.BuildMode) (*mir.Program, *layout.Engine) {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("fuzz_ir.tmznr", src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("ast lower failed: %v", err)
	}

	prog, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          nil,
		EntryModulePath: testEntryModule,
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
	if err != nil || bag.HasErrors() {
		t.Fatalf("sema failed: err=%v diags=%v\nsrc:\n%s", err, bag.Diagnostics(), src)
	}

	unit, err := mono.Collect(prog)
	if err != nil {
		t.Fatalf("mono failed: %v", err)
	}

	layouts := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, err := mir.Build(unit, layouts, mode)
	if err != nil {
		t.Fatalf("mir build failed: %v", err)
	}

	err = mir.Verify(mirProg)
	if err != nil {
		t.Fatalf("mir verify failed: %v", err)
	}

	return mirProg, layouts
}
