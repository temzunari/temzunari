package lsp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/lsp"
	"github.com/temzunari/temzunari/internal/source"
)

func TestUTF16PositionConversions(t *testing.T) {
	t.Parallel()

	// Line 0: ASCII + 3-byte UTF-8 (1 UTF-16 unit) + astral emoji (4-byte UTF-8, 2 UTF-16 units) + ASCII.
	// Bytes: "a"(1) + "\u3042"(3) + "\U0001F600"(4) + "z"(1) = 9 bytes
	// UTF-16: "a"(1) + "\u3042"(1) + "\U0001F600"(2) + "z"(1) = 5 code units
	content := "a\u3042\U0001F600z\r\n\u3042\u3044\u3046\U0001F680end"
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("utf16.tmznr", content)

	cases := []struct {
		name     string
		byteOff  int
		wantLine int
		wantChar int
	}{
		{"line0_start", 0, 0, 0},
		{"after_ascii", 1, 0, 1},
		{"after_bmp_kana", 4, 0, 2},
		{"after_astral_emoji", 8, 0, 4},
		{"line0_end", 9, 0, 5},
		{"line1_start", 11, 1, 0},
		{"line1_after_3_kana", 20, 1, 3},
		{"line1_after_rocket", 24, 1, 5},
		{"line1_end", len(content), 1, 8},
	}

	for _, testCase := range cases {
		pos, ok := lsp.ByteOffsetToPosition(srcFile, testCase.byteOff)
		if !ok {
			t.Fatalf("%s: ByteOffsetToPosition(%d) failed", testCase.name, testCase.byteOff)
		}

		if pos.Line != testCase.wantLine || pos.Character != testCase.wantChar {
			t.Fatalf("%s: got (%d,%d), want (%d,%d)",
				testCase.name, pos.Line, pos.Character, testCase.wantLine, testCase.wantChar)
		}

		gotOff := lsp.PositionToByteOffset(srcFile, pos)
		if gotOff != testCase.byteOff {
			t.Fatalf("%s: round-trip offset got %d, want %d", testCase.name, gotOff, testCase.byteOff)
		}
	}

	// Position landing inside a surrogate pair (character 3 is mid-emoji) snaps cleanly to rune boundary (byte 4).
	midEmoji := lsp.PositionToByteOffset(srcFile, lsp.Position{Line: 0, Character: 3})
	if midEmoji != 4 {
		t.Fatalf("mid surrogate pair offset = %d, want 4", midEmoji)
	}
}

func TestApplyContentChangesIncrementalUTF16(t *testing.T) {
	t.Parallel()

	initial := "// \u3042\u3044\u3046\U0001F600\nconst x = 1i32;\n"
	changes := []lsp.TextDocumentContentChangeEvent{
		{
			// Replace emoji (UTF-16 col 6..8 on line 0) with rocket + bang.
			Range: &lsp.Range{
				Start: lsp.Position{Line: 0, Character: 6},
				End:   lsp.Position{Line: 0, Character: 8},
			},
			RangeLength: nil,
			Text:        "\U0001F680!",
		},
		{
			// Replace "1i32" (UTF-16 col 10..14 on line 1) with "42i32".
			Range: &lsp.Range{
				Start: lsp.Position{Line: 1, Character: 10},
				End:   lsp.Position{Line: 1, Character: 14},
			},
			RangeLength: nil,
			Text:        "42i32",
		},
	}

	got := lsp.ApplyContentChanges(initial, changes)
	want := "// \u3042\u3044\u3046\U0001F680!\nconst x = 42i32;\n"

	if got != want {
		t.Fatalf("ApplyContentChanges got %q, want %q", got, want)
	}
}

