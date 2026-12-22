package testrunner_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/testrunner"
)

const sampleTestFile = `//! Module doc with doctests.
//! ` + "```tmznr" + `
//! const v = 2i32 + 2i32;
//! _ = v;
//! ` + "```" + `
//! ` + "```tmznr,compile_fail" + `
//! const bad: Int32 = true;
//! ` + "```" + `
//! ` + "```tmznr,ignore" + `
//! broken syntax here
//! ` + "```" + `

import builtin;
import std.testing;

function add(a: Int64, b: Int64): Int64 {
    return a + b;
}

@test
function test_add_ok() {
    testing.expect_eq_i64(actual: add(a: 20i64, b: 22i64), expected: 42i64, message: "sum mismatch");
}

@test
function test_ctx_no_leak(ctx: *testing.TestContext) {
    const alloc = ctx.allocator();
    const slice_res = alloc.alloc_zeroed<UInt64>(count: 4usize);
    switch (slice_res) {
        case Result.Ok(value: buf): {
            alloc.free<UInt64>(slice: buf);
        }
        case Result.Err(error: _): {
            builtin.trap(message: "oom");
        }
    }
}

@expect_trap("expected boom")
function test_trap_expected() {
    builtin.trap(message: "expected boom");
}

@bench
function bench_add() {
    _ = add(a: 10i64, b: 32i64);
}

@fuzz
function fuzz_trap_on_byte_a(data: []const Byte) {
    if (len(value: data) > 0usize && data[0usize] == 65u8) {
        builtin.trap(message: "found A");
    }
}

function main() {}
`

func mustWriteTestFile(t *testing.T, path, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}

func defaultTestRunOpts(dir string, stdout, stderr *bytes.Buffer) testrunner.RunOptions {
	return testrunner.RunOptions{
		TargetPath:        dir,
		Filter:            "",
		Mode:              0,
		Timeout:           10 * time.Second,
		Seed:              0,
		Format:            testrunner.FormatHuman,
		DocOnly:           false,
		IncludeDoc:        false,
		Loader:            nil,
		Stdout:            stdout,
		Stderr:            stderr,
		FuzzIters:         0,
		BenchIters:        0,
		Compiler:          nil,
		StrictTestContext: false,
	}
}

func TestProcessPerTestAndDocTestsAndBenchAndFuzz(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "math_test.tmznr")

	writeErr := os.WriteFile(srcPath, []byte(sampleTestFile), 0o600)
	if writeErr != nil {
		t.Fatalf("write test sample: %v", writeErr)
	}

	verifyUnitAndDocTests(t, dir)
	verifyBenchmarks(t, dir)
	verifyFuzzer(t, dir)
}

func verifyUnitAndDocTests(t *testing.T, dir string) {
	t.Helper()

	var testOut, testErr bytes.Buffer

	opts := defaultTestRunOpts(dir, &testOut, &testErr)
	opts.Seed = 1
	opts.Format = testrunner.FormatJSON
	opts.IncludeDoc = true

	summary, err := testrunner.RunTests(opts)
	if err != nil {
		t.Fatalf("RunTests failed: %v\nstderr:\n%s", err, testErr.String())
	}

	if summary.Passed != 5 || summary.Failed != 0 || summary.Skipped != 1 {
		t.Fatalf("unexpected test summary: %+v\njson:\n%s", summary, testOut.String())
	}

	if !strings.Contains(testOut.String(), `"schema_version": 1`) {
		t.Fatalf("JSON output missing schema_version:\n%s", testOut.String())
	}
}

func verifyBenchmarks(t *testing.T, dir string) {
	t.Helper()

	var benchOut, benchErr bytes.Buffer

	opts := defaultTestRunOpts(dir, &benchOut, &benchErr)
	opts.Seed = 1
	opts.BenchIters = 50

	benches, err := testrunner.RunBenchmarks(opts)
	if err != nil || len(benches) != 1 || !strings.Contains(benchOut.String(), "ns/op") {
		t.Fatalf("RunBenchmarks failed: err=%v count=%d out=%s", err, len(benches), benchOut.String())
	}
}

