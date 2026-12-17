package linker

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"strings"
)

// ELF64 binary format constants per System V ABI (x86-64 psABI).
const (
	elfHeaderSize  = 64
	elfShdrSize    = 64
	elfPhdrSize    = 56
	elfSymSize     = 24
	elfRelaSize    = 24
	elfIdentClass  = 4
	elfIdentData   = 5
	elfIdentVer    = 6
	elfClass64     = 2
	elfData2LSB    = 1
	elfVersionCur  = 1
	elfTypeRel     = 1
	elfTypeExec    = 2
	elfMachineX64  = 62
	elfShnUndef    = 0
	elfShnAbs      = 0xfff1
	elfShnCommon   = 0xfff2
	elfShtNull     = 0
	elfShtProgbits = 1
	elfShtSymtab   = 2
	elfShtStrtab   = 3
	elfShtRela     = 4
	elfShtNobits   = 8
	elfShfWrite    = 0x1
	elfShfAlloc    = 0x2
	elfShfExec     = 0x4
	elfStbLocal    = 0
	elfStbGlobal   = 1
	elfStbWeak     = 2
	elfSttSection  = 3
	elfPtLoad      = 1
	elfPtGNUStack  = 0x6474e551
	elfPfX         = 0x1
	elfPfW         = 0x2
	elfPfR         = 0x4

	relocNone  = 0
	reloc64    = 1
	relocPC32  = 2
	relocPLT32 = 4
	reloc32    = 10
	reloc32S   = 11
	relocPC64  = 24

	symBindShift = 4
	symTypeMask  = 0x0f
	relaSymShift = 32
	relaTypeMask = 0xffffffff
)

type sectionClass uint8

const (
	secClassIgnore sectionClass = iota
	secClassText
	secClassRodata
	secClassData
	secClassBss
)

type inputSection struct {
	index  int
	name   string
	shType uint32
	flags  uint64
	align  uint64
	size   uint64
	data   []byte
	class  sectionClass
	outOff uint64
	vaddr  uint64
}

type inputSymbol struct {
	name  string
	bind  uint8
	typ   uint8
	shndx uint16
	value uint64
	size  uint64
}

type inputReloc struct {
	targetSec int
	offset    uint64
	symIdx    uint32
	relType   uint32
	addend    int64
}

type parsedObject struct {
	name     string
	sections []inputSection
	symbols  []inputSymbol
	relocs   []inputReloc
}

type rawShdr struct {
	nameOff uint32
	shType  uint32
	flags   uint64
	addr    uint64
	offset  uint64
	size    uint64
	link    uint32
	info    uint32
	align   uint64
	entsize uint64
}

type elfHeaderMeta struct {
	shoff    uint64
	shnum    uint16
	shstrndx uint16
}

func parseELF64Object(name string, raw []byte) (*parsedObject, error) {
	meta, err := parseELF64Header(name, raw)
	if err != nil {
		return nil, err
	}

	shdrs, err := readSectionHeaders(name, raw, meta.shoff, meta.shnum)
	if err != nil {
		return nil, err
	}

	shstrBytes, err := readSectionSlice(name, raw, shdrs[meta.shstrndx])
	if err != nil {
		return nil, err
	}

	sections, symtabIdx, err := parseInputSections(name, raw, shdrs, shstrBytes)
	if err != nil {
		return nil, err
	}

	var symbols []inputSymbol

	if symtabIdx >= 0 {
		syms, symErr := readSymbolTable(name, raw, shdrs, symtabIdx)
		if symErr != nil {
			return nil, symErr
		}

		symbols = syms
	}

	relocs, err := readRelocations(name, raw, shdrs, sections)
	if err != nil {
		return nil, err
	}

	return &parsedObject{
		name:     name,
		sections: sections,
		symbols:  symbols,
		relocs:   relocs,
	}, nil
}

