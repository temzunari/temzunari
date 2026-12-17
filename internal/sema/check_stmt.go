package sema

import (
	"fmt"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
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

	state.currentScope = prevScope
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
		_ = state.checkExpr(typed.Expr)
	case *ast.BreakStmt:
		state.checkLoopLabelRef(typed.Label)
	case *ast.ContinueStmt:
		state.checkLoopLabelRef(typed.Label)
	case *ast.BadStmt:
		return
	}
}

func (state *analyzer) checkControlOrDeclStmt(stmt ast.Stmt) bool {
	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		state.checkBlock(typed)
	case *ast.VarDecl:
		state.checkLocalBinding(typed, typed.Name, typed.Type, typed.Init, true)
	case *ast.ConstDecl:
		state.checkLocalBinding(typed, typed.Name, typed.Type, typed.Init, false)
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
	case *ast.DeferStmt:
		state.checkDeferStmt(typed)
	case *ast.SwitchStmt:
		state.checkSwitchStmt(typed)
	default:
		return false
	}

	return true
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
		Module:       state.currentMod.ID,
		Public:       false,
		Mutable:      isMutable,
		Type:         declaredType,
		Span:         name.Span,
		Decl:         decl,
		IsGlobal:     false,
		IsExtern:     false,
		ExternSymbol: "",
		IsConstFunc:  false,
		Builtin:      BuiltinNone,
		TargetModule: NoModuleID,
		OwnerImpl:    nil,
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

	if !state.types.Assignable(sym.Type, initType) {
		msg := fmt.Sprintf(
			"cannot initialize `%s` of type `%s` with value of type `%s`",
			sym.Name,
			sym.Type.String(),
			initType.String(),
		)
		state.reportError(
			diagCodeTypeMismatch,
			msg,
			fmt.Sprintf("expected `%s`, found `%s`", sym.Type.String(), initType.String()),
			"",
			initExpr.Span(),
		)
	}
}

func (state *analyzer) checkReturnStmt(stmt *ast.ReturnStmt) {
	if state.currentFunc == nil || state.currentFunc.Symbol.Type == nil || state.currentFunc.Symbol.Type.Func == nil {
		return
	}

	expected := state.currentFunc.Symbol.Type.Func.Return

	if stmt.Value == nil {
		if !expected.IsVoid() && !expected.IsInvalid() {
			state.reportError(
				diagCodeInvalidReturn,
				fmt.Sprintf("missing return value of type `%s`", expected.String()),
				fmt.Sprintf("expected a value of type `%s`", expected.String()),
				"",
				stmt.Span(),
			)
		}

		return
	}

	valType := state.checkExprWithExpected(stmt.Value, expected)

	if expected.IsVoid() {
		state.reportError(
			diagCodeInvalidReturn,
			"cannot return a value from a function without a return type",
			"unexpected return value",
			"remove the return expression or add a return type to the function signature",
			stmt.Value.Span(),
		)

		return
	}

	valType = state.rejectNonValueType(valType, stmt.Value.Span())

	if !state.types.Assignable(expected, valType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("mismatched return type: expected `%s`, found `%s`", expected.String(), valType.String()),
			fmt.Sprintf("expected `%s`, found `%s`", expected.String(), valType.String()),
			"",
			stmt.Value.Span(),
		)
	}

	state.checkReturnEscape(stmt.Value)
}

func (state *analyzer) checkIfStmt(stmt *ast.IfStmt) {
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

	hasLabel := stmt.Label != nil && stmt.Label.IsValid()
	if hasLabel {
		state.loopLabels = append(state.loopLabels, stmt.Label.Name)
	}

	state.loopDepth++
	state.checkBlock(stmt.Body)

	state.loopDepth--

	if hasLabel {
		state.loopLabels = state.loopLabels[:len(state.loopLabels)-1]
	}

	state.currentScope = prevScope
}

func (state *analyzer) checkAssignStmt(stmt *ast.AssignStmt) {
	targetType, targetOK := state.checkAssignableTarget(stmt.Target)
	valType := state.checkExpr(stmt.Value)
	valType = state.rejectNonValueType(valType, stmt.Value.Span())

	if !targetOK || targetType.IsInvalid() || valType.IsInvalid() {
		return
	}

	if stmt.Op == ast.Assign {
		if !state.types.Assignable(targetType, valType) {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("cannot assign value of type `%s` to target of type `%s`", valType.String(), targetType.String()),
				fmt.Sprintf("expected `%s`, found `%s`", targetType.String(), valType.String()),
				"",
				stmt.Value.Span(),
			)
		}

		return
	}

	binOp, ok := stmt.Op.BinaryOp()
	if !ok {
		return
	}

	resultType := state.checkBinaryOp(binOp, targetType, valType, stmt.OpSpan, stmt.Span())
	if !resultType.IsInvalid() && !state.types.Assignable(targetType, resultType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("cannot assign compound result of type `%s` to `%s`", resultType.String(), targetType.String()),
			fmt.Sprintf("expected `%s`, found `%s`", targetType.String(), resultType.String()),
			"",
			stmt.Span(),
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
		state.reportError(
			diagCodeImmutableAssign,
			reason,
			"target is immutable",
			"",
			ident.Span(),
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
		sym := state.currentMod.Info.Uses[sel]
		if sym != nil && sym.Mutable {
			return fieldType, true
		}

		state.reportError(
			diagCodeImmutableAssign,
			fmt.Sprintf("cannot assign to immutable module item `%s`", sel.Member.Name),
			"target is immutable",
			"",
			sel.Span(),
		)

		return fieldType, false
	}

	if baseType != nil && baseType.IsPointer() {
		if baseType.PtrConst {
			state.reportError(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot mutate field `%s` through immutable pointer `%s`", sel.Member.Name, baseType.String()),
				"pointer target is immutable",
				"",
				sel.Span(),
			)

			return fieldType, false
		}

		return fieldType, true
	}

	_, baseMutable := state.checkAssignableTarget(sel.BaseExpr)
	if !baseMutable {
		return fieldType, false
	}

	return fieldType, true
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

func definitelyReturns(stmt ast.Stmt) bool {
	if stmt == nil {
		return false
	}

	switch typed := stmt.(type) {
	case *ast.ReturnStmt:
		return true
	case *ast.BlockStmt:
		return slices.ContainsFunc(typed.Stmts, definitelyReturns)
	case *ast.IfStmt:
		return ifDefinitelyReturns(typed)
	case *ast.ForStmt:
		return typed.Cond == nil && !containsBreak(typed.Body)
	case *ast.SwitchStmt:
		return switchDefinitelyReturns(typed)
	default:
		return false
	}
}

func ifDefinitelyReturns(stmt *ast.IfStmt) bool {
	return stmt.Else != nil && definitelyReturns(stmt.Then) && definitelyReturns(stmt.Else)
}

func switchDefinitelyReturns(stmt *ast.SwitchStmt) bool {
	if len(stmt.Cases) == 0 {
		return false
	}

	for _, arm := range stmt.Cases {
		if !slices.ContainsFunc(arm.Stmts, definitelyReturns) {
			return false
		}
	}

	return true
}

func containsBreak(stmt ast.Stmt) bool {
	if stmt == nil {
		return false
	}

	switch typed := stmt.(type) {
	case *ast.BreakStmt:
		return true
	case *ast.BlockStmt:
		return slices.ContainsFunc(typed.Stmts, containsBreak)
	case *ast.IfStmt:
		return containsBreak(typed.Then) || containsBreak(typed.Else)
	case *ast.ForStmt:
		// A break inside a nested loop exits only the inner loop.
		return false
	default:
		return false
	}
}
