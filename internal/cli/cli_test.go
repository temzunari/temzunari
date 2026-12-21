package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/cli"
)

const (
	testCmdInit       = "init"
	testCmdBuild      = "build"
	testCmdRun        = "run"
	testCmdCheck      = "check"
	testCmdTest       = "test"
	testCmdDoc        = "doc"
	testCmdFmt        = "fmt"
	testCmdFix        = "fix"
	testCmdTree       = "tree"
	testCmdExplain    = "explain"
	testCmdHelp       = "help"
	testCmdVersion    = "version"
	testCmdCompletion = "completion"
	testFlagBin       = "--bin"
	testFlagJSON      = "--json"
	testFlagFmtJSON   = "--format=json"
	testFlagStats     = "--stats"
	testFlagVerbose   = "--verbose"
	testFilePerm      = 0o644
	testDirPerm       = 0o755
	expectedExitCode  = 42
)

func TestInitBuildRunTestDocFmtFixFlow(t *testing.T) {
	t.Parallel()

	projDir := filepath.Join(t.TempDir(), "myapp")

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdInit, testFlagBin, projDir}, &stdout, &stderr)
	verifyInitPermissions(t, projDir)

	mustRunCLI(t, []string{testCmdCheck, projDir}, &stdout, &stderr)

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdTest, projDir, testFlagFmtJSON}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), `"schema_version": 1`) || !strings.Contains(stdout.String(), `"passed": 1`) {
		t.Fatalf("unexpected test json:\n%s", stdout.String())
	}

	verifyFmtAndFixCLI(t, projDir)
	verifyBuildAndDocCLI(t, projDir)
	verifyCrossTargetInitCLI(t)
}

func verifyInitPermissions(t *testing.T, projDir string) {
	t.Helper()

	mainPath := filepath.Join(projDir, "src", "main.tmznr")

	fileInfo, err := os.Stat(mainPath)
	if err != nil {
		t.Fatalf("stat %q: %v", mainPath, err)
	}

	if perm := fileInfo.Mode().Perm(); perm&0o600 != 0o600 || perm == 0o600 {
		t.Fatalf("init source file perm = %04o, want readable 0644 (not 0600)", perm)
	}

	dirInfo, err := os.Stat(filepath.Join(projDir, "src"))
	if err != nil {
		t.Fatalf("stat src dir: %v", err)
	}

	if perm := dirInfo.Mode().Perm(); perm&0o700 != 0o700 || perm == 0o750 {
		t.Fatalf("init src dir perm = %04o, want 0755 (not 0750)", perm)
	}
}

func verifyFmtAndFixCLI(t *testing.T, projDir string) {
	t.Helper()

	extraFile := filepath.Join(projDir, "src", "extra.tmznr")
	unformatted := "public function   double_val(x: Int64): Int64 {\nreturn ((x + x));\n}\n"

	writeTestFile(t, extraFile, unformatted)

	var stdout, stderr bytes.Buffer

	checkErr := cli.Run([]string{testCmdFmt, "--check", extraFile}, &stdout, &stderr)
	if !errors.Is(checkErr, cli.ErrFormatCheckFailed) {
		t.Fatalf("fmt --check on unformatted file: got %v, want ErrFormatCheckFailed", checkErr)
	}

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdFmt, extraFile}, &stdout, &stderr)

	info, statErr := os.Stat(extraFile)
	if statErr != nil {
		t.Fatalf("stat formatted file: %v", statErr)
	}

	if perm := info.Mode().Perm(); perm == 0o600 {
		t.Fatalf("fmt clobbered file permission to %04o", perm)
	}

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdFmt, "--check", extraFile}, &stdout, &stderr)

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdFix, "--allow-dirty", projDir}, &stdout, &stderr)

	fixedRaw := readTestFile(t, extraFile)
	if strings.Contains(string(fixedRaw), "((") {
		t.Fatalf("expected fix to remove redundant double parens, got:\n%s", string(fixedRaw))
	}
}

