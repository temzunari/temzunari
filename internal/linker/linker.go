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
	GCSections      bool
	PIE             bool
	NoRELRO         bool
	Strip           StripMode
	SplitDebugPath  string
	ExtraSections   []ExtraSection
	DWARFBuilder    DWARFBuilderFunc
	Report          *LinkReport
}

type resolvedSym struct {
	vaddr uint64
	weak  bool
	isAbs bool
}

type linkLayout struct {
	pie      bool
	baseAddr uint64

	rodata        []byte
	rodataFileOff uint64
	rodataVAddr   uint64
	rodataAlign   uint64
	ehFrameOff    uint64
	ehFrameSize   uint64
	ehFrameAlign  uint64
	sframeOff     uint64
	sframeSize    uint64
	sframeAlign   uint64
	hasSFrame     bool
	tlsInfoOff    uint64
	tlsImageOff   uint64
	tlsFileSz     uint64
	tlsMemSz      uint64
	tlsAlign      uint64
	hasTLS        bool
	tlsInRelro    bool
	cetNoteOff    uint64
	hasCETNote    bool
	buildIDOff    uint64
	hasBuildID    bool
	relaDynOff    uint64
	relaDynSize   uint64

	text        []byte
	textFileOff uint64
	textVAddr   uint64
	textAlign   uint64

	data          []byte
	dataFileOff   uint64
	dataVAddr     uint64
	dataAlign     uint64
	relroSize     uint64
	hasRelro      bool
	initArrayOff  uint64
	initArraySize uint64
	finiArrayOff  uint64
	finiArraySize uint64
	commonOffs    map[string]uint64
	got           gotLayout
	bssStartOff   uint64
	bssSize       uint64
	bssAlign      uint64
	hasDataSeg    bool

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

	if opts.OutputPath == "" {
		return fmt.Errorf("%w: output path is required", ErrInvalidOptions)
	}

	binaryBytes, err := LinkBytes(opts)
	if err != nil {
		return err
	}

	return writeExecutableAtomically(opts.OutputPath, binaryBytes)
}

// LinkBytes statically links all input ELF64 objects and returns the executable ELF64 bytes in memory.
func LinkBytes(opts Options) ([]byte, error) {
	if len(opts.InMemoryObjects) == 0 && len(opts.ObjectPaths) == 0 {
		return nil, fmt.Errorf("%w: input objects are required", ErrInvalidOptions)
	}

	entry := opts.EntrySymbol
	if entry == "" {
		entry = defaultEntrySym
	}

	objects, err := loadAllObjects(opts)
	if err != nil {
		return nil, err
	}

	return linkParsedObjects(objects, entry, opts)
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

	var archives []*parsedArchive

	ingest := func(name string, raw []byte) error {
		if isStaticArchive(raw) {
			arch, err := parseStaticArchive(name, raw)
			if err != nil {
				return err
			}

			archives = append(archives, arch)

			return nil
		}

		parsed, err := parseELF64Object(name, raw)
		if err != nil {
			return err
		}

		objects = append(objects, parsed)

		return nil
	}

	for _, memObj := range opts.InMemoryObjects {
		err := ingest(memObj.Name, memObj.Bytes)
		if err != nil {
			return nil, err
		}
	}

	for _, path := range opts.ObjectPaths {
		// #nosec G304 -- path is an explicit linker input object or archive file requested by the caller.
		raw, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read object %q: %w", path, err)
		}

		err = ingest(path, raw)
		if err != nil {
			return nil, err
		}
	}

	return resolveArchives(objects, archives)
}

func linkParsedObjects(objects []*parsedObject, entrySym string, opts Options) ([]byte, error) {
	deduplicateComdatGroups(objects)

	if opts.GCSections {
		gcUnreachableSections(objects, entrySym)
	}

	promoteRelocatableRodataToRelro(objects)

	lay, err := layoutSections(objects, opts.PIE, opts.NoRELRO, opts.ExtraSections)
	if err != nil {
		return nil, err
	}

	globals, err := resolveGlobalSymbols(objects, &lay)
	if err != nil {
		return nil, err
	}

	gotPieRelocs, err := populateGOTEntries(objects, &lay, globals, lay.got)
	if err != nil {
		return nil, err
	}

	entry, ok := globals[entrySym]
	if !ok {
		return nil, fmt.Errorf("%w: entry symbol %q", ErrUndefinedSymbol, entrySym)
	}

	secPieRelocs, relocErr := applyAllRelocations(objects, &lay, globals)
	if relocErr != nil {
		return nil, relocErr
	}

	if lay.pie {
		allPie := make([]relativeReloc, 0, len(gotPieRelocs)+len(secPieRelocs))
		allPie = append(allPie, gotPieRelocs...)
		allPie = append(allPie, secPieRelocs...)

		writeErr := writeRelaDynEntries(&lay, allPie)
		if writeErr != nil {
			return nil, writeErr
		}
	}

	return finalizeExecutableWithMetadata(&lay, entry.vaddr, objects, globals, opts)
}

func (lay *linkLayout) tlsImageVAddr() uint64 {
	if lay.tlsInRelro {
		return lay.dataVAddr + lay.tlsImageOff
	}

	return lay.rodataVAddr + lay.tlsImageOff
}

func (lay *linkLayout) tlsImageFileOff() uint64 {
	if lay.tlsInRelro {
		return lay.dataFileOff + lay.tlsImageOff
	}

	return lay.rodataFileOff + lay.tlsImageOff
}

