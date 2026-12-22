package sema

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

func (state *analyzer) checkZeroInitAllowed(sym *Symbol, span source.Span) {
	if sym == nil || sym.Type == nil || sym.Type.IsInvalid() {
		return
	}

	if !state.types.CanZeroInit(sym.Type) {
		state.reportError(
			diagCodeMissingInitializer,
			fmt.Sprintf("variable `%s` of type `%s` requires an explicit initializer", sym.Name, sym.Type.String()),
			"type cannot be zero-initialized",
			"provide an explicit `= <expr>` initializer",
			span,
		)
	}
}

func (state *analyzer) checkDeferStmt(stmt *ast.DeferStmt) {
	if stmt.IsErr {
		state.checkErrDeferFallible(stmt.Span())
	}

	if stmt.Body == nil {
		return
	}

	prevBase := state.deferLoopBase
	state.deferDepth++
	state.deferLoopBase = state.loopDepth

	state.checkStmt(stmt.Body)

	state.deferDepth--
	state.deferLoopBase = prevBase
}

func (state *analyzer) checkErrDeferFallible(span source.Span) {
	retType := state.currentFuncReturnType()
	if retType == nil || retType.IsInvalid() || isStdResultType(retType) || isStdOptionType(retType) {
		return
	}

	state.reportErrorWithSecondary(
		diagCodeInvalidReturn,
		fmt.Sprintf("`errdefer` is only allowed in functions returning `Result` or `Option`, found `%s`", retType.String()),
		"enclosing function is not fallible",
		"use `defer` instead, or change the function return type to `Result<T, E>` or `Option<T>`",
		span,
		state.currentFuncReturnSpan(),
		fmt.Sprintf("function returns `%s` here", retType.String()),
	)
}

func (state *analyzer) checkForInStmt(stmt *ast.ForInStmt) {
	elemType := state.resolveForInElemType(stmt)
	state.currentMod.Info.ForInElemTypes[stmt] = elemType

	loopScope := NewScope(state.currentScope)
	prevScope := state.currentScope
	state.currentScope = loopScope

	if stmt.Binding.IsValid() {
		kind := SymConst
		if stmt.Mutable {
			kind = SymVar
		}

		bindSym := newBaseSymbol(state.alloc.nextID(), kind, stmt.Binding.Name, state.currentMod.ID, stmt.Binding.Span)
		bindSym.Mutable = stmt.Mutable
		bindSym.Type = elemType
		bindSym.Decl = stmt
		_, _ = loopScope.Define(bindSym)
		state.currentMod.Info.Defs[stmt] = bindSym
	}

	labelName := ""
	hasLabel := stmt.Label != nil && stmt.Label.IsValid()

	if hasLabel {
		labelName = stmt.Label.Name
		state.loopLabels = append(state.loopLabels, labelName)
	}

	state.pushBreakTarget(labelName, false, false, nil)

	state.loopDepth++
	state.checkBlock(stmt.Body)

	state.loopDepth--
	state.popBreakTarget()

	if hasLabel {
		state.loopLabels = state.loopLabels[:len(state.loopLabels)-1]
	}

	if state.strictUnused {
		state.checkUnusedLocals(loopScope)
	}

	state.currentScope = prevScope
}

func (state *analyzer) resolveForInElemType(stmt *ast.ForInStmt) *Type {
	iterType := state.checkExpr(stmt.Iter)
	iterType = state.rejectNonValueType(iterType, stmt.Iter.Span())

	switch {
	case iterType.IsInvalid():
		return state.types.Invalid()
	case iterType.IsSlice():
		return iterType.SliceElem
	case iterType.IsArray():
		return iterType.ArrayElem
	default:
		if nextElem, ok := state.resolveIteratorNextElem(stmt, iterType); ok {
			return nextElem
		}

		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("cannot iterate over value of type `%s` in `for-in` loop", iterType.String()),
			"expected slice, array, or iterator",
			"",
			stmt.Iter.Span(),
		)

		return state.types.Invalid()
	}
}

func (state *analyzer) resolveIteratorNextElem(stmt *ast.ForInStmt, iterType *Type) (*Type, bool) {
	sym, impl, bindings := state.program.LookupInherentMethod(iterType, "next")
	if sym == nil {
		sym, impl, bindings = state.lookupTraitNextMethod(iterType)
	}

	if !state.isValidIteratorNextMethod(sym, impl, iterType, bindings) {
		return nil, false
	}

	retType := state.types.Substitute(sym.Type.Func.Return, bindings)

	elemType, ok := extractOptionElemType(retType)
	if !ok {
		return nil, false
	}

	if stmt != nil {
		state.recordForInNextCall(stmt, sym, impl, iterType, retType, bindings)
	}

	return elemType, true
}

func (state *analyzer) isValidIteratorNextMethod(
	sym *Symbol,
	impl *ImplInfo,
	iterType *Type,
	bindings map[*Type]*Type,
) bool {
	if sym == nil || sym.Type == nil || sym.Type.Func == nil {
		return false
	}

	fnType := sym.Type.Func
	if len(fnType.Params) != 1 {
		return false
	}

	implTPCount := 0
	if impl != nil {
		implTPCount = len(impl.TypeParams)
	}

	if len(fnType.TypeParams) != implTPCount {
		return false
	}

	recvType := state.types.Substitute(fnType.Params[0].Type, bindings)
	if state.types.Identical(recvType, iterType) {
		return true
	}

	return recvType.IsSinglePointer() && state.types.Identical(recvType.PtrElem, iterType)
}

func extractOptionElemType(retType *Type) (*Type, bool) {
	if !isStdOptionType(retType) {
		return nil, false
	}

	return retType.Enum.TypeArgs[0], true
}

