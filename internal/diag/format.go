package diag

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/temzunari/temzunari/internal/source"
)

// Format selects the output serialization format for diagnostics.
type Format uint8

const (
	// FormatHuman renders human-readable colored source snippets.
	FormatHuman Format = iota
	// FormatJSON renders compact JSON Lines (JSONL), one diagnostic object per line.
	FormatJSON
	// FormatSARIF renders OASIS SARIF v2.1.0 JSON for CI/IDE static analysis integration.
	FormatSARIF
)

// DiagSchemaVersion is the stable schema version attached to JSON diagnostic output.
const DiagSchemaVersion = 1

const (
	sarifSchemaURL = "https://json.schemastore.org/sarif-2.1.0.json"
	sarifVersion   = "2.1.0"
)

// ErrInvalidFormat indicates an unrecognized --diag-format value.
var ErrInvalidFormat = errors.New("invalid diagnostic format (expected human, json, or sarif)")

// ParseFormat parses a CLI --diag-format value.
func ParseFormat(raw string) (Format, error) {
	switch raw {
	case "", "human":
		return FormatHuman, nil
	case "json":
		return FormatJSON, nil
	case "sarif":
		return FormatSARIF, nil
	default:
		return FormatHuman, ErrInvalidFormat
	}
}

// RenderFormatted writes diagnostics to writer using format (human, json, or sarif).
func RenderFormatted(
	writer io.Writer,
	format Format,
	color bool,
	fileSet *source.FileSet,
	diagnostics []Diagnostic,
) error {
	switch format {
	case FormatHuman:
		renderer := NewRendererWithOptions(RenderOptions{
			Color:    color,
			TabWidth: defaultTabWidth,
		})

		return renderer.RenderAll(writer, fileSet, diagnostics)
	case FormatJSON:
		return renderJSONL(writer, fileSet, diagnostics)
	case FormatSARIF:
		return renderSARIF(writer, fileSet, diagnostics)
	default:
		return ErrInvalidFormat
	}
}

func renderJSONL(writer io.Writer, fileSet *source.FileSet, diagnostics []Diagnostic) error {
	enc := json.NewEncoder(writer)
	enc.SetEscapeHTML(false)

	for _, item := range diagnostics {
		record := toJSONDiagnostic(fileSet, item)

		err := enc.Encode(record)
		if err != nil {
			return fmt.Errorf("encode json diagnostic: %w", err)
		}
	}

	return nil
}

func toJSONDiagnostic(fileSet *source.FileSet, item Diagnostic) map[string]any {
	spans := make([]map[string]any, 0, len(item.Labels))
	for _, label := range item.Labels {
		spans = append(spans, resolveJSONSpan(fileSet, label))
	}

	suggestions := make([]map[string]any, 0, len(item.Suggestions))

	for _, sug := range item.Suggestions {
		edits := make([]map[string]any, 0, len(sug.Edits))
		for _, edit := range sug.Edits {
			edits = append(edits, resolveJSONEdit(fileSet, edit))
		}

		suggestions = append(suggestions, map[string]any{
			"message":       sug.Message,
			"applicability": sug.Applicability.String(),
			"edits":         edits,
		})
	}

	record := map[string]any{
		"schema_version": DiagSchemaVersion,
		"severity":       item.Severity.String(),
		"message":        item.Message,
	}
	if item.Code != "" {
		record["code"] = item.Code
	}

	if len(spans) > 0 {
		record["spans"] = spans
	}

	if len(item.Notes) > 0 {
		record["notes"] = item.Notes
	}

	if len(item.Helps) > 0 {
		record["helps"] = item.Helps
	}

	if len(suggestions) > 0 {
		record["suggestions"] = suggestions
	}

	return record
}

func resolveJSONSpan(fileSet *source.FileSet, label Label) map[string]any {
	style := "primary"
	if label.Style == LabelSecondary {
		style = "secondary"
	}

	out := map[string]any{
		"file":         "",
		"start_offset": label.Span.Start,
		"end_offset":   label.Span.End,
		"start_line":   0,
		"start_column": 0,
		"end_line":     0,
		"end_column":   0,
		"style":        style,
	}
	if label.Message != "" {
		out["label"] = label.Message
	}

	if fileSet == nil || !label.Span.IsValid() {
		return out
	}

	file, ok := fileSet.File(label.Span.File)
	if !ok {
		return out
	}

	out["file"] = file.Path()

	spanRange, err := file.SpanRange(label.Span)
	if err == nil {
		out["start_line"] = spanRange.Start.Line
		out["start_column"] = spanRange.Start.Column
		out["end_line"] = spanRange.End.Line
		out["end_column"] = spanRange.End.Column
	}

	return out
}

