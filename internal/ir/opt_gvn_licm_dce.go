package ir

// opt_gvn_licm_dce.go implements:
//   - GVN (Dominator-based Global Value Numbering / CSE)
//   - LICM (Loop-Invariant Code Motion)
//   - DSE (Dead Store Elimination)
//   - DCE (Dead Code Elimination + Unused Block Parameter Elimination)

import (
	"cmp"
	"slices"
)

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
	var cache funcAnalysisCache

	return passGVNCached(irFunc, &cache)
}

type gvnUndoEntry struct {
	key     gvnKey
	prev    ValueID
	hadPrev bool
}

func passGVNCached(irFunc *Func, cache *funcAnalysisCache) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	dom := cache.getDom(irFunc)
	domChildren := buildDomTreeChildren(irFunc, dom.idoms, dom.rpoIdx)
	remap := newValueRemap(len(irFunc.Values))

	changed := false
	table := make(map[gvnKey]ValueID, len(irFunc.Insts)/gvnMaxArity+gvnInitialScopeCap)
	undoLog := make([]gvnUndoEntry, 0, gvnInitialScopeCap)

	var visit func(blockID BlockID)

	visit = func(blockID BlockID) {
		undoMark := len(undoLog)

		if gvnProcessBlock(irFunc, blockID, table, &undoLog, remap) {
			changed = true
		}

		for _, child := range domChildren[blockID] {
			visit(child)
		}

		for idx := len(undoLog) - 1; idx >= undoMark; idx-- {
			entry := undoLog[idx]
			if entry.hadPrev {
				table[entry.key] = entry.prev
			} else {
				delete(table, entry.key)
			}
		}

		undoLog = undoLog[:undoMark]
	}

	visit(irFunc.EntryBlock)

	if changed {
		applyValueRemap(irFunc, remap)
	}

	return changed
}

func gvnProcessBlock(
	irFunc *Func,
	blockID BlockID,
	table map[gvnKey]ValueID,
	undoLog *[]gvnUndoEntry,
	remap []ValueID,
) bool {
	changed := false
	blk := &irFunc.Blocks[blockID]
	kept := make([]InstID, 0, len(blk.Insts))

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		for argIdx, arg := range inst.Args {
			inst.Args[argIdx] = resolveValueRemap(remap, arg)
		}

		if isIdentityCopy(irFunc, inst) {
			recordValueRemap(remap, inst.Result, inst.Args[0])

			changed = true

			continue
		}

		key, ok := buildGVNKey(inst)
		if ok {
			if existing, found := table[key]; found {
				recordValueRemap(remap, inst.Result, existing)

				changed = true

				continue
			}

			*undoLog = append(*undoLog, gvnUndoEntry{key: key, prev: NoValueID, hadPrev: false})
			table[key] = inst.Result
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
	var cache funcAnalysisCache

	return passLICMCached(irFunc, &cache)
}

func passLICMCached(irFunc *Func, cache *funcAnalysisCache) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	dom := cache.getDom(irFunc)
	rpo := cache.getRPO(irFunc)
	preds := buildReachablePreds(irFunc, rpo, dom.rpoIdx)
	loopsByHeader := findNaturalLoops(irFunc, rpo, preds, dom)

	// Process inner loops before outer loops in deterministic order.
	headers := sortedLoopHeaders(loopsByHeader, dom.rpoIdx)
	changed := false

	for _, header := range headers {
		loopBlocks := loopsByHeader[header]

		preheader, ok := findLoopPreheader(irFunc, header, loopBlocks, preds, dom)
		if !ok {
			continue
		}

		if hoistLoopInvariants(irFunc, rpo, header, loopBlocks, preheader, dom) {
			changed = true
		}
	}

	return changed
}

func sortedLoopHeaders(loopsByHeader map[BlockID]map[BlockID]bool, rpoIdx []int) []BlockID {
	headers := make([]BlockID, 0, len(loopsByHeader))
	for header := range loopsByHeader {
		headers = append(headers, header)
	}

	slices.SortFunc(headers, func(left, right BlockID) int {
		if len(loopsByHeader[left]) != len(loopsByHeader[right]) {
			return cmp.Compare(len(loopsByHeader[left]), len(loopsByHeader[right]))
		}

		if rpoIdx[left] != rpoIdx[right] {
			return cmp.Compare(rpoIdx[right], rpoIdx[left])
		}

		return cmp.Compare(left, right)
	})

	return headers
}