func verifyFuzzer(t *testing.T, dir string) {
	t.Helper()

	var fuzzOut, fuzzErr bytes.Buffer

	opts := defaultTestRunOpts(dir, &fuzzOut, &fuzzErr)
	opts.Seed = 42
	opts.FuzzIters = 32

	reports, err := testrunner.RunFuzz(opts)
	if err != nil || len(reports) != 1 || reports[0].CrashPath == "" {
		t.Fatalf("RunFuzz expected crash discovery: err=%v reports=%+v", err, reports)
	}

	_, statErr := os.Stat(reports[0].CrashPath)
	if statErr != nil {
		t.Fatalf("crash file %q missing: %v", reports[0].CrashPath, statErr)
	}
}

func TestShebangPreservedInTestBenchAndFuzz(t *testing.T) {
	t.Parallel()

	verifySplitShebangCases(t)

	src := "#!/usr/bin/env temzunari run\n" +
		"import std.testing;\n\n" +
		"@test\n" +
		"function test_shebang(tc: *testing.TestContext) {\n" +
		"    _ = tc;\n" +
		"    testing.expect_eq_i64(actual: 1i64 + 1i64, expected: 2i64, message: \"math\");\n" +
		"}\n\n" +
		"@bench\n" +
		"function bench_shebang() {\n" +
		"    const x = 10i64 * 20i64;\n" +
		"    _ = x;\n" +
		"}\n\n" +
		"@fuzz\n" +
		"function fuzz_shebang(data: []const Byte) {\n" +
		"    _ = len(value: data);\n" +
		"}\n\n" +
		"function main() {}\n"

	path := filepath.Join(t.TempDir(), "script_test.tmznr")
	mustWriteTestFile(t, path, src)

	sharedCompiler := driver.NewCompiler()

	verifyShebangTestRun(t, path, sharedCompiler)
	verifyShebangBenchAndFuzz(t, path, sharedCompiler)
}

func verifySplitShebangCases(t *testing.T) {
	t.Helper()

	shebang, body := testrunner.SplitShebang("#!/usr/bin/env temzunari run\nfunction main() {}\n")
	if shebang != "#!/usr/bin/env temzunari run\n" || body != "function main() {}\n" {
		t.Fatalf("SplitShebang mismatch: shebang=%q body=%q", shebang, body)
	}

	noShebang, rest := testrunner.SplitShebang("import std.testing;\n")
	if noShebang != "" || rest != "import std.testing;\n" {
		t.Fatalf("SplitShebang without shebang mismatch: %q / %q", noShebang, rest)
	}
}

func verifyShebangTestRun(t *testing.T, path string, compiler *driver.Compiler) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	opts := defaultTestRunOpts(path, &stdout, &stderr)
	opts.Compiler = compiler

	summary, err := testrunner.RunTests(opts)
	if err != nil || summary.Passed != 1 || summary.Failed != 0 {
		t.Fatalf("RunTests with shebang failed: err=%v summary=%+v stderr=%s", err, summary, stderr.String())
	}
}

func verifyShebangBenchAndFuzz(t *testing.T, path string, compiler *driver.Compiler) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	opts := defaultTestRunOpts(path, &stdout, &stderr)
	opts.Compiler = compiler
	opts.BenchIters = 10

	benches, err := testrunner.RunBenchmarks(opts)
	if err != nil || len(benches) != 1 || benches[0].Iters != 10 {
		t.Fatalf("RunBenchmarks with shebang failed: err=%v benches=%+v stderr=%s", err, benches, stderr.String())
	}

	opts.FuzzIters = 8

	reports, err := testrunner.RunFuzz(opts)
	if err != nil || len(reports) != 1 || reports[0].CrashPath != "" {
		t.Fatalf("RunFuzz with shebang failed: err=%v reports=%+v stderr=%s", err, reports, stderr.String())
	}
}

