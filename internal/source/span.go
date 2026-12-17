// Package source manages source files, byte spans, and line/column mappings.
package source

import (
	"errors"
	"fmt"
)

var (
	// ErrFileNotFound indicates that a FileID does not refer to any file in a FileSet.
	ErrFileNotFound = errors.New("source file not found")
	// ErrDifferentFiles indicates an operation combining spans from different files.
	ErrDifferentFiles = errors.New("spans belong to different files")
	// ErrInvalidSpan indicates a span with an invalid FileID or byte range.
	ErrInvalidSpan = errors.New("invalid source span")
	// ErrOffsetOutOfBounds indicates a byte offset outside [0, file.Size()].
	ErrOffsetOutOfBounds = errors.New("byte offset out of bounds")
	// ErrPositionOutOfBounds indicates a line or column outside the file's bounds.
	ErrPositionOutOfBounds = errors.New("source position out of bounds")
)

// FileID uniquely identifies a source file registered in a FileSet.
// The zero value (NoFileID) represents an invalid or missing file reference.
type FileID int

// NoFileID is the zero value of FileID, indicating no associated file.
const NoFileID FileID = 0

// IsValid reports whether fileID refers to a registered file.
func (fileID FileID) IsValid() bool {
	return fileID > NoFileID
}

// Span represents a half-open byte range [Start, End) within a source file.
type Span struct {
	File  FileID
	Start int
	End   int
}

// IsValid reports whether span has a valid FileID and non-negative ordered bounds.
func (span Span) IsValid() bool {
	return span.File.IsValid() && span.Start >= 0 && span.End >= span.Start
}

// IsEmpty reports whether span covers zero bytes.
func (span Span) IsEmpty() bool {
	return span.Start == span.End
}

// Len returns the byte length of span, or 0 if span is invalid.
func (span Span) Len() int {
	if !span.IsValid() {
		return 0
	}

	return span.End - span.Start
}

// Contains reports whether byte offset lies within the half-open range [Start, End).
func (span Span) Contains(offset int) bool {
	if !span.IsValid() {
		return false
	}

	return offset >= span.Start && offset < span.End
}

// Merge returns the smallest Span covering both span and other.
// It returns ErrInvalidSpan if either span is invalid, or ErrDifferentFiles
// if they belong to different files.
func (span Span) Merge(other Span) (Span, error) {
	if !span.IsValid() {
		return Span{File: NoFileID, Start: 0, End: 0}, fmt.Errorf("%w: %+v", ErrInvalidSpan, span)
	}

	if !other.IsValid() {
		return Span{File: NoFileID, Start: 0, End: 0}, fmt.Errorf("%w: %+v", ErrInvalidSpan, other)
	}

	if span.File != other.File {
		return Span{File: NoFileID, Start: 0, End: 0}, fmt.Errorf(
			"%w: file %d and file %d",
			ErrDifferentFiles,
			span.File,
			other.File,
		)
	}

	return Span{
		File:  span.File,
		Start: min(span.Start, other.Start),
		End:   max(span.End, other.End),
	}, nil
}

// Position represents a 1-based line and column location in a source file.
// Column is counted in Unicode code points (UTF-8 runes) from the start of the line.
type Position struct {
	Line   int
	Column int
}

// Range represents the start and end Positions of a Span within a file.
type Range struct {
	Start Position
	End   Position
}
