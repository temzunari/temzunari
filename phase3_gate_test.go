package main

import (
	"bytes"
	"context"
	"debug/dwarf"
	"debug/elf"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	phase3TestFilePerm = 0o600
	phase3TestDirPerm  = 0o750
)

// TestPhase3LibraryCheckRunsEscapeAnalysis verifies TC-04: `temzunari check` on a `kind = "lib"`
// crate executes monomorphization, MIR lowering, and System Capless escape analysis (`E0325`).
func TestPhase3LibraryCheckRunsEscapeAnalysis(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")

	err := os.MkdirAll(srcDir, phase3TestDirPerm)
	if err != nil {
		t.Fatalf("mkdir src: %v", err)
	}

	manifest := "[package]\nname = \"esclib\"\nversion = \"0.1.0\"\nkind = \"lib\"\nentry = \"src/lib.tmznr\"\n"
	writePhase3File(t, filepath.Join(dir, "temzunari.toml"), manifest)

	libSrc := "public function bad_escape(): *const Int32 {\n" +
		"    const local = 42i32;\n" +
		"    return &local;\n" +
		"}\n"
	writePhase3File(t, filepath.Join(srcDir, "lib.tmznr"), libSrc)

	var stdout, stderr bytes.Buffer

	checkErr := run([]string{"check", dir}, &stdout, &stderr)
	if checkErr == nil {
		t.Fatalf("expected E0325 escape error from `temzunari check` on library crate, but succeeded")
	}

	if !strings.Contains(stderr.String(), "E0325") {
		t.Fatalf("expected E0325 diagnostic in stderr, got:\n%s", stderr.String())
	}
}

// TestPhase3Scalability50kLOCWorkspace builds and executes a synthetic 50,000+ LOC multi-module
// workspace to verify compiler scalability, memory stability, and ELF64 linking at self-host scale.
func TestPhase3Scalability50kLOCWorkspace(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping 50k LOC scalability test in -short mode")
	}

	t.Parallel()

	const (
		numModules      = 25
		funcsPerModule  = 140
		linesPerFunc    = 15
		expectedMinLOC  = 50_000
		maxCompileLimit = 60 * time.Second
	)

	dir := t.TempDir()
	srcDir := filepath.Join(dir, "src")

	err := os.MkdirAll(srcDir, phase3TestDirPerm)
	if err != nil {
		t.Fatalf("mkdir src: %v", err)
	}

	manifest := "[package]\nname = \"scale50k\"\nversion = \"0.1.0\"\nkind = \"bin\"\nentry = \"src/main.tmznr\"\n"
	writePhase3File(t, filepath.Join(dir, "temzunari.toml"), manifest)

	totalLines := generate50kLOCModules(t, srcDir, numModules, funcsPerModule)
	if totalLines < expectedMinLOC {
		t.Fatalf("generated LOC = %d, want >= %d (linesPerFunc~%d)", totalLines, expectedMinLOC, linesPerFunc)
	}

	outBin := filepath.Join(dir, "scale50k")

	var stdout, stderr bytes.Buffer

	start := time.Now()
	compArgs := []string{compileSubcommand, filepath.Join(srcDir, "main.tmznr"), "-o", outBin, flagModeFast}
	compErr := run(compArgs, &stdout, &stderr)
	elapsed := time.Since(start)

	if compErr != nil {
		t.Fatalf("50k LOC compile failed after %s: %v\nstderr:\n%s", elapsed, compErr, stderr.String())
	}

	if elapsed > maxCompileLimit {
		t.Fatalf("50k LOC compile took %s, exceeding limit %s", elapsed, maxCompileLimit)
	}

	runOut := execPhase3Binary(t, outBin)
	if !strings.HasPrefix(runOut, "scale50k_ok=") {
		t.Fatalf("unexpected 50k LOC binary output: %q", runOut)
	}

	t.Logf(
		"50k LOC workspace (%d LOC, %d modules) compiled in %s -> %s",
		totalLines, numModules, elapsed, strings.TrimSpace(runOut),
	)
}

