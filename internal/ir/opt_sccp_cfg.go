package ir

import (
	"math"
	"slices"
)

// opt_sccp_cfg.go implements Sparse Conditional Constant Propagation (Wegman & Zadeck, TOPLAS 1991)
// adapted to SSA with Basic Block Arguments, followed by CFG simplification.

const (
	binaryOpArity = 2
	shiftMask64   = 63
	signBit8      = uint64(1) << 7
	signBit16     = uint64(1) << 15
	signBit32     = uint64(1) << 31
	signBit64     = uint64(1) << 63
)

type latKind uint8

const (
	latTop    latKind = iota // unknown / unvisited
	latConst                 // known constant integer
	latBottom                // overdefined / runtime value
)

type latVal struct {
	kind latKind
	val  uint64
}

func latTopVal() latVal {
	return latVal{kind: latTop, val: 0}
}

func latBottomVal() latVal {
	return latVal{kind: latBottom, val: 0}
}

func latConstVal(val uint64) latVal {
	return latVal{kind: latConst, val: val}
}

func (a latVal) meet(other latVal) latVal {
	if a.kind == latTop {
		return other
	}

	if other.kind == latTop {
		return a
	}

	if a.kind == latConst && other.kind == latConst && a.val == other.val {
		return a
	}

	return latBottomVal()
}

type sccpCFGEdge struct {
	from   BlockID
	to     BlockID
	isElse bool
}

type sccpSolver struct {
	irFunc       *Func
	lattice      []latVal
	users        [][]InstID
	blockOfInst  []BlockID
	reachableBlk []bool
	execEdge     map[sccpCFGEdge]bool
	cfgWork      []sccpCFGEdge
	ssaWork      []InstID
}

func newSCCPSolver(irFunc *Func) *sccpSolver {
	solver := &sccpSolver{
		irFunc:       irFunc,
		lattice:      make([]latVal, len(irFunc.Values)),
		users:        make([][]InstID, len(irFunc.Values)),
		blockOfInst:  make([]BlockID, len(irFunc.Insts)),
		reachableBlk: make([]bool, len(irFunc.Blocks)),
		execEdge:     make(map[sccpCFGEdge]bool),
		cfgWork:      nil,
		ssaWork:      nil,
	}

	// Entry block parameters are unknown runtime inputs (Bottom).
	for _, param := range irFunc.Blocks[irFunc.EntryBlock].Params {
		solver.lattice[param] = latBottomVal()
	}

	solver.initDefUse()

	return solver
}

func (solver *sccpSolver) initDefUse() {
	for blockIdx := range solver.irFunc.Blocks {
		blk := &solver.irFunc.Blocks[blockIdx]
		for _, instID := range blk.Insts {
			solver.blockOfInst[instID] = blk.ID
			solver.recordInstUsers(instID, solver.irFunc.Insts[instID].Args)
		}

		if blk.Term != NoInstID {
			solver.blockOfInst[blk.Term] = blk.ID
			term := &solver.irFunc.Insts[blk.Term]
			solver.recordInstUsers(blk.Term, term.Args)
			solver.recordInstUsers(blk.Term, term.TargetArgs)
			solver.recordInstUsers(blk.Term, term.ElseArgs)
		}
	}
}

func (solver *sccpSolver) recordInstUsers(instID InstID, args []ValueID) {
	for _, arg := range args {
		solver.users[arg] = append(solver.users[arg], instID)
	}
}

func (solver *sccpSolver) markEdge(from, to BlockID, isElse bool) {
	edge := sccpCFGEdge{from: from, to: to, isElse: isElse}
	if solver.execEdge[edge] {
		return
	}

	solver.execEdge[edge] = true
	solver.cfgWork = append(solver.cfgWork, edge)
}

func (solver *sccpSolver) updateLattice(valID ValueID, next latVal) {
	if valID == NoValueID {
		return
	}

	merged := solver.lattice[valID].meet(next)
	if merged != solver.lattice[valID] {
		solver.lattice[valID] = merged
		solver.ssaWork = append(solver.ssaWork, solver.users[valID]...)
	}
}

