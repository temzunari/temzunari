package ir

// opt_loop.go implements loop and control-flow optimizations:
//   - Switch formation: collapses 3+ integer equality branch chains into `OpSwitch`
//   - Loop Rotation: converts guarded `while` headers into bottom-tested `do-while` loops
//   - Small Constant-Trip Loop Unrolling: fully unrolls 2..8 iteration single-block loops
//   - Contiguous-Array Auto-Vectorization (SSE2 128-bit): vectorizes 4x i32 and 2x f64
//     element-wise loops and 4x i32 sum reductions with a scalar epilogue

import "slices"

const (
	minSwitchChainCases = 3
	maxRotateHeaderInst = 12
	minUnrollTrips      = 2
	maxUnrollTrips      = 8
	maxUnrollBodyInsts  = 16
	vecLanesI32         = 4
	vecLanesF64         = 2
	elemSizeI32         = 4
	elemSizeF64         = 8
	shiftI32            = 2
	shiftF64            = 3
)

// passFormSwitches collapses chains of 3+ `icmp eq scrut, const` branches into a single OpSwitch.
func passFormSwitches(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	rpo := computeRPO(irFunc)
	predCounts := computeReachablePredCounts(irFunc, rpo)
	constInt, defInst := collectConstAndDefs(irFunc, rpo)
	changed := false

	for _, blockID := range rpo {
		if tryFormSwitchAt(irFunc, blockID, predCounts, constInt, defInst) {
			changed = true
		}
	}

	return changed
}

type switchLink struct {
	scrut     ValueID
	caseVal   uint64
	caseBlock BlockID
	nextBlock BlockID
}

func matchSwitchLink(
	irFunc *Func,
	blockID BlockID,
	constInt map[ValueID]uint64,
	defInst []InstID,
) (switchLink, bool) {
	empty := switchLink{scrut: NoValueID, caseVal: 0, caseBlock: NoBlockID, nextBlock: NoBlockID}

	term, cmpInst, hasCmp := extractBranchICmp(irFunc, blockID, defInst)
	if !hasCmp || (cmpInst.CmpPred != CmpEq && cmpInst.CmpPred != CmpNe) {
		return empty, false
	}

	scrut, cVal, ok := extractEqConst(irFunc, cmpInst, constInt)
	if !ok || !isIntIRType(irFunc.Values[scrut].Type) {
		return empty, false
	}

	caseBB, nextBB := term.Target, term.ElseTarget
	if cmpInst.CmpPred == CmpNe {
		caseBB, nextBB = term.ElseTarget, term.Target
	}

	if len(irFunc.Blocks[caseBB].Params) != 0 || len(irFunc.Blocks[nextBB].Params) != 0 {
		return empty, false
	}

	return switchLink{scrut: scrut, caseVal: cVal, caseBlock: caseBB, nextBlock: nextBB}, true
}

func extractBranchICmp(irFunc *Func, blockID BlockID, defInst []InstID) (*Inst, *Inst, bool) {
	blk := &irFunc.Blocks[blockID]
	if blk.Term == NoInstID {
		return nil, nil, false
	}

	term := &irFunc.Insts[blk.Term]
	if term.Op != OpBranch || len(term.TargetArgs) != 0 || len(term.ElseArgs) != 0 {
		return nil, nil, false
	}

	condID := term.Args[0]
	if int(condID) >= len(defInst) || defInst[condID] == NoInstID {
		return nil, nil, false
	}

	cmpInst := &irFunc.Insts[defInst[condID]]
	if cmpInst.Op != OpICmp {
		return nil, nil, false
	}

	return term, cmpInst, true
}

func extractEqConst(irFunc *Func, cmpInst *Inst, constInt map[ValueID]uint64) (ValueID, uint64, bool) {
	lhs, rhs := cmpInst.Args[0], cmpInst.Args[1]
	if rVal, ok := constInt[rhs]; ok {
		return lhs, maskToType(rVal, irFunc.Values[lhs].Type), true
	}

	if lVal, ok := constInt[lhs]; ok {
		return rhs, maskToType(lVal, irFunc.Values[rhs].Type), true
	}

	return NoValueID, 0, false
}

func blockOnlyComputesCondition(irFunc *Func, blockID BlockID) bool {
	blk := &irFunc.Blocks[blockID]
	if len(blk.Params) != 0 {
		return false
	}

	for _, instID := range blk.Insts {
		if !isPureNoTrap(irFunc.Insts[instID].Op) {
			return false
		}
	}

	return true
}

func tryFormSwitchAt(
	irFunc *Func,
	startBB BlockID,
	predCounts []int,
	constInt map[ValueID]uint64,
	defInst []InstID,
) bool {
	first, ok := matchSwitchLink(irFunc, startBB, constInt, defInst)
	if !ok {
		return false
	}

	cases := []SwitchCase{{Value: first.caseVal, Target: first.caseBlock}}
	seenVal := map[uint64]bool{first.caseVal: true}
	visited := map[BlockID]bool{startBB: true}
	curr := first.nextBlock

	for !visited[curr] && predCounts[curr] == 1 && blockOnlyComputesCondition(irFunc, curr) &&
		!blockDefsUsedOutside(irFunc, curr) {
		link, matched := matchSwitchLink(irFunc, curr, constInt, defInst)
		if !matched || link.scrut != first.scrut {
			break
		}

		visited[curr] = true

		if !seenVal[link.caseVal] {
			seenVal[link.caseVal] = true

			cases = append(cases, SwitchCase{Value: link.caseVal, Target: link.caseBlock})
		}

		curr = link.nextBlock
	}

	if len(cases) < minSwitchChainCases {
		return false
	}

	term := &irFunc.Insts[irFunc.Blocks[startBB].Term]
	term.Op = OpSwitch
	term.Args = []ValueID{first.scrut}
	term.Target = curr
	term.TargetArgs = nil
	term.ElseTarget = NoBlockID
	term.ElseArgs = nil
	term.SwitchCases = cases

	return true
}

// passLoopRotate rotates simple single-latch `while` loops into bottom-tested `do-while` loops.
func passLoopRotate(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	const maxLoopTransformsPerPass = 64

	changed := false

	for range maxLoopTransformsPerPass {
		dom := computeDomTree(irFunc)
		rpo := computeRPO(irFunc)
		preds := buildReachablePreds(irFunc, rpo, dom.rpoIdx)
		loopsByHeader := findNaturalLoops(irFunc, rpo, preds, &dom)
		headers := sortedLoopHeaders(loopsByHeader, dom.rpoIdx)

		rotated := false

		for _, header := range headers {
			if tryRotateLoop(irFunc, header, loopsByHeader[header], preds, &dom) {
				changed = true
				rotated = true

				break
			}
		}

		if !rotated {
			break
		}
	}

	return changed
}

type rotateCandidate struct {
	preheader   BlockID
	header      BlockID
	body        BlockID
	latch       BlockID
	exit        BlockID
	exitOnTrue  bool
	initArgs    []ValueID
	backArgs    []ValueID
	exitEdgeArg []ValueID
}