func (state *analyzer) recordForInNextCall(
	stmt *ast.ForInStmt,
	sym *Symbol,
	impl *ImplInfo,
	iterType, retType *Type,
	bindings map[*Type]*Type,
) {
	callInfo := newBaseCallInfo(CallFunc, retType)
	callInfo.Target = sym
	callInfo.TargetType = iterType

	if impl != nil && len(impl.TypeParams) > 0 {
		implArgs := make([]*Type, len(impl.TypeParams))

		for idx, typeParam := range impl.TypeParams {
			if bound, ok := bindings[typeParam]; ok {
				implArgs[idx] = bound
			} else {
				implArgs[idx] = typeParam
			}
		}

		callInfo.ImplTypeArgs = implArgs
	}

	state.currentMod.Info.ForInIterNext[stmt] = callInfo
}

func (state *analyzer) lookupTraitNextMethod(iterType *Type) (*Symbol, *ImplInfo, map[*Type]*Type) {
	state.program.syncImplIndex()

	for _, impl := range state.program.traitMethodIndex["next"] {
		mSym, ok := impl.Methods["next"]
		if !ok {
			continue
		}

		bindings, matched := state.program.matchImplTargetAndArgs(impl, nil, iterType)
		if !matched {
			continue
		}

		if !state.program.implBoundsSatisfied(impl, bindings, 1) {
			continue
		}

		return mSym, impl, bindings
	}

	return nil, nil, nil
}

func (state *analyzer) checkLoopLabelRef(label *ast.Ident) {
	if label == nil || !label.IsValid() {
		return
	}

	if !slices.Contains(state.loopLabels, label.Name) {
		state.reportError(
			diagCodeInvalidLabel,
			fmt.Sprintf("unknown loop label `%s`", label.Name),
			"no enclosing loop with this label",
			"",
			label.Span,
		)
	}
}

func (state *analyzer) pushBreakTarget(label string, isBlock, isValue bool, expected *Type) *breakTarget {
	target := &breakTarget{
		label:      label,
		isBlock:    isBlock,
		isValue:    isValue,
		deferDepth: state.deferDepth,
		expected:   expected,
		resultType: expected,
		hasBreak:   false,
	}
	state.breakTargets = append(state.breakTargets, target)

	return target
}

func (state *analyzer) popBreakTarget() {
	if len(state.breakTargets) > 0 {
		state.breakTargets = state.breakTargets[:len(state.breakTargets)-1]
	}
}

func (state *analyzer) findBreakTargetByLabel(name string) *breakTarget {
	for _, target := range slices.Backward(state.breakTargets) {
		if target.label == name {
			return target
		}
	}

	return nil
}

func (state *analyzer) findInnermostLoopBreakTarget() *breakTarget {
	for _, target := range slices.Backward(state.breakTargets) {
		if !target.isBlock {
			return target
		}
	}

	return nil
}

func (state *analyzer) checkBreakStmt(stmt *ast.BreakStmt) {
	target, valType, hasValue, ok := state.resolveBreakTargetAndIdentValue(stmt)
	if !ok {
		return
	}

	if target.isBlock {
		if target.deferDepth < state.deferDepth {
			state.reportError(
				diagCodeInvalidReturn,
				"`break` cannot transfer control out of `defer` or `errdefer`",
				"non-local control flow inside defer",
				"",
				stmt.Span(),
			)
		}
	} else {
		state.checkDeferLoopEscape("break", stmt.Label, stmt.Span())
	}

	if stmt.Value != nil {
		valType = state.checkExprWithExpected(stmt.Value, target.expected)
		valType = state.rejectNonValueType(valType, stmt.Value.Span())
		hasValue = true
	}

	state.mergeBreakTargetValue(target, valType, hasValue, stmt.Span())
}

func (state *analyzer) resolveBreakTargetAndIdentValue(stmt *ast.BreakStmt) (*breakTarget, *Type, bool, bool) {
	if stmt.Label == nil || !stmt.Label.IsValid() {
		target := state.findInnermostLoopBreakTarget()
		if target == nil {
			state.reportError(diagCodeInvalidLabel, "`break` has no enclosing loop target", "no enclosing loop", "", stmt.Span())

			return nil, nil, false, false
		}

		return target, nil, false, true
	}

	if target := state.findBreakTargetByLabel(stmt.Label.Name); target != nil {
		return target, nil, false, true
	}

	if !stmt.ExplicitLabel && stmt.Value == nil {
		if sym, found := state.currentScope.Lookup(stmt.Label.Name); found {
			target := state.findInnermostLoopBreakTarget()
			if target != nil {
				state.currentMod.Info.BreakValueSyms[stmt] = sym

				return target, state.symbolExprType(sym), true, true
			}
		}
	}

	state.reportError(
		diagCodeInvalidLabel,
		fmt.Sprintf("unknown break label `%s`", stmt.Label.Name),
		"no enclosing loop or labeled block with this label",
		"",
		stmt.Label.Span,
	)

	return nil, nil, false, false
}

func (state *analyzer) mergeBreakTargetValue(target *breakTarget, valType *Type, hasValue bool, span source.Span) {
	target.hasBreak = true

	if !hasValue {
		if target.isValue && target.resultType != nil && !target.resultType.IsVoid() && !target.resultType.IsInvalid() {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("`break` requires a value of type `%s`", target.resultType.String()),
				"missing break value",
				"",
				span,
			)
		}

		return
	}

	if !target.isValue {
		state.reportError(
			diagCodeTypeMismatch,
			"`break` with a value is only allowed inside a loop expression or labeled block expression",
			"unexpected break value",
			"",
			span,
		)

		return
	}

	target.resultType = state.mergeBranchTypes(target.resultType, valType, span)
}

