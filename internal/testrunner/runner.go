package testrunner

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/executil"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/sema"
)

const (
	testSchemaVersion  = 1
	defaultTestTimeout = 30 * time.Second
	millisPerSecond    = 1000.0
	docTestSeedMix     = uint64(0x6c62272e07bb0142)
	minShuffleLen      = 2
)

// OutputFormat selects human, JSON, or JUnit XML reporting.
type OutputFormat uint8

const (
	// FormatHuman prints real-time human progress and summary.
	FormatHuman OutputFormat = iota
	// FormatJSON emits structured JSON with `schema_version: 1`.
	FormatJSON
	// FormatJUnit emits JUnit XML for CI integration.
	FormatJUnit
)

// ErrInvalidFormat indicates an unrecognized --format flag value.
var ErrInvalidFormat = errors.New("invalid test output format (expected human, json, or junit)")

// ParseOutputFormat parses a CLI --format flag.
func ParseOutputFormat(raw string) (OutputFormat, error) {
	switch raw {
	case "", "human":
		return FormatHuman, nil
	case "json":
		return FormatJSON, nil
	case "junit":
		return FormatJUnit, nil
	default:
		return FormatHuman, ErrInvalidFormat
	}
}

// TestStatus describes the outcome of a single test case.
type TestStatus string

const (
	// StatusPassed indicates the test succeeded.
	StatusPassed TestStatus = "passed"
	// StatusFailed indicates the test failed or trapped unexpectedly.
	StatusFailed TestStatus = "failed"
	// StatusSkipped indicates the test was skipped or ignored.
	StatusSkipped TestStatus = "skipped"
)

// TestResult holds the result of a single isolated test execution.
type TestResult struct {
	Name       string
	Status     TestStatus
	DurationMs int64
	Message    string
}

// RunOptions configures `temzunari test`, `temzunari bench`, and `temzunari fuzz`.
type RunOptions struct {
	TargetPath string
	Filter     string
	Mode       mir.BuildMode
	Timeout    time.Duration
	Seed       uint64
	Format     OutputFormat
	DocOnly    bool
	IncludeDoc bool
	Loader     sema.ModuleSourceFunc
	Stdout     io.Writer
	Stderr     io.Writer
	FuzzIters  int
	BenchIters int
	Compiler   *driver.Compiler
	// StrictTestContext enforces ADR-11 by requiring every `@test` and `@expect_trap`
	// function to accept a `*testing.TestContext` pointer parameter. When false
	// (the default), parameterless `@test` functions remain accepted for compatibility
	// with existing templates, while by-value `TestContext` parameters are always rejected.
	StrictTestContext bool
}

// SuiteSummary aggregates test execution results.
type SuiteSummary struct {
	Passed  int
	Failed  int
	Skipped int
	Results []TestResult
}

// RunTests discovers and runs `@test` / `@expect_trap` functions (Process-Per-Test parallel
// isolation) and DocTests, streaming real-time progress for human output and writing
// the final summary in opts.Format.
func RunTests(opts RunOptions) (SuiteSummary, error) {
	opts = normalizeRunOptions(opts)

	files, err := DiscoverFiles(opts.TargetPath)
	if err != nil {
		return SuiteSummary{}, err
	}

	workDir, err := os.MkdirTemp("", "tmznr-test-*")
	if err != nil {
		return SuiteSummary{}, fmt.Errorf("create test temp dir: %w", err)
	}

	summary, runErr := runTestsInWorkDir(files, workDir, opts)
	rmErr := os.RemoveAll(workDir)

	if runErr != nil {
		return summary, runErr
	}

	if rmErr != nil {
		return summary, fmt.Errorf("remove test temp dir %q: %w", workDir, rmErr)
	}

	return summary, nil
}

