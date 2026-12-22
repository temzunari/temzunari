package asm

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	elfMagic0 byte = 0x7F
	elfMagic1 byte = 'E'
	elfMagic2 byte = 'L'
	elfMagic3 byte = 'F'

	elfClass64   byte   = 2
	elfData2LSB  byte   = 1
	elfVersion1  byte   = 1
	elfOSABISysV byte   = 0
	elfEtRel     uint16 = 1
	elfEmX8664   uint16 = 62
	elfEvCurrent uint32 = 1

	elfHeaderSize  uint16 = 64
	elfShdrSize    uint16 = 64
	elfSymSize     uint64 = 24
	elfRelaSize    uint64 = 24
	elfShdrAlign   uint64 = 8
	elfTableAlign  uint64 = 8
	elfCodeAlign   uint64 = 16
	elfByteAlign   uint64 = 1
	elfNoteAlign   uint64 = 8
	elfRelocShift         = 32
	elfBindShift          = 4
	elfTypeMask           = 0x0F
	elfShnUndef    uint16 = 0
	elfShnLoResv   uint32 = 0xff00
	elfShnXIndex   uint16 = 0xffff

	shtNull        uint32 = 0
	shtProgbits    uint32 = 1
	shtSymtab      uint32 = 2
	shtStrtab      uint32 = 3
	shtRela        uint32 = 4
	shtNote        uint32 = 7
	shtNobits      uint32 = 8
	shtInitArray   uint32 = 14
	shtFiniArray   uint32 = 15
	shtSymtabShndx uint32 = 18

	shfWrite     uint64 = 0x1
	shfAlloc     uint64 = 0x2
	shfExecInstr uint64 = 0x4
	shfMerge     uint64 = 0x10
	shfStrings   uint64 = 0x20
	shfInfoLink  uint64 = 0x40
	shfTLS       uint64 = 0x400

	stbLocal  uint8 = 0
	stbGlobal uint8 = 1
	stbWeak   uint8 = 2

	sttNotype  uint8 = 0
	sttObject  uint8 = 1
	sttFunc    uint8 = 2
	sttSection uint8 = 3
	sttTLS     uint8 = 6

	shndxEntrySize uint64 = 4
	shndxAlign     uint64 = 4
)

type asmReloc struct {
	offset       uint64
	symbol       string
	targetSecIdx int // >= 0 means target section symbol directly
	relType      uint32
	addend       int64
}

type asmSection struct {
	name    string
	shType  uint32
	flags   uint64
	align   uint64
	entsize uint64
	data    []byte
	size    uint64
	relocs  []asmReloc
}

type asmUnitSymbol struct {
	name    string
	secIdx  int // secIdxUndef for undefined symbols (e.g. undefined .weak)
	offset  uint64
	size    uint64
	global  bool
	weak    bool
	isFunc  bool
	isTLS   bool
}

type assembledUnit struct {
	sections []*asmSection
	symbols  []asmUnitSymbol
}

type elfStrTab struct {
	buf     []byte
	offsets map[string]uint32
}

func newELFStrTab() *elfStrTab {
	return &elfStrTab{
		buf:     []byte{0},
		offsets: map[string]uint32{"": 0},
	}
}

func (tab *elfStrTab) add(str string) uint32 {
	if off, ok := tab.offsets[str]; ok {
		return off
	}

	off := clampToU32(len(tab.buf))
	tab.buf = append(tab.buf, str...)
	tab.buf = append(tab.buf, 0)
	tab.offsets[str] = off

	return off
}

type rawELFSym struct {
	name  uint32
	info  uint8
	other uint8
	shndx uint16
	value uint64
	size  uint64
}

type rawELFRela struct {
	offset uint64
	info   uint64
	addend int64
}

type rawELFShdr struct {
	name      uint32
	typ       uint32
	flags     uint64
	addr      uint64
	offset    uint64
	size      uint64
	link      uint32
	info      uint32
	addralign uint64
	entsize   uint64
}

