package ir

// opt_tco_devirt.go implements:
//   - Devirtualization: rewrites `OpCallIndirect(OpFuncAddr(f), args...)` -> `OpCall(f, args...)`
//     so downstream inlining and sibcall optimization can trigger on closures/function values.
//   - Self Tail-Call Optimization (TCO): transforms self-recursive tail calls into `OpJump`
//     loops to `EntryBlock` with O(1) stack usage.
//   - Sibcall Marking: annotates eligible cross-function tail calls with `Inst.IsTailCall = true`
//     for direct `jmp` emission in codegen.

import "slices"

const (
	maxSysVIntRegs = 6
	maxSysVXMMRegs = 8
)

type vtableSlotKey struct {
	dataID DataID
	offset uint64
}

type dataPtrOffset struct {
	dataID DataID
	offset uint64
}

type stackSlotOffset struct {
	slotID StackSlotID
	offset uint64
}

type devirtState struct {
	mod         *Module
	irFunc      *Func
	vtableFuncs map[vtableSlotKey]FuncID
	funcAddrOf  map[ValueID]FuncID
	dataPtrOf   map[ValueID]dataPtrOffset
	constIntOf  map[ValueID]uint64
	stackPtrOf  map[ValueID]stackSlotOffset
	slotDataPtr map[stackSlotOffset]dataPtrOffset
	slotFuncID  map[stackSlotOffset]FuncID
}

func buildVTableFuncMap(mod *Module) map[vtableSlotKey]FuncID {
	funcBySym := make(map[string]FuncID, len(mod.Funcs))

	for _, irFunc := range mod.Funcs {
		if irFunc != nil {
			funcBySym[irFunc.LinkName] = irFunc.ID
		}
	}

	table := make(map[vtableSlotKey]FuncID)

	for _, obj := range mod.ReadOnlyData {
		for _, reloc := range obj.Relocs {
			if reloc.Addend != 0 {
				continue
			}

			if funcID, ok := funcBySym[reloc.Symbol]; ok {
				table[vtableSlotKey{dataID: obj.ID, offset: reloc.Offset}] = funcID
			}
		}
	}

	return table
}

// passDevirtualize rewrites direct function-pointer and known `*dyn Trait` vtable indirect calls
// to static OpCall instructions.
func passDevirtualize(mod *Module) {
	vtableFuncs := buildVTableFuncMap(mod)

	for _, irFunc := range mod.Funcs {
		if irFunc == nil || irFunc.IsExtern || len(irFunc.Blocks) == 0 {
			continue
		}

		devirtualizeFunc(mod, irFunc, vtableFuncs)
	}
}

func devirtualizeFunc(mod *Module, irFunc *Func, vtableFuncs map[vtableSlotKey]FuncID) {
	rpo := computeRPO(irFunc)
	state := &devirtState{
		mod:         mod,
		irFunc:      irFunc,
		vtableFuncs: vtableFuncs,
		funcAddrOf:  make(map[ValueID]FuncID),
		dataPtrOf:   make(map[ValueID]dataPtrOffset),
		constIntOf:  make(map[ValueID]uint64),
		stackPtrOf:  make(map[ValueID]stackSlotOffset),
		slotDataPtr: make(map[stackSlotOffset]dataPtrOffset),
		slotFuncID:  make(map[stackSlotOffset]FuncID),
	}

	for _, blockID := range rpo {
		// Intra-block stack forwarding only; clear local stack memory facts at block entry.
		clear(state.slotDataPtr)
		clear(state.slotFuncID)

		for _, instID := range irFunc.Blocks[blockID].Insts {
			state.visitInst(&irFunc.Insts[instID])
		}
	}
}

func (st *devirtState) visitInst(inst *Inst) {
	if st.visitAddrOrConst(inst) {
		return
	}

	if inst.Op == OpStore {
		st.trackStore(inst)

		return
	}

	if inst.Op == OpLoad {
		st.trackLoad(inst)

		return
	}

	if inst.Op == OpCallIndirect {
		st.tryDevirtualizeCall(inst)
	}

	if isDevirtMemoryBarrier(inst.Op) {
		clear(st.slotDataPtr)
		clear(st.slotFuncID)
	}
}

