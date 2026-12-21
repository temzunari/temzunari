package asm

import (
	"encoding/binary"
	"math"
	"sort"
	"strconv"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	dwLenFieldSize       = 4
	dwRecordAlign        = 8
	dwCFAInitialOffset   = 8
	dwCFADataFactor      = -8
	dwCFAAdvanceMaxShort = 63
	dwCFAAdvanceMaxU8    = 0xFF
	dwCFAAdvanceMaxU16   = 0xFFFF

	dwCFAAdvanceLoc   byte = 0x40
	dwCFAAdvanceLoc1  byte = 0x02
	dwCFAAdvanceLoc2  byte = 0x03
	dwCFAAdvanceLoc4  byte = 0x04
	dwCFAUndefined    byte = 0x07
	dwCFASameValue    byte = 0x08
	dwCFARemember     byte = 0x0A
	dwCFARestoreState byte = 0x0B
	dwCFADefCFA       byte = 0x0C
	dwCFADefCFAReg    byte = 0x0D
	dwCFADefCFAOffset byte = 0x0E
	dwCFAOffsetBase   byte = 0x80
	dwCFAOffsetExt    byte = 0x05
	dwCFARestoreBase  byte = 0xC0
	dwCFARestoreExt   byte = 0x06
	dwCFAShortRegMax       = 63

	dwRegRSP          byte = 7
	dwRegRIP          byte = 16
	dwDataAlignNeg8   byte = 0x78
	dwEHPEPcrelSdata4 byte = 0x1b

	dwLineVersion4    uint16 = 4
	dwLineMinInstLen  byte   = 1
	dwLineMaxOpsInst  byte   = 1
	dwLineDefaultStmt byte   = 1
	dwLineBase        byte   = 0xFB // int8(-5)
	dwLineRange       byte   = 14
	dwLineOpcodeBase  byte   = 13

	dwLNSCopy        byte = 0x01
	dwLNSAdvancePC   byte = 0x02
	dwLNSAdvanceLine byte = 0x03
	dwLNSSetFile     byte = 0x04
	dwLNSSetColumn   byte = 0x05

	dwLNEEndSeq    byte = 0x01
	dwLNESetAddr   byte = 0x02
	dwLNEAddrBytes byte = 9 // 1 (opcode) + 8 (addr64)

	leb128LowMask  = 0x7F
	leb128ContBit  = 0x80
	leb128SignBit  = 0x40
	leb128Shift    = 7
	ehFrameAlign   = 8
	debugLineAlign = 1
)

type cfiOpKind uint8

const (
	cfiDefCFA cfiOpKind = iota
	cfiDefCFAOffset
	cfiDefCFARegister
	cfiOffset
	cfiRestore
	cfiSameValue
	cfiUndefined
	cfiRememberState
	cfiRestoreState
)

type cfiEvent struct {
	offset uint64
	kind   cfiOpKind
	reg    uint64
	val    int64
}

type cfiProc struct {
	secIdx    int
	startOff  uint64
	endOff    uint64
	cfaOffset int64
	events    []cfiEvent
	startLine int
}

type dwarfFileEntry struct {
	num  uint64
	dir  string
	name string
}

type dwarfLocEntry struct {
	secIdx  int
	offset  uint64
	fileNum uint64
	line    int64
	col     uint64
}

type cfiDebugState struct {
	activeProc *cfiProc
	procs      []cfiProc
	files      map[uint64]dwarfFileEntry
	locs       []dwarfLocEntry
}

func newCFIDebugState() cfiDebugState {
	return cfiDebugState{
		activeProc: nil,
		procs:      nil,
		files:      nil,
		locs:       nil,
	}
}

func (a *assembler) processCFIDirective(stmtIdx int, dir directiveStmt, line int) error {
	switch dir.name {
	case ".cfi_startproc":
		return a.cfiStartProc(line)
	case ".cfi_endproc":
		return a.cfiEndProc(line)
	case ".cfi_remember_state":
		return a.cfiAddSimple(cfiRememberState, line)
	case ".cfi_restore_state":
		return a.cfiAddSimple(cfiRestoreState, line)
	case ".cfi_def_cfa_offset":
		return a.cfiHandleDefCFAOffset(stmtIdx, dir, line, false)
	case ".cfi_adjust_cfa_offset":
		return a.cfiHandleDefCFAOffset(stmtIdx, dir, line, true)
	default:
		return a.processCFIRegDirective(stmtIdx, dir, line)
	}
}