type emittedSecMeta struct {
	sec       *asmSection
	elfIdx    uint32
	nameOff   uint32
	dataOff   uint64
	align     uint64
	hasRela   bool
	relaName  uint32
	relaOff   uint64
	relaBytes []byte
}

type unitMetaLayout struct {
	symtabIdx    uint32
	strtabIdx    uint32
	shstrtabIdx  uint32
	totalCount   uint32
	needXIndex   bool
	symtabName   uint32
	strtabName   uint32
	shstrtabName uint32
	shndxName    uint32
}

func buildUnitMetaLayout(secCount, relaCount int, shstrtab *elfStrTab) unitMetaLayout {
	baseMeta := clampToU32(1 + secCount + relaCount)
	totalCount := baseMeta + opCountThree
	needXIndex := totalCount >= elfShnLoResv

	var shndxName uint32

	if needXIndex {
		totalCount++
		shndxName = shstrtab.add(".symtab_shndx")
	}

	return unitMetaLayout{
		symtabIdx:    baseMeta,
		strtabIdx:    baseMeta + 1,
		shstrtabIdx:  baseMeta + opCountTwo,
		totalCount:   totalCount,
		needXIndex:   needXIndex,
		symtabName:   shstrtab.add(".symtab"),
		strtabName:   shstrtab.add(".strtab"),
		shstrtabName: shstrtab.add(".shstrtab"),
		shndxName:    shndxName,
	}
}

func emitELF64Unit(unit *assembledUnit) ([]byte, error) {
	secs := appendStandardNotes(unit.sections, unit.symbols)
	shstrtab := newELFStrTab()
	prepared, relaCount := prepareEmittedSections(secs, shstrtab)

	strtab := newELFStrTab()
	syms, symShndx, symIndex, firstGlobal := buildUnitSymtab(prepared, unit.symbols, strtab)

	err := encodeUnitRelas(prepared, symIndex)
	if err != nil {
		return nil, err
	}

	symtabBytes := serializeELFSyms(syms)
	meta := buildUnitMetaLayout(len(prepared), relaCount, shstrtab)

	var shndxBytes []byte
	if meta.needXIndex {
		shndxBytes = serializeShndxTable(syms, symShndx)
	}

	var out bytes.Buffer

	out.Write(make([]byte, elfHeaderSize))

	symtabOff, strtabOff, shstrtabOff, shndxOff := writeUnitPayloads(
		&out, prepared, symtabBytes, strtab.buf, shstrtab.buf, shndxBytes,
	)

	padBuffer(&out, elfShdrAlign)
	shoff := lenToUint64(out.Len())

	writeUnitNullShdr(&out, meta.totalCount, meta.shstrtabIdx)
	writeUnitPayloadShdrs(&out, prepared, meta.symtabIdx)
	writeUnitMetaShdrs(
		&out, meta,
		symtabOff, strtabOff, shstrtabOff, shndxOff,
		symtabBytes, strtab.buf, shstrtab.buf, shndxBytes, firstGlobal,
	)

	raw := out.Bytes()
	ehShnum, ehShstrndx := encodeHeaderMeta(meta.totalCount, meta.shstrtabIdx)
	writeUnitELFHeader(raw[:elfHeaderSize], shoff, ehShnum, ehShstrndx)

	return raw, nil
}

func encodeHeaderMeta(totalCount, shstrtabIdx uint32) (uint16, uint16) {
	var ehShnum uint16
	if totalCount < elfShnLoResv {
		ehShnum = uint16(totalCount)
	}

	ehShstrndx := elfShnXIndex
	if shstrtabIdx < elfShnLoResv {
		ehShstrndx = uint16(shstrtabIdx)
	}

	return ehShnum, ehShstrndx
}