func findRotateCandidate(
	irFunc *Func,
	header BlockID,
	loopBlocks map[BlockID]bool,
	preds [][]BlockID,
	dom *domTree,
) (rotateCandidate, bool) {
	var empty rotateCandidate

	if header == irFunc.EntryBlock || len(irFunc.Blocks[header].Insts) > maxRotateHeaderInst {
		return empty, false
	}

	preheader, ok := findLoopPreheader(irFunc, header, loopBlocks, preds, dom)
	if !ok {
		return empty, false
	}

	latch, okLatch := findSingleLoopLatch(irFunc, header, loopBlocks, preds)
	if !okLatch {
		return empty, false
	}

	return buildRotateCandidate(irFunc, preheader, header, latch, loopBlocks, preds)
}

func findSingleLoopLatch(
	irFunc *Func,
	header BlockID,
	loopBlocks map[BlockID]bool,
	preds [][]BlockID,
) (BlockID, bool) {
	latch := NoBlockID
	latchCount := 0

	for _, pred := range preds[header] {
		if loopBlocks[pred] {
			latch = pred
			latchCount++
		}
	}

	if latchCount != 1 || latch == header {
		return NoBlockID, false
	}

	latchTerm := &irFunc.Insts[irFunc.Blocks[latch].Term]
	if latchTerm.Op != OpJump || latchTerm.Target != header {
		return NoBlockID, false
	}

	return latch, true
}

func buildRotateCandidate(
	irFunc *Func,
	preheader, header, latch BlockID,
	loopBlocks map[BlockID]bool,
	preds [][]BlockID,
) (rotateCandidate, bool) {
	var empty rotateCandidate

	hdrBlk := &irFunc.Blocks[header]
	hdrTerm := &irFunc.Insts[hdrBlk.Term]

	if hdrTerm.Op != OpBranch || !headerIsPure(irFunc, hdrBlk) {
		return empty, false
	}

	body, exit, exitOnTrue, exitArgs, ok := classifyHeaderBranches(hdrTerm, loopBlocks)
	if !ok || len(preds[body]) != 1 || len(irFunc.Blocks[body].Params) != 0 {
		return empty, false
	}

	if headerValuesEscapeToExit(irFunc, header, loopBlocks) {
		return empty, false
	}

	preTerm := &irFunc.Insts[irFunc.Blocks[preheader].Term]
	latchTerm := &irFunc.Insts[irFunc.Blocks[latch].Term]

	return rotateCandidate{
		preheader:   preheader,
		header:      header,
		body:        body,
		latch:       latch,
		exit:        exit,
		exitOnTrue:  exitOnTrue,
		initArgs:    append([]ValueID(nil), preTerm.TargetArgs...),
		backArgs:    append([]ValueID(nil), latchTerm.TargetArgs...),
		exitEdgeArg: append([]ValueID(nil), exitArgs...),
	}, true
}

func headerIsPure(irFunc *Func, hdrBlk *Block) bool {
	for _, instID := range hdrBlk.Insts {
		if !isPureNoTrap(irFunc.Insts[instID].Op) {
			return false
		}
	}

	return true
}

func classifyHeaderBranches(
	hdrTerm *Inst,
	loopBlocks map[BlockID]bool,
) (BlockID, BlockID, bool, []ValueID, bool) {
	inTrue := loopBlocks[hdrTerm.Target]
	inElse := loopBlocks[hdrTerm.ElseTarget]

	if inTrue == inElse {
		return NoBlockID, NoBlockID, false, nil, false
	}

	if inTrue {
		if len(hdrTerm.TargetArgs) != 0 {
			return NoBlockID, NoBlockID, false, nil, false
		}

		return hdrTerm.Target, hdrTerm.ElseTarget, false, hdrTerm.ElseArgs, true
	}

	if len(hdrTerm.ElseArgs) != 0 {
		return NoBlockID, NoBlockID, false, nil, false
	}

	return hdrTerm.ElseTarget, hdrTerm.Target, true, hdrTerm.TargetArgs, true
}

func headerValuesEscapeToExit(irFunc *Func, header BlockID, loopBlocks map[BlockID]bool) bool {
	hdrDefs := make(map[ValueID]bool)
	hdrBlk := &irFunc.Blocks[header]

	for _, param := range hdrBlk.Params {
		hdrDefs[param] = true
	}

	for _, instID := range hdrBlk.Insts {
		res := irFunc.Insts[instID].Result
		if res != NoValueID {
			hdrDefs[res] = true
		}
	}

	for blockIdx := range irFunc.Blocks {
		blockID := BlockID(clampUint32(blockIdx))
		if blockID == header {
			continue
		}

		if blockUsesAny(irFunc, &irFunc.Blocks[blockID], hdrDefs, loopBlocks[blockID], hdrBlk.Params) {
			return true
		}
	}

	return false
}

func blockUsesAny(irFunc *Func, blk *Block, hdrDefs map[ValueID]bool, inLoop bool, hdrParams []ValueID) bool {
	isDisallowed := func(val ValueID) bool {
		if !hdrDefs[val] {
			return false
		}

		// Inside the loop, header params are moved onto body, so they remain valid.
		// Non-param header insts (only used for the branch condition) must not be used elsewhere.
		if inLoop && slices.Contains(hdrParams, val) {
			return false
		}

		return true
	}

	for _, instID := range blk.Insts {
		if slices.ContainsFunc(irFunc.Insts[instID].Args, isDisallowed) {
			return true
		}
	}

	if blk.Term == NoInstID {
		return false
	}

	term := &irFunc.Insts[blk.Term]

	return slices.ContainsFunc(term.Args, isDisallowed) ||
		slices.ContainsFunc(term.TargetArgs, isDisallowed) ||
		slices.ContainsFunc(term.ElseArgs, isDisallowed)
}

func tryRotateLoop(
	irFunc *Func,
	header BlockID,
	loopBlocks map[BlockID]bool,
	preds [][]BlockID,
	dom *domTree,
) bool {
	cand, ok := findRotateCandidate(irFunc, header, loopBlocks, preds, dom)
	if !ok {
		return false
	}

	hdrBlk := &irFunc.Blocks[cand.header]
	hdrInsts := append([]InstID(nil), hdrBlk.Insts...)
	hdrParams := append([]ValueID(nil), hdrBlk.Params...)
	hdrCond := irFunc.Insts[hdrBlk.Term].Args[0]

	// Move header parameters directly onto body so existing loop-body uses stay valid.
	irFunc.Blocks[cand.body].Params = hdrParams
	for _, pVal := range hdrParams {
		irFunc.Values[pVal].DefBlock = cand.body
	}

	hdrBlk.Params = nil
	hdrBlk.Insts = nil
	irFunc.Insts[hdrBlk.Term] = newInst(OpUnreachable, TypeVoid, NoValueID, nil)
	irFunc.Insts[hdrBlk.Term].ID = hdrBlk.Term

	// Rewrite preheader with cloned header guard condition.
	preCond, preExitArgs := cloneHeaderCheckInto(
		irFunc, cand.preheader, hdrInsts, hdrParams, cand.initArgs, hdrCond, cand.exitEdgeArg,
	)
	setRotatedBranch(irFunc, cand.preheader, preCond, cand.body, cand.initArgs, cand.exit, preExitArgs, cand.exitOnTrue)

	// Rewrite latch with cloned header loop-back condition.
	latchCond, latchExitArgs := cloneHeaderCheckInto(
		irFunc, cand.latch, hdrInsts, hdrParams, cand.backArgs, hdrCond, cand.exitEdgeArg,
	)
	setRotatedBranch(irFunc, cand.latch, latchCond, cand.body, cand.backArgs, cand.exit, latchExitArgs, cand.exitOnTrue)

	return true
}

