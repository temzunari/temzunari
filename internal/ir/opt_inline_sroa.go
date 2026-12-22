package ir

import (
	"cmp"
	"slices"
)

const (
	inlineMaxCalleeInsts = 48
	inlineMaxCalleeBlks  = 10
	inlineMaxCallerInsts = 600
)

type inlineCalleeSummary struct {
	rpo         []BlockID
	instCount   int
	isRecursive bool
	valid       bool
}

// passInlining inlines small non-recursive functions directly at their call sites
// in bottom-up call-graph order, rejecting direct and mutual recursion cycles via Tarjan SCC.
func passInlining(mod *Module) bool {
	recursiveFuncs, bottomUpOrder := analyzeCallGraphSCC(mod)
	summaries := make([]inlineCalleeSummary, len(mod.Funcs))
	changed := false

	for _, funcID := range bottomUpOrder {
		caller := mod.Funcs[funcID]
		if caller == nil || caller.IsExtern || len(caller.Blocks) == 0 {
			continue
		}

		if inlineIntoFunc(mod, caller, recursiveFuncs, summaries) {
			summaries[funcID].valid = false
			changed = true
		}
	}

	return changed
}

func analyzeCallGraphSCC(mod *Module) ([]bool, []FuncID) {
	numFuncs := len(mod.Funcs)
	callees := buildCallGraphEdges(mod)
	tarjan := newTarjanState(numFuncs)

	for idx := range numFuncs {
		if tarjan.index[idx] == -1 {
			tarjan.strongConnect(idx, callees)
		}
	}

	recursive := make([]bool, numFuncs)
	order := make([]FuncID, 0, numFuncs)

	for _, comp := range tarjan.sccs {
		isRec := len(comp) > 1
		if len(comp) == 1 && slices.Contains(callees[comp[0]], comp[0]) {
			isRec = true
		}

		for _, funcIdx := range comp {
			recursive[funcIdx] = isRec

			order = append(order, FuncID(clampUint32(funcIdx)))
		}
	}

	return recursive, order
}

func buildCallGraphEdges(mod *Module) [][]int {
	numFuncs := len(mod.Funcs)
	edges := make([][]int, numFuncs)

	for funcIdx, irFunc := range mod.Funcs {
		if irFunc == nil || irFunc.IsExtern {
			continue
		}

		seen := make(map[int]bool)

		for _, blockID := range computeRPO(irFunc) {
			for _, instID := range irFunc.Blocks[blockID].Insts {
				inst := &irFunc.Insts[instID]
				if inst.Op != OpCall || int(inst.Callee) >= numFuncs {
					continue
				}

				target := int(inst.Callee)
				if !seen[target] {
					seen[target] = true

					edges[funcIdx] = append(edges[funcIdx], target)
				}
			}
		}
	}

	return edges
}

type tarjanState struct {
	nextIdx int
	index   []int
	lowlink []int
	onStack []bool
	stack   []int
	sccs    [][]int
}

func newTarjanState(numNodes int) *tarjanState {
	return &tarjanState{
		nextIdx: 0,
		index:   initUnsetSlice(numNodes),
		lowlink: make([]int, numNodes),
		onStack: make([]bool, numNodes),
		stack:   nil,
		sccs:    nil,
	}
}

func (state *tarjanState) strongConnect(node int, edges [][]int) {
	state.index[node] = state.nextIdx
	state.lowlink[node] = state.nextIdx
	state.nextIdx++
	state.stack = append(state.stack, node)
	state.onStack[node] = true

	for _, next := range edges[node] {
		if state.index[next] == -1 {
			state.strongConnect(next, edges)
			state.lowlink[node] = min(state.lowlink[node], state.lowlink[next])
		} else if state.onStack[next] {
			state.lowlink[node] = min(state.lowlink[node], state.index[next])
		}
	}

	if state.lowlink[node] != state.index[node] {
		return
	}

	var comp []int

	for {
		popped := state.stack[len(state.stack)-1]
		state.stack = state.stack[:len(state.stack)-1]
		state.onStack[popped] = false

		comp = append(comp, popped)

		if popped == node {
			break
		}
	}

	state.sccs = append(state.sccs, comp)
}