func TestUnopenedURISafetyAllHandlers(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	ghostURI := lsp.PathToURI(filepath.Join(dir, "never_opened.tmznr"))
	docRef := map[string]any{testKeyURI: ghostURI}
	pos := map[string]any{testKeyLine: 0, testKeyChar: 0}

	var clientToServer bytes.Buffer

	var serverToClient bytes.Buffer

	send := makeTestSender(t, &clientToServer)
	enqueueUnopenedURIRequests(send, dir, docRef, pos)

	srv := lsp.NewServer(&clientToServer, &serverToClient)

	runErr := srv.Run(context.Background())
	if runErr != nil {
		t.Fatalf("Server.Run failed on unopened URI: %v", runErr)
	}

	_, responses := readLSPTestResponses(t, &serverToClient)
	if string(responses["2"]) != "null" {
		t.Fatalf("prepareRename on unopened URI = %s, want null", string(responses["2"]))
	}

	if string(responses["3"]) != "null" {
		t.Fatalf("rename on unopened URI = %s, want null", string(responses["3"]))
	}
}

func enqueueUnopenedURIRequests(
	send func(map[string]any),
	dir string,
	docRef map[string]any,
	pos map[string]any,
) {
	posReq := func(reqID int, method string) {
		send(map[string]any{
			"id":          reqID,
			testKeyMethod: method,
			testKeyParams: map[string]any{testKeyTextDoc: docRef, testKeyPos: pos},
		})
	}

	send(map[string]any{"id": 1, testKeyMethod: testMethodInit, testKeyParams: map[string]any{testKeyRootPath: dir}})
	posReq(2, "textDocument/prepareRename")
	send(map[string]any{
		"id":          3,
		testKeyMethod: testMethodRename,
		testKeyParams: map[string]any{testKeyTextDoc: docRef, testKeyPos: pos, testKeyNewName: "foo"},
	})
	posReq(4, testMethodHover)
	posReq(5, "textDocument/definition")
	posReq(6, "textDocument/typeDefinition")
	posReq(7, testMethodComp)
	posReq(8, testMethodSigHelp)
	send(map[string]any{
		"id":          9,
		testKeyMethod: "textDocument/references",
		testKeyParams: map[string]any{
			testKeyTextDoc: docRef,
			testKeyPos:     pos,
			"context":      map[string]any{"includeDeclaration": true},
		},
	})
	send(map[string]any{
		"id":          10,
		testKeyMethod: "textDocument/formatting",
		testKeyParams: map[string]any{testKeyTextDoc: docRef},
	})
	send(map[string]any{
		"id":          11,
		testKeyMethod: "textDocument/codeAction",
		testKeyParams: lspRangeParams(docRef, 0, 1, 0),
	})
	send(map[string]any{
		"id":          12,
		testKeyMethod: "textDocument/semanticTokens/full",
		testKeyParams: map[string]any{testKeyTextDoc: docRef},
	})
	send(map[string]any{"id": 13, testKeyMethod: "textDocument/inlayHint", testKeyParams: lspRangeParams(docRef, 0, 1, 0)})
	posReq(14, "textDocument/prepareCallHierarchy")
	send(map[string]any{"id": 15, testKeyMethod: testMethodShut})
	send(map[string]any{testKeyMethod: testMethodExit})
}

func TestCrossFileMemberRenameAndShadowingIsolation(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	geomURI := lsp.PathToURI(filepath.Join(dir, "geom.tmznr"))
	appURI := lsp.PathToURI(filepath.Join(dir, "app.tmznr"))
	geomSrc, appSrc := memberRenameTestSources()

	var clientToServer bytes.Buffer

	var serverToClient bytes.Buffer

	send := makeTestSender(t, &clientToServer)
	enqueueMemberRenameRequests(send, dir, geomURI, appURI, geomSrc, appSrc)

	srv := lsp.NewServer(&clientToServer, &serverToClient)

	runErr := srv.Run(context.Background())
	if runErr != nil {
		t.Fatalf("Server.Run: %v", runErr)
	}

	_, responses := readLSPTestResponses(t, &serverToClient)
	verifyMemberRenameResult(t, geomURI, appURI, geomSrc, appSrc, responses["2"], responses["3"])
	verifyShadowRenameResult(t, appURI, appSrc, responses["4"])
}

