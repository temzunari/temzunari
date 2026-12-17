package ir

// opt_gvn_licm_dce.go implements:
//   - GVN (Dominator-based Global Value Numbering / CSE)
//   - LICM (Loop-Invariant Code Motion)
//   - DSE (Dead Store Elimination)
//   - DCE (Dead Code Elimination + Unused Block Parameter Elimination)

import "slices"

const (
	gvnInitialScopeCap = 16
	gvnMaxArity        = 2
)

type gvnKey struct {
	op      Op
	typ     Type
	arg0    ValueID
	arg1    ValueID
	imm     uint64
	pred    CmpPred
	dataID  DataID
	slotID  StackSlotID
	callee  FuncID
	runtime string
}

// passGVN eliminates redundant pure computations dominated by an identical computation.
func passGVN(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	idoms, rpoIdx := computeDominators(irFunc)
	domChildren := buildDomTreeChildren(irFunc, idoms, rpoIdx)

	changed := false
	scopes := make([]map[gvnKey]ValueID, 0, gvnInitialScopeCap)

	lookup := func(key gvnKey) (ValueID, bool) {
		for _, scope := range slices.Backward(scopes) {
			if val, ok := scope[key]; ok {
				return val, true
			}
		}

		return NoValueID, false
	}

	var visit func(blockID BlockID)

	visit = func(blockID BlockID) {
		curScope := make(map[gvnKey]ValueID)
		scopes = append(scopes, curScope)

		if gvnProcessBlock(irFunc, blockID, curScope, lookup) {
			changed = true
		}

		for _, child := range domChildren[blockID] {
			visit(child)
		}

		scopes = scopes[:len(scopes)-1]
	}

	visit(irFunc.EntryBlock)

	return changed
}

func gvnProcessBlock(
	irFunc *Func,
	blockID BlockID,
	curScope map[gvnKey]ValueID,
	lookup func(gvnKey) (ValueID, bool),
) bool {
	changed := false
	blk := &irFunc.Blocks[blockID]
	kept := make([]InstID, 0, len(blk.Insts))

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if isIdentityCopy(irFunc, inst) {
			replaceAllUses(irFunc, inst.Result, inst.Args[0])

			changed = true

			continue
		}

		key, ok := buildGVNKey(inst)
		if ok {
			if existing, found := lookup(key); found {
				replaceAllUses(irFunc, inst.Result, existing)

				changed = true

				continue
			}

			curScope[key] = inst.Result
		}

		kept = append(kept, instID)
	}

	blk.Insts = kept

	return changed
}

func isIdentityCopy(irFunc *Func, inst *Inst) bool {
	return inst.Op == OpCopy &&
		inst.Result != NoValueID &&
		irFunc.Values[inst.Result].Type == irFunc.Values[inst.Args[0]].Type
}

func buildGVNKey(inst *Inst) (gvnKey, bool) {
	if inst.Result == NoValueID || !isPureNoTrap(inst.Op) || len(inst.Args) > gvnMaxArity {
		var zero gvnKey

		return zero, false
	}

	arg0, arg1 := NoValueID, NoValueID
	if len(inst.Args) >= 1 {
		arg0 = inst.Args[0]
	}

	if len(inst.Args) >= gvnMaxArity {
		arg1 = inst.Args[1]
		if isCommutativeOp(inst.Op) && arg0 > arg1 {
			arg0, arg1 = arg1, arg0
		}
	}

	return gvnKey{
		op:      inst.Op,
		typ:     inst.Type,
		arg0:    arg0,
		arg1:    arg1,
		imm:     inst.ImmInt,
		pred:    inst.CmpPred,
		dataID:  inst.DataID,
		slotID:  inst.SlotID,
		callee:  inst.Callee,
		runtime: inst.RuntimeSym,
	}, true
}

// passLICM hoists pure loop-invariant instructions out of natural loops into a dominating preheader.
func passLICM(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	idoms, rpoIdx := computeDominators(irFunc)
	rpo := computeRPO(irFunc)
	preds := buildReachablePreds(irFunc, rpo, rpoIdx)
	loopsByHeader := findNaturalLoops(irFunc, rpo, preds, idoms, rpoIdx)

	changed := false

	for header, loopBlocks := range loopsByHeader {
		preheader, ok := findLoopPreheader(irFunc, header, loopBlocks, preds, idoms)
		if !ok {
			continue
		}

		if hoistLoopInvariants(irFunc, rpo, loopBlocks, preheader, idoms) {
			changed = true
		}
	}

	return changed
}