func (solver *sccpSolver) evalInst(inst *Inst) {
	if inst.Op.IsTerminator() {
		solver.evalTerminator(inst)

		return
	}

	if inst.Result == NoValueID {
		return
	}

	res := evalInstLattice(solver.irFunc, inst, solver.lattice)
	solver.updateLattice(inst.Result, res)

	for _, extra := range inst.ExtraResults {
		solver.updateLattice(extra, latBottomVal())
	}
}

func (solver *sccpSolver) evalTerminator(inst *Inst) {
	blockID := solver.blockOfInst[inst.ID]

	if inst.Op == OpJump {
		solver.markEdge(blockID, inst.Target, false)

		return
	}

	if inst.Op == OpSwitch {
		solver.evalSwitchTerminator(blockID, inst)

		return
	}

	if inst.Op != OpBranch {
		return
	}

	cond := solver.lattice[inst.Args[0]]
	switch cond.kind {
	case latTop:
		// Wait until cond is known.
	case latConst:
		if cond.val != 0 {
			solver.markEdge(blockID, inst.Target, false)
		} else {
			solver.markEdge(blockID, inst.ElseTarget, true)
		}
	case latBottom:
		solver.markEdge(blockID, inst.Target, false)
		solver.markEdge(blockID, inst.ElseTarget, true)
	}
}

func (solver *sccpSolver) evalSwitchTerminator(blockID BlockID, inst *Inst) {
	scrut := solver.lattice[inst.Args[0]]
	switch scrut.kind {
	case latTop:
		// Wait until scrutinee is known.
	case latConst:
		val := maskToType(scrut.val, solver.irFunc.Values[inst.Args[0]].Type)
		for _, sc := range inst.SwitchCases {
			if sc.Value == val {
				solver.markEdge(blockID, sc.Target, false)

				return
			}
		}

		solver.markEdge(blockID, inst.Target, false)
	case latBottom:
		solver.markEdge(blockID, inst.Target, false)

		for _, sc := range inst.SwitchCases {
			solver.markEdge(blockID, sc.Target, false)
		}
	}
}

func (solver *sccpSolver) evalBlock(blockID BlockID) {
	solver.reachableBlk[blockID] = true
	blk := &solver.irFunc.Blocks[blockID]

	for _, instID := range blk.Insts {
		solver.evalInst(&solver.irFunc.Insts[instID])
	}

	if blk.Term != NoInstID {
		solver.evalInst(&solver.irFunc.Insts[blk.Term])
	}
}

func (solver *sccpSolver) propagateEdgeArgs(target BlockID, edgeArgs []ValueID) {
	targetParams := solver.irFunc.Blocks[target].Params
	for idx, pVal := range targetParams {
		if idx < len(edgeArgs) {
			solver.updateLattice(pVal, solver.lattice[edgeArgs[idx]])
		}
	}
}

func (solver *sccpSolver) stepCFGWork() {
	edge := solver.cfgWork[len(solver.cfgWork)-1]
	solver.cfgWork = solver.cfgWork[:len(solver.cfgWork)-1]

	term := &solver.irFunc.Insts[solver.irFunc.Blocks[edge.from].Term]
	edgeArgs := term.TargetArgs

	if edge.isElse {
		edgeArgs = term.ElseArgs
	}

	solver.propagateEdgeArgs(edge.to, edgeArgs)

	if !solver.reachableBlk[edge.to] {
		solver.evalBlock(edge.to)
	}
}