func cloneHeaderCheckInto(
	irFunc *Func,
	targetBB BlockID,
	hdrInsts []InstID,
	hdrParams []ValueID,
	paramArgs []ValueID,
	hdrCond ValueID,
	exitEdgeArgs []ValueID,
) (ValueID, []ValueID) {
	valMap := make(map[ValueID]ValueID, len(hdrParams)+len(hdrInsts))
	for idx, pVal := range hdrParams {
		valMap[pVal] = paramArgs[idx]
	}

	mapVal := func(val ValueID) ValueID {
		if mapped, ok := valMap[val]; ok {
			return mapped
		}

		return val
	}

	for _, origID := range hdrInsts {
		orig := irFunc.Insts[origID]
		cloned := orig
		cloned.ID = NoInstID
		cloned.Args = make([]ValueID, len(orig.Args))

		for idx, arg := range orig.Args {
			cloned.Args[idx] = mapVal(arg)
		}

		if orig.Result != NoValueID {
			newVal := irFunc.NewValue(irFunc.Values[orig.Result].Type, targetBB, NoInstID)
			valMap[orig.Result] = newVal
			cloned.Result = newVal
		}

		irFunc.AppendInst(targetBB, cloned)
	}

	mappedExitArgs := make([]ValueID, len(exitEdgeArgs))
	for idx, arg := range exitEdgeArgs {
		mappedExitArgs[idx] = mapVal(arg)
	}

	return mapVal(hdrCond), mappedExitArgs
}

func setRotatedBranch(
	irFunc *Func,
	fromBB BlockID,
	condVal ValueID,
	bodyBB BlockID,
	bodyArgs []ValueID,
	exitBB BlockID,
	exitArgs []ValueID,
	exitOnTrue bool,
) {
	term := &irFunc.Insts[irFunc.Blocks[fromBB].Term]
	term.Op = OpBranch
	term.Args = []ValueID{condVal}

	if exitOnTrue {
		term.Target = exitBB
		term.TargetArgs = exitArgs
		term.ElseTarget = bodyBB
		term.ElseArgs = bodyArgs

		return
	}

	term.Target = bodyBB
	term.TargetArgs = bodyArgs
	term.ElseTarget = exitBB
	term.ElseArgs = exitArgs
}

// passLoopUnroll fully unrolls small constant-trip single-block rotated loops (2..8 iterations).
func passLoopUnroll(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	const maxLoopTransformsPerPass = 64

	changed := false

	for range maxLoopTransformsPerPass {
		rpo := computeRPO(irFunc)
		dom := computeDomTree(irFunc)
		preds := buildReachablePreds(irFunc, rpo, dom.rpoIdx)
		constInt, defInst := collectConstAndDefs(irFunc, rpo)

		unrolled := false

		for _, blockID := range rpo {
			if tryUnrollSingleBlockLoop(irFunc, blockID, preds, constInt, defInst) {
				changed = true
				unrolled = true

				break
			}
		}

		if !unrolled {
			break
		}
	}

	return changed
}

type countedSelfLoop struct {
	preheader  BlockID
	loopBB     BlockID
	exitBB     BlockID
	exitOnTrue bool
	idxParam   ValueID
	idxPos     int
	nextIdx    ValueID
	initIdx    ValueID
	limitVal   ValueID
	cmpPred    CmpPred
	initArgs   []ValueID
	backArgs   []ValueID
	exitArgs   []ValueID
}

func matchCountedSelfLoop(
	irFunc *Func,
	loopBB BlockID,
	preds [][]BlockID,
	constInt map[ValueID]uint64,
	defInst []InstID,
) (countedSelfLoop, bool) {
	var empty countedSelfLoop

	preheader, exitBB, exitOnTrue, backArgs, exitArgs, ok := matchSelfLoopShape(irFunc, loopBB, preds)
	if !ok {
		return empty, false
	}

	cmpInst, effectivePred, okCmp := matchSelfLoopCmp(irFunc, loopBB, exitOnTrue, defInst)
	if !okCmp {
		return empty, false
	}

	idxPos, nextIdx, okIdx := findUnitStepInductionVar(irFunc, loopBB, cmpInst.Args[0], backArgs, constInt, defInst)
	if !okIdx || irFunc.Values[cmpInst.Args[1]].DefBlock == loopBB {
		return empty, false
	}

	preTerm := &irFunc.Insts[irFunc.Blocks[preheader].Term]

	return countedSelfLoop{
		preheader:  preheader,
		loopBB:     loopBB,
		exitBB:     exitBB,
		exitOnTrue: exitOnTrue,
		idxParam:   irFunc.Blocks[loopBB].Params[idxPos],
		idxPos:     idxPos,
		nextIdx:    nextIdx,
		initIdx:    preTerm.TargetArgs[idxPos],
		limitVal:   cmpInst.Args[1],
		cmpPred:    effectivePred,
		initArgs:   append([]ValueID(nil), preTerm.TargetArgs...),
		backArgs:   append([]ValueID(nil), backArgs...),
		exitArgs:   append([]ValueID(nil), exitArgs...),
	}, true
}

func matchSelfLoopShape(
	irFunc *Func,
	loopBB BlockID,
	preds [][]BlockID,
) (BlockID, BlockID, bool, []ValueID, []ValueID, bool) {
	if loopBB == irFunc.EntryBlock || len(preds[loopBB]) != binaryOpArity {
		return NoBlockID, NoBlockID, false, nil, nil, false
	}

	preheader, okPre := findSelfLoopPreheader(irFunc, loopBB, preds[loopBB])
	if !okPre {
		return NoBlockID, NoBlockID, false, nil, nil, false
	}

	term := &irFunc.Insts[irFunc.Blocks[loopBB].Term]
	if term.Op != OpBranch {
		return NoBlockID, NoBlockID, false, nil, nil, false
	}

	exitBB, exitOnTrue, backArgs, exitArgs, okEdge := classifySelfLoopEdges(loopBB, term)
	if !okEdge {
		return NoBlockID, NoBlockID, false, nil, nil, false
	}

	return preheader, exitBB, exitOnTrue, backArgs, exitArgs, true
}