func (state *analyzer) checkWhileLetStmt(stmt *ast.WhileLetStmt) {
	targetType := state.checkExpr(stmt.Target)
	targetType = state.rejectNonValueType(targetType, stmt.Target.Span())

	loopScope := NewScope(state.currentScope)
	state.checkPattern(stmt.Pattern, targetType, loopScope)

	labelName := ""
	hasLabel := stmt.Label != nil && stmt.Label.IsValid()

	if hasLabel {
		labelName = stmt.Label.Name
		state.loopLabels = append(state.loopLabels, labelName)
	}

	state.pushBreakTarget(labelName, false, false, nil)

	state.loopDepth++

	if stmt.Body != nil {
		state.checkBlockStatements(stmt.Body, loopScope)
	}

	state.loopDepth--
	state.popBreakTarget()

	if state.strictUnused {
		state.checkUnusedLocals(loopScope)
	}

	if hasLabel {
		state.loopLabels = state.loopLabels[:len(state.loopLabels)-1]
	}
}

func (state *analyzer) checkIfExpr(expr *ast.IfExpr, expected *Type) *Type {
	thenType := state.checkIfExprThenBranch(expr, expected)

	if expr.Else == nil {
		return state.types.Void()
	}

	elseExpected := expected
	if elseExpected == nil && !thenType.IsNever() && !thenType.IsInvalid() {
		elseExpected = thenType
	}

	elseType := state.checkExprWithExpected(expr.Else, elseExpected)

	if expected != nil && !expected.IsInvalid() &&
		state.checkAssignableExpr(expected, thenType, expr.Then) &&
		state.checkAssignableExpr(expected, elseType, expr.Else) {
		return expected
	}

	return state.mergeBranchTypes(thenType, elseType, expr.Span())
}

func (state *analyzer) checkIfExprThenBranch(expr *ast.IfExpr, expected *Type) *Type {
	if expr.Pattern != nil {
		targetType := state.checkExpr(expr.Cond)
		targetType = state.rejectNonValueType(targetType, expr.Cond.Span())

		thenScope := NewScope(state.currentScope)
		prevScope := state.currentScope
		state.currentScope = thenScope
		state.checkPattern(expr.Pattern, targetType, thenScope)
		thenType := state.checkExprWithExpected(expr.Then, expected)

		if state.strictUnused {
			state.checkUnusedLocals(thenScope)
		}

		state.currentScope = prevScope

		return thenType
	}

	condType := state.checkExpr(expr.Cond)
	if !condType.IsInvalid() && !condType.IsBool() {
		state.reportError(
			diagCodeNonBoolCondition,
			fmt.Sprintf("`if` condition must have type `Bool`, found `%s`", condType.String()),
			"expected `Bool`",
			"",
			expr.Cond.Span(),
		)
	}

	return state.checkExprWithExpected(expr.Then, expected)
}

func (state *analyzer) checkLabeledBlockExpr(expr *ast.LabeledBlockExpr, expected *Type) *Type {
	var target *breakTarget

	if expr.Label != nil && expr.Label.IsValid() {
		target = state.pushBreakTarget(expr.Label.Name, true, true, expected)
	}

	blockScope := NewScope(state.currentScope)
	prevScope := state.currentScope
	state.currentScope = blockScope

	if expr.Body != nil {
		for _, s := range expr.Body.Stmts {
			state.checkStmt(s)
		}
	}

	var tailType *Type
	if expr.TailExpr != nil {
		tailType = state.checkExprWithExpected(expr.TailExpr, expected)
	}

	if state.strictUnused {
		state.checkUnusedLocals(blockScope)
	}

	state.currentScope = prevScope

	if target != nil {
		state.popBreakTarget()
	}

	return state.resolveBlockExprResult(expr, target, tailType)
}

func (state *analyzer) resolveBlockExprResult(
	expr *ast.LabeledBlockExpr,
	target *breakTarget,
	tailType *Type,
) *Type {
	if target != nil && target.hasBreak {
		if tailType != nil {
			return state.mergeBranchTypes(target.resultType, tailType, expr.TailExpr.Span())
		}

		if target.resultType != nil {
			return target.resultType
		}

		return state.types.Void()
	}

	if tailType != nil {
		return tailType
	}

	if expr.Body != nil {
		selfLabel := ""
		if expr.Label != nil && expr.Label.IsValid() {
			selfLabel = expr.Label.Name
		}

		if state.blockDefinitelyDiverges(expr.Body, selfLabel) {
			return state.types.Never()
		}
	}

	return state.types.Void()
}

func (state *analyzer) blockDefinitelyDiverges(block *ast.BlockStmt, selfLabel string) bool {
	if block == nil {
		return false
	}

	for _, stmt := range block.Stmts {
		if state.stmtDefinitelyDiverges(stmt, selfLabel) {
			return true
		}
	}

	return false
}

func breakExitsEnclosing(stmt *ast.BreakStmt, selfLabel string) bool {
	return selfLabel == "" || stmt.Label == nil || !stmt.Label.IsValid() || stmt.Label.Name != selfLabel
}

func (state *analyzer) ifDefinitelyDiverges(stmt *ast.IfStmt, selfLabel string) bool {
	return stmt.Else != nil &&
		state.blockDefinitelyDiverges(stmt.Then, selfLabel) &&
		state.stmtDefinitelyDiverges(stmt.Else, selfLabel)
}

func (state *analyzer) stmtDefinitelyDiverges(stmt ast.Stmt, selfLabel string) bool {
	if state.definitelyReturns(stmt) {
		return true
	}

	switch typed := stmt.(type) {
	case *ast.ContinueStmt:
		return true
	case *ast.BreakStmt:
		return breakExitsEnclosing(typed, selfLabel)
	case *ast.BlockStmt:
		return state.blockDefinitelyDiverges(typed, selfLabel)
	case *ast.IfStmt:
		return state.ifDefinitelyDiverges(typed, selfLabel)
	case *ast.SwitchStmt:
		return state.switchDefinitelyDiverges(typed, selfLabel)
	default:
		return false
	}
}

