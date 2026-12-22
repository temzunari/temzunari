package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/temzunari/temzunari/internal/buildinfo"
)

const (
	jsonRPCKey                  = "jsonrpc"
	jsonRPCVersion              = "2.0"
	textDocumentSyncIncremental = 2
	lspErrorInvalidRequest      = -32600
	lspErrorRequestCancelled    = -32800
)

// Server runs the Temzunari LSP 3.17 JSON-RPC message loop over reader/writer.
type Server struct {
	reader      *bufio.Reader
	writer      io.Writer
	writeMu     sync.Mutex
	writeErr    error
	db          *Database
	shutdown    bool
	inFlightMu  sync.Mutex
	inFlight    map[string]context.CancelFunc
	wg          sync.WaitGroup
	requestHook func(ctx context.Context, method string)
}

// NewServer constructs an LSP 3.17 Server reading from in and writing to out.
func NewServer(in io.Reader, out io.Writer) *Server {
	return &Server{
		reader:      bufio.NewReader(in),
		writer:      out,
		writeMu:     sync.Mutex{},
		writeErr:    nil,
		db:          NewDatabase(),
		shutdown:    false,
		inFlightMu:  sync.Mutex{},
		inFlight:    make(map[string]context.CancelFunc),
		wg:          sync.WaitGroup{},
		requestHook: nil,
	}
}

// Database returns the server's Red-Green incremental database (useful for testing).
func (srv *Server) Database() *Database {
	return srv.db
}

// SetRequestHook installs an optional callback invoked before each async feature request
// executes (useful for deterministic cancellation testing).
func (srv *Server) SetRequestHook(hook func(ctx context.Context, method string)) {
	srv.inFlightMu.Lock()
	srv.requestHook = hook
	srv.inFlightMu.Unlock()
}

// Run processes LSP JSON-RPC messages until `exit`, EOF, or ctx cancellation.
func (srv *Server) Run(ctx context.Context) error {
	defer srv.waitAndCancelAll()

	for {
		if ctx.Err() != nil {
			return fmt.Errorf("lsp server stopped: %w", ctx.Err())
		}

		msg, err := ReadMessage(srv.reader)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}

			return err
		}

		if shouldStop := srv.handleMessage(ctx, msg); shouldStop {
			return srv.lastWriteErr()
		}

		writeErr := srv.lastWriteErr()
		if writeErr != nil {
			return writeErr
		}
	}
}

func (srv *Server) lastWriteErr() error {
	srv.writeMu.Lock()
	err := srv.writeErr
	srv.writeMu.Unlock()

	return err
}

func (srv *Server) waitAndCancelAll() {
	srv.inFlightMu.Lock()
	for id, cancel := range srv.inFlight {
		cancel()
		delete(srv.inFlight, id)
	}
	srv.inFlightMu.Unlock()

	srv.wg.Wait()
}

func (srv *Server) handleMessage(ctx context.Context, msg *RPCMessage) bool {
	if srv.shutdown && msg.Method != "exit" {
		if len(msg.ID) > 0 {
			srv.sendError(msg.ID, lspErrorInvalidRequest, "server is shutting down")
		}

		return false
	}

	if handled, stop := srv.handleLifecycleMessage(msg); handled {
		return stop
	}

	if srv.handleDocumentNotification(msg) {
		return false
	}

	srv.dispatchFeatureRequest(ctx, msg)

	return false
}

func (srv *Server) handleLifecycleMessage(msg *RPCMessage) (bool, bool) {
	switch msg.Method {
	case "initialize":
		srv.handleInitialize(msg)

		return true, false
	case "initialized":
		return true, false
	case "shutdown":
		srv.wg.Wait()
		srv.shutdown = true
		srv.sendResult(msg.ID, nil)

		return true, false
	case "exit":
		srv.wg.Wait()

		return true, true
	case "$/cancelRequest":
		srv.handleCancelRequest(msg.Params)

		return true, false
	default:
		return false, false
	}
}

func (srv *Server) handleDocumentNotification(msg *RPCMessage) bool {
	switch msg.Method {
	case "textDocument/didOpen":
		srv.handleDidOpen(msg.Params)
	case "textDocument/didChange":
		srv.handleDidChange(msg.Params)
	case "textDocument/didSave":
		srv.handleDidSave(msg.Params)
	case "textDocument/didClose":
		srv.handleDidClose(msg.Params)
	default:
		return false
	}

	return true
}