func (a *assembler) processCFIRegDirective(stmtIdx int, dir directiveStmt, line int) error {
	switch dir.name {
	case ".cfi_def_cfa_register":
		return a.cfiHandleRegOnly(dir, cfiDefCFARegister, line)
	case ".cfi_restore":
		return a.cfiHandleRegOnly(dir, cfiRestore, line)
	case ".cfi_same_value":
		return a.cfiHandleRegOnly(dir, cfiSameValue, line)
	case ".cfi_undefined":
		return a.cfiHandleRegOnly(dir, cfiUndefined, line)
	case ".cfi_def_cfa":
		return a.cfiHandleDefCFA(stmtIdx, dir, line)
	case ".cfi_offset":
		return a.cfiHandleOffset(stmtIdx, dir, line, false)
	case ".cfi_rel_offset":
		return a.cfiHandleOffset(stmtIdx, dir, line, true)
	default:
		return nil
	}
}

func (a *assembler) cfiStartProc(line int) error {
	if a.cfi.activeProc != nil {
		return asmErr(ErrDirective, a.filename, line, "nested .cfi_startproc without .cfi_endproc")
	}

	a.cfi.activeProc = &cfiProc{
		secIdx:    a.curSecIdx,
		startOff:  a.curOffset(),
		endOff:    a.curOffset(),
		cfaOffset: dwCFAInitialOffset,
		events:    nil,
		startLine: line,
	}

	return nil
}

func (a *assembler) cfiEndProc(line int) error {
	if a.cfi.activeProc == nil {
		return asmErr(ErrDirective, a.filename, line, ".cfi_endproc without matching .cfi_startproc")
	}

	proc := *a.cfi.activeProc
	proc.endOff = a.curOffset()
	a.cfi.procs = append(a.cfi.procs, proc)
	a.cfi.activeProc = nil

	return nil
}

func (a *assembler) cfiAddSimple(kind cfiOpKind, line int) error {
	if a.cfi.activeProc == nil {
		return asmErr(ErrDirective, a.filename, line, "CFI directive outside .cfi_startproc/.cfi_endproc")
	}

	a.cfi.activeProc.events = append(a.cfi.activeProc.events, cfiEvent{
		offset: a.curOffset(), kind: kind, reg: 0, val: 0,
	})

	return nil
}

func (a *assembler) cfiHandleDefCFAOffset(stmtIdx int, dir directiveStmt, line int, adjust bool) error {
	if a.cfi.activeProc == nil {
		return asmErr(ErrDirective, a.filename, line, "%s outside .cfi_startproc/.cfi_endproc", dir.name)
	}

	val, err := a.evalCFIConst(stmtIdx, dir.exprs[0], dir.name, line)
	if err != nil {
		return err
	}

	newOff := val
	if adjust {
		newOff = a.cfi.activeProc.cfaOffset + val
	}

	if newOff < 0 {
		return asmErr(ErrDirective, a.filename, line, "%s resulting CFA offset %d cannot be negative", dir.name, newOff)
	}

	a.cfi.activeProc.cfaOffset = newOff
	a.cfi.activeProc.events = append(a.cfi.activeProc.events, cfiEvent{
		offset: a.curOffset(), kind: cfiDefCFAOffset, reg: 0, val: newOff,
	})

	return nil
}

func (a *assembler) cfiHandleRegOnly(dir directiveStmt, kind cfiOpKind, line int) error {
	if a.cfi.activeProc == nil {
		return asmErr(ErrDirective, a.filename, line, "%s outside .cfi_startproc/.cfi_endproc", dir.name)
	}

	regNum, err := a.resolveCFIReg(dir.idents[0], dir.name, line)
	if err != nil {
		return err
	}

	a.cfi.activeProc.events = append(a.cfi.activeProc.events, cfiEvent{
		offset: a.curOffset(), kind: kind, reg: regNum, val: 0,
	})

	return nil
}

