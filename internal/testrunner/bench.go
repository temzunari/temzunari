package testrunner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/sema"
)

const (
	benchTargetNanos  = uint64(50_000_000)
	benchMaxAutoIters = uint64(100_000_000)
	benchMarkerPrefix = "__TMZNR_BENCH__ "
	benchOutputFields = 2
	benchDecimalBase  = 10
	benchBitSize64    = 64
)

// ErrBenchOutput indicates the synthesized benchmark harness did not emit a valid measurement line.
var ErrBenchOutput = errors.New("invalid benchmark harness output")

// BenchResult records one `benchstat`-compatible benchmark measurement.
type BenchResult struct {
	Name    string
	Iters   int
	NsPerOp float64
}

// RunBenchmarks compiles and executes `@bench` functions using an in-process calibrated timing loop
// backed by `std.os.clock_gettime(CLOCK_MONOTONIC)` and prints `benchstat`-compatible lines.
func RunBenchmarks(opts RunOptions) ([]BenchResult, error) {
	opts = normalizeRunOptions(opts)

	files, err := DiscoverFiles(opts.TargetPath)
	if err != nil {
		return nil, err
	}

	workDir, err := os.MkdirTemp("", "tmznr-bench-*")
	if err != nil {
		return nil, fmt.Errorf("create bench temp dir: %w", err)
	}

	results, runErr := runBenchmarksInWorkDir(files, workDir, opts)
	rmErr := os.RemoveAll(workDir)

	if runErr != nil {
		return results, runErr
	}

	if rmErr != nil {
		return results, fmt.Errorf("remove bench temp dir %q: %w", workDir, rmErr)
	}

	return results, nil
}

func runBenchmarksInWorkDir(files []string, workDir string, opts RunOptions) ([]BenchResult, error) {
	var results []BenchResult

	for fileIdx, filePath := range files {
		fileRes, fileErr := runFileBenchmarks(opts.Compiler, workDir, fileIdx, filePath, opts.BenchIters, opts)
		if fileErr != nil {
			return nil, fileErr
		}

		results = append(results, fileRes...)
	}

	writeErr := writeBenchOutput(opts.Stdout, opts.Format, results)
	if writeErr != nil {
		return results, writeErr
	}

	return results, nil
}

func runFileBenchmarks(
	compiler *driver.Compiler,
	workDir string,
	fileIdx int,
	filePath string,
	fixedIters int,
	opts RunOptions,
) ([]BenchResult, error) {
	raw, readErr := readRunnerFile(filePath)
	if readErr != nil {
		return nil, readErr
	}

	discovered, discErr := DiscoverItems(filePath, string(raw))
	if discErr != nil {
		return nil, discErr
	}

	benches := filterItems(discovered, KindBench, opts.Filter)
	if len(benches) == 0 {
		return nil, nil
	}

	binPath, compErr := compileBenchHarnessBinary(
		compiler, workDir, fileIdx, filePath, string(raw), benches, fixedIters, opts,
	)
	if compErr != nil {
		return nil, compErr
	}

	results := make([]BenchResult, 0, len(benches))

	for idx, item := range benches {
		res, runErr := runSingleBenchmark(binPath, idx, item, opts)
		if runErr != nil {
			return nil, runErr
		}

		results = append(results, res)
	}

	return results, nil
}

func runSingleBenchmark(binPath string, idx int, item DiscoveredItem, opts RunOptions) (BenchResult, error) {
	ctx, cancel := context.WithTimeout(context.Background(), opts.Timeout)
	defer cancel()

	stdoutBytes, stderrBytes, runErr := runHarnessBinary(ctx, binPath, strings.NewReader(strconv.Itoa(idx)+"\n"))
	if runErr != nil {
		return BenchResult{}, fmt.Errorf("benchmark %s failed (%s): %w",
			item.DisplayName, strings.TrimSpace(string(stderrBytes)), runErr)
	}

	iters, elapsedNs, parseErr := parseBenchMeasurement(string(stdoutBytes))
	if parseErr != nil {
		return BenchResult{}, fmt.Errorf("benchmark %s: %w", item.DisplayName, parseErr)
	}

	nsPerOp := float64(elapsedNs) / float64(iters)

	iterCount := math.MaxInt
	if iters <= uint64(math.MaxInt) {
		iterCount = int(iters)
	}

	return BenchResult{
		Name:    "Benchmark" + sanitizeBenchName(item.DisplayName),
		Iters:   iterCount,
		NsPerOp: nsPerOp,
	}, nil
}

