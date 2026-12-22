package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const securityMitigationsSampleSrc = `@thread_local var tl_val: Int64 = 0i64;
var dyn_selector: Int32 = 0i32;

trait Greeter {
    function code(self: *const Self): Int32;
}

type Impl struct {
    n: Int32
}

type AltImpl struct {
    n: Int32
}

implement Greeter for Impl {
    function code(self: *const Self): Int32 {
        return self.n;
    }
}

implement Greeter for AltImpl {
    function code(self: *const Self): Int32 {
        return self.n + 1i32;
    }
}

function run_dyn(g: *const dyn Greeter): Int32 {
    var buf: [4usize]Int32 = [4usize]Int32{1i32, 2i32, 3i32, 4i32};
    return g.code() + buf[0usize];
}

function main(): Int32 {
    tl_val = 40i64;
    var imp = Impl(n: 1i32);
    var alt = AltImpl(n: 2i32);
    var g: *const dyn Greeter = &imp;
    if (dyn_selector != 0i32) {
        g = &alt;
    }
    const r = run_dyn(g: g);
    return Int32.truncate(value: tl_val) + r;
}
`

const stackClashSampleSrc = `function big_frame(x: Int64): Int64 {
    var buf: [2048usize]Int64;
    buf[0usize] = x;
    buf[2047usize] = x + 1i64;
    return buf[0usize] + buf[2047usize];
}

function main(): Int32 {
    const v = big_frame(x: 20i64);
    return Int32.truncate(value: v);
}
`

const stackCanarySmashSrc = `import builtin;

function smash_canary(): Int32 {
    var buf: [8usize]UInt64;
    buf[0usize] = 1u64;
    const base = builtin.slice_ptr<UInt64>(slice: buf[0usize:8usize]);
    // Overwrite stack slots upward through the saved stack canary at -8(%rbp).
    const mp = builtin.ptr_from_addr<UInt64>(addr: base);
    var i = 0usize;
    for (i < 16usize) {
        mp[i] = 0xdeadbeefcafebabeu64;
        i++;
    }
    return 0i32;
}

function main(): Int32 {
    return smash_canary();
}
`

type securityHeaderFlags struct {
	hasPhdr  bool
	hasTLS   bool
	hasRelro bool
	hasProp  bool
	hasStack bool
}

func TestSecurityMitigationsAndTLSHeaders(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "sec.tmznr")

	writeErr := os.WriteFile(srcPath, []byte(securityMitigationsSampleSrc), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write source: %v", writeErr)
	}

	pieBin := filepath.Join(dir, "sec_pie")
	compileSecurityBinary(t, []string{compileSubcommand, srcPath, "-o", pieBin, flagModeDebug}, "PIE")
	verifyStaticPIEHeaders(t, pieBin)
	verifyCETNoteBits(t, pieBin)
	assertBinaryExitCode42(t, pieBin, "PIE")

	// Verify `release-fast` + PIE compiles as ET_DYN and runs with exit code 42.
	fastPieBin := filepath.Join(dir, "sec_fast_pie")
	compileSecurityBinary(t, []string{compileSubcommand, srcPath, "-o", fastPieBin, flagModeFast}, "fast-PIE")
	verifyStaticPIEHeaders(t, fastPieBin)
	verifyCETNoteBits(t, fastPieBin)
	assertBinaryExitCode42(t, fastPieBin, "fast-PIE")

	// Also verify `--no-pie` produces ET_EXEC and runs with exit code 42.
	noPieBin := filepath.Join(dir, "sec_nopie")
	compileSecurityBinary(
		t,
		[]string{compileSubcommand, srcPath, "-o", noPieBin, "--no-pie", flagModeSafe},
		"--no-pie",
	)
	verifyNonPIEHeader(t, noPieBin)
	assertBinaryExitCode42(t, noPieBin, "--no-pie")
}

func TestStackClashProbingAndCanaryTrigger(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	clashSrc := filepath.Join(dir, "clash.tmznr")

	writeErr := os.WriteFile(clashSrc, []byte(stackClashSampleSrc), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write clash source: %v", writeErr)
	}

	clashBin := filepath.Join(dir, "clash_bin")
	compileSecurityBinary(t, []string{compileSubcommand, clashSrc, "-o", clashBin, flagModeSafe}, "clash")
	verifyStackClashProbeBytes(t, clashBin)

	var runOut, runErr bytes.Buffer

	execErr := runCompiledBinary(t, clashBin, &runOut, &runErr)

	var exitErr *exec.ExitError
	if !errors.As(execErr, &exitErr) || exitErr.ExitCode() != 41 {
		t.Fatalf("expected clash binary exit code 41, got err=%v", execErr)
	}

	verifyStackCanaryTriggersOnSmash(t, dir)
}