func (solver *sccpSolver) stepSSAWork() {
	instID := solver.ssaWork[len(solver.ssaWork)-1]
	solver.ssaWork = solver.ssaWork[:len(solver.ssaWork)-1]

	blockID := solver.blockOfInst[instID]
	if !solver.reachableBlk[blockID] {
		return
	}

	inst := &solver.irFunc.Insts[instID]
	solver.evalInst(inst)

	if inst.Op == OpJump {
		edge := sccpCFGEdge{from: blockID, to: inst.Target, isElse: false}
		if solver.execEdge[edge] {
			solver.propagateEdgeArgs(inst.Target, inst.TargetArgs)
		}

		return
	}

	if inst.Op == OpBranch {
		trueEdge := sccpCFGEdge{from: blockID, to: inst.Target, isElse: false}
		if solver.execEdge[trueEdge] {
			solver.propagateEdgeArgs(inst.Target, inst.TargetArgs)
		}

		elseEdge := sccpCFGEdge{from: blockID, to: inst.ElseTarget, isElse: true}
		if solver.execEdge[elseEdge] {
			solver.propagateEdgeArgs(inst.ElseTarget, inst.ElseArgs)
		}
	}
}

func (solver *sccpSolver) rewriteConstants() bool {
	changed := false

	for blockIdx := range solver.irFunc.Blocks {
		if !solver.reachableBlk[blockIdx] {
			continue
		}

		if solver.rewriteBlockConstants(&solver.irFunc.Blocks[blockIdx]) {
			changed = true
		}
	}

	return changed
}

func (solver *sccpSolver) rewriteBlockConstants(blk *Block) bool {
	changed := solver.rewriteBlockParamConstants(blk)

	for _, instID := range blk.Insts {
		inst := &solver.irFunc.Insts[instID]
		if !solver.canFoldInstToConst(inst) {
			continue
		}

		typ := solver.irFunc.Values[inst.Result].Type
		lat := solver.lattice[inst.Result]
		inst.Op = OpConstInt
		inst.Type = typ
		inst.Args = nil
		inst.ImmInt = maskToType(lat.val, typ)
		changed = true
	}

	if blk.Term != NoInstID && solver.foldConstantBranch(&solver.irFunc.Insts[blk.Term]) {
		changed = true
	}

	return changed
}

func (solver *sccpSolver) rewriteBlockParamConstants(blk *Block) bool {
	if blk.ID == solver.irFunc.EntryBlock || len(blk.Params) == 0 {
		return false
	}

	var prepended []InstID

	for _, paramVal := range blk.Params {
		if !solver.canFoldParamToConst(paramVal) {
			continue
		}

		if !solver.hasReachableUse(paramVal) {
			continue
		}

		typ := solver.irFunc.Values[paramVal].Type
		lat := solver.lattice[paramVal]
		constVal := solver.irFunc.NewValue(typ, blk.ID, NoInstID)
		solver.lattice = append(solver.lattice, lat)
		instID := InstID(clampUint32(len(solver.irFunc.Insts)))
		solver.irFunc.Values[constVal].DefInst = instID

		var constInst Inst

		constInst.ID = instID
		constInst.Op = OpConstInt
		constInst.Type = typ
		constInst.Result = constVal
		constInst.ImmInt = maskToType(lat.val, typ)

		solver.irFunc.Insts = append(solver.irFunc.Insts, constInst)
		prepended = append(prepended, instID)

		for _, userInstID := range solver.users[paramVal] {
			replaceInstOperands(&solver.irFunc.Insts[userInstID], paramVal, constVal)
		}
	}

	if len(prepended) == 0 {
		return false
	}

	blk.Insts = append(prepended, blk.Insts...)

	return true
}

func (solver *sccpSolver) canFoldParamToConst(paramVal ValueID) bool {
	if int(paramVal) >= len(solver.lattice) || solver.lattice[paramVal].kind != latConst {
		return false
	}

	typ := solver.irFunc.Values[paramVal].Type
	if typ == TypeF32 || typ == TypeF64 || typ == TypeV128 || typ == TypeVoid {
		return false
	}

	return true
}

func (solver *sccpSolver) hasReachableUse(valID ValueID) bool {
	if int(valID) >= len(solver.users) {
		return false
	}

	for _, userInstID := range solver.users[valID] {
		userBlk := solver.blockOfInst[userInstID]
		if int(userBlk) < len(solver.reachableBlk) && solver.reachableBlk[userBlk] {
			return true
		}
	}

	return false
}