func runTestsInWorkDir(files []string, workDir string, opts RunOptions) (SuiteSummary, error) {
	var progress *humanProgressWriter
	if opts.Format == FormatHuman && opts.Stdout != nil {
		progress = newHumanProgressWriter(opts.Stdout)
	}

	allResults, err := collectTestResults(opts.Compiler, workDir, files, opts, progress)
	if err != nil {
		return SuiteSummary{}, err
	}

	summary := summarizeResults(allResults)

	if progress != nil {
		streamErr := progress.err()
		if streamErr != nil {
			return summary, streamErr
		}
	}

	writeErr := writeTestSummary(opts.Stdout, opts.Format, summary, progress != nil)
	if writeErr != nil {
		return summary, writeErr
	}

	return summary, nil
}

func normalizeRunOptions(opts RunOptions) RunOptions {
	if opts.Timeout <= 0 {
		opts.Timeout = defaultTestTimeout
	}

	if opts.Compiler == nil {
		opts.Compiler = driver.NewCompiler()
	}

	return opts
}

type humanProgressWriter struct {
	mu       sync.Mutex
	writer   io.Writer
	firstErr error
}

func newHumanProgressWriter(writer io.Writer) *humanProgressWriter {
	return &humanProgressWriter{
		mu:       sync.Mutex{},
		writer:   writer,
		firstErr: nil,
	}
}

func (hpw *humanProgressWriter) emitResult(res TestResult) {
	if hpw == nil {
		return
	}

	hpw.mu.Lock()
	defer hpw.mu.Unlock()

	if hpw.firstErr != nil {
		return
	}

	hpw.firstErr = writeHumanTestRow(hpw.writer, res)
}

func (hpw *humanProgressWriter) err() error {
	hpw.mu.Lock()
	defer hpw.mu.Unlock()

	return hpw.firstErr
}

func collectTestResults(
	compiler *driver.Compiler,
	workDir string,
	files []string,
	opts RunOptions,
	progress *humanProgressWriter,
) ([]TestResult, error) {
	var allResults []TestResult

	if !opts.DocOnly {
		unitResults, unitErr := runUnitTestsAcrossFiles(compiler, workDir, files, opts, progress)
		if unitErr != nil {
			return nil, unitErr
		}

		allResults = append(allResults, unitResults...)
	}

	if opts.IncludeDoc || opts.DocOnly {
		docResults, docErr := runDocTestsAcrossFiles(compiler, workDir, files, opts, progress)
		if docErr != nil {
			return nil, docErr
		}

		allResults = append(allResults, docResults...)
	}

	return allResults, nil
}

func readRunnerFile(filePath string) ([]byte, error) {
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open dir %q: %w", dir, err)
	}

	data, readErr := root.ReadFile(base)
	closeErr := root.Close()

	if readErr != nil {
		return nil, fmt.Errorf("read %q: %w", filePath, readErr)
	}

	if closeErr != nil {
		return nil, fmt.Errorf("close dir %q: %w", dir, closeErr)
	}

	return data, nil
}

func runHarnessBinary(ctx context.Context, binPath string, stdin io.Reader) ([]byte, []byte, error) {
	var (
		stdout bytes.Buffer
		stderr bytes.Buffer
	)

	cmd, startErr := executil.Start(ctx, func() *exec.Cmd {
		stdout.Reset()
		stderr.Reset()

		next := new(exec.Cmd)
		next.Path = binPath
		next.Args = []string{binPath}
		next.Stdin = stdin
		next.Stdout = &stdout
		next.Stderr = &stderr

		return next
	})
	if startErr != nil {
		return nil, nil, fmt.Errorf("start %q: %w", binPath, startErr)
	}

	waitCh := make(chan error, 1)

	go func() {
		waitCh <- cmd.Wait()
	}()

	select {
	case waitErr := <-waitCh:
		return stdout.Bytes(), stderr.Bytes(), waitErr
	case <-ctx.Done():
		killErr := cmd.Process.Kill()
		waitErr := <-waitCh

		if killErr != nil && !errors.Is(killErr, os.ErrProcessDone) {
			return stdout.Bytes(), stderr.Bytes(), fmt.Errorf("process timeout (kill failed: %w): %w", killErr, ctx.Err())
		}

		if waitErr != nil && ctx.Err() == nil {
			return stdout.Bytes(), stderr.Bytes(), waitErr
		}

		return stdout.Bytes(), stderr.Bytes(), fmt.Errorf("process timeout: %w", ctx.Err())
	}
}

