package driver_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/aarch64"
	"github.com/temzunari/temzunari/internal/codegen/wasm"
	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/executil"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	driverBenchSizeBytes = 16 * 1024
	driverSampleSrc      = `import std.fmt;
import std.io;

function sum_odd(limit: Int32): Int32 {
    var sum = 0i32;
    for (var n = 1i32; n <= limit; n++) {
        if (n % 2i32 == 1i32) {
            sum += n;
        }
    }
    return sum;
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: sum_odd(limit: 6i32));
}
`
)

func TestParseEmitKind(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw     string
		want    driver.EmitKind
		wantErr bool
	}{
		{raw: "", want: driver.EmitNone, wantErr: false},
		{raw: "mir", want: driver.EmitMIR, wantErr: false},
		{raw: "ir", want: driver.EmitIR, wantErr: false},
		{raw: "asm", want: driver.EmitAsm, wantErr: false},
		{raw: "llvm", want: driver.EmitNone, wantErr: true},
		{raw: "MIR", want: driver.EmitNone, wantErr: true},
	}

	for _, testCase := range cases {
		got, err := driver.ParseEmitKind(testCase.raw)
		if testCase.wantErr {
			if !errors.Is(err, driver.ErrInvalidEmitKind) {
				t.Fatalf("ParseEmitKind(%q) err = %v, want ErrInvalidEmitKind", testCase.raw, err)
			}

			continue
		}

		if err != nil {
			t.Fatalf("ParseEmitKind(%q) unexpected err: %v", testCase.raw, err)
		}

		if got != testCase.want {
			t.Fatalf("ParseEmitKind(%q) = %v, want %v", testCase.raw, got, testCase.want)
		}
	}
}

func verifyEmitToFile(t *testing.T, name string, emit driver.EmitKind, want string) {
	t.Helper()

	outDir := t.TempDir()
	outName := "out." + name
	outPath := filepath.Join(outDir, outName)

	var stderr bytes.Buffer

	opts := driver.DefaultCompileOptions(nil, &stderr)
	opts.OutputPath = outPath
	opts.Mode = mir.ModeReleaseFast
	opts.Emit = emit
	opts.Target = target.LinuxAMD64()

	err := driver.CompileSource("sample.tmznr", driverSampleSrc, nil, opts)
	if err != nil {
		t.Fatalf("CompileSource(%s to file) failed: %v", name, err)
	}

	root, openErr := os.OpenRoot(outDir)
	if openErr != nil {
		t.Fatalf("open temp dir: %v", openErr)
	}

	defer func() {
		closeErr := root.Close()
		if closeErr != nil {
			t.Errorf("close temp dir: %v", closeErr)
		}
	}()

	data, readErr := root.ReadFile(outName)
	if readErr != nil {
		t.Fatalf("read emit file: %v", readErr)
	}

	if !strings.Contains(string(data), want) {
		t.Fatalf("emit file missing %q:\n%s", want, string(data))
	}
}

func TestCompileSourceEmitFormats(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		emit driver.EmitKind
		want string
	}{
		{name: "mir", emit: driver.EmitMIR, want: "fn tmznr__main__main"},
		{name: "ir", emit: driver.EmitIR, want: "func tmznr__main__main"},
		{name: "asm", emit: driver.EmitAsm, want: ".globl _start"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name+"_stdout", func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			opts := driver.DefaultCompileOptions(&stdout, &stderr)
			opts.Mode = mir.ModeDebug
			opts.Emit = testCase.emit
			opts.Target = target.LinuxAMD64()

			err := driver.CompileSource("sample.tmznr", driverSampleSrc, nil, opts)
			if err != nil {
				t.Fatalf("CompileSource(%s) failed: %v\nstderr:\n%s", testCase.name, err, stderr.String())
			}

			if stderr.Len() != 0 {
				t.Fatalf("unexpected stderr: %s", stderr.String())
			}

			if !strings.Contains(stdout.String(), testCase.want) {
				t.Fatalf("stdout missing %q:\n%s", testCase.want, stdout.String())
			}
		})

		t.Run(testCase.name+"_file", func(t *testing.T) {
			t.Parallel()
			verifyEmitToFile(t, testCase.name, testCase.emit, testCase.want)
		})
	}
}

