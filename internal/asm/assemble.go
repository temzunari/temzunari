package asm

import (
	"encoding/binary"
	"math"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	maxP2AlignShift    = 16
	maxSpaceAllocBytes = uint64(64 << 20)
	maxRelaxPasses     = 64
	alignFillZero      = 0x00
	alignFillNop       = 0x90
	numLabelSymName    = ".Lnum"

	stdSecIdxText   = 0
	stdSecIdxRodata = 1
	stdSecIdxData   = 2
	stdSecIdxBss    = 3
)

type symEntry struct {
	name     string
	secIdx   int
	offset   uint64
	size     uint64
	defined  bool
	global   bool
	weak     bool
	isFunc   bool
	isConst  bool
	constVal int64
	sizeExpr *exprNode
	sizeSec  int
	sizeDot  uint64
	sizeStmt int
	defLine  int
}

type numLabelDef struct {
	num     int64
	secIdx  int
	offset  uint64
	stmtIdx int
}

type pendingPatch struct {
	secIdx    int
	instStart uint64
	offset    uint64
	endOffset uint64
	kind      fixupKind
	expr      *exprNode
	stmtIdx   int
	line      int
	dataWidth uint8
	isData    bool
}

type pendingEqu struct {
	name    string
	dirName string
	expr    *exprNode
	secIdx  int
	dot     uint64
	stmtIdx int
	line    int
}

type assembler struct {
	filename    string
	curSecIdx   int
	sections    []*asmSection
	secByName   map[string]int
	symbols     map[string]*symEntry
	symOrder    []string
	numLabels   []numLabelDef
	patches     []pendingPatch
	pendingEqus []pendingEqu
	shortBranch []bool
	preEqus     map[string]int64
	cfi         cfiDebugState
}

func assembleStatements(filename string, stmts []statement) (*elf64.Object, error) {
	unit, err := assembleUnit(filename, stmts)
	if err != nil {
		return nil, err
	}

	return unitToLegacyObject(unit), nil
}

func assembleUnit(filename string, stmts []statement) (*assembledUnit, error) {
	preEqus := preresolveConstantEqus(filename, stmts)
	shortBranch := initShortBranchFlags(stmts)

	var lastAsm *assembler

	for pass := range maxRelaxPasses {
		curAsm := newAssembler(filename, shortBranch, preEqus)

		err := curAsm.runLayoutPass(stmts)
		if err != nil {
			return nil, err
		}

		err = curAsm.resolvePendingEqus()
		if err != nil {
			return nil, err
		}

		changed := curAsm.checkBranchRelaxation(shortBranch)
		if !changed || pass == maxRelaxPasses-1 {
			lastAsm = curAsm

			break
		}
	}

	err := lastAsm.resolveAllPatches()
	if err != nil {
		return nil, err
	}

	err = lastAsm.finalizeCFIDebugSections()
	if err != nil {
		return nil, err
	}

	unitSyms, err := lastAsm.buildUnitSymbols()
	if err != nil {
		return nil, err
	}

	return &assembledUnit{
		sections: lastAsm.sections,
		symbols:  unitSyms,
	}, nil
}

func preresolveConstantEqus(filename string, stmts []statement) map[string]int64 {
	equs := collectEquStmts(stmts)
	if len(equs) == 0 {
		return nil
	}

	resolved := make(map[string]int64, len(equs))
	remaining := equs

	for len(remaining) > 0 {
		next, progressed := resolveEquRound(filename, remaining, resolved)
		if !progressed {
			break
		}

		remaining = next
	}

	return resolved
}

func collectEquStmts(stmts []statement) []pendingEqu {
	var equs []pendingEqu

	for idx, stmt := range stmts {
		if stmt.kind == stmtDirective && (stmt.dir.name == dirEqu || stmt.dir.name == dirSet) {
			equs = append(equs, pendingEqu{
				name:    stmt.dir.idents[0],
				dirName: stmt.dir.name,
				expr:    stmt.dir.exprs[0],
				secIdx:  secIdxUndef,
				dot:     0,
				stmtIdx: idx,
				line:    stmt.line,
			})
		}
	}

	return equs
}

func resolveEquRound(
	filename string,
	remaining []pendingEqu,
	resolved map[string]int64,
) ([]pendingEqu, bool) {
	var next []pendingEqu

	progressed := false

	lookup := func(name string) (symLocation, bool) {
		if val, ok := resolved[name]; ok {
			return symLocation{secIdx: secIdxUndef, offset: 0, isConst: true, constV: val, defined: false}, true
		}

		return emptySymLocation(), false
	}

	for _, item := range remaining {
		ctx := evalContext{
			filename:       filename,
			secIdx:         secIdxUndef,
			dot:            0,
			stmtIdx:        item.stmtIdx,
			lookupSym:      lookup,
			lookupNumLabel: nil,
		}

		res, err := evalExpr(item.expr, ctx)
		if err == nil && res.isConst() {
			resolved[item.name] = res.val
			progressed = true

			continue
		}

		next = append(next, item)
	}

	return next, progressed
}

