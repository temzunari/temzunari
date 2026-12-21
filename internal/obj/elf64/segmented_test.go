package elf64_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"strconv"
	"testing"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	testSegHelperSym = "helper"
	testSegStartSec  = ".text._start"
)

func TestWriteSegmentedObjectValidELF(t *testing.T) {
	t.Parallel()

	sections := buildValidSegmentedSpec()

	raw, err := elf64.WriteSegmentedObject(sections)
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	elfFile, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("debug/elf.NewFile failed: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close elf.File: %v", closeErr)
		}
	}()

	for _, secName := range []string{testSegStartSec, ".text.helper", ".rodata..Lmsg", ".bss.counter"} {
		if elfFile.Section(secName) == nil {
			t.Fatalf("missing expected section %q", secName)
		}
	}

	assertSegmentedSymbols(t, elfFile)
}

func buildValidSegmentedSpec() []elf64.OutputSection {
	return []elf64.OutputSection{
		{
			Name:  testSegStartSec,
			Kind:  elf64.SectionText,
			Data:  []byte{0xe8, 0, 0, 0, 0, 0xc3},
			Size:  6,
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntryLabel, Offset: 0, Size: 6, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 1, Symbol: testSegHelperSym, Type: elf64.RelocTypePLT32, Addend: -4},
			},
		},
		{
			Name:  ".text.helper",
			Kind:  elf64.SectionText,
			Data:  []byte{0x48, 0x8d, 0x05, 0, 0, 0, 0, 0xc3},
			Size:  8,
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testSegHelperSym, Offset: 0, Size: 8, Global: false, Weak: true, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 3, Symbol: ".Lmsg", Type: elf64.RelocTypePC32, Addend: -4},
			},
		},
		{
			Name:  ".rodata..Lmsg",
			Kind:  elf64.SectionRodata,
			Data:  []byte("hello\x00"),
			Size:  6,
			Align: 8,
			Symbols: []elf64.SectionSymbol{
				{Name: ".Lmsg", Offset: 0, Size: 6, Global: false, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name:  ".bss.counter",
			Kind:  elf64.SectionBss,
			Data:  nil,
			Size:  16,
			Align: 8,
			Symbols: []elf64.SectionSymbol{
				{Name: "counter", Offset: 0, Size: 16, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
	}
}

func assertSegmentedSymbols(t *testing.T, elfFile *elf.File) {
	t.Helper()

	syms, err := elfFile.Symbols()
	if err != nil {
		t.Fatalf("read symbols failed: %v", err)
	}

	foundStart := false
	foundHelper := false

	for _, sym := range syms {
		if sym.Name == testEntryLabel && elf.ST_BIND(sym.Info) == elf.STB_GLOBAL {
			foundStart = true
		}

		if sym.Name == testSegHelperSym && elf.ST_BIND(sym.Info) == elf.STB_WEAK {
			foundHelper = true
		}
	}

	if !foundStart || !foundHelper {
		t.Fatalf("expected global %s (%v) and weak %s (%v)", testEntryLabel, foundStart, testSegHelperSym, foundHelper)
	}
}

func TestWriteSegmentedObjectRejectsInvalidSpecs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		sec  elf64.OutputSection
	}{
		{
			name: "empty_name",
			sec: elf64.OutputSection{
				Name: "", Kind: elf64.SectionText, Data: []byte{0xc3}, Size: 1, Align: 16, Symbols: nil, Relocs: nil,
			},
		},
		{
			name: "undef_kind",
			sec: elf64.OutputSection{
				Name: ".bad", Kind: elf64.SectionUndef, Data: nil, Size: 0, Align: 16, Symbols: nil, Relocs: nil,
			},
		},
		{
			name: "non_pow2_align",
			sec: elf64.OutputSection{
				Name: ".text.bad", Kind: elf64.SectionText, Data: []byte{0xc3}, Size: 1, Align: 3, Symbols: nil, Relocs: nil,
			},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := elf64.WriteSegmentedObject([]elf64.OutputSection{testCase.sec})
			if !errors.Is(err, elf64.ErrInvalidObject) {
				t.Fatalf("err = %v, want ErrInvalidObject", err)
			}
		})
	}
}

