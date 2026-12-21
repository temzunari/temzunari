package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunCLIEntryPoint(t *testing.T) {
	t.Parallel()

	t.Run("version_and_help", func(t *testing.T) {
		t.Parallel()

		for _, arg := range []string{"version", "help"} {
			var stdout, stderr bytes.Buffer

			code := run([]string{arg}, &stdout, &stderr)
			if code != 0 {
				t.Fatalf("run(%q) exit=%d stderr=%q", arg, code, stderr.String())
			}

			if stdout.Len() == 0 {
				t.Fatalf("run(%q) produced empty stdout", arg)
			}
		}
	})

	t.Run("unknown_subcommand_nonzero", func(t *testing.T) {
		t.Parallel()

		var stdout, stderr bytes.Buffer

		code := run([]string{"nonexistent-subcmd"}, &stdout, &stderr)
		if code == 0 {
			t.Fatal("expected non-zero exit code for unknown subcommand")
		}

		if stderr.Len() == 0 {
			t.Fatal("expected error message on stderr")
		}
	})

	t.Run("check_catches_escape_error", func(t *testing.T) {
		t.Parallel()

		srcPath := filepath.Join(t.TempDir(), "bad.tmznr")
		src := "function leak(): *Int64 { var x = 1i64; return &x; }\nfunction main() { _ = leak(); }\n"

		writeErr := os.WriteFile(srcPath, []byte(src), 0o600)
		if writeErr != nil {
			t.Fatalf("write source: %v", writeErr)
		}

		var stdout, stderr bytes.Buffer

		code := run([]string{"check", srcPath}, &stdout, &stderr)
		if code == 0 {
			t.Fatal("expected non-zero exit code for escape error in check")
		}

		if !strings.Contains(stderr.String(), "E0325") {
			t.Fatalf("expected E0325 diagnostic, got:\n%s", stderr.String())
		}
	})
}