func (state *analyzer) switchDefinitelyDiverges(stmt *ast.SwitchStmt, selfLabel string) bool {
	if len(stmt.Cases) == 0 {
		return false
	}

	for _, arm := range stmt.Cases {
		if !slices.ContainsFunc(arm.Stmts, func(s ast.Stmt) bool {
			return state.stmtDefinitelyDiverges(s, selfLabel)
		}) {
			return false
		}
	}

	return true
}

func (state *analyzer) checkIsExpr(expr *ast.IsExpr) *Type {
	targetType := state.checkExpr(expr.Target)
	targetType = state.rejectNonValueType(targetType, expr.Target.Span())

	patScope := NewScope(state.currentScope)
	prevScope := state.currentScope
	state.currentScope = patScope
	state.checkPattern(expr.Pattern, targetType, patScope)

	if expr.Guard != nil {
		guardType := state.checkExpr(expr.Guard)
		if !guardType.IsInvalid() && !guardType.IsBool() {
			state.reportError(
				diagCodeNonBoolCondition,
				fmt.Sprintf("pattern guard must have type `Bool`, found `%s`", guardType.String()),
				"expected `Bool`",
				"",
				expr.Guard.Span(),
			)
		}
	}

	state.currentScope = prevScope

	return state.types.Bool()
}

func (state *analyzer) checkLoopExpr(expr *ast.LoopExpr, expected *Type) *Type {
	if expr.Loop == nil {
		return state.types.Invalid()
	}

	stmt := expr.Loop
	loopScope := NewScope(state.currentScope)
	prevScope := state.currentScope
	state.currentScope = loopScope

	state.checkForHeaderClauses(stmt)
	target := state.checkValueLoopBody(stmt, expected)

	if state.strictUnused {
		state.checkUnusedLocals(loopScope)
	}

	state.currentScope = prevScope

	return state.resolveLoopExprResult(stmt, target)
}

func (state *analyzer) checkForHeaderClauses(stmt *ast.ForStmt) {
	if stmt.Init != nil {
		state.checkStmt(stmt.Init)
	}

	if stmt.Cond != nil {
		condType := state.checkExpr(stmt.Cond)
		if !condType.IsInvalid() && !condType.IsBool() {
			state.reportError(
				diagCodeNonBoolCondition,
				fmt.Sprintf("`for` condition must have type `Bool`, found `%s`", condType.String()),
				"expected `Bool`",
				"",
				stmt.Cond.Span(),
			)
		}
	}

	if stmt.Post != nil {
		state.checkStmt(stmt.Post)
	}
}

func (state *analyzer) checkValueLoopBody(stmt *ast.ForStmt, expected *Type) *breakTarget {
	labelName := ""
	hasLabel := stmt.Label != nil && stmt.Label.IsValid()

	if hasLabel {
		labelName = stmt.Label.Name
		state.loopLabels = append(state.loopLabels, labelName)
	}

	target := state.pushBreakTarget(labelName, false, true, expected)

	state.loopDepth++
	state.checkBlock(stmt.Body)

	state.loopDepth--
	state.popBreakTarget()

	if hasLabel {
		state.loopLabels = state.loopLabels[:len(state.loopLabels)-1]
	}

	return target
}

func (state *analyzer) resolveLoopExprResult(stmt *ast.ForStmt, target *breakTarget) *Type {
	if target.hasBreak && target.resultType != nil {
		return target.resultType
	}

	if (stmt.Cond == nil || isConstBoolTrue(stmt.Cond)) && !target.hasBreak {
		return state.types.Never()
	}

	return state.types.Void()
}

func (state *analyzer) mergeBranchTypes(first, second *Type, span source.Span) *Type {
	if first == nil || first.IsNever() {
		if second == nil {
			return state.types.Never()
		}

		return second
	}

	if second == nil || second.IsNever() {
		return first
	}

	if first.IsInvalid() {
		return second
	}

	if second.IsInvalid() || state.types.Assignable(first, second) {
		return first
	}

	if state.types.Assignable(second, first) {
		return second
	}

	state.reportError(
		diagCodeTypeMismatch,
		fmt.Sprintf("mismatched branch types: expected `%s`, found `%s`", first.String(), second.String()),
		fmt.Sprintf("expected `%s`, found `%s`", first.String(), second.String()),
		"",
		span,
	)

	return first
}

func (state *analyzer) checkSwitchStmt(stmt *ast.SwitchStmt) {
	targetType := state.checkExpr(stmt.Target)
	targetType = state.rejectNonValueType(targetType, stmt.Target.Span())

	for _, arm := range stmt.Cases {
		armScope := NewScope(state.currentScope)
		prevScope := state.currentScope
		state.currentScope = armScope

		state.checkSwitchArmHeader(arm, targetType, armScope)

		for _, s := range arm.Stmts {
			state.checkStmt(s)
		}

		if state.strictUnused {
			state.checkUnusedLocals(armScope)
		}

		state.currentScope = prevScope
	}

	state.checkSwitchExhaustiveness(targetType, stmt.Cases, stmt.Span())
}

func (state *analyzer) checkSwitchExpr(expr *ast.SwitchExpr, expected *Type) *Type {
	targetType := state.checkExpr(expr.Target)
	targetType = state.rejectNonValueType(targetType, expr.Target.Span())

	resultType := expected
	firstArmSpan := zeroSpan()

	for _, arm := range expr.Cases {
		armScope := NewScope(state.currentScope)
		prevScope := state.currentScope
		state.currentScope = armScope

		state.checkSwitchArmHeader(arm, targetType, armScope)

		if arm.Value != nil {
			hadResult := resultType != nil

			resultType = state.mergeSwitchArmValue(arm.Value, resultType, firstArmSpan)
			if !hadResult && resultType != nil && !resultType.IsNever() && !resultType.IsInvalid() {
				firstArmSpan = arm.Value.Span()
			}
		}

		if state.strictUnused {
			state.checkUnusedLocals(armScope)
		}

		state.currentScope = prevScope
	}

	state.checkSwitchExhaustiveness(targetType, expr.Cases, expr.Span())

	if resultType == nil {
		return state.types.Invalid()
	}

	return resultType
}

