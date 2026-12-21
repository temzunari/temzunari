package asm_test

import (
	"bytes"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/asm"
)

func FuzzAsmDiffGAS(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	f.Add([]byte{7, 6, 5, 4, 3, 2, 1, 0})

	gasPath, lookErr := exec.LookPath("as")
	if lookErr != nil {
		return
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}

		src := buildCanonicalATTSource(data)

		ourObj, err := asm.AssembleELF64("diff.s", src)
		if err != nil {
			t.Fatalf("AssembleELF64 failed on canonical asm:\n%s\nerr=%v", src, err)
		}

		gasObj := assembleWithGAS(t, gasPath, src)

		ourText := extractELFTextSection(t, "temzunari", ourObj)
		gasText := extractELFTextSection(t, "gas", gasObj)

		if !bytes.Equal(ourText, gasText) {
			t.Fatalf(
				"assembled .text mismatch vs GNU as:\nsrc:\n%s\nours (%dB): %x\ngas  (%dB): %x",
				src, len(ourText), ourText, len(gasText), gasText,
			)
		}
	})
}

func buildCanonicalATTSource(data []byte) string {
	const (
		maxInsts = 8
		regCount = 8
	)

	regs64 := [regCount]string{"%rax", "%rcx", "%rdx", "%rbx", "%rsi", "%rdi", "%r8", "%r9"}
	regs32 := [regCount]string{"%eax", "%ecx", "%edx", "%ebx", "%esi", "%edi", "%r8d", "%r9d"}

	var builder strings.Builder

	builder.WriteString(".text\n.globl _start\n_start:\n")

	instCount := int(data[0]%maxInsts) + 1
	for idx := range instCount {
		emitCanonicalATTInst(&builder, data[idx%len(data)], &regs64, &regs32)
	}

	builder.WriteString("\tret\n")

	return builder.String()
}

func emitCanonicalATTInst(builder *strings.Builder, sel byte, regs64, regs32 *[8]string) {
	const (
		regCount = 8
		opCount  = 9
		immMod   = 64
	)

	srcIdx := int(sel>>3) % regCount
	dstIdx := int(sel>>5) % regCount
	imm := strconv.Itoa(int(sel%immMod) + 1)

	switch sel % opCount {
	case 0:
		builder.WriteString("\tcmpq " + regs64[srcIdx] + ", " + regs64[dstIdx] + "\n")
	case 1:
		builder.WriteString("\taddq " + regs64[srcIdx] + ", " + regs64[dstIdx] + "\n")
	case 2:
		builder.WriteString("\tsubq " + regs64[srcIdx] + ", " + regs64[dstIdx] + "\n")
	case 3:
		builder.WriteString("\txorq " + regs64[srcIdx] + ", " + regs64[dstIdx] + "\n")
	case 4:
		builder.WriteString("\tandq " + regs64[srcIdx] + ", " + regs64[dstIdx] + "\n")
	case 5:
		builder.WriteString("\torq " + regs64[srcIdx] + ", " + regs64[dstIdx] + "\n")
	case 6:
		builder.WriteString("\tmovl $" + imm + ", " + regs32[dstIdx] + "\n")
	case 7:
		builder.WriteString("\tpushq " + regs64[srcIdx] + "\n\tpopq " + regs64[dstIdx] + "\n")
	default:
		builder.WriteString("\tnop\n")
	}
}

func assembleWithGAS(t *testing.T, gasPath, src string) []byte {
	t.Helper()

	tmpDir := t.TempDir()
	inPath := filepath.Join(tmpDir, "diff.s")
	outPath := filepath.Join(tmpDir, "diff.o")

	err := os.WriteFile(inPath, []byte(src), testObjFilePerm)
	if err != nil {
		t.Fatalf("write gas input: %v", err)
	}

	// #nosec G204 -- gasPath is resolved via LookPath("as") and paths are inside t.TempDir().
	out, runErr := exec.CommandContext(t.Context(), gasPath, "--64", "-o", outPath, inPath).CombinedOutput()
	if runErr != nil {
		t.Fatalf("GNU as failed: %v\n%s\nsrc:\n%s", runErr, string(out), src)
	}

	// #nosec G304 -- outPath is created inside t.TempDir().
	raw, readErr := os.ReadFile(outPath)
	if readErr != nil {
		t.Fatalf("read gas object: %v", readErr)
	}

	return raw
}

func extractELFTextSection(t *testing.T, label string, raw []byte) []byte {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse %s ELF: %v", label, err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close %s ELF: %v", label, closeErr)
		}
	}()

	sec := elfFile.Section(".text")
	if sec == nil {
		t.Fatalf("%s ELF missing .text section", label)
	}

	data, readErr := sec.Data()
	if readErr != nil {
		t.Fatalf("read %s .text: %v", label, readErr)
	}

	return data
}
