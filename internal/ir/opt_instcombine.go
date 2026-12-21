package ir

// opt_instcombine.go implements peephole instruction combining and strength reduction:
//   - Algebraic identities (x+0, x-0, x-x, x*1, x*0, x&0, x&-1, x&x, x|0, x|x, x^0, x^x, shift by 0)
//   - Checked arithmetic identities (checked_add(x,0), checked_sub(x,0), checked_mul(x,1/0))
//   - Power-of-two strength reduction (mul -> shl, udiv -> lshr, urem -> and)
//   - Redundant cast elimination (same-width casts, bitcast(bitcast(x)), trunc(zext/sext(x)))
//   - Reflexive integer comparisons (icmp eq/ne/sle/sge/ule/uge/slt/sgt/ult/ugt x, x)

import "math/bits"

// passInstCombine performs local algebraic simplification and strength reduction.
func passInstCombine(irFunc *Func) bool {
	var cache funcAnalysisCache

	return passInstCombineCached(irFunc, &cache)
}

func passInstCombineCached(irFunc *Func, cache *funcAnalysisCache) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	rpo := cache.getRPO(irFunc)
	constInt, defInst := collectConstAndDefs(irFunc, rpo)
	remap := newValueRemap(len(irFunc.Values))
	changed := false

	for _, blockID := range rpo {
		if combineBlockInsts(irFunc, &irFunc.Blocks[blockID], constInt, defInst, remap) {
			changed = true
		}
	}

	if changed {
		applyValueRemap(irFunc, remap)
	}

	return changed
}

func collectConstAndDefs(irFunc *Func, rpo []BlockID) (map[ValueID]uint64, []InstID) {
	constInt := make(map[ValueID]uint64)
	defInst := make([]InstID, len(irFunc.Values))

	for idx := range defInst {
		defInst[idx] = NoInstID
	}

	for _, blockID := range rpo {
		for _, instID := range irFunc.Blocks[blockID].Insts {
			inst := &irFunc.Insts[instID]
			if inst.Result != NoValueID {
				defInst[inst.Result] = instID

				if inst.Op == OpConstInt {
					constInt[inst.Result] = maskToType(inst.ImmInt, inst.Type)
				}
			}
		}
	}

	return constInt, defInst
}

func combineBlockInsts(
	irFunc *Func,
	blk *Block,
	constInt map[ValueID]uint64,
	defInst []InstID,
	remap []ValueID,
) bool {
	changed := false
	newInsts := make([]InstID, 0, len(blk.Insts))

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		for argIdx, arg := range inst.Args {
			inst.Args[argIdx] = resolveValueRemap(remap, arg)
		}

		if repl, ok := tryReplaceWithValue(irFunc, inst, constInt, defInst); ok {
			recordValueRemap(remap, inst.Result, repl)

			changed = true

			continue
		}

		if tryRewriteInPlace(irFunc, blk.ID, instID, constInt, &newInsts) {
			changed = true
		}

		newInsts = append(newInsts, instID)
	}

	blk.Insts = newInsts

	return changed
}

func tryReplaceWithValue(
	irFunc *Func,
	inst *Inst,
	constInt map[ValueID]uint64,
	defInst []InstID,
) (ValueID, bool) {
	if inst.Result == NoValueID {
		return NoValueID, false
	}

	if repl, ok := trySimplifyCast(irFunc, inst, defInst); ok {
		return repl, true
	}

	if len(inst.Args) != binaryOpArity {
		return NoValueID, false
	}

	lhs, rhs := inst.Args[0], inst.Args[1]
	lVal, lConst := constInt[lhs]
	rVal, rConst := constInt[rhs]
	allOnes := maskToType(^uint64(0), inst.Type)

	return matchBinaryIdentity(inst.Op, lhs, rhs, lVal, rVal, lConst, rConst, allOnes)
}

