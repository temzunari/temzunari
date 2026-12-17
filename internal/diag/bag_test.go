package diag_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

func TestBagEmptyAndSingleWarning(t *testing.T) {
	t.Parallel()

	bag := diag.NewBag()
	if !bag.IsEmpty() || bag.Len() != 0 || bag.HasErrors() || bag.Diagnostics() != nil {
		t.Fatalf("unexpected initial Bag state: len=%d hasErrors=%v", bag.Len(), bag.HasErrors())
	}

	span := source.Span{File: source.FileID(1), Start: 0, End: 4}
	bag.AddWarning(span, "unused variable")

	if bag.HasErrors() || bag.WarningCount() != 1 || bag.ErrorCount() != 0 {
		t.Fatalf("unexpected warning counts: err=%d warn=%d", bag.ErrorCount(), bag.WarningCount())
	}
}

func TestBagExtend(t *testing.T) {
	t.Parallel()

	span := source.Span{File: source.FileID(1), Start: 0, End: 4}
	bag := diag.NewBag()
	bag.AddWarning(span, "unused variable")

	other := diag.NewBag()
	other.AddError(span, "undefined symbol")
	other.Add(diag.New(diag.SeverityNote, "see docs"))

	bag.Extend(nil)
	bag.Extend(other)

	const wantTotal = 3
	if bag.Len() != wantTotal || !bag.HasErrors() {
		t.Fatalf("unexpected Bag state after Extend: len=%d hasErrors=%v", bag.Len(), bag.HasErrors())
	}

	if bag.ErrorCount() != 1 || bag.WarningCount() != 1 {
		t.Fatalf("unexpected counts after Extend: err=%d warn=%d", bag.ErrorCount(), bag.WarningCount())
	}
}

func TestBagDefensiveCopy(t *testing.T) {
	t.Parallel()

	bag := diag.NewBag()
	original := diag.NewError("bad token", source.Span{File: source.FileID(1), Start: 2, End: 5}).
		WithNote("original note")

	bag.Add(original)
	original.Notes[0] = "mutated caller note"

	exported := bag.Diagnostics()
	if len(exported) != 1 || exported[0].Notes[0] != "original note" {
		t.Fatalf("Bag.Add did not defensively copy diagnostic: %+v", exported)
	}

	exported[0].Notes[0] = "mutated exported note"

	reExported := bag.Diagnostics()
	if reExported[0].Notes[0] != "original note" {
		t.Fatalf("Bag.Diagnostics did not defensively copy diagnostic: %+v", reExported)
	}
}

func TestBagSortOrder(t *testing.T) {
	t.Parallel()

	fileOne := source.FileID(1)
	fileTwo := source.FileID(2)

	bag := diag.NewBag()
	bag.Add(diag.New(diag.SeverityError, "global z"))
	bag.Add(diag.New(diag.SeverityError, "global a"))
	bag.Add(diag.NewError("file2 error", source.Span{File: fileTwo, Start: 0, End: 2}))
	bag.Add(diag.NewWarning("file1 warn same span", source.Span{File: fileOne, Start: 5, End: 8}))
	bag.Add(diag.NewError("file1 err B", source.Span{File: fileOne, Start: 5, End: 8}).WithCode("E0002"))
	bag.Add(diag.NewError("file1 err A", source.Span{File: fileOne, Start: 5, End: 8}).WithCode("E0001"))
	bag.Add(diag.NewError("file1 earlier", source.Span{File: fileOne, Start: 1, End: 3}))
	bag.Add(diag.NewError("file1 narrower", source.Span{File: fileOne, Start: 5, End: 6}))

	bag.Sort()

	got := bag.Diagnostics()
	wantMessages := []string{
		"file1 earlier",
		"file1 narrower",
		"file1 err A",
		"file1 err B",
		"file1 warn same span",
		"file2 error",
		"global a",
		"global z",
	}

	if len(got) != len(wantMessages) {
		t.Fatalf("len(Diagnostics) = %d, want %d", len(got), len(wantMessages))
	}

	for idx, wantMsg := range wantMessages {
		if got[idx].Message != wantMsg {
			t.Fatalf("sorted[%d].Message = %q, want %q", idx, got[idx].Message, wantMsg)
		}
	}
}