func initShortBranchFlags(stmts []statement) []bool {
	flags := make([]bool, len(stmts))

	for idx, stmt := range stmts {
		if stmt.kind != stmtInst || len(stmt.inst.operands) != opCountOne {
			continue
		}

		if stmt.inst.operands[0].kind != opSym {
			continue
		}

		mnem := stmt.inst.mnemonic
		if mnem == mnemJmp || (len(mnem) > 1 && mnem[0] == 'j' && isBranchMnemonic(mnem)) {
			flags[idx] = true
		}
	}

	return flags
}

func newAssembler(filename string, shortBranch []bool, preEqus map[string]int64) *assembler {
	secs := []*asmSection{
		{
			name: dirText, shType: shtProgbits, flags: shfAlloc | shfExecInstr,
			align: 0, entsize: 0, data: nil, size: 0, relocs: nil,
		},
		{
			name: dirRodata, shType: shtProgbits, flags: shfAlloc,
			align: 0, entsize: 0, data: nil, size: 0, relocs: nil,
		},
		{
			name: dirData, shType: shtProgbits, flags: shfAlloc | shfWrite,
			align: 0, entsize: 0, data: nil, size: 0, relocs: nil,
		},
		{
			name: dirBss, shType: shtNobits, flags: shfAlloc | shfWrite,
			align: 0, entsize: 0, data: nil, size: 0, relocs: nil,
		},
	}

	secByName := map[string]int{
		dirText:   stdSecIdxText,
		dirRodata: stdSecIdxRodata,
		dirData:   stdSecIdxData,
		dirBss:    stdSecIdxBss,
	}

	asm := &assembler{
		filename:    filename,
		curSecIdx:   stdSecIdxText,
		sections:    secs,
		secByName:   secByName,
		symbols:     make(map[string]*symEntry),
		symOrder:    nil,
		numLabels:   nil,
		patches:     nil,
		pendingEqus: nil,
		shortBranch: shortBranch,
		preEqus:     preEqus,
		cfi:         newCFIDebugState(),
	}

	for name, val := range preEqus {
		sym := asm.getOrCreateSym(name)
		sym.isConst = true
		sym.constVal = val
	}

	return asm
}

func (a *assembler) runLayoutPass(stmts []statement) error {
	for idx, stmt := range stmts {
		err := a.processStatement(idx, stmt)
		if err != nil {
			return err
		}
	}

	return nil
}

func (a *assembler) checkBranchRelaxation(shortBranch []bool) bool {
	changed := false

	for _, patch := range a.patches {
		if patch.isData || patch.kind != fixupBranchRel8 {
			continue
		}

		if a.patchFitsRel8(patch) {
			continue
		}

		if shortBranch[patch.stmtIdx] {
			shortBranch[patch.stmtIdx] = false
			changed = true
		}
	}

	return changed
}

func (a *assembler) patchFitsRel8(patch pendingPatch) bool {
	ctx := a.evalCtxFor(patch.secIdx, patch.instStart, patch.stmtIdx)

	res, err := evalExpr(patch.expr, ctx)
	if err != nil || res.isConst() {
		return true
	}

	if !res.symDefined || res.symSecIdx != patch.secIdx || a.isWeakSymbol(res.sym) {
		return false
	}

	disp := uint64ToInt64(res.symOffset-patch.endOffset) + res.val

	return disp >= math.MinInt8 && disp <= math.MaxInt8
}

func (a *assembler) curSection() *asmSection {
	return a.sections[a.curSecIdx]
}

func (a *assembler) findSectionIndex(name string) int {
	if idx, ok := a.secByName[name]; ok {
		return idx
	}

	return secIdxUndef
}

func (a *assembler) getOrCreateSym(name string) *symEntry {
	if sym, ok := a.symbols[name]; ok {
		return sym
	}

	sym := &symEntry{
		name:     name,
		secIdx:   secIdxUndef,
		offset:   0,
		size:     0,
		defined:  false,
		global:   false,
		weak:     false,
		isFunc:   false,
		isConst:  false,
		constVal: 0,
		sizeExpr: nil,
		sizeSec:  secIdxUndef,
		sizeDot:  0,
		sizeStmt: 0,
		defLine:  0,
	}
	a.symbols[name] = sym
	a.symOrder = append(a.symOrder, name)

	return sym
}

func (a *assembler) curOffset() uint64 {
	sec := a.curSection()
	if sec.shType == shtNobits {
		return sec.size
	}

	return lenToUint64(len(sec.data))
}

func (a *assembler) evalCtxFor(secIdx int, dot uint64, stmtIdx int) evalContext {
	return evalContext{
		filename:       a.filename,
		secIdx:         secIdx,
		dot:            dot,
		stmtIdx:        stmtIdx,
		lookupSym:      a.lookupSymLoc,
		lookupNumLabel: a.lookupNumLabelLoc,
	}
}

func (a *assembler) lookupSymLoc(name string) (symLocation, bool) {
	sym, ok := a.symbols[name]
	if !ok {
		return emptySymLocation(), false
	}

	return symLocation{
		secIdx:  sym.secIdx,
		offset:  sym.offset,
		isConst: sym.isConst,
		constV:  sym.constVal,
		defined: sym.defined,
	}, true
}

