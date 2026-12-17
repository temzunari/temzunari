package mir

import "fmt"

// Verify checks structural and semantic invariants on every function and block in prog.
func Verify(prog *Program) error {
	if prog == nil {
		return fmt.Errorf("%w: nil program", ErrVerify)
	}

	if len(prog.Funcs) == 0 {
		return fmt.Errorf("%w: program has no functions", ErrVerify)
	}

	if int(prog.EntryFunc) >= len(prog.Funcs) {
		return fmt.Errorf("%w: invalid entry function id %d", ErrVerify, prog.EntryFunc)
	}

	for _, fn := range prog.Funcs {
		err := verifyFunc(prog, fn)
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyFunc(prog *Program, mirFunc *Func) error {
	if mirFunc == nil {
		return fmt.Errorf("%w: nil function", ErrVerify)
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

	for blockIdx := range mirFunc.Blocks {
		err := verifyBlock(prog, mirFunc, &mirFunc.Blocks[blockIdx])
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyBlock(prog *Program, mirFunc *Func, block *BasicBlock) error {
	for _, stmt := range block.Stmts {
		err := verifyStmt(mirFunc, stmt)
		if err != nil {
			return err
		}
	}

	return verifyTerminator(prog, mirFunc, block)
}

func verifyStmt(mirFunc *Func, stmt Stmt) error {
	if stmt.Kind == StmtNop {
		return nil
	}

	err := verifyPlace(mirFunc, stmt.Dst)
	if err != nil {
		return err
	}

	return verifyRvalue(mirFunc, stmt.Value)
}

func verifyPlace(mirFunc *Func, place Place) error {
	if !place.IsGlobal && int(place.Local) >= len(mirFunc.Locals) {
		return fmt.Errorf(
			"%w: function `%s` references out-of-range local _%d",
			ErrVerify, mirFunc.DisplayName, place.Local,
		)
	}

	for _, proj := range place.Projections {
		if proj.Kind == ProjIndex && int(proj.IndexLocal) >= len(mirFunc.Locals) {
			return fmt.Errorf(
				"%w: function `%s` references out-of-range index local _%d",
				ErrVerify, mirFunc.DisplayName, proj.IndexLocal,
			)
		}
	}

	return nil
}

func verifyOperand(fn *Func, op Operand) error {
	if op.Kind == OperandPlace {
		return verifyPlace(fn, op.Place)
	}

	return nil
}

func verifyRvalue(mirFunc *Func, rval Rvalue) error {
	switch rval.Kind {
	case RvalueUse, RvalueUnary, RvalueSliceLen, RvalueEnumTag, RvalueCast:
		return verifyOperand(mirFunc, rval.Operand)
	case RvalueAddrOf:
		return verifyPlace(mirFunc, rval.Place)
	case RvalueBinary, RvalueSliceIndex:
		return verifyOperandPair(mirFunc, rval.LHS, rval.RHS)
	case RvalueSubslice:
		return verifySubsliceRvalue(mirFunc, rval)
	case RvalueStruct, RvalueArray, RvalueEnum, RvalueClosure:
		return verifyOperandList(mirFunc, rval.Operands)
	}

	return fmt.Errorf("%w: unknown rvalue kind %d", ErrVerify, rval.Kind)
}

func verifyOperandPair(mirFunc *Func, first, second Operand) error {
	err := verifyOperand(mirFunc, first)
	if err != nil {
		return err
	}

	return verifyOperand(mirFunc, second)
}

func verifySubsliceRvalue(mirFunc *Func, rval Rvalue) error {
	err := verifyOperand(mirFunc, rval.Operand)
	if err != nil {
		return err
	}

	return verifyOperandPair(mirFunc, rval.Low, rval.High)
}

func verifyOperandList(mirFunc *Func, ops []Operand) error {
	for _, op := range ops {
		err := verifyOperand(mirFunc, op)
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
		return verifyBranchTerm(mirFunc, block.ID, term)
	case TermCall:
		return verifyCallTerm(prog, mirFunc, block.ID, term)
	case TermCallIndirect:
		return verifyCallIndirectTerm(mirFunc, block.ID, term)
	case TermCallBuiltin:
		return verifyBuiltinCallTerm(mirFunc, block.ID, term)
	case TermAssert:
		return verifyAssertTerm(mirFunc, block.ID, term)
	case TermReturn:
		return verifyReturnTerm(mirFunc, term)
	case TermUnreachable:
		return nil
	}

	return fmt.Errorf("%w: unknown terminator kind %d", ErrVerify, term.Kind)
}

func verifyCallIndirectTerm(mirFunc *Func, blockID BlockID, term Terminator) error {
	err := verifyOperand(mirFunc, term.CalleeOp)
	if err != nil {
		return err
	}

	return verifyBuiltinCallTerm(mirFunc, blockID, term)
}

func verifyReturnTerm(mirFunc *Func, term Terminator) error {
	if term.HasValue {
		return verifyOperand(mirFunc, term.Value)
	}

	return nil
}

func verifyBranchTerm(mirFunc *Func, blockID BlockID, term Terminator) error {
	err := verifyOperand(mirFunc, term.Cond)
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
	if len(term.Args) != callee.ParamCount {
		return fmt.Errorf(
			"%w: function `%s` bb%d calls `%s` with %d args, want %d",
			ErrVerify,
			mirFunc.DisplayName,
			blockID,
			callee.DisplayName,
			len(term.Args),
			callee.ParamCount,
		)
	}

	for _, arg := range term.Args {
		err := verifyOperand(mirFunc, arg)
		if err != nil {
			return err
		}
	}

	if term.HasDst {
		err := verifyPlace(mirFunc, term.Dst)
		if err != nil {
			return err
		}
	}

	return verifyBlockRef(mirFunc, blockID, term.Target)
}

func verifyBuiltinCallTerm(mirFunc *Func, blockID BlockID, term Terminator) error {
	for _, arg := range term.Args {
		err := verifyOperand(mirFunc, arg)
		if err != nil {
			return err
		}
	}

	if term.HasDst {
		err := verifyPlace(mirFunc, term.Dst)
		if err != nil {
			return err
		}
	}

	return verifyBlockRef(mirFunc, blockID, term.Target)
}

func verifyAssertTerm(mirFunc *Func, blockID BlockID, term Terminator) error {
	err := verifyOperand(mirFunc, term.Cond)
	if err != nil {
		return err
	}

	return verifyBlockRef(mirFunc, blockID, term.Target)
}

func verifyBlockRef(fn *Func, fromBB, target BlockID) error {
	if int(target) >= len(fn.Blocks) {
		return fmt.Errorf(
			"%w: function `%s` bb%d jumps to out-of-range bb%d",
			ErrVerify,
			fn.DisplayName,
			fromBB,
			target,
		)
	}

	return nil
}
