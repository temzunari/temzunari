package driver_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/mir"
)

const debugReproSample = `type Pair struct {
    public a: UInt8
    public b: Int64
}

function add_pair(p: Pair): Int64 {
    return Int64(value: p.a) + p.b;
}

function main(): Int32 {
    const p = Pair(a: 2u8, b: 40i64);
    return Int32.truncate(value: add_pair(p: p));
}
`

func TestDebugModeFullDWARF5SymtabBuildIDAndSFrame(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "app.tmznr")
	outPath := filepath.Join(dir, "app")

	err := os.WriteFile(srcPath, []byte(debugReproSample), 0o600)
	if err != nil {
		t.Fatalf("write sample: %v", err)
	}

	var (
		stderr  bytes.Buffer
		report  linker.LinkReport
		timings = driver.NewCompileTimings()
		stats   driver.CompileStats
	)

	opts := driver.DefaultCompileOptions(nil, &stderr)
	opts.OutputPath = outPath
	opts.Mode = mir.ModeDebug
	opts.EmitSFrame = true
	opts.LinkReport = &report
	opts.Timings = timings
	opts.Stats = &stats

	err = driver.CompileFile(srcPath, opts)
	if err != nil {
		t.Fatalf("CompileFile(debug) failed: %v\nstderr:\n%s", err, stderr.String())
	}

	verifyELFDebugSections(t, outPath)
	verifyObservabilityOutputs(t, &report, timings, &stats, srcPath)
}

func verifyELFDebugSections(t *testing.T, outPath string) {
	t.Helper()

	elfFile, err := elf.Open(outPath)
	if err != nil {
		t.Fatalf("elf.Open(%s) failed: %v", outPath, err)
	}

	defer func() {
		_ = elfFile.Close()
	}()

	required := []string{
		".text", ".rodata", ".eh_frame", ".note.gnu.build-id",
		".symtab", ".strtab", ".sframe",
		".debug_line", ".debug_line_str", ".debug_info",
		".debug_abbrev", ".debug_str", ".debug_loclists", ".debug_names",
	}
	for _, name := range required {
		if elfFile.Section(name) == nil {
			t.Fatalf("linked debug binary missing section %q", name)
		}
	}

	// Verify Go's debug/elf can decode DWARF 5 directly from the linked executable.
	dwarfData, err := elfFile.DWARF()
	if err != nil || dwarfData == nil {
		t.Fatalf("elfFile.DWARF() failed: err=%v", err)
	}

	verifySFrameAndSymbols(t, elfFile)
}

func verifySFrameAndSymbols(t *testing.T, elfFile *elf.File) {
	t.Helper()

	sframeSec := elfFile.Section(".sframe")

	sframeData, err := sframeSec.Data()
	if err != nil || len(sframeData) < 4 {
		t.Fatalf("read .sframe failed: err=%v len=%d", err, len(sframeData))
	}

	if magic := binary.LittleEndian.Uint16(sframeData[0:2]); magic != 0xdee2 {
		t.Fatalf(".sframe magic = 0x%x, want 0xdee2", magic)
	}

	if sframeData[2] != 3 {
		t.Fatalf(".sframe version = %d, want 3", sframeData[2])
	}

	syms, err := elfFile.Symbols()
	if err != nil || len(syms) == 0 {
		t.Fatalf("elfFile.Symbols() failed: err=%v count=%d", err, len(syms))
	}
}

func verifyObservabilityOutputs(
	t *testing.T,
	report *linker.LinkReport,
	timings *driver.CompileTimings,
	stats *driver.CompileStats,
	srcPath string,
) {
	t.Helper()

	var buf bytes.Buffer

	err := timings.WriteChromeTraceJSON(&buf)
	if err != nil || !strings.Contains(buf.String(), `"traceEvents"`) {
		t.Fatalf("WriteChromeTraceJSON failed: err=%v out=%s", err, buf.String())
	}

	buf.Reset()

	err = driver.WriteSizeReport(&buf, report, true, 10)
	if err != nil || !strings.Contains(buf.String(), `"schema_version"`) {
		t.Fatalf("WriteSizeReport(JSON) failed: err=%v out=%s", err, buf.String())
	}

	buf.Reset()

	err = stats.WriteJSON(&buf)
	if err != nil || !strings.Contains(buf.String(), `"schema_version"`) {
		t.Fatalf("stats.WriteJSON failed: err=%v out=%s", err, buf.String())
	}

	// Verify --emit=layout reports struct fields & padding.
	var layoutOut, layoutErr bytes.Buffer

	layOpts := driver.DefaultCompileOptions(&layoutOut, &layoutErr)
	layOpts.Emit = driver.EmitLayout

	err = driver.CompileFile(srcPath, layOpts)
	if err != nil {
		t.Fatalf("EmitLayout failed: %v", err)
	}

	if !strings.Contains(layoutOut.String(), "type main.Pair (struct)") ||
		!strings.Contains(layoutOut.String(), "padding: 7 bytes") {
		t.Fatalf("unexpected layout dump:\n%s", layoutOut.String())
	}
}

