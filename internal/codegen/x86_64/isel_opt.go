package x86_64

import (
	"cmp"
	"fmt"
	"math"
	"slices"

	"github.com/temzunari/temzunari/internal/ir"
)

const (
	switchMinTableCases  = 4
	switchMaxTableRange  = 256
	switchTableDensity   = 4
	maxShiftImm64        = 63
	maxShiftImm32        = 31
)

type scaledIndexInfo struct {
	index ir.ValueID
	scale uint8
}

type addrFoldInfo struct {
	base     ir.ValueID
	index    ir.ValueID
	hasIndex bool
	scale    uint8
	disp     int64
}

func (sel *funcSelector) initSelectionHints(rpoOrder []ir.BlockID) {
	sel.constInt = make(map[ir.ValueID]int64)
	sel.scaledIdx = make(map[ir.ValueID]scaledIndexInfo)
	sel.addrFold = make(map[ir.ValueID]addrFoldInfo)
	sel.useCount = make([]int, len(sel.irFn.Values))
	sel.defInst = make([]ir.InstID, len(sel.irFn.Values))

	for idx := range sel.defInst {
		sel.defInst[idx] = ir.NoInstID
	}

	for _, irBB := range rpoOrder {
		blk := &sel.irFn.Blocks[irBB]
		for _, instID := range blk.Insts {
			inst := &sel.irFn.Insts[instID]
			sel.recordInstHint(instID, inst)
			countInstValUses(inst, sel.useCount)
		}

		if blk.Term != ir.NoInstID {
			countInstValUses(&sel.irFn.Insts[blk.Term], sel.useCount)
		}
	}
}

func (sel *funcSelector) recordInstHint(instID ir.InstID, inst *ir.Inst) {
	if inst.Result != ir.NoValueID {
		sel.defInst[inst.Result] = instID
	}

	if inst.Result == ir.NoValueID {
		return
	}

	if inst.Op == ir.OpConstInt {
		sel.constInt[inst.Result] = bitsToSigned64(inst.ImmInt)

		return
	}

	if sel.recordScaledIndexHint(inst) {
		return
	}

	if inst.Op == ir.OpAdd && len(inst.Args) == 2 {
		sel.recordAddFoldHint(inst)
	}
}

func (sel *funcSelector) recordScaledIndexHint(inst *ir.Inst) bool {
	if len(inst.Args) != 2 || (inst.Type != ir.TypeI64 && inst.Type != ir.TypePtr) {
		return false
	}

	if inst.Op == ir.OpShl {
		return sel.recordShlScaleHint(inst)
	}

	if inst.Op == ir.OpMul {
		return sel.recordMulScaleHint(inst)
	}

	return false
}

func (sel *funcSelector) recordShlScaleHint(inst *ir.Inst) bool {
	const maxSIBShift = 3

	shift, ok := sel.constInt[inst.Args[1]]
	if !ok || shift < 0 || shift > maxSIBShift {
		return false
	}

	sel.scaledIdx[inst.Result] = scaledIndexInfo{index: inst.Args[0], scale: 1 << uint(shift)}

	return true
}

func (sel *funcSelector) recordMulScaleHint(inst *ir.Inst) bool {
	if scale, ok := sibScaleFromConst(sel.constInt, inst.Args[1]); ok {
		sel.scaledIdx[inst.Result] = scaledIndexInfo{index: inst.Args[0], scale: scale}

		return true
	}

	if scale, ok := sibScaleFromConst(sel.constInt, inst.Args[0]); ok {
		sel.scaledIdx[inst.Result] = scaledIndexInfo{index: inst.Args[1], scale: scale}

		return true
	}

	return false
}

func sibScaleFromConst(constInt map[ir.ValueID]int64, valID ir.ValueID) (uint8, bool) {
	const (
		scale1 int64 = 1
		scale2 int64 = 2
		scale4 int64 = 4
		scale8 int64 = 8
	)

	val, ok := constInt[valID]
	if !ok {
		return 0, false
	}

	switch val {
	case scale1:
		return uint8(scale1), true
	case scale2:
		return uint8(scale2), true
	case scale4:
		return uint8(scale4), true
	case scale8:
		return uint8(scale8), true
	default:
		return 0, false
	}
}

