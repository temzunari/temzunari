// Package project implements Temzunari's declarative `temzunari.toml` manifest parser,
// decentralized dependency resolver, `temzunari.lock` verification, `vendor`/`tree`/`verify`,
// `build.tmznr` declarative DAG + capability-sandboxed execution, and SHA-256 content-hashed build cache.
package project

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrInvalidTOML indicates a syntax error in a `temzunari.toml` or `temzunari.lock` file.
var ErrInvalidTOML = errors.New("invalid TOML syntax")

const tomlMinQuotedLen = 2

// TOMLDocument represents a parsed minimal-subset TOML document mapped by table path -> key -> value.
type TOMLDocument struct {
	Tables map[string]map[string]any
}

// ParseTOML parses a Pure Go subset of TOML supporting tables (`[section]`, `[parent.child]`,
// `[[array]]`), dotted keys, multi-line arrays, inline tables (`{ k = "v", ... }`),
// quoted strings, booleans, integers, and `#` comments.
func ParseTOML(input string) (*TOMLDocument, error) {
	doc := &TOMLDocument{
		Tables: map[string]map[string]any{"": make(map[string]any)},
	}
	curTable := ""
	arrayCounters := make(map[string]int)
	lines := strings.Split(strings.ReplaceAll(input, "\r\n", "\n"), "\n")

	for idx := 0; idx < len(lines); idx++ {
		lineNum := idx + 1
		line := strings.TrimSpace(stripTOMLComment(lines[idx]))

		if line == "" {
			continue
		}

		if nextTable, handled, err := parseTOMLHeader(doc, line, arrayCounters); handled {
			if err != nil {
				return nil, fmt.Errorf("%w: line %d: %w", ErrInvalidTOML, lineNum, err)
			}

			curTable = nextTable

			continue
		}

		consumed, err := parseTOMLKeyValueLines(doc, curTable, lines, idx)
		if err != nil {
			return nil, fmt.Errorf("%w: line %d: %w", ErrInvalidTOML, lineNum, err)
		}

		idx += consumed
	}

	return doc, nil
}

func parseTOMLHeader(
	doc *TOMLDocument,
	line string,
	arrayCounters map[string]int,
) (string, bool, error) {
	if strings.HasPrefix(line, "[[") && strings.HasSuffix(line, "]]") {
		rawName := strings.TrimSpace(line[2 : len(line)-2])
		if rawName == "" {
			return "", true, ErrInvalidTOML
		}

		count := arrayCounters[rawName]
		arrayCounters[rawName] = count + 1
		tableKey := fmt.Sprintf("%s#%d", rawName, count)
		doc.Tables[tableKey] = make(map[string]any)

		return tableKey, true, nil
	}

	if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
		rawName := strings.TrimSpace(line[1 : len(line)-1])

		parts, err := splitTOMLDottedKey(rawName)
		if err != nil || len(parts) == 0 {
			return "", true, ErrInvalidTOML
		}

		canonical := strings.Join(parts, ".")
		tbl := ensureTOMLTableHierarchy(doc, parts, canonical)
		doc.Tables[canonical] = tbl

		return canonical, true, nil
	}

	return "", false, nil
}

// ensureTOMLTableHierarchy creates and links nested sub-table maps so `[dependencies.foo]`
// is accessible both via `doc.Tables["dependencies.foo"]` and `doc.Tables["dependencies"]["foo"]`.
func ensureTOMLTableHierarchy(doc *TOMLDocument, parts []string, canonical string) map[string]any {
	if existing, ok := doc.Tables[canonical]; ok {
		return existing
	}

	if len(parts) == 1 {
		tbl := make(map[string]any)
		doc.Tables[canonical] = tbl

		return tbl
	}

	rootName := parts[0]
	parent, exists := doc.Tables[rootName]

	if !exists {
		parent = make(map[string]any)
		doc.Tables[rootName] = parent
	}

	prefix := rootName
	for _, seg := range parts[1:] {
		prefix = prefix + "." + seg

		var child map[string]any

		if existingChild, ok := parent[seg].(map[string]any); ok {
			child = existingChild
		} else {
			child = make(map[string]any)
			parent[seg] = child
		}

		doc.Tables[prefix] = child
		parent = child
	}

	return parent
}

