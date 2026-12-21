package testrunner_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/testrunner"
)

func TestBenchmarkInProcessCalibrationAndFixedIters(t *testing.T) {
	t.Parallel()

	src := "function work(): Int64 {\n" +
		"    var acc = 0i64;\n" +
		"    var i = 0i64;\n" +
		"    for (i < 64i64) {\n" +
		"        acc = acc + i * 3i64;\n" +
		"        i++;\n" +
		"    }\n" +
		"    return acc;\n" +
		"}\n\n" +
		"@bench\n" +
		"function bench_work() {\n" +
		"    _ = work();\n" +
		"}\n"

	path := filepath.Join(t.TempDir(), "perf_bench.tmznr")
	mustWriteTestFile(t, path, src)

	compiler := driver.NewCompiler()
	verifyAutoCalibratedBench(t, path, compiler)
	verifyFixedItersBenchJSON(t, path, compiler)
}

func verifyAutoCalibratedBench(t *testing.T, path string, compiler *driver.Compiler) {
	t.Helper()

	var autoOut, autoErr bytes.Buffer

	autoOpts := defaultTestRunOpts(path, &autoOut, &autoErr)
	autoOpts.BenchIters = 0
	autoOpts.Compiler = compiler

	autoRes, err := testrunner.RunBenchmarks(autoOpts)
	if err != nil {
		t.Fatalf("auto-calibrated RunBenchmarks failed: %v\nstderr:\n%s", err, autoErr.String())
	}

	if len(autoRes) != 1 || autoRes[0].Iters < 100 {
		t.Fatalf("expected 1 calibrated bench with iters >= 100, got %+v", autoRes)
	}

	if autoRes[0].NsPerOp > 50_000 {
		t.Fatalf("expected in-process ns/op (< 50000), got %.1f ns/op", autoRes[0].NsPerOp)
	}
}

func verifyFixedItersBenchJSON(t *testing.T, path string, compiler *driver.Compiler) {
	t.Helper()

	var fixedOut, fixedErr bytes.Buffer

	fixedOpts := defaultTestRunOpts(path, &fixedOut, &fixedErr)
	fixedOpts.BenchIters = 25
	fixedOpts.Format = testrunner.FormatJSON
	fixedOpts.Compiler = compiler

	fixedRes, err := testrunner.RunBenchmarks(fixedOpts)
	if err != nil || len(fixedRes) != 1 || fixedRes[0].Iters != 25 {
		t.Fatalf("fixed RunBenchmarks failed: err=%v res=%+v", err, fixedRes)
	}

	if !strings.Contains(fixedOut.String(), `"schema_version": 1`) || !strings.Contains(fixedOut.String(), `"ns_per_op"`) {
		t.Fatalf("bench JSON missing expected fields:\n%s", fixedOut.String())
	}
}

func TestFuzzCoverageFeedbackCorpusAndCrashMinimization(t *testing.T) {
	t.Parallel()

	src := "import builtin;\n\n" +
		"@fuzz\n" +
		"function fuzz_guided_magic(data: []const Byte) {\n" +
		"    if (len(value: data) >= 1usize && data[0usize] == 84u8) {\n" +
		"        if (len(value: data) >= 2usize && data[1usize] == 77u8) {\n" +
		"            if (len(value: data) >= 3usize && data[2usize] == 90u8) {\n" +
		"                builtin.trap(message: \"found TMZ\");\n" +
		"            }\n" +
		"        }\n" +
		"    }\n" +
		"}\n"

	dir := t.TempDir()
	path := filepath.Join(dir, "guided_fuzz.tmznr")
	mustWriteTestFile(t, path, src)

	var stdout, stderr bytes.Buffer

	opts := defaultTestRunOpts(path, &stdout, &stderr)
	opts.Seed = 7
	opts.FuzzIters = 4000

	reports, err := testrunner.RunFuzz(opts)
	if err != nil || len(reports) != 1 {
		t.Fatalf("RunFuzz failed: err=%v reports=%+v\nstderr:\n%s", err, reports, stderr.String())
	}

	verifyGuidedFuzzReport(t, dir, reports[0], stdout.String())
}

func verifyGuidedFuzzReport(t *testing.T, dir string, rep testrunner.FuzzReport, stdoutText string) {
	t.Helper()

	if rep.EdgesCovered < 3 || rep.CorpusSize <= 5 {
		t.Fatalf("expected >=3 edges and corpus growth (>5), got report=%+v", rep)
	}

	if rep.CrashPath == "" {
		t.Fatalf("expected fuzzer to discover TMZ crash, got report=%+v\nout:\n%s", rep, stdoutText)
	}

	crashBytes, readErr := os.ReadFile(rep.CrashPath)
	if readErr != nil {
		t.Fatalf("read minimized crash file %q: %v", rep.CrashPath, readErr)
	}

	if string(crashBytes) != "TMZ" {
		t.Fatalf("expected crash to be minimized to %q, got %q (%x)", "TMZ", string(crashBytes), crashBytes)
	}

	assertHasPersistedCorpusFile(t, filepath.Join(dir, "testdata", "fuzz", "fuzz_guided_magic"))
}