func appendStandardNotes(input []*asmSection, syms []asmUnitSymbol) []*asmSection {
	hasCET := false
	hasGnuStack := false

	for _, sec := range input {
		if sec.name == ".note.gnu.property" {
			hasCET = true
		}

		if sec.name == secGNUStack {
			hasGnuStack = true
		}
	}

	out := make([]*asmSection, 0, len(input)+opCountTwo)
	out = append(out, input...)

	if !hasCET && unitAllExecEntriesHaveEndbr64(input, syms) {
		cetBytes := elf64.BuildGNUPropertyCETNote(
			elf64.GNUPropertyX86Feature1IBT | elf64.GNUPropertyX86Feature1SHSTK,
		)
		out = append(out, &asmSection{
			name:    ".note.gnu.property",
			shType:  shtNote,
			flags:   shfAlloc,
			align:   elfNoteAlign,
			entsize: 0,
			data:    cetBytes,
			size:    uint64(len(cetBytes)),
			relocs:  nil,
		})
	}

	if !hasGnuStack {
		out = append(out, &asmSection{
			name:    secGNUStack,
			shType:  shtProgbits,
			flags:   0,
			align:   elfByteAlign,
			entsize: 0,
			data:    nil,
			size:    0,
			relocs:  nil,
		})
	}

	return out
}

func prepareEmittedSections(secs []*asmSection, shstrtab *elfStrTab) ([]emittedSecMeta, int) {
	prepared := make([]emittedSecMeta, len(secs))
	relaCount := 0

	for idx, sec := range secs {
		align := resolveEmittedAlign(sec)
		hasRela := len(sec.relocs) > 0

		var relaName uint32
		if hasRela {
			relaName = shstrtab.add(makeRelaSecName(sec.name))
			relaCount++
		}

		prepared[idx] = emittedSecMeta{
			sec:       sec,
			elfIdx:    clampToU32(idx + 1),
			nameOff:   shstrtab.add(sec.name),
			dataOff:   0,
			align:     align,
			hasRela:   hasRela,
			relaName:  relaName,
			relaOff:   0,
			relaBytes: nil,
		}
	}

	return prepared, relaCount
}

func resolveEmittedAlign(sec *asmSection) uint64 {
	if sec.align != 0 {
		return sec.align
	}

	switch {
	case sec.flags&shfExecInstr != 0:
		return elfCodeAlign
	case sec.shType == shtNote:
		return elfNoteAlign
	default:
		return elfByteAlign
	}
}

func makeRelaSecName(secName string) string {
	return string([]byte{'.', 'r', 'e', 'l', 'a'}) + secName
}

func buildUnitSymtab(
	prepared []emittedSecMeta,
	unitSyms []asmUnitSymbol,
	strtab *elfStrTab,
) ([]rawELFSym, []uint32, map[string]uint32, uint32) {
	syms, shndx := initUnitSectionSyms(prepared)
	symIndex := make(map[string]uint32, len(unitSyms))

	var nonLocals []asmUnitSymbol

	for _, sym := range unitSyms {
		if sym.global || sym.weak || sym.secIdx < 0 {
			nonLocals = append(nonLocals, sym)

			continue
		}

		syms, shndx = appendUnitSymEntry(syms, shndx, symIndex, sym, prepared, strtab)
	}

	firstGlobal := clampToU32(len(syms))

	for _, sym := range nonLocals {
		syms, shndx = appendUnitSymEntry(syms, shndx, symIndex, sym, prepared, strtab)
	}

	syms, shndx = appendUnitUndefRelocSyms(syms, shndx, symIndex, prepared, strtab)

	return syms, shndx, symIndex, firstGlobal
}

