package linker_test

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/executil"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	testObjFilePerm = 0o600
	testEntrySymbol = "_start"
	testMainObjName = "main.o"
)

func TestLinkAndRunMinimalStaticExecutable(t *testing.T) {
	t.Parallel()

	// x86-64: mov eax, 231 (SYS_exit_group); mov edi, 42; syscall; ud2
	code := []byte{
		0xB8, 0xE7, 0x00, 0x00, 0x00,
		0xBF, 0x2A, 0x00, 0x00, 0x00,
		0x0F, 0x05,
		0x0F, 0x0B,
	}

	rawObj, err := elf64.WriteObject(&elf64.Object{
		Text: code, Rodata: nil, Data: nil, BssSize: 0,
		TextAlign: 0, RodataAlign: 0, DataAlign: 0, BssAlign: 0,
		Symbols: []elf64.Symbol{
			{
				Name:    testEntrySymbol,
				Section: elf64.SectionText,
				Offset:  0,
				Size:    uint64(len(code)),
				Global:  true,
				Weak:    false,
				IsFunc:  true,
			},
		},
		Relocs:       nil,
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		t.Fatalf("WriteObject failed: %v", err)
	}

	tempDir := t.TempDir()
	objPath := filepath.Join(tempDir, "exit42.o")
	binPath := filepath.Join(tempDir, "exit42")

	writeErr := os.WriteFile(objPath, rawObj, testObjFilePerm)
	if writeErr != nil {
		t.Fatalf("write obj: %v", writeErr)
	}

	linkErr := linker.LinkContext(t.Context(), minimalTestLinkOptions([]string{objPath}, binPath))
	if linkErr != nil {
		t.Fatalf("linker.Link failed: %v", linkErr)
	}

	runErr := runLinkedTestBinary(t, binPath)

	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 42 {
		t.Fatalf("expected exit code 42, got err=%v", runErr)
	}

	verifyStaticELFWithReadelf(t, binPath)
}

func minimalTestLinkOptions(objPaths []string, binPath string) linker.Options {
	return linker.Options{
		InMemoryObjects: nil,
		ObjectPaths:     objPaths,
		OutputPath:      binPath,
		EntrySymbol:     testEntrySymbol,
		GCSections:      false,
		PIE:             false,
		NoRELRO:         false,
		Strip:           linker.StripNone,
		SplitDebugPath:  "",
		ExtraSections:   nil,
		DWARFBuilder:    nil,
		Report:          nil,
	}
}

func runLinkedTestBinary(t *testing.T, binPath string) error {
	t.Helper()

	err := executil.Run(t.Context(), func() *exec.Cmd {
		// #nosec G204 -- binPath is the freshly linked executable inside t.TempDir().
		return exec.CommandContext(t.Context(), binPath)
	})
	if err != nil {
		return fmt.Errorf("run %s: %w", binPath, err)
	}

	return nil
}

func verifyStaticELFWithReadelf(t *testing.T, binPath string) {
	t.Helper()

	readelfPath, lookErr := exec.LookPath("readelf")
	if lookErr != nil {
		return
	}

	// #nosec G204 -- readelfPath is resolved via LookPath and binPath is inside t.TempDir().
	out, err := exec.CommandContext(t.Context(), readelfPath, "-h", "-l", binPath).CombinedOutput()
	if err != nil {
		t.Fatalf("readelf failed: %v\n%s", err, string(out))
	}

	text := string(out)
	if !strings.Contains(text, "EXEC") || !strings.Contains(text, "GNU_STACK") {
		t.Fatalf("unexpected readelf output:\n%s", text)
	}

	if strings.Contains(text, "INTERP") || strings.Contains(text, "DYNAMIC") {
		t.Fatalf("expected static no-libc executable, got:\n%s", text)
	}
}

func TestLinkMultiObjectCrossCallRodataAndBss(t *testing.T) {
	t.Parallel()

	raw1 := buildMultiObjectMain(t)
	raw2 := buildMultiObjectHelper(t)
	binPath := filepath.Join(t.TempDir(), "multi")

	linkErr := linker.LinkContext(t.Context(), linker.Options{
		InMemoryObjects: []linker.NamedObject{
			{Name: testMainObjName, Bytes: raw1},
			{Name: "helper.o", Bytes: raw2},
		},
		ObjectPaths:    nil,
		OutputPath:     binPath,
		EntrySymbol:    testEntrySymbol,
		GCSections:     false,
		PIE:            false,
		NoRELRO:        false,
		Strip:          linker.StripNone,
		SplitDebugPath: "",
		ExtraSections:  nil,
		DWARFBuilder:   nil,
		Report:         nil,
	})
	if linkErr != nil {
		t.Fatalf("multi-object Link failed: %v", linkErr)
	}

	var stdout bytes.Buffer

	runErr := executil.Run(t.Context(), func() *exec.Cmd {
		stdout.Reset()

		// #nosec G204 -- binPath is inside t.TempDir().
		cmd := exec.CommandContext(t.Context(), binPath)
		cmd.Stdout = &stdout

		return cmd
	})

	var exitErr *exec.ExitError
	if !errors.As(runErr, &exitErr) || exitErr.ExitCode() != 7 {
		t.Fatalf("expected exit code 7, got err=%v", runErr)
	}

	if stdout.String() != "ok!\n" {
		t.Fatalf("stdout = %q, want %q", stdout.String(), "ok!\n")
	}
}

func buildMultiObjectMain(t *testing.T) []byte {
	t.Helper()

	// Object 1: _start calls helper(), writes message from .rodata via write(1, msg, 4),
	// then exits with helper()'s return value.
	// Bytes:
	//   call helper          ; e8 00 00 00 00 (reloc PLT32 at offset 1, addend -4)
	//   mov r12d, eax        ; 41 89 c4
	//   lea rsi, [rip+msg]   ; 48 8d 35 00 00 00 00 (reloc PC32 at offset 11, addend -4)
	//   mov edi, 1           ; bf 01 00 00 00
	//   mov edx, 4           ; ba 04 00 00 00
	//   mov eax, 1           ; b8 01 00 00 00
	//   syscall              ; 0f 05
	//   mov edi, r12d        ; 44 89 e7
	//   mov eax, 231         ; b8 e7 00 00 00
	//   syscall              ; 0f 05
	obj1Code := []byte{
		0xe8, 0x00, 0x00, 0x00, 0x00,
		0x41, 0x89, 0xc4,
		0x48, 0x8d, 0x35, 0x00, 0x00, 0x00, 0x00,
		0xbf, 0x01, 0x00, 0x00, 0x00,
		0xba, 0x04, 0x00, 0x00, 0x00,
		0xb8, 0x01, 0x00, 0x00, 0x00,
		0x0f, 0x05,
		0x44, 0x89, 0xe7,
		0xb8, 0xe7, 0x00, 0x00, 0x00,
		0x0f, 0x05,
	}

	raw, err := elf64.WriteObject(&elf64.Object{
		Text:    obj1Code,
		Rodata:  []byte("ok!\n"),
		Data:        nil,
		BssSize:     0,
		TextAlign:   0,
		RodataAlign: 0,
		DataAlign:   0,
		BssAlign:    0,
		Symbols: []elf64.Symbol{
			{
				Name:    testEntrySymbol,
				Section: elf64.SectionText,
				Offset:  0,
				Size:    uint64(len(obj1Code)),
				Global:  true,
				Weak:    false,
				IsFunc:  true,
			},
			{Name: ".Lmsg", Section: elf64.SectionRodata, Offset: 0, Size: 4, Global: false, Weak: false, IsFunc: false},
		},
		Relocs: []elf64.Reloc{
			{Offset: 1, Symbol: "helper", Type: elf64.RelocTypePLT32, Addend: -4},
			{Offset: 11, Symbol: ".Lmsg", Type: elf64.RelocTypePC32, Addend: -4},
		},
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		t.Fatalf("WriteObject 1 failed: %v", err)
	}

	return raw
}

func buildMultiObjectHelper(t *testing.T) []byte {
	t.Helper()

	// Object 2: helper stores 7 into .bss global `g_val`, reloads it, and returns 7.
	//   lea rcx, [rip+g_val] ; 48 8d 0d 00 00 00 00 (reloc PC32 at offset 3, addend -4)
	//   mov dword [rcx], 7   ; c7 01 07 00 00 00
	//   mov eax, dword [rcx] ; 8b 01
	//   ret                  ; c3
	obj2Code := []byte{
		0x48, 0x8d, 0x0d, 0x00, 0x00, 0x00, 0x00,
		0xc7, 0x01, 0x07, 0x00, 0x00, 0x00,
		0x8b, 0x01,
		0xc3,
	}

	raw, err := elf64.WriteObject(&elf64.Object{
		Text:    obj2Code,
		Rodata:  nil,
		Data:        nil,
		BssSize:     8,
		TextAlign:   0,
		RodataAlign: 0,
		DataAlign:   0,
		BssAlign:    0,
		Symbols: []elf64.Symbol{
			{
				Name: "helper", Section: elf64.SectionText, Offset: 0,
				Size: uint64(len(obj2Code)), Global: true, Weak: false, IsFunc: true,
			},
			{Name: "g_val", Section: elf64.SectionBss, Offset: 0, Size: 4, Global: true, Weak: false, IsFunc: false},
		},
		Relocs: []elf64.Reloc{
			{Offset: 3, Symbol: "g_val", Type: elf64.RelocTypePC32, Addend: -4},
		},
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		t.Fatalf("WriteObject 2 failed: %v", err)
	}

	return raw
}

func TestLinkErrorsUndefinedAndDuplicateSymbols(t *testing.T) {
	t.Parallel()

	t.Run("undefined_symbol", testLinkUndefinedSymbol)
	t.Run("duplicate_strong_symbol", testLinkDuplicateStrongSymbol)
}

func testLinkUndefinedSymbol(t *testing.T) {
	t.Parallel()

	raw, err := elf64.WriteObject(&elf64.Object{
		Text: []byte{0xe8, 0, 0, 0, 0, 0xc3}, Rodata: nil, Data: nil, BssSize: 0,
		TextAlign: 0, RodataAlign: 0, DataAlign: 0, BssAlign: 0,
		Symbols: []elf64.Symbol{
			{Name: testEntrySymbol, Section: elf64.SectionText, Offset: 0, Size: 6, Global: true, Weak: false, IsFunc: true},
		},
		Relocs: []elf64.Reloc{
			{Offset: 1, Symbol: "missing_fn", Type: elf64.RelocTypePLT32, Addend: -4},
		},
		RodataRelocs: nil, DataRelocs: nil,
	})
	if err != nil {
		t.Fatalf("WriteObject failed: %v", err)
	}

	err = linker.Link(linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: "u.o", Bytes: raw}},
		ObjectPaths:     nil,
		OutputPath:      filepath.Join(t.TempDir(), "out"),
		EntrySymbol:     testEntrySymbol,
		GCSections:      false,
		PIE:             false,
		NoRELRO:         false,
		Strip:           linker.StripNone,
		SplitDebugPath:  "",
		ExtraSections:   nil,
		DWARFBuilder:    nil,
		Report:          nil,
	})
	if !errors.Is(err, linker.ErrUndefinedSymbol) {
		t.Fatalf("err = %v, want ErrUndefinedSymbol", err)
	}
}

