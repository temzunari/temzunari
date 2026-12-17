package source_test

import (
	"errors"
	"testing"

	"github.com/temzunari/temzunari/internal/source"
)

func TestLineMapEmpty(t *testing.T) {
	t.Parallel()

	lineMap := source.NewLineMap("")

	if gotCount := lineMap.LineCount(); gotCount != 1 {
		t.Fatalf("LineCount() = %d, want 1", gotCount)
	}

	pos, err := lineMap.Position(0)
	if err != nil {
		t.Fatalf("Position(0) unexpected error: %v", err)
	}

	wantPos := source.Position{Line: 1, Column: 1}
	if pos != wantPos {
		t.Fatalf("Position(0) = %+v, want %+v", pos, wantPos)
	}

	offset, err := lineMap.Offset(wantPos)
	if err != nil {
		t.Fatalf("Offset(1,1) unexpected error: %v", err)
	}

	if offset != 0 {
		t.Fatalf("Offset(1,1) = %d, want 0", offset)
	}

	text, err := lineMap.LineText(1)
	if err != nil {
		t.Fatalf("LineText(1) unexpected error: %v", err)
	}

	if text != "" {
		t.Fatalf("LineText(1) = %q, want empty", text)
	}
}

func TestLineMapLFAndCRLF(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name      string
		content   string
		wantLines []string
	}{
		{
			name:      "single line without trailing newline",
			content:   "alpha",
			wantLines: []string{"alpha"},
		},
		{
			name:      "trailing LF produces empty final line",
			content:   "beta\ngamma\n",
			wantLines: []string{"beta", "gamma", ""},
		},
		{
			name:      "CRLF strips carriage return",
			content:   "first\r\nsecond\r\nthird",
			wantLines: []string{"first", "second", "third"},
		},
		{
			name:      "empty CRLF line",
			content:   "\r\n",
			wantLines: []string{"", ""},
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			lineMap := source.NewLineMap(testCase.content)
			if gotCount := lineMap.LineCount(); gotCount != len(testCase.wantLines) {
				t.Fatalf("LineCount() = %d, want %d", gotCount, len(testCase.wantLines))
			}

			for idx, wantText := range testCase.wantLines {
				lineNumber := idx + 1

				gotText, err := lineMap.LineText(lineNumber)
				if err != nil {
					t.Fatalf("LineText(%d) unexpected error: %v", lineNumber, err)
				}

				if gotText != wantText {
					t.Fatalf("LineText(%d) = %q, want %q", lineNumber, gotText, wantText)
				}
			}
		})
	}
}

func TestLineMapUTF8RoundTrip(t *testing.T) {
	t.Parallel()

	// Covers 1-byte ('a'), 2-byte ('é'), 3-byte ('あ', 'い'), and 4-byte ('🚀') UTF-8 runes.
	content := "あa\nいé\r\n🚀x"
	lineMap := source.NewLineMap(content)

	testCases := []struct {
		name   string
		offset int
		pos    source.Position
	}{
		{name: "line 1 start", offset: 0, pos: source.Position{Line: 1, Column: 1}},
		{name: "line 1 after 3-byte rune", offset: 3, pos: source.Position{Line: 1, Column: 2}},
		{name: "line 1 end before LF", offset: 4, pos: source.Position{Line: 1, Column: 3}},
		{name: "line 2 start", offset: 5, pos: source.Position{Line: 2, Column: 1}},
		{name: "line 2 after 3-byte rune", offset: 8, pos: source.Position{Line: 2, Column: 2}},
		{name: "line 2 end before CRLF", offset: 10, pos: source.Position{Line: 2, Column: 3}},
		{name: "line 3 start", offset: 12, pos: source.Position{Line: 3, Column: 1}},
		{name: "line 3 after 4-byte rune", offset: 16, pos: source.Position{Line: 3, Column: 2}},
		{name: "line 3 EOF", offset: 17, pos: source.Position{Line: 3, Column: 3}},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			gotPos, err := lineMap.Position(testCase.offset)
			if err != nil {
				t.Fatalf("Position(%d) unexpected error: %v", testCase.offset, err)
			}

			if gotPos != testCase.pos {
				t.Fatalf("Position(%d) = %+v, want %+v", testCase.offset, gotPos, testCase.pos)
			}

			gotOffset, err := lineMap.Offset(testCase.pos)
			if err != nil {
				t.Fatalf("Offset(%+v) unexpected error: %v", testCase.pos, err)
			}

			if gotOffset != testCase.offset {
				t.Fatalf("Offset(%+v) = %d, want %d", testCase.pos, gotOffset, testCase.offset)
			}
		})
	}
}

func TestLineMapOutOfBounds(t *testing.T) {
	t.Parallel()

	lineMap := source.NewLineMap("ab\ncd")

	for _, badOffset := range []int{-1, 6, 100} {
		_, err := lineMap.Position(badOffset)
		if !errors.Is(err, source.ErrOffsetOutOfBounds) {
			t.Fatalf("Position(%d) err = %v, want ErrOffsetOutOfBounds", badOffset, err)
		}
	}

	badPositions := []source.Position{
		{Line: 0, Column: 1},
		{Line: 3, Column: 1},
		{Line: 1, Column: 0},
		{Line: 1, Column: 4},
		{Line: 2, Column: 4},
	}
	for _, badPos := range badPositions {
		_, err := lineMap.Offset(badPos)
		if !errors.Is(err, source.ErrPositionOutOfBounds) {
			t.Fatalf("Offset(%+v) err = %v, want ErrPositionOutOfBounds", badPos, err)
		}
	}

	for _, badLine := range []int{0, 3} {
		_, err := lineMap.LineText(badLine)
		if !errors.Is(err, source.ErrPositionOutOfBounds) {
			t.Fatalf("LineText(%d) err = %v, want ErrPositionOutOfBounds", badLine, err)
		}
	}
}
