package linker_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/dwarf5"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	testShtGNUSFrame = elf.SectionType(0x6ffffff4)
	testPtGNUSFrame  = elf.ProgType(0x6474e554)
	testSFrameSec    = ".sframe"
	testEhFrameSec   = ".eh_frame"
	testBuildIDSec   = ".note.gnu.build-id"
	testCETPropSec   = ".note.gnu.property"
	testTLSInitSym   = "tls_init"
	testTLSZeroSym   = "tls_zero"
	testRetOpcode    = byte(0xc3)
)

type xindexTarget struct {
	secIdx int
	name   string
}

func TestLinkSHNXIndexOver65280Sections(t *testing.T) {
	t.Parallel()

	const (
		totalPayloadSecs = 65600
		secFF00          = 0xff00
		secFFF1          = 0xfff1 // overlaps SHN_ABS numerically
		secFFF2          = 0xfff2 // overlaps SHN_COMMON numerically
		secFFFF          = 0xffff // overlaps SHN_XINDEX numerically
		sec10000         = 0x10000
	)

	targets := []xindexTarget{
		{secIdx: secFF00, name: "fn_ff00"},
		{secIdx: secFFF1, name: "fn_fff1"},
		{secIdx: secFFF2, name: "fn_fff2"},
		{secIdx: secFFFF, name: "fn_ffff"},
		{secIdx: sec10000, name: "fn_10000"},
	}

	rawObj := buildHighSectionCountObj(t, totalPayloadSecs, targets)

	linked, err := linker.LinkBytes(makeSimpleLinkOptions("xindex.o", rawObj, false, false))
	if err != nil {
		t.Fatalf("LinkBytes(SHN_XINDEX) failed: %v", err)
	}

	verifyLinkedSHNXIndexSymbols(t, linked, targets)
	verifyTruncatedSHNXIndexRejected(t, rawObj)
}

func buildHighSectionCountStart(targets []xindexTarget) (elf64.OutputSection, map[int]string) {
	const callInstLen = 5

	startCode := make([]byte, 0, len(targets)*callInstLen+1)
	startRelocs := make([]elf64.Reloc, 0, len(targets))
	bySecIdx := make(map[int]string, len(targets))

	for _, target := range targets {
		bySecIdx[target.secIdx] = target.name
		relOff := uint64(len(startCode) + 1)
		startCode = append(startCode, 0xe8, 0, 0, 0, 0)
		startRelocs = append(startRelocs, elf64.Reloc{
			Offset: relOff, Symbol: target.name, Type: elf64.RelocTypePLT32, Addend: -4,
		})
	}

	startCode = append(startCode, testRetOpcode)

	return elf64.OutputSection{
		Name: testTextStartSec, Kind: elf64.SectionText,
		Data: startCode, Size: uint64(len(startCode)), Align: 16,
		Symbols: []elf64.SectionSymbol{
			{Name: testEntrySymbol, Offset: 0, Size: uint64(len(startCode)), Global: true, Weak: false, IsFunc: true},
		},
		Relocs: startRelocs,
	}, bySecIdx
}

func buildHighSectionCountObj(t *testing.T, totalSecs int, targets []xindexTarget) []byte {
	t.Helper()

	startSec, bySecIdx := buildHighSectionCountStart(targets)
	sections := make([]elf64.OutputSection, totalSecs)
	sections[0] = startSec
	nop := []byte{testRetOpcode}

	for idx := 1; idx < totalSecs; idx++ {
		secIdx := idx + 1

		var syms []elf64.SectionSymbol
		if name, ok := bySecIdx[secIdx]; ok {
			syms = []elf64.SectionSymbol{
				{Name: name, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			}
		}

		sections[idx] = elf64.OutputSection{
			Name: ".t." + strconv.Itoa(secIdx), Kind: elf64.SectionText,
			Data: nop, Size: 1, Align: 1, Symbols: syms, Relocs: nil,
		}
	}

	rawObj, err := elf64.WriteSegmentedObject(sections)
	if err != nil {
		t.Fatalf("WriteSegmentedObject(65600 sections) failed: %v", err)
	}

	return rawObj
}

func verifyLinkedSHNXIndexSymbols(t *testing.T, linked []byte, targets []xindexTarget) {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(linked))
	if err != nil {
		t.Fatalf("elf.NewFile(linked SHN_XINDEX) failed: %v", err)
	}

	defer closeELFFile(t, elfFile)

	textSec := elfFile.Section(".text")
	if textSec == nil {
		t.Fatal("missing .text section in linked output")
	}

	syms, err := elfFile.Symbols()
	if err != nil {
		t.Fatalf("elfFile.Symbols() failed: %v", err)
	}

	symAddr := make(map[string]uint64, len(syms))
	for _, sym := range syms {
		symAddr[sym.Name] = sym.Value
	}

	seenAddrs := make(map[uint64]string, len(targets))

	for _, target := range targets {
		addr, ok := symAddr[target.name]
		if !ok {
			t.Fatalf("missing linked symbol %q (from section %#x)", target.name, target.secIdx)
		}

		if addr < textSec.Addr || addr >= textSec.Addr+textSec.Size {
			t.Fatalf("symbol %q vaddr=%#x outside .text [%#x, %#x)",
				target.name, addr, textSec.Addr, textSec.Addr+textSec.Size)
		}

		if prev, dup := seenAddrs[addr]; dup {
			t.Fatalf("symbols %q and %q collapsed to same vaddr %#x", prev, target.name, addr)
		}

		seenAddrs[addr] = target.name
	}
}