func (a *assembler) lookupNumLabelLoc(
	num int64,
	forward bool,
	secIdx int,
	stmtIdx int,
) (symLocation, bool) {
	if forward {
		for _, lbl := range a.numLabels {
			if lbl.num == num && lbl.secIdx == secIdx && lbl.stmtIdx > stmtIdx {
				return symLocation{
					secIdx: lbl.secIdx, offset: lbl.offset, isConst: false, constV: 0, defined: true,
				}, true
			}
		}

		return emptySymLocation(), false
	}

	for _, lbl := range slices.Backward(a.numLabels) {
		if lbl.num == num && lbl.secIdx == secIdx && lbl.stmtIdx < stmtIdx {
			return symLocation{
				secIdx: lbl.secIdx, offset: lbl.offset, isConst: false, constV: 0, defined: true,
			}, true
		}
	}

	return emptySymLocation(), false
}

func (a *assembler) processStatement(stmtIdx int, stmt statement) error {
	switch stmt.kind {
	case stmtLabel:
		return a.defineLabel(stmt.labelName, stmt.line)
	case stmtNumLabel:
		a.numLabels = append(a.numLabels, numLabelDef{
			num:     stmt.numLabel,
			secIdx:  a.curSecIdx,
			offset:  a.curOffset(),
			stmtIdx: stmtIdx,
		})

		return nil
	case stmtDirective:
		return a.processDirective(stmtIdx, stmt.dir, stmt.line)
	case stmtInst:
		return a.processInstruction(stmtIdx, stmt.inst, stmt.line)
	default:
		return asmErr(ErrSyntax, a.filename, stmt.line, "unknown statement kind")
	}
}

func (a *assembler) defineLabel(name string, line int) error {
	sym := a.getOrCreateSym(name)
	if sym.defined {
		return asmErr(ErrDuplicateSymbol, a.filename, line, "duplicate label %q", name)
	}

	sym.secIdx = a.curSecIdx
	sym.offset = a.curOffset()
	sym.defined = true
	sym.defLine = line

	return nil
}

func (a *assembler) processDirective(stmtIdx int, dir directiveStmt, line int) error {
	if secIdx, ok := lookupSimpleSectionDir(dir.name); ok {
		a.curSecIdx = secIdx

		return nil
	}

	if strings.HasPrefix(dir.name, ".cfi_") {
		return a.processCFIDirective(stmtIdx, dir, line)
	}

	if dir.name == dirFile {
		return a.processFileDirective(stmtIdx, dir, line)
	}

	if dir.name == dirLoc {
		return a.processLocDirective(stmtIdx, dir, line)
	}

	return a.processCoreDirective(stmtIdx, dir, line)
}

func (a *assembler) processCoreDirective(stmtIdx int, dir directiveStmt, line int) error {
	switch dir.name {
	case dirSection:
		return a.selectNamedSection(stmtIdx, dir, line)
	case ".globl", ".global":
		return a.markBinding(dir.idents, true, false)
	case ".local":
		return a.markBinding(dir.idents, false, false)
	case ".weak":
		return a.markBinding(dir.idents, false, true)
	case dirType:
		return a.processTypeDirective(dir, line)
	case ".size":
		return a.processSizeDirective(stmtIdx, dir)
	case dirEqu, dirSet:
		return a.processEquDirective(stmtIdx, dir, line)
	default:
		return a.processDataOrAlignDirective(stmtIdx, dir, line)
	}
}

func lookupSimpleSectionDir(name string) (int, bool) {
	switch name {
	case dirText:
		return stdSecIdxText, true
	case dirRodata:
		return stdSecIdxRodata, true
	case dirData:
		return stdSecIdxData, true
	case dirBss:
		return stdSecIdxBss, true
	default:
		return secIdxUndef, false
	}
}

func (a *assembler) markBinding(idents []string, global, weak bool) error {
	for _, name := range idents {
		sym := a.getOrCreateSym(name)
		if weak {
			sym.weak = true
		} else {
			sym.global = global
			sym.weak = false
		}
	}

	return nil
}

func (a *assembler) selectNamedSection(stmtIdx int, dir directiveStmt, line int) error {
	if len(dir.idents) == 0 {
		return asmErr(ErrDirective, a.filename, line, "missing section name")
	}

	secName := dir.idents[0]
	if existingIdx, ok := a.secByName[secName]; ok {
		a.curSecIdx = existingIdx

		return nil
	}

	flags, shType := defaultSectionAttrs(secName)

	if len(dir.strs) > 0 {
		parsedFlags, err := parseSectionFlags(dir.strs[0], a.filename, line)
		if err != nil {
			return err
		}

		flags = parsedFlags
	}

	if len(dir.idents) > 1 {
		parsedType, err := parseSectionType(dir.idents[1], a.filename, line)
		if err != nil {
			return err
		}

		shType = parsedType
	}

	var entsize uint64

	if len(dir.exprs) > 0 {
		val, err := a.evalCFIConst(stmtIdx, dir.exprs[0], dirSection, line)
		if err != nil || val < 0 {
			return asmErr(ErrDirective, a.filename, line, "section entsize must be a non-negative constant")
		}

		entsize = uint64(val)
	}

	idx := len(a.sections)
	a.sections = append(a.sections, &asmSection{
		name:    secName,
		shType:  shType,
		flags:   flags,
		align:   0,
		entsize: entsize,
		data:    nil,
		size:    0,
		relocs:  nil,
	})
	a.secByName[secName] = idx
	a.curSecIdx = idx

	return nil
}

