package lexer_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	benchSize10KB  = 10 * 1024
	benchSize100KB = 100 * 1024
	benchSize1MB   = 1024 * 1024

	scalingSmallBytes = 32 * 1024
	scalingFactor     = 16
	scalingLargeBytes = scalingSmallBytes * scalingFactor
	// For O(N), T(16N)/T(N) is ~16; for O(N^2), T(16N)/T(N) is ~256.
	// A threshold of 128 absorbs parallel `-race` cache/scheduler jitter while catching quadratic regressions.
	maxLinearScalingRatio = 128.0
	scalingSampleRuns     = 5
	maxCapSlackTokens     = 16
)

func buildRealisticSource(targetBytes int) string {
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
		builder.WriteString("}\n\nfunction report_")
		builder.WriteString(idText)
		builder.WriteString("(out: io.Writer, value: Int32) {\n")
		builder.WriteString("    fmt.write(to: out, format: \"batch=")
		builder.WriteString(idText)
		builder.WriteString(" value={}\\n\", value: value);\n")
		builder.WriteString("}\n\n")
	}

	return builder.String()
}

func buildLongCommentSource(targetBytes int) string {
	return "//" + strings.Repeat("a", targetBytes) + "\n"
}

func buildLongIdentSource(targetBytes int) string {
	return strings.Repeat("a", targetBytes)
}

func buildLongEscapedStringSource(targetBytes int) string {
	const unit = `ab\"\\n`

	repeats := max(1, targetBytes/len(unit))

	return `"` + strings.Repeat(unit, repeats) + `"`
}

func buildRepeatedInvalidSource(targetBytes int) string {
	return strings.Repeat("#", targetBytes)
}

func makeBenchFile(path, content string) *source.File {
	fileSet := source.NewFileSet()

	return fileSet.Add(path, content)
}

func BenchmarkTokenizeRealistic(b *testing.B) {
	sizes := []struct {
		name  string
		bytes int
	}{
		{name: "10KB", bytes: benchSize10KB},
		{name: "100KB", bytes: benchSize100KB},
		{name: "1MB", bytes: benchSize1MB},
	}

	for _, size := range sizes {
		file := makeBenchFile("realistic_"+size.name+".tmznr", buildRealisticSource(size.bytes))

		b.Run(size.name, func(b *testing.B) {
			b.SetBytes(int64(file.Size()))
			b.ReportAllocs()
			b.ResetTimer()

			totalTokens := 0

			for b.Loop() {
				tokens := lexer.Tokenize(file, nil)
				totalTokens += len(tokens)
			}

			if totalTokens == 0 {
				b.Fatalf("expected non-zero token count")
			}
		})
	}
}

func BenchmarkNextStreaming(b *testing.B) {
	sizes := []struct {
		name  string
		bytes int
	}{
		{name: "100KB", bytes: benchSize100KB},
		{name: "1MB", bytes: benchSize1MB},
	}

	for _, size := range sizes {
		file := makeBenchFile("streaming_"+size.name+".tmznr", buildRealisticSource(size.bytes))

		b.Run(size.name, func(b *testing.B) {
			b.SetBytes(int64(file.Size()))
			b.ReportAllocs()
			b.ResetTimer()

			totalTokens := 0

			for b.Loop() {
				scanner := lexer.New(file, nil)

				for {
					tok := scanner.Next()
					totalTokens++

					if tok.Kind == lexer.TokenEOF {
						break
					}
				}
			}

			if totalTokens == 0 {
				b.Fatalf("expected non-zero token count")
			}
		})
	}
}