func matchSelfLoopCmp(irFunc *Func, loopBB BlockID, exitOnTrue bool, defInst []InstID) (*Inst, CmpPred, bool) {
	condID := irFunc.Insts[irFunc.Blocks[loopBB].Term].Args[0]
	if int(condID) >= len(defInst) || defInst[condID] == NoInstID {
		return nil, CmpEq, false
	}

	cmpInst := &irFunc.Insts[defInst[condID]]
	if cmpInst.Op != OpICmp {
		return nil, CmpEq, false
	}

	effectivePred := cmpInst.CmpPred
	if exitOnTrue {
		effectivePred = invertCmpPred(effectivePred)
	}

	if effectivePred != CmpULt && effectivePred != CmpSLt {
		return nil, CmpEq, false
	}

	return cmpInst, effectivePred, true
}

func findSelfLoopPreheader(irFunc *Func, loopBB BlockID, loopPreds []BlockID) (BlockID, bool) {
	preheader := NoBlockID
	hasSelf := false

	for _, pred := range loopPreds {
		if pred == loopBB {
			hasSelf = true

			continue
		}

		preheader = pred
	}

	if !hasSelf || preheader == NoBlockID {
		return NoBlockID, false
	}

	preTerm := &irFunc.Insts[irFunc.Blocks[preheader].Term]
	if preTerm.Op != OpJump || preTerm.Target != loopBB {
		return NoBlockID, false
	}

	return preheader, true
}

func classifySelfLoopEdges(loopBB BlockID, term *Inst) (BlockID, bool, []ValueID, []ValueID, bool) {
	if term.Target == loopBB && term.ElseTarget != loopBB {
		return term.ElseTarget, false, term.TargetArgs, term.ElseArgs, true
	}

	if term.ElseTarget == loopBB && term.Target != loopBB {
		return term.Target, true, term.ElseArgs, term.TargetArgs, true
	}

	return NoBlockID, false, nil, nil, false
}

func findUnitStepInductionVar(
	irFunc *Func,
	loopBB BlockID,
	cmpLHS ValueID,
	backArgs []ValueID,
	constInt map[ValueID]uint64,
	defInst []InstID,
) (int, ValueID, bool) {
	if int(cmpLHS) >= len(defInst) || defInst[cmpLHS] == NoInstID {
		return -1, NoValueID, false
	}

	stepInst := &irFunc.Insts[defInst[cmpLHS]]
	if stepInst.Op != OpAdd || len(stepInst.Args) != binaryOpArity {
		return -1, NoValueID, false
	}

	baseVal, okStep := matchStepByOne(stepInst.Args[0], stepInst.Args[1], constInt, true)
	if !okStep {
		return -1, NoValueID, false
	}

	for idx, pVal := range irFunc.Blocks[loopBB].Params {
		if pVal == baseVal && idx < len(backArgs) && backArgs[idx] == cmpLHS {
			return idx, cmpLHS, true
		}
	}

	return -1, NoValueID, false
}

func tryUnrollSingleBlockLoop(
	irFunc *Func,
	loopBB BlockID,
	preds [][]BlockID,
	constInt map[ValueID]uint64,
	defInst []InstID,
) bool {
	if len(irFunc.Blocks[loopBB].Insts) > maxUnrollBodyInsts {
		return false
	}

	loop, ok := matchCountedSelfLoop(irFunc, loopBB, preds, constInt, defInst)
	if !ok || blockDefsUsedOutside(irFunc, loopBB) {
		return false
	}

	tripCount, okTrip := computeConstantTrips(irFunc, loop, constInt)
	if !okTrip || tripCount < minUnrollTrips || tripCount > maxUnrollTrips {
		return false
	}

	origInsts := append([]InstID(nil), irFunc.Blocks[loopBB].Insts...)
	origParams := append([]ValueID(nil), irFunc.Blocks[loopBB].Params...)
	curArgs := append([]ValueID(nil), loop.initArgs...)

	var lastMap map[ValueID]ValueID

	for range tripCount {
		lastMap = cloneLoopBodyOnce(irFunc, loop.preheader, origInsts, origParams, curArgs)
		curArgs = remapArgSlice(loop.backArgs, lastMap)
	}

	preTerm := &irFunc.Insts[irFunc.Blocks[loop.preheader].Term]
	preTerm.Op = OpJump
	preTerm.Target = loop.exitBB
	preTerm.TargetArgs = remapArgSlice(loop.exitArgs, lastMap)
	preTerm.ElseTarget = NoBlockID
	preTerm.ElseArgs = nil

	return true
}

func remapArgSlice(args []ValueID, valMap map[ValueID]ValueID) []ValueID {
	out := make([]ValueID, len(args))

	for idx, arg := range args {
		if mapped, found := valMap[arg]; found {
			out[idx] = mapped
		} else {
			out[idx] = arg
		}
	}

	return out
}

func computeConstantTrips(irFunc *Func, loop countedSelfLoop, constInt map[ValueID]uint64) (int, bool) {
	startVal, okStart := constInt[loop.initIdx]
	limitVal, okLimit := constInt[loop.limitVal]

	if !okStart || !okLimit {
		return 0, false
	}

	typ := irFunc.Values[loop.idxParam].Type
	if loop.cmpPred == CmpSLt {
		startS := signExtendToU64(startVal, typ) ^ signBit64
		limitS := signExtendToU64(limitVal, typ) ^ signBit64

		return boundedDiff(startS, limitS)
	}

	return boundedDiff(startVal, limitVal)
}

func boundedDiff(startVal, limitVal uint64) (int, bool) {
	if startVal >= limitVal {
		return 0, false
	}

	diff := limitVal - startVal
	if diff > maxUnrollTrips {
		return 0, false
	}

	return int(diff), true
}

func blockDefsUsedOutside(irFunc *Func, targetBB BlockID) bool {
	defs := make(map[ValueID]bool)
	blk := &irFunc.Blocks[targetBB]

	for _, param := range blk.Params {
		defs[param] = true
	}

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if inst.Result != NoValueID {
			defs[inst.Result] = true
		}

		for _, extra := range inst.ExtraResults {
			defs[extra] = true
		}
	}

	for blockIdx := range irFunc.Blocks {
		if BlockID(clampUint32(blockIdx)) == targetBB {
			continue
		}

		other := &irFunc.Blocks[blockIdx]
		if blockHasDirectUseOf(irFunc, other, defs) {
			return true
		}
	}

	return false
}

func blockHasDirectUseOf(irFunc *Func, blk *Block, defs map[ValueID]bool) bool {
	hasDef := func(val ValueID) bool { return defs[val] }

	for _, instID := range blk.Insts {
		if slices.ContainsFunc(irFunc.Insts[instID].Args, hasDef) {
			return true
		}
	}

	if blk.Term == NoInstID {
		return false
	}

	term := &irFunc.Insts[blk.Term]

	return slices.ContainsFunc(term.Args, hasDef) ||
		slices.ContainsFunc(term.TargetArgs, hasDef) ||
		slices.ContainsFunc(term.ElseArgs, hasDef)
}

