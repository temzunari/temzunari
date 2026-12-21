package diag

import (
	"cmp"
	"fmt"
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

type diagDedupKey struct {
	severity Severity
	code     string
	message  string
	file     source.FileID
	start    int
	end      int
}

// Deduplicate removes exact duplicate diagnostics and suppresses cascading error storms
// emitted at the exact same primary span (keeping at most two distinct errors per span).
func (bag *Bag) Deduplicate() {
	if len(bag.items) <= 1 {
		return
	}

	const maxErrorsPerSpan = 2

	seen := make(map[diagDedupKey]bool, len(bag.items))
	spanErrCount := make(map[source.Span]int, len(bag.items))
	filtered := make([]Diagnostic, 0, len(bag.items))

	for _, item := range bag.items {
		span, hasSpan := item.PrimarySpan()
		key := diagDedupKey{
			severity: item.Severity,
			code:     item.Code,
			message:  item.Message,
			file:     span.File,
			start:    span.Start,
			end:      span.End,
		}

		if seen[key] {
			continue
		}

		if hasSpan && item.Severity == SeverityError {
			if spanErrCount[span] >= maxErrorsPerSpan {
				continue
			}

			spanErrCount[span]++
		}

		seen[key] = true

		filtered = append(filtered, item)
	}

	bag.items = filtered
}

// TruncateErrors caps the number of SeverityError diagnostics retained in bag when
// maxErrors > 0, appending a summary note indicating how many errors were omitted.
func (bag *Bag) TruncateErrors(maxErrors int) {
	if maxErrors <= 0 {
		return
	}

	kept := make([]Diagnostic, 0, len(bag.items))
	errorSeen := 0
	omitted := 0

	for _, item := range bag.items {
		if item.Severity != SeverityError {
			kept = append(kept, item)

			continue
		}

		if errorSeen < maxErrors {
			kept = append(kept, item)
			errorSeen++
		} else {
			omitted++
		}
	}

	if omitted > 0 {
		kept = append(kept, New(
			SeverityNote,
			fmt.Sprintf("omitted %d additional error(s); pass --max-errors=0 to show all", omitted),
		))
	}

	bag.items = kept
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