func parseTOMLKeyValueLines(doc *TOMLDocument, curTable string, lines []string, startIdx int) (int, error) {
	firstLine := strings.TrimSpace(stripTOMLComment(lines[startIdx]))

	keyRaw, valHead, ok := splitTOMLKeyEquals(firstLine)
	if !ok {
		return 0, fmt.Errorf("%w: missing '=' in %q", ErrInvalidTOML, firstLine)
	}

	keyParts, err := splitTOMLDottedKey(keyRaw)
	if err != nil || len(keyParts) == 0 {
		return 0, fmt.Errorf("%w: invalid key %q", ErrInvalidTOML, keyRaw)
	}

	rawVal, consumed, err := collectMultilineTOMLValue(strings.TrimSpace(valHead), lines, startIdx)
	if err != nil {
		return consumed, fmt.Errorf("key %q: %w", keyRaw, err)
	}

	val, err := parseTOMLValue(rawVal)
	if err != nil {
		return consumed, fmt.Errorf("key %q: %w", keyRaw, err)
	}

	assignDottedTOMLValue(doc.Tables[curTable], keyParts, val)

	return consumed, nil
}

func collectMultilineTOMLValue(initial string, lines []string, startIdx int) (string, int, error) {
	depth := bracketDelta(initial)
	if depth <= 0 {
		return initial, 0, nil
	}

	var builder strings.Builder

	builder.WriteString(initial)

	consumed := 0
	for nextIdx := startIdx + 1; nextIdx < len(lines) && depth > 0; nextIdx++ {
		consumed++

		part := strings.TrimSpace(stripTOMLComment(lines[nextIdx]))
		if part == "" {
			continue
		}

		builder.WriteByte(' ')
		builder.WriteString(part)
		depth += bracketDelta(part)
	}

	if depth != 0 {
		return "", consumed, fmt.Errorf("%w: unclosed '[' or '{' in multi-line value", ErrInvalidTOML)
	}

	return builder.String(), consumed, nil
}

func bracketDelta(text string) int {
	var state tomlQuoteState

	delta := 0

	for idx := range len(text) {
		ch := text[idx]
		if state.advance(ch) {
			continue
		}

		switch ch {
		case '[', '{':
			delta++
		case ']', '}':
			delta--
		}
	}

	return delta
}

func assignDottedTOMLValue(tbl map[string]any, parts []string, val any) {
	cur := tbl

	for _, seg := range parts[:len(parts)-1] {
		next, ok := cur[seg].(map[string]any)
		if !ok {
			next = make(map[string]any)
			cur[seg] = next
		}

		cur = next
	}

	cur[parts[len(parts)-1]] = val
}

func splitTOMLKeyEquals(line string) (string, string, bool) {
	var state tomlQuoteState

	for idx := range len(line) {
		ch := line[idx]
		if state.advance(ch) {
			continue
		}

		if ch == '=' {
			return strings.TrimSpace(line[:idx]), line[idx+1:], true
		}
	}

	return "", "", false
}

func splitTOMLDottedKey(raw string) ([]string, error) {
	var (
		parts []string
		state tomlQuoteState
		start = 0
	)

	for idx := range len(raw) {
		ch := raw[idx]
		if state.advance(ch) {
			continue
		}

		if ch == '.' {
			seg, err := unquoteTOMLKeySegment(strings.TrimSpace(raw[start:idx]))
			if err != nil {
				return nil, err
			}

			parts = append(parts, seg)
			start = idx + 1
		}
	}

	lastSeg, err := unquoteTOMLKeySegment(strings.TrimSpace(raw[start:]))
	if err != nil {
		return nil, err
	}

	parts = append(parts, lastSeg)

	return parts, nil
}

func unquoteTOMLKeySegment(seg string) (string, error) {
	if seg == "" {
		return "", ErrInvalidTOML
	}

	if strings.HasPrefix(seg, `"`) && strings.HasSuffix(seg, `"`) && len(seg) >= tomlMinQuotedLen {
		unquoted, err := strconv.Unquote(seg)
		if err != nil {
			return "", fmt.Errorf("unquote key %q: %w", seg, err)
		}

		return unquoted, nil
	}

	if strings.HasPrefix(seg, "'") && strings.HasSuffix(seg, "'") && len(seg) >= tomlMinQuotedLen {
		return seg[1 : len(seg)-1], nil
	}

	return seg, nil
}

