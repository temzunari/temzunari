package main

import (
	"bytes"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/obj/dwarf5"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

func TestRealBinaryGCSectionsReproducibleArchiveAndExternalTools(t *testing.T) {
	t.Parallel()

	t.Run("gc_sections_strips_dead_code_and_data", testRealBinaryGCSections)
	t.Run("reproducible_archive_link", testReproducibleArchiveBuild)
	t.Run("weak_undef_gotpcrel_pie", testWeakUndefGOTPCRELPie)
	t.Run("dwarf5_ehframe_sframe_split_debug_external_tools", testExternalBinaryToolsValidation)
}

func testRealBinaryGCSections(t *testing.T) {
	t.Parallel()

	liveSrc := `import std.fmt;
import std.io;

function live_fn(x: Int64): Int64 {
    return x * 2i64;
}

function main() {
    const out = io.stdout();
    fmt.write!(to: out, format: "{v}\n", v: live_fn(x: 21i64));
}
`
	withDeadSrc := `import std.fmt;
import std.io;

public extern "C" function dead_uncalled_fn(x: Int64): Int64 {
    const out = io.stdout();
    fmt.write!(to: out, format: "DEAD_PAYLOAD_SHOULD_BE_STRIPPED_0123456789:{v}\n", v: x + 999i64);
    return x * 7i64;
}

function live_fn(x: Int64): Int64 {
    return x * 2i64;
}

function main() {
    const out = io.stdout();
    fmt.write!(to: out, format: "{v}\n", v: live_fn(x: 21i64));
}
`
	dir := t.TempDir()
	binLive := compileInlineToBin(t, dir, "live.tmznr", liveSrc, "live_bin", mir.ModeReleaseSafe)
	binWithDead := compileInlineToBin(t, dir, "dead.tmznr", withDeadSrc, "dead_bin", mir.ModeReleaseSafe)

	rawDead := readTempFile(t, dir, "dead_bin")
	if bytes.Contains(rawDead, []byte("DEAD_PAYLOAD_SHOULD_BE_STRIPPED")) {
		t.Fatalf("expected unreachable function rodata payload to be stripped by --gc-sections")
	}

	assertBinaryOutputEq(t, binLive, "42\n")
	assertBinaryOutputEq(t, binWithDead, "42\n")
}

func testReproducibleArchiveBuild(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	libSrc := `public extern "C" function ar_mul(a: Int64, b: Int64): Int64 {
    return a * b;
}

function main() {}
`
	compiler := driver.NewCompiler()

	for _, name := range []string{"libm1.a", "libm2.a"} {
		opts := driver.DefaultCompileOptions(nil, nil)
		opts.Emit = driver.EmitArchive
		opts.Mode = mir.ModeReleaseSafe
		opts.OutputPath = filepath.Join(dir, name)

		err := compiler.CompileSource("libm.tmznr", libSrc, nil, opts)
		if err != nil {
			t.Fatalf("compile archive %s: %v", name, err)
		}
	}

	arBytes1 := readTempFile(t, dir, "libm1.a")
	arBytes2 := readTempFile(t, dir, "libm2.a")

	if !bytes.Equal(arBytes1, arBytes2) {
		t.Fatalf("expected byte-identical deterministic archive builds")
	}
}

func testWeakUndefGOTPCRELPie(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	weakObjPath := writeWeakUndefGOTObject(t, dir)

	mainSrc := `import std.fmt;
import std.io;

extern "C" function check_weak_hook(): Int32;

function main() {
    const out = io.stdout();
    fmt.write!(to: out, format: "weak={v}\n", v: check_weak_hook());
}
`
	compiler := driver.NewCompiler()

	for _, name := range []string{"weak_pie_1", "weak_pie_2"} {
		opts := driver.DefaultCompileOptions(nil, nil)
		opts.Mode = mir.ModeReleaseSafe
		opts.OutputPath = filepath.Join(dir, name)
		opts.ExtraLinkPaths = []string{weakObjPath}

		compErr := compiler.CompileSource("weak_main.tmznr", mainSrc, nil, opts)
		if compErr != nil {
			t.Fatalf("compile weak PIE %s: %v", name, compErr)
		}
	}

	b1 := readTempFile(t, dir, "weak_pie_1")
	b2 := readTempFile(t, dir, "weak_pie_2")

	if !bytes.Equal(b1, b2) {
		t.Fatalf("expected byte-identical reproducible Static-PIE binaries")
	}

	binPath := filepath.Join(dir, "weak_pie_1")
	verifyStaticNoLibcBinary(t, binPath)
	assertBinaryOutputEq(t, binPath, "weak=42\n")
}

func writeWeakUndefGOTObject(t *testing.T, dir string) string {
	t.Helper()

	// x86-64:
	//   mov rax, QWORD PTR [rip + missing_weak_hook@GOTPCREL] ; 48 8b 05 00 00 00 00
	//   test rax, rax                                         ; 48 85 c0
	//   jz .zero                                              ; 74 06
	//   mov eax, 1                                            ; b8 01 00 00 00
	//   ret                                                   ; c3
	// .zero:
	//   mov eax, 42                                           ; b8 2a 00 00 00
	//   ret                                                   ; c3
	code := []byte{
		0x48, 0x8b, 0x05, 0x00, 0x00, 0x00, 0x00,
		0x48, 0x85, 0xc0,
		0x74, 0x06,
		0xb8, 0x01, 0x00, 0x00, 0x00,
		0xc3,
		0xb8, 0x2a, 0x00, 0x00, 0x00,
		0xc3,
	}

	objBytes, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name:  ".text.check_weak_hook",
			Kind:  elf64.SectionText,
			Data:  code,
			Size:  uint64(len(code)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{
					Name:   "check_weak_hook",
					Offset: 0,
					Size:   uint64(len(code)),
					Global: true,
					Weak:   false,
					IsFunc: true,
				},
			},
			Relocs: []elf64.Reloc{
				{
					Offset: 3,
					Symbol: "missing_weak_hook",
					Type:   uint32(elf.R_X86_64_GOTPCREL),
					Addend: -4,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("build weak GOT object: %v", err)
	}

	// Mark `missing_weak_hook` as STB_WEAK in the .symtab entry so linker treats it as weak undef.
	markSymWeak(t, objBytes, "missing_weak_hook")

	weakObjPath := filepath.Join(dir, "weak_hook.o")

	writeErr := os.WriteFile(weakObjPath, objBytes, testFilePerm)
	if writeErr != nil {
		t.Fatalf("write weak_hook.o: %v", writeErr)
	}

	return weakObjPath
}

func markSymWeak(t *testing.T, objBytes []byte, symName string) {
	t.Helper()

	parsed, err := elf.NewFile(bytes.NewReader(objBytes))
	if err != nil {
		t.Fatalf("parse generated obj ELF: %v", err)
	}

	symSec := parsed.Section(".symtab")
	strSec := parsed.Section(".strtab")

	if symSec == nil || strSec == nil {
		t.Fatal("missing .symtab/.strtab in generated object")
	}

	strData, sErr := strSec.Data()
	if sErr != nil {
		t.Fatalf("read .strtab: %v", sErr)
	}

	const symEntSize uint64 = 24

	endOff := symSec.Offset + symSec.Size
	if endOff > uint64(len(objBytes)) {
		t.Fatalf(".symtab out of bounds: end=%d len=%d", endOff, len(objBytes))
	}

	for off := symSec.Offset; off+symEntSize <= endOff; off += symEntSize {
		nameOff := int(objBytes[off]) | int(objBytes[off+1])<<8 | int(objBytes[off+2])<<16 | int(objBytes[off+3])<<24

		if cstrAt(strData, nameOff) == symName {
			objBytes[off+4] = byte(elf.STB_WEAK)<<4 | (objBytes[off+4] & 0x0f)

			return
		}
	}

	t.Fatalf("symbol %q not found in .symtab", symName)
}

func cstrAt(buf []byte, off int) string {
	if off < 0 || off >= len(buf) {
		return ""
	}

	end := off
	for end < len(buf) && buf[end] != 0 {
		end++
	}

	return string(buf[off:end])
}

func testExternalBinaryToolsValidation(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function compute(a: Int64, b: Int64): Int64 {
    const sum = a + b;
    return sum * 2i64;
}

function main() {
    const out = io.stdout();
    fmt.write!(to: out, format: "{v}\n", v: compute(a: 10i64, b: 11i64));
}
`
	dir := t.TempDir()
	fullBin := filepath.Join(dir, "dbg_full")
	splitBin := filepath.Join(dir, "dbg_split")
	splitPath := filepath.Join(dir, "dbg_split.debug")
	dbgFull := dwarf5.LevelFull

	fullOpts := driver.DefaultCompileOptions(nil, nil)
	fullOpts.Mode = mir.ModeDebug
	fullOpts.OutputPath = fullBin
	fullOpts.DebugLevel = &dbgFull
	fullOpts.EmitSFrame = true
	fullOpts.Strip = linker.StripNone

	err := driver.NewCompiler().CompileSource("dbg_app.tmznr", src, nil, fullOpts)
	if err != nil {
		t.Fatalf("compile dbg_full: %v", err)
	}

	splitOpts := fullOpts
	splitOpts.OutputPath = splitBin
	splitOpts.SplitDebugPath = splitPath

	err = driver.NewCompiler().CompileSource("dbg_app.tmznr", src, nil, splitOpts)
	if err != nil {
		t.Fatalf("compile dbg_split: %v", err)
	}

	assertBinaryOutputEq(t, fullBin, "42\n")
	assertBinaryOutputEq(t, splitBin, "42\n")
	verifySplitDebugAndSFrameWithELF(t, splitBin, splitPath)
	verifyWithReadelfIfAvailable(t, fullBin, splitPath)
}

func verifySplitDebugAndSFrameWithELF(t *testing.T, binPath, splitPath string) {
	t.Helper()

	mainELF, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("open main ELF: %v", err)
	}

	defer func() { _ = mainELF.Close() }()

	if mainELF.Section(".sframe") == nil {
		t.Fatalf("expected .sframe section in %s", binPath)
	}

	if mainELF.Section(".gnu_debuglink") == nil {
		t.Fatalf("expected .gnu_debuglink section in %s", binPath)
	}

	splitELF, sErr := elf.Open(splitPath)
	if sErr != nil {
		t.Fatalf("open split debug ELF: %v", sErr)
	}

	defer func() { _ = splitELF.Close() }()

	dwarfData, dErr := splitELF.DWARF()
	if dErr != nil || dwarfData == nil {
		t.Fatalf("split debug DWARF parse failed: %v", dErr)
	}
}

func verifyWithReadelfIfAvailable(t *testing.T, fullBin, splitPath string) {
	t.Helper()

	readelfPath, lookErr := exec.LookPath("readelf")
	if lookErr != nil {
		return
	}

	// #nosec G204 -- readelfPath is resolved via LookPath and fullBin is inside t.TempDir().
	framesOut, framesErr := exec.CommandContext(t.Context(), readelfPath, "--debug-dump=frames", fullBin).CombinedOutput()
	if framesErr != nil {
		t.Fatalf("readelf --debug-dump=frames failed: %v\n%s", framesErr, string(framesOut))
	}

	if !strings.Contains(string(framesOut), "CIE") || !strings.Contains(string(framesOut), "FDE") {
		t.Fatalf("expected CIE and FDE in .eh_frame:\n%s", string(framesOut))
	}

	// #nosec G204 -- readelfPath is resolved via LookPath and splitPath is inside t.TempDir().
	infoOut, infoErr := exec.CommandContext(t.Context(), readelfPath, "--debug-dump=info", splitPath).CombinedOutput()
	if infoErr != nil {
		t.Fatalf("readelf --debug-dump=info on split debug failed: %v\n%s", infoErr, string(infoOut))
	}

	if !strings.Contains(string(infoOut), "DW_TAG_subprogram") {
		t.Fatalf("expected DW_TAG_subprogram in split debug info:\n%s", string(infoOut))
	}
}

func readTempFile(t *testing.T, dir, name string) []byte {
	t.Helper()

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("open root %s: %v", dir, err)
	}

	defer func() {
		closeErr := root.Close()
		if closeErr != nil {
			t.Errorf("close root %s: %v", dir, closeErr)
		}
	}()

	data, readErr := root.ReadFile(name)
	if readErr != nil {
		t.Fatalf("read %s: %v", name, readErr)
	}

	return data
}

func compileInlineToBin(t *testing.T, dir, srcName, src, binName string, mode mir.BuildMode) string {
	t.Helper()

	outPath := filepath.Join(dir, binName)
	opts := driver.DefaultCompileOptions(nil, nil)
	opts.Mode = mode
	opts.OutputPath = outPath

	err := driver.NewCompiler().CompileSource(srcName, src, nil, opts)
	if err != nil {
		t.Fatalf("compile %s: %v", srcName, err)
	}

	return outPath
}

func assertBinaryOutputEq(t *testing.T, binPath, want string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	err := runCompiledBinary(t, binPath, &stdout, &stderr)
	if err != nil {
		t.Fatalf("run %s failed: %v\nstderr:\n%s", binPath, err, stderr.String())
	}

	if stdout.String() != want {
		t.Fatalf("output of %s = %q, want %q", binPath, stdout.String(), want)
	}
}