func findNaturalLoops(
	irFunc *Func,
	rpo []BlockID,
	preds [][]BlockID,
	idoms, rpoIdx []int,
) map[BlockID]map[BlockID]bool {
	loopsByHeader := make(map[BlockID]map[BlockID]bool)

	for _, tail := range rpo {
		for _, header := range irFunc.Successors(tail) {
			if rpoIdx[header] < 0 || !dominates(header, tail, idoms) {
				continue
			}

			loopSet := loopsByHeader[header]
			if loopSet == nil {
				loopSet = make(map[BlockID]bool)
				loopsByHeader[header] = loopSet
			}

			collectNaturalLoop(header, tail, preds, loopSet)
		}
	}

	return loopsByHeader
}

func findLoopPreheader(
	irFunc *Func,
	header BlockID,
	loopBlocks map[BlockID]bool,
	preds [][]BlockID,
	idoms []int,
) (BlockID, bool) {
	preheader := NoBlockID
	outsideCount := 0

	for _, pred := range preds[header] {
		if !loopBlocks[pred] {
			outsideCount++
			preheader = pred
		}
	}

	if outsideCount != 1 || preheader == NoBlockID || !dominates(preheader, header, idoms) {
		return NoBlockID, false
	}

	// Ensure preheader only jumps unconditionally to header so hoisted instructions always execute safely.
	preTerm := &irFunc.Insts[irFunc.Blocks[preheader].Term]
	if preTerm.Op != OpJump || preTerm.Target != header {
		return NoBlockID, false
	}

	return preheader, true
}

func hoistLoopInvariants(
	irFunc *Func,
	rpo []BlockID,
	loopBlocks map[BlockID]bool,
	preheader BlockID,
	idoms []int,
) bool {
	changed := false
	hoistedInLoop := true

	for hoistedInLoop {
		hoistedInLoop = false

		for _, blockID := range rpo {
			if !loopBlocks[blockID] {
				continue
			}

			if hoistBlockInvariants(irFunc, blockID, loopBlocks, preheader, idoms) {
				hoistedInLoop = true
				changed = true
			}
		}
	}

	return changed
}

func hoistBlockInvariants(
	irFunc *Func,
	blockID BlockID,
	loopBlocks map[BlockID]bool,
	preheader BlockID,
	idoms []int,
) bool {
	changed := false
	blk := &irFunc.Blocks[blockID]
	kept := make([]InstID, 0, len(blk.Insts))

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if canHoistInst(irFunc, inst, loopBlocks, preheader, idoms) {
			irFunc.Blocks[preheader].Insts = append(irFunc.Blocks[preheader].Insts, instID)
			if inst.Result != NoValueID {
				irFunc.Values[inst.Result].DefBlock = preheader
			}

			changed = true

			continue
		}

		kept = append(kept, instID)
	}

	blk.Insts = kept

	return changed
}

func collectNaturalLoop(header, tail BlockID, preds [][]BlockID, loopSet map[BlockID]bool) {
	loopSet[header] = true
	if loopSet[tail] {
		return
	}

	work := []BlockID{tail}
	loopSet[tail] = true

	for len(work) > 0 {
		curr := work[len(work)-1]
		work = work[:len(work)-1]

		for _, pred := range preds[curr] {
			if !loopSet[pred] {
				loopSet[pred] = true

				work = append(work, pred)
			}
		}
	}
}

func canHoistInst(irFunc *Func, inst *Inst, loopBlocks map[BlockID]bool, preheader BlockID, idoms []int) bool {
	if inst.Result == NoValueID || !isPureNoTrap(inst.Op) {
		return false
	}

	for _, arg := range inst.Args {
		defBlk := irFunc.Values[arg].DefBlock
		if loopBlocks[defBlk] {
			return false
		}

		if !dominates(defBlk, preheader, idoms) {
			return false
		}
	}

	return true
}

type dseStoreKey struct {
	base   ValueID
	offset uint64
	size   uint64
}

// passDSE removes intra-block overwritten stores and stores to write-only non-escaping StackSlots.
func passDSE(irFunc *Func) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	rpo := computeRPO(irFunc)
	changed := eliminateOverwrittenStores(irFunc, rpo)

	if eliminateWriteOnlyStackStores(irFunc, rpo) {
		changed = true
	}

	return changed
}

func isStoreBarrierOp(op Op) bool {
	return op == OpLoad || op == OpMemCopy || op == OpMemZero ||
		op == OpCall || op == OpCallIndirect || op == OpCallRuntime
}

func eliminateOverwrittenStores(irFunc *Func, rpo []BlockID) bool {
	changed := false

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		deadPos := findOverwrittenStoresInBlock(irFunc, blk)

		if len(deadPos) == 0 {
			continue
		}

		kept := make([]InstID, 0, len(blk.Insts)-len(deadPos))

		for pos, instID := range blk.Insts {
			if !deadPos[pos] {
				kept = append(kept, instID)
			}
		}

		blk.Insts = kept
		changed = true
	}

	return changed
}

