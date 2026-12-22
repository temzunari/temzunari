package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// ErrInvalidHeader indicates a malformed LSP JSON-RPC Content-Length framing header.
var ErrInvalidHeader = errors.New("invalid LSP Content-Length header")

// RPCMessage represents an incoming or outgoing JSON-RPC 2.0 frame.
type RPCMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError represents a JSON-RPC 2.0 error object.
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// TextDocumentContentChangeEvent represents one incremental or full-document change
// in a `textDocument/didChange` notification.
type TextDocumentContentChangeEvent struct {
	Range       *Range `json:"range,omitempty"`
	RangeLength *int   `json:"rangeLength,omitempty"`
	Text        string `json:"text"`
}

// CancelParams represents the parameters of an LSP `$/cancelRequest` notification.
type CancelParams struct {
	ID json.RawMessage `json:"id"`
}

// ParameterInformation represents a single parameter of a callable signature.
type ParameterInformation struct {
	Label         string `json:"label"`
	Documentation string `json:"documentation,omitempty"`
}

// SignatureInformation represents the signature of something callable.
type SignatureInformation struct {
	Label         string                 `json:"label"`
	Documentation string                 `json:"documentation,omitempty"`
	Parameters    []ParameterInformation `json:"parameters,omitempty"`
}

// SignatureHelp represents an LSP `textDocument/signatureHelp` response.
type SignatureHelp struct {
	Signatures      []SignatureInformation `json:"signatures"`
	ActiveSignature int                    `json:"activeSignature"`
	ActiveParameter int                    `json:"activeParameter"`
}

// Position is a 0-based LSP line and UTF-16 character offset.
type Position struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// Range is a half-open LSP range `[Start, End)`.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Location pairs a document URI with a Range.
type Location struct {
	URI   string `json:"uri"`
	Range Range  `json:"range"`
}

// TextEdit describes a single range replacement in an LSP workspace or formatting edit.
type TextEdit struct {
	Range   Range  `json:"range"`
	NewText string `json:"newText"`
}

// WorkspaceEdit maps document URIs to lists of TextEdits.
type WorkspaceEdit struct {
	Changes map[string][]TextEdit `json:"changes,omitempty"`
}

// Diagnostic represents an LSP 3.17 publishDiagnostics entry.
type Diagnostic struct {
	Range              Range                   `json:"range"`
	Severity           int                     `json:"severity"`
	Code               string                  `json:"code,omitempty"`
	Source             string                  `json:"source"`
	Message            string                  `json:"message"`
	RelatedInformation []DiagnosticRelatedInfo `json:"relatedInformation,omitempty"`
}

// DiagnosticRelatedInfo links secondary diagnostic labels to related source locations.
type DiagnosticRelatedInfo struct {
	Location Location `json:"location"`
	Message  string   `json:"message"`
}

// Hover represents an LSP `textDocument/hover` response.
type Hover struct {
	Contents MarkupContent `json:"contents"`
	Range    *Range        `json:"range,omitempty"`
}

// MarkupContent holds Markdown or plaintext hover text.
type MarkupContent struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// CompletionItem represents a single LSP completion candidate.
type CompletionItem struct {
	Label         string `json:"label"`
	Kind          int    `json:"kind"`
	Detail        string `json:"detail,omitempty"`
	Documentation string `json:"documentation,omitempty"`
}

// CodeAction represents an LSP Quick Fix derived from `diag.Suggestion`.
type CodeAction struct {
	Title       string         `json:"title"`
	Kind        string         `json:"kind"`
	IsPreferred bool           `json:"isPreferred,omitempty"`
	Edit        *WorkspaceEdit `json:"edit,omitempty"`
}

// InlayHint represents an LSP 3.17 inline type or parameter hint.
type InlayHint struct {
	Position     Position `json:"position"`
	Label        string   `json:"label"`
	Kind         int      `json:"kind"`
	PaddingLeft  bool     `json:"paddingLeft,omitempty"`
	PaddingRight bool     `json:"paddingRight,omitempty"`
}

// SymbolInformation represents an LSP `workspace/symbol` match.
type SymbolInformation struct {
	Name     string   `json:"name"`
	Kind     int      `json:"kind"`
	Location Location `json:"location"`
}

// CallHierarchyItem represents a function node in LSP 3.17 Call Hierarchy.
type CallHierarchyItem struct {
	Name           string `json:"name"`
	Kind           int    `json:"kind"`
	URI            string `json:"uri"`
	Range          Range  `json:"range"`
	SelectionRange Range  `json:"selectionRange"`
}

// CallHierarchyIncomingCall represents an incoming caller edge.
type CallHierarchyIncomingCall struct {
	From       CallHierarchyItem `json:"from"`
	FromRanges []Range           `json:"fromRanges"`
}

// CallHierarchyOutgoingCall represents an outgoing callee edge.
type CallHierarchyOutgoingCall struct {
	To         CallHierarchyItem `json:"to"`
	FromRanges []Range           `json:"fromRanges"`
}

// SemanticTokens holds delta-encoded LSP 3.17 semantic token data.
type SemanticTokens struct {
	Data []int `json:"data"`
}

const maxLSPMessageBytes = 32 * 1024 * 1024

// ReadMessage reads a single Content-Length framed JSON-RPC message from reader.
func ReadMessage(reader *bufio.Reader) (*RPCMessage, error) {
	contentLen, hdrErr := readLSPContentLength(reader)
	if hdrErr != nil {
		return nil, hdrErr
	}

	body := make([]byte, contentLen)

	_, readErr := io.ReadFull(reader, body)
	if readErr != nil {
		return nil, fmt.Errorf("read lsp body: %w", readErr)
	}

	var msg RPCMessage

	unmarshalErr := json.Unmarshal(body, &msg)
	if unmarshalErr != nil {
		return nil, fmt.Errorf("decode lsp json: %w", unmarshalErr)
	}

	return &msg, nil
}

func readLSPContentLength(reader *bufio.Reader) (int, error) {
	contentLen := -1

	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return 0, fmt.Errorf("read lsp header: %w", err)
		}

		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed == "" {
			break
		}

		parsed, matched, parseErr := parseContentLengthHeader(trimmed)
		if parseErr != nil {
			return 0, parseErr
		}

		if matched {
			contentLen = parsed
		}
	}

	if contentLen < 0 {
		return 0, ErrInvalidHeader
	}

	return contentLen, nil
}

func parseContentLengthHeader(line string) (int, bool, error) {
	name, val, hasColon := strings.Cut(line, ":")
	if !hasColon || !strings.EqualFold(strings.TrimSpace(name), "Content-Length") {
		return 0, false, nil
	}

	parsed, convErr := strconv.Atoi(strings.TrimSpace(val))
	if convErr != nil || parsed < 0 || parsed > maxLSPMessageBytes {
		return 0, false, fmt.Errorf("%w: %q", ErrInvalidHeader, line)
	}

	return parsed, true, nil
}

// WriteMessage writes a Content-Length framed JSON-RPC message to writer.
func WriteMessage(writer io.Writer, msg any) error {
	body, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("marshal lsp message: %w", err)
	}

	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body))

	_, hdrErr := io.WriteString(writer, header)
	if hdrErr != nil {
		return fmt.Errorf("write lsp header: %w", hdrErr)
	}

	_, bodyErr := writer.Write(body)
	if bodyErr != nil {
		return fmt.Errorf("write lsp body: %w", bodyErr)
	}

	return nil
}