func (sel *funcSelector) recordAddFoldHint(inst *ir.Inst) {
	lhs, rhs := inst.Args[0], inst.Args[1]
	lhsTyp := sel.irFn.Values[lhs].Type
	rhsTyp := sel.irFn.Values[rhs].Type

	// Handle `ptr + const` or `const + ptr` (combining with an existing addrFold if present).
	if off, ok := sel.constInt[rhs]; ok && lhsTyp == ir.TypePtr {
		sel.recordPtrConstFold(inst.Result, lhs, off)

		return
	}

	if off, ok := sel.constInt[lhs]; ok && rhsTyp == ir.TypePtr {
		sel.recordPtrConstFold(inst.Result, rhs, off)

		return
	}

	// Handle `ptr + scaledIndex` or `ptr + i64` for SIB `[base + index*scale + disp]` folding.
	if lhsTyp == ir.TypePtr && rhsTyp == ir.TypeI64 {
		sel.recordPtrIndexFold(inst.Result, lhs, rhs)

		return
	}

	if rhsTyp == ir.TypePtr && lhsTyp == ir.TypeI64 {
		sel.recordPtrIndexFold(inst.Result, rhs, lhs)
	}
}

func (sel *funcSelector) recordPtrConstFold(res, ptrVal ir.ValueID, off int64) {
	if prev, ok := sel.addrFold[ptrVal]; ok {
		total := prev.disp + off
		if total >= math.MinInt32 && total <= math.MaxInt32 {
			prev.disp = total
			sel.addrFold[res] = prev

			return
		}
	}

	sel.addrFold[res] = addrFoldInfo{base: ptrVal, index: 0, hasIndex: false, scale: 0, disp: off}
}

func (sel *funcSelector) recordPtrIndexFold(res, ptrVal, idxVal ir.ValueID) {
	indexID := idxVal
	scale := uint8(1)

	if scaled, ok := sel.scaledIdx[idxVal]; ok {
		indexID = scaled.index
		scale = scaled.scale
	}

	if prev, ok := sel.addrFold[ptrVal]; ok && !prev.hasIndex {
		sel.addrFold[res] = addrFoldInfo{
			base:     prev.base,
			index:    indexID,
			hasIndex: true,
			scale:    scale,
			disp:     prev.disp,
		}

		return
	}

	sel.addrFold[res] = addrFoldInfo{
		base:     ptrVal,
		index:    indexID,
		hasIndex: true,
		scale:    scale,
		disp:     0,
	}
}

func countInstValUses(inst *ir.Inst, counts []int) {
	for _, list := range [3][]ir.ValueID{inst.Args, inst.TargetArgs, inst.ElseArgs} {
		for _, val := range list {
			if int(val) < len(counts) {
				counts[val]++
			}
		}
	}
}

func (sel *funcSelector) resolveFoldedAddr(ptrVal ir.ValueID, immOff uint64) (Reg, Reg, uint8, int32, error) {
	rawDisp, err := checkedDisp32(immOff)
	if err != nil {
		return NoReg(), NoReg(), 0, 0, err
	}

	if fold, ok := sel.addrFold[ptrVal]; ok {
		total := fold.disp + int64(rawDisp)
		if total >= math.MinInt32 && total <= math.MaxInt32 {
			idxReg := NoReg()
			if fold.hasIndex {
				idxReg = VRegOf(sel.vregOf[fold.index])
			}

			return VRegOf(sel.vregOf[fold.base]), idxReg, fold.scale, int32(total), nil
		}
	}

	return VRegOf(sel.vregOf[ptrVal]), NoReg(), 0, rawDisp, nil
}

func fitsAluImm(size OpSize, imm int64) bool {
	switch size {
	case Size8:
		return imm >= math.MinInt8 && imm <= math.MaxUint8
	case Size16:
		return imm >= math.MinInt16 && imm <= math.MaxUint16
	case Size32, Size64:
		return imm >= math.MinInt32 && imm <= math.MaxInt32
	case Size128:
		return false
	default:
		return false
	}
}

