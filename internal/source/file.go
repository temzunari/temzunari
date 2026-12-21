package source

import (
	"fmt"
	"slices"
)

// File represents an immutable source file registered in a FileSet.
type File struct {
	id      FileID
	path    string
	content string
	lineMap *LineMap
}

// ID returns the unique identifier assigned to file.
func (file *File) ID() FileID {
	return file.id
}

// Path returns the display path or module path of file.
func (file *File) Path() string {
	return file.path
}

// Content returns the complete immutable source text of file.
func (file *File) Content() string {
	return file.content
}

// Size returns the byte length of file's content.
func (file *File) Size() int {
	return len(file.content)
}

// LineCount returns the total number of lines in file.
func (file *File) LineCount() int {
	return file.lineMap.LineCount()
}

// FullSpan returns the Span covering the entire file.
func (file *File) FullSpan() Span {
	return Span{
		File:  file.id,
		Start: 0,
		End:   len(file.content),
	}
}

// Span constructs a validated half-open Span [start, end) within file.
func (file *File) Span(start, end int) (Span, error) {
	if start < 0 || end < start || end > len(file.content) {
		return Span{File: NoFileID, Start: 0, End: 0}, fmt.Errorf(
			"%w: [%d, %d) outside [0, %d]",
			ErrInvalidSpan,
			start,
			end,
			len(file.content),
		)
	}

	return Span{
		File:  file.id,
		Start: start,
		End:   end,
	}, nil
}

// Position converts a 0-based byte offset in file to a 1-based Position.
func (file *File) Position(offset int) (Position, error) {
	return file.lineMap.Position(offset)
}

// Offset converts a 1-based Position in file to a 0-based byte offset.
func (file *File) Offset(pos Position) (int, error) {
	return file.lineMap.Offset(pos)
}

// SpanRange converts both endpoints of span into 1-based Positions.
func (file *File) SpanRange(span Span) (Range, error) {
	err := file.validateSpan(span)
	if err != nil {
		return Range{
			Start: Position{Line: 0, Column: 0},
			End:   Position{Line: 0, Column: 0},
		}, err
	}

	startPos, err := file.lineMap.Position(span.Start)
	if err != nil {
		return Range{
			Start: Position{Line: 0, Column: 0},
			End:   Position{Line: 0, Column: 0},
		}, err
	}

	endPos, err := file.lineMap.Position(span.End)
	if err != nil {
		return Range{
			Start: Position{Line: 0, Column: 0},
			End:   Position{Line: 0, Column: 0},
		}, err
	}

	return Range{
		Start: startPos,
		End:   endPos,
	}, nil
}

// LineSpan returns the Span of the 1-based line, excluding its line terminator.
func (file *File) LineSpan(line int) (Span, error) {
	lineStart, lineEnd, err := file.lineMap.LineBounds(line)
	if err != nil {
		return Span{File: NoFileID, Start: 0, End: 0}, err
	}

	return Span{
		File:  file.id,
		Start: lineStart,
		End:   lineEnd,
	}, nil
}

// LineText returns the text of the 1-based line without its trailing line terminator.
func (file *File) LineText(line int) (string, error) {
	return file.lineMap.LineText(line)
}

// Slice extracts the source text covered by span.
func (file *File) Slice(span Span) (string, error) {
	err := file.validateSpan(span)
	if err != nil {
		return "", err
	}

	return file.content[span.Start:span.End], nil
}

func (file *File) validateSpan(span Span) error {
	if !span.IsValid() {
		return fmt.Errorf("%w: %+v", ErrInvalidSpan, span)
	}

	if span.File != file.id {
		return fmt.Errorf(
			"%w: expected file %d, got %d",
			ErrDifferentFiles,
			file.id,
			span.File,
		)
	}

	if span.End > len(file.content) {
		return fmt.Errorf(
			"%w: span end %d exceeds size %d",
			ErrInvalidSpan,
			span.End,
			len(file.content),
		)
	}

	return nil
}

// FileSet owns the collection of source files in a compilation or evaluation session.
type FileSet struct {
	baseID FileID
	nextID FileID
	files  []*File
	byID   map[FileID]*File
}

// NewFileSet creates an empty FileSet whose FileIDs start at 1.
func NewFileSet() *FileSet {
	return &FileSet{
		baseID: 1,
		nextID: 1,
		files:  nil,
		byID:   nil,
	}
}