func canonicalRequestID(raw json.RawMessage) string {
	return strings.TrimSpace(string(raw))
}

func (srv *Server) handleCancelRequest(raw json.RawMessage) {
	var params CancelParams
	if !unmarshalParams(raw, &params) {
		return
	}

	key := canonicalRequestID(params.ID)
	if key == "" {
		return
	}

	srv.inFlightMu.Lock()
	cancel, ok := srv.inFlight[key]
	srv.inFlightMu.Unlock()

	if ok {
		cancel()
	}
}

func (srv *Server) dispatchFeatureRequest(parentCtx context.Context, msg *RPCMessage) {
	key := canonicalRequestID(msg.ID)
	reqCtx, cancel := context.WithCancel(parentCtx)

	if key != "" {
		srv.inFlightMu.Lock()
		srv.inFlight[key] = cancel
		srv.inFlightMu.Unlock()
	}

	srv.wg.Go(func() {
		defer func() {
			cancel()

			if key != "" {
				srv.inFlightMu.Lock()
				delete(srv.inFlight, key)
				srv.inFlightMu.Unlock()
			}
		}()

		srv.inFlightMu.Lock()
		hook := srv.requestHook
		srv.inFlightMu.Unlock()

		if hook != nil {
			hook(reqCtx, msg.Method)
		}

		if reqCtx.Err() != nil {
			if len(msg.ID) > 0 {
				srv.sendError(msg.ID, lspErrorRequestCancelled, "request cancelled")
			}

			return
		}

		srv.handleFeatureRequest(reqCtx, msg)
	})
}

func (srv *Server) handleInitialize(msg *RPCMessage) {
	var params struct {
		RootURI  string `json:"rootUri"`
		RootPath string `json:"rootPath"`
	}

	if unmarshalParams(msg.Params, &params) {
		if params.RootURI != "" {
			srv.db.SetRootDir(URIToPath(params.RootURI))
		} else if params.RootPath != "" {
			srv.db.SetRootDir(params.RootPath)
		}
	}

	capabilities := map[string]any{
		"textDocumentSync":           textDocumentSyncIncremental,
		"hoverProvider":              true,
		"definitionProvider":         true,
		"typeDefinitionProvider":     true,
		"referencesProvider":         true,
		"documentFormattingProvider": true,
		"codeActionProvider":         true,
		"renameProvider":             map[string]any{"prepareProvider": true},
		"workspaceSymbolProvider":    true,
		"inlayHintProvider":          true,
		"callHierarchyProvider":      true,
		"completionProvider": map[string]any{
			"triggerCharacters": []string{".", ":"},
		},
		"signatureHelpProvider": map[string]any{
			"triggerCharacters": []string{"(", ","},
		},
		"semanticTokensProvider": map[string]any{
			"legend": map[string]any{
				"tokenTypes":     semanticTokenTypesLegend(),
				"tokenModifiers": semanticTokenModifiersLegend(),
			},
			"full": true,
		},
	}

	srv.sendResult(msg.ID, map[string]any{
		"capabilities": capabilities,
		"serverInfo": map[string]any{
			"name":    "temzunari-lsp",
			"version": buildinfo.Current().Version,
		},
	})
}

func unmarshalParams(raw json.RawMessage, dst any) bool {
	if len(raw) == 0 {
		return false
	}

	err := json.Unmarshal(raw, dst)

	return err == nil
}

func (srv *Server) handleDidOpen(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
			Text    string `json:"text"`
		} `json:"textDocument"`
	}

	if !unmarshalParams(raw, &params) {
		return
	}

	snap := srv.db.UpdateDocument(params.TextDocument.URI, params.TextDocument.Version, params.TextDocument.Text)
	srv.publishDiagnostics(snap)
}

func (srv *Server) handleDidChange(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI     string `json:"uri"`
			Version int    `json:"version"`
		} `json:"textDocument"`
		ContentChanges []TextDocumentContentChangeEvent `json:"contentChanges"`
	}

	if !unmarshalParams(raw, &params) || len(params.ContentChanges) == 0 {
		return
	}

	snap := srv.db.ApplyDocumentChanges(params.TextDocument.URI, params.TextDocument.Version, params.ContentChanges)
	srv.publishDiagnostics(snap)
}