func mustRunCLI(t *testing.T, args []string, stdout, stderr *bytes.Buffer) {
	t.Helper()

	err := cli.Run(args, stdout, stderr)
	if err != nil {
		t.Fatalf("cli.Run(%v) failed: %v\nstderr:\n%s", args, err, stderr.String())
	}
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()

	err := os.MkdirAll(filepath.Dir(path), testDirPerm)
	if err != nil {
		t.Fatalf("mkdir %q: %v", filepath.Dir(path), err)
	}

	err = os.WriteFile(path, []byte(content), testFilePerm)
	if err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}

func readTestFile(t *testing.T, filePath string) []byte {
	t.Helper()

	root, err := os.OpenRoot(filepath.Dir(filePath))
	if err != nil {
		t.Fatalf("open root for %q: %v", filePath, err)
	}

	data, readErr := root.ReadFile(filepath.Base(filePath))
	closeErr := root.Close()

	if readErr != nil {
		t.Fatalf("read %q: %v", filePath, readErr)
	}

	if closeErr != nil {
		t.Fatalf("close root for %q: %v", filePath, closeErr)
	}

	return data
}

func mustStatFile(t *testing.T, filePath string) {
	t.Helper()

	_, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("expected file %q to exist: %v", filePath, err)
	}
}

func verifyBuildAndDocCLI(t *testing.T, projDir string) {
	t.Helper()

	binOut := filepath.Join(t.TempDir(), "myapp_bin")
	traceOut := filepath.Join(t.TempDir(), "trace.json")

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{
		testCmdBuild, projDir, "-o", binOut,
		"--timings=" + traceOut, "--size-report", testFlagStats, testFlagJSON,
	}, &stdout, &stderr)

	mustStatFile(t, traceOut)

	stdout.Reset()
	mustRunCLI(t, []string{testCmdDoc, projDir, testFlagJSON}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), `"schema_version": 1`) {
		t.Fatalf("doc json missing schema_version:\n%s", stdout.String())
	}

	htmlOut := filepath.Join(t.TempDir(), "html_docs")
	mustRunCLI(t, []string{testCmdDoc, projDir, "--html", "-o", htmlOut}, &stdout, &stderr)
}

func verifyCrossTargetInitCLI(t *testing.T) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	libDir := filepath.Join(t.TempDir(), "mylib")
	mustRunCLI(t, []string{testCmdInit, "--lib", libDir}, &stdout, &stderr)
	mustRunCLI(t, []string{testCmdTest, libDir}, &stdout, &stderr)

	wasmDir := filepath.Join(t.TempDir(), "wasi_app")
	mustRunCLI(t, []string{testCmdInit, testFlagBin, "--target=wasm32-wasi", wasmDir}, &stdout, &stderr)

	fsDir := filepath.Join(t.TempDir(), "kernel")
	mustRunCLI(t, []string{testCmdInit, testFlagBin, "--target=x86_64-freestanding", fsDir}, &stdout, &stderr)
}

func TestSingleFileShebangRunAndMetaSubcommands(t *testing.T) {
	t.Parallel()

	scriptPath := filepath.Join(t.TempDir(), "hello_script.tmznr")
	scriptSrc := "#!/usr/bin/env temzunari run\n" +
		"import std.fmt;\n" +
		"import std.io;\n" +
		"function main() {\n" +
		"    const out = io.stdout();\n" +
		"    fmt.write(to: out, format: \"{}\\n\", value: \"hi-script\");\n" +
		"}\n"

	writeTestFile(t, scriptPath, scriptSrc)

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdRun, scriptPath}, &stdout, &stderr)

	if stdout.String() != "hi-script\n" {
		t.Fatalf("script output = %q, want %q", stdout.String(), "hi-script\n")
	}

	// Ensure `--help` after `--` is forwarded to the script rather than intercepted as CLI help.
	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdRun, scriptPath, "--", "--help"}, &stdout, &stderr)

	if stdout.String() != "hi-script\n" {
		t.Fatalf("script output with `-- --help` = %q, want %q", stdout.String(), "hi-script\n")
	}

	for _, cmd := range [][]string{
		{testCmdExplain, "E0307"},
		{testCmdExplain, "--list"},
		{testCmdVersion, testFlagVerbose},
		{testCmdVersion, testFlagJSON},
		{testCmdCompletion, "bash"},
		{testCmdCompletion, "zsh"},
		{testCmdCompletion, "fish"},
		{testCmdHelp},
		{testCmdHelp, testCmdBuild},
	} {
		stdout.Reset()
		stderr.Reset()
		mustRunCLI(t, cmd, &stdout, &stderr)

		if stdout.Len() == 0 {
			t.Fatalf("cli.Run(%v) produced empty output", cmd)
		}
	}

	if code := cli.ExitCode(cli.Run([]string{testCmdCompletion, "invalid"}, &stdout, &stderr)); code != cli.ExitCodeUsage {
		t.Fatalf("usage error exit code = %d, want %d", code, cli.ExitCodeUsage)
	}
}