func resolveJSONEdit(fileSet *source.FileSet, edit TextEdit) map[string]any {
	out := map[string]any{
		"file":         "",
		"start_offset": edit.Span.Start,
		"end_offset":   edit.Span.End,
		"start_line":   0,
		"start_column": 0,
		"end_line":     0,
		"end_column":   0,
		"replacement":  edit.Replacement,
	}

	if fileSet == nil || !edit.Span.IsValid() {
		return out
	}

	file, ok := fileSet.File(edit.Span.File)
	if !ok {
		return out
	}

	out["file"] = file.Path()

	spanRange, err := file.SpanRange(edit.Span)
	if err == nil {
		out["start_line"] = spanRange.Start.Line
		out["start_column"] = spanRange.Start.Column
		out["end_line"] = spanRange.End.Line
		out["end_column"] = spanRange.End.Column
	}

	return out
}

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name  string      `json:"name"`
	Rules []sarifRule `json:"rules,omitempty"`
}

type sarifRule struct {
	ID               string       `json:"id"`
	ShortDescription sarifMessage `json:"shortDescription"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifResult struct {
	RuleID           string          `json:"ruleId,omitempty"`
	Level            string          `json:"level"`
	Message          sarifMessage    `json:"message"`
	Locations        []sarifLocation `json:"locations,omitempty"`
	RelatedLocations []sarifLocation `json:"relatedLocations,omitempty"`
	Fixes            []sarifFix      `json:"fixes,omitempty"`
}

type sarifLocation struct {
	ID               int                   `json:"id,omitempty"`
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
	Message          *sarifMessage         `json:"message,omitempty"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           sarifRegion           `json:"region"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine   int `json:"startLine,omitempty"`
	StartColumn int `json:"startColumn,omitempty"`
	EndLine     int `json:"endLine,omitempty"`
	EndColumn   int `json:"endColumn,omitempty"`
	ByteOffset  int `json:"byteOffset,omitempty"`
	ByteLength  int `json:"byteLength,omitempty"`
}

type sarifFix struct {
	Description     sarifMessage          `json:"description"`
	ArtifactChanges []sarifArtifactChange `json:"artifactChanges"`
}

type sarifArtifactChange struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Replacements     []sarifReplacement    `json:"replacements"`
}

type sarifReplacement struct {
	DeletedRegion   sarifRegion  `json:"deletedRegion"`
	InsertedContent sarifContent `json:"insertedContent"`
}

type sarifContent struct {
	Text string `json:"text"`
}

func renderSARIF(writer io.Writer, fileSet *source.FileSet, diagnostics []Diagnostic) error {
	rulesMap := make(map[string]sarifRule)

	var rules []sarifRule

	results := make([]sarifResult, 0, len(diagnostics))

	for _, item := range diagnostics {
		if item.Code != "" {
			if _, exists := rulesMap[item.Code]; !exists {
				desc := item.Message
				if exp, ok := ExplainCode(item.Code); ok {
					desc = exp.Title
				}

				rule := sarifRule{
					ID:               item.Code,
					ShortDescription: sarifMessage{Text: desc},
				}
				rulesMap[item.Code] = rule
				rules = append(rules, rule)
			}
		}

		results = append(results, toSARIFResult(fileSet, item))
	}

	logDoc := sarifLog{
		Schema:  sarifSchemaURL,
		Version: sarifVersion,
		Runs: []sarifRun{
			{
				Tool: sarifTool{
					Driver: sarifDriver{
						Name:  "temzunari",
						Rules: rules,
					},
				},
				Results: results,
			},
		},
	}

	enc := json.NewEncoder(writer)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")

	err := enc.Encode(logDoc)
	if err != nil {
		return fmt.Errorf("encode sarif log: %w", err)
	}

	return nil
}

func toSARIFResult(fileSet *source.FileSet, item Diagnostic) sarifResult {
	var (
		locations []sarifLocation
		related   []sarifLocation
	)

	relatedID := 1

	for _, label := range item.Labels {
		loc, ok := toSARIFLocation(fileSet, label.Span, label.Message)
		if !ok {
			continue
		}

		if label.Style == LabelPrimary {
			locations = append(locations, loc)
		} else {
			loc.ID = relatedID
			relatedID++

			related = append(related, loc)
		}
	}

	fixes := buildSARIFFixes(fileSet, item.Suggestions)

	return sarifResult{
		RuleID:           item.Code,
		Level:            sarifLevel(item.Severity),
		Message:          sarifMessage{Text: item.Message},
		Locations:        locations,
		RelatedLocations: related,
		Fixes:            fixes,
	}
}

func emptySARIFLocation() sarifLocation {
	return sarifLocation{
		ID: 0,
		PhysicalLocation: sarifPhysicalLocation{
			ArtifactLocation: sarifArtifactLocation{URI: ""},
			Region: sarifRegion{
				StartLine:   0,
				StartColumn: 0,
				EndLine:     0,
				EndColumn:   0,
				ByteOffset:  0,
				ByteLength:  0,
			},
		},
		Message: nil,
	}
}

func toSARIFLocation(fileSet *source.FileSet, span source.Span, msg string) (sarifLocation, bool) {
	if fileSet == nil || !span.IsValid() {
		return emptySARIFLocation(), false
	}

	file, ok := fileSet.File(span.File)
	if !ok {
		return emptySARIFLocation(), false
	}

	region := sarifRegion{
		StartLine:   0,
		StartColumn: 0,
		EndLine:     0,
		EndColumn:   0,
		ByteOffset:  span.Start,
		ByteLength:  max(0, span.End-span.Start),
	}

	spanRange, err := file.SpanRange(span)
	if err == nil {
		region.StartLine = spanRange.Start.Line
		region.StartColumn = spanRange.Start.Column
		region.EndLine = spanRange.End.Line
		region.EndColumn = spanRange.End.Column
	}

	var sarifMsg *sarifMessage
	if msg != "" {
		sarifMsg = &sarifMessage{Text: msg}
	}

	return sarifLocation{
		ID: 0,
		PhysicalLocation: sarifPhysicalLocation{
			ArtifactLocation: sarifArtifactLocation{URI: file.Path()},
			Region:           region,
		},
		Message: sarifMsg,
	}, true
}

func buildSARIFFixes(fileSet *source.FileSet, suggestions []Suggestion) []sarifFix {
	if len(suggestions) == 0 || fileSet == nil {
		return nil
	}

	fixes := make([]sarifFix, 0, len(suggestions))

	for _, sug := range suggestions {
		changesByFile := make(map[string][]sarifReplacement)

		var fileOrder []string

		for _, edit := range sug.Edits {
			loc, ok := toSARIFLocation(fileSet, edit.Span, "")
			if !ok {
				continue
			}

			uri := loc.PhysicalLocation.ArtifactLocation.URI
			if _, exists := changesByFile[uri]; !exists {
				fileOrder = append(fileOrder, uri)
			}

			changesByFile[uri] = append(changesByFile[uri], sarifReplacement{
				DeletedRegion:   loc.PhysicalLocation.Region,
				InsertedContent: sarifContent{Text: edit.Replacement},
			})
		}

		if len(fileOrder) == 0 {
			continue
		}

		artifactChanges := make([]sarifArtifactChange, 0, len(fileOrder))
		for _, uri := range fileOrder {
			artifactChanges = append(artifactChanges, sarifArtifactChange{
				ArtifactLocation: sarifArtifactLocation{URI: uri},
				Replacements:     changesByFile[uri],
			})
		}

		fixes = append(fixes, sarifFix{
			Description:     sarifMessage{Text: sug.Message},
			ArtifactChanges: artifactChanges,
		})
	}

	return fixes
}

func sarifLevel(severity Severity) string {
	switch severity {
	case SeverityError:
		return severityErrorName
	case SeverityWarning:
		return severityWarningName
	case SeverityNote:
		return severityNoteName
	default:
		return severityNoteName
	}
}
