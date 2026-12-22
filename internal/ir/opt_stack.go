package ir

import "slices"

// passOptimizeStackSlots eliminates redundant stack-to-stack OpMemCopy chains,
// promotes single-block local aggregate builds directly into sret parameters (NRVO),
// and compacts dead StackSlots left behind by SROA, DSE, and inlining.
func passOptimizeStackSlots(irFunc *Func) bool {
	if irFunc == nil || irFunc.IsExtern || len(irFunc.Blocks) == 0 || len(irFunc.StackSlots) == 0 {
		return false
	}

	changed := false

	for passForwardMemCopyChains(irFunc) {
		changed = true
	}

	if passDirectSRetConstruction(irFunc) {
		changed = true
	}

	if passCompactStackSlots(irFunc) {
		changed = true
	}

	return changed
}

// passForwardMemCopyChains collapses intra-block copy chains of the form:
//
//	vB = StackAddr(slotB)
//	MemCopy(dst=vB, src=vA, size=N)
//	... (pure instructions only) ...
//	MemCopy(dst=vC, src=vB, size=N)
//
// when slotB is referenced ONLY by these two instructions (no other OpStackAddr or uses),
// rewriting the second copy to MemCopy(dst=vC, src=vA, size=N) and deleting the first copy.
func passForwardMemCopyChains(irFunc *Func) bool {
	rpo := computeRPO(irFunc)
	slotAddrCount, valSlot := collectStackSlotRefs(irFunc, rpo)
	useLists := irFunc.EnsureUseLists()
	changed := false

	for _, blkID := range rpo {
		blk := &irFunc.Blocks[blkID]
		if forwardBlockMemCopyChains(irFunc, blk, slotAddrCount, valSlot, useLists) {
			changed = true
		}
	}

	if changed {
		irFunc.InvalidateUseLists()
	}

	return changed
}

func collectStackSlotRefs(irFunc *Func, rpo []BlockID) ([]int, map[ValueID]StackSlotID) {
	slotAddrCount := make([]int, len(irFunc.StackSlots))
	valSlot := make(map[ValueID]StackSlotID)

	for _, blkID := range rpo {
		for _, instID := range irFunc.Blocks[blkID].Insts {
			inst := &irFunc.Insts[instID]
			if inst.Op == OpStackAddr && int(inst.SlotID) < len(slotAddrCount) {
				slotAddrCount[inst.SlotID]++
				valSlot[inst.Result] = inst.SlotID
			}
		}
	}

	return slotAddrCount, valSlot
}

func forwardBlockMemCopyChains(
	irFunc *Func,
	blk *Block,
	slotAddrCount []int,
	valSlot map[ValueID]StackSlotID,
	useLists [][]InstID,
) bool {
	changed := false
	deleted := make(map[InstID]bool)

	for idx, instID := range blk.Insts {
		if deleted[instID] {
			continue
		}

		inst := &irFunc.Insts[instID]
		if inst.Op != OpMemCopy || len(inst.Args) != 2 {
			continue
		}

		dstVal := inst.Args[0]
		slotID, isSlot := valSlot[dstVal]

		if !isSlot || slotAddrCount[slotID] != 1 || len(useLists[dstVal]) != 2 {
			continue
		}

		nextIdx := findNextDirectCopyConsumer(irFunc, blk, idx, instID, dstVal, inst.ImmInt)
		if nextIdx < 0 {
			continue
		}

		nextInst := &irFunc.Insts[blk.Insts[nextIdx]]
		nextInst.Args[1] = inst.Args[1]
		deleted[instID] = true
		changed = true
	}

	if changed {
		filterDeletedBlockInsts(blk, deleted)
	}

	return changed
}

func findNextDirectCopyConsumer(
	irFunc *Func,
	blk *Block,
	startIdx int,
	firstInstID InstID,
	tmpVal ValueID,
	copySize uint64,
) int {
	for scan := startIdx + 1; scan < len(blk.Insts); scan++ {
		candID := blk.Insts[scan]
		cand := &irFunc.Insts[candID]

		if cand.Op == OpMemCopy && len(cand.Args) == 2 &&
			cand.Args[1] == tmpVal && cand.Args[0] != tmpVal &&
			cand.ImmInt == copySize && candID != firstInstID {
			return scan
		}

		if !isPureBetweenCopies(cand.Op) {
			return -1
		}
	}

	return -1
}

