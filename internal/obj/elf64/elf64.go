// Package elf64 implements a zero-dependency Pure Go ELF64 relocatable object (`.o`) writer
// targeting x86-64 Linux (System V AMD64 psABI).
package elf64

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// ELF64 format constants per System V ABI and x86-64 psABI.
const (
	elfMagic0 byte = 0x7F
	elfMagic1 byte = 'E'
	elfMagic2 byte = 'L'
	elfMagic3 byte = 'F'

	elfClass64   byte = 2
	elfData2LSB  byte = 1
	elfVersion1  byte = 1
	elfOSABISysV byte = 0

	etRel     uint16 = 1
	emX8664   uint16 = 62
	evCurrent uint32 = 1

	elfHeaderSize uint16 = 64
	shdrEntrySize uint16 = 64
	symEntrySize  uint64 = 24
	relaEntrySize uint64 = 24
	shdrAlign     uint64 = 8
	codeAlign     uint64 = 16
	rodataAlign   uint64 = 16
	tableAlign    uint64 = 8
	byteAlign     uint64 = 1

	shtNull     uint32 = 0
	shtProgbits uint32 = 1
	shtSymtab   uint32 = 2
	shtStrtab   uint32 = 3
	shtRela     uint32 = 4
	shtNote      uint32 = 7
	shtNobits    uint32 = 8
	shtGNUSFrame uint32 = 0x6ffffff4

	shfWrite     uint64 = 0x1
	shfAlloc     uint64 = 0x2
	shfExecInstr uint64 = 0x4
	shfInfoLink  uint64 = 0x40
	shfTLS       uint64 = 0x400

	shnUndef uint16 = 0

	stbLocal  uint8 = 0
	stbGlobal uint8 = 1
	stbWeak   uint8 = 2

	sttNotype  uint8 = 0
	sttObject  uint8 = 1
	sttFunc    uint8 = 2
	sttSection uint8 = 3
	sttTLS     uint8 = 6

	symInfoBindShift = 4
	symInfoTypeMask  = 0x0F
	relocSymShift    = 32

	// RelocType64 is x86-64 psABI R_X86_64_64 (direct 64-bit address relocation).
	RelocType64 uint32 = 1
	// RelocTypePC32 is x86-64 psABI R_X86_64_PC32 (PC-relative 32-bit signed displacement).
	RelocTypePC32 uint32 = 2
	// RelocTypePLT32 is x86-64 psABI R_X86_64_PLT32 (32-bit PLT/PC-relative call relocation).
	RelocTypePLT32 uint32 = 4
	// RelocType32 is x86-64 psABI R_X86_64_32 (unsigned 32-bit direct address relocation).
	RelocType32 uint32 = 10
	// RelocType32S is x86-64 psABI R_X86_64_32S (signed 32-bit direct address relocation).
	RelocType32S uint32 = 11
	// RelocTypeTPOFF32 is x86-64 TLS Local Exec negative 32-bit offset from FS:0.
	RelocTypeTPOFF32 uint32 = 23
	// RelocTypePC64 is x86-64 psABI R_X86_64_PC64 (PC-relative 64-bit signed displacement).
	RelocTypePC64 uint32 = 24

	// GNUPropertyX86Feature1IBT indicates Intel CET Indirect Branch Tracking support.
	GNUPropertyX86Feature1IBT uint32 = 1 << 0
	// GNUPropertyX86Feature1SHSTK indicates Intel CET Shadow Stack support.
	GNUPropertyX86Feature1SHSTK uint32 = 1 << 1

	secIdxNull       uint16 = 0
	secIdxText       uint16 = 1
	secIdxRodata     uint16 = 2
	secIdxData       uint16 = 3
	secIdxBss        uint16 = 4
	secIdxRelaText   uint16 = 5
	secIdxRelaRodata uint16 = 6
	secIdxRelaData   uint16 = 7
	secIdxSymtab     uint16 = 8
	secIdxStrtab     uint16 = 9
	secIdxShstr      uint16 = 10
	secIdxGnuStck    uint16 = 11
	sectionCount     uint16 = 12
)

// ErrInvalidObject indicates malformed input passed to WriteObject.
var ErrInvalidObject = errors.New("invalid ELF64 object specification")

// SectionKind identifies the owning section of a Symbol.
type SectionKind uint8

