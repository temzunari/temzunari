package mir

import (
	"fmt"

	"github.com/temzunari/temzunari/internal/sema"
)

// Verify checks structural and semantic invariants on every function and block in prog.
func Verify(prog *Program) error {
	hdrErr := verifyProgramHeader(prog)
	if hdrErr != nil {
		return hdrErr
	}

	err := verifyGlobals(prog)
	if err != nil {
		return err
	}

	for funcIdx, mirFunc := range prog.Funcs {
		err = verifyFunc(prog, funcIdx, mirFunc)
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyProgramHeader(prog *Program) error {
	if prog == nil {
		return fmt.Errorf("%w: nil program", ErrVerify)
	}

	if len(prog.Funcs) == 0 {
		if prog.EntryFunc == NoFuncID {
			return nil
		}

		return fmt.Errorf("%w: program has no functions", ErrVerify)
	}

	if prog.EntryFunc != NoFuncID && int(prog.EntryFunc) >= len(prog.Funcs) {
		return fmt.Errorf("%w: invalid entry function id %d", ErrVerify, prog.EntryFunc)
	}

	if prog.HasInitFunc && int(prog.InitFunc) >= len(prog.Funcs) {
		return fmt.Errorf("%w: invalid init function id %d", ErrVerify, prog.InitFunc)
	}

	return nil
}

func verifyGlobals(prog *Program) error {
	for globalIdx, global := range prog.Globals {
		if int(global.ID) != globalIdx {
			return fmt.Errorf("%w: global[%d] has mismatched id %d", ErrVerify, globalIdx, global.ID)
		}

		if global.Type == nil {
			return fmt.Errorf("%w: global `%s` has nil type", ErrVerify, global.LinkName)
		}
	}

	return nil
}

func verifyFunc(prog *Program, funcIdx int, mirFunc *Func) error {
	err := verifyFuncHeader(funcIdx, mirFunc)
	if err != nil {
		return err
	}

	if mirFunc.IsExtern {
		return nil
	}

	err = verifyLocals(mirFunc)
	if err != nil {
		return err
	}

	return verifyFuncBlocks(prog, mirFunc)
}

func verifyFuncHeader(funcIdx int, mirFunc *Func) error {
	if mirFunc == nil {
		return fmt.Errorf("%w: nil function", ErrVerify)
	}

	if int(mirFunc.ID) != funcIdx {
		return fmt.Errorf("%w: function `%s` id %d != index %d", ErrVerify, mirFunc.DisplayName, mirFunc.ID, funcIdx)
	}

	if mirFunc.IsExtern {
		return nil
	}

	if len(mirFunc.Blocks) == 0 {
		return fmt.Errorf("%w: function `%s` has no basic blocks", ErrVerify, mirFunc.DisplayName)
	}

	if int(mirFunc.EntryBlock) >= len(mirFunc.Blocks) {
		return fmt.Errorf(
			"%w: function `%s` has invalid entry block %d",
			ErrVerify, mirFunc.DisplayName, mirFunc.EntryBlock,
		)
	}

	if mirFunc.ParamCount > len(mirFunc.Locals) {
		return fmt.Errorf("%w: function `%s` param count exceeds locals", ErrVerify, mirFunc.DisplayName)
	}

	return nil
}

func verifyFuncBlocks(prog *Program, mirFunc *Func) error {
	for blockIdx := range mirFunc.Blocks {
		block := &mirFunc.Blocks[blockIdx]
		if int(block.ID) != blockIdx {
			return fmt.Errorf(
				"%w: function `%s` block[%d] has mismatched id %d",
				ErrVerify, mirFunc.DisplayName, blockIdx, block.ID,
			)
		}

		err := verifyBlock(prog, mirFunc, block)
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyLocals(mirFunc *Func) error {
	for localIdx, local := range mirFunc.Locals {
		if int(local.ID) != localIdx {
			return fmt.Errorf(
				"%w: function `%s` local[%d] has mismatched id %d",
				ErrVerify, mirFunc.DisplayName, localIdx, local.ID,
			)
		}

		if local.Type == nil {
			return fmt.Errorf("%w: function `%s` local _%d has nil type", ErrVerify, mirFunc.DisplayName, localIdx)
		}
	}

	return nil
}

func verifyBlock(prog *Program, mirFunc *Func, block *BasicBlock) error {
	for _, stmt := range block.Stmts {
		err := verifyStmt(prog, mirFunc, stmt)
		if err != nil {
			return err
		}
	}

	return verifyTerminator(prog, mirFunc, block)
}

func verifyStmt(prog *Program, mirFunc *Func, stmt Stmt) error {
	if stmt.Kind == StmtNop {
		return nil
	}

	dstType, err := verifyPlace(prog, mirFunc, stmt.Dst)
	if err != nil {
		return err
	}

	err = verifyRvalue(prog, mirFunc, stmt.Value)
	if err != nil {
		return err
	}

	if !verifyTypesCompatible(dstType, stmt.Value.ResultType) {
		return fmt.Errorf(
			"%w: function `%s` assign dst type %v != rvalue type %v",
			ErrVerify, mirFunc.DisplayName, dstType, stmt.Value.ResultType,
		)
	}

	return nil
}

func verifyPlace(prog *Program, mirFunc *Func, place Place) (*sema.Type, error) {
	baseType, err := verifyPlaceBase(prog, mirFunc, place)
	if err != nil {
		return nil, err
	}

	curType := baseType

	for projIdx, proj := range place.Projections {
		curType, err = verifyProjection(mirFunc, curType, proj, projIdx)
		if err != nil {
			return nil, err
		}
	}

	return curType, nil
}

func verifyPlaceBase(prog *Program, mirFunc *Func, place Place) (*sema.Type, error) {
	if place.IsGlobal {
		if int(place.Global) >= len(prog.Globals) {
			return nil, fmt.Errorf(
				"%w: function `%s` references out-of-range global %d",
				ErrVerify, mirFunc.DisplayName, place.Global,
			)
		}

		return prog.Globals[place.Global].Type, nil
	}

	if int(place.Local) >= len(mirFunc.Locals) {
		return nil, fmt.Errorf(
			"%w: function `%s` references out-of-range local _%d",
			ErrVerify, mirFunc.DisplayName, place.Local,
		)
	}

	return mirFunc.Locals[place.Local].Type, nil
}

func verifyProjection(mirFunc *Func, curType *sema.Type, proj Projection, projIdx int) (*sema.Type, error) {
	if proj.ResultType == nil {
		return nil, fmt.Errorf(
			"%w: function `%s` projection[%d] has nil result type",
			ErrVerify, mirFunc.DisplayName, projIdx,
		)
	}

	base := unwrapVerifyDistinct(curType)

	var err error

	switch proj.Kind {
	case ProjField:
		err = verifyFieldProjection(mirFunc, base, curType, proj)
	case ProjDeref:
		if base == nil || !base.IsPointer() {
			err = fmt.Errorf(
				"%w: function `%s` deref projection on non-pointer type %v",
				ErrVerify, mirFunc.DisplayName, curType,
			)
		}
	case ProjIndex:
		err = verifyIndexProjection(mirFunc, base, curType, proj)
	case ProjEnumField:
		err = verifyEnumFieldProjection(mirFunc, base, curType, proj)
	default:
		err = fmt.Errorf("%w: function `%s` unknown projection kind %d", ErrVerify, mirFunc.DisplayName, proj.Kind)
	}

	if err != nil {
		return nil, err
	}

	return proj.ResultType, nil
}

func verifyFieldProjection(mirFunc *Func, base, curType *sema.Type, proj Projection) error {
	if base != nil && base.Kind == sema.TypeFunc && base.Func != nil {
		return verifyClosureFieldProjection(mirFunc, base, proj)
	}

	if base == nil || base.Kind != sema.TypeStruct || base.Struct == nil {
		return fmt.Errorf(
			"%w: function `%s` field projection on non-struct type %v",
			ErrVerify, mirFunc.DisplayName, curType,
		)
	}

	if proj.FieldIndex < 0 || proj.FieldIndex >= len(base.Struct.Fields) {
		return fmt.Errorf(
			"%w: function `%s` field projection index %d out of range",
			ErrVerify, mirFunc.DisplayName, proj.FieldIndex,
		)
	}

	return nil
}

func verifyClosureFieldProjection(mirFunc *Func, base *sema.Type, proj Projection) error {
	if proj.FieldIndex < 0 || proj.FieldIndex > len(base.Func.Captures) {
		return fmt.Errorf(
			"%w: function `%s` closure field projection index %d out of range",
			ErrVerify, mirFunc.DisplayName, proj.FieldIndex,
		)
	}

	return nil
}

func verifyIndexProjection(mirFunc *Func, base, curType *sema.Type, proj Projection) error {
	if int(proj.IndexLocal) >= len(mirFunc.Locals) {
		return fmt.Errorf(
			"%w: function `%s` references out-of-range index local _%d",
			ErrVerify, mirFunc.DisplayName, proj.IndexLocal,
		)
	}

	if base == nil || (!base.IsSlice() && !base.IsArray() && !base.IsMultiPointer()) {
		return fmt.Errorf(
			"%w: function `%s` index projection on non-sequence type %v",
			ErrVerify, mirFunc.DisplayName, curType,
		)
	}

	idxBase := unwrapVerifyDistinct(mirFunc.Locals[proj.IndexLocal].Type)
	if idxBase == nil || !idxBase.IsInt() {
		return fmt.Errorf(
			"%w: function `%s` index local _%d has non-integer type %v",
			ErrVerify, mirFunc.DisplayName, proj.IndexLocal, mirFunc.Locals[proj.IndexLocal].Type,
		)
	}

	return nil
}

func verifyEnumFieldProjection(mirFunc *Func, base, curType *sema.Type, proj Projection) error {
	if base == nil || base.Kind != sema.TypeEnum || base.Enum == nil {
		return fmt.Errorf(
			"%w: function `%s` enum field projection on non-enum type %v",
			ErrVerify, mirFunc.DisplayName, curType,
		)
	}

	if int(proj.VariantTag) >= len(base.Enum.Variants) {
		return fmt.Errorf(
			"%w: function `%s` enum variant tag %d out of range",
			ErrVerify, mirFunc.DisplayName, proj.VariantTag,
		)
	}

	variant := base.Enum.Variants[proj.VariantTag]
	if proj.FieldIndex < 0 || proj.FieldIndex >= len(variant.Fields) {
		return fmt.Errorf(
			"%w: function `%s` enum payload field index %d out of range",
			ErrVerify, mirFunc.DisplayName, proj.FieldIndex,
		)
	}

	return nil
}

func verifyOperand(prog *Program, mirFunc *Func, operand Operand) error {
	if operand.Kind == OperandPlace {
		_, err := verifyPlace(prog, mirFunc, operand.Place)

		return err
	}

	if operand.Kind == OperandFuncAddr && int(operand.FuncID) >= len(prog.Funcs) {
		return fmt.Errorf(
			"%w: function `%s` references out-of-range func addr %d",
			ErrVerify, mirFunc.DisplayName, operand.FuncID,
		)
	}

	return nil
}

func verifyRvalue(prog *Program, mirFunc *Func, rval Rvalue) error {
	if rval.ResultType == nil {
		return fmt.Errorf(
			"%w: function `%s` rvalue kind %d has nil result type",
			ErrVerify, mirFunc.DisplayName, rval.Kind,
		)
	}

	switch rval.Kind {
	case RvalueUse, RvalueUnary, RvalueSliceLen, RvalueEnumTag, RvalueCast, RvalueMakeDyn:
		return verifyOperand(prog, mirFunc, rval.Operand)
	case RvalueAddrOf:
		return verifyAddrOfRvalue(prog, mirFunc, rval)
	case RvalueBinary, RvalueSliceIndex:
		return verifyOperandPair(prog, mirFunc, rval.LHS, rval.RHS)
	case RvalueSubslice:
		return verifySubsliceRvalue(prog, mirFunc, rval)
	case RvalueStruct, RvalueArray, RvalueEnum, RvalueClosure:
		return verifyAggregateRvalue(prog, mirFunc, rval)
	}

	return fmt.Errorf("%w: unknown rvalue kind %d", ErrVerify, rval.Kind)
}

func verifyAddrOfRvalue(prog *Program, mirFunc *Func, rval Rvalue) error {
	_, err := verifyPlace(prog, mirFunc, rval.Place)
	if err != nil {
		return err
	}

	if !rval.Place.IsGlobal && !placeStartsWithIndirect(mirFunc, rval.Place) {
		if !mirFunc.Locals[rval.Place.Local].AddrTaken {
			return fmt.Errorf(
				"%w: function `%s` takes address of local _%d without AddrTaken flag",
				ErrVerify, mirFunc.DisplayName, rval.Place.Local,
			)
		}
	}

	return nil
}

func placeStartsWithIndirect(mirFunc *Func, place Place) bool {
	if len(place.Projections) == 0 {
		return false
	}

	first := place.Projections[0].Kind
	if first == ProjDeref {
		return true
	}

	if first == ProjIndex {
		baseType := unwrapDistinct(mirFunc.Locals[place.Local].Type)

		return baseType != nil && baseType.IsSlice()
	}

	return false
}

func verifyAggregateRvalue(prog *Program, mirFunc *Func, rval Rvalue) error {
	err := verifyOperandList(prog, mirFunc, rval.Operands)
	if err != nil {
		return err
	}

	base := unwrapVerifyDistinct(rval.ResultType)

	switch rval.Kind {
	case RvalueStruct:
		return verifyStructRvalue(mirFunc, base, rval)
	case RvalueArray:
		return verifyArrayRvalue(mirFunc, base, rval)
	case RvalueEnum:
		return verifyEnumRvalue(mirFunc, base, rval)
	case RvalueClosure:
		if int(rval.FuncID) >= len(prog.Funcs) {
			return fmt.Errorf(
				"%w: function `%s` closure references invalid func id %d",
				ErrVerify, mirFunc.DisplayName, rval.FuncID,
			)
		}
	case RvalueUse, RvalueBinary, RvalueUnary, RvalueSliceLen, RvalueSliceIndex,
		RvalueSubslice, RvalueAddrOf, RvalueEnumTag, RvalueCast, RvalueMakeDyn:
	}

	return nil
}

func verifyStructRvalue(mirFunc *Func, base *sema.Type, rval Rvalue) error {
	if base == nil || base.Kind != sema.TypeStruct || base.Struct == nil {
		return fmt.Errorf(
			"%w: function `%s` struct rvalue has non-struct type %v",
			ErrVerify, mirFunc.DisplayName, rval.ResultType,
		)
	}

	if len(rval.Operands) != len(base.Struct.Fields) {
		return fmt.Errorf(
			"%w: function `%s` struct rvalue has %d fields, want %d",
			ErrVerify, mirFunc.DisplayName, len(rval.Operands), len(base.Struct.Fields),
		)
	}

	return nil
}

func verifyArrayRvalue(mirFunc *Func, base *sema.Type, rval Rvalue) error {
	if base == nil || !base.IsArray() {
		return fmt.Errorf(
			"%w: function `%s` array rvalue has non-array type %v",
			ErrVerify, mirFunc.DisplayName, rval.ResultType,
		)
	}

	if uint64(len(rval.Operands)) != base.ArrayLen {
		return fmt.Errorf(
			"%w: function `%s` array rvalue has %d elems, want %d",
			ErrVerify, mirFunc.DisplayName, len(rval.Operands), base.ArrayLen,
		)
	}

	return nil
}

func verifyEnumRvalue(mirFunc *Func, base *sema.Type, rval Rvalue) error {
	if base == nil || base.Kind != sema.TypeEnum || base.Enum == nil {
		return fmt.Errorf(
			"%w: function `%s` enum rvalue has non-enum type %v",
			ErrVerify, mirFunc.DisplayName, rval.ResultType,
		)
	}

	if int(rval.VariantTag) >= len(base.Enum.Variants) {
		return fmt.Errorf(
			"%w: function `%s` enum rvalue tag %d out of range",
			ErrVerify, mirFunc.DisplayName, rval.VariantTag,
		)
	}

	wantFields := len(base.Enum.Variants[rval.VariantTag].Fields)
	if len(rval.Operands) != wantFields {
		return fmt.Errorf(
			"%w: function `%s` enum rvalue has %d payload operands, want %d",
			ErrVerify, mirFunc.DisplayName, len(rval.Operands), wantFields,
		)
	}

	return nil
}

func verifyOperandPair(prog *Program, mirFunc *Func, first, second Operand) error {
	err := verifyOperand(prog, mirFunc, first)
	if err != nil {
		return err
	}

	return verifyOperand(prog, mirFunc, second)
}

func verifySubsliceRvalue(prog *Program, mirFunc *Func, rval Rvalue) error {
	err := verifyOperand(prog, mirFunc, rval.Operand)
	if err != nil {
		return err
	}

	return verifyOperandPair(prog, mirFunc, rval.Low, rval.High)
}

func verifyOperandList(prog *Program, mirFunc *Func, ops []Operand) error {
	for _, operand := range ops {
		err := verifyOperand(prog, mirFunc, operand)
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyTerminator(prog *Program, mirFunc *Func, block *BasicBlock) error {
	term := block.Term

	switch term.Kind {
	case TermInvalid:
		return fmt.Errorf("%w: function `%s` bb%d has no terminator", ErrVerify, mirFunc.DisplayName, block.ID)
	case TermGoto:
		return verifyBlockRef(mirFunc, block.ID, term.Target)
	case TermBranch:
		return verifyBranchTerm(prog, mirFunc, block.ID, term)
	case TermCall:
		return verifyCallTerm(prog, mirFunc, block.ID, term)
	case TermCallIndirect, TermCallDyn:
		return verifyCallIndirectTerm(prog, mirFunc, block.ID, term)
	case TermCallBuiltin:
		return verifyBuiltinCallTerm(prog, mirFunc, block.ID, term)
	case TermAssert:
		return verifyAssertTerm(prog, mirFunc, block.ID, term)
	case TermReturn:
		return verifyReturnTerm(prog, mirFunc, term)
	case TermUnreachable:
		return nil
	}

	return fmt.Errorf("%w: unknown terminator kind %d", ErrVerify, term.Kind)
}

func verifyCallIndirectTerm(prog *Program, mirFunc *Func, blockID BlockID, term Terminator) error {
	err := verifyOperand(prog, mirFunc, term.CalleeOp)
	if err != nil {
		return err
	}

	return verifyBuiltinCallTerm(prog, mirFunc, blockID, term)
}

func isVoidLikeReturn(retType *sema.Type) bool {
	return retType == nil || retType.Kind == sema.TypeVoid || retType.Kind == sema.TypeNever
}

func verifyReturnTerm(prog *Program, mirFunc *Func, term Terminator) error {
	retIsVoid := isVoidLikeReturn(mirFunc.ReturnType)
	if term.HasValue && retIsVoid {
		return fmt.Errorf("%w: void function `%s` returns a value", ErrVerify, mirFunc.DisplayName)
	}

	if !term.HasValue && !retIsVoid {
		return fmt.Errorf("%w: non-void function `%s` returns without value", ErrVerify, mirFunc.DisplayName)
	}

	if !term.HasValue {
		return nil
	}

	err := verifyOperand(prog, mirFunc, term.Value)
	if err != nil {
		return err
	}

	if term.Value.Type != nil && !verifyTypesCompatible(mirFunc.ReturnType, term.Value.Type) {
		return fmt.Errorf(
			"%w: function `%s` return value type %v != signature %v",
			ErrVerify, mirFunc.DisplayName, term.Value.Type, mirFunc.ReturnType,
		)
	}

	return nil
}

func verifyBranchTerm(prog *Program, mirFunc *Func, blockID BlockID, term Terminator) error {
	err := verifyOperand(prog, mirFunc, term.Cond)
	if err != nil {
		return err
	}

	err = verifyBoolCond(mirFunc, blockID, term.Cond)
	if err != nil {
		return err
	}

	err = verifyBlockRef(mirFunc, blockID, term.TrueTarget)
	if err != nil {
		return err
	}

	return verifyBlockRef(mirFunc, blockID, term.FalseTarget)
}

func verifyCallTerm(prog *Program, mirFunc *Func, blockID BlockID, term Terminator) error {
	if int(term.Callee) >= len(prog.Funcs) {
		return fmt.Errorf(
			"%w: function `%s` bb%d calls invalid func %d",
			ErrVerify, mirFunc.DisplayName, blockID, term.Callee,
		)
	}

	callee := prog.Funcs[term.Callee]
	if callee.IsVariadic {
		if len(term.Args) < callee.ParamCount {
			return fmt.Errorf(
				"%w: function `%s` bb%d calls variadic `%s` with %d args, want at least %d",
				ErrVerify, mirFunc.DisplayName, blockID, callee.DisplayName, len(term.Args), callee.ParamCount,
			)
		}
	} else if len(term.Args) != callee.ParamCount {
		return fmt.Errorf(
			"%w: function `%s` bb%d calls `%s` with %d args, want %d",
			ErrVerify, mirFunc.DisplayName, blockID, callee.DisplayName, len(term.Args), callee.ParamCount,
		)
	}

	argsToVerify := term.Args
	if callee.IsVariadic && len(argsToVerify) > callee.ParamCount {
		argsToVerify = argsToVerify[:callee.ParamCount]
	}

	err := verifyCallArgs(prog, mirFunc, callee, blockID, argsToVerify)
	if err != nil {
		return err
	}

	err = verifyCallDst(prog, mirFunc, callee, blockID, term)
	if err != nil {
		return err
	}

	return verifyBlockRef(mirFunc, blockID, term.Target)
}

func verifyCallArgs(prog *Program, mirFunc, callee *Func, blockID BlockID, args []Operand) error {
	for argIdx, arg := range args {
		err := verifyOperand(prog, mirFunc, arg)
		if err != nil {
			return err
		}

		if argIdx < len(callee.Locals) && arg.Type != nil && !verifyTypesCompatible(callee.Locals[argIdx].Type, arg.Type) {
			return fmt.Errorf(
				"%w: function `%s` bb%d calls `%s` arg %d type %v != param %v",
				ErrVerify, mirFunc.DisplayName, blockID, callee.DisplayName, argIdx, arg.Type, callee.Locals[argIdx].Type,
			)
		}
	}

	return nil
}

func verifyCallDst(prog *Program, mirFunc, callee *Func, blockID BlockID, term Terminator) error {
	if !term.HasDst {
		return nil
	}

	dstType, err := verifyPlace(prog, mirFunc, term.Dst)
	if err != nil {
		return err
	}

	if callee.ReturnType != nil && !verifyTypesCompatible(dstType, callee.ReturnType) {
		return fmt.Errorf(
			"%w: function `%s` bb%d call dst type %v != callee return %v",
			ErrVerify, mirFunc.DisplayName, blockID, dstType, callee.ReturnType,
		)
	}

	return nil
}

func verifyBuiltinCallTerm(prog *Program, mirFunc *Func, blockID BlockID, term Terminator) error {
	for _, arg := range term.Args {
		err := verifyOperand(prog, mirFunc, arg)
		if err != nil {
			return err
		}
	}

	if term.HasDst {
		_, err := verifyPlace(prog, mirFunc, term.Dst)
		if err != nil {
			return err
		}
	}

	return verifyBlockRef(mirFunc, blockID, term.Target)
}

func verifyAssertTerm(prog *Program, mirFunc *Func, blockID BlockID, term Terminator) error {
	err := verifyOperand(prog, mirFunc, term.Cond)
	if err != nil {
		return err
	}

	err = verifyBoolCond(mirFunc, blockID, term.Cond)
	if err != nil {
		return err
	}

	return verifyBlockRef(mirFunc, blockID, term.Target)
}

func verifyBoolCond(mirFunc *Func, blockID BlockID, cond Operand) error {
	if cond.Type == nil {
		return nil
	}

	base := unwrapVerifyDistinct(cond.Type)
	if base == nil || base.Kind != sema.TypeBool {
		return fmt.Errorf(
			"%w: function `%s` bb%d condition has non-bool type %v",
			ErrVerify, mirFunc.DisplayName, blockID, cond.Type,
		)
	}

	return nil
}

func verifyBlockRef(mirFunc *Func, fromBB, target BlockID) error {
	if int(target) >= len(mirFunc.Blocks) {
		return fmt.Errorf(
			"%w: function `%s` bb%d jumps to out-of-range bb%d",
			ErrVerify, mirFunc.DisplayName, fromBB, target,
		)
	}

	return nil
}

func unwrapVerifyDistinct(typ *sema.Type) *sema.Type {
	for typ != nil && typ.Kind == sema.TypeDistinct && typ.Distinct != nil {
		typ = typ.Distinct.Underlying
	}

	return typ
}

func verifyTypesCompatible(lhs, rhs *sema.Type) bool {
	if lhs == nil || rhs == nil {
		return false
	}

	if lhs == rhs {
		return true
	}

	unwrappedL := unwrapVerifyDistinct(lhs)
	unwrappedR := unwrapVerifyDistinct(rhs)

	if unwrappedL == nil || unwrappedR == nil {
		return false
	}

	if unwrappedL == unwrappedR {
		return true
	}

	if unwrappedL.Kind != unwrappedR.Kind {
		return false
	}

	return verifySameKindCompatible(unwrappedL, unwrappedR)
}

func verifySameKindCompatible(left, right *sema.Type) bool {
	switch left.Kind {
	case sema.TypeInt:
		return left.IntKind == right.IntKind
	case sema.TypeFloat:
		return left.FloatKind == right.FloatKind
	case sema.TypePointer, sema.TypeSlice, sema.TypeArray, sema.TypeStruct, sema.TypeEnum, sema.TypeDynTrait:
		return verifyCompositeKindCompatible(left, right)
	case sema.TypeFunc, sema.TypeBool, sema.TypeVoid, sema.TypeNever, sema.TypeInvalid,
		sema.TypeDistinct, sema.TypeTypeParam, sema.TypeTrait, sema.TypeModule, sema.TypeMeta, sema.TypeConstVal:
		return true
	}

	return false
}

func verifyCompositeKindCompatible(left, right *sema.Type) bool {
	if left.Kind == sema.TypePointer {
		return verifyTypesCompatible(left.PtrElem, right.PtrElem)
	}

	if left.Kind == sema.TypeSlice {
		return verifyTypesCompatible(left.SliceElem, right.SliceElem)
	}

	if left.Kind == sema.TypeArray {
		return left.ArrayLen == right.ArrayLen && verifyTypesCompatible(left.ArrayElem, right.ArrayElem)
	}

	if left.Kind == sema.TypeStruct {
		return left.Struct == right.Struct
	}

	if left.Kind == sema.TypeEnum {
		return left.Enum == right.Enum
	}

	return verifyDynTraitCompatible(left.DynTrait, right.DynTrait)
}

func verifyDynTraitCompatible(left, right *sema.DynTraitInfo) bool {
	if left == nil || right == nil {
		return false
	}

	return left.Trait == right.Trait ||
		sema.IsDynUpcastPrefix(right.Trait, left.Trait) ||
		sema.IsDynUpcastPrefix(left.Trait, right.Trait)
}
