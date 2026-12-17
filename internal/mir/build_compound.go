package mir

import (
	"fmt"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

func (builder *funcBuilder) lowerFuncLitExpr(lit *ast.FuncLitExpr) (Operand, error) {
	instID, ok := builder.inst.FuncValues[lit]
	if !ok {
		return emptyOperand(), fmt.Errorf("%w: missing monomorphized closure instance", ErrInvariant)
	}

	fnID := builder.instToFuncID[instID]
	litType := builder.exprType(lit)

	closureInfo, hasInfo := builder.inst.Module.Info.Closures[lit]
	if !hasInfo || closureInfo == nil || len(closureInfo.Captures) == 0 {
		return FuncAddrOperand(fnID, litType), nil
	}

	capOps := make([]Operand, len(closureInfo.Captures))

	for idx, capInfo := range closureInfo.Captures {
		outerPlace, outerType, err := builder.resolveCapturePlace(capInfo.Symbol)
		if err != nil {
			return emptyOperand(), err
		}

		if capInfo.ByPointer {
			builder.markAddrTaken(outerPlace)
			capType := builder.resolveType(capInfo.Type)
			addrLocal := builder.newTemp(capType, capInfo.Span)
			builder.emitAssign(LocalPlace(addrLocal), addrOfRvalue(outerPlace, capType), capInfo.Span)

			capOps[idx] = PlaceOperand(LocalPlace(addrLocal), capType)
		} else {
			capOps[idx] = PlaceOperand(outerPlace, outerType)
		}
	}

	dst := builder.newTemp(litType, lit.Span())
	builder.emitAssign(LocalPlace(dst), closureRvalue(fnID, capOps, litType), lit.Span())

	return PlaceOperand(LocalPlace(dst), litType), nil
}

func (builder *funcBuilder) resolveCapturePlace(sym *sema.Symbol) (Place, *sema.Type, error) {
	if sym == nil {
		return LocalPlace(0), nil, fmt.Errorf("%w: nil captured symbol", ErrInvariant)
	}

	if sym.IsGlobal {
		gid, exists := builder.globalBySym[sym.ID]
		if !exists {
			return LocalPlace(0), nil, fmt.Errorf("%w: unknown global capture `%s`", ErrInvariant, sym.Name)
		}

		return GlobalPlace(gid), builder.resolveType(sym.Type), nil
	}

	localID, exists := builder.localBySym[sym.ID]
	if !exists {
		return LocalPlace(0), nil, fmt.Errorf("%w: unknown local capture `%s`", ErrInvariant, sym.Name)
	}

	return LocalPlace(localID), builder.fn.Locals[localID].Type, nil
}

func (builder *funcBuilder) lowerForIn(stmt *ast.ForInStmt) error {
	iterType := builder.exprType(stmt.Iter)
	if iterType != nil && (iterType.IsSlice() || iterType.IsArray()) {
		return builder.lowerForInSeq(stmt, iterType)
	}

	return builder.lowerForInIterator(stmt, iterType)
}

func (builder *funcBuilder) lowerForInSeq(stmt *ast.ForInStmt, seqType *sema.Type) error {
	bindSym, hasDef := builder.inst.Module.Info.Defs[stmt]
	if !hasDef || bindSym == nil {
		return fmt.Errorf("%w: missing for-in binding symbol", ErrInvariant)
	}

	elemType := builder.resolveType(bindSym.Type)
	usizeType := builder.unit.Program.Types.Int(sema.USize)
	boolType := builder.unit.Program.Types.Bool()

	seqOp, err := builder.lowerExpr(stmt.Iter)
	if err != nil {
		return err
	}

	seqLocal := builder.newTemp(seqType, stmt.Iter.Span())
	builder.emitAssign(LocalPlace(seqLocal), useRvalue(seqOp, seqType), stmt.Iter.Span())

	if seqType.IsArray() {
		builder.fn.Locals[seqLocal].AddrTaken = true
	}

	lenOp := builder.emitSeqLenOp(PlaceOperand(LocalPlace(seqLocal), seqType), seqType, stmt.Iter.Span())
	idxLocal := builder.newTemp(usizeType, stmt.Span())
	builder.emitAssign(LocalPlace(idxLocal), useRvalue(IntOperand(0, usizeType), usizeType), stmt.Span())

	bindLocal := builder.addLocal(bindSym.Name, elemType, false, false, bindSym.Span)
	builder.localBySym[bindSym.ID] = bindLocal

	condBB := builder.newBlock()
	bodyBB := builder.newBlock()
	postBB := builder.newBlock()
	exitBB := builder.newBlock()

	builder.emitGoto(condBB, stmt.Span())

	builder.curBlock = condBB
	idxOp := PlaceOperand(LocalPlace(idxLocal), usizeType)
	condOp := builder.emitBinaryTemp(ast.BinaryLt, idxOp, lenOp, boolType, stmt.Span())
	builder.emitBranch(condOp, bodyBB, exitBB, stmt.Span())

	builder.curBlock = bodyBB
	builder.emitForInSeqElement(seqLocal, idxLocal, bindLocal, seqType, elemType, stmt.Span())

	err = builder.lowerForInLoopBody(stmt, bodyBB, postBB, exitBB)
	if err != nil {
		return err
	}

	builder.curBlock = postBB
	builder.emitAssign(
		LocalPlace(idxLocal),
		binaryRvalue(ast.BinaryAdd, idxOp, IntOperand(1, usizeType), usizeType, false),
		stmt.Span(),
	)
	builder.emitGoto(condBB, stmt.Span())

	builder.curBlock = exitBB

	return nil
}

func (builder *funcBuilder) emitForInSeqElement(
	seqLocal, idxLocal, bindLocal LocalID,
	seqType, elemType *sema.Type,
	span source.Span,
) {
	if seqType.IsArray() {
		elemPlace := localPlaceWithProjs(seqLocal, indexProj(idxLocal, elemType))
		builder.emitAssign(LocalPlace(bindLocal), useRvalue(PlaceOperand(elemPlace, elemType), elemType), span)

		return
	}

	usizeType := builder.unit.Program.Types.Int(sema.USize)
	seqOp := PlaceOperand(LocalPlace(seqLocal), seqType)
	idxOp := PlaceOperand(LocalPlace(idxLocal), usizeType)
	builder.emitAssign(LocalPlace(bindLocal), sliceIndexRvalue(seqOp, idxOp, elemType), span)
}

func (builder *funcBuilder) lowerForInLoopBody(stmt *ast.ForInStmt, _, continueBB, exitBB BlockID) error {
	builder.pushLoop(stmt.Label, exitBB, continueBB)
	err := builder.lowerBlock(stmt.Body)
	builder.popLoop()

	if err != nil {
		return err
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.emitGoto(continueBB, stmt.Body.Span())
	}

	return nil
}

func (builder *funcBuilder) lowerForInIterator(stmt *ast.ForInStmt, iterType *sema.Type) error {
	bindSym, hasDef := builder.inst.Module.Info.Defs[stmt]
	if !hasDef || bindSym == nil {
		return fmt.Errorf("%w: missing for-in binding symbol", ErrInvariant)
	}

	nextInstID, hasNext := builder.inst.ForInNext[stmt]
	if !hasNext || nextInstID == mono.NoInstanceID {
		return fmt.Errorf("%w: missing monomorphized iterator next method", ErrInvariant)
	}

	nextFuncID := builder.instToFuncID[nextInstID]
	optType := builder.unit.Instances[nextInstID].ReturnType
	elemType := builder.resolveType(bindSym.Type)

	iterPtrOp, err := builder.materializeIterPtr(stmt.Iter, iterType)
	if err != nil {
		return err
	}

	bindLocal := builder.addLocal(bindSym.Name, elemType, false, false, bindSym.Span)
	builder.localBySym[bindSym.ID] = bindLocal

	condBB := builder.newBlock()
	checkBB := builder.newBlock()
	bodyBB := builder.newBlock()
	exitBB := builder.newBlock()

	builder.emitGoto(condBB, stmt.Span())

	builder.curBlock = condBB
	optLocal := builder.emitIteratorNextCheck(nextFuncID, iterPtrOp, optType, checkBB, bodyBB, exitBB, stmt.Span())

	builder.curBlock = bodyBB
	payloadPlace := localPlaceWithProjs(optLocal, enumFieldProj(0, 0, elemType))
	builder.emitAssign(LocalPlace(bindLocal), useRvalue(PlaceOperand(payloadPlace, elemType), elemType), stmt.Span())

	err = builder.lowerForInLoopBody(stmt, bodyBB, condBB, exitBB)
	if err != nil {
		return err
	}

	builder.curBlock = exitBB

	return nil
}

func (builder *funcBuilder) materializeIterPtr(iterExpr ast.Expr, iterType *sema.Type) (Operand, error) {
	iterOp, err := builder.lowerExpr(iterExpr)
	if err != nil {
		return emptyOperand(), err
	}

	iterLocal := builder.newTemp(iterType, iterExpr.Span())
	builder.fn.Locals[iterLocal].AddrTaken = true
	builder.emitAssign(LocalPlace(iterLocal), useRvalue(iterOp, iterType), iterExpr.Span())

	iterPtrType := builder.unit.Program.Types.Pointer(iterType, false)
	iterPtrLocal := builder.newTemp(iterPtrType, iterExpr.Span())
	builder.emitAssign(LocalPlace(iterPtrLocal), addrOfRvalue(LocalPlace(iterLocal), iterPtrType), iterExpr.Span())

	return PlaceOperand(LocalPlace(iterPtrLocal), iterPtrType), nil
}

func (builder *funcBuilder) emitIteratorNextCheck(
	nextFuncID FuncID,
	iterPtrOp Operand,
	optType *sema.Type,
	checkBB, bodyBB, exitBB BlockID,
	span source.Span,
) LocalID {
	u16Type := builder.unit.Program.Types.Int(sema.UInt16)
	boolType := builder.unit.Program.Types.Bool()

	optLocal := builder.newTemp(optType, span)
	callTerm := newBaseTerm(TermCall, span)
	callTerm.Target = checkBB
	callTerm.Callee = nextFuncID
	callTerm.Args = []Operand{iterPtrOp}
	callTerm.HasDst = true
	callTerm.Dst = LocalPlace(optLocal)
	builder.setTerm(callTerm)

	builder.curBlock = checkBB
	optOp := PlaceOperand(LocalPlace(optLocal), optType)
	tagLocal := builder.newTemp(u16Type, span)
	builder.emitAssign(LocalPlace(tagLocal), enumTagRvalue(optOp, u16Type), span)

	tagOp := PlaceOperand(LocalPlace(tagLocal), u16Type)
	isSomeOp := builder.emitBinaryTemp(ast.BinaryEq, tagOp, IntOperand(0, u16Type), boolType, span)
	builder.emitBranch(isSomeOp, bodyBB, exitBB, span)

	return optLocal
}

func (builder *funcBuilder) lowerSwitchStmt(stmt *ast.SwitchStmt) error {
	targetOp, err := builder.lowerExpr(stmt.Target)
	if err != nil {
		return err
	}

	targetType := builder.exprType(stmt.Target)
	targetLocal := builder.newTemp(targetType, stmt.Target.Span())
	builder.emitAssign(LocalPlace(targetLocal), useRvalue(targetOp, targetType), stmt.Target.Span())
	targetPlace := LocalPlace(targetLocal)

	endBB := builder.newBlock()

	for _, arm := range stmt.Cases {
		bodyBB := builder.newBlock()
		nextArmBB := builder.newBlock()

		err = builder.lowerSwitchArmMatch(targetPlace, targetType, arm, bodyBB, nextArmBB)
		if err != nil {
			return err
		}

		builder.curBlock = bodyBB
		builder.pushDeferScope()

		for _, s := range arm.Stmts {
			if builder.isTerminated(builder.curBlock) {
				break
			}

			err = builder.lowerStmt(s)
			if err != nil {
				builder.popDeferScope()

				return err
			}
		}

		defers := builder.popDeferScope()
		if !builder.isTerminated(builder.curBlock) {
			err = builder.emitDeferList(defers, false)
			if err != nil {
				return err
			}

			builder.emitGoto(endBB, arm.Span())
		}

		builder.curBlock = nextArmBB
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.setTerm(newBaseTerm(TermUnreachable, stmt.Span()))
	}

	builder.curBlock = endBB

	return nil
}

func (builder *funcBuilder) lowerSwitchExpr(expr *ast.SwitchExpr) (Operand, error) {
	targetOp, err := builder.lowerExpr(expr.Target)
	if err != nil {
		return emptyOperand(), err
	}

	targetType := builder.exprType(expr.Target)
	targetLocal := builder.newTemp(targetType, expr.Target.Span())
	builder.emitAssign(LocalPlace(targetLocal), useRvalue(targetOp, targetType), expr.Target.Span())
	targetPlace := LocalPlace(targetLocal)

	resType := builder.exprType(expr)
	resLocal := builder.newTemp(resType, expr.Span())
	endBB := builder.newBlock()

	for _, arm := range expr.Cases {
		bodyBB := builder.newBlock()
		nextArmBB := builder.newBlock()

		err = builder.lowerSwitchArmMatch(targetPlace, targetType, arm, bodyBB, nextArmBB)
		if err != nil {
			return emptyOperand(), err
		}

		builder.curBlock = bodyBB
		if arm.Value != nil {
			val, valErr := builder.lowerExpr(arm.Value)
			if valErr != nil {
				return emptyOperand(), valErr
			}

			builder.emitAssign(LocalPlace(resLocal), useRvalue(val, resType), arm.Value.Span())
		}

		if !builder.isTerminated(builder.curBlock) {
			builder.emitGoto(endBB, arm.Span())
		}

		builder.curBlock = nextArmBB
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.setTerm(newBaseTerm(TermUnreachable, expr.Span()))
	}

	builder.curBlock = endBB

	return PlaceOperand(LocalPlace(resLocal), resType), nil
}

func (builder *funcBuilder) emitGuardBranch(guard ast.Expr, bodyBB, failBB BlockID) error {
	guardOp, err := builder.lowerExpr(guard)
	if err != nil {
		return err
	}

	builder.emitBranch(guardOp, bodyBB, failBB, guard.Span())

	return nil
}

func (builder *funcBuilder) lowerSwitchArmMatch(
	targetPlace Place,
	targetType *sema.Type,
	arm *ast.SwitchCase,
	bodyBB, failBB BlockID,
) error {
	if arm.IsDefault {
		if arm.Guard == nil {
			builder.emitGoto(bodyBB, arm.Span())

			return nil
		}

		return builder.emitGuardBranch(arm.Guard, bodyBB, failBB)
	}

	matchBB := bodyBB
	if arm.Guard != nil {
		matchBB = builder.newBlock()
	}

	for idx, pat := range arm.Patterns {
		nextPatBB := failBB
		if idx+1 < len(arm.Patterns) {
			nextPatBB = builder.newBlock()
		}

		err := builder.lowerPatternMatch(targetPlace, targetType, pat, matchBB, nextPatBB)
		if err != nil {
			return err
		}

		if idx+1 < len(arm.Patterns) {
			builder.curBlock = nextPatBB
		}
	}

	if arm.Guard != nil {
		builder.curBlock = matchBB

		return builder.emitGuardBranch(arm.Guard, bodyBB, failBB)
	}

	return nil
}

func (builder *funcBuilder) lowerPatternMatch(
	place Place,
	typ *sema.Type,
	pat *ast.Pattern,
	matchedBB, failBB BlockID,
) error {
	switch pat.Kind {
	case ast.PatternWildcard:
		builder.emitGoto(matchedBB, pat.Span())

		return nil
	case ast.PatternIdent:
		return builder.lowerIdentPatternMatch(place, pat, matchedBB)
	case ast.PatternLiteral:
		return builder.lowerLiteralPatternMatch(place, typ, pat, matchedBB, failBB)
	case ast.PatternRange:
		return builder.lowerRangePatternMatch(place, typ, pat, matchedBB, failBB)
	case ast.PatternVariant:
		return builder.lowerVariantPatternMatch(place, typ, pat, matchedBB, failBB)
	case ast.PatternInvalid:
		return fmt.Errorf("%w: unsupported pattern kind %d", ErrUnsupportedNode, pat.Kind)
	default:
		return fmt.Errorf("%w: unsupported pattern kind %d", ErrUnsupportedNode, pat.Kind)
	}
}

func (builder *funcBuilder) lowerIdentPatternMatch(place Place, pat *ast.Pattern, matchedBB BlockID) error {
	bindSym, ok := builder.inst.Module.Info.PatternBindings[pat]
	if ok && bindSym != nil {
		bindType := builder.resolveType(bindSym.Type)
		localID := builder.addLocal(bindSym.Name, bindType, false, false, bindSym.Span)
		builder.localBySym[bindSym.ID] = localID
		builder.emitAssign(LocalPlace(localID), useRvalue(PlaceOperand(place, bindType), bindType), pat.Span())
	}

	builder.emitGoto(matchedBB, pat.Span())

	return nil
}

func (builder *funcBuilder) lowerLiteralPatternMatch(
	place Place,
	typ *sema.Type,
	pat *ast.Pattern,
	matchedBB, failBB BlockID,
) error {
	litOp, err := builder.lowerExpr(pat.Literal)
	if err != nil {
		return err
	}

	boolType := builder.unit.Program.Types.Bool()
	eqOp := builder.emitBinaryTemp(ast.BinaryEq, PlaceOperand(place, typ), litOp, boolType, pat.Span())
	builder.emitBranch(eqOp, matchedBB, failBB, pat.Span())

	return nil
}

func (builder *funcBuilder) lowerRangePatternMatch(
	place Place,
	typ *sema.Type,
	pat *ast.Pattern,
	matchedBB, failBB BlockID,
) error {
	loOp, err := builder.lowerExpr(pat.Literal)
	if err != nil {
		return err
	}

	hiOp, err := builder.lowerExpr(pat.RangeEnd)
	if err != nil {
		return err
	}

	boolType := builder.unit.Program.Types.Bool()
	valOp := PlaceOperand(place, typ)
	geOp := builder.emitBinaryTemp(ast.BinaryGe, valOp, loOp, boolType, pat.Span())

	checkHiBB := builder.newBlock()
	builder.emitBranch(geOp, checkHiBB, failBB, pat.Span())

	builder.curBlock = checkHiBB
	leOp := builder.emitBinaryTemp(ast.BinaryLe, valOp, hiOp, boolType, pat.Span())
	builder.emitBranch(leOp, matchedBB, failBB, pat.Span())

	return nil
}

func (builder *funcBuilder) lowerVariantPatternMatch(
	place Place,
	typ *sema.Type,
	pat *ast.Pattern,
	matchedBB, failBB BlockID,
) error {
	variant, ok := builder.inst.Module.Info.PatternEnums[pat]
	if !ok || variant == nil {
		return fmt.Errorf("%w: missing variant info for pattern", ErrInvariant)
	}

	concreteVariant := resolveConcreteVariant(typ, variant)

	boolType := builder.unit.Program.Types.Bool()
	u16Type := builder.unit.Program.Types.Int(sema.UInt16)
	tagLocal := builder.newTemp(u16Type, pat.Span())
	builder.emitAssign(LocalPlace(tagLocal), enumTagRvalue(PlaceOperand(place, typ), u16Type), pat.Span())

	tagOp := PlaceOperand(LocalPlace(tagLocal), u16Type)
	expectedTagOp := IntOperand(uint64(concreteVariant.Tag), u16Type)
	tagEqOp := builder.emitBinaryTemp(ast.BinaryEq, tagOp, expectedTagOp, boolType, pat.Span())

	if len(pat.VariantArgs) == 0 {
		builder.emitBranch(tagEqOp, matchedBB, failBB, pat.Span())

		return nil
	}

	fieldsBB := builder.newBlock()
	builder.emitBranch(tagEqOp, fieldsBB, failBB, pat.Span())
	builder.curBlock = fieldsBB

	return builder.lowerVariantArgPatterns(place, concreteVariant, pat.VariantArgs, matchedBB, failBB)
}

func resolveConcreteVariant(typ *sema.Type, variant *sema.VariantInfo) *sema.VariantInfo {
	if typ != nil && typ.IsEnum() && typ.Enum != nil {
		if found, ok := typ.Enum.Variant(variant.Name); ok {
			return found
		}
	}

	return variant
}

func (builder *funcBuilder) lowerVariantArgPatterns(
	place Place,
	variant *sema.VariantInfo,
	args []*ast.VariantPatternArg,
	matchedBB, failBB BlockID,
) error {
	for argIdx, arg := range args {
		fieldIdx, fieldType, found := builder.findVariantField(variant, arg.Label.Name)
		if !found {
			return fmt.Errorf("%w: unknown variant pattern field `%s`", ErrInvariant, arg.Label.Name)
		}

		fieldPlace := appendPlaceProj(place, enumFieldProj(variant.Tag, fieldIdx, fieldType))

		nextFieldBB := matchedBB
		if argIdx+1 < len(args) {
			nextFieldBB = builder.newBlock()
		}

		err := builder.lowerPatternMatch(fieldPlace, fieldType, arg.Pattern, nextFieldBB, failBB)
		if err != nil {
			return err
		}

		if argIdx+1 < len(args) {
			builder.curBlock = nextFieldBB
		}
	}

	return nil
}

func (builder *funcBuilder) findVariantField(variant *sema.VariantInfo, name string) (int, *sema.Type, bool) {
	for fIdx, fInfo := range variant.Fields {
		if fInfo.Name == name {
			return fIdx, builder.resolveType(fInfo.Type), true
		}
	}

	return -1, nil, false
}

func (builder *funcBuilder) lowerTryExpr(expr *ast.TryExpr) (Operand, error) {
	targetOp, err := builder.lowerExpr(expr.Target)
	if err != nil {
		return emptyOperand(), err
	}

	targetType := builder.exprType(expr.Target)
	if targetType == nil || !targetType.IsEnum() || targetType.Enum == nil {
		return emptyOperand(), fmt.Errorf("%w: `?` operator on non-enum type %v", ErrInvariant, targetType)
	}

	targetLocal := builder.newTemp(targetType, expr.Target.Span())
	builder.emitAssign(LocalPlace(targetLocal), useRvalue(targetOp, targetType), expr.Target.Span())

	u16Type := builder.unit.Program.Types.Int(sema.UInt16)
	boolType := builder.unit.Program.Types.Bool()

	tagLocal := builder.newTemp(u16Type, expr.Span())
	targetPlaceOp := PlaceOperand(LocalPlace(targetLocal), targetType)
	builder.emitAssign(LocalPlace(tagLocal), enumTagRvalue(targetPlaceOp, u16Type), expr.Span())

	tagOp := PlaceOperand(LocalPlace(tagLocal), u16Type)
	isOkOp := builder.emitBinaryTemp(ast.BinaryEq, tagOp, IntOperand(0, u16Type), boolType, expr.Span())

	okBB := builder.newBlock()
	errBB := builder.newBlock()
	builder.emitBranch(isOkOp, okBB, errBB, expr.Span())

	builder.curBlock = errBB

	err = builder.emitTryErrReturn(targetLocal, targetType, expr.Span())
	if err != nil {
		return emptyOperand(), err
	}

	builder.curBlock = okBB
	resType := builder.exprType(expr)
	okFieldPlace := localPlaceWithProjs(targetLocal, enumFieldProj(0, 0, resType))
	resLocal := builder.newTemp(resType, expr.Span())
	builder.emitAssign(LocalPlace(resLocal), useRvalue(PlaceOperand(okFieldPlace, resType), resType), expr.Span())

	return PlaceOperand(LocalPlace(resLocal), resType), nil
}

func (builder *funcBuilder) emitTryErrReturn(
	targetLocal LocalID,
	targetType *sema.Type,
	span source.Span,
) error {
	retType := builder.fn.ReturnType
	retLocal := builder.newTemp(retType, span)

	var errPayload []Operand

	if targetType.Enum.Name == "Result" {
		errFieldType := builder.resolveType(targetType.Enum.Variants[1].Fields[0].Type)
		errFieldPlace := localPlaceWithProjs(targetLocal, enumFieldProj(1, 0, errFieldType))
		errPayload = []Operand{PlaceOperand(errFieldPlace, errFieldType)}
	}

	builder.emitAssign(LocalPlace(retLocal), enumRvalue(1, errPayload, retType), span)

	retOp := PlaceOperand(LocalPlace(retLocal), retType)

	err := builder.emitAllDefersOnReturn(true, retOp, true, span)
	if err != nil {
		return err
	}

	builder.setTerm(newReturnTerm(true, retOp, span))

	return nil
}

const maxIntBitWidth = 64

func (builder *funcBuilder) lowerBuiltinCall(
	call *ast.CallExpr,
	resolved mono.ResolvedCall,
	wantValue bool,
) (Operand, error) {
	args, err := builder.lowerBuiltinArgs(call, resolved)
	if err != nil {
		return emptyOperand(), err
	}

	retType := resolved.ReturnType
	if retType == nil {
		retType = builder.exprType(call)
	}

	inlineOp, handled, err := builder.lowerInlineBuiltin(resolved, args, retType, call.Span())
	if err != nil || handled {
		return inlineOp, err
	}

	return builder.emitRuntimeBuiltinCall(resolved, args, retType, wantValue, call.Span()), nil
}

func (builder *funcBuilder) lowerBuiltinArgs(
	call *ast.CallExpr,
	resolved mono.ResolvedCall,
) ([]Operand, error) {
	var args []Operand

	if resolved.Receiver != nil {
		recvOp, err := builder.lowerReceiverOperand(resolved, call.Span())
		if err != nil {
			return nil, err
		}

		args = append(args, recvOp)
	}

	callArgs, err := builder.lowerCallArgs(call.Args)
	if err != nil {
		return nil, err
	}

	return append(args, callArgs...), nil
}

func (builder *funcBuilder) lowerInlineBuiltin(
	resolved mono.ResolvedCall,
	args []Operand,
	retType *sema.Type,
	span source.Span,
) (Operand, bool, error) {
	switch resolved.Builtin {
	case sema.BuiltinLen, sema.BuiltinSizeOf, sema.BuiltinAlignOf:
		return builder.lowerMetaBuiltin(resolved, args, span)
	case sema.BuiltinIntTruncate, sema.BuiltinIntBitCast,
		sema.BuiltinIntWrappingAdd, sema.BuiltinIntWrappingSub, sema.BuiltinIntWrappingMul:
		return builder.lowerSimpleIntBuiltin(resolved.Builtin, args, retType, span), true, nil
	case sema.BuiltinIntTryFrom, sema.BuiltinIntSaturatingAdd, sema.BuiltinIntSaturatingSub,
		sema.BuiltinIntCheckedAdd, sema.BuiltinIntCheckedSub, sema.BuiltinIntCheckedMul:
		return builder.lowerCheckedIntBuiltin(resolved.Builtin, args, retType, span), true, nil
	case sema.BuiltinPrimCompare, sema.BuiltinPrimEq:
		return builder.lowerPrimBuiltin(resolved.Builtin, args, retType, span), true, nil
	case sema.BuiltinNone, sema.BuiltinSyscall0, sema.BuiltinSyscall1, sema.BuiltinSyscall2,
		sema.BuiltinSyscall3, sema.BuiltinSyscall4, sema.BuiltinSyscall5, sema.BuiltinSyscall6,
		sema.BuiltinSlicePtr, sema.BuiltinSliceFromRaw, sema.BuiltinTrap:
		return emptyOperand(), false, nil
	}

	return emptyOperand(), false, nil
}

func (builder *funcBuilder) lowerMetaBuiltin(
	resolved mono.ResolvedCall,
	args []Operand,
	span source.Span,
) (Operand, bool, error) {
	if resolved.Builtin == sema.BuiltinLen && len(args) == 1 {
		return builder.emitSeqLenOp(args[0], args[0].Type, span), true, nil
	}

	if len(resolved.TypeArgs) != 1 {
		return emptyOperand(), false, nil
	}

	tLayout, layoutErr := builder.layouts.LayoutOf(resolved.TypeArgs[0])
	if layoutErr != nil {
		return emptyOperand(), false, fmt.Errorf("type layout builtin: %w", layoutErr)
	}

	usizeType := builder.unit.Program.Types.Int(sema.USize)
	if resolved.Builtin == sema.BuiltinSizeOf {
		return IntOperand(tLayout.Size, usizeType), true, nil
	}

	return IntOperand(tLayout.Align, usizeType), true, nil
}

func (builder *funcBuilder) lowerSimpleIntBuiltin(
	builtinID sema.BuiltinID,
	args []Operand,
	retType *sema.Type,
	span source.Span,
) Operand {
	if builtinID == sema.BuiltinIntTruncate || builtinID == sema.BuiltinIntBitCast {
		kind := CastIntTrunc
		if builtinID == sema.BuiltinIntBitCast {
			kind = CastBitCast
		}

		dst := builder.newTemp(retType, span)
		builder.emitAssign(LocalPlace(dst), castRvalue(kind, args[0], retType), span)

		return PlaceOperand(LocalPlace(dst), retType)
	}

	return builder.emitBinaryTemp(wrappingBinOp(builtinID), args[0], args[1], retType, span)
}

func wrappingBinOp(builtinID sema.BuiltinID) ast.BinaryOp {
	if builtinID == sema.BuiltinIntWrappingSub {
		return ast.BinarySub
	}

	if builtinID == sema.BuiltinIntWrappingMul {
		return ast.BinaryMul
	}

	return ast.BinaryAdd
}

func (builder *funcBuilder) lowerCheckedIntBuiltin(
	builtinID sema.BuiltinID,
	args []Operand,
	retType *sema.Type,
	span source.Span,
) Operand {
	if builtinID == sema.BuiltinIntTryFrom {
		return builder.lowerBuiltinTryFrom(args[0], retType, span)
	}

	if builtinID == sema.BuiltinIntSaturatingAdd || builtinID == sema.BuiltinIntSaturatingSub {
		return builder.lowerBuiltinSaturating(builtinID, args[0], args[1], retType, span)
	}

	return builder.lowerBuiltinCheckedArith(builtinID, args[0], args[1], retType, span)
}

func (builder *funcBuilder) lowerPrimBuiltin(
	builtinID sema.BuiltinID,
	args []Operand,
	retType *sema.Type,
	span source.Span,
) Operand {
	if builtinID == sema.BuiltinPrimCompare {
		return builder.lowerBuiltinPrimCompare(args[0], args[1], retType, span)
	}

	return builder.emitBinaryTemp(ast.BinaryEq, args[0], args[1], retType, span)
}

func (builder *funcBuilder) emitRuntimeBuiltinCall(
	resolved mono.ResolvedCall,
	args []Operand,
	retType *sema.Type,
	wantValue bool,
	span source.Span,
) Operand {
	hasDst := wantValue && retType != nil && !retType.IsVoid()

	var dstPlace Place
	if hasDst {
		dstPlace = LocalPlace(builder.newTemp(retType, span))
	}

	nextBB := builder.newBlock()
	term := newBaseTerm(TermCallBuiltin, span)
	term.Target = nextBB
	term.Builtin = resolved.Builtin
	term.TypeArgs = resolved.TypeArgs
	term.Args = args
	term.HasDst = hasDst
	term.Dst = dstPlace
	builder.setTerm(term)

	builder.curBlock = nextBB

	if !hasDst {
		return emptyOperand()
	}

	return PlaceOperand(dstPlace, retType)
}

func (builder *funcBuilder) lowerBuiltinPrimCompare(
	lhs, rhs Operand,
	orderingType *sema.Type,
	span source.Span,
) Operand {
	boolType := builder.unit.Program.Types.Bool()
	resLocal := builder.newTemp(orderingType, span)
	ltOp := builder.emitBinaryTemp(ast.BinaryLt, lhs, rhs, boolType, span)

	lessBB := builder.newBlock()
	checkGtBB := builder.newBlock()
	greaterBB := builder.newBlock()
	equalBB := builder.newBlock()
	joinBB := builder.newBlock()

	builder.emitBranch(ltOp, lessBB, checkGtBB, span)

	builder.curBlock = lessBB
	builder.emitAssign(LocalPlace(resLocal), enumRvalue(orderingTagLess, nil, orderingType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = checkGtBB
	gtOp := builder.emitBinaryTemp(ast.BinaryGt, lhs, rhs, boolType, span)
	builder.emitBranch(gtOp, greaterBB, equalBB, span)

	builder.curBlock = greaterBB
	builder.emitAssign(LocalPlace(resLocal), enumRvalue(orderingTagGreater, nil, orderingType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = equalBB
	builder.emitAssign(LocalPlace(resLocal), enumRvalue(orderingTagEqual, nil, orderingType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = joinBB

	return PlaceOperand(LocalPlace(resLocal), orderingType)
}

func (builder *funcBuilder) lowerBuiltinTryFrom(src Operand, optType *sema.Type, span source.Span) Operand {
	dstType := builder.resolveType(optType.Enum.Variants[0].Fields[0].Type)
	srcKind := src.Type.IntKind
	dstKind := dstType.IntKind
	boolType := builder.unit.Program.Types.Bool()

	resLocal := builder.newTemp(optType, span)
	okBB := builder.newBlock()
	noneBB := builder.newBlock()
	joinBB := builder.newBlock()

	// Check bounds in wide 64-bit representation.
	inRange := builder.emitTryFromRangeCheck(src, srcKind, dstKind, boolType, span)
	builder.emitBranch(inRange, okBB, noneBB, span)

	builder.curBlock = okBB
	castLocal := builder.newTemp(dstType, span)
	builder.emitAssign(LocalPlace(castLocal), castRvalue(CastIntTrunc, src, dstType), span)
	castOp := PlaceOperand(LocalPlace(castLocal), dstType)
	builder.emitAssign(LocalPlace(resLocal), enumRvalue(0, []Operand{castOp}, optType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = noneBB
	builder.emitAssign(LocalPlace(resLocal), enumRvalue(1, nil, optType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = joinBB

	return PlaceOperand(LocalPlace(resLocal), optType)
}

func (builder *funcBuilder) emitTryFromRangeCheck(
	src Operand,
	srcKind, dstKind sema.IntKind,
	boolType *sema.Type,
	span source.Span,
) Operand {
	if sema.IsLosslessIntConversion(dstKind, srcKind) {
		return BoolOperand(true, boolType)
	}

	if srcKind.IsSigned() {
		return builder.emitSignedTryFromRangeCheck(src, dstKind, boolType, span)
	}

	return builder.emitUnsignedTryFromRangeCheck(src, dstKind, boolType, span)
}

func (builder *funcBuilder) emitSignedTryFromRangeCheck(
	src Operand,
	dstKind sema.IntKind,
	boolType *sema.Type,
	span source.Span,
) Operand {
	i64Type := builder.unit.Program.Types.Int(sema.Int64)
	wide := builder.newTemp(i64Type, span)
	builder.emitAssign(LocalPlace(wide), castRvalue(CastIntWiden, src, i64Type), span)
	wideOp := PlaceOperand(LocalPlace(wide), i64Type)

	if !dstKind.IsSigned() {
		geZeroOp := builder.emitBinaryTemp(ast.BinaryGe, wideOp, IntOperand(0, i64Type), boolType, span)
		if dstKind.BitWidth() >= maxIntBitWidth {
			return geZeroOp
		}

		maxVal := unsignedMaxBits(dstKind)

		return builder.emitAndCondition(geZeroOp, func() Operand {
			return builder.emitBinaryTemp(ast.BinaryLe, wideOp, IntOperand(maxVal, i64Type), boolType, span)
		}, span)
	}

	minVal := signedInt64ToBits(dstKind.MinSigned())
	maxVal := signedMaxBits(dstKind)
	geMinOp := builder.emitBinaryTemp(ast.BinaryGe, wideOp, IntOperand(minVal, i64Type), boolType, span)

	return builder.emitAndCondition(geMinOp, func() Operand {
		return builder.emitBinaryTemp(ast.BinaryLe, wideOp, IntOperand(maxVal, i64Type), boolType, span)
	}, span)
}

func (builder *funcBuilder) emitUnsignedTryFromRangeCheck(
	src Operand,
	dstKind sema.IntKind,
	boolType *sema.Type,
	span source.Span,
) Operand {
	u64Type := builder.unit.Program.Types.Int(sema.UInt64)
	wide := builder.newTemp(u64Type, span)
	builder.emitAssign(LocalPlace(wide), castRvalue(CastIntWiden, src, u64Type), span)
	wideOp := PlaceOperand(LocalPlace(wide), u64Type)

	maxAllowed := unsignedMaxBits(dstKind)
	if dstKind.IsSigned() {
		maxAllowed = signedMaxBits(dstKind)
	}

	return builder.emitBinaryTemp(ast.BinaryLe, wideOp, IntOperand(maxAllowed, u64Type), boolType, span)
}

func (builder *funcBuilder) emitAndCondition(first Operand, buildSecond func() Operand, span source.Span) Operand {
	boolType := builder.unit.Program.Types.Bool()
	resLocal := builder.newTemp(boolType, span)
	secondBB := builder.newBlock()
	falseBB := builder.newBlock()
	joinBB := builder.newBlock()

	builder.emitBranch(first, secondBB, falseBB, span)

	builder.curBlock = falseBB
	builder.emitAssign(LocalPlace(resLocal), useRvalue(BoolOperand(false, boolType), boolType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = secondBB
	second := buildSecond()
	builder.emitAssign(LocalPlace(resLocal), useRvalue(second, boolType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = joinBB

	return PlaceOperand(LocalPlace(resLocal), boolType)
}

func (builder *funcBuilder) lowerBuiltinSaturating(
	builtinID sema.BuiltinID,
	lhs, rhs Operand,
	intType *sema.Type,
	span source.Span,
) Operand {
	if !intType.IntKind.IsSigned() {
		return builder.lowerUnsignedSaturating(builtinID, lhs, rhs, intType, span)
	}

	return builder.lowerSignedSaturating(builtinID, lhs, rhs, intType, span)
}

func (builder *funcBuilder) lowerUnsignedSaturating(
	builtinID sema.BuiltinID,
	lhs, rhs Operand,
	intType *sema.Type,
	span source.Span,
) Operand {
	boolType := builder.unit.Program.Types.Bool()
	resLocal := builder.newTemp(intType, span)

	if builtinID == sema.BuiltinIntSaturatingAdd {
		maxVal := unsignedMaxBits(intType.IntKind)
		sumOp := builder.emitBinaryTemp(ast.BinaryAdd, lhs, rhs, intType, span)
		ovfOp := builder.emitBinaryTemp(ast.BinaryLt, sumOp, lhs, boolType, span)
		builder.emitSelectValue(resLocal, ovfOp, IntOperand(maxVal, intType), sumOp, intType, span)

		return PlaceOperand(LocalPlace(resLocal), intType)
	}

	underflowOp := builder.emitBinaryTemp(ast.BinaryLt, lhs, rhs, boolType, span)
	satBB := builder.newBlock()
	okBB := builder.newBlock()
	joinBB := builder.newBlock()
	builder.emitBranch(underflowOp, satBB, okBB, span)

	builder.curBlock = satBB
	builder.emitAssign(LocalPlace(resLocal), useRvalue(IntOperand(0, intType), intType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = okBB
	builder.emitAssign(LocalPlace(resLocal), binaryRvalue(ast.BinarySub, lhs, rhs, intType, false), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = joinBB

	return PlaceOperand(LocalPlace(resLocal), intType)
}

func (builder *funcBuilder) emitSelectValue(
	resLocal LocalID,
	condOp, trueOp, falseOp Operand,
	valType *sema.Type,
	span source.Span,
) {
	trueBB := builder.newBlock()
	falseBB := builder.newBlock()
	joinBB := builder.newBlock()
	builder.emitBranch(condOp, trueBB, falseBB, span)

	builder.curBlock = trueBB
	builder.emitAssign(LocalPlace(resLocal), useRvalue(trueOp, valType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = falseBB
	builder.emitAssign(LocalPlace(resLocal), useRvalue(falseOp, valType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = joinBB
}

func (builder *funcBuilder) lowerSignedSaturating(
	builtinID sema.BuiltinID,
	lhs, rhs Operand,
	intType *sema.Type,
	span source.Span,
) Operand {
	boolType := builder.unit.Program.Types.Bool()
	resLocal := builder.newTemp(intType, span)
	kind := intType.IntKind

	binOp, posCmp, negCmp := signedAddSubOps(builtinID == sema.BuiltinIntSaturatingSub)
	rawOp := builder.emitBinaryTemp(binOp, lhs, rhs, intType, span)

	ovfPos := builder.emitSignedOverflowHalf(rhs, rawOp, lhs, posCmp, ast.BinaryLt, intType, boolType, span)

	satMaxBB := builder.newBlock()
	checkMinBB := builder.newBlock()
	satMinBB := builder.newBlock()
	okBB := builder.newBlock()
	joinBB := builder.newBlock()

	builder.emitBranch(ovfPos, satMaxBB, checkMinBB, span)

	builder.curBlock = satMaxBB
	builder.emitAssign(LocalPlace(resLocal), useRvalue(IntOperand(signedMaxBits(kind), intType), intType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = checkMinBB
	ovfNeg := builder.emitSignedOverflowHalf(rhs, rawOp, lhs, negCmp, ast.BinaryGt, intType, boolType, span)
	builder.emitBranch(ovfNeg, satMinBB, okBB, span)

	builder.curBlock = satMinBB
	builder.emitAssign(LocalPlace(resLocal), useRvalue(IntOperand(signedMinBits(kind), intType), intType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = okBB
	builder.emitAssign(LocalPlace(resLocal), useRvalue(rawOp, intType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = joinBB

	return PlaceOperand(LocalPlace(resLocal), intType)
}

func signedAddSubOps(isSub bool) (ast.BinaryOp, ast.BinaryOp, ast.BinaryOp) {
	if isSub {
		return ast.BinarySub, ast.BinaryLt, ast.BinaryGt
	}

	return ast.BinaryAdd, ast.BinaryGt, ast.BinaryLt
}

func (builder *funcBuilder) emitSignedOverflowHalf(
	rhs, rawOp, lhs Operand,
	rhsCmp, rawCmp ast.BinaryOp,
	intType, boolType *sema.Type,
	span source.Span,
) Operand {
	rhsCond := builder.emitBinaryTemp(rhsCmp, rhs, IntOperand(0, intType), boolType, span)

	return builder.emitAndCondition(rhsCond, func() Operand {
		return builder.emitBinaryTemp(rawCmp, rawOp, lhs, boolType, span)
	}, span)
}

func (builder *funcBuilder) lowerBuiltinCheckedArith(
	builtinID sema.BuiltinID,
	lhs, rhs Operand,
	optType *sema.Type,
	span source.Span,
) Operand {
	intType := builder.resolveType(optType.Enum.Variants[0].Fields[0].Type)
	boolType := builder.unit.Program.Types.Bool()

	binOp := checkedArithBinOp(builtinID)
	rawOp := builder.emitBinaryTemp(binOp, lhs, rhs, intType, span)

	var overflowCond Operand
	if intType.IntKind.IsSigned() {
		overflowCond = builder.emitSignedCheckedOverflow(builtinID, lhs, rhs, rawOp, intType, boolType, span)
	} else {
		overflowCond = builder.emitUnsignedCheckedOverflow(builtinID, lhs, rhs, rawOp, intType, boolType, span)
	}

	resLocal := builder.newTemp(optType, span)
	noneBB := builder.newBlock()
	someBB := builder.newBlock()
	joinBB := builder.newBlock()
	builder.emitBranch(overflowCond, noneBB, someBB, span)

	builder.curBlock = noneBB
	builder.emitAssign(LocalPlace(resLocal), enumRvalue(1, nil, optType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = someBB
	builder.emitAssign(LocalPlace(resLocal), enumRvalue(0, []Operand{rawOp}, optType), span)
	builder.emitGoto(joinBB, span)

	builder.curBlock = joinBB

	return PlaceOperand(LocalPlace(resLocal), optType)
}

func checkedArithBinOp(builtinID sema.BuiltinID) ast.BinaryOp {
	if builtinID == sema.BuiltinIntCheckedSub {
		return ast.BinarySub
	}

	if builtinID == sema.BuiltinIntCheckedMul {
		return ast.BinaryMul
	}

	return ast.BinaryAdd
}

func (builder *funcBuilder) emitUnsignedCheckedOverflow(
	builtinID sema.BuiltinID,
	lhs, rhs, rawOp Operand,
	intType, boolType *sema.Type,
	span source.Span,
) Operand {
	if builtinID == sema.BuiltinIntCheckedAdd {
		return builder.emitBinaryTemp(ast.BinaryLt, rawOp, lhs, boolType, span)
	}

	if builtinID == sema.BuiltinIntCheckedSub {
		return builder.emitBinaryTemp(ast.BinaryLt, lhs, rhs, boolType, span)
	}

	// Unsigned checked_mul: overflow if rhs != 0 && (raw / rhs != lhs).
	nonZeroOp := builder.emitBinaryTemp(ast.BinaryNe, rhs, IntOperand(0, intType), boolType, span)

	return builder.emitAndCondition(nonZeroOp, func() Operand {
		quotOp := builder.emitBinaryTemp(ast.BinaryDiv, rawOp, rhs, intType, span)

		return builder.emitBinaryTemp(ast.BinaryNe, quotOp, lhs, boolType, span)
	}, span)
}

func (builder *funcBuilder) emitSignedCheckedOverflow(
	builtinID sema.BuiltinID,
	lhs, rhs, rawOp Operand,
	intType, boolType *sema.Type,
	span source.Span,
) Operand {
	if builtinID == sema.BuiltinIntCheckedAdd || builtinID == sema.BuiltinIntCheckedSub {
		_, posCmp, negCmp := signedAddSubOps(builtinID == sema.BuiltinIntCheckedSub)
		ovfPos := builder.emitSignedOverflowHalf(rhs, rawOp, lhs, posCmp, ast.BinaryLt, intType, boolType, span)
		ovfNeg := builder.emitSignedOverflowHalf(rhs, rawOp, lhs, negCmp, ast.BinaryGt, intType, boolType, span)

		return builder.emitBinaryTemp(ast.BinaryBitOr, ovfPos, ovfNeg, boolType, span)
	}

	return builder.emitSignedMulOverflow(lhs, rhs, rawOp, intType, boolType, span)
}

func (builder *funcBuilder) emitSignedMulOverflow(
	lhs, rhs, rawOp Operand,
	intType, boolType *sema.Type,
	span source.Span,
) Operand {
	// Signed checked_mul: overflow if rhs != 0 && ((lhs == MIN && rhs == -1) || raw / rhs != lhs).
	nonZeroOp := builder.emitBinaryTemp(ast.BinaryNe, rhs, IntOperand(0, intType), boolType, span)

	return builder.emitAndCondition(nonZeroOp, func() Operand {
		minBits := signedMinBits(intType.IntKind)
		isMinOp := builder.emitBinaryTemp(ast.BinaryEq, lhs, IntOperand(minBits, intType), boolType, span)
		isMinNegOne := builder.emitAndCondition(isMinOp, func() Operand {
			return builder.emitBinaryTemp(ast.BinaryEq, rhs, IntOperand(^uint64(0), intType), boolType, span)
		}, span)

		divCheckBB := builder.newBlock()
		trueBB := builder.newBlock()
		joinMulBB := builder.newBlock()
		mulOvf := builder.newTemp(boolType, span)
		builder.emitBranch(isMinNegOne, trueBB, divCheckBB, span)

		builder.curBlock = trueBB
		builder.emitAssign(LocalPlace(mulOvf), useRvalue(BoolOperand(true, boolType), boolType), span)
		builder.emitGoto(joinMulBB, span)

		builder.curBlock = divCheckBB
		quotOp := builder.emitBinaryTemp(ast.BinaryDiv, rawOp, rhs, intType, span)
		neqOp := builder.emitBinaryTemp(ast.BinaryNe, quotOp, lhs, boolType, span)
		builder.emitAssign(LocalPlace(mulOvf), useRvalue(neqOp, boolType), span)
		builder.emitGoto(joinMulBB, span)

		builder.curBlock = joinMulBB

		return PlaceOperand(LocalPlace(mulOvf), boolType)
	}, span)
}
