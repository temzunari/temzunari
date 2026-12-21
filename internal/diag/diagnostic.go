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

const (
	severityErrorName   = "error"
	severityWarningName = "warning"
	severityNoteName    = "note"
)

// String returns the lowercase label for severity.
func (severity Severity) String() string {
	switch severity {
	case SeverityError:
		return severityErrorName
	case SeverityWarning:
		return severityWarningName
	case SeverityNote:
		return severityNoteName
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

// Applicability classifies how safely a structured Fix-It suggestion can be applied automatically,
// following rustc's diagnostic Applicability model.
type Applicability uint8

const (
	// ApplicabilityUnspecified indicates the confidence level is not specified.
	ApplicabilityUnspecified Applicability = iota
	// ApplicabilityMachineApplicable indicates the fix is almost certainly what the user wants
	// and can be applied automatically by `temzunari fix` or LSP Quick Fix without human review.
	ApplicabilityMachineApplicable
	// ApplicabilityMaybeIncorrect indicates the fix might change semantics or need human review.
	ApplicabilityMaybeIncorrect
	// ApplicabilityHasPlaceholders indicates the fix contains placeholder text the user must fill in.
	ApplicabilityHasPlaceholders
)

// String returns the canonical kebab-case identifier for applicability.
func (applicability Applicability) String() string {
	switch applicability {
	case ApplicabilityMachineApplicable:
		return "machine-applicable"
	case ApplicabilityMaybeIncorrect:
		return "maybe-incorrect"
	case ApplicabilityHasPlaceholders:
		return "has-placeholders"
	case ApplicabilityUnspecified:
		return "unspecified"
	default:
		return "unspecified"
	}
}

// TextEdit represents a single byte-span replacement in a source file.
type TextEdit struct {
	Span        source.Span
	Replacement string
}

// Suggestion represents a structured Fix-It consisting of one or more non-overlapping edits.
type Suggestion struct {
	Message       string
	Edits         []TextEdit
	Applicability Applicability
}

// Clone returns a deep copy of suggestion.
func (suggestion Suggestion) Clone() Suggestion {
	return Suggestion{
		Message:       suggestion.Message,
		Edits:         slices.Clone(suggestion.Edits),
		Applicability: suggestion.Applicability,
	}
}

// Diagnostic represents a structured compiler or interpreter diagnostic.
type Diagnostic struct {
	Severity    Severity
	Code        string
	Message     string
	Labels      []Label
	Notes       []string
	Helps       []string
	Suggestions []Suggestion
}

// New creates a Diagnostic without source labels.
func New(severity Severity, message string) Diagnostic {
	return Diagnostic{
		Severity:    severity,
		Code:        "",
		Message:     message,
		Labels:      nil,
		Notes:       nil,
		Helps:       nil,
		Suggestions: nil,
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

// WithSuggestion returns a copy of diagnostic with suggestion appended.
func (diagnostic Diagnostic) WithSuggestion(suggestion Suggestion) Diagnostic {
	copied := diagnostic.Clone()
	copied.Suggestions = append(copied.Suggestions, suggestion.Clone())

	return copied
}

// WithMachineFix returns a copy of diagnostic with a single-span MachineApplicable suggestion.
func (diagnostic Diagnostic) WithMachineFix(message string, span source.Span, replacement string) Diagnostic {
	return diagnostic.WithSuggestion(Suggestion{
		Message:       message,
		Edits:         []TextEdit{{Span: span, Replacement: replacement}},
		Applicability: ApplicabilityMachineApplicable,
	})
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
	var suggestions []Suggestion
	if len(diagnostic.Suggestions) > 0 {
		suggestions = make([]Suggestion, len(diagnostic.Suggestions))
		for idx, item := range diagnostic.Suggestions {
			suggestions[idx] = item.Clone()
		}
	}

	return Diagnostic{
		Severity:    diagnostic.Severity,
		Code:        diagnostic.Code,
		Message:     diagnostic.Message,
		Labels:      slices.Clone(diagnostic.Labels),
		Notes:       slices.Clone(diagnostic.Notes),
		Helps:       slices.Clone(diagnostic.Helps),
		Suggestions: suggestions,
	}
}