func TestDocTestUsesCustomLoaderAndFSFallback(t *testing.T) {
	t.Parallel()

	// 1. Custom opts.Loader wiring into doctest.
	customDocSrc := "//! Custom loader doctest.\n" +
		"//! ```tmznr\n" +
		"//! import custom_helper;\n" +
		"//! import std.testing;\n" +
		"//! testing.expect_eq_i64(actual: custom_helper.magic(), expected: 77i64, message: \"magic\");\n" +
		"//! ```\n" +
		"function dummy() {}\n"

	customPath := filepath.Join(t.TempDir(), "custom_doc.tmznr")
	mustWriteTestFile(t, customPath, customDocSrc)

	var stdout, stderr bytes.Buffer

	opts := defaultTestRunOpts(customPath, &stdout, &stderr)
	opts.DocOnly = true
	opts.Loader = sema.NewMemoryLoader(map[string]string{
		"custom_helper": "public function magic(): Int64 { return 77i64; }\n",
	})

	summary, err := testrunner.RunTests(opts)
	if err != nil || summary.Passed != 1 || summary.Failed != 0 {
		t.Fatalf("doctest with custom loader failed: err=%v summary=%+v stderr=%s", err, summary, stderr.String())
	}

	// 2. Fallback to NewFSLoader when opts.Loader == nil (imports sibling file on disk).
	fsDir := t.TempDir()
	mustWriteTestFile(t, filepath.Join(fsDir, "fs_helper.tmznr"), "public function seven(): Int64 { return 7i64; }\n")

	fsDocSrc := "//! Sibling FS doctest.\n" +
		"//! ```tmznr\n" +
		"//! import fs_helper;\n" +
		"//! import std.testing;\n" +
		"//! testing.expect_eq_i64(actual: fs_helper.seven(), expected: 7i64, message: \"seven\");\n" +
		"//! ```\n" +
		"function unused_stub() {}\n"

	fsDocPath := filepath.Join(fsDir, "fs_doc.tmznr")
	mustWriteTestFile(t, fsDocPath, fsDocSrc)

	fsOpts := defaultTestRunOpts(fsDocPath, &stdout, &stderr)
	fsOpts.DocOnly = true

	fsSummary, fsErr := testrunner.RunTests(fsOpts)
	if fsErr != nil || fsSummary.Passed != 1 || fsSummary.Failed != 0 {
		t.Fatalf("doctest with FS loader fallback failed: err=%v summary=%+v stderr=%s", fsErr, fsSummary, stderr.String())
	}
}

func TestTestContextValidationAndStrictMode(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	verifyByValueTestContextRejected(t, dir)
	verifyStrictTestContextPolicy(t, dir)
	verifyPointerTestContextLeakDetection(t, dir)
}

func verifyByValueTestContextRejected(t *testing.T, dir string) {
	t.Helper()

	valSrc := "import std.testing;\n@test\nfunction test_by_val(tc: testing.TestContext) { _ = tc; }\n"
	valPath := filepath.Join(dir, "val_test.tmznr")
	mustWriteTestFile(t, valPath, valSrc)

	var stdout, stderr bytes.Buffer

	_, err := testrunner.RunTests(defaultTestRunOpts(valPath, &stdout, &stderr))
	if !errors.Is(err, testrunner.ErrInvalidTestSignature) {
		t.Fatalf("expected ErrInvalidTestSignature for by-value TestContext, got: %v", err)
	}
}

