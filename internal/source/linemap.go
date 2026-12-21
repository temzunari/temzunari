package source

import (
	"fmt"
	"sort"
	"unicode/utf8"
)

const (
	firstLine             = 1
	firstColumn           = 1
	estimatedBytesPerLine = 32
)

// LineMap maps between 0-based byte offsets and 1-based line/column Positions.
// Lines are delimited by LF ('\n'); a trailing CR ('\r') before LF is stripped
// from line text and line bounds.
type LineMap struct {
	content    string
	lineStarts []int
}

// NewLineMap builds a LineMap by indexing line boundaries in content in a single pass.
// Handles LF ('\n'), CRLF ("\r\n"), and standalone CR ('\r') consistently with lexer.
func NewLineMap(content string) *LineMap {
	contentLen := len(content)
	initialCap := contentLen/estimatedBytesPerLine + 1
	lineStarts := make([]int, 1, initialCap)
	lineStarts[0] = 0

	for idx := 0; idx < contentLen; idx++ {
		switch content[idx] {
		case '\n':
			lineStarts = append(lineStarts, idx+1)
		case '\r':
			if idx+1 < contentLen && content[idx+1] == '\n' {
				idx++
			}

			lineStarts = append(lineStarts, idx+1)
		}
	}

	return &LineMap{
		content:    content,
		lineStarts: lineStarts,
	}
}

// LineCount returns the total number of lines (at least 1, even for empty input).
func (lineMap *LineMap) LineCount() int {
	return len(lineMap.lineStarts)
}

// Position converts a 0-based byte offset in [0, len(content)] to a 1-based Position.
func (lineMap *LineMap) Position(offset int) (Position, error) {
	if offset < 0 || offset > len(lineMap.content) {
		return Position{Line: 0, Column: 0}, fmt.Errorf(
			"%w: offset %d outside [0, %d]",
			ErrOffsetOutOfBounds,
			offset,
			len(lineMap.content),
		)
	}

	lineIdx := sort.Search(len(lineMap.lineStarts), func(candidate int) bool {
		return lineMap.lineStarts[candidate] > offset
	}) - 1

	lineStart := lineMap.lineStarts[lineIdx]
	column := utf8.RuneCountInString(lineMap.content[lineStart:offset]) + firstColumn

	return Position{
		Line:   lineIdx + firstLine,
		Column: column,
	}, nil
}

// Offset converts a 1-based Position to its 0-based byte offset.
// Column may be up to runeCount(line)+1, which maps to the end of the line.
func (lineMap *LineMap) Offset(pos Position) (int, error) {
	if pos.Column < firstColumn {
		return 0, fmt.Errorf(
			"%w: column %d must be >= %d",
			ErrPositionOutOfBounds,
			pos.Column,
			firstColumn,
		)
	}

	lineStart, lineEnd, err := lineMap.LineBounds(pos.Line)
	if err != nil {
		return 0, err
	}

	currentCol := firstColumn
	byteOffset := lineStart

	for currentCol < pos.Column {
		if byteOffset >= lineEnd {
			return 0, fmt.Errorf(
				"%w: column %d exceeds line %d length",
				ErrPositionOutOfBounds,
				pos.Column,
				pos.Line,
			)
		}

		_, width := utf8.DecodeRuneInString(lineMap.content[byteOffset:lineEnd])
		byteOffset += width
		currentCol++
	}

	return byteOffset, nil
}

// LineBounds returns the half-open byte range [start, end) for the 1-based line,
// excluding any trailing '\n' or "\r\n".
func (lineMap *LineMap) LineBounds(line int) (int, int, error) {
	lineCount := len(lineMap.lineStarts)
	if line < firstLine || line > lineCount {
		return 0, 0, fmt.Errorf(
			"%w: line %d outside [%d, %d]",
			ErrPositionOutOfBounds,
			line,
			firstLine,
			lineCount,
		)
	}

	lineIdx := line - firstLine
	lineStart := lineMap.lineStarts[lineIdx]
	lineEnd := len(lineMap.content)

	if lineIdx+1 < lineCount {
		lineEnd = lineMap.lineStarts[lineIdx+1] - 1
		if lineEnd > lineStart && lineMap.content[lineEnd] == '\n' && lineMap.content[lineEnd-1] == '\r' {
			lineEnd--
		}
	}

	return lineStart, lineEnd, nil
}

// LineText returns the text of the 1-based line without its trailing line terminator.
func (lineMap *LineMap) LineText(line int) (string, error) {
	lineStart, lineEnd, err := lineMap.LineBounds(line)
	if err != nil {
		return "", err
	}

	return lineMap.content[lineStart:lineEnd], nil
}
