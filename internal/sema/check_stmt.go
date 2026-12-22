package sema

import (
	"fmt"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

func (state *analyzer) checkBlock(block *ast.BlockStmt) {
	if block == nil {
		return
	}

	childScope := NewScope(state.currentScope)
	state.checkBlockStatements(block, childScope)
}

func (state *analyzer) checkBlockStatements(block *ast.BlockStmt, scope *Scope) {
	prevScope := state.currentScope
	state.currentScope = scope

	for _, stmt := range block.Stmts {
		state.checkStmt(stmt)
	}

	if state.strictUnused {
		state.checkUnusedLocals(scope)
	}

	state.currentScope = prevScope
}

func shouldReportUnusedLocal(sym *Symbol) bool {
	if sym == nil || sym.Used || sym.IsGlobal {
		return false
	}

	if sym.Kind != SymVar && sym.Kind != SymConst {
		return false
	}

	return sym.Name != "" && !strings.HasPrefix(sym.Name, "_")
}

func (state *analyzer) checkUnusedLocals(scope *Scope) {
	if state.bag != nil && state.bag.HasErrors() {
		return
	}

	for _, sym := range scope.Symbols() {
		if !shouldReportUnusedLocal(sym) {
			continue
		}

		diagnostic := diag.New(diag.SeverityError, fmt.Sprintf("unused local variable `%s`", sym.Name)).
			WithCode(diagCodeUnusedVar).
			WithPrimaryLabel(sym.Span, "declared here but never used").
			WithHelp(fmt.Sprintf("prefix with an underscore (`_%s`) if intentionally unused", sym.Name)).
			WithMachineFix(
				fmt.Sprintf("rename `%s` to `_%s`", sym.Name, sym.Name),
				sym.Span,
				"_"+sym.Name,
			)
		state.addDiag(diagnostic)
	}
}

func (state *analyzer) checkStmt(stmt ast.Stmt) {
	if stmt == nil {
		return
	}

	if state.checkControlOrDeclStmt(stmt) {
		return
	}

	switch typed := stmt.(type) {
	case *ast.AssignStmt:
		state.checkAssignStmt(typed)
	case *ast.IncDecStmt:
		state.checkIncDecStmt(typed)
	case *ast.ExprStmt:
		state.checkExprStmt(typed)
	case *ast.BreakStmt:
		state.checkBreakStmt(typed)
	case *ast.ContinueStmt:
		state.checkContinueStmt(typed)
	case *ast.BadStmt:
		return
	}
}

func (state *analyzer) checkContinueStmt(stmt *ast.ContinueStmt) {
	if state.loopDepth == 0 {
		state.reportError(
			diagCodeInvalidLabel,
			"`continue` is only allowed inside a loop",
			"no enclosing loop",
			"",
			stmt.Span(),
		)

		return
	}

	state.checkDeferLoopEscape("continue", stmt.Label, stmt.Span())
	state.checkLoopLabelRef(stmt.Label)
}

func (state *analyzer) checkControlOrDeclStmt(stmt ast.Stmt) bool {
	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		state.checkBlock(typed)
	case *ast.VarDecl:
		if typed.BindingPattern != nil {
			state.checkDestructBinding(typed, typed.BindingPattern, typed.Type, typed.Init, true)
		} else {
			state.checkLocalBinding(typed, typed.Name, typed.Type, typed.Init, true)
		}
	case *ast.ConstDecl:
		if typed.BindingPattern != nil {
			state.checkDestructBinding(typed, typed.BindingPattern, typed.Type, typed.Init, false)
		} else {
			state.checkLocalBinding(typed, typed.Name, typed.Type, typed.Init, false)
		}
	case *ast.ReturnStmt:
		state.checkReturnStmt(typed)
	case *ast.IfStmt:
		state.checkIfStmt(typed)
	default:
		return state.checkLoopOrSwitchStmt(stmt)
	}

	return true
}