func memberRenameTestSources() (string, string) {
	geomSrc := "public type Point struct {\n" +
		"    public x: Int32\n" +
		"    public y: Int32\n" +
		"}\n" +
		"public type Other struct {\n" +
		"    public x: Int32\n" +
		"}\n"

	appSrc := "import geom;\n" +
		"function read_point(p: geom.Point): Int32 {\n" +
		"    const q = geom.Point(x: p.x, y: p.y);\n" +
		"    const o = geom.Other(x: 9i32);\n" +
		"    return q.x + o.x;\n" +
		"}\n" +
		"function shadow_demo(): Int32 {\n" +
		"    const val = 1i32;\n" +
		"    {\n" +
		"        const val = 2i32;\n" +
		"        const inner = val;\n" +
		"        _ = inner;\n" +
		"    }\n" +
		"    return val;\n" +
		"}\n"

	return geomSrc, appSrc
}

func enqueueMemberRenameRequests(
	send func(map[string]any),
	dir, geomURI, appURI, geomSrc, appSrc string,
) {
	send(map[string]any{"id": 1, testKeyMethod: testMethodInit, testKeyParams: map[string]any{testKeyRootPath: dir}})
	sendDidOpen(send, geomURI, geomSrc)
	sendDidOpen(send, appURI, appSrc)

	appRef := map[string]any{testKeyURI: appURI}
	memberPos := map[string]any{testKeyLine: 2, testKeyChar: 30}
	innerShadowPos := map[string]any{testKeyLine: 10, testKeyChar: 23}

	send(map[string]any{
		"id":          2,
		testKeyMethod: "textDocument/prepareRename",
		testKeyParams: map[string]any{testKeyTextDoc: appRef, testKeyPos: memberPos},
	})
	send(map[string]any{
		"id":          3,
		testKeyMethod: testMethodRename,
		testKeyParams: map[string]any{testKeyTextDoc: appRef, testKeyPos: memberPos, testKeyNewName: "px"},
	})
	send(map[string]any{
		"id":          4,
		testKeyMethod: testMethodRename,
		testKeyParams: map[string]any{testKeyTextDoc: appRef, testKeyPos: innerShadowPos, testKeyNewName: "inner_val"},
	})
	send(map[string]any{"id": 5, testKeyMethod: testMethodShut})
	send(map[string]any{testKeyMethod: testMethodExit})
}

func verifyMemberRenameResult(
	t *testing.T,
	geomURI, appURI, geomSrc, appSrc string,
	prepRaw, renameRaw json.RawMessage,
) {
	t.Helper()

	var prepRange lsp.Range

	prepErr := json.Unmarshal(prepRaw, &prepRange)
	if prepErr != nil {
		t.Fatalf("unmarshal prepareRename: %v (raw=%s)", prepErr, string(prepRaw))
	}

	// Must select ONLY `x` (width 1), NEVER `p.x` (width 3).
	if prepRange.End.Character-prepRange.Start.Character != 1 {
		t.Fatalf("prepareRename on p.x returned range %+v, want single-char span for `x`", prepRange)
	}

	var edit lsp.WorkspaceEdit

	editErr := json.Unmarshal(renameRaw, &edit)
	if editErr != nil {
		t.Fatalf("unmarshal rename: %v (raw=%s)", editErr, string(renameRaw))
	}

	renamedGeom := applyEditsDescending(geomSrc, edit.Changes[geomURI])
	renamedApp := applyEditsDescending(appSrc, edit.Changes[appURI])

	if !strings.Contains(renamedGeom, "public px: Int32") {
		t.Fatalf("geom.Point.x was not renamed:\n%s", renamedGeom)
	}

	if !strings.Contains(renamedGeom, "public type Other struct {\n    public x: Int32") {
		t.Fatalf("unrelated geom.Other.x was wrongly modified:\n%s", renamedGeom)
	}

	if !strings.Contains(renamedApp, "geom.Point(px: p.px, y: p.y)") {
		t.Fatalf("p.x or Point(x:) rename broke receiver prefix:\n%s", renamedApp)
	}

	if !strings.Contains(renamedApp, "return q.px + o.x;") {
		t.Fatalf("expected q.px + o.x, got:\n%s", renamedApp)
	}
}