func (sel *funcSelector) trySelectArithImm(machBB int, inst *ir.Inst, size OpSize) bool {
	type riEntry struct {
		op          MachOp
		commutative bool
		valid       bool
	}

	riOps := [...]riEntry{
		ir.OpAdd: {op: MOpAddRI, commutative: true, valid: true},
		ir.OpSub: {op: MOpSubRI, commutative: false, valid: true},
		ir.OpAnd: {op: MOpAndRI, commutative: true, valid: true},
		ir.OpOr:  {op: MOpOrRI, commutative: true, valid: true},
		ir.OpXor: {op: MOpXorRI, commutative: true, valid: true},
	}

	if int(inst.Op) >= len(riOps) || !riOps[inst.Op].valid {
		return false
	}

	entry := riOps[inst.Op]
	dst := VRegOf(sel.vregOf[inst.Result])
	lhsID, rhsID := inst.Args[0], inst.Args[1]

	if imm, ok := sel.constInt[rhsID]; ok && fitsAluImm(size, imm) {
		sel.appendInst(machBB, makeMovRR64(dst, VRegOf(sel.vregOf[lhsID])))
		sel.appendInst(machBB, makeOpRI(entry.op, size, dst, imm))

		return true
	}

	if entry.commutative {
		if imm, ok := sel.constInt[lhsID]; ok && fitsAluImm(size, imm) {
			sel.appendInst(machBB, makeMovRR64(dst, VRegOf(sel.vregOf[rhsID])))
			sel.appendInst(machBB, makeOpRI(entry.op, size, dst, imm))

			return true
		}
	}

	return false
}

func (sel *funcSelector) trySelectCheckedArithImm(machBB int, inst *ir.Inst, size OpSize) bool {
	type checkedRIEntry struct {
		op          MachOp
		commutative bool
		valid       bool
	}

	riOps := [...]checkedRIEntry{
		ir.OpCheckedAdd: {op: MOpAddRI, commutative: true, valid: true},
		ir.OpCheckedSub: {op: MOpSubRI, commutative: false, valid: true},
	}

	if int(inst.Op) >= len(riOps) || !riOps[inst.Op].valid {
		return false
	}

	entry := riOps[inst.Op]
	dst := VRegOf(sel.vregOf[inst.Result])
	lhsID, rhsID := inst.Args[0], inst.Args[1]

	if imm, ok := sel.constInt[rhsID]; ok && fitsAluImm(size, imm) {
		sel.appendInst(machBB, makeMovRR64(dst, VRegOf(sel.vregOf[lhsID])))
		sel.appendInst(machBB, makeOpRI(entry.op, size, dst, imm))

		return true
	}

	if entry.commutative {
		if imm, ok := sel.constInt[lhsID]; ok && fitsAluImm(size, imm) {
			sel.appendInst(machBB, makeMovRR64(dst, VRegOf(sel.vregOf[rhsID])))
			sel.appendInst(machBB, makeOpRI(entry.op, size, dst, imm))

			return true
		}
	}

	return false
}

func (sel *funcSelector) trySelectShiftImm(machBB int, inst *ir.Inst, size OpSize) bool {
	imm, ok := sel.constInt[inst.Args[1]]
	if !ok {
		return false
	}

	mask := int64(maxShiftImm32)
	if size == Size64 {
		mask = maxShiftImm64
	}

	shiftAmt := imm & mask
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])

	machOp := MOpShlRI

	if inst.Op == ir.OpLShr {
		machOp = MOpShrRI
	}

	if inst.Op == ir.OpAShr {
		machOp = MOpSarRI
	}

	sel.appendInst(machBB, makeMovRR64(dst, lhs))
	sel.appendInst(machBB, makeOpRI(machOp, size, dst, shiftAmt))

	return true
}