func (a *assembler) cfiHandleDefCFA(stmtIdx int, dir directiveStmt, line int) error {
	if a.cfi.activeProc == nil {
		return asmErr(ErrDirective, a.filename, line, "%s outside .cfi_startproc/.cfi_endproc", dir.name)
	}

	regNum, err := a.resolveCFIReg(dir.idents[0], dir.name, line)
	if err != nil {
		return err
	}

	val, err := a.evalCFIConst(stmtIdx, dir.exprs[0], dir.name, line)
	if err != nil {
		return err
	}

	if val < 0 {
		return asmErr(ErrDirective, a.filename, line, "%s offset %d cannot be negative", dir.name, val)
	}

	a.cfi.activeProc.cfaOffset = val
	a.cfi.activeProc.events = append(a.cfi.activeProc.events, cfiEvent{
		offset: a.curOffset(), kind: cfiDefCFA, reg: regNum, val: val,
	})

	return nil
}

func (a *assembler) cfiHandleOffset(stmtIdx int, dir directiveStmt, line int, relative bool) error {
	if a.cfi.activeProc == nil {
		return asmErr(ErrDirective, a.filename, line, "%s outside .cfi_startproc/.cfi_endproc", dir.name)
	}

	regNum, err := a.resolveCFIReg(dir.idents[0], dir.name, line)
	if err != nil {
		return err
	}

	val, err := a.evalCFIConst(stmtIdx, dir.exprs[0], dir.name, line)
	if err != nil {
		return err
	}

	absOff := val
	if relative {
		absOff = val - a.cfi.activeProc.cfaOffset
	}

	if absOff > 0 || absOff%dwCFADataFactor != 0 {
		return asmErr(ErrDirective, a.filename, line, "%s offset %d must be a non-positive multiple of 8", dir.name, absOff)
	}

	a.cfi.activeProc.events = append(a.cfi.activeProc.events, cfiEvent{
		offset: a.curOffset(), kind: cfiOffset, reg: regNum, val: absOff,
	})

	return nil
}

func (a *assembler) resolveCFIReg(raw, dirName string, line int) (uint64, error) {
	if reg, ok := lookupReg(raw); ok {
		if num, mapped := dwarfRegNum(reg); mapped {
			return uint64(num), nil
		}
	}

	num, err := strconv.ParseUint(raw, baseDec, intBitSize)
	if err == nil {
		return num, nil
	}

	return 0, asmErr(ErrDirective, a.filename, line, "unknown register %q in %s", raw, dirName)
}

func (a *assembler) evalCFIConst(stmtIdx int, expr *exprNode, dirName string, line int) (int64, error) {
	ctx := a.evalCtxFor(a.curSecIdx, a.curOffset(), stmtIdx)

	res, err := evalExpr(expr, ctx)
	if err != nil || !res.isConst() {
		return 0, asmErr(ErrDirective, a.filename, line, "%s requires a constant expression", dirName)
	}

	return res.val, nil
}

func (a *assembler) processFileDirective(stmtIdx int, dir directiveStmt, line int) error {
	val, err := a.evalCFIConst(stmtIdx, dir.exprs[0], dirFile, line)
	if err != nil || val <= 0 {
		return asmErr(ErrDirective, a.filename, line, ".file number must be a positive constant")
	}

	if a.cfi.files == nil {
		a.cfi.files = make(map[uint64]dwarfFileEntry)
	}

	dirPath := ""
	fileName := dir.strs[0]

	if len(dir.strs) >= opCountTwo {
		dirPath = dir.strs[0]
		fileName = dir.strs[1]
	}

	fileNum := uint64(val)
	a.cfi.files[fileNum] = dwarfFileEntry{num: fileNum, dir: dirPath, name: fileName}

	return nil
}