func (solver *sccpSolver) canFoldInstToConst(inst *Inst) bool {
	if inst.Result == NoValueID || inst.Op == OpConstInt || inst.Op == OpConstFloat || !isPureNoTrap(inst.Op) {
		return false
	}

	typ := solver.irFunc.Values[inst.Result].Type
	if typ == TypeF32 || typ == TypeF64 || typ == TypeV128 || typ == TypeVoid {
		return false
	}

	return solver.lattice[inst.Result].kind == latConst
}

func (solver *sccpSolver) foldConstantBranch(term *Inst) bool {
	if term.Op == OpSwitch {
		return solver.foldConstantSwitch(term)
	}

	if term.Op != OpBranch || solver.lattice[term.Args[0]].kind != latConst {
		return false
	}

	if solver.lattice[term.Args[0]].val == 0 {
		term.Target = term.ElseTarget
		term.TargetArgs = term.ElseArgs
	}

	term.Op = OpJump
	term.Args = nil
	term.ElseTarget = NoBlockID
	term.ElseArgs = nil

	return true
}

func (solver *sccpSolver) foldConstantSwitch(term *Inst) bool {
	if solver.lattice[term.Args[0]].kind != latConst {
		return false
	}

	val := maskToType(solver.lattice[term.Args[0]].val, solver.irFunc.Values[term.Args[0]].Type)
	chosen := term.Target

	for _, sc := range term.SwitchCases {
		if sc.Value == val {
			chosen = sc.Target

			break
		}
	}

	term.Op = OpJump
	term.Args = nil
	term.Target = chosen
	term.TargetArgs = nil
	term.SwitchCases = nil

	return true
}

func passSCCP(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	solver := newSCCPSolver(irFunc)
	solver.evalBlock(irFunc.EntryBlock)

	for len(solver.cfgWork) > 0 || len(solver.ssaWork) > 0 {
		for len(solver.cfgWork) > 0 {
			solver.stepCFGWork()
		}

		for len(solver.ssaWork) > 0 {
			solver.stepSSAWork()
		}
	}

	return solver.rewriteConstants()
}

func isSCCPNonFoldableOp(irOp Op) bool {
	if !isPureNoTrap(irOp) {
		return true
	}

	nonFoldable := [...]bool{
		OpConstFloat: true,
		OpDataAddr:   true,
		OpGlobalAddr: true,
		OpFuncAddr:   true,
		OpStackAddr:  true,
		OpFAdd:       true,
		OpFSub:       true,
		OpFMul:       true,
		OpFDiv:       true,
		OpFNeg:       true,
		OpFCmp:       true,
		OpSIToFP:     true,
		OpUIToFP:     true,
		OpFPToSI:     true,
		OpFPToUI:     true,
		OpFPExt:        true,
		OpFPTrunc:      true,
		OpVAddI32:      true,
		OpVSubI32:      true,
		OpVAddF64:      true,
		OpVMulF64:      true,
		OpVSplatI32:    true,
		OpVSplatF64:    true,
		OpVExtractLane: true,
	}

	return int(irOp) < len(nonFoldable) && nonFoldable[irOp]
}

func evalInstLattice(irFunc *Func, inst *Inst, lattice []latVal) latVal {
	if inst.Op == OpConstInt {
		return latConstVal(maskToType(inst.ImmInt, inst.Type))
	}

	if inst.Op == OpCopy {
		return lattice[inst.Args[0]]
	}

	if isSCCPNonFoldableOp(inst.Op) {
		return latBottomVal()
	}

	hasTop := false

	for _, arg := range inst.Args {
		if lattice[arg].kind == latBottom {
			return latBottomVal()
		}

		if lattice[arg].kind == latTop {
			hasTop = true
		}
	}

	if hasTop {
		return latTopVal()
	}

	if len(inst.Args) == 1 {
		operand := lattice[inst.Args[0]].val
		srcTyp := irFunc.Values[inst.Args[0]].Type

		return evalUnaryConst(inst.Op, operand, srcTyp, inst.Type)
	}

	if len(inst.Args) == binaryOpArity {
		lhs := lattice[inst.Args[0]].val
		rhs := lattice[inst.Args[1]].val
		argTyp := irFunc.Values[inst.Args[0]].Type

		return evalBinaryConst(inst, lhs, rhs, argTyp)
	}

	return latBottomVal()
}

