package elf64_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	testObjPerm  = 0o600
	testMsgLabel = ".Lmsg"
)

func TestWriteObjectVerifiedByReadelf(t *testing.T) {
	t.Parallel()

	readelfPath, lookErr := exec.LookPath("readelf")
	if lookErr != nil {
		t.Skip("readelf not available in PATH")
	}

	objPath := writeSampleObject(t)

	// #nosec G204 -- readelfPath is resolved via LookPath("readelf") and objPath is in t.TempDir().
	cmd := exec.CommandContext(t.Context(), readelfPath, "-h", "-S", "-s", "-r", objPath)

	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("readelf failed: %v\n%s", runErr, string(output))
	}

	report := string(output)
	for _, want := range []string{
		"ELF64", "REL (Relocatable file)", "Advanced Micro Devices X86-64",
		".text", ".rodata", ".rela.text", ".note.GNU-stack",
		"R_X86_64_PC32", "R_X86_64_PLT32", "_start", testMsgLabel, "external_fn",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("readelf report missing %q:\n%s", want, report)
		}
	}
}

func writeSampleObject(t *testing.T) string {
	t.Helper()

	text := []byte{
		0x48, 0x8D, 0x3D, 0x00, 0x00, 0x00, 0x00,
		0xE8, 0x00, 0x00, 0x00, 0x00,
		0xC3,
	}
	rodata := []byte("hello\n")

	raw, err := elf64.WriteObject(&elf64.Object{
		Text:    text,
		Rodata:  rodata,
		BssSize: 0,
		Symbols: []elf64.Symbol{
			{
				Name: testMsgLabel, Section: elf64.SectionRodata, Offset: 0,
				Size: uint64(len(rodata)), Global: false, IsFunc: false,
			},
			{Name: "_start", Section: elf64.SectionText, Offset: 0, Size: uint64(len(text)), Global: true, IsFunc: true},
		},
		Relocs: []elf64.Reloc{
			{Offset: 3, Symbol: testMsgLabel, Type: elf64.RelocTypePC32, Addend: -4},
			{Offset: 8, Symbol: "external_fn", Type: elf64.RelocTypePLT32, Addend: -4},
		},
	})
	if err != nil {
		t.Fatalf("WriteObject failed: %v", err)
	}

	objPath := filepath.Join(t.TempDir(), "test.o")

	writeErr := os.WriteFile(objPath, raw, testObjPerm)
	if writeErr != nil {
		t.Fatalf("write temp object: %v", writeErr)
	}

	return objPath
}