func defaultSectionAttrs(secName string) (uint64, uint32) {
	switch {
	case hasSectionPrefix(secName, dirText):
		return shfAlloc | shfExecInstr, shtProgbits
	case hasSectionPrefix(secName, dirBss):
		return shfAlloc | shfWrite, shtNobits
	case hasSectionPrefix(secName, dirData):
		return shfAlloc | shfWrite, shtProgbits
	case hasSectionPrefix(secName, dirRodata), secName == ".eh_frame":
		return shfAlloc, shtProgbits
	default:
		return defaultSpecialSectionAttrs(secName)
	}
}

func defaultSpecialSectionAttrs(secName string) (uint64, uint32) {
	switch {
	case hasSectionPrefix(secName, ".tdata"):
		return shfAlloc | shfWrite | shfTLS, shtProgbits
	case hasSectionPrefix(secName, ".tbss"):
		return shfAlloc | shfWrite | shfTLS, shtNobits
	case hasSectionPrefix(secName, ".init_array"):
		return shfAlloc | shfWrite, shtInitArray
	case hasSectionPrefix(secName, ".fini_array"):
		return shfAlloc | shfWrite, shtFiniArray
	case secName == secGNUStack:
		return 0, shtProgbits
	case strings.HasPrefix(secName, ".note."):
		return shfAlloc, shtNote
	default:
		return 0, shtProgbits
	}
}

func parseSectionFlags(raw, filename string, line int) (uint64, error) {
	var flags uint64

	for idx := range len(raw) {
		switch raw[idx] {
		case 'a':
			flags |= shfAlloc
		case 'w':
			flags |= shfWrite
		case 'x':
			flags |= shfExecInstr
		case 'M':
			flags |= shfMerge
		case 'S':
			flags |= shfStrings
		case 'T':
			flags |= shfTLS
		case 'G', 'o', '?':
			// Accepted GAS metadata flags without altering base ELF section flags.
		default:
			return 0, asmErr(ErrDirective, filename, line, "unsupported section flag %q", raw[idx])
		}
	}

	return flags, nil
}

func parseSectionType(raw, filename string, line int) (uint32, error) {
	switch raw {
	case "progbits":
		return shtProgbits, nil
	case "nobits":
		return shtNobits, nil
	case "note":
		return shtNote, nil
	case "init_array":
		return shtInitArray, nil
	case "fini_array":
		return shtFiniArray, nil
	default:
		return 0, asmErr(ErrDirective, filename, line, "unsupported section type @%s", raw)
	}
}

func hasSectionPrefix(secName, base string) bool {
	return secName == base || strings.HasPrefix(secName, base+".")
}

func (a *assembler) processTypeDirective(dir directiveStmt, line int) error {
	if len(dir.idents) < opCountTwo {
		return asmErr(ErrDirective, a.filename, line, ".type requires symbol and type")
	}

	sym := a.getOrCreateSym(dir.idents[0])

	switch dir.idents[1] {
	case "function":
		sym.isFunc = true
	case "object", "notype", "tls_object":
		sym.isFunc = false
	default:
		return asmErr(ErrDirective, a.filename, line, "unsupported .type attribute %q", dir.idents[1])
	}

	return nil
}

func (a *assembler) processSizeDirective(stmtIdx int, dir directiveStmt) error {
	sym := a.getOrCreateSym(dir.idents[0])
	sym.sizeExpr = dir.exprs[0]
	sym.sizeSec = a.curSecIdx
	sym.sizeDot = a.curOffset()
	sym.sizeStmt = stmtIdx

	return nil
}

func (a *assembler) processEquDirective(stmtIdx int, dir directiveStmt, line int) error {
	secIdx := a.curSecIdx
	dot := a.curOffset()
	ctx := a.evalCtxFor(secIdx, dot, stmtIdx)

	res, err := evalExpr(dir.exprs[0], ctx)
	if err == nil && res.isConst() {
		sym := a.getOrCreateSym(dir.idents[0])
		sym.isConst = true
		sym.constVal = res.val

		return nil
	}

	a.pendingEqus = append(a.pendingEqus, pendingEqu{
		name:    dir.idents[0],
		dirName: dir.name,
		expr:    dir.exprs[0],
		secIdx:  secIdx,
		dot:     dot,
		stmtIdx: stmtIdx,
		line:    line,
	})

	return nil
}