func findNaturalLoops(
	irFunc *Func,
	rpo []BlockID,
	preds [][]BlockID,
	dom *domTree,
) map[BlockID]map[BlockID]bool {
	loopsByHeader := make(map[BlockID]map[BlockID]bool)

	for _, tail := range rpo {
		for _, header := range irFunc.Successors(tail) {
			if dom.rpoIdx[header] < 0 || !dom.dominates(header, tail) {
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
	dom *domTree,
) (BlockID, bool) {
	preheader := NoBlockID
	outsideCount := 0

	for _, pred := range preds[header] {
		if !loopBlocks[pred] {
			outsideCount++
			preheader = pred
		}
	}

	if outsideCount != 1 || preheader == NoBlockID || !dom.dominates(preheader, header) {
		return NoBlockID, false
	}

	// Ensure preheader only jumps unconditionally to header so hoisted instructions always execute safely.
	preTerm := &irFunc.Insts[irFunc.Blocks[preheader].Term]
	if preTerm.Op != OpJump || preTerm.Target != header {
		return NoBlockID, false
	}

	return preheader, true
}

func collectLoopLatches(
	irFunc *Func,
	rpo []BlockID,
	header BlockID,
	loopBlocks map[BlockID]bool,
) []BlockID {
	latches := make([]BlockID, 0)

	for _, blockID := range rpo {
		if !loopBlocks[blockID] {
			continue
		}

		if slices.Contains(irFunc.Successors(blockID), header) {
			latches = append(latches, blockID)
		}
	}

	return latches
}

func blockDominatesAll(blockID BlockID, targets []BlockID, dom *domTree) bool {
	if len(targets) == 0 {
		return false
	}

	for _, target := range targets {
		if !dom.dominates(blockID, target) {
			return false
		}
	}

	return true
}

func hoistLoopInvariants(
	irFunc *Func,
	rpo []BlockID,
	header BlockID,
	loopBlocks map[BlockID]bool,
	preheader BlockID,
	dom *domTree,
) bool {
	latches := collectLoopLatches(irFunc, rpo, header, loopBlocks)
	changed := false
	hoistedInLoop := true

	for hoistedInLoop {
		hoistedInLoop = false

		for _, blockID := range rpo {
			if !loopBlocks[blockID] || !blockDominatesAll(blockID, latches, dom) {
				continue
			}

			if hoistBlockInvariants(irFunc, blockID, loopBlocks, preheader, dom) {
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
	dom *domTree,
) bool {
	changed := false
	blk := &irFunc.Blocks[blockID]
	kept := make([]InstID, 0, len(blk.Insts))

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if canHoistInst(irFunc, inst, loopBlocks, preheader, dom) {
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

func canHoistInst(irFunc *Func, inst *Inst, loopBlocks map[BlockID]bool, preheader BlockID, dom *domTree) bool {
	if inst.Result == NoValueID || !isPureNoTrap(inst.Op) {
		return false
	}

	for _, arg := range inst.Args {
		defBlk := irFunc.Values[arg].DefBlock
		if loopBlocks[defBlk] {
			return false
		}

		if !dom.dominates(defBlk, preheader) {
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
	var cache funcAnalysisCache

	return passDSECached(irFunc, &cache)
}

func passDSECached(irFunc *Func, cache *funcAnalysisCache) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	rpo := cache.getRPO(irFunc)
	aliasInfo := newBasicAA(nil, irFunc, rpo)
	changed := eliminateOverwrittenStores(irFunc, rpo, aliasInfo)

	if eliminateWriteOnlyStackStores(irFunc, rpo) {
		changed = true
	}

	return changed
}

func eliminateOverwrittenStores(irFunc *Func, rpo []BlockID, aliasInfo *basicAA) bool {
	changed := false

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		deadPos := findOverwrittenStoresInBlock(irFunc, blk, aliasInfo)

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

func findOverwrittenStoresInBlock(irFunc *Func, blk *Block, aliasInfo *basicAA) map[int]bool {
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

		for key := range lastStorePos {
			loc := memLoc(key)
			if aliasInfo.instMayRead(inst, loc) || aliasInfo.instMayModify(inst, loc) {
				delete(lastStorePos, key)
			}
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

// passDCE eliminates unused pure/load instructions and unused non-entry block parameters in O(N) time.
func passDCE(irFunc *Func) bool {
	var cache funcAnalysisCache

	return passDCECached(irFunc, &cache)
}

func passDCECached(irFunc *Func, cache *funcAnalysisCache) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	rpo := cache.getRPO(irFunc)
	useCounts, defInstOf := buildDCEState(irFunc, rpo)
	deadInst := make([]bool, len(irFunc.Insts))
	worklist := collectInitialDeadInsts(irFunc, rpo, useCounts, deadInst)
	changed := drainDCEWorklist(irFunc, useCounts, defInstOf, deadInst, worklist)

	incoming := collectIncomingEdges(irFunc, rpo)

	for {
		paramWork, paramChanged := removeUnusedBlockParamsWorklist(
			irFunc, rpo, incoming, useCounts, defInstOf, deadInst,
		)
		if !paramChanged {
			break
		}

		changed = true

		drainDCEWorklist(irFunc, useCounts, defInstOf, deadInst, paramWork)
	}

	if changed {
		compactDeadInsts(irFunc, rpo, deadInst)
	}

	return changed
}

func buildDCEState(irFunc *Func, rpo []BlockID) ([]int, []InstID) {
	useCounts := make([]int, len(irFunc.Values))
	defInstOf := make([]InstID, len(irFunc.Values))

	for idx := range defInstOf {
		defInstOf[idx] = NoInstID
	}

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		for _, instID := range blk.Insts {
			inst := &irFunc.Insts[instID]
			if inst.Result != NoValueID {
				defInstOf[inst.Result] = instID
			}

			addInstUseCounts(inst, useCounts)
		}

		if blk.Term != NoInstID {
			addInstUseCounts(&irFunc.Insts[blk.Term], useCounts)
		}
	}

	return useCounts, defInstOf
}

func collectInitialDeadInsts(irFunc *Func, rpo []BlockID, useCounts []int, deadInst []bool) []InstID {
	var worklist []InstID

	for _, blockID := range rpo {
		for _, instID := range irFunc.Blocks[blockID].Insts {
			inst := &irFunc.Insts[instID]
			if isRemovableIfUnused(inst.Op) && inst.Result != NoValueID && useCounts[inst.Result] == 0 {
				deadInst[instID] = true

				worklist = append(worklist, instID)
			}
		}
	}

	return worklist
}

func drainDCEWorklist(
	irFunc *Func,
	useCounts []int,
	defInstOf []InstID,
	deadInst []bool,
	worklist []InstID,
) bool {
	changed := len(worklist) > 0

	for len(worklist) > 0 {
		instID := worklist[len(worklist)-1]
		worklist = worklist[:len(worklist)-1]

		for _, arg := range irFunc.Insts[instID].Args {
			worklist = decrementUseAndEnqueue(irFunc, arg, useCounts, defInstOf, deadInst, worklist)
		}
	}

	return changed
}

func decrementUseAndEnqueue(
	irFunc *Func,
	val ValueID,
	useCounts []int,
	defInstOf []InstID,
	deadInst []bool,
	worklist []InstID,
) []InstID {
	if val == NoValueID || int(val) >= len(useCounts) || useCounts[val] <= 0 {
		return worklist
	}

	useCounts[val]--
	if useCounts[val] != 0 {
		return worklist
	}

	defID := defInstOf[val]
	if defID == NoInstID || deadInst[defID] {
		return worklist
	}

	if isRemovableIfUnused(irFunc.Insts[defID].Op) {
		deadInst[defID] = true

		worklist = append(worklist, defID)
	}

	return worklist
}

func removeUnusedBlockParamsWorklist(
	irFunc *Func,
	rpo []BlockID,
	incoming [][]incomingEdgeRef,
	useCounts []int,
	defInstOf []InstID,
	deadInst []bool,
) ([]InstID, bool) {
	var worklist []InstID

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
		dropped := make([]int, 0)

		for idx, pVal := range blk.Params {
			if useCounts[pVal] > 0 {
				keep = append(keep, idx)
			} else {
				dropped = append(dropped, idx)
			}
		}

		if len(dropped) == 0 {
			continue
		}

		for _, ref := range incoming[blockID] {
			edgeArgs := ref.term.TargetArgs
			if ref.isElse {
				edgeArgs = ref.term.ElseArgs
			}

			for _, dIdx := range dropped {
				worklist = decrementUseAndEnqueue(irFunc, edgeArgs[dIdx], useCounts, defInstOf, deadInst, worklist)
			}
		}

		filterBlockParams(blk, incoming[blockID], keep)

		changed = true
	}

	return worklist, changed
}

func compactDeadInsts(irFunc *Func, rpo []BlockID, deadInst []bool) {
	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		kept := make([]InstID, 0, len(blk.Insts))

		for _, instID := range blk.Insts {
			if !deadInst[instID] {
				kept = append(kept, instID)
			}
		}

		blk.Insts = kept
	}
}