func layoutSections(objects []*parsedObject, pie, noRelro bool, extraSecs []ExtraSection) (linkLayout, error) {
	lay, err := mergeInputSections(objects, pie, noRelro, extraSecs)
	if err != nil {
		return linkLayout{}, err
	}

	err = computeSegmentOffsets(&lay)
	if err != nil {
		return linkLayout{}, err
	}

	// Patch `__tmznr_tls_info` now that rodataVAddr/dataVAddr are final.
	tlsImageRel := uint64(0)
	if lay.hasTLS && lay.tlsFileSz > 0 {
		tlsImageRel = lay.tlsImageVAddr() - lay.baseAddr
	}

	binary.LittleEndian.PutUint64(lay.rodata[lay.tlsInfoOff:lay.tlsInfoOff+8], tlsImageRel)
	binary.LittleEndian.PutUint64(lay.rodata[lay.tlsInfoOff+8:lay.tlsInfoOff+16], lay.tlsFileSz)
	binary.LittleEndian.PutUint64(lay.rodata[lay.tlsInfoOff+16:lay.tlsInfoOff+24], lay.tlsMemSz)
	binary.LittleEndian.PutUint64(lay.rodata[lay.tlsInfoOff+24:lay.tlsInfoOff+32], max(lay.tlsAlign, 1))

	assignSectionVAddrs(objects, &lay)

	return lay, nil
}

func mergeInputSections(objects []*parsedObject, pie, noRelro bool, extraSecs []ExtraSection) (linkLayout, error) {
	const (
		defaultRodataAlign uint64 = 8
		defaultTextAlign   uint64 = 16
	)

	var lay linkLayout

	lay.rodataAlign = defaultRodataAlign
	lay.ehFrameAlign = relocWidth64
	lay.sframeAlign = relocWidth64
	lay.textAlign = defaultTextAlign
	lay.dataAlign = relocWidth64
	lay.bssAlign = 1
	lay.tlsAlign = 1

	lay.pie = pie
	if pie {
		lay.baseAddr = 0
	} else {
		lay.baseAddr = baseVAddr
	}

	mergeRelroSections(objects, &lay, noRelro)

	err := mergeStandardSections(objects, &lay)
	if err != nil {
		return linkLayout{}, err
	}

	mergeEhFrameSections(objects, &lay)
	mergeSFrameSections(objects, &lay, extraSecs)

	err = mergeTLSSections(objects, &lay)
	if err != nil {
		return linkLayout{}, err
	}

	appendMetadataSections(objects, &lay, pie)

	// Allocate tentative SHN_COMMON definitions in `.bss`.
	commonSpecs := collectCommonSymbols(objects)

	commonOffs, err := allocateCommonInBss(&lay, commonSpecs, &lay.bssAlign)
	if err != nil {
		return linkLayout{}, err
	}

	lay.commonOffs = commonOffs

	return lay, nil
}

func appendClassToBuffer(objects []*parsedObject, buf *[]byte, maxAlign *uint64, targetClass sectionClass) {
	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			if sec.class != targetClass {
				continue
			}

			align := max(sec.align, relocWidth64)
			if maxAlign != nil {
				*maxAlign = max(*maxAlign, align)
			}

			*buf = padToAlign(*buf, align)
			sec.outOff = uint64(len(*buf))
			*buf = append(*buf, sec.data...)
		}
	}
}

func mergeRelroSections(objects []*parsedObject, lay *linkLayout, noRelro bool) {
	// Place RELRO sections at the very start of `.data`: `.data.rel.ro`, `.init_array`, `.fini_array`, `.got`.
	appendClassToBuffer(objects, &lay.data, &lay.dataAlign, secClassRelro)

	lay.data = padToAlign(lay.data, relocWidth64)
	lay.initArrayOff = uint64(len(lay.data))
	appendClassToBuffer(objects, &lay.data, &lay.dataAlign, secClassInitArray)
	lay.initArraySize = uint64(len(lay.data)) - lay.initArrayOff

	lay.data = padToAlign(lay.data, relocWidth64)
	lay.finiArrayOff = uint64(len(lay.data))
	appendClassToBuffer(objects, &lay.data, &lay.dataAlign, secClassFiniArray)
	lay.finiArraySize = uint64(len(lay.data)) - lay.finiArrayOff

	lay.got = buildGOTLayout(objects, lay)

	if lay.pie && tdataHas64BitReloc(objects) {
		lay.tlsInRelro = true
		mergeTdataIntoBuffer(objects, lay, &lay.data, &lay.dataAlign)
	}

	if !noRelro && len(lay.data) > 0 {
		lay.hasRelro = true
		lay.data = padToAlign(lay.data, pageSize)
		lay.relroSize = uint64(len(lay.data))
	}
}

func tdataHas64BitReloc(objects []*parsedObject) bool {
	for _, obj := range objects {
		for _, rel := range obj.relocs {
			if rel.relType != reloc64 {
				continue
			}

			if rel.targetSec >= 0 && rel.targetSec < len(obj.sections) &&
				obj.sections[rel.targetSec].class == secClassTdata {
				return true
			}
		}
	}

	return false
}

func mergeTdataIntoBuffer(objects []*parsedObject, lay *linkLayout, buf *[]byte, segAlign *uint64) {
	maxAlign := relocWidth64

	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			if sec.class == secClassTdata || sec.class == secClassTbss {
				maxAlign = max(maxAlign, sec.align)
			}
		}
	}

	if segAlign != nil {
		*segAlign = max(*segAlign, maxAlign)
	}

	*buf = padToAlign(*buf, maxAlign)
	lay.tlsImageOff = uint64(len(*buf))

	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			if sec.class != secClassTdata {
				continue
			}

			lay.hasTLS = true
			lay.tlsAlign = max(lay.tlsAlign, sec.align)
			*buf = padToAlign(*buf, sec.align)
			sec.outOff = uint64(len(*buf)) - lay.tlsImageOff
			*buf = append(*buf, sec.data...)
		}
	}

	lay.tlsFileSz = uint64(len(*buf)) - lay.tlsImageOff
	lay.tlsMemSz = lay.tlsFileSz
}