func assertHasPersistedCorpusFile(t *testing.T, corpusDir string) {
	t.Helper()

	entries, dirErr := os.ReadDir(corpusDir)
	if dirErr != nil {
		t.Fatalf("read persisted corpus dir: %v", dirErr)
	}

	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "corpus-") {
			return
		}
	}

	t.Fatalf("expected persisted corpus-* file in %q, entries=%v", corpusDir, entries)
}

func TestFuzzSeedCorpusDeduplicationAndCoverageGrowth(t *testing.T) {
	t.Parallel()

	src := "@fuzz\n" +
		"function fuzz_branches(data: []const Byte) {\n" +
		"    if (len(value: data) > 0usize) {\n" +
		"        if (data[0usize] == 90u8) {\n" +
		"            _ = data[0usize];\n" +
		"        } else if (data[0usize] == 89u8) {\n" +
		"            _ = data[0usize];\n" +
		"        }\n" +
		"    }\n" +
		"}\n"

	dir := t.TempDir()
	path := filepath.Join(dir, "cov_fuzz.tmznr")
	mustWriteTestFile(t, path, src)

	corpusDir := filepath.Join(dir, "testdata", "fuzz", "fuzz_branches")

	mkErr := os.MkdirAll(corpusDir, 0o750)
	if mkErr != nil {
		t.Fatalf("mkdir corpus dir: %v", mkErr)
	}

	mustWriteTestFile(t, filepath.Join(corpusDir, "seed_a"), "duplicate-seed")
	mustWriteTestFile(t, filepath.Join(corpusDir, "seed_b"), "duplicate-seed")

	var stdout, stderr bytes.Buffer

	opts := defaultTestRunOpts(path, &stdout, &stderr)
	opts.Seed = 99
	opts.FuzzIters = 256

	reports, err := testrunner.RunFuzz(opts)
	if err != nil || len(reports) != 1 || reports[0].CrashPath != "" || reports[0].Executions != 256 {
		t.Fatalf("unexpected non-crashing fuzz report: err=%v reports=%+v", err, reports)
	}

	if reports[0].CorpusSize < 6 || reports[0].EdgesCovered == 0 {
		t.Fatalf("expected deduplicated corpus >= 6 and edges > 0, got %+v", reports[0])
	}
}

func TestFuzzPerInputTimeout(t *testing.T) {
	t.Parallel()

	src := "@fuzz\n" +
		"function fuzz_hang_on_a(data: []const Byte) {\n" +
		"    if (len(value: data) > 0usize && data[0usize] == 65u8) {\n" +
		"        var spin = 0u64;\n" +
		"        for (true) {\n" +
		"            spin = spin.wrapping_add(other: 1u64);\n" +
		"            if (spin == 0xffffffffffffffffu64) { break; }\n" +
		"        }\n" +
		"    }\n" +
		"}\n"

	path := filepath.Join(t.TempDir(), "hang_fuzz.tmznr")
	mustWriteTestFile(t, path, src)

	var stdout, stderr bytes.Buffer

	opts := defaultTestRunOpts(path, &stdout, &stderr)
	opts.Timeout = 150 * time.Millisecond
	opts.FuzzIters = 16

	start := time.Now()
	reports, err := testrunner.RunFuzz(opts)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("RunFuzz timeout case returned error: %v", err)
	}

	if len(reports) != 1 || reports[0].CrashPath == "" || !strings.Contains(reports[0].CrashError, "timed out") {
		t.Fatalf("expected timeout crash report, got %+v", reports)
	}

	if elapsed > 5*time.Second {
		t.Fatalf("per-input timeout took too long: %s", elapsed)
	}
}

func TestMinimizeCrashDeltaDebugging(t *testing.T) {
	t.Parallel()

	noisy := []byte("zzzzzzBUGyyyyyyyyyy")

	minSub := testrunner.MinimizeCrash(noisy, func(cand []byte) bool {
		return bytes.Contains(cand, []byte("BUG"))
	})
	if string(minSub) != "BUG" {
		t.Fatalf("MinimizeCrash(substring) = %q, want %q", string(minSub), "BUG")
	}

	posInput := []byte{0xff, 'X', 0xee, 0xdd, 0xcc}

	minPos := testrunner.MinimizeCrash(posInput, func(cand []byte) bool {
		return len(cand) >= 3 && cand[1] == 'X'
	})
	if !bytes.Equal(minPos, []byte{0x00, 'X', 0x00}) {
		t.Fatalf("MinimizeCrash(positional) = %x, want 005800", minPos)
	}

	minEmpty := testrunner.MinimizeCrash([]byte("anything"), func(_ []byte) bool {
		return true
	})
	if len(minEmpty) != 0 {
		t.Fatalf("MinimizeCrash(always) = %q, want empty", string(minEmpty))
	}
}