func verifyShadowRenameResult(t *testing.T, appURI, appSrc string, renameRaw json.RawMessage) {
	t.Helper()

	var edit lsp.WorkspaceEdit

	editErr := json.Unmarshal(renameRaw, &edit)
	if editErr != nil {
		t.Fatalf("unmarshal shadow rename: %v", editErr)
	}

	renamed := applyEditsDescending(appSrc, edit.Changes[appURI])
	if !strings.Contains(renamed, "const val = 1i32;") || !strings.Contains(renamed, "return val;") {
		t.Fatalf("outer shadowed `val` should remain untouched:\n%s", renamed)
	}

	if !strings.Contains(renamed, "const inner_val = 2i32;") || !strings.Contains(renamed, "const inner = inner_val;") {
		t.Fatalf("inner shadowed `val` should be renamed:\n%s", renamed)
	}
}

func TestDotAndLocalCompletionsSignatureHelpInlayHintsAndSemanticTokens(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	docURI := lsp.PathToURI(filepath.Join(dir, "rich.tmznr"))

	var clientToServer bytes.Buffer

	var serverToClient bytes.Buffer

	send := makeTestSender(t, &clientToServer)
	enqueueRichFeatureRequests(send, dir, docURI, richFeatureTestSource())

	srv := lsp.NewServer(&clientToServer, &serverToClient)

	runErr := srv.Run(context.Background())
	if runErr != nil {
		t.Fatalf("Server.Run: %v", runErr)
	}

	_, responses := readLSPTestResponses(t, &serverToClient)
	verifyDotCompletions(t, responses["2"])
	verifyLocalCompletions(t, responses["3"])
	verifySignatureHelpResponses(t, responses["4"], responses["5"])
	verifyInlayHintsResponse(t, responses["6"])
	verifyRichSemanticTokens(t, responses["1"], responses["7"])
}

func richFeatureTestSource() string {
	return "public trait Greeter {\n" +
		"    function greet(self: *const Self): Int32;\n" +
		"}\n" +
		"public type Point struct {\n" +
		"    public x: Int32\n" +
		"    public y: Int32\n" +
		"}\n" +
		"implement Point {\n" +
		"    public function sum(self: *const Self, scale: Int32): Int32 {\n" +
		"        return (self.x + self.y) * scale;\n" +
		"    }\n" +
		"}\n" +
		"public type Color enum {\n" +
		"    Red\n" +
		"    Blue(code: Int32)\n" +
		"}\n" +
		"function push(_ item: Int32, _ count: Int32): Int32 {\n" +
		"    return item + count;\n" +
		"}\n" +
		"function demo(param_p: Point): Int32 {\n" +
		"    const local_a = push(10i32, 20i32);\n" +
		"    var mut_v = param_p.x;\n" +
		"    const res = param_p.sum(scale: 2i32);\n" +
		"    return local_a + mut_v + res;\n" +
		"}\n"
}