func mergeStandardSections(objects []*parsedObject, lay *linkLayout) error {
	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]

			err := mergeSingleSection(lay, sec)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

// mergeEhFrameSections concatenates all input `.eh_frame` sections, stripping intermediate
// 4-byte zero CIE/FDE terminators and appending a single trailing 4-byte zero terminator so
// DWARF unwinders traverse every object's FDEs.
func mergeEhFrameSections(objects []*parsedObject, lay *linkLayout) {
	const ehTerminatorSize = 4

	ehMaxAlign := maxClassAlign(objects, secClassEhFrame, relocWidth64)
	lay.ehFrameAlign = ehMaxAlign
	lay.rodata = padToAlign(lay.rodata, ehMaxAlign)
	lay.ehFrameOff = uint64(len(lay.rodata))

	var state ehMergeState

	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			if sec.class == secClassEhFrame {
				appendMergedEhSection(lay, sec, &state)
			}
		}
	}

	lay.ehFrameSize = uint64(len(lay.rodata)) - lay.ehFrameOff
	if lay.ehFrameSize > 0 {
		lay.rodata = append(lay.rodata, 0, 0, 0, 0)
		lay.ehFrameSize += ehTerminatorSize
	}
}

type ehMergeState struct {
	lastRecAbsOff uint64
	lastRecIs64   bool
	hasLastRec    bool
}

func maxClassAlign(objects []*parsedObject, target sectionClass, floor uint64) uint64 {
	best := floor

	for _, obj := range objects {
		for secIdx := range obj.sections {
			if obj.sections[secIdx].class == target {
				best = max(best, obj.sections[secIdx].align)
			}
		}
	}

	return best
}

func appendMergedEhSection(lay *linkLayout, sec *inputSection, state *ehMergeState) {
	const ehMinRecordAlign = uint64(4)

	trimmed, recOff, is64, hasRec := stripEhFrameTerminator(sec.data)
	if len(trimmed) == 0 {
		sec.outOff = uint64(len(lay.rodata))

		return
	}

	needAlign := max(sec.align, ehMinRecordAlign)
	if rem := uint64(len(lay.rodata)) % needAlign; rem != 0 && state.hasLastRec {
		lay.rodata = padLastEhRecord(lay.rodata, state.lastRecAbsOff, state.lastRecIs64, needAlign-rem)
	}

	sec.outOff = uint64(len(lay.rodata))
	lay.rodata = append(lay.rodata, trimmed...)

	if hasRec {
		state.lastRecAbsOff = sec.outOff + recOff
		state.lastRecIs64 = is64
		state.hasLastRec = true
	} else {
		state.hasLastRec = false
	}
}

func stripEhFrameTerminator(data []byte) ([]byte, uint64, bool, bool) {
	const (
		lenFieldSize   = uint64(4)
		extLenFieldSz  = uint64(8)
		extLenSentinel = uint32(0xffffffff)
	)

	var (
		pos        uint64
		lastRecOff uint64
		lastIs64   bool
		hasLast    bool
	)

	total := uint64(len(data))
	for pos+lenFieldSize <= total {
		recLen := binary.LittleEndian.Uint32(data[pos : pos+lenFieldSize])
		if recLen == 0 {
			return data[:pos], lastRecOff, lastIs64, hasLast
		}

		nextPos, is64, ok := advanceEhRecord(data, pos, recLen, total, lenFieldSize, extLenFieldSz, extLenSentinel)
		if !ok {
			return stripTrailingZeroWords(data), 0, false, false
		}

		lastRecOff = pos
		lastIs64 = is64
		hasLast = true
		pos = nextPos
	}

	if pos != total {
		return stripTrailingZeroWords(data), 0, false, false
	}

	return data, lastRecOff, lastIs64, hasLast
}

func advanceEhRecord(
	data []byte,
	pos uint64,
	recLen uint32,
	total, lenFieldSize, extLenFieldSz uint64,
	extLenSentinel uint32,
) (uint64, bool, bool) {
	nextPos := pos + lenFieldSize
	if recLen != extLenSentinel {
		if uint64(recLen) > total-nextPos {
			return 0, false, false
		}

		return nextPos + uint64(recLen), false, true
	}

	if nextPos+extLenFieldSz > total {
		return 0, false, false
	}

	extLen := binary.LittleEndian.Uint64(data[nextPos : nextPos+extLenFieldSz])
	nextPos += extLenFieldSz

	if extLen > total-nextPos {
		return 0, false, false
	}

	return nextPos + extLen, true, true
}

func stripTrailingZeroWords(data []byte) []byte {
	const wordSz = 4
	for len(data) >= wordSz && binary.LittleEndian.Uint32(data[len(data)-wordSz:]) == 0 {
		data = data[:len(data)-wordSz]
	}

	return data
}

func padLastEhRecord(rodata []byte, recOff uint64, is64 bool, pad uint64) []byte {
	const (
		lenFieldSize  = uint64(4)
		extLenFieldSz = uint64(8)
	)

	if is64 {
		cur := binary.LittleEndian.Uint64(rodata[recOff+lenFieldSize : recOff+lenFieldSize+extLenFieldSz])
		binary.LittleEndian.PutUint64(rodata[recOff+lenFieldSize:recOff+lenFieldSize+extLenFieldSz], cur+pad)
	} else {
		cur := uint64(binary.LittleEndian.Uint32(rodata[recOff : recOff+lenFieldSize]))
		nextLen := min(cur+pad, uint64(math.MaxUint32))
		binary.LittleEndian.PutUint32(rodata[recOff:recOff+lenFieldSize], uint32(nextLen))
	}

	return append(rodata, make([]byte, pad)...)
}