func TestVersionJSONAndVerbose(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdVersion, testFlagJSON}, &stdout, &stderr)

	for _, needle := range []string{`"schema_version": 1`, `"build_stage"`, `"bootstrap_origin"`} {
		if !strings.Contains(stdout.String(), needle) {
			t.Fatalf("version --json missing %s:\n%s", needle, stdout.String())
		}
	}

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdVersion, testFlagVerbose}, &stdout, &stderr)

	for _, needle := range []string{"commit:", "build_date:", "stage:", "bootstrap_origin:"} {
		if !strings.Contains(stdout.String(), needle) {
			t.Fatalf("version --verbose missing %s:\n%s", needle, stdout.String())
		}
	}
}

func TestRunCacheInvalidationAndExitCodePropagation(t *testing.T) {
	t.Parallel()

	workDir := t.TempDir()
	helperPath := filepath.Join(workDir, "helper.tmznr")
	mainPath := filepath.Join(workDir, "main.tmznr")

	writeTestFile(t, helperPath, "public function value(): Int64 { return 10i64; }\n")
	writeTestFile(t, mainPath,
		"import std.fmt;\n"+
			"import std.io;\n"+
			"import helper;\n"+
			"function main() {\n"+
			"    const out = io.stdout();\n"+
			"    fmt.write(to: out, format: \"{}\\n\", value: helper.value());\n"+
			"}\n",
	)

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdRun, mainPath}, &stdout, &stderr)

	if stdout.String() != "10\n" {
		t.Fatalf("initial run output = %q, want %q", stdout.String(), "10\n")
	}

	// Modify ONLY the imported module; `run` cache key MUST invalidate and print the new value.
	writeTestFile(t, helperPath, "public function value(): Int64 { return 99i64; }\n")

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdRun, mainPath}, &stdout, &stderr)

	if stdout.String() != "99\n" {
		t.Fatalf("post-edit run output = %q, want %q (cache failed to invalidate)", stdout.String(), "99\n")
	}

	verifyRunExitCodePropagation(t)
}

func verifyRunExitCodePropagation(t *testing.T) {
	t.Helper()

	exitPath := filepath.Join(t.TempDir(), "exit42.tmznr")
	writeTestFile(t, exitPath,
		"import std.process;\n"+
			"function main() {\n"+
			"    process.exit(code: 42i32);\n"+
			"}\n",
	)

	var stdout, stderr bytes.Buffer

	runErr := cli.Run([]string{testCmdRun, exitPath}, &stdout, &stderr)
	if runErr == nil {
		t.Fatal("expected non-nil error for child exiting with status 42")
	}

	if got := cli.ExitCode(runErr); got != expectedExitCode {
		t.Fatalf("cli.ExitCode(runErr) = %d, want %d (err=%v)", got, expectedExitCode, runErr)
	}

	exitCodeErr, ok := errors.AsType[*cli.ExitCodeError](runErr)
	if !ok || exitCodeErr.Code != expectedExitCode {
		t.Fatalf("expected *cli.ExitCodeError{Code: 42}, got %T (%v)", runErr, runErr)
	}
}

