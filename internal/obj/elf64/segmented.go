package elf64

import (
	"bytes"
	"encoding/binary"
	"fmt"
)

const (
	shnLoReserve     = 0xff00
	shnXIndex        = 0xffff
	shtSymtabShndx   = uint32(18)
	shndxEntrySize   = uint64(4)
	shndxAlign       = uint64(4)
	fixedMetaSecCnt  = 4 // .symtab, .strtab, .shstrtab, .note.GNU-stack
	metaOffSymtab    = 0
	metaOffStrtab    = 1
	metaOffShstrtab  = 2
	metaOffGnuStack  = 3
	metaOffShndx     = 4
	maxObjAlign      = uint64(1 << 20)
	defaultTextAlign = codeAlign
	defaultDataAlign = uint64(1)
)

// SectionSymbol describes a symbol defined inside a specific OutputSection.
type SectionSymbol struct {
	Name   string
	Offset uint64
	Size   uint64
	Global bool
	Weak   bool
	IsFunc bool
}

// OutputSection describes a single named ELF64 section (such as `.text.fn`,
// `.rodata.str0`, or `.bss.g0`) together with its payload, defined symbols, and relocations.
type OutputSection struct {
	Name    string
	Kind    SectionKind
	Data    []byte
	Size    uint64
	Align   uint64
	Symbols []SectionSymbol
	Relocs  []Reloc
}

type preparedSection struct {
	spec      OutputSection
	secIdx    uint32
	align     uint64
	nameOff   uint32
	dataOff   uint64
	hasRela   bool
	relaName  uint32
	relaOff   uint64
	relaBytes []byte
}

type segmentedMetaIndices struct {
	symtabIdx       uint32
	strtabIdx       uint32
	shstrtabIdx     uint32
	gnuStackIdx     uint32
	symtabShndxIdx  uint32
	totalCount      uint32
	needSymtabShndx bool
}

type segmentedMetaNames struct {
	symtab      uint32
	strtab      uint32
	shstrtab    uint32
	gnuStack    uint32
	symtabShndx uint32
}

type segmentedMetaOffsets struct {
	symtab      uint64
	strtab      uint64
	shstrtab    uint64
	gnuStack    uint64
	symtabShndx uint64
}

// WriteSegmentedObject serializes arbitrary named sections (such as per-function `.text.<fn>`
// and per-symbol `.rodata.<sym>`/`.bss.<sym>`) into a valid ELF64 relocatable object file,
// automatically emitting ELF64 extended section numbering (`SHN_XINDEX` / `SHT_SYMTAB_SHNDX`)
// whenever the section count reaches `SHN_LORESERVE` (0xff00).
func WriteSegmentedObject(sections []OutputSection) ([]byte, error) {
	shstrtab := newStringTable()

	prepared, relaCount, err := prepareOutputSections(sections, shstrtab)
	if err != nil {
		return nil, err
	}

	indices := computeSegmentedIndices(len(prepared), relaCount)

	metaNames := segmentedMetaNames{
		symtab:      shstrtab.add(".symtab"),
		strtab:      shstrtab.add(".strtab"),
		shstrtab:    shstrtab.add(".shstrtab"),
		gnuStack:    shstrtab.add(".note.GNU-stack"),
		symtabShndx: 0,
	}
	if indices.needSymtabShndx {
		metaNames.symtabShndx = shstrtab.add(".symtab_shndx")
	}

	strtab := newStringTable()
	syms, symShndx, symIndex, firstGlobal := buildSegmentedSymtab(prepared, strtab)

	err = encodeSegmentedRelas(prepared, symIndex)
	if err != nil {
		return nil, err
	}

	symtabBytes := encodeSymtab(syms)

	var shndxBytes []byte
	if indices.needSymtabShndx {
		shndxBytes = encodeSymtabShndx(symShndx)
	}

	var out bytes.Buffer

	out.Write(make([]byte, elfHeaderSize))

	metaOffs := writeSegmentedPayloads(&out, prepared, symtabBytes, strtab.buf, shstrtab.buf, shndxBytes)

	padTo(&out, shdrAlign)
	shoff := clampUint64(out.Len())

	writeSegmentedShdrs(
		&out, prepared, indices, metaNames, metaOffs,
		symtabBytes, strtab.buf, shstrtab.buf, shndxBytes, firstGlobal,
	)

	raw := out.Bytes()
	ehShnum, ehShstrndx := encodeHeaderSectionMeta(indices)
	writeELFHeaderWithMeta(raw[:elfHeaderSize], shoff, ehShnum, ehShstrndx)

	return raw, nil
}

