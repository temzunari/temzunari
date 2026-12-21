package playground_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/playground"
)

func TestCompileToWasmAndJSON(t *testing.T) {
	t.Parallel()

	src := "function add(a: Int32, b: Int32): Int32 {\n    return a + b;\n}\n\n" +
		"function main(): Int32 {\n    return add(a: 20i32, b: 22i32);\n}\n"

	res := playground.CompileToWasm(src, "release-safe")
	if !res.OK {
		t.Fatalf("CompileToWasm failed: err=%q diags=%q", res.Error, res.Diagnostics)
	}

	verifyCompiledWasmResult(t, res)

	jsonStr := playground.CompileToJSON(src, "debug")
	if !strings.Contains(jsonStr, `"schema_version":1`) || !strings.Contains(jsonStr, `"ok":true`) {
		t.Fatalf("unexpected CompileToJSON output: %s", jsonStr)
	}
}

func verifyCompiledWasmResult(t *testing.T, res playground.Result) {
	t.Helper()

	if res.MIR == "" || res.IR == "" {
		t.Fatal("expected MIR and IR to be populated")
	}

	if res.WasmInfo == "" || res.WasmBase64 == "" {
		t.Fatal("expected WasmInfo and WasmBase64 to be populated")
	}

	rawWasm, err := base64.StdEncoding.DecodeString(res.WasmBase64)
	if err != nil || len(rawWasm) < 8 {
		t.Fatalf("invalid decoded wasm module: err=%v len=%d", err, len(rawWasm))
	}

	if string(rawWasm[:4]) != "\x00asm" {
		t.Fatalf("unexpected wasm magic: %x", rawWasm[:4])
	}
}
