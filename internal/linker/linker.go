// Package linker implements a pure-Go static ELF64 linker for Linux x86-64 executables,
// merging relocatable `.o` objects without any external linker (`mold`/`ld`) or libc dependency.
package linker

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

const (
	defaultEntrySym = "_start"
	baseVAddr       = uint64(0x400000)
	pageSize        = uint64(0x1000)
	execFilePerm    = 0o755
	stackAlign      = uint64(16)
	minPhdrCount    = uint16(3) // PT_LOAD(rodata+hdr), PT_LOAD(text), PT_GNU_STACK
	relocWidth32    = uint64(4)
	relocWidth64    = uint64(8)
)

var (
	// ErrInvalidOptions indicates Link received missing object inputs or output path.
	ErrInvalidOptions = errors.New("invalid linker options")
	// ErrInvalidObject indicates a malformed or unsupported ELF64 relocatable input.
	ErrInvalidObject = errors.New("invalid ELF64 relocatable object")
	// ErrUndefinedSymbol indicates an unresolved symbol reference or missing entry point.
	ErrUndefinedSymbol = errors.New("undefined symbol")
	// ErrDuplicateSymbol indicates multiple strong global definitions for the same symbol.
	ErrDuplicateSymbol = errors.New("duplicate strong global symbol")
	// ErrRelocationOverflow indicates a relocation displacement or value exceeds its field width.
	ErrRelocationOverflow = errors.New("relocation overflow")
)

// NamedObject pairs a diagnostic label with raw ELF64 `.o` bytes for in-memory linking.
type NamedObject struct {
	Name  string
	Bytes []byte
}

// Options configures a pure-Go static ELF64 link invocation.
type Options struct {
	InMemoryObjects []NamedObject
	ObjectPaths     []string
	OutputPath      string
	EntrySymbol     string
}

type resolvedSym struct {
	vaddr uint64
	weak  bool
}

type linkLayout struct {
	rodata        []byte
	rodataFileOff uint64
	rodataVAddr   uint64

	text        []byte
	textFileOff uint64
	textVAddr   uint64

	data        []byte
	dataFileOff uint64
	dataVAddr   uint64
	bssStartOff uint64
	bssSize     uint64
	hasDataSeg  bool

	phdrCount uint16
	fileSize  uint64
}

// Link statically links all input ELF64 objects into a standalone Linux x86-64 executable.
func Link(opts Options) error {
	return LinkContext(context.Background(), opts)
}

// LinkContext statically links all input ELF64 objects into opts.OutputPath under ctx.
func LinkContext(ctx context.Context, opts Options) error {
	ctxErr := ctx.Err()
	if ctxErr != nil {
		return fmt.Errorf("link canceled: %w", ctxErr)
	}

	if (len(opts.InMemoryObjects) == 0 && len(opts.ObjectPaths) == 0) || opts.OutputPath == "" {
		return fmt.Errorf("%w: input objects and output path are required", ErrInvalidOptions)
	}

	entry := opts.EntrySymbol
	if entry == "" {
		entry = defaultEntrySym
	}

	objects, err := loadAllObjects(opts)
	if err != nil {
		return err
	}

	binaryBytes, err := linkParsedObjects(objects, entry)
	if err != nil {
		return err
	}

	return writeExecutableAtomically(opts.OutputPath, binaryBytes)
}

func writeExecutableAtomically(outputPath string, data []byte) error {
	dir := filepath.Dir(outputPath)

	tmpFile, err := os.CreateTemp(dir, ".tmznr-link-*")
	if err != nil {
		return fmt.Errorf("create temp executable in %q: %w", dir, err)
	}

	tmpPath := tmpFile.Name()
	cleanup := true

	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	_, writeErr := tmpFile.Write(data)
	if writeErr != nil {
		_ = tmpFile.Close()

		return fmt.Errorf("write linked executable %q: %w", outputPath, writeErr)
	}

	chmodErr := tmpFile.Chmod(execFilePerm)
	if chmodErr != nil {
		_ = tmpFile.Close()

		return fmt.Errorf("chmod linked executable %q: %w", outputPath, chmodErr)
	}

	closeErr := tmpFile.Close()
	if closeErr != nil {
		return fmt.Errorf("close linked executable %q: %w", outputPath, closeErr)
	}

	renameErr := os.Rename(tmpPath, outputPath)
	if renameErr != nil {
		return fmt.Errorf("install linked executable %q: %w", outputPath, renameErr)
	}

	cleanup = false

	return nil
}

