package linker_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"testing"

	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	p0KeepMsgSym      = "keep_msg"
	p0DeadFuncSym     = "p0_dead_fn"
	p0UndefWeakSym    = "undef_weak_fn"
	relocTypeGOTPCREL = uint32(9)
)

func makeSimpleLinkOptions(objName string, objBytes []byte, pie, gcSecs bool) linker.Options {
	return linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: objName, Bytes: objBytes}},
		ObjectPaths:     nil,
		OutputPath:      "",
		EntrySymbol:     testEntrySymbol,
		GCSections:      gcSecs,
		PIE:             pie,
		NoRELRO:         false,
		Strip:           linker.StripNone,
		SplitDebugPath:  "",
		ExtraSections:   nil,
		DWARFBuilder:    nil,
		Report:          nil,
	}
}

func TestStaticPIERejectsTextReloc64(t *testing.T) {
	t.Parallel()

	code := []byte{
		0x48, 0xb8, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00,
		0xc3,
	}

	rawObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name:  testTextStartSec,
			Kind:  elf64.SectionText,
			Data:  code,
			Size:  uint64(len(code)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: uint64(len(code)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 2, Symbol: testEntrySymbol, Type: elf64.RelocType64, Addend: 0},
			},
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	_, err = linker.LinkBytes(makeSimpleLinkOptions("pie_text64.o", rawObj, true, false))
	if err == nil {
		t.Fatal("expected error for R_X86_64_64 inside read-only .text in static-PIE mode")
	}
}

func TestStaticPIEUndefWeakResolvesToZero(t *testing.T) {
	t.Parallel()

	code := []byte{0x48, 0x8b, 0x05, 0x00, 0x00, 0x00, 0x00, 0xc3}
	data := make([]byte, 8)

	rawObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name:  testTextStartSec,
			Kind:  elf64.SectionText,
			Data:  code,
			Size:  uint64(len(code)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: uint64(len(code)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 3, Symbol: p0UndefWeakSym, Type: relocTypeGOTPCREL, Addend: -4},
			},
		},
		{
			Name:  ".data.ptr",
			Kind:  elf64.SectionData,
			Data:  data,
			Size:  8,
			Align: 8,
			Symbols: []elf64.SectionSymbol{
				{Name: "weak_holder", Offset: 0, Size: 8, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: []elf64.Reloc{
				{Offset: 0, Symbol: p0UndefWeakSym, Type: elf64.RelocType64, Addend: 0},
			},
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	rawObj = markUndefinedSymbolWeak(t, rawObj, p0UndefWeakSym)

	elfBytes, err := linker.LinkBytes(makeSimpleLinkOptions("weak_pie.o", rawObj, true, false))
	if err != nil {
		t.Fatalf("Link failed: %v", err)
	}

	verifyUndefWeakNoRelativeReloc(t, elfBytes)
}

func markUndefinedSymbolWeak(t *testing.T, objBytes []byte, targetName string) []byte {
	t.Helper()

	out := bytes.Clone(objBytes)

	elfFile, err := elf.NewFile(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close elfFile: %v", closeErr)
		}
	}()

	symSec := elfFile.Section(".symtab")
	strSec := elfFile.Section(".strtab")

	strData, err := strSec.Data()
	if err != nil {
		t.Fatalf("read .strtab: %v", err)
	}

	const symEntSize = 24
	for off := uint64(0); off+symEntSize <= symSec.Size; off += symEntSize {
		base := symSec.Offset + off
		nameOff := binary.LittleEndian.Uint32(out[base : base+4])
		end := nameOff

		for int(end) < len(strData) && strData[end] != 0 {
			end++
		}

		if string(strData[nameOff:end]) == targetName {
			out[base+4] = (2 << 4) | (out[base+4] & 0x0f)

			return out
		}
	}

	t.Fatalf("symbol %q not found in .symtab", targetName)

	return out
}

func verifyUndefWeakNoRelativeReloc(t *testing.T, elfBytes []byte) {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(elfBytes))
	if err != nil {
		t.Fatalf("elf.NewFile(linked): %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close elfFile: %v", closeErr)
		}
	}()

	if dynRelSec := elfFile.Section(".rela.dyn"); dynRelSec != nil && dynRelSec.Size != 0 {
		t.Fatalf("expected 0 R_X86_64_RELATIVE relocs for undefined weak symbols, got .rela.dyn size=%d", dynRelSec.Size)
	}
}

