package diag

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/temzunari/temzunari/internal/source"
)

const (
	defaultTabWidth     = 4
	minGutterWidth      = 1
	minMarkerWidth      = 1
	firstLineColumn     = 1
	maxInlineMultiLines = 6
	elidedEdgeLines     = 2

	ansiReset      = "\x1b[0m"
	ansiBold       = "\x1b[1m"
	ansiBoldRed    = "\x1b[1;31m"
	ansiBoldGreen  = "\x1b[1;32m"
	ansiBoldYellow = "\x1b[1;33m"
	ansiBoldBlue   = "\x1b[1;34m"
	ansiBoldCyan   = "\x1b[1;36m"
)

// RenderOptions configures diagnostic rendering behavior.
type RenderOptions struct {
	Color    bool
	TabWidth int
}

// DefaultRenderOptions returns the default rendering configuration with ANSI color enabled.
func DefaultRenderOptions() RenderOptions {
	return RenderOptions{
		Color:    true,
		TabWidth: defaultTabWidth,
	}
}

// Renderer formats diagnostics with source snippets and span highlights.
type Renderer struct {
	color    bool
	tabWidth int
}

// NewRenderer creates a Renderer using DefaultRenderOptions (ANSI color enabled).
func NewRenderer() *Renderer {
	return NewRendererWithOptions(DefaultRenderOptions())
}

// NewRendererWithOptions creates a Renderer using the provided options.
// A non-positive TabWidth falls back to the default width of 4 spaces.
func NewRendererWithOptions(options RenderOptions) *Renderer {
	tabWidth := options.TabWidth
	if tabWidth <= 0 {
		tabWidth = defaultTabWidth
	}

	return &Renderer{
		color:    options.Color,
		tabWidth: tabWidth,
	}
}

// Render writes a formatted diagnostic to writer using fileSet to resolve source snippets.
func (renderer *Renderer) Render(
	writer io.Writer,
	fileSet *source.FileSet,
	diagnostic Diagnostic,
) error {
	resolved, unresolvedNotes := resolveLabels(fileSet, diagnostic.Labels)
	gutterWidth := computeGutterWidth(resolved)
	groups := groupLabelsByFile(resolved)

	state := renderWriter{
		renderer:    renderer,
		writer:      writer,
		gutterWidth: gutterWidth,
		err:         nil,
	}

	state.writeHeader(diagnostic)

	hasFooter := len(diagnostic.Notes) > 0 ||
		len(unresolvedNotes) > 0 ||
		len(diagnostic.Helps) > 0 ||
		len(diagnostic.Suggestions) > 0
	if len(groups) > 0 {
		state.writeFileGroups(diagnostic.Severity, groups, hasFooter)
	}

	state.writeFooter(fileSet, diagnostic.Notes, unresolvedNotes, diagnostic.Helps, diagnostic.Suggestions)

	if state.err != nil {
		return fmt.Errorf("render diagnostic: %w", state.err)
	}

	return nil
}

// RenderAll writes each diagnostic to writer, separated by a blank line.
func (renderer *Renderer) RenderAll(
	writer io.Writer,
	fileSet *source.FileSet,
	diagnostics []Diagnostic,
) error {
	for idx, diagnostic := range diagnostics {
		if idx > 0 {
			_, err := io.WriteString(writer, "\n")
			if err != nil {
				return fmt.Errorf("render diagnostic separator: %w", err)
			}
		}

		err := renderer.Render(writer, fileSet, diagnostic)
		if err != nil {
			return err
		}
	}

	return nil
}

// Format returns the rendered string for diagnostic.
func (renderer *Renderer) Format(fileSet *source.FileSet, diagnostic Diagnostic) string {
	var builder strings.Builder

	err := renderer.Render(&builder, fileSet, diagnostic)
	if err != nil {
		return ""
	}

	return builder.String()
}

// FormatAll returns the rendered string for all diagnostics separated by blank lines.
func (renderer *Renderer) FormatAll(fileSet *source.FileSet, diagnostics []Diagnostic) string {
	var builder strings.Builder

	err := renderer.RenderAll(&builder, fileSet, diagnostics)
	if err != nil {
		return ""
	}

	return builder.String()
}