func (state *analyzer) checkLoopOrSwitchStmt(stmt ast.Stmt) bool {
	switch typed := stmt.(type) {
	case *ast.ForStmt:
		state.checkForStmt(typed)
	case *ast.ForInStmt:
		state.checkForInStmt(typed)
	case *ast.WhileLetStmt:
		state.checkWhileLetStmt(typed)
	case *ast.DeferStmt:
		state.checkDeferStmt(typed)
	case *ast.SwitchStmt:
		state.checkSwitchStmt(typed)
	case *ast.StaticIfStmt:
		state.checkStaticIfStmt(typed)
	case *ast.StaticForStmt:
		state.checkStaticForStmt(typed)
	case *ast.StaticSwitchStmt:
		state.checkStaticSwitchStmt(typed)
	default:
		return false
	}

	return true
}

func (state *analyzer) checkDestructBinding(
	decl ast.Stmt,
	pat *ast.Pattern,
	typeExpr ast.TypeExpr,
	initExpr ast.Expr,
	isMutable bool,
) {
	var declaredType *Type
	if typeExpr != nil {
		declaredType = state.resolveValueTypeExpr(typeExpr, state.currentScope)
	}

	if initExpr == nil {
		state.reportError(
			diagCodeMissingInitializer,
			"destructuring declaration requires an explicit initializer",
			"missing `= <expr>` initializer",
			"",
			decl.Span(),
		)

		return
	}

	initType := state.checkExprWithExpected(initExpr, declaredType)
	initType = state.rejectNonValueType(initType, initExpr.Span())

	targetType := initType

	if declaredType != nil {
		if !state.checkAssignableExpr(declaredType, initType, initExpr) {
			state.reportErrorWithSecondary(
				diagCodeTypeMismatch,
				fmt.Sprintf("cannot destructure value of type `%s` as `%s`", initType.String(), declaredType.String()),
				fmt.Sprintf("expected `%s`, found `%s`", declaredType.String(), initType.String()),
				"",
				initExpr.Span(),
				typeExpr.Span(),
				"expected type declared here",
			)
		}

		targetType = declaredType
	}

	state.checkDestructPattern(pat, targetType, isMutable)
}

func (state *analyzer) checkDestructPattern(pat *ast.Pattern, targetType *Type, isMutable bool) {
	if pat == nil || targetType.IsInvalid() {
		return
	}

	switch pat.Kind {
	case ast.PatternWildcard, ast.PatternInvalid:
		return
	case ast.PatternIdent:
		state.defineDestructIdent(pat, targetType, isMutable)
	case ast.PatternTuple:
		state.checkDestructTuplePattern(pat, targetType, isMutable)
	case ast.PatternLiteral, ast.PatternRange, ast.PatternVariant, ast.PatternSlice:
		state.reportError(
			diagCodeTypeMismatch,
			"only tuple and identifier patterns are allowed in destructuring bindings",
			"refutable pattern in binding",
			"use `switch` or `if let` for refutable patterns",
			pat.Span(),
		)
	}
}

func (state *analyzer) defineDestructIdent(pat *ast.Pattern, targetType *Type, isMutable bool) {
	kind := SymConst
	if isMutable {
		kind = SymVar
	}

	sym := newBaseSymbol(state.alloc.nextID(), kind, pat.Name.Name, state.currentMod.ID, pat.Name.Span)
	sym.Mutable = isMutable
	sym.Type = targetType
	sym.Decl = pat

	if prev, inserted := state.currentScope.Define(sym); !inserted {
		state.reportDuplicate(pat.Name.Name, pat.Name.Span, prev.Span)

		return
	}

	state.currentMod.Info.PatternBindings[pat] = sym
}

func (state *analyzer) checkDestructTuplePattern(pat *ast.Pattern, targetType *Type, isMutable bool) {
	if !targetType.IsTuple() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("cannot destructure non-tuple type `%s`", targetType.String()),
			"expected a tuple type",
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
		state.checkDestructPattern(elemPat, targetType.Struct.Fields[idx].Type, isMutable)
	}
}

