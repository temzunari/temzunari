package linker

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// StripMode controls which symbol and debug sections are stripped from the linked executable.
type StripMode uint8

const (
	// StripNone retains both `.symtab`/`.strtab` and DWARF debug sections.
	StripNone StripMode = iota
	// StripDebug strips `.debug_*` sections while retaining `.symtab`/`.strtab` and `.eh_frame`.
	StripDebug
	// StripAll strips both `.debug_*` sections and `.symtab`/`.strtab` (`.eh_frame` stays).
	StripAll
)

// ErrInvalidStripMode indicates an unrecognized --strip flag value.
var ErrInvalidStripMode = errors.New("invalid strip mode (expected none, debug, or all)")

// ParseStripMode parses a CLI --strip option value.
func ParseStripMode(raw string) (StripMode, error) {
	switch raw {
	case "", "none":
		return StripNone, nil
	case "debug":
		return StripDebug, nil
	case "all":
		return StripAll, nil
	default:
		return StripNone, ErrInvalidStripMode
	}
}

// ExtraSection represents a non-allocated ELF section (such as `.debug_*` or `.sframe`)
// appended to the linked executable's section table.
type ExtraSection struct {
	Name  string
	Data  []byte
	Align uint64
}

// DWARFBuilderFunc is invoked by the linker once final virtual addresses are known so
// DWARF 5 sections can encode exact linked PC ranges and symbol addresses.
type DWARFBuilderFunc func(textVAddr, textSize uint64, symVAddrs map[string]uint64) []ExtraSection

// SectionSize records the final byte size of a single ELF output section.
type SectionSize struct {
	Name string
	Size uint64
}

// SymbolSize records the final byte size and virtual address of a linked symbol.
type SymbolSize struct {
	Name    string
	Section string
	VAddr   uint64
	Size    uint64
}

// LinkReport captures ground-truth section and symbol sizes for `--size-report`.
type LinkReport struct {
	TotalBytes uint64
	BuildIDHex string
	Sections   []SectionSize
	Symbols    []SymbolSize
}

const (
	elfPtNote          uint32 = 4
	ntGNUBuildID       uint32 = 3
	buildIDDigestLen          = 20
	buildIDNoteSize           = 36 // 12B hdr + 4B "GNU\0" + 20B digest
	elfSttObject       uint8  = 1
	elfSttFunc         uint8  = 2
	elfShdrAlign       uint64 = 8
	elfSymAlign        uint64 = 8
	elfNoteAlign       uint64 = 4
	debugLinkCRCAlign  uint64 = 4
	debugLinkCRCBytes         = 4
	debugFilePerm             = 0o644
	elfShdrEntryBytes  uint16 = 64
	elfSymBindShift           = 4
	elfSymTypeMask            = 0x0f
)

type outputSymEntry struct {
	name   string
	vaddr  uint64
	size   uint64
	bind   uint8
	typ    uint8
	secKey string
}

type shstrTable struct {
	buf     []byte
	offsets map[string]uint32
}

func newShstrTable() *shstrTable {
	return &shstrTable{
		buf:     []byte{0},
		offsets: map[string]uint32{"": 0},
	}
}

func (tab *shstrTable) add(name string) uint32 {
	if off, ok := tab.offsets[name]; ok {
		return off
	}

	off := linkClampU32(len(tab.buf))
	tab.buf = append(tab.buf, name...)
	tab.buf = append(tab.buf, 0)
	tab.offsets[name] = off

	return off
}