func enqueueRichFeatureRequests(send func(map[string]any), dir, docURI, src string) {
	docRef := map[string]any{testKeyURI: docURI}

	send(map[string]any{"id": 1, testKeyMethod: testMethodInit, testKeyParams: map[string]any{testKeyRootPath: dir}})
	sendDidOpen(send, docURI, src)

	// 2: Dot completion right after `param_p.` on line 21 ("    var mut_v = param_p.x;", col 24 is right after `.`).
	send(map[string]any{
		"id":          2,
		testKeyMethod: testMethodComp,
		testKeyParams: map[string]any{testKeyTextDoc: docRef, testKeyPos: map[string]any{testKeyLine: 21, testKeyChar: 24}},
	})

	// 3: Local completion inside demo at line 23 ("    return local_a + mut_v + res;", col 11 right after "return ").
	send(map[string]any{
		"id":          3,
		testKeyMethod: testMethodComp,
		testKeyParams: map[string]any{testKeyTextDoc: docRef, testKeyPos: map[string]any{testKeyLine: 23, testKeyChar: 11}},
	})

	// 4: Signature help on second arg of `push(10i32, 20i32)` (line 20, col 33).
	send(map[string]any{
		"id":          4,
		testKeyMethod: testMethodSigHelp,
		testKeyParams: map[string]any{testKeyTextDoc: docRef, testKeyPos: map[string]any{testKeyLine: 20, testKeyChar: 33}},
	})

	// 5: Signature help on method `param_p.sum(scale: 2i32)` (line 22, col 30).
	send(map[string]any{
		"id":          5,
		testKeyMethod: testMethodSigHelp,
		testKeyParams: map[string]any{testKeyTextDoc: docRef, testKeyPos: map[string]any{testKeyLine: 22, testKeyChar: 30}},
	})

	// 6: Inlay hints across the whole file.
	send(map[string]any{
		"id":          6,
		testKeyMethod: "textDocument/inlayHint",
		testKeyParams: lspRangeParams(docRef, 0, 26, 0),
	})

	// 7: Semantic tokens with rich type classification.
	send(map[string]any{
		"id":          7,
		testKeyMethod: "textDocument/semanticTokens/full",
		testKeyParams: map[string]any{testKeyTextDoc: docRef},
	})

	send(map[string]any{"id": 8, testKeyMethod: testMethodShut})
	send(map[string]any{testKeyMethod: testMethodExit})
}

func verifyDotCompletions(t *testing.T, dotRaw json.RawMessage) {
	t.Helper()

	var dotItems []lsp.CompletionItem

	err := json.Unmarshal(dotRaw, &dotItems)
	if err != nil {
		t.Fatalf("unmarshal dot completion: %v", err)
	}

	dotLabels := make(map[string]int, len(dotItems))
	for _, item := range dotItems {
		dotLabels[item.Label] = item.Kind
	}

	if dotLabels["x"] == 0 || dotLabels["y"] == 0 || dotLabels["sum"] == 0 {
		t.Fatalf("dot completion missing struct fields/methods: %+v", dotLabels)
	}

	if dotLabels["function"] != 0 {
		t.Fatalf("dot completion should not include keywords: %+v", dotLabels)
	}
}

func verifyLocalCompletions(t *testing.T, localRaw json.RawMessage) {
	t.Helper()

	var localItems []lsp.CompletionItem

	err := json.Unmarshal(localRaw, &localItems)
	if err != nil {
		t.Fatalf("unmarshal local completion: %v", err)
	}

	localLabels := make(map[string]bool, len(localItems))
	for _, item := range localItems {
		localLabels[item.Label] = true
	}

	for _, want := range []string{"param_p", "local_a", "mut_v", "res"} {
		if !localLabels[want] {
			t.Fatalf("local completion missing in-scope symbol %q", want)
		}
	}
}

func verifySignatureHelpResponses(t *testing.T, sigPushRaw, sigMethodRaw json.RawMessage) {
	t.Helper()

	var sigPush lsp.SignatureHelp

	pushErr := json.Unmarshal(sigPushRaw, &sigPush)
	if pushErr != nil {
		t.Fatalf("unmarshal push signatureHelp: %v", pushErr)
	}

	if len(sigPush.Signatures) != 1 || len(sigPush.Signatures[0].Parameters) != 2 || sigPush.ActiveParameter != 1 {
		t.Fatalf("unexpected push signatureHelp: %+v", sigPush)
	}

	var sigMethod lsp.SignatureHelp

	methodErr := json.Unmarshal(sigMethodRaw, &sigMethod)
	if methodErr != nil {
		t.Fatalf("unmarshal method signatureHelp: %v", methodErr)
	}

	if len(sigMethod.Signatures) != 1 || len(sigMethod.Signatures[0].Parameters) != 1 {
		t.Fatalf("method signatureHelp should omit implicit self parameter: %+v", sigMethod)
	}
}