// NewFileSetWithBaseID creates an empty FileSet whose FileIDs start at baseID.
// If baseID is invalid (0), it defaults to 1.
func NewFileSetWithBaseID(baseID FileID) *FileSet {
	if !baseID.IsValid() {
		baseID = 1
	}

	return &FileSet{
		baseID: baseID,
		nextID: baseID,
		files:  nil,
		byID:   nil,
	}
}

// Add registers a new immutable source file in fileSet and returns it.
func (fileSet *FileSet) Add(path, content string) *File {
	nextID := fileSet.allocateID()
	file := &File{
		id:      nextID,
		path:    path,
		content: content,
		lineMap: NewLineMap(content),
	}

	fileSet.files = append(fileSet.files, file)
	if fileSet.byID != nil {
		fileSet.byID[nextID] = file
	}

	return file
}

// AttachFile registers an existing immutable File (e.g. from a shared module cache)
// into fileSet under its original FileID so spans referencing it resolve cleanly.
// Attaching the same File more than once is a no-op; attaching a different File
// whose FileID is already occupied is ignored to prevent ID collision corruption.
func (fileSet *FileSet) AttachFile(file *File) {
	if file == nil || !file.id.IsValid() {
		return
	}

	if fileSet.byID == nil {
		fileSet.byID = make(map[FileID]*File, len(fileSet.files)+1)
		for _, existing := range fileSet.files {
			fileSet.byID[existing.id] = existing
		}
	}

	if _, exists := fileSet.byID[file.id]; exists {
		return
	}

	fileSet.byID[file.id] = file
	fileSet.files = append(fileSet.files, file)
}

// File returns the File registered under fileID, or (nil, false) if not found.
func (fileSet *FileSet) File(fileID FileID) (*File, bool) {
	if !fileID.IsValid() {
		return nil, false
	}

	if fileSet.byID != nil {
		file, ok := fileSet.byID[fileID]

		return file, ok
	}

	base := fileSet.effectiveBaseID()
	if fileID >= base {
		idx := int(fileID - base)
		if idx < len(fileSet.files) {
			return fileSet.files[idx], true
		}
	}

	return nil, false
}

// Len returns the number of files registered in fileSet (including attached files).
func (fileSet *FileSet) Len() int {
	return len(fileSet.files)
}

// Files returns a shallow copy of all registered files (including attached files)
// in registration order.
func (fileSet *FileSet) Files() []*File {
	return slices.Clone(fileSet.files)
}

// Slice extracts the source text covered by span from its registered file.
func (fileSet *FileSet) Slice(span Span) (string, error) {
	file, err := fileSet.lookupFile(span.File)
	if err != nil {
		return "", err
	}

	return file.Slice(span)
}

// Position converts a 0-based byte offset in the specified file to a 1-based Position.
func (fileSet *FileSet) Position(fileID FileID, offset int) (Position, error) {
	file, err := fileSet.lookupFile(fileID)
	if err != nil {
		return Position{Line: 0, Column: 0}, err
	}

	return file.Position(offset)
}

// SpanRange converts both endpoints of span into 1-based Positions.
func (fileSet *FileSet) SpanRange(span Span) (Range, error) {
	file, err := fileSet.lookupFile(span.File)
	if err != nil {
		return Range{
			Start: Position{Line: 0, Column: 0},
			End:   Position{Line: 0, Column: 0},
		}, err
	}

	return file.SpanRange(span)
}

func (fileSet *FileSet) lookupFile(fileID FileID) (*File, error) {
	file, ok := fileSet.File(fileID)
	if !ok {
		return nil, fmt.Errorf("%w: id %d", ErrFileNotFound, fileID)
	}

	return file, nil
}

func (fileSet *FileSet) effectiveBaseID() FileID {
	if !fileSet.baseID.IsValid() {
		return 1
	}

	return fileSet.baseID
}

func (fileSet *FileSet) allocateID() FileID {
	nextID := fileSet.nextID
	if !nextID.IsValid() {
		nextID = fileSet.effectiveBaseID()
	}

	if fileSet.byID != nil {
		for {
			if _, taken := fileSet.byID[nextID]; !taken {
				break
			}

			nextID++
		}
	}

	fileSet.nextID = nextID + 1

	return nextID
}