func (a *assembler) processLocDirective(stmtIdx int, dir directiveStmt, line int) error {
	fileVal, err := a.evalCFIConst(stmtIdx, dir.exprs[0], dirLoc, line)
	if err != nil || fileVal <= 0 {
		return asmErr(ErrDirective, a.filename, line, ".loc file number must be a positive constant")
	}

	lineVal, err := a.evalCFIConst(stmtIdx, dir.exprs[1], dirLoc, line)
	if err != nil || lineVal < 0 {
		return asmErr(ErrDirective, a.filename, line, ".loc line number must be a non-negative constant")
	}

	var colVal uint64

	if len(dir.exprs) >= opCountThree {
		colSigned, colErr := a.evalCFIConst(stmtIdx, dir.exprs[2], dirLoc, line)
		if colErr != nil || colSigned < 0 {
			return asmErr(ErrDirective, a.filename, line, ".loc column must be a non-negative constant")
		}

		colVal = uint64(colSigned)
	}

	a.cfi.locs = append(a.cfi.locs, dwarfLocEntry{
		secIdx:  a.curSecIdx,
		offset:  a.curOffset(),
		fileNum: uint64(fileVal),
		line:    lineVal,
		col:     colVal,
	})

	return nil
}

func (a *assembler) finalizeCFIDebugSections() error {
	if a.cfi.activeProc != nil {
		return asmErr(
			ErrDirective, a.filename, a.cfi.activeProc.startLine,
			"unterminated .cfi_startproc (missing .cfi_endproc)",
		)
	}

	if len(a.cfi.procs) > 0 && a.findSectionIndex(".eh_frame") < 0 {
		ehBytes, ehRelocs := buildAsmEhFrame(a.cfi.procs)
		a.appendGeneratedSection(".eh_frame", shtProgbits, shfAlloc, ehFrameAlign, ehBytes, ehRelocs)
	}

	if len(a.cfi.locs) > 0 && a.findSectionIndex(".debug_line") < 0 {
		dlBytes, dlRelocs := buildAsmDebugLine(a.filename, a.cfi.files, a.cfi.locs, a.sections)
		a.appendGeneratedSection(".debug_line", shtProgbits, 0, debugLineAlign, dlBytes, dlRelocs)
	}

	return nil
}

func (a *assembler) appendGeneratedSection(
	name string,
	shType uint32,
	flags, align uint64,
	data []byte,
	relocs []asmReloc,
) {
	idx := len(a.sections)
	a.sections = append(a.sections, &asmSection{
		name:    name,
		shType:  shType,
		flags:   flags,
		align:   align,
		entsize: 0,
		data:    data,
		size:    uint64(len(data)),
		relocs:  relocs,
	})
	a.secByName[name] = idx
}

func buildAsmEhFrame(procs []cfiProc) ([]byte, []asmReloc) {
	var buf []byte

	relocs := make([]asmReloc, 0, len(procs))

	cieStart := len(buf)
	buf = appendDwarfRecord(buf, buildX64CIEBody())

	for idx := range procs {
		proc := &procs[idx]
		fdeStart := len(buf)
		fdeBody, pcBeginOff := buildAsmFDEBody(proc, fdeStart, cieStart)
		buf = appendDwarfRecord(buf, fdeBody)

		relocs = append(relocs, asmReloc{
			offset:        pcBeginOff,
			symbol:        "",
			targetSecIdx:  proc.secIdx,
			relType:       elf64.RelocTypePC32,
			addend:        uint64ToInt64(proc.startOff),
		})
	}

	buf = binary.LittleEndian.AppendUint32(buf, 0)

	return buf, relocs
}

func buildX64CIEBody() []byte {
	var cie []byte

	cie = binary.LittleEndian.AppendUint32(cie, 0) // CIE_id = 0 in .eh_frame
	cie = append(cie, 1)                           // version = 1
	cie = append(cie, 'z', 'R', 0)                 // augmentation = "zR\0"
	cie = append(cie, 1)                           // code_alignment_factor = 1
	cie = append(cie, dwDataAlignNeg8)             // data_alignment_factor = -8
	cie = append(cie, dwRegRIP)                    // return_address_register = 16 (RIP)
	cie = append(cie, 1)                           // augmentation data length = 1
	cie = append(cie, dwEHPEPcrelSdata4)           // DW_EH_PE_pcrel | DW_EH_PE_sdata4
	cie = append(cie, dwCFADefCFA, dwRegRSP, dwCFAInitialOffset)
	cie = append(cie, dwCFAOffsetBase|dwRegRIP, 1)

	return cie
}