func TestSplitDebugAndStripAndReproducibleBuilds(t *testing.T) {
	t.Parallel()

	dirA := t.TempDir()
	dirB := t.TempDir()
	srcA := filepath.Join(dirA, "app.tmznr")
	srcB := filepath.Join(dirB, "app.tmznr")
	outA := filepath.Join(dirA, "app")
	dbgA := filepath.Join(dirA, "app.debug")

	err := os.WriteFile(srcA, []byte(debugReproSample), 0o600)
	if err != nil {
		t.Fatalf("write srcA: %v", err)
	}

	err = os.WriteFile(srcB, []byte(debugReproSample), 0o600)
	if err != nil {
		t.Fatalf("write srcB: %v", err)
	}

	verifySplitDebugArtifact(t, srcA, outA, dbgA)
	verifyReproducibleReleaseSafe(t, dirA, srcA, dirB, srcB)
}

func verifySplitDebugArtifact(t *testing.T, srcA, outA, dbgA string) {
	t.Helper()

	optsSplit := driver.DefaultCompileOptions(nil, nil)
	optsSplit.OutputPath = outA
	optsSplit.Mode = mir.ModeDebug
	optsSplit.SplitDebugPath = dbgA

	err := driver.CompileFile(srcA, optsSplit)
	if err != nil {
		t.Fatalf("CompileFile(split-debug) failed: %v", err)
	}

	mainELF, err := elf.Open(outA)
	if err != nil {
		t.Fatalf("open mainELF: %v", err)
	}

	defer func() { _ = mainELF.Close() }()

	if mainELF.Section(".gnu_debuglink") == nil || mainELF.Section(".debug_info") != nil {
		t.Fatal("main binary should have .gnu_debuglink and no .debug_info")
	}

	dbgELF, err := elf.Open(dbgA)
	if err != nil {
		t.Fatalf("open split debug ELF: %v", err)
	}

	defer func() { _ = dbgELF.Close() }()

	if dbgELF.Section(".debug_info") == nil || dbgELF.Section(".note.gnu.build-id") == nil {
		t.Fatal("split .debug file missing .debug_info or .note.gnu.build-id")
	}
}

func verifyReproducibleReleaseSafe(t *testing.T, dirA, srcA, dirB, srcB string) {
	t.Helper()

	optsA := driver.DefaultCompileOptions(nil, nil)
	optsA.OutputPath = filepath.Join(dirA, "rel")
	optsA.Mode = mir.ModeReleaseSafe

	optsB := driver.DefaultCompileOptions(nil, nil)
	optsB.OutputPath = filepath.Join(dirB, "rel")
	optsB.Mode = mir.ModeReleaseSafe

	errA := driver.CompileFile(srcA, optsA)
	if errA != nil {
		t.Fatalf("release-safe A failed: %v", errA)
	}

	errB := driver.CompileFile(srcB, optsB)
	if errB != nil {
		t.Fatalf("release-safe B failed: %v", errB)
	}

	bytesA := mustReadFromDir(t, dirA, "rel")
	bytesB := mustReadFromDir(t, dirB, "rel")

	if !bytes.Equal(bytesA, bytesB) {
		t.Fatalf("release-safe builds from different dirs are not bit-for-bit identical (lenA=%d lenB=%d)",
			len(bytesA), len(bytesB))
	}
}

func mustReadFromDir(t *testing.T, dir, name string) []byte {
	t.Helper()

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot(%s): %v", dir, err)
	}

	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(name)
	if err != nil {
		t.Fatalf("ReadFile(%s/%s): %v", dir, name, err)
	}

	return data
}
