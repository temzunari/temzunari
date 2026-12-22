package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/cli"
)

func TestWorkspaceCheckBuildAndThreeModeTests(t *testing.T) {
	t.Parallel()

	wsRoot := setupWorkspaceTestFixture(t)

	var stdout, stderr bytes.Buffer

	checkErr := cli.Run([]string{"check", wsRoot}, &stdout, &stderr)
	if checkErr != nil {
		t.Fatalf("workspace check failed: %v\nstderr:\n%s", checkErr, stderr.String())
	}

	buildErr := cli.Run([]string{"build", wsRoot, "--mode=release-safe"}, &stdout, &stderr)
	if buildErr != nil {
		t.Fatalf("workspace build failed: %v\nstderr:\n%s", buildErr, stderr.String())
	}

	builtBin := filepath.Join(wsRoot, "target", "myapp")

	_, statErr := os.Stat(builtBin)
	if statErr != nil {
		t.Fatalf("expected built workspace binary at %q: %v", builtBin, statErr)
	}

	for _, mode := range []string{"debug", "release-safe", "release-fast"} {
		stdout.Reset()
		stderr.Reset()

		testErr := cli.Run([]string{"test", wsRoot, "--mode=" + mode}, &stdout, &stderr)
		if testErr != nil {
			t.Fatalf("workspace test (%s) failed: %v\nstdout:\n%s\nstderr:\n%s",
				mode, testErr, stdout.String(), stderr.String())
		}

		if !strings.Contains(stdout.String(), "test_compute") {
			t.Fatalf("workspace test (%s) missing test_compute output:\n%s", mode, stdout.String())
		}
	}
}

func setupWorkspaceTestFixture(t *testing.T) string {
	t.Helper()

	wsRoot := t.TempDir()
	libDir := filepath.Join(wsRoot, "crates", "mylib")
	appDir := filepath.Join(wsRoot, "crates", "myapp")

	writeWorkspaceTestFile(t, filepath.Join(wsRoot, "temzunari.toml"), `
[workspace]
members = ["crates/mylib", "crates/myapp"]
`)
	writeWorkspaceTestFile(t, filepath.Join(libDir, "temzunari.toml"), `
[package]
name = "mylib"
version = "0.1.0"
kind = "lib"
entry = "src/lib.tmznr"
`)
	writeWorkspaceTestFile(t, filepath.Join(libDir, "src", "sub.tmznr"), `
public function add_ten(v: Int32): Int32 {
    return v + 10i32;
}
`)
	writeWorkspaceTestFile(t, filepath.Join(libDir, "src", "lib.tmznr"), `
import std.testing;
public import mylib.sub as sub;

public function compute(v: Int32): Int32 {
    return sub.add_ten(v: v);
}

@test
function test_compute(t: *testing.TestContext) {
    _ = t;
    testing.expect_eq_i64(actual: Int64(value: compute(v: 32i32)), expected: 42i64, message: "compute 42");
}
`)
	writeWorkspaceTestFile(t, filepath.Join(appDir, "temzunari.toml"), `
[package]
name = "myapp"
version = "0.1.0"
kind = "bin"
entry = "src/main.tmznr"

[dependencies]
mylib = { path = "../mylib" }
`)
	writeWorkspaceTestFile(t, filepath.Join(appDir, "src", "main.tmznr"), `
import mylib;

function main(): Int32 {
    return mylib.compute(v: 32i32);
}
`)

	return wsRoot
}

func writeWorkspaceTestFile(t *testing.T, path, content string) {
	t.Helper()

	mkErr := os.MkdirAll(filepath.Dir(path), 0o750)
	if mkErr != nil {
		t.Fatalf("mkdir %q: %v", filepath.Dir(path), mkErr)
	}

	writeErr := os.WriteFile(path, []byte(content), 0o600)
	if writeErr != nil {
		t.Fatalf("write %q: %v", path, writeErr)
	}
}
