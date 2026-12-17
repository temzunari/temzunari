package ir

import "slices"

const (
	inlineMaxCalleeInsts = 36
	inlineMaxCalleeBlks  = 8
	inlineMaxCallerInsts = 400
)

// passInlining inlines small non-recursive functions directly at their call sites.
func passInlining(mod *Module) bool {
	changed := false

	for _, caller := range mod.Funcs {
		if caller == nil || caller.IsExtern || len(caller.Blocks) == 0 {
			continue
		}

		if inlineIntoFunc(mod, caller) {
			changed = true
		}
	}

	return changed
}

func inlineIntoFunc(mod *Module, caller *Func) bool {
	changed := false
	// Limit inlining iterations per caller to prevent code explosion.
	const maxSitesPerCaller = 16

	for range maxSitesPerCaller {
		if len(caller.Insts) > inlineMaxCallerInsts {
			break
		}

		if !inlineOneCallSite(mod, caller) {
			break
		}

		changed = true
	}

	return changed
}

func inlineOneCallSite(mod *Module, caller *Func) bool {
	rpo := computeRPO(caller)

	for _, blockID := range rpo {
		block := &caller.Blocks[blockID]
		for pos, instID := range block.Insts {
			inst := &caller.Insts[instID]
			if inst.Op != OpCall || !shouldInlineCall(mod, caller, inst.Callee) {
				continue
			}

			inlineCallSite(caller, blockID, pos, mod.Funcs[inst.Callee])

			return true
		}
	}

	return false
}

func shouldInlineCall(mod *Module, caller *Func, calleeID FuncID) bool {
	if int(calleeID) >= len(mod.Funcs) {
		return false
	}

	callee := mod.Funcs[calleeID]
	if callee == nil || callee.IsExtern || callee == caller || len(callee.Blocks) == 0 {
		return false
	}

	if len(callee.Blocks) > inlineMaxCalleeBlks {
		return false
	}

	instCount, isRecursive := countCalleeInstsAndCheckRecursion(callee, calleeID)

	return !isRecursive && instCount <= inlineMaxCalleeInsts
}

func countCalleeInstsAndCheckRecursion(callee *Func, calleeID FuncID) (int, bool) {
	instCount := 0

	for _, blockID := range computeRPO(callee) {
		blk := &callee.Blocks[blockID]
		instCount += len(blk.Insts) + 1

		for _, instID := range blk.Insts {
			inst := &callee.Insts[instID]
			if inst.Op == OpCall && inst.Callee == calleeID {
				return 0, true
			}
		}
	}

	return instCount, false
}

func inlineCallSite(caller *Func, callBB BlockID, callPos int, callee *Func) {
	callInst := caller.Insts[caller.Blocks[callBB].Insts[callPos]]
	contBB, retVals := splitCallerBlockForInline(caller, callBB, callPos, callInst, callee)
	slotMap := cloneCalleeStackSlots(caller, callee)
	calleeRPO := computeRPO(callee)
	blkMap, valMap := allocateInlinedBlocksAndValues(caller, callee, calleeRPO, callInst.Args)

	cloneCalleeBlocks(caller, callee, calleeRPO, contBB, len(retVals) > 0, blkMap, valMap, slotMap)

	// Jump from callBB into cloned callee entry.
	entryJump := newInst(OpJump, TypeVoid, NoValueID, nil)
	entryJump.Target = blkMap[callee.EntryBlock]
	caller.AppendInst(callBB, entryJump)
}