func encodeHeaderSectionMeta(indices segmentedMetaIndices) (uint16, uint16) {
	var ehShnum uint16
	if indices.totalCount < shnLoReserve {
		ehShnum = uint16(indices.totalCount)
	}

	ehShstrndx := uint16(shnXIndex)
	if indices.shstrtabIdx < shnLoReserve {
		ehShstrndx = uint16(indices.shstrtabIdx)
	}

	return ehShnum, ehShstrndx
}

func prepareOutputSections(sections []OutputSection, shstrtab *stringTable) ([]preparedSection, int, error) {
	prepared := make([]preparedSection, len(sections))
	relaCount := 0

	for idx, sec := range sections {
		if sec.Name == "" {
			return nil, 0, fmt.Errorf("%w: output section %d has empty name", ErrInvalidObject, idx)
		}

		if sec.Kind == SectionUndef {
			return nil, 0, fmt.Errorf("%w: output section %q has undefined kind", ErrInvalidObject, sec.Name)
		}

		align, err := effectiveSegmentedAlign(sec.Kind, sec.Align)
		if err != nil {
			return nil, 0, err
		}

		hasRela := len(sec.Relocs) > 0

		var relaName uint32
		if hasRela {
			relaName = shstrtab.add(relaSectionName(sec.Name))
			relaCount++
		}

		prepared[idx] = preparedSection{
			spec:      sec,
			secIdx:    clampUint32(idx + 1),
			align:     align,
			nameOff:   shstrtab.add(sec.Name),
			dataOff:   0,
			hasRela:   hasRela,
			relaName:  relaName,
			relaOff:   0,
			relaBytes: nil,
		}
	}

	return prepared, relaCount, nil
}

func effectiveSegmentedAlign(kind SectionKind, requested uint64) (uint64, error) {
	if requested == 0 {
		if kind == SectionText {
			return defaultTextAlign, nil
		}

		return defaultDataAlign, nil
	}

	if requested > maxObjAlign || (requested&(requested-1)) != 0 {
		return 0, fmt.Errorf("%w: invalid section alignment %d", ErrInvalidObject, requested)
	}

	return requested, nil
}

func computeSegmentedIndices(secCount, relaCount int) segmentedMetaIndices {
	baseMeta := 1 + secCount + relaCount
	total := baseMeta + fixedMetaSecCnt
	// Emit SHT_SYMTAB_SHNDX whenever any payload section index reaches SHN_LORESERVE (0xff00).
	needSymtabShndx := secCount >= shnLoReserve

	var shndxIdx uint32
	if needSymtabShndx {
		shndxIdx = clampUint32(baseMeta + metaOffShndx)
		total++
	}

	return segmentedMetaIndices{
		symtabIdx:       clampUint32(baseMeta + metaOffSymtab),
		strtabIdx:       clampUint32(baseMeta + metaOffStrtab),
		shstrtabIdx:     clampUint32(baseMeta + metaOffShstrtab),
		gnuStackIdx:     clampUint32(baseMeta + metaOffGnuStack),
		symtabShndxIdx:  shndxIdx,
		totalCount:      clampUint32(total),
		needSymtabShndx: needSymtabShndx,
	}
}

func relaSectionName(secName string) string {
	return string([]byte{'.', 'r', 'e', 'l', 'a'}) + secName
}

func encodeSymShndx(secIdx uint32) uint16 {
	if secIdx >= shnLoReserve {
		return shnXIndex
	}

	return uint16(secIdx)
}

func encodeSymtabShndx(shndx []uint32) []byte {
	buf := make([]byte, len(shndx)*int(shndxEntrySize))

	for idx, secIdx := range shndx {
		// Per ELF gABI: SHT_SYMTAB_SHNDX holds the actual 32-bit section index only for
		// entries whose st_shndx is SHN_XINDEX (>= SHN_LORESERVE), and SHN_UNDEF (0) otherwise.
		if secIdx >= shnLoReserve {
			binary.LittleEndian.PutUint32(buf[idx*int(shndxEntrySize):], secIdx)
		}
	}

	return buf
}

type segmentedGlobalPending struct {
	secIdx  uint32
	secKind SectionKind
	sym     SectionSymbol
}