func verifyInlayHintsResponse(t *testing.T, inlayRaw json.RawMessage) {
	t.Helper()

	var hints []lsp.InlayHint

	err := json.Unmarshal(inlayRaw, &hints)
	if err != nil {
		t.Fatalf("unmarshal inlayHints: %v", err)
	}

	labels := make([]string, 0, len(hints))
	for _, hint := range hints {
		labels = append(labels, hint.Label)
	}

	if !slices.Contains(labels, ": Int32") || !slices.Contains(labels, "item:") || !slices.Contains(labels, "count:") {
		t.Fatalf("expected type and parameter inlay hints, got %v", labels)
	}
}

func verifyRichSemanticTokens(t *testing.T, initRaw, semRaw json.RawMessage) {
	t.Helper()

	if !strings.Contains(string(initRaw), `"textDocumentSync":2`) {
		t.Fatalf("expected incremental textDocumentSync=2 in capabilities: %s", string(initRaw))
	}

	if !strings.Contains(string(initRaw), `"signatureHelpProvider"`) {
		t.Fatalf("expected signatureHelpProvider in capabilities: %s", string(initRaw))
	}

	var sem lsp.SemanticTokens

	err := json.Unmarshal(semRaw, &sem)
	if err != nil {
		t.Fatalf("unmarshal semanticTokens: %v", err)
	}

	verifySemanticTokenLegendCoverage(t, sem.Data)
}

func verifySemanticTokenLegendCoverage(t *testing.T, data []int) {
	t.Helper()

	if len(data) == 0 || len(data)%5 != 0 {
		t.Fatalf("invalid semanticTokens data length: %d", len(data))
	}

	seenTypes := make(map[int]bool)
	seenReadonly := false

	for idx := 0; idx < len(data); idx += 5 {
		seenTypes[data[idx+3]] = true

		if data[idx+4]&(1<<2) != 0 {
			seenReadonly = true
		}
	}

	// Legend indices: 3=enum, 4=interface, 5=struct, 7=parameter, 9=property, 11=function, 12=method.
	for _, wantType := range []int{3, 4, 5, 7, 9, 11, 12} {
		if !seenTypes[wantType] {
			t.Fatalf("semanticTokens missing token type index %d (seen=%v)", wantType, seenTypes)
		}
	}

	if !seenReadonly {
		t.Fatal("semanticTokens expected readonly modifier on const/param tokens")
	}
}

func TestCancelRequestAndIncrementalDidChangeOverPipe(t *testing.T) {
	t.Parallel()

	clientR, clientW := io.Pipe()
	serverR, serverW := io.Pipe()
	dir := t.TempDir()
	docURI := lsp.PathToURI(filepath.Join(dir, "cancel.tmznr"))

	srv, hookEntered := startCancelTestServer(clientR, serverW)
	runDone := make(chan error, 1)

	go func() {
		runDone <- srv.Run(context.Background())

		closeErr := serverW.Close()
		if closeErr != nil {
			t.Errorf("close serverW: %v", closeErr)
		}
	}()

	msgs := startAsyncMessageReader(serverR)
	send := makeTestSender(t, clientW)

	exerciseCancelAndIncrementalSync(t, send, msgs, srv, dir, docURI, hookEntered)

	closeErr := clientW.Close()
	if closeErr != nil {
		t.Fatalf("close clientW: %v", closeErr)
	}

	runErr := <-runDone
	if runErr != nil {
		t.Fatalf("Server.Run returned error: %v", runErr)
	}
}