func mergeSFrameSections(objects []*parsedObject, lay *linkLayout, extraSecs []ExtraSection) {
	sframeMaxAlign := relocWidth64
	hasObjSFrame := false

	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			if sec.class == secClassSFrame && len(sec.data) > 0 {
				hasObjSFrame = true
				sframeMaxAlign = max(sframeMaxAlign, sec.align)
			}
		}
	}

	if hasObjSFrame {
		lay.sframeAlign = sframeMaxAlign
		if mergeObjectSFrameV3(objects, lay) {
			return
		}

		lay.rodata = padToAlign(lay.rodata, sframeMaxAlign)
		lay.sframeOff = uint64(len(lay.rodata))
		appendClassToBuffer(objects, &lay.rodata, &lay.sframeAlign, secClassSFrame)
		lay.sframeSize = uint64(len(lay.rodata)) - lay.sframeOff
		lay.hasSFrame = lay.sframeSize > 0

		return
	}

	for _, extra := range extraSecs {
		if extra.Name != secNameSFrame || len(extra.Data) == 0 {
			continue
		}

		align := max(extra.Align, relocWidth64)
		lay.sframeAlign = align
		lay.rodata = padToAlign(lay.rodata, align)
		lay.sframeOff = uint64(len(lay.rodata))
		lay.rodata = append(lay.rodata, extra.Data...)
		lay.sframeSize = uint64(len(extra.Data))
		lay.hasSFrame = true

		return
	}
}

func mergeTLSSections(objects []*parsedObject, lay *linkLayout) error {
	if !lay.tlsInRelro {
		lay.tlsAlign = 1
		mergeTdataIntoBuffer(objects, lay, &lay.rodata, nil)
	}

	return mergeTbssSections(objects, lay)
}

func mergeTbssSections(objects []*parsedObject, lay *linkLayout) error {
	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			if sec.class != secClassTbss {
				continue
			}

			lay.hasTLS = true
			lay.tlsAlign = max(lay.tlsAlign, sec.align)

			alignedOff, alignErr := checkedAlignUpU64(lay.tlsMemSz, sec.align)
			if alignErr != nil {
				return alignErr
			}

			nextMem, addErr := checkedAddU64(alignedOff, sec.size)
			if addErr != nil {
				return addErr
			}

			sec.outOff = alignedOff
			lay.tlsMemSz = nextMem
		}
	}

	return nil
}

func appendMetadataSections(objects []*parsedObject, lay *linkLayout, pie bool) {
	// Reserve 32-byte `__tmznr_tls_info` descriptor in `.rodata`.
	const tlsInfoSize = 32

	lay.rodata = padToAlign(lay.rodata, relocWidth64)
	lay.tlsInfoOff = uint64(len(lay.rodata))
	lay.rodata = append(lay.rodata, make([]byte, tlsInfoSize)...)

	// Reserve 36-byte deterministic `.note.gnu.build-id` payload in `.rodata` (patched post-reloc).
	lay.rodata = padToAlign(lay.rodata, elfNoteAlign)
	lay.buildIDOff = uint64(len(lay.rodata))
	lay.rodata = append(lay.rodata, make([]byte, buildIDNoteSize)...)
	lay.hasBuildID = true

	// Emit AND-combined CET `.note.gnu.property` if all input objects support CET.
	cetBits := combineObjectCETProperties(objects)
	if cetBits != 0 {
		lay.rodata = padToAlign(lay.rodata, relocWidth64)
		lay.cetNoteOff = uint64(len(lay.rodata))
		lay.rodata = append(lay.rodata, buildCETNotePayload(cetBits)...)
		lay.hasCETNote = true
	}

	// Reserve `.rela.dyn` table in `.rodata` for Static-PIE self-relocation.
	lay.rodata = padToAlign(lay.rodata, relocWidth64)
	lay.relaDynOff = uint64(len(lay.rodata))

	if pie {
		pieCount := countPIE64Relocations(objects, lay.got)
		if pieCount > 0 {
			lay.relaDynSize = uint64(pieCount) * relaDynEntrySize
			lay.rodata = append(lay.rodata, make([]byte, lay.relaDynSize)...)
		}
	}
}

func mergeSingleSection(lay *linkLayout, sec *inputSection) error {
	switch sec.class {
	case secClassRodata:
		lay.rodataAlign = max(lay.rodataAlign, sec.align)
		lay.rodata = padToAlign(lay.rodata, sec.align)
		sec.outOff = uint64(len(lay.rodata))
		lay.rodata = append(lay.rodata, sec.data...)
	case secClassText:
		lay.textAlign = max(lay.textAlign, sec.align)
		lay.text = padToAlign(lay.text, sec.align)
		sec.outOff = uint64(len(lay.text))
		lay.text = append(lay.text, sec.data...)
	case secClassData:
		lay.dataAlign = max(lay.dataAlign, sec.align)
		lay.data = padToAlign(lay.data, sec.align)
		sec.outOff = uint64(len(lay.data))
		lay.data = append(lay.data, sec.data...)
	case secClassBss:
		return mergeBssSection(lay, sec, &lay.bssAlign)
	case secClassEhFrame, secClassSFrame, secClassRelro, secClassInitArray, secClassFiniArray,
		secClassTdata, secClassTbss, secClassIgnore:
		return nil
	}

	return nil
}