func parseBenchMeasurement(stdoutText string) (uint64, uint64, error) {
	var markerLine string

	for line := range strings.SplitSeq(stdoutText, "\n") {
		trimmed := strings.TrimSpace(line)
		if rest, ok := strings.CutPrefix(trimmed, benchMarkerPrefix); ok {
			markerLine = rest
		}
	}

	if markerLine == "" {
		return 0, 0, fmt.Errorf("%w: missing marker line in stdout %q", ErrBenchOutput, stdoutText)
	}

	fields := strings.Fields(markerLine)
	if len(fields) != benchOutputFields {
		return 0, 0, fmt.Errorf("%w: expected 2 fields in %q", ErrBenchOutput, markerLine)
	}

	iters, err := strconv.ParseUint(fields[0], benchDecimalBase, benchBitSize64)
	if err != nil || iters == 0 {
		return 0, 0, fmt.Errorf("%w: invalid iters %q", ErrBenchOutput, fields[0])
	}

	elapsedNs, err := strconv.ParseUint(fields[1], benchDecimalBase, benchBitSize64)
	if err != nil {
		return 0, 0, fmt.Errorf("%w: invalid elapsed_ns %q", ErrBenchOutput, fields[1])
	}

	return iters, elapsedNs, nil
}

const benchHarnessHeader = `import std.os as __tmznr_bench_os;
import std.result as __tmznr_bench_result;
`

const benchHarnessHelpers = `

function __tmznr_bench_id(): Int64 {
    var buf: [32usize]Byte;
    const res = __tmznr_bench_os.read(fd: 0u32, buf: buf[0usize:32usize]);
    var n = 0usize;
    switch (res) {
        case __tmznr_bench_result.Result.Ok(value: got): { n = got; }
        case __tmznr_bench_result.Result.Err(error: _): { return -1i64; }
    }
    var acc = 0i64;
    var idx = 0usize;
    for (idx < n) {
        const ch = buf[idx];
        if (ch < 48u8 || ch > 57u8) { break; }
        acc = acc * 10i64 + Int64(value: ch - 48u8);
        idx++;
    }
    return acc;
}

function __tmznr_bench_now_ns(): UInt64 {
    const res = __tmznr_bench_os.clock_gettime(clock_id: __tmznr_bench_os.CLOCK_MONOTONIC);
    switch (res) {
        case __tmznr_bench_result.Result.Ok(value: ts): {
            return UInt64.bit_cast(value: ts.tv_sec) * 1000000000u64 + UInt64.bit_cast(value: ts.tv_nsec);
        }
        case __tmznr_bench_result.Result.Err(error: _): {
            return 0u64;
        }
    }
}

function __tmznr_bench_write_u64(val: UInt64) {
    var digits: [24usize]Byte;
    var pos = 24usize;
    var v = val;
    if (v == 0u64) {
        pos--;
        digits[pos] = 48u8;
    } else {
        for (v > 0u64) {
            pos--;
            digits[pos] = Byte.truncate(value: 48u64 + (v % 10u64));
            v = v / 10u64;
        }
    }
    _ = __tmznr_bench_os.write(fd: 1u32, data: digits[pos:24usize]);
}

function __tmznr_bench_emit(iters: UInt64, elapsed_ns: UInt64) {
    _ = __tmznr_bench_os.write(fd: 1u32, data: "__TMZNR_BENCH__ ");
    __tmznr_bench_write_u64(val: iters);
    _ = __tmznr_bench_os.write(fd: 1u32, data: " ");
    __tmznr_bench_write_u64(val: elapsed_ns);
    _ = __tmznr_bench_os.write(fd: 1u32, data: "\n");
}

function main() {
    const bid = __tmznr_bench_id();
`

func synthesizeBenchHarness(userSrc string, benches []DiscoveredItem, fixedIters int) string {
	shebang, body := SplitShebang(userSrc)

	var builder strings.Builder

	builder.WriteString(shebang)
	builder.WriteString(benchHarnessHeader)
	builder.WriteString(body)
	builder.WriteString(benchHarnessHelpers)

	for idx, item := range benches {
		writeBenchDispatchBranch(&builder, idx, item, fixedIters)
	}

	builder.WriteString("}\n")

	return builder.String()
}