func matchBinaryIdentity(
	irOp Op,
	lhs, rhs ValueID,
	lVal, rVal uint64,
	lConst, rConst bool,
	allOnes uint64,
) (ValueID, bool) {
	if val, ok := matchArithIdentity(irOp, lhs, rhs, lVal, rVal, lConst, rConst); ok {
		return val, true
	}

	return matchBitwiseIdentity(irOp, lhs, rhs, lVal, rVal, lConst, rConst, allOnes)
}

func matchArithIdentity(
	irOp Op,
	lhs, rhs ValueID,
	lVal, rVal uint64,
	lConst, rConst bool,
) (ValueID, bool) {
	if irOp == OpAdd || irOp == OpCheckedAdd {
		return matchCommutativeConst(lhs, rhs, lVal, rVal, lConst, rConst, 0)
	}

	if irOp == OpSub || irOp == OpCheckedSub {
		if rConst && rVal == 0 {
			return lhs, true
		}

		return NoValueID, false
	}

	if irOp == OpMul || irOp == OpCheckedMul {
		return matchCommutativeConst(lhs, rhs, lVal, rVal, lConst, rConst, 1)
	}

	return NoValueID, false
}

func matchBitwiseIdentity(
	irOp Op,
	lhs, rhs ValueID,
	lVal, rVal uint64,
	lConst, rConst bool,
	allOnes uint64,
) (ValueID, bool) {
	if irOp == OpAnd {
		if lhs == rhs {
			return lhs, true
		}

		return matchCommutativeConst(lhs, rhs, lVal, rVal, lConst, rConst, allOnes)
	}

	if irOp == OpOr {
		if lhs == rhs {
			return lhs, true
		}

		return matchCommutativeConst(lhs, rhs, lVal, rVal, lConst, rConst, 0)
	}

	if irOp == OpXor {
		return matchCommutativeConst(lhs, rhs, lVal, rVal, lConst, rConst, 0)
	}

	if isShiftOp(irOp) && rConst && rVal == 0 {
		return lhs, true
	}

	return NoValueID, false
}

func isShiftOp(irOp Op) bool {
	return irOp == OpShl || irOp == OpLShr || irOp == OpAShr
}

func matchCommutativeConst(
	lhs, rhs ValueID,
	lVal, rVal uint64,
	lConst, rConst bool,
	identity uint64,
) (ValueID, bool) {
	if rConst && rVal == identity {
		return lhs, true
	}

	if lConst && lVal == identity {
		return rhs, true
	}

	return NoValueID, false
}

func trySimplifyCast(irFunc *Func, inst *Inst, defInst []InstID) (ValueID, bool) {
	if len(inst.Args) != 1 {
		return NoValueID, false
	}

	arg := inst.Args[0]
	if isSameTypeCopyOrBitCast(irFunc, inst, arg) {
		return arg, true
	}

	return trySimplifyChainedCast(irFunc, inst, arg, defInst)
}

func isSameTypeCopyOrBitCast(irFunc *Func, inst *Inst, arg ValueID) bool {
	return (inst.Op == OpBitCast || inst.Op == OpCopy) && irFunc.Values[arg].Type == inst.Type
}

func trySimplifyChainedCast(irFunc *Func, inst *Inst, arg ValueID, defInst []InstID) (ValueID, bool) {
	if defInst[arg] == NoInstID {
		return NoValueID, false
	}

	prev := &irFunc.Insts[defInst[arg]]
	if len(prev.Args) == 0 || irFunc.Values[prev.Args[0]].Type != inst.Type {
		return NoValueID, false
	}

	if inst.Op == OpBitCast && prev.Op == OpBitCast {
		return prev.Args[0], true
	}

	if inst.Op == OpTrunc && (prev.Op == OpZExt || prev.Op == OpSExt) {
		return prev.Args[0], true
	}

	return NoValueID, false
}

func tryRewriteInPlace(
	irFunc *Func,
	blockID BlockID,
	instID InstID,
	constInt map[ValueID]uint64,
	outInsts *[]InstID,
) bool {
	inst := &irFunc.Insts[instID]
	if inst.Result == NoValueID || len(inst.Args) != binaryOpArity {
		return false
	}

	if tryFoldToZeroOrConst(inst, constInt) {
		constInt[inst.Result] = inst.ImmInt

		return true
	}

	return tryStrengthReducePow2(irFunc, blockID, instID, constInt, outInsts)
}