func verifyTruncatedSHNXIndexRejected(t *testing.T, validObj []byte) {
	t.Helper()

	corrupt := bytes.Clone(validObj)
	shoff := binary.LittleEndian.Uint64(corrupt[40:48])
	shnum := binary.LittleEndian.Uint64(corrupt[shoff+32 : shoff+40])

	const (
		shdrSize       = uint64(64)
		shdrTypeOff    = uint64(4)
		shdrSizeOff    = uint64(32)
		shtSymtabShndx = uint32(18)
	)

	for idx := range shnum {
		base := shoff + idx*shdrSize
		if binary.LittleEndian.Uint32(corrupt[base+shdrTypeOff:base+shdrTypeOff+4]) == shtSymtabShndx {
			binary.LittleEndian.PutUint64(corrupt[base+shdrSizeOff:base+shdrSizeOff+8], 0)

			break
		}
	}

	_, err := linker.LinkBytes(makeSimpleLinkOptions("corrupt_xindex.o", corrupt, false, false))
	if !errors.Is(err, linker.ErrInvalidObject) {
		t.Fatalf("expected ErrInvalidObject for truncated SHT_SYMTAB_SHNDX, got %v", err)
	}
}

func TestSplitDebugPHDRsAndTLSSymType(t *testing.T) {
	t.Parallel()

	rawObj := buildSplitDebugTLSSampleObj(t)
	dir := t.TempDir()
	binPath := filepath.Join(dir, "app")
	dbgPath := filepath.Join(dir, "app.debug")

	opts := linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: "app.o", Bytes: rawObj}},
		ObjectPaths:     nil,
		OutputPath:      binPath,
		EntrySymbol:     testEntrySymbol,
		GCSections:      false,
		PIE:             true,
		NoRELRO:         false,
		Strip:           linker.StripNone,
		SplitDebugPath:  dbgPath,
		ExtraSections: []linker.ExtraSection{
			{Name: testSFrameSec, Data: []byte{0xe2, 0xde, 0x03, 0x01, 0, 0, 0, 0}, Align: 8},
		},
		DWARFBuilder: buildSampleDWARFExtra,
		Report:       nil,
	}

	err := linker.LinkContext(t.Context(), opts)
	if err != nil {
		t.Fatalf("LinkContext(split-debug) failed: %v", err)
	}

	mainBytes := mustReadTempFile(t, dir, "app")
	dbgBytes := mustReadTempFile(t, dir, "app.debug")

	verifyMainTLSSymbols(t, mainBytes)
	verifySplitDebugIntegrity(t, mainBytes, dbgBytes, dbgPath)
}

func mustReadTempFile(t *testing.T, dir, name string) []byte {
	t.Helper()

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("OpenRoot(%q): %v", dir, err)
	}

	defer func() {
		closeErr := root.Close()
		if closeErr != nil {
			t.Errorf("close root: %v", closeErr)
		}
	}()

	data, err := root.ReadFile(name)
	if err != nil {
		t.Fatalf("read %s/%s: %v", dir, name, err)
	}

	return data
}