func (st *devirtState) visitAddrOrConst(inst *Inst) bool {
	if inst.Op == OpCopy {
		st.propagateCopy(inst)

		return true
	}

	if inst.Op == OpAdd {
		st.propagatePtrAdd(inst)

		return true
	}

	if inst.Result == NoValueID {
		return false
	}

	return st.visitValueProducer(inst)
}

func (st *devirtState) visitValueProducer(inst *Inst) bool {
	if inst.Op == OpFuncAddr {
		st.funcAddrOf[inst.Result] = inst.Callee

		return true
	}

	if inst.Op == OpConstInt {
		st.constIntOf[inst.Result] = maskToType(inst.ImmInt, inst.Type)

		return true
	}

	if inst.Op == OpDataAddr {
		st.dataPtrOf[inst.Result] = dataPtrOffset{dataID: inst.DataID, offset: 0}

		return true
	}

	if inst.Op == OpStackAddr {
		st.stackPtrOf[inst.Result] = stackSlotOffset{slotID: inst.SlotID, offset: 0}

		return true
	}

	return false
}

func isDevirtMemoryBarrier(irOp Op) bool {
	return isCallOrMemBarrier(irOp) || isAtomicBarrier(irOp)
}

func isCallOrMemBarrier(irOp Op) bool {
	return irOp == OpCall || irOp == OpCallIndirect || irOp == OpCallRuntime || irOp == OpSyscall ||
		irOp == OpMemCopy || irOp == OpMemZero || irOp == OpVolatileStore || irOp == OpVStore128
}

func isAtomicBarrier(irOp Op) bool {
	return irOp >= OpAtomicStore && irOp <= OpAtomicFence
}

func (st *devirtState) propagateCopy(inst *Inst) {
	if inst.Result == NoValueID || len(inst.Args) < 1 {
		return
	}

	src := inst.Args[0]
	if callee, ok := st.funcAddrOf[src]; ok {
		st.funcAddrOf[inst.Result] = callee
	}

	if dptr, ok := st.dataPtrOf[src]; ok {
		st.dataPtrOf[inst.Result] = dptr
	}

	if sptr, ok := st.stackPtrOf[src]; ok {
		st.stackPtrOf[inst.Result] = sptr
	}

	if cval, ok := st.constIntOf[src]; ok {
		st.constIntOf[inst.Result] = cval
	}
}

func (st *devirtState) propagatePtrAdd(inst *Inst) {
	if inst.Result == NoValueID || len(inst.Args) < binaryOpArity {
		return
	}

	lhs, rhs := inst.Args[0], inst.Args[1]
	if off, ok := st.constIntOf[rhs]; ok {
		if dptr, okData := st.dataPtrOf[lhs]; okData {
			st.dataPtrOf[inst.Result] = dataPtrOffset{dataID: dptr.dataID, offset: dptr.offset + off}
		}

		if sptr, okStack := st.stackPtrOf[lhs]; okStack {
			st.stackPtrOf[inst.Result] = stackSlotOffset{slotID: sptr.slotID, offset: sptr.offset + off}
		}

		return
	}

	if off, ok := st.constIntOf[lhs]; ok {
		if dptr, okData := st.dataPtrOf[rhs]; okData {
			st.dataPtrOf[inst.Result] = dataPtrOffset{dataID: dptr.dataID, offset: dptr.offset + off}
		}

		if sptr, okStack := st.stackPtrOf[rhs]; okStack {
			st.stackPtrOf[inst.Result] = stackSlotOffset{slotID: sptr.slotID, offset: sptr.offset + off}
		}
	}
}