func loadAllObjects(opts Options) ([]*parsedObject, error) {
	objects := make([]*parsedObject, 0, len(opts.InMemoryObjects)+len(opts.ObjectPaths))

	for _, memObj := range opts.InMemoryObjects {
		parsed, err := parseELF64Object(memObj.Name, memObj.Bytes)
		if err != nil {
			return nil, err
		}

		objects = append(objects, parsed)
	}

	for _, path := range opts.ObjectPaths {
		// #nosec G304 -- path is an explicit linker input object file requested by the caller.
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read object %q: %w", path, err)
		}

		parsed, err := parseELF64Object(path, raw)
		if err != nil {
			return nil, err
		}

		objects = append(objects, parsed)
	}

	return objects, nil
}

func linkParsedObjects(objects []*parsedObject, entrySym string) ([]byte, error) {
	lay := layoutSections(objects)

	globals, err := resolveGlobalSymbols(objects)
	if err != nil {
		return nil, err
	}

	entry, ok := globals[entrySym]
	if !ok {
		return nil, fmt.Errorf("%w: entry symbol %q", ErrUndefinedSymbol, entrySym)
	}

	relocErr := applyAllRelocations(objects, &lay, globals)
	if relocErr != nil {
		return nil, relocErr
	}

	return emitExecutableELF(&lay, entry.vaddr), nil
}

func layoutSections(objects []*parsedObject) linkLayout {
	lay, maxRodataAlign, maxBssAlign := mergeInputSections(objects)
	computeSegmentOffsets(&lay, maxRodataAlign, maxBssAlign)
	assignSectionVAddrs(objects, &lay)

	return lay
}

func mergeInputSections(objects []*parsedObject) (linkLayout, uint64, uint64) {
	var (
		lay            linkLayout
		maxRodataAlign = uint64(1)
		maxBssAlign    = uint64(1)
	)

	// Merge section payloads in object order, recording each section's relative offset.
	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			mergeSingleSection(&lay, sec, &maxRodataAlign, &maxBssAlign)
		}
	}

	return lay, maxRodataAlign, maxBssAlign
}

func mergeSingleSection(lay *linkLayout, sec *inputSection, maxRodataAlign, maxBssAlign *uint64) {
	switch sec.class {
	case secClassRodata:
		if sec.align > *maxRodataAlign {
			*maxRodataAlign = sec.align
		}

		lay.rodata = padToAlign(lay.rodata, sec.align)
		sec.outOff = uint64(len(lay.rodata))
		lay.rodata = append(lay.rodata, sec.data...)
	case secClassText:
		lay.text = padToAlign(lay.text, sec.align)
		sec.outOff = uint64(len(lay.text))
		lay.text = append(lay.text, sec.data...)
	case secClassData:
		lay.data = padToAlign(lay.data, sec.align)
		sec.outOff = uint64(len(lay.data))
		lay.data = append(lay.data, sec.data...)
	case secClassBss:
		if sec.size == 0 {
			return
		}

		if sec.align > *maxBssAlign {
			*maxBssAlign = sec.align
		}

		lay.bssSize = alignUpU64(lay.bssSize, sec.align)
		sec.outOff = lay.bssSize
		lay.bssSize += sec.size
	case secClassIgnore:
		return
	}
}

func computeSegmentOffsets(lay *linkLayout, maxRodataAlign, maxBssAlign uint64) {
	lay.hasDataSeg = len(lay.data) > 0 || lay.bssSize > 0
	lay.phdrCount = minPhdrCount

	if lay.hasDataSeg {
		lay.phdrCount++
	}

	hdrEnd := elfHeaderSize + uint64(lay.phdrCount)*elfPhdrSize
	lay.rodataFileOff = alignUpU64(hdrEnd, maxRodataAlign)
	lay.rodataVAddr = baseVAddr + lay.rodataFileOff

	rodataEnd := lay.rodataFileOff + uint64(len(lay.rodata))
	lay.textFileOff = alignUpU64(rodataEnd, pageSize)
	lay.textVAddr = baseVAddr + lay.textFileOff

	textEnd := lay.textFileOff + uint64(len(lay.text))
	if lay.hasDataSeg {
		lay.dataFileOff = alignUpU64(textEnd, pageSize)
		lay.dataVAddr = baseVAddr + lay.dataFileOff
		lay.bssStartOff = alignUpU64(uint64(len(lay.data)), maxBssAlign)
		lay.fileSize = lay.dataFileOff + uint64(len(lay.data))
	} else {
		lay.fileSize = textEnd
	}
}

