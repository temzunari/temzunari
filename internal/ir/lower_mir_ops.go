package ir

import (
	"fmt"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/sema"
)

func (lowerer *funcLowerer) lowerRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	if rval.Kind == mir.RvalueUse {
		return lowerer.lowerOperand(rval.Operand, irBB)
	}

	if rval.Kind == mir.RvalueBinary {
		return lowerer.lowerBinaryRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueUnary {
		return lowerer.lowerUnaryRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueCast {
		return lowerer.lowerCastRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueAddrOf {
		addr, _, err := lowerer.resolvePlaceAddress(rval.Place, irBB)
		if err != nil {
			return nil, err
		}

		return []ValueID{addr}, nil
	}

	return lowerer.lowerCompositeOrSliceRvalue(rval, irBB)
}

func (lowerer *funcLowerer) lowerCompositeOrSliceRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	if rval.Kind == mir.RvalueStruct {
		return lowerer.lowerStructRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueArray {
		return lowerer.lowerArrayRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueEnum {
		return lowerer.lowerEnumRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueEnumTag {
		return lowerer.lowerEnumTagRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueClosure {
		return lowerer.lowerClosureRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueSliceLen {
		return lowerer.lowerSliceLenRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueSliceIndex {
		return lowerer.lowerSliceIndexRvalue(rval, irBB)
	}

	if rval.Kind == mir.RvalueSubslice {
		return lowerer.lowerSubsliceRvalue(rval, irBB)
	}

	return nil, fmt.Errorf("%w: rvalue kind %d", ErrUnsupportedMIR, rval.Kind)
}

func (lowerer *funcLowerer) lowerSliceLenRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	vals, err := lowerer.lowerOperand(rval.Operand, irBB)
	if err != nil {
		return nil, err
	}

	if len(vals) != sliceSlotPair {
		return nil, fmt.Errorf("%w: slice len expects 2-slot slice", ErrInvariant)
	}

	return []ValueID{vals[1]}, nil
}

func (lowerer *funcLowerer) lowerScalarOperandPair(
	lhsOp, rhsOp mir.Operand,
	irBB BlockID,
) (ValueID, ValueID, error) {
	lhsVals, err := lowerer.lowerOperand(lhsOp, irBB)
	if err != nil {
		return NoValueID, NoValueID, err
	}

	rhsVals, err := lowerer.lowerOperand(rhsOp, irBB)
	if err != nil {
		return NoValueID, NoValueID, err
	}

	if len(lhsVals) != 1 || len(rhsVals) != 1 {
		return NoValueID, NoValueID, fmt.Errorf("%w: binary op expects scalar operands", ErrInvariant)
	}

	return lhsVals[0], rhsVals[0], nil
}

func (lowerer *funcLowerer) lowerBinaryRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	lhs, rhs, err := lowerer.lowerScalarOperandPair(rval.LHS, rval.RHS, irBB)
	if err != nil {
		return nil, err
	}

	lhsBase := unwrapDistinct(rval.LHS.Type)
	if lhsBase != nil && lhsBase.IsFloat() {
		return lowerer.lowerFloatBinary(irBB, rval.BinOp, lhs, rhs, rval.ResultType)
	}

	signed := lhsBase != nil && lhsBase.IsSignedInt()

	if pred, isCmp := cmpPredForBinaryOp(rval.BinOp, signed); isCmp {
		return []ValueID{lowerer.emitICmp(irBB, pred, lhs, rhs)}, nil
	}

	_, resTypes, err := classifyType(rval.ResultType, lowerer.layouts)
	if err != nil || len(resTypes) != 1 {
		return nil, fmt.Errorf("%w: binary op result type", ErrInvariant)
	}

	return lowerer.emitIntBinary(irBB, rval.BinOp, resTypes[0], lhs, rhs, signed, rval.Checked)
}

func (lowerer *funcLowerer) lowerFloatBinary(
	irBB BlockID,
	binOp ast.BinaryOp,
	lhs, rhs ValueID,
	resType *sema.Type,
) ([]ValueID, error) {
	if pred, isCmp := cmpPredForBinaryOp(binOp, true); isCmp {
		return []ValueID{lowerer.emitFCmp(irBB, pred, lhs, rhs)}, nil
	}

	_, resTypes, err := classifyType(resType, lowerer.layouts)
	if err != nil || len(resTypes) != 1 {
		return nil, fmt.Errorf("%w: float binary result type", ErrInvariant)
	}

	floatOps := map[ast.BinaryOp]Op{
		ast.BinaryAdd: OpFAdd,
		ast.BinarySub: OpFSub,
		ast.BinaryMul: OpFMul,
		ast.BinaryDiv: OpFDiv,
	}

	irOp, ok := floatOps[binOp]
	if !ok {
		return nil, fmt.Errorf("%w: float binary operator %s", ErrUnsupportedMIR, binOp.String())
	}

	return []ValueID{lowerer.emitBinOp(irBB, irOp, resTypes[0], lhs, rhs)}, nil
}

func (lowerer *funcLowerer) emitIntBinary(
	irBB BlockID,
	binOp ast.BinaryOp,
	resType Type,
	lhs, rhs ValueID,
	signed, checked bool,
) ([]ValueID, error) {
	if val, ok := lowerer.emitCheckedIntBinary(irBB, binOp, resType, lhs, rhs, signed, checked); ok {
		return []ValueID{val}, nil
	}

	irOp, ok := intBinaryOpFor(binOp, signed)
	if !ok {
		return nil, fmt.Errorf("%w: binary operator %s", ErrUnsupportedMIR, binOp.String())
	}

	return []ValueID{lowerer.emitBinOp(irBB, irOp, resType, lhs, rhs)}, nil
}

func (lowerer *funcLowerer) emitCheckedIntBinary(
	irBB BlockID,
	binOp ast.BinaryOp,
	resType Type,
	lhs, rhs ValueID,
	signed, checked bool,
) (ValueID, bool) {
	if binOp == ast.BinaryAdd {
		val := lowerer.emitMaybeChecked(irBB, OpAdd, OpCheckedAdd, "addition", resType, lhs, rhs, signed, checked)

		return val, true
	}

	if binOp == ast.BinarySub {
		val := lowerer.emitMaybeChecked(irBB, OpSub, OpCheckedSub, "subtraction", resType, lhs, rhs, signed, checked)

		return val, true
	}

	if binOp == ast.BinaryMul {
		val := lowerer.emitMaybeChecked(irBB, OpMul, OpCheckedMul, "multiplication", resType, lhs, rhs, signed, checked)

		return val, true
	}

	return NoValueID, false
}

func intBinaryOpFor(binOp ast.BinaryOp, signed bool) (Op, bool) {
	type signOpPair struct {
		signedOp   Op
		unsignedOp Op
	}

	signedOps := map[ast.BinaryOp]signOpPair{
		ast.BinaryDiv: {signedOp: OpSDiv, unsignedOp: OpUDiv},
		ast.BinaryRem: {signedOp: OpSRem, unsignedOp: OpURem},
		ast.BinaryShr: {signedOp: OpAShr, unsignedOp: OpLShr},
	}

	if pair, ok := signedOps[binOp]; ok {
		if signed {
			return pair.signedOp, true
		}

		return pair.unsignedOp, true
	}

	bitOps := map[ast.BinaryOp]Op{
		ast.BinaryBitAnd: OpAnd,
		ast.BinaryBitOr:  OpOr,
		ast.BinaryBitXor: OpXor,
		ast.BinaryShl:    OpShl,
	}

	irOp, ok := bitOps[binOp]

	return irOp, ok
}

func (lowerer *funcLowerer) emitMaybeChecked(
	irBB BlockID,
	plainOp, checkedOp Op,
	label string,
	resType Type,
	lhs, rhs ValueID,
	signed, checked bool,
) ValueID {
	if checked {
		trapID := lowerer.internTrapMessage(mir.TrapIntOverflow, "integer overflow in "+label)

		return lowerer.emitCheckedArith(irBB, checkedOp, resType, lhs, rhs, signed, trapID)
	}

	return lowerer.emitBinOp(irBB, plainOp, resType, lhs, rhs)
}

func cmpPredForBinaryOp(binOp ast.BinaryOp, signed bool) (CmpPred, bool) {
	if binOp == ast.BinaryEq {
		return CmpEq, true
	}

	if binOp == ast.BinaryNe {
		return CmpNe, true
	}

	type predPair struct {
		signedPred   CmpPred
		unsignedPred CmpPred
	}

	table := map[ast.BinaryOp]predPair{
		ast.BinaryLt: {signedPred: CmpSLt, unsignedPred: CmpULt},
		ast.BinaryLe: {signedPred: CmpSLe, unsignedPred: CmpULe},
		ast.BinaryGt: {signedPred: CmpSGt, unsignedPred: CmpUGt},
		ast.BinaryGe: {signedPred: CmpSGe, unsignedPred: CmpUGe},
	}

	pair, ok := table[binOp]
	if !ok {
		return CmpEq, false
	}

	if signed {
		return pair.signedPred, true
	}

	return pair.unsignedPred, true
}

func (lowerer *funcLowerer) lowerUnaryRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	vals, err := lowerer.lowerOperand(rval.Operand, irBB)
	if err != nil || len(vals) != 1 {
		return nil, fmt.Errorf("%w: unary operand", ErrInvariant)
	}

	_, resTypes, typeErr := classifyType(rval.ResultType, lowerer.layouts)
	if typeErr != nil || len(resTypes) != 1 {
		return nil, fmt.Errorf("%w: unary result type", ErrInvariant)
	}

	if rval.UnOp == ast.UnaryNot {
		zero := lowerer.emitConstInt(irBB, TypeI8, 0)

		return []ValueID{lowerer.emitICmp(irBB, CmpEq, vals[0], zero)}, nil
	}

	if rval.UnOp == ast.UnaryBitNot {
		return []ValueID{lowerer.emitUnaryOp(irBB, OpBitNot, resTypes[0], vals[0])}, nil
	}

	if rval.UnOp == ast.UnaryNeg {
		return []ValueID{lowerer.lowerUnaryNeg(irBB, resTypes[0], vals[0], rval.Checked)}, nil
	}

	if rval.UnOp == ast.UnaryPlus {
		return vals, nil
	}

	return nil, fmt.Errorf("%w: unary operator %s", ErrUnsupportedMIR, rval.UnOp.String())
}

func (lowerer *funcLowerer) lowerUnaryNeg(irBB BlockID, resType Type, val ValueID, checked bool) ValueID {
	if resType == TypeF32 || resType == TypeF64 {
		return lowerer.emitUnaryOp(irBB, OpFNeg, resType, val)
	}

	zero := lowerer.emitConstInt(irBB, resType, 0)

	if checked {
		trapID := lowerer.internTrapMessage(mir.TrapIntOverflow, "integer overflow in negation")

		return lowerer.emitCheckedArith(irBB, OpCheckedSub, resType, zero, val, true, trapID)
	}

	return lowerer.emitBinOp(irBB, OpSub, resType, zero, val)
}

func (lowerer *funcLowerer) lowerStructRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	structType := unwrapDistinct(rval.ResultType)

	tLayout, err := layoutOf(lowerer.layouts, structType)
	if err != nil {
		return nil, err
	}

	if tLayout.Size == 0 {
		return nil, nil
	}

	slotID := lowerer.fn.NewStackSlot(tLayout.Size, tLayout.Align)
	baseAddr := lowerer.emitStackAddr(irBB, slotID)

	for declIdx, fieldOp := range rval.Operands {
		vals, opErr := lowerer.lowerOperand(fieldOp, irBB)
		if opErr != nil {
			return nil, opErr
		}

		fLayout, ok := tLayout.FieldByDeclIndex(declIdx)
		if !ok {
			return nil, fmt.Errorf("%w: missing struct field %d", ErrInvariant, declIdx)
		}

		fieldAddr := lowerer.offsetByConst(irBB, baseAddr, fLayout.Offset)

		err = lowerer.storeValueToAddr(irBB, fieldAddr, vals, structType.Struct.Fields[declIdx].Type)
		if err != nil {
			return nil, err
		}
	}

	return []ValueID{baseAddr}, nil
}

func (lowerer *funcLowerer) lowerArrayRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	arrType := unwrapDistinct(rval.ResultType)

	tLayout, err := layoutOf(lowerer.layouts, arrType)
	if err != nil {
		return nil, err
	}

	if tLayout.Size == 0 {
		return nil, nil
	}

	elemLayout, err := layoutOf(lowerer.layouts, arrType.ArrayElem)
	if err != nil {
		return nil, err
	}

	stride, err := alignUp(elemLayout.Size, elemLayout.Align)
	if err != nil {
		return nil, err
	}

	slotID := lowerer.fn.NewStackSlot(tLayout.Size, tLayout.Align)
	baseAddr := lowerer.emitStackAddr(irBB, slotID)

	for idx, elemOp := range rval.Operands {
		vals, opErr := lowerer.lowerOperand(elemOp, irBB)
		if opErr != nil {
			return nil, opErr
		}

		elemAddr := lowerer.offsetByConst(irBB, baseAddr, uint64(idx)*stride)

		err = lowerer.storeValueToAddr(irBB, elemAddr, vals, arrType.ArrayElem)
		if err != nil {
			return nil, err
		}
	}

	return []ValueID{baseAddr}, nil
}

func (lowerer *funcLowerer) lowerEnumRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	enumType := unwrapDistinct(rval.ResultType)

	tLayout, err := layoutOf(lowerer.layouts, enumType)
	if err != nil {
		return nil, err
	}

	slotID := lowerer.fn.NewStackSlot(tLayout.Size, tLayout.Align)
	baseAddr := lowerer.emitStackAddr(irBB, slotID)

	tagIRType := tagIRTypeForSize(tLayout.TagSize)
	tagVal := lowerer.emitConstInt(irBB, tagIRType, uint64(rval.VariantTag))
	lowerer.emitStore(irBB, baseAddr, tagVal, 0)

	if len(rval.Operands) > 0 {
		vLayout := tLayout.Variants[rval.VariantTag]
		vInfo := enumType.Enum.Variants[rval.VariantTag]

		for declIdx, fieldOp := range rval.Operands {
			vals, opErr := lowerer.lowerOperand(fieldOp, irBB)
			if opErr != nil {
				return nil, opErr
			}

			fLayout, ok := findVariantField(vLayout, declIdx)
			if !ok {
				return nil, fmt.Errorf("%w: missing variant field %d", ErrInvariant, declIdx)
			}

			fieldAddr := lowerer.offsetByConst(irBB, baseAddr, tLayout.PayloadOffset+fLayout.Offset)

			err = lowerer.storeValueToAddr(irBB, fieldAddr, vals, vInfo.Fields[declIdx].Type)
			if err != nil {
				return nil, err
			}
		}
	}

	return []ValueID{baseAddr}, nil
}

func (lowerer *funcLowerer) lowerEnumTagRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	enumVals, err := lowerer.lowerOperand(rval.Operand, irBB)
	if err != nil || len(enumVals) != 1 {
		return nil, fmt.Errorf("%w: enum tag operand", ErrInvariant)
	}

	tLayout, err := layoutOf(lowerer.layouts, unwrapDistinct(rval.Operand.Type))
	if err != nil {
		return nil, err
	}

	tagIRType := tagIRTypeForSize(tLayout.TagSize)
	rawTag := lowerer.emitLoad(irBB, tagIRType, enumVals[0], 0)

	if tagIRType == TypeI8 {
		return []ValueID{lowerer.emitZExt(irBB, TypeI16, rawTag)}, nil
	}

	if tagIRType == TypeI16 {
		return []ValueID{rawTag}, nil
	}

	return []ValueID{lowerer.emitTrunc(irBB, TypeI16, rawTag)}, nil
}

