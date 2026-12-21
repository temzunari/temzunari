package diag_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

func TestDisplayWidthUAX11AndCombining(t *testing.T) {
	t.Parallel()

	if got := diag.RuneDisplayWidth('a'); got != 1 {
		t.Fatalf("RuneDisplayWidth('a') = %d, want 1", got)
	}

	if got := diag.RuneDisplayWidth('あ'); got != 2 {
		t.Fatalf("RuneDisplayWidth('あ') = %d, want 2", got)
	}

	if got := diag.RuneDisplayWidth('\u6f22'); got != 2 {
		t.Fatalf("RuneDisplayWidth(U+6F22) = %d, want 2", got)
	}

	// Combining acute accent U+0301 has zero terminal column width.
	if got := diag.RuneDisplayWidth('\u0301'); got != 0 {
		t.Fatalf("RuneDisplayWidth(U+0301) = %d, want 0", got)
	}

	// "あ" (2) + "e\u0301" (1+0) + "x" (1) = 4 columns.
	if got := diag.StringDisplayWidth("あe\u0301x", 4); got != 4 {
		t.Fatalf("StringDisplayWidth = %d, want 4", got)
	}
}

func TestRendererUAX11UnderlineAlignment(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	src := "const s = \"\u65e5\u672c\u8a9e\"; bad;\n"
	file := fileSet.Add("jp.tmznr", src)

	span := mustSpanFor(t, file, "bad")
	item := diag.NewError("undefined symbol", span).WithCode("E0304")
	out := plainRenderer().Format(fileSet, item)

	// "const s = \"日本語\"; " has 11 ASCII chars + 3 wide chars (6 cols) + 3 ASCII chars = 20 cols.
	wantUnderline := "  | " + strings.Repeat(" ", 20) + "^^^"
	if !strings.Contains(out, wantUnderline) {
		t.Fatalf("expected UAX #11 aligned underline %q in output:\n%s", wantUnderline, out)
	}
}

func TestRendererOverlappingSpansNoDuplicateSourceLine(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	src := "function f() {\n    const x = 1i32;\n    return x;\n}\n"
	file := fileSet.Add("overlap.tmznr", src)

	outerSpan := mustSpanFor(t, file, "const x = 1i32;\n    return x;")
	innerSpan := mustSpanFor(t, file, "return x")

	item := diag.New(diag.SeverityError, "overlapping spans").
		WithPrimaryLabel(innerSpan, "inner").
		WithSecondaryLabel(outerSpan, "outer")

	out := plainRenderer().Format(fileSet, item)
	if count := strings.Count(out, "3 |     return x;"); count != 1 {
		t.Fatalf("line 3 rendered %d times, want 1:\n%s", count, out)
	}
}

func TestJSONLAndSARIFFormatsWithSuggestions(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("main.tmznr", "function main() {\n    foo();\n}\n")
	span := mustSpanFor(t, file, "foo()")

	item := diag.NewError("unused return value", span).
		WithCode("E0340").
		WithMachineFix("discard the return value explicitly", span, "_ = foo()")

	// JSONL check.
	var jsonBuf bytes.Buffer

	err := diag.RenderFormatted(&jsonBuf, diag.FormatJSON, false, fileSet, []diag.Diagnostic{item})
	if err != nil {
		t.Fatalf("RenderFormatted(JSON) failed: %v", err)
	}

	var decoded map[string]any

	unmarshalErr := json.Unmarshal(bytes.TrimSpace(jsonBuf.Bytes()), &decoded)
	if unmarshalErr != nil {
		t.Fatalf("invalid JSONL output: %v\nraw: %s", unmarshalErr, jsonBuf.String())
	}

	if decoded["schema_version"] != float64(diag.DiagSchemaVersion) {
		t.Fatalf("schema_version = %v, want %d", decoded["schema_version"], diag.DiagSchemaVersion)
	}

	if decoded["code"] != "E0340" {
		t.Fatalf("code = %v, want E0340", decoded["code"])
	}

	// SARIF v2.1.0 check.
	var sarifBuf bytes.Buffer

	err = diag.RenderFormatted(&sarifBuf, diag.FormatSARIF, false, fileSet, []diag.Diagnostic{item})
	if err != nil {
		t.Fatalf("RenderFormatted(SARIF) failed: %v", err)
	}

	var sarifDoc map[string]any

	unmarshalErr = json.Unmarshal(sarifBuf.Bytes(), &sarifDoc)
	if unmarshalErr != nil {
		t.Fatalf("invalid SARIF output: %v", unmarshalErr)
	}

	if sarifDoc["version"] != "2.1.0" {
		t.Fatalf("sarif version = %v, want 2.1.0", sarifDoc["version"])
	}

	if !strings.Contains(sarifBuf.String(), "_ = foo()") {
		t.Fatalf("SARIF fixes missing suggestion replacement:\n%s", sarifBuf.String())
	}
}

func TestBagDeduplicateAndTruncate(t *testing.T) {
	t.Parallel()

	span := source.Span{File: source.FileID(1), Start: 0, End: 5}
	bag := diag.NewBag()
	bag.Add(diag.NewError("dup", span).WithCode("E0307"))
	bag.Add(diag.NewError("dup", span).WithCode("E0307"))
	bag.Add(diag.NewError("second", span).WithCode("E0308"))
	bag.Add(diag.NewError("cascade", span).WithCode("E0309"))

	bag.Deduplicate()

	if bag.ErrorCount() != 2 {
		t.Fatalf("ErrorCount after Deduplicate = %d, want 2", bag.ErrorCount())
	}

	bag.TruncateErrors(1)

	if bag.ErrorCount() != 1 {
		t.Fatalf("ErrorCount after TruncateErrors(1) = %d, want 1", bag.ErrorCount())
	}

	if bag.Len() != 2 {
		t.Fatalf("Len after TruncateErrors(1) = %d (1 error + 1 omitted note), want 2", bag.Len())
	}
}

func TestColorModeAndExplain(t *testing.T) {
	t.Setenv("NO_COLOR", "1")

	if diag.ResolveColor(diag.ColorAuto, &bytes.Buffer{}) {
		t.Fatal("NO_COLOR should disable ColorAuto")
	}

	if !diag.ResolveColor(diag.ColorAlways, &bytes.Buffer{}) {
		t.Fatal("ColorAlways should ignore NO_COLOR")
	}

	exp, ok := diag.ExplainCode("e0307")
	if !ok || exp.Code != "E0307" {
		t.Fatalf("ExplainCode(e0307) = (%+v, %v)", exp, ok)
	}

	formatted := diag.FormatExplanation(exp)
	if !strings.Contains(formatted, "E0307") || !strings.Contains(formatted, "How to fix:") {
		t.Fatalf("unexpected FormatExplanation output:\n%s", formatted)
	}
}