func (renderer *Renderer) style(ansiCode, text string) string {
	if !renderer.color || ansiCode == "" || text == "" {
		return text
	}

	return ansiCode + text + ansiReset
}

func (renderer *Renderer) severityColor(severity Severity) string {
	switch severity {
	case SeverityError:
		return ansiBoldRed
	case SeverityWarning:
		return ansiBoldYellow
	case SeverityNote:
		return ansiBoldCyan
	default:
		return ansiBold
	}
}

func (renderer *Renderer) labelColor(severity Severity, labelStyle LabelStyle) string {
	switch labelStyle {
	case LabelPrimary:
		return renderer.severityColor(severity)
	case LabelSecondary:
		return ansiBoldBlue
	default:
		return ansiBold
	}
}

type resolvedLabel struct {
	file      *source.File
	label     Label
	startLine int
	startCol  int
	endLine   int
	endCol    int
	order     int
}

type fileGroup struct {
	file   *source.File
	labels []resolvedLabel
}

func resolveLabels(fileSet *source.FileSet, labels []Label) ([]resolvedLabel, []string) {
	var (
		resolved        []resolvedLabel
		unresolvedNotes []string
	)

	for idx, label := range labels {
		item, ok := resolveSingleLabel(fileSet, label, idx)
		if !ok {
			if label.Message != "" {
				unresolvedNotes = append(unresolvedNotes, label.Message)
			}

			continue
		}

		resolved = append(resolved, item)
	}

	return resolved, unresolvedNotes
}

func resolveSingleLabel(
	fileSet *source.FileSet,
	label Label,
	order int,
) (resolvedLabel, bool) {
	empty := resolvedLabel{
		file:      nil,
		label:     label,
		startLine: 0,
		startCol:  0,
		endLine:   0,
		endCol:    0,
		order:     order,
	}

	if fileSet == nil || !label.Span.IsValid() {
		return empty, false
	}

	file, found := fileSet.File(label.Span.File)
	if !found {
		return empty, false
	}

	spanRange, err := file.SpanRange(label.Span)
	if err != nil {
		return empty, false
	}

	endLine := spanRange.End.Line
	endCol := spanRange.End.Column

	// If a half-open span ends at column 1 of a subsequent line, clamp it to
	// the end of the preceding line so the trailing newline does not highlight
	// an unrelated following line.
	if endLine > spanRange.Start.Line && endCol == firstLineColumn {
		prevLine := endLine - 1

		prevText, lineErr := file.LineText(prevLine)
		if lineErr == nil {
			endLine = prevLine
			endCol = utf8.RuneCountInString(prevText) + firstLineColumn
		}
	}

	return resolvedLabel{
		file:      file,
		label:     label,
		startLine: spanRange.Start.Line,
		startCol:  spanRange.Start.Column,
		endLine:   endLine,
		endCol:    endCol,
		order:     order,
	}, true
}

func computeGutterWidth(resolved []resolvedLabel) int {
	maxLine := 0
	for _, item := range resolved {
		if item.endLine > maxLine {
			maxLine = item.endLine
		}
	}

	if maxLine == 0 {
		return minGutterWidth
	}

	return max(minGutterWidth, len(strconv.Itoa(maxLine)))
}

func groupLabelsByFile(resolved []resolvedLabel) []fileGroup {
	if len(resolved) == 0 {
		return nil
	}

	primaryFile := primaryResolvedFile(resolved)

	var (
		fileOrder []source.FileID
		byFile    = make(map[source.FileID]*fileGroup, len(resolved))
	)

	if primaryFile != nil {
		fileOrder = append(fileOrder, primaryFile.ID())
		byFile[primaryFile.ID()] = &fileGroup{
			file:   primaryFile,
			labels: nil,
		}
	}

	for _, item := range resolved {
		fileID := item.file.ID()

		group, exists := byFile[fileID]
		if !exists {
			group = &fileGroup{
				file:   item.file,
				labels: nil,
			}
			byFile[fileID] = group

			fileOrder = append(fileOrder, fileID)
		}

		group.labels = append(group.labels, item)
	}

	groups := make([]fileGroup, 0, len(fileOrder))

	for _, fileID := range fileOrder {
		group := byFile[fileID]
		slices.SortStableFunc(group.labels, compareResolvedLabels)
		groups = append(groups, *group)
	}

	return groups
}