func buildSplitDebugTLSSampleObj(t *testing.T) []byte {
	t.Helper()

	code := []byte{
		0x64, 0x48, 0x8b, 0x04, 0x25, 0, 0, 0, 0,
		0x64, 0x48, 0x8b, 0x0c, 0x25, 0, 0, 0, 0,
		testRetOpcode,
	}
	cetNote := elf64.BuildGNUPropertyCETNote(elf64.GNUPropertyX86Feature1IBT | elf64.GNUPropertyX86Feature1SHSTK)

	rawObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name: testTextStartSec, Kind: elf64.SectionText, Data: code, Size: uint64(len(code)), Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: uint64(len(code)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 5, Symbol: testTLSInitSym, Type: elf64.RelocTypeTPOFF32, Addend: 0},
				{Offset: 14, Symbol: testTLSZeroSym, Type: elf64.RelocTypeTPOFF32, Addend: 0},
			},
		},
		{
			Name: ".data.g", Kind: elf64.SectionData, Data: []byte{1, 2, 3, 4, 5, 6, 7, 8}, Size: 8, Align: 8,
			Symbols: []elf64.SectionSymbol{
				{Name: "g_data", Offset: 0, Size: 8, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name: ".tdata.tls_init", Kind: elf64.SectionTdata, Data: []byte{9, 8, 7, 6, 5, 4, 3, 2}, Size: 8, Align: 8,
			Symbols: []elf64.SectionSymbol{
				{Name: testTLSInitSym, Offset: 0, Size: 8, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name: ".tbss.tls_zero", Kind: elf64.SectionTbss, Data: nil, Size: 16, Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testTLSZeroSym, Offset: 0, Size: 16, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name: testCETPropSec, Kind: elf64.SectionNoteProperty,
			Data: cetNote, Size: uint64(len(cetNote)), Align: 8, Symbols: nil, Relocs: nil,
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	return rawObj
}

func buildSampleDWARFExtra(textVAddr, textSize uint64, _ map[string]uint64) []linker.ExtraSection {
	unit := dwarf5.Unit{
		Producer: "temzunari",
		CompDir:  "/src",
		MainFile: "app.tmznr",
		Files:    []string{"app.tmznr"},
		LowPC:    textVAddr,
		HighPC:   textVAddr + textSize,
		Types: []dwarf5.TypeInfo{
			{Kind: dwarf5.TypeBase, Name: "Int64", ByteSize: 8, Encoding: dwarf5.EncSigned, ElemType: -1, Fields: nil},
		},
		Funcs: []dwarf5.FuncInfo{
			{
				Name: testEntrySymbol, LinkageName: testEntrySymbol, FileIdx: 0, Line: 1,
				LowPC: textVAddr, HighPC: textVAddr + textSize, RetTypeIdx: 0, Vars: nil, Lines: nil,
			},
		},
	}
	secs := dwarf5.Build(unit, dwarf5.LevelFull)

	return []linker.ExtraSection{
		{Name: ".debug_line", Data: secs.DebugLine, Align: 1},
		{Name: ".debug_line_str", Data: secs.DebugLineStr, Align: 1},
		{Name: ".debug_info", Data: secs.DebugInfo, Align: 1},
		{Name: ".debug_abbrev", Data: secs.DebugAbbrev, Align: 1},
		{Name: ".debug_str", Data: secs.DebugStr, Align: 1},
		{Name: ".debug_loclists", Data: secs.DebugLoclists, Align: 1},
		{Name: ".debug_names", Data: secs.DebugNames, Align: 1},
	}
}

func verifyMainTLSSymbols(t *testing.T, elfBytes []byte) {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(elfBytes))
	if err != nil {
		t.Fatalf("elf.NewFile(main) failed: %v", err)
	}

	defer closeELFFile(t, elfFile)

	for _, secName := range []string{".tdata", ".tbss"} {
		sec := elfFile.Section(secName)
		if sec == nil || sec.Flags&elf.SHF_TLS == 0 {
			t.Fatalf("expected SHF_TLS section %q, got %v", secName, sec)
		}
	}

	assertLinkedTLSSymEntries(t, elfFile, map[string]string{
		testTLSInitSym: ".tdata",
		testTLSZeroSym: ".tbss",
	})
}

func assertLinkedTLSSymEntries(t *testing.T, elfFile *elf.File, wantSec map[string]string) {
	t.Helper()

	syms, err := elfFile.Symbols()
	if err != nil {
		t.Fatalf("read main symbols: %v", err)
	}

	seen := 0

	for _, sym := range syms {
		secName, wanted := wantSec[sym.Name]
		if !wanted {
			continue
		}

		if elf.ST_TYPE(sym.Info) != elf.STT_TLS {
			t.Fatalf("linked symbol %q type = %v, want STT_TLS", sym.Name, elf.ST_TYPE(sym.Info))
		}

		if gotSec := elfFile.Sections[sym.Section].Name; gotSec != secName {
			t.Fatalf("linked TLS symbol %q section = %q, want %q", sym.Name, gotSec, secName)
		}

		seen++
	}

	if seen != len(wantSec) {
		t.Fatalf("found %d/%d TLS symbols in linked .symtab", seen, len(wantSec))
	}
}

func verifySplitDebugIntegrity(t *testing.T, mainBytes, dbgBytes []byte, dbgPath string) {
	t.Helper()

	mainELF, err := elf.NewFile(bytes.NewReader(mainBytes))
	if err != nil {
		t.Fatalf("elf.NewFile(main): %v", err)
	}

	defer closeELFFile(t, mainELF)

	dbgELF, err := elf.NewFile(bytes.NewReader(dbgBytes))
	if err != nil {
		t.Fatalf("elf.NewFile(debug): %v", err)
	}

	defer closeELFFile(t, dbgELF)

	fileLen := uint64(len(dbgBytes))

	verifySplitDebugPhdrs(t, dbgELF, dbgBytes, mainELF, fileLen)
	verifySplitDebugSections(t, dbgELF, fileLen)

	dwarfData, err := dbgELF.DWARF()
	if err != nil || dwarfData == nil {
		t.Fatalf("split debug DWARF() failed: %v", err)
	}

	verifySplitDebugWithReadelf(t, dbgPath)
}

func verifySplitDebugPhdrs(t *testing.T, dbgELF *elf.File, dbgBytes []byte, mainELF *elf.File, fileLen uint64) {
	t.Helper()

	const ptGNUProperty = elf.ProgType(0x6474e553)

	mainBuildID := mustReadSectionData(t, mainELF, testBuildIDSec)
	mainCET := mustReadSectionData(t, mainELF, testCETPropSec)

	sawNote := false
	sawCET := false

	for idx, prog := range dbgELF.Progs {
		if prog.Off > fileLen || prog.Filesz > fileLen-prog.Off {
			t.Fatalf("split debug PHDR[%d] (%v) out of file bounds: off=%#x filesz=%#x fileLen=%#x",
				idx, prog.Type, prog.Off, prog.Filesz, fileLen)
		}

		if prog.Type == elf.PT_NOTE {
			sawNote = true

			assertBytesEqual(t, "PT_NOTE", dbgBytes[prog.Off:prog.Off+prog.Filesz], mainBuildID)
		}

		if prog.Type == ptGNUProperty {
			sawCET = true

			assertBytesEqual(t, "PT_GNU_PROPERTY", dbgBytes[prog.Off:prog.Off+prog.Filesz], mainCET)
		}
	}

	if !sawNote || !sawCET {
		t.Fatalf("expected PT_NOTE (%v) and PT_GNU_PROPERTY (%v) in split debug file", sawNote, sawCET)
	}
}

func mustReadSectionData(t *testing.T, elfFile *elf.File, secName string) []byte {
	t.Helper()

	data, err := elfFile.Section(secName).Data()
	if err != nil {
		t.Fatalf("read section %q: %v", secName, err)
	}

	return data
}

func assertBytesEqual(t *testing.T, label string, got, want []byte) {
	t.Helper()

	if !bytes.Equal(got, want) {
		t.Fatalf("split debug %s payload mismatch with main executable", label)
	}
}

func verifySplitDebugSections(t *testing.T, dbgELF *elf.File, fileLen uint64) {
	t.Helper()

	for _, name := range []string{".text", ".rodata", ".data", testSFrameSec} {
		sec := dbgELF.Section(name)
		if sec == nil {
			t.Fatalf("split debug missing stripped section %q", name)
		}

		if sec.Type != elf.SHT_NOBITS {
			t.Fatalf("split debug section %q type = %v, want SHT_NOBITS", name, sec.Type)
		}

		if sec.Offset > fileLen {
			t.Fatalf("split debug section %q offset=%#x exceeds fileLen=%#x", name, sec.Offset, fileLen)
		}
	}
}

func verifySplitDebugWithReadelf(t *testing.T, dbgPath string) {
	t.Helper()

	readelfPath, lookErr := exec.LookPath("readelf")
	if lookErr != nil {
		return
	}

	// #nosec G204 -- readelfPath comes from LookPath and dbgPath is inside t.TempDir().
	out, err := exec.CommandContext(t.Context(), readelfPath, "-l", "-S", "-n", dbgPath).CombinedOutput()
	if err != nil {
		t.Fatalf("readelf failed on split debug file: %v\n%s", err, string(out))
	}

	if strings.Contains(string(out), "Error:") || strings.Contains(string(out), "Warning:") {
		t.Fatalf("readelf reported issues on split debug file:\n%s", string(out))
	}
}

func TestLinkHighAlignmentOver4KiB(t *testing.T) {
	t.Parallel()

	t.Run("text_data_rodata_bss_over_4k", testHighAlignAllSegments)
	t.Run("bss_only_over_4k", testHighAlignBssOnlySegment)
}

func buildHighAlignSampleObj(t *testing.T, align8K, align16K, align64 uint64) []byte {
	t.Helper()

	rawObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name: testTextStartSec, Kind: elf64.SectionText, Data: []byte{testRetOpcode}, Size: 1, Align: align8K,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name: ".rodata.big", Kind: elf64.SectionRodata, Data: []byte("aligned"), Size: 7, Align: align8K,
			Symbols: nil, Relocs: nil,
		},
		{
			Name: ".data.big", Kind: elf64.SectionData, Data: []byte{1, 2, 3, 4}, Size: 4, Align: align16K,
			Symbols: nil, Relocs: nil,
		},
		{
			Name: ".bss.big", Kind: elf64.SectionBss, Data: nil, Size: 32, Align: align16K,
			Symbols: nil, Relocs: nil,
		},
		{
			Name: ".eh_frame.big", Kind: elf64.SectionEhFrame, Data: buildValidEhFrame(t, testEntrySymbol),
			Size: 0, Align: align64, Symbols: nil,
			Relocs: []elf64.Reloc{{Offset: 32, Symbol: testEntrySymbol, Type: elf64.RelocTypePC32, Addend: 0}},
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	return rawObj
}

func testHighAlignAllSegments(t *testing.T) {
	t.Parallel()

	const (
		align8K  = uint64(8192)
		align16K = uint64(16384)
		align64  = uint64(64)
	)

	rawObj := buildHighAlignSampleObj(t, align8K, align16K, align64)

	linked, err := linker.LinkBytes(makeSimpleLinkOptions("align.o", rawObj, false, false))
	if err != nil {
		t.Fatalf("LinkBytes(high align) failed: %v", err)
	}

	elfFile, err := elf.NewFile(bytes.NewReader(linked))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}

	defer closeELFFile(t, elfFile)

	wantAligns := map[string]uint64{
		".text":        align8K,
		".rodata":      align8K,
		".data":        align16K,
		".bss":         align16K,
		testEhFrameSec: align64,
	}

	for name, wantAlign := range wantAligns {
		sec := elfFile.Section(name)
		if sec == nil {
			t.Fatalf("missing section %q", name)
		}

		if sec.Addralign < wantAlign {
			t.Fatalf("section %q sh_addralign=%d, want >= %d", name, sec.Addralign, wantAlign)
		}

		if sec.Addr%wantAlign != 0 {
			t.Fatalf("section %q sh_addr=%#x not aligned to %d", name, sec.Addr, wantAlign)
		}
	}

	assertLoadPhdrAlignment(t, elfFile, align8K, align16K)
}

func testHighAlignBssOnlySegment(t *testing.T) {
	t.Parallel()

	const align16K = uint64(16384)

	rawObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name: testTextStartSec, Kind: elf64.SectionText, Data: []byte{testRetOpcode}, Size: 1, Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name: ".bss.only", Kind: elf64.SectionBss, Data: nil, Size: 64, Align: align16K,
			Symbols: []elf64.SectionSymbol{
				{Name: "bss_only_sym", Offset: 0, Size: 64, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	linked, err := linker.LinkBytes(makeSimpleLinkOptions("bss_align.o", rawObj, false, false))
	if err != nil {
		t.Fatalf("LinkBytes(bss-only high align) failed: %v", err)
	}

	elfFile, err := elf.NewFile(bytes.NewReader(linked))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}

	defer closeELFFile(t, elfFile)

	bssSec := elfFile.Section(".bss")
	if bssSec == nil || bssSec.Addralign < align16K || bssSec.Addr%align16K != 0 {
		t.Fatalf("unexpected .bss section: %+v", bssSec)
	}

	for _, prog := range elfFile.Progs {
		if prog.Type == elf.PT_LOAD && (prog.Vaddr-prog.Off)%prog.Align != 0 {
			t.Fatalf("PT_LOAD violates (p_vaddr - p_offset) %% p_align == 0: %+v", prog)
		}
	}
}

func assertLoadPhdrAlignment(t *testing.T, elfFile *elf.File, minExecAlign, minWriteAlign uint64) {
	t.Helper()

	for _, prog := range elfFile.Progs {
		if prog.Type != elf.PT_LOAD {
			continue
		}

		if (prog.Vaddr-prog.Off)%prog.Align != 0 {
			t.Fatalf("PT_LOAD violates ELF congruence: vaddr=%#x off=%#x align=%d", prog.Vaddr, prog.Off, prog.Align)
		}

		if prog.Flags&elf.PF_X != 0 && prog.Align < minExecAlign {
			t.Fatalf("exec PT_LOAD p_align=%d, want >= %d", prog.Align, minExecAlign)
		}

		if prog.Flags&elf.PF_W != 0 && prog.Align < minWriteAlign {
			t.Fatalf("write PT_LOAD p_align=%d, want >= %d", prog.Align, minWriteAlign)
		}
	}
}

// buildValidEhFrame builds a minimal valid x86-64 `.eh_frame` containing:
// - 24-byte CIE (length=20 -> offset 0..24)
// - 20-byte FDE (length=16 -> offset 24..44, PC32 reloc at offset 32)
// - 4-byte zero terminator (offset 44..48)
// Notice post-strip length is 44 bytes (4 mod 8), exercising DW_CFA_nop padding on merge!
func buildValidEhFrame(t *testing.T, _ string) []byte {
	t.Helper()

	// CIE: length=20 (4B) + CIE_id=0 (4B) + version=1 (1B) + aug="zR\0" (3B) +
	// code_align=1 (1B) + data_align=-8 (1B) + ret_reg=16 (1B) + aug_len=1 (1B) +
	// fde_enc=0x1b (pcrel|sdata4, 1B) + DW_CFA_def_cfa(7, 8) (3B) + DW_CFA_offset(16, 1) (2B) + 2B nop = 24B.
	cie := []byte{
		20, 0, 0, 0,
		0, 0, 0, 0,
		1,
		'z', 'R', 0,
		1, 0x78, 16,
		1, 0x1b,
		0x0c, 7, 8,
		0x90, 1,
		0, 0,
	}

	// FDE: length=16 (4B) + CIE_pointer=28 (4B, points back to byte 0) +
	// pc_begin=0 (4B, reloc at offset 32) + pc_range=4 (4B) + aug_len=0 (1B) + 3B nop = 20B.
	fde := []byte{
		16, 0, 0, 0,
		28, 0, 0, 0,
		0, 0, 0, 0,
		4, 0, 0, 0,
		0,
		0, 0, 0,
	}

	term := []byte{0, 0, 0, 0}

	out := make([]byte, 0, len(cie)+len(fde)+len(term))
	out = append(out, cie...)
	out = append(out, fde...)
	out = append(out, term...)

	return out
}

func TestLinkMultiObjectEhFrameMergeStripsIntermediateTerminators(t *testing.T) {
	t.Parallel()

	eh1 := buildValidEhFrame(t, testEntrySymbol)
	eh2 := buildValidEhFrame(t, "helper_fn")

	obj1, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name: testTextStartSec, Kind: elf64.SectionText, Data: []byte{0x90, 0x90, 0x90, testRetOpcode},
			Size: 4, Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: 4, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name: testEhFrameSec, Kind: elf64.SectionEhFrame, Data: eh1, Size: uint64(len(eh1)), Align: 8,
			Symbols: nil,
			Relocs:  []elf64.Reloc{{Offset: 32, Symbol: testEntrySymbol, Type: elf64.RelocTypePC32, Addend: 0}},
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject(obj1): %v", err)
	}

	obj2, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name: ".text.helper_fn", Kind: elf64.SectionText, Data: []byte{0x90, 0x90, 0x90, testRetOpcode},
			Size: 4, Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: "helper_fn", Offset: 0, Size: 4, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name: testEhFrameSec, Kind: elf64.SectionEhFrame, Data: eh2, Size: uint64(len(eh2)), Align: 8,
			Symbols: nil,
			Relocs:  []elf64.Reloc{{Offset: 32, Symbol: "helper_fn", Type: elf64.RelocTypePC32, Addend: 0}},
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject(obj2): %v", err)
	}

	binPath := filepath.Join(t.TempDir(), "multi_eh")

	linkErr := linker.LinkContext(t.Context(), linker.Options{
		InMemoryObjects: []linker.NamedObject{
			{Name: "a.o", Bytes: obj1},
			{Name: "b.o", Bytes: obj2},
		},
		ObjectPaths: nil, OutputPath: binPath, EntrySymbol: testEntrySymbol,
		GCSections: false, PIE: false, NoRELRO: false, Strip: linker.StripNone,
		SplitDebugPath: "", ExtraSections: nil, DWARFBuilder: nil, Report: nil,
	})
	if linkErr != nil {
		t.Fatalf("LinkContext(multi eh_frame) failed: %v", linkErr)
	}

	verifyMergedEhFrameRecords(t, binPath)
}

func verifyMergedEhFrameRecords(t *testing.T, binPath string) {
	t.Helper()

	elfFile, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("elf.Open: %v", err)
	}

	defer closeELFFile(t, elfFile)

	ehSec := elfFile.Section(testEhFrameSec)
	if ehSec == nil {
		t.Fatal("missing .eh_frame section")
	}

	ehData, err := ehSec.Data()
	if err != nil {
		t.Fatalf("read .eh_frame: %v", err)
	}

	cieCount, fdeCount, termPos := walkEhFrameRecords(t, ehData)
	if cieCount != 2 || fdeCount != 2 {
		t.Fatalf("merged .eh_frame parsed %d CIEs and %d FDEs before terminator, want 2 and 2", cieCount, fdeCount)
	}

	if termPos != len(ehData)-4 {
		t.Fatalf("zero terminator at offset %d, want final 4 bytes (%d)", termPos, len(ehData)-4)
	}

	verifyEhFrameWithReadelf(t, binPath)
}

