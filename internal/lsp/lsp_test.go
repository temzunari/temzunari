package lsp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"go/parser"
	"go/token"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/lsp"
)

func TestNoMutualImportBetweenLSPAndDriver(t *testing.T) {
	t.Parallel()

	checkDirNoImport(t, ".", "github.com/temzunari/temzunari/internal/driver")
	checkDirNoImport(t, filepath.Join("..", "driver"), "github.com/temzunari/temzunari/internal/lsp")
}

func checkDirNoImport(t *testing.T, dir, forbidden string) {
	t.Helper()

	matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("glob %s/*.go failed: err=%v count=%d", dir, err, len(matches))
	}

	fset := token.NewFileSet()

	for _, path := range matches {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}

		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", path, parseErr)
		}

		for _, imp := range file.Imports {
			if strings.Trim(imp.Path.Value, `"`) == forbidden {
				t.Fatalf("architectural violation: %s imports forbidden package %q", path, forbidden)
			}
		}
	}
}

const (
	testJSONRPCVer    = "2.0"
	testKeyTextDoc    = "textDocument"
	testKeyURI        = "uri"
	testKeyVersion    = "version"
	testKeyText       = "text"
	testKeyChar       = "character"
	testKeyLine       = "line"
	testKeyStart      = "start"
	testKeyEnd        = "end"
	testKeyMethod     = "method"
	testKeyParams     = "params"
	testKeyPos        = "position"
	testKeyNewName    = "newName"
	testKeyRootPath   = "rootPath"
	testMethodInit    = "initialize"
	testMethodShut    = "shutdown"
	testMethodExit    = "exit"
	testMethodDidOpen = "textDocument/didOpen"
	testMethodHover   = "textDocument/hover"
	testMethodComp    = "textDocument/completion"
	testMethodSigHelp = "textDocument/signatureHelp"
	testMethodRename  = "textDocument/rename"
)

func TestRedGreenEarlyCutoff(t *testing.T) {
	t.Parallel()

	database := lsp.NewDatabase()
	dir := t.TempDir()
	database.SetRootDir(dir)

	libURI := lsp.PathToURI(filepath.Join(dir, "mathlib.tmznr"))
	appURI := lsp.PathToURI(filepath.Join(dir, "app.tmznr"))

	database.UpdateDocument(libURI, 1, "public function answer(): Int32 { return 42i32; }\n")
	appSnap := database.UpdateDocument(appURI, 1, "import mathlib;\nfunction main() { _ = mathlib.answer(); }\n")
	runsBefore := appSnap.SemaAnalysesRun

	// Body-only edit in mathlib -> PublicSigHash unchanged -> Early Cutoff!
	database.UpdateDocument(libURI, 2, "public function answer(): Int32 { return 40i32 + 2i32; }\n")
	appSnapAfterBody := database.Snapshot(appURI)

	if appSnapAfterBody.SemaAnalysesRun != runsBefore {
		t.Fatalf("expected Early Cutoff on body-only edit: runs %d -> %d",
			runsBefore, appSnapAfterBody.SemaAnalysesRun)
	}

	// Signature edit in mathlib -> PublicSigHash changes -> dependent re-analyzes!
	database.UpdateDocument(libURI, 3, "public function answer(x: Int32): Int32 { return x; }\n")
	appSnapAfterSig := database.Snapshot(appURI)

	if appSnapAfterSig.SemaAnalysesRun <= runsBefore {
		t.Fatalf("expected re-analysis after public signature change: runs=%d", appSnapAfterSig.SemaAnalysesRun)
	}
}

func TestLSPFullFeatureRoundTrip(t *testing.T) {
	t.Parallel()

	var (
		clientToServer bytes.Buffer
		serverToClient bytes.Buffer
	)

	dir := t.TempDir()
	docURI := lsp.PathToURI(filepath.Join(dir, "demo.tmznr"))

	enqueueLSPTestRequests(t, &clientToServer, dir, docURI)

	srv := lsp.NewServer(&clientToServer, &serverToClient)

	runErr := srv.Run(context.Background())
	if runErr != nil {
		t.Fatalf("Server.Run failed: %v", runErr)
	}

	sawDiag, responses := readLSPTestResponses(t, &serverToClient)
	verifyLSPTestResponses(t, docURI, sawDiag, responses)
}