func tryFoldToZeroOrConst(inst *Inst, constInt map[ValueID]uint64) bool {
	lhs, rhs := inst.Args[0], inst.Args[1]

	if (inst.Op == OpSub || inst.Op == OpXor) && lhs == rhs {
		setInstConstInt(inst, 0)

		return true
	}

	if isZeroAbsorbingOp(inst.Op) {
		return tryFoldZeroAbsorb(inst, lhs, rhs, constInt)
	}

	if inst.Op == OpICmp && lhs == rhs {
		val := uint64(0)
		if isReflexiveCmpTrue(inst.CmpPred) {
			val = 1
		}

		setInstConstInt(inst, val)

		return true
	}

	return false
}

func isZeroAbsorbingOp(irOp Op) bool {
	return irOp == OpMul || irOp == OpCheckedMul || irOp == OpAnd
}

func tryFoldZeroAbsorb(inst *Inst, lhs, rhs ValueID, constInt map[ValueID]uint64) bool {
	lVal, lConst := constInt[lhs]
	rVal, rConst := constInt[rhs]

	if (rConst && rVal == 0) || (lConst && lVal == 0) {
		setInstConstInt(inst, 0)

		return true
	}

	return false
}

func isReflexiveCmpTrue(pred CmpPred) bool {
	return pred == CmpEq || pred == CmpSLe || pred == CmpSGe || pred == CmpULe || pred == CmpUGe
}

func setInstConstInt(inst *Inst, val uint64) {
	inst.Op = OpConstInt
	inst.Args = nil
	inst.ImmInt = maskToType(val, inst.Type)
}

func tryStrengthReducePow2(
	irFunc *Func,
	blockID BlockID,
	instID InstID,
	constInt map[ValueID]uint64,
	outInsts *[]InstID,
) bool {
	origOp := irFunc.Insts[instID].Op
	origType := irFunc.Insts[instID].Type

	if !isIntIRType(origType) {
		return false
	}

	rhsVal, rConst := constInt[irFunc.Insts[instID].Args[1]]
	if !rConst || rhsVal == 0 || (rhsVal&(rhsVal-1)) != 0 {
		return false
	}

	tz := bits.TrailingZeros64(rhsVal)
	if tz <= 0 {
		return false
	}

	shiftAmt := uint64(tz)

	if origOp == OpMul {
		cVal := emitInlineConstBefore(irFunc, blockID, origType, shiftAmt, outInsts)
		constInt[cVal] = shiftAmt
		irFunc.Insts[instID].Op = OpShl
		irFunc.Insts[instID].Args[1] = cVal

		return true
	}

	if origOp == OpUDiv {
		cVal := emitInlineConstBefore(irFunc, blockID, origType, shiftAmt, outInsts)
		constInt[cVal] = shiftAmt
		irFunc.Insts[instID].Op = OpLShr
		irFunc.Insts[instID].Args[1] = cVal

		return true
	}

	if origOp == OpURem {
		mask := rhsVal - 1
		cVal := emitInlineConstBefore(irFunc, blockID, origType, mask, outInsts)
		constInt[cVal] = mask
		irFunc.Insts[instID].Op = OpAnd
		irFunc.Insts[instID].Args[1] = cVal

		return true
	}

	return false
}

func emitInlineConstBefore(irFunc *Func, blockID BlockID, typ Type, val uint64, outInsts *[]InstID) ValueID {
	valID := irFunc.NewValue(typ, blockID, NoInstID)
	inst := newInst(OpConstInt, typ, valID, nil)
	inst.ImmInt = maskToType(val, typ)

	instID := InstID(clampUint32(len(irFunc.Insts)))
	inst.ID = instID
	irFunc.Values[valID].DefInst = instID
	irFunc.Insts = append(irFunc.Insts, inst)
	*outInsts = append(*outInsts, instID)

	return valID
}