func TestCompileSourceDiagnostics(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name:    "syntax_error",
			src:     "function main( {\n}\n",
			wantErr: "E0",
		},
		{
			name:    "semantic_error",
			src:     "function main() {\n    const x = nonexistent_symbol;\n}\n",
			wantErr: "E0304",
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			opts := driver.DefaultCompileOptions(&stdout, &stderr)
			opts.OutputPath = filepath.Join(t.TempDir(), testCase.name)
			opts.Mode = mir.ModeDebug
			opts.Target = target.LinuxAMD64()

			err := driver.CompileSource(testCase.name+".tmznr", testCase.src, nil, opts)
			if !errors.Is(err, driver.ErrDiagnostics) {
				t.Fatalf("CompileSource err = %v, want ErrDiagnostics", err)
			}

			if stdout.Len() != 0 {
				t.Fatalf("expected empty stdout, got %q", stdout.String())
			}

			if !strings.Contains(stderr.String(), testCase.wantErr) {
				t.Fatalf("stderr missing %q:\n%s", testCase.wantErr, stderr.String())
			}
		})
	}
}

func TestCompileSourceAllModesAndRun(t *testing.T) {
	t.Parallel()

	modes := []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast}

	for _, mode := range modes {
		t.Run(mode.String(), func(t *testing.T) {
			t.Parallel()

			binPath := filepath.Join(t.TempDir(), "sum_odd_"+mode.String())

			var stdout, stderr bytes.Buffer

			opts := driver.DefaultCompileOptions(&stdout, &stderr)
			opts.OutputPath = binPath
			opts.Mode = mode
			opts.Target = target.LinuxAMD64()

			err := driver.CompileSource("sum_odd.tmznr", driverSampleSrc, nil, opts)
			if err != nil {
				t.Fatalf("CompileSource(%s) failed: %v\nstderr:\n%s", mode.String(), err, stderr.String())
			}

			out, runErr := executil.CombinedOutput(t.Context(), func() *exec.Cmd {
				// #nosec G204 -- binPath is a freshly compiled executable inside t.TempDir().
				return exec.CommandContext(t.Context(), binPath)
			})
			if runErr != nil {
				t.Fatalf("execute compiled binary (%s): %v\noutput:\n%s", mode.String(), runErr, string(out))
			}

			if string(out) != "9\n" {
				t.Fatalf("binary output (%s) = %q, want %q", mode.String(), string(out), "9\n")
			}
		})
	}
}

func TestCompileFileMissingReturnsError(t *testing.T) {
	t.Parallel()

	missingPath := filepath.Join(t.TempDir(), "missing.tmznr")

	opts := driver.DefaultCompileOptions(nil, nil)
	opts.OutputPath = filepath.Join(t.TempDir(), "out")
	opts.Mode = mir.ModeDebug
	opts.Target = target.LinuxAMD64()

	err := driver.CompileFile(missingPath, opts)
	if err == nil {
		t.Fatal("expected error for missing entry file, got nil")
	}
}

const (
	driverAsmSampleS = `.text
.globl ext_add
.type ext_add, @function
ext_add:
	movl %edi, %eax
	addl %esi, %eax
	ret
.size ext_add, .-ext_add

.section .rodata
.align 4
.globl ext_bias
.type ext_bias, @object
ext_bias:
	.long 2
.size ext_bias, .-ext_bias
`
	driverAsmSampleTmznr = `import std.fmt;
import std.io;

import asm "calc.s" as raw {
    function add(a: Int32, b: Int32): Int32 from "ext_add";
    const bias: Int32 from "ext_bias";
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: raw.add(a: 20i32, b: 20i32) + raw.bias);
}
`
)

func TestCompileImportAsmWithoutExternalToolchain(t *testing.T) {
	t.Setenv("PATH", "")

	workDir := t.TempDir()
	asmPath := filepath.Join(workDir, "calc.s")
	srcPath := filepath.Join(workDir, "main.tmznr")
	binPath := filepath.Join(workDir, "calc_bin")

	const testFilePerm = 0o600

	writeAsmErr := os.WriteFile(asmPath, []byte(driverAsmSampleS), testFilePerm)
	if writeAsmErr != nil {
		t.Fatalf("write asm file: %v", writeAsmErr)
	}

	writeSrcErr := os.WriteFile(srcPath, []byte(driverAsmSampleTmznr), testFilePerm)
	if writeSrcErr != nil {
		t.Fatalf("write tmznr file: %v", writeSrcErr)
	}

	var stderr bytes.Buffer

	opts := driver.DefaultCompileOptions(nil, &stderr)
	opts.OutputPath = binPath
	opts.Mode = mir.ModeReleaseFast
	opts.Target = target.LinuxAMD64()

	compErr := driver.CompileFile(srcPath, opts)
	if compErr != nil {
		t.Fatalf("CompileFile with empty PATH failed: %v\nstderr:\n%s", compErr, stderr.String())
	}

	out, runErr := executil.CombinedOutput(t.Context(), func() *exec.Cmd {
		// #nosec G204 -- binPath is a freshly compiled executable inside t.TempDir().
		return exec.CommandContext(t.Context(), binPath)
	})
	if runErr != nil {
		t.Fatalf("execute compiled binary: %v\noutput:\n%s", runErr, string(out))
	}

	if string(out) != "42\n" {
		t.Fatalf("output = %q, want %q", string(out), "42\n")
	}
}

