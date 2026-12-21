package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func lspFrame(body string) string {
	return fmt.Sprintf("Content-Length: %d\r\n\r\n%s", len(body), body)
}

func TestRunServerStdioInitializeShutdownExit(t *testing.T) {
	t.Parallel()

	input := lspFrame(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{}}}`) +
		lspFrame(`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`) +
		lspFrame(`{"jsonrpc":"2.0","method":"exit"}`)

	var stdout bytes.Buffer

	err := runServer(t.Context(), strings.NewReader(input), &stdout)
	if err != nil {
		t.Fatalf("runServer failed: %v", err)
	}

	out := stdout.String()
	if !strings.Contains(out, `"capabilities"`) || !strings.Contains(out, `"id":1`) || !strings.Contains(out, `"id":2`) {
		t.Fatalf("unexpected LSP stdio response:\n%s", out)
	}
}

func TestRunCLIVersion(t *testing.T) {
	t.Parallel()

	var stdout bytes.Buffer

	err := runCLI(t.Context(), []string{"--version"}, strings.NewReader(""), &stdout)
	if err != nil {
		t.Fatalf("runCLI(--version) failed: %v", err)
	}

	if !strings.HasPrefix(stdout.String(), "temzunari-lsp ") {
		t.Fatalf("unexpected version output: %q", stdout.String())
	}
}
