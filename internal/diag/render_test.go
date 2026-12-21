package diag_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	ansiReset      = "\x1b[0m"
	ansiBold       = "\x1b[1m"
	ansiBoldRed    = "\x1b[1;31m"
	ansiBoldGreen  = "\x1b[1;32m"
	ansiBoldYellow = "\x1b[1;33m"
	ansiBoldBlue   = "\x1b[1;34m"
	ansiBoldCyan   = "\x1b[1;36m"

	plainEmptyGutter = "  |"
	plainFiveCarets  = "  | ^^^^^"
)

func plainRenderer() *diag.Renderer {
	return diag.NewRendererWithOptions(diag.RenderOptions{
		Color:    false,
		TabWidth: 0,
	})
}

func mustSpanFor(t *testing.T, file *source.File, substr string) source.Span {
	t.Helper()

	start := strings.Index(file.Content(), substr)
	if start < 0 {
		t.Fatalf("substring %q not found in %s", substr, file.Path())
	}

	span, err := file.Span(start, start+len(substr))
	if err != nil {
		t.Fatalf("Span() unexpected error: %v", err)
	}

	return span
}

func TestRendererDefaultANSIColor(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	src := "function sum_odd(limit: Int32): Int32 {\n    return sum;\n}\n"
	file := fileSet.Add("main.tmznr", src)

	span := mustSpanFor(t, file, "sum;")

	trimmedSpan, err := file.Span(span.Start, span.Start+len("sum"))
	if err != nil {
		t.Fatalf("Span() unexpected error: %v", err)
	}

	diagnostic := diag.New(diag.SeverityError, "type mismatch").
		WithCode("E0001").
		WithPrimaryLabel(trimmedSpan, "expected `Int32`, found `Bool`").
		WithNote("function `sum_odd` returns `Int32`").
		WithHelp("convert the value")

	got := diag.NewRenderer().Format(fileSet, diagnostic)

	primaryUnderline := "  " + ansiBoldBlue + "|" + ansiReset + "            " +
		ansiBoldRed + "^^^ expected `Int32`, found `Bool`" + ansiReset
	noteLine := "  " + ansiBoldBlue + "=" + ansiReset + " " +
		ansiBoldCyan + "note:" + ansiReset + " function `sum_odd` returns `Int32`"
	helpLine := "  " + ansiBoldBlue + "=" + ansiReset + " " +
		ansiBoldGreen + "help:" + ansiReset + " convert the value"

	want := strings.Join([]string{
		ansiBoldRed + "error[E0001]" + ansiReset + ansiBold + ": type mismatch" + ansiReset,
		" " + ansiBoldBlue + "-->" + ansiReset + " main.tmznr:2:12",
		"  " + ansiBoldBlue + "|" + ansiReset,
		ansiBoldBlue + "2 |" + ansiReset + "     return sum;",
		primaryUnderline,
		"  " + ansiBoldBlue + "|" + ansiReset,
		noteLine,
		helpLine,
		"",
	}, "\n")

	if got != want {
		t.Fatalf("ANSI Format() mismatch:\ngot:\n%q\nwant:\n%q", got, want)
	}
}

func TestRendererANSISeverityAndSecondaryColors(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("warn.tmznr", "x := 1i32;\n")

	varSpan := mustSpanFor(t, file, "x")
	valSpan := mustSpanFor(t, file, "1i32")

	warning := diag.New(diag.SeverityWarning, "unused variable").
		WithPrimaryLabel(varSpan, "never read").
		WithSecondaryLabel(valSpan, "initialized here")

	gotWarning := diag.NewRenderer().Format(fileSet, warning)
	if !strings.Contains(gotWarning, ansiBoldYellow+"warning"+ansiReset) {
		t.Fatalf("expected bold yellow warning heading, got:\n%q", gotWarning)
	}

	if !strings.Contains(gotWarning, ansiBoldYellow+"^ never read"+ansiReset) {
		t.Fatalf("expected bold yellow primary underline, got:\n%q", gotWarning)
	}

	if !strings.Contains(gotWarning, ansiBoldBlue+"---- initialized here"+ansiReset) {
		t.Fatalf("expected bold blue secondary underline, got:\n%q", gotWarning)
	}

	note := diag.New(diag.SeverityNote, "informational").
		WithPrimaryLabel(varSpan, "see here")

	gotNote := diag.NewRenderer().Format(fileSet, note)
	if !strings.Contains(gotNote, ansiBoldCyan+"note"+ansiReset) ||
		!strings.Contains(gotNote, ansiBoldCyan+"^ see here"+ansiReset) {
		t.Fatalf("expected bold cyan note styling, got:\n%q", gotNote)
	}
}