func devirtByteSize(typ Type) uint64 {
	const (
		bytes1  = 1
		bytes2  = 2
		bytes4  = 4
		bytes8  = 8
		bytes16 = 16
	)

	switch typ {
	case TypeI8:
		return bytes1
	case TypeI16:
		return bytes2
	case TypeI32, TypeF32:
		return bytes4
	case TypeV128:
		return bytes16
	case TypeVoid, TypeI64, TypeF64, TypePtr:
		return bytes8
	default:
		return bytes8
	}
}

func devirtRangesOverlap(startA, sizeA, startB, sizeB uint64) bool {
	return startA < startB+sizeB && startB < startA+sizeA
}

func (st *devirtState) invalidateSlotRange(slotID StackSlotID, offset, size uint64) {
	const trackedPtrWidth = 8

	for key := range st.slotDataPtr {
		if key.slotID == slotID && devirtRangesOverlap(offset, size, key.offset, trackedPtrWidth) {
			delete(st.slotDataPtr, key)
		}
	}

	for key := range st.slotFuncID {
		if key.slotID == slotID && devirtRangesOverlap(offset, size, key.offset, trackedPtrWidth) {
			delete(st.slotFuncID, key)
		}
	}
}

func (st *devirtState) trackStore(inst *Inst) {
	if len(inst.Args) < binaryOpArity {
		return
	}

	sptr, ok := st.stackPtrOf[inst.Args[0]]
	if !ok {
		clear(st.slotDataPtr)
		clear(st.slotFuncID)

		return
	}

	storeOff := sptr.offset + inst.ImmInt
	val := inst.Args[1]
	valType := devirtValueType(st.irFunc, val, inst.Type)
	storeSize := devirtByteSize(valType)
	st.invalidateSlotRange(sptr.slotID, storeOff, storeSize)

	const pointerStoreWidth = 8
	if storeSize != pointerStoreWidth {
		return
	}

	key := stackSlotOffset{slotID: sptr.slotID, offset: storeOff}

	if dptr, okData := st.dataPtrOf[val]; okData {
		st.slotDataPtr[key] = dptr
	}

	if callee, okFunc := st.funcAddrOf[val]; okFunc {
		st.slotFuncID[key] = callee
	}
}

func (st *devirtState) trackLoad(inst *Inst) {
	if inst.Result == NoValueID || len(inst.Args) < 1 {
		return
	}

	ptr := inst.Args[0]
	if dptr, ok := st.dataPtrOf[ptr]; ok {
		slot := vtableSlotKey{dataID: dptr.dataID, offset: dptr.offset + inst.ImmInt}
		if callee, found := st.vtableFuncs[slot]; found {
			st.funcAddrOf[inst.Result] = callee
		}

		return
	}

	if sptr, ok := st.stackPtrOf[ptr]; ok {
		key := stackSlotOffset{slotID: sptr.slotID, offset: sptr.offset + inst.ImmInt}
		if dptr, found := st.slotDataPtr[key]; found {
			st.dataPtrOf[inst.Result] = dptr
		}

		if callee, found := st.slotFuncID[key]; found {
			st.funcAddrOf[inst.Result] = callee
		}
	}
}

func (st *devirtState) tryDevirtualizeCall(inst *Inst) {
	if len(inst.Args) < 1 {
		return
	}

	callee, ok := st.funcAddrOf[inst.Args[0]]
	if ok && int(callee) < len(st.mod.Funcs) {
		rewriteIndirectToDirect(st.irFunc, st.mod.Funcs[callee], inst, callee)
	}
}

func devirtValueType(fn *Func, val ValueID, fallback Type) Type {
	if fn != nil && int(val) < len(fn.Values) {
		return fn.Values[val].Type
	}

	return fallback
}

func devirtCallTypesMatch(caller, callee *Func, inst *Inst, callArgs []ValueID) bool {
	for idx, argID := range callArgs {
		if int(argID) >= len(caller.Values) || caller.Values[argID].Type != callee.ParamTypes[idx] {
			return false
		}
	}

	if inst.Result == NoValueID {
		return len(callee.ReturnTypes) == 0
	}

	return len(callee.ReturnTypes) == 1 && callee.ReturnTypes[0] == inst.Type
}

