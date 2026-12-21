package sema_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const semaBenchMediumFunctions = 40

func prepareBenchAST(b *testing.B, name, src string) (*source.File, *ast.File, int) {
	b.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(name, src)

	tree, parseErr := parser.Parse(srcFile, nil)
	if parseErr != nil {
		b.Fatalf("parser.Parse(%s) error: %v", name, parseErr)
	}

	astFile, lowerErr := ast.Lower(tree, nil)
	if lowerErr != nil {
		b.Fatalf("ast.Lower(%s) error: %v", name, lowerErr)
	}

	return srcFile, astFile, srcFile.Size()
}

func buildSemaMediumSource(funcCount int) string {
	var builder strings.Builder

	builder.WriteString("type Pair<T> struct {\n    first: T\n    second: T\n}\n\n")
	builder.WriteString("function max_val<T>(a: T, b: T): T where T: Ord {\n")
	builder.WriteString("    if (a > b) {\n        return a;\n    }\n    return b;\n}\n\n")

	for idx := range funcCount {
		idText := strconv.Itoa(idx)

		builder.WriteString("function work_")
		builder.WriteString(idText)
		builder.WriteString("(x: Int32): Int32 {\n")
		builder.WriteString("    const p = Pair<Int32>(first: x, second: x + 1i32);\n")
		builder.WriteString("    return max_val(a: p.first, b: p.second);\n")
		builder.WriteString("}\n\n")
	}

	builder.WriteString("function main() {\n    var total = 0i32;\n")

	for idx := range funcCount {
		idText := strconv.Itoa(idx)

		builder.WriteString("    total += work_")
		builder.WriteString(idText)
		builder.WriteString("(x: ")
		builder.WriteString(idText)
		builder.WriteString("i32);\n")
	}

	builder.WriteString("}\n")

	return builder.String()
}

func BenchmarkAnalyzeSumOdd(b *testing.B) {
	const src = `import std.fmt;
import std.io;

function sum_odd(limit: Int32): Int32 {
    var sum = 0i32;
    for (var n = 1i32; n <= limit; n++) {
        if (n % 2i32 == 1i32) {
            sum += n;
        }
    }
    return sum;
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: sum_odd(limit: 6i32));
}
`

	srcFile, astFile, size := prepareBenchAST(b, "sum_odd.tmznr", src)
	cache := sema.NewParsedModuleCache()

	b.SetBytes(int64(size))
	b.ReportAllocs()

	for b.Loop() {
		iterFS := source.NewFileSet()
		iterFS.AttachFile(srcFile)

		program, semaErr := sema.AnalyzeFileWithCache(iterFS, astFile, nil, sema.Options{
			Loader:          nil,
			EntryModulePath: "",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		}, cache)
		if semaErr != nil {
			b.Fatalf("sema.AnalyzeFile error: %v", semaErr)
		}

		if len(program.Instantiations) != 1 {
			b.Fatalf("unexpected instantiation count: %d", len(program.Instantiations))
		}
	}
}

func BenchmarkAnalyzeScaled(b *testing.B) {
	src := buildSemaMediumSource(semaBenchMediumFunctions)
	srcFile, astFile, size := prepareBenchAST(b, "scaled_generics.tmznr", src)
	cache := sema.NewParsedModuleCache()

	b.SetBytes(int64(size))
	b.ReportAllocs()

	for b.Loop() {
		iterFS := source.NewFileSet()
		iterFS.AttachFile(srcFile)

		program, semaErr := sema.AnalyzeFileWithCache(iterFS, astFile, nil, sema.Options{
			Loader:          nil,
			EntryModulePath: "",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		}, cache)
		if semaErr != nil {
			b.Fatalf("sema.AnalyzeFile error: %v", semaErr)
		}

		if len(program.Instantiations) == 0 {
			b.Fatal("expected non-zero generic instantiations")
		}
	}
}