func (lowerer *funcLowerer) lowerCastRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	srcVals, err := lowerer.lowerOperand(rval.Operand, irBB)
	if err != nil {
		return nil, err
	}

	if rval.CastKind == mir.CastDistinct || rval.CastKind == mir.CastBitCast {
		return srcVals, nil
	}

	if len(srcVals) != 1 {
		return nil, fmt.Errorf("%w: integer cast expects scalar operand", ErrInvariant)
	}

	srcBase := unwrapDistinct(rval.Operand.Type)
	dstBase := unwrapDistinct(rval.ResultType)
	srcIR := intKindToIRType(srcBase.IntKind)
	dstIR := intKindToIRType(dstBase.IntKind)

	if srcIR == dstIR {
		return srcVals, nil
	}

	if dstIR.ByteSize() < srcIR.ByteSize() {
		return []ValueID{lowerer.emitTrunc(irBB, dstIR, srcVals[0])}, nil
	}

	if srcBase.IsSignedInt() {
		return []ValueID{lowerer.emitSExt(irBB, dstIR, srcVals[0])}, nil
	}

	return []ValueID{lowerer.emitZExt(irBB, dstIR, srcVals[0])}, nil
}

func (lowerer *funcLowerer) lowerClosureRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	tLayout, err := layoutOf(lowerer.layouts, rval.ResultType)
	if err != nil {
		return nil, err
	}

	slotID := lowerer.fn.NewStackSlot(tLayout.Size, tLayout.Align)
	baseAddr := lowerer.emitStackAddr(irBB, slotID)

	fnAddr := lowerer.emitFuncAddr(irBB, FuncID(rval.FuncID))
	lowerer.emitStore(irBB, baseAddr, fnAddr, 0)

	for idx, capOp := range rval.Operands {
		vals, opErr := lowerer.lowerOperand(capOp, irBB)
		if opErr != nil {
			return nil, opErr
		}

		fLayout, ok := tLayout.FieldByDeclIndex(idx + 1)
		if !ok {
			return nil, fmt.Errorf("%w: missing closure capture field %d", ErrInvariant, idx+1)
		}

		capAddr := lowerer.offsetByConst(irBB, baseAddr, fLayout.Offset)

		err = lowerer.storeValueToAddr(irBB, capAddr, vals, capOp.Type)
		if err != nil {
			return nil, err
		}
	}

	return []ValueID{baseAddr}, nil
}