func walkEhFrameRecords(t *testing.T, data []byte) (int, int, int) {
	t.Helper()

	var (
		cieCount int
		fdeCount int
		pos      int
	)

	for pos+4 <= len(data) {
		recLen := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		if recLen == 0 {
			return cieCount, fdeCount, pos
		}

		if pos+4+recLen > len(data) {
			t.Fatalf("truncated .eh_frame record at offset %d (len=%d total=%d)", pos, recLen, len(data))
		}

		cieID := binary.LittleEndian.Uint32(data[pos+4 : pos+8])
		if cieID == 0 {
			cieCount++
		} else {
			fdeCount++
		}

		pos += 4 + recLen
	}

	t.Fatalf("missing trailing 4-byte zero terminator in .eh_frame (len=%d)", len(data))

	return cieCount, fdeCount, -1
}

func verifyEhFrameWithReadelf(t *testing.T, binPath string) {
	t.Helper()

	readelfPath, lookErr := exec.LookPath("readelf")
	if lookErr != nil {
		return
	}

	// #nosec G204 -- readelfPath comes from LookPath and binPath is inside t.TempDir().
	out, err := exec.CommandContext(t.Context(), readelfPath, "--debug-dump=frames", binPath).CombinedOutput()
	if err != nil {
		t.Fatalf("readelf --debug-dump=frames failed: %v\n%s", err, string(out))
	}

	text := string(out)
	if strings.Count(text, "FDE cie=") < 2 {
		t.Fatalf("expected >= 2 FDE entries in readelf frames dump:\n%s", text)
	}
}