func buildSegmentedSymtab(
	prepared []preparedSection,
	strtab *stringTable,
) ([]elfSym, []uint32, map[string]uint32, uint32) {
	syms, shndx := initSectionSymbols(prepared)
	symIndex := make(map[string]uint32)

	var globals []segmentedGlobalPending

	for idx := range prepared {
		sec := &prepared[idx]
		for _, sym := range sec.spec.Symbols {
			if sym.Global || sym.Weak {
				globals = append(globals, segmentedGlobalPending{
					secIdx:  sec.secIdx,
					secKind: sec.spec.Kind,
					sym:     sym,
				})

				continue
			}

			symIdx := clampUint32(len(syms))
			syms = append(syms, toSegmentedElfSym(sym, sec.spec.Kind, sec.secIdx, strtab))
			shndx = append(shndx, sec.secIdx)
			symIndex[sym.Name] = symIdx
		}
	}

	firstGlobal := clampUint32(len(syms))

	for _, pending := range globals {
		symIdx := clampUint32(len(syms))
		syms = append(syms, toSegmentedElfSym(pending.sym, pending.secKind, pending.secIdx, strtab))
		shndx = append(shndx, pending.secIdx)
		symIndex[pending.sym.Name] = symIdx
	}

	for idx := range prepared {
		syms = appendUndefRelocSyms(syms, symIndex, strtab, prepared[idx].spec.Relocs)

		for len(shndx) < len(syms) {
			shndx = append(shndx, 0)
		}
	}

	return syms, shndx, symIndex, firstGlobal
}

func initSectionSymbols(prepared []preparedSection) ([]elfSym, []uint32) {
	syms := make([]elfSym, 0, 1+len(prepared))
	shndx := make([]uint32, 0, 1+len(prepared))

	syms = append(syms, elfSym{name: 0, info: 0, other: 0, shndx: shnUndef, value: 0, size: 0})
	shndx = append(shndx, 0)

	for idx := range prepared {
		secIdx := prepared[idx].secIdx
		syms = append(syms, elfSym{
			name:  0,
			info:  symInfo(stbLocal, sttSection),
			other: 0,
			shndx: encodeSymShndx(secIdx),
			value: 0,
			size:  0,
		})

		shndx = append(shndx, secIdx)
	}

	return syms, shndx
}

func toSegmentedElfSym(sym SectionSymbol, secKind SectionKind, secIdx uint32, strtab *stringTable) elfSym {
	bind := stbLocal
	if sym.Weak {
		bind = stbWeak
	} else if sym.Global {
		bind = stbGlobal
	}

	typ := sttObject
	if secKind == SectionTdata || secKind == SectionTbss {
		typ = sttTLS
	} else if sym.IsFunc {
		typ = sttFunc
	}

	return elfSym{
		name:  strtab.add(sym.Name),
		info:  symInfo(bind, typ),
		other: 0,
		shndx: encodeSymShndx(secIdx),
		value: sym.Offset,
		size:  sym.Size,
	}
}

func encodeSegmentedRelas(prepared []preparedSection, symIndex map[string]uint32) error {
	for idx := range prepared {
		if !prepared[idx].hasRela {
			continue
		}

		relas, err := buildRelaTable(prepared[idx].spec.Relocs, symIndex)
		if err != nil {
			return err
		}

		prepared[idx].relaBytes = encodeRelas(relas)
	}

	return nil
}

func writeSegmentedPayloads(
	out *bytes.Buffer,
	prepared []preparedSection,
	symtabBytes, strtabBytes, shstrtabBytes, shndxBytes []byte,
) segmentedMetaOffsets {
	for idx := range prepared {
		if prepared[idx].spec.Kind == SectionBss || prepared[idx].spec.Kind == SectionTbss {
			prepared[idx].dataOff = clampUint64(out.Len())

			continue
		}

		prepared[idx].dataOff = writeSectionAligned(out, prepared[idx].spec.Data, prepared[idx].align)
	}

	for idx := range prepared {
		if !prepared[idx].hasRela {
			continue
		}

		prepared[idx].relaOff = writeSectionAligned(out, prepared[idx].relaBytes, tableAlign)
	}

	offs := segmentedMetaOffsets{
		symtab:      writeSectionAligned(out, symtabBytes, tableAlign),
		strtab:      writeSectionAligned(out, strtabBytes, byteAlign),
		shstrtab:    writeSectionAligned(out, shstrtabBytes, byteAlign),
		gnuStack:    clampUint64(out.Len()),
		symtabShndx: 0,
	}
	if len(shndxBytes) > 0 {
		offs.symtabShndx = writeSectionAligned(out, shndxBytes, shndxAlign)
	}

	return offs
}