func verifyStackClashProbeBytes(t *testing.T, binPath string) {
	t.Helper()

	elfFile, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("open clash ELF: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close clash ELF: %v", closeErr)
		}
	}()

	textSec := elfFile.Section(".text")
	if textSec == nil {
		t.Fatalf("missing .text section in %s", binPath)
	}

	code, readErr := textSec.Data()
	if readErr != nil {
		t.Fatalf("read .text: %v", readErr)
	}

	// `sub rsp, 4096` encodes as `48 81 ec 00 10 00 00` in x86-64 machine code.
	subRsp4096 := []byte{0x48, 0x81, 0xec, 0x00, 0x10, 0x00, 0x00}
	if !bytes.Contains(code, subRsp4096) {
		t.Fatalf("expected 4 KiB Stack Clash probe (`sub rsp, 4096`) machine instruction in .text")
	}
}

func verifyStackCanaryTriggersOnSmash(t *testing.T, dir string) {
	t.Helper()

	smashSrc := filepath.Join(dir, "smash.tmznr")

	writeErr := os.WriteFile(smashSrc, []byte(stackCanarySmashSrc), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write smash source: %v", writeErr)
	}

	smashBin := filepath.Join(dir, "smash_bin")
	compileSecurityBinary(t, []string{compileSubcommand, smashSrc, "-o", smashBin, flagModeDebug}, "canary-smash")

	var stdout, stderr bytes.Buffer

	execErr := runCompiledBinary(t, smashBin, &stdout, &stderr)
	if execErr == nil {
		t.Fatalf("expected stack canary smash binary to trap/abort, but it exited 0")
	}

	if !strings.Contains(stderr.String(), "stack") && !strings.Contains(execErr.Error(), "signal") &&
		!strings.Contains(execErr.Error(), "exit status") {
		t.Fatalf("expected stack smash abort, got err=%v stderr=%q", execErr, stderr.String())
	}
}

func compileSecurityBinary(t *testing.T, args []string, label string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	err := run(args, &stdout, &stderr)
	if err != nil {
		t.Fatalf("compile %s failed: %v\nstderr:\n%s", label, err, stderr.String())
	}
}

func verifyStaticPIEHeaders(t *testing.T, binPath string) {
	t.Helper()

	// Verify ELF64 Static-PIE, PT_TLS, PT_GNU_RELRO, PT_GNU_PROPERTY, PT_GNU_STACK, no PT_INTERP.
	elfFile, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("open PIE ELF: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close PIE ELF: %v", closeErr)
		}
	}()

	if elfFile.Type != elf.ET_DYN {
		t.Fatalf("expected ET_DYN (Static-PIE), got %v", elfFile.Type)
	}

	var flags securityHeaderFlags
	for _, prog := range elfFile.Progs {
		inspectSecurityProgHeader(t, prog, &flags)
	}

	if !flags.hasPhdr || !flags.hasTLS || !flags.hasRelro || !flags.hasProp || !flags.hasStack {
		t.Fatalf("missing required ELF program headers: %+v", flags)
	}
}

func verifyCETNoteBits(t *testing.T, binPath string) {
	t.Helper()

	elfFile, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("open ELF for CET check: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close ELF for CET check: %v", closeErr)
		}
	}()

	sec := elfFile.Section(".note.gnu.property")
	if sec == nil {
		t.Fatalf("missing .note.gnu.property section in %s", binPath)
	}

	data, readErr := sec.Data()
	if readErr != nil {
		t.Fatalf("read .note.gnu.property: %v", readErr)
	}

	assertCETNotePayload(t, data)
}