func primaryResolvedFile(resolved []resolvedLabel) *source.File {
	for _, item := range resolved {
		if item.label.Style == LabelPrimary {
			return item.file
		}
	}

	return resolved[0].file
}

func primaryGroupAnchor(group fileGroup) resolvedLabel {
	for _, item := range group.labels {
		if item.label.Style == LabelPrimary {
			return item
		}
	}

	return group.labels[0]
}

func compareResolvedLabels(left, right resolvedLabel) int {
	if order := cmp.Compare(left.startLine, right.startLine); order != 0 {
		return order
	}

	if order := cmp.Compare(left.startCol, right.startCol); order != 0 {
		return order
	}

	if order := cmp.Compare(left.endLine, right.endLine); order != 0 {
		return order
	}

	if order := cmp.Compare(left.endCol, right.endCol); order != 0 {
		return order
	}

	return cmp.Compare(left.order, right.order)
}

type renderWriter struct {
	renderer    *Renderer
	writer      io.Writer
	gutterWidth int
	err         error
}

func (state *renderWriter) writeString(text string) {
	if state.err != nil {
		return
	}

	_, err := io.WriteString(state.writer, text)
	if err != nil {
		state.err = err
	}
}

func (state *renderWriter) writeHeader(diagnostic Diagnostic) {
	heading := diagnostic.Severity.String()
	if diagnostic.Code != "" {
		heading = heading + "[" + diagnostic.Code + "]"
	}

	coloredHeading := state.renderer.style(
		state.renderer.severityColor(diagnostic.Severity),
		heading,
	)
	coloredMessage := state.renderer.style(ansiBold, ": "+diagnostic.Message)

	state.writeString(coloredHeading)
	state.writeString(coloredMessage)
	state.writeString("\n")
}

func (state *renderWriter) writeFileGroups(
	severity Severity,
	groups []fileGroup,
	hasFooter bool,
) {
	for idx, group := range groups {
		marker := "-->"
		if idx > 0 {
			marker = ":::"
		}

		anchor := primaryGroupAnchor(group)
		state.writeLocationLine(marker, group.file.Path(), anchor.startLine, anchor.startCol)
		state.writeEmptyGutter()
		state.writeGroupLabels(severity, group)
	}

	if hasFooter {
		state.writeEmptyGutter()
	}
}

func (state *renderWriter) writeLocationLine(marker, path string, line, column int) {
	pad := strings.Repeat(" ", state.gutterWidth)
	styledMarker := state.renderer.style(ansiBoldBlue, marker)
	location := fmt.Sprintf("%s:%d:%d", path, line, column)

	state.writeString(pad)
	state.writeString(styledMarker)
	state.writeString(" ")
	state.writeString(location)
	state.writeString("\n")
}

func (state *renderWriter) writeEmptyGutter() {
	pad := strings.Repeat(" ", state.gutterWidth+1)
	pipe := state.renderer.style(ansiBoldBlue, "|")

	state.writeString(pad)
	state.writeString(pipe)
	state.writeString("\n")
}

func (state *renderWriter) writeElisionLine() {
	dots := state.renderer.style(ansiBoldBlue, "...")

	state.writeString(dots)
	state.writeString("\n")
}

func (state *renderWriter) writeSourceLine(lineNumber int, lineText string) {
	lineNumText := fmt.Sprintf("%*d", state.gutterWidth, lineNumber)
	styledGutter := state.renderer.style(ansiBoldBlue, lineNumText+" |")
	expanded := expandTabs(lineText, state.renderer.tabWidth)

	state.writeString(styledGutter)

	if expanded != "" {
		state.writeString(" ")
		state.writeString(expanded)
	}

	state.writeString("\n")
}