type scheduledUnitTest struct {
	binPath    string
	harnessIdx int
	item       DiscoveredItem
}

func runUnitTestsAcrossFiles(
	compiler *driver.Compiler,
	workDir string,
	files []string,
	opts RunOptions,
	progress *humanProgressWriter,
) ([]TestResult, error) {
	var scheduled []scheduledUnitTest

	for fileIdx, filePath := range files {
		fileScheduled, err := prepareFileUnitTests(compiler, workDir, fileIdx, filePath, opts)
		if err != nil {
			return nil, err
		}

		scheduled = append(scheduled, fileScheduled...)
	}

	if len(scheduled) == 0 {
		return nil, nil
	}

	if opts.Seed != 0 {
		shuffleSliceDeterministic(scheduled, opts.Seed)
	}

	return executeScheduledTestsParallel(scheduled, opts.Timeout, progress), nil
}

func prepareFileUnitTests(
	compiler *driver.Compiler,
	workDir string,
	fileIdx int,
	filePath string,
	opts RunOptions,
) ([]scheduledUnitTest, error) {
	raw, err := readRunnerFile(filePath)
	if err != nil {
		return nil, err
	}

	discovered, err := DiscoverItems(filePath, string(raw))
	if err != nil {
		return nil, err
	}

	tests := filterItems(discovered, KindTest, opts.Filter)
	if len(tests) == 0 {
		return nil, nil
	}

	for _, item := range tests {
		valErr := ValidateTestItem(item, opts.StrictTestContext)
		if valErr != nil {
			return nil, valErr
		}
	}

	binPath, err := compileTestHarnessBinary(compiler, workDir, fileIdx, filePath, string(raw), tests, opts)
	if err != nil {
		return nil, err
	}

	scheduled := make([]scheduledUnitTest, 0, len(tests))

	for idx, item := range tests {
		scheduled = append(scheduled, scheduledUnitTest{
			binPath:    binPath,
			harnessIdx: idx,
			item:       item,
		})
	}

	return scheduled, nil
}

func shuffleSliceDeterministic[T any](items []T, seed uint64) {
	if len(items) < minShuffleLen {
		return
	}

	rng := &fuzzRNG{state: seed ^ fuzzSeedMix}

	for idx := len(items) - 1; idx > 0; idx-- {
		swapIdx := rng.intN(idx + 1)
		items[idx], items[swapIdx] = items[swapIdx], items[idx]
	}
}

func runDocTestsAcrossFiles(
	compiler *driver.Compiler,
	workDir string,
	files []string,
	opts RunOptions,
	progress *humanProgressWriter,
) ([]TestResult, error) {
	var cases []DocTestCase

	for _, filePath := range files {
		raw, err := readRunnerFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("read %q for doctests: %w", filePath, err)
		}

		extracted := ExtractDocTests(filePath, string(raw))
		for _, tc := range extracted {
			if opts.Filter != "" && !strings.Contains(tc.Name, opts.Filter) {
				continue
			}

			cases = append(cases, tc)
		}
	}

	if opts.Seed != 0 {
		shuffleSliceDeterministic(cases, opts.Seed^docTestSeedMix)
	}

	results := make([]TestResult, 0, len(cases))

	for _, tc := range cases {
		res := runDocTestCase(compiler, workDir, tc, opts.Loader, opts.Timeout)
		progress.emitResult(res)
		results = append(results, res)
	}

	return results, nil
}

func filterItems(items []DiscoveredItem, kind ItemKind, filter string) []DiscoveredItem {
	var out []DiscoveredItem

	for _, item := range items {
		if item.Kind != kind {
			continue
		}

		if filter != "" && !strings.Contains(item.DisplayName, filter) && !strings.Contains(item.Name, filter) {
			continue
		}

		out = append(out, item)
	}

	return out
}