func (lowerer *funcLowerer) lowerSliceIndexRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	baseVals, err := lowerer.lowerOperand(rval.LHS, irBB)
	if err != nil || len(baseVals) != sliceSlotPair {
		return nil, fmt.Errorf("%w: slice index base", ErrInvariant)
	}

	idxVals, err := lowerer.lowerOperand(rval.RHS, irBB)
	if err != nil || len(idxVals) != 1 {
		return nil, fmt.Errorf("%w: slice index value", ErrInvariant)
	}

	elemAddr, err := lowerer.offsetByIndex(irBB, baseVals[0], idxVals[0], rval.ResultType)
	if err != nil {
		return nil, err
	}

	return lowerer.loadValueFromAddr(irBB, elemAddr, rval.ResultType)
}

func (lowerer *funcLowerer) lowerSubsliceRvalue(rval mir.Rvalue, irBB BlockID) ([]ValueID, error) {
	baseVals, err := lowerer.lowerOperand(rval.Operand, irBB)
	if err != nil || len(baseVals) == 0 {
		return nil, fmt.Errorf("%w: subslice base", ErrInvariant)
	}

	lowVals, err := lowerer.lowerOperand(rval.Low, irBB)
	if err != nil || len(lowVals) != 1 {
		return nil, fmt.Errorf("%w: subslice low", ErrInvariant)
	}

	highVals, err := lowerer.lowerOperand(rval.High, irBB)
	if err != nil || len(highVals) != 1 {
		return nil, fmt.Errorf("%w: subslice high", ErrInvariant)
	}

	newPtr, err := lowerer.offsetByIndex(irBB, baseVals[0], lowVals[0], rval.ResultType.SliceElem)
	if err != nil {
		return nil, err
	}

	newLen := lowerer.emitBinOp(irBB, OpSub, TypeI64, highVals[0], lowVals[0])

	return []ValueID{newPtr, newLen}, nil
}