const (
	// SectionUndef marks an undefined external symbol.
	SectionUndef SectionKind = iota
	// SectionText marks a symbol defined in `.text`.
	SectionText
	// SectionRodata marks a symbol defined in `.rodata`.
	SectionRodata
	// SectionData marks a symbol defined in `.data`.
	SectionData
	// SectionBss marks a symbol defined in `.bss`.
	SectionBss
	// SectionTdata marks a thread-local initialized section (`.tdata`, SHF_TLS).
	SectionTdata
	// SectionTbss marks a thread-local zero-initialized section (`.tbss`, SHF_TLS).
	SectionTbss
	// SectionEhFrame marks a DWARF Call Frame Information section (`.eh_frame`).
	SectionEhFrame
	// SectionNoteProperty marks a `.note.gnu.property` ELF note section (SHT_NOTE).
	SectionNoteProperty
	// SectionSFrame marks a Linux SFrame unwind section (`.sframe`, SHT_GNU_SFRAME, SHF_ALLOC).
	SectionSFrame
)

// BuildGNUPropertyCETNote constructs a 32-byte x86-64 `.note.gnu.property` payload
// advertising GNU_PROPERTY_X86_FEATURE_1_AND with the given feature flags.
func BuildGNUPropertyCETNote(featureBits uint32) []byte {
	const (
		ntGNUPropertyType0    uint32 = 5
		gnuPropX86Feature1And uint32 = 0xc0000002
		gnuNoteNameSize       uint32 = 4
		gnuPropDescSize       uint32 = 16
		gnuPropDataSize       uint32 = 4
		notePayloadSize              = 32
	)

	buf := make([]byte, notePayloadSize)
	binary.LittleEndian.PutUint32(buf[0:4], gnuNoteNameSize) // n_namesz ("GNU\0")
	binary.LittleEndian.PutUint32(buf[4:8], gnuPropDescSize) // n_descsz (1 property padded to 8B)
	binary.LittleEndian.PutUint32(buf[8:12], ntGNUPropertyType0)
	copy(buf[12:16], []byte{'G', 'N', 'U', 0})
	binary.LittleEndian.PutUint32(buf[16:20], gnuPropX86Feature1And)
	binary.LittleEndian.PutUint32(buf[20:24], gnuPropDataSize)
	binary.LittleEndian.PutUint32(buf[24:28], featureBits)
	// buf[28:32] stays 0 (8-byte alignment padding per ELF64 Note ABI).

	return buf
}

// Symbol describes a single symbol definition or reference in an Object.
type Symbol struct {
	Name    string
	Section SectionKind
	Offset  uint64
	Size    uint64
	Global  bool
	Weak    bool
	IsFunc  bool
}

// Reloc describes a single ELF64 relocation entry with explicit addend.
type Reloc struct {
	Offset uint64
	Symbol string
	Type   uint32
	Addend int64
}

// Object holds raw section payloads, symbols, and relocations to serialize as an ELF64 `.o` file.
type Object struct {
	Text         []byte
	Rodata       []byte
	Data         []byte
	BssSize      uint64
	TextAlign    uint64
	RodataAlign  uint64
	DataAlign    uint64
	BssAlign     uint64
	Symbols      []Symbol
	Relocs       []Reloc
	RodataRelocs []Reloc
	DataRelocs   []Reloc
}

type stringTable struct {
	buf     []byte
	offsets map[string]uint32
}

func newStringTable() *stringTable {
	return &stringTable{
		buf:     []byte{0},
		offsets: map[string]uint32{"": 0},
	}
}

func (tab *stringTable) add(str string) uint32 {
	if off, ok := tab.offsets[str]; ok {
		return off
	}

	off := clampUint32(len(tab.buf))
	tab.buf = append(tab.buf, str...)
	tab.buf = append(tab.buf, 0)
	tab.offsets[str] = off

	return off
}

type elfSym struct {
	name  uint32
	info  uint8
	other uint8
	shndx uint16
	value uint64
	size  uint64
}

type elfRela struct {
	offset uint64
	info   uint64
	addend int64
}