func rewriteIndirectToDirect(caller, callee *Func, inst *Inst, calleeID FuncID) {
	callArgs := inst.Args[1:]
	if caller == nil || callee == nil || len(callArgs) != len(callee.ParamTypes) {
		return
	}

	if !devirtCallTypesMatch(caller, callee, inst, callArgs) {
		return
	}

	inst.Op = OpCall
	inst.Callee = calleeID

	inst.Args = append([]ValueID(nil), callArgs...)
	inst.CallArgABI = append([]ParamABIInfo(nil), callee.ParamABI...)
}

// passTailCallOpt converts self-recursive tail calls into loop-header jumps (splitting EntryBlock
// into a zero-predecessor prologue preheader) and marks register-only cross-function tail calls
// for sibcall `jmp` emission.
func passTailCallOpt(mod *Module, irFunc *Func) bool {
	if irFunc == nil || irFunc.IsExtern || len(irFunc.Blocks) == 0 || len(irFunc.StackSlots) > 0 {
		return false
	}

	loopHeader := NoBlockID
	if funcHasSelfTailCall(irFunc) {
		loopHeader = splitEntryForSelfTCO(irFunc)
	}

	changed := false

	for blockIdx := range irFunc.Blocks {
		if tryOptimizeBlockTailCall(mod, irFunc, &irFunc.Blocks[blockIdx], loopHeader) {
			changed = true
		}
	}

	return changed
}

func funcHasSelfTailCall(irFunc *Func) bool {
	entryParamCount := len(irFunc.Blocks[irFunc.EntryBlock].Params)

	for blockIdx := range irFunc.Blocks {
		blk := &irFunc.Blocks[blockIdx]
		if blk.Term == NoInstID || len(blk.Insts) == 0 {
			continue
		}

		term := &irFunc.Insts[blk.Term]
		if term.Op != OpReturn {
			continue
		}

		lastInst := &irFunc.Insts[blk.Insts[len(blk.Insts)-1]]
		if lastInst.Op == OpCall &&
			lastInst.Callee == irFunc.ID &&
			len(lastInst.Args) == entryParamCount &&
			returnMatchesCall(lastInst, term) {
			return true
		}
	}

	return false
}

func splitEntryForSelfTCO(irFunc *Func) BlockID {
	entryID := irFunc.EntryBlock
	loopHeader := irFunc.NewBlock()

	entry := &irFunc.Blocks[entryID]
	header := &irFunc.Blocks[loopHeader]

	header.Insts = entry.Insts
	header.Term = entry.Term
	entry.Insts = nil
	entry.Term = NoInstID

	for _, instID := range header.Insts {
		reassignInstDefBlock(irFunc, instID, loopHeader)
	}

	if header.Term != NoInstID {
		reassignInstDefBlock(irFunc, header.Term, loopHeader)
	}

	newParams := make([]ValueID, len(entry.Params))
	jumpArgs := make([]ValueID, len(entry.Params))

	for idx, oldParam := range entry.Params {
		newParams[idx] = irFunc.NewBlockParam(loopHeader, irFunc.Values[oldParam].Type)
		jumpArgs[idx] = oldParam
	}

	if len(entry.Params) > 0 {
		remap := newValueRemap(len(irFunc.Values))
		for idx, oldParam := range entry.Params {
			remap[oldParam] = newParams[idx]
		}

		applyValueRemap(irFunc, remap)
	}

	irFunc.AppendInst(entryID, Inst{
		ID:           0,
		Op:           OpJump,
		Type:         TypeVoid,
		Result:       NoValueID,
		ExtraResults: nil,
		Args:         nil,
		CallArgABI:   nil,
		ImmInt:       0,
		CmpPred:      0,
		Signed:       false,
		IsTailCall:   false,
		Target:       loopHeader,
		TargetArgs:   jumpArgs,
		ElseTarget:   NoBlockID,
		ElseArgs:     nil,
		SwitchCases:  nil,
		Callee:       0,
		RuntimeSym:   "",
		DataID:       0,
		SlotID:       0,
	})

	return loopHeader
}