func (srv *Server) handleDidSave(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}

	if !unmarshalParams(raw, &params) {
		return
	}

	if snap := srv.db.Snapshot(params.TextDocument.URI); snap != nil {
		srv.publishDiagnostics(snap)
	}
}

func (srv *Server) handleDidClose(raw json.RawMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}

	if !unmarshalParams(raw, &params) {
		return
	}

	srv.db.CloseDocument(params.TextDocument.URI)
	srv.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri":         params.TextDocument.URI,
		"diagnostics": []Diagnostic{},
	})
}

func (srv *Server) handleFeatureRequest(ctx context.Context, msg *RPCMessage) {
	if srv.handleNavRequest(ctx, msg) || srv.handleEditRequest(ctx, msg) || srv.handleAnalysisRequest(ctx, msg) {
		return
	}

	if len(msg.ID) > 0 {
		srv.sendResponseOrCancel(ctx, msg.ID, nil)
	}
}

func (srv *Server) handleNavRequest(ctx context.Context, msg *RPCMessage) bool {
	switch msg.Method {
	case "textDocument/hover":
		srv.handleHover(ctx, msg)
	case "textDocument/definition":
		srv.handleDefinition(ctx, msg, false)
	case "textDocument/typeDefinition":
		srv.handleDefinition(ctx, msg, true)
	case "textDocument/completion":
		srv.handleCompletion(ctx, msg)
	case "textDocument/signatureHelp":
		srv.handleSignatureHelp(ctx, msg)
	case "textDocument/references":
		srv.handleReferences(ctx, msg)
	default:
		return false
	}

	return true
}

func (srv *Server) handleEditRequest(ctx context.Context, msg *RPCMessage) bool {
	switch msg.Method {
	case "textDocument/formatting":
		srv.handleFormatting(ctx, msg)
	case "textDocument/codeAction":
		srv.handleCodeAction(ctx, msg)
	case "textDocument/prepareRename":
		srv.handlePrepareRename(ctx, msg)
	case "textDocument/rename":
		srv.handleRename(ctx, msg)
	default:
		return false
	}

	return true
}

func (srv *Server) handleAnalysisRequest(ctx context.Context, msg *RPCMessage) bool {
	switch msg.Method {
	case "textDocument/semanticTokens/full":
		srv.handleSemanticTokens(ctx, msg)
	case "textDocument/inlayHint":
		srv.handleInlayHint(ctx, msg)
	case "workspace/symbol":
		srv.handleWorkspaceSymbol(ctx, msg)
	case "textDocument/prepareCallHierarchy":
		srv.handlePrepareCallHierarchy(ctx, msg)
	case "callHierarchy/incomingCalls":
		srv.handleIncomingCalls(ctx, msg)
	case "callHierarchy/outgoingCalls":
		srv.handleOutgoingCalls(ctx, msg)
	default:
		return false
	}

	return true
}

type textDocPosParams struct {
	TextDocument struct {
		URI string `json:"uri"`
	} `json:"textDocument"`
	Position Position `json:"position"`
}

func (srv *Server) handleHover(ctx context.Context, msg *RPCMessage) {
	var params textDocPosParams

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, nil)

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeHover(snap, params.Position))
}

func (srv *Server) handleDefinition(ctx context.Context, msg *RPCMessage, isTypeDef bool) {
	var params textDocPosParams

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, nil)

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	if isTypeDef {
		srv.sendResponseOrCancel(ctx, msg.ID, computeTypeDefinition(snap, params.Position))
	} else {
		srv.sendResponseOrCancel(ctx, msg.ID, computeDefinition(snap, params.Position))
	}
}

func (srv *Server) handleCompletion(ctx context.Context, msg *RPCMessage) {
	var params textDocPosParams

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []CompletionItem{})

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeCompletions(snap, params.Position))
}

func (srv *Server) handleSignatureHelp(ctx context.Context, msg *RPCMessage) {
	var params textDocPosParams

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, nil)

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeSignatureHelp(snap, params.Position))
}

func (srv *Server) handleFormatting(ctx context.Context, msg *RPCMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []TextEdit{})

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeFormattingEdits(snap))
}

