// Package diag defines structured diagnostics, collection bags, and formatted rendering.
package diag

import (
	"slices"

	"github.com/temzunari/temzunari/internal/source"
)

// Severity represents the impact level of a diagnostic.
type Severity int

const (
	// SeverityError indicates a fatal error that prevents successful execution or compilation.
	SeverityError Severity = iota
	// SeverityWarning indicates a non-fatal potential issue.
	SeverityWarning
	// SeverityNote indicates supplementary informational output.
	SeverityNote
)

// String returns the lowercase label for severity.
func (severity Severity) String() string {
	switch severity {
	case SeverityError:
		return "error"
	case SeverityWarning:
		return "warning"
	case SeverityNote:
		return "note"
	default:
		return "unknown"
	}
}

// LabelStyle distinguishes primary diagnostic spans from secondary context spans.
type LabelStyle int

const (
	// LabelPrimary highlights the main location responsible for the diagnostic.
	LabelPrimary LabelStyle = iota
	// LabelSecondary highlights related context locations.
	LabelSecondary
)

// Label attaches a source span and optional explanation to a Diagnostic.
type Label struct {
	Span    source.Span
	Message string
	Style   LabelStyle
}

// PrimaryLabel creates a primary Label for span with an optional message.
func PrimaryLabel(span source.Span, message string) Label {
	return Label{
		Span:    span,
		Message: message,
		Style:   LabelPrimary,
	}
}

// SecondaryLabel creates a secondary Label for span with an optional message.
func SecondaryLabel(span source.Span, message string) Label {
	return Label{
		Span:    span,
		Message: message,
		Style:   LabelSecondary,
	}
}

// Diagnostic represents a structured compiler or interpreter diagnostic.
type Diagnostic struct {
	Severity Severity
	Code     string
	Message  string
	Labels   []Label
	Notes    []string
	Helps    []string
}

// New creates a Diagnostic without source labels.
func New(severity Severity, message string) Diagnostic {
	return Diagnostic{
		Severity: severity,
		Code:     "",
		Message:  message,
		Labels:   nil,
		Notes:    nil,
		Helps:    nil,
	}
}

// NewError creates an error Diagnostic, attaching primarySpan as a primary label if valid.
func NewError(message string, primarySpan source.Span) Diagnostic {
	return newWithPrimarySpan(SeverityError, message, primarySpan)
}

// NewWarning creates a warning Diagnostic, attaching primarySpan as a primary label if valid.
func NewWarning(message string, primarySpan source.Span) Diagnostic {
	return newWithPrimarySpan(SeverityWarning, message, primarySpan)
}

// NewNote creates a note Diagnostic, attaching primarySpan as a primary label if valid.
func NewNote(message string, primarySpan source.Span) Diagnostic {
	return newWithPrimarySpan(SeverityNote, message, primarySpan)
}

func newWithPrimarySpan(severity Severity, message string, primarySpan source.Span) Diagnostic {
	diagnostic := New(severity, message)
	if primarySpan.IsValid() {
		diagnostic.Labels = []Label{PrimaryLabel(primarySpan, "")}
	}

	return diagnostic
}

// WithCode returns a copy of diagnostic with code set.
func (diagnostic Diagnostic) WithCode(code string) Diagnostic {
	copied := diagnostic.Clone()
	copied.Code = code

	return copied
}

// WithLabel returns a copy of diagnostic with label appended.
func (diagnostic Diagnostic) WithLabel(label Label) Diagnostic {
	copied := diagnostic.Clone()
	copied.Labels = append(copied.Labels, label)

	return copied
}

// WithPrimaryLabel returns a copy of diagnostic with a primary label appended.
func (diagnostic Diagnostic) WithPrimaryLabel(span source.Span, message string) Diagnostic {
	return diagnostic.WithLabel(PrimaryLabel(span, message))
}

// WithSecondaryLabel returns a copy of diagnostic with a secondary label appended.
func (diagnostic Diagnostic) WithSecondaryLabel(span source.Span, message string) Diagnostic {
	return diagnostic.WithLabel(SecondaryLabel(span, message))
}

// WithNote returns a copy of diagnostic with note appended.
func (diagnostic Diagnostic) WithNote(note string) Diagnostic {
	copied := diagnostic.Clone()
	copied.Notes = append(copied.Notes, note)

	return copied
}

// WithHelp returns a copy of diagnostic with help appended.
func (diagnostic Diagnostic) WithHelp(help string) Diagnostic {
	copied := diagnostic.Clone()
	copied.Helps = append(copied.Helps, help)

	return copied
}

// PrimarySpan returns the first valid primary label's span, falling back to the
// first valid label's span if no primary label is present.
func (diagnostic Diagnostic) PrimarySpan() (source.Span, bool) {
	for _, label := range diagnostic.Labels {
		if label.Style == LabelPrimary && label.Span.IsValid() {
			return label.Span, true
		}
	}

	for _, label := range diagnostic.Labels {
		if label.Span.IsValid() {
			return label.Span, true
		}
	}

	return source.Span{File: source.NoFileID, Start: 0, End: 0}, false
}

// Clone returns a deep copy of diagnostic so slice fields do not alias.
func (diagnostic Diagnostic) Clone() Diagnostic {
	return Diagnostic{
		Severity: diagnostic.Severity,
		Code:     diagnostic.Code,
		Message:  diagnostic.Message,
		Labels:   slices.Clone(diagnostic.Labels),
		Notes:    slices.Clone(diagnostic.Notes),
		Helps:    slices.Clone(diagnostic.Helps),
	}
}