func cloneLoopBodyOnce(
	irFunc *Func,
	dstBB BlockID,
	origInsts []InstID,
	origParams []ValueID,
	paramArgs []ValueID,
) map[ValueID]ValueID {
	valMap := make(map[ValueID]ValueID, len(origParams)+len(origInsts))
	for idx, pVal := range origParams {
		valMap[pVal] = paramArgs[idx]
	}

	for _, origID := range origInsts {
		orig := irFunc.Insts[origID]
		cloned := orig
		cloned.ID = NoInstID
		cloned.Args = make([]ValueID, len(orig.Args))

		for idx, arg := range orig.Args {
			if mapped, ok := valMap[arg]; ok {
				cloned.Args[idx] = mapped
			} else {
				cloned.Args[idx] = arg
			}
		}

		if orig.Result != NoValueID {
			newVal := irFunc.NewValue(irFunc.Values[orig.Result].Type, dstBB, NoInstID)
			valMap[orig.Result] = newVal
			cloned.Result = newVal
		}

		if len(orig.ExtraResults) > 0 {
			cloned.ExtraResults = make([]ValueID, len(orig.ExtraResults))

			for idx, extra := range orig.ExtraResults {
				newExtra := irFunc.NewValue(irFunc.Values[extra].Type, dstBB, NoInstID)
				valMap[extra] = newExtra
				cloned.ExtraResults[idx] = newExtra
			}
		}

		irFunc.AppendInst(dstBB, cloned)
	}

	return valMap
}

// passLoopVectorize auto-vectorizes simple contiguous-array 4x i32 and 2x f64 loops
// into 128-bit SSE2 vector loops followed by the original scalar loop as epilogue.
func passLoopVectorize(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	const maxLoopTransformsPerPass = 64

	changed := false
	vectorized := make(map[BlockID]bool)

	for range maxLoopTransformsPerPass {
		rpo := computeRPO(irFunc)
		dom := computeDomTree(irFunc)
		preds := buildReachablePreds(irFunc, rpo, dom.rpoIdx)
		constInt, defInst := collectConstAndDefs(irFunc, rpo)
		aliasInfo := newBasicAA(nil, irFunc, rpo)

		didOne := false

		for _, blockID := range rpo {
			if vectorized[blockID] {
				continue
			}

			loop, ok := matchCountedSelfLoop(irFunc, blockID, preds, constInt, defInst)
			if !ok || blockDefsUsedOutside(irFunc, blockID) {
				continue
			}

			if tryVectorizeElementwise(irFunc, loop, constInt, defInst, aliasInfo) ||
				tryVectorizeI32Reduction(irFunc, loop, constInt, defInst) {
				vectorized[blockID] = true
				changed = true
				didOne = true

				break
			}
		}

		if !didOne {
			break
		}
	}

	return changed
}

type stridedAccess struct {
	base      ValueID
	elemBytes uint64
}

func matchStridedAddr(
	irFunc *Func,
	ptrVal ValueID,
	idxParam ValueID,
	wantBytes uint64,
	loopBB BlockID,
	constInt map[ValueID]uint64,
	defInst []InstID,
) (stridedAccess, bool) {
	empty := stridedAccess{base: NoValueID, elemBytes: 0}
	if int(ptrVal) >= len(defInst) || defInst[ptrVal] == NoInstID {
		return empty, false
	}

	addInst := &irFunc.Insts[defInst[ptrVal]]
	if addInst.Op != OpAdd || len(addInst.Args) != binaryOpArity {
		return empty, false
	}

	base := addInst.Args[0]
	offVal := addInst.Args[1]

	if irFunc.Values[base].DefBlock == loopBB {
		base, offVal = offVal, base
	}

	if irFunc.Values[base].DefBlock == loopBB || irFunc.Values[base].Type != TypePtr {
		return empty, false
	}

	if !isScaledIndex(irFunc, offVal, idxParam, wantBytes, constInt, defInst) {
		return empty, false
	}

	return stridedAccess{base: base, elemBytes: wantBytes}, true
}

func isScaledIndex(
	irFunc *Func,
	offVal ValueID,
	idxParam ValueID,
	wantBytes uint64,
	constInt map[ValueID]uint64,
	defInst []InstID,
) bool {
	if int(offVal) >= len(defInst) || defInst[offVal] == NoInstID {
		return false
	}

	inst := &irFunc.Insts[defInst[offVal]]
	if len(inst.Args) != binaryOpArity {
		return false
	}

	if inst.Op == OpMul {
		return matchMulIndexScale(irFunc, inst, idxParam, wantBytes, constInt, defInst)
	}

	if inst.Op != OpShl {
		return false
	}

	wantShift := uint64(shiftI32)
	if wantBytes == elemSizeF64 {
		wantShift = shiftF64
	}

	rVal, ok := constInt[inst.Args[1]]

	return ok && rVal == wantShift && unwrapIndexCast(irFunc, inst.Args[0], idxParam, defInst)
}

func matchMulIndexScale(
	irFunc *Func,
	inst *Inst,
	idxParam ValueID,
	wantBytes uint64,
	constInt map[ValueID]uint64,
	defInst []InstID,
) bool {
	if rVal, ok := constInt[inst.Args[1]]; ok && rVal == wantBytes {
		return unwrapIndexCast(irFunc, inst.Args[0], idxParam, defInst)
	}

	if lVal, ok := constInt[inst.Args[0]]; ok && lVal == wantBytes {
		return unwrapIndexCast(irFunc, inst.Args[1], idxParam, defInst)
	}

	return false
}

func unwrapIndexCast(irFunc *Func, val, idxParam ValueID, defInst []InstID) bool {
	if val == idxParam {
		return true
	}

	if int(val) < len(defInst) && defInst[val] != NoInstID {
		inst := &irFunc.Insts[defInst[val]]
		if (inst.Op == OpZExt || inst.Op == OpSExt || inst.Op == OpCopy || inst.Op == OpBitCast) &&
			len(inst.Args) == 1 && inst.Args[0] == idxParam {
			return true
		}
	}

	return false
}

type elemwisePlan struct {
	dstBase   ValueID
	srcABase  ValueID
	srcBBase  ValueID
	vecOp     Op
	lanes     uint64
	elemBytes uint64
}

func matchElementwisePlan(
	irFunc *Func,
	loop countedSelfLoop,
	constInt map[ValueID]uint64,
	defInst []InstID,
	aliasInfo *basicAA,
) (elemwisePlan, bool) {
	var empty elemwisePlan

	storeInst, binInst, vecOp, lanes, elemBytes, ok := matchElementwiseOps(irFunc, loop, defInst)
	if !ok {
		return empty, false
	}

	dstBase, srcABase, srcBBase, okBase := matchElementwiseBases(
		irFunc, loop, storeInst, binInst, elemBytes, constInt, defInst, aliasInfo,
	)
	if !okBase {
		return empty, false
	}

	return elemwisePlan{
		dstBase: dstBase, srcABase: srcABase, srcBBase: srcBBase,
		vecOp: vecOp, lanes: lanes, elemBytes: elemBytes,
	}, true
}

