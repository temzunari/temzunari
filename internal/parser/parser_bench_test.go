package parser_test

import (
	"strconv"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	benchSize10KB  = 10 * 1024
	benchSize100KB = 100 * 1024
)

func buildBenchSource(targetBytes int) string {
	const estimatedBlockBytes = 360

	var builder strings.Builder

	builder.Grow(targetBytes + estimatedBlockBytes)
	builder.WriteString("import std.fmt;\nimport std.io;\n\n")

	for idx := 0; builder.Len() < targetBytes; idx++ {
		idText := strconv.Itoa(idx)

		builder.WriteString("// Compute odd sum up to limit for batch ")
		builder.WriteString(idText)
		builder.WriteString(".\nfunction sum_odd_")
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

func makeBenchFile(path, content string) *source.File {
	fileSet := source.NewFileSet()

	return fileSet.Add(path, content)
}

func BenchmarkParse(b *testing.B) {
	sizes := []struct {
		name  string
		bytes int
	}{
		{name: "10KB", bytes: benchSize10KB},
		{name: "100KB", bytes: benchSize100KB},
	}

	for _, size := range sizes {
		file := makeBenchFile("parse_"+size.name+".tmznr", buildBenchSource(size.bytes))

		b.Run(size.name, func(b *testing.B) {
			b.SetBytes(int64(file.Size()))
			b.ReportAllocs()
			b.ResetTimer()

			totalChildren := 0

			for b.Loop() {
				tree, err := parser.Parse(file, nil)
				if err != nil {
					b.Fatalf("Parse failed: %v", err)
				}

				totalChildren += tree.Root().ChildCount()
			}

			if totalChildren == 0 {
				b.Fatalf("expected non-zero CST children")
			}
		})
	}
}

func BenchmarkParseTokens(b *testing.B) {
	file := makeBenchFile("parse_tokens_100KB.tmznr", buildBenchSource(benchSize100KB))
	tokens := lexer.Tokenize(file, nil)

	b.SetBytes(int64(file.Size()))
	b.ReportAllocs()
	b.ResetTimer()

	totalChildren := 0

	for b.Loop() {
		tree, err := parser.ParseTokens(file, tokens, nil)
		if err != nil {
			b.Fatalf("ParseTokens failed: %v", err)
		}

		totalChildren += tree.Root().ChildCount()
	}

	if totalChildren == 0 {
		b.Fatalf("expected non-zero CST children")
	}
}
