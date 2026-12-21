package lsp

import (
	"unicode/utf16"
	"unicode/utf8"

	"github.com/temzunari/temzunari/internal/source"
)

const (
	utf16UnitsBMP    = 1
	utf16UnitsAstral = 2
)

// utf16UnitsForRune returns the number of UTF-16 code units needed to encode r
// according to LSP 3.17 section 3.17 (Position UTF-16 encoding).
func utf16UnitsForRune(r rune) int {
	if units := utf16.RuneLen(r); units > 0 {
		return units
	}

	return utf16UnitsBMP
}

// utf16LenInString returns the UTF-16 code unit length of a UTF-8 string.
func utf16LenInString(text string) int {
	units := 0

	for idx := 0; idx < len(text); {
		codePoint, width := utf8.DecodeRuneInString(text[idx:])
		if codePoint == utf8.RuneError && width == 1 {
			units += utf16UnitsBMP
			idx++

			continue
		}

		units += utf16UnitsForRune(codePoint)
		idx += width
	}

	return units
}

// ByteOffsetToPosition converts a 0-based UTF-8 byte offset in srcFile to an
// LSP 3.17 0-based line and UTF-16 code unit character Position.
func ByteOffsetToPosition(srcFile *source.File, offset int) (Position, bool) {
	if srcFile == nil {
		return Position{Line: 0, Character: 0}, false
	}

	content := srcFile.Content()
	clamped := min(max(0, offset), len(content))

	srcPos, err := srcFile.Position(clamped)
	if err != nil {
		return Position{Line: 0, Character: 0}, false
	}

	lineSpan, lineErr := srcFile.LineSpan(srcPos.Line)
	if lineErr != nil {
		return Position{Line: 0, Character: 0}, false
	}

	colEnd := min(max(clamped, lineSpan.Start), lineSpan.End)
	utf16Col := utf16LenInString(content[lineSpan.Start:colEnd])

	return Position{
		Line:      max(0, srcPos.Line-1),
		Character: utf16Col,
	}, true
}

// PositionToByteOffset converts an LSP 3.17 0-based line and UTF-16 code unit
// character Position into a 0-based UTF-8 byte offset in srcFile.
func PositionToByteOffset(srcFile *source.File, pos Position) int {
	if srcFile == nil || pos.Line < 0 {
		return 0
	}

	lineNum := pos.Line + 1
	if lineNum > srcFile.LineCount() {
		return srcFile.Size()
	}

	lineSpan, err := srcFile.LineSpan(lineNum)
	if err != nil {
		return srcFile.Size()
	}

	if pos.Character <= 0 {
		return lineSpan.Start
	}

	lineText := srcFile.Content()[lineSpan.Start:lineSpan.End]

	return lineSpan.Start + utf16ColToByteOffset(lineText, pos.Character)
}

func utf16ColToByteOffset(lineText string, targetCol int) int {
	units := 0
	byteIdx := 0

	for byteIdx < len(lineText) && units < targetCol {
		codePoint, width := utf8.DecodeRuneInString(lineText[byteIdx:])
		if codePoint == utf8.RuneError && width == 1 {
			units += utf16UnitsBMP
			byteIdx++

			continue
		}

		runeUnits := utf16UnitsForRune(codePoint)
		if units+runeUnits > targetCol {
			// Position falls inside a surrogate pair; snap to the rune boundary.
			break
		}

		units += runeUnits
		byteIdx += width
	}

	return byteIdx
}

func positionToByteOffset(srcFile *source.File, pos Position) int {
	return PositionToByteOffset(srcFile, pos)
}

func spanToLSPRange(fileSet *source.FileSet, span source.Span) (string, Range, bool) {
	if fileSet == nil || !span.IsValid() {
		return "", zeroRange(), false
	}

	file, ok := fileSet.File(span.File)
	if !ok {
		return "", zeroRange(), false
	}

	startPos, startOK := ByteOffsetToPosition(file, span.Start)
	if !startOK {
		return "", zeroRange(), false
	}

	endPos, endOK := ByteOffsetToPosition(file, span.End)
	if !endOK {
		return "", zeroRange(), false
	}

	return PathToURI(file.Path()), Range{
		Start: startPos,
		End:   endPos,
	}, true
}

// ApplyContentChanges applies sequential LSP 3.17 incremental or full-document
// content changes using UTF-16 code unit positions.
func ApplyContentChanges(content string, changes []TextDocumentContentChangeEvent) string {
	current := content

	for _, change := range changes {
		if change.Range == nil {
			current = change.Text

			continue
		}

		fileSet := source.NewFileSet()
		srcFile := fileSet.Add("<change>", current)
		startOff := PositionToByteOffset(srcFile, change.Range.Start)
		endOff := max(startOff, PositionToByteOffset(srcFile, change.Range.End))

		current = current[:startOff] + change.Text + current[endOff:]
	}

	return current
}