func initUnitSectionSyms(prepared []emittedSecMeta) ([]rawELFSym, []uint32) {
	syms := make([]rawELFSym, 0, 1+len(prepared))
	shndx := make([]uint32, 0, 1+len(prepared))

	syms = append(syms, rawELFSym{name: 0, info: 0, other: 0, shndx: elfShnUndef, value: 0, size: 0})
	shndx = append(shndx, 0)

	for idx := range prepared {
		secELFIdx := prepared[idx].elfIdx
		syms = append(syms, rawELFSym{
			name:  0,
			info:  makeSymInfo(stbLocal, sttSection),
			other: 0,
			shndx: encodeELFShndx(secELFIdx),
			value: 0,
			size:  0,
		})

		shndx = append(shndx, secELFIdx)
	}

	return syms, shndx
}

func appendUnitSymEntry(
	syms []rawELFSym,
	shndx []uint32,
	symIndex map[string]uint32,
	sym asmUnitSymbol,
	prepared []emittedSecMeta,
	strtab *elfStrTab,
) ([]rawELFSym, []uint32) {
	symIdx := clampToU32(len(syms))
	elfSym, secNum := convertUnitSym(sym, prepared, strtab)
	syms = append(syms, elfSym)
	shndx = append(shndx, secNum)
	symIndex[sym.name] = symIdx

	return syms, shndx
}

func appendUnitUndefRelocSyms(
	syms []rawELFSym,
	shndx []uint32,
	symIndex map[string]uint32,
	prepared []emittedSecMeta,
	strtab *elfStrTab,
) ([]rawELFSym, []uint32) {
	for idx := range prepared {
		for _, rel := range prepared[idx].sec.relocs {
			if rel.targetSecIdx >= 0 || rel.symbol == "" {
				continue
			}

			if _, exists := symIndex[rel.symbol]; exists {
				continue
			}

			symIdx := clampToU32(len(syms))
			syms = append(syms, rawELFSym{
				name:  strtab.add(rel.symbol),
				info:  makeSymInfo(stbGlobal, sttNotype),
				other: 0,
				shndx: elfShnUndef,
				value: 0,
				size:  0,
			})

			shndx = append(shndx, 0)
			symIndex[rel.symbol] = symIdx
		}
	}

	return syms, shndx
}

func convertUnitSym(sym asmUnitSymbol, prepared []emittedSecMeta, strtab *elfStrTab) (rawELFSym, uint32) {
	bind := stbLocal
	if sym.weak {
		bind = stbWeak
	} else if sym.global {
		bind = stbGlobal
	}

	typ := sttObject

	switch {
	case sym.isFunc:
		typ = sttFunc
	case sym.isTLS:
		typ = sttTLS
	case sym.secIdx < 0:
		typ = sttNotype
	}

	var secNum uint32
	if sym.secIdx >= 0 && sym.secIdx < len(prepared) {
		secNum = prepared[sym.secIdx].elfIdx
	}

	return rawELFSym{
		name:  strtab.add(sym.name),
		info:  makeSymInfo(bind, typ),
		other: 0,
		shndx: encodeELFShndx(secNum),
		value: sym.offset,
		size:  sym.size,
	}, secNum
}

func encodeUnitRelas(prepared []emittedSecMeta, symIndex map[string]uint32) error {
	for idx := range prepared {
		if !prepared[idx].hasRela {
			continue
		}

		relas := make([]rawELFRela, 0, len(prepared[idx].sec.relocs))

		for _, rel := range prepared[idx].sec.relocs {
			var symIdx uint32

			if rel.targetSecIdx >= 0 {
				if rel.targetSecIdx >= len(prepared) {
					return fmt.Errorf("%w: relocation target section %d out of range", ErrRelocation, rel.targetSecIdx)
				}

				// Section symbols are placed at symtab index 1..len(prepared).
				symIdx = prepared[rel.targetSecIdx].elfIdx
			} else {
				foundIdx, ok := symIndex[rel.symbol]
				if !ok {
					return fmt.Errorf("%w: relocation symbol %q missing from symtab", ErrRelocation, rel.symbol)
				}

				symIdx = foundIdx
			}

			relas = append(relas, rawELFRela{
				offset: rel.offset,
				info:   (uint64(symIdx) << elfRelocShift) | uint64(rel.relType),
				addend: rel.addend,
			})
		}

		prepared[idx].relaBytes = serializeELFRelas(relas)
	}

	return nil
}

