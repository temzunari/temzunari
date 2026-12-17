package diag

import (
	"cmp"
	"slices"

	"github.com/temzunari/temzunari/internal/source"
)

// Bag collects diagnostics produced across frontend and evaluation stages.
type Bag struct {
	items []Diagnostic
}

// NewBag creates an empty diagnostic Bag.
func NewBag() *Bag {
	return &Bag{
		items: nil,
	}
}

// Add appends a defensive copy of diagnostic to bag.
func (bag *Bag) Add(diagnostic Diagnostic) {
	bag.items = append(bag.items, diagnostic.Clone())
}

// AddError appends an error diagnostic anchored at span.
func (bag *Bag) AddError(span source.Span, message string) {
	bag.Add(NewError(message, span))
}

// AddWarning appends a warning diagnostic anchored at span.
func (bag *Bag) AddWarning(span source.Span, message string) {
	bag.Add(NewWarning(message, span))
}

// Extend appends defensive copies of all diagnostics from other into bag.
func (bag *Bag) Extend(other *Bag) {
	if other == nil || len(other.items) == 0 {
		return
	}

	for _, item := range other.items {
		bag.items = append(bag.items, item.Clone())
	}
}

// Len returns the total number of diagnostics in bag.
func (bag *Bag) Len() int {
	return len(bag.items)
}

// IsEmpty reports whether bag contains no diagnostics.
func (bag *Bag) IsEmpty() bool {
	return len(bag.items) == 0
}

// HasErrors reports whether bag contains at least one SeverityError diagnostic.
func (bag *Bag) HasErrors() bool {
	return bag.ErrorCount() > 0
}

// ErrorCount returns the number of SeverityError diagnostics in bag.
func (bag *Bag) ErrorCount() int {
	return bag.countSeverity(SeverityError)
}

// WarningCount returns the number of SeverityWarning diagnostics in bag.
func (bag *Bag) WarningCount() int {
	return bag.countSeverity(SeverityWarning)
}

// Diagnostics returns a deep-copied slice of all diagnostics in bag.
func (bag *Bag) Diagnostics() []Diagnostic {
	if len(bag.items) == 0 {
		return nil
	}

	result := make([]Diagnostic, len(bag.items))
	for idx, item := range bag.items {
		result[idx] = item.Clone()
	}

	return result
}

// Sort stably orders diagnostics by primary source location, severity, code, and message.
// Diagnostics with valid source locations are placed before locationless diagnostics.
func (bag *Bag) Sort() {
	slices.SortStableFunc(bag.items, compareDiagnostics)
}

func (bag *Bag) countSeverity(severity Severity) int {
	count := 0

	for _, item := range bag.items {
		if item.Severity == severity {
			count++
		}
	}

	return count
}

func compareDiagnostics(left, right Diagnostic) int {
	leftSpan, leftHasSpan := left.PrimarySpan()
	rightSpan, rightHasSpan := right.PrimarySpan()

	if leftHasSpan != rightHasSpan {
		if leftHasSpan {
			return -1
		}

		return 1
	}

	if leftHasSpan {
		if order := compareSpans(leftSpan, rightSpan); order != 0 {
			return order
		}
	}

	if order := cmp.Compare(left.Severity, right.Severity); order != 0 {
		return order
	}

	if order := cmp.Compare(left.Code, right.Code); order != 0 {
		return order
	}

	return cmp.Compare(left.Message, right.Message)
}

func compareSpans(left, right source.Span) int {
	if order := cmp.Compare(left.File, right.File); order != 0 {
		return order
	}

	if order := cmp.Compare(left.Start, right.Start); order != 0 {
		return order
	}

	return cmp.Compare(left.End, right.End)
}