func (state *analyzer) checkLocalBinding(
	decl ast.Stmt,
	name ast.Ident,
	typeExpr ast.TypeExpr,
	initExpr ast.Expr,
	isMutable bool,
) {
	var declaredType *Type
	if typeExpr != nil {
		declaredType = state.resolveValueTypeExpr(typeExpr, state.currentScope)
	}

	kind := SymConst
	if isMutable {
		kind = SymVar
	}

	sym := &Symbol{
		ID:           state.alloc.nextID(),
		Kind:         kind,
		Name:         name.Name,
		Module:         state.currentMod.ID,
		Public:         false,
		PackageVisible: false,
		Mutable:        isMutable,
		Type:         declaredType,
		Span:         name.Span,
		Decl:         decl,
		IsGlobal:      false,
		IsThreadLocal: false,
		CanIgnoreUse:  false,
		IsExtern:      false,
		ExternSymbol: "",
		IsConstFunc:  false,
		Builtin:      BuiltinNone,
		TargetModule:  NoModuleID,
		OwnerImpl:     nil,
		Used:          false,
		DocComment:    "",
	}

	state.checkBindingInit(sym, typeExpr, initExpr)

	if !name.IsValid() {
		return
	}

	if prev, inserted := state.currentScope.Define(sym); !inserted {
		state.reportDuplicate(name.Name, name.Span, prev.Span)

		return
	}

	state.currentMod.Info.Defs[decl] = sym
}

func (state *analyzer) checkBindingInit(
	sym *Symbol,
	typeExpr ast.TypeExpr,
	initExpr ast.Expr,
) {
	if initExpr == nil {
		if sym.Type == nil {
			if typeExpr != nil {
				sym.Type = state.resolveValueTypeExpr(typeExpr, state.currentScope)
			} else {
				sym.Type = state.types.Invalid()
			}
		}

		state.checkZeroInitAllowed(sym, sym.Span)

		return
	}

	initType := state.checkExprWithExpected(initExpr, sym.Type)
	initType = state.rejectNonValueType(initType, initExpr.Span())

	if sym.Type == nil {
		sym.Type = initType

		return
	}

	if !state.checkAssignableExpr(sym.Type, initType, initExpr) {
		msg := fmt.Sprintf(
			"cannot initialize `%s` of type `%s` with value of type `%s`",
			sym.Name,
			sym.Type.String(),
			initType.String(),
		)

		secSpan := sym.Span
		if typeExpr != nil {
			secSpan = typeExpr.Span()
		}

		state.reportErrorWithSecondary(
			diagCodeTypeMismatch,
			msg,
			fmt.Sprintf("expected `%s`, found `%s`", sym.Type.String(), initType.String()),
			"",
			initExpr.Span(),
			secSpan,
			fmt.Sprintf("expected type `%s` declared here", sym.Type.String()),
		)
	}
}

func (state *analyzer) checkReturnStmt(stmt *ast.ReturnStmt) {
	if state.deferDepth > 0 {
		state.reportError(
			diagCodeInvalidReturn,
			"`return` is not allowed inside `defer` or `errdefer`",
			"cannot return from deferred statement",
			"",
			stmt.Span(),
		)

		return
	}

	if state.currentFunc == nil || state.currentFunc.Symbol.Type == nil || state.currentFunc.Symbol.Type.Func == nil {
		return
	}

	expected := state.currentFunc.Symbol.Type.Func.Return

	if stmt.Value == nil {
		state.checkBareReturn(expected, stmt.Span())

		return
	}

	valType := state.checkExprWithExpected(stmt.Value, expected)
	if expected.IsVoid() {
		state.checkVoidFuncReturnValue(valType, stmt.Value.Span())

		return
	}

	valType = state.rejectNonValueType(valType, stmt.Value.Span())

	if !state.checkAssignableExpr(expected, valType, stmt.Value) {
		state.reportErrorWithSecondary(
			diagCodeTypeMismatch,
			fmt.Sprintf("mismatched return type: expected `%s`, found `%s`", expected.String(), valType.String()),
			fmt.Sprintf("expected `%s`, found `%s`", expected.String(), valType.String()),
			"",
			stmt.Value.Span(),
			state.currentFuncReturnSpan(),
			fmt.Sprintf("expected `%s` because of return type here", expected.String()),
		)
	}
}

func (state *analyzer) checkBareReturn(expected *Type, span source.Span) {
	if !expected.IsVoid() && !expected.IsInvalid() {
		state.reportError(
			diagCodeInvalidReturn,
			fmt.Sprintf("missing return value of type `%s`", expected.String()),
			fmt.Sprintf("expected a value of type `%s`", expected.String()),
			"",
			span,
		)
	}
}