func testLinkDuplicateStrongSymbol(t *testing.T) {
	t.Parallel()

	raw, err := elf64.WriteObject(&elf64.Object{
		Text: []byte{0xc3}, Rodata: nil, Data: nil, BssSize: 0,
		TextAlign: 0, RodataAlign: 0, DataAlign: 0, BssAlign: 0,
		Symbols: []elf64.Symbol{
			{Name: testEntrySymbol, Section: elf64.SectionText, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
		},
		Relocs: nil, RodataRelocs: nil, DataRelocs: nil,
	})
	if err != nil {
		t.Fatalf("WriteObject failed: %v", err)
	}

	err = linker.Link(linker.Options{
		InMemoryObjects: []linker.NamedObject{
			{Name: "a.o", Bytes: raw},
			{Name: "b.o", Bytes: raw},
		},
		ObjectPaths:    nil,
		OutputPath:     filepath.Join(t.TempDir(), "out"),
		EntrySymbol:    testEntrySymbol,
		GCSections:     false,
		PIE:            false,
		NoRELRO:        false,
		Strip:          linker.StripNone,
		SplitDebugPath: "",
		ExtraSections:  nil,
		DWARFBuilder:   nil,
		Report:         nil,
	})
	if !errors.Is(err, linker.ErrDuplicateSymbol) {
		t.Fatalf("err = %v, want ErrDuplicateSymbol", err)
	}
}