func buildEhAndTdataSections(roMsg []byte) []elf64.OutputSection {
	liveCode := []byte{
		0x48, 0x8d, 0x05, 0x00, 0x00, 0x00, 0x00,
		0x64, 0x48, 0x8b, 0x0c, 0x25, 0x00, 0x00, 0x00, 0x00,
		0xc3,
	}
	deadCode := bytes.Repeat([]byte{0x90}, 64)
	tdataVal := make([]byte, 8)
	ehPayload := bytes.Repeat([]byte{0x14, 0x00, 0x00, 0x00}, 6)

	return []elf64.OutputSection{
		{
			Name: testTextStartSec, Kind: elf64.SectionText, Data: liveCode, Size: uint64(len(liveCode)), Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: uint64(len(liveCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 3, Symbol: p0KeepMsgSym, Type: elf64.RelocTypePC32, Addend: -4},
				{Offset: 12, Symbol: "tls_ptr", Type: elf64.RelocTypeTPOFF32, Addend: 0},
			},
		},
		{
			Name: ".text." + p0DeadFuncSym, Kind: elf64.SectionText, Data: deadCode, Size: uint64(len(deadCode)), Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: p0DeadFuncSym, Offset: 0, Size: uint64(len(deadCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name: ".eh_frame." + p0DeadFuncSym, Kind: elf64.SectionEhFrame, Data: ehPayload,
			Size: uint64(len(ehPayload)), Align: 8, Symbols: nil,
			Relocs: []elf64.Reloc{{Offset: 8, Symbol: p0DeadFuncSym, Type: elf64.RelocTypePC32, Addend: 0}},
		},
		{
			Name: ".rodata.keep", Kind: elf64.SectionRodata, Data: roMsg, Size: uint64(len(roMsg)), Align: 8,
			Symbols: []elf64.SectionSymbol{
				{Name: p0KeepMsgSym, Offset: 0, Size: uint64(len(roMsg)), Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name: ".tdata.aligned", Kind: elf64.SectionTdata, Data: tdataVal, Size: 8, Align: 64,
			Symbols: []elf64.SectionSymbol{
				{Name: "tls_ptr", Offset: 0, Size: 8, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: []elf64.Reloc{{Offset: 0, Symbol: p0KeepMsgSym, Type: elf64.RelocType64, Addend: 0}},
		},
	}
}

func TestPerFuncEhFrameGCAndTdataAlignment(t *testing.T) {
	t.Parallel()

	roMsg := []byte("KEEP_ME_RODATA")

	rawObj, err := elf64.WriteSegmentedObject(buildEhAndTdataSections(roMsg))
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	linked, err := linker.LinkBytes(makeSimpleLinkOptions("eh_tls.o", rawObj, false, true))
	if err != nil {
		t.Fatalf("Link failed: %v", err)
	}

	verifyTLSAlignmentAndRodataIntact(t, linked, roMsg)
}

func verifyTLSAlignmentAndRodataIntact(t *testing.T, elfBytes, roMsg []byte) {
	t.Helper()

	if !bytes.Contains(elfBytes, roMsg) {
		t.Fatal(".rodata contents were corrupted by .tdata relocation")
	}

	elfFile, err := elf.NewFile(bytes.NewReader(elfBytes))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close elfFile: %v", closeErr)
		}
	}()

	if ehSec := elfFile.Section(".eh_frame"); ehSec != nil && ehSec.Size > 4 {
		t.Fatalf("expected dead function's .eh_frame.dead_fn to be GC'd, got .eh_frame size=%d", ehSec.Size)
	}

	verifyPTTLSAlign(t, elfFile, 64)
}

func verifyPTTLSAlign(t *testing.T, elfFile *elf.File, minAlign uint64) {
	t.Helper()

	for _, prog := range elfFile.Progs {
		if prog.Type != elf.PT_TLS {
			continue
		}

		if prog.Align < minAlign {
			t.Fatalf("PT_TLS p_align = %d, want >= %d", prog.Align, minAlign)
		}

		if prog.Vaddr%prog.Align != 0 {
			t.Fatalf("PT_TLS p_vaddr (%#x) not aligned to p_align (%d)", prog.Vaddr, prog.Align)
		}

		return
	}

	t.Fatal("expected PT_TLS program header")
}
