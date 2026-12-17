package asm

import (
	"encoding/binary"
	"math"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	maxP2AlignShift = 16
	alignFillZero   = 0x00
	alignFillNop    = 0x90
	numLabelSymName = ".Lnum"
)

type sectionState uint8

const (
	secStateText sectionState = iota
	secStateRodata
	secStateData
	secStateBss
	secStateIgnore
)

func (sec sectionState) toELF() elf64.SectionKind {
	switch sec {
	case secStateText:
		return elf64.SectionText
	case secStateRodata:
		return elf64.SectionRodata
	case secStateData:
		return elf64.SectionData
	case secStateBss:
		return elf64.SectionBss
	case secStateIgnore:
		return elf64.SectionUndef
	default:
		return elf64.SectionUndef
	}
}

type symEntry struct {
	name     string
	section  elf64.SectionKind
	offset   uint64
	size     uint64
	defined  bool
	global   bool
	weak     bool
	isFunc   bool
	isConst  bool
	constVal int64
	sizeExpr *exprNode
	sizeSec  elf64.SectionKind
	sizeDot  uint64
	sizeStmt int
	defLine  int
}

type numLabelDef struct {
	num     int64
	section elf64.SectionKind
	offset  uint64
	stmtIdx int
}

type pendingPatch struct {
	section   elf64.SectionKind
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

type assembler struct {
	filename     string
	curSec       sectionState
	text         []byte
	rodata       []byte
	data         []byte
	bssSize      uint64
	textRelocs   []elf64.Reloc
	rodataRelocs []elf64.Reloc
	dataRelocs   []elf64.Reloc
	symbols      map[string]*symEntry
	symOrder     []string
	numLabels    []numLabelDef
	patches      []pendingPatch
}

func assembleStatements(filename string, stmts []statement) (*elf64.Object, error) {
	asm := &assembler{
		filename:     filename,
		curSec:       secStateText,
		text:         nil,
		rodata:       nil,
		data:         nil,
		bssSize:      0,
		textRelocs:   nil,
		rodataRelocs: nil,
		dataRelocs:   nil,
		symbols:      make(map[string]*symEntry),
		symOrder:     nil,
		numLabels:    nil,
		patches:      nil,
	}

	for idx, stmt := range stmts {
		err := asm.processStatement(idx, stmt)
		if err != nil {
			return nil, err
		}
	}

	err := asm.resolveAllPatches()
	if err != nil {
		return nil, err
	}

	elfSyms, err := asm.buildELFSymbols()
	if err != nil {
		return nil, err
	}

	return &elf64.Object{
		Text:         asm.text,
		Rodata:       asm.rodata,
		Data:         asm.data,
		BssSize:      asm.bssSize,
		Symbols:      elfSyms,
		Relocs:       asm.textRelocs,
		RodataRelocs: asm.rodataRelocs,
		DataRelocs:   asm.dataRelocs,
	}, nil
}

func (a *assembler) getOrCreateSym(name string) *symEntry {
	if sym, ok := a.symbols[name]; ok {
		return sym
	}

	sym := &symEntry{
		name:     name,
		section:  elf64.SectionUndef,
		offset:   0,
		size:     0,
		defined:  false,
		global:   false,
		weak:     false,
		isFunc:   false,
		isConst:  false,
		constVal: 0,
		sizeExpr: nil,
		sizeSec:  elf64.SectionUndef,
		sizeDot:  0,
		sizeStmt: 0,
		defLine:  0,
	}
	a.symbols[name] = sym
	a.symOrder = append(a.symOrder, name)

	return sym
}

func (a *assembler) curOffset() uint64 {
	switch a.curSec {
	case secStateText:
		return uint64(len(a.text))
	case secStateRodata:
		return uint64(len(a.rodata))
	case secStateData:
		return uint64(len(a.data))
	case secStateBss:
		return a.bssSize
	case secStateIgnore:
		return 0
	default:
		return 0
	}
}

func (a *assembler) evalCtxFor(sec elf64.SectionKind, dot uint64, stmtIdx int) evalContext {
	return evalContext{
		filename:       a.filename,
		section:        sec,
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
		section: sym.section,
		offset:  sym.offset,
		isConst: sym.isConst,
		constV:  sym.constVal,
		defined: sym.defined,
	}, true
}

func (a *assembler) lookupNumLabelLoc(
	num int64,
	forward bool,
	sec elf64.SectionKind,
	stmtIdx int,
) (symLocation, bool) {
	if forward {
		for _, lbl := range a.numLabels {
			if lbl.num == num && lbl.section == sec && lbl.stmtIdx > stmtIdx {
				return symLocation{
					section: lbl.section, offset: lbl.offset, isConst: false, constV: 0, defined: true,
				}, true
			}
		}

		return emptySymLocation(), false
	}

	for _, lbl := range slices.Backward(a.numLabels) {
		if lbl.num == num && lbl.section == sec && lbl.stmtIdx < stmtIdx {
			return symLocation{
				section: lbl.section, offset: lbl.offset, isConst: false, constV: 0, defined: true,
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
		if a.curSec == secStateIgnore {
			return nil
		}

		a.numLabels = append(a.numLabels, numLabelDef{
			num:     stmt.numLabel,
			section: a.curSec.toELF(),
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
	if a.curSec == secStateIgnore {
		return asmErr(ErrDirective, a.filename, line, "cannot define label %q in ignored section", name)
	}

	sym := a.getOrCreateSym(name)
	if sym.defined {
		return asmErr(ErrDuplicateSymbol, a.filename, line, "duplicate label %q", name)
	}

	sym.section = a.curSec.toELF()
	sym.offset = a.curOffset()
	sym.defined = true
	sym.defLine = line

	return nil
}

func (a *assembler) processDirective(stmtIdx int, dir directiveStmt, line int) error {
	if sec, ok := lookupSimpleSectionDir(dir.name); ok {
		a.curSec = sec

		return nil
	}

	handlers := map[string]func(int, directiveStmt, int) error{
		dirSection: func(_ int, d directiveStmt, ln int) error { return a.selectNamedSection(d, ln) },
		".globl":   func(_ int, d directiveStmt, _ int) error { return a.markBinding(d.idents, true, false) },
		".global":  func(_ int, d directiveStmt, _ int) error { return a.markBinding(d.idents, true, false) },
		".local":   func(_ int, d directiveStmt, _ int) error { return a.markBinding(d.idents, false, false) },
		".weak":    func(_ int, d directiveStmt, _ int) error { return a.markBinding(d.idents, false, true) },
		dirType:    func(_ int, d directiveStmt, ln int) error { return a.processTypeDirective(d, ln) },
		".size":    func(idx int, d directiveStmt, _ int) error { return a.processSizeDirective(idx, d) },
		dirEqu:     a.processEquDirective,
		dirSet:     a.processEquDirective,
	}

	if handler, ok := handlers[dir.name]; ok {
		return handler(stmtIdx, dir, line)
	}

	return a.processDataOrAlignDirective(stmtIdx, dir, line)
}

func lookupSimpleSectionDir(name string) (sectionState, bool) {
	sections := map[string]sectionState{
		dirText:   secStateText,
		dirRodata: secStateRodata,
		dirData:   secStateData,
		dirBss:    secStateBss,
	}

	sec, ok := sections[name]

	return sec, ok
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

func (a *assembler) selectNamedSection(dir directiveStmt, line int) error {
	if len(dir.idents) == 0 {
		return asmErr(ErrDirective, a.filename, line, "missing section name")
	}

	secName := dir.idents[0]
	flags := ""

	if len(dir.strs) > 0 {
		flags = dir.strs[0]
	}

	sec, ok := classifyNamedSection(secName, flags)
	if !ok {
		return asmErr(ErrDirective, a.filename, line, "unsupported section %q", secName)
	}

	a.curSec = sec

	return nil
}

func classifyNamedSection(secName, flags string) (sectionState, bool) {
	if isIgnoredSectionName(secName) {
		return secStateIgnore, true
	}

	if hasSectionPrefix(secName, dirText) || strings.Contains(flags, "x") {
		return secStateText, true
	}

	if hasSectionPrefix(secName, dirBss) {
		return secStateBss, true
	}

	if hasSectionPrefix(secName, dirData) || strings.Contains(flags, "w") {
		return secStateData, true
	}

	if hasSectionPrefix(secName, dirRodata) {
		return secStateRodata, true
	}

	return secStateIgnore, false
}

func isIgnoredSectionName(secName string) bool {
	return secName == ".note.GNU-stack" || strings.HasPrefix(secName, ".note.") || secName == ".eh_frame"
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
	case "object", "notype":
		sym.isFunc = false
	default:
		return asmErr(ErrDirective, a.filename, line, "unsupported .type attribute %q", dir.idents[1])
	}

	return nil
}

func (a *assembler) processSizeDirective(stmtIdx int, dir directiveStmt) error {
	sym := a.getOrCreateSym(dir.idents[0])
	sym.sizeExpr = dir.exprs[0]
	sym.sizeSec = a.curSec.toELF()
	sym.sizeDot = a.curOffset()
	sym.sizeStmt = stmtIdx

	return nil
}

func (a *assembler) processEquDirective(stmtIdx int, dir directiveStmt, line int) error {
	ctx := a.evalCtxFor(a.curSec.toELF(), a.curOffset(), stmtIdx)

	res, err := evalExpr(dir.exprs[0], ctx)
	if err != nil {
		return err
	}

	if !res.isConst() {
		return asmErr(ErrDirective, a.filename, line, "%s expression must be constant", dir.name)
	}

	sym := a.getOrCreateSym(dir.idents[0])
	sym.isConst = true
	sym.constVal = res.val

	return nil
}

func (a *assembler) processDataOrAlignDirective(stmtIdx int, dir directiveStmt, line int) error {
	if width, ok := lookupIntDataWidth(dir.name); ok {
		return a.emitIntData(stmtIdx, dir.exprs, width, line)
	}

	handlers := map[string]func(int, directiveStmt, int) error{
		".align":   func(idx int, d directiveStmt, ln int) error { return a.processAlign(idx, d, false, ln) },
		".balign":  func(idx int, d directiveStmt, ln int) error { return a.processAlign(idx, d, false, ln) },
		".p2align": func(idx int, d directiveStmt, ln int) error { return a.processAlign(idx, d, true, ln) },
		".zero":    a.processZeroSpace,
		".space":   a.processZeroSpace,
		".skip":    a.processZeroSpace,
		".ascii":   func(_ int, d directiveStmt, ln int) error { return a.emitStrings(d.strs, false, ln) },
		".asciz":   func(_ int, d directiveStmt, ln int) error { return a.emitStrings(d.strs, true, ln) },
		".string":  func(_ int, d directiveStmt, ln int) error { return a.emitStrings(d.strs, true, ln) },
	}

	if handler, ok := handlers[dir.name]; ok {
		return handler(stmtIdx, dir, line)
	}

	return asmErr(ErrDirective, a.filename, line, "unsupported directive %q", dir.name)
}

func lookupIntDataWidth(name string) (uint8, bool) {
	widths := map[string]uint8{
		".byte":  size8,
		".short": size16, ".word": size16, ".2byte": size16,
		".long": size32, ".int": size32, ".4byte": size32,
		".quad": size64, ".8byte": size64,
	}

	width, ok := widths[name]

	return width, ok
}

func (a *assembler) processAlign(stmtIdx int, dir directiveStmt, powerOfTwo bool, line int) error {
	ctx := a.evalCtxFor(a.curSec.toELF(), a.curOffset(), stmtIdx)

	align, err := a.evalAlignValue(dir.exprs[0], ctx, powerOfTwo, line)
	if err != nil || align <= 1 {
		return err
	}

	fill := byte(alignFillZero)
	if a.curSec == secStateText {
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
	ctx := a.evalCtxFor(a.curSec.toELF(), a.curOffset(), stmtIdx)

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
	if a.curSec == secStateBss || a.curSec == secStateIgnore {
		return asmErr(ErrDirective, a.filename, line, "cannot emit string data in .bss or ignored section")
	}

	for _, str := range strs {
		a.appendSectionBytes([]byte(str))

		if nullTerm {
			a.appendSectionBytes([]byte{0})
		}
	}

	return nil
}

func (a *assembler) emitIntData(stmtIdx int, exprs []*exprNode, width uint8, line int) error {
	if a.curSec == secStateIgnore {
		return asmErr(ErrDirective, a.filename, line, "cannot emit data in ignored section")
	}

	for _, expr := range exprs {
		if a.curSec == secStateBss {
			ctx := a.evalCtxFor(elf64.SectionBss, a.bssSize, stmtIdx)

			res, err := evalExpr(expr, ctx)
			if err != nil || !res.isConst() || res.val != 0 {
				return asmErr(ErrDirective, a.filename, line, "non-zero data is not allowed in .bss")
			}

			a.bssSize += uint64(width)

			continue
		}

		off := a.curOffset()
		a.appendSectionBytes(make([]byte, width))
		a.patches = append(a.patches, pendingPatch{
			section:   a.curSec.toELF(),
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
	if a.curSec != secStateText {
		return asmErr(ErrDirective, a.filename, line, "instructions can only be emitted in .text section")
	}

	instStart := uint64(len(a.text))
	constCtx := a.evalCtxFor(elf64.SectionText, instStart, stmtIdx)

	encoded, err := encodeInstruction(a.filename, line, inst, constCtx)
	if err != nil {
		return err
	}

	a.text = append(a.text, encoded.bytes...)

	for _, fix := range encoded.fixups {
		a.patches = append(a.patches, pendingPatch{
			section:   elf64.SectionText,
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

	if a.curSec == secStateBss {
		if fill != 0 {
			return asmErr(ErrDirective, a.filename, line, "non-zero fill byte is not allowed in .bss")
		}

		a.bssSize += count

		return nil
	}

	if a.curSec == secStateIgnore {
		return nil
	}

	buf := make([]byte, count)
	if fill != 0 {
		for idx := range buf {
			buf[idx] = fill
		}
	}

	a.appendSectionBytes(buf)

	return nil
}

func (a *assembler) appendSectionBytes(raw []byte) {
	switch a.curSec {
	case secStateText:
		a.text = append(a.text, raw...)
	case secStateRodata:
		a.rodata = append(a.rodata, raw...)
	case secStateData:
		a.data = append(a.data, raw...)
	case secStateBss, secStateIgnore:
	}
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
	ctx := a.evalCtxFor(patch.section, patch.offset, patch.stmtIdx)

	res, err := evalExpr(patch.expr, ctx)
	if err != nil {
		return err
	}

	buf := a.sectionBuffer(patch.section)
	if res.isConst() {
		return writeIntLE(buf, patch.offset, patch.dataWidth, res.val, a.filename, patch.line)
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "cannot relocate local anonymous label in data")
	}

	switch patch.dataWidth {
	case size64:
		a.addReloc(patch.section, elf64.Reloc{
			Offset: patch.offset, Symbol: res.sym, Type: elf64.RelocType64, Addend: res.val,
		})
	case size32:
		relType := elf64.RelocType32
		if res.val < 0 {
			relType = elf64.RelocType32S
		}

		a.addReloc(patch.section, elf64.Reloc{
			Offset: patch.offset, Symbol: res.sym, Type: relType, Addend: res.val,
		})
	default:
		return asmErr(
			ErrRelocation, a.filename, patch.line, "symbol relocation unsupported for %d-byte data", patch.dataWidth,
		)
	}

	return nil
}

func (a *assembler) resolveInstPatch(patch pendingPatch) error {
	ctx := a.evalCtxFor(patch.section, patch.instStart, patch.stmtIdx)

	res, err := evalExpr(patch.expr, ctx)
	if err != nil {
		return err
	}

	switch patch.kind {
	case fixupBranchRel32, fixupCallPLT32:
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
		return writeSigned32Patch(a.text, patch.offset, res.val, a.filename, patch.line)
	}

	canDirectPatch := res.symDefined && res.symSec == patch.section && !a.isWeakSymbol(res.sym)
	if canDirectPatch {
		disp := uint64ToInt64(res.symOffset-patch.endOffset) + res.val

		return writeSigned32Patch(a.text, patch.offset, disp, a.filename, patch.line)
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "unresolved anonymous branch target")
	}

	pcAdjust := uint64ToInt64(patch.endOffset - patch.offset)
	a.addReloc(patch.section, elf64.Reloc{
		Offset: patch.offset,
		Symbol: res.sym,
		Type:   elf64.RelocTypePLT32,
		Addend: res.val - pcAdjust,
	})

	return nil
}

func (a *assembler) resolveRIPRel(patch pendingPatch, res evalResult) error {
	if res.isConst() {
		return writeSigned32Patch(a.text, patch.offset, res.val, a.filename, patch.line)
	}

	if res.symDefined && res.symSec == patch.section && !a.isWeakSymbol(res.sym) {
		disp := uint64ToInt64(res.symOffset-patch.endOffset) + res.val

		return writeSigned32Patch(a.text, patch.offset, disp, a.filename, patch.line)
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "cannot relocate anonymous RIP-relative symbol across sections")
	}

	pcAdjust := uint64ToInt64(patch.endOffset - patch.offset)
	a.addReloc(patch.section, elf64.Reloc{
		Offset: patch.offset,
		Symbol: res.sym,
		Type:   elf64.RelocTypePC32,
		Addend: res.val - pcAdjust,
	})

	return nil
}

func (a *assembler) resolveImmPatch(patch pendingPatch, res evalResult, width uint8, relType uint32) error {
	if res.isConst() {
		return writeIntLE(a.text, patch.offset, width, res.val, a.filename, patch.line)
	}

	if res.sym == numLabelSymName || res.sym == "." {
		return asmErr(ErrRelocation, a.filename, patch.line, "cannot relocate anonymous label in immediate operand")
	}

	a.addReloc(patch.section, elf64.Reloc{
		Offset: patch.offset,
		Symbol: res.sym,
		Type:   relType,
		Addend: res.val,
	})

	return nil
}

func (a *assembler) isWeakSymbol(name string) bool {
	sym, ok := a.symbols[name]

	return ok && sym.weak
}

func (a *assembler) sectionBuffer(sec elf64.SectionKind) []byte {
	switch sec {
	case elf64.SectionText:
		return a.text
	case elf64.SectionRodata:
		return a.rodata
	case elf64.SectionData:
		return a.data
	case elf64.SectionBss, elf64.SectionUndef:
		return nil
	default:
		return nil
	}
}

func (a *assembler) addReloc(sec elf64.SectionKind, rel elf64.Reloc) {
	switch sec {
	case elf64.SectionText:
		a.textRelocs = append(a.textRelocs, rel)
	case elf64.SectionRodata:
		a.rodataRelocs = append(a.rodataRelocs, rel)
	case elf64.SectionData:
		a.dataRelocs = append(a.dataRelocs, rel)
	case elf64.SectionBss, elf64.SectionUndef:
	}
}

func (a *assembler) buildELFSymbols() ([]elf64.Symbol, error) {
	result := make([]elf64.Symbol, 0, len(a.symOrder))

	for _, name := range a.symOrder {
		sym := a.symbols[name]
		if sym.isConst || !sym.defined {
			continue
		}

		size := sym.size

		if sym.sizeExpr != nil {
			ctx := a.evalCtxFor(sym.sizeSec, sym.sizeDot, sym.sizeStmt)

			res, err := evalExpr(sym.sizeExpr, ctx)
			if err != nil {
				return nil, err
			}

			if !res.isConst() || res.val < 0 {
				return nil, asmErr(
					ErrDirective, a.filename, sym.sizeExpr.line,
					".size for %q must evaluate to non-negative constant", name,
				)
			}

			size = uint64(res.val)
		}

		result = append(result, elf64.Symbol{
			Name:    sym.name,
			Section: sym.section,
			Offset:  sym.offset,
			Size:    size,
			Global:  sym.global,
			Weak:    sym.weak,
			IsFunc:  sym.isFunc,
		})
	}

	return result, nil
}

func writeSigned32Patch(buf []byte, off uint64, val int64, filename string, line int) error {
	if val < math.MinInt32 || val > math.MaxInt32 {
		return asmErr(ErrRelocation, filename, line, "32-bit displacement %d out of range", val)
	}

	binary.LittleEndian.PutUint32(buf[off:off+uint64(size32)], int64ToU32(val))

	return nil
}

func writeIntLE(buf []byte, off uint64, width uint8, val int64, filename string, line int) error {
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
	default:
		return asmErr(ErrEncode, filename, line, "invalid integer data width %d", width)
	}

	return nil
}
