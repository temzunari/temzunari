package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/driver"
)

const (
	testFilePerm      = 0o600
	testSampleInput   = "a.tmznr"
	compileSubcommand = "compile"
	emitIRFlag        = "--emit=ir"
	emitAsmFlag       = "--emit=asm"
	modeDebug         = "debug"
	modeReleaseSafe   = "release-safe"
	modeReleaseFast   = "release-fast"
)

func TestCLIUsageError(t *testing.T) {
	t.Parallel()

	cases := [][]string{
		nil,
		{"i", testSampleInput},
		{"unknown-cmd", "foo.tmznr"},
		{compileSubcommand},
		{compileSubcommand, ""},
		{compileSubcommand, "-o"},
		{compileSubcommand, testSampleInput, "b.tmznr"},
		{compileSubcommand, "--mode=invalid", testSampleInput},
		{compileSubcommand, "--emit=llvm", testSampleInput},
		{compileSubcommand, "--unknown", testSampleInput},
	}

	for _, args := range cases {
		var stdout, stderr bytes.Buffer

		err := run(args, &stdout, &stderr)
		if !errors.Is(err, errUsage) {
			t.Fatalf("run(%v) err = %v, want %v", args, err, errUsage)
		}
	}
}

func TestCLICompileMissingFile(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	missing := filepath.Join(t.TempDir(), "does_not_exist.tmznr")
	outBin := filepath.Join(t.TempDir(), "out")

	err := run([]string{compileSubcommand, missing, "-o", outBin}, &stdout, &stderr)
	if err == nil {
		t.Fatal("expected error for missing file, got nil")
	}
}

func TestCLICompileSemanticErrorRendersToStderr(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	srcPath := filepath.Join(tempDir, "bad.tmznr")
	outBin := filepath.Join(tempDir, "bad")

	writeErr := os.WriteFile(srcPath, []byte("function main() {\n    const x = unknown_ident;\n}\n"), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write temp file: %v", writeErr)
	}

	var stdout, stderr bytes.Buffer

	err := run([]string{compileSubcommand, srcPath, "-o", outBin}, &stdout, &stderr)
	if !errors.Is(err, driver.ErrDiagnostics) {
		t.Fatalf("run err = %v, want ErrDiagnostics", err)
	}

	if stdout.Len() != 0 {
		t.Fatalf("expected empty stdout, got %q", stdout.String())
	}

	if !strings.Contains(stderr.String(), "E0304") || !strings.Contains(stderr.String(), "unknown_ident") {
		t.Fatalf("unexpected stderr diagnostics:\n%s", stderr.String())
	}
}

func TestCLICompileEmitMIRIRAsm(t *testing.T) {
	t.Parallel()

	helloPath := filepath.Join("e2e", "hello", "hello.tmznr")

	cases := []struct {
		emitFlag string
		want     string
	}{
		{emitFlag: "--emit=mir", want: "fn tmznr__main__main"},
		{emitFlag: emitIRFlag, want: "func tmznr__main__main"},
		{emitFlag: emitAsmFlag, want: ".globl _start"},
	}

	for _, testCase := range cases {
		t.Run(testCase.emitFlag, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			err := run([]string{compileSubcommand, helloPath, testCase.emitFlag}, &stdout, &stderr)
			if err != nil {
				t.Fatalf("compile %s failed: %v\nstderr:\n%s", testCase.emitFlag, err, stderr.String())
			}

			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr: %s", stderr.String())
			}

			if !strings.Contains(stdout.String(), testCase.want) {
				t.Fatalf("emit %s output missing %q:\n%s", testCase.emitFlag, testCase.want, stdout.String())
			}
		})
	}
}