func (a *assembler) resolvePendingEqus() error {
	remaining := a.pendingEqus

	for len(remaining) > 0 {
		next := make([]pendingEqu, 0, len(remaining))
		progressed := false

		for _, item := range remaining {
			ctx := a.evalCtxFor(item.secIdx, item.dot, item.stmtIdx)

			res, err := evalExpr(item.expr, ctx)
			if err == nil && res.isConst() {
				sym := a.getOrCreateSym(item.name)
				sym.isConst = true
				sym.constVal = res.val
				progressed = true

				continue
			}

			next = append(next, item)
		}

		if !progressed {
			first := next[0]

			return asmErr(
				ErrDirective, a.filename, first.line,
				"%s %q expression must evaluate to a constant (unresolved or cyclic)",
				first.dirName, first.name,
			)
		}

		remaining = next
	}

	return nil
}

func (a *assembler) processDataOrAlignDirective(stmtIdx int, dir directiveStmt, line int) error {
	if width, ok := lookupIntDataWidth(dir.name); ok {
		return a.emitIntData(stmtIdx, dir.exprs, width, line)
	}

	switch dir.name {
	case ".align", ".balign":
		return a.processAlign(stmtIdx, dir, false, line)
	case ".p2align":
		return a.processAlign(stmtIdx, dir, true, line)
	case ".zero", ".space", ".skip":
		return a.processZeroSpace(stmtIdx, dir, line)
	case ".ascii":
		return a.emitStrings(dir.strs, false, line)
	case ".asciz", ".string":
		return a.emitStrings(dir.strs, true, line)
	default:
		return asmErr(ErrDirective, a.filename, line, "unsupported directive %q", dir.name)
	}
}

func lookupIntDataWidth(name string) (uint8, bool) {
	switch name {
	case ".byte":
		return size8, true
	case ".short", ".word", ".2byte":
		return size16, true
	case ".long", ".int", ".4byte":
		return size32, true
	case ".quad", ".8byte":
		return size64, true
	default:
		return sizeNone, false
	}
}

func (a *assembler) processAlign(stmtIdx int, dir directiveStmt, powerOfTwo bool, line int) error {
	ctx := a.evalCtxFor(a.curSecIdx, a.curOffset(), stmtIdx)

	align, err := a.evalAlignValue(dir.exprs[0], ctx, powerOfTwo, line)
	if err != nil || align <= 1 {
		return err
	}

	if (align & (align - 1)) != 0 {
		return asmErr(ErrDirective, a.filename, line, "alignment %d must be a power of two", align)
	}

	sec := a.curSection()
	sec.align = max(sec.align, align)

	fill := byte(alignFillZero)
	if sec.flags&shfExecInstr != 0 {
		fill = alignFillNop
	}

	if len(dir.exprs) > 1 {
		fill, err = a.evalFillByte(dir.exprs[1], ctx, "alignment", line)
		if err != nil {
			return err
		}
	}

	rem := a.curOffset() % align
	if rem == 0 {
		return nil
	}

	return a.appendFill(align-rem, fill, line)
}

func (a *assembler) evalAlignValue(expr *exprNode, ctx evalContext, powerOfTwo bool, line int) (uint64, error) {
	res, err := evalExpr(expr, ctx)
	if err != nil || !res.isConst() || res.val < 0 {
		return 0, asmErr(ErrDirective, a.filename, line, "alignment must be a non-negative constant")
	}

	if !powerOfTwo {
		return uint64(res.val), nil
	}

	if res.val > maxP2AlignShift {
		return 0, asmErr(ErrDirective, a.filename, line, "p2align exponent %d out of range", res.val)
	}

	return uint64(1) << uint(res.val), nil
}

func (a *assembler) evalFillByte(expr *exprNode, ctx evalContext, label string, line int) (byte, error) {
	fillRes, err := evalExpr(expr, ctx)
	if err != nil || !fillRes.isConst() {
		return 0, asmErr(ErrDirective, a.filename, line, "%s fill must be a constant", label)
	}

	return int64LowByte(fillRes.val), nil
}

func (a *assembler) processZeroSpace(stmtIdx int, dir directiveStmt, line int) error {
	ctx := a.evalCtxFor(a.curSecIdx, a.curOffset(), stmtIdx)

	res, err := evalExpr(dir.exprs[0], ctx)
	if err != nil || !res.isConst() || res.val < 0 {
		return asmErr(ErrDirective, a.filename, line, "%s size must be a non-negative constant", dir.name)
	}

	fill := byte(alignFillZero)

	if len(dir.exprs) > 1 {
		fill, err = a.evalFillByte(dir.exprs[1], ctx, dir.name, line)
		if err != nil {
			return err
		}
	}

	return a.appendFill(uint64(res.val), fill, line)
}

func (a *assembler) emitStrings(strs []string, nullTerm bool, line int) error {
	sec := a.curSection()
	if sec.shType == shtNobits {
		return asmErr(ErrDirective, a.filename, line, "cannot emit string data in nobits section %q", sec.name)
	}

	for _, str := range strs {
		sec.data = append(sec.data, str...)

		if nullTerm {
			sec.data = append(sec.data, 0)
		}
	}

	return nil
}

