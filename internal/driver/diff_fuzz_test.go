package driver_test

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/executil"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/target"
)

func generateStructuredDiffProgram(seed uint64) string {
	next := func() uint64 {
		// SplitMix64 deterministic step.
		seed += 0x9e3779b97f4a7c15
		zVal := seed
		zVal = (zVal ^ (zVal >> 30)) * 0xbf58476d1ce4e5b9
		zVal = (zVal ^ (zVal >> 27)) * 0x94d049bb133111eb

		return zVal ^ (zVal >> 31)
	}

	var buf strings.Builder

	buf.WriteString("import std.fmt;\nimport std.io;\n\n")
	buf.WriteString("type Pair struct {\n    a: Int64\n    b: Int64\n}\n\n")
	buf.WriteString("function step(p: Pair, k: Int64): Pair {\n")
	buf.WriteString("    var x = p.a;\n    var y = p.b;\n")

	for range 4 {
		val := int64(next()%17) - 8

		switch next() % 4 {
		case 0:
			fmt.Fprintf(&buf, "    x = x + %di64 + k;\n", val)
		case 1:
			fmt.Fprintf(&buf, "    y = y - %di64;\n", val)
		case 2:
			fmt.Fprintf(&buf, "    if (x > y) { x = x ^ y; } else { y = y + %di64; }\n", (val&7)+1)
		default:
			fmt.Fprintf(&buf, "    x = (x & 65535i64) + (y & 4095i64);\n")
		}
	}

	buf.WriteString("    return Pair(a: x, b: y);\n}\n\n")
	buf.WriteString("function main() {\n")
	fmt.Fprintf(&buf, "    var p = Pair(a: %di64, b: %di64);\n", int64(next()%31), int64(next()%31))
	fmt.Fprintf(&buf, "    var arr = [4usize]Int64{%di64, %di64, %di64, %di64};\n",
		int64(next()%19), int64(next()%19), int64(next()%19), int64(next()%19))
	fmt.Fprintf(&buf, "    var limit = %di64;\n", int64(2+next()%10))
	buf.WriteString("    var idx = 0i64;\n")
	buf.WriteString("    for (idx < limit) {\n")
	buf.WriteString("        p = step(p: p, k: idx);\n")
	buf.WriteString("        const slot = USize.truncate(value: idx & 3i64);\n")
	buf.WriteString("        arr[slot] = (arr[slot] + p.a) & 1048575i64;\n")
	buf.WriteString("        idx = idx + 1i64;\n")
	buf.WriteString("    }\n")
	buf.WriteString("    const total = p.a + p.b + arr[0usize] + arr[1usize] + arr[2usize] + arr[3usize];\n")
	buf.WriteString("    const out = io.stdout();\n")
	buf.WriteString("    fmt.write<Int64>(to: out, format: \"{}\\n\", value: total);\n")
	buf.WriteString("}\n")

	return buf.String()
}

func FuzzThreeModeDifferential(f *testing.F) {
	f.Add(uint64(1))
	f.Add(uint64(42))
	f.Add(uint64(0xdeadbeef))

	f.Fuzz(func(t *testing.T, seed uint64) {
		src := generateStructuredDiffProgram(seed)
		modes := []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast}
		outputs := make([]string, len(modes))
		workDir := t.TempDir()

		for idx, mode := range modes {
			binPath := filepath.Join(workDir, fmt.Sprintf("diff_%d_%s", seed, mode.String()))

			var stdout, stderr bytes.Buffer

			opts := driver.DefaultCompileOptions(&stdout, &stderr)
			opts.OutputPath = binPath
			opts.Mode = mode
			opts.Target = target.LinuxAMD64()

			err := driver.CompileSource("diff_fuzz.tmznr", src, nil, opts)
			if err != nil {
				t.Fatalf("CompileSource(seed=%d, mode=%s) failed: %v\nstderr:\n%s\nsrc:\n%s",
					seed, mode.String(), err, stderr.String(), src)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)

			outBytes, runErr := executil.CombinedOutput(ctx, func() *exec.Cmd {
				// #nosec G204 -- binPath is a freshly compiled executable inside t.TempDir().
				return exec.CommandContext(ctx, binPath)
			})

			cancel()

			if runErr != nil {
				t.Fatalf("run(seed=%d, mode=%s) failed: %v\noutput:\n%s", seed, mode.String(), runErr, string(outBytes))
			}

			outputs[idx] = string(outBytes)
		}

		if outputs[0] != outputs[1] || outputs[0] != outputs[2] {
			t.Fatalf("3-mode differential mismatch for seed=%d:\ndebug=%q\nrelease-safe=%q\nrelease-fast=%q\nsrc:\n%s",
				seed, outputs[0], outputs[1], outputs[2], src)
		}
	})
}