func (lowerer *funcLowerer) lowerTerminator(term mir.Terminator, irBB BlockID) error {
	switch term.Kind {
	case mir.TermGoto:
		lowerer.emitJump(irBB, lowerer.blockMap[term.Target])

		return nil
	case mir.TermBranch:
		return lowerer.lowerBranchTerm(term, irBB)
	case mir.TermCall:
		return lowerer.lowerCallTerm(term, irBB)
	case mir.TermCallIndirect:
		return lowerer.lowerCallIndirectTerm(term, irBB)
	case mir.TermCallBuiltin:
		return lowerer.lowerBuiltinCallTerm(term, irBB)
	case mir.TermAssert:
		return lowerer.lowerAssertTerm(term, irBB)
	case mir.TermReturn:
		return lowerer.lowerReturnTerm(term, irBB)
	case mir.TermUnreachable:
		lowerer.emitUnreachable(irBB)

		return nil
	case mir.TermInvalid:
		return fmt.Errorf("%w: invalid MIR terminator", ErrInvariant)
	}

	return fmt.Errorf("%w: terminator kind %d", ErrUnsupportedMIR, term.Kind)
}

func (lowerer *funcLowerer) lowerBranchTerm(term mir.Terminator, irBB BlockID) error {
	condVals, err := lowerer.lowerOperand(term.Cond, irBB)
	if err != nil || len(condVals) != 1 {
		return fmt.Errorf("%w: branch condition", ErrInvariant)
	}

	lowerer.emitBranch(irBB, condVals[0], lowerer.blockMap[term.TrueTarget], lowerer.blockMap[term.FalseTarget])

	return nil
}