func (a *assembler) emitIntData(stmtIdx int, exprs []*exprNode, width uint8, line int) error {
	sec := a.curSection()

	for _, expr := range exprs {
		if sec.shType == shtNobits {
			ctx := a.evalCtxFor(a.curSecIdx, sec.size, stmtIdx)

			res, err := evalExpr(expr, ctx)
			if err != nil || !res.isConst() || res.val != 0 {
				return asmErr(ErrDirective, a.filename, line, "non-zero data is not allowed in %s", sec.name)
			}

			sec.size += uint64(width)

			continue
		}

		off := lenToUint64(len(sec.data))
		sec.data = append(sec.data, make([]byte, width)...)
		a.patches = append(a.patches, pendingPatch{
			secIdx:    a.curSecIdx,
			instStart: off,
			offset:    off,
			endOffset: off + uint64(width),
			kind:      fixupImm64,
			expr:      expr,
			stmtIdx:   stmtIdx,
			line:      line,
			dataWidth: width,
			isData:    true,
		})
	}

	return nil
}

func (a *assembler) processInstruction(stmtIdx int, inst instStmt, line int) error {
	sec := a.curSection()
	if sec.flags&shfExecInstr == 0 {
		return asmErr(
			ErrDirective, a.filename, line,
			"instructions can only be emitted in executable sections (not %q)", sec.name,
		)
	}

	instStart := lenToUint64(len(sec.data))
	constCtx := a.evalCtxFor(a.curSecIdx, instStart, stmtIdx)

	encoded, err := encodeInstruction(a.filename, line, inst, constCtx, a.shortBranch[stmtIdx])
	if err != nil {
		return err
	}

	sec.data = append(sec.data, encoded.bytes...)

	for _, fix := range encoded.fixups {
		a.patches = append(a.patches, pendingPatch{
			secIdx:    a.curSecIdx,
			instStart: instStart,
			offset:    instStart + fix.offset,
			endOffset: instStart + fix.endOffset,
			kind:      fix.kind,
			expr:      fix.expr,
			stmtIdx:   stmtIdx,
			line:      line,
			dataWidth: 0,
			isData:    false,
		})
	}

	return nil
}

func (a *assembler) appendFill(count uint64, fill byte, line int) error {
	if count == 0 {
		return nil
	}

	if count > maxSpaceAllocBytes {
		return asmErr(
			ErrDirective, a.filename, line,
			"allocation size %d exceeds maximum allowed %d bytes", count, maxSpaceAllocBytes,
		)
	}

	sec := a.curSection()
	if sec.shType == shtNobits {
		if fill != 0 {
			return asmErr(ErrDirective, a.filename, line, "non-zero fill byte is not allowed in %s", sec.name)
		}

		sec.size += count

		return nil
	}

	if lenToUint64(len(sec.data))+count > maxSpaceAllocBytes {
		return asmErr(
			ErrDirective, a.filename, line,
			"section %q size exceeds maximum allowed %d bytes", sec.name, maxSpaceAllocBytes,
		)
	}

	buf := make([]byte, count)
	if fill != 0 {
		for idx := range buf {
			buf[idx] = fill
		}
	}

	sec.data = append(sec.data, buf...)

	return nil
}

func (a *assembler) resolveAllPatches() error {
	for _, patch := range a.patches {
		if patch.isData {
			err := a.resolveDataPatch(patch)
			if err != nil {
				return err
			}

			continue
		}

		err := a.resolveInstPatch(patch)
		if err != nil {
			return err
		}
	}

	return nil
}

func (a *assembler) resolveDataPatch(patch pendingPatch) error {
	ctx := a.evalCtxFor(patch.secIdx, patch.offset, patch.stmtIdx)

	res, err := evalExpr(patch.expr, ctx)
	if err != nil {
		return err
	}

	sec := a.sections[patch.secIdx]
	if res.isConst() {
		return writeIntLE(sec.data, patch.offset, patch.dataWidth, res.val, a.filename, patch.line)
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "cannot relocate local anonymous label in data")
	}

	switch patch.dataWidth {
	case size64:
		sec.relocs = append(sec.relocs, asmReloc{
			offset: patch.offset, symbol: res.sym, targetSecIdx: secIdxUndef,
			relType: elf64.RelocType64, addend: res.val,
		})
	case size32:
		relType := elf64.RelocType32
		if res.val < 0 {
			relType = elf64.RelocType32S
		}

		sec.relocs = append(sec.relocs, asmReloc{
			offset: patch.offset, symbol: res.sym, targetSecIdx: secIdxUndef,
			relType: relType, addend: res.val,
		})
	default:
		return asmErr(
			ErrRelocation, a.filename, patch.line, "symbol relocation unsupported for %d-byte data", patch.dataWidth,
		)
	}

	return nil
}

