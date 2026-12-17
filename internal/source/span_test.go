package source_test

import (
	"errors"
	"testing"

	"github.com/temzunari/temzunari/internal/source"
)

func TestFileIDIsValid(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name   string
		fileID source.FileID
		want   bool
	}{
		{name: "zero value is invalid", fileID: source.NoFileID, want: false},
		{name: "negative value is invalid", fileID: source.FileID(-1), want: false},
		{name: "positive value is valid", fileID: source.FileID(1), want: true},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got := testCase.fileID.IsValid()
			if got != testCase.want {
				t.Fatalf("FileID(%d).IsValid() = %v, want %v", testCase.fileID, got, testCase.want)
			}
		})
	}
}

func TestSpanValidAndContains(t *testing.T) {
	t.Parallel()

	const validFile = source.FileID(1)

	span := source.Span{File: validFile, Start: 2, End: 5}
	if !span.IsValid() || span.IsEmpty() {
		t.Fatalf("expected non-empty valid span %+v", span)
	}

	const wantLen = 3
	if gotLen := span.Len(); gotLen != wantLen {
		t.Fatalf("Len() = %d, want %d", gotLen, wantLen)
	}

	if span.Contains(1) || !span.Contains(2) || !span.Contains(4) || span.Contains(5) {
		t.Fatalf("unexpected Contains behavior for %+v", span)
	}
}

func TestSpanEmptyAndInvalid(t *testing.T) {
	t.Parallel()

	const validFile = source.FileID(1)

	emptySpan := source.Span{File: validFile, Start: 4, End: 4}
	if !emptySpan.IsValid() || !emptySpan.IsEmpty() || emptySpan.Len() != 0 || emptySpan.Contains(4) {
		t.Fatalf("unexpected empty span behavior for %+v", emptySpan)
	}

	invalidSpans := []source.Span{
		{File: source.NoFileID, Start: 0, End: 1},
		{File: validFile, Start: -1, End: 2},
		{File: validFile, Start: 5, End: 3},
	}
	for _, invalid := range invalidSpans {
		if invalid.IsValid() || invalid.Len() != 0 || invalid.Contains(0) {
			t.Fatalf("expected invalid span %+v to report invalid", invalid)
		}
	}
}

func TestSpanMergeValid(t *testing.T) {
	t.Parallel()

	const firstFile = source.FileID(1)

	testCases := []struct {
		name  string
		left  source.Span
		right source.Span
		want  source.Span
	}{
		{
			name:  "ordered spans",
			left:  source.Span{File: firstFile, Start: 2, End: 5},
			right: source.Span{File: firstFile, Start: 8, End: 10},
			want:  source.Span{File: firstFile, Start: 2, End: 10},
		},
		{
			name:  "reversed and overlapping spans",
			left:  source.Span{File: firstFile, Start: 6, End: 12},
			right: source.Span{File: firstFile, Start: 3, End: 9},
			want:  source.Span{File: firstFile, Start: 3, End: 12},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			got, err := testCase.left.Merge(testCase.right)
			if err != nil {
				t.Fatalf("Merge() unexpected error: %v", err)
			}

			if got != testCase.want {
				t.Fatalf("Merge() = %+v, want %+v", got, testCase.want)
			}
		})
	}
}

func TestSpanMergeErrors(t *testing.T) {
	t.Parallel()

	const (
		firstFile  = source.FileID(1)
		secondFile = source.FileID(2)
	)

	testCases := []struct {
		name    string
		left    source.Span
		right   source.Span
		wantErr error
	}{
		{
			name:    "different files",
			left:    source.Span{File: firstFile, Start: 0, End: 2},
			right:   source.Span{File: secondFile, Start: 0, End: 2},
			wantErr: source.ErrDifferentFiles,
		},
		{
			name:    "left invalid",
			left:    source.Span{File: source.NoFileID, Start: 0, End: 2},
			right:   source.Span{File: firstFile, Start: 0, End: 2},
			wantErr: source.ErrInvalidSpan,
		},
		{
			name:    "right invalid",
			left:    source.Span{File: firstFile, Start: 0, End: 2},
			right:   source.Span{File: firstFile, Start: 5, End: 1},
			wantErr: source.ErrInvalidSpan,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := testCase.left.Merge(testCase.right)
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("Merge() err = %v, want %v", err, testCase.wantErr)
			}
		})
	}
}