func evalUnaryConst(irOp Op, operand uint64, srcTyp, dstTyp Type) latVal {
	if irOp == OpZExt {
		return latConstVal(maskToType(operand, srcTyp))
	}

	if irOp == OpSExt {
		return latConstVal(maskToType(signExtendToU64(operand, srcTyp), dstTyp))
	}

	if irOp == OpTrunc {
		return latConstVal(maskToType(operand, dstTyp))
	}

	if irOp == OpBitNot {
		return latConstVal(maskToType(^operand, dstTyp))
	}

	if irOp == OpBitCast && !isFloatIRType(srcTyp) && !isFloatIRType(dstTyp) {
		return latConstVal(maskToType(operand, dstTyp))
	}

	return latBottomVal()
}

func evalBinaryConst(inst *Inst, lhs, rhs uint64, argTyp Type) latVal {
	if res, ok := evalArithOrBitConst(inst.Op, inst.Type, lhs, rhs); ok {
		return res
	}

	if res, ok := evalShiftConst(inst.Op, inst.Type, lhs, rhs); ok {
		return res
	}

	if inst.Op == OpICmp {
		if evalICmpConst(inst.CmpPred, lhs, rhs, argTyp) {
			return latConstVal(1)
		}

		return latConstVal(0)
	}

	return latBottomVal()
}

func evalArithOrBitConst(irOp Op, dstTyp Type, lhs, rhs uint64) (latVal, bool) {
	if irOp == OpAdd {
		return latConstVal(maskToType(lhs+rhs, dstTyp)), true
	}

	if irOp == OpSub {
		return latConstVal(maskToType(lhs-rhs, dstTyp)), true
	}

	if irOp == OpMul {
		return latConstVal(maskToType(lhs*rhs, dstTyp)), true
	}

	if irOp == OpAnd {
		return latConstVal(maskToType(lhs&rhs, dstTyp)), true
	}

	if irOp == OpOr {
		return latConstVal(maskToType(lhs|rhs, dstTyp)), true
	}

	if irOp == OpXor {
		return latConstVal(maskToType(lhs^rhs, dstTyp)), true
	}

	return latBottomVal(), false
}

func evalShiftConst(irOp Op, dstTyp Type, lhs, rhs uint64) (latVal, bool) {
	const shiftMask32 = 31

	mask := uint64(shiftMask32)
	if dstTyp == TypeI64 || dstTyp == TypePtr {
		mask = shiftMask64
	}

	shift := rhs & mask

	if irOp == OpShl {
		return latConstVal(maskToType(lhs<<shift, dstTyp)), true
	}

	if irOp == OpLShr {
		return latConstVal(maskToType(maskToType(lhs, dstTyp)>>shift, dstTyp)), true
	}

	if irOp == OpAShr {
		sext := signExtendToU64(lhs, dstTyp)
		shifted := sext >> shift

		if shift > 0 && (sext&signBit64) != 0 {
			shifted |= ^uint64(0) << (bit64 - shift)
		}

		return latConstVal(maskToType(shifted, dstTyp)), true
	}

	return latBottomVal(), false
}

func maskToType(val uint64, typ Type) uint64 {
	if typ == TypeI8 {
		return val & math.MaxUint8
	}

	if typ == TypeI16 {
		return val & math.MaxUint16
	}

	if typ == TypeI32 {
		return val & math.MaxUint32
	}

	return val
}