type outShdr struct {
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

func computeDeterministicBuildID(lay *linkLayout, entryVAddr uint64) [buildIDDigestLen]byte {
	hasher := sha256.New()

	var tmp [8]byte

	binary.LittleEndian.PutUint64(tmp[:], entryVAddr)
	hasher.Write(tmp[:])
	hasher.Write(lay.text)
	hasher.Write(lay.data)

	if lay.hasBuildID && lay.buildIDOff+buildIDNoteSize <= uint64(len(lay.rodata)) {
		hasher.Write(lay.rodata[:lay.buildIDOff])
		hasher.Write(lay.rodata[lay.buildIDOff+buildIDNoteSize:])
	} else {
		hasher.Write(lay.rodata)
	}

	sum := hasher.Sum(nil)

	var digest [buildIDDigestLen]byte

	copy(digest[:], sum[:buildIDDigestLen])

	return digest
}

func encodeBuildIDNote(digest [buildIDDigestLen]byte) []byte {
	buf := make([]byte, buildIDNoteSize)
	binary.LittleEndian.PutUint32(buf[0:4], gnuNoteNameSize)
	binary.LittleEndian.PutUint32(buf[4:8], buildIDDigestLen)
	binary.LittleEndian.PutUint32(buf[8:12], ntGNUBuildID)
	copy(buf[12:16], []byte{'G', 'N', 'U', 0})
	copy(buf[16:buildIDNoteSize], digest[:])

	return buf
}

func encodeGNUDebuglink(debugFilename string, crc uint32) []byte {
	base := filepath.Base(debugFilename)
	rawLen := len(base) + 1
	align := int(debugLinkCRCAlign)
	paddedLen := ((rawLen + align - 1) / align) * align
	buf := make([]byte, paddedLen+debugLinkCRCBytes)
	copy(buf, base)
	binary.LittleEndian.PutUint32(buf[paddedLen:paddedLen+debugLinkCRCBytes], crc)

	return buf
}

func collectOutputSymbols(objects []*parsedObject) []outputSymEntry {
	seen := make(map[string]bool)

	var syms []outputSymEntry

	for _, obj := range objects {
		for _, sym := range obj.symbols {
			entry, ok := buildOutputSymEntry(obj, sym)
			if !ok {
				continue
			}

			key := entry.name + "|" + entry.secKey
			if seen[key] {
				continue
			}

			seen[key] = true

			syms = append(syms, entry)
		}
	}

	// ELF requires all STB_LOCAL symbols to precede STB_GLOBAL / STB_WEAK symbols.
	slices.SortFunc(syms, compareOutputSyms)

	return syms
}

func isOutputtableSymbol(obj *parsedObject, sym inputSymbol) bool {
	if sym.name == "" || sym.isUndef() || sym.isAbs || sym.isCommon {
		return false
	}

	return sym.typ != elfSttSection && int(sym.shndx) < len(obj.sections)
}

func buildOutputSymEntry(obj *parsedObject, sym inputSymbol) (outputSymEntry, bool) {
	if !isOutputtableSymbol(obj, sym) {
		return outputSymEntry{name: "", vaddr: 0, size: 0, bind: 0, typ: 0, secKey: ""}, false
	}

	sec := &obj.sections[sym.shndx]
	secKey := sectionClassOutputName(sec.class)

	if secKey == "" {
		return outputSymEntry{name: "", vaddr: 0, size: 0, bind: 0, typ: 0, secKey: ""}, false
	}

	symType := sym.typ
	if sec.class == secClassTdata || sec.class == secClassTbss {
		symType = elfSttTLS
	}

	return outputSymEntry{
		name:   sym.name,
		vaddr:  sec.vaddr + sym.value,
		size:   sym.size,
		bind:   sym.bind,
		typ:    symType,
		secKey: secKey,
	}, true
}

func sectionClassOutputName(class sectionClass) string {
	names := [...]string{
		secClassIgnore:    "",
		secClassText:      ".text",
		secClassRodata:    ".rodata",
		secClassEhFrame:   secNameEhFrame,
		secClassSFrame:    secNameSFrame,
		secClassRelro:     secNameData,
		secClassData:      secNameData,
		secClassInitArray: secNameData,
		secClassFiniArray: secNameData,
		secClassBss:       ".bss",
		secClassTdata:     ".tdata",
		secClassTbss:      ".tbss",
	}

	if int(class) < len(names) {
		return names[class]
	}

	return ""
}

func compareOutputSyms(left, right outputSymEntry) int {
	leftLocal := left.bind == elfStbLocal
	rightLocal := right.bind == elfStbLocal

	if leftLocal != rightLocal {
		if leftLocal {
			return -1
		}

		return 1
	}

	if left.vaddr != right.vaddr {
		if left.vaddr < right.vaddr {
			return -1
		}

		return 1
	}

	return strings.Compare(left.name, right.name)
}

type sectionTableBuilder struct {
	out        []byte
	shstr      *shstrTable
	shdrs      []outShdr
	secIndices map[string]uint16
}

func newSectionTableBuilder(base []byte) *sectionTableBuilder {
	return &sectionTableBuilder{
		out:   base,
		shstr: newShstrTable(),
		shdrs: []outShdr{
			{name: 0, typ: elfShtNull, flags: 0, addr: 0, offset: 0, size: 0, link: 0, info: 0, addralign: 0, entsize: 0},
		},
		secIndices: make(map[string]uint16),
	}
}

func (builder *sectionTableBuilder) addHeaderOnly(
	name string,
	typ uint32,
	flags, addr, offset, size, align uint64,
) {
	idx := linkClampU16(len(builder.shdrs))
	builder.secIndices[name] = idx
	builder.shdrs = append(builder.shdrs, outShdr{
		name:      builder.shstr.add(name),
		typ:       typ,
		flags:     flags,
		addr:      addr,
		offset:    offset,
		size:      size,
		link:      0,
		info:      0,
		addralign: max(align, 1),
		entsize:   0,
	})
}

func (builder *sectionTableBuilder) addAppendedSection(
	name string,
	typ uint32,
	align, entsize uint64,
	link, info uint32,
	data []byte,
) uint16 {
	builder.out = padToAlign(builder.out, max(align, 1))
	off := uint64(len(builder.out))
	builder.out = append(builder.out, data...)

	idx := linkClampU16(len(builder.shdrs))
	builder.secIndices[name] = idx
	builder.shdrs = append(builder.shdrs, outShdr{
		name:      builder.shstr.add(name),
		typ:       typ,
		flags:     0,
		addr:      0,
		offset:    off,
		size:      uint64(len(data)),
		link:      link,
		info:      info,
		addralign: max(align, 1),
		entsize:   entsize,
	})

	return idx
}

func (builder *sectionTableBuilder) appendSymtab(syms []outputSymEntry) {
	strtab := newShstrTable()
	symBuf := make([]byte, 0, (len(syms)+1)*elfSymSize)
	// Index 0: STN_UNDEF.
	symBuf = append(symBuf, make([]byte, elfSymSize)...)

	firstGlobal := uint32(1)
	foundGlobal := false

	for idx, sym := range syms {
		if !foundGlobal && sym.bind != elfStbLocal {
			firstGlobal = linkClampU32(idx + 1)
			foundGlobal = true
		}

		shndx := builder.secIndices[sym.secKey]
		symBuf = appendEncodedSym(symBuf, strtab.add(sym.name), sym.bind, sym.typ, shndx, sym.vaddr, sym.size)
	}

	if !foundGlobal {
		firstGlobal = linkClampU32(len(syms) + 1)
	}

	strIdx := builder.addAppendedSection(".strtab", elfShtStrtab, 1, 0, 0, 0, strtab.buf)
	builder.addAppendedSection(
		".symtab", elfShtSymtab, elfSymAlign, elfSymSize, uint32(strIdx), firstGlobal, symBuf,
	)
}

func appendEncodedSym(buf []byte, nameOff uint32, bind, typ uint8, shndx uint16, vaddr, size uint64) []byte {
	var rec [elfSymSize]byte

	binary.LittleEndian.PutUint32(rec[0:4], nameOff)
	rec[4] = (bind << elfSymBindShift) | (typ & elfSymTypeMask)
	rec[5] = 0
	binary.LittleEndian.PutUint16(rec[6:8], shndx)
	binary.LittleEndian.PutUint64(rec[8:16], vaddr)
	binary.LittleEndian.PutUint64(rec[16:24], size)

	return append(buf, rec[:]...)
}

func (builder *sectionTableBuilder) finish() []byte {
	shstrIdx := linkClampU16(len(builder.shdrs))
	shstrName := builder.shstr.add(".shstrtab")

	builder.out = padToAlign(builder.out, 1)
	shstrOff := uint64(len(builder.out))
	builder.out = append(builder.out, builder.shstr.buf...)

	builder.shdrs = append(builder.shdrs, outShdr{
		name:      shstrName,
		typ:       elfShtStrtab,
		flags:     0,
		addr:      0,
		offset:    shstrOff,
		size:      uint64(len(builder.shstr.buf)),
		link:      0,
		info:      0,
		addralign: 1,
		entsize:   0,
	})

	builder.out = padToAlign(builder.out, elfShdrAlign)
	shoff := uint64(len(builder.out))

	for _, shdr := range builder.shdrs {
		builder.out = appendEncodedShdr(builder.out, shdr)
	}

	// Patch ELF64 header section header fields (e_shoff, e_shentsize, e_shnum, e_shstrndx).
	binary.LittleEndian.PutUint64(builder.out[40:48], shoff)
	binary.LittleEndian.PutUint16(builder.out[58:60], elfShdrEntryBytes)
	binary.LittleEndian.PutUint16(builder.out[60:62], linkClampU16(len(builder.shdrs)))
	binary.LittleEndian.PutUint16(builder.out[62:64], shstrIdx)

	return builder.out
}

func appendEncodedShdr(buf []byte, shdr outShdr) []byte {
	var rec [elfShdrSize]byte

	binary.LittleEndian.PutUint32(rec[0:4], shdr.name)
	binary.LittleEndian.PutUint32(rec[4:8], shdr.typ)
	binary.LittleEndian.PutUint64(rec[8:16], shdr.flags)
	binary.LittleEndian.PutUint64(rec[16:24], shdr.addr)
	binary.LittleEndian.PutUint64(rec[24:32], shdr.offset)
	binary.LittleEndian.PutUint64(rec[32:40], shdr.size)
	binary.LittleEndian.PutUint32(rec[40:44], shdr.link)
	binary.LittleEndian.PutUint32(rec[44:48], shdr.info)
	binary.LittleEndian.PutUint64(rec[48:56], shdr.addralign)
	binary.LittleEndian.PutUint64(rec[56:64], shdr.entsize)

	return append(buf, rec[:]...)
}

type splitDebugOffsets struct {
	nobitsOnly     bool
	nobitsOff      uint64
	buildIDFileOff uint64
	cetNoteFileOff uint64
}

func addAllocatedSectionHeaders(builder *sectionTableBuilder, lay *linkLayout, split splitDebugOffsets) {
	progType := uint32(elfShtProgbits)
	sframeType := uint32(elfShtGNUSFrame)

	if split.nobitsOnly {
		progType = elfShtNobits
		sframeType = elfShtNobits
	}

	secOff := func(realOff uint64) uint64 {
		if split.nobitsOnly {
			return split.nobitsOff
		}

		return realOff
	}

	addAllocatedNoteAndROHeaders(builder, lay, split, progType, sframeType, secOff)
	addAllocatedTextAndDataHeaders(builder, lay, progType, secOff)
}

func addAllocatedNoteAndROHeaders(
	builder *sectionTableBuilder,
	lay *linkLayout,
	split splitDebugOffsets,
	progType, sframeType uint32,
	secOff func(uint64) uint64,
) {
	if lay.hasBuildID {
		off := lay.rodataFileOff + lay.buildIDOff
		if split.nobitsOnly {
			off = split.buildIDFileOff
		}

		builder.addHeaderOnly(
			".note.gnu.build-id", elfShtNote, elfShfAlloc,
			lay.rodataVAddr+lay.buildIDOff, off, buildIDNoteSize, elfNoteAlign,
		)
	}

	if lay.hasCETNote {
		off := lay.rodataFileOff + lay.cetNoteOff
		if split.nobitsOnly {
			off = split.cetNoteFileOff
		}

		builder.addHeaderOnly(
			".note.gnu.property", elfShtNote, elfShfAlloc,
			lay.rodataVAddr+lay.cetNoteOff, off, cetNoteSize, relocWidth64,
		)
	}

	builder.addHeaderOnly(
		".rodata", progType, elfShfAlloc,
		lay.rodataVAddr, secOff(lay.rodataFileOff), uint64(len(lay.rodata)), max(lay.rodataAlign, 1),
	)

	if lay.ehFrameSize > 0 {
		builder.addHeaderOnly(
			secNameEhFrame, progType, elfShfAlloc,
			lay.rodataVAddr+lay.ehFrameOff, secOff(lay.rodataFileOff+lay.ehFrameOff),
			lay.ehFrameSize, max(lay.ehFrameAlign, 1),
		)
	}

	if lay.hasSFrame && lay.sframeSize > 0 {
		builder.addHeaderOnly(
			secNameSFrame, sframeType, elfShfAlloc,
			lay.rodataVAddr+lay.sframeOff, secOff(lay.rodataFileOff+lay.sframeOff),
			lay.sframeSize, max(lay.sframeAlign, 1),
		)
	}
}

func addAllocatedTextAndDataHeaders(
	builder *sectionTableBuilder,
	lay *linkLayout,
	progType uint32,
	secOff func(uint64) uint64,
) {
	if lay.hasTLS && lay.tlsFileSz > 0 {
		builder.addHeaderOnly(
			".tdata", progType, elfShfAlloc|elfShfWrite|elfShfTLS,
			lay.rodataVAddr+lay.tlsImageOff, secOff(lay.rodataFileOff+lay.tlsImageOff),
			lay.tlsFileSz, max(lay.tlsAlign, 1),
		)
	}

	if lay.hasTLS && lay.tlsMemSz > lay.tlsFileSz {
		builder.addHeaderOnly(
			".tbss", elfShtNobits, elfShfAlloc|elfShfWrite|elfShfTLS,
			lay.rodataVAddr+lay.tlsImageOff+lay.tlsFileSz, secOff(lay.rodataFileOff+lay.tlsImageOff+lay.tlsFileSz),
			lay.tlsMemSz-lay.tlsFileSz, max(lay.tlsAlign, 1),
		)
	}

	builder.addHeaderOnly(
		".text", progType, elfShfAlloc|elfShfExec,
		lay.textVAddr, secOff(lay.textFileOff), uint64(len(lay.text)), max(lay.textAlign, 1),
	)

	if len(lay.data) > 0 {
		builder.addHeaderOnly(
			secNameData, progType, elfShfAlloc|elfShfWrite,
			lay.dataVAddr, secOff(lay.dataFileOff), uint64(len(lay.data)), max(lay.dataAlign, 1),
		)
	}

	if lay.bssSize > 0 {
		builder.addHeaderOnly(
			".bss", elfShtNobits, elfShfAlloc|elfShfWrite,
			lay.dataVAddr+lay.bssStartOff, secOff(lay.dataFileOff+uint64(len(lay.data))),
			lay.bssSize, max(lay.bssAlign, 1),
		)
	}
}

func buildSplitDebugELF(
	lay *linkLayout,
	entryVAddr uint64,
	buildIDNote []byte,
	syms []outputSymEntry,
	debugSecs []ExtraSection,
) []byte {
	hdrEnd := elfHeaderSize + uint64(lay.phdrCount)*elfPhdrSize
	base := make([]byte, 0, hdrEnd+buildIDNoteSize+cetNoteSize+relocWidth64)
	base = append(base, make([]byte, hdrEnd)...)

	split := splitDebugOffsets{
		nobitsOnly:     true,
		nobitsOff:      hdrEnd,
		buildIDFileOff: hdrEnd,
		cetNoteFileOff: hdrEnd,
	}

	// Keep real SHT_NOTE payloads (.note.gnu.build-id, .note.gnu.property) right after PHDRs
	// so gdb/debuginfod/readelf can verify notes and PHDR offsets stay strictly within the file.
	if lay.hasBuildID && len(buildIDNote) > 0 {
		base = padToAlign(base, elfNoteAlign)
		split.buildIDFileOff = uint64(len(base))
		base = append(base, buildIDNote...)
	}

	if lay.hasCETNote && lay.cetNoteOff+cetNoteSize <= uint64(len(lay.rodata)) {
		base = padToAlign(base, relocWidth64)
		split.cetNoteFileOff = uint64(len(base))
		base = append(base, lay.rodata[lay.cetNoteOff:lay.cetNoteOff+cetNoteSize]...)
	}

	split.nobitsOff = uint64(len(base))

	writeELFHeader(base, lay, entryVAddr)
	writeSplitDebugProgramHeaders(base, lay, split)

	builder := newSectionTableBuilder(base)
	addAllocatedSectionHeaders(builder, lay, split)
	appendExtraSections(builder, debugSecs)
	builder.appendSymtab(syms)

	return builder.finish()
}

func writeSplitDebugProgramHeaders(out []byte, lay *linkLayout, split splitDebugOffsets) {
	phOff := uint64(elfHeaderSize)
	emitPhdr := func(pType, pFlags uint32, pOffset, pVAddr, pFileSz, pMemSz, pAlign uint64) {
		writePhdr(out[phOff:phOff+elfPhdrSize], pType, pFlags, pOffset, pVAddr, pFileSz, pMemSz, pAlign)
		phOff += elfPhdrSize
	}

	if lay.pie {
		phdrTblSz := uint64(lay.phdrCount) * elfPhdrSize
		emitPhdr(
			elfPtPhdr, elfPfR, elfHeaderSize, lay.baseAddr+elfHeaderSize,
			phdrTblSz, phdrTblSz, relocWidth64,
		)
	}

	// Segment 0 covers the ELF header, PHDR table, and kept note payloads in the .debug file.
	roMemSize := lay.rodataFileOff + uint64(len(lay.rodata))
	emitPhdr(elfPtLoad, elfPfR, 0, lay.baseAddr, split.nobitsOff, roMemSize, lay.rodataSegmentAlign())

	// Stripped loadable segments retain exact p_vaddr/p_memsz/p_align with p_filesz = 0 (objcopy style).
	textSize := uint64(len(lay.text))
	emitPhdr(elfPtLoad, elfPfR|elfPfX, 0, lay.textVAddr, 0, textSize, lay.textSegmentAlign())

	if lay.hasDataSeg {
		dataMemSz := lay.bssStartOff + lay.bssSize
		emitPhdr(elfPtLoad, elfPfR|elfPfW, 0, lay.dataVAddr, 0, dataMemSz, lay.dataSegmentAlign())
	}

	if lay.hasTLS {
		emitPhdr(
			elfPtTLS, elfPfR, split.nobitsOff, lay.rodataVAddr+lay.tlsImageOff,
			0, lay.tlsMemSz, max(lay.tlsAlign, 1),
		)
	}

	if lay.hasRelro {
		emitPhdr(elfPtGNURelro, elfPfR, split.nobitsOff, lay.dataVAddr, 0, lay.relroSize, 1)
	}

	if lay.hasBuildID {
		emitPhdr(
			elfPtNote, elfPfR, split.buildIDFileOff, lay.rodataVAddr+lay.buildIDOff,
			buildIDNoteSize, buildIDNoteSize, elfNoteAlign,
		)
	}

	if lay.hasCETNote {
		emitPhdr(
			elfPtGNUProperty, elfPfR, split.cetNoteFileOff, lay.rodataVAddr+lay.cetNoteOff,
			cetNoteSize, cetNoteSize, relocWidth64,
		)
	}

	if lay.hasSFrame {
		emitPhdr(
			elfPtGNUSFrame, elfPfR, split.nobitsOff, lay.rodataVAddr+lay.sframeOff,
			0, lay.sframeSize, max(lay.sframeAlign, 1),
		)
	}

	emitPhdr(elfPtGNUStack, elfPfR|elfPfW, 0, 0, 0, 0, stackAlign)
}

func appendExtraSections(builder *sectionTableBuilder, secs []ExtraSection) {
	for _, sec := range secs {
		if len(sec.Data) > 0 {
			builder.addAppendedSection(sec.Name, elfShtProgbits, max(sec.Align, 1), 0, 0, 0, sec.Data)
		}
	}
}

func filterNonAllocatedExtraSections(secs []ExtraSection, hasAllocSFrame bool) []ExtraSection {
	if !hasAllocSFrame {
		return secs
	}

	filtered := make([]ExtraSection, 0, len(secs))

	for _, sec := range secs {
		if sec.Name == secNameSFrame {
			continue
		}

		filtered = append(filtered, sec)
	}

	return filtered
}

func finalizeExecutableWithMetadata(
	lay *linkLayout,
	entryVAddr uint64,
	objects []*parsedObject,
	globals map[string]resolvedSym,
	opts Options,
) ([]byte, error) {
	digest := computeDeterministicBuildID(lay, entryVAddr)
	buildIDNote := encodeBuildIDNote(digest)

	if lay.hasBuildID && lay.buildIDOff+buildIDNoteSize <= uint64(len(lay.rodata)) {
		copy(lay.rodata[lay.buildIDOff:lay.buildIDOff+buildIDNoteSize], buildIDNote)
	}

	baseELF := emitExecutableELF(lay, entryVAddr)
	syms := collectOutputSymbols(objects)
	debugSecs := invokeDWARFBuilder(lay, globals, opts)
	nonDebugSecs := filterNonAllocatedExtraSections(opts.ExtraSections, lay.hasSFrame)

	var debugLinkData []byte

	if opts.SplitDebugPath != "" {
		splitBytes := buildSplitDebugELF(lay, entryVAddr, buildIDNote, syms, debugSecs)

		writeErr := writeSplitDebugFile(opts.SplitDebugPath, splitBytes)
		if writeErr != nil {
			return nil, writeErr
		}

		debugLinkData = encodeGNUDebuglink(opts.SplitDebugPath, crc32.ChecksumIEEE(splitBytes))
		debugSecs = nil
	}

	builder := newSectionTableBuilder(baseELF)
	addAllocatedSectionHeaders(builder, lay, splitDebugOffsets{
		nobitsOnly:     false,
		nobitsOff:      0,
		buildIDFileOff: 0,
		cetNoteFileOff: 0,
	})
	appendExtraSections(builder, nonDebugSecs)

	if opts.Strip == StripNone {
		appendExtraSections(builder, debugSecs)
	}

	if len(debugLinkData) > 0 {
		builder.addAppendedSection(".gnu_debuglink", elfShtProgbits, debugLinkCRCAlign, 0, 0, 0, debugLinkData)
	}

	if opts.Strip != StripAll {
		builder.appendSymtab(syms)
	}

	finalBytes := builder.finish()
	populateLinkReport(opts.Report, finalBytes, digest, lay, nonDebugSecs, debugSecs, syms)

	return finalBytes, nil
}

func invokeDWARFBuilder(lay *linkLayout, globals map[string]resolvedSym, opts Options) []ExtraSection {
	if opts.DWARFBuilder == nil {
		return nil
	}

	symMap := make(map[string]uint64, len(globals))
	for name, resolved := range globals {
		symMap[name] = resolved.vaddr
	}

	return opts.DWARFBuilder(lay.textVAddr, uint64(len(lay.text)), symMap)
}

func writeSplitDebugFile(path string, data []byte) error {
	err := os.WriteFile(path, data, debugFilePerm)
	if err != nil {
		return fmt.Errorf("write split debug file %q: %w", path, err)
	}

	return nil
}

func populateLinkReport(
	report *LinkReport,
	finalBytes []byte,
	digest [buildIDDigestLen]byte,
	lay *linkLayout,
	extraSecs, debugSecs []ExtraSection,
	syms []outputSymEntry,
) {
	if report == nil {
		return
	}

	report.TotalBytes = uint64(len(finalBytes))
	report.BuildIDHex = hex.EncodeToString(digest[:])
	report.Sections = []SectionSize{
		{Name: ".text", Size: uint64(len(lay.text))},
		{Name: ".rodata", Size: uint64(len(lay.rodata))},
		{Name: secNameData, Size: uint64(len(lay.data))},
		{Name: ".bss", Size: lay.bssSize},
		{Name: secNameEhFrame, Size: lay.ehFrameSize},
	}

	if lay.hasSFrame {
		report.Sections = append(report.Sections, SectionSize{Name: secNameSFrame, Size: lay.sframeSize})
	}

	for _, sec := range extraSecs {
		report.Sections = append(report.Sections, SectionSize{Name: sec.Name, Size: uint64(len(sec.Data))})
	}

	for _, sec := range debugSecs {
		report.Sections = append(report.Sections, SectionSize{Name: sec.Name, Size: uint64(len(sec.Data))})
	}

	report.Symbols = make([]SymbolSize, 0, len(syms))
	for _, sym := range syms {
		report.Symbols = append(report.Symbols, SymbolSize{
			Name:    sym.name,
			Section: sym.secKey,
			VAddr:   sym.vaddr,
			Size:    sym.size,
		})
	}
}

func linkClampU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if uint64(val) > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func linkClampU16(val int) uint16 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxUint16 {
		return math.MaxUint16
	}

	return uint16(val)
}