func buildAsmFDEBody(proc *cfiProc, fdeStart, cieStart int) ([]byte, uint64) {
	var fde []byte

	ciePtr := clampToU32((fdeStart + dwLenFieldSize) - cieStart)
	fde = binary.LittleEndian.AppendUint32(fde, ciePtr)

	pcBeginOff := lenToUint64(fdeStart + dwLenFieldSize + len(fde))
	fde = binary.LittleEndian.AppendUint32(fde, 0) // patched via R_X86_64_PC32

	pcRange := uint64(0)
	if proc.endOff > proc.startOff {
		pcRange = proc.endOff - proc.startOff
	}

	fde = binary.LittleEndian.AppendUint32(fde, clampU64ToU32(pcRange))
	fde = append(fde, 0) // augmentation data length = 0

	curOff := proc.startOff

	for _, evt := range proc.events {
		if evt.offset > curOff {
			fde = appendCFAAdvance(fde, evt.offset-curOff)
			curOff = evt.offset
		}

		fde = appendCFIOp(fde, evt)
	}

	return fde, pcBeginOff
}

func appendCFAAdvance(buf []byte, delta uint64) []byte {
	switch {
	case delta == 0:
		return buf
	case delta <= dwCFAAdvanceMaxShort:
		return append(buf, dwCFAAdvanceLoc|byte(delta))
	case delta <= dwCFAAdvanceMaxU8:
		return append(buf, dwCFAAdvanceLoc1, byte(delta))
	case delta <= dwCFAAdvanceMaxU16:
		buf = append(buf, dwCFAAdvanceLoc2)

		return binary.LittleEndian.AppendUint16(buf, uint16(delta))
	default:
		buf = append(buf, dwCFAAdvanceLoc4)

		return binary.LittleEndian.AppendUint32(buf, clampU64ToU32(delta))
	}
}

func appendCFIOp(buf []byte, evt cfiEvent) []byte {
	switch evt.kind {
	case cfiDefCFA:
		buf = append(buf, dwCFADefCFA)
		buf = appendULEB128(buf, evt.reg)

		return appendULEB128(buf, int64ToU64(evt.val))
	case cfiDefCFAOffset:
		buf = append(buf, dwCFADefCFAOffset)

		return appendULEB128(buf, int64ToU64(evt.val))
	case cfiDefCFARegister:
		buf = append(buf, dwCFADefCFAReg)

		return appendULEB128(buf, evt.reg)
	case cfiOffset:
		return appendCFIOffsetOp(buf, evt.reg, evt.val)
	case cfiRestore, cfiSameValue, cfiUndefined, cfiRememberState, cfiRestoreState:
		return appendCFIMiscOp(buf, evt)
	default:
		return buf
	}
}

func appendCFIOffsetOp(buf []byte, reg uint64, val int64) []byte {
	factored := int64ToU64((-val) / (-dwCFADataFactor))

	if reg <= dwCFAShortRegMax {
		buf = append(buf, dwCFAOffsetBase|byte(reg))
	} else {
		buf = append(buf, dwCFAOffsetExt)
		buf = appendULEB128(buf, reg)
	}

	return appendULEB128(buf, factored)
}

func appendCFIMiscOp(buf []byte, evt cfiEvent) []byte {
	switch evt.kind {
	case cfiRestore:
		if evt.reg <= dwCFAShortRegMax {
			return append(buf, dwCFARestoreBase|byte(evt.reg))
		}

		buf = append(buf, dwCFARestoreExt)

		return appendULEB128(buf, evt.reg)
	case cfiSameValue:
		buf = append(buf, dwCFASameValue)

		return appendULEB128(buf, evt.reg)
	case cfiUndefined:
		buf = append(buf, dwCFAUndefined)

		return appendULEB128(buf, evt.reg)
	case cfiRememberState:
		return append(buf, dwCFARemember)
	case cfiRestoreState:
		return append(buf, dwCFARestoreState)
	case cfiDefCFA, cfiDefCFAOffset, cfiDefCFARegister, cfiOffset:
		return buf
	default:
		return buf
	}
}