func (sel *funcSelector) emitICmpCompare(machBB int, cmpInst *ir.Inst) CondCode {
	size := irTypeToOpSize(sel.irFn.Values[cmpInst.Args[0]].Type)
	lhs := VRegOf(sel.vregOf[cmpInst.Args[0]])

	if imm, ok := sel.constInt[cmpInst.Args[1]]; ok && fitsAluImm(size, imm) {
		sel.appendInst(machBB, makeOpRI(MOpCmpRI, size, lhs, imm))

		return cmpPredToCC(cmpInst.CmpPred)
	}

	rhs := VRegOf(sel.vregOf[cmpInst.Args[1]])
	sel.appendInst(machBB, makeOpRR(MOpCmpRR, size, lhs, rhs))

	return cmpPredToCC(cmpInst.CmpPred)
}

func (sel *funcSelector) canFuseICmpBranch(block *ir.Block) (*ir.Inst, bool) {
	if block.Term == ir.NoInstID || len(block.Insts) == 0 {
		return nil, false
	}

	term := &sel.irFn.Insts[block.Term]
	if term.Op != ir.OpBranch {
		return nil, false
	}

	lastInst := &sel.irFn.Insts[block.Insts[len(block.Insts)-1]]
	if lastInst.Op != ir.OpICmp || lastInst.Result != term.Args[0] {
		return nil, false
	}

	if int(lastInst.Result) >= len(sel.useCount) || sel.useCount[lastInst.Result] != 1 {
		return nil, false
	}

	return lastInst, true
}

func (sel *funcSelector) selectFusedICmpBranch(machBB int, cmpInst, term *ir.Inst) {
	condCode := sel.emitICmpCompare(machBB, cmpInst)
	trueTarget := sel.resolveEdgeTarget(term.Target, term.TargetArgs)
	falseTarget := sel.resolveEdgeTarget(term.ElseTarget, term.ElseArgs)

	sel.appendInst(machBB, makeJcc(condCode, trueTarget))
	sel.appendInst(machBB, makeJmp(falseTarget))
	sel.addSucc(machBB, trueTarget)
	sel.addSucc(machBB, falseTarget)
}

func (sel *funcSelector) canEmitTailCall(block *ir.Block) (*ir.Inst, bool) {
	if block.Term == ir.NoInstID || len(block.Insts) == 0 {
		return nil, false
	}

	term := &sel.irFn.Insts[block.Term]
	if term.Op != ir.OpReturn {
		return nil, false
	}

	lastInst := &sel.irFn.Insts[block.Insts[len(block.Insts)-1]]
	if lastInst.Op != ir.OpCall || !lastInst.IsTailCall || int(lastInst.Callee) >= len(sel.irMod.Funcs) {
		return nil, false
	}

	plan := sel.classifyCallArgs(lastInst.Args, lastInst.CallArgABI)
	if len(plan.stackArgs) > 0 {
		return nil, false
	}

	return lastInst, true
}

func (sel *funcSelector) selectTailCall(machBB int, inst *ir.Inst) error {
	sym := sel.irMod.Funcs[inst.Callee].LinkName
	plan := sel.classifyCallArgs(inst.Args, inst.CallArgABI)

	if len(plan.xmmCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(plan.xmmCopies))
	}

	if len(plan.gprCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(plan.gprCopies))
	}

	sel.emitVariadicVectorCount(machBB, false, inst, &plan)

	tailInst := baseMachInst(MOpTailCallSym, Size64)
	tailInst.Sym = sym
	tailInst.CallArgs = plan.usedIntArg
	sel.appendInst(machBB, tailInst)

	return nil
}

func (sel *funcSelector) selectVLoad128(machBB int, inst *ir.Inst) error {
	base, index, scale, disp, err := sel.resolveFoldedAddr(inst.Args[0], inst.ImmInt)
	if err != nil {
		return err
	}

	loadInst := baseMachInst(MOpMovXMMLoad, Size128)
	loadInst.Dst = VRegOf(sel.vregOf[inst.Result])
	loadInst.Src = base
	loadInst.Index = index
	loadInst.Scale = scale
	loadInst.Disp = disp
	sel.appendInst(machBB, loadInst)

	return nil
}

func (sel *funcSelector) selectVStore128(machBB int, inst *ir.Inst) error {
	base, index, scale, disp, err := sel.resolveFoldedAddr(inst.Args[0], inst.ImmInt)
	if err != nil {
		return err
	}

	storeInst := baseMachInst(MOpMovXMMStore, Size128)
	storeInst.Dst = base
	storeInst.Src = VRegOf(sel.vregOf[inst.Args[1]])
	storeInst.Index = index
	storeInst.Scale = scale
	storeInst.Disp = disp
	sel.appendInst(machBB, storeInst)

	return nil
}

