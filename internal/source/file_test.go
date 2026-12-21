package source_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/source"
)

const sampleSource = "import std.io;\n\nfunction main() {\n    out := io.stdout();\n}\n"

func TestFileSetAddAndLookup(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	if fileSet.Len() != 0 {
		t.Fatalf("new FileSet.Len() = %d, want 0", fileSet.Len())
	}

	first := fileSet.Add("main.tmznr", "function main() {}\n")
	second := fileSet.Add("std/io.tmznr", "public type Writer struct {}\n")

	const wantFileCount = 2
	if fileSet.Len() != wantFileCount {
		t.Fatalf("FileSet.Len() = %d, want %d", fileSet.Len(), wantFileCount)
	}

	if first.ID() == second.ID() || !first.ID().IsValid() || !second.ID().IsValid() {
		t.Fatalf("unexpected FileIDs: first=%d second=%d", first.ID(), second.ID())
	}

	lookedUp, ok := fileSet.File(second.ID())
	if !ok || lookedUp != second {
		t.Fatalf("File(%d) = (%v, %v), want (%v, true)", second.ID(), lookedUp, ok, second)
	}
}

func TestFileSetMissingAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	first := fileSet.Add("main.tmznr", "function main() {}\n")

	if _, found := fileSet.File(source.NoFileID); found {
		t.Fatalf("expected NoFileID lookup to fail")
	}

	const missingID = source.FileID(99)
	if _, found := fileSet.File(missingID); found {
		t.Fatalf("expected missing FileID lookup to fail")
	}

	files := fileSet.Files()
	if len(files) != 1 || files[0] != first {
		t.Fatalf("Files() = %v, want [%v]", files, first)
	}

	files[0] = nil

	existing, found := fileSet.File(first.ID())
	if !found || existing != first {
		t.Fatalf("mutating Files() return slice affected internal FileSet state")
	}
}

func TestFileMetadataAndSlice(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("hello.tmznr", sampleSource)

	if file.Path() != "hello.tmznr" || file.Content() != sampleSource || file.Size() != len(sampleSource) {
		t.Fatalf("unexpected file metadata: path=%q size=%d", file.Path(), file.Size())
	}

	const wantLineCount = 6
	if file.LineCount() != wantLineCount {
		t.Fatalf("LineCount() = %d, want %d", file.LineCount(), wantLineCount)
	}

	fullText, err := file.Slice(file.FullSpan())
	if err != nil || fullText != sampleSource {
		t.Fatalf("Slice(FullSpan) = (%q, %v), want (%q, nil)", fullText, err, sampleSource)
	}
}

func TestFileSpanRangeAndPosition(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("hello.tmznr", sampleSource)

	target := "io.stdout"
	start := strings.Index(sampleSource, target)

	span, err := file.Span(start, start+len(target))
	if err != nil {
		t.Fatalf("Span() unexpected error: %v", err)
	}

	gotSlice, err := fileSet.Slice(span)
	if err != nil || gotSlice != target {
		t.Fatalf("FileSet.Slice() = (%q, %v), want (%q, nil)", gotSlice, err, target)
	}

	gotRange, err := fileSet.SpanRange(span)
	if err != nil {
		t.Fatalf("FileSet.SpanRange() unexpected error: %v", err)
	}

	wantRange := source.Range{
		Start: source.Position{Line: 4, Column: 12},
		End:   source.Position{Line: 4, Column: 21},
	}
	if gotRange != wantRange {
		t.Fatalf("SpanRange() = %+v, want %+v", gotRange, wantRange)
	}

	gotPos, err := fileSet.Position(file.ID(), start)
	if err != nil || gotPos != wantRange.Start {
		t.Fatalf("FileSet.Position() = (%+v, %v), want (%+v, nil)", gotPos, err, wantRange.Start)
	}

	gotOffset, err := file.Offset(wantRange.Start)
	if err != nil || gotOffset != start {
		t.Fatalf("File.Offset() = (%d, %v), want (%d, nil)", gotOffset, err, start)
	}
}

func TestFileLineSpanAndLineText(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("hello.tmznr", sampleSource)

	const targetLine = 4

	lineSpan, err := file.LineSpan(targetLine)
	if err != nil {
		t.Fatalf("LineSpan(%d) unexpected error: %v", targetLine, err)
	}

	lineSlice, err := file.Slice(lineSpan)
	if err != nil {
		t.Fatalf("Slice(LineSpan) unexpected error: %v", err)
	}

	lineText, err := file.LineText(targetLine)
	if err != nil {
		t.Fatalf("LineText(%d) unexpected error: %v", targetLine, err)
	}

	const wantLine = "    out := io.stdout();"
	if lineSlice != wantLine || lineText != wantLine {
		t.Fatalf("line mismatch: slice=%q text=%q want=%q", lineSlice, lineText, wantLine)
	}
}