func appendDwarfRecord(buf, body []byte) []byte {
	rem := (dwLenFieldSize + len(body)) % dwRecordAlign
	if rem != 0 {
		body = append(body, make([]byte, dwRecordAlign-rem)...)
	}

	buf = binary.LittleEndian.AppendUint32(buf, clampToU32(len(body)))

	return append(buf, body...)
}

func buildAsmDebugLine(
	defaultFile string,
	files map[uint64]dwarfFileEntry,
	locs []dwarfLocEntry,
	sections []*asmSection,
) ([]byte, []asmReloc) {
	header := buildDebugLineHeader(defaultFile, files, locs)

	var (
		prog   []byte
		relocs []asmReloc
	)

	// Header prefix before prog: unit_length(4) + version(2) + header_length(4) + len(header).
	const linePrefixSize = 10

	progBaseOff := lenToUint64(linePrefixSize + len(header))

	bySec := groupLocsBySection(locs)
	for _, group := range bySec {
		secIdx := group[0].secIdx

		var secEnd uint64
		if secIdx >= 0 && secIdx < len(sections) {
			secEnd = lenToUint64(len(sections[secIdx].data))
		}

		prog, relocs = appendDebugLineSequence(prog, relocs, progBaseOff, secIdx, secEnd, group)
	}

	unitLen := clampToU32(opCountTwo + dwLenFieldSize + len(header) + len(prog))

	var out []byte

	out = binary.LittleEndian.AppendUint32(out, unitLen)
	out = binary.LittleEndian.AppendUint16(out, dwLineVersion4)
	out = binary.LittleEndian.AppendUint32(out, clampToU32(len(header)))
	out = append(out, header...)
	out = append(out, prog...)

	return out, relocs
}

func buildDebugLineHeader(
	defaultFile string,
	files map[uint64]dwarfFileEntry,
	locs []dwarfLocEntry,
) []byte {
	var hdr []byte

	hdr = append(hdr,
		dwLineMinInstLen, dwLineMaxOpsInst, dwLineDefaultStmt,
		dwLineBase, dwLineRange, dwLineOpcodeBase,
		0, 1, 1, 1, 1, 0, 0, 0, 1, 0, 0, 1,
	)

	maxFile := findMaxDwarfFile(files, locs)
	dirs, dirIndex := collectDwarfDirs(files, maxFile)

	for _, dir := range dirs {
		hdr = append(hdr, dir...)
		hdr = append(hdr, 0)
	}

	hdr = append(hdr, 0) // end of include_directories

	for num := uint64(1); num <= maxFile; num++ {
		hdr = appendDwarfFileEntry(hdr, defaultFile, files, dirIndex, num)
	}

	hdr = append(hdr, 0) // end of file_names

	return hdr
}

func findMaxDwarfFile(files map[uint64]dwarfFileEntry, locs []dwarfLocEntry) uint64 {
	maxFile := uint64(1)
	for num := range files {
		maxFile = max(maxFile, num)
	}

	for _, loc := range locs {
		maxFile = max(maxFile, loc.fileNum)
	}

	return maxFile
}

func collectDwarfDirs(files map[uint64]dwarfFileEntry, maxFile uint64) ([]string, map[string]uint64) {
	dirIndex := make(map[string]uint64)

	var dirs []string

	for num := uint64(1); num <= maxFile; num++ {
		entry, ok := files[num]
		if !ok || entry.dir == "" {
			continue
		}

		if _, exists := dirIndex[entry.dir]; !exists {
			dirs = append(dirs, entry.dir)
			dirIndex[entry.dir] = uint64(len(dirs))
		}
	}

	return dirs, dirIndex
}