func enqueueLSPTestRequests(t *testing.T, buf *bytes.Buffer, dir, docURI string) {
	t.Helper()

	src := "/// Adds two numbers.\n" +
		"public function add(a:Int32,b:Int32):Int32{\n" +
		"    const sum = a + b;\n" +
		"    return sum;\n" +
		"}\n" +
		"function caller() {\n" +
		"    const unused_x = add(a: 1i32, b: 2i32);\n" +
		"}\n"

	send := func(msg map[string]any) {
		msg["jsonrpc"] = testJSONRPCVer

		writeErr := lsp.WriteMessage(buf, msg)
		if writeErr != nil {
			t.Fatalf("WriteMessage: %v", writeErr)
		}
	}

	docRef := map[string]any{testKeyURI: docURI}
	callPos := map[string]any{testKeyLine: 6, testKeyChar: 22}
	declPos := map[string]any{testKeyLine: 1, testKeyChar: 17}

	sendReq := func(reqID int, method string, params map[string]any) {
		msg := map[string]any{"id": reqID, testKeyMethod: method}
		if params != nil {
			msg[testKeyParams] = params
		}

		send(msg)
	}

	sendReq(1, testMethodInit, map[string]any{testKeyRootPath: dir})
	send(map[string]any{testKeyMethod: "initialized", testKeyParams: map[string]any{}})
	send(map[string]any{
		testKeyMethod: testMethodDidOpen,
		testKeyParams: map[string]any{
			testKeyTextDoc: map[string]any{testKeyURI: docURI, testKeyVersion: 1, testKeyText: src},
		},
	})
	sendReq(2, testMethodHover, map[string]any{testKeyTextDoc: docRef, testKeyPos: callPos})
	sendReq(3, "textDocument/definition", map[string]any{testKeyTextDoc: docRef, testKeyPos: callPos})
	sendReq(4, "textDocument/formatting", map[string]any{testKeyTextDoc: docRef})
	sendReq(5, "textDocument/codeAction", lspRangeParams(docRef, 6, 6, 40))
	sendReq(6, "textDocument/semanticTokens/full", map[string]any{testKeyTextDoc: docRef})
	sendReq(7, "textDocument/inlayHint", lspRangeParams(docRef, 0, 8, 0))
	sendReq(8, testMethodRename, map[string]any{
		testKeyTextDoc: docRef, testKeyPos: declPos, testKeyNewName: "add_ints",
	})
	sendReq(9, "workspace/symbol", map[string]any{"query": "add"})
	sendReq(10, "textDocument/prepareCallHierarchy", map[string]any{testKeyTextDoc: docRef, testKeyPos: declPos})
	sendReq(11, testMethodShut, nil)
	send(map[string]any{testKeyMethod: testMethodExit})
}

func lspRangeParams(docRef map[string]any, startLine, endLine, endChar int) map[string]any {
	return map[string]any{
		testKeyTextDoc: docRef,
		"range": map[string]any{
			testKeyStart: map[string]any{testKeyLine: startLine, testKeyChar: 0},
			testKeyEnd:   map[string]any{testKeyLine: endLine, testKeyChar: endChar},
		},
	}
}

func readLSPTestResponses(t *testing.T, buf *bytes.Buffer) (bool, map[string]json.RawMessage) {
	t.Helper()

	reader := bufio.NewReader(buf)
	responses := make(map[string]json.RawMessage)
	sawDiag := false

	for {
		msg, err := lsp.ReadMessage(reader)
		if err != nil {
			if strings.Contains(err.Error(), io.EOF.Error()) {
				break
			}

			t.Fatalf("ReadMessage failed: %v", err)
		}

		if msg.Method == "textDocument/publishDiagnostics" {
			sawDiag = true
		}

		if len(msg.ID) > 0 {
			raw, marshalErr := json.Marshal(msg.Result)
			if marshalErr != nil {
				t.Fatalf("marshal result for id=%s: %v", string(msg.ID), marshalErr)
			}

			responses[string(msg.ID)] = raw
		}
	}

	return sawDiag, responses
}

func verifyLSPTestResponses(t *testing.T, docURI string, sawDiag bool, responses map[string]json.RawMessage) {
	t.Helper()

	if !sawDiag {
		t.Fatal("expected publishDiagnostics notification")
	}

	checks := []struct {
		id   string
		want string
		desc string
	}{
		{"2", "Adds two numbers.", "hover"},
		{"3", docURI, "definition"},
		{"4", "newText", "formatting"},
		{"5", "quickfix", "codeAction"},
		{"6", "data", "semanticTokens"},
		{"7", ": Int32", "inlayHint"},
		{"8", "add_ints", "rename"},
		{"9", `"name":"add"`, "workspace/symbol"},
		{"10", `"name":"add"`, "prepareCallHierarchy"},
	}

	for _, chk := range checks {
		if !strings.Contains(string(responses[chk.id]), chk.want) {
			t.Fatalf("%s response missing %q: %s", chk.desc, chk.want, string(responses[chk.id]))
		}
	}
}