func TestFileErrors(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	first := fileSet.Add("first.tmznr", "abc")
	second := fileSet.Add("second.tmznr", "abcdef")

	badBounds := []struct {
		start int
		end   int
	}{
		{start: -1, end: 1},
		{start: 2, end: 1},
		{start: 0, end: 4},
	}
	for _, bounds := range badBounds {
		_, err := first.Span(bounds.start, bounds.end)
		if !errors.Is(err, source.ErrInvalidSpan) {
			t.Fatalf("Span(%d, %d) err = %v, want ErrInvalidSpan", bounds.start, bounds.end, err)
		}
	}

	otherSpan := second.FullSpan()

	_, err := first.Slice(otherSpan)
	if !errors.Is(err, source.ErrDifferentFiles) {
		t.Fatalf("Slice(otherSpan) err = %v, want ErrDifferentFiles", err)
	}

	_, err = first.SpanRange(otherSpan)
	if !errors.Is(err, source.ErrDifferentFiles) {
		t.Fatalf("SpanRange(otherSpan) err = %v, want ErrDifferentFiles", err)
	}

	oversized := source.Span{File: first.ID(), Start: 0, End: 10}

	_, err = first.Slice(oversized)
	if !errors.Is(err, source.ErrInvalidSpan) {
		t.Fatalf("Slice(oversized) err = %v, want ErrInvalidSpan", err)
	}

	noFileSpan := source.Span{File: source.NoFileID, Start: 0, End: 1}

	_, err = first.Slice(noFileSpan)
	if !errors.Is(err, source.ErrInvalidSpan) {
		t.Fatalf("Slice(NoFileID) err = %v, want ErrInvalidSpan", err)
	}

	_, err = first.LineSpan(0)
	if !errors.Is(err, source.ErrPositionOutOfBounds) {
		t.Fatalf("LineSpan(0) err = %v, want ErrPositionOutOfBounds", err)
	}
}

func TestFileSetErrors(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()

	const unknownID = source.FileID(42)

	unknownSpan := source.Span{File: unknownID, Start: 0, End: 1}

	_, err := fileSet.Slice(unknownSpan)
	if !errors.Is(err, source.ErrFileNotFound) {
		t.Fatalf("FileSet.Slice(unknown) err = %v, want ErrFileNotFound", err)
	}

	_, err = fileSet.Position(unknownID, 0)
	if !errors.Is(err, source.ErrFileNotFound) {
		t.Fatalf("FileSet.Position(unknown) err = %v, want ErrFileNotFound", err)
	}

	_, err = fileSet.SpanRange(unknownSpan)
	if !errors.Is(err, source.ErrFileNotFound) {
		t.Fatalf("FileSet.SpanRange(unknown) err = %v, want ErrFileNotFound", err)
	}
}

func TestFileSetAttachFileNoIDCollisionAndIncludesExtras(t *testing.T) {
	t.Parallel()

	cacheBase := source.FileID(1 << 20)
	cacheFS := source.NewFileSetWithBaseID(cacheBase)
	cachedFile := cacheFS.Add("std/io.tmznr", "public type Writer struct {}\n")

	externalFS := source.NewFileSet()
	externalID1 := externalFS.Add("entry.tmznr", "function main() {}\n")

	fileSet := source.NewFileSet()
	fileSet.AttachFile(nil)
	fileSet.AttachFile(externalID1)
	// Idempotent duplicate attach must not increase Len or duplicate Files entry.
	fileSet.AttachFile(externalID1)
	fileSet.AttachFile(cachedFile)

	// Adding after attaching ID=1 must skip ID=1 and avoid colliding with externalID1.
	addedFile := fileSet.Add("extra.tmznr", "const x = 1i32;\n")
	if addedFile.ID() == externalID1.ID() {
		t.Fatalf("Add() collided with attached FileID %d", externalID1.ID())
	}

	// Attaching a different *File with an already-occupied ID must not corrupt existing entry.
	otherFS := source.NewFileSet()
	colliding := otherFS.Add("colliding.tmznr", "const bad = 0i32;\n")
	fileSet.AttachFile(colliding)

	wantFiles := []*source.File{externalID1, cachedFile, addedFile}
	assertFileSetContents(t, fileSet, wantFiles)
}

func assertFileSetContents(t *testing.T, fileSet *source.FileSet, wantFiles []*source.File) {
	t.Helper()

	if fileSet.Len() != len(wantFiles) {
		t.Fatalf("FileSet.Len() = %d, want %d", fileSet.Len(), len(wantFiles))
	}

	files := fileSet.Files()
	if len(files) != len(wantFiles) {
		t.Fatalf("len(FileSet.Files()) = %d, want %d", len(files), len(wantFiles))
	}

	for idx, wantFile := range wantFiles {
		if files[idx] != wantFile {
			t.Fatalf("Files()[%d] = %v, want %v", idx, files[idx], wantFile)
		}

		gotFile, found := fileSet.File(wantFile.ID())
		if !found || gotFile != wantFile {
			t.Fatalf("File(%d) = (%v, %v), want (%v, true)", wantFile.ID(), gotFile, found, wantFile)
		}

		sliced, err := fileSet.Slice(wantFile.FullSpan())
		if err != nil || sliced != wantFile.Content() {
			t.Fatalf("Slice(%d) = (%q, %v), want (%q, nil)", wantFile.ID(), sliced, err, wantFile.Content())
		}
	}
}