func splitCallerBlockForInline(
	caller *Func,
	callBB BlockID,
	callPos int,
	callInst Inst,
	callee *Func,
) (BlockID, []ValueID) {
	tailInsts := append([]InstID(nil), caller.Blocks[callBB].Insts[callPos+1:]...)
	origTerm := caller.Blocks[callBB].Term
	caller.Blocks[callBB].Insts = caller.Blocks[callBB].Insts[:callPos]
	caller.Blocks[callBB].Term = NoInstID

	contBB := caller.NewBlock()

	retVals := make([]ValueID, 0, len(callee.ReturnTypes))
	if callInst.Result != NoValueID {
		retVals = append(retVals, callInst.Result)
		retVals = append(retVals, callInst.ExtraResults...)
	}

	for idx, oldRet := range retVals {
		newParam := caller.NewBlockParam(contBB, callee.ReturnTypes[idx])
		replaceAllUses(caller, oldRet, newParam)
	}

	for _, tid := range tailInsts {
		tInst := &caller.Insts[tid]
		if tInst.Result != NoValueID {
			caller.Values[tInst.Result].DefBlock = contBB
		}

		for _, extra := range tInst.ExtraResults {
			caller.Values[extra].DefBlock = contBB
		}
	}

	caller.Blocks[contBB].Insts = tailInsts
	caller.Blocks[contBB].Term = origTerm

	return contBB, retVals
}

func cloneCalleeStackSlots(caller, callee *Func) map[StackSlotID]StackSlotID {
	slotMap := make(map[StackSlotID]StackSlotID, len(callee.StackSlots))
	for _, slot := range callee.StackSlots {
		slotMap[slot.ID] = caller.NewStackSlot(slot.Size, slot.Align)
	}

	return slotMap
}

func allocateInlinedBlocksAndValues(
	caller, callee *Func,
	calleeRPO []BlockID,
	callArgs []ValueID,
) (map[BlockID]BlockID, map[ValueID]ValueID) {
	blkMap := make(map[BlockID]BlockID, len(calleeRPO))
	valMap := make(map[ValueID]ValueID, len(callee.Values))

	for _, cBB := range calleeRPO {
		newBB := caller.NewBlock()
		blkMap[cBB] = newBB

		if cBB == callee.EntryBlock {
			for pIdx, pVal := range callee.Blocks[cBB].Params {
				valMap[pVal] = callArgs[pIdx]
			}
		} else {
			for _, pVal := range callee.Blocks[cBB].Params {
				valMap[pVal] = caller.NewBlockParam(newBB, callee.Values[pVal].Type)
			}
		}
	}

	for _, cBB := range calleeRPO {
		newBB := blkMap[cBB]

		for _, cInstID := range callee.Blocks[cBB].Insts {
			cInst := &callee.Insts[cInstID]
			if cInst.Result != NoValueID {
				valMap[cInst.Result] = caller.NewValue(callee.Values[cInst.Result].Type, newBB, NoInstID)
			}

			for _, extra := range cInst.ExtraResults {
				valMap[extra] = caller.NewValue(callee.Values[extra].Type, newBB, NoInstID)
			}
		}
	}

	return blkMap, valMap
}

func remapValueList(src []ValueID, valMap map[ValueID]ValueID) []ValueID {
	if len(src) == 0 {
		return nil
	}

	out := make([]ValueID, len(src))
	for idx, val := range src {
		out[idx] = valMap[val]
	}

	return out
}

func cloneCalleeBlocks(
	caller, callee *Func,
	calleeRPO []BlockID,
	contBB BlockID,
	hasRetVals bool,
	blkMap map[BlockID]BlockID,
	valMap map[ValueID]ValueID,
	slotMap map[StackSlotID]StackSlotID,
) {
	for _, cBB := range calleeRPO {
		newBB := blkMap[cBB]

		for _, cInstID := range callee.Blocks[cBB].Insts {
			cloned := callee.Insts[cInstID]
			cloned.ID = NoInstID

			if cloned.Result != NoValueID {
				cloned.Result = valMap[cloned.Result]
			}

			cloned.ExtraResults = remapValueList(cloned.ExtraResults, valMap)
			cloned.Args = remapValueList(cloned.Args, valMap)

			if cloned.Op == OpStackAddr {
				cloned.SlotID = slotMap[cloned.SlotID]
			}

			caller.AppendInst(newBB, cloned)
		}

		cloneCalleeTerminator(caller, callee.Insts[callee.Blocks[cBB].Term], newBB, contBB, hasRetVals, blkMap, valMap)
	}
}