type tomlQuoteState struct {
	inDouble bool
	inSingle bool
	escaped  bool
}

func (state *tomlQuoteState) advance(curByte byte) bool {
	if state.escaped {
		state.escaped = false

		return true
	}

	if state.inDouble {
		switch curByte {
		case '\\':
			state.escaped = true
		case '"':
			state.inDouble = false
		}

		return true
	}

	if state.inSingle {
		if curByte == '\'' {
			state.inSingle = false
		}

		return true
	}

	if curByte == '"' {
		state.inDouble = true

		return true
	}

	if curByte == '\'' {
		state.inSingle = true

		return true
	}

	return false
}

func stripTOMLComment(line string) string {
	var state tomlQuoteState

	for idx := range len(line) {
		curByte := line[idx]
		if state.advance(curByte) {
			continue
		}

		if curByte == '#' {
			return line[:idx]
		}
	}

	return line
}

func parseTOMLValue(raw string) (any, error) {
	if raw == "" {
		return nil, ErrInvalidTOML
	}

	if val, handled, err := parseTOMLQuotedOrBool(raw); handled {
		return val, err
	}

	if strings.HasPrefix(raw, "[") && strings.HasSuffix(raw, "]") {
		return parseTOMLArray(raw[1 : len(raw)-1])
	}

	if strings.HasPrefix(raw, "{") && strings.HasSuffix(raw, "}") {
		return parseTOMLInlineTable(raw[1 : len(raw)-1])
	}

	num, err := strconv.ParseInt(strings.ReplaceAll(raw, "_", ""), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("parse value %q: %w", raw, err)
	}

	return num, nil
}

func parseTOMLQuotedOrBool(raw string) (any, bool, error) {
	if strings.HasPrefix(raw, `"`) && strings.HasSuffix(raw, `"`) && len(raw) >= tomlMinQuotedLen {
		unquoted, err := strconv.Unquote(raw)
		if err != nil {
			return nil, true, fmt.Errorf("unquote string: %w", err)
		}

		return unquoted, true, nil
	}

	if strings.HasPrefix(raw, "'") && strings.HasSuffix(raw, "'") && len(raw) >= tomlMinQuotedLen {
		return raw[1 : len(raw)-1], true, nil
	}

	if raw == "true" {
		return true, true, nil
	}

	if raw == "false" {
		return false, true, nil
	}

	return nil, false, nil
}

func parseTOMLArray(inner string) ([]string, error) {
	trimmed := strings.TrimSpace(inner)
	if trimmed == "" {
		return nil, nil
	}

	parts := splitTOMLComma(trimmed)
	out := make([]string, 0, len(parts))

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		val, err := parseTOMLValue(part)
		if err != nil {
			return nil, err
		}

		str, ok := val.(string)
		if !ok {
			str = fmt.Sprint(val)
		}

		out = append(out, str)
	}

	return out, nil
}

func parseTOMLInlineTable(inner string) (map[string]any, error) {
	res := make(map[string]any)
	trimmed := strings.TrimSpace(inner)

	if trimmed == "" {
		return res, nil
	}

	for _, part := range splitTOMLComma(trimmed) {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		key, rawVal, ok := splitTOMLKeyEquals(part)
		if !ok {
			return nil, ErrInvalidTOML
		}

		val, err := parseTOMLValue(strings.TrimSpace(rawVal))
		if err != nil {
			return nil, err
		}

		res[strings.TrimSpace(key)] = val
	}

	return res, nil
}

func splitTOMLComma(text string) []string {
	var (
		parts []string
		state tomlQuoteState
		start = 0
		depth = 0
	)

	for idx := range len(text) {
		curByte := text[idx]
		if state.advance(curByte) {
			continue
		}

		switch curByte {
		case '[', '{':
			depth++
		case ']', '}':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, text[start:idx])
				start = idx + 1
			}
		}
	}

	parts = append(parts, text[start:])

	return parts
}