func assignSectionVAddrs(objects []*parsedObject, lay *linkLayout) {
	// Assign final virtual addresses to every included input section.
	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			switch sec.class {
			case secClassRodata:
				sec.vaddr = lay.rodataVAddr + sec.outOff
			case secClassText:
				sec.vaddr = lay.textVAddr + sec.outOff
			case secClassData:
				sec.vaddr = lay.dataVAddr + sec.outOff
			case secClassBss:
				sec.vaddr = lay.dataVAddr + lay.bssStartOff + sec.outOff
			case secClassIgnore:
				continue
			}
		}
	}
}

func resolveGlobalSymbols(objects []*parsedObject) (map[string]resolvedSym, error) {
	globals := make(map[string]resolvedSym)

	for _, obj := range objects {
		for _, sym := range obj.symbols {
			err := recordGlobalSymbol(globals, obj, sym)
			if err != nil {
				return nil, err
			}
		}
	}

	return globals, nil
}

func recordGlobalSymbol(globals map[string]resolvedSym, obj *parsedObject, sym inputSymbol) error {
	if sym.bind != elfStbGlobal && sym.bind != elfStbWeak {
		return nil
	}

	if sym.shndx == elfShnUndef || sym.name == "" {
		return nil
	}

	vaddr, ok, err := symbolVirtualAddr(obj, sym)
	if err != nil {
		return err
	}

	if !ok {
		return nil
	}

	return mergeGlobalSymbol(globals, sym.name, vaddr, sym.bind == elfStbWeak)
}

func mergeGlobalSymbol(globals map[string]resolvedSym, name string, vaddr uint64, isWeak bool) error {
	if prev, exists := globals[name]; exists {
		if !prev.weak && !isWeak {
			return fmt.Errorf("%w: %q", ErrDuplicateSymbol, name)
		}

		if !prev.weak && isWeak {
			return nil
		}
	}

	globals[name] = resolvedSym{vaddr: vaddr, weak: isWeak}

	return nil
}

func symbolVirtualAddr(obj *parsedObject, sym inputSymbol) (uint64, bool, error) {
	if sym.shndx == elfShnAbs {
		return sym.value, true, nil
	}

	if sym.shndx == elfShnCommon {
		return 0, false, fmt.Errorf("%w: %s common symbol %q unsupported", ErrInvalidObject, obj.name, sym.name)
	}

	secIdx := int(sym.shndx)
	if secIdx >= len(obj.sections) {
		return 0, false, fmt.Errorf(
			"%w: %s symbol %q has out-of-range shndx %d",
			ErrInvalidObject, obj.name, sym.name, sym.shndx,
		)
	}

	sec := &obj.sections[secIdx]
	if sec.class == secClassIgnore {
		return 0, false, nil
	}

	if sym.typ == elfSttSection {
		return sec.vaddr, true, nil
	}

	return sec.vaddr + sym.value, true, nil
}