func signExtendToU64(val uint64, typ Type) uint64 {
	if typ == TypeI8 {
		masked := val & math.MaxUint8
		if masked&signBit8 != 0 {
			return masked | ^uint64(math.MaxUint8)
		}

		return masked
	}

	if typ == TypeI16 {
		masked := val & math.MaxUint16
		if masked&signBit16 != 0 {
			return masked | ^uint64(math.MaxUint16)
		}

		return masked
	}

	if typ == TypeI32 {
		masked := val & math.MaxUint32
		if masked&signBit32 != 0 {
			return masked | ^uint64(math.MaxUint32)
		}

		return masked
	}

	return val
}

func evalICmpConst(pred CmpPred, lhs, rhs uint64, typ Type) bool {
	lhsUnsigned := maskToType(lhs, typ)
	rhsUnsigned := maskToType(rhs, typ)

	if pred == CmpEq {
		return lhsUnsigned == rhsUnsigned
	}

	if pred == CmpNe {
		return lhsUnsigned != rhsUnsigned
	}

	if isSignedCmpPred(pred) {
		lhsOrd := signExtendToU64(lhs, typ) ^ signBit64
		rhsOrd := signExtendToU64(rhs, typ) ^ signBit64

		return evalSignedCmp(pred, lhsOrd, rhsOrd)
	}

	return evalUnsignedCmp(pred, lhsUnsigned, rhsUnsigned)
}

func isSignedCmpPred(pred CmpPred) bool {
	return pred == CmpSLt || pred == CmpSLe || pred == CmpSGt || pred == CmpSGe
}

func evalSignedCmp(pred CmpPred, lhsOrd, rhsOrd uint64) bool {
	if pred == CmpSLt {
		return lhsOrd < rhsOrd
	}

	if pred == CmpSLe {
		return lhsOrd <= rhsOrd
	}

	if pred == CmpSGt {
		return lhsOrd > rhsOrd
	}

	if pred == CmpSGe {
		return lhsOrd >= rhsOrd
	}

	return false
}

func evalUnsignedCmp(pred CmpPred, lhsUnsigned, rhsUnsigned uint64) bool {
	if pred == CmpULt {
		return lhsUnsigned < rhsUnsigned
	}

	if pred == CmpULe {
		return lhsUnsigned <= rhsUnsigned
	}

	if pred == CmpUGt {
		return lhsUnsigned > rhsUnsigned
	}

	if pred == CmpUGe {
		return lhsUnsigned >= rhsUnsigned
	}

	return false
}

// passSimplifyCFG simplifies branches with identical targets, removes unreachable blocks,
// removes trivial block parameters, threads empty jump blocks, and merges single-predecessor jump chains.
func passSimplifyCFG(irFunc *Func) bool {
	changed := false

	// 0. Drop unreachable blocks first so stale dead edges cannot desynchronize block params.
	prevBlocks := len(irFunc.Blocks)
	compactReachableBlocks(irFunc)

	if len(irFunc.Blocks) != prevBlocks {
		changed = true
	}

	// 1. Fold branches whose true and false targets (and edge args) are identical.
	rpo := computeRPO(irFunc)
	for _, blockID := range rpo {
		term := &irFunc.Insts[irFunc.Blocks[blockID].Term]
		if term.Op == OpBranch && term.Target == term.ElseTarget && slices.Equal(term.TargetArgs, term.ElseArgs) {
			term.Op = OpJump
			term.Args = nil
			term.ElseTarget = NoBlockID
			term.ElseArgs = nil
			changed = true
		}
	}

	// 2. Remove trivial block parameters (single unique incoming value ignoring self).
	if simplifyTrivialBlockParamsWithRPO(irFunc, rpo) {
		changed = true
	}

	// 3. Thread jumps through empty parameterless jump blocks.
	if threadEmptyJumpBlocksWithRPO(irFunc, rpo) {
		changed = true
		rpo = computeRPO(irFunc)
	}

	// 4. Merge bb -> succ chains in a single O(B + N) pass.
	if mergeSinglePredBlocksWithRPO(irFunc, rpo) {
		changed = true
	}

	return changed
}