func (state *analyzer) checkSwitchArmHeader(arm *ast.SwitchCase, targetType *Type, armScope *Scope) {
	if arm.IsDefault {
		return
	}

	if len(arm.Patterns) <= 1 {
		for _, pat := range arm.Patterns {
			state.checkPattern(pat, targetType, armScope)
		}
	} else {
		state.checkOrPatterns(arm.Patterns, targetType, armScope)
	}

	if arm.Guard != nil {
		guardType := state.checkExpr(arm.Guard)
		if !guardType.IsInvalid() && !guardType.IsBool() {
			state.reportError(
				diagCodeNonBoolCondition,
				fmt.Sprintf("switch guard must have type `Bool`, found `%s`", guardType.String()),
				"expected `Bool`",
				"",
				arm.Guard.Span(),
			)
		}
	}
}

func (state *analyzer) checkOrPatterns(patterns []*ast.Pattern, targetType *Type, armScope *Scope) {
	// Check first pattern in armScope to establish canonical binding symbols and types.
	firstScope := NewScope(armScope.parent)
	state.checkPattern(patterns[0], targetType, firstScope)

	canonical := make(map[string]*Symbol, len(firstScope.symbols))
	for name, sym := range firstScope.symbols {
		canonical[name] = sym
		_, _ = armScope.Define(sym)
	}

	for _, pat := range patterns[1:] {
		branchScope := NewScope(armScope.parent)
		state.checkPattern(pat, targetType, branchScope)
		state.verifyOrPatternBindings(pat, canonical, branchScope)
		state.rebindOrPatternSymbols(pat, canonical)
	}
}

func (state *analyzer) verifyOrPatternBindings(
	pat *ast.Pattern,
	canonical map[string]*Symbol,
	branchScope *Scope,
) {
	for name, wantSym := range canonical {
		gotSym, ok := branchScope.symbols[name]
		if !ok {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("variable `%s` is not bound in all OR-pattern alternatives", name),
				"missing binding in pattern alternative",
				"",
				pat.Span(),
			)

			continue
		}

		if !wantSym.Type.IsInvalid() && !gotSym.Type.IsInvalid() && !state.types.Identical(wantSym.Type, gotSym.Type) {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf(
					"binding `%s` has type `%s` in this alternative, expected `%s`",
					name, gotSym.Type.String(), wantSym.Type.String(),
				),
				"mismatched binding type in OR-pattern",
				"",
				gotSym.Span,
			)
		}
	}

	for name, extraSym := range branchScope.symbols {
		if _, ok := canonical[name]; !ok {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("variable `%s` is not bound in all OR-pattern alternatives", name),
				"extra binding in pattern alternative",
				"",
				extraSym.Span,
			)
		}
	}
}

func (state *analyzer) rebindOrPatternSymbols(pat *ast.Pattern, canonical map[string]*Symbol) {
	if pat == nil {
		return
	}

	if pat.Kind == ast.PatternIdent {
		if sym, ok := canonical[pat.Name.Name]; ok {
			state.currentMod.Info.PatternBindings[pat] = sym
		}

		return
	}

	for _, arg := range pat.VariantArgs {
		if arg != nil {
			state.rebindOrPatternSymbols(arg.Pattern, canonical)
		}
	}

	for _, elem := range pat.SlicePrefix {
		state.rebindOrPatternSymbols(elem, canonical)
	}

	for _, elem := range pat.SliceSuffix {
		state.rebindOrPatternSymbols(elem, canonical)
	}

	for _, elem := range pat.TupleElems {
		state.rebindOrPatternSymbols(elem, canonical)
	}
}

func (state *analyzer) mergeSwitchArmValue(armValue ast.Expr, resultType *Type, firstArmSpan source.Span) *Type {
	armType := state.checkExprWithExpected(armValue, resultType)
	if !armType.IsNever() {
		armType = state.rejectNonValueType(armType, armValue.Span())
	}

	if armType.IsNever() {
		if resultType == nil {
			return armType
		}

		return resultType
	}

	if resultType == nil || resultType.IsInvalid() || resultType.IsNever() {
		return armType
	}

	if armType.IsInvalid() || state.checkAssignableExpr(resultType, armType, armValue) {
		return resultType
	}

	if state.types.Assignable(armType, resultType) {
		return armType
	}

	state.reportErrorWithSecondary(
		diagCodeTypeMismatch,
		fmt.Sprintf("mismatched `switch` arm type: expected `%s`, found `%s`", resultType.String(), armType.String()),
		fmt.Sprintf("expected `%s`, found `%s`", resultType.String(), armType.String()),
		"",
		armValue.Span(),
		firstArmSpan,
		fmt.Sprintf("previous arm has type `%s` here", resultType.String()),
	)

	return resultType
}

func (state *analyzer) checkPattern(pat *ast.Pattern, targetType *Type, armScope *Scope) {
	if pat == nil || targetType.IsInvalid() {
		return
	}

	switch pat.Kind {
	case ast.PatternWildcard, ast.PatternInvalid:
		return
	case ast.PatternIdent:
		state.definePatternIdent(pat, targetType, armScope)
	case ast.PatternLiteral:
		state.checkLiteralPattern(pat, targetType)
	case ast.PatternRange:
		state.checkRangePattern(pat, targetType)
	case ast.PatternVariant:
		state.checkVariantPattern(pat, targetType, armScope)
	case ast.PatternSlice:
		state.checkSlicePattern(pat, targetType, armScope)
	case ast.PatternTuple:
		state.checkTuplePattern(pat, targetType, armScope)
	}
}