func TestBuildCacheMissThenHitAndObservability(t *testing.T) {
	t.Setenv("TEMZUNARI_CACHE_DIR", t.TempDir())

	projDir := filepath.Join(t.TempDir(), "cached_app")

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdInit, testFlagBin, projDir}, &stdout, &stderr)

	// 1st build: cache miss (0 hits / 1 misses).
	bin1 := filepath.Join(t.TempDir(), "app1")

	assertBuildCacheRun(t, []string{
		testCmdBuild, projDir, "-o", bin1, testFlagStats, testFlagJSON, testFlagVerbose,
	}, 0, 1, "cache=miss")

	// 2nd build (identical inputs): cache hit (1 hits / 0 misses).
	bin2 := filepath.Join(t.TempDir(), "app2")

	assertBuildCacheRun(t, []string{
		testCmdBuild, projDir, "-o", bin2, testFlagStats, testFlagJSON, testFlagVerbose,
	}, 1, 0, "cache=hit")

	rawBin2 := readTestFile(t, bin2)
	if len(rawBin2) < 4 || string(rawBin2[:4]) != "\x7fELF" {
		t.Fatalf("cached output binary %q is not valid ELF", bin2)
	}

	// 3rd build after source edit with --quiet: cache miss and empty stderr.
	writeTestFile(t, filepath.Join(projDir, "src", "main.tmznr"), "function main() {}\n")

	bin3 := filepath.Join(t.TempDir(), "app3")

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{
		testCmdBuild, projDir, "-o", bin3, testFlagStats, testFlagJSON, testFlagVerbose, "--quiet",
	}, &stdout, &stderr)

	assertCacheStatsJSON(t, stdout.Bytes(), 0, 1)

	if stderr.Len() != 0 {
		t.Fatalf("expected --quiet to suppress verbose logs, got:\n%s", stderr.String())
	}
}

func assertBuildCacheRun(t *testing.T, args []string, wantHits, wantMisses int, wantStderrSubstr string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, args, &stdout, &stderr)
	assertCacheStatsJSON(t, stdout.Bytes(), wantHits, wantMisses)

	if wantStderrSubstr != "" && !strings.Contains(stderr.String(), wantStderrSubstr) {
		t.Fatalf("expected stderr to contain %q, got:\n%s", wantStderrSubstr, stderr.String())
	}
}

func assertCacheStatsJSON(t *testing.T, data []byte, wantHits, wantMisses int) {
	t.Helper()

	var parsed map[string]any

	err := json.Unmarshal(data, &parsed)
	if err != nil {
		t.Fatalf("unmarshal stats json %q: %v", string(data), err)
	}

	hitsFloat, _ := parsed["cache_hits"].(float64)
	missesFloat, _ := parsed["cache_misses"].(float64)

	if int(hitsFloat) != wantHits || int(missesFloat) != wantMisses {
		t.Fatalf("cache stats = %d hits / %d misses, want %d hits / %d misses",
			int(hitsFloat), int(missesFloat), wantHits, wantMisses)
	}
}

func TestBuildSecurityStripSplitDebugSARIFAndEmitObjArchive(t *testing.T) {
	t.Parallel()

	projDir := filepath.Join(t.TempDir(), "flags_app")

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdInit, testFlagBin, "--target=x86_64-linux", projDir}, &stdout, &stderr)

	outDir := t.TempDir()
	dbgOut := filepath.Join(outDir, "hardened_optout.debug")

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{
		testCmdBuild, projDir, "-o", filepath.Join(outDir, "hardened_optout"),
		"--strip=all",
		"--split-debug=" + dbgOut,
		"--no-cet", "--no-relro", "--no-stack-clash", "--no-pie", "--no-stack-protector",
	}, &stdout, &stderr)
	mustStatFile(t, dbgOut)

	// Space-separated `--split-debug <path>` form.
	dbgOut2 := filepath.Join(outDir, "space_split.debug")
	mustRunCLI(t, []string{
		testCmdBuild, projDir, "-o", filepath.Join(outDir, "space_bin"),
		"--split-debug", dbgOut2,
	}, &stdout, &stderr)
	mustStatFile(t, dbgOut2)

	verifyEmitObjAndArchive(t, projDir, outDir)
	verifySARIFDiagnostics(t)
}

