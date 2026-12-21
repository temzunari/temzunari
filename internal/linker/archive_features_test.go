package linker_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/temzunari/temzunari/internal/asm"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	testArchiveMainSrc = `
.intel_syntax noprefix
.text
.global _start
_start:
    mov rdi, 20
    mov rsi, 22
    call lib_add
    mov rdi, rax
    mov rax, 60
    syscall
`
	testArchiveAddSrc = `
.intel_syntax noprefix
.text
.global lib_add
lib_add:
    mov rax, rdi
    add rax, rsi
    ret
`
	testArchiveUnusedSrc = `
.intel_syntax noprefix
.text
.global unused_sym
unused_sym:
    call nonexistent_symbol_should_not_be_pulled
    ret
`
)

type testArchiveMember struct {
	name string
	syms []string
	data []byte
}

func assembleObjBytes(t *testing.T, name, src string) []byte {
	t.Helper()

	obj, err := asm.Assemble(name, src)
	if err != nil {
		t.Fatalf("assemble %s: %v", name, err)
	}

	raw, err := elf64.WriteObject(obj)
	if err != nil {
		t.Fatalf("encode ELF %s: %v", name, err)
	}

	return raw
}

func buildTestArchive(members []testArchiveMember) []byte {
	var (
		out      bytes.Buffer
		symCount int
		strBytes bytes.Buffer
	)

	out.WriteString("!<arch>\n")

	for _, member := range members {
		symCount += len(member.syms)

		for _, symName := range member.syms {
			strBytes.WriteString(symName)
			strBytes.WriteByte(0)
		}
	}

	symtabSize := 4 + symCount*4 + strBytes.Len()
	symtabPad := symtabSize % 2
	memberStart := 8 + 60 + symtabSize + symtabPad

	memberOffs := make([]uint32, len(members))
	cur := memberStart

	for idx, member := range members {
		memberOffs[idx] = testIntToU32(cur)
		cur += 60 + len(member.data) + (len(member.data) % 2)
	}

	var symtab bytes.Buffer

	writeBigEndianU32(&symtab, testIntToU32(symCount))

	for idx, member := range members {
		for range member.syms {
			writeBigEndianU32(&symtab, memberOffs[idx])
		}
	}

	symtab.Write(strBytes.Bytes())

	writeArHeader(&out, "/", symtab.Len())
	out.Write(symtab.Bytes())

	if symtab.Len()%2 != 0 {
		out.WriteByte('\n')
	}

	for _, member := range members {
		writeArHeader(&out, member.name+"/", len(member.data))
		out.Write(member.data)

		if len(member.data)%2 != 0 {
			out.WriteByte('\n')
		}
	}

	return out.Bytes()
}

func writeBigEndianU32(out *bytes.Buffer, val uint32) {
	var buf [4]byte

	binary.BigEndian.PutUint32(buf[:], val)
	out.Write(buf[:])
}

func testIntToU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func writeArHeader(out *bytes.Buffer, name string, size int) {
	hdr := fmt.Sprintf("%-16s%-12d%-6d%-6d%-8o%-10d`\n", name, 0, 0, 0, 0o644, size)
	out.WriteString(hdr)
}

func TestLinkStaticArchiveAndInitArray(t *testing.T) {
	t.Parallel()

	mainObj := assembleObjBytes(t, "main.s", testArchiveMainSrc)
	addObj := assembleObjBytes(t, "add.s", testArchiveAddSrc)
	unusedObj := assembleObjBytes(t, "unused.s", testArchiveUnusedSrc)

	archBytes := buildTestArchive([]testArchiveMember{
		{name: "add.o", syms: []string{"lib_add"}, data: addObj},
		{name: "unused.o", syms: []string{"unused_sym"}, data: unusedObj},
	})

	dir := t.TempDir()
	archPath := filepath.Join(dir, "libmath.a")

	writeErr := os.WriteFile(archPath, archBytes, testObjFilePerm)
	if writeErr != nil {
		t.Fatalf("write archive: %v", writeErr)
	}

	outBin := filepath.Join(dir, "prog")

	err := linker.Link(linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: testMainObjName, Bytes: mainObj}},
		ObjectPaths:     []string{archPath},
		OutputPath:      outBin,
		EntrySymbol:     testEntrySymbol,
		GCSections:      true,
		PIE:             false,
		NoRELRO:         false,
		Strip:           linker.StripNone,
		SplitDebugPath:  "",
		ExtraSections:   nil,
		DWARFBuilder:    nil,
		Report:          nil,
	})
	if err != nil {
		t.Fatalf("link with archive failed: %v", err)
	}

	runErr := runLinkedTestBinary(t, outBin)

	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 42 {
		t.Fatalf("expected exit code 42, got err=%v", runErr)
	}
}