func matchElementwiseOps(
	irFunc *Func,
	loop countedSelfLoop,
	defInst []InstID,
) (*Inst, *Inst, Op, uint64, uint64, bool) {
	blk := &irFunc.Blocks[loop.loopBB]
	if len(blk.Params) != 1 || irFunc.Values[loop.idxParam].Type != TypeI64 {
		return nil, nil, OpInvalid, 0, 0, false
	}

	storeInst, loadCount, okMem := findSingleStoreLoop(irFunc, blk)
	if !okMem || loadCount != binaryOpArity || storeInst.ImmInt != 0 {
		return nil, nil, OpInvalid, 0, 0, false
	}

	valID := storeInst.Args[1]
	if int(valID) >= len(defInst) || defInst[valID] == NoInstID {
		return nil, nil, OpInvalid, 0, 0, false
	}

	binInst := &irFunc.Insts[defInst[valID]]
	vecOp, lanes, elemBytes, okOp := mapScalarToVecOp(binInst.Op, binInst.Type)

	if !okOp || len(binInst.Args) != binaryOpArity {
		return nil, nil, OpInvalid, 0, 0, false
	}

	return storeInst, binInst, vecOp, lanes, elemBytes, true
}

func matchElementwiseBases(
	irFunc *Func,
	loop countedSelfLoop,
	storeInst, binInst *Inst,
	elemBytes uint64,
	constInt map[ValueID]uint64,
	defInst []InstID,
	aliasInfo *basicAA,
) (ValueID, ValueID, ValueID, bool) {
	loadA, okA := loadFromDef(irFunc, binInst.Args[0], defInst)
	loadB, okB := loadFromDef(irFunc, binInst.Args[1], defInst)

	if !okA || !okB || loadA.ImmInt != 0 || loadB.ImmInt != 0 {
		return NoValueID, NoValueID, NoValueID, false
	}

	dstAcc, okDst := matchStridedAddr(irFunc, storeInst.Args[0], loop.idxParam, elemBytes, loop.loopBB, constInt, defInst)
	srcA, okSrcA := matchStridedAddr(irFunc, loadA.Args[0], loop.idxParam, elemBytes, loop.loopBB, constInt, defInst)
	srcB, okSrcB := matchStridedAddr(irFunc, loadB.Args[0], loop.idxParam, elemBytes, loop.loopBB, constInt, defInst)

	if !okDst || !okSrcA || !okSrcB {
		return NoValueID, NoValueID, NoValueID, false
	}

	if !basesDoNotAlias(aliasInfo, dstAcc.base, srcA.base) || !basesDoNotAlias(aliasInfo, dstAcc.base, srcB.base) {
		return NoValueID, NoValueID, NoValueID, false
	}

	return dstAcc.base, srcA.base, srcB.base, true
}

func findSingleStoreLoop(irFunc *Func, blk *Block) (*Inst, int, bool) {
	var storeInst *Inst

	loads := 0

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if inst.Op == OpStore {
			if storeInst != nil {
				return nil, 0, false
			}

			storeInst = inst

			continue
		}

		if inst.Op == OpLoad {
			loads++

			continue
		}

		if !isPureNoTrap(inst.Op) {
			return nil, 0, false
		}
	}

	return storeInst, loads, storeInst != nil
}

func mapScalarToVecOp(scalarOp Op, typ Type) (Op, uint64, uint64, bool) {
	if typ == TypeI32 && scalarOp == OpAdd {
		return OpVAddI32, vecLanesI32, elemSizeI32, true
	}

	if typ == TypeI32 && scalarOp == OpSub {
		return OpVSubI32, vecLanesI32, elemSizeI32, true
	}

	if typ == TypeF64 && scalarOp == OpFAdd {
		return OpVAddF64, vecLanesF64, elemSizeF64, true
	}

	if typ == TypeF64 && scalarOp == OpFMul {
		return OpVMulF64, vecLanesF64, elemSizeF64, true
	}

	return OpInvalid, 0, 0, false
}

func loadFromDef(irFunc *Func, val ValueID, defInst []InstID) (*Inst, bool) {
	if int(val) >= len(defInst) || defInst[val] == NoInstID {
		return nil, false
	}

	inst := &irFunc.Insts[defInst[val]]

	return inst, inst.Op == OpLoad
}

func basesDoNotAlias(aliasInfo *basicAA, baseA, baseB ValueID) bool {
	if baseA == baseB {
		return false
	}

	origA := aliasInfo.origins[baseA]
	origB := aliasInfo.origins[baseB]

	if origA.kind == ptrROData || origB.kind == ptrROData {
		return true
	}

	if origA.kind == origB.kind {
		return (origA.kind == ptrStackSlot && origA.slotID != origB.slotID) ||
			(origA.kind == ptrGlobal && origA.globalSym != origB.globalSym)
	}

	return aliasInfo.isStackVsGlobal(origA, origB)
}

func tryVectorizeElementwise(
	irFunc *Func,
	loop countedSelfLoop,
	constInt map[ValueID]uint64,
	defInst []InstID,
	aliasInfo *basicAA,
) bool {
	if len(loop.exitArgs) != 0 {
		return false
	}

	plan, ok := matchElementwisePlan(irFunc, loop, constInt, defInst, aliasInfo)
	if !ok {
		return false
	}

	vecGuardBB := irFunc.NewBlock()
	vecBodyBB := irFunc.NewBlock()
	tailGuardBB := irFunc.NewBlock()

	vecIdx := irFunc.NewBlockParam(vecGuardBB, TypeI64)
	tailIdx := irFunc.NewBlockParam(tailGuardBB, TypeI64)

	// Guard bottom-tested do-while entry: if initIdx < limit enter vectorized loop;
	// otherwise run the original scalar loop body (preserving at-least-once semantics).
	emitPreheaderVecEntryGuard(
		irFunc, loop.preheader, loop.initIdx, loop.limitVal, loop.cmpPred,
		vecGuardBB, []ValueID{loop.initIdx}, loop.loopBB, loop.initArgs,
	)

	// vecGuard: check vecIdx < limit && limit - vecIdx >= lanes (overflow-free).
	emitVecGuardBlock(
		irFunc, vecGuardBB, vecIdx, loop.limitVal, loop.cmpPred, plan.lanes,
		vecBodyBB, tailGuardBB, []ValueID{vecIdx},
	)

	// vecBody: load 128-bit vectors, compute, store 128-bit vector, advance vecIdx += lanes.
	emitElementwiseVecBody(irFunc, vecBodyBB, vecGuardBB, vecIdx, plan)

	// tailGuard: if tailIdx < limit -> original scalar loopBB(tailIdx), else exitBB.
	emitTailGuard(
		irFunc, tailGuardBB, tailIdx, loop.limitVal, loop.cmpPred,
		loop.loopBB, []ValueID{tailIdx}, loop.exitBB, nil,
	)

	return true
}