func appendDwarfFileEntry(
	hdr []byte,
	defaultFile string,
	files map[uint64]dwarfFileEntry,
	dirIndex map[string]uint64,
	num uint64,
) []byte {
	name := defaultFile
	dIdx := uint64(0)

	if entry, ok := files[num]; ok {
		name = entry.name

		if entry.dir != "" {
			dIdx = dirIndex[entry.dir]
		}
	}

	hdr = append(hdr, name...)
	hdr = append(hdr, 0)
	hdr = appendULEB128(hdr, dIdx)
	hdr = append(hdr, 0, 0) // mtime = 0, size = 0

	return hdr
}

func groupLocsBySection(locs []dwarfLocEntry) [][]dwarfLocEntry {
	secOrder := make([]int, 0, opCountOne)
	groups := make(map[int][]dwarfLocEntry)

	for _, loc := range locs {
		if _, exists := groups[loc.secIdx]; !exists {
			secOrder = append(secOrder, loc.secIdx)
		}

		groups[loc.secIdx] = append(groups[loc.secIdx], loc)
	}

	sort.Ints(secOrder)

	out := make([][]dwarfLocEntry, 0, len(secOrder))
	for _, secIdx := range secOrder {
		out = append(out, groups[secIdx])
	}

	return out
}

func appendDebugLineSequence(
	prog []byte,
	relocs []asmReloc,
	progBaseOff uint64,
	secIdx int,
	secEnd uint64,
	entries []dwarfLocEntry,
) ([]byte, []asmReloc) {
	curAddr := entries[0].offset
	curFile := uint64(1)
	curLine := int64(1)
	curCol := uint64(0)

	// DW_LNE_set_address (extended opcode 2, 8-byte address with R_X86_64_64 relocation).
	prog = append(prog, 0, dwLNEAddrBytes, dwLNESetAddr)
	relocOff := progBaseOff + lenToUint64(len(prog))
	prog = binary.LittleEndian.AppendUint64(prog, 0)

	relocs = append(relocs, asmReloc{
		offset:       relocOff,
		symbol:       "",
		targetSecIdx: secIdx,
		relType:      elf64.RelocType64,
		addend:       uint64ToInt64(curAddr),
	})

	for _, entry := range entries {
		if entry.fileNum != curFile {
			prog = append(prog, dwLNSSetFile)
			prog = appendULEB128(prog, entry.fileNum)
			curFile = entry.fileNum
		}

		if entry.col != curCol {
			prog = append(prog, dwLNSSetColumn)
			prog = appendULEB128(prog, entry.col)
			curCol = entry.col
		}

		if entry.line != curLine {
			prog = append(prog, dwLNSAdvanceLine)
			prog = appendSLEB128(prog, entry.line-curLine)
			curLine = entry.line
		}

		if entry.offset > curAddr {
			prog = append(prog, dwLNSAdvancePC)
			prog = appendULEB128(prog, entry.offset-curAddr)
			curAddr = entry.offset
		}

		prog = append(prog, dwLNSCopy)
	}

	if secEnd > curAddr {
		prog = append(prog, dwLNSAdvancePC)
		prog = appendULEB128(prog, secEnd-curAddr)
	}

	prog = append(prog, 0, 1, dwLNEEndSeq)

	return prog, relocs
}

func appendULEB128(buf []byte, val uint64) []byte {
	for {
		chunk := byte(val & leb128LowMask)
		val >>= leb128Shift

		if val != 0 {
			chunk |= leb128ContBit
		}

		buf = append(buf, chunk)
		if val == 0 {
			return buf
		}
	}
}

func appendSLEB128(buf []byte, val int64) []byte {
	for {
		chunk := byte(val & leb128LowMask)
		val >>= leb128Shift

		done := (val == 0 && chunk&leb128SignBit == 0) || (val == -1 && chunk&leb128SignBit != 0)
		if !done {
			chunk |= leb128ContBit
		}

		buf = append(buf, chunk)
		if done {
			return buf
		}
	}
}

func clampToU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if uint64(val) > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func clampU64ToU32(val uint64) uint32 {
	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}