func startCancelTestServer(in io.Reader, out io.Writer) (*lsp.Server, chan struct{}) {
	srv := lsp.NewServer(in, out)
	hookEntered := make(chan struct{})

	srv.SetRequestHook(func(ctx context.Context, method string) {
		if method == testMethodHover {
			close(hookEntered)
			<-ctx.Done()
		}
	})

	return srv, hookEntered
}

func startAsyncMessageReader(in io.Reader) <-chan *lsp.RPCMessage {
	msgCh := make(chan *lsp.RPCMessage, 32)
	reader := bufio.NewReader(in)

	go func() {
		defer close(msgCh)

		for {
			msg, err := lsp.ReadMessage(reader)
			if err != nil {
				return
			}

			msgCh <- msg
		}
	}()

	return msgCh
}

func exerciseCancelAndIncrementalSync(
	t *testing.T,
	send func(map[string]any),
	msgs <-chan *lsp.RPCMessage,
	srv *lsp.Server,
	dir string,
	docURI string,
	hookEntered <-chan struct{},
) {
	t.Helper()

	send(map[string]any{"id": 1, testKeyMethod: testMethodInit, testKeyParams: map[string]any{testKeyRootPath: dir}})
	waitForResponseID(t, msgs, "1")

	sendDidOpen(send, docURI, "// \U0001F600\nfunction hello(): Int32 { return 1i32; }\n")
	send(map[string]any{
		testKeyMethod: "textDocument/didChange",
		testKeyParams: map[string]any{
			testKeyTextDoc: map[string]any{testKeyURI: docURI, testKeyVersion: 2},
			"contentChanges": []map[string]any{
				{
					"range": map[string]any{
						testKeyStart: map[string]any{testKeyLine: 1, testKeyChar: 33},
						testKeyEnd:   map[string]any{testKeyLine: 1, testKeyChar: 37},
					},
					testKeyText: "99i32",
				},
			},
		},
	})

	send(map[string]any{
		"id":          42,
		testKeyMethod: testMethodHover,
		testKeyParams: map[string]any{
			testKeyTextDoc: map[string]any{testKeyURI: docURI},
			testKeyPos:     map[string]any{testKeyLine: 1, testKeyChar: 10},
		},
	})

	<-hookEntered
	send(map[string]any{testKeyMethod: "$/cancelRequest", testKeyParams: map[string]any{"id": 42}})

	cancelResp := waitForResponseID(t, msgs, "42")
	if cancelResp.Error == nil || cancelResp.Error.Code != -32800 {
		t.Fatalf("expected RequestCancelled (-32800) error, got %+v", cancelResp)
	}

	snap := srv.Database().Snapshot(docURI)
	if snap == nil || !strings.Contains(snap.Content, "return 99i32;") {
		t.Fatalf("incremental didChange did not update content: %+v", snap)
	}

	send(map[string]any{"id": 99, testKeyMethod: testMethodShut})
	waitForResponseID(t, msgs, "99")
	send(map[string]any{testKeyMethod: testMethodExit})
}