func mergeBssSection(lay *linkLayout, sec *inputSection, maxBssAlign *uint64) error {
	if sec.size == 0 {
		return nil
	}

	if sec.align > *maxBssAlign {
		*maxBssAlign = sec.align
	}

	aligned, err := checkedAlignUpU64(lay.bssSize, sec.align)
	if err != nil {
		return err
	}

	nextBss, err := checkedAddU64(aligned, sec.size)
	if err != nil {
		return err
	}

	sec.outOff = aligned
	lay.bssSize = nextBss

	return nil
}

func (lay *linkLayout) rodataSegmentAlign() uint64 {
	return max(pageSize, lay.rodataPayloadAlign())
}

func (lay *linkLayout) rodataPayloadAlign() uint64 {
	align := max(lay.rodataAlign, lay.ehFrameAlign, lay.tlsAlign, relocWidth64)
	if lay.hasSFrame {
		align = max(align, lay.sframeAlign)
	}

	return align
}

func (lay *linkLayout) textSegmentAlign() uint64 {
	return max(pageSize, lay.textAlign)
}

func (lay *linkLayout) dataSegmentAlign() uint64 {
	return max(pageSize, lay.dataAlign, lay.bssAlign)
}

func computeSegmentOffsets(lay *linkLayout) error {
	lay.hasDataSeg = len(lay.data) > 0 || lay.bssSize > 0
	lay.phdrCount = countLayoutPhdrs(lay)

	hdrEnd := elfHeaderSize + uint64(lay.phdrCount)*elfPhdrSize

	roOff, err := checkedAlignUpU64(hdrEnd, lay.rodataPayloadAlign())
	if err != nil {
		return err
	}

	lay.rodataFileOff = roOff
	lay.rodataVAddr = lay.baseAddr + lay.rodataFileOff

	rodataEnd, err := checkedAddU64(lay.rodataFileOff, uint64(len(lay.rodata)))
	if err != nil {
		return err
	}

	textOff, err := checkedAlignUpU64(rodataEnd, lay.textSegmentAlign())
	if err != nil {
		return err
	}

	lay.textFileOff = textOff
	lay.textVAddr = lay.baseAddr + lay.textFileOff

	textEnd, err := checkedAddU64(lay.textFileOff, uint64(len(lay.text)))
	if err != nil {
		return err
	}

	if !lay.hasDataSeg {
		lay.fileSize = textEnd

		return nil
	}

	return computeDataSegmentOffsets(lay, textEnd)
}

func countLayoutPhdrs(lay *linkLayout) uint16 {
	count := minPhdrCount

	for _, enabled := range [...]bool{
		lay.pie,
		lay.hasDataSeg,
		lay.hasTLS,
		lay.hasRelro,
		lay.hasBuildID,
		lay.hasCETNote,
		lay.hasSFrame,
	} {
		if enabled {
			count++
		}
	}

	return count
}

func computeDataSegmentOffsets(lay *linkLayout, textEnd uint64) error {
	dataSegAlign := lay.dataSegmentAlign()

	if len(lay.data) == 0 {
		lay.dataFileOff = textEnd

		nextPageVAddr, err := checkedAlignUpU64(lay.baseAddr+textEnd, dataSegAlign)
		if err != nil {
			return err
		}

		lay.dataVAddr, err = checkedAddU64(nextPageVAddr, textEnd%dataSegAlign)
		if err != nil {
			return err
		}

		alignedBssVAddr, err := checkedAlignUpU64(lay.dataVAddr, max(lay.bssAlign, 1))
		if err != nil {
			return err
		}

		lay.bssStartOff = alignedBssVAddr - lay.dataVAddr

		_, err = checkedAddU64(lay.bssStartOff, lay.bssSize)
		if err != nil {
			return err
		}

		lay.fileSize = textEnd

		return nil
	}

	dataOff, err := checkedAlignUpU64(textEnd, dataSegAlign)
	if err != nil {
		return err
	}

	lay.dataFileOff = dataOff
	lay.dataVAddr = lay.baseAddr + lay.dataFileOff

	bssOff, err := checkedAlignUpU64(uint64(len(lay.data)), max(lay.bssAlign, 1))
	if err != nil {
		return err
	}

	_, err = checkedAddU64(bssOff, lay.bssSize)
	if err != nil {
		return err
	}

	lay.bssStartOff = bssOff
	lay.fileSize = lay.dataFileOff + uint64(len(lay.data))

	return nil
}

func assignSectionVAddrs(objects []*parsedObject, lay *linkLayout) {
	// Assign final virtual addresses to every included input section.
	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			switch sec.class {
			case secClassRodata, secClassEhFrame, secClassSFrame:
				sec.vaddr = lay.rodataVAddr + sec.outOff
			case secClassText:
				sec.vaddr = lay.textVAddr + sec.outOff
			case secClassRelro, secClassData, secClassInitArray, secClassFiniArray:
				sec.vaddr = lay.dataVAddr + sec.outOff
			case secClassBss:
				sec.vaddr = lay.dataVAddr + lay.bssStartOff + sec.outOff
			case secClassTdata, secClassTbss:
				// For TLS sections, vaddr stores the offset within the TLS template block.
				sec.vaddr = sec.outOff
			case secClassIgnore:
				continue
			}
		}
	}
}

func resolveGlobalSymbols(objects []*parsedObject, lay *linkLayout) (map[string]resolvedSym, error) {
	globals := make(map[string]resolvedSym)

	for _, obj := range objects {
		for _, sym := range obj.symbols {
			err := recordGlobalSymbol(globals, obj, sym)
			if err != nil {
				return nil, err
			}
		}
	}

	for name, bssOff := range lay.commonOffs {
		if _, exists := globals[name]; !exists {
			globals[name] = resolvedSym{vaddr: lay.dataVAddr + lay.bssStartOff + bssOff, weak: false, isAbs: false}
		}
	}

	registerLinkerDefinedSymbols(lay, globals)

	return globals, nil
}