func isPureBetweenCopies(instOp Op) bool {
	ops := [...]bool{
		OpConstInt:   true,
		OpConstFloat: true,
		OpStackAddr:  true,
		OpDataAddr:   true,
		OpGlobalAddr: true,
		OpFuncAddr:   true,
		OpCopy:       true,
		OpAdd:        true,
		OpSub:        true,
	}

	return int(instOp) < len(ops) && ops[instOp]
}

// passDirectSRetConstruction performs sound single-block NRVO: if an entry pointer parameter
// `sretVal` is ONLY used as `OpMemCopy(dst=sretVal, src=StackAddr(slotA), size=slotA.Size)`
// followed immediately by `OpReturn(sretVal)`, and `slotA` is only referenced within that same
// return block without escaping or reading non-local memory, every `OpStackAddr(slotA)` in that
// block is redirected directly to `sretVal` and the `OpMemCopy` is deleted.
func passDirectSRetConstruction(irFunc *Func) bool {
	sretVal, ok := findPureSRetParam(irFunc)
	if !ok {
		return false
	}

	rpo := computeRPO(irFunc)
	slotBlocks, valSlot := collectSlotBlockOwners(irFunc, rpo)
	changed := false

	for _, blkID := range rpo {
		blk := &irFunc.Blocks[blkID]
		if promoteBlockSRetBuild(irFunc, blkID, blk, sretVal, slotBlocks, valSlot) {
			changed = true
		}
	}

	if changed {
		irFunc.InvalidateUseLists()
	}

	return changed
}

func findPureSRetParam(irFunc *Func) (ValueID, bool) {
	entryBlk := &irFunc.Blocks[irFunc.EntryBlock]
	if len(entryBlk.Params) == 0 || len(irFunc.ReturnTypes) != 1 || irFunc.ReturnTypes[0] != TypePtr {
		return NoValueID, false
	}

	sretVal := entryBlk.Params[0]
	if irFunc.Values[sretVal].Type != TypePtr {
		return NoValueID, false
	}

	useLists := irFunc.EnsureUseLists()
	if len(useLists[sretVal]) == 0 {
		return NoValueID, false
	}

	for _, useInstID := range useLists[sretVal] {
		if !isAllowedSRetUse(&irFunc.Insts[useInstID], sretVal) {
			return NoValueID, false
		}
	}

	return sretVal, true
}

func isAllowedSRetUse(inst *Inst, sretVal ValueID) bool {
	if inst.Op == OpReturn && len(inst.Args) == 1 && inst.Args[0] == sretVal {
		return true
	}

	return inst.Op == OpMemCopy && len(inst.Args) == 2 && inst.Args[0] == sretVal && inst.Args[1] != sretVal
}

func collectSlotBlockOwners(irFunc *Func, rpo []BlockID) ([]int, map[ValueID]StackSlotID) {
	const (
		ownerNone  = -1
		ownerMulti = -2
	)

	slotOwner := make([]int, len(irFunc.StackSlots))
	for idx := range slotOwner {
		slotOwner[idx] = ownerNone
	}

	valSlot := make(map[ValueID]StackSlotID)

	for _, blkID := range rpo {
		for _, instID := range irFunc.Blocks[blkID].Insts {
			inst := &irFunc.Insts[instID]
			if inst.Op != OpStackAddr || int(inst.SlotID) >= len(slotOwner) {
				continue
			}

			valSlot[inst.Result] = inst.SlotID

			switch slotOwner[inst.SlotID] {
			case ownerNone:
				slotOwner[inst.SlotID] = int(blkID)
			case int(blkID):
			default:
				slotOwner[inst.SlotID] = ownerMulti
			}
		}
	}

	return slotOwner, valSlot
}