func compileTestHarnessBinary(
	compiler *driver.Compiler,
	workDir string,
	fileIdx int,
	filePath string,
	content string,
	tests []DiscoveredItem,
	opts RunOptions,
) (string, error) {
	stripped := StripMainFunction(filePath, content)
	harnessSrc := synthesizeTestHarness(stripped, tests)
	binPath := filepath.Join(workDir, fmt.Sprintf("testbin_%d", fileIdx))

	loader := opts.Loader
	if loader == nil {
		loader = sema.NewFSLoader(filepath.Dir(filePath))
	}

	compOpts := driver.DefaultCompileOptions(nil, opts.Stderr)
	compOpts.OutputPath = binPath
	compOpts.Mode = opts.Mode
	compOpts.AllowUnused = true
	compOpts.TestMode = true

	compErr := compiler.CompileSource(filePath, harnessSrc, loader, compOpts)
	if compErr != nil {
		return "", fmt.Errorf("compile test harness for %q: %w", filePath, compErr)
	}

	return binPath, nil
}

func synthesizeTestHarness(userSrc string, tests []DiscoveredItem) string {
	shebang, body := SplitShebang(userSrc)

	var builder strings.Builder

	builder.WriteString(shebang)
	builder.WriteString("import std.os as __tmznr_test_os;\n")
	builder.WriteString("import std.heap as __tmznr_test_heap;\n")
	builder.WriteString("import std.testing as __tmznr_test_testing;\n")
	builder.WriteString("import std.result as __tmznr_test_result;\n")
	builder.WriteString(body)
	builder.WriteString("\n\nfunction __tmznr_read_id(): Int64 {\n")
	builder.WriteString("    var buf: [32usize]Byte;\n")
	builder.WriteString("    const res = __tmznr_test_os.read(fd: 0u32, buf: buf[0usize:32usize]);\n")
	builder.WriteString("    var n = 0usize;\n")
	builder.WriteString("    switch (res) {\n")
	builder.WriteString("        case __tmznr_test_result.Result.Ok(value: got): { n = got; }\n")
	builder.WriteString("        case __tmznr_test_result.Result.Err(error: _): { return -1i64; }\n")
	builder.WriteString("    }\n")
	builder.WriteString("    var acc = 0i64;\n")
	builder.WriteString("    var idx = 0usize;\n")
	builder.WriteString("    for (idx < n) {\n")
	builder.WriteString("        const ch = buf[idx];\n")
	builder.WriteString("        if (ch < 48u8 || ch > 57u8) { break; }\n")
	builder.WriteString("        acc = acc * 10i64 + Int64(value: ch - 48u8);\n")
	builder.WriteString("        idx++;\n")
	builder.WriteString("    }\n")
	builder.WriteString("    return acc;\n")
	builder.WriteString("}\n\n")
	builder.WriteString("function main() {\n")
	builder.WriteString("    const test_id = __tmznr_read_id();\n")

	for idx, item := range tests {
		fmt.Fprintf(&builder, "    if (test_id == %di64) {\n", idx)

		if item.TakesCtxPtr {
			builder.WriteString("        var __pa = __tmznr_test_heap.PageAllocator.init();\n")
			builder.WriteString("        var __ctx = __tmznr_test_testing.TestContext.init(backing: __pa.allocator());\n")
			fmt.Fprintf(&builder, "        %s(%s: &__ctx);\n", item.Name, item.ParamName)
			builder.WriteString("        __ctx.finish();\n")
		} else {
			fmt.Fprintf(&builder, "        %s();\n", item.Name)
		}

		builder.WriteString("        return;\n")
		builder.WriteString("    }\n")
	}

	builder.WriteString("}\n")

	return builder.String()
}

