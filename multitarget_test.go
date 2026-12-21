package main

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"debug/pe"
	"os"
	"path/filepath"
	"testing"
)

const multiTargetSampleSrc = `function add(a: Int32, b: Int32): Int32 {
    return a + b;
}

function main(): Int32 {
    return add(a: 20i32, b: 22i32);
}
`

func TestMultiTargetSelfHostedBackends(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "multi.tmznr")

	writeErr := os.WriteFile(srcPath, []byte(multiTargetSampleSrc), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write source: %v", writeErr)
	}

	t.Run("aarch64-linux ELF64", func(t *testing.T) {
		t.Parallel()
		verifyELFTarget(t, srcPath, "aarch64-linux", "prog_arm64_linux", elf.EM_AARCH64, false)
	})

	t.Run("aarch64-freestanding ELF64", func(t *testing.T) {
		t.Parallel()
		verifyELFTarget(t, srcPath, "aarch64-freestanding", "prog_arm64_free", elf.EM_AARCH64, false)
	})

	t.Run("x86_64-freestanding ELF64", func(t *testing.T) {
		t.Parallel()
		verifyELFTarget(t, srcPath, "x86_64-freestanding", "prog_x64_free", elf.EM_X86_64, true)
	})

	t.Run("wasm32-freestanding and wasm32-wasi", func(t *testing.T) {
		t.Parallel()
		verifyWasmTargets(t, srcPath)
	})

	t.Run("x86_64-uefi and x86_64-windows PE32+", func(t *testing.T) {
		t.Parallel()
		verifyPETargets(t, srcPath)
	})

	t.Run("aarch64-macos Mach-O 64-bit", func(t *testing.T) {
		t.Parallel()
		verifyMachOTarget(t, srcPath)
	})
}

func compileMultiTargetArtifact(t *testing.T, srcPath, outDir, targetStr, fileName string) string {
	t.Helper()

	outPath := filepath.Join(outDir, fileName)

	var stdout, stderr bytes.Buffer

	err := run([]string{compileSubcommand, srcPath, "-o", outPath, "--target=" + targetStr}, &stdout, &stderr)
	if err != nil {
		t.Fatalf("compile --target=%s failed: %v\nstderr:\n%s", targetStr, err, stderr.String())
	}

	return outPath
}

func verifyELFTarget(
	t *testing.T,
	srcPath, targetStr, fileName string,
	wantMachine elf.Machine,
	requireExec bool,
) {
	t.Helper()

	outPath := compileMultiTargetArtifact(t, srcPath, t.TempDir(), targetStr, fileName)

	elfFile, err := elf.Open(outPath)
	if err != nil {
		t.Fatalf("elf.Open: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close ELF %s: %v", outPath, closeErr)
		}
	}()

	if elfFile.Machine != wantMachine {
		t.Fatalf("machine = %v, want %v", elfFile.Machine, wantMachine)
	}

	if requireExec && elfFile.Type != elf.ET_EXEC {
		t.Fatalf("type = %v, want ET_EXEC", elfFile.Type)
	}
}

func verifyWasmTargets(t *testing.T, srcPath string) {
	t.Helper()

	outDir := t.TempDir()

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

	wasmHeader := []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00}

	for _, tgt := range []string{"wasm32-freestanding", "wasm32-wasi"} {
		fileName := "prog_" + tgt + ".wasm"
		compileMultiTargetArtifact(t, srcPath, outDir, tgt, fileName)

		raw, err := root.ReadFile(fileName)
		if err != nil {
			t.Fatalf("read wasm: %v", err)
		}

		if len(raw) < 16 || !bytes.Equal(raw[:8], wasmHeader) {
			t.Fatalf("%s invalid wasm magic/version: %x", tgt, raw[:min(len(raw), 8)])
		}
	}
}

func verifyPETargets(t *testing.T, srcPath string) {
	t.Helper()

	cases := []struct {
		tgt    string
		subsys uint16
	}{
		{tgt: "x86_64-uefi", subsys: 10},
		{tgt: "x86_64-windows", subsys: 3},
	}

	for _, peCase := range cases {
		verifySinglePETarget(t, srcPath, peCase.tgt, peCase.subsys)
	}
}

func verifySinglePETarget(t *testing.T, srcPath, tgt string, wantSubsys uint16) {
	t.Helper()

	outPath := compileMultiTargetArtifact(t, srcPath, t.TempDir(), tgt, "prog_"+tgt+".efi")

	peFile, err := pe.Open(outPath)
	if err != nil {
		t.Fatalf("pe.Open(%s): %v", tgt, err)
	}

	defer func() {
		closeErr := peFile.Close()
		if closeErr != nil {
			t.Errorf("close PE %s: %v", outPath, closeErr)
		}
	}()

	opt, ok := peFile.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		t.Fatalf("%s expected OptionalHeader64", tgt)
	}

	if opt.Subsystem != wantSubsys {
		t.Fatalf("%s subsystem = %d, want %d", tgt, opt.Subsystem, wantSubsys)
	}
}

func verifyMachOTarget(t *testing.T, srcPath string) {
	t.Helper()

	outPath := compileMultiTargetArtifact(t, srcPath, t.TempDir(), "aarch64-macos", "prog_arm64_macos.o")

	machoFile, err := macho.Open(outPath)
	if err != nil {
		t.Fatalf("macho.Open: %v", err)
	}

	defer func() {
		closeErr := machoFile.Close()
		if closeErr != nil {
			t.Errorf("close Mach-O %s: %v", outPath, closeErr)
		}
	}()

	if machoFile.Cpu != macho.CpuArm64 {
		t.Fatalf("cpu = %v, want CpuArm64", machoFile.Cpu)
	}
}