func (state *analyzer) checkVoidFuncReturnValue(valType *Type, span source.Span) {
	if valType.IsVoid() || valType.IsNever() || valType.IsInvalid() {
		return
	}

	state.reportError(
		diagCodeInvalidReturn,
		"cannot return a value from a function without a return type",
		"unexpected return value",
		"remove the return expression or add a return type to the function signature",
		span,
	)
}

func (state *analyzer) checkIfStmt(stmt *ast.IfStmt) {
	if stmt.Pattern != nil {
		state.checkIfLetStmt(stmt)

		return
	}

	condType := state.checkExpr(stmt.Cond)
	if !condType.IsInvalid() && !condType.IsBool() {
		state.reportError(
			diagCodeNonBoolCondition,
			fmt.Sprintf("`if` condition must have type `Bool`, found `%s`", condType.String()),
			"expected `Bool`",
			"",
			stmt.Cond.Span(),
		)
	}

	state.checkBlock(stmt.Then)

	if stmt.Else != nil {
		state.checkStmt(stmt.Else)
	}
}

func (state *analyzer) checkIfLetStmt(stmt *ast.IfStmt) {
	targetType := state.checkExpr(stmt.Cond)
	targetType = state.rejectNonValueType(targetType, stmt.Cond.Span())

	thenScope := NewScope(state.currentScope)
	state.checkPattern(stmt.Pattern, targetType, thenScope)

	if stmt.Then != nil {
		state.checkBlockStatements(stmt.Then, thenScope)
	}

	if stmt.Else != nil {
		state.checkStmt(stmt.Else)
	}
}