func (lowerer *funcLowerer) prepareCallArgs(args []mir.Operand, irBB BlockID) ([]ValueID, error) {
	var flatArgs []ValueID

	for _, arg := range args {
		cls, _, err := classifyType(arg.Type, lowerer.layouts)
		if err != nil {
			return nil, err
		}

		vals, err := lowerer.lowerOperand(arg, irBB)
		if err != nil {
			return nil, err
		}

		if cls == classVoid {
			continue
		}

		if cls == classMemory {
			// Pass aggregate by-value via a fresh temporary copy on the caller's stack.
			tLayout, layoutErr := layoutOf(lowerer.layouts, arg.Type)
			if layoutErr != nil {
				return nil, layoutErr
			}

			slotID := lowerer.fn.NewStackSlot(tLayout.Size, tLayout.Align)
			copyAddr := lowerer.emitStackAddr(irBB, slotID)
			lowerer.emitMemCopy(irBB, copyAddr, vals[0], tLayout.Size)
			flatArgs = append(flatArgs, copyAddr)

			continue
		}

		flatArgs = append(flatArgs, vals...)
	}

	return flatArgs, nil
}

func (lowerer *funcLowerer) allocSRetSlot(retType *sema.Type, irBB BlockID) (ValueID, error) {
	retLayout, layoutErr := layoutOf(lowerer.layouts, retType)
	if layoutErr != nil {
		return NoValueID, layoutErr
	}

	slotID := lowerer.fn.NewStackSlot(retLayout.Size, retLayout.Align)

	return lowerer.emitStackAddr(irBB, slotID), nil
}

func (lowerer *funcLowerer) writeCallResult(
	term mir.Terminator,
	retClass valueClass,
	sretAddr ValueID,
	results []ValueID,
	irBB BlockID,
) error {
	if !term.HasDst || retClass == classVoid {
		return nil
	}

	if retClass == classMemory {
		return lowerer.writePlace(term.Dst, []ValueID{sretAddr}, irBB)
	}

	return lowerer.writePlace(term.Dst, results, irBB)
}

func (lowerer *funcLowerer) lowerCallTerm(term mir.Terminator, irBB BlockID) error {
	mirCallee := lowerer.mirProg.Funcs[term.Callee]
	irCallee := lowerer.mod.Funcs[term.Callee]

	retClass, _, err := classifyType(mirCallee.ReturnType, lowerer.layouts)
	if err != nil {
		return err
	}

	var (
		allArgs  []ValueID
		sretAddr = NoValueID
	)

	if retClass == classMemory {
		sretAddr, err = lowerer.allocSRetSlot(mirCallee.ReturnType, irBB)
		if err != nil {
			return err
		}

		allArgs = append(allArgs, sretAddr)
	}

	userArgs, err := lowerer.prepareCallArgs(term.Args, irBB)
	if err != nil {
		return err
	}

	allArgs = append(allArgs, userArgs...)

	results := lowerer.emitCall(irBB, FuncID(term.Callee), irCallee.ReturnTypes, allArgs)

	err = lowerer.writeCallResult(term, retClass, sretAddr, results, irBB)
	if err != nil {
		return err
	}

	lowerer.emitJump(irBB, lowerer.blockMap[term.Target])

	return nil
}

func (lowerer *funcLowerer) lowerCallIndirectTerm(term mir.Terminator, irBB BlockID) error {
	calleeVals, err := lowerer.lowerOperand(term.CalleeOp, irBB)
	if err != nil || len(calleeVals) != 1 {
		return fmt.Errorf("%w: indirect call callee", ErrInvariant)
	}

	retType := unwrapDistinct(term.CalleeOp.Type).Func.Return

	retClass, retParts, err := classifyType(retType, lowerer.layouts)
	if err != nil {
		return err
	}

	sretAddr, retTypes, allArgs, err := lowerer.prepareIndirectReturn(retClass, retType, retParts, irBB)
	if err != nil {
		return err
	}

	fnPtr := calleeVals[0]
	if term.IsClosure {
		fnPtr = lowerer.emitLoad(irBB, TypePtr, calleeVals[0], 0)
		allArgs = append(allArgs, calleeVals[0])
	}

	userArgs, err := lowerer.prepareCallArgs(term.Args, irBB)
	if err != nil {
		return err
	}

	callArgs := make([]ValueID, 0, 1+len(allArgs)+len(userArgs))
	callArgs = append(callArgs, fnPtr)
	callArgs = append(callArgs, allArgs...)
	callArgs = append(callArgs, userArgs...)

	results := lowerer.emitCallIndirect(irBB, retTypes, callArgs)

	err = lowerer.writeCallResult(term, retClass, sretAddr, results, irBB)
	if err != nil {
		return err
	}

	lowerer.emitJump(irBB, lowerer.blockMap[term.Target])

	return nil
}