func reassignInstDefBlock(irFunc *Func, instID InstID, newBlock BlockID) {
	inst := &irFunc.Insts[instID]
	if inst.Result != NoValueID {
		irFunc.Values[inst.Result].DefBlock = newBlock
	}

	for _, extra := range inst.ExtraResults {
		if extra != NoValueID {
			irFunc.Values[extra].DefBlock = newBlock
		}
	}
}

func tryOptimizeBlockTailCall(mod *Module, irFunc *Func, blk *Block, loopHeader BlockID) bool {
	lastInst, term, ok := extractTailCallPair(irFunc, blk)
	if !ok {
		return false
	}

	if loopHeader != NoBlockID &&
		lastInst.Callee == irFunc.ID &&
		len(lastInst.Args) == len(irFunc.Blocks[loopHeader].Params) {
		rewriteSelfTailCall(blk, lastInst, term, loopHeader)

		return true
	}

	if !lastInst.IsTailCall && isEligibleSibcall(mod, irFunc, lastInst) {
		lastInst.IsTailCall = true

		return true
	}

	return false
}

func extractTailCallPair(irFunc *Func, blk *Block) (*Inst, *Inst, bool) {
	if blk.Term == NoInstID || len(blk.Insts) == 0 {
		return nil, nil, false
	}

	term := &irFunc.Insts[blk.Term]
	if term.Op != OpReturn {
		return nil, nil, false
	}

	lastInst := &irFunc.Insts[blk.Insts[len(blk.Insts)-1]]
	if lastInst.Op != OpCall || !returnMatchesCall(lastInst, term) {
		return nil, nil, false
	}

	return lastInst, term, true
}

func returnMatchesCall(callInst, retTerm *Inst) bool {
	var callResults []ValueID
	if callInst.Result != NoValueID {
		callResults = append(callResults, callInst.Result)
		callResults = append(callResults, callInst.ExtraResults...)
	}

	return slices.Equal(callResults, retTerm.Args)
}

func rewriteSelfTailCall(blk *Block, callInst, retTerm *Inst, loopHeader BlockID) {
	blk.Insts = blk.Insts[:len(blk.Insts)-1]
	retTerm.Op = OpJump
	retTerm.Args = nil
	retTerm.Target = loopHeader

	retTerm.TargetArgs = append([]ValueID(nil), callInst.Args...)
	retTerm.ElseTarget = NoBlockID
	retTerm.ElseArgs = nil
}

func isEligibleSibcall(mod *Module, caller *Func, callInst *Inst) bool {
	if int(callInst.Callee) >= len(mod.Funcs) {
		return false
	}

	callee := mod.Funcs[callInst.Callee]
	if callee == nil || callee.IsVariadic || caller.IsVariadic || !slices.Equal(caller.ReturnTypes, callee.ReturnTypes) {
		return false
	}

	return callFitsInRegisters(callee.ParamTypes, callee.ParamABI) &&
		callFitsInRegisters(caller.ParamTypes, caller.ParamABI)
}

func callFitsInRegisters(paramTypes []Type, paramABI []ParamABIInfo) bool {
	intRegs := 0
	xmmRegs := 0

	for idx, typ := range paramTypes {
		if idx < len(paramABI) && paramABI[idx].Kind == ParamABIByVal {
			return false
		}

		if typ == TypeF32 || typ == TypeF64 {
			xmmRegs++
			if xmmRegs > maxSysVXMMRegs {
				return false
			}

			continue
		}

		if typ == TypeV128 {
			return false
		}

		intRegs++
		if intRegs > maxSysVIntRegs {
			return false
		}
	}

	return true
}