func TestWriteSegmentedObjectTLSSymbolTypeAndSFrame(t *testing.T) {
	t.Parallel()

	const (
		shtGNUSFrame = elf.SectionType(0x6ffffff4)
		tlsSize      = uint64(8)
	)

	sections := []elf64.OutputSection{
		{
			Name: ".tdata.g_tls", Kind: elf64.SectionTdata,
			Data: []byte{1, 2, 3, 4, 5, 6, 7, 8}, Size: tlsSize, Align: tlsSize,
			Symbols: []elf64.SectionSymbol{
				{Name: "g_tls", Offset: 0, Size: tlsSize, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name: ".tbss.l_tls", Kind: elf64.SectionTbss,
			Data: nil, Size: tlsSize, Align: tlsSize,
			Symbols: []elf64.SectionSymbol{
				{Name: "l_tls", Offset: 0, Size: tlsSize, Global: false, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name: ".sframe", Kind: elf64.SectionSFrame,
			Data: []byte{0xe2, 0xde, 0x03, 0x01}, Size: 4, Align: 8,
			Symbols: nil, Relocs: nil,
		},
	}

	raw, err := elf64.WriteSegmentedObject(sections)
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	elfFile, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("debug/elf.NewFile failed: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close elf.File: %v", closeErr)
		}
	}()

	assertTLSSymbolTypes(t, elfFile, map[string]bool{"g_tls": false, "l_tls": false})

	sframeSec := elfFile.Section(".sframe")
	if sframeSec == nil {
		t.Fatal("missing .sframe section")
	}

	if sframeSec.Type != shtGNUSFrame || sframeSec.Flags&elf.SHF_ALLOC == 0 {
		t.Fatalf(".sframe type=%#x flags=%#x, want SHT_GNU_SFRAME|SHF_ALLOC", sframeSec.Type, sframeSec.Flags)
	}
}

func assertTLSSymbolTypes(t *testing.T, elfFile *elf.File, expected map[string]bool) {
	t.Helper()

	syms, err := elfFile.Symbols()
	if err != nil {
		t.Fatalf("read symbols: %v", err)
	}

	for _, sym := range syms {
		if _, wanted := expected[sym.Name]; !wanted {
			continue
		}

		if elf.ST_TYPE(sym.Info) != elf.STT_TLS {
			t.Fatalf("symbol %q type = %v, want STT_TLS", sym.Name, elf.ST_TYPE(sym.Info))
		}

		expected[sym.Name] = true
	}

	for name, seen := range expected {
		if !seen {
			t.Fatalf("missing expected TLS symbol %q", name)
		}
	}
}

func TestWriteSegmentedObjectSHNXIndexRoundTrip(t *testing.T) {
	t.Parallel()

	const (
		totalPayloadSecs = 65600
		shnLoReserve     = 0xff00
		shnAbsIndex      = 0xfff1
		shnCommonIndex   = 0xfff2
		shnXIndexVal     = 0xffff
		above16BitIndex  = 0x10000
	)

	sections := buildManyOutputSections(totalPayloadSecs, map[int]string{
		1:               testEntryLabel,
		shnLoReserve:    "sym_ff00",
		shnAbsIndex:     "sym_fff1",
		shnCommonIndex:  "sym_fff2",
		shnXIndexVal:    "sym_ffff",
		above16BitIndex: "sym_10000",
	})

	raw, err := elf64.WriteSegmentedObject(sections)
	if err != nil {
		t.Fatalf("WriteSegmentedObject(65600 sections) failed: %v", err)
	}

	assertRawSHNXIndexHeader(t, raw, totalPayloadSecs)
	assertDebugELFReadsSHNXIndex(t, raw)
}

func buildManyOutputSections(count int, namedBySecIdx map[int]string) []elf64.OutputSection {
	sections := make([]elf64.OutputSection, count)
	nop := []byte{0xc3}

	for idx := range count {
		secIdx := idx + 1
		name := ".t." + strconv.Itoa(secIdx)

		var syms []elf64.SectionSymbol
		if symName, ok := namedBySecIdx[secIdx]; ok {
			syms = []elf64.SectionSymbol{
				{Name: symName, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			}
		}

		sections[idx] = elf64.OutputSection{
			Name:    name,
			Kind:    elf64.SectionText,
			Data:    nop,
			Size:    1,
			Align:   1,
			Symbols: syms,
			Relocs:  nil,
		}
	}

	return sections
}

func assertRawSHNXIndexHeader(t *testing.T, raw []byte, payloadCount uint64) {
	t.Helper()

	const (
		metaSecsWithShndx = uint64(6) // null + .symtab + .strtab + .shstrtab + .note.GNU-stack + .symtab_shndx
		shoffFieldStart   = 40
		shnumFieldStart   = 60
		shstrFieldStart   = 62
		shdrSizeOff       = 32
		shdrLinkOff       = 40
		shnXIndexRaw      = uint16(0xffff)
	)

	shnum := binary.LittleEndian.Uint16(raw[shnumFieldStart : shnumFieldStart+2])
	shstrndx := binary.LittleEndian.Uint16(raw[shstrFieldStart : shstrFieldStart+2])

	if shnum != 0 || shstrndx != shnXIndexRaw {
		t.Fatalf("e_shnum=%d e_shstrndx=%#x, want 0 and 0xffff", shnum, shstrndx)
	}

	shoff := binary.LittleEndian.Uint64(raw[shoffFieldStart : shoffFieldStart+8])
	extCount := binary.LittleEndian.Uint64(raw[shoff+shdrSizeOff : shoff+shdrSizeOff+8])
	extShstr := binary.LittleEndian.Uint32(raw[shoff+shdrLinkOff : shoff+shdrLinkOff+4])

	wantCount := payloadCount + metaSecsWithShndx
	if extCount != wantCount {
		t.Fatalf("shdr[0].sh_size = %d, want %d", extCount, wantCount)
	}

	if extShstr == 0 || uint64(extShstr) >= extCount {
		t.Fatalf("invalid shdr[0].sh_link = %d (total=%d)", extShstr, extCount)
	}
}

func assertDebugELFReadsSHNXIndex(t *testing.T, raw []byte) {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("debug/elf.NewFile(SHN_XINDEX) failed: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close elf.File: %v", closeErr)
		}
	}()

	shndxSec := elfFile.SectionByType(elf.SHT_SYMTAB_SHNDX)
	if shndxSec == nil {
		t.Fatal("missing SHT_SYMTAB_SHNDX section")
	}

	shndxData, err := shndxSec.Data()
	if err != nil {
		t.Fatalf("read SHT_SYMTAB_SHNDX failed: %v", err)
	}

	syms, err := elfFile.Symbols()
	if err != nil {
		t.Fatalf("elfFile.Symbols() failed: %v", err)
	}

	verifySHNXIndexSymbols(t, elfFile, syms, shndxData)
}

func verifySHNXIndexSymbols(t *testing.T, elfFile *elf.File, syms []elf.Symbol, shndxData []byte) {
	t.Helper()

	wantBySym := map[string]struct {
		secIdx int
		name   string
	}{
		testEntryLabel: {secIdx: 1, name: ".t.1"},
		"sym_ff00":     {secIdx: 65280, name: ".t.65280"},
		"sym_fff1":     {secIdx: 65521, name: ".t.65521"},
		"sym_fff2":     {secIdx: 65522, name: ".t.65522"},
		"sym_ffff":     {secIdx: 65535, name: ".t.65535"},
		"sym_10000":    {secIdx: 65536, name: ".t.65536"},
	}

	found := 0

	for idx, sym := range syms {
		want, ok := wantBySym[sym.Name]
		if !ok {
			continue
		}

		verifySingleSHNXIndexSym(t, elfFile, idx, sym, shndxData, want.secIdx, want.name)

		found++
	}

	if found != len(wantBySym) {
		t.Fatalf("found %d/%d expected SHN_XINDEX symbols", found, len(wantBySym))
	}
}

func verifySingleSHNXIndexSym(
	t *testing.T,
	elfFile *elf.File,
	idx int,
	sym elf.Symbol,
	shndxData []byte,
	wantSecIdx int,
	wantSecName string,
) {
	t.Helper()

	const (
		shndxWordSize = 4
		shnLoReserve  = 0xff00
	)

	// debug/elf.Symbols skips symbol index 0 (STN_UNDEF), so symtab index is idx+1.
	shndxOff := (idx + 1) * shndxWordSize
	extIdx := int(binary.LittleEndian.Uint32(shndxData[shndxOff : shndxOff+shndxWordSize]))

	resolvedIdx := int(sym.Section)

	if wantSecIdx >= shnLoReserve {
		if sym.Section != elf.SHN_XINDEX {
			t.Fatalf("symbol %q st_shndx = %#x, want SHN_XINDEX", sym.Name, sym.Section)
		}

		resolvedIdx = extIdx
	} else if extIdx != 0 {
		t.Fatalf("symbol %q SHT_SYMTAB_SHNDX entry = %d, want 0 per ELF gABI", sym.Name, extIdx)
	}

	if resolvedIdx != wantSecIdx || elfFile.Sections[resolvedIdx].Name != wantSecName {
		t.Fatalf("symbol %q resolved sec=%d (%q), want %d (%q)",
			sym.Name, resolvedIdx, elfFile.Sections[resolvedIdx].Name, wantSecIdx, wantSecName)
	}
}