func emitElementwiseVecBody(irFunc *Func, vecBodyBB, vecGuardBB BlockID, vecIdx ValueID, plan elemwisePlan) {
	byteOff := emitScaledOffset(irFunc, vecBodyBB, vecIdx, plan.elemBytes)
	ptrA := emitPtrAdd(irFunc, vecBodyBB, plan.srcABase, byteOff)
	ptrB := emitPtrAdd(irFunc, vecBodyBB, plan.srcBBase, byteOff)
	ptrDst := emitPtrAdd(irFunc, vecBodyBB, plan.dstBase, byteOff)

	vecA := irFunc.NewValue(TypeV128, vecBodyBB, NoInstID)
	irFunc.AppendInst(vecBodyBB, newInst(OpVLoad128, TypeV128, vecA, []ValueID{ptrA}))

	vecB := irFunc.NewValue(TypeV128, vecBodyBB, NoInstID)
	irFunc.AppendInst(vecBodyBB, newInst(OpVLoad128, TypeV128, vecB, []ValueID{ptrB}))

	vecRes := irFunc.NewValue(TypeV128, vecBodyBB, NoInstID)
	irFunc.AppendInst(vecBodyBB, newInst(plan.vecOp, TypeV128, vecRes, []ValueID{vecA, vecB}))
	irFunc.AppendInst(vecBodyBB, newInst(OpVStore128, TypeVoid, NoValueID, []ValueID{ptrDst, vecRes}))

	stepConst := emitConstI64(irFunc, vecBodyBB, plan.lanes)
	nextVecIdx := irFunc.NewValue(TypeI64, vecBodyBB, NoInstID)
	irFunc.AppendInst(vecBodyBB, newInst(OpAdd, TypeI64, nextVecIdx, []ValueID{vecIdx, stepConst}))

	jumpBack := newInst(OpJump, TypeVoid, NoValueID, nil)
	jumpBack.Target = vecGuardBB
	jumpBack.TargetArgs = []ValueID{nextVecIdx}
	irFunc.AppendInst(vecBodyBB, jumpBack)
}

func tryVectorizeI32Reduction(
	irFunc *Func,
	loop countedSelfLoop,
	constInt map[ValueID]uint64,
	defInst []InstID,
) bool {
	blk := &irFunc.Blocks[loop.loopBB]
	if len(blk.Params) != binaryOpArity || irFunc.Values[loop.idxParam].Type != TypeI64 || len(loop.exitArgs) != 1 {
		return false
	}

	accPos := 1 - loop.idxPos
	accParam := blk.Params[accPos]

	if irFunc.Values[accParam].Type != TypeI32 || loop.exitArgs[0] != loop.backArgs[accPos] {
		return false
	}

	srcBase, ok := matchI32SumReductionBody(irFunc, loop, accParam, loop.backArgs[accPos], constInt, defInst)
	if !ok {
		return false
	}

	emitVectorizedI32Reduction(irFunc, loop, accPos, srcBase)

	return true
}

func matchI32SumReductionBody(
	irFunc *Func,
	loop countedSelfLoop,
	accParam ValueID,
	nextAcc ValueID,
	constInt map[ValueID]uint64,
	defInst []InstID,
) (ValueID, bool) {
	if !blockHasOnlyPureAndSingleLoad(irFunc, &irFunc.Blocks[loop.loopBB]) {
		return NoValueID, false
	}

	loadVal, okAdd := matchAccAddOperand(irFunc, accParam, nextAcc, defInst)
	if !okAdd {
		return NoValueID, false
	}

	loadInst, okLoad := loadFromDef(irFunc, loadVal, defInst)
	if !okLoad || loadInst.Type != TypeI32 || loadInst.ImmInt != 0 {
		return NoValueID, false
	}

	acc, okAddr := matchStridedAddr(irFunc, loadInst.Args[0], loop.idxParam, elemSizeI32, loop.loopBB, constInt, defInst)

	return acc.base, okAddr
}

func blockHasOnlyPureAndSingleLoad(irFunc *Func, blk *Block) bool {
	loads := 0

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if inst.Op == OpLoad {
			loads++

			continue
		}

		if !isPureNoTrap(inst.Op) {
			return false
		}
	}

	return loads == 1
}

func matchAccAddOperand(irFunc *Func, accParam, nextAcc ValueID, defInst []InstID) (ValueID, bool) {
	if int(nextAcc) >= len(defInst) || defInst[nextAcc] == NoInstID {
		return NoValueID, false
	}

	addInst := &irFunc.Insts[defInst[nextAcc]]
	if addInst.Op != OpAdd || addInst.Type != TypeI32 || len(addInst.Args) != binaryOpArity {
		return NoValueID, false
	}

	if addInst.Args[0] == accParam {
		return addInst.Args[1], true
	}

	if addInst.Args[1] == accParam {
		return addInst.Args[0], true
	}

	return NoValueID, false
}

func emitVectorizedI32Reduction(irFunc *Func, loop countedSelfLoop, accPos int, srcBase ValueID) {
	vecGuardBB := irFunc.NewBlock()
	vecBodyBB := irFunc.NewBlock()
	tailGuardBB := irFunc.NewBlock()

	vecIdx := irFunc.NewBlockParam(vecGuardBB, TypeI64)
	vecAcc := irFunc.NewBlockParam(vecGuardBB, TypeV128)
	tailIdx := irFunc.NewBlockParam(tailGuardBB, TypeI64)
	tailVecAcc := irFunc.NewBlockParam(tailGuardBB, TypeV128)

	// Initialize vector accumulator to 0 in preheader and guard entry so initIdx >= limit
	// still executes the original bottom-tested scalar loop at least once.
	zeroI32 := irFunc.NewValue(TypeI32, loop.preheader, NoInstID)
	irFunc.AppendInst(loop.preheader, newInst(OpConstInt, TypeI32, zeroI32, nil))

	initVec := irFunc.NewValue(TypeV128, loop.preheader, NoInstID)
	irFunc.AppendInst(loop.preheader, newInst(OpVSplatI32, TypeV128, initVec, []ValueID{zeroI32}))

	emitPreheaderVecEntryGuard(
		irFunc, loop.preheader, loop.initIdx, loop.limitVal, loop.cmpPred,
		vecGuardBB, []ValueID{loop.initIdx, initVec}, loop.loopBB, loop.initArgs,
	)

	emitVecGuardBlock(
		irFunc, vecGuardBB, vecIdx, loop.limitVal, loop.cmpPred, vecLanesI32,
		vecBodyBB, tailGuardBB, []ValueID{vecIdx, vecAcc},
	)

	byteOff := emitScaledOffset(irFunc, vecBodyBB, vecIdx, elemSizeI32)
	ptrSrc := emitPtrAdd(irFunc, vecBodyBB, srcBase, byteOff)
	vecLoaded := irFunc.NewValue(TypeV128, vecBodyBB, NoInstID)
	irFunc.AppendInst(vecBodyBB, newInst(OpVLoad128, TypeV128, vecLoaded, []ValueID{ptrSrc}))

	vecSum := irFunc.NewValue(TypeV128, vecBodyBB, NoInstID)
	irFunc.AppendInst(vecBodyBB, newInst(OpVAddI32, TypeV128, vecSum, []ValueID{vecAcc, vecLoaded}))

	stepConst := emitConstI64(irFunc, vecBodyBB, vecLanesI32)
	nextVecIdx := irFunc.NewValue(TypeI64, vecBodyBB, NoInstID)
	irFunc.AppendInst(vecBodyBB, newInst(OpAdd, TypeI64, nextVecIdx, []ValueID{vecIdx, stepConst}))

	jumpBack := newInst(OpJump, TypeVoid, NoValueID, nil)
	jumpBack.Target = vecGuardBB
	jumpBack.TargetArgs = []ValueID{nextVecIdx, vecSum}
	irFunc.AppendInst(vecBodyBB, jumpBack)

	// Horizontal sum of 4 i32 lanes + initial scalar accumulator.
	mergedAcc := emitHorizontalSumI32(irFunc, tailGuardBB, tailVecAcc, loop.initArgs[accPos])

	tailLoopArgs := make([]ValueID, binaryOpArity)
	tailLoopArgs[loop.idxPos] = tailIdx
	tailLoopArgs[accPos] = mergedAcc

	emitTailGuard(
		irFunc, tailGuardBB, tailIdx, loop.limitVal, loop.cmpPred,
		loop.loopBB, tailLoopArgs, loop.exitBB, []ValueID{mergedAcc},
	)
}