func writeBenchDispatchBranch(builder *strings.Builder, idx int, item DiscoveredItem, fixedIters int) {
	if fixedIters > 0 {
		fmt.Fprintf(builder,
			"    if (bid == %di64) {\n"+
				"        const __t0 = __tmznr_bench_now_ns();\n"+
				"        var __i = 0u64;\n"+
				"        for (__i < %du64) {\n"+
				"            %s();\n"+
				"            __i++;\n"+
				"        }\n"+
				"        const __t1 = __tmznr_bench_now_ns();\n"+
				"        var __elapsed = 0u64;\n"+
				"        if (__t1 >= __t0) { __elapsed = __t1 - __t0; }\n"+
				"        __tmznr_bench_emit(iters: %du64, elapsed_ns: __elapsed);\n"+
				"        return;\n"+
				"    }\n",
			idx, fixedIters, item.Name, fixedIters,
		)

		return
	}

	fmt.Fprintf(builder,
		"    if (bid == %di64) {\n"+
			"        var __n = 1u64;\n"+
			"        var __elapsed = 0u64;\n"+
			"        const __target_ns = %du64;\n"+
			"        const __max_iters = %du64;\n"+
			"        for (true) {\n"+
			"            const __t0 = __tmznr_bench_now_ns();\n"+
			"            var __i = 0u64;\n"+
			"            for (__i < __n) {\n"+
			"                %s();\n"+
			"                __i++;\n"+
			"            }\n"+
			"            const __t1 = __tmznr_bench_now_ns();\n"+
			"            if (__t1 >= __t0) { __elapsed = __t1 - __t0; } else { __elapsed = 0u64; }\n"+
			"            if (__elapsed >= __target_ns || __n >= __max_iters) { break; }\n"+
			"            var __next = __n * 2u64;\n"+
			"            if (__elapsed > 0u64) {\n"+
			"                const __scaled = (__n * __target_ns) / __elapsed;\n"+
			"                if (__scaled > __next) { __next = __scaled; }\n"+
			"                if (__next > __n * 10u64) { __next = __n * 10u64; }\n"+
			"            } else {\n"+
			"                __next = __n * 10u64;\n"+
			"            }\n"+
			"            if (__next <= __n) { __next = __n + 1u64; }\n"+
			"            if (__next > __max_iters) { __next = __max_iters; }\n"+
			"            __n = __next;\n"+
			"        }\n"+
			"        __tmznr_bench_emit(iters: __n, elapsed_ns: __elapsed);\n"+
			"        return;\n"+
			"    }\n",
		idx, benchTargetNanos, benchMaxAutoIters, item.Name,
	)
}

func compileBenchHarnessBinary(
	compiler *driver.Compiler,
	workDir string,
	fileIdx int,
	filePath string,
	content string,
	benches []DiscoveredItem,
	fixedIters int,
	opts RunOptions,
) (string, error) {
	stripped := StripMainFunction(filePath, content)
	harnessSrc := synthesizeBenchHarness(stripped, benches, fixedIters)
	binPath := filepath.Join(workDir, fmt.Sprintf("benchbin_%d", fileIdx))

	compOpts := driver.DefaultCompileOptions(nil, opts.Stderr)
	compOpts.OutputPath = binPath
	compOpts.Mode = mir.ModeReleaseFast
	compOpts.AllowUnused = true
	compOpts.TestMode = true

	loader := opts.Loader
	if loader == nil {
		loader = sema.NewFSLoader(filepath.Dir(filePath))
	}

	compErr := compiler.CompileSource(filePath, harnessSrc, loader, compOpts)
	if compErr != nil {
		return "", fmt.Errorf("compile bench harness for %q: %w", filePath, compErr)
	}

	return binPath, nil
}

func sanitizeBenchName(raw string) string {
	return strings.ReplaceAll(raw, "::", "_")
}

func writeBenchOutput(writer io.Writer, format OutputFormat, results []BenchResult) error {
	if writer == nil {
		return nil
	}

	if format == FormatJSON {
		rows := make([]map[string]any, 0, len(results))
		for _, res := range results {
			rows = append(rows, map[string]any{
				"name":      res.Name,
				"iters":     res.Iters,
				"ns_per_op": res.NsPerOp,
			})
		}

		enc := json.NewEncoder(writer)
		enc.SetIndent("", "  ")

		encErr := enc.Encode(map[string]any{
			"schema_version": testSchemaVersion,
			"benchmarks":     rows,
		})
		if encErr != nil {
			return fmt.Errorf("encode bench json: %w", encErr)
		}

		return nil
	}

	for _, res := range results {
		_, rowErr := fmt.Fprintf(writer, "%s-%d\t%d\t%.1f ns/op\n",
			res.Name, runtime.GOMAXPROCS(0), res.Iters, res.NsPerOp)
		if rowErr != nil {
			return fmt.Errorf("write bench row: %w", rowErr)
		}
	}

	return nil
}