func (a *assembler) resolveInstPatch(patch pendingPatch) error {
	ctx := a.evalCtxFor(patch.secIdx, patch.instStart, patch.stmtIdx)

	res, err := evalExpr(patch.expr, ctx)
	if err != nil {
		return err
	}

	switch patch.kind {
	case fixupBranchRel8, fixupBranchRel32, fixupCallPLT32:
		return a.resolveBranchOrCall(patch, res)
	case fixupRIPRel32:
		return a.resolveRIPRel(patch, res)
	case fixupImm32S:
		return a.resolveImmPatch(patch, res, size32, elf64.RelocType32S)
	case fixupImm32U:
		return a.resolveImmPatch(patch, res, size32, elf64.RelocType32)
	case fixupImm64:
		return a.resolveImmPatch(patch, res, size64, elf64.RelocType64)
	default:
		return asmErr(ErrEncode, a.filename, patch.line, "unknown fixup kind")
	}
}

func (a *assembler) resolveBranchOrCall(patch pendingPatch, res evalResult) error {
	if res.isConst() {
		return asmErr(
			ErrOperand, a.filename, patch.line,
			"direct branch/call target cannot be a constant expression (%d)", res.val,
		)
	}

	sec := a.sections[patch.secIdx]

	canDirectPatch := res.symDefined && res.symSecIdx == patch.secIdx && !a.isWeakSymbol(res.sym)
	if canDirectPatch {
		return a.patchDirectBranch(sec, patch, res)
	}

	if patch.kind == fixupBranchRel8 {
		return asmErr(ErrRelocation, a.filename, patch.line, "external or cross-section branch cannot use rel8")
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "unresolved anonymous branch target")
	}

	pcAdjust := uint64ToInt64(patch.endOffset - patch.offset)
	sec.relocs = append(sec.relocs, asmReloc{
		offset:       patch.offset,
		symbol:       res.sym,
		targetSecIdx: secIdxUndef,
		relType:      elf64.RelocTypePLT32,
		addend:       res.val - pcAdjust,
	})

	return nil
}

func (a *assembler) patchDirectBranch(sec *asmSection, patch pendingPatch, res evalResult) error {
	disp := uint64ToInt64(res.symOffset-patch.endOffset) + res.val
	if patch.kind == fixupBranchRel8 {
		if disp < math.MinInt8 || disp > math.MaxInt8 {
			return asmErr(ErrRelocation, a.filename, patch.line, "short branch displacement %d out of range", disp)
		}

		sec.data[patch.offset] = int64LowByte(disp)

		return nil
	}

	return writeSigned32Patch(sec.data, patch.offset, disp, a.filename, patch.line)
}

func (a *assembler) resolveRIPRel(patch pendingPatch, res evalResult) error {
	sec := a.sections[patch.secIdx]

	if res.isConst() {
		return writeSigned32Patch(sec.data, patch.offset, res.val, a.filename, patch.line)
	}

	if res.symDefined && res.symSecIdx == patch.secIdx && !a.isWeakSymbol(res.sym) {
		disp := uint64ToInt64(res.symOffset-patch.endOffset) + res.val

		return writeSigned32Patch(sec.data, patch.offset, disp, a.filename, patch.line)
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "cannot relocate anonymous RIP-relative symbol across sections")
	}

	pcAdjust := uint64ToInt64(patch.endOffset - patch.offset)
	sec.relocs = append(sec.relocs, asmReloc{
		offset:       patch.offset,
		symbol:       res.sym,
		targetSecIdx: secIdxUndef,
		relType:      elf64.RelocTypePC32,
		addend:       res.val - pcAdjust,
	})

	return nil
}

func (a *assembler) resolveImmPatch(patch pendingPatch, res evalResult, width uint8, relType uint32) error {
	sec := a.sections[patch.secIdx]

	if res.isConst() {
		return writeIntLE(sec.data, patch.offset, width, res.val, a.filename, patch.line)
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "cannot relocate anonymous label in immediate operand")
	}

	sec.relocs = append(sec.relocs, asmReloc{
		offset:       patch.offset,
		symbol:       res.sym,
		targetSecIdx: secIdxUndef,
		relType:      relType,
		addend:       res.val,
	})

	return nil
}

func (a *assembler) isWeakSymbol(name string) bool {
	sym, ok := a.symbols[name]

	return ok && sym.weak
}

func (a *assembler) buildUnitSymbols() ([]asmUnitSymbol, error) {
	result := make([]asmUnitSymbol, 0, len(a.symOrder))

	for _, name := range a.symOrder {
		sym := a.symbols[name]
		if sym.isConst {
			continue
		}

		if !sym.defined {
			if sym.weak {
				result = append(result, asmUnitSymbol{
					name:   sym.name,
					secIdx: secIdxUndef,
					offset: 0,
					size:   0,
					global: false,
					weak:   true,
					isFunc: sym.isFunc,
					isTLS:  false,
				})
			}

			continue
		}

		size, err := a.resolveSymSize(sym)
		if err != nil {
			return nil, err
		}

		isTLS := sym.secIdx >= 0 && sym.secIdx < len(a.sections) && (a.sections[sym.secIdx].flags&shfTLS != 0)
		result = append(result, asmUnitSymbol{
			name:   sym.name,
			secIdx: sym.secIdx,
			offset: sym.offset,
			size:   size,
			global: sym.global,
			weak:   sym.weak,
			isFunc: sym.isFunc,
			isTLS:  isTLS,
		})
	}

	return result, nil
}