func promoteBlockSRetBuild(
	irFunc *Func,
	blkID BlockID,
	blk *Block,
	sretVal ValueID,
	slotOwner []int,
	valSlot map[ValueID]StackSlotID,
) bool {
	copyPos, srcSlot, ok := findPromotableSRetCopy(irFunc, blkID, blk, sretVal, slotOwner, valSlot)
	if !ok {
		return false
	}

	if !isBlockSRetPromotionSafe(irFunc, blk, copyPos, srcSlot, valSlot) {
		return false
	}

	for idx := range copyPos {
		inst := &irFunc.Insts[blk.Insts[idx]]
		if inst.Op == OpStackAddr && inst.SlotID == srcSlot {
			inst.Op = OpCopy
			inst.SlotID = 0
			inst.Args = []ValueID{sretVal}
		}
	}

	blk.Insts = append(blk.Insts[:copyPos], blk.Insts[copyPos+1:]...)

	return true
}

func findPromotableSRetCopy(
	irFunc *Func,
	blkID BlockID,
	blk *Block,
	sretVal ValueID,
	slotOwner []int,
	valSlot map[ValueID]StackSlotID,
) (int, StackSlotID, bool) {
	if blk.Term == NoInstID {
		return -1, 0, false
	}

	term := &irFunc.Insts[blk.Term]
	if term.Op != OpReturn || len(term.Args) != 1 || term.Args[0] != sretVal {
		return -1, 0, false
	}

	copyPos := findTerminalSRetCopy(irFunc, blk, sretVal)
	if copyPos < 0 {
		return -1, 0, false
	}

	copyInst := &irFunc.Insts[blk.Insts[copyPos]]
	srcSlot, isSlot := valSlot[copyInst.Args[1]]

	if !isSlot || slotOwner[srcSlot] != int(blkID) || irFunc.StackSlots[srcSlot].Size != copyInst.ImmInt {
		return -1, 0, false
	}

	return copyPos, srcSlot, true
}

func findTerminalSRetCopy(irFunc *Func, blk *Block, sretVal ValueID) int {
	for idx, instID := range slices.Backward(blk.Insts) {
		inst := &irFunc.Insts[instID]
		if inst.Op == OpMemCopy && len(inst.Args) == 2 && inst.Args[0] == sretVal {
			return idx
		}

		if !isPureBetweenCopies(inst.Op) {
			return -1
		}
	}

	return -1
}

func isBlockSRetPromotionSafe(
	irFunc *Func,
	blk *Block,
	copyPos int,
	srcSlot StackSlotID,
	valSlot map[ValueID]StackSlotID,
) bool {
	firstAddr := -1
	derived := make(map[ValueID]bool)
	localPtrs := make(map[ValueID]bool, len(valSlot))

	for valID := range valSlot {
		localPtrs[valID] = true
	}

	for idx := range copyPos {
		inst := &irFunc.Insts[blk.Insts[idx]]
		if isTargetSlotAddr(inst, srcSlot) {
			if firstAddr < 0 {
				firstAddr = idx
			}

			derived[inst.Result] = true
			localPtrs[inst.Result] = true

			continue
		}

		trackLocalPtrPropagation(inst, localPtrs)

		if firstAddr >= 0 && !checkSafeInstBeforeSRetCopy(inst, derived, localPtrs) {
			return false
		}
	}

	return firstAddr >= 0
}

func isTargetSlotAddr(inst *Inst, srcSlot StackSlotID) bool {
	return inst.Op == OpStackAddr && inst.SlotID == srcSlot
}

func trackLocalPtrPropagation(inst *Inst, localPtrs map[ValueID]bool) {
	if inst.Result == NoValueID {
		return
	}

	if inst.Op == OpStackAddr || ((inst.Op == OpCopy || inst.Op == OpAdd) && instUsesAny(inst, localPtrs)) {
		localPtrs[inst.Result] = true
	}
}

func checkSafeInstBeforeSRetCopy(inst *Inst, derived, localPtrs map[ValueID]bool) bool {
	if handled, safe := checkSafeSRetPtrOp(inst, derived); handled {
		return safe
	}

	if handled, safe := checkSafeSRetMemOp(inst, derived, localPtrs); handled {
		return safe
	}

	if isPureBetweenCopies(inst.Op) || isPureScalarAluOp(inst.Op) {
		return !instUsesAny(inst, derived)
	}

	return false
}