func inlineIntoFunc(
	mod *Module,
	caller *Func,
	recursiveFuncs []bool,
	summaries []inlineCalleeSummary,
) bool {
	changed := false
	// Limit inlining iterations per caller to prevent code explosion.
	const maxSitesPerCaller = 16

	for range maxSitesPerCaller {
		if len(caller.Insts) > inlineMaxCallerInsts {
			break
		}

		if !inlineOneCallSite(mod, caller, recursiveFuncs, summaries) {
			break
		}

		changed = true
	}

	return changed
}

func inlineOneCallSite(
	mod *Module,
	caller *Func,
	recursiveFuncs []bool,
	summaries []inlineCalleeSummary,
) bool {
	rpo := computeRPO(caller)

	for _, blockID := range rpo {
		block := &caller.Blocks[blockID]
		for pos, instID := range block.Insts {
			inst := &caller.Insts[instID]
			if inst.Op != OpCall {
				continue
			}

			calleeRPO, ok := shouldInlineCall(mod, caller, inst.Callee, recursiveFuncs, summaries)
			if !ok {
				continue
			}

			inlineCallSite(caller, blockID, pos, mod.Funcs[inst.Callee], calleeRPO)

			return true
		}
	}

	return false
}

func isInlineableCallee(caller, callee *Func) bool {
	return callee != nil &&
		!callee.IsExtern &&
		!callee.IsVariadic &&
		callee != caller &&
		len(callee.Blocks) > 0 &&
		len(callee.Blocks) <= inlineMaxCalleeBlks
}

func shouldInlineCall(
	mod *Module,
	caller *Func,
	calleeID FuncID,
	recursiveFuncs []bool,
	summaries []inlineCalleeSummary,
) ([]BlockID, bool) {
	if int(calleeID) >= len(mod.Funcs) || recursiveFuncs[calleeID] {
		return nil, false
	}

	callee := mod.Funcs[calleeID]
	if !isInlineableCallee(caller, callee) {
		return nil, false
	}

	sum := &summaries[calleeID]
	if !sum.valid {
		sum.rpo, sum.instCount, sum.isRecursive = summarizeCallee(callee, calleeID)
		sum.valid = true
	}

	if sum.isRecursive || sum.instCount > inlineMaxCalleeInsts {
		return nil, false
	}

	return sum.rpo, true
}

func summarizeCallee(callee *Func, calleeID FuncID) ([]BlockID, int, bool) {
	rpo := computeRPO(callee)
	instCount := 0

	for _, blockID := range rpo {
		blk := &callee.Blocks[blockID]
		instCount += len(blk.Insts) + 1

		for _, instID := range blk.Insts {
			inst := &callee.Insts[instID]
			if inst.Op == OpCall && inst.Callee == calleeID {
				return rpo, 0, true
			}
		}
	}

	return rpo, instCount, false
}

func inlineCallSite(caller *Func, callBB BlockID, callPos int, callee *Func, calleeRPO []BlockID) {
	callInst := caller.Insts[caller.Blocks[callBB].Insts[callPos]]
	contBB, retVals := splitCallerBlockForInline(caller, callBB, callPos, callInst, callee)
	slotMap := cloneCalleeStackSlots(caller, callee)
	blkMap, valMap := allocateInlinedBlocksAndValues(caller, callee, calleeRPO)

	cloneCalleeBlocks(caller, callee, calleeRPO, contBB, len(retVals) > 0, blkMap, valMap, slotMap)

	// Jump from callBB into cloned callee entry passing call arguments as block arguments
	// so any loop back-edges targeting callee.EntryBlock remain well-typed.
	// Copy ParamABIByVal arguments into private caller stack slots to preserve value semantics.
	entryArgs := materializeInlineByValArgs(caller, callBB, callee, callInst.Args)

	entryJump := newInst(OpJump, TypeVoid, NoValueID, nil)
	entryJump.Target = blkMap[callee.EntryBlock]
	entryJump.TargetArgs = entryArgs
	caller.AppendInst(callBB, entryJump)
}