func (lowerer *funcLowerer) prepareIndirectReturn(
	retClass valueClass,
	retType *sema.Type,
	retParts []Type,
	irBB BlockID,
) (ValueID, []Type, []ValueID, error) {
	if retClass != classMemory {
		return NoValueID, retParts, nil, nil
	}

	sretAddr, err := lowerer.allocSRetSlot(retType, irBB)
	if err != nil {
		return NoValueID, nil, nil, err
	}

	return sretAddr, nil, []ValueID{sretAddr}, nil
}

func isSyscallBuiltin(kind sema.BuiltinID) bool {
	return kind == sema.BuiltinSyscall0 ||
		kind == sema.BuiltinSyscall1 ||
		kind == sema.BuiltinSyscall2 ||
		kind == sema.BuiltinSyscall3 ||
		kind == sema.BuiltinSyscall4 ||
		kind == sema.BuiltinSyscall5 ||
		kind == sema.BuiltinSyscall6
}

func (lowerer *funcLowerer) lowerBuiltinCallTerm(term mir.Terminator, irBB BlockID) error {
	var err error

	switch {
	case isSyscallBuiltin(term.Builtin):
		err = lowerer.lowerBuiltinSyscall(term, irBB)
	case term.Builtin == sema.BuiltinSlicePtr:
		err = lowerer.lowerBuiltinSlicePtr(term, irBB)
	case term.Builtin == sema.BuiltinSliceFromRaw:
		err = lowerer.lowerBuiltinSliceFromRaw(term, irBB)
	case term.Builtin == sema.BuiltinTrap:
		err = lowerer.lowerBuiltinTrap(term, irBB)
	default:
		return fmt.Errorf("%w: builtin `%s`", ErrUnsupportedMIR, term.Builtin.String())
	}

	if err != nil {
		return err
	}

	lowerer.emitJump(irBB, lowerer.blockMap[term.Target])

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinSyscall(term mir.Terminator, irBB BlockID) error {
	if len(term.Args) < 1 || len(term.Args) > 7 {
		return fmt.Errorf("%w: syscall expects 1..7 arguments", ErrInvariant)
	}

	args := make([]ValueID, 0, len(term.Args))

	for _, argOp := range term.Args {
		vals, err := lowerer.lowerOperand(argOp, irBB)
		if err != nil || len(vals) != 1 {
			return fmt.Errorf("%w: syscall scalar argument", ErrInvariant)
		}

		args = append(args, vals[0])
	}

	res := lowerer.fn.NewValue(TypeI64, irBB, NoInstID)
	lowerer.fn.AppendInst(irBB, newInst(OpSyscall, TypeI64, res, args))

	if term.HasDst {
		return lowerer.writePlace(term.Dst, []ValueID{res}, irBB)
	}

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinSlicePtr(term mir.Terminator, irBB BlockID) error {
	if len(term.Args) != 1 {
		return fmt.Errorf("%w: slice_ptr expects 1 argument", ErrInvariant)
	}

	sliceVals, err := lowerer.lowerOperand(term.Args[0], irBB)
	if err != nil || len(sliceVals) != sliceSlotPair {
		return fmt.Errorf("%w: slice_ptr slice argument", ErrInvariant)
	}

	res := lowerer.fn.NewValue(TypeI64, irBB, NoInstID)
	lowerer.fn.AppendInst(irBB, newInst(OpCopy, TypeI64, res, []ValueID{sliceVals[0]}))

	if term.HasDst {
		return lowerer.writePlace(term.Dst, []ValueID{res}, irBB)
	}

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinSliceFromRaw(term mir.Terminator, irBB BlockID) error {
	if len(term.Args) != sliceSlotPair {
		return fmt.Errorf("%w: slice_from_raw expects 2 arguments", ErrInvariant)
	}

	ptrVals, err := lowerer.lowerOperand(term.Args[0], irBB)
	if err != nil || len(ptrVals) != 1 {
		return fmt.Errorf("%w: slice_from_raw ptr argument", ErrInvariant)
	}

	lenVals, err := lowerer.lowerOperand(term.Args[1], irBB)
	if err != nil || len(lenVals) != 1 {
		return fmt.Errorf("%w: slice_from_raw len argument", ErrInvariant)
	}

	ptrAsPtr := lowerer.fn.NewValue(TypePtr, irBB, NoInstID)
	lowerer.fn.AppendInst(irBB, newInst(OpCopy, TypePtr, ptrAsPtr, []ValueID{ptrVals[0]}))

	if term.HasDst {
		return lowerer.writePlace(term.Dst, []ValueID{ptrAsPtr, lenVals[0]}, irBB)
	}

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinTrap(term mir.Terminator, irBB BlockID) error {
	if len(term.Args) != 1 {
		return fmt.Errorf("%w: trap expects 1 message argument", ErrInvariant)
	}

	msgVals, err := lowerer.lowerOperand(term.Args[0], irBB)
	if err != nil || len(msgVals) != sliceSlotPair {
		return fmt.Errorf("%w: trap message slice argument", ErrInvariant)
	}

	lowerer.emitCallRuntime(irBB, RuntimeTrap, nil, []ValueID{msgVals[0], msgVals[1]})

	return nil
}

func (lowerer *funcLowerer) lowerAssertTerm(term mir.Terminator, irBB BlockID) error {
	condVals, err := lowerer.lowerOperand(term.Cond, irBB)
	if err != nil || len(condVals) != 1 {
		return fmt.Errorf("%w: assert condition", ErrInvariant)
	}

	trapBB := lowerer.fn.NewBlock()
	trapDataID := lowerer.internTrapMessage(term.Trap, term.TrapMsg)
	lowerer.emitTrap(trapBB, trapDataID)

	nextBB := lowerer.blockMap[term.Target]
	lowerer.emitBranch(irBB, condVals[0], nextBB, trapBB)
	lowerer.braun.sealBlock(trapBB)

	return nil
}

func (lowerer *funcLowerer) lowerReturnTerm(term mir.Terminator, irBB BlockID) error {
	retVals, err := lowerer.lowerReturnValues(term, irBB)
	if err != nil {
		return err
	}

	lowerer.fn.AppendInst(irBB, newInst(OpReturn, TypeVoid, NoValueID, retVals))

	return nil
}

func (lowerer *funcLowerer) lowerReturnValues(term mir.Terminator, irBB BlockID) ([]ValueID, error) {
	if !term.HasValue {
		return nil, nil
	}

	vals, err := lowerer.lowerOperand(term.Value, irBB)
	if err != nil {
		return nil, err
	}

	if !lowerer.hasSRet {
		return vals, nil
	}

	retLayout, layoutErr := layoutOf(lowerer.layouts, lowerer.mirFn.ReturnType)
	if layoutErr != nil {
		return nil, layoutErr
	}

	if retLayout.Size > 0 && len(vals) == 1 && lowerer.sretVal != vals[0] {
		lowerer.emitMemCopy(irBB, lowerer.sretVal, vals[0], retLayout.Size)
	}

	return nil, nil
}

func (lowerer *funcLowerer) internTrapMessage(code mir.TrapCode, msg string) DataID {
	formatted := fmt.Sprintf("runtime trap [%s]: %s\n", code.Code(), msg)

	return lowerer.mod.InternReadOnlyData([]byte(formatted))
}

func (lowerer *funcLowerer) emitConstInt(bb BlockID, typ Type, val uint64) ValueID {
	res := lowerer.fn.NewValue(typ, bb, NoInstID)
	inst := newInst(OpConstInt, typ, res, nil)
	inst.ImmInt = val
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitConstFloat(bb BlockID, typ Type, bits uint64) ValueID {
	res := lowerer.fn.NewValue(typ, bb, NoInstID)
	inst := newInst(OpConstFloat, typ, res, nil)
	inst.ImmInt = bits
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitDataAddr(bb BlockID, dataID DataID) ValueID {
	res := lowerer.fn.NewValue(TypePtr, bb, NoInstID)
	inst := newInst(OpDataAddr, TypePtr, res, nil)
	inst.DataID = dataID
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitGlobalAddr(bb BlockID, sym string) ValueID {
	res := lowerer.fn.NewValue(TypePtr, bb, NoInstID)
	inst := newInst(OpGlobalAddr, TypePtr, res, nil)
	inst.RuntimeSym = sym
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitFuncAddr(bb BlockID, callee FuncID) ValueID {
	res := lowerer.fn.NewValue(TypePtr, bb, NoInstID)
	inst := newInst(OpFuncAddr, TypePtr, res, nil)
	inst.Callee = callee
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitStackAddr(bb BlockID, slotID StackSlotID) ValueID {
	res := lowerer.fn.NewValue(TypePtr, bb, NoInstID)
	inst := newInst(OpStackAddr, TypePtr, res, nil)
	inst.SlotID = slotID
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitUnaryOp(bb BlockID, op Op, typ Type, arg ValueID) ValueID {
	res := lowerer.fn.NewValue(typ, bb, NoInstID)
	lowerer.fn.AppendInst(bb, newInst(op, typ, res, []ValueID{arg}))

	return res
}

func (lowerer *funcLowerer) emitBinOp(bb BlockID, op Op, typ Type, lhs, rhs ValueID) ValueID {
	res := lowerer.fn.NewValue(typ, bb, NoInstID)
	lowerer.fn.AppendInst(bb, newInst(op, typ, res, []ValueID{lhs, rhs}))

	return res
}

func (lowerer *funcLowerer) emitCheckedArith(
	blockID BlockID,
	irOp Op,
	typ Type,
	lhs, rhs ValueID,
	signed bool,
	trapDataID DataID,
) ValueID {
	res := lowerer.fn.NewValue(typ, blockID, NoInstID)
	inst := newInst(irOp, typ, res, []ValueID{lhs, rhs})
	inst.Signed = signed
	inst.DataID = trapDataID
	lowerer.fn.AppendInst(blockID, inst)

	return res
}

func (lowerer *funcLowerer) emitICmp(bb BlockID, pred CmpPred, lhs, rhs ValueID) ValueID {
	res := lowerer.fn.NewValue(TypeI8, bb, NoInstID)
	inst := newInst(OpICmp, TypeI8, res, []ValueID{lhs, rhs})
	inst.CmpPred = pred
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitFCmp(bb BlockID, pred CmpPred, lhs, rhs ValueID) ValueID {
	res := lowerer.fn.NewValue(TypeI8, bb, NoInstID)
	inst := newInst(OpFCmp, TypeI8, res, []ValueID{lhs, rhs})
	inst.CmpPred = pred
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitLoad(bb BlockID, typ Type, addr ValueID, offset uint64) ValueID {
	res := lowerer.fn.NewValue(typ, bb, NoInstID)
	inst := newInst(OpLoad, typ, res, []ValueID{addr})
	inst.ImmInt = offset
	lowerer.fn.AppendInst(bb, inst)

	return res
}

func (lowerer *funcLowerer) emitStore(bb BlockID, addr, val ValueID, offset uint64) {
	inst := newInst(OpStore, TypeVoid, NoValueID, []ValueID{addr, val})
	inst.ImmInt = offset
	lowerer.fn.AppendInst(bb, inst)
}

func (lowerer *funcLowerer) emitMemCopy(blockID BlockID, dst, src ValueID, size uint64) {
	if size == 0 {
		return
	}

	inst := newInst(OpMemCopy, TypeVoid, NoValueID, []ValueID{dst, src})
	inst.ImmInt = size
	lowerer.fn.AppendInst(blockID, inst)
}

func (lowerer *funcLowerer) emitMemZero(blockID BlockID, dst ValueID, size uint64) {
	if size == 0 {
		return
	}

	inst := newInst(OpMemZero, TypeVoid, NoValueID, []ValueID{dst})
	inst.ImmInt = size
	lowerer.fn.AppendInst(blockID, inst)
}

func (lowerer *funcLowerer) emitZExt(bb BlockID, dstType Type, src ValueID) ValueID {
	res := lowerer.fn.NewValue(dstType, bb, NoInstID)
	lowerer.fn.AppendInst(bb, newInst(OpZExt, dstType, res, []ValueID{src}))

	return res
}

func (lowerer *funcLowerer) emitSExt(bb BlockID, dstType Type, src ValueID) ValueID {
	res := lowerer.fn.NewValue(dstType, bb, NoInstID)
	lowerer.fn.AppendInst(bb, newInst(OpSExt, dstType, res, []ValueID{src}))

	return res
}

func (lowerer *funcLowerer) emitTrunc(bb BlockID, dstType Type, src ValueID) ValueID {
	res := lowerer.fn.NewValue(dstType, bb, NoInstID)
	lowerer.fn.AppendInst(bb, newInst(OpTrunc, dstType, res, []ValueID{src}))

	return res
}

func (lowerer *funcLowerer) emitCall(bb BlockID, callee FuncID, retTypes []Type, args []ValueID) []ValueID {
	results, primary, extras, primaryType := lowerer.allocCallResults(bb, retTypes)
	inst := newInst(OpCall, primaryType, primary, args)
	inst.ExtraResults = extras
	inst.Callee = callee
	lowerer.fn.AppendInst(bb, inst)

	return results
}

func (lowerer *funcLowerer) emitCallIndirect(bb BlockID, retTypes []Type, args []ValueID) []ValueID {
	results, primary, extras, primaryType := lowerer.allocCallResults(bb, retTypes)
	inst := newInst(OpCallIndirect, primaryType, primary, args)
	inst.ExtraResults = extras
	lowerer.fn.AppendInst(bb, inst)

	return results
}

func (lowerer *funcLowerer) emitCallRuntime(bb BlockID, sym string, retTypes []Type, args []ValueID) []ValueID {
	results, primary, extras, primaryType := lowerer.allocCallResults(bb, retTypes)
	inst := newInst(OpCallRuntime, primaryType, primary, args)
	inst.ExtraResults = extras
	inst.RuntimeSym = sym
	lowerer.fn.AppendInst(bb, inst)

	return results
}

func (lowerer *funcLowerer) allocCallResults(blockID BlockID, retTypes []Type) ([]ValueID, ValueID, []ValueID, Type) {
	if len(retTypes) == 0 {
		return nil, NoValueID, nil, TypeVoid
	}

	results := make([]ValueID, len(retTypes))
	for idx, retType := range retTypes {
		results[idx] = lowerer.fn.NewValue(retType, blockID, NoInstID)
	}

	var extras []ValueID
	if len(results) > 1 {
		extras = results[1:]
	}

	return results, results[0], extras, retTypes[0]
}

func (lowerer *funcLowerer) emitJump(from, target BlockID) {
	inst := newInst(OpJump, TypeVoid, NoValueID, nil)
	inst.Target = target
	lowerer.fn.AppendInst(from, inst)
	lowerer.braun.addPredEdge(from, target, false)
}

func (lowerer *funcLowerer) emitBranch(from BlockID, cond ValueID, trueTarget, falseTarget BlockID) {
	inst := newInst(OpBranch, TypeVoid, NoValueID, []ValueID{cond})
	inst.Target = trueTarget
	inst.ElseTarget = falseTarget
	lowerer.fn.AppendInst(from, inst)
	lowerer.braun.addPredEdge(from, trueTarget, false)
	lowerer.braun.addPredEdge(from, falseTarget, true)
}

func (lowerer *funcLowerer) emitTrap(bb BlockID, trapDataID DataID) {
	inst := newInst(OpTrap, TypeVoid, NoValueID, nil)
	inst.DataID = trapDataID
	lowerer.fn.AppendInst(bb, inst)
}

func (lowerer *funcLowerer) emitUnreachable(bb BlockID) {
	lowerer.fn.AppendInst(bb, newInst(OpUnreachable, TypeVoid, NoValueID, nil))
}