func (srv *Server) handleCodeAction(ctx context.Context, msg *RPCMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Range Range `json:"range"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []CodeAction{})

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeCodeActions(snap, params.Range))
}

func (srv *Server) handleReferences(ctx context.Context, msg *RPCMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
		Context  struct {
			IncludeDeclaration bool `json:"includeDeclaration"`
		} `json:"context"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []Location{})

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	locs := computeReferences(srv.db, snap, params.Position, params.Context.IncludeDeclaration)
	srv.sendResponseOrCancel(ctx, msg.ID, locs)
}

func (srv *Server) handlePrepareRename(ctx context.Context, msg *RPCMessage) {
	var params textDocPosParams

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, nil)

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computePrepareRename(snap, params.Position))
}

func (srv *Server) handleRename(ctx context.Context, msg *RPCMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Position Position `json:"position"`
		NewName  string   `json:"newName"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, nil)

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeRename(srv.db, snap, params.Position, params.NewName))
}

func (srv *Server) handleSemanticTokens(ctx context.Context, msg *RPCMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, SemanticTokens{Data: nil})

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeSemanticTokens(snap))
}

func (srv *Server) handleInlayHint(ctx context.Context, msg *RPCMessage) {
	var params struct {
		TextDocument struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Range Range `json:"range"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []InlayHint{})

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computeInlayHints(snap, params.Range))
}

func (srv *Server) handleWorkspaceSymbol(ctx context.Context, msg *RPCMessage) {
	var params struct {
		Query string `json:"query"`
	}

	if !unmarshalParams(msg.Params, &params) {
		params.Query = ""
	}

	srv.sendResponseOrCancel(ctx, msg.ID, computeWorkspaceSymbols(srv.db, params.Query))
}

func (srv *Server) handlePrepareCallHierarchy(ctx context.Context, msg *RPCMessage) {
	var params textDocPosParams

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []CallHierarchyItem{})

		return
	}

	snap := srv.db.Snapshot(params.TextDocument.URI)
	srv.sendResponseOrCancel(ctx, msg.ID, computePrepareCallHierarchy(snap, params.Position))
}

func (srv *Server) handleIncomingCalls(ctx context.Context, msg *RPCMessage) {
	var params struct {
		Item CallHierarchyItem `json:"item"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []CallHierarchyIncomingCall{})

		return
	}

	srv.sendResponseOrCancel(ctx, msg.ID, computeIncomingCalls(srv.db, params.Item))
}

func (srv *Server) handleOutgoingCalls(ctx context.Context, msg *RPCMessage) {
	var params struct {
		Item CallHierarchyItem `json:"item"`
	}

	if !unmarshalParams(msg.Params, &params) {
		srv.sendResponseOrCancel(ctx, msg.ID, []CallHierarchyOutgoingCall{})

		return
	}

	srv.sendResponseOrCancel(ctx, msg.ID, computeOutgoingCalls(srv.db, params.Item))
}

func (srv *Server) publishDiagnostics(snap *DocSnapshot) {
	if snap == nil {
		return
	}

	srv.sendNotification("textDocument/publishDiagnostics", map[string]any{
		"uri":         snap.URI,
		"diagnostics": toLSPDiagnostics(snap),
	})
}

func (srv *Server) sendResponseOrCancel(ctx context.Context, reqID json.RawMessage, result any) {
	if ctx.Err() != nil {
		srv.sendError(reqID, lspErrorRequestCancelled, "request cancelled")

		return
	}

	srv.sendResult(reqID, result)
}

func (srv *Server) sendResult(reqID json.RawMessage, result any) {
	srv.writePayload(map[string]any{
		jsonRPCKey: jsonRPCVersion,
		"id":       reqID,
		"result":   result,
	})
}

func (srv *Server) sendError(reqID json.RawMessage, code int, message string) {
	srv.writePayload(map[string]any{
		jsonRPCKey: jsonRPCVersion,
		"id":       reqID,
		"error": RPCError{
			Code:    code,
			Message: message,
		},
	})
}

func (srv *Server) sendNotification(method string, params any) {
	srv.writePayload(map[string]any{
		jsonRPCKey: jsonRPCVersion,
		"method":   method,
		"params":   params,
	})
}

func (srv *Server) writePayload(payload map[string]any) {
	srv.writeMu.Lock()
	defer srv.writeMu.Unlock()

	err := WriteMessage(srv.writer, payload)
	if err != nil && srv.writeErr == nil {
		srv.writeErr = err
	}
}