func verifyEmitObjAndArchive(t *testing.T, projDir, outDir string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	objOut := filepath.Join(outDir, "app.o")
	mustRunCLI(t, []string{testCmdBuild, projDir, "--emit=obj", "-o", objOut}, &stdout, &stderr)

	objBytes := readTestFile(t, objOut)
	if len(objBytes) < 4 || string(objBytes[:4]) != "\x7fELF" {
		t.Fatalf("invalid ELF object from --emit=obj: len=%d", len(objBytes))
	}

	arOut := filepath.Join(outDir, "libapp.a")
	mustRunCLI(t, []string{testCmdBuild, projDir, "--emit=archive", "-o", arOut}, &stdout, &stderr)

	arBytes := readTestFile(t, arOut)
	if !strings.HasPrefix(string(arBytes), "!<arch>\n") {
		t.Fatalf("invalid static archive from --emit=archive")
	}
}

func verifySARIFDiagnostics(t *testing.T) {
	t.Helper()

	badFile := filepath.Join(t.TempDir(), "bad.tmznr")
	writeTestFile(t, badFile, "function main() { const x: Int32 = true; _ = x; }\n")

	var stdout, stderr bytes.Buffer

	sarifErr := cli.Run([]string{testCmdCheck, badFile, "--diag-format=sarif"}, &stdout, &stderr)
	if sarifErr == nil {
		t.Fatal("expected check error for type mismatch")
	}

	if !strings.Contains(stderr.String(), `"runs"`) || !strings.Contains(stderr.String(), `"2.1.0"`) {
		t.Fatalf("expected SARIF 2.1.0 output on stderr, got:\n%s", stderr.String())
	}
}

func TestDepCommandsAndProjectDependencyLoader(t *testing.T) {
	t.Parallel()

	appDir := createDepTestProject(t)
	verifyDepInspectCommands(t, appDir)
	verifyDepToolCommands(t, appDir)
}

func createDepTestProject(t *testing.T) string {
	t.Helper()

	workspace := t.TempDir()
	depDir := filepath.Join(workspace, "mathlib")
	appDir := filepath.Join(workspace, "app")

	writeTestFile(t, filepath.Join(depDir, "temzunari.toml"),
		"[package]\nname = \"mathlib\"\nversion = \"0.1.0\"\nlicense = \"MIT\"\nkind = \"lib\"\nentry = \"src/lib.tmznr\"\n",
	)
	writeTestFile(t, filepath.Join(depDir, "src", "lib.tmznr"),
		"/// Returns the canonical answer.\n"+
			"public function answer(): Int64 {\n"+
			"    return 42i64;\n"+
			"}\n",
	)

	writeTestFile(t, filepath.Join(appDir, "temzunari.toml"),
		"[package]\nname = \"app\"\nversion = \"0.1.0\"\nlicense = \"MIT\"\nkind = \"bin\"\nentry = \"src/main.tmznr\"\n\n"+
			"[dependencies]\nmathlib = { path = \"../mathlib\" }\n",
	)
	writeTestFile(t, filepath.Join(appDir, "src", "main.tmznr"),
		"//! App importing mathlib.\n\n"+
			"import mathlib;\n"+
			"import std.testing;\n\n"+
			"/// Compute answer via dependency.\n"+
			"public function compute(): Int64 {\n"+
			"    return ((mathlib.answer()));\n"+
			"}\n\n"+
			"function main() {\n"+
			"    _ = compute();\n"+
			"}\n\n"+
			"@test\n"+
			"function test_dep_answer(tc: *testing.TestContext) {\n"+
			"    _ = tc.allocator();\n"+
			"    testing.expect_eq_i64(actual: compute(), expected: 42i64, message: \"dep mismatch\");\n"+
			"}\n",
	)

	return appDir
}

func verifyDepInspectCommands(t *testing.T, appDir string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdTree, appDir}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), "mathlib") {
		t.Fatalf("tree output missing mathlib:\n%s", stdout.String())
	}

	stdout.Reset()
	mustRunCLI(t, []string{testCmdTree, testFlagJSON, appDir}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), `"schema_version": 1`) {
		t.Fatalf("tree --json missing schema_version:\n%s", stdout.String())
	}

	stdout.Reset()
	mustRunCLI(t, []string{"verify", testFlagJSON, appDir}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), "mathlib") {
		t.Fatalf("verify --json missing mathlib:\n%s", stdout.String())
	}

	stdout.Reset()
	mustRunCLI(t, []string{"vendor", appDir}, &stdout, &stderr)
	mustStatFile(t, filepath.Join(appDir, "vendor", "mathlib", "src", "lib.tmznr"))
}