func (state *analyzer) definePatternIdent(pat *ast.Pattern, targetType *Type, armScope *Scope) {
	bindSym := newBaseSymbol(state.alloc.nextID(), SymConst, pat.Name.Name, state.currentMod.ID, pat.Name.Span)
	bindSym.Type = targetType
	bindSym.Decl = pat

	if prev, inserted := armScope.Define(bindSym); !inserted {
		state.reportDuplicate(pat.Name.Name, pat.Name.Span, prev.Span)

		return
	}

	state.currentMod.Info.PatternBindings[pat] = bindSym
}

func (state *analyzer) checkTuplePattern(pat *ast.Pattern, targetType *Type, armScope *Scope) {
	if !targetType.IsTuple() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("tuple pattern cannot match non-tuple type `%s`", targetType.String()),
			"expected tuple type",
			"",
			pat.Span(),
		)

		return
	}

	if len(pat.TupleElems) != len(targetType.Struct.Fields) {
		state.reportError(
			diagCodeWrongArgCount,
			fmt.Sprintf("tuple has %d element(s), pattern binds %d", len(targetType.Struct.Fields), len(pat.TupleElems)),
			"mismatched tuple pattern length",
			"",
			pat.Span(),
		)

		return
	}

	for idx, elemPat := range pat.TupleElems {
		state.checkPattern(elemPat, targetType.Struct.Fields[idx].Type, armScope)
	}
}

func (state *analyzer) checkLiteralPattern(pat *ast.Pattern, targetType *Type) {
	litType := state.checkExpr(pat.Literal)
	if !litType.IsInvalid() && !state.types.Identical(targetType, litType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("pattern type `%s` does not match switch target type `%s`", litType.String(), targetType.String()),
			fmt.Sprintf("expected `%s`", targetType.String()),
			"",
			pat.Span(),
		)
	}
}

func (state *analyzer) checkRangePattern(pat *ast.Pattern, targetType *Type) {
	startType := state.checkExpr(pat.Literal)
	endType := state.checkExpr(pat.RangeEnd)

	if !targetType.IsInvalid() && !targetType.IsInt() && !targetType.IsFloat() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("range patterns require an ordered numeric type, found `%s`", targetType.String()),
			"type does not support range patterns",
			"",
			pat.Span(),
		)

		return
	}

	if !startType.IsInvalid() && !state.types.Identical(targetType, startType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("range pattern start `%s` does not match `%s`", startType.String(), targetType.String()),
			"mismatched range type",
			"",
			pat.Literal.Span(),
		)
	}

	if !endType.IsInvalid() && !state.types.Identical(targetType, endType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("range pattern end `%s` does not match `%s`", endType.String(), targetType.String()),
			"mismatched range type",
			"",
			pat.RangeEnd.Span(),
		)
	}

	state.checkRangePatternOrder(pat)
}

func (state *analyzer) checkRangePatternOrder(pat *ast.Pattern) {
	startVal, startOK := state.evalComptimeExpr(state.currentMod, pat.Literal, nil, 0)

	endVal, endOK := state.evalComptimeExpr(state.currentMod, pat.RangeEnd, nil, 0)
	if !startOK || !endOK {
		return
	}

	if !isRangeInverted(startVal, endVal, pat.RangeExclusive) {
		return
	}

	msg := "range pattern lower bound must be less than or equal to upper bound"
	if pat.RangeExclusive {
		msg = "exclusive range pattern lower bound must be strictly less than upper bound"
	}

	state.reportError(
		diagCodeInvalidOperator,
		msg,
		"empty or inverted range pattern",
		"",
		pat.Span(),
	)
}

func isRangeInverted(startVal, endVal comptimeVal, exclusive bool) bool {
	if startVal.kind != endVal.kind {
		return false
	}

	switch startVal.kind {
	case ctInt:
		return isOrderedInverted(startVal.intVal, endVal.intVal, exclusive)
	case ctUint:
		return isOrderedInverted(startVal.uintVal, endVal.uintVal, exclusive)
	case ctFloat:
		return isOrderedInverted(startVal.floatVal, endVal.floatVal, exclusive)
	case ctInvalid, ctBool, ctBytes, ctEnumVariant, ctArray, ctStruct:
		return false
	}

	return false
}

func isOrderedInverted[T cmp.Ordered](start, end T, exclusive bool) bool {
	if exclusive {
		return start >= end
	}

	return start > end
}

func (state *analyzer) checkVariantPattern(pat *ast.Pattern, targetType *Type, armScope *Scope) {
	if targetType.Kind == TypeStruct && targetType.Struct != nil {
		state.checkStructPattern(pat, targetType.Struct, armScope)

		return
	}

	if !targetType.IsEnum() || targetType.Enum == nil {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("pattern `%s` cannot match type `%s`", pat.Path.String(), targetType.String()),
			"expected an enum or struct type",
			"",
			pat.Span(),
		)

		return
	}

	segs := pat.Path.Segments
	enumInfo := targetType.Enum

	if !pat.IsLeadingDot {
		if len(segs) < qualifiedTypeSegments {
			state.reportError(
				diagCodeUndefinedSymbol,
				fmt.Sprintf("enum variant pattern `%s` must be qualified as `EnumName.Variant`", pat.Path.String()),
				"expected `EnumName.Variant`",
				"",
				pat.Path.Span,
			)

			return
		}

		if !state.verifyVariantPatternEnumPrefix(pat, targetType, enumInfo) {
			return
		}
	}

	variantName := segs[len(segs)-1].Name

	variant, found := enumInfo.Variant(variantName)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("enum `%s` has no variant `%s`", enumInfo.Name, variantName),
			"unknown variant",
			"",
			segs[len(segs)-1].Span,
		)

		return
	}

	state.currentMod.Info.PatternEnums[pat] = variant
	state.checkVariantPatternArgs(enumInfo, variant, pat, armScope)
}