type elfShdr struct {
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

type sectionNames struct {
	text       uint32
	rodata     uint32
	data       uint32
	bss        uint32
	relaText   uint32
	relaRodata uint32
	relaData   uint32
	symtab     uint32
	strtab     uint32
	shstrtab   uint32
	gnuStack   uint32
}

type sectionOffsets struct {
	text       uint64
	rodata     uint64
	data       uint64
	bss        uint64
	relaText   uint64
	relaRodata uint64
	relaData   uint64
	symtab     uint64
	strtab     uint64
	shstrtab   uint64
	gnuStack   uint64
}

type encodedMetaSections struct {
	relaText   []byte
	relaRodata []byte
	relaData   []byte
	symtab     []byte
	strtab     []byte
	shstrtab   []byte
}

func effectiveAlign(requested uint64) (uint64, error) {
	if requested == 0 {
		return codeAlign, nil
	}

	const maxObjAlign = uint64(1 << 20)
	if requested > maxObjAlign || (requested&(requested-1)) != 0 {
		return 0, fmt.Errorf("%w: invalid section alignment %d", ErrInvalidObject, requested)
	}

	return max(requested, codeAlign), nil
}

type sectionAligns struct {
	text   uint64
	rodata uint64
	data   uint64
	bss    uint64
}

func resolveSectionAligns(obj *Object) (sectionAligns, error) {
	textAlign, err := effectiveAlign(obj.TextAlign)
	if err != nil {
		return sectionAligns{}, err
	}

	rodataAlignVal, err := effectiveAlign(obj.RodataAlign)
	if err != nil {
		return sectionAligns{}, err
	}

	dataAlignVal, err := effectiveAlign(obj.DataAlign)
	if err != nil {
		return sectionAligns{}, err
	}

	bssAlignVal, err := effectiveAlign(obj.BssAlign)
	if err != nil {
		return sectionAligns{}, err
	}

	return sectionAligns{
		text:   textAlign,
		rodata: rodataAlignVal,
		data:   dataAlignVal,
		bss:    bssAlignVal,
	}, nil
}

// WriteObject serializes obj into a valid ELF64 x86-64 relocatable object file.
func WriteObject(obj *Object) ([]byte, error) {
	if obj == nil {
		return nil, fmt.Errorf("%w: nil object", ErrInvalidObject)
	}

	aligns, err := resolveSectionAligns(obj)
	if err != nil {
		return nil, err
	}

	shstrtab := newStringTable()
	names := internSectionNames(shstrtab)

	strtab := newStringTable()
	syms, symIndexByName, firstGlobal := buildSymtab(obj, strtab)

	meta, err := encodeMetaSections(obj, syms, symIndexByName, strtab.buf, shstrtab.buf)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer

	out.Write(make([]byte, elfHeaderSize))

	offsets := writeAllSections(&out, obj, meta, aligns)

	padTo(&out, shdrAlign)
	shoff := clampUint64(out.Len())

	shdrs := buildSectionHeaders(names, offsets, obj, meta, firstGlobal, aligns)
	for idx := range shdrs {
		writeShdr(&out, shdrs[idx])
	}

	raw := out.Bytes()
	writeELFHeader(raw[:elfHeaderSize], shoff)

	return raw, nil
}

func encodeMetaSections(
	obj *Object,
	syms []elfSym,
	symIndexByName map[string]uint32,
	strtabBytes, shstrtabBytes []byte,
) (encodedMetaSections, error) {
	relaText, err := buildRelaTable(obj.Relocs, symIndexByName)
	if err != nil {
		return encodedMetaSections{}, err
	}

	relaRodata, err := buildRelaTable(obj.RodataRelocs, symIndexByName)
	if err != nil {
		return encodedMetaSections{}, err
	}

	relaData, err := buildRelaTable(obj.DataRelocs, symIndexByName)
	if err != nil {
		return encodedMetaSections{}, err
	}

	return encodedMetaSections{
		relaText:   encodeRelas(relaText),
		relaRodata: encodeRelas(relaRodata),
		relaData:   encodeRelas(relaData),
		symtab:     encodeSymtab(syms),
		strtab:     strtabBytes,
		shstrtab:   shstrtabBytes,
	}, nil
}

func writeAllSections(out *bytes.Buffer, obj *Object, meta encodedMetaSections, aligns sectionAligns) sectionOffsets {
	return sectionOffsets{
		text:       writeSectionAligned(out, obj.Text, aligns.text),
		rodata:     writeSectionAligned(out, obj.Rodata, aligns.rodata),
		data:       writeSectionAligned(out, obj.Data, aligns.data),
		bss:        clampUint64(out.Len()),
		relaText:   writeSectionAligned(out, meta.relaText, tableAlign),
		relaRodata: writeSectionAligned(out, meta.relaRodata, tableAlign),
		relaData:   writeSectionAligned(out, meta.relaData, tableAlign),
		symtab:     writeSectionAligned(out, meta.symtab, tableAlign),
		strtab:     writeSectionAligned(out, meta.strtab, byteAlign),
		shstrtab:   writeSectionAligned(out, meta.shstrtab, byteAlign),
		gnuStack:   clampUint64(out.Len()),
	}
}

func internSectionNames(shstrtab *stringTable) sectionNames {
	return sectionNames{
		text:       shstrtab.add(".text"),
		rodata:     shstrtab.add(".rodata"),
		data:       shstrtab.add(".data"),
		bss:        shstrtab.add(".bss"),
		relaText:   shstrtab.add(".rela.text"),
		relaRodata: shstrtab.add(".rela.rodata"),
		relaData:   shstrtab.add(".rela.data"),
		symtab:     shstrtab.add(".symtab"),
		strtab:     shstrtab.add(".strtab"),
		shstrtab:   shstrtab.add(".shstrtab"),
		gnuStack:   shstrtab.add(".note.GNU-stack"),
	}
}

func buildSectionHeaders(
	names sectionNames,
	offsets sectionOffsets,
	obj *Object,
	meta encodedMetaSections,
	firstGlobal uint32,
	aligns sectionAligns,
) [sectionCount]elfShdr {
	shdrs := buildPayloadSectionHeaders(names, offsets, obj, aligns)
	shdrs[secIdxRelaText] = relaShdr(names.relaText, offsets.relaText, meta.relaText, secIdxText)
	shdrs[secIdxRelaRodata] = relaShdr(names.relaRodata, offsets.relaRodata, meta.relaRodata, secIdxRodata)
	shdrs[secIdxRelaData] = relaShdr(names.relaData, offsets.relaData, meta.relaData, secIdxData)
	shdrs[secIdxSymtab] = elfShdr{
		name: names.symtab, typ: shtSymtab, flags: 0, addr: 0,
		offset: offsets.symtab, size: clampUint64(len(meta.symtab)),
		link: uint32(secIdxStrtab), info: firstGlobal, addralign: tableAlign, entsize: symEntrySize,
	}
	shdrs[secIdxStrtab] = elfShdr{
		name: names.strtab, typ: shtStrtab, flags: 0, addr: 0,
		offset: offsets.strtab, size: clampUint64(len(meta.strtab)),
		link: 0, info: 0, addralign: byteAlign, entsize: 0,
	}
	shdrs[secIdxShstr] = elfShdr{
		name: names.shstrtab, typ: shtStrtab, flags: 0, addr: 0,
		offset: offsets.shstrtab, size: clampUint64(len(meta.shstrtab)),
		link: 0, info: 0, addralign: byteAlign, entsize: 0,
	}
	shdrs[secIdxGnuStck] = elfShdr{
		name: names.gnuStack, typ: shtProgbits, flags: 0, addr: 0,
		offset: offsets.gnuStack, size: 0,
		link: 0, info: 0, addralign: byteAlign, entsize: 0,
	}

	return shdrs
}

func buildPayloadSectionHeaders(
	names sectionNames,
	offsets sectionOffsets,
	obj *Object,
	aligns sectionAligns,
) [sectionCount]elfShdr {
	var shdrs [sectionCount]elfShdr

	shdrs[secIdxText] = elfShdr{
		name: names.text, typ: shtProgbits, flags: shfAlloc | shfExecInstr, addr: 0,
		offset: offsets.text, size: clampUint64(len(obj.Text)),
		link: 0, info: 0, addralign: aligns.text, entsize: 0,
	}
	shdrs[secIdxRodata] = elfShdr{
		name: names.rodata, typ: shtProgbits, flags: shfAlloc, addr: 0,
		offset: offsets.rodata, size: clampUint64(len(obj.Rodata)),
		link: 0, info: 0, addralign: aligns.rodata, entsize: 0,
	}
	shdrs[secIdxData] = elfShdr{
		name: names.data, typ: shtProgbits, flags: shfAlloc | shfWrite, addr: 0,
		offset: offsets.data, size: clampUint64(len(obj.Data)),
		link: 0, info: 0, addralign: aligns.data, entsize: 0,
	}
	shdrs[secIdxBss] = elfShdr{
		name: names.bss, typ: shtNobits, flags: shfAlloc | shfWrite, addr: 0,
		offset: offsets.bss, size: obj.BssSize,
		link: 0, info: 0, addralign: aligns.bss, entsize: 0,
	}

	return shdrs
}

func relaShdr(name uint32, offset uint64, raw []byte, targetSec uint16) elfShdr {
	return elfShdr{
		name: name, typ: shtRela, flags: shfInfoLink, addr: 0,
		offset: offset, size: clampUint64(len(raw)),
		link: uint32(secIdxSymtab), info: uint32(targetSec), addralign: tableAlign, entsize: relaEntrySize,
	}
}

func buildSymtab(obj *Object, strtab *stringTable) ([]elfSym, map[string]uint32, uint32) {
	// ELF requires all STB_LOCAL symbols to precede all STB_GLOBAL / STB_WEAK symbols.
	syms := []elfSym{
		{name: 0, info: 0, other: 0, shndx: shnUndef, value: 0, size: 0},
		{name: 0, info: symInfo(stbLocal, sttSection), other: 0, shndx: secIdxText, value: 0, size: 0},
		{name: 0, info: symInfo(stbLocal, sttSection), other: 0, shndx: secIdxRodata, value: 0, size: 0},
		{name: 0, info: symInfo(stbLocal, sttSection), other: 0, shndx: secIdxData, value: 0, size: 0},
		{name: 0, info: symInfo(stbLocal, sttSection), other: 0, shndx: secIdxBss, value: 0, size: 0},
	}

	symIndex := make(map[string]uint32, len(obj.Symbols))

	var globals []Symbol

	for _, sym := range obj.Symbols {
		if sym.Global || sym.Weak {
			globals = append(globals, sym)

			continue
		}

		idx := clampUint32(len(syms))
		syms = append(syms, toElfSym(sym, strtab))
		symIndex[sym.Name] = idx
	}

	firstGlobal := clampUint32(len(syms))

	for _, sym := range globals {
		idx := clampUint32(len(syms))
		syms = append(syms, toElfSym(sym, strtab))
		symIndex[sym.Name] = idx
	}

	syms = appendUndefRelocSyms(syms, symIndex, strtab, obj.Relocs)
	syms = appendUndefRelocSyms(syms, symIndex, strtab, obj.RodataRelocs)
	syms = appendUndefRelocSyms(syms, symIndex, strtab, obj.DataRelocs)

	return syms, symIndex, firstGlobal
}

func appendUndefRelocSyms(
	syms []elfSym,
	symIndex map[string]uint32,
	strtab *stringTable,
	relocs []Reloc,
) []elfSym {
	for _, rel := range relocs {
		if _, exists := symIndex[rel.Symbol]; exists {
			continue
		}

		idx := clampUint32(len(syms))
		syms = append(syms, elfSym{
			name:  strtab.add(rel.Symbol),
			info:  symInfo(stbGlobal, sttNotype),
			other: 0,
			shndx: shnUndef,
			value: 0,
			size:  0,
		})
		symIndex[rel.Symbol] = idx
	}

	return syms
}

func toElfSym(sym Symbol, strtab *stringTable) elfSym {
	return elfSym{
		name:  strtab.add(sym.Name),
		info:  symInfo(resolveSymBind(sym.Global, sym.Weak), resolveSymType(sym.Section, sym.IsFunc)),
		other: 0,
		shndx: flatSectionIndex(sym.Section),
		value: sym.Offset,
		size:  sym.Size,
	}
}

func resolveSymBind(isGlobal, isWeak bool) uint8 {
	switch {
	case isWeak:
		return stbWeak
	case isGlobal:
		return stbGlobal
	default:
		return stbLocal
	}
}

func resolveSymType(sec SectionKind, isFunc bool) uint8 {
	switch {
	case sec == SectionTdata || sec == SectionTbss:
		return sttTLS
	case isFunc:
		return sttFunc
	case sec == SectionUndef:
		return sttNotype
	default:
		return sttObject
	}
}

func flatSectionIndex(sec SectionKind) uint16 {
	switch sec {
	case SectionText:
		return secIdxText
	case SectionRodata:
		return secIdxRodata
	case SectionData:
		return secIdxData
	case SectionBss:
		return secIdxBss
	case SectionUndef, SectionTdata, SectionTbss, SectionEhFrame, SectionNoteProperty, SectionSFrame:
		return shnUndef
	default:
		return shnUndef
	}
}

func symInfo(bind, typ uint8) uint8 {
	return (bind << symInfoBindShift) | (typ & symInfoTypeMask)
}

func buildRelaTable(relocs []Reloc, symIndex map[string]uint32) ([]elfRela, error) {
	relas := make([]elfRela, 0, len(relocs))

	for _, rel := range relocs {
		idx, ok := symIndex[rel.Symbol]
		if !ok {
			return nil, fmt.Errorf("%w: relocation symbol %q not in symtab", ErrInvalidObject, rel.Symbol)
		}

		relas = append(relas, elfRela{
			offset: rel.Offset,
			info:   (uint64(idx) << relocSymShift) | uint64(rel.Type),
			addend: rel.Addend,
		})
	}

	return relas, nil
}

func encodeSymtab(syms []elfSym) []byte {
	buf := make([]byte, len(syms)*int(symEntrySize))

	for idx, sym := range syms {
		off := idx * int(symEntrySize)
		binary.LittleEndian.PutUint32(buf[off:off+4], sym.name)
		buf[off+4] = sym.info
		buf[off+5] = sym.other
		binary.LittleEndian.PutUint16(buf[off+6:off+8], sym.shndx)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], sym.value)
		binary.LittleEndian.PutUint64(buf[off+16:off+24], sym.size)
	}

	return buf
}