func (sel *funcSelector) selectVBinOp(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])

	sseKind, ok := mapVectorBinKind(inst.Op)
	if !ok {
		return fmt.Errorf("%w: unexpected vector bin op %s", ErrUnsupportedIR, inst.Op.String())
	}

	copyInst := baseMachInst(MOpMovXMMRR, Size128)
	copyInst.Dst = dst
	copyInst.Src = lhs
	sel.appendInst(machBB, copyInst)

	binInst := baseMachInst(MOpSSEBin, Size128)
	binInst.Dst = dst
	binInst.Src = rhs
	binInst.Imm = sseKind
	sel.appendInst(machBB, binInst)

	return nil
}

func mapVectorBinKind(irOp ir.Op) (int64, bool) {
	if irOp == ir.OpVAddI32 {
		return sseBinVAddI32, true
	}

	if irOp == ir.OpVSubI32 {
		return sseBinVSubI32, true
	}

	if irOp == ir.OpVAddF64 {
		return sseBinVAddF64, true
	}

	if irOp == ir.OpVMulF64 {
		return sseBinVMulF64, true
	}

	return 0, false
}

func (sel *funcSelector) selectVSplat(machBB int, inst *ir.Inst) error {
	machOp := MOpVSplatF64
	size := Size64

	if inst.Op == ir.OpVSplatI32 {
		machOp = MOpVSplatI32
		size = Size32
	}

	splatInst := baseMachInst(machOp, size)
	splatInst.Dst = VRegOf(sel.vregOf[inst.Result])
	splatInst.Src = VRegOf(sel.vregOf[inst.Args[0]])
	sel.appendInst(machBB, splatInst)

	return nil
}

func (sel *funcSelector) selectVExtractLane(machBB int, inst *ir.Inst) error {
	extInst := baseMachInst(MOpVExtractLane, irTypeToOpSize(inst.Type))
	extInst.Dst = VRegOf(sel.vregOf[inst.Result])
	extInst.Src = VRegOf(sel.vregOf[inst.Args[0]])
	extInst.Imm = bitsToSigned64(inst.ImmInt)
	sel.appendInst(machBB, extInst)

	return nil
}

// trySelectHardwareIntrinsic lowers recognized compiler math/bit intrinsic runtime calls
// directly to single x86-64 hardware instructions (`sqrtss`/`sqrtsd`, `lzcnt`, `tzcnt`, `popcnt`, `bswap`).
func (sel *funcSelector) trySelectHardwareIntrinsic(machBB int, inst *ir.Inst) bool {
	if inst.Result == ir.NoValueID || len(inst.Args) != 1 {
		return false
	}

	spec, ok := lookupHardwareIntrinsic(inst.RuntimeSym)
	if !ok {
		return false
	}

	dst := VRegOf(sel.vregOf[inst.Result])
	src := VRegOf(sel.vregOf[inst.Args[0]])

	if spec.inPlace {
		sel.appendInst(machBB, makeMovRR64(dst, src))
		sel.appendInst(machBB, makeOpR(spec.op, spec.size, dst))

		return true
	}

	sel.appendInst(machBB, makeOpRR(spec.op, spec.size, dst, src))

	return true
}

type hwIntrinsicSpec struct {
	op      MachOp
	size    OpSize
	inPlace bool
}

func lookupHardwareIntrinsic(sym string) (hwIntrinsicSpec, bool) {
	if spec, ok := lookupMathBitIntrinsic(sym); ok {
		return spec, true
	}

	return lookupBSwapIntrinsic(sym)
}

