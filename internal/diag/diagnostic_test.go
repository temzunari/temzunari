package diag_test

import (
	"slices"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

func TestSeverityString(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name     string
		severity diag.Severity
		want     string
	}{
		{name: "error", severity: diag.SeverityError, want: "error"},
		{name: "warning", severity: diag.SeverityWarning, want: "warning"},
		{name: "note", severity: diag.SeverityNote, want: "note"},
		{name: "unknown", severity: diag.Severity(99), want: "unknown"},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := testCase.severity.String()
			if got != testCase.want {
				t.Fatalf("Severity(%d).String() = %q, want %q", testCase.severity, got, testCase.want)
			}
		})
	}
}

func TestDiagnosticNewError(t *testing.T) {
	t.Parallel()

	validSpan := source.Span{File: source.FileID(1), Start: 4, End: 10}
	base := diag.NewError("type mismatch", validSpan)

	if base.Severity != diag.SeverityError || base.Message != "type mismatch" {
		t.Fatalf("unexpected base diagnostic: %+v", base)
	}

	if len(base.Labels) != 1 || base.Labels[0].Style != diag.LabelPrimary || base.Labels[0].Span != validSpan {
		t.Fatalf("unexpected base labels: %+v", base.Labels)
	}
}

func TestDiagnosticBuildersImmutability(t *testing.T) {
	t.Parallel()

	validSpan := source.Span{File: source.FileID(1), Start: 4, End: 10}
	secondarySpan := source.Span{File: source.FileID(1), Start: 0, End: 3}

	base := diag.NewError("type mismatch", validSpan)
	enriched := base.
		WithCode("E0001").
		WithSecondaryLabel(secondarySpan, "declared here").
		WithNote("expected Int32").
		WithHelp("change the value")

	if base.Code != "" || len(base.Labels) != 1 || len(base.Notes) != 0 || len(base.Helps) != 0 {
		t.Fatalf("builder methods mutated original diagnostic: %+v", base)
	}

	const wantLabelCount = 2
	if enriched.Code != "E0001" || len(enriched.Labels) != wantLabelCount {
		t.Fatalf("unexpected enriched diagnostic: %+v", enriched)
	}

	if !slices.Equal(enriched.Notes, []string{"expected Int32"}) {
		t.Fatalf("unexpected notes: %+v", enriched.Notes)
	}

	if !slices.Equal(enriched.Helps, []string{"change the value"}) {
		t.Fatalf("unexpected helps: %+v", enriched.Helps)
	}
}

func TestDiagnosticConstructorsSkipInvalidSpan(t *testing.T) {
	t.Parallel()

	invalidSpan := source.Span{File: source.NoFileID, Start: 0, End: 0}

	warning := diag.NewWarning("unused import", invalidSpan)
	if warning.Severity != diag.SeverityWarning || len(warning.Labels) != 0 {
		t.Fatalf("expected no labels for invalid warning span: %+v", warning)
	}

	note := diag.NewNote("extra info", invalidSpan)
	if note.Severity != diag.SeverityNote || len(note.Labels) != 0 {
		t.Fatalf("expected no labels for invalid note span: %+v", note)
	}
}

func TestDiagnosticPrimarySpanAndClone(t *testing.T) {
	t.Parallel()

	firstSpan := source.Span{File: source.FileID(1), Start: 1, End: 3}
	secondSpan := source.Span{File: source.FileID(1), Start: 5, End: 9}
	invalidSpan := source.Span{File: source.NoFileID, Start: 0, End: 1}

	onlySecondary := diag.New(diag.SeverityError, "msg").
		WithLabel(diag.SecondaryLabel(invalidSpan, "ignored")).
		WithSecondaryLabel(firstSpan, "fallback")

	gotSpan, found := onlySecondary.PrimarySpan()
	if !found || gotSpan != firstSpan {
		t.Fatalf("PrimarySpan() = (%+v, %v), want (%+v, true)", gotSpan, found, firstSpan)
	}

	withPrimary := onlySecondary.WithPrimaryLabel(secondSpan, "primary")

	gotSpan, found = withPrimary.PrimarySpan()
	if !found || gotSpan != secondSpan {
		t.Fatalf("PrimarySpan() with primary = (%+v, %v), want (%+v, true)", gotSpan, found, secondSpan)
	}

	noSpan := diag.New(diag.SeverityError, "global error")
	if _, ok := noSpan.PrimarySpan(); ok {
		t.Fatalf("expected PrimarySpan() to report false when no valid label exists")
	}

	cloned := withPrimary.WithNote("n1").WithHelp("h1").Clone()
	cloned.Labels[0].Message = "mutated"
	cloned.Notes[0] = "mutated-note"
	cloned.Helps[0] = "mutated-help"

	if withPrimary.Labels[0].Message != "ignored" {
		t.Fatalf("Clone() did not isolate Labels slice")
	}
}