func parseELF64Header(name string, raw []byte) (elfHeaderMeta, error) {
	if len(raw) < elfHeaderSize {
		return elfHeaderMeta{}, fmt.Errorf("%w: %s truncated ELF header", ErrInvalidObject, name)
	}

	if !bytes.Equal(raw[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		return elfHeaderMeta{}, fmt.Errorf("%w: %s invalid ELF magic", ErrInvalidObject, name)
	}

	if raw[elfIdentClass] != elfClass64 || raw[elfIdentData] != elfData2LSB {
		return elfHeaderMeta{}, fmt.Errorf("%w: %s requires 64-bit little-endian ELF", ErrInvalidObject, name)
	}

	eType := binary.LittleEndian.Uint16(raw[16:18])
	eMachine := binary.LittleEndian.Uint16(raw[18:20])

	if eType != elfTypeRel || eMachine != elfMachineX64 {
		return elfHeaderMeta{}, fmt.Errorf(
			"%w: %s unsupported ELF type=%d machine=%d",
			ErrInvalidObject, name, eType, eMachine,
		)
	}

	shoff := binary.LittleEndian.Uint64(raw[40:48])
	shentsize := binary.LittleEndian.Uint16(raw[58:60])
	shnum := binary.LittleEndian.Uint16(raw[60:62])
	shstrndx := binary.LittleEndian.Uint16(raw[62:64])

	if shentsize != elfShdrSize || shstrndx >= shnum {
		return elfHeaderMeta{}, fmt.Errorf("%w: %s invalid section header table metadata", ErrInvalidObject, name)
	}

	return elfHeaderMeta{
		shoff:    shoff,
		shnum:    shnum,
		shstrndx: shstrndx,
	}, nil
}

func parseInputSections(
	name string,
	raw []byte,
	shdrs []rawShdr,
	shstrBytes []byte,
) ([]inputSection, int, error) {
	sections := make([]inputSection, len(shdrs))
	symtabIdx := -1

	for idx, shdr := range shdrs {
		secName := readCString(shstrBytes, shdr.nameOff)

		sec, secErr := buildInputSection(name, raw, idx, secName, shdr)
		if secErr != nil {
			return nil, -1, secErr
		}

		sections[idx] = sec

		if shdr.shType == elfShtSymtab {
			symtabIdx = idx
		}
	}

	return sections, symtabIdx, nil
}

func readSectionHeaders(name string, raw []byte, shoff uint64, shnum uint16) ([]rawShdr, error) {
	totalBytes := uint64(shnum) * elfShdrSize
	if shoff > uint64(len(raw)) || totalBytes > uint64(len(raw))-shoff {
		return nil, fmt.Errorf("%w: %s section header table out of bounds", ErrInvalidObject, name)
	}

	shdrs := make([]rawShdr, shnum)

	for idx := range shnum {
		off := shoff + uint64(idx)*elfShdrSize
		entry := raw[off : off+elfShdrSize]
		shdrs[idx] = rawShdr{
			nameOff: binary.LittleEndian.Uint32(entry[0:4]),
			shType:  binary.LittleEndian.Uint32(entry[4:8]),
			flags:   binary.LittleEndian.Uint64(entry[8:16]),
			addr:    binary.LittleEndian.Uint64(entry[16:24]),
			offset:  binary.LittleEndian.Uint64(entry[24:32]),
			size:    binary.LittleEndian.Uint64(entry[32:40]),
			link:    binary.LittleEndian.Uint32(entry[40:44]),
			info:    binary.LittleEndian.Uint32(entry[44:48]),
			align:   binary.LittleEndian.Uint64(entry[48:56]),
			entsize: binary.LittleEndian.Uint64(entry[56:64]),
		}
	}

	return shdrs, nil
}

func readSectionSlice(name string, raw []byte, shdr rawShdr) ([]byte, error) {
	if shdr.shType == elfShtNobits || shdr.size == 0 {
		return nil, nil
	}

	if shdr.offset > uint64(len(raw)) || shdr.size > uint64(len(raw))-shdr.offset {
		return nil, fmt.Errorf("%w: %s section data out of bounds", ErrInvalidObject, name)
	}

	return raw[shdr.offset : shdr.offset+shdr.size], nil
}

func buildInputSection(name string, raw []byte, idx int, secName string, shdr rawShdr) (inputSection, error) {
	class := classifySection(secName, shdr)

	var data []byte

	if class == secClassText || class == secClassRodata || class == secClassData {
		slice, err := readSectionSlice(name, raw, shdr)
		if err != nil {
			return inputSection{}, err
		}

		data = slice
	}

	align := max(shdr.align, 1)

	return inputSection{
		index:  idx,
		name:   secName,
		shType: shdr.shType,
		flags:  shdr.flags,
		align:  align,
		size:   shdr.size,
		data:   data,
		class:  class,
		outOff: 0,
		vaddr:  0,
	}, nil
}

func classifySection(secName string, shdr rawShdr) sectionClass {
	if shdr.flags&elfShfAlloc == 0 {
		return secClassIgnore
	}

	if secName == ".eh_frame" || strings.HasPrefix(secName, ".note.") {
		return secClassIgnore
	}

	if shdr.flags&elfShfExec != 0 {
		return secClassText
	}

	if shdr.flags&elfShfWrite != 0 {
		if shdr.shType == elfShtNobits {
			return secClassBss
		}

		return secClassData
	}

	return secClassRodata
}

func readSymbolTable(name string, raw []byte, shdrs []rawShdr, symtabIdx int) ([]inputSymbol, error) {
	symSh := shdrs[symtabIdx]
	if int(symSh.link) >= len(shdrs) {
		return nil, fmt.Errorf("%w: %s invalid symtab strtab link %d", ErrInvalidObject, name, symSh.link)
	}

	strtab, err := readSectionSlice(name, raw, shdrs[symSh.link])
	if err != nil {
		return nil, err
	}

	symBytes, err := readSectionSlice(name, raw, symSh)
	if err != nil {
		return nil, err
	}

	if len(symBytes)%elfSymSize != 0 {
		return nil, fmt.Errorf("%w: %s misaligned symtab size %d", ErrInvalidObject, name, len(symBytes))
	}

	count := len(symBytes) / elfSymSize
	syms := make([]inputSymbol, count)

	for idx := range count {
		off := idx * elfSymSize
		entry := symBytes[off : off+elfSymSize]
		nameOff := binary.LittleEndian.Uint32(entry[0:4])
		info := entry[4]
		syms[idx] = inputSymbol{
			name:  readCString(strtab, nameOff),
			bind:  info >> symBindShift,
			typ:   info & symTypeMask,
			shndx: binary.LittleEndian.Uint16(entry[6:8]),
			value: binary.LittleEndian.Uint64(entry[8:16]),
			size:  binary.LittleEndian.Uint64(entry[16:24]),
		}
	}

	return syms, nil
}

func readRelocations(name string, raw []byte, shdrs []rawShdr, secs []inputSection) ([]inputReloc, error) {
	var relocs []inputReloc

	for _, shdr := range shdrs {
		if shdr.shType != elfShtRela {
			continue
		}

		targetIdx := int(shdr.info)
		if targetIdx >= len(secs) || secs[targetIdx].class == secClassIgnore {
			continue
		}

		relaBytes, err := readSectionSlice(name, raw, shdr)
		if err != nil {
			return nil, err
		}

		if len(relaBytes)%elfRelaSize != 0 {
			return nil, fmt.Errorf("%w: %s misaligned relocation section size %d", ErrInvalidObject, name, len(relaBytes))
		}

		count := len(relaBytes) / elfRelaSize
		for idx := range count {
			off := idx * elfRelaSize
			entry := relaBytes[off : off+elfRelaSize]
			rOffset := binary.LittleEndian.Uint64(entry[0:8])
			rInfo := binary.LittleEndian.Uint64(entry[8:16])
			rAddend := decodeInt64LE(entry[16:24])

			relocs = append(relocs, inputReloc{
				targetSec: targetIdx,
				offset:    rOffset,
				symIdx:    uint32(rInfo >> relaSymShift),
				relType:   uint32(rInfo & relaTypeMask),
				addend:    rAddend,
			})
		}
	}

	return relocs, nil
}

func decodeInt64LE(raw []byte) int64 {
	bits := binary.LittleEndian.Uint64(raw)
	if bits <= math.MaxInt64 {
		return int64(bits)
	}

	return math.MinInt64 + int64(bits&math.MaxInt64)
}

func readCString(table []byte, offset uint32) string {
	if int(offset) >= len(table) {
		return ""
	}

	rest := table[offset:]
	before, _, ok := bytes.Cut(rest, []byte{0})

	if !ok {
		return string(rest)
	}

	return string(before)
}