func checkSafeSRetPtrOp(inst *Inst, derived map[ValueID]bool) (bool, bool) {
	if inst.Op == OpCopy {
		if len(inst.Args) == 1 && derived[inst.Args[0]] {
			derived[inst.Result] = true
		}

		return true, true
	}

	if inst.Op == OpAdd {
		if len(inst.Args) == 2 && (derived[inst.Args[0]] || derived[inst.Args[1]]) {
			derived[inst.Result] = true
		}

		return true, true
	}

	return false, false
}

func checkSafeSRetMemOp(inst *Inst, derived, localPtrs map[ValueID]bool) (bool, bool) {
	if inst.Op == OpStore {
		return true, len(inst.Args) == 2 && !derived[inst.Args[1]]
	}

	if inst.Op == OpLoad {
		return true, len(inst.Args) == 1 && (derived[inst.Args[0]] || localPtrs[inst.Args[0]])
	}

	if inst.Op == OpMemZero {
		return true, true
	}

	if inst.Op == OpMemCopy {
		return true, len(inst.Args) == 2 && (derived[inst.Args[1]] || localPtrs[inst.Args[1]])
	}

	return false, false
}

func isPureScalarAluOp(instOp Op) bool {
	ops := [...]bool{
		OpMul: true, OpAnd: true, OpOr: true, OpXor: true,
		OpShl: true, OpLShr: true, OpAShr: true, OpBitNot: true,
		OpZExt: true, OpSExt: true, OpTrunc: true, OpBitCast: true,
		OpICmp: true, OpFCmp: true,
	}

	return int(instOp) < len(ops) && ops[instOp]
}

func instUsesAny(inst *Inst, set map[ValueID]bool) bool {
	for _, arg := range inst.Args {
		if set[arg] {
			return true
		}
	}

	return false
}

func filterDeletedBlockInsts(blk *Block, deleted map[InstID]bool) {
	kept := blk.Insts[:0]

	for _, instID := range blk.Insts {
		if !deleted[instID] {
			kept = append(kept, instID)
		}
	}

	blk.Insts = kept
}

// passCompactStackSlots removes unreferenced StackSlots and remaps surviving OpStackAddr IDs.
func passCompactStackSlots(irFunc *Func) bool {
	numSlots := len(irFunc.StackSlots)
	if numSlots == 0 {
		return false
	}

	rpo := computeRPO(irFunc)
	used := markUsedStackSlots(irFunc, rpo, numSlots)

	remap := make([]StackSlotID, numSlots)
	compacted := make([]StackSlot, 0, numSlots)

	for oldIdx, slot := range irFunc.StackSlots {
		if !used[oldIdx] {
			continue
		}

		newID := StackSlotID(clampUint32(len(compacted)))
		remap[oldIdx] = newID
		slot.ID = newID
		compacted = append(compacted, slot)
	}

	if len(compacted) == numSlots {
		return false
	}

	irFunc.StackSlots = compacted
	remapStackSlotIDs(irFunc, rpo, remap)

	return true
}

func markUsedStackSlots(irFunc *Func, rpo []BlockID, numSlots int) []bool {
	used := make([]bool, numSlots)

	for _, blkID := range rpo {
		for _, instID := range irFunc.Blocks[blkID].Insts {
			inst := &irFunc.Insts[instID]
			if inst.Op == OpStackAddr && int(inst.SlotID) < numSlots {
				used[inst.SlotID] = true
			}
		}
	}

	return used
}

func remapStackSlotIDs(irFunc *Func, rpo []BlockID, remap []StackSlotID) {
	for _, blkID := range rpo {
		for _, instID := range irFunc.Blocks[blkID].Insts {
			inst := &irFunc.Insts[instID]
			if inst.Op == OpStackAddr {
				inst.SlotID = remap[inst.SlotID]
			}
		}
	}
}