func threadEmptyJumpBlocksWithRPO(irFunc *Func, rpo []BlockID) bool {
	forward := collectEmptyJumpTargets(irFunc, rpo)

	changed := false

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		if blk.Term != NoInstID && rewriteTermForwardTargets(&irFunc.Insts[blk.Term], forward) {
			changed = true
		}
	}

	return changed
}

func collectEmptyJumpTargets(irFunc *Func, rpo []BlockID) []BlockID {
	forward := make([]BlockID, len(irFunc.Blocks))
	for idx := range forward {
		forward[idx] = NoBlockID
	}

	for _, blockID := range rpo {
		if blockID == irFunc.EntryBlock {
			continue
		}

		blk := &irFunc.Blocks[blockID]
		if len(blk.Params) != 0 || len(blk.Insts) != 0 || blk.Term == NoInstID {
			continue
		}

		term := &irFunc.Insts[blk.Term]
		if term.Op == OpJump && len(term.TargetArgs) == 0 && term.Target != blockID {
			forward[blockID] = term.Target
		}
	}

	return forward
}

func resolveForwardTarget(forward []BlockID, target BlockID) BlockID {
	curr := target
	steps := 0

	for int(curr) < len(forward) && forward[curr] != NoBlockID && steps < len(forward) {
		curr = forward[curr]
		steps++
	}

	return curr
}

func rewriteTermForwardTargets(term *Inst, forward []BlockID) bool {
	if term.Op == OpJump {
		return rewriteTargetIfEmptyArgs(&term.Target, term.TargetArgs, forward)
	}

	if term.Op == OpBranch {
		changedA := rewriteTargetIfEmptyArgs(&term.Target, term.TargetArgs, forward)
		changedB := rewriteTargetIfEmptyArgs(&term.ElseTarget, term.ElseArgs, forward)

		return changedA || changedB
	}

	if term.Op == OpSwitch {
		return rewriteSwitchForwardTargets(term, forward)
	}

	return false
}

func rewriteTargetIfEmptyArgs(target *BlockID, edgeArgs []ValueID, forward []BlockID) bool {
	if len(edgeArgs) != 0 {
		return false
	}

	next := resolveForwardTarget(forward, *target)
	if next == *target {
		return false
	}

	*target = next

	return true
}

func rewriteSwitchForwardTargets(term *Inst, forward []BlockID) bool {
	changed := rewriteTargetIfEmptyArgs(&term.Target, nil, forward)

	for idx := range term.SwitchCases {
		if rewriteTargetIfEmptyArgs(&term.SwitchCases[idx].Target, nil, forward) {
			changed = true
		}
	}

	return changed
}

func simplifyTrivialBlockParamsWithRPO(irFunc *Func, rpo []BlockID) bool {
	incoming := collectIncomingEdges(irFunc, rpo)
	remap := newValueRemap(len(irFunc.Values))
	changed := false

	for _, blockID := range rpo {
		if blockID == irFunc.EntryBlock {
			continue
		}

		blk := &irFunc.Blocks[blockID]
		if len(blk.Params) == 0 || len(incoming[blockID]) == 0 {
			continue
		}

		if simplifyBlockParams(blk, incoming[blockID], remap) {
			changed = true
		}
	}

	if changed {
		applyValueRemap(irFunc, remap)
	}

	return changed
}

func simplifyBlockParams(blk *Block, incoming []incomingEdgeRef, remap []ValueID) bool {
	keepIndices := make([]int, 0, len(blk.Params))
	changed := false

	for pIdx, pVal := range blk.Params {
		if unique, ok := findTrivialParamValue(pVal, pIdx, incoming, remap); ok {
			recordValueRemap(remap, pVal, unique)

			changed = true
		} else {
			keepIndices = append(keepIndices, pIdx)
		}
	}

	if len(keepIndices) != len(blk.Params) {
		filterBlockParams(blk, incoming, keepIndices)
	}

	return changed
}