func cloneCalleeTerminator(
	caller *Func,
	cTerm Inst,
	newBB, contBB BlockID,
	hasRetVals bool,
	blkMap map[BlockID]BlockID,
	valMap map[ValueID]ValueID,
) {
	if cTerm.Op == OpReturn {
		retJump := newInst(OpJump, TypeVoid, NoValueID, nil)
		retJump.Target = contBB

		if hasRetVals {
			retJump.TargetArgs = remapValueList(cTerm.Args, valMap)
		}

		caller.AppendInst(newBB, retJump)

		return
	}

	clonedTerm := cTerm
	clonedTerm.ID = NoInstID
	clonedTerm.Args = remapValueList(clonedTerm.Args, valMap)
	clonedTerm.TargetArgs = remapValueList(clonedTerm.TargetArgs, valMap)
	clonedTerm.ElseArgs = remapValueList(clonedTerm.ElseArgs, valMap)

	if clonedTerm.Target != NoBlockID {
		clonedTerm.Target = blkMap[clonedTerm.Target]
	}

	if clonedTerm.ElseTarget != NoBlockID {
		clonedTerm.ElseTarget = blkMap[clonedTerm.ElseTarget]
	}

	caller.AppendInst(newBB, clonedTerm)
}

type sroaAddrOrigin struct {
	slotID StackSlotID
	offset uint64
}

type sroaFieldKey struct {
	slotID StackSlotID
	offset uint64
}

// passSROA promotes non-escaping StackSlots whose accesses are strictly scalar
// Loads/Stores at fixed offsets into pure SSA values using Braun et al. (2013).
func passSROA(irFunc *Func) bool {
	if len(irFunc.StackSlots) == 0 {
		return false
	}

	rpo := computeRPO(irFunc)
	addrMap := sroaCollectAddresses(irFunc, rpo)
	escaped, fieldTypes := sroaAnalyzeFieldsAndEscapes(irFunc, rpo, addrMap)
	sroaRejectOverlappingSlots(escaped, fieldTypes)

	braun := newBraunBuilder(irFunc)
	varMap := sroaDeclareVars(braun, escaped, fieldTypes)

	if len(varMap) == 0 {
		return false
	}

	return sroaPromoteAccesses(irFunc, rpo, braun, addrMap, escaped, varMap)
}

func sroaCollectAddresses(irFunc *Func, rpo []BlockID) map[ValueID]sroaAddrOrigin {
	constIntOf := make(map[ValueID]uint64)
	addrMap := make(map[ValueID]sroaAddrOrigin)

	for _, blockID := range rpo {
		for _, instID := range irFunc.Blocks[blockID].Insts {
			inst := &irFunc.Insts[instID]
			sroaRecordAddrInst(inst, constIntOf, addrMap)
		}
	}

	return addrMap
}

func sroaRecordAddrInst(inst *Inst, constIntOf map[ValueID]uint64, addrMap map[ValueID]sroaAddrOrigin) {
	if inst.Op == OpConstInt {
		constIntOf[inst.Result] = inst.ImmInt

		return
	}

	if inst.Op == OpStackAddr {
		addrMap[inst.Result] = sroaAddrOrigin{slotID: inst.SlotID, offset: 0}

		return
	}

	if inst.Op == OpCopy {
		if orig, ok := addrMap[inst.Args[0]]; ok {
			addrMap[inst.Result] = orig
		}

		return
	}

	if inst.Op == OpAdd {
		orig, hasOrig := addrMap[inst.Args[0]]
		off, isConst := constIntOf[inst.Args[1]]

		if hasOrig && isConst {
			addrMap[inst.Result] = sroaAddrOrigin{slotID: orig.slotID, offset: orig.offset + off}
		}
	}
}

func sroaAnalyzeFieldsAndEscapes(
	irFunc *Func,
	rpo []BlockID,
	addrMap map[ValueID]sroaAddrOrigin,
) ([]bool, map[sroaFieldKey]Type) {
	escaped := make([]bool, len(irFunc.StackSlots))
	fieldTypes := make(map[sroaFieldKey]Type)

	for _, blockID := range rpo {
		block := &irFunc.Blocks[blockID]
		for _, instID := range block.Insts {
			sroaAnalyzeInst(irFunc, &irFunc.Insts[instID], addrMap, escaped, fieldTypes)
		}

		if block.Term != NoInstID {
			term := &irFunc.Insts[block.Term]
			sroaMarkEscapedList(term.Args, addrMap, escaped)
			sroaMarkEscapedList(term.TargetArgs, addrMap, escaped)
			sroaMarkEscapedList(term.ElseArgs, addrMap, escaped)
		}
	}

	return escaped, fieldTypes
}