func writeSegmentedShdrs(
	out *bytes.Buffer,
	prepared []preparedSection,
	indices segmentedMetaIndices,
	names segmentedMetaNames,
	offs segmentedMetaOffsets,
	symtabBytes, strtabBytes, shstrtabBytes, shndxBytes []byte,
	firstGlobal uint32,
) {
	var (
		nullSize uint64
		nullLink uint32
	)

	if indices.totalCount >= shnLoReserve {
		nullSize = uint64(indices.totalCount)
	}

	if indices.shstrtabIdx >= shnLoReserve {
		nullLink = indices.shstrtabIdx
	}

	writeShdr(out, elfShdr{
		name: 0, typ: shtNull, flags: 0, addr: 0, offset: 0,
		size: nullSize, link: nullLink, info: 0, addralign: 0, entsize: 0,
	})

	for idx := range prepared {
		writeShdr(out, buildOutputSectionShdr(&prepared[idx]))
	}

	for idx := range prepared {
		if !prepared[idx].hasRela {
			continue
		}

		writeShdr(out, elfShdr{
			name:      prepared[idx].relaName,
			typ:       shtRela,
			flags:     shfInfoLink,
			addr:      0,
			offset:    prepared[idx].relaOff,
			size:      clampUint64(len(prepared[idx].relaBytes)),
			link:      indices.symtabIdx,
			info:      prepared[idx].secIdx,
			addralign: tableAlign,
			entsize:   relaEntrySize,
		})
	}

	writeSegmentedMetaShdrs(out, indices, names, offs, symtabBytes, strtabBytes, shstrtabBytes, shndxBytes, firstGlobal)
}

func writeSegmentedMetaShdrs(
	out *bytes.Buffer,
	indices segmentedMetaIndices,
	names segmentedMetaNames,
	offs segmentedMetaOffsets,
	symtabBytes, strtabBytes, shstrtabBytes, shndxBytes []byte,
	firstGlobal uint32,
) {
	writeShdr(out, elfShdr{
		name: names.symtab, typ: shtSymtab, flags: 0, addr: 0,
		offset: offs.symtab, size: clampUint64(len(symtabBytes)),
		link: indices.strtabIdx, info: firstGlobal, addralign: tableAlign, entsize: symEntrySize,
	})
	writeShdr(out, elfShdr{
		name: names.strtab, typ: shtStrtab, flags: 0, addr: 0,
		offset: offs.strtab, size: clampUint64(len(strtabBytes)),
		link: 0, info: 0, addralign: byteAlign, entsize: 0,
	})
	writeShdr(out, elfShdr{
		name: names.shstrtab, typ: shtStrtab, flags: 0, addr: 0,
		offset: offs.shstrtab, size: clampUint64(len(shstrtabBytes)),
		link: 0, info: 0, addralign: byteAlign, entsize: 0,
	})
	writeShdr(out, elfShdr{
		name: names.gnuStack, typ: shtProgbits, flags: 0, addr: 0,
		offset: offs.gnuStack, size: 0,
		link: 0, info: 0, addralign: byteAlign, entsize: 0,
	})

	if indices.needSymtabShndx {
		writeShdr(out, elfShdr{
			name: names.symtabShndx, typ: shtSymtabShndx, flags: 0, addr: 0,
			offset: offs.symtabShndx, size: clampUint64(len(shndxBytes)),
			link: indices.symtabIdx, info: 0, addralign: shndxAlign, entsize: shndxEntrySize,
		})
	}
}

type sectionKindMeta struct {
	shType uint32
	flags  uint64
	nobits bool
}

func sectionKindHeaderMeta(kind SectionKind) sectionKindMeta {
	table := [...]sectionKindMeta{
		SectionUndef:        {shType: shtNull, flags: 0, nobits: false},
		SectionText:         {shType: shtProgbits, flags: shfAlloc | shfExecInstr, nobits: false},
		SectionRodata:       {shType: shtProgbits, flags: shfAlloc, nobits: false},
		SectionData:         {shType: shtProgbits, flags: shfAlloc | shfWrite, nobits: false},
		SectionBss:          {shType: shtNobits, flags: shfAlloc | shfWrite, nobits: true},
		SectionTdata:        {shType: shtProgbits, flags: shfAlloc | shfWrite | shfTLS, nobits: false},
		SectionTbss:         {shType: shtNobits, flags: shfAlloc | shfWrite | shfTLS, nobits: true},
		SectionEhFrame:      {shType: shtProgbits, flags: shfAlloc, nobits: false},
		SectionNoteProperty: {shType: shtNote, flags: shfAlloc, nobits: false},
		SectionSFrame:       {shType: shtGNUSFrame, flags: shfAlloc, nobits: false},
	}

	if int(kind) < len(table) {
		return table[kind]
	}

	return sectionKindMeta{shType: shtNull, flags: 0, nobits: false}
}

func buildOutputSectionShdr(sec *preparedSection) elfShdr {
	meta := sectionKindHeaderMeta(sec.spec.Kind)

	size := clampUint64(len(sec.spec.Data))
	if meta.nobits {
		size = sec.spec.Size
	} else if meta.shType == shtNull {
		size = 0
	}

	return elfShdr{
		name:      sec.nameOff,
		typ:       meta.shType,
		flags:     meta.flags,
		addr:      0,
		offset:    sec.dataOff,
		size:      size,
		link:      0,
		info:      0,
		addralign: sec.align,
		entsize:   0,
	}
}