func (state *analyzer) checkForStmt(stmt *ast.ForStmt) {
	loopScope := NewScope(state.currentScope)
	prevScope := state.currentScope
	state.currentScope = loopScope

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

func (state *analyzer) checkExprStmt(stmt *ast.ExprStmt) {
	if stmt == nil || stmt.Expr == nil {
		return
	}

	exprType := state.checkExpr(stmt.Expr)
	if exprType.IsInvalid() || exprType.IsVoid() || exprType.IsNever() {
		return
	}

	if state.isIgnoredCallAllowed(stmt.Expr) {
		return
	}

	exprSpan := stmt.Expr.Span()
	diagnostic := diag.New(diag.SeverityError, fmt.Sprintf("unused expression value of type `%s`", exprType.String())).
		WithCode(diagCodeUnusedReturn).
		WithPrimaryLabel(exprSpan, "value must be used").
		WithHelp("bind the result, handle it, or explicitly discard with `_ = ...;`")

	if srcText, ok := state.spanText(exprSpan); ok {
		diagnostic = diagnostic.WithMachineFix(
			"discard the unused expression value explicitly",
			exprSpan,
			"_ = "+srcText,
		)
	}

	state.addDiag(diagnostic)
}

func (state *analyzer) isIgnoredCallAllowed(expr ast.Expr) bool {
	call, ok := expr.(*ast.CallExpr)
	if !ok {
		return false
	}

	info, found := state.currentMod.Info.Calls[call]
	if !found {
		return false
	}

	return info.Target != nil && info.Target.CanIgnoreUse
}

func (state *analyzer) checkAssignStmt(stmt *ast.AssignStmt) {
	if state.tryCheckDiscardAssign(stmt) {
		return
	}

	targetType, targetOK := state.checkAssignableTarget(stmt.Target)

	var valType *Type
	if stmt.Op == ast.Assign && targetOK && !targetType.IsInvalid() {
		valType = state.checkExprWithExpected(stmt.Value, targetType)
	} else {
		valType = state.checkExpr(stmt.Value)
	}

	valType = state.rejectNonValueType(valType, stmt.Value.Span())

	if !targetOK || targetType.IsInvalid() || valType.IsInvalid() {
		return
	}

	if stmt.Op == ast.Assign {
		state.checkSimpleAssignValue(targetType, valType, stmt.Target, stmt.Value)

		return
	}

	state.checkCompoundAssignStmt(stmt, targetType, valType)
}

func (state *analyzer) tryCheckDiscardAssign(stmt *ast.AssignStmt) bool {
	if stmt.Op != ast.Assign {
		return false
	}

	ident, ok := stmt.Target.(*ast.IdentExpr)
	if !ok || ident.Name != "_" {
		return false
	}

	valType := state.checkExpr(stmt.Value)
	_ = state.rejectNonValueType(valType, stmt.Value.Span())
	state.currentMod.Info.DiscardStmts[stmt] = true

	return true
}

func (state *analyzer) checkSimpleAssignValue(targetType, valType *Type, targetExpr, valueExpr ast.Expr) {
	if state.checkAssignableExpr(targetType, valType, valueExpr) {
		return
	}

	secSpan := state.baseBindingDeclSpan(targetExpr)
	if !secSpan.IsValid() && targetExpr != nil {
		secSpan = targetExpr.Span()
	}

	state.reportErrorWithSecondary(
		diagCodeTypeMismatch,
		fmt.Sprintf("cannot assign value of type `%s` to target of type `%s`", valType.String(), targetType.String()),
		fmt.Sprintf("expected `%s`, found `%s`", targetType.String(), valType.String()),
		"",
		valueExpr.Span(),
		secSpan,
		fmt.Sprintf("target has type `%s`", targetType.String()),
	)
}

func (state *analyzer) checkCompoundAssignStmt(stmt *ast.AssignStmt, targetType, valType *Type) {
	binOp, ok := stmt.Op.BinaryOp()
	if !ok {
		return
	}

	resultType := state.checkBinaryOp(binOp, targetType, valType, stmt.OpSpan, stmt.Span())
	if !resultType.IsInvalid() && !state.types.Assignable(targetType, resultType) {
		secSpan := state.baseBindingDeclSpan(stmt.Target)
		if !secSpan.IsValid() && stmt.Target != nil {
			secSpan = stmt.Target.Span()
		}

		state.reportErrorWithSecondary(
			diagCodeTypeMismatch,
			fmt.Sprintf("cannot assign compound result of type `%s` to `%s`", resultType.String(), targetType.String()),
			fmt.Sprintf("expected `%s`, found `%s`", targetType.String(), resultType.String()),
			"",
			stmt.Span(),
			secSpan,
			fmt.Sprintf("target has type `%s`", targetType.String()),
		)
	}
}

func (state *analyzer) checkIncDecStmt(stmt *ast.IncDecStmt) {
	targetType, targetOK := state.checkAssignableTarget(stmt.Target)
	if !targetOK || targetType.IsInvalid() {
		return
	}

	if !targetType.IsInt() {
		state.reportError(
			diagCodeInvalidOperator,
			fmt.Sprintf("operator `%s` requires an integer target, found `%s`", stmt.Op.String(), targetType.String()),
			"expected an integer variable",
			"",
			stmt.Target.Span(),
		)
	}
}

func (state *analyzer) checkAssignableTarget(target ast.Expr) (*Type, bool) {
	if target == nil {
		return state.types.Invalid(), false
	}

	switch typed := target.(type) {
	case *ast.BadExpr:
		return state.types.Invalid(), false
	case *ast.ParenExpr:
		return state.checkAssignableTarget(typed.Expr)
	case *ast.IdentExpr:
		return state.checkAssignableIdent(typed)
	case *ast.SelectorExpr:
		return state.checkAssignableSelector(typed)
	case *ast.IndexExpr:
		return state.checkAssignableIndex(typed)
	case *ast.DerefExpr:
		return state.checkAssignableDeref(typed)
	default:
		_ = state.checkExpr(target)
		state.reportError(
			diagCodeImmutableAssign,
			"assignment target is not addressable",
			"cannot assign to this expression",
			"",
			target.Span(),
		)

		return state.types.Invalid(), false
	}
}

func (state *analyzer) checkAssignableIdent(ident *ast.IdentExpr) (*Type, bool) {
	targetType := state.checkIdentExpr(ident)
	if targetType.IsInvalid() {
		return state.types.Invalid(), false
	}

	sym, ok := state.currentMod.Info.Uses[ident]
	if !ok {
		return state.types.Invalid(), false
	}

	if !sym.Mutable {
		reason := fmt.Sprintf("cannot assign to immutable %s `%s`", symbolKindLabel(sym.Kind), sym.Name)
		state.reportErrorWithSecondary(
			diagCodeImmutableAssign,
			reason,
			"target is immutable",
			"",
			ident.Span(),
			sym.Span,
			fmt.Sprintf("%s `%s` declared as immutable here", symbolKindLabel(sym.Kind), sym.Name),
		)

		return targetType, false
	}

	return targetType, true
}

func (state *analyzer) checkAssignableSelector(sel *ast.SelectorExpr) (*Type, bool) {
	fieldType := state.checkSelectorExpr(sel)
	if fieldType.IsInvalid() {
		return state.types.Invalid(), false
	}

	baseType := state.currentMod.Info.ExprTypes[sel.BaseExpr]
	if baseType != nil && baseType.Kind == TypeModule {
		return fieldType, state.checkAssignableModuleSelector(sel)
	}

	if baseType != nil && baseType.IsPointer() {
		if baseType.PtrConst {
			state.reportErrorWithSecondary(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot mutate field `%s` through immutable pointer `%s`", sel.Member.Name, baseType.String()),
				"pointer target is immutable",
				"",
				sel.Span(),
				state.baseBindingDeclSpan(sel.BaseExpr),
				"immutable pointer declared here",
			)

			return fieldType, false
		}

		return fieldType, true
	}

	if !state.checkCheckedPlaceMutable(sel.BaseExpr) {
		return fieldType, false
	}

	return fieldType, true
}

func (state *analyzer) checkAssignableModuleSelector(sel *ast.SelectorExpr) bool {
	sym := state.currentMod.Info.Uses[sel]
	if sym != nil && sym.Mutable {
		return true
	}

	secSpan := zeroSpan()
	if sym != nil {
		secSpan = sym.Span
	}

	state.reportErrorWithSecondary(
		diagCodeImmutableAssign,
		fmt.Sprintf("cannot assign to immutable module item `%s`", sel.Member.Name),
		"target is immutable",
		"",
		sel.Span(),
		secSpan,
		fmt.Sprintf("`%s` declared as immutable here", sel.Member.Name),
	)

	return false
}

// checkCheckedPlaceMutable validates mutability of an already type-checked lvalue
// without re-evaluating subexpressions (preventing O(2^D) blowup on nested selectors/indices).
func (state *analyzer) checkCheckedPlaceMutable(expr ast.Expr) bool {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.checkCheckedPlaceMutable(typed.Expr)
	case *ast.IdentExpr:
		return state.checkCheckedIdentMutable(typed)
	case *ast.SelectorExpr:
		return state.checkCheckedSelectorMutable(typed)
	case *ast.IndexExpr:
		return state.checkCheckedIndexMutable(typed)
	case *ast.DerefExpr:
		return state.checkCheckedDerefMutable(typed)
	default:
		state.reportError(
			diagCodeImmutableAssign,
			"assignment target is not addressable",
			"cannot assign to this expression",
			"",
			expr.Span(),
		)

		return false
	}
}