func (state *analyzer) checkStructPattern(pat *ast.Pattern, structInfo *StructInfo, armScope *Scope) {
	structSym := state.lookupNamedTypeSymbol(pat.Path, state.currentScope)
	if structSym == nil {
		return
	}

	if structSym.Type == nil || structSym.Type.Kind != TypeStruct || structSym.Type.Struct == nil ||
		structSym.Type.Struct.Origin != structInfo.Origin {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("struct pattern `%s` does not match struct `%s`", pat.Path.String(), structInfo.Name),
			"mismatched struct type",
			"",
			pat.Path.Span,
		)

		return
	}

	seen := make(map[string]bool, len(pat.VariantArgs))

	for _, arg := range pat.VariantArgs {
		state.checkStructPatternField(arg, structInfo, seen, armScope)
	}

	if !pat.HasRest && len(seen) != len(structInfo.Fields) {
		state.reportError(
			diagCodeWrongArgCount,
			fmt.Sprintf("struct pattern for `%s` must match all fields or end with `..`", structInfo.Name),
			"missing struct fields in pattern",
			"specify remaining fields or add `..`",
			pat.Span(),
		)
	}

	state.currentMod.Info.PatternStructs[pat] = structInfo
}

func (state *analyzer) checkStructPatternField(
	arg *ast.VariantPatternArg,
	structInfo *StructInfo,
	seen map[string]bool,
	armScope *Scope,
) {
	field, found := structInfo.Field(arg.Label.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("struct `%s` has no field `%s`", structInfo.Name, arg.Label.Name),
			"unknown field in struct pattern",
			"",
			arg.Label.Span,
		)

		return
	}

	if !state.isVisibleFrom(structInfo.Module, field.Public, field.PackageVisible) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("field `%s.%s` is private", structInfo.Name, field.Name),
			"cannot match private field",
			"",
			arg.Label.Span,
		)
	}

	if seen[field.Name] {
		state.reportError(
			diagCodeDuplicateDecl,
			fmt.Sprintf("duplicate field `%s` in struct pattern", field.Name),
			"field matched more than once",
			"",
			arg.Label.Span,
		)

		return
	}

	seen[field.Name] = true

	state.checkPattern(arg.Pattern, field.Type, armScope)
}

func (state *analyzer) checkSlicePattern(pat *ast.Pattern, targetType *Type, armScope *Scope) {
	var elemType *Type

	switch {
	case targetType.IsSlice():
		elemType = targetType.SliceElem
	case targetType.IsArray():
		elemType = targetType.ArrayElem
		state.checkArraySlicePatternLen(pat, targetType)
	default:
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("slice pattern cannot match non-slice/array type `%s`", targetType.String()),
			"expected slice or array type",
			"",
			pat.Span(),
		)

		return
	}

	for _, elemPat := range pat.SlicePrefix {
		state.checkPattern(elemPat, elemType, armScope)
	}

	for _, elemPat := range pat.SliceSuffix {
		state.checkPattern(elemPat, elemType, armScope)
	}
}

func (state *analyzer) checkArraySlicePatternLen(pat *ast.Pattern, targetType *Type) {
	if targetType.ArrayLenParam != nil {
		return
	}

	minLen := uint64(len(pat.SlicePrefix) + len(pat.SliceSuffix))
	if !pat.HasRest && minLen != targetType.ArrayLen {
		msg := fmt.Sprintf(
			"pattern expects %d element(s), but array `%s` has length %d",
			minLen, targetType.String(), targetType.ArrayLen,
		)
		state.reportError(
			diagCodeTypeMismatch,
			msg,
			"mismatched fixed-size array pattern length",
			"",
			pat.Span(),
		)

		return
	}

	if pat.HasRest && minLen > targetType.ArrayLen {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf(
				"pattern expects at least %d element(s), but array `%s` has length %d",
				minLen, targetType.String(), targetType.ArrayLen,
			),
			"fixed-size array pattern exceeds array length",
			"",
			pat.Span(),
		)
	}
}

func (state *analyzer) verifyVariantPatternEnumPrefix(
	pat *ast.Pattern,
	targetType *Type,
	enumInfo *EnumInfo,
) bool {
	segs := pat.Path.Segments
	enumPrefixPath := ast.Path{
		Segments: segs[:len(segs)-1],
		Span:     pat.Path.Span,
	}

	enumSym := state.lookupNamedTypeSymbol(enumPrefixPath, state.currentScope)
	if enumSym == nil {
		return false
	}

	if enumSym.Type == nil || !enumSym.Type.IsEnum() || enumSym.Type.Enum.Origin != enumInfo.Origin {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("variant pattern `%s` does not belong to enum `%s`", pat.Path.String(), targetType.String()),
			"mismatched enum type",
			"",
			pat.Path.Span,
		)

		return false
	}

	return true
}

func (state *analyzer) checkVariantPatternArgs(
	enumInfo *EnumInfo,
	variant *VariantInfo,
	pat *ast.Pattern,
	armScope *Scope,
) {
	if len(pat.VariantArgs) == 0 && len(variant.Fields) == 1 && variant.Fields[0].Type.IsVoid() {
		return
	}

	if len(pat.VariantArgs) != len(variant.Fields) {
		msg := fmt.Sprintf(
			"variant `%s.%s` has %d field(s), pattern binds %d",
			enumInfo.Name,
			variant.Name,
			len(variant.Fields),
			len(pat.VariantArgs),
		)
		state.reportError(diagCodeWrongArgCount, msg, "wrong number of pattern fields", "", pat.Span())

		return
	}

	for idx, arg := range pat.VariantArgs {
		field := variant.Fields[idx]
		if arg.Label.IsValid() && arg.Label.Name != field.Name {
			msg := fmt.Sprintf(
				"variant `%s.%s` field %d is named `%s`, found `%s`",
				enumInfo.Name,
				variant.Name,
				idx+1,
				field.Name,
				arg.Label.Name,
			)
			state.reportError(
				diagCodeArgLabelMismatch,
				msg,
				fmt.Sprintf("expected field `%s`", field.Name),
				"",
				arg.Label.Span,
			)
		}

		state.checkPattern(arg.Pattern, field.Type, armScope)
	}
}