func verifyStrictTestContextPolicy(t *testing.T, dir string) {
	t.Helper()

	paramlessSrc := "import std.testing;\n@test\nfunction test_legacy() {\n" +
		"    testing.expect_true(cond: true, message: \"ok\");\n}\n"
	paramlessPath := filepath.Join(dir, "legacy_test.tmznr")
	mustWriteTestFile(t, paramlessPath, paramlessSrc)

	var stdout, stderr bytes.Buffer

	legacyOpts := defaultTestRunOpts(paramlessPath, &stdout, &stderr)

	summary, legacyErr := testrunner.RunTests(legacyOpts)
	if legacyErr != nil || summary.Passed != 1 {
		t.Fatalf("parameterless test should pass by default: err=%v summary=%+v", legacyErr, summary)
	}

	legacyOpts.StrictTestContext = true

	_, strictErr := testrunner.RunTests(legacyOpts)
	if !errors.Is(strictErr, testrunner.ErrInvalidTestSignature) {
		t.Fatalf("expected ErrInvalidTestSignature under StrictTestContext, got: %v", strictErr)
	}
}

func verifyPointerTestContextLeakDetection(t *testing.T, dir string) {
	t.Helper()

	ptrSrc := "import builtin;\nimport std.testing;\n" +
		"@test\nfunction test_ptr_ok(tc: *testing.TestContext) {\n" +
		"    const alloc = tc.allocator();\n" +
		"    const res = alloc.alloc_zeroed<UInt64>(count: 2usize);\n" +
		"    switch (res) {\n" +
		"        case Result.Ok(value: s): { alloc.free<UInt64>(slice: s); }\n" +
		"        case Result.Err(error: _): { builtin.trap(message: \"oom\"); }\n" +
		"    }\n}\n" +
		"@test\nfunction test_ptr_leak(tc: *testing.TestContext) {\n" +
		"    const alloc = tc.allocator();\n" +
		"    _ = alloc.alloc_zeroed<UInt64>(count: 2usize);\n" +
		"}\n"

	ptrPath := filepath.Join(dir, "ptr_test.tmznr")
	mustWriteTestFile(t, ptrPath, ptrSrc)

	var stdout, stderr bytes.Buffer

	ptrOpts := defaultTestRunOpts(ptrPath, &stdout, &stderr)
	ptrOpts.StrictTestContext = true

	ptrSummary, ptrErr := testrunner.RunTests(ptrOpts)
	if ptrErr != nil || ptrSummary.Passed != 1 || ptrSummary.Failed != 1 {
		t.Fatalf("strict pointer TestContext expected 1 pass + 1 leak fail: err=%v summary=%+v", ptrErr, ptrSummary)
	}
}

func TestRunTestsSeedDeterministicOrder(t *testing.T) {
	t.Parallel()

	src := "import std.testing;\n" +
		"@test\nfunction test_a(tc: *testing.TestContext) { _ = tc; }\n" +
		"@test\nfunction test_b(tc: *testing.TestContext) { _ = tc; }\n" +
		"@test\nfunction test_c(tc: *testing.TestContext) { _ = tc; }\n" +
		"@test\nfunction test_d(tc: *testing.TestContext) { _ = tc; }\n" +
		"@test\nfunction test_e(tc: *testing.TestContext) { _ = tc; }\n" +
		"@test\nfunction test_f(tc: *testing.TestContext) { _ = tc; }\n"

	path := filepath.Join(t.TempDir(), "order_test.tmznr")
	mustWriteTestFile(t, path, src)

	compiler := driver.NewCompiler()
	defaultOrder := collectSeededTestOrder(t, path, compiler, 0)
	wantDefault := []string{
		"order_test::test_a", "order_test::test_b", "order_test::test_c",
		"order_test::test_d", "order_test::test_e", "order_test::test_f",
	}

	if !slices.Equal(defaultOrder, wantDefault) {
		t.Fatalf("seed=0 order = %v, want %v", defaultOrder, wantDefault)
	}

	seed1RunA := collectSeededTestOrder(t, path, compiler, 12345)
	seed1RunB := collectSeededTestOrder(t, path, compiler, 12345)

	if !slices.Equal(seed1RunA, seed1RunB) {
		t.Fatalf("same seed produced non-deterministic orders: %v vs %v", seed1RunA, seed1RunB)
	}

	seed2Run := collectSeededTestOrder(t, path, compiler, 98765)
	if slices.Equal(seed1RunA, seed2Run) {
		t.Fatalf("distinct seeds produced identical order: %v", seed1RunA)
	}
}