func sroaRecordFieldAccess(
	orig sroaAddrOrigin,
	immOffset uint64,
	accessType Type,
	escaped []bool,
	fieldTypes map[sroaFieldKey]Type,
) {
	key := sroaFieldKey{slotID: orig.slotID, offset: orig.offset + immOffset}
	if prev, exists := fieldTypes[key]; exists && prev != accessType {
		escaped[orig.slotID] = true

		return
	}

	fieldTypes[key] = accessType
}

func sroaMarkEscapedList(vals []ValueID, addrMap map[ValueID]sroaAddrOrigin, escaped []bool) {
	for _, val := range vals {
		if orig, ok := addrMap[val]; ok {
			escaped[orig.slotID] = true
		}
	}
}

func sroaAnalyzeInst(
	irFunc *Func,
	inst *Inst,
	addrMap map[ValueID]sroaAddrOrigin,
	escaped []bool,
	fieldTypes map[sroaFieldKey]Type,
) {
	if inst.Op == OpLoad {
		if orig, ok := addrMap[inst.Args[0]]; ok {
			sroaRecordFieldAccess(orig, inst.ImmInt, inst.Type, escaped, fieldTypes)
		}

		return
	}

	if inst.Op == OpStore {
		if orig, ok := addrMap[inst.Args[0]]; ok {
			valType := irFunc.Values[inst.Args[1]].Type
			sroaRecordFieldAccess(orig, inst.ImmInt, valType, escaped, fieldTypes)
		}

		sroaMarkEscapedList(inst.Args[1:2], addrMap, escaped)

		return
	}

	if inst.Op == OpCopy {
		return
	}

	if inst.Op == OpAdd {
		if _, ok := addrMap[inst.Result]; !ok {
			sroaMarkEscapedList(inst.Args, addrMap, escaped)
		}

		return
	}

	sroaMarkEscapedList(inst.Args, addrMap, escaped)
}

func sroaRejectOverlappingSlots(escaped []bool, fieldTypes map[sroaFieldKey]Type) {
	fieldsBySlot := make(map[StackSlotID][]sroaFieldKey)

	for key := range fieldTypes {
		if !escaped[key.slotID] {
			fieldsBySlot[key.slotID] = append(fieldsBySlot[key.slotID], key)
		}
	}

	for slotID, keys := range fieldsBySlot {
		slices.SortFunc(keys, func(left, right sroaFieldKey) int {
			if left.offset < right.offset {
				return -1
			}

			if left.offset > right.offset {
				return 1
			}

			return 0
		})

		for idx := 0; idx+1 < len(keys); idx++ {
			curEnd := keys[idx].offset + fieldTypes[keys[idx]].ByteSize()
			if curEnd > keys[idx+1].offset {
				escaped[slotID] = true

				break
			}
		}
	}
}

func sroaDeclareVars(
	braun *braunBuilder,
	escaped []bool,
	fieldTypes map[sroaFieldKey]Type,
) map[sroaFieldKey]uint32 {
	varMap := make(map[sroaFieldKey]uint32)

	var nextVar uint32

	for key, typ := range fieldTypes {
		if escaped[key.slotID] {
			continue
		}

		varMap[key] = nextVar
		braun.declareVar(nextVar, typ)

		nextVar++
	}

	return varMap
}

func sroaBuildBraunCFG(irFunc *Func, rpo []BlockID, braun *braunBuilder) (map[BlockID]int, map[BlockID]bool) {
	predCount := make(map[BlockID]int, len(rpo))
	inRPO := make(map[BlockID]bool, len(rpo))

	for _, blockID := range rpo {
		inRPO[blockID] = true
	}

	for _, blockID := range rpo {
		term := &irFunc.Insts[irFunc.Blocks[blockID].Term]
		if term.Op == OpJump {
			if inRPO[term.Target] {
				braun.addPredEdge(blockID, term.Target, false)

				predCount[term.Target]++
			}

			continue
		}

		if term.Op == OpBranch {
			if inRPO[term.Target] {
				braun.addPredEdge(blockID, term.Target, false)

				predCount[term.Target]++
			}

			if inRPO[term.ElseTarget] {
				braun.addPredEdge(blockID, term.ElseTarget, true)

				predCount[term.ElseTarget]++
			}
		}
	}

	return predCount, inRPO
}