func TestLinkSFrameAllocatedSectionAndProgramHeader(t *testing.T) {
	t.Parallel()

	t.Run("extra_section_promoted_to_allocated_sframe", testSFrameViaExtraSection)
	t.Run("relocatable_object_sframe_with_reloc", testSFrameViaObjectSection)
}

func testSFrameViaExtraSection(t *testing.T) {
	t.Parallel()

	rawObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name: testTextStartSec, Kind: elf64.SectionText, Data: []byte{testRetOpcode}, Size: 1, Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject: %v", err)
	}

	payload := []byte{0xe2, 0xde, 0x03, 0x01, 0x03, 0xf0, 0xf8, 0x00}
	opts := makeSimpleLinkOptions("sf_extra.o", rawObj, false, false)
	opts.ExtraSections = []linker.ExtraSection{{Name: testSFrameSec, Data: payload, Align: 8}}

	var report linker.LinkReport

	opts.Report = &report

	linked, err := linker.LinkBytes(opts)
	if err != nil {
		t.Fatalf("LinkBytes(ExtraSection .sframe) failed: %v", err)
	}

	verifyAllocatedSFrame(t, linked, payload)
}

func testSFrameViaObjectSection(t *testing.T) {
	t.Parallel()

	sframePayload := make([]byte, 16)
	binary.LittleEndian.PutUint16(sframePayload[0:2], 0xdee2)
	sframePayload[2] = 3

	rawObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name: testTextStartSec, Kind: elf64.SectionText, Data: []byte{testRetOpcode}, Size: 1, Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name: testSFrameSec, Kind: elf64.SectionSFrame, Data: sframePayload, Size: uint64(len(sframePayload)), Align: 8,
			Symbols: nil,
			Relocs:  []elf64.Reloc{{Offset: 8, Symbol: testEntrySymbol, Type: elf64.RelocTypePC32, Addend: 0}},
		},
	})
	if err != nil {
		t.Fatalf("WriteSegmentedObject(SectionSFrame): %v", err)
	}

	linked, err := linker.LinkBytes(makeSimpleLinkOptions("sf_obj.o", rawObj, false, true))
	if err != nil {
		t.Fatalf("LinkBytes(SectionSFrame) failed: %v", err)
	}

	elfFile, err := elf.NewFile(bytes.NewReader(linked))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}

	defer closeELFFile(t, elfFile)

	sfSec := verifyAllocatedSFrame(t, linked, nil)
	textSec := elfFile.Section(".text")

	sfData, err := sfSec.Data()
	if err != nil {
		t.Fatalf("read .sframe data: %v", err)
	}

	gotBits := binary.LittleEndian.Uint32(sfData[8:12])
	wantBits := uint32((textSec.Addr - (sfSec.Addr + 8)) & 0xffffffff)

	if gotBits != wantBits {
		t.Fatalf(".sframe PC32 relocation = %#x, want %#x", gotBits, wantBits)
	}
}