func TestPublicSignatureHashEarlyCutoffDetails(t *testing.T) {
	t.Parallel()

	database := lsp.NewDatabase()
	dir := t.TempDir()
	database.SetRootDir(dir)

	libURI := lsp.PathToURI(filepath.Join(dir, "types.tmznr"))
	appURI := lsp.PathToURI(filepath.Join(dir, "main.tmznr"))
	baseLib, appSrc := earlyCutoffTestSources()

	database.UpdateDocument(libURI, 1, baseLib)
	snap1 := database.UpdateDocument(appURI, 1, appSrc)
	runs := snap1.SemaAnalysesRun

	// 1. Body-only edit -> Early Cutoff (no re-analysis).
	bodyOnly := strings.Replace(baseLib, "return Box(val: v);", "const tmp = v; return Box(val: tmp);", 1)
	database.UpdateDocument(libURI, 2, bodyOnly)

	if got := database.Snapshot(appURI).SemaAnalysesRun; got != runs {
		t.Fatalf("expected Early Cutoff on body-only edit: %d -> %d", runs, got)
	}

	// 2-4. Parameter type, struct field type, and enum variant payload type changes must invalidate Early Cutoff.
	assertReanalyzesAfterEdit(t, database, libURI, appURI, 3,
		strings.Replace(bodyOnly, "v: Int32", "v: Int64", 1), "parameter type change")
	assertReanalyzesAfterEdit(t, database, libURI, appURI, 4,
		strings.Replace(bodyOnly, "public val: Int32", "public val: Int64", 1), "struct field type change")
	assertReanalyzesAfterEdit(t, database, libURI, appURI, 5,
		strings.Replace(bodyOnly, "Ok(code: Int32)", "Ok(code: Int64)", 1), "enum payload type change")
}

func earlyCutoffTestSources() (string, string) {
	baseLib := "public type Box struct {\n" +
		"    public val: Int32\n" +
		"}\n" +
		"public type Status enum {\n" +
		"    Ok(code: Int32)\n" +
		"}\n" +
		"public function make_box(v: Int32): Box {\n" +
		"    return Box(val: v);\n" +
		"}\n"

	appSrc := "import std.option;\n" +
		"import types;\n" +
		"function main() {\n" +
		"    const b = types.make_box(v: 1i32);\n" +
		"    const o: option.Option<Int32> = .Some(b.val);\n" +
		"    _ = o;\n" +
		"}\n"

	return baseLib, appSrc
}

func assertReanalyzesAfterEdit(
	t *testing.T,
	database *lsp.Database,
	libURI, appURI string,
	version int,
	newLibSrc, desc string,
) {
	t.Helper()

	before := database.Snapshot(appURI).SemaAnalysesRun
	database.UpdateDocument(libURI, version, newLibSrc)
	after := database.Snapshot(appURI).SemaAnalysesRun

	if after <= before {
		t.Fatalf("expected re-analysis on %s: %d -> %d", desc, before, after)
	}
}

func makeTestSender(t *testing.T, writer io.Writer) func(map[string]any) {
	t.Helper()

	return func(msg map[string]any) {
		msg["jsonrpc"] = testJSONRPCVer

		err := lsp.WriteMessage(writer, msg)
		if err != nil {
			t.Fatalf("WriteMessage: %v", err)
		}
	}
}

func sendDidOpen(send func(map[string]any), uri, text string) {
	send(map[string]any{
		testKeyMethod: testMethodDidOpen,
		testKeyParams: map[string]any{
			testKeyTextDoc: map[string]any{testKeyURI: uri, testKeyVersion: 1, testKeyText: text},
		},
	})
}

func waitForResponseID(t *testing.T, msgs <-chan *lsp.RPCMessage, wantID string) *lsp.RPCMessage {
	t.Helper()

	for msg := range msgs {
		if strings.TrimSpace(string(msg.ID)) == wantID {
			return msg
		}
	}

	t.Fatalf("stream closed while waiting for response id=%s", wantID)

	return nil
}

func applyEditsDescending(content string, edits []lsp.TextEdit) string {
	sorted := slices.Clone(edits)
	slices.SortFunc(sorted, func(left, right lsp.TextEdit) int {
		if left.Range.Start.Line != right.Range.Start.Line {
			return right.Range.Start.Line - left.Range.Start.Line
		}

		return right.Range.Start.Character - left.Range.Start.Character
	})

	changes := make([]lsp.TextDocumentContentChangeEvent, 0, len(sorted))

	for _, edit := range sorted {
		rng := edit.Range
		changes = append(changes, lsp.TextDocumentContentChangeEvent{
			Range:       &rng,
			RangeLength: nil,
			Text:        edit.NewText,
		})
	}

	return lsp.ApplyContentChanges(content, changes)
}