func resolveReplacement(replacements map[ValueID]ValueID, val ValueID) ValueID {
	for {
		next, ok := replacements[val]
		if !ok || next == val {
			return val
		}

		val = next
	}
}

func sroaPromoteAccesses(
	irFunc *Func,
	rpo []BlockID,
	braun *braunBuilder,
	addrMap map[ValueID]sroaAddrOrigin,
	escaped []bool,
	varMap map[sroaFieldKey]uint32,
) bool {
	predCount, inRPO := sroaBuildBraunCFG(irFunc, rpo, braun)
	seenPreds := make(map[BlockID]int, len(rpo))

	braun.sealBlock(irFunc.EntryBlock)

	promoted := false
	replacements := make(map[ValueID]ValueID)

	for _, blockID := range rpo {
		if seenPreds[blockID] == predCount[blockID] {
			braun.sealBlock(blockID)
		}

		if sroaPromoteBlock(irFunc, blockID, braun, addrMap, escaped, varMap, replacements) {
			promoted = true
		}

		for _, succ := range irFunc.Successors(blockID) {
			if !inRPO[succ] {
				continue
			}

			seenPreds[succ]++
			if seenPreds[succ] == predCount[succ] {
				braun.sealBlock(succ)
			}
		}
	}

	if !promoted {
		return false
	}

	// Apply any remaining deferred replacements (e.g. from back-edges) before finalizing Braun phis.
	for oldVal, newVal := range replacements {
		replaceAllUses(irFunc, oldVal, resolveReplacement(replacements, newVal))
	}

	braun.finalize()

	return true
}

func sroaPromoteBlock(
	irFunc *Func,
	blockID BlockID,
	braun *braunBuilder,
	addrMap map[ValueID]sroaAddrOrigin,
	escaped []bool,
	varMap map[sroaFieldKey]uint32,
	replacements map[ValueID]ValueID,
) bool {
	promoted := false
	block := &irFunc.Blocks[blockID]
	kept := make([]InstID, 0, len(block.Insts))

	for _, instID := range block.Insts {
		inst := &irFunc.Insts[instID]
		rewriteSliceValues(inst.Args, replacements)

		if sroaTryPromoteInst(inst, blockID, braun, addrMap, escaped, varMap, replacements) {
			promoted = true

			continue
		}

		kept = append(kept, instID)
	}

	block.Insts = kept

	if block.Term != NoInstID {
		term := &irFunc.Insts[block.Term]
		rewriteSliceValues(term.Args, replacements)
		rewriteSliceValues(term.TargetArgs, replacements)
		rewriteSliceValues(term.ElseArgs, replacements)
	}

	return promoted
}

func rewriteSliceValues(vals []ValueID, replacements map[ValueID]ValueID) {
	for idx, arg := range vals {
		vals[idx] = resolveReplacement(replacements, arg)
	}
}

func sroaTryPromoteInst(
	inst *Inst,
	blockID BlockID,
	braun *braunBuilder,
	addrMap map[ValueID]sroaAddrOrigin,
	escaped []bool,
	varMap map[sroaFieldKey]uint32,
	replacements map[ValueID]ValueID,
) bool {
	if inst.Op != OpStore && inst.Op != OpLoad {
		return false
	}

	orig, ok := addrMap[inst.Args[0]]
	if !ok || escaped[orig.slotID] {
		return false
	}

	key := sroaFieldKey{slotID: orig.slotID, offset: orig.offset + inst.ImmInt}

	varID, okVar := varMap[key]
	if !okVar {
		return false
	}

	if inst.Op == OpStore {
		braun.writeVariable(varID, blockID, inst.Args[1])

		return true
	}

	replacements[inst.Result] = braun.readVariable(varID, blockID)

	return true
}