func applyAllRelocations(objects []*parsedObject, lay *linkLayout, globals map[string]resolvedSym) error {
	for _, obj := range objects {
		for _, rel := range obj.relocs {
			err := applySingleReloc(obj, lay, globals, rel)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func applySingleReloc(
	obj *parsedObject,
	lay *linkLayout,
	globals map[string]resolvedSym,
	rel inputReloc,
) error {
	if rel.relType == relocNone {
		return nil
	}

	if int(rel.symIdx) >= len(obj.symbols) {
		return fmt.Errorf("%w: %s relocation references invalid symIdx %d", ErrInvalidObject, obj.name, rel.symIdx)
	}

	targetSec := &obj.sections[rel.targetSec]
	buf := sectionOutputBuffer(lay, targetSec.class)
	patchOff := targetSec.outOff + rel.offset
	placeVAddr := targetSec.vaddr + rel.offset

	symAddr, err := resolveRelocTarget(obj, globals, obj.symbols[rel.symIdx])
	if err != nil {
		return err
	}

	return writeRelocationValue(obj.name, buf, patchOff, placeVAddr, symAddr, rel)
}

func sectionOutputBuffer(lay *linkLayout, class sectionClass) []byte {
	switch class {
	case secClassText:
		return lay.text
	case secClassRodata:
		return lay.rodata
	case secClassData:
		return lay.data
	case secClassBss, secClassIgnore:
		return nil
	default:
		return nil
	}
}

func resolveRelocTarget(obj *parsedObject, globals map[string]resolvedSym, sym inputSymbol) (uint64, error) {
	if sym.bind == elfStbLocal {
		vaddr, ok, err := symbolVirtualAddr(obj, sym)
		if err != nil {
			return 0, err
		}

		if !ok {
			return 0, fmt.Errorf("%w: %s local symbol %q in ignored section", ErrUndefinedSymbol, obj.name, sym.name)
		}

		return vaddr, nil
	}

	resolved, ok := globals[sym.name]
	if !ok {
		return 0, fmt.Errorf("%w: %q referenced from %s", ErrUndefinedSymbol, sym.name, obj.name)
	}

	return resolved.vaddr, nil
}

func writeRelocationValue(
	objName string,
	buf []byte,
	patchOff uint64,
	placeVAddr uint64,
	symAddr uint64,
	rel inputReloc,
) error {
	target := addSignedOffset(symAddr, rel.addend)

	switch rel.relType {
	case relocPC32, relocPLT32:
		return writeSignedReloc32(objName, buf, patchOff, target-placeVAddr, "PC32/PLT32")
	case reloc64:
		return writeReloc64(objName, buf, patchOff, target, "reloc64")
	case relocPC64:
		return writeReloc64(objName, buf, patchOff, target-placeVAddr, "relocPC64")
	case reloc32:
		return writeUnsignedReloc32(objName, buf, patchOff, symAddr, rel.addend)
	case reloc32S:
		return writeSignedReloc32(objName, buf, patchOff, target, "R_X86_64_32S")
	default:
		return fmt.Errorf("%w: unsupported x86-64 relocation type %d in %s", ErrInvalidObject, rel.relType, objName)
	}
}

func addSignedOffset(base uint64, addend int64) uint64 {
	if addend >= 0 {
		return base + uint64(addend)
	}

	return base - negInt64Magnitude(addend)
}

func negInt64Magnitude(val int64) uint64 {
	// Caller guarantees val < 0, so -(val + 1) lies in [0, math.MaxInt64].
	shifted := -(val + 1)
	if shifted < 0 {
		return 0
	}

	return uint64(shifted) + 1
}

func writeReloc64(objName string, buf []byte, patchOff, val uint64, label string) error {
	if patchOff+relocWidth64 > uint64(len(buf)) {
		return fmt.Errorf("%w: %s %s offset out of bounds", ErrInvalidObject, objName, label)
	}

	binary.LittleEndian.PutUint64(buf[patchOff:patchOff+relocWidth64], val)

	return nil
}

func writeSignedReloc32(objName string, buf []byte, patchOff, bits uint64, label string) error {
	if patchOff+relocWidth32 > uint64(len(buf)) {
		return fmt.Errorf("%w: %s %s offset out of bounds", ErrInvalidObject, objName, label)
	}

	const minSigned32Bits = ^uint64(math.MaxInt32)

	if bits > math.MaxInt32 && bits < minSigned32Bits {
		return fmt.Errorf("%w: %s value 0x%x out of range in %s", ErrRelocationOverflow, label, bits, objName)
	}

	low32 := uint32(bits & math.MaxUint32)
	binary.LittleEndian.PutUint32(buf[patchOff:patchOff+relocWidth32], low32)

	return nil
}

func writeUnsignedReloc32(objName string, buf []byte, patchOff, symAddr uint64, addend int64) error {
	if patchOff+relocWidth32 > uint64(len(buf)) {
		return fmt.Errorf("%w: %s reloc32 offset out of bounds", ErrInvalidObject, objName)
	}

	val, ok := addSignedCheckedU32(symAddr, addend)
	if !ok {
		return fmt.Errorf("%w: R_X86_64_32 value out of range in %s", ErrRelocationOverflow, objName)
	}

	binary.LittleEndian.PutUint32(buf[patchOff:patchOff+relocWidth32], val)

	return nil
}

func addSignedCheckedU32(base uint64, addend int64) (uint32, bool) {
	var sum uint64

	if addend >= 0 {
		delta := uint64(addend)
		if delta > math.MaxUint64-base {
			return 0, false
		}

		sum = base + delta
	} else {
		magnitude := negInt64Magnitude(addend)
		if magnitude > base {
			return 0, false
		}

		sum = base - magnitude
	}

	if sum > math.MaxUint32 {
		return 0, false
	}

	return uint32(sum), true
}

func emitExecutableELF(lay *linkLayout, entryVAddr uint64) []byte {
	out := make([]byte, lay.fileSize)

	// ELF64 Header (64 bytes).
	copy(out[0:4], []byte{0x7f, 'E', 'L', 'F'})
	out[elfIdentClass] = elfClass64
	out[elfIdentData] = elfData2LSB
	out[elfIdentVer] = elfVersionCur

	binary.LittleEndian.PutUint16(out[16:18], elfTypeExec)
	binary.LittleEndian.PutUint16(out[18:20], elfMachineX64)
	binary.LittleEndian.PutUint32(out[20:24], elfVersionCur)
	binary.LittleEndian.PutUint64(out[24:32], entryVAddr)
	binary.LittleEndian.PutUint64(out[32:40], elfHeaderSize) // e_phoff
	binary.LittleEndian.PutUint16(out[52:54], elfHeaderSize) // e_ehsize
	binary.LittleEndian.PutUint16(out[54:56], elfPhdrSize)   // e_phentsize
	binary.LittleEndian.PutUint16(out[56:58], lay.phdrCount)

	phOff := uint64(elfHeaderSize)

	// Segment 0: ELF header + PHDR table + .rodata (PF_R).
	roSegSize := lay.rodataFileOff + uint64(len(lay.rodata))
	writePhdr(out[phOff:phOff+elfPhdrSize], elfPtLoad, elfPfR, 0, baseVAddr, roSegSize, roSegSize, pageSize)
	phOff += elfPhdrSize

	// Segment 1: .text (PF_R | PF_X).
	textSize := uint64(len(lay.text))
	writePhdr(
		out[phOff:phOff+elfPhdrSize],
		elfPtLoad, elfPfR|elfPfX, lay.textFileOff, lay.textVAddr, textSize, textSize, pageSize,
	)

	phOff += elfPhdrSize

	// Segment 2 (optional): .data + .bss (PF_R | PF_W).
	if lay.hasDataSeg {
		dataFileSz := uint64(len(lay.data))
		dataMemSz := lay.bssStartOff + lay.bssSize
		writePhdr(
			out[phOff:phOff+elfPhdrSize],
			elfPtLoad, elfPfR|elfPfW, lay.dataFileOff, lay.dataVAddr, dataFileSz, dataMemSz, pageSize,
		)

		phOff += elfPhdrSize
	}

	// Non-executable stack marker (PT_GNU_STACK, PF_R | PF_W).
	writePhdr(out[phOff:phOff+elfPhdrSize], elfPtGNUStack, elfPfR|elfPfW, 0, 0, 0, 0, stackAlign)

	// Copy merged section contents into their page-aligned file slots.
	copy(out[lay.rodataFileOff:], lay.rodata)
	copy(out[lay.textFileOff:], lay.text)

	if len(lay.data) > 0 {
		copy(out[lay.dataFileOff:], lay.data)
	}

	return out
}

func writePhdr(buf []byte, pType, pFlags uint32, pOffset, pVAddr, pFileSz, pMemSz, pAlign uint64) {
	binary.LittleEndian.PutUint32(buf[0:4], pType)
	binary.LittleEndian.PutUint32(buf[4:8], pFlags)
	binary.LittleEndian.PutUint64(buf[8:16], pOffset)
	binary.LittleEndian.PutUint64(buf[16:24], pVAddr)
	binary.LittleEndian.PutUint64(buf[24:32], pVAddr) // p_paddr == p_vaddr
	binary.LittleEndian.PutUint64(buf[32:40], pFileSz)
	binary.LittleEndian.PutUint64(buf[40:48], pMemSz)
	binary.LittleEndian.PutUint64(buf[48:56], pAlign)
}

func padToAlign(buf []byte, align uint64) []byte {
	if align <= 1 {
		return buf
	}

	rem := uint64(len(buf)) % align
	if rem == 0 {
		return buf
	}

	pad := make([]byte, align-rem)

	return append(buf, pad...)
}

func alignUpU64(val, align uint64) uint64 {
	if align <= 1 {
		return val
	}

	rem := val % align
	if rem == 0 {
		return val
	}

	return val + (align - rem)
}