func materializeInlineByValArgs(caller *Func, callBB BlockID, callee *Func, callArgs []ValueID) []ValueID {
	const byValSlotAlign = 16

	entryArgs := append([]ValueID(nil), callArgs...)

	for idx, abiInfo := range callee.ParamABI {
		if idx >= len(entryArgs) || abiInfo.Kind != ParamABIByVal || abiInfo.ByValSize == 0 {
			continue
		}

		slotAlign := max(uint64(byValSlotAlign), abiInfo.ByValAlign)
		slotID := caller.NewStackSlot(abiInfo.ByValSize, slotAlign)
		slotPtr := caller.NewValue(TypePtr, callBB, NoInstID)
		addrInst := newInst(OpStackAddr, TypePtr, slotPtr, nil)
		addrInst.SlotID = slotID
		caller.AppendInst(callBB, addrInst)

		copyInst := newInst(OpMemCopy, TypeVoid, NoValueID, []ValueID{slotPtr, entryArgs[idx]})
		copyInst.ImmInt = abiInfo.ByValSize
		caller.AppendInst(callBB, copyInst)

		entryArgs[idx] = slotPtr
	}

	return entryArgs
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

	for _, tid := range tailInsts {
		tInst := &caller.Insts[tid]
		if tInst.Result != NoValueID {
			caller.Values[tInst.Result].DefBlock = contBB
		}

		for _, extra := range tInst.ExtraResults {
			caller.Values[extra].DefBlock = contBB
		}
	}

	// Reattach tailInsts and origTerm BEFORE replaceAllUses so uses in the same block are rewritten!
	caller.Blocks[contBB].Insts = tailInsts
	caller.Blocks[contBB].Term = origTerm

	retVals := make([]ValueID, 0, len(callee.ReturnTypes))
	if callInst.Result != NoValueID {
		retVals = append(retVals, callInst.Result)
		retVals = append(retVals, callInst.ExtraResults...)
	}

	for idx, oldRet := range retVals {
		newParam := caller.NewBlockParam(contBB, callee.ReturnTypes[idx])
		replaceAllUses(caller, oldRet, newParam)
	}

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
) (map[BlockID]BlockID, map[ValueID]ValueID) {
	blkMap := make(map[BlockID]BlockID, len(calleeRPO))
	valMap := make(map[ValueID]ValueID, len(callee.Values))

	for _, cBB := range calleeRPO {
		newBB := caller.NewBlock()
		blkMap[cBB] = newBB

		for _, pVal := range callee.Blocks[cBB].Params {
			valMap[pVal] = caller.NewBlockParam(newBB, callee.Values[pVal].Type)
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

	if len(clonedTerm.SwitchCases) > 0 {
		clonedCases := make([]SwitchCase, len(clonedTerm.SwitchCases))
		for idx, sc := range clonedTerm.SwitchCases {
			clonedCases[idx] = SwitchCase{Value: sc.Value, Target: blkMap[sc.Target]}
		}

		clonedTerm.SwitchCases = clonedCases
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

const (
	sroaMaxBulkDecomposeBytes = 64
	sroaChunk8                = 8
	sroaChunk4                = 4
	sroaChunk2                = 2
	sroaChunk1                = 1
)

// passSROA promotes non-escaping StackSlots whose accesses are strictly scalar
// Loads/Stores at fixed offsets into pure SSA values using Braun et al. (2013).
func passSROA(irFunc *Func) bool {
	if len(irFunc.StackSlots) == 0 {
		return false
	}

	rpo := computeRPO(irFunc)
	addrMap := sroaCollectAddresses(irFunc, rpo)

	decomposed := sroaDecomposeBulkMemOps(irFunc, rpo, addrMap)
	if decomposed {
		addrMap = sroaCollectAddresses(irFunc, rpo)
	}

	escaped, fieldTypes := sroaAnalyzeFieldsAndEscapes(irFunc, rpo, addrMap)
	sroaRejectOverlappingSlots(escaped, fieldTypes)

	braun := newBraunBuilder(irFunc)
	varMap := sroaDeclareVars(braun, escaped, fieldTypes)

	if len(varMap) == 0 {
		return decomposed
	}

	promoted := sroaPromoteAccesses(irFunc, rpo, braun, addrMap, escaped, varMap)

	return decomposed || promoted
}

func sroaDecomposeBulkMemOps(irFunc *Func, rpo []BlockID, addrMap map[ValueID]sroaAddrOrigin) bool {
	knownFields := sroaCollectKnownFields(irFunc, rpo, addrMap)
	changed := false

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		if !blockHasBulkMemOp(irFunc, blk) {
			continue
		}

		newInsts := make([]InstID, 0, len(blk.Insts))
		blockChanged := false

		for _, instID := range blk.Insts {
			inst := irFunc.Insts[instID]
			if sroaTryDecomposeBulkInst(irFunc, blockID, inst, addrMap, knownFields, &newInsts) {
				blockChanged = true

				continue
			}

			newInsts = append(newInsts, instID)
		}

		if blockChanged {
			blk.Insts = newInsts
			changed = true
		}
	}

	return changed
}

func blockHasBulkMemOp(irFunc *Func, blk *Block) bool {
	for _, instID := range blk.Insts {
		op := irFunc.Insts[instID].Op
		if op == OpMemCopy || op == OpMemZero {
			return true
		}
	}

	return false
}

func sroaCollectKnownFields(irFunc *Func, rpo []BlockID, addrMap map[ValueID]sroaAddrOrigin) map[sroaFieldKey]Type {
	known := make(map[sroaFieldKey]Type)

	for _, blockID := range rpo {
		for _, instID := range irFunc.Blocks[blockID].Insts {
			inst := &irFunc.Insts[instID]
			if inst.Op == OpLoad {
				if orig, ok := addrMap[inst.Args[0]]; ok {
					if totalOff, okOff := addU64Safe(orig.offset, inst.ImmInt); okOff {
						known[sroaFieldKey{slotID: orig.slotID, offset: totalOff}] = inst.Type
					}
				}
			}

			if inst.Op == OpStore {
				if orig, ok := addrMap[inst.Args[0]]; ok {
					if totalOff, okOff := addU64Safe(orig.offset, inst.ImmInt); okOff {
						known[sroaFieldKey{slotID: orig.slotID, offset: totalOff}] = irFunc.Values[inst.Args[1]].Type
					}
				}
			}
		}
	}

	return known
}

type sroaChunk struct {
	relOffset uint64
	typ       Type
}

func planSROAChunks(
	size uint64,
	slotID StackSlotID,
	baseOff uint64,
	hasSlot bool,
	knownFields map[sroaFieldKey]Type,
) []sroaChunk {
	chunks := make([]sroaChunk, 0)
	cursor := uint64(0)

	for cursor < size {
		rem := size - cursor

		if hasSlot {
			if fieldType, ok := knownFields[sroaFieldKey{slotID: slotID, offset: baseOff + cursor}]; ok {
				fSize := fieldType.ByteSize()
				if fSize > 0 && fSize <= rem && fieldType != TypeV128 {
					chunks = append(chunks, sroaChunk{relOffset: cursor, typ: fieldType})
					cursor += fSize

					continue
				}
			}
		}

		chunkType := largestScalarChunkType(rem)
		chunks = append(chunks, sroaChunk{relOffset: cursor, typ: chunkType})
		cursor += chunkType.ByteSize()
	}

	return chunks
}

func largestScalarChunkType(rem uint64) Type {
	if rem >= sroaChunk8 {
		return TypeI64
	}

	if rem >= sroaChunk4 {
		return TypeI32
	}

	if rem >= sroaChunk2 {
		return TypeI16
	}

	return TypeI8
}

func sroaSlotRangeValid(irFunc *Func, orig sroaAddrOrigin, size uint64) bool {
	endOff, okEnd := addU64Safe(orig.offset, size)

	return okEnd && endOff <= irFunc.StackSlots[orig.slotID].Size
}

func sroaTryDecomposeBulkInst(
	irFunc *Func,
	blockID BlockID,
	inst Inst,
	addrMap map[ValueID]sroaAddrOrigin,
	knownFields map[sroaFieldKey]Type,
	outInsts *[]InstID,
) bool {
	if (inst.Op != OpMemZero && inst.Op != OpMemCopy) || inst.ImmInt > sroaMaxBulkDecomposeBytes {
		return false
	}

	if inst.ImmInt == 0 {
		return true
	}

	if inst.Op == OpMemZero {
		return sroaTryDecomposeZero(irFunc, blockID, inst, addrMap, knownFields, outInsts)
	}

	return sroaTryDecomposeCopy(irFunc, blockID, inst, addrMap, knownFields, outInsts)
}

func sroaTryDecomposeZero(
	irFunc *Func,
	blockID BlockID,
	inst Inst,
	addrMap map[ValueID]sroaAddrOrigin,
	knownFields map[sroaFieldKey]Type,
	outInsts *[]InstID,
) bool {
	dstOrig, dstIsSlot := addrMap[inst.Args[0]]
	if !dstIsSlot || !sroaSlotRangeValid(irFunc, dstOrig, inst.ImmInt) {
		return false
	}

	chunks := planSROAChunks(inst.ImmInt, dstOrig.slotID, dstOrig.offset, true, knownFields)
	emitSROAZeroChunks(irFunc, blockID, inst.Args[0], chunks, outInsts)

	return true
}

func sroaTryDecomposeCopy(
	irFunc *Func,
	blockID BlockID,
	inst Inst,
	addrMap map[ValueID]sroaAddrOrigin,
	knownFields map[sroaFieldKey]Type,
	outInsts *[]InstID,
) bool {
	dstOrig, dstIsSlot := addrMap[inst.Args[0]]
	srcOrig, srcIsSlot := addrMap[inst.Args[1]]

	if (!dstIsSlot && !srcIsSlot) ||
		(dstIsSlot && !sroaSlotRangeValid(irFunc, dstOrig, inst.ImmInt)) ||
		(srcIsSlot && !sroaSlotRangeValid(irFunc, srcOrig, inst.ImmInt)) {
		return false
	}

	chunks := planSROACopyChunks(inst.ImmInt, dstOrig, dstIsSlot, srcOrig, srcIsSlot, knownFields)
	emitSROACopyChunks(irFunc, blockID, inst.Args[0], inst.Args[1], chunks, outInsts)

	return true
}

func planSROACopyChunks(
	size uint64,
	dstOrig sroaAddrOrigin,
	dstIsSlot bool,
	srcOrig sroaAddrOrigin,
	srcIsSlot bool,
	knownFields map[sroaFieldKey]Type,
) []sroaChunk {
	if dstIsSlot && srcIsSlot {
		return planSROAChunksPair(size, dstOrig, srcOrig, knownFields)
	}

	slotOrig := srcOrig
	if dstIsSlot {
		slotOrig = dstOrig
	}

	return planSROAChunks(size, slotOrig.slotID, slotOrig.offset, true, knownFields)
}

func planSROAChunksPair(
	size uint64,
	dstOrig, srcOrig sroaAddrOrigin,
	knownFields map[sroaFieldKey]Type,
) []sroaChunk {
	chunks := make([]sroaChunk, 0)
	cursor := uint64(0)

	for cursor < size {
		rem := size - cursor

		if fieldType, ok := lookupKnownSROAField(dstOrig, srcOrig, cursor, rem, knownFields); ok {
			chunks = append(chunks, sroaChunk{relOffset: cursor, typ: fieldType})
			cursor += fieldType.ByteSize()

			continue
		}

		chunkType := largestScalarChunkType(rem)
		chunks = append(chunks, sroaChunk{relOffset: cursor, typ: chunkType})
		cursor += chunkType.ByteSize()
	}

	return chunks
}

func lookupKnownSROAField(
	dstOrig, srcOrig sroaAddrOrigin,
	cursor, rem uint64,
	knownFields map[sroaFieldKey]Type,
) (Type, bool) {
	if ft, ok := knownFields[sroaFieldKey{slotID: dstOrig.slotID, offset: dstOrig.offset + cursor}]; ok {
		if fSize := ft.ByteSize(); fSize > 0 && fSize <= rem && ft != TypeV128 {
			return ft, true
		}
	}

	if ft, ok := knownFields[sroaFieldKey{slotID: srcOrig.slotID, offset: srcOrig.offset + cursor}]; ok {
		if fSize := ft.ByteSize(); fSize > 0 && fSize <= rem && ft != TypeV128 {
			return ft, true
		}
	}

	return TypeVoid, false
}

func appendInlineIRInst(irFunc *Func, blockID BlockID, inst Inst, outInsts *[]InstID) {
	instID := InstID(clampUint32(len(irFunc.Insts)))
	inst.ID = instID

	if inst.Result != NoValueID {
		irFunc.Values[inst.Result].DefBlock = blockID
		irFunc.Values[inst.Result].DefInst = instID
	}

	irFunc.Insts = append(irFunc.Insts, inst)
	*outInsts = append(*outInsts, instID)
}

func emitSROAZeroChunks(irFunc *Func, blockID BlockID, dstPtr ValueID, chunks []sroaChunk, outInsts *[]InstID) {
	for _, chunk := range chunks {
		zeroOp := OpConstInt
		if chunk.typ == TypeF32 || chunk.typ == TypeF64 {
			zeroOp = OpConstFloat
		}

		zeroVal := irFunc.NewValue(chunk.typ, blockID, NoInstID)
		appendInlineIRInst(irFunc, blockID, newInst(zeroOp, chunk.typ, zeroVal, nil), outInsts)

		storeInst := newInst(OpStore, TypeVoid, NoValueID, []ValueID{dstPtr, zeroVal})
		storeInst.ImmInt = chunk.relOffset
		appendInlineIRInst(irFunc, blockID, storeInst, outInsts)
	}
}

func emitSROACopyChunks(
	irFunc *Func,
	blockID BlockID,
	dstPtr, srcPtr ValueID,
	chunks []sroaChunk,
	outInsts *[]InstID,
) {
	loadedVals := make([]ValueID, len(chunks))

	// Emit all loads before stores so even overlapping copies remain overlap-safe.
	for idx, chunk := range chunks {
		valID := irFunc.NewValue(chunk.typ, blockID, NoInstID)
		loadInst := newInst(OpLoad, chunk.typ, valID, []ValueID{srcPtr})
		loadInst.ImmInt = chunk.relOffset
		appendInlineIRInst(irFunc, blockID, loadInst, outInsts)

		loadedVals[idx] = valID
	}

	for idx, chunk := range chunks {
		storeInst := newInst(OpStore, TypeVoid, NoValueID, []ValueID{dstPtr, loadedVals[idx]})
		storeInst.ImmInt = chunk.relOffset
		appendInlineIRInst(irFunc, blockID, storeInst, outInsts)
	}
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
		sroaRecordAddAddr(inst, constIntOf, addrMap)
	}
}

func sroaRecordAddAddr(inst *Inst, constIntOf map[ValueID]uint64, addrMap map[ValueID]sroaAddrOrigin) {
	orig, off, matched := matchSROAAddOperands(inst.Args[0], inst.Args[1], constIntOf, addrMap)
	if !matched {
		return
	}

	if sum, ok := addU64Safe(orig.offset, off); ok {
		addrMap[inst.Result] = sroaAddrOrigin{slotID: orig.slotID, offset: sum}
	}
}

func matchSROAAddOperands(
	lhs, rhs ValueID,
	constIntOf map[ValueID]uint64,
	addrMap map[ValueID]sroaAddrOrigin,
) (sroaAddrOrigin, uint64, bool) {
	if orig, hasOrig := addrMap[lhs]; hasOrig {
		if off, isConst := constIntOf[rhs]; isConst {
			return orig, off, true
		}
	}

	if orig, hasOrig := addrMap[rhs]; hasOrig {
		if off, isConst := constIntOf[lhs]; isConst {
			return orig, off, true
		}
	}

	return sroaAddrOrigin{slotID: 0, offset: 0}, 0, false
}

func addU64Safe(left, right uint64) (uint64, bool) {
	sum := left + right
	if sum < left {
		return 0, false
	}

	return sum, true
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
	irFunc *Func,
	orig sroaAddrOrigin,
	immOffset uint64,
	accessType Type,
	escaped []bool,
	fieldTypes map[sroaFieldKey]Type,
) {
	totalOff, okOff := addU64Safe(orig.offset, immOffset)
	endOff, okEnd := addU64Safe(totalOff, accessType.ByteSize())
	slotSize := irFunc.StackSlots[orig.slotID].Size

	if !okOff || !okEnd || endOff > slotSize {
		escaped[orig.slotID] = true

		return
	}

	key := sroaFieldKey{slotID: orig.slotID, offset: totalOff}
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
			sroaRecordFieldAccess(irFunc, orig, inst.ImmInt, inst.Type, escaped, fieldTypes)
		}

		return
	}

	if inst.Op == OpStore {
		if orig, ok := addrMap[inst.Args[0]]; ok {
			valType := irFunc.Values[inst.Args[1]].Type
			sroaRecordFieldAccess(irFunc, orig, inst.ImmInt, valType, escaped, fieldTypes)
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
			curEnd, okEnd := addU64Safe(keys[idx].offset, fieldTypes[keys[idx]].ByteSize())
			if !okEnd || curEnd > keys[idx+1].offset {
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
	keys := make([]sroaFieldKey, 0, len(fieldTypes))

	for key := range fieldTypes {
		if !escaped[key.slotID] {
			keys = append(keys, key)
		}
	}

	slices.SortFunc(keys, func(left, right sroaFieldKey) int {
		if left.slotID != right.slotID {
			return cmp.Compare(left.slotID, right.slotID)
		}

		return cmp.Compare(left.offset, right.offset)
	})

	varMap := make(map[sroaFieldKey]uint32, len(keys))

	var nextVar uint32

	for _, key := range keys {
		varMap[key] = nextVar
		braun.declareVar(nextVar, fieldTypes[key])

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
		sroaAddBlockCFGEdges(irFunc, blockID, inRPO, braun, predCount)
	}

	return predCount, inRPO
}

func sroaAddBlockCFGEdges(
	irFunc *Func,
	blockID BlockID,
	inRPO map[BlockID]bool,
	braun *braunBuilder,
	predCount map[BlockID]int,
) {
	term := &irFunc.Insts[irFunc.Blocks[blockID].Term]
	if term.Op == OpJump {
		if inRPO[term.Target] {
			braun.addPredEdge(blockID, term.Target, false)

			predCount[term.Target]++
		}

		return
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

		return
	}

	if term.Op == OpSwitch {
		for _, succ := range irFunc.Successors(blockID) {
			if inRPO[succ] {
				braun.addPredEdge(blockID, succ, false)

				predCount[succ]++
			}
		}
	}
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

func sroaSplitSwitchMergeEdges(irFunc *Func, rpo []BlockID) []BlockID {
	inDegree, hasSwitch := countRPOInDegreeAndSwitches(irFunc, rpo)
	if !hasSwitch {
		return rpo
	}

	splitAny := false

	for _, blockID := range rpo {
		termID := irFunc.Blocks[blockID].Term
		if termID == NoInstID || irFunc.Insts[termID].Op != OpSwitch {
			continue
		}

		if splitSwitchBlockEdges(irFunc, termID, inDegree) {
			splitAny = true
		}
	}

	if !splitAny {
		return rpo
	}

	return computeRPO(irFunc)
}

func countRPOInDegreeAndSwitches(irFunc *Func, rpo []BlockID) (map[BlockID]int, bool) {
	inDegree := make(map[BlockID]int, len(rpo))
	hasSwitch := false

	for _, blockID := range rpo {
		termID := irFunc.Blocks[blockID].Term
		if termID != NoInstID && irFunc.Insts[termID].Op == OpSwitch {
			hasSwitch = true
		}

		for _, succ := range irFunc.Successors(blockID) {
			inDegree[succ]++
		}
	}

	return inDegree, hasSwitch
}

func splitSwitchBlockEdges(irFunc *Func, termID InstID, inDegree map[BlockID]int) bool {
	splitAny := false

	if target := irFunc.Insts[termID].Target; inDegree[target] > 1 {
		tramp := newJumpTrampoline(irFunc, target)
		irFunc.Insts[termID].Target = tramp
		splitAny = true
	}

	for idx := range irFunc.Insts[termID].SwitchCases {
		target := irFunc.Insts[termID].SwitchCases[idx].Target
		if inDegree[target] > 1 {
			tramp := newJumpTrampoline(irFunc, target)
			irFunc.Insts[termID].SwitchCases[idx].Target = tramp
			splitAny = true
		}
	}

	return splitAny
}

func newJumpTrampoline(irFunc *Func, target BlockID) BlockID {
	tramp := irFunc.NewBlock()
	jmp := newInst(OpJump, TypeVoid, NoValueID, nil)
	jmp.Target = target
	irFunc.AppendInst(tramp, jmp)

	return tramp
}

func sroaPromoteAccesses(
	irFunc *Func,
	rpo []BlockID,
	braun *braunBuilder,
	addrMap map[ValueID]sroaAddrOrigin,
	escaped []bool,
	varMap map[sroaFieldKey]uint32,
) bool {
	rpo = sroaSplitSwitchMergeEdges(irFunc, rpo)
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

	braun.finalize()

	// Apply any remaining deferred replacements (including newly materialized phi edge args).
	if len(replacements) > 0 {
		remap := newValueRemap(len(irFunc.Values))
		for oldVal, newVal := range replacements {
			recordValueRemap(remap, oldVal, resolveSROAReplacement(replacements, braun, newVal))
		}

		applyValueRemap(irFunc, remap)
	}

	return true
}

func resolveSROAReplacement(replacements map[ValueID]ValueID, braun *braunBuilder, val ValueID) ValueID {
	curr := val
	seen := make(map[ValueID]bool)

	for !seen[curr] {
		seen[curr] = true

		next := braun.resolveAlias(resolveReplacement(replacements, curr))
		if next == curr {
			return curr
		}

		curr = next
	}

	return curr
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
	origInsts := block.Insts
	block.Insts = nil
	kept := make([]InstID, 0, len(origInsts))

	for _, instID := range origInsts {
		inst := &irFunc.Insts[instID]
		rewriteSliceValues(inst.Args, replacements)

		if sroaTryPromoteInst(inst, blockID, braun, addrMap, escaped, varMap, replacements) {
			promoted = true

			continue
		}

		kept = append(kept, instID)
	}

	// Preserve any zero constants prepended to block.Insts by braun.emitZeroAtBlockStart.
	block.Insts = append(block.Insts, kept...)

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

	totalOff, okOff := addU64Safe(orig.offset, inst.ImmInt)
	if !okOff {
		return false
	}

	key := sroaFieldKey{slotID: orig.slotID, offset: totalOff}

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