func TestRendererPlainSingleLineAndMultipleLabelsSameLine(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("main.tmznr", "function main() {\n    x := 1i32 + \"hello\";\n}\n")

	leftSpan := mustSpanFor(t, file, "1i32")
	rightSpan := mustSpanFor(t, file, "\"hello\"")

	diagnostic := diag.New(diag.SeverityError, "mismatched operand types").
		WithCode("E0002").
		WithSecondaryLabel(leftSpan, "left operand has type `Int32`").
		WithPrimaryLabel(rightSpan, "expected `Int32`, found `[]const Byte`")

	got := plainRenderer().Format(fileSet, diagnostic)

	want := strings.Join([]string{
		"error[E0002]: mismatched operand types",
		" --> main.tmznr:2:17",
		plainEmptyGutter,
		"2 |     x := 1i32 + \"hello\";",
		"  |          ---- left operand has type `Int32`",
		"  |                 ^^^^^^^ expected `Int32`, found `[]const Byte`",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("Format() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRendererSeparatedLinesAndMultipleFiles(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	fileA := fileSet.Add("a.tmznr", "function main() {}\n")

	var linesBuilder strings.Builder

	linesBuilder.WriteString("function helper(): Int32 {\n")

	const paddingLines = 8
	for range paddingLines {
		linesBuilder.WriteString("    // spacer\n")
	}

	linesBuilder.WriteString("    return \"bad\";\n}\n")
	fileB := fileSet.Add("b.tmznr", linesBuilder.String())

	retTypeSpan := mustSpanFor(t, fileB, "Int32")
	badValSpan := mustSpanFor(t, fileB, "\"bad\"")
	otherFileSpan := mustSpanFor(t, fileA, "main")

	diagnostic := diag.New(diag.SeverityError, "mismatched return type").
		WithPrimaryLabel(badValSpan, "found `[]const Byte`").
		WithSecondaryLabel(retTypeSpan, "expected `Int32` here").
		WithSecondaryLabel(otherFileSpan, "related entry point")

	got := plainRenderer().Format(fileSet, diagnostic)

	want := strings.Join([]string{
		"error: mismatched return type",
		"  --> b.tmznr:10:12",
		"   |",
		" 1 | function helper(): Int32 {",
		"   |                    ----- expected `Int32` here",
		"...",
		"10 |     return \"bad\";",
		"   |            ^^^^^ found `[]const Byte`",
		"  ::: a.tmznr:1:10",
		"   |",
		" 1 | function main() {}",
		"   |          ---- related entry point",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("Format() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRendererEmptySpanAndEOF(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("eof.tmznr", "function main() {")

	eofSpan, err := file.Span(file.Size(), file.Size())
	if err != nil {
		t.Fatalf("Span() unexpected error: %v", err)
	}

	diagnostic := diag.New(diag.SeverityError, "unexpected end of file").
		WithPrimaryLabel(eofSpan, "expected `}`")

	got := plainRenderer().Format(fileSet, diagnostic)

	want := strings.Join([]string{
		"error: unexpected end of file",
		" --> eof.tmznr:1:18",
		plainEmptyGutter,
		"1 | function main() {",
		"  |                  ^ expected `}`",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("EOF Format() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRendererMultiLineSpan(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	shortFile := fileSet.Add("short.tmznr", "a := (\n    1 +\n    2\n);\n")

	start := strings.Index(shortFile.Content(), "(")
	end := strings.Index(shortFile.Content(), ")") + 1

	shortSpan, err := shortFile.Span(start, end)
	if err != nil {
		t.Fatalf("Span() unexpected error: %v", err)
	}

	shortDiag := diag.New(diag.SeverityError, "bad expression").
		WithPrimaryLabel(shortSpan, "entire group")

	gotShort := plainRenderer().Format(fileSet, shortDiag)

	wantShort := strings.Join([]string{
		"error: bad expression",
		" --> short.tmznr:1:6",
		plainEmptyGutter,
		"1 | a := (",
		"  |      ^",
		"2 |     1 +",
		"  |     ^^^",
		"3 |     2",
		"  |     ^",
		"4 | );",
		"  | ^ entire group",
		"",
	}, "\n")

	if gotShort != wantShort {
		t.Fatalf("short multi-line Format() mismatch:\ngot:\n%s\nwant:\n%s", gotShort, wantShort)
	}
}

func TestRendererMultiLineSpanElision(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	longContent := strings.Join([]string{
		"line1",
		"line2",
		"line3",
		"line4",
		"line5",
		"line6",
		"line7",
		"line8",
		"",
	}, "\n")
	longFile := fileSet.Add("long.tmznr", longContent)

	longSpan, err := longFile.Span(0, len(longContent))
	if err != nil {
		t.Fatalf("Span() unexpected error: %v", err)
	}

	longDiag := diag.New(diag.SeverityError, "too long").
		WithPrimaryLabel(longSpan, "ends here")

	gotLong := plainRenderer().Format(fileSet, longDiag)

	wantLong := strings.Join([]string{
		"error: too long",
		" --> long.tmznr:1:1",
		plainEmptyGutter,
		"1 | line1",
		plainFiveCarets,
		"2 | line2",
		plainFiveCarets,
		"...",
		"7 | line7",
		plainFiveCarets,
		"8 | line8",
		"  | ^^^^^ ends here",
		"",
	}, "\n")

	if gotLong != wantLong {
		t.Fatalf("long multi-line Format() mismatch:\ngot:\n%s\nwant:\n%s", gotLong, wantLong)
	}
}

func TestRendererUTF8TabsAndCRLF(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("utf8.tmznr", "\tmsg := \"あいう\" + 1;\r\n")

	span := mustSpanFor(t, file, "1")

	diagnostic := diag.New(diag.SeverityError, "invalid addition").
		WithPrimaryLabel(span, "integer operand")

	got := plainRenderer().Format(fileSet, diagnostic)

	want := strings.Join([]string{
		"error: invalid addition",
		" --> utf8.tmznr:1:17",
		plainEmptyGutter,
		"1 |     msg := \"あいう\" + 1;",
		"  |                       ^ integer operand",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("UTF-8/tab Format() mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

func TestRendererUnresolvedFallbackAndRenderAll(t *testing.T) {
	t.Parallel()

	unknownSpan := source.Span{File: source.FileID(99), Start: 0, End: 2}
	first := diag.New(diag.SeverityError, "missing file").
		WithPrimaryLabel(unknownSpan, "span could not be resolved").
		WithHelp("check the module path")
	second := diag.New(diag.SeverityWarning, "general warning")

	got := plainRenderer().FormatAll(nil, []diag.Diagnostic{first, second})

	want := strings.Join([]string{
		"error: missing file",
		"  = note: span could not be resolved",
		"  = help: check the module path",
		"",
		"warning: general warning",
		"",
	}, "\n")

	if got != want {
		t.Fatalf("FormatAll() fallback mismatch:\ngot:\n%s\nwant:\n%s", got, want)
	}
}

var errWriteFailed = errors.New("write failed")

type failingWriter struct {
	failAfter int
	writes    int
}

func (writer *failingWriter) Write(data []byte) (int, error) {
	if writer.writes >= writer.failAfter {
		return 0, errWriteFailed
	}

	writer.writes++

	return len(data), nil
}

func TestRendererPropagatesWriteError(t *testing.T) {
	t.Parallel()

	renderer := plainRenderer()
	diagnostic := diag.New(diag.SeverityError, "boom")

	writer := &failingWriter{failAfter: 0, writes: 0}

	err := renderer.Render(writer, nil, diagnostic)
	if !errors.Is(err, errWriteFailed) {
		t.Fatalf("Render() err = %v, want %v", err, errWriteFailed)
	}

	secondWriter := &failingWriter{failAfter: 3, writes: 0}

	err = renderer.RenderAll(secondWriter, nil, []diag.Diagnostic{diagnostic, diagnostic})
	if !errors.Is(err, errWriteFailed) {
		t.Fatalf("RenderAll() err = %v, want %v", err, errWriteFailed)
	}
}