func verifyDepToolCommands(t *testing.T, appDir string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdTest, appDir, testFlagFmtJSON}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), `"passed": 1`) {
		t.Fatalf("test with dependency failed:\n%s", stdout.String())
	}

	stdout.Reset()
	mustRunCLI(t, []string{testCmdDoc, appDir, testFlagJSON}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), "compute") {
		t.Fatalf("doc with dependency missing compute:\n%s", stdout.String())
	}

	stdout.Reset()
	mustRunCLI(t, []string{testCmdFix, "--allow-dirty", appDir}, &stdout, &stderr)
}

func TestBenchFuzzAndStrictTestContext(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	suitePath := filepath.Join(dir, "suite.tmznr")
	writeTestFile(t, suitePath,
		"import std.testing;\n\n"+
			"function add(a: Int64, b: Int64): Int64 {\n"+
			"    return a + b;\n"+
			"}\n\n"+
			"@bench\n"+
			"function bench_add() {\n"+
			"    _ = add(a: 20i64, b: 22i64);\n"+
			"}\n\n"+
			"@fuzz\n"+
			"function fuzz_noop(data: []const Byte) {\n"+
			"    _ = len(value: data);\n"+
			"}\n\n"+
			"@test\n"+
			"function test_legacy_no_ctx() {\n"+
			"    testing.expect_eq_i64(actual: add(a: 1i64, b: 2i64), expected: 3i64, message: \"legacy\");\n"+
			"}\n",
	)

	var stdout, stderr bytes.Buffer

	mustRunCLI(t, []string{"bench", suitePath, "--iters=10", testFlagFmtJSON}, &stdout, &stderr)

	if !strings.Contains(stdout.String(), "bench_add") {
		t.Fatalf("bench output missing bench_add:\n%s", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{"fuzz", suitePath, "--iters=12", "--seed=7", "--timeout=1s"}, &stdout, &stderr)

	stdout.Reset()
	stderr.Reset()

	strictErr := cli.Run([]string{testCmdTest, suitePath}, &stdout, &stderr)
	if strictErr == nil {
		t.Fatal("expected ADR-11 strict mode to reject parameterless @test")
	}

	stdout.Reset()
	stderr.Reset()
	mustRunCLI(t, []string{testCmdTest, suitePath, "--allow-legacy-tests"}, &stdout, &stderr)
}

func TestUniversalSubcommandHelpAndZshCompletion(t *testing.T) {
	t.Parallel()

	subcommands := []string{
		testCmdBuild, testCmdRun, "compile", testCmdCheck,
		testCmdTest, "bench", "fuzz",
		testCmdFmt, testCmdFix, testCmdDoc,
		testCmdInit, "vendor", testCmdTree, "verify",
		testCmdCompletion, testCmdExplain, testCmdVersion, testCmdHelp,
	}

	for _, subcmd := range subcommands {
		for _, helpFlag := range []string{"--help", "-h"} {
			var stdout, stderr bytes.Buffer

			mustRunCLI(t, []string{subcmd, helpFlag}, &stdout, &stderr)

			if !strings.Contains(stdout.String(), "Usage:") {
				t.Fatalf("cli.Run(%q, %q) missing Usage section:\n%s", subcmd, helpFlag, stdout.String())
			}
		}
	}

	var zshOut, stderr bytes.Buffer

	mustRunCLI(t, []string{testCmdCompletion, "zsh"}, &zshOut, &stderr)

	zshScript := zshOut.String()
	for _, want := range []string{
		"_arguments -C",
		"(build)",
		"--no-cet",
		"--no-relro",
		"--no-stack-clash",
		"--split-debug",
		"(fuzz)",
		"--timeout",
		"(test)",
		"--allow-legacy-tests",
		"(doc)",
		"--open",
	} {
		if !strings.Contains(zshScript, want) {
			t.Fatalf("zsh completion missing %q:\n%s", want, zshScript)
		}
	}
}