func encodeRelas(relas []elfRela) []byte {
	buf := make([]byte, len(relas)*int(relaEntrySize))

	for idx, rel := range relas {
		off := idx * int(relaEntrySize)
		binary.LittleEndian.PutUint64(buf[off:off+8], rel.offset)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], rel.info)
		binary.LittleEndian.PutUint64(buf[off+16:off+24], signedToRaw64(rel.addend))
	}

	return buf
}

func writeSectionAligned(out *bytes.Buffer, payload []byte, align uint64) uint64 {
	padTo(out, align)
	offset := clampUint64(out.Len())
	out.Write(payload)

	return offset
}

func padTo(out *bytes.Buffer, align uint64) {
	if align <= 1 {
		return
	}

	rem := clampUint64(out.Len()) % align
	if rem == 0 {
		return
	}

	out.Write(make([]byte, align-rem))
}

func writeShdr(out *bytes.Buffer, shdr elfShdr) {
	var buf [shdrEntrySize]byte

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

func writeELFHeader(dst []byte, shoff uint64) {
	writeELFHeaderWithMeta(dst, shoff, sectionCount, secIdxShstr)
}

func writeELFHeaderWithMeta(dst []byte, shoff uint64, shnum, shstrndx uint16) {
	dst[0] = elfMagic0
	dst[1] = elfMagic1
	dst[2] = elfMagic2
	dst[3] = elfMagic3
	dst[4] = elfClass64
	dst[5] = elfData2LSB
	dst[6] = elfVersion1
	dst[7] = elfOSABISysV

	binary.LittleEndian.PutUint16(dst[16:18], etRel)
	binary.LittleEndian.PutUint16(dst[18:20], emX8664)
	binary.LittleEndian.PutUint32(dst[20:24], evCurrent)
	binary.LittleEndian.PutUint64(dst[24:32], 0)
	binary.LittleEndian.PutUint64(dst[32:40], 0)
	binary.LittleEndian.PutUint64(dst[40:48], shoff)
	binary.LittleEndian.PutUint32(dst[48:52], 0)
	binary.LittleEndian.PutUint16(dst[52:54], elfHeaderSize)
	binary.LittleEndian.PutUint16(dst[54:56], 0)
	binary.LittleEndian.PutUint16(dst[56:58], 0)
	binary.LittleEndian.PutUint16(dst[58:60], shdrEntrySize)
	binary.LittleEndian.PutUint16(dst[60:62], shnum)
	binary.LittleEndian.PutUint16(dst[62:64], shstrndx)
}

func clampUint32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if uint64(val) > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func clampUint64(val int) uint64 {
	if val <= 0 {
		return 0
	}

	return uint64(val)
}

func signedToRaw64(val int64) uint64 {
	if val >= 0 {
		return uint64(val)
	}

	neg := -(val + 1)
	if neg < 0 {
		return 0
	}

	return ^uint64(neg)
}