func lookupMathBitIntrinsic(sym string) (hwIntrinsicSpec, bool) {
	switch sym {
	case "__tmznr_sqrt_f32":
		return hwIntrinsicSpec{op: MOpSqrtF, size: Size32, inPlace: false}, true
	case "__tmznr_sqrt_f64":
		return hwIntrinsicSpec{op: MOpSqrtF, size: Size64, inPlace: false}, true
	case "__tmznr_clz_u32":
		return hwIntrinsicSpec{op: MOpLZCnt, size: Size32, inPlace: false}, true
	case "__tmznr_clz_u64":
		return hwIntrinsicSpec{op: MOpLZCnt, size: Size64, inPlace: false}, true
	case "__tmznr_ctz_u32":
		return hwIntrinsicSpec{op: MOpTZCnt, size: Size32, inPlace: false}, true
	case "__tmznr_ctz_u64":
		return hwIntrinsicSpec{op: MOpTZCnt, size: Size64, inPlace: false}, true
	case "__tmznr_popcnt_u32":
		return hwIntrinsicSpec{op: MOpPopCnt, size: Size32, inPlace: false}, true
	case "__tmznr_popcnt_u64":
		return hwIntrinsicSpec{op: MOpPopCnt, size: Size64, inPlace: false}, true
	default:
		return hwIntrinsicSpec{op: MOpMovRR, size: Size64, inPlace: false}, false
	}
}

func lookupBSwapIntrinsic(sym string) (hwIntrinsicSpec, bool) {
	switch sym {
	case "__tmznr_bswap_u16":
		return hwIntrinsicSpec{op: MOpBSwap, size: Size16, inPlace: true}, true
	case "__tmznr_bswap_u32":
		return hwIntrinsicSpec{op: MOpBSwap, size: Size32, inPlace: true}, true
	case "__tmznr_bswap_u64":
		return hwIntrinsicSpec{op: MOpBSwap, size: Size64, inPlace: true}, true
	default:
		return hwIntrinsicSpec{op: MOpMovRR, size: Size64, inPlace: false}, false
	}
}

func (sel *funcSelector) selectSwitch(machBB int, term *ir.Inst) error {
	defaultIdx := sel.blockMap[term.Target]
	if len(term.SwitchCases) == 0 {
		sel.appendInst(machBB, makeJmp(defaultIdx))
		sel.addSucc(machBB, defaultIdx)

		return nil
	}

	cases := append([]ir.SwitchCase(nil), term.SwitchCases...)
	slices.SortFunc(cases, func(left, right ir.SwitchCase) int {
		return cmp.Compare(left.Value, right.Value)
	})

	scrutVal := term.Args[0]
	scrutType := sel.irFn.Values[scrutVal].Type
	scrutReg := VRegOf(sel.vregOf[scrutVal])

	if sel.trySelectSwitchJumpTable(machBB, scrutReg, scrutType, cases, defaultIdx) {
		return nil
	}

	sel.emitSwitchBinarySearch(machBB, scrutReg, irTypeToOpSize(scrutType), cases, defaultIdx)

	return nil
}

func (sel *funcSelector) trySelectSwitchJumpTable(
	machBB int,
	scrutReg Reg,
	scrutType ir.Type,
	cases []ir.SwitchCase,
	defaultIdx int,
) bool {
	if len(cases) < switchMinTableCases {
		return false
	}

	minVal := cases[0].Value
	maxVal := cases[len(cases)-1].Value
	span := maxVal - minVal

	if span >= switchMaxTableRange || span+1 > uint64(len(cases))*switchTableDensity {
		return false
	}

	rangeSize := int(span) + 1
	targets := make([]int, rangeSize)

	for idx := range targets {
		targets[idx] = defaultIdx
	}

	for _, sc := range cases {
		slot := sc.Value - minVal
		if slot < switchMaxTableRange {
			targets[slot] = sel.blockMap[sc.Target]
		}
	}

	// Zero-extend scrutinee into a fresh 64-bit VReg and normalize by subtracting minVal.
	idxReg := VRegOf(sel.machFn.NewVReg())
	sel.emitZeroExtendTo64(machBB, idxReg, scrutReg, irTypeToOpSize(scrutType))
	sel.emitSubtractMinVal(machBB, idxReg, minVal)

	// Unsigned bounds check: if idx >= rangeSize -> defaultIdx.
	sel.appendInst(machBB, makeOpRI(MOpCmpRI, Size64, idxReg, int64(rangeSize)))
	sel.appendInst(machBB, makeJcc(CCAE, defaultIdx))
	sel.addSucc(machBB, defaultIdx)

	tableIdx := len(sel.machFn.SwitchTables)
	sel.machFn.SwitchTables = append(sel.machFn.SwitchTables, targets)

	tblInst := baseMachInst(MOpSwitchTable, Size64)
	tblInst.Src = idxReg
	tblInst.Imm = int64(tableIdx)
	tblInst.TargetBlock = defaultIdx
	sel.appendInst(machBB, tblInst)

	for _, target := range targets {
		sel.addSucc(machBB, target)
	}

	return true
}

