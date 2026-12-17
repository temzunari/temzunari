package ast_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	astBenchSize10KB  = 10 * 1024
	astBenchSize100KB = 100 * 1024

	astScalingSmallBytes     = 16 * 1024
	astScalingFactor         = 8
	astScalingLargeBytes     = astScalingSmallBytes * astScalingFactor
	astMaxLinearScalingRatio = 32.0
	astScalingSampleRuns     = 5
)

func buildASTBenchSource(targetBytes int) string {
	const estimatedBlockBytes = 320

	var builder strings.Builder

	builder.Grow(targetBytes + estimatedBlockBytes)
	builder.WriteString("import std.fmt;\nimport std.io;\n\n")

	for idx := 0; builder.Len() < targetBytes; idx++ {
		idText := strconv.Itoa(idx)

		builder.WriteString("function sum_odd_")
		builder.WriteString(idText)
		builder.WriteString("(limit: Int32): Int32 {\n")
		builder.WriteString("    var sum = 0i32;\n")
		builder.WriteString("    for (var n = 1i32; n <= limit; n++) {\n")
		builder.WriteString("        if (n % 2i32 == 1i32 && (n & 0xffi32) != 0i32) {\n")
		builder.WriteString("            sum += n;\n")
		builder.WriteString("        }\n")
		builder.WriteString("    }\n")
		builder.WriteString("    return sum;\n")
		builder.WriteString("}\n\n")
	}

	return builder.String()
}

func parseBenchTree(tb testing.TB, path, content string) (*source.File, *cst.Tree) {
	tb.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add(path, content)

	tree, err := parser.Parse(file, nil)
	if err != nil {
		tb.Fatalf("parser.Parse(%s) error: %v", path, err)
	}

	return file, tree
}

func BenchmarkLowerSumOdd(b *testing.B) {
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

	file, tree := parseBenchTree(b, "sum_odd.tmznr", src)

	b.SetBytes(int64(file.Size()))
	b.ReportAllocs()

	for b.Loop() {
		astFile, lowerErr := ast.Lower(tree, nil)
		if lowerErr != nil {
			b.Fatalf("ast.Lower error: %v", lowerErr)
		}

		if len(astFile.Decls) != 4 {
			b.Fatalf("unexpected decl count: %d", len(astFile.Decls))
		}
	}
}

func BenchmarkLower(b *testing.B) {
	sizes := []struct {
		name  string
		bytes int
	}{
		{name: "10KB", bytes: astBenchSize10KB},
		{name: "100KB", bytes: astBenchSize100KB},
	}

	for _, size := range sizes {
		file, tree := parseBenchTree(b, "lower_"+size.name+".tmznr", buildASTBenchSource(size.bytes))

		b.Run(size.name, func(b *testing.B) {
			b.SetBytes(int64(file.Size()))
			b.ReportAllocs()

			totalDecls := 0

			for b.Loop() {
				astFile, err := ast.Lower(tree, nil)
				if err != nil {
					b.Fatalf("ast.Lower error: %v", err)
				}

				totalDecls += len(astFile.Decls)
			}

			if totalDecls == 0 {
				b.Fatal("expected non-zero declaration count")
			}
		})
	}
}

func TestASTLowerLinearScaling(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping AST linear scaling test in -short mode")
	}

	smallFile, smallTree := parseBenchTree(t, "small.tmznr", buildASTBenchSource(astScalingSmallBytes))
	largeFile, largeTree := parseBenchTree(t, "large.tmznr", buildASTBenchSource(astScalingLargeBytes))

	// Warm up before sampling to reduce cold-cache variance.
	minASTLowerDuration(t, smallTree, 1)
	minASTLowerDuration(t, largeTree, 1)

	smallDuration := minASTLowerDuration(t, smallTree, astScalingSampleRuns)
	largeDuration := minASTLowerDuration(t, largeTree, astScalingSampleRuns)

	if smallDuration <= 0 {
		smallDuration = time.Nanosecond
	}

	ratio := float64(largeDuration) / float64(smallDuration)
	if ratio > astMaxLinearScalingRatio {
		t.Errorf(
			"ast.Lower scaling ratio T(%dB)/T(%dB) = %.2f (%v / %v), exceeds linear guard %.1f",
			largeFile.Size(),
			smallFile.Size(),
			ratio,
			largeDuration,
			smallDuration,
			astMaxLinearScalingRatio,
		)
	}
}

func minASTLowerDuration(t *testing.T, tree *cst.Tree, runs int) time.Duration {
	t.Helper()

	var best time.Duration

	for run := range runs {
		start := time.Now()

		astFile, err := ast.Lower(tree, nil)
		elapsed := time.Since(start)

		if err != nil {
			t.Fatalf("ast.Lower error: %v", err)
		}

		if len(astFile.Decls) == 0 {
			t.Fatal("expected non-empty AST declarations")
		}

		if run == 0 || elapsed < best {
			best = elapsed
		}
	}

	return best
}