func writeUnitPayloads(
	out *bytes.Buffer,
	prepared []emittedSecMeta,
	symtabBytes, strtabBytes, shstrtabBytes, shndxBytes []byte,
) (uint64, uint64, uint64, uint64) {
	for idx := range prepared {
		if prepared[idx].sec.shType == shtNobits {
			prepared[idx].dataOff = lenToUint64(out.Len())

			continue
		}

		prepared[idx].dataOff = writeAlignedBuf(out, prepared[idx].sec.data, prepared[idx].align)
	}

	for idx := range prepared {
		if !prepared[idx].hasRela {
			continue
		}

		prepared[idx].relaOff = writeAlignedBuf(out, prepared[idx].relaBytes, elfTableAlign)
	}

	symtabOff := writeAlignedBuf(out, symtabBytes, elfTableAlign)
	strtabOff := writeAlignedBuf(out, strtabBytes, elfByteAlign)
	shstrtabOff := writeAlignedBuf(out, shstrtabBytes, elfByteAlign)

	var shndxOff uint64
	if len(shndxBytes) > 0 {
		shndxOff = writeAlignedBuf(out, shndxBytes, shndxAlign)
	}

	return symtabOff, strtabOff, shstrtabOff, shndxOff
}

func writeUnitNullShdr(out *bytes.Buffer, totalCount, shstrtabIdx uint32) {
	var (
		nullSize uint64
		nullLink uint32
	)

	if totalCount >= elfShnLoResv {
		nullSize = uint64(totalCount)
	}

	if shstrtabIdx >= elfShnLoResv {
		nullLink = shstrtabIdx
	}

	writeUnitShdr(out, rawELFShdr{
		name: 0, typ: shtNull, flags: 0, addr: 0, offset: 0,
		size: nullSize, link: nullLink, info: 0, addralign: 0, entsize: 0,
	})
}

func writeUnitPayloadShdrs(out *bytes.Buffer, prepared []emittedSecMeta, symtabIdx uint32) {
	for idx := range prepared {
		meta := &prepared[idx]

		secSize := lenToUint64(len(meta.sec.data))
		if meta.sec.shType == shtNobits {
			secSize = meta.sec.size
		}

		writeUnitShdr(out, rawELFShdr{
			name:      meta.nameOff,
			typ:       meta.sec.shType,
			flags:     meta.sec.flags,
			addr:      0,
			offset:    meta.dataOff,
			size:      secSize,
			link:      0,
			info:      0,
			addralign: meta.align,
			entsize:   meta.sec.entsize,
		})
	}

	for idx := range prepared {
		meta := &prepared[idx]
		if !meta.hasRela {
			continue
		}

		writeUnitShdr(out, rawELFShdr{
			name:      meta.relaName,
			typ:       shtRela,
			flags:     shfInfoLink,
			addr:      0,
			offset:    meta.relaOff,
			size:      lenToUint64(len(meta.relaBytes)),
			link:      symtabIdx,
			info:      meta.elfIdx,
			addralign: elfTableAlign,
			entsize:   elfRelaSize,
		})
	}
}

