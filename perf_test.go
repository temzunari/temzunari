package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const perfLoopProgram = `import std.fmt;
import std.io;

function step(acc: Int64, idx: Int64, factor: Int64): Int64 {
    const inv = (factor * factor) + 1i64;
    return acc + ((idx * 3i64) ^ inv);
}

function main() {
    var acc = 0i64;
    for (var idx = 0i64; idx < 20000i64; idx++) {
        acc = step(acc: acc, idx: idx, factor: 7i64);
    }
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: acc);
}
`

const perfPureComputeProgram = `import std.fmt;
import std.io;
import std.time;

function step(acc: Int64, idx: Int64, factor: Int64): Int64 {
    const inv = (factor * factor) + 1i64;
    return acc + ((idx * 3i64) ^ inv);
}

function main() {
    const t0 = time.Instant.now();
    var acc = 0i64;
    for (var idx = 0i64; idx < 2000000i64; idx++) {
        acc = step(acc: acc, idx: idx, factor: 7i64);
    }
    const elapsed_ns = t0.elapsed().as_nanos();
    const out = io.stdout();
    fmt.write!(to: out, format: "{ns} {acc}\n", ns: elapsed_ns, acc: acc);
}
`

func compilePerfSample(tb testing.TB, srcPath, mode string) string {
	tb.Helper()

	outBin := filepath.Join(tb.TempDir(), "perf_"+mode)

	var stdout, stderr bytes.Buffer

	err := run([]string{compileSubcommand, srcPath, "-o", outBin, "--mode=" + mode}, &stdout, &stderr)
	if err != nil {
		tb.Fatalf("compile (%s) failed: %v\nstderr:\n%s", mode, err, stderr.String())
	}

	return outBin
}

func TestReleaseFastMatchesOutputAndShrinksAssembly(t *testing.T) {
	t.Parallel()

	srcPath := filepath.Join(t.TempDir(), "perf_loop.tmznr")

	writeErr := os.WriteFile(srcPath, []byte(perfLoopProgram), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write perf source: %v", writeErr)
	}

	var debugAsm, fastAsm, stderr bytes.Buffer

	debugErr := run([]string{compileSubcommand, srcPath, "--mode=" + modeDebug, emitAsmFlag}, &debugAsm, &stderr)
	if debugErr != nil {
		t.Fatalf("emit debug asm: %v\n%s", debugErr, stderr.String())
	}

	fastErr := run([]string{compileSubcommand, srcPath, "--mode=" + modeReleaseFast, emitAsmFlag}, &fastAsm, &stderr)
	if fastErr != nil {
		t.Fatalf("emit release-fast asm: %v\n%s", fastErr, stderr.String())
	}

	debugLines := strings.Count(debugAsm.String(), "\n")
	fastLines := strings.Count(fastAsm.String(), "\n")

	if fastLines >= debugLines {
		t.Fatalf("expected release-fast asm (%d lines) to be smaller than debug asm (%d lines)", fastLines, debugLines)
	}

	modes := []string{modeDebug, modeReleaseSafe, modeReleaseFast}
	outputs := make([]string, len(modes))

	for idx, mode := range modes {
		binPath := compilePerfSample(t, srcPath, mode)

		var runOut, runErr bytes.Buffer

		execErr := runCompiledBinary(t, binPath, &runOut, &runErr)
		if execErr != nil {
			t.Fatalf("run (%s) failed: %v\nstderr:\n%s", mode, execErr, runErr.String())
		}

		if runErr.Len() != 0 {
			t.Fatalf("unexpected stderr (%s): %q", mode, runErr.String())
		}

		outputs[idx] = runOut.String()
	}

	for idx := 1; idx < len(outputs); idx++ {
		if outputs[idx] != outputs[0] {
			t.Fatalf("mode %s output %q != debug output %q", modes[idx], outputs[idx], outputs[0])
		}
	}
}

func BenchmarkGeneratedBinary(b *testing.B) {
	srcPath := filepath.Join(b.TempDir(), "perf_compute.tmznr")

	writeErr := os.WriteFile(srcPath, []byte(perfPureComputeProgram), testFilePerm)
	if writeErr != nil {
		b.Fatalf("write perf source: %v", writeErr)
	}

	modes := []string{modeDebug, modeReleaseSafe, modeReleaseFast}

	for _, mode := range modes {
		binPath := compilePerfSample(b, srcPath, mode)

		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()

			var (
				runOut, runErr bytes.Buffer
				totalComputeNs float64
				runs           int
			)

			for b.Loop() {
				execErr := runCompiledBinary(b, binPath, &runOut, &runErr)
				if execErr != nil {
					b.Fatalf("run (%s) failed: %v", mode, execErr)
				}

				fields := strings.Fields(runOut.String())
				if len(fields) >= 1 {
					nsVal, convErr := strconv.ParseFloat(fields[0], 64)
					if convErr == nil {
						totalComputeNs += nsVal
						runs++
					}
				}
			}

			if runs > 0 {
				b.ReportMetric(totalComputeNs/float64(runs), "compute-ns/op")
			}
		})
	}
}
