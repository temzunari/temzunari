package macho_test

import (
	"bytes"
	"debug/macho"
	"testing"

	objmacho "github.com/temzunari/temzunari/internal/obj/macho"
)

func TestWriteObjectParsesWithDebugMachO(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		rodata       []byte
		wantSections int
	}{
		{name: "text_only", rodata: nil, wantSections: 1},
		{name: "text_and_const", rodata: []byte("constdata\x00"), wantSections: 2},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			verifyMachOObject(t, testCase.rodata, testCase.wantSections)
		})
	}
}

func verifyMachOObject(t *testing.T, rodata []byte, wantSections int) {
	t.Helper()

	text := []byte{0xc0, 0x03, 0x5f, 0xd6} // ret (AArch64)
	raw := objmacho.WriteObject(objmacho.Object{
		Text:   text,
		Rodata: rodata,
		Symbols: []objmacho.Symbol{
			{Name: "main", Section: 1, Offset: 0, Global: true},
			{Name: "helper", Section: 1, Offset: 0, Global: false},
		},
	})

	machoFile, err := macho.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("debug/macho.NewFile failed: %v", err)
	}

	defer func() {
		closeErr := machoFile.Close()
		if closeErr != nil {
			t.Errorf("close machoFile: %v", closeErr)
		}
	}()

	if machoFile.Cpu != macho.CpuArm64 || machoFile.Type != macho.TypeObj {
		t.Fatalf("header cpu=%v type=%v, want CpuArm64/TypeObj", machoFile.Cpu, machoFile.Type)
	}

	if len(machoFile.Sections) != wantSections {
		t.Fatalf("sections = %d, want %d", len(machoFile.Sections), wantSections)
	}

	if machoFile.Symtab == nil || len(machoFile.Symtab.Syms) != 2 {
		t.Fatalf("unexpected symtab: %+v", machoFile.Symtab)
	}

	if machoFile.Symtab.Syms[0].Name != "_main" || machoFile.Symtab.Syms[1].Name != "_helper" {
		t.Fatalf("unexpected symbols: %+v", machoFile.Symtab.Syms)
	}
}