func findOverwrittenStoresInBlock(irFunc *Func, blk *Block) map[int]bool {
	lastStorePos := make(map[dseStoreKey]int)
	deadPos := make(map[int]bool)

	for pos, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if inst.Op == OpStore {
			key := dseStoreKey{
				base:   inst.Args[0],
				offset: inst.ImmInt,
				size:   irFunc.Values[inst.Args[1]].Type.ByteSize(),
			}
			if prevPos, ok := lastStorePos[key]; ok {
				deadPos[prevPos] = true
			}

			lastStorePos[key] = pos

			continue
		}

		if isStoreBarrierOp(inst.Op) {
			clear(lastStorePos)
		}
	}

	return deadPos
}

func eliminateWriteOnlyStackStores(irFunc *Func, rpo []BlockID) bool {
	if len(irFunc.StackSlots) == 0 {
		return false
	}

	slotAddr := collectDirectStackSlotAddrs(irFunc, rpo)
	slotReadOrEscaped := markReadOrEscapedStackSlots(irFunc, rpo, slotAddr)
	changed := false

	for _, blockID := range rpo {
		if pruneWriteOnlySlotInsts(irFunc, blockID, slotAddr, slotReadOrEscaped) {
			changed = true
		}
	}

	return changed
}

func collectDirectStackSlotAddrs(irFunc *Func, rpo []BlockID) map[ValueID]StackSlotID {
	slotAddr := make(map[ValueID]StackSlotID)

	for _, blockID := range rpo {
		for _, instID := range irFunc.Blocks[blockID].Insts {
			inst := &irFunc.Insts[instID]
			if inst.Op == OpStackAddr {
				slotAddr[inst.Result] = inst.SlotID
			}
		}
	}

	return slotAddr
}

func markReadOrEscapedStackSlots(
	irFunc *Func,
	rpo []BlockID,
	slotAddr map[ValueID]StackSlotID,
) []bool {
	slotReadOrEscaped := make([]bool, len(irFunc.StackSlots))

	markList := func(vals []ValueID) {
		for _, arg := range vals {
			if sid, ok := slotAddr[arg]; ok {
				slotReadOrEscaped[sid] = true
			}
		}
	}

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		for _, instID := range blk.Insts {
			inst := &irFunc.Insts[instID]
			if inst.Op == OpStore {
				markList(inst.Args[1:2])

				continue
			}

			if inst.Op == OpMemZero {
				continue
			}

			markList(inst.Args)
		}

		if blk.Term != NoInstID {
			term := &irFunc.Insts[blk.Term]
			markList(term.Args)
			markList(term.TargetArgs)
			markList(term.ElseArgs)
		}
	}

	return slotReadOrEscaped
}

func pruneWriteOnlySlotInsts(
	irFunc *Func,
	blockID BlockID,
	slotAddr map[ValueID]StackSlotID,
	slotReadOrEscaped []bool,
) bool {
	changed := false
	blk := &irFunc.Blocks[blockID]
	kept := make([]InstID, 0, len(blk.Insts))

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if inst.Op == OpStore || inst.Op == OpMemZero {
			if sid, ok := slotAddr[inst.Args[0]]; ok && !slotReadOrEscaped[sid] {
				changed = true

				continue
			}
		}

		kept = append(kept, instID)
	}

	blk.Insts = kept

	return changed
}

// passDCE eliminates unused pure/load instructions and unused non-entry block parameters.
func passDCE(irFunc *Func) bool {
	changed := false

	for {
		useCounts := computeUseCounts(irFunc)
		rpo := computeRPO(irFunc)
		iterChanged := eliminateUnusedInsts(irFunc, useCounts, rpo)

		if removeUnusedBlockParams(irFunc, useCounts, rpo) {
			iterChanged = true
		}

		if !iterChanged {
			break
		}

		changed = true
	}

	return changed
}

func eliminateUnusedInsts(irFunc *Func, useCounts []int, rpo []BlockID) bool {
	changed := false

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		kept := make([]InstID, 0, len(blk.Insts))

		for _, instID := range blk.Insts {
			inst := &irFunc.Insts[instID]
			if isRemovableIfUnused(inst.Op) && inst.Result != NoValueID && useCounts[inst.Result] == 0 {
				changed = true

				continue
			}

			kept = append(kept, instID)
		}

		blk.Insts = kept
	}

	return changed
}

func removeUnusedBlockParams(irFunc *Func, useCounts []int, rpo []BlockID) bool {
	incoming := collectIncomingEdges(irFunc, rpo)
	changed := false

	for _, blockID := range rpo {
		if blockID == irFunc.EntryBlock {
			continue
		}

		blk := &irFunc.Blocks[blockID]
		if len(blk.Params) == 0 {
			continue
		}

		keep := make([]int, 0, len(blk.Params))

		for idx, pVal := range blk.Params {
			if useCounts[pVal] > 0 {
				keep = append(keep, idx)
			}
		}

		if len(keep) == len(blk.Params) {
			continue
		}

		filterBlockParams(blk, incoming[blockID], keep)

		changed = true
	}

	return changed
}