func (state *analyzer) checkCheckedIdentMutable(ident *ast.IdentExpr) bool {
	sym := state.currentMod.Info.Uses[ident]
	if sym == nil {
		return false
	}

	if sym.Mutable {
		return true
	}

	state.reportErrorWithSecondary(
		diagCodeImmutableAssign,
		fmt.Sprintf("cannot assign to immutable binding `%s`", ident.Name),
		"declared as immutable",
		"declare with `var` to allow mutation",
		ident.Span(),
		sym.Span,
		fmt.Sprintf("%s `%s` declared as immutable here", symbolKindLabel(sym.Kind), sym.Name),
	)

	return false
}

func (state *analyzer) checkCheckedSelectorMutable(sel *ast.SelectorExpr) bool {
	baseType := state.currentMod.Info.ExprTypes[sel.BaseExpr]
	if baseType == nil {
		return false
	}

	if baseType.Kind == TypeModule {
		sym := state.currentMod.Info.Uses[sel]
		if sym != nil && sym.Mutable {
			return true
		}

		secSpan := zeroSpan()
		if sym != nil {
			secSpan = sym.Span
		}

		state.reportErrorWithSecondary(
			diagCodeImmutableAssign,
			fmt.Sprintf("cannot assign to immutable module item `%s`", sel.Member.Name),
			"target is immutable",
			"",
			sel.Span(),
			secSpan,
			fmt.Sprintf("`%s` declared as immutable here", sel.Member.Name),
		)

		return false
	}

	if baseType.IsPointer() {
		if baseType.PtrConst {
			state.reportErrorWithSecondary(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot mutate field `%s` through immutable pointer `%s`", sel.Member.Name, baseType.String()),
				"pointer target is immutable",
				"",
				sel.Span(),
				state.baseBindingDeclSpan(sel.BaseExpr),
				"immutable pointer declared here",
			)

			return false
		}

		return true
	}

	return state.checkCheckedPlaceMutable(sel.BaseExpr)
}