func (sel *funcSelector) emitSubtractMinVal(machBB int, idxReg Reg, minVal uint64) {
	if minVal == 0 {
		return
	}

	if minVal <= math.MaxInt32 {
		sel.appendInst(machBB, makeOpRI(MOpSubRI, Size64, idxReg, int64(minVal)))

		return
	}

	minReg := VRegOf(sel.machFn.NewVReg())
	sel.appendInst(machBB, makeMovRI(minReg, bitsToSigned64(minVal)))
	sel.appendInst(machBB, makeOpRR(MOpSubRR, Size64, idxReg, minReg))
}

func (sel *funcSelector) emitZeroExtendTo64(machBB int, dst, src Reg, size OpSize) {
	switch size {
	case Size8, Size16, Size32:
		sel.appendInst(machBB, makeOpRR(MOpMovZX, size, dst, src))
	case Size64, Size128:
		sel.appendInst(machBB, makeMovRR64(dst, src))
	}
}

func (sel *funcSelector) emitSwitchBinarySearch(
	machBB int,
	scrutReg Reg,
	size OpSize,
	cases []ir.SwitchCase,
	defaultIdx int,
) {
	if len(cases) == 0 {
		sel.appendInst(machBB, makeJmp(defaultIdx))
		sel.addSucc(machBB, defaultIdx)

		return
	}

	const halfDivisor = 2

	mid := len(cases) / halfDivisor
	pivot := cases[mid]
	pivotTarget := sel.blockMap[pivot.Target]

	sel.emitCmpWithU64(machBB, scrutReg, size, pivot.Value)
	sel.appendInst(machBB, makeJcc(CCE, pivotTarget))
	sel.addSucc(machBB, pivotTarget)

	leftCases := cases[:mid]
	rightCases := cases[mid+1:]

	if len(leftCases) == 0 && len(rightCases) == 0 {
		sel.appendInst(machBB, makeJmp(defaultIdx))
		sel.addSucc(machBB, defaultIdx)

		return
	}

	leftBB := defaultIdx
	if len(leftCases) > 0 {
		leftBB = sel.newAuxBlock("sw_lo")
		sel.emitSwitchBinarySearch(leftBB, scrutReg, size, leftCases, defaultIdx)
	}

	rightBB := defaultIdx
	if len(rightCases) > 0 {
		rightBB = sel.newAuxBlock("sw_hi")
		sel.emitSwitchBinarySearch(rightBB, scrutReg, size, rightCases, defaultIdx)
	}

	sel.appendInst(machBB, makeJcc(CCB, leftBB))
	sel.appendInst(machBB, makeJmp(rightBB))
	sel.addSucc(machBB, leftBB)
	sel.addSucc(machBB, rightBB)
}

func (sel *funcSelector) emitCmpWithU64(machBB int, scrutReg Reg, size OpSize, val uint64) {
	signedVal := bitsToSigned64(val)
	if fitsAluImm(size, signedVal) {
		sel.appendInst(machBB, makeOpRI(MOpCmpRI, size, scrutReg, signedVal))

		return
	}

	tmp := VRegOf(sel.machFn.NewVReg())
	sel.appendInst(machBB, makeMovRI(tmp, signedVal))
	sel.appendInst(machBB, makeOpRR(MOpCmpRR, size, scrutReg, tmp))
}

func makeOpRI(machOp MachOp, size OpSize, dst Reg, imm int64) MachInst {
	inst := baseMachInst(machOp, size)
	inst.Dst = dst
	inst.Imm = imm

	return inst
}