func (a *assembler) resolveSymSize(sym *symEntry) (uint64, error) {
	if sym.sizeExpr == nil {
		return sym.size, nil
	}

	ctx := a.evalCtxFor(sym.sizeSec, sym.sizeDot, sym.sizeStmt)

	res, err := evalExpr(sym.sizeExpr, ctx)
	if err != nil {
		return 0, err
	}

	if !res.isConst() || res.val < 0 {
		return 0, asmErr(
			ErrDirective, a.filename, sym.sizeExpr.line,
			".size for %q must evaluate to non-negative constant", sym.name,
		)
	}

	return uint64(res.val), nil
}

func unitToLegacyObject(unit *assembledUnit) *elf64.Object {
	textSec := unit.sections[stdSecIdxText]
	rodataSec := unit.sections[stdSecIdxRodata]
	dataSec := unit.sections[stdSecIdxData]
	bssSec := unit.sections[stdSecIdxBss]

	elfSyms := make([]elf64.Symbol, 0, len(unit.symbols))

	for _, sym := range unit.symbols {
		kind, ok := legacySectionKind(sym.secIdx)
		if !ok {
			continue
		}

		elfSyms = append(elfSyms, elf64.Symbol{
			Name:    sym.name,
			Section: kind,
			Offset:  sym.offset,
			Size:    sym.size,
			Global:  sym.global,
			Weak:    sym.weak,
			IsFunc:  sym.isFunc,
		})
	}

	return &elf64.Object{
		Text:         textSec.data,
		Rodata:       rodataSec.data,
		Data:         dataSec.data,
		BssSize:      bssSec.size,
		TextAlign:    textSec.align,
		RodataAlign:  rodataSec.align,
		DataAlign:    dataSec.align,
		BssAlign:     bssSec.align,
		Symbols:      elfSyms,
		Relocs:       convertLegacyRelocs(textSec.relocs),
		RodataRelocs: convertLegacyRelocs(rodataSec.relocs),
		DataRelocs:   convertLegacyRelocs(dataSec.relocs),
	}
}

func legacySectionKind(secIdx int) (elf64.SectionKind, bool) {
	switch secIdx {
	case secIdxUndef:
		return elf64.SectionUndef, true
	case stdSecIdxText:
		return elf64.SectionText, true
	case stdSecIdxRodata:
		return elf64.SectionRodata, true
	case stdSecIdxData:
		return elf64.SectionData, true
	case stdSecIdxBss:
		return elf64.SectionBss, true
	default:
		return elf64.SectionUndef, false
	}
}

func convertLegacyRelocs(relocs []asmReloc) []elf64.Reloc {
	if len(relocs) == 0 {
		return nil
	}

	out := make([]elf64.Reloc, 0, len(relocs))

	for _, rel := range relocs {
		if rel.symbol == "" {
			continue
		}

		out = append(out, elf64.Reloc{
			Offset: rel.offset,
			Symbol: rel.symbol,
			Type:   rel.relType,
			Addend: rel.addend,
		})
	}

	return out
}

func writeSigned32Patch(buf []byte, off uint64, val int64, filename string, line int) error {
	if val < math.MinInt32 || val > math.MaxInt32 {
		return asmErr(ErrRelocation, filename, line, "32-bit displacement %d out of range", val)
	}

	binary.LittleEndian.PutUint32(buf[off:off+uint64(size32)], int64ToU32(val))

	return nil
}

func validateIntWidthRange(val int64, width uint8, filename string, line int) error {
	var (
		minVal int64
		maxVal int64
	)

	switch width {
	case size8:
		minVal, maxVal = math.MinInt8, math.MaxUint8
	case size16:
		minVal, maxVal = math.MinInt16, math.MaxUint16
	case size32:
		minVal, maxVal = math.MinInt32, math.MaxUint32
	case size64:
		return nil
	default:
		return asmErr(ErrEncode, filename, line, "invalid integer data width %d", width)
	}

	if val < minVal || val > maxVal {
		return asmErr(ErrOperand, filename, line, "%d-byte integer value %d out of range", width, val)
	}

	return nil
}

func writeIntLE(buf []byte, off uint64, width uint8, val int64, filename string, line int) error {
	err := validateIntWidthRange(val, width, filename, line)
	if err != nil {
		return err
	}

	raw := int64ToU64(val)

	switch width {
	case size8:
		buf[off] = byte(raw & byteMask)
	case size16:
		binary.LittleEndian.PutUint16(buf[off:off+uint64(size16)], uint16(raw&wordMask))
	case size32:
		binary.LittleEndian.PutUint32(buf[off:off+uint64(size32)], uint32(raw&math.MaxUint32))
	case size64:
		binary.LittleEndian.PutUint64(buf[off:off+uint64(size64)], raw)
	}

	return nil
}