func emitHorizontalSumI32(irFunc *Func, blk BlockID, vecVal, initAcc ValueID) ValueID {
	sum := initAcc

	for lane := range uint64(vecLanesI32) {
		laneVal := irFunc.NewValue(TypeI32, blk, NoInstID)
		ext := newInst(OpVExtractLane, TypeI32, laneVal, []ValueID{vecVal})
		ext.ImmInt = lane
		irFunc.AppendInst(blk, ext)

		nextSum := irFunc.NewValue(TypeI32, blk, NoInstID)
		irFunc.AppendInst(blk, newInst(OpAdd, TypeI32, nextSum, []ValueID{sum, laneVal}))
		sum = nextSum
	}

	return sum
}

func emitPreheaderVecEntryGuard(
	irFunc *Func,
	preheader BlockID,
	initIdx, limitVal ValueID,
	cmpPred CmpPred,
	vecGuardBB BlockID,
	vecGuardArgs []ValueID,
	scalarLoopBB BlockID,
	scalarArgs []ValueID,
) {
	canVec := irFunc.NewValue(TypeI8, preheader, NoInstID)
	cmpInst := newInst(OpICmp, TypeI8, canVec, []ValueID{initIdx, limitVal})
	cmpInst.CmpPred = cmpPred
	irFunc.AppendInst(preheader, cmpInst)

	preTerm := &irFunc.Insts[irFunc.Blocks[preheader].Term]
	preTerm.Op = OpBranch
	preTerm.Args = []ValueID{canVec}
	preTerm.Target = vecGuardBB
	preTerm.TargetArgs = vecGuardArgs
	preTerm.ElseTarget = scalarLoopBB

	preTerm.ElseArgs = append([]ValueID(nil), scalarArgs...)
}

func emitVecGuardBlock(
	irFunc *Func,
	guardBB BlockID,
	vecIdx, limitVal ValueID,
	cmpPred CmpPred,
	lanes uint64,
	vecBodyBB, tailGuardBB BlockID,
	tailArgs []ValueID,
) {
	hasRem := irFunc.NewValue(TypeI8, guardBB, NoInstID)
	ltInst := newInst(OpICmp, TypeI8, hasRem, []ValueID{vecIdx, limitVal})
	ltInst.CmpPred = cmpPred
	irFunc.AppendInst(guardBB, ltInst)

	checkRemBB := irFunc.NewBlock()

	guardBr := newInst(OpBranch, TypeVoid, NoValueID, []ValueID{hasRem})
	guardBr.Target = checkRemBB
	guardBr.ElseTarget = tailGuardBB
	guardBr.ElseArgs = tailArgs
	irFunc.AppendInst(guardBB, guardBr)

	rem := irFunc.NewValue(TypeI64, checkRemBB, NoInstID)
	irFunc.AppendInst(checkRemBB, newInst(OpSub, TypeI64, rem, []ValueID{limitVal, vecIdx}))

	lanesVal := emitConstI64(irFunc, checkRemBB, lanes)
	enough := irFunc.NewValue(TypeI8, checkRemBB, NoInstID)
	geInst := newInst(OpICmp, TypeI8, enough, []ValueID{rem, lanesVal})
	geInst.CmpPred = CmpUGe
	irFunc.AppendInst(checkRemBB, geInst)

	remBr := newInst(OpBranch, TypeVoid, NoValueID, []ValueID{enough})
	remBr.Target = vecBodyBB
	remBr.ElseTarget = tailGuardBB

	remBr.ElseArgs = append([]ValueID(nil), tailArgs...)
	irFunc.AppendInst(checkRemBB, remBr)
}

func emitTailGuard(
	irFunc *Func,
	tailGuardBB BlockID,
	tailIdx, limitVal ValueID,
	cmpPred CmpPred,
	scalarLoopBB BlockID,
	scalarArgs []ValueID,
	exitBB BlockID,
	exitArgs []ValueID,
) {
	more := irFunc.NewValue(TypeI8, tailGuardBB, NoInstID)
	cmpInst := newInst(OpICmp, TypeI8, more, []ValueID{tailIdx, limitVal})
	cmpInst.CmpPred = cmpPred
	irFunc.AppendInst(tailGuardBB, cmpInst)

	br := newInst(OpBranch, TypeVoid, NoValueID, []ValueID{more})
	br.Target = scalarLoopBB
	br.TargetArgs = scalarArgs
	br.ElseTarget = exitBB
	br.ElseArgs = exitArgs
	irFunc.AppendInst(tailGuardBB, br)
}

func emitConstI64(irFunc *Func, blk BlockID, val uint64) ValueID {
	valID := irFunc.NewValue(TypeI64, blk, NoInstID)
	inst := newInst(OpConstInt, TypeI64, valID, nil)
	inst.ImmInt = val
	irFunc.AppendInst(blk, inst)

	return valID
}

func emitScaledOffset(irFunc *Func, blk BlockID, idxVal ValueID, elemBytes uint64) ValueID {
	shiftAmt := uint64(shiftI32)
	if elemBytes == elemSizeF64 {
		shiftAmt = shiftF64
	}

	shiftConst := emitConstI64(irFunc, blk, shiftAmt)
	off := irFunc.NewValue(TypeI64, blk, NoInstID)
	irFunc.AppendInst(blk, newInst(OpShl, TypeI64, off, []ValueID{idxVal, shiftConst}))

	return off
}

func emitPtrAdd(irFunc *Func, blk BlockID, basePtr, byteOff ValueID) ValueID {
	res := irFunc.NewValue(TypePtr, blk, NoInstID)
	irFunc.AppendInst(blk, newInst(OpAdd, TypePtr, res, []ValueID{basePtr, byteOff}))

	return res
}