func TestCheckOnlyCatchesMIREscapeError(t *testing.T) {
	t.Parallel()

	src := `function leak(): *Int64 {
    var x = 42i64;
    return &x;
}

function main() {
    const p = leak();
    _ = p;
}
`

	var stdout, stderr bytes.Buffer

	opts := driver.DefaultCompileOptions(&stdout, &stderr)
	opts.CheckOnly = true
	opts.Mode = mir.ModeDebug
	opts.Target = target.LinuxAMD64()

	err := driver.CompileSource("escape_check.tmznr", src, nil, opts)
	if !errors.Is(err, driver.ErrDiagnostics) {
		t.Fatalf("CheckOnly CompileSource err = %v, want ErrDiagnostics", err)
	}

	if !strings.Contains(stderr.String(), "E0325") {
		t.Fatalf("expected E0325 escape diagnostic in stderr, got:\n%s", stderr.String())
	}
}

func TestCrossCompileRejectsUnsupportedConstructs(t *testing.T) {
	t.Parallel()

	branchSrc := `function choose(n: Int32): Int32 {
    if (n > 0i32) {
        return n * 2i32;
    }
    return 0i32;
}

function main(): Int32 {
    return choose(n: 3i32);
}
`
	bssSrc := `var global_counter: Int64 = 0i64;

function main(): Int32 {
    global_counter = global_counter + 1i64;
    return 0i32;
}
`

	targets := []struct {
		name    string
		spec    target.Spec
		src     string
		wantErr error
	}{
		{name: "aarch64_branch", spec: target.LinuxARM64(), src: branchSrc, wantErr: aarch64.ErrUnsupportedIR},
		{name: "wasm32_branch", spec: target.Wasm32Freestanding(), src: branchSrc, wantErr: wasm.ErrUnsupportedIR},
		{name: "pe_bss", spec: target.WindowsAMD64(), src: bssSrc, wantErr: driver.ErrUnsupportedTarget},
	}

	for _, testCase := range targets {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var stdout, stderr bytes.Buffer

			opts := driver.DefaultCompileOptions(&stdout, &stderr)
			opts.OutputPath = filepath.Join(t.TempDir(), testCase.name+".out")
			opts.Mode = mir.ModeDebug
			opts.Target = testCase.spec

			err := driver.CompileSource(testCase.name+".tmznr", testCase.src, nil, opts)
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("CompileSource(%s) err = %v, want %v\nstderr:\n%s",
					testCase.name, err, testCase.wantErr, stderr.String())
			}
		})
	}
}

func buildDriverBenchSource(targetBytes int) string {
	const estimatedFuncBytes = 240

	var builder strings.Builder

	builder.Grow(targetBytes + estimatedFuncBytes)

	funcCount := 0

	for builder.Len() < targetBytes {
		idText := strconv.Itoa(funcCount)

		builder.WriteString("function compute_")
		builder.WriteString(idText)
		builder.WriteString("(limit: Int32): Int32 {\n")
		builder.WriteString("    var sum = 0i32;\n")
		builder.WriteString("    for (var n = 1i32; n <= limit; n++) {\n")
		builder.WriteString("        if (n % 2i32 == 1i32) {\n")
		builder.WriteString("            sum += n;\n")
		builder.WriteString("        }\n")
		builder.WriteString("    }\n")
		builder.WriteString("    return sum;\n")
		builder.WriteString("}\n\n")

		funcCount++
	}

	builder.WriteString("function main() {\n    var acc = 0i32;\n")

	for idx := range funcCount {
		idText := strconv.Itoa(idx)

		builder.WriteString("    acc += compute_")
		builder.WriteString(idText)
		builder.WriteString("(limit: 10i32);\n")
	}

	builder.WriteString("}\n")

	return builder.String()
}

func BenchmarkCompilePipeline(b *testing.B) {
	src := buildDriverBenchSource(driverBenchSizeBytes)
	modes := []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast}

	for _, mode := range modes {
		b.Run(mode.String(), func(b *testing.B) {
			outPath := filepath.Join(b.TempDir(), "bench_"+mode.String())

			b.SetBytes(int64(len(src)))
			b.ReportAllocs()

			for b.Loop() {
				opts := driver.DefaultCompileOptions(nil, nil)
				opts.OutputPath = outPath
				opts.Mode = mode
				opts.Target = target.LinuxAMD64()

				err := driver.CompileSource("bench.tmznr", src, nil, opts)
				if err != nil {
					b.Fatalf("CompileSource(%s) failed: %v", mode.String(), err)
				}
			}
		})
	}
}