func executeScheduledTestsParallel(
	scheduled []scheduledUnitTest,
	timeout time.Duration,
	progress *humanProgressWriter,
) []TestResult {
	results := make([]TestResult, len(scheduled))
	workers := min(max(runtime.GOMAXPROCS(0), 1), len(scheduled))

	jobs := make(chan int, len(scheduled))
	for slot := range scheduled {
		jobs <- slot
	}

	close(jobs)

	var waitGroup sync.WaitGroup

	waitGroup.Add(workers)

	for range workers {
		go func() {
			defer waitGroup.Done()

			for slot := range jobs {
				entry := scheduled[slot]
				res := runIsolatedTestProcess(entry.binPath, entry.harnessIdx, entry.item, timeout)
				results[slot] = res
				progress.emitResult(res)
			}
		}()
	}

	waitGroup.Wait()

	return results
}

func runIsolatedTestProcess(
	binPath string,
	idx int,
	item DiscoveredItem,
	timeout time.Duration,
) TestResult {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)

	defer cancel()

	stdoutBytes, stderrBytes, err := runHarnessBinary(ctx, binPath, strings.NewReader(strconv.Itoa(idx)+"\n"))
	elapsedMs := time.Since(start).Milliseconds()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return TestResult{
			Name:       item.DisplayName,
			Status:     StatusFailed,
			DurationMs: elapsedMs,
			Message:    fmt.Sprintf("timed out after %s", timeout),
		}
	}

	return classifyTestProcessOutcome(item, string(stdoutBytes), string(stderrBytes), err, elapsedMs)
}

func classifyTestProcessOutcome(
	item DiscoveredItem,
	stdoutText string,
	stderrText string,
	runErr error,
	elapsedMs int64,
) TestResult {
	if item.ExpectTrap {
		return classifyExpectedTrapOutcome(item, stdoutText, stderrText, runErr, elapsedMs)
	}

	if runErr != nil {
		msg := strings.TrimSpace(stderrText)
		if msg == "" {
			msg = runErr.Error()
		}

		return TestResult{Name: item.DisplayName, Status: StatusFailed, DurationMs: elapsedMs, Message: msg}
	}

	return TestResult{Name: item.DisplayName, Status: StatusPassed, DurationMs: elapsedMs, Message: ""}
}

func classifyExpectedTrapOutcome(
	item DiscoveredItem,
	stdoutText string,
	stderrText string,
	runErr error,
	elapsedMs int64,
) TestResult {
	if runErr == nil {
		return TestResult{
			Name:       item.DisplayName,
			Status:     StatusFailed,
			DurationMs: elapsedMs,
			Message:    "expected trap, but test exited cleanly with code 0",
		}
	}

	combined := stderrText + stdoutText
	if item.ExpectTrapMsg != "" && !strings.Contains(combined, item.ExpectTrapMsg) {
		return TestResult{
			Name:       item.DisplayName,
			Status:     StatusFailed,
			DurationMs: elapsedMs,
			Message:    fmt.Sprintf("trapped, but output %q did not contain expected %q", combined, item.ExpectTrapMsg),
		}
	}

	return TestResult{Name: item.DisplayName, Status: StatusPassed, DurationMs: elapsedMs, Message: ""}
}

func summarizeResults(results []TestResult) SuiteSummary {
	summary := SuiteSummary{Passed: 0, Failed: 0, Skipped: 0, Results: results}

	for _, res := range results {
		switch res.Status {
		case StatusPassed:
			summary.Passed++
		case StatusFailed:
			summary.Failed++
		case StatusSkipped:
			summary.Skipped++
		}
	}

	return summary
}

func writeTestSummary(writer io.Writer, format OutputFormat, summary SuiteSummary, alreadyStreamed bool) error {
	if writer == nil {
		return nil
	}

	switch format {
	case FormatJSON:
		return writeTestJSON(writer, summary)
	case FormatJUnit:
		return writeTestJUnit(writer, summary)
	case FormatHuman:
		return writeTestHuman(writer, summary, alreadyStreamed)
	default:
		return ErrInvalidFormat
	}
}