func collectSeededTestOrder(t *testing.T, path string, compiler *driver.Compiler, seed uint64) []string {
	t.Helper()

	var stdout, stderr bytes.Buffer

	opts := defaultTestRunOpts(path, &stdout, &stderr)
	opts.Seed = seed
	opts.Compiler = compiler
	opts.StrictTestContext = true

	summary, err := testrunner.RunTests(opts)
	if err != nil || summary.Passed != 6 {
		t.Fatalf("RunTests(seed=%d) failed: err=%v summary=%+v", seed, err, summary)
	}

	names := make([]string, 0, len(summary.Results))
	for _, res := range summary.Results {
		names = append(names, res.Name)
	}

	return names
}

type timestampedEvent struct {
	when time.Time
	text string
}

type streamingRecorder struct {
	mu     sync.Mutex
	events []timestampedEvent
	buf    bytes.Buffer
}

func (rec *streamingRecorder) Write(data []byte) (int, error) {
	rec.mu.Lock()
	defer rec.mu.Unlock()

	rec.events = append(rec.events, timestampedEvent{
		when: time.Now(),
		text: string(data),
	})

	written, err := rec.buf.Write(data)
	if err != nil {
		return written, fmt.Errorf("record stream write: %w", err)
	}

	return written, nil
}

func (rec *streamingRecorder) eventTime(substr string) time.Time {
	rec.mu.Lock()
	defer rec.mu.Unlock()

	for _, event := range rec.events {
		if strings.Contains(event.text, substr) {
			return event.when
		}
	}

	return time.Time{}
}

func TestRealTimeHumanProgressStreaming(t *testing.T) {
	t.Parallel()

	src := "import std.testing;\nimport std.time;\n" +
		"@test\nfunction test_fast(tc: *testing.TestContext) { _ = tc; }\n" +
		"@test\nfunction test_slow(tc: *testing.TestContext) {\n" +
		"    _ = tc;\n" +
		"    time.sleep(dur: time.Duration.from_millis(millis: 150u64));\n" +
		"}\n"

	path := filepath.Join(t.TempDir(), "stream_test.tmznr")
	mustWriteTestFile(t, path, src)

	rec := &streamingRecorder{mu: sync.Mutex{}, events: nil, buf: bytes.Buffer{}}

	var stderr bytes.Buffer

	opts := defaultTestRunOpts(path, nil, &stderr)
	opts.Stdout = rec
	opts.Format = testrunner.FormatHuman
	opts.StrictTestContext = true

	summary, err := testrunner.RunTests(opts)
	if err != nil || summary.Passed != 2 || summary.Failed != 0 {
		t.Fatalf("RunTests failed: err=%v summary=%+v stderr=%s", err, summary, stderr.String())
	}

	fastTime := rec.eventTime("stream_test::test_fast")
	slowTime := rec.eventTime("stream_test::test_slow")

	if fastTime.IsZero() || slowTime.IsZero() {
		t.Fatalf("missing streamed progress lines in output:\n%s", rec.buf.String())
	}

	if slowTime.Sub(fastTime) < 50*time.Millisecond {
		t.Fatalf("expected fast test to stream before slow test finished; delta=%s\nout:\n%s",
			slowTime.Sub(fastTime), rec.buf.String())
	}

	if strings.Count(rec.buf.String(), "[PASS]") != 2 {
		t.Fatalf("expected exactly 2 [PASS] lines (no duplicates), got:\n%s", rec.buf.String())
	}
}