func (state *analyzer) checkCheckedIndexMutable(idx *ast.IndexExpr) bool {
	baseType := state.currentMod.Info.ExprTypes[idx.Target]
	if baseType == nil {
		return false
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

			return false
		}

		return true
	}

	if baseType.IsArray() {
		return state.checkCheckedPlaceMutable(idx.Target)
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

			return false
		}

		return true
	}

	if state.currentMod.Info.IndexMutCalls[idx] != nil {
		return state.checkCheckedPlaceMutable(idx.Target)
	}

	return false
}

func (state *analyzer) checkCheckedDerefMutable(deref *ast.DerefExpr) bool {
	ptrType := state.currentMod.Info.ExprTypes[deref.Target]
	if ptrType == nil || !ptrType.IsPointer() {
		return false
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

		return false
	}

	return true
}

func (state *analyzer) rejectNonValueType(typ *Type, span source.Span) *Type {
	if typ.IsInvalid() {
		return typ
	}

	if typ.IsVoid() {
		state.reportError(
			diagCodeVoidValueUse,
			"cannot use `Void` expression as a value",
			"expression produces no value",
			"",
			span,
		)

		return state.types.Invalid()
	}

	if typ.Kind == TypeModule || typ.Kind == TypeMeta {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("cannot use %s as a runtime value", typ.String()),
			"not a value expression",
			"",
			span,
		)

		return state.types.Invalid()
	}

	return typ
}

func symbolKindLabel(kind SymbolKind) string {
	switch kind {
	case SymConst:
		return "constant"
	case SymParam:
		return "parameter"
	case SymFunc, SymBuiltinFunc:
		return "function"
	case SymType, SymTypeParam:
		return "type"
	case SymModule:
		return "module"
	case SymVar, SymField:
		return "variable"
	case SymTrait, SymVariant:
		return "symbol"
	}

	return "symbol"
}

func (state *analyzer) definitelyReturns(stmt ast.Stmt) bool {
	if stmt == nil {
		return false
	}

	switch typed := stmt.(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.BlockStmt:
		return slices.ContainsFunc(typed.Stmts, state.definitelyReturns)
	case *ast.IfStmt:
		return state.ifDefinitelyReturns(typed)
	case *ast.ForStmt:
		return forDefinitelyReturns(typed)
	case *ast.SwitchStmt:
		return state.switchDefinitelyReturns(typed)
	default:
		return state.simpleStmtDiverges(stmt)
	}
}

func (state *analyzer) simpleStmtDiverges(stmt ast.Stmt) bool {
	switch typed := stmt.(type) {
	case *ast.ExprStmt:
		return isDivergingTrapCall(typed.Expr) || state.exprTypeIsNever(typed.Expr)
	case *ast.VarDecl:
		return state.exprTypeIsNever(typed.Init)
	case *ast.ConstDecl:
		return state.exprTypeIsNever(typed.Init)
	case *ast.AssignStmt:
		return state.exprTypeIsNever(typed.Value)
	default:
		return false
	}
}

func (state *analyzer) exprTypeIsNever(expr ast.Expr) bool {
	if expr == nil || state == nil || state.currentMod == nil {
		return false
	}

	return state.currentMod.Info.ExprTypes[expr].IsNever()
}

func isConstBoolTrue(expr ast.Expr) bool {
	for {
		paren, ok := expr.(*ast.ParenExpr)
		if !ok {
			break
		}

		expr = paren.Expr
	}

	boolLit, ok := expr.(*ast.BoolLit)

	return ok && boolLit.Value
}