func BenchmarkTokenizePathological(b *testing.B) {
	cases := []struct {
		name    string
		content string
	}{
		{name: "LongComment_100KB", content: buildLongCommentSource(benchSize100KB)},
		{name: "LongIdent_100KB", content: buildLongIdentSource(benchSize100KB)},
		{name: "LongEscapedString_100KB", content: buildLongEscapedStringSource(benchSize100KB)},
		{name: "RepeatedInvalid_100KB", content: buildRepeatedInvalidSource(benchSize100KB)},
	}

	for _, benchCase := range cases {
		file := makeBenchFile(benchCase.name+".tmznr", benchCase.content)

		b.Run(benchCase.name, func(b *testing.B) {
			b.SetBytes(int64(file.Size()))
			b.ReportAllocs()
			b.ResetTimer()

			totalTokens := 0

			for b.Loop() {
				tokens := lexer.Tokenize(file, nil)
				totalTokens += len(tokens)
			}

			if totalTokens == 0 {
				b.Fatalf("expected non-zero token count")
			}
		})
	}
}

func TestLexerSpaceComplexityBound(t *testing.T) {
	t.Parallel()

	file := makeBenchFile("space_100kb.tmznr", buildRealisticSource(benchSize100KB))
	tokens := lexer.Tokenize(file, nil)

	maxExpectedCap := len(tokens)*2 + maxCapSlackTokens
	if cap(tokens) > maxExpectedCap {
		t.Fatalf(
			"cap(tokens) = %d exceeds O(N) bound %d (len=%d, bytes=%d)",
			cap(tokens),
			maxExpectedCap,
			len(tokens),
			file.Size(),
		)
	}
}

func TestLexerLinearScaling(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.Skip("skipping linear scaling test in -short mode")
	}

	cases := []struct {
		name    string
		build   func(int) string
		measure func(*source.File, int) time.Duration
	}{
		{name: "tokenize_realistic", build: buildRealisticSource, measure: minTokenizeDuration},
		{name: "streaming_realistic", build: buildRealisticSource, measure: minStreamingDuration},
		{name: "long_comment", build: buildLongCommentSource, measure: minTokenizeDuration},
		{name: "long_ident", build: buildLongIdentSource, measure: minTokenizeDuration},
		{name: "long_escaped_string", build: buildLongEscapedStringSource, measure: minTokenizeDuration},
		{name: "repeated_invalid", build: buildRepeatedInvalidSource, measure: minTokenizeDuration},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			smallFile := makeBenchFile("small_"+testCase.name+".tmznr", testCase.build(scalingSmallBytes))
			largeFile := makeBenchFile("large_"+testCase.name+".tmznr", testCase.build(scalingLargeBytes))

			// Warm up before sampling to reduce cold-cache variance.
			_ = testCase.measure(smallFile, 1)
			_ = testCase.measure(largeFile, 1)

			smallDuration := testCase.measure(smallFile, scalingSampleRuns)
			largeDuration := testCase.measure(largeFile, scalingSampleRuns)

			if smallDuration <= 0 {
				smallDuration = time.Nanosecond
			}

			ratio := float64(largeDuration) / float64(smallDuration)
			if ratio > maxLinearScalingRatio {
				t.Errorf(
					"%s: scaling ratio T(%dB)/T(%dB) = %.2f (%v / %v), exceeds linear guard %.1f",
					testCase.name,
					largeFile.Size(),
					smallFile.Size(),
					ratio,
					largeDuration,
					smallDuration,
					maxLinearScalingRatio,
				)
			}
		})
	}
}

func minTokenizeDuration(file *source.File, runs int) time.Duration {
	var best time.Duration

	for run := range runs {
		start := time.Now()
		tokens := lexer.Tokenize(file, nil)
		elapsed := time.Since(start)

		if len(tokens) == 0 {
			panic("minTokenizeDuration: unexpected empty token slice")
		}

		if run == 0 || elapsed < best {
			best = elapsed
		}
	}

	return best
}

func minStreamingDuration(file *source.File, runs int) time.Duration {
	var best time.Duration

	for run := range runs {
		start := time.Now()
		scanner := lexer.New(file, nil)
		count := 0

		for {
			tok := scanner.Next()
			count++

			if tok.Kind == lexer.TokenEOF {
				break
			}
		}

		elapsed := time.Since(start)

		if count == 0 {
			panic("minStreamingDuration: unexpected zero token count")
		}

		if run == 0 || elapsed < best {
			best = elapsed
		}
	}

	return best
}