func findTrivialParamValue(pVal ValueID, pIdx int, incoming []incomingEdgeRef, remap []ValueID) (ValueID, bool) {
	unique := NoValueID

	for _, ref := range incoming {
		args := ref.term.TargetArgs
		if ref.isElse {
			args = ref.term.ElseArgs
		}

		inVal := resolveValueRemap(remap, args[pIdx])
		if inVal == pVal {
			continue
		}

		if unique == NoValueID {
			unique = inVal
		} else if unique != inVal {
			return NoValueID, false
		}
	}

	if unique == NoValueID {
		return NoValueID, false
	}

	return unique, true
}

func filterValueSlice(src []ValueID, keep []int) []ValueID {
	if len(keep) == 0 {
		return nil
	}

	out := make([]ValueID, len(keep))
	for i, idx := range keep {
		out[i] = src[idx]
	}

	return out
}

func mergeSinglePredBlocksWithRPO(irFunc *Func, rpo []BlockID) bool {
	predCounts := computeReachablePredCounts(irFunc, rpo)
	merged := make([]bool, len(irFunc.Blocks))
	remap := newValueRemap(len(irFunc.Values))
	changed := false

	for _, blockID := range rpo {
		if merged[blockID] {
			continue
		}

		if absorbSinglePredChain(irFunc, blockID, predCounts, merged, remap) {
			changed = true
		}
	}

	if changed {
		applyValueRemap(irFunc, remap)
	}

	return changed
}

func absorbSinglePredChain(
	irFunc *Func,
	blockID BlockID,
	predCounts []int,
	merged []bool,
	remap []ValueID,
) bool {
	changed := false

	for {
		succ, targetArgs, ok := nextMergeableSucc(irFunc, blockID, predCounts, merged)
		if !ok {
			return changed
		}

		mergeBlockIntoPredRemap(irFunc, blockID, succ, targetArgs, remap)

		merged[succ] = true
		changed = true
	}
}

func nextMergeableSucc(
	irFunc *Func,
	blockID BlockID,
	predCounts []int,
	merged []bool,
) (BlockID, []ValueID, bool) {
	blk := &irFunc.Blocks[blockID]
	if blk.Term == NoInstID {
		return NoBlockID, nil, false
	}

	term := &irFunc.Insts[blk.Term]
	if term.Op != OpJump {
		return NoBlockID, nil, false
	}

	succ := term.Target
	if succ == blockID || succ == irFunc.EntryBlock || merged[succ] || predCounts[succ] != 1 {
		return NoBlockID, nil, false
	}

	return succ, term.TargetArgs, true
}

func computeReachablePredCounts(irFunc *Func, rpo []BlockID) []int {
	inRPO := make([]bool, len(irFunc.Blocks))
	for _, blockID := range rpo {
		inRPO[blockID] = true
	}

	predCounts := make([]int, len(irFunc.Blocks))

	for _, blockID := range rpo {
		for _, succ := range irFunc.Successors(blockID) {
			if inRPO[succ] {
				predCounts[succ]++
			}
		}
	}

	return predCounts
}

func mergeBlockIntoPredRemap(irFunc *Func, predID, succID BlockID, targetArgs []ValueID, remap []ValueID) {
	blk := &irFunc.Blocks[predID]
	succBlk := &irFunc.Blocks[succID]

	// Bind any remaining succ block params directly to the jump's edge args via remap.
	for idx, pVal := range succBlk.Params {
		recordValueRemap(remap, pVal, resolveValueRemap(remap, targetArgs[idx]))
	}

	succBlk.Params = nil

	// Move succ's instructions and terminator into predID.
	for _, instID := range succBlk.Insts {
		inst := &irFunc.Insts[instID]
		if inst.Result != NoValueID {
			irFunc.Values[inst.Result].DefBlock = predID
		}

		for _, extra := range inst.ExtraResults {
			irFunc.Values[extra].DefBlock = predID
		}
	}

	blk.Insts = append(blk.Insts, succBlk.Insts...)
	blk.Term = succBlk.Term
	succBlk.Insts = nil
	succBlk.Term = NoInstID

	irFunc.AppendInst(succID, newInst(OpUnreachable, TypeVoid, NoValueID, nil))
}