func recordGlobalSymbol(globals map[string]resolvedSym, obj *parsedObject, sym inputSymbol) error {
	if sym.bind != elfStbGlobal && sym.bind != elfStbWeak {
		return nil
	}

	if sym.isUndef() || sym.name == "" {
		return nil
	}

	vaddr, ok, err := symbolVirtualAddr(obj, sym)
	if err != nil {
		return err
	}

	if !ok {
		return nil
	}

	return mergeGlobalSymbol(globals, sym.name, vaddr, sym.bind == elfStbWeak, sym.isAbs)
}

func mergeGlobalSymbol(globals map[string]resolvedSym, name string, vaddr uint64, isWeak, isAbs bool) error {
	if prev, exists := globals[name]; exists {
		if !prev.weak && !isWeak {
			return fmt.Errorf("%w: %q", ErrDuplicateSymbol, name)
		}

		// Per System V ABI: strong overrides weak, and weak-vs-weak keeps the first definition.
		if isWeak {
			return nil
		}
	}

	globals[name] = resolvedSym{vaddr: vaddr, weak: isWeak, isAbs: isAbs}

	return nil
}

func symbolVirtualAddr(obj *parsedObject, sym inputSymbol) (uint64, bool, error) {
	if sym.isAbs {
		return sym.value, true, nil
	}

	if sym.isCommon {
		return 0, false, nil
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

func applyAllRelocations(
	objects []*parsedObject,
	lay *linkLayout,
	globals map[string]resolvedSym,
) ([]relativeReloc, error) {
	var pieRelocs []relativeReloc

	for objIdx, obj := range objects {
		for _, rel := range obj.relocs {
			pieEntry, hasPie, err := applySingleReloc(objIdx, obj, lay, globals, rel)
			if err != nil {
				return nil, err
			}

			if hasPie {
				pieRelocs = append(pieRelocs, pieEntry)
			}
		}
	}

	return pieRelocs, nil
}

func applySingleReloc(
	objIdx int,
	obj *parsedObject,
	lay *linkLayout,
	globals map[string]resolvedSym,
	rel inputReloc,
) (relativeReloc, bool, error) {
	noRel := relativeReloc{offset: 0, addend: 0}

	targetSec, skip, err := validateSingleReloc(obj, rel)
	if err != nil || skip {
		return noRel, false, err
	}

	buf := sectionOutputBuffer(lay, targetSec.class)

	patchOff, placeVAddr, err := computeRelocPlace(lay, targetSec, rel.offset)
	if err != nil {
		return noRel, false, err
	}

	if isGOTReloc(rel.relType) {
		return noRel, false, applyGOTReloc(objIdx, obj, lay, buf, patchOff, placeVAddr, rel)
	}

	symAddr, isUndefWeak, isAbs, err := resolveRelocTarget(obj, globals, obj.symbols[rel.symIdx])
	if err != nil {
		return noRel, false, err
	}

	if rel.relType == relocTPOFF32 {
		return noRel, false, applyTPOFF32Reloc(obj.name, lay, buf, patchOff, symAddr, rel.addend)
	}

	return applyNonTLSReloc(obj.name, lay, targetSec, buf, patchOff, placeVAddr, symAddr, isUndefWeak, isAbs, rel)
}

func validatePIENonTLSReloc(
	objName string,
	lay *linkLayout,
	targetSec *inputSection,
	isUndefWeak, isAbs bool,
	rel inputReloc,
) error {
	if !lay.pie || isAbs || isUndefWeak {
		return nil
	}

	if rel.relType == reloc32 || rel.relType == reloc32S {
		return fmt.Errorf(
			"%w: %s relocation R_X86_64_32(S) in section %q is not allowed in PIE executable",
			ErrInvalidObject, objName, targetSec.name,
		)
	}

	if rel.relType == reloc64 && !isWritableAtStartup(lay, targetSec.class) {
		return fmt.Errorf(
			"%w: %s relocation R_X86_64_64 in read-only section %q is not allowed in PIE executable",
			ErrInvalidObject, objName, targetSec.name,
		)
	}

	return nil
}

func applyNonTLSReloc(
	objName string,
	lay *linkLayout,
	targetSec *inputSection,
	buf []byte,
	patchOff, placeVAddr, symAddr uint64,
	isUndefWeak, isAbs bool,
	rel inputReloc,
) (relativeReloc, bool, error) {
	noRel := relativeReloc{offset: 0, addend: 0}

	err := validatePIENonTLSReloc(objName, lay, targetSec, isUndefWeak, isAbs, rel)
	if err != nil {
		return noRel, false, err
	}

	err = writeRelocationValue(objName, buf, patchOff, placeVAddr, symAddr, rel)
	if err != nil {
		return noRel, false, err
	}

	if lay.pie && rel.relType == reloc64 && !isUndefWeak && !isAbs {
		target := addSignedOffset(symAddr, rel.addend)

		return relativeReloc{offset: placeVAddr, addend: target}, true, nil
	}

	return noRel, false, nil
}

func isWritableAtStartup(lay *linkLayout, class sectionClass) bool {
	if class == secClassTdata {
		return lay.tlsInRelro
	}

	return class == secClassData || class == secClassRelro ||
		class == secClassInitArray || class == secClassFiniArray
}

func validateSingleReloc(obj *parsedObject, rel inputReloc) (*inputSection, bool, error) {
	if rel.relType == relocNone {
		return nil, true, nil
	}

	if int(rel.symIdx) >= len(obj.symbols) {
		return nil, false, fmt.Errorf(
			"%w: %s relocation references invalid symIdx %d",
			ErrInvalidObject, obj.name, rel.symIdx,
		)
	}

	targetSec := &obj.sections[rel.targetSec]
	if targetSec.class == secClassIgnore {
		return nil, true, nil
	}

	relWidth := relocFieldWidth(rel.relType)
	if relWidth == 0 {
		return nil, false, fmt.Errorf(
			"%w: unsupported x86-64 relocation type %d in %s",
			ErrInvalidObject, rel.relType, obj.name,
		)
	}

	if rel.offset > targetSec.size || relWidth > targetSec.size-rel.offset {
		return nil, false, fmt.Errorf(
			"%w: %s relocation offset 0x%x out of section bounds",
			ErrInvalidObject, obj.name, rel.offset,
		)
	}

	return targetSec, false, nil
}

func computeRelocPlace(lay *linkLayout, targetSec *inputSection, relOffset uint64) (uint64, uint64, error) {
	baseOff := targetSec.outOff
	baseVAddr := targetSec.vaddr

	if targetSec.class == secClassTdata {
		var err error

		baseOff, err = checkedAddU64(lay.tlsImageOff, targetSec.outOff)
		if err != nil {
			return 0, 0, err
		}

		baseVAddr, err = checkedAddU64(lay.tlsImageVAddr(), targetSec.outOff)
		if err != nil {
			return 0, 0, err
		}
	}

	patchOff, err := checkedAddU64(baseOff, relOffset)
	if err != nil {
		return 0, 0, err
	}

	placeVAddr, err := checkedAddU64(baseVAddr, relOffset)
	if err != nil {
		return 0, 0, err
	}

	return patchOff, placeVAddr, nil
}

func applyGOTReloc(
	objIdx int,
	obj *parsedObject,
	lay *linkLayout,
	buf []byte,
	patchOff, placeVAddr uint64,
	rel inputReloc,
) error {
	key := makeGOTKey(objIdx, rel.symIdx, obj.symbols[rel.symIdx])

	gotOff, ok := lay.got.dataOffs[key]
	if !ok {
		return fmt.Errorf(
			"%w: missing GOT slot for %q",
			ErrInvalidObject, obj.symbols[rel.symIdx].name,
		)
	}

	gotSlotAddr := lay.dataVAddr + gotOff
	target := addSignedOffset(gotSlotAddr, rel.addend)

	return writeSignedReloc32(obj.name, buf, patchOff, target-placeVAddr, "GOTPCREL")
}

func applyTPOFF32Reloc(
	objName string,
	lay *linkLayout,
	buf []byte,
	patchOff, symAddr uint64,
	addend int64,
) error {
	tpOff, tpErr := computeVariant2TPOffset(symAddr, lay.tlsMemSz, lay.tlsAlign)
	if tpErr != nil {
		return tpErr
	}

	finalOff := addSignedOffset(addSignedOffset(0, tpOff), addend)

	return writeSignedReloc32(objName, buf, patchOff, finalOff, "TPOFF32")
}

func relocFieldWidth(relType uint32) uint64 {
	switch relType {
	case relocPC32, relocPLT32, reloc32, reloc32S, relocGOTPCREL, relocGOTPCRELX, relocREXGOTPCRELX, relocTPOFF32:
		return relocWidth32
	case reloc64, relocPC64:
		return relocWidth64
	default:
		return 0
	}
}

func sectionOutputBuffer(lay *linkLayout, class sectionClass) []byte {
	switch class {
	case secClassText:
		return lay.text
	case secClassRodata, secClassEhFrame, secClassSFrame:
		return lay.rodata
	case secClassTdata:
		if lay.tlsInRelro {
			return lay.data
		}

		return lay.rodata
	case secClassRelro, secClassData, secClassInitArray, secClassFiniArray:
		return lay.data
	case secClassBss, secClassTbss, secClassIgnore:
		return nil
	default:
		return nil
	}
}

func resolveRelocTarget(
	obj *parsedObject,
	globals map[string]resolvedSym,
	sym inputSymbol,
) (uint64, bool, bool, error) {
	if sym.bind == elfStbLocal {
		vaddr, ok, err := symbolVirtualAddr(obj, sym)
		if err != nil {
			return 0, false, false, err
		}

		if !ok {
			return 0, false, false, fmt.Errorf(
				"%w: %s local symbol %q in ignored section",
				ErrUndefinedSymbol, obj.name, sym.name,
			)
		}

		return vaddr, false, sym.isAbs, nil
	}

	resolved, ok := globals[sym.name]
	if !ok {
		if sym.bind == elfStbWeak {
			return 0, true, false, nil
		}

		return 0, false, false, fmt.Errorf("%w: %q referenced from %s", ErrUndefinedSymbol, sym.name, obj.name)
	}

	return resolved.vaddr, false, resolved.isAbs, nil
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
	if patchOff > uint64(len(buf)) || relocWidth64 > uint64(len(buf))-patchOff {
		return fmt.Errorf("%w: %s %s offset out of bounds", ErrInvalidObject, objName, label)
	}

	binary.LittleEndian.PutUint64(buf[patchOff:patchOff+relocWidth64], val)

	return nil
}

func writeSignedReloc32(objName string, buf []byte, patchOff, bits uint64, label string) error {
	if patchOff > uint64(len(buf)) || relocWidth32 > uint64(len(buf))-patchOff {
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
	if patchOff > uint64(len(buf)) || relocWidth32 > uint64(len(buf))-patchOff {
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

	writeELFHeader(out, lay, entryVAddr)
	writeProgramHeaders(out, lay)

	// Copy merged section contents into their page-aligned file slots.
	copy(out[lay.rodataFileOff:], lay.rodata)
	copy(out[lay.textFileOff:], lay.text)

	if len(lay.data) > 0 {
		copy(out[lay.dataFileOff:], lay.data)
	}

	return out
}

func writeELFHeader(out []byte, lay *linkLayout, entryVAddr uint64) {
	copy(out[0:4], []byte{0x7f, 'E', 'L', 'F'})
	out[elfIdentClass] = elfClass64
	out[elfIdentData] = elfData2LSB
	out[elfIdentVer] = elfVersionCur

	eType := uint16(elfTypeExec)
	if lay.pie {
		eType = elfTypeDyn
	}

	binary.LittleEndian.PutUint16(out[16:18], eType)
	binary.LittleEndian.PutUint16(out[18:20], elfMachineX64)
	binary.LittleEndian.PutUint32(out[20:24], elfVersionCur)
	binary.LittleEndian.PutUint64(out[24:32], entryVAddr)
	binary.LittleEndian.PutUint64(out[32:40], elfHeaderSize) // e_phoff
	binary.LittleEndian.PutUint16(out[52:54], elfHeaderSize) // e_ehsize
	binary.LittleEndian.PutUint16(out[54:56], elfPhdrSize)   // e_phentsize
	binary.LittleEndian.PutUint16(out[56:58], lay.phdrCount)
}

func writeProgramHeaders(out []byte, lay *linkLayout) {
	phOff := uint64(elfHeaderSize)
	emitPhdr := func(pType, pFlags uint32, pOffset, pVAddr, pFileSz, pMemSz, pAlign uint64) {
		writePhdr(out[phOff:phOff+elfPhdrSize], pType, pFlags, pOffset, pVAddr, pFileSz, pMemSz, pAlign)
		phOff += elfPhdrSize
	}

	writeLoadProgramHeaders(lay, emitPhdr)
	writeAuxProgramHeaders(lay, emitPhdr)
}

func writeLoadProgramHeaders(lay *linkLayout, emitPhdr func(uint32, uint32, uint64, uint64, uint64, uint64, uint64)) {
	if lay.pie {
		phdrTblSz := uint64(lay.phdrCount) * elfPhdrSize
		emitPhdr(
			elfPtPhdr, elfPfR, elfHeaderSize, lay.baseAddr+elfHeaderSize,
			phdrTblSz, phdrTblSz, relocWidth64,
		)
	}

	roSegSize := lay.rodataFileOff + uint64(len(lay.rodata))
	emitPhdr(elfPtLoad, elfPfR, 0, lay.baseAddr, roSegSize, roSegSize, lay.rodataSegmentAlign())

	textSize := uint64(len(lay.text))
	emitPhdr(elfPtLoad, elfPfR|elfPfX, lay.textFileOff, lay.textVAddr, textSize, textSize, lay.textSegmentAlign())

	if lay.hasDataSeg {
		dataFileSz := uint64(len(lay.data))
		dataMemSz := lay.bssStartOff + lay.bssSize
		emitPhdr(elfPtLoad, elfPfR|elfPfW, lay.dataFileOff, lay.dataVAddr, dataFileSz, dataMemSz, lay.dataSegmentAlign())
	}
}

func writeAuxProgramHeaders(lay *linkLayout, emitPhdr func(uint32, uint32, uint64, uint64, uint64, uint64, uint64)) {
	if lay.hasTLS {
		emitPhdr(
			elfPtTLS, elfPfR, lay.tlsImageFileOff(), lay.tlsImageVAddr(),
			lay.tlsFileSz, lay.tlsMemSz, max(lay.tlsAlign, 1),
		)
	}

	if lay.hasRelro {
		emitPhdr(elfPtGNURelro, elfPfR, lay.dataFileOff, lay.dataVAddr, lay.relroSize, lay.relroSize, 1)
	}

	if lay.hasBuildID {
		emitPhdr(
			elfPtNote, elfPfR, lay.rodataFileOff+lay.buildIDOff, lay.rodataVAddr+lay.buildIDOff,
			buildIDNoteSize, buildIDNoteSize, elfNoteAlign,
		)
	}

	if lay.hasCETNote {
		emitPhdr(
			elfPtGNUProperty, elfPfR, lay.rodataFileOff+lay.cetNoteOff, lay.rodataVAddr+lay.cetNoteOff,
			cetNoteSize, cetNoteSize, relocWidth64,
		)
	}

	if lay.hasSFrame {
		emitPhdr(
			elfPtGNUSFrame, elfPfR, lay.rodataFileOff+lay.sframeOff, lay.rodataVAddr+lay.sframeOff,
			lay.sframeSize, lay.sframeSize, max(lay.sframeAlign, 1),
		)
	}

	// Non-executable stack marker (PT_GNU_STACK, PF_R | PF_W).
	emitPhdr(elfPtGNUStack, elfPfR|elfPfW, 0, 0, 0, 0, stackAlign)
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

func checkedAddU64(lhs, rhs uint64) (uint64, error) {
	if rhs > math.MaxUint64-lhs {
		return 0, fmt.Errorf("%w: section/segment address overflow", ErrInvalidObject)
	}

	return lhs + rhs, nil
}

func checkedAlignUpU64(val, align uint64) (uint64, error) {
	if align <= 1 {
		return val, nil
	}

	rem := val % align
	if rem == 0 {
		return val, nil
	}

	return checkedAddU64(val, align-rem)
}