func (state *analyzer) checkAssignableIndex(idx *ast.IndexExpr) (*Type, bool) {
	elemType := state.checkIndexExpr(idx)
	if elemType.IsInvalid() {
		return state.types.Invalid(), false
	}

	baseType := state.currentMod.Info.ExprTypes[idx.Target]
	if baseType == nil {
		return state.types.Invalid(), false
	}

	if baseType.IsSlice() {
		if baseType.SliceConst {
			state.reportErrorWithSecondary(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot mutate element of immutable slice `%s`", baseType.String()),
				"slice elements are `const`",
				"",
				idx.Span(),
				state.baseBindingDeclSpan(idx.Target),
				"immutable slice declared here",
			)

			return elemType, false
		}

		return elemType, true
	}

	if baseType.IsArray() {
		return elemType, state.checkCheckedPlaceMutable(idx.Target)
	}

	if baseType.IsMultiPointer() {
		if baseType.PtrConst {
			state.reportErrorWithSecondary(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot mutate element through immutable multi-pointer `%s`", baseType.String()),
				"multi-pointer target is `const`",
				"",
				idx.Span(),
				state.baseBindingDeclSpan(idx.Target),
				"immutable multi-pointer declared here",
			)

			return elemType, false
		}

		return elemType, true
	}

	if outType, ok := state.checkAssignableIndexMutTrait(idx, baseType); ok {
		return outType, true
	}

	return elemType, false
}

func (state *analyzer) checkAssignableIndexMutTrait(idx *ast.IndexExpr, baseType *Type) (*Type, bool) {
	if state.program.BuiltinTraits == nil || state.program.BuiltinTraits.IndexMut == nil {
		return nil, false
	}

	indexType := state.currentMod.Info.ExprTypes[idx.Index]
	if indexType == nil || indexType.IsInvalid() {
		return nil, false
	}

	derefBase, autoAddr, mutable := state.resolveIndexMutReceiver(idx, baseType)
	if !mutable {
		return nil, false
	}

	indexMutTrait := state.program.BuiltinTraits.IndexMut

	impl, implBindings := state.program.LookupTraitImplWithArgs(indexMutTrait, []*Type{indexType}, derefBase)
	if impl == nil {
		msg := fmt.Sprintf(
			"cannot assign to index of `%s`: type does not implement `IndexMut<%s>`",
			derefBase.String(),
			indexType.String(),
		)
		state.reportError(diagCodeImmutableAssign, msg, "missing `IndexMut` implementation", "", idx.Span())

		return nil, false
	}

	outputType := state.resolveIndexMutOutputType(idx, derefBase, indexType)
	callInfo := newBaseCallInfo(CallTraitMethod, state.types.Pointer(outputType, false))
	callInfo.Target = impl.Methods["index_mut"]
	callInfo.Trait = indexMutTrait
	callInfo.TraitArgs = []*Type{indexType}
	callInfo.TraitMethod = "index_mut"
	callInfo.TraitSelfType = derefBase
	callInfo.Receiver = idx.Target
	callInfo.AutoAddr = autoAddr

	if len(impl.TypeParams) > 0 {
		callInfo.ImplTypeArgs = resolveImplTypeArgSlice(impl.TypeParams, implBindings)
	}

	state.currentMod.Info.IndexMutCalls[idx] = callInfo

	return outputType, true
}

func (state *analyzer) resolveIndexMutReceiver(idx *ast.IndexExpr, baseType *Type) (*Type, bool, bool) {
	if baseType.IsPointer() && !baseType.IsMultiPointer() && !baseType.IsDynPointer() {
		if baseType.PtrConst {
			state.reportError(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot mutably index through immutable pointer `%s`", baseType.String()),
				"pointer target is `const`",
				"",
				idx.Span(),
			)

			return nil, false, false
		}

		return baseType.PtrElem, false, true
	}

	if !state.checkCheckedPlaceMutable(idx.Target) {
		return nil, false, false
	}

	return baseType, true, true
}

func (state *analyzer) resolveIndexMutOutputType(idx *ast.IndexExpr, derefBase, indexType *Type) *Type {
	indexTrait := state.program.BuiltinTraits.Index

	indexImpl, indexBindings := state.program.LookupTraitImplWithArgs(indexTrait, []*Type{indexType}, derefBase)
	if indexImpl != nil {
		if rawOut, ok := indexImpl.AssocTypes["Output"]; ok && rawOut != nil {
			return state.types.Substitute(rawOut, indexBindings)
		}
	}

	return state.currentMod.Info.ExprTypes[idx]
}

func (state *analyzer) checkAssignableDeref(deref *ast.DerefExpr) (*Type, bool) {
	elemType := state.checkDerefExpr(deref)
	if elemType.IsInvalid() {
		return state.types.Invalid(), false
	}

	ptrType := state.currentMod.Info.ExprTypes[deref.Target]
	if ptrType == nil || !ptrType.IsPointer() {
		return state.types.Invalid(), false
	}

	if ptrType.PtrConst {
		state.reportErrorWithSecondary(
			diagCodeImmutableAssign,
			fmt.Sprintf("cannot assign through immutable pointer `%s`", ptrType.String()),
			"pointer target is immutable",
			"",
			deref.Span(),
			state.baseBindingDeclSpan(deref.Target),
			"immutable pointer declared here",
		)

		return elemType, false
	}

	return elemType, true
}