func writeUnitMetaShdrs(
	out *bytes.Buffer,
	meta unitMetaLayout,
	symtabOff, strtabOff, shstrtabOff, shndxOff uint64,
	symtabBytes, strtabBytes, shstrtabBytes, shndxBytes []byte,
	firstGlobal uint32,
) {
	writeUnitShdr(out, rawELFShdr{
		name: meta.symtabName, typ: shtSymtab, flags: 0, addr: 0,
		offset: symtabOff, size: lenToUint64(len(symtabBytes)),
		link: meta.strtabIdx, info: firstGlobal, addralign: elfTableAlign, entsize: elfSymSize,
	})
	writeUnitShdr(out, rawELFShdr{
		name: meta.strtabName, typ: shtStrtab, flags: 0, addr: 0,
		offset: strtabOff, size: lenToUint64(len(strtabBytes)),
		link: 0, info: 0, addralign: elfByteAlign, entsize: 0,
	})
	writeUnitShdr(out, rawELFShdr{
		name: meta.shstrtabName, typ: shtStrtab, flags: 0, addr: 0,
		offset: shstrtabOff, size: lenToUint64(len(shstrtabBytes)),
		link: 0, info: 0, addralign: elfByteAlign, entsize: 0,
	})

	if meta.needXIndex {
		writeUnitShdr(out, rawELFShdr{
			name: meta.shndxName, typ: shtSymtabShndx, flags: 0, addr: 0,
			offset: shndxOff, size: lenToUint64(len(shndxBytes)),
			link: meta.symtabIdx, info: 0, addralign: shndxAlign, entsize: shndxEntrySize,
		})
	}
}

func serializeELFSyms(syms []rawELFSym) []byte {
	buf := make([]byte, len(syms)*int(elfSymSize))

	for idx, sym := range syms {
		off := idx * int(elfSymSize)
		binary.LittleEndian.PutUint32(buf[off:off+4], sym.name)
		buf[off+4] = sym.info
		buf[off+5] = sym.other
		binary.LittleEndian.PutUint16(buf[off+6:off+8], sym.shndx)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], sym.value)
		binary.LittleEndian.PutUint64(buf[off+16:off+24], sym.size)
	}

	return buf
}

func serializeELFRelas(relas []rawELFRela) []byte {
	buf := make([]byte, len(relas)*int(elfRelaSize))

	for idx, rel := range relas {
		off := idx * int(elfRelaSize)
		binary.LittleEndian.PutUint64(buf[off:off+8], rel.offset)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], rel.info)
		binary.LittleEndian.PutUint64(buf[off+16:off+24], int64ToU64(rel.addend))
	}

	return buf
}

func hasEndbr64At(data []byte, offset uint64) bool {
	const endbr64Len = 4
	if offset > uint64(len(data)) || uint64(len(data))-offset < endbr64Len {
		return false
	}

	return data[offset] == 0xF3 && data[offset+1] == 0x0F &&
		data[offset+2] == 0x1E && data[offset+3] == 0xFA
}

// unitAllExecEntriesHaveEndbr64 verifies that every executable section entry point and
// defined global/function symbol in executable sections begins with an `endbr64` landing pad,
// preventing false Intel CET-IBT claims on uninstrumented hand-written assembly.
func unitAllExecEntriesHaveEndbr64(sections []*asmSection, syms []asmUnitSymbol) bool {
	execChecked, ok := checkExecSectionStartsEndbr64(sections)
	if !ok {
		return false
	}

	symChecked, symOK := checkExecSymbolsEndbr64(sections, syms)
	if !symOK {
		return false
	}

	return execChecked || symChecked
}

func checkExecSectionStartsEndbr64(sections []*asmSection) (bool, bool) {
	checked := false

	for _, sec := range sections {
		if sec.flags&shfExecInstr == 0 || len(sec.data) == 0 {
			continue
		}

		checked = true

		if !hasEndbr64At(sec.data, 0) {
			return false, false
		}
	}

	return checked, true
}

func checkExecSymbolsEndbr64(sections []*asmSection, syms []asmUnitSymbol) (bool, bool) {
	checked := false

	for _, sym := range syms {
		if !sym.global && !sym.isFunc {
			continue
		}

		if sym.secIdx < 0 || sym.secIdx >= len(sections) {
			continue
		}

		sec := sections[sym.secIdx]
		if sec == nil || sec.flags&shfExecInstr == 0 {
			continue
		}

		checked = true

		if !hasEndbr64At(sec.data, sym.offset) {
			return false, false
		}
	}

	return checked, true
}