func writeHumanTestRow(writer io.Writer, res TestResult) error {
	tag := "PASS"

	switch res.Status {
	case StatusFailed:
		tag = "FAIL"
	case StatusSkipped:
		tag = "SKIP"
	case StatusPassed:
	}

	_, rowErr := fmt.Fprintf(writer, "  [%s] %s (%dms)\n", tag, res.Name, res.DurationMs)
	if rowErr != nil {
		return fmt.Errorf("write test result: %w", rowErr)
	}

	if res.Status == StatusFailed && res.Message != "" {
		_, msgErr := fmt.Fprintf(writer, "         %s\n", res.Message)
		if msgErr != nil {
			return fmt.Errorf("write failure message: %w", msgErr)
		}
	}

	return nil
}

func writeTestHuman(writer io.Writer, summary SuiteSummary, alreadyStreamed bool) error {
	if !alreadyStreamed {
		for _, res := range summary.Results {
			rowErr := writeHumanTestRow(writer, res)
			if rowErr != nil {
				return rowErr
			}
		}
	}

	_, err := fmt.Fprintf(writer, "\nSummary: %d passed, %d failed, %d skipped\n",
		summary.Passed, summary.Failed, summary.Skipped)
	if err != nil {
		return fmt.Errorf("write test summary: %w", err)
	}

	return nil
}

func writeTestJSON(writer io.Writer, summary SuiteSummary) error {
	rows := make([]map[string]any, 0, len(summary.Results))

	for _, res := range summary.Results {
		row := map[string]any{
			"name":        res.Name,
			"status":      string(res.Status),
			"duration_ms": res.DurationMs,
		}
		if res.Message != "" {
			row["message"] = res.Message
		}

		rows = append(rows, row)
	}

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "  ")

	err := enc.Encode(map[string]any{
		"schema_version": testSchemaVersion,
		"passed":         summary.Passed,
		"failed":         summary.Failed,
		"skipped":        summary.Skipped,
		"results":        rows,
	})
	if err != nil {
		return fmt.Errorf("encode test json: %w", err)
	}

	return nil
}

type junitTestSuites struct {
	XMLName xml.Name         `xml:"testsuites"`
	Suites  []junitTestSuite `xml:"testsuite"`
}

type junitTestSuite struct {
	Name     string          `xml:"name,attr"`
	Tests    int             `xml:"tests,attr"`
	Failures int             `xml:"failures,attr"`
	Skipped  int             `xml:"skipped,attr"`
	Cases    []junitTestCase `xml:"testcase"`
}

type junitTestCase struct {
	Name    string        `xml:"name,attr"`
	TimeSec string        `xml:"time,attr"`
	Failure *junitFailure `xml:"failure,omitempty"`
	Skipped *junitSkipped `xml:"skipped,omitempty"`
}

type junitFailure struct {
	Message string `xml:"message,attr"`
}

type junitSkipped struct{}

func writeTestJUnit(writer io.Writer, summary SuiteSummary) error {
	cases := make([]junitTestCase, 0, len(summary.Results))

	for _, res := range summary.Results {
		testCase := junitTestCase{
			Name:    res.Name,
			TimeSec: fmt.Sprintf("%.3f", float64(res.DurationMs)/millisPerSecond),
			Failure: nil,
			Skipped: nil,
		}

		switch res.Status {
		case StatusFailed:
			testCase.Failure = &junitFailure{Message: res.Message}
		case StatusSkipped:
			testCase.Skipped = &junitSkipped{}
		case StatusPassed:
		}

		cases = append(cases, testCase)
	}

	doc := junitTestSuites{
		XMLName: xml.Name{Space: "", Local: "testsuites"},
		Suites: []junitTestSuite{
			{
				Name:     "temzunari",
				Tests:    len(summary.Results),
				Failures: summary.Failed,
				Skipped:  summary.Skipped,
				Cases:    cases,
			},
		},
	}

	raw, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal junit xml: %w", err)
	}

	_, hdrErr := writer.Write([]byte(xml.Header))
	if hdrErr != nil {
		return fmt.Errorf("write junit header: %w", hdrErr)
	}

	_, bodyErr := writer.Write(append(raw, '\n'))
	if bodyErr != nil {
		return fmt.Errorf("write junit body: %w", bodyErr)
	}

	return nil
}
