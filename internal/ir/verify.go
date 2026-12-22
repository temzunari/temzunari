package ir

import "fmt"

// Verify validates SSA form, type consistency, block-argument arity/types,
// definition/use metadata consistency, and dominance across every function in mod.
func Verify(mod *Module) error {
	if mod == nil {
		return fmt.Errorf("%w: nil module", ErrVerify)
	}

	if len(mod.Funcs) == 0 {
		if mod.EntryFunc == NoFuncID {
			return nil
		}

		return fmt.Errorf("%w: module contains no functions", ErrVerify)
	}

	if mod.EntryFunc != NoFuncID && int(mod.EntryFunc) >= len(mod.Funcs) {
		return fmt.Errorf("%w: invalid entry function id %d", ErrVerify, mod.EntryFunc)
	}

	if mod.HasInitFunc && int(mod.InitFunc) >= len(mod.Funcs) {
		return fmt.Errorf("%w: invalid init function id %d", ErrVerify, mod.InitFunc)
	}

	for _, irFunc := range mod.Funcs {
		err := verifyFunc(mod, irFunc)
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyFunc(mod *Module, irFunc *Func) error {
	if irFunc == nil {
		return fmt.Errorf("%w: nil function", ErrVerify)
	}

	if irFunc.IsExtern {
		return nil
	}

	err := verifyFuncHeader(irFunc)
	if err != nil {
		return err
	}

	defCount, err := verifyDefUniqueness(irFunc)
	if err != nil {
		return err
	}

	dom := computeDomTree(irFunc)

	for blockIdx := range irFunc.Blocks {
		blockID := BlockID(blockIdx)

		err = verifyBlock(mod, irFunc, blockID, &dom, defCount)
		if err != nil {
			return err
		}

		if blockID != irFunc.EntryBlock && blockTargetsEntry(irFunc, blockID) {
			return fmt.Errorf(
				"%w: function `%s` bb%d jumps back to entry block bb%d",
				ErrVerify, irFunc.LinkName, blockID, irFunc.EntryBlock,
			)
		}
	}

	if blockTargetsEntry(irFunc, irFunc.EntryBlock) {
		return fmt.Errorf(
			"%w: function `%s` entry block bb%d jumps to itself",
			ErrVerify, irFunc.LinkName, irFunc.EntryBlock,
		)
	}

	return nil
}

func blockTargetsEntry(irFunc *Func, blockID BlockID) bool {
	termID := irFunc.Blocks[blockID].Term
	if termID == NoInstID {
		return false
	}

	term := &irFunc.Insts[termID]
	entry := irFunc.EntryBlock

	if term.Op == OpJump {
		return term.Target == entry
	}

	if term.Op == OpBranch {
		return term.Target == entry || term.ElseTarget == entry
	}

	if term.Op == OpSwitch {
		if term.Target == entry {
			return true
		}

		for _, sc := range term.SwitchCases {
			if sc.Target == entry {
				return true
			}
		}
	}

	return false
}

func verifyFuncHeader(irFunc *Func) error {
	if len(irFunc.Blocks) == 0 {
		return fmt.Errorf("%w: function `%s` has no blocks", ErrVerify, irFunc.LinkName)
	}

	if int(irFunc.EntryBlock) >= len(irFunc.Blocks) {
		return fmt.Errorf("%w: function `%s` has invalid entry block", ErrVerify, irFunc.LinkName)
	}

	entryParams := irFunc.Blocks[irFunc.EntryBlock].Params
	if len(entryParams) != len(irFunc.ParamTypes) {
		return fmt.Errorf(
			"%w: function `%s` entry params (%d) != signature params (%d)",
			ErrVerify, irFunc.LinkName, len(entryParams), len(irFunc.ParamTypes),
		)
	}

	for paramIdx, paramVal := range entryParams {
		if int(paramVal) >= len(irFunc.Values) {
			return fmt.Errorf("%w: function `%s` entry param v%d out of range", ErrVerify, irFunc.LinkName, paramVal)
		}

		if irFunc.Values[paramVal].Type != irFunc.ParamTypes[paramIdx] {
			return fmt.Errorf(
				"%w: function `%s` entry param %d type %s != signature %s",
				ErrVerify,
				irFunc.LinkName,
				paramIdx,
				irFunc.Values[paramVal].Type.String(),
				irFunc.ParamTypes[paramIdx].String(),
			)
		}
	}

	return nil
}

func verifyDefUniqueness(irFunc *Func) ([]int, error) {
	defCount := make([]int, len(irFunc.Values))
	instPlaced := make([]bool, len(irFunc.Insts))

	for blockIdx := range irFunc.Blocks {
		block := &irFunc.Blocks[blockIdx]
		if int(block.ID) != blockIdx {
			return nil, fmt.Errorf(
				"%w: function `%s` block[%d] has mismatched id %d",
				ErrVerify, irFunc.LinkName, blockIdx, block.ID,
			)
		}

		err := countBlockDefs(irFunc, block, defCount, instPlaced)
		if err != nil {
			return nil, err
		}
	}

	for valIdx, count := range defCount {
		if count > 1 {
			return nil, fmt.Errorf("%w: function `%s` SSA value v%d defined %d times", ErrVerify, irFunc.LinkName, valIdx, count)
		}
	}

	return defCount, nil
}

func countBlockDefs(irFunc *Func, block *Block, defCount []int, instPlaced []bool) error {
	err := countBlockParamDefs(irFunc, block, defCount)
	if err != nil {
		return err
	}

	for _, instID := range block.Insts {
		err = countInstDefs(irFunc, block.ID, instID, defCount, instPlaced)
		if err != nil {
			return err
		}
	}

	return verifyBlockTermPlacement(irFunc, block, instPlaced)
}

func countBlockParamDefs(irFunc *Func, block *Block, defCount []int) error {
	for _, param := range block.Params {
		if int(param) >= len(irFunc.Values) {
			return fmt.Errorf("%w: function `%s` block param v%d out of range", ErrVerify, irFunc.LinkName, param)
		}

		val := irFunc.Values[param]
		if !val.IsParam || val.DefBlock != block.ID {
			return fmt.Errorf(
				"%w: function `%s` block param v%d metadata mismatch (isParam=%v defBlock=bb%d want bb%d)",
				ErrVerify, irFunc.LinkName, param, val.IsParam, val.DefBlock, block.ID,
			)
		}

		defCount[param]++
	}

	return nil
}

func verifyBlockTermPlacement(irFunc *Func, block *Block, instPlaced []bool) error {
	if block.Term == NoInstID {
		return fmt.Errorf("%w: function `%s` bb%d missing terminator", ErrVerify, irFunc.LinkName, block.ID)
	}

	if int(block.Term) >= len(irFunc.Insts) || !irFunc.Insts[block.Term].Op.IsTerminator() {
		return fmt.Errorf("%w: function `%s` bb%d invalid terminator", ErrVerify, irFunc.LinkName, block.ID)
	}

	if instPlaced[block.Term] {
		return fmt.Errorf(
			"%w: function `%s` terminator inst %d placed multiple times",
			ErrVerify, irFunc.LinkName, block.Term,
		)
	}

	instPlaced[block.Term] = true

	return nil
}

func countInstDefs(irFunc *Func, blockID BlockID, instID InstID, defCount []int, instPlaced []bool) error {
	if int(instID) >= len(irFunc.Insts) {
		return fmt.Errorf("%w: function `%s` invalid inst id %d", ErrVerify, irFunc.LinkName, instID)
	}

	if instPlaced[instID] {
		return fmt.Errorf("%w: function `%s` inst %d placed multiple times", ErrVerify, irFunc.LinkName, instID)
	}

	instPlaced[instID] = true

	inst := &irFunc.Insts[instID]
	if inst.Op.IsTerminator() {
		return fmt.Errorf("%w: function `%s` terminator %s inside block body", ErrVerify, irFunc.LinkName, inst.Op.String())
	}

	if inst.Result != NoValueID {
		err := recordInstDefVal(irFunc, blockID, instID, inst.Result, defCount)
		if err != nil {
			return err
		}

		if irFunc.Values[inst.Result].Type != inst.Type {
			return fmt.Errorf(
				"%w: function `%s` inst %s result v%d type %s != inst type %s",
				ErrVerify,
				irFunc.LinkName,
				inst.Op.String(),
				inst.Result,
				irFunc.Values[inst.Result].Type.String(),
				inst.Type.String(),
			)
		}
	}

	for _, extra := range inst.ExtraResults {
		err := recordInstDefVal(irFunc, blockID, instID, extra, defCount)
		if err != nil {
			return err
		}
	}

	return nil
}

func recordInstDefVal(irFunc *Func, blockID BlockID, instID InstID, valID ValueID, defCount []int) error {
	if int(valID) >= len(irFunc.Values) {
		return fmt.Errorf("%w: function `%s` result v%d out of range", ErrVerify, irFunc.LinkName, valID)
	}

	val := irFunc.Values[valID]
	if val.IsParam || val.DefBlock != blockID || val.DefInst != instID {
		return fmt.Errorf(
			"%w: function `%s` v%d metadata mismatch (isParam=%v defBlock=bb%d defInst=%d want bb%d/%d)",
			ErrVerify, irFunc.LinkName, valID, val.IsParam, val.DefBlock, val.DefInst, blockID, instID,
		)
	}

	defCount[valID]++

	return nil
}

func verifyBlock(mod *Module, irFunc *Func, blockID BlockID, dom *domTree, defCount []int) error {
	block := &irFunc.Blocks[blockID]
	reachable := dom.rpoIdx[blockID] >= 0

	var instPos map[InstID]int
	if reachable {
		instPos = make(map[InstID]int, len(block.Insts)+1)
		for pos, instID := range block.Insts {
			instPos[instID] = pos
		}

		instPos[block.Term] = len(block.Insts)
	}

	for pos, instID := range block.Insts {
		err := verifyInst(mod, irFunc, blockID, &irFunc.Insts[instID], pos, instPos, dom, defCount, reachable)
		if err != nil {
			return err
		}
	}

	term := &irFunc.Insts[block.Term]

	err := verifyInst(mod, irFunc, blockID, term, len(block.Insts), instPos, dom, defCount, reachable)
	if err != nil {
		return err
	}

	return verifyTerminatorEdges(irFunc, blockID, term)
}

func verifyInst(
	mod *Module,
	irFunc *Func,
	blockID BlockID,
	inst *Inst,
	pos int,
	instPos map[InstID]int,
	dom *domTree,
	defCount []int,
	reachable bool,
) error {
	err := verifyInstUses(irFunc, blockID, inst, pos, instPos, dom, defCount, reachable)
	if err != nil {
		return err
	}

	err = verifyInstArityAndTypes(irFunc, inst)
	if err != nil {
		return err
	}

	return verifyInstRefs(mod, irFunc, inst)
}

func verifyInstUses(
	irFunc *Func,
	blockID BlockID,
	inst *Inst,
	pos int,
	instPos map[InstID]int,
	dom *domTree,
	defCount []int,
	reachable bool,
) error {
	for _, list := range [][]ValueID{inst.Args, inst.TargetArgs, inst.ElseArgs} {
		for _, arg := range list {
			if int(arg) >= len(irFunc.Values) {
				return fmt.Errorf("%w: function `%s` uses invalid v%d", ErrVerify, irFunc.LinkName, arg)
			}

			if !reachable {
				continue
			}

			err := verifyUseDominated(irFunc, blockID, pos, arg, instPos, dom, defCount)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func verifyInstArityAndTypes(irFunc *Func, inst *Inst) error {
	const (
		arityZero = 0
		arityOne  = 1
	)

	switch inst.Op {
	case OpInvalid:
		return fmt.Errorf("%w: function `%s` contains OpInvalid", ErrVerify, irFunc.LinkName)
	case OpConstInt, OpConstFloat, OpDataAddr, OpGlobalAddr, OpFuncAddr, OpStackAddr,
		OpAtomicFence, OpJump, OpTrap, OpUnreachable:
		return verifyArgCount(irFunc, inst, arityZero)
	case OpBranch:
		return verifyArgCount(irFunc, inst, arityOne)
	case OpSwitch:
		return verifySwitchInst(irFunc, inst)
	case OpCopy, OpBitNot, OpFNeg, OpLoad, OpVolatileLoad, OpAtomicLoad, OpMemZero, OpZExt, OpSExt, OpTrunc,
		OpBitCast, OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc,
		OpVLoad128, OpVSplatI32, OpVSplatF64, OpVExtractLane:
		return verifyUnaryInstTypes(irFunc, inst)
	case OpAdd, OpSub, OpMul, OpSDiv, OpUDiv, OpSRem, OpURem,
		OpAnd, OpOr, OpXor, OpShl, OpLShr, OpAShr,
		OpCheckedAdd, OpCheckedSub, OpCheckedMul,
		OpFAdd, OpFSub, OpFMul, OpFDiv,
		OpVAddI32, OpVSubI32, OpVAddF64, OpVMulF64, OpVStore128,
		OpICmp, OpFCmp, OpStore, OpVolatileStore, OpAtomicStore,
		OpAtomicRmwAdd, OpAtomicRmwSub, OpAtomicRmwAnd, OpAtomicRmwOr, OpAtomicRmwXor, OpAtomicXchg,
		OpMemCopy:
		return verifyBinaryInstTypes(irFunc, inst)
	case OpAtomicCmpXchg:
		return verifyAtomicCmpXchgTypes(irFunc, inst)
	case OpCallIndirect, OpSyscall, OpCall, OpCallRuntime, OpReturn:
		return verifyCallOrReturnArity(irFunc, inst)
	default:
		return fmt.Errorf("%w: function `%s` unknown opcode %d", ErrVerify, irFunc.LinkName, inst.Op)
	}
}

func verifyCallOrReturnArity(irFunc *Func, inst *Inst) error {
	if inst.Op == OpCallIndirect || inst.Op == OpSyscall {
		return verifyVarArgInstTypes(irFunc, inst)
	}

	return nil
}

func verifyVarArgInstTypes(irFunc *Func, inst *Inst) error {
	const (
		arityOne  = 1
		maxSysArg = 7
	)

	if inst.Op == OpCallIndirect {
		if len(inst.Args) < arityOne || irFunc.Values[inst.Args[0]].Type != TypePtr {
			return fmt.Errorf("%w: function `%s` call_indirect requires ptr callee", ErrVerify, irFunc.LinkName)
		}

		return nil
	}

	if len(inst.Args) < arityOne || len(inst.Args) > maxSysArg {
		return fmt.Errorf(
			"%w: function `%s` syscall arg count %d out of range [1..7]",
			ErrVerify, irFunc.LinkName, len(inst.Args),
		)
	}

	return nil
}

func verifyArgCount(irFunc *Func, inst *Inst, want int) error {
	if len(inst.Args) != want {
		return fmt.Errorf(
			"%w: function `%s` op %s has %d args, want %d",
			ErrVerify, irFunc.LinkName, inst.Op.String(), len(inst.Args), want,
		)
	}

	return nil
}

func verifySwitchInst(irFunc *Func, inst *Inst) error {
	const arityOne = 1

	err := verifyArgCount(irFunc, inst, arityOne)
	if err != nil {
		return err
	}

	scrutType := irFunc.Values[inst.Args[0]].Type
	if !isIntIRType(scrutType) {
		return fmt.Errorf(
			"%w: function `%s` switch scrutinee must be integer, got %s",
			ErrVerify, irFunc.LinkName, scrutType.String(),
		)
	}

	return nil
}

func verifyUnaryInstTypes(irFunc *Func, inst *Inst) error {
	const arityOne = 1

	err := verifyArgCount(irFunc, inst, arityOne)
	if err != nil {
		return err
	}

	argType := irFunc.Values[inst.Args[0]].Type

	handlers := [...]func(*Func, *Inst, Type) error{
		OpLoad:         verifyPtrUnary,
		OpVolatileLoad: verifyPtrUnary,
		OpAtomicLoad:   verifyPtrUnary,
		OpMemZero:      verifyPtrUnary,
		OpVLoad128:     verifyVectorUnaryType,
		OpVSplatI32:    verifyVectorUnaryType,
		OpVSplatF64:    verifyVectorUnaryType,
		OpVExtractLane: verifyVectorUnaryType,
		OpZExt:         verifyWidthCastType,
		OpSExt:         verifyWidthCastType,
		OpTrunc:        verifyWidthCastType,
		OpBitCast:      verifyFloatOrBitCastType,
		OpSIToFP:       verifyFloatOrBitCastType,
		OpUIToFP:       verifyFloatOrBitCastType,
		OpFPToSI:       verifyFloatOrBitCastType,
		OpFPToUI:       verifyFloatOrBitCastType,
		OpFPExt:        verifyFloatOrBitCastType,
		OpFPTrunc:      verifyFloatOrBitCastType,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](irFunc, inst, argType)
	}

	return verifyCopyOrUnarySameType(irFunc, inst, argType)
}

func verifyPtrUnary(irFunc *Func, inst *Inst, argType Type) error {
	return verifyPtrArgType(irFunc, inst.Op, argType)
}

func verifyCopyOrUnarySameType(irFunc *Func, inst *Inst, argType Type) error {
	if inst.Op == OpCopy && argType.ByteSize() != inst.Type.ByteSize() {
		return fmt.Errorf(
			"%w: function `%s` copy width mismatch %s -> %s",
			ErrVerify, irFunc.LinkName, argType.String(), inst.Type.String(),
		)
	}

	if (inst.Op == OpBitNot || inst.Op == OpFNeg) && argType != inst.Type {
		return fmt.Errorf(
			"%w: function `%s` %s type mismatch %s != %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), argType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyVectorUnaryType(irFunc *Func, inst *Inst, argType Type) error {
	if inst.Op == OpVLoad128 {
		if argType != TypePtr || inst.Type != TypeV128 {
			return fmt.Errorf("%w: function `%s` vload128 expects ptr -> v128", ErrVerify, irFunc.LinkName)
		}

		return nil
	}

	if inst.Op == OpVExtractLane {
		return verifyVectorExtractType(irFunc, inst, argType)
	}

	wantArg := TypeF64
	if inst.Op == OpVSplatI32 {
		wantArg = TypeI32
	}

	if argType != wantArg || inst.Type != TypeV128 {
		return fmt.Errorf(
			"%w: function `%s` %s expects %s -> v128",
			ErrVerify, irFunc.LinkName, inst.Op.String(), wantArg.String(),
		)
	}

	return nil
}

func verifyVectorExtractType(irFunc *Func, inst *Inst, argType Type) error {
	const (
		lanesI32 = 4
		lanesF64 = 2
	)

	if argType != TypeV128 {
		return fmt.Errorf("%w: function `%s` vextract_lane expects v128 input", ErrVerify, irFunc.LinkName)
	}

	if inst.Type != TypeI32 && inst.Type != TypeF64 {
		return fmt.Errorf("%w: function `%s` vextract_lane expects i32 or f64 result", ErrVerify, irFunc.LinkName)
	}

	maxLane := uint64(lanesF64)
	if inst.Type == TypeI32 {
		maxLane = lanesI32
	}

	if inst.ImmInt >= maxLane {
		return fmt.Errorf("%w: function `%s` vextract_lane index %d out of range", ErrVerify, irFunc.LinkName, inst.ImmInt)
	}

	return nil
}

func verifyWidthCastType(irFunc *Func, inst *Inst, argType Type) error {
	if inst.Op == OpTrunc {
		if argType.ByteSize() <= inst.Type.ByteSize() {
			return fmt.Errorf(
				"%w: function `%s` trunc from %s to %s must narrow",
				ErrVerify, irFunc.LinkName, argType.String(), inst.Type.String(),
			)
		}

		return nil
	}

	if argType.ByteSize() >= inst.Type.ByteSize() {
		return fmt.Errorf(
			"%w: function `%s` %s from %s to %s must widen",
			ErrVerify, irFunc.LinkName, inst.Op.String(), argType.String(), inst.Type.String(),
		)
	}

	return nil
}

func isIntIRType(typ Type) bool {
	return typ == TypeI8 || typ == TypeI16 || typ == TypeI32 || typ == TypeI64
}

func isFloatIRType(typ Type) bool {
	return typ == TypeF32 || typ == TypeF64
}

func verifyFloatOrBitCastType(irFunc *Func, inst *Inst, argType Type) error {
	if inst.Op == OpBitCast {
		return verifyBitCastType(irFunc, inst, argType)
	}

	if inst.Op == OpSIToFP || inst.Op == OpUIToFP {
		return verifyIntToFloatType(irFunc, inst, argType)
	}

	if inst.Op == OpFPToSI || inst.Op == OpFPToUI {
		return verifyFloatToIntType(irFunc, inst, argType)
	}

	return verifyFPWidthCastType(irFunc, inst, argType)
}

func verifyBitCastType(irFunc *Func, inst *Inst, argType Type) error {
	if argType == TypeVoid || inst.Type == TypeVoid || argType.ByteSize() != inst.Type.ByteSize() {
		return fmt.Errorf(
			"%w: function `%s` bitcast width mismatch %s -> %s",
			ErrVerify, irFunc.LinkName, argType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyIntToFloatType(irFunc *Func, inst *Inst, argType Type) error {
	if !isIntIRType(argType) || !isFloatIRType(inst.Type) {
		return fmt.Errorf(
			"%w: function `%s` %s expects int->float, got %s -> %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), argType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyFloatToIntType(irFunc *Func, inst *Inst, argType Type) error {
	if !isFloatIRType(argType) || !isIntIRType(inst.Type) {
		return fmt.Errorf(
			"%w: function `%s` %s expects float->int, got %s -> %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), argType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyFPWidthCastType(irFunc *Func, inst *Inst, argType Type) error {
	if inst.Op == OpFPExt && (argType != TypeF32 || inst.Type != TypeF64) {
		return fmt.Errorf(
			"%w: function `%s` fpext expects f32 -> f64, got %s -> %s",
			ErrVerify, irFunc.LinkName, argType.String(), inst.Type.String(),
		)
	}

	if inst.Op == OpFPTrunc && (argType != TypeF64 || inst.Type != TypeF32) {
		return fmt.Errorf(
			"%w: function `%s` fptrunc expects f64 -> f32, got %s -> %s",
			ErrVerify, irFunc.LinkName, argType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyPtrArgType(irFunc *Func, irOp Op, argType Type) error {
	if argType != TypePtr {
		return fmt.Errorf(
			"%w: function `%s` %s expects ptr address, got %s",
			ErrVerify, irFunc.LinkName, irOp.String(), argType.String(),
		)
	}

	return nil
}

func verifyBinaryInstTypes(irFunc *Func, inst *Inst) error {
	const arityTwo = 2

	err := verifyArgCount(irFunc, inst, arityTwo)
	if err != nil {
		return err
	}

	lhsType := irFunc.Values[inst.Args[0]].Type
	rhsType := irFunc.Values[inst.Args[1]].Type

	handlers := [...]func(*Func, *Inst, Type, Type) error{
		OpStore:         verifyStoreBinary,
		OpVolatileStore: verifyStoreBinary,
		OpAtomicStore:   verifyStoreBinary,
		OpAtomicRmwAdd:  verifyAtomicRmwBinary,
		OpAtomicRmwSub:  verifyAtomicRmwBinary,
		OpAtomicRmwAnd:  verifyAtomicRmwBinary,
		OpAtomicRmwOr:   verifyAtomicRmwBinary,
		OpAtomicRmwXor:  verifyAtomicRmwBinary,
		OpAtomicXchg:    verifyAtomicRmwBinary,
		OpVStore128:     verifyVectorBinaryTypes,
		OpVAddI32:   verifyVectorBinaryTypes,
		OpVSubI32:   verifyVectorBinaryTypes,
		OpVAddF64:   verifyVectorBinaryTypes,
		OpVMulF64:   verifyVectorBinaryTypes,
		OpMemCopy:   verifyMemCopyBinary,
		OpICmp:      verifyCmpTypes,
		OpFCmp:      verifyCmpTypes,
		OpAdd:       verifyAddSubTypes,
		OpSub:       verifyAddSubTypes,
		OpShl:       verifyShiftBinary,
		OpLShr:      verifyShiftBinary,
		OpAShr:      verifyShiftBinary,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](irFunc, inst, lhsType, rhsType)
	}

	return verifySameBinaryTypes(irFunc, inst, lhsType, rhsType)
}

func verifyStoreBinary(irFunc *Func, inst *Inst, lhsType, _ Type) error {
	return verifyPtrArgType(irFunc, inst.Op, lhsType)
}

func verifyAtomicRmwBinary(irFunc *Func, inst *Inst, lhsType, rhsType Type) error {
	err := verifyPtrArgType(irFunc, inst.Op, lhsType)
	if err != nil {
		return err
	}

	if rhsType != inst.Type {
		return fmt.Errorf(
			"%w: function `%s` %s value type %s != result %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), rhsType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyAtomicCmpXchgTypes(irFunc *Func, inst *Inst) error {
	const arityThree = 3

	err := verifyArgCount(irFunc, inst, arityThree)
	if err != nil {
		return err
	}

	ptrType := irFunc.Values[inst.Args[0]].Type

	err = verifyPtrArgType(irFunc, inst.Op, ptrType)
	if err != nil {
		return err
	}

	expType := irFunc.Values[inst.Args[1]].Type
	desType := irFunc.Values[inst.Args[2]].Type

	if expType != inst.Type || desType != inst.Type {
		return fmt.Errorf(
			"%w: function `%s` atomic_cmpxchg expects (%s, %s) -> %s",
			ErrVerify, irFunc.LinkName, expType.String(), desType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyMemCopyBinary(irFunc *Func, _ *Inst, lhsType, rhsType Type) error {
	return verifyMemCopyTypes(irFunc, lhsType, rhsType)
}

func verifyShiftBinary(irFunc *Func, inst *Inst, lhsType, _ Type) error {
	if lhsType != inst.Type {
		return fmt.Errorf(
			"%w: function `%s` %s lhs %s != result %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), lhsType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyVectorBinaryTypes(irFunc *Func, inst *Inst, lhsType, rhsType Type) error {
	if inst.Op == OpVStore128 {
		if lhsType != TypePtr || rhsType != TypeV128 {
			return fmt.Errorf("%w: function `%s` vstore128 expects (ptr, v128)", ErrVerify, irFunc.LinkName)
		}

		return nil
	}

	if lhsType != TypeV128 || rhsType != TypeV128 || inst.Type != TypeV128 {
		return fmt.Errorf("%w: function `%s` %s expects v128 operands", ErrVerify, irFunc.LinkName, inst.Op.String())
	}

	return nil
}

func verifyMemCopyTypes(irFunc *Func, lhsType, rhsType Type) error {
	if lhsType != TypePtr || rhsType != TypePtr {
		return fmt.Errorf(
			"%w: function `%s` memcopy expects (ptr, ptr), got (%s, %s)",
			ErrVerify, irFunc.LinkName, lhsType.String(), rhsType.String(),
		)
	}

	return nil
}

func verifyCmpTypes(irFunc *Func, inst *Inst, lhsType, rhsType Type) error {
	if inst.Type != TypeI8 {
		return fmt.Errorf(
			"%w: function `%s` %s result must be i8, got %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), inst.Type.String(),
		)
	}

	if lhsType.ByteSize() != rhsType.ByteSize() {
		return fmt.Errorf(
			"%w: function `%s` %s operand width mismatch %s vs %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), lhsType.String(), rhsType.String(),
		)
	}

	return nil
}

func verifyAddSubTypes(irFunc *Func, inst *Inst, lhsType, rhsType Type) error {
	if lhsType.ByteSize() != rhsType.ByteSize() || lhsType.ByteSize() != inst.Type.ByteSize() {
		return fmt.Errorf(
			"%w: function `%s` %s width mismatch (%s, %s) -> %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), lhsType.String(), rhsType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifySameBinaryTypes(irFunc *Func, inst *Inst, lhsType, rhsType Type) error {
	if lhsType != rhsType || lhsType != inst.Type {
		return fmt.Errorf(
			"%w: function `%s` %s type mismatch (%s, %s) -> %s",
			ErrVerify, irFunc.LinkName, inst.Op.String(), lhsType.String(), rhsType.String(), inst.Type.String(),
		)
	}

	return nil
}

func verifyInstRefs(mod *Module, irFunc *Func, inst *Inst) error {
	switch inst.Op {
	case OpDataAddr, OpTrap, OpCheckedAdd, OpCheckedSub, OpCheckedMul:
		if int(inst.DataID) >= len(mod.ReadOnlyData) {
			return fmt.Errorf(
				"%w: function `%s` %s references invalid data id %d",
				ErrVerify, irFunc.LinkName, inst.Op.String(), inst.DataID,
			)
		}
	case OpStackAddr:
		if int(inst.SlotID) >= len(irFunc.StackSlots) {
			return fmt.Errorf("%w: function `%s` stack_addr references invalid slot %d", ErrVerify, irFunc.LinkName, inst.SlotID)
		}
	case OpFuncAddr:
		if int(inst.Callee) >= len(mod.Funcs) {
			return fmt.Errorf(
				"%w: function `%s` func_addr references invalid func id %d",
				ErrVerify, irFunc.LinkName, inst.Callee,
			)
		}
	case OpCall:
		return verifyCallInstRef(mod, irFunc, inst)
	case OpInvalid, OpConstInt, OpConstFloat, OpGlobalAddr, OpCopy,
		OpAdd, OpSub, OpMul, OpSDiv, OpUDiv, OpSRem, OpURem, OpAnd, OpOr, OpXor,
		OpShl, OpLShr, OpAShr, OpBitNot, OpFAdd, OpFSub, OpFMul, OpFDiv, OpFNeg,
		OpICmp, OpFCmp, OpLoad, OpStore,
		OpVolatileLoad, OpVolatileStore, OpAtomicLoad, OpAtomicStore,
		OpAtomicRmwAdd, OpAtomicRmwSub, OpAtomicRmwAnd, OpAtomicRmwOr,
		OpAtomicRmwXor, OpAtomicXchg, OpAtomicCmpXchg, OpAtomicFence,
		OpMemCopy, OpMemZero, OpZExt, OpSExt, OpTrunc,
		OpBitCast, OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc,
		OpVLoad128, OpVStore128, OpVAddI32, OpVSubI32, OpVAddF64, OpVMulF64,
		OpVSplatI32, OpVSplatF64, OpVExtractLane,
		OpCallIndirect, OpCallRuntime, OpSyscall, OpJump, OpBranch, OpSwitch, OpReturn, OpUnreachable:
	}

	return nil
}

func verifyCallInstRef(mod *Module, irFunc *Func, inst *Inst) error {
	if int(inst.Callee) >= len(mod.Funcs) {
		return fmt.Errorf("%w: function `%s` calls invalid func id %d", ErrVerify, irFunc.LinkName, inst.Callee)
	}

	callee := mod.Funcs[inst.Callee]
	if callee.IsVariadic {
		if len(inst.Args) < len(callee.ParamTypes) {
			return fmt.Errorf(
				"%w: function `%s` calls variadic `%s` with %d args, want at least %d",
				ErrVerify, irFunc.LinkName, callee.LinkName, len(inst.Args), len(callee.ParamTypes),
			)
		}
	} else if len(inst.Args) != len(callee.ParamTypes) {
		return fmt.Errorf(
			"%w: function `%s` calls `%s` with %d args, want %d",
			ErrVerify, irFunc.LinkName, callee.LinkName, len(inst.Args), len(callee.ParamTypes),
		)
	}

	checkLimit := min(len(inst.Args), len(callee.ParamTypes))
	for argIdx := range checkLimit {
		argVal := inst.Args[argIdx]
		gotType := irFunc.Values[argVal].Type
		wantType := callee.ParamTypes[argIdx]

		if gotType != wantType {
			return fmt.Errorf(
				"%w: function `%s` calls `%s` arg %d type %s != param %s",
				ErrVerify, irFunc.LinkName, callee.LinkName, argIdx, gotType.String(), wantType.String(),
			)
		}
	}

	return verifyCallResults(irFunc, callee, inst)
}

func verifyCallResults(irFunc *Func, callee *Func, inst *Inst) error {
	if len(callee.ReturnTypes) == 0 {
		if inst.Result != NoValueID || len(inst.ExtraResults) != 0 {
			return fmt.Errorf("%w: function `%s` void call to `%s` defines result", ErrVerify, irFunc.LinkName, callee.LinkName)
		}

		return nil
	}

	if inst.Result == NoValueID {
		return nil
	}

	totalDefs := 1 + len(inst.ExtraResults)
	if totalDefs != len(callee.ReturnTypes) {
		return fmt.Errorf(
			"%w: function `%s` call to `%s` defines %d results, want %d",
			ErrVerify, irFunc.LinkName, callee.LinkName, totalDefs, len(callee.ReturnTypes),
		)
	}

	if irFunc.Values[inst.Result].Type != callee.ReturnTypes[0] {
		return fmt.Errorf(
			"%w: function `%s` call to `%s` result 0 type %s != %s",
			ErrVerify,
			irFunc.LinkName,
			callee.LinkName,
			irFunc.Values[inst.Result].Type.String(),
			callee.ReturnTypes[0].String(),
		)
	}

	for extraIdx, extraVal := range inst.ExtraResults {
		wantType := callee.ReturnTypes[extraIdx+1]
		if irFunc.Values[extraVal].Type != wantType {
			return fmt.Errorf(
				"%w: function `%s` call to `%s` result %d type %s != %s",
				ErrVerify, irFunc.LinkName, callee.LinkName, extraIdx+1, irFunc.Values[extraVal].Type.String(), wantType.String(),
			)
		}
	}

	return nil
}

func verifyUseDominated(
	irFunc *Func,
	useBlock BlockID,
	usePos int,
	valID ValueID,
	instPos map[InstID]int,
	dom *domTree,
	defCount []int,
) error {
	if defCount[valID] != 1 {
		return fmt.Errorf(
			"%w: function `%s` bb%d uses undefined v%d (defCount=%d)",
			ErrVerify, irFunc.LinkName, useBlock, valID, defCount[valID],
		)
	}

	val := irFunc.Values[valID]
	if val.DefBlock == NoBlockID || int(val.DefBlock) >= len(irFunc.Blocks) || dom.rpoIdx[val.DefBlock] < 0 {
		return fmt.Errorf(
			"%w: function `%s` bb%d uses v%d defined in unreachable bb%d",
			ErrVerify, irFunc.LinkName, useBlock, valID, val.DefBlock,
		)
	}

	if val.DefBlock == useBlock {
		if val.IsParam {
			return nil
		}

		defPos, ok := instPos[val.DefInst]
		if !ok || defPos >= usePos {
			return fmt.Errorf(
				"%w: function `%s` bb%d uses v%d before its definition",
				ErrVerify, irFunc.LinkName, useBlock, valID,
			)
		}

		return nil
	}

	if !dom.dominates(val.DefBlock, useBlock) {
		return fmt.Errorf(
			"%w: function `%s` definition of v%d in bb%d does not dominate use in bb%d",
			ErrVerify, irFunc.LinkName, valID, val.DefBlock, useBlock,
		)
	}

	return nil
}

func verifyTerminatorEdges(irFunc *Func, blockID BlockID, term *Inst) error {
	if term.Op == OpJump {
		return verifyEdgeArgs(irFunc, blockID, term.Target, term.TargetArgs)
	}

	if term.Op == OpBranch {
		err := verifyEdgeArgs(irFunc, blockID, term.Target, term.TargetArgs)
		if err != nil {
			return err
		}

		return verifyEdgeArgs(irFunc, blockID, term.ElseTarget, term.ElseArgs)
	}

	if term.Op == OpSwitch {
		err := verifyEdgeArgs(irFunc, blockID, term.Target, nil)
		if err != nil {
			return err
		}

		for _, sc := range term.SwitchCases {
			err = verifyEdgeArgs(irFunc, blockID, sc.Target, nil)
			if err != nil {
				return err
			}
		}

		return nil
	}

	if term.Op == OpReturn {
		return verifyReturnTerm(irFunc, blockID, term)
	}

	return nil
}

func verifyReturnTerm(irFunc *Func, blockID BlockID, term *Inst) error {
	if len(term.Args) != len(irFunc.ReturnTypes) {
		return fmt.Errorf(
			"%w: function `%s` bb%d returns %d values, want %d",
			ErrVerify, irFunc.LinkName, blockID, len(term.Args), len(irFunc.ReturnTypes),
		)
	}

	for retIdx, retVal := range term.Args {
		if irFunc.Values[retVal].Type != irFunc.ReturnTypes[retIdx] {
			return fmt.Errorf(
				"%w: function `%s` bb%d return %d type %s != %s",
				ErrVerify, irFunc.LinkName, blockID, retIdx,
				irFunc.Values[retVal].Type.String(), irFunc.ReturnTypes[retIdx].String(),
			)
		}
	}

	return nil
}

func verifyEdgeArgs(irFunc *Func, fromBB, target BlockID, args []ValueID) error {
	if int(target) >= len(irFunc.Blocks) {
		return fmt.Errorf("%w: function `%s` bb%d targets out-of-range bb%d", ErrVerify, irFunc.LinkName, fromBB, target)
	}

	params := irFunc.Blocks[target].Params
	if len(args) != len(params) {
		return fmt.Errorf(
			"%w: function `%s` edge bb%d -> bb%d passes %d args, want %d",
			ErrVerify, irFunc.LinkName, fromBB, target, len(args), len(params),
		)
	}

	for idx, arg := range args {
		if irFunc.Values[arg].Type != irFunc.Values[params[idx]].Type {
			return fmt.Errorf(
				"%w: function `%s` edge bb%d -> bb%d arg %d type %s != param type %s",
				ErrVerify, irFunc.LinkName, fromBB, target, idx,
				irFunc.Values[arg].Type.String(), irFunc.Values[params[idx]].Type.String(),
			)
		}
	}

	return nil
}

// domTree caches immediate dominators, RPO indices, and Euler-tour intervals for O(1) dominance queries.
type domTree struct {
	idoms  []int
	rpoIdx []int
	tin    []int
	tout   []int
}

func computeDomTree(irFunc *Func) domTree {
	idoms, rpoIdx := computeDominators(irFunc)
	numBlocks := len(irFunc.Blocks)
	children := buildDomTreeChildren(irFunc, idoms, rpoIdx)
	tin := initUnsetSlice(numBlocks)
	tout := initUnsetSlice(numBlocks)

	if int(irFunc.EntryBlock) < numBlocks && rpoIdx[irFunc.EntryBlock] >= 0 {
		fillEulerTour(irFunc.EntryBlock, children, tin, tout)
	}

	return domTree{
		idoms:  idoms,
		rpoIdx: rpoIdx,
		tin:    tin,
		tout:   tout,
	}
}

func fillEulerTour(entry BlockID, children [][]BlockID, tin, tout []int) {
	type frame struct {
		block BlockID
		idx   int
	}

	timer := 0
	stack := []frame{{block: entry, idx: 0}}
	tin[entry] = timer
	timer++

	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		kids := children[top.block]

		if top.idx < len(kids) {
			child := kids[top.idx]
			top.idx++
			tin[child] = timer
			timer++

			stack = append(stack, frame{block: child, idx: 0})

			continue
		}

		tout[top.block] = timer
		timer++
		stack = stack[:len(stack)-1]
	}
}

func (dom *domTree) dominates(anc, node BlockID) bool {
	if int(anc) >= len(dom.tin) || int(node) >= len(dom.tin) {
		return false
	}

	ancIn := dom.tin[anc]
	nodeIn := dom.tin[node]

	if ancIn < 0 || nodeIn < 0 {
		return false
	}

	return ancIn <= nodeIn && dom.tout[node] <= dom.tout[anc]
}

// computeDominators computes immediate dominators via Cooper, Harvey, and Kennedy (2001).
func computeDominators(irFunc *Func) ([]int, []int) {
	numBlocks := len(irFunc.Blocks)
	rpoIdx := initUnsetSlice(numBlocks)
	rpoOrder := computeRPO(irFunc)

	for pos, blockID := range rpoOrder {
		rpoIdx[blockID] = pos
	}

	preds := buildReachablePreds(irFunc, rpoOrder, rpoIdx)
	idoms := initUnsetSlice(numBlocks)
	idoms[irFunc.EntryBlock] = int(irFunc.EntryBlock)

	changed := true
	for changed {
		changed = iterateDominators(irFunc.EntryBlock, rpoOrder, preds, idoms, rpoIdx)
	}

	return idoms, rpoIdx
}

func initUnsetSlice(size int) []int {
	out := make([]int, size)
	for idx := range out {
		out[idx] = -1
	}

	return out
}

func buildReachablePreds(irFunc *Func, rpoOrder []BlockID, rpoIdx []int) [][]BlockID {
	preds := make([][]BlockID, len(irFunc.Blocks))

	for _, blockID := range rpoOrder {
		for _, succ := range irFunc.Successors(blockID) {
			if int(succ) < len(irFunc.Blocks) && rpoIdx[succ] >= 0 {
				preds[succ] = append(preds[succ], blockID)
			}
		}
	}

	return preds
}

func iterateDominators(entry BlockID, rpoOrder []BlockID, preds [][]BlockID, idoms, rpoIdx []int) bool {
	changed := false

	for _, blockID := range rpoOrder {
		if blockID == entry {
			continue
		}

		newIdom := computeBlockIdom(preds[blockID], idoms, rpoIdx)
		if newIdom != -1 && idoms[blockID] != newIdom {
			idoms[blockID] = newIdom
			changed = true
		}
	}

	return changed
}

func computeBlockIdom(preds []BlockID, idoms, rpoIdx []int) int {
	newIdom := -1

	for _, pred := range preds {
		if idoms[pred] == -1 {
			continue
		}

		if newIdom == -1 {
			newIdom = int(pred)
		} else {
			newIdom = intersectDom(newIdom, int(pred), idoms, rpoIdx)
		}
	}

	return newIdom
}

func intersectDom(fingerA, fingerB int, idoms, rpoIdx []int) int {
	for fingerA != fingerB {
		for rpoIdx[fingerA] > rpoIdx[fingerB] {
			fingerA = idoms[fingerA]
		}

		for rpoIdx[fingerB] > rpoIdx[fingerA] {
			fingerB = idoms[fingerB]
		}
	}

	return fingerA
}

// ComputeRPO returns reachable blocks of fn in reverse post-order.
func ComputeRPO(fn *Func) []BlockID {
	return computeRPO(fn)
}

func computeRPO(irFunc *Func) []BlockID {
	visited := make([]bool, len(irFunc.Blocks))
	post := make([]BlockID, 0, len(irFunc.Blocks))

	var dfs func(blockID BlockID)

	dfs = func(blockID BlockID) {
		if int(blockID) >= len(irFunc.Blocks) || visited[blockID] {
			return
		}

		visited[blockID] = true

		for _, succ := range irFunc.Successors(blockID) {
			dfs(succ)
		}

		post = append(post, blockID)
	}

	dfs(irFunc.EntryBlock)

	rpo := make([]BlockID, len(post))
	for idx := range post {
		rpo[idx] = post[len(post)-1-idx]
	}

	return rpo
}