func serializeShndxTable(syms []rawELFSym, shndx []uint32) []byte {
	buf := make([]byte, len(shndx)*int(shndxEntrySize))

	for idx, secNum := range shndx {
		// Per ELF gABI, SHT_SYMTAB_SHNDX entries must be SHN_UNDEF (0) unless st_shndx == SHN_XINDEX.
		val := uint32(0)
		if idx < len(syms) && syms[idx].shndx == elfShnXIndex {
			val = secNum
		}

		binary.LittleEndian.PutUint32(buf[idx*int(shndxEntrySize):], val)
	}

	return buf
}

func writeAlignedBuf(out *bytes.Buffer, payload []byte, align uint64) uint64 {
	padBuffer(out, align)
	off := lenToUint64(out.Len())
	out.Write(payload)

	return off
}

func padBuffer(out *bytes.Buffer, align uint64) {
	if align <= 1 {
		return
	}

	rem := lenToUint64(out.Len()) % align
	if rem == 0 {
		return
	}

	out.Write(make([]byte, align-rem))
}

func writeUnitShdr(out *bytes.Buffer, shdr rawELFShdr) {
	var buf [elfShdrSize]byte

	binary.LittleEndian.PutUint32(buf[0:4], shdr.name)
	binary.LittleEndian.PutUint32(buf[4:8], shdr.typ)
	binary.LittleEndian.PutUint64(buf[8:16], shdr.flags)
	binary.LittleEndian.PutUint64(buf[16:24], shdr.addr)
	binary.LittleEndian.PutUint64(buf[24:32], shdr.offset)
	binary.LittleEndian.PutUint64(buf[32:40], shdr.size)
	binary.LittleEndian.PutUint32(buf[40:44], shdr.link)
	binary.LittleEndian.PutUint32(buf[44:48], shdr.info)
	binary.LittleEndian.PutUint64(buf[48:56], shdr.addralign)
	binary.LittleEndian.PutUint64(buf[56:64], shdr.entsize)

	out.Write(buf[:])
}

func writeUnitELFHeader(dst []byte, shoff uint64, shnum, shstrndx uint16) {
	dst[0] = elfMagic0
	dst[1] = elfMagic1
	dst[2] = elfMagic2
	dst[3] = elfMagic3
	dst[4] = elfClass64
	dst[5] = elfData2LSB
	dst[6] = elfVersion1
	dst[7] = elfOSABISysV

	binary.LittleEndian.PutUint16(dst[16:18], elfEtRel)
	binary.LittleEndian.PutUint16(dst[18:20], elfEmX8664)
	binary.LittleEndian.PutUint32(dst[20:24], elfEvCurrent)
	binary.LittleEndian.PutUint64(dst[24:32], 0)
	binary.LittleEndian.PutUint64(dst[32:40], 0)
	binary.LittleEndian.PutUint64(dst[40:48], shoff)
	binary.LittleEndian.PutUint32(dst[48:52], 0)
	binary.LittleEndian.PutUint16(dst[52:54], elfHeaderSize)
	binary.LittleEndian.PutUint16(dst[54:56], 0)
	binary.LittleEndian.PutUint16(dst[56:58], 0)
	binary.LittleEndian.PutUint16(dst[58:60], elfShdrSize)
	binary.LittleEndian.PutUint16(dst[60:62], shnum)
	binary.LittleEndian.PutUint16(dst[62:64], shstrndx)
}

func makeSymInfo(bind, typ uint8) uint8 {
	return (bind << elfBindShift) | (typ & elfTypeMask)
}

func encodeELFShndx(secIdx uint32) uint16 {
	if secIdx >= elfShnLoResv {
		return elfShnXIndex
	}

	return uint16(secIdx)
}