func (state *renderWriter) writeGroupLabels(severity Severity, group fileGroup) {
	lastLine := 0
	idx := 0

	for idx < len(group.labels) {
		current := group.labels[idx]
		if lastLine > 0 && current.startLine > lastLine+1 {
			state.writeElisionLine()
		}

		if current.startLine == current.endLine {
			batchEnd := idx + 1
			for batchEnd < len(group.labels) {
				next := group.labels[batchEnd]
				if next.startLine != current.startLine || next.endLine != current.startLine {
					break
				}

				batchEnd++
			}

			state.writeSingleLineBatch(severity, group.file, current.startLine, group.labels[idx:batchEnd], lastLine)
			lastLine = max(lastLine, current.startLine)
			idx = batchEnd

			continue
		}

		state.writeMultiLineLabel(severity, current, lastLine)
		lastLine = max(lastLine, current.endLine)
		idx++
	}
}

func (state *renderWriter) writeSingleLineBatch(
	severity Severity,
	file *source.File,
	lineNumber int,
	labels []resolvedLabel,
	lastPrintedLine int,
) {
	lineText, err := file.LineText(lineNumber)
	if err != nil {
		return
	}

	if lineNumber > lastPrintedLine {
		state.writeSourceLine(lineNumber, lineText)
	}

	for _, item := range labels {
		state.writeUnderline(
			severity,
			item.label.Style,
			lineText,
			item.startCol,
			item.endCol,
			item.label.Message,
		)
	}
}

func (state *renderWriter) writeMultiLineLabel(severity Severity, item resolvedLabel, lastPrintedLine int) {
	totalLines := item.endLine - item.startLine + 1
	if totalLines <= maxInlineMultiLines {
		for lineNumber := item.startLine; lineNumber <= item.endLine; lineNumber++ {
			state.writeMultiLineRow(severity, item, lineNumber, lastPrintedLine)
			lastPrintedLine = max(lastPrintedLine, lineNumber)
		}

		return
	}

	headEnd := item.startLine + elidedEdgeLines - 1

	for lineNumber := item.startLine; lineNumber <= headEnd; lineNumber++ {
		state.writeMultiLineRow(severity, item, lineNumber, lastPrintedLine)
		lastPrintedLine = max(lastPrintedLine, lineNumber)
	}

	state.writeElisionLine()

	tailStart := item.endLine - elidedEdgeLines + 1

	for lineNumber := tailStart; lineNumber <= item.endLine; lineNumber++ {
		state.writeMultiLineRow(severity, item, lineNumber, lastPrintedLine)
		lastPrintedLine = max(lastPrintedLine, lineNumber)
	}
}

func (state *renderWriter) writeMultiLineRow(
	severity Severity,
	item resolvedLabel,
	lineNumber int,
	lastPrintedLine int,
) {
	lineText, err := item.file.LineText(lineNumber)
	if err != nil {
		return
	}

	if lineNumber > lastPrintedLine {
		state.writeSourceLine(lineNumber, lineText)
	}

	lineEndCol := utf8.RuneCountInString(lineText) + firstLineColumn
	startCol := firstLineColumn
	endCol := lineEndCol
	message := ""

	switch lineNumber {
	case item.startLine:
		startCol = item.startCol
	case item.endLine:
		endCol = item.endCol
		message = item.label.Message
	default:
		startCol = firstNonSpaceColumn(lineText)
	}

	state.writeUnderline(severity, item.label.Style, lineText, startCol, endCol, message)
}