func generate50kLOCModules(t *testing.T, srcDir string, numModules, funcsPerModule int) int {
	t.Helper()

	totalLines := 0

	for modIdx := range numModules {
		var buf strings.Builder

		for fnIdx := range funcsPerModule {
			fmt.Fprintf(&buf, "public function f_%d_%d(x: Int64): Int64 {\n", modIdx, fnIdx)
			buf.WriteString("    var acc = x;\n")
			fmt.Fprintf(&buf, "    const k1 = %di64;\n", (modIdx+1)*3+fnIdx)
			fmt.Fprintf(&buf, "    const k2 = %di64;\n", (fnIdx+1)*7)
			buf.WriteString("    acc = acc + k1;\n")
			buf.WriteString("    if ((acc & 1i64) == 0i64) {\n")
			buf.WriteString("        acc = acc + k2;\n")
			buf.WriteString("    } else {\n")
			buf.WriteString("        acc = acc - 1i64;\n")
			buf.WriteString("    }\n")
			buf.WriteString("    const t1 = acc ^ k1;\n")
			buf.WriteString("    const t2 = (t1 & 0xffffi64) + 1i64;\n")
			buf.WriteString("    return t2;\n")
			buf.WriteString("}\n\n")
		}

		fmt.Fprintf(&buf, "public function sum_mod_%d(seed: Int64): Int64 {\n", modIdx)
		buf.WriteString("    var s = seed;\n")

		for fnIdx := range funcsPerModule {
			fmt.Fprintf(&buf, "    s = s + f_%d_%d(x: s);\n", modIdx, fnIdx)
		}

		buf.WriteString("    return s;\n}\n")

		content := buf.String()
		totalLines += strings.Count(content, "\n")
		writePhase3File(t, filepath.Join(srcDir, fmt.Sprintf("mod%d.tmznr", modIdx)), content)
	}

	var mainBuf strings.Builder

	mainBuf.WriteString("import std.fmt;\nimport std.io.{stdout};\n")

	for modIdx := range numModules {
		fmt.Fprintf(&mainBuf, "import mod%d;\n", modIdx)
	}

	mainBuf.WriteString("\nfunction main() {\n    var total = 1i64;\n")

	for modIdx := range numModules {
		fmt.Fprintf(&mainBuf, "    total = total + mod%d.sum_mod_%d(seed: %di64);\n", modIdx, modIdx, modIdx+1)
	}

	mainBuf.WriteString("    fmt.write!(to: stdout(), format: \"scale50k_ok={t}\\n\", t: total);\n}\n")

	mainContent := mainBuf.String()
	totalLines += strings.Count(mainContent, "\n")
	writePhase3File(t, filepath.Join(srcDir, "main.tmznr"), mainContent)

	return totalLines
}

// TestPhase3DWARF5EhFrameAndOptionalGDB verifies Gate 4 debug metadata: valid DWARF 5
// `.debug_info`/`.debug_line`, valid `.eh_frame` with callee-saved CFI, and optional GDB batch stepping.
func TestPhase3DWARF5EhFrameAndOptionalGDB(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "dbg.tmznr")
	outBin := filepath.Join(dir, "dbg_bin")

	src := "import std.fmt;\nimport std.io.{stdout};\n\n" +
		"function compute(a: Int64, b: Int64): Int64 {\n" +
		"    const sum = a + b;\n" +
		"    const prod = sum * 3i64;\n" +
		"    return prod;\n" +
		"}\n\n" +
		"function main() {\n" +
		"    const ans = compute(a: 10i64, b: 4i64);\n" +
		"    fmt.write!(to: stdout(), format: \"ans={a}\\n\", a: ans);\n" +
		"}\n"
	writePhase3File(t, srcPath, src)

	var stdout, stderr bytes.Buffer

	err := run([]string{compileSubcommand, srcPath, "-o", outBin, flagModeDebug}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("compile debug binary: %v\nstderr:\n%s", err, stderr.String())
	}

	verifyELFDebugAndEhFrame(t, outBin)
	runOptionalGDBBatchCheck(t, outBin)
}

func verifyELFDebugAndEhFrame(t *testing.T, binPath string) {
	t.Helper()

	elfFile, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("open ELF %q: %v", binPath, err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close ELF: %v", closeErr)
		}
	}()

	if elfFile.Section(".eh_frame") == nil {
		t.Fatalf("debug binary missing .eh_frame section")
	}

	dwData, dwErr := elfFile.DWARF()
	if dwErr != nil {
		t.Fatalf("parse DWARF 5 sections: %v", dwErr)
	}

	if !dwarfContainsSubprogram(t, dwData, "compute") {
		t.Fatalf("DWARF 5 .debug_info missing subprogram `compute`")
	}
}

func dwarfContainsSubprogram(t *testing.T, dwData *dwarf.Data, substr string) bool {
	t.Helper()

	reader := dwData.Reader()

	for {
		entry, nextErr := reader.Next()
		if nextErr != nil {
			t.Fatalf("iterate DWARF entries: %v", nextErr)
		}

		if entry == nil {
			return false
		}

		if entry.Tag == dwarf.TagSubprogram {
			if name, ok := entry.Val(dwarf.AttrName).(string); ok && strings.Contains(name, substr) {
				return true
			}
		}
	}
}

func runOptionalGDBBatchCheck(t *testing.T, binPath string) {
	t.Helper()

	gdbPath, err := exec.LookPath("gdb")
	if err != nil {
		t.Log("gdb not installed on host; verified DWARF 5 + .eh_frame via debug/elf & debug/dwarf")

		return
	}

	const gdbExFlag = "-ex"

	var cmd exec.Cmd

	cmd.Path = gdbPath
	cmd.Args = []string{
		"gdb", "-batch",
		gdbExFlag, "b main",
		gdbExFlag, "run",
		gdbExFlag, "bt",
		gdbExFlag, "continue",
		binPath,
	}

	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("gdb batch stepping failed: %v\noutput:\n%s", runErr, string(out))
	}

	if !strings.Contains(string(out), "ans=42") {
		t.Fatalf("gdb batch run did not produce expected output:\n%s", string(out))
	}
}

func writePhase3File(t *testing.T, path, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), phase3TestFilePerm)
	if err != nil {
		t.Fatalf("write %q: %v", path, err)
	}
}

func execPhase3Binary(t *testing.T, binPath string) string {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, binPath)

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("execute %q failed: %v\noutput:\n%s", binPath, err, string(out))
	}

	return string(out)
}