func isDivergingTrapCall(expr ast.Expr) bool {
	call, isCall := expr.(*ast.CallExpr)
	if !isCall {
		return false
	}

	sel, isSel := call.Callee.(*ast.SelectorExpr)
	if !isSel || sel.Member.Name != "trap" {
		return false
	}

	ident, isIdent := sel.BaseExpr.(*ast.IdentExpr)

	return isIdent && ident.Name == builtinModulePath
}

func forDefinitelyReturns(stmt *ast.ForStmt) bool {
	if stmt.Cond != nil && !isConstBoolTrue(stmt.Cond) {
		return false
	}

	loopLabel := ""
	if stmt.Label != nil && stmt.Label.IsValid() {
		loopLabel = stmt.Label.Name
	}

	return !containsBreakTargeting(stmt.Body, loopLabel, 0)
}

func (state *analyzer) checkDeferLoopEscape(kind string, label *ast.Ident, span source.Span) {
	if state.deferDepth == 0 {
		return
	}

	if state.loopDepth <= state.deferLoopBase {
		state.reportError(
			diagCodeInvalidReturn,
			fmt.Sprintf("`%s` cannot transfer control out of `defer` or `errdefer`", kind),
			"non-local control flow inside defer",
			"",
			span,
		)

		return
	}

	if label != nil && label.IsValid() {
		// Check if label belongs to an enclosing loop outside the defer.
		for idx := 0; idx < len(state.loopLabels) && idx < state.deferLoopBase; idx++ {
			if state.loopLabels[idx] == label.Name {
				state.reportError(
					diagCodeInvalidReturn,
					fmt.Sprintf("labeled `%s %s` cannot exit a loop outside `defer`", kind, label.Name),
					"cannot break/continue across defer boundary",
					"",
					span,
				)

				return
			}
		}
	}
}

func (state *analyzer) ifDefinitelyReturns(stmt *ast.IfStmt) bool {
	return stmt.Else != nil && state.definitelyReturns(stmt.Then) && state.definitelyReturns(stmt.Else)
}

func (state *analyzer) switchDefinitelyReturns(stmt *ast.SwitchStmt) bool {
	if len(stmt.Cases) == 0 {
		return false
	}

	for _, arm := range stmt.Cases {
		if !slices.ContainsFunc(arm.Stmts, state.definitelyReturns) {
			return false
		}
	}

	return true
}

func containsBreakTargeting(stmt ast.Stmt, outerLabel string, innerDepth int) bool {
	if stmt == nil {
		return false
	}

	switch typed := stmt.(type) {
	case *ast.BreakStmt:
		return breakMatchesTarget(typed, outerLabel, innerDepth)
	case *ast.BlockStmt:
		return stmtsContainBreakTargeting(typed.Stmts, outerLabel, innerDepth)
	case *ast.IfStmt:
		return containsBreakTargeting(typed.Then, outerLabel, innerDepth) ||
			containsBreakTargeting(typed.Else, outerLabel, innerDepth)
	case *ast.SwitchStmt:
		return switchContainsBreakTargeting(typed.Cases, outerLabel, innerDepth)
	case *ast.ForStmt:
		return containsBreakTargeting(typed.Body, outerLabel, innerDepth+1)
	case *ast.ForInStmt:
		return containsBreakTargeting(typed.Body, outerLabel, innerDepth+1)
	default:
		return false
	}
}

func breakMatchesTarget(stmt *ast.BreakStmt, outerLabel string, innerDepth int) bool {
	if stmt.Label != nil && stmt.Label.IsValid() {
		return outerLabel != "" && stmt.Label.Name == outerLabel
	}

	return innerDepth == 0
}

func stmtsContainBreakTargeting(stmts []ast.Stmt, outerLabel string, innerDepth int) bool {
	for _, sub := range stmts {
		if containsBreakTargeting(sub, outerLabel, innerDepth) {
			return true
		}
	}

	return false
}

func switchContainsBreakTargeting(cases []*ast.SwitchCase, outerLabel string, innerDepth int) bool {
	for _, arm := range cases {
		if stmtsContainBreakTargeting(arm.Stmts, outerLabel, innerDepth) {
			return true
		}
	}

	return false
}