func (state *renderWriter) writeUnderline(
	severity Severity,
	labelStyle LabelStyle,
	lineText string,
	startCol int,
	endCol int,
	message string,
) {
	displayStart := displayColumn(lineText, startCol, state.renderer.tabWidth)
	displayEnd := displayColumn(lineText, endCol, state.renderer.tabWidth)
	markerWidth := max(minMarkerWidth, displayEnd-displayStart)

	markerChar := "^"
	if labelStyle == LabelSecondary {
		markerChar = "-"
	}

	marker := strings.Repeat(markerChar, markerWidth)
	if message != "" {
		marker = marker + " " + message
	}

	pad := strings.Repeat(" ", state.gutterWidth+1)
	pipe := state.renderer.style(ansiBoldBlue, "|")
	offsetPad := strings.Repeat(" ", displayStart)
	styledMarker := state.renderer.style(
		state.renderer.labelColor(severity, labelStyle),
		marker,
	)

	state.writeString(pad)
	state.writeString(pipe)
	state.writeString(" ")
	state.writeString(offsetPad)
	state.writeString(styledMarker)
	state.writeString("\n")
}

func (state *renderWriter) writeFooter(
	fileSet *source.FileSet,
	notes, unresolvedNotes, helps []string,
	suggestions []Suggestion,
) {
	for _, note := range notes {
		state.writeFooterLine("note", ansiBoldCyan, note)
	}

	for _, note := range unresolvedNotes {
		state.writeFooterLine("note", ansiBoldCyan, note)
	}

	for _, help := range helps {
		state.writeFooterLine("help", ansiBoldGreen, help)
	}

	for _, suggestion := range suggestions {
		state.writeSuggestion(fileSet, suggestion)
	}
}

func (state *renderWriter) writeSuggestion(fileSet *source.FileSet, suggestion Suggestion) {
	msg := suggestion.Message
	if msg == "" {
		msg = "consider applying this fix"
	}

	state.writeFooterLine("help", ansiBoldGreen, msg)

	if fileSet == nil || len(suggestion.Edits) == 0 {
		return
	}

	for _, edit := range suggestion.Edits {
		state.writeSuggestionEdit(fileSet, edit)
	}
}

func (state *renderWriter) writeSuggestionEdit(fileSet *source.FileSet, edit TextEdit) {
	if !edit.Span.IsValid() {
		return
	}

	file, ok := fileSet.File(edit.Span.File)
	if !ok {
		return
	}

	spanRange, err := file.SpanRange(edit.Span)
	if err != nil || spanRange.Start.Line != spanRange.End.Line {
		return
	}

	lineText, err := file.LineText(spanRange.Start.Line)
	if err != nil {
		return
	}

	runes := []rune(lineText)
	startIdx := max(0, min(len(runes), spanRange.Start.Column-firstLineColumn))
	endIdx := max(startIdx, min(len(runes), spanRange.End.Column-firstLineColumn))

	patched := string(runes[:startIdx]) + edit.Replacement + string(runes[endIdx:])
	state.writeSourceLine(spanRange.Start.Line, patched)
}

func (state *renderWriter) writeFooterLine(kind, kindColor, message string) {
	pad := strings.Repeat(" ", state.gutterWidth+1)
	equals := state.renderer.style(ansiBoldBlue, "=")
	styledKind := state.renderer.style(kindColor, kind+":")

	state.writeString(pad)
	state.writeString(equals)
	state.writeString(" ")
	state.writeString(styledKind)
	state.writeString(" ")
	state.writeString(message)
	state.writeString("\n")
}

func expandTabs(lineText string, tabWidth int) string {
	if !strings.ContainsRune(lineText, '\t') {
		return lineText
	}

	return strings.ReplaceAll(lineText, "\t", strings.Repeat(" ", tabWidth))
}

func displayColumn(lineText string, runeCol int, tabWidth int) int {
	if runeCol <= firstLineColumn {
		return 0
	}

	target := runeCol - firstLineColumn
	offset := 0
	consumed := 0

	for _, char := range lineText {
		if consumed >= target {
			return offset
		}

		if char == '\t' {
			offset += tabWidth
		} else {
			offset += RuneDisplayWidth(char)
		}

		consumed++
	}

	return offset + (target - consumed)
}

func firstNonSpaceColumn(lineText string) int {
	column := firstLineColumn

	for _, char := range lineText {
		if char != ' ' && char != '\t' {
			return column
		}

		column++
	}

	return firstLineColumn
}