func assertCETNotePayload(t *testing.T, data []byte) {
	t.Helper()

	const (
		ntGnuPropertyType0   = 5
		gnuPropX86FeatureAnd = 0xc0000002
		cetIBTAndSHSTKBits   = 0x3
		minNoteBytes         = 28
	)

	if len(data) < minNoteBytes {
		t.Fatalf("short .note.gnu.property payload: %d bytes", len(data))
	}

	noteType := binary.LittleEndian.Uint32(data[8:12])
	if noteType != ntGnuPropertyType0 || string(data[12:16]) != "GNU\x00" {
		t.Fatalf("unexpected note header: type=%d name=%q", noteType, string(data[12:16]))
	}

	propType := binary.LittleEndian.Uint32(data[16:20])
	propSize := binary.LittleEndian.Uint32(data[20:24])
	propBits := binary.LittleEndian.Uint32(data[24:28])

	if propType != gnuPropX86FeatureAnd || propSize != 4 || (propBits&cetIBTAndSHSTKBits) != cetIBTAndSHSTKBits {
		t.Fatalf("unexpected CET feature property: type=0x%x size=%d bits=0x%x", propType, propSize, propBits)
	}
}

func inspectSecurityProgHeader(t *testing.T, prog *elf.Prog, flags *securityHeaderFlags) {
	t.Helper()

	if prog.Type == elf.PT_INTERP || prog.Type == elf.PT_DYNAMIC {
		t.Fatalf("unexpected dynamic loader header %v in static-PIE binary", prog.Type)
	}

	if prog.Type == elf.PT_PHDR {
		flags.hasPhdr = true
	}

	if prog.Type == elf.PT_TLS {
		flags.hasTLS = true
	}

	if prog.Type == elf.PT_GNU_PROPERTY {
		flags.hasProp = true
	}

	inspectRelroAndStackProg(t, prog, flags)
}

func inspectRelroAndStackProg(t *testing.T, prog *elf.Prog, flags *securityHeaderFlags) {
	t.Helper()

	if prog.Type == elf.PT_GNU_RELRO {
		flags.hasRelro = true

		if prog.Memsz == 0 || prog.Flags&elf.PF_R == 0 {
			t.Fatalf("invalid PT_GNU_RELRO segment: flags=%v memsz=%d", prog.Flags, prog.Memsz)
		}
	}

	if prog.Type == elf.PT_GNU_STACK {
		flags.hasStack = true

		if prog.Flags&elf.PF_X != 0 {
			t.Fatalf("PT_GNU_STACK must be non-executable")
		}
	}
}

func verifyNonPIEHeader(t *testing.T, binPath string) {
	t.Helper()

	elfFile, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("open non-PIE ELF: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close non-PIE ELF: %v", closeErr)
		}
	}()

	if elfFile.Type != elf.ET_EXEC {
		t.Fatalf("expected ET_EXEC with --no-pie, got %v", elfFile.Type)
	}
}

func assertBinaryExitCode42(t *testing.T, binPath, label string) {
	t.Helper()

	var stdout, stderr bytes.Buffer

	runErr := runCompiledBinary(t, binPath, &stdout, &stderr)

	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 42 {
		t.Fatalf("expected exit code 42 for %s, got err=%v", label, runErr)
	}
}

func TestCrashHandlerLiveSIGSEGVBacktrace(t *testing.T) {
	t.Parallel()

	src := `
import builtin;
import std.start;

function deref_null(addr: USize): USize {
    const ptr = builtin.ptr_from_addr<UInt64>(addr: addr);
    return USize.truncate(value: ptr[0usize]);
}

function main(init: start.Init): Int32 {
    _ = init;
    _ = start.install_crash_handler();
    return Int32.truncate(value: deref_null(addr: 0usize));
}
`

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "crash_bt.tmznr")

	writeErr := os.WriteFile(srcPath, []byte(src), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write crash backtrace source: %v", writeErr)
	}

	binPath := filepath.Join(dir, "crash_bt_bin")
	compileSecurityBinary(t, []string{compileSubcommand, srcPath, "-o", binPath, flagModeSafe}, "crash-backtrace")

	var stdout, stderr bytes.Buffer

	runErr := runCompiledBinary(t, binPath, &stdout, &stderr)
	if runErr == nil {
		t.Fatalf("expected SIGSEGV crash exit, got nil (stderr=%q)", stderr.String())
	}

	errText := stderr.String()
	if !strings.Contains(errText, "=== Temzunari Fatal Crash: SIGSEGV") ||
		!strings.Contains(errText, "Stack backtrace:") ||
		!strings.Contains(errText, "#0 0x") {
		t.Fatalf("expected crash handler backtrace in stderr, got:\n%s", errText)
	}
}