func verifyAllocatedSFrame(t *testing.T, linked, wantData []byte) *elf.Section {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(linked))
	if err != nil {
		t.Fatalf("elf.NewFile: %v", err)
	}

	defer closeELFFile(t, elfFile)

	sfSec := findUniqueSFrameSection(t, elfFile)

	if wantData != nil {
		gotData, readErr := sfSec.Data()
		if readErr != nil || !bytes.Equal(gotData, wantData) {
			t.Fatalf(".sframe data mismatch: err=%v got=%x want=%x", readErr, gotData, wantData)
		}
	}

	assertSFrameProgramHeader(t, elfFile, sfSec)

	return sfSec
}

func findUniqueSFrameSection(t *testing.T, elfFile *elf.File) *elf.Section {
	t.Helper()

	var (
		sframeCount int
		sfSec       *elf.Section
	)

	for _, sec := range elfFile.Sections {
		if sec.Name == testSFrameSec {
			sframeCount++
			sfSec = sec
		}
	}

	if sframeCount != 1 || sfSec == nil {
		t.Fatalf("expected exactly 1 .sframe section, got %d", sframeCount)
	}

	if sfSec.Type != testShtGNUSFrame || sfSec.Flags&elf.SHF_ALLOC == 0 || sfSec.Addr == 0 {
		t.Fatalf(".sframe header invalid: type=%#x flags=%#x addr=%#x", sfSec.Type, sfSec.Flags, sfSec.Addr)
	}

	return sfSec
}

func assertSFrameProgramHeader(t *testing.T, elfFile *elf.File, sfSec *elf.Section) {
	t.Helper()

	for _, prog := range elfFile.Progs {
		if prog.Type != testPtGNUSFrame {
			continue
		}

		if prog.Flags != elf.PF_R || prog.Vaddr != sfSec.Addr || prog.Off != sfSec.Offset || prog.Filesz != sfSec.Size {
			t.Fatalf("PT_GNU_SFRAME mismatch: phdr=%+v sec=%+v", prog, sfSec)
		}

		return
	}

	t.Fatal("missing PT_GNU_SFRAME program header")
}

func closeELFFile(t *testing.T, elfFile *elf.File) {
	t.Helper()

	closeErr := elfFile.Close()
	if closeErr != nil {
		t.Errorf("close elf.File: %v", closeErr)
	}
}
