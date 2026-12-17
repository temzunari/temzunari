package sema

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

func (state *analyzer) checkExprWithExpected(expr ast.Expr, expected *Type) *Type {
	if expr == nil {
		return state.types.Invalid()
	}

	typ := state.evalExprTypeWithExpected(expr, expected)
	state.currentMod.Info.ExprTypes[expr] = typ

	return typ
}

func (state *analyzer) evalExprTypeWithExpected(expr ast.Expr, expected *Type) *Type {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.checkExprWithExpected(typed.Expr, expected)
	case *ast.CallExpr:
		return state.checkCallExprWithExpected(typed, expected)
	case *ast.SelectorExpr:
		return state.checkSelectorExprWithExpected(typed, expected)
	case *ast.SwitchExpr:
		return state.checkSwitchExpr(typed, expected)
	default:
		return state.evalExprType(expr)
	}
}

func (state *analyzer) evalCompoundExpr(expr ast.Expr) (*Type, bool) {
	switch typed := expr.(type) {
	case *ast.FloatLit:
		return state.checkFloatLit(typed), true
	case *ast.ByteLit:
		return state.types.Byte(), true
	case *ast.DerefExpr:
		return state.checkDerefExpr(typed), true
	case *ast.TryExpr:
		return state.checkTryExpr(typed), true
	case *ast.IndexExpr:
		return state.checkIndexExpr(typed), true
	default:
		return state.evalStructuredExpr(expr)
	}
}

func (state *analyzer) evalStructuredExpr(expr ast.Expr) (*Type, bool) {
	switch typed := expr.(type) {
	case *ast.SliceExpr:
		return state.checkSliceExpr(typed), true
	case *ast.TypeInstExpr:
		return state.checkTypeInstExpr(typed), true
	case *ast.ArrayLitExpr:
		return state.checkArrayLitExpr(typed), true
	case *ast.FuncLitExpr:
		return state.checkFuncLitExpr(typed), true
	case *ast.SwitchExpr:
		return state.checkSwitchExpr(typed, nil), true
	default:
		return nil, false
	}
}

func (state *analyzer) checkFloatLit(lit *ast.FloatLit) *Type {
	kind := FloatKindFromSuffix(lit.Suffix)
	if kind == FloatInvalid {
		return state.types.Invalid()
	}

	return state.types.Float(kind)
}

func (state *analyzer) checkUnaryAddr(unary *ast.UnaryExpr) *Type {
	operandType := state.checkExpr(unary.Operand)
	operandType = state.rejectNonValueType(operandType, unary.Operand.Span())

	if operandType.IsInvalid() {
		return state.types.Invalid()
	}

	var isConst bool

	switch target := unary.Operand.(type) {
	case *ast.IdentExpr:
		isConst = state.checkIdentAddrConst(target)
	case *ast.SelectorExpr:
		isConst = !state.isExprMutableAddressable(target)
	case *ast.IndexExpr:
		isConst = !state.isExprMutableAddressable(target)
	default:
		state.reportError(
			diagCodeInvalidOperator,
			"cannot take address of temporary value",
			"operand is not addressable",
			"",
			unary.Operand.Span(),
		)

		return state.types.Invalid()
	}

	return state.types.Pointer(operandType, isConst)
}

func (state *analyzer) checkIdentAddrConst(target *ast.IdentExpr) bool {
	sym, ok := state.currentMod.Info.Uses[target]
	if !ok || sym == nil {
		return true
	}

	return !sym.Mutable
}

func (state *analyzer) isExprMutableAddressable(expr ast.Expr) bool {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.isExprMutableAddressable(typed.Expr)
	case *ast.IdentExpr:
		return state.isIdentMutableAddressable(typed)
	case *ast.SelectorExpr:
		return state.isSelectorMutableAddressable(typed)
	case *ast.IndexExpr:
		return state.isIndexMutableAddressable(typed)
	case *ast.DerefExpr:
		ptrType := state.currentMod.Info.ExprTypes[typed.Target]

		return ptrType != nil && ptrType.IsPointer() && !ptrType.PtrConst
	default:
		return false
	}
}

func (state *analyzer) isSelectorMutableAddressable(sel *ast.SelectorExpr) bool {
	baseType := state.currentMod.Info.ExprTypes[sel.BaseExpr]
	if baseType != nil && baseType.IsPointer() {
		return !baseType.PtrConst
	}

	return state.isExprMutableAddressable(sel.BaseExpr)
}

func (state *analyzer) isIdentMutableAddressable(ident *ast.IdentExpr) bool {
	sym := state.currentMod.Info.Uses[ident]

	return sym != nil && sym.Mutable
}

func (state *analyzer) isIndexMutableAddressable(idx *ast.IndexExpr) bool {
	baseType := state.currentMod.Info.ExprTypes[idx.Target]
	if baseType == nil {
		return false
	}

	if baseType.IsSlice() {
		return !baseType.SliceConst
	}

	if baseType.IsArray() {
		return state.isExprMutableAddressable(idx.Target)
	}

	return false
}

func (state *analyzer) checkDerefExpr(deref *ast.DerefExpr) *Type {
	targetType := state.checkExpr(deref.Target)
	targetType = state.rejectNonValueType(targetType, deref.Target.Span())

	if targetType.IsInvalid() {
		return state.types.Invalid()
	}

	if !targetType.IsPointer() {
		state.reportError(
			diagCodeInvalidOperator,
			fmt.Sprintf("cannot dereference non-pointer type `%s`", targetType.String()),
			"expected `*T` or `*const T`",
			"",
			deref.Span(),
		)

		return state.types.Invalid()
	}

	return targetType.PtrElem
}

const resultTypeArgCount = 2

func (state *analyzer) checkTryExpr(tryExpr *ast.TryExpr) *Type {
	targetType := state.checkExpr(tryExpr.Target)
	targetType = state.rejectNonValueType(targetType, tryExpr.Target.Span())

	if targetType.IsInvalid() {
		return state.types.Invalid()
	}

	retType := state.currentFuncReturnType()
	if retType == nil {
		return state.types.Invalid()
	}

	if !targetType.IsEnum() || targetType.Enum == nil {
		state.reportError(
			diagCodeInvalidTryOp,
			fmt.Sprintf("operator `?` requires `Result<T, E>` or `Option<T>`, found `%s`", targetType.String()),
			"cannot propagate non-Result/Option value",
			"",
			tryExpr.Span(),
		)

		return state.types.Invalid()
	}

	enumInfo := targetType.Enum
	if enumInfo.Name == "Result" && len(enumInfo.TypeArgs) == resultTypeArgCount {
		return state.checkTryResultExpr(tryExpr, targetType, retType)
	}

	if enumInfo.Name == typeNameOption && len(enumInfo.TypeArgs) == 1 {
		return state.checkTryOptionExpr(tryExpr, targetType, retType)
	}

	state.reportError(
		diagCodeInvalidTryOp,
		fmt.Sprintf("operator `?` is not supported for enum `%s`", targetType.String()),
		"expected `Result<T, E>` or `Option<T>`",
		"",
		tryExpr.Span(),
	)

	return state.types.Invalid()
}

func (state *analyzer) currentFuncReturnType() *Type {
	if state.currentFunc == nil || state.currentFunc.Symbol == nil ||
		state.currentFunc.Symbol.Type == nil || state.currentFunc.Symbol.Type.Func == nil {
		return nil
	}

	return state.currentFunc.Symbol.Type.Func.Return
}

func (state *analyzer) checkTryResultExpr(tryExpr *ast.TryExpr, targetType, retType *Type) *Type {
	if !isEnumWithArity(retType, "Result", resultTypeArgCount) {
		state.reportError(
			diagCodeInvalidTryOp,
			fmt.Sprintf("`?` on `Result` requires enclosing function to return `Result`, found `%s`", retType.String()),
			"enclosing function does not return `Result`",
			"",
			tryExpr.Span(),
		)

		return state.types.Invalid()
	}

	enumInfo := targetType.Enum
	if !state.types.Identical(enumInfo.TypeArgs[1], retType.Enum.TypeArgs[1]) {
		msg := fmt.Sprintf(
			"`?` error type `%s` does not match function return error type `%s`",
			enumInfo.TypeArgs[1].String(),
			retType.Enum.TypeArgs[1].String(),
		)
		state.reportError(diagCodeTypeMismatch, msg, "mismatched error type", "", tryExpr.Span())

		return state.types.Invalid()
	}

	state.currentMod.Info.TryKinds[tryExpr] = targetType

	return enumInfo.TypeArgs[0]
}

func (state *analyzer) checkTryOptionExpr(tryExpr *ast.TryExpr, targetType, retType *Type) *Type {
	if !isEnumWithArity(retType, typeNameOption, 1) {
		state.reportError(
			diagCodeInvalidTryOp,
			fmt.Sprintf("`?` on `Option` requires enclosing function to return `Option`, found `%s`", retType.String()),
			"enclosing function does not return `Option`",
			"",
			tryExpr.Span(),
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.TryKinds[tryExpr] = targetType

	return targetType.Enum.TypeArgs[0]
}

func isEnumWithArity(typ *Type, name string, arity int) bool {
	return typ.IsEnum() && typ.Enum != nil && typ.Enum.Name == name && len(typ.Enum.TypeArgs) == arity
}

func (state *analyzer) checkIndexExpr(idx *ast.IndexExpr) *Type {
	targetType := state.checkExpr(idx.Target)
	targetType = state.rejectNonValueType(targetType, idx.Target.Span())

	indexType := state.checkExpr(idx.Index)
	indexType = state.rejectNonValueType(indexType, idx.Index.Span())

	if !indexType.IsInvalid() && (!indexType.IsInt() || indexType.IntKind != USize) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("index must have type `USize`, found `%s`", indexType.String()),
			"expected `USize`",
			"convert the index explicitly with `USize(value: ...)`",
			idx.Index.Span(),
		)
	}

	if targetType.IsInvalid() {
		return state.types.Invalid()
	}

	if targetType.IsSlice() {
		return targetType.SliceElem
	}

	if targetType.IsArray() {
		return targetType.ArrayElem
	}

	state.reportError(
		diagCodeInvalidOperator,
		fmt.Sprintf("cannot index value of type `%s`", targetType.String()),
		"expected array or slice",
		"",
		idx.Target.Span(),
	)

	return state.types.Invalid()
}

func (state *analyzer) checkSliceExpr(sliceExpr *ast.SliceExpr) *Type {
	targetType := state.checkExpr(sliceExpr.Target)
	targetType = state.rejectNonValueType(targetType, sliceExpr.Target.Span())

	state.checkSliceBoundExpr(sliceExpr.Low, "start")
	state.checkSliceBoundExpr(sliceExpr.High, "end")

	if targetType.IsInvalid() {
		return state.types.Invalid()
	}

	if targetType.IsSlice() {
		return targetType
	}

	if targetType.IsArray() {
		isConst := !state.isExprMutableAddressable(sliceExpr.Target)

		return state.types.Slice(targetType.ArrayElem, isConst)
	}

	state.reportError(
		diagCodeInvalidOperator,
		fmt.Sprintf("cannot slice value of type `%s`", targetType.String()),
		"expected array or slice",
		"",
		sliceExpr.Target.Span(),
	)

	return state.types.Invalid()
}

func (state *analyzer) checkSliceBoundExpr(bound ast.Expr, label string) {
	if bound == nil {
		return
	}

	boundType := state.checkExpr(bound)
	if !boundType.IsInvalid() && (!boundType.IsInt() || boundType.IntKind != USize) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("slice %s index must have type `USize`, found `%s`", label, boundType.String()),
			"expected `USize`",
			"",
			bound.Span(),
		)
	}
}

func (state *analyzer) checkTypeInstExpr(inst *ast.TypeInstExpr) *Type {
	targetType := state.checkExpr(inst.Target)
	if targetType.IsInvalid() {
		return state.types.Invalid()
	}

	if targetType.Kind != TypeMeta || targetType.MetaTarget == nil {
		state.reportError(
			diagCodeTypeMismatch,
			"generic type arguments require a generic type",
			"not a generic type",
			"",
			inst.Target.Span(),
		)

		return state.types.Invalid()
	}

	typeArgs := make([]*Type, len(inst.TypeArgs))
	for idx, arg := range inst.TypeArgs {
		typeArgs[idx] = state.resolveValueTypeExpr(arg, state.currentScope)
	}

	base := targetType.MetaTarget
	if instType, ok := state.instantiateGenericMetaType(base, typeArgs); ok {
		return state.types.MetaType(instType)
	}

	state.reportError(
		diagCodeWrongArgCount,
		fmt.Sprintf("type `%s` expects different type arguments", base.String()),
		"invalid type arguments",
		"",
		inst.Span(),
	)

	return state.types.Invalid()
}

func (state *analyzer) instantiateGenericMetaType(base *Type, typeArgs []*Type) (*Type, bool) {
	if base.Kind == TypeStruct && base.Struct != nil && len(base.Struct.TypeParams) == len(typeArgs) {
		return state.types.InstantiateStruct(base, typeArgs), true
	}

	if base.IsEnum() && base.Enum != nil && len(base.Enum.TypeParams) == len(typeArgs) {
		return state.types.InstantiateEnum(base, typeArgs), true
	}

	return nil, false
}

func (state *analyzer) checkArrayLitExpr(lit *ast.ArrayLitExpr) *Type {
	arrType := state.resolveArrayTypeExpr(lit.Type, state.currentScope)
	if arrType.IsInvalid() || !arrType.IsArray() {
		for _, elem := range lit.Elems {
			_ = state.checkExpr(elem)
		}

		return state.types.Invalid()
	}

	if uint64(len(lit.Elems)) != arrType.ArrayLen {
		msg := fmt.Sprintf(
			"array literal of type `%s` expects %d element(s), got %d",
			arrType.String(),
			arrType.ArrayLen,
			len(lit.Elems),
		)
		state.reportError(diagCodeWrongArgCount, msg, "wrong number of array elements", "", lit.Span())
	}

	for _, elem := range lit.Elems {
		elemType := state.checkExprWithExpected(elem, arrType.ArrayElem)
		elemType = state.rejectNonValueType(elemType, elem.Span())

		if !state.types.Assignable(arrType.ArrayElem, elemType) {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("array element expects `%s`, found `%s`", arrType.ArrayElem.String(), elemType.String()),
				fmt.Sprintf("expected `%s`, found `%s`", arrType.ArrayElem.String(), elemType.String()),
				"",
				elem.Span(),
			)
		}
	}

	return arrType
}

func (state *analyzer) checkFuncLitExpr(lit *ast.FuncLitExpr) *Type {
	captures, allowed := state.resolveClosureCaptures(lit.Captures)

	outerScope := state.currentScope
	closureScope := state.newClosureScope()

	params := state.resolveFuncParams(lit.Params, closureScope)

	retType := state.types.Void()
	if lit.ReturnType != nil {
		retType = state.resolveTypeExpr(lit.ReturnType, closureScope)
	}

	fnType := state.types.NewFunc(&FuncTypeInfo{
		TypeParams: nil,
		Params:     params,
		Return:     retType,
		Bounds:     nil,
		IsClosure:  len(captures) > 0,
		Captures:   captures,
	})

	closureSym := newBaseSymbol(
		state.alloc.nextID(),
		SymFunc,
		fmt.Sprintf("<closure@%d>", lit.Span().Start),
		state.currentMod.ID,
		lit.Span(),
	)
	closureSym.Type = fnType
	closureSym.Decl = lit

	paramSyms, capSyms := state.bindClosureScopeSymbols(lit, params, captures, closureScope)

	fnInfo := &FuncInfo{
		Symbol:       closureSym,
		Decl:         nil,
		Params:       paramSyms,
		Captures:     capSyms,
		OwnerImpl:    nil,
		IsClosure:    true,
		ClosureLit:   lit,
		IsExtern:     false,
		ExternSymbol: "",
	}
	state.currentMod.Funcs = append(state.currentMod.Funcs, fnInfo)
	state.currentMod.Info.Closures[lit] = &ClosureInfo{
		Expr:     lit,
		FuncInfo: fnInfo,
		Captures: captures,
		Type:     fnType,
	}

	state.checkClosureBody(lit, closureScope, outerScope, retType, allowed, fnInfo)

	return fnType
}

func (state *analyzer) resolveClosureCaptures(
	capASTs []*ast.CaptureItem,
) ([]*CaptureInfo, map[string]*CaptureInfo) {
	captures := make([]*CaptureInfo, 0, len(capASTs))
	allowed := make(map[string]*CaptureInfo, len(capASTs))

	for _, capItem := range capASTs {
		if !capItem.Name.IsValid() {
			continue
		}

		outerSym, found := state.currentScope.Lookup(capItem.Name.Name)
		if !found {
			state.reportError(
				diagCodeUndefinedSymbol,
				fmt.Sprintf("undefined captured variable `%s`", capItem.Name.Name),
				"not found in enclosing scope",
				"",
				capItem.Name.Span,
			)

			continue
		}

		capType := state.resolveCaptureType(outerSym, capItem.ByPointer)
		info := &CaptureInfo{
			Name:      capItem.Name.Name,
			Symbol:    outerSym,
			ByPointer: capItem.ByPointer,
			Type:      capType,
			Span:      capItem.Span(),
		}
		captures = append(captures, info)
		allowed[info.Name] = info
	}

	return captures, allowed
}

func (state *analyzer) resolveCaptureType(outerSym *Symbol, byPointer bool) *Type {
	if !byPointer {
		return outerSym.Type
	}

	return state.types.Pointer(outerSym.Type, !outerSym.Mutable)
}

func (state *analyzer) newClosureScope() *Scope {
	closureScope := NewScope(state.currentMod.Scope)

	if state.currentFunc != nil && state.currentFunc.Decl != nil {
		for _, typeParam := range state.currentFunc.Decl.TypeParams {
			if tpSym, ok := state.currentMod.Info.Defs[typeParam]; ok {
				_, _ = closureScope.Define(tpSym)
			}
		}
	}

	return closureScope
}

func (state *analyzer) bindClosureScopeSymbols(
	lit *ast.FuncLitExpr,
	params []*ParamInfo,
	captures []*CaptureInfo,
	closureScope *Scope,
) ([]*Symbol, []*Symbol) {
	paramSyms := make([]*Symbol, 0, len(params))

	for idx, param := range lit.Params {
		if idx >= len(params) || !param.Name.IsValid() {
			continue
		}

		pSym := newBaseSymbol(state.alloc.nextID(), SymParam, params[idx].Name, state.currentMod.ID, params[idx].Span)
		pSym.Type = params[idx].Type
		pSym.Decl = param
		_, _ = closureScope.Define(pSym)
		state.currentMod.Info.Defs[param] = pSym
		paramSyms = append(paramSyms, pSym)
	}

	capSyms := make([]*Symbol, 0, len(captures))

	for _, capInfo := range captures {
		cSym := newBaseSymbol(state.alloc.nextID(), SymConst, capInfo.Name, state.currentMod.ID, capInfo.Span)
		cSym.Type = capInfo.Type
		_, _ = closureScope.Define(cSym)
		capSyms = append(capSyms, cSym)
	}

	return paramSyms, capSyms
}

func (state *analyzer) checkClosureBody(
	lit *ast.FuncLitExpr,
	closureScope *Scope,
	outerScope *Scope,
	retType *Type,
	allowed map[string]*CaptureInfo,
	fnInfo *FuncInfo,
) {
	prevFunc := state.currentFunc
	prevScope := state.currentScope
	prevLoop := state.loopDepth
	prevLabels := state.loopLabels

	state.currentFunc = fnInfo
	state.currentScope = closureScope
	state.loopDepth = 0
	state.loopLabels = nil
	state.closureStack = append(state.closureStack, &closureContext{
		lit:      lit,
		allowed:  allowed,
		outerTop: outerScope,
		fnInfo:   fnInfo,
	})

	if lit.Body != nil {
		state.checkBlockStatements(lit.Body, closureScope)

		if !retType.IsVoid() && !retType.IsInvalid() && !definitelyReturns(lit.Body) {
			state.reportError(
				diagCodeMissingReturn,
				"missing return at end of anonymous function",
				fmt.Sprintf("function must return `%s` on all paths", retType.String()),
				"",
				lit.Span(),
			)
		}
	}

	state.closureStack = state.closureStack[:len(state.closureStack)-1]
	state.currentFunc = prevFunc
	state.currentScope = prevScope
	state.loopDepth = prevLoop
	state.loopLabels = prevLabels
}

func (state *analyzer) checkImplicitClosureCapture(ident *ast.IdentExpr) bool {
	if len(state.closureStack) == 0 {
		return false
	}

	ctx := state.closureStack[len(state.closureStack)-1]
	if outerSym, ok := ctx.outerTop.Lookup(ident.Name); ok && !outerSym.IsGlobal &&
		(outerSym.Kind == SymVar || outerSym.Kind == SymConst || outerSym.Kind == SymParam) {
		state.reportError(
			diagCodeImplicitCapture,
			fmt.Sprintf("cannot implicitly capture outer variable `%s` in closure", ident.Name),
			"implicit capture is forbidden",
			fmt.Sprintf("add `[%s]` or `[&%s]` to the closure capture list", ident.Name, ident.Name),
			ident.Span(),
		)

		return true
	}

	return false
}

func (state *analyzer) checkSelectorExprWithExpected(sel *ast.SelectorExpr, expected *Type) *Type {
	baseType := state.checkExpr(sel.BaseExpr)
	if baseType.IsInvalid() || !sel.Member.IsValid() {
		return state.types.Invalid()
	}

	if baseType.Kind == TypeModule {
		return state.checkModuleSelector(sel, baseType.ModuleID)
	}

	if baseType.Kind == TypeMeta && baseType.MetaTarget != nil {
		return state.checkMetaSelector(sel, baseType.MetaTarget, expected)
	}

	if baseType.Kind == TypeTrait && baseType.Trait != nil {
		return state.checkTraitSelector(sel, baseType.Trait)
	}

	if structInfo := derefStructInfo(baseType); structInfo != nil {
		return state.checkStructFieldSelector(sel, structInfo)
	}

	state.reportError(
		diagCodeUndefinedSymbol,
		fmt.Sprintf("type `%s` has no member `%s`", baseType.String(), sel.Member.Name),
		"cannot select member on this type",
		"",
		sel.Member.Span,
	)

	return state.types.Invalid()
}

func derefStructInfo(typ *Type) *StructInfo {
	if typ.IsPointer() && typ.PtrElem != nil && typ.PtrElem.Kind == TypeStruct {
		return typ.PtrElem.Struct
	}

	if typ.Kind == TypeStruct {
		return typ.Struct
	}

	return nil
}

func (state *analyzer) checkMetaSelector(sel *ast.SelectorExpr, targetType *Type, expected *Type) *Type {
	if typ, handled := state.checkEnumMetaSelector(sel, targetType, expected); handled {
		return typ
	}

	if typ, handled := state.checkInherentMetaSelector(sel, targetType); handled {
		return typ
	}

	if targetType.IsInt() {
		if builtinID, ok := lookupIntAssocBuiltin(sel.Member.Name); ok {
			sym := newBaseSymbol(0, SymBuiltinFunc, sel.Member.Name, NoModuleID, zeroSpan())
			sym.Type = state.types.MetaType(targetType)
			sym.Builtin = builtinID
			state.currentMod.Info.Uses[sel] = sym

			return state.types.MetaType(targetType)
		}
	}

	state.reportError(
		diagCodeUndefinedSymbol,
		fmt.Sprintf("type `%s` has no associated item `%s`", targetType.String(), sel.Member.Name),
		"unknown associated item",
		"",
		sel.Member.Span,
	)

	return state.types.Invalid()
}

func (state *analyzer) checkEnumMetaSelector(sel *ast.SelectorExpr, targetType, expected *Type) (*Type, bool) {
	if !targetType.IsEnum() || targetType.Enum == nil {
		return nil, false
	}

	enumType := resolveExpectedEnumType(targetType, expected)

	variant, found := enumType.Enum.Variant(sel.Member.Name)
	if !found {
		return nil, false
	}

	state.currentMod.Info.EnumValues[sel] = variant

	if len(variant.Fields) == 0 {
		return enumType, true
	}

	return state.types.MetaType(enumType), true
}

func resolveExpectedEnumType(targetType, expected *Type) *Type {
	if len(targetType.Enum.TypeParams) > 0 && targetType.ContainsTypeParam() &&
		expected != nil && expected.IsEnum() && expected.Enum != nil &&
		expected.Enum.Origin == targetType.Enum.Origin {
		return expected
	}

	return targetType
}

func (state *analyzer) checkInherentMetaSelector(sel *ast.SelectorExpr, targetType *Type) (*Type, bool) {
	sym, _, bindings := state.program.LookupInherentMethod(targetType, sel.Member.Name)
	if sym == nil {
		return nil, false
	}

	if sym.Module != state.currentMod.ID && !sym.Public {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("method `%s.%s` is private", targetType.String(), sel.Member.Name),
			"not marked `public`",
			"",
			sel.Member.Span,
		)

		return state.types.Invalid(), true
	}

	state.currentMod.Info.Uses[sel] = sym

	return state.types.Substitute(sym.Type, bindings), true
}

func (state *analyzer) checkTraitSelector(sel *ast.SelectorExpr, traitInfo *TraitInfo) *Type {
	method, found := traitInfo.Method(sel.Member.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("trait `%s` has no method `%s`", traitInfo.Name, sel.Member.Name),
			"unknown trait method",
			"",
			sel.Member.Span,
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.Uses[sel] = method.Symbol

	return method.Symbol.Type
}

func lookupIntAssocBuiltin(name string) (BuiltinID, bool) {
	switch name {
	case "try_from":
		return BuiltinIntTryFrom, true
	case "truncate":
		return BuiltinIntTruncate, true
	case "bit_cast":
		return BuiltinIntBitCast, true
	default:
		return BuiltinNone, false
	}
}

func lookupIntInstanceBuiltin(name string) (BuiltinID, bool) {
	switch name {
	case "wrapping_add":
		return BuiltinIntWrappingAdd, true
	case "wrapping_sub":
		return BuiltinIntWrappingSub, true
	case "wrapping_mul":
		return BuiltinIntWrappingMul, true
	case "saturating_add":
		return BuiltinIntSaturatingAdd, true
	case "saturating_sub":
		return BuiltinIntSaturatingSub, true
	case "checked_add":
		return BuiltinIntCheckedAdd, true
	case "checked_sub":
		return BuiltinIntCheckedSub, true
	case "checked_mul":
		return BuiltinIntCheckedMul, true
	default:
		return BuiltinNone, false
	}
}

func (state *analyzer) ensureStdModule(modPath string) (*Module, bool) {
	if existing, ok := state.program.ModuleByPath(modPath); ok {
		return existing, true
	}

	if state.loader == nil {
		return nil, false
	}

	prevOrderedLen := len(state.loader.ordered)

	targetID, err := state.loader.resolveModule(modPath, zeroSpan())
	if err != nil || !targetID.IsValid() {
		return nil, false
	}

	newMods := state.loader.ordered[prevOrderedLen:]
	state.program.Modules = state.loader.ordered
	state.program.ModulesByID = state.loader.byID

	savedMod := state.currentMod
	savedFunc := state.currentFunc
	savedScope := state.currentScope
	savedImpl := state.currentImpl
	savedTrait := state.currentTrait
	savedSelf := state.currentSelf
	savedLoop := state.loopDepth
	savedLabels := state.loopLabels

	for _, mod := range newMods {
		if mod.ID != BuiltinModuleID && mod.AST != nil {
			state.analyzeModule(mod)
		}
	}

	state.currentMod = savedMod
	state.currentFunc = savedFunc
	state.currentScope = savedScope
	state.currentImpl = savedImpl
	state.currentTrait = savedTrait
	state.currentSelf = savedSelf
	state.loopDepth = savedLoop
	state.loopLabels = savedLabels

	return state.program.ModulesByID[targetID], true
}

func (state *analyzer) ensureStdOptionType(elemType *Type) *Type {
	optMod, ok := state.ensureStdModule("std.option")
	if !ok {
		return state.types.Invalid()
	}

	optSym, found := optMod.Scope.LookupLocal(typeNameOption)
	if !found || optSym.Type == nil {
		return state.types.Invalid()
	}

	return state.types.InstantiateEnum(optSym.Type, []*Type{elemType})
}

func (state *analyzer) checkDistinctCastCall(call *ast.CallExpr, targetType *Type) *Type {
	argTypes := state.evaluateCallArgs(call)

	castParams := []*ParamInfo{
		{Name: paramNameValue, Type: targetType, Span: zeroSpan()},
	}
	countMatch := state.checkArgCount(call, 1, targetType.String())
	state.checkNamedArgLabels(call, castParams, targetType.String())

	if countMatch && !argTypes[0].IsInvalid() {
		srcType := argTypes[0]
		if !state.isDistinctCastCompatible(targetType, srcType) {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("cannot convert `%s` to `%s`", srcType.String(), targetType.String()),
				"incompatible distinct type conversion",
				"",
				call.Args[0].Value.Span(),
			)
		}
	}

	callInfo := newBaseCallInfo(CallDistinctCast, targetType)
	callInfo.TargetType = targetType
	state.currentMod.Info.Calls[call] = callInfo

	return targetType
}

func (state *analyzer) isDistinctCastCompatible(targetType, srcType *Type) bool {
	if targetType.IsDistinct() && targetType.Distinct != nil &&
		state.types.Identical(targetType.Distinct.Underlying, srcType) {
		return true
	}

	return srcType.IsDistinct() && srcType.Distinct != nil &&
		state.types.Identical(srcType.Distinct.Underlying, targetType)
}

func (state *analyzer) checkEnumVariantCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	enumType *Type,
	variant *VariantInfo,
	expected *Type,
) *Type {
	argTypes := state.evaluateCallArgs(call)
	countMatch := state.checkArgCount(call, len(variant.Fields), enumType.Enum.Name+"."+variant.Name)
	state.checkNamedArgLabels(call, variant.Fields, enumType.Enum.Name+"."+variant.Name)

	concreteEnum, resolvedVariant := state.inferEnumVariantType(call, enumType, variant, argTypes, expected)

	if countMatch && !concreteEnum.ContainsTypeParam() {
		state.checkFuncArgTypes(call, resolvedVariant.Fields, argTypes, nil)
	}

	state.currentMod.Info.ExprTypes[sel] = concreteEnum

	callInfo := newBaseCallInfo(CallEnumCtor, concreteEnum)
	callInfo.TargetType = concreteEnum
	callInfo.EnumVariant = resolvedVariant
	state.currentMod.Info.Calls[call] = callInfo

	return concreteEnum
}

func (state *analyzer) inferEnumVariantType(
	call *ast.CallExpr,
	enumType *Type,
	variant *VariantInfo,
	argTypes []*Type,
	expected *Type,
) (*Type, *VariantInfo) {
	if len(enumType.Enum.TypeParams) == 0 || !enumType.ContainsTypeParam() {
		return enumType, variant
	}

	bindings := make(map[*Type]*Type, len(enumType.Enum.TypeParams))

	limit := min(len(argTypes), len(variant.Fields))
	for idx := range limit {
		state.unifyTypeParam(variant.Fields[idx].Type, argTypes[idx], bindings, call.Args[idx].Value.Span())
	}

	fillEnumBindingsFromExpected(enumType.Enum, expected, bindings)

	typeArgs, allResolved := state.collectEnumVariantTypeArgs(call, enumType.Enum, variant, bindings)
	if !allResolved {
		return enumType, variant
	}

	concreteEnum := state.types.InstantiateEnum(enumType.Enum.Origin.Type, typeArgs)
	resolvedVariant, _ := concreteEnum.Enum.Variant(variant.Name)

	return concreteEnum, resolvedVariant
}

func fillEnumBindingsFromExpected(enumInfo *EnumInfo, expected *Type, bindings map[*Type]*Type) {
	if expected == nil || !expected.IsEnum() || expected.Enum == nil || expected.Enum.Origin != enumInfo.Origin {
		return
	}

	for idx, typeParam := range enumInfo.TypeParams {
		if _, exists := bindings[typeParam]; !exists && idx < len(expected.Enum.TypeArgs) {
			bindings[typeParam] = expected.Enum.TypeArgs[idx]
		}
	}
}

func (state *analyzer) collectEnumVariantTypeArgs(
	call *ast.CallExpr,
	enumInfo *EnumInfo,
	variant *VariantInfo,
	bindings map[*Type]*Type,
) ([]*Type, bool) {
	typeArgs := make([]*Type, len(enumInfo.TypeParams))
	allResolved := true

	for idx, typeParam := range enumInfo.TypeParams {
		bound, ok := bindings[typeParam]
		if !ok {
			state.reportError(
				diagCodeCannotInferTypeParam,
				fmt.Sprintf("cannot infer type parameter `%s` for `%s.%s`", typeParam.Name, enumInfo.Name, variant.Name),
				"missing type argument",
				"",
				call.Span(),
			)

			allResolved = false

			continue
		}

		typeArgs[idx] = bound
	}

	return typeArgs, allResolved
}

func (state *analyzer) checkMethodCallExpr(call *ast.CallExpr, sel *ast.SelectorExpr, expected *Type) (*Type, bool) {
	baseType := state.checkExpr(sel.BaseExpr)
	if !isMethodCallableBase(baseType) {
		return nil, false
	}

	methodName := sel.Member.Name

	if retType, handled := state.checkBuiltinInstanceMethod(call, sel, baseType, methodName); handled {
		return retType, true
	}

	derefBase := baseType
	if baseType.IsPointer() {
		derefBase = baseType.PtrElem
	}

	if derefBase.Kind == TypeTypeParam {
		if retTyp, ok := state.checkTypeParamMethodCall(call, sel, baseType, derefBase, methodName); ok {
			return retTyp, true
		}
	}

	if mSym, impl, implBindings := state.program.LookupInherentMethod(derefBase, methodName); mSym != nil {
		return state.checkResolvedMethodCall(call, sel, baseType, mSym, impl, implBindings, expected), true
	}

	if mSym, impl, implBindings := state.lookupTraitMethodForType(derefBase, methodName); mSym != nil {
		return state.checkResolvedMethodCall(call, sel, baseType, mSym, impl, implBindings, expected), true
	}

	return nil, false
}

func isMethodCallableBase(baseType *Type) bool {
	return !baseType.IsInvalid() && baseType.Kind != TypeModule &&
		baseType.Kind != TypeMeta && baseType.Kind != TypeTrait
}

func (state *analyzer) checkBuiltinInstanceMethod(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	baseType *Type,
	methodName string,
) (*Type, bool) {
	if baseType.IsInt() {
		if builtinID, ok := lookupIntInstanceBuiltin(methodName); ok {
			return state.checkIntInstanceMethodCall(call, sel, baseType, builtinID), true
		}
	}

	if baseType.IsSlice() && methodName == "iter" {
		return state.checkSliceIterCall(call, sel, baseType), true
	}

	return nil, false
}

func (state *analyzer) lookupTraitMethodForType(
	derefBase *Type,
	methodName string,
) (*Symbol, *ImplInfo, map[*Type]*Type) {
	for _, impl := range state.program.Impls {
		if impl.Trait == nil {
			continue
		}

		mSym, exists := impl.Methods[methodName]
		if !exists {
			continue
		}

		var implBindings map[*Type]*Type

		matched := state.types.Identical(impl.Target, derefBase)
		if !matched && len(impl.TypeParams) > 0 {
			implBindings = make(map[*Type]*Type)
			matched = matchTypePattern(state.types, impl.Target, derefBase, implBindings)
		}

		if matched {
			return mSym, impl, implBindings
		}
	}

	return nil, nil, nil
}

func (state *analyzer) checkIntAssocMethodCall(
	call *ast.CallExpr,
	targetInt *Type,
	builtinID BuiltinID,
) *Type {
	argTypes := state.evaluateCallArgs(call)
	params := []*ParamInfo{{Name: paramNameValue, Type: targetInt, Span: zeroSpan()}}
	countMatch := state.checkArgCount(call, 1, targetInt.String()+"."+builtinID.String())
	state.checkNamedArgLabels(call, params, targetInt.String()+"."+builtinID.String())

	var srcType *Type
	if countMatch && len(argTypes) == 1 {
		srcType = argTypes[0]
		if !srcType.IsInvalid() && !srcType.IsInt() {
			msg := fmt.Sprintf(
				"`%s.%s` expects an integer argument, found `%s`",
				targetInt.String(),
				builtinID.String(),
				srcType.String(),
			)
			state.reportError(diagCodeTypeMismatch, msg, "expected integer", "", call.Args[0].Value.Span())
		}

		if builtinID == BuiltinIntBitCast && !srcType.IsInvalid() && srcType.IsInt() &&
			srcType.IntKind.BitWidth() != targetInt.IntKind.BitWidth() {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("`bit_cast` requires equal bit widths: `%s` vs `%s`", srcType.String(), targetInt.String()),
				"mismatched bit width",
				"",
				call.Args[0].Value.Span(),
			)
		}
	}

	retType := targetInt
	if builtinID == BuiltinIntTryFrom {
		retType = state.ensureStdOptionType(targetInt)
	}

	callInfo := newBaseCallInfo(CallBuiltin, retType)
	callInfo.Builtin = builtinID
	callInfo.TargetType = targetInt
	callInfo.TypeArgs = []*Type{srcType, targetInt}
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) checkIntInstanceMethodCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	intType *Type,
	builtinID BuiltinID,
) *Type {
	argTypes := state.evaluateCallArgs(call)
	params := []*ParamInfo{{Name: "other", Type: intType, Span: zeroSpan()}}
	countMatch := state.checkArgCount(call, 1, intType.String()+"."+builtinID.String())
	state.checkNamedArgLabels(call, params, intType.String()+"."+builtinID.String())

	if countMatch {
		state.checkFuncArgTypes(call, params, argTypes, nil)
	}

	retType := intType
	if builtinID == BuiltinIntCheckedAdd || builtinID == BuiltinIntCheckedSub || builtinID == BuiltinIntCheckedMul {
		retType = state.ensureStdOptionType(intType)
	}

	callInfo := newBaseCallInfo(CallBuiltin, retType)
	callInfo.Builtin = builtinID
	callInfo.TargetType = intType
	callInfo.Receiver = sel.BaseExpr
	callInfo.TypeArgs = []*Type{intType}
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) checkSliceIterCall(call *ast.CallExpr, sel *ast.SelectorExpr, sliceType *Type) *Type {
	state.checkArgCount(call, 0, "iter")

	iterMod, ok := state.ensureStdModule("std.iter")
	if !ok {
		state.reportError(
			diagCodeUndefinedSymbol,
			"`std.iter` module is not loaded for `.iter()`",
			"missing `std.iter`",
			"add `import std.iter;`",
			sel.Member.Span,
		)

		return state.types.Invalid()
	}

	fromSliceSym, found := iterMod.Scope.LookupLocal("from_slice")
	if !found || fromSliceSym.Type == nil || fromSliceSym.Type.Func == nil {
		return state.types.Invalid()
	}

	elemType := sliceType.SliceElem
	typeArgs := []*Type{elemType}
	bindings := buildTypeBindings(fromSliceSym.Type.Func.TypeParams, typeArgs)
	retType := state.types.Substitute(fromSliceSym.Type.Func.Return, bindings)
	instID := state.recordInstantiation(fromSliceSym, typeArgs, call.Span())

	callInfo := newBaseCallInfo(CallFunc, retType)
	callInfo.Target = fromSliceSym
	callInfo.Receiver = sel.BaseExpr
	callInfo.TypeArgs = typeArgs
	callInfo.Instantiation = instID
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) checkTypeParamMethodCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	baseType *Type,
	typeParam *Type,
	methodName string,
) (*Type, bool) {
	for _, bound := range state.boundsForTypeParam(typeParam) {
		if bound.Trait == nil {
			continue
		}

		traitMethod, found := bound.Trait.Method(methodName)
		if !found {
			continue
		}

		retType := state.checkBoundTraitMethodCall(call, sel, baseType, typeParam, bound, traitMethod, methodName)

		return retType, true
	}

	return nil, false
}

func (state *analyzer) checkBoundTraitMethodCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	baseType *Type,
	typeParam *Type,
	bound *TraitBoundInfo,
	traitMethod *TraitMethodInfo,
	methodName string,
) *Type {
	fnType := traitMethod.Symbol.Type.Func
	argTypes := state.evaluateCallArgs(call)
	paramsNoSelf, autoAddr, autoDeref := state.adaptTraitMethodReceiver(sel, baseType, fnType)

	state.checkArgCount(call, len(paramsNoSelf), bound.Trait.Name+"."+methodName)
	state.checkNamedArgLabels(call, paramsNoSelf, bound.Trait.Name+"."+methodName)

	bindings := buildSelfParamBindings(fnType, typeParam)
	retType := state.substituteTraitAssoc(fnType.Return, bound, bindings)

	if len(argTypes) == len(paramsNoSelf) {
		state.checkTraitMethodArgs(call, paramsNoSelf, argTypes, bound, bindings)
	}

	callInfo := newBaseCallInfo(CallTraitMethod, retType)
	callInfo.Target = traitMethod.Symbol
	callInfo.Receiver = sel.BaseExpr
	callInfo.AutoAddr = autoAddr
	callInfo.AutoDeref = autoDeref
	callInfo.Trait = bound.Trait
	callInfo.TraitMethod = methodName
	callInfo.TraitSelfType = typeParam
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) adaptTraitMethodReceiver(
	sel *ast.SelectorExpr,
	baseType *Type,
	fnType *FuncTypeInfo,
) ([]*ParamInfo, bool, bool) {
	hasSelf := len(fnType.Params) > 0 && fnType.Params[0].Name == "self"
	if !hasSelf {
		return fnType.Params, false, false
	}

	autoAddr, autoDeref := state.checkReceiverAdaptation(
		sel.BaseExpr,
		baseType,
		fnType.Params[0].Type,
		sel.Member.Span,
	)

	return fnType.Params[1:], autoAddr, autoDeref
}

func buildSelfParamBindings(fnType *FuncTypeInfo, selfReplacement *Type) map[*Type]*Type {
	bindings := make(map[*Type]*Type)
	for _, param := range fnType.Params {
		collectSelfParam(param.Type, selfReplacement, bindings)
	}

	collectSelfParam(fnType.Return, selfReplacement, bindings)

	return bindings
}

func (state *analyzer) checkTraitMethodArgs(
	call *ast.CallExpr,
	params []*ParamInfo,
	argTypes []*Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) {
	for idx, param := range params {
		want := state.substituteTraitAssoc(param.Type, bound, bindings)
		if !state.types.Assignable(want, argTypes[idx]) {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("argument `%s` expects `%s`, found `%s`", param.Name, want.String(), argTypes[idx].String()),
				"mismatched argument type",
				"",
				call.Args[idx].Value.Span(),
			)
		}
	}
}

func collectSelfParam(typ *Type, replacement *Type, bindings map[*Type]*Type) {
	if typ == nil {
		return
	}

	switch typ.Kind {
	case TypeTypeParam:
		if typ.Name == typeNameSelf {
			bindings[typ] = replacement
		}
	case TypePointer:
		collectSelfParam(typ.PtrElem, replacement, bindings)
	case TypeSlice:
		collectSelfParam(typ.SliceElem, replacement, bindings)
	case TypeEnum:
		collectEnumSelfParam(typ.Enum, replacement, bindings)
	case TypeStruct:
		collectStructSelfParam(typ.Struct, replacement, bindings)
	case TypeInvalid, TypeVoid, TypeBool, TypeInt, TypeFloat,
		TypeArray, TypeDistinct, TypeFunc, TypeTrait, TypeModule, TypeMeta:
		return
	}
}

func collectEnumSelfParam(info *EnumInfo, replacement *Type, bindings map[*Type]*Type) {
	if info != nil {
		collectSelfParamList(info.TypeArgs, replacement, bindings)
	}
}

func collectStructSelfParam(info *StructInfo, replacement *Type, bindings map[*Type]*Type) {
	if info != nil {
		collectSelfParamList(info.TypeArgs, replacement, bindings)
	}
}

func collectSelfParamList(types []*Type, replacement *Type, bindings map[*Type]*Type) {
	for _, arg := range types {
		collectSelfParam(arg, replacement, bindings)
	}
}

func (state *analyzer) substituteTraitAssoc(
	typ *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) *Type {
	if typ == nil {
		return nil
	}

	if concrete, ok := lookupBoundAssocType(typ, bound); ok {
		return concrete
	}

	if typ.Kind == TypeEnum && typ.Enum != nil && len(typ.Enum.TypeArgs) > 0 {
		return state.substituteTraitAssocEnum(typ, bound, bindings)
	}

	return state.types.Substitute(typ, bindings)
}

func lookupBoundAssocType(typ *Type, bound *TraitBoundInfo) (*Type, bool) {
	if typ.Kind != TypeTypeParam || bound == nil || bound.AssocConstraints == nil {
		return nil, false
	}

	assocName, hasPrefix := strings.CutPrefix(typ.Name, "Self.")
	if !hasPrefix {
		return nil, false
	}

	concrete, ok := bound.AssocConstraints[assocName]

	return concrete, ok
}

func (state *analyzer) substituteTraitAssocEnum(
	typ *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) *Type {
	nextArgs := make([]*Type, len(typ.Enum.TypeArgs))
	changed := false

	for idx, arg := range typ.Enum.TypeArgs {
		sub := state.substituteTraitAssoc(arg, bound, bindings)
		nextArgs[idx] = sub

		if sub != arg {
			changed = true
		}
	}

	if changed && typ.Enum.Origin != nil && typ.Enum.Origin.Type != nil {
		return state.types.InstantiateEnum(typ.Enum.Origin.Type, nextArgs)
	}

	return state.types.Substitute(typ, bindings)
}

func (state *analyzer) checkResolvedMethodCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	baseType *Type,
	mSym *Symbol,
	impl *ImplInfo,
	implBindings map[*Type]*Type,
	expected *Type,
) *Type {
	if !state.validateMethodCallTarget(mSym, sel.Member.Span) {
		return state.types.Invalid()
	}

	fnType := mSym.Type.Func
	selfParamType := state.types.Substitute(fnType.Params[0].Type, implBindings)
	autoAddr, autoDeref := state.checkReceiverAdaptation(sel.BaseExpr, baseType, selfParamType, sel.Member.Span)

	paramsNoSelf := fnType.Params[1:]
	argTypes := state.evaluateCallArgs(call)
	countMatch := state.checkArgCount(call, len(paramsNoSelf), mSym.Name)
	state.checkNamedArgLabels(call, paramsNoSelf, mSym.Name)

	bindings, allResolvedTypeArgs, typeArgsOK := state.bindMethodTypeArgs(
		call,
		mSym,
		fnType,
		impl,
		implBindings,
		paramsNoSelf,
		argTypes,
		expected,
	)

	if countMatch && typeArgsOK {
		state.checkFuncArgTypes(call, paramsNoSelf, argTypes, bindings)
		state.checkCallBounds(fnType.Bounds, bindings, call.Span())
	}

	retType := state.types.Substitute(fnType.Return, bindings)
	instID := state.maybeRecordMethodInstantiation(call, mSym, allResolvedTypeArgs, typeArgsOK)

	callInfo := newBaseCallInfo(CallFunc, retType)
	callInfo.Target = mSym
	callInfo.Receiver = sel.BaseExpr
	callInfo.AutoAddr = autoAddr
	callInfo.AutoDeref = autoDeref
	callInfo.TypeArgs = allResolvedTypeArgs
	callInfo.Instantiation = instID
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) validateMethodCallTarget(mSym *Symbol, memberSpan source.Span) bool {
	if mSym.Module != state.currentMod.ID && !mSym.Public {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("method `%s` is private", mSym.Name),
			"not marked `public`",
			"",
			memberSpan,
		)

		return false
	}

	fnType := mSym.Type.Func
	if len(fnType.Params) == 0 || fnType.Params[0].Name != "self" {
		state.reportError(
			diagCodeNotCallable,
			fmt.Sprintf("`%s` is an associated function, not a method", mSym.Name),
			"call it on the type instead",
			"",
			memberSpan,
		)

		return false
	}

	return true
}

func (state *analyzer) bindMethodTypeArgs(
	call *ast.CallExpr,
	mSym *Symbol,
	fnType *FuncTypeInfo,
	impl *ImplInfo,
	implBindings map[*Type]*Type,
	paramsNoSelf []*ParamInfo,
	argTypes []*Type,
	expected *Type,
) (map[*Type]*Type, []*Type, bool) {
	implTPCount := 0
	if impl != nil {
		implTPCount = len(impl.TypeParams)
	}

	methodTypeParams := fnType.TypeParams[implTPCount:]
	bindings := make(map[*Type]*Type, len(fnType.TypeParams))
	maps.Copy(bindings, implBindings)

	typeArgsOK := state.resolveMethodTypeParams(
		call,
		mSym,
		fnType,
		methodTypeParams,
		paramsNoSelf,
		argTypes,
		expected,
		bindings,
	)

	allResolvedTypeArgs := make([]*Type, len(fnType.TypeParams))

	for idx, typeParam := range fnType.TypeParams {
		if bound, ok := bindings[typeParam]; ok {
			allResolvedTypeArgs[idx] = bound
		} else {
			allResolvedTypeArgs[idx] = typeParam
		}
	}

	return bindings, allResolvedTypeArgs, typeArgsOK
}

func (state *analyzer) resolveMethodTypeParams(
	call *ast.CallExpr,
	mSym *Symbol,
	fnType *FuncTypeInfo,
	methodTypeParams []*Type,
	paramsNoSelf []*ParamInfo,
	argTypes []*Type,
	expected *Type,
	bindings map[*Type]*Type,
) bool {
	if len(call.TypeArgs) > 0 {
		return state.bindExplicitMethodTypeArgs(call, mSym.Name, methodTypeParams, bindings)
	}

	if len(methodTypeParams) == 0 {
		return true
	}

	limit := min(len(argTypes), len(paramsNoSelf))
	for idx := range limit {
		state.unifyTypeParam(paramsNoSelf[idx].Type, argTypes[idx], bindings, call.Args[idx].Value.Span())
	}

	if expected != nil {
		state.unifyTypeParam(fnType.Return, expected, bindings, call.Span())
	}

	state.inferTypeParamsFromBounds(fnType.Bounds, bindings, call.Span())

	typeArgsOK := true

	for _, typeParam := range methodTypeParams {
		if _, ok := bindings[typeParam]; !ok {
			state.reportError(
				diagCodeCannotInferTypeParam,
				fmt.Sprintf("cannot infer type parameter `%s` in call to `%s`", typeParam.Name, mSym.Name),
				"missing type argument",
				"",
				call.Span(),
			)

			typeArgsOK = false
		}
	}

	return typeArgsOK
}

func (state *analyzer) bindExplicitMethodTypeArgs(
	call *ast.CallExpr,
	methodName string,
	methodTypeParams []*Type,
	bindings map[*Type]*Type,
) bool {
	if len(call.TypeArgs) != len(methodTypeParams) {
		msg := fmt.Sprintf(
			"method `%s` expects %d type argument(s), got %d",
			methodName,
			len(methodTypeParams),
			len(call.TypeArgs),
		)
		state.reportError(diagCodeWrongArgCount, msg, "wrong number of type arguments", "", call.Span())

		return false
	}

	for idx, typeParam := range methodTypeParams {
		bindings[typeParam] = state.resolveValueTypeExpr(call.TypeArgs[idx], state.currentScope)
	}

	return true
}

func (state *analyzer) maybeRecordMethodInstantiation(
	call *ast.CallExpr,
	mSym *Symbol,
	allResolvedTypeArgs []*Type,
	typeArgsOK bool,
) InstantiationID {
	if !typeArgsOK || len(allResolvedTypeArgs) == 0 {
		return NoInstantiationID
	}

	if slices.ContainsFunc(allResolvedTypeArgs, func(typ *Type) bool { return typ.ContainsTypeParam() }) {
		return NoInstantiationID
	}

	return state.recordInstantiation(mSym, allResolvedTypeArgs, call.Span())
}

func (state *analyzer) checkReceiverAdaptation(
	recvExpr ast.Expr,
	actualType *Type,
	wantSelfType *Type,
	span source.Span,
) (bool, bool) {
	if wantSelfType.IsPointer() {
		return state.checkPointerReceiverAdaptation(recvExpr, actualType, wantSelfType, span)
	}

	if actualType.IsPointer() {
		return false, true
	}

	return false, false
}

func (state *analyzer) checkPointerReceiverAdaptation(
	recvExpr ast.Expr,
	actualType *Type,
	wantSelfType *Type,
	span source.Span,
) (bool, bool) {
	if actualType.IsPointer() {
		if !wantSelfType.PtrConst && actualType.PtrConst {
			state.reportError(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot call mutable receiver method on immutable pointer `%s`", actualType.String()),
				"receiver is immutable",
				"",
				span,
			)
		}

		return false, false
	}

	if !wantSelfType.PtrConst {
		if !state.isExprMutableAddressable(recvExpr) {
			state.reportError(
				diagCodeImmutableAssign,
				"cannot call mutable `*Self` method on immutable value",
				"receiver is immutable",
				"declare the binding with `var` instead of `const`",
				span,
			)
		}

		return true, false
	}

	return true, false
}

func (state *analyzer) inferTypeParamsFromBounds(
	bounds map[*Type][]*TraitBoundInfo,
	bindings map[*Type]*Type,
	span source.Span,
) {
	if len(bounds) == 0 {
		return
	}

	for range 2 {
		for typeParam, boundList := range bounds {
			concrete, ok := bindings[typeParam]
			if !ok || concrete == nil || concrete.IsInvalid() {
				continue
			}

			for _, bound := range boundList {
				state.inferFromSingleBound(concrete, bound, bindings, span)
			}
		}
	}
}

func (state *analyzer) inferFromSingleBound(
	concrete *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
	span source.Span,
) {
	if bound.Callable != nil && concrete.Kind == TypeFunc && concrete.Func != nil {
		if len(bound.Callable.Params) == len(concrete.Func.Params) {
			for idx, bp := range bound.Callable.Params {
				_ = state.unifyTypeParam(bp.Type, concrete.Func.Params[idx].Type, bindings, span)
			}
		}

		_ = state.unifyTypeParam(bound.Callable.Return, concrete.Func.Return, bindings, span)
	}

	if bound.Trait != nil && len(bound.AssocConstraints) > 0 && !concrete.ContainsTypeParam() {
		state.inferFromAssocConstraints(concrete, bound, bindings, span)
	}
}

func (state *analyzer) inferFromAssocConstraints(
	concrete *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
	span source.Span,
) {
	impl, implBindings := state.program.LookupTraitImpl(bound.Trait, concrete)
	if impl == nil {
		return
	}

	for assocName, wantType := range bound.AssocConstraints {
		if actualAssoc, ok := impl.AssocTypes[assocName]; ok {
			resolvedAssoc := state.types.Substitute(actualAssoc, implBindings)
			_ = state.unifyTypeParam(wantType, resolvedAssoc, bindings, span)
		}
	}
}

func (state *analyzer) substituteTraitBound(
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) *TraitBoundInfo {
	if bound == nil || len(bindings) == 0 {
		return bound
	}

	sub := &TraitBoundInfo{
		Trait:            bound.Trait,
		TypeArgs:         bound.TypeArgs,
		AssocConstraints: nil,
		Callable:         nil,
	}

	if len(bound.AssocConstraints) > 0 {
		sub.AssocConstraints = make(map[string]*Type, len(bound.AssocConstraints))
		for k, v := range bound.AssocConstraints {
			sub.AssocConstraints[k] = state.types.Substitute(v, bindings)
		}
	}

	if bound.Callable != nil {
		params := make([]*ParamInfo, len(bound.Callable.Params))
		for idx, param := range bound.Callable.Params {
			params[idx] = &ParamInfo{
				Name: param.Name,
				Type: state.types.Substitute(param.Type, bindings),
				Span: param.Span,
			}
		}

		sub.Callable = newFuncTypeInfo(nil, params, state.types.Substitute(bound.Callable.Return, bindings), nil)
	}

	return sub
}

func (state *analyzer) checkCallBounds(
	bounds map[*Type][]*TraitBoundInfo,
	bindings map[*Type]*Type,
	callSpan source.Span,
) {
	if len(bounds) == 0 {
		return
	}

	for typeParam, boundList := range bounds {
		concrete, ok := bindings[typeParam]
		if !ok || concrete == nil || concrete.IsInvalid() || concrete.ContainsTypeParam() {
			continue
		}

		for _, rawBound := range boundList {
			bound := state.substituteTraitBound(rawBound, bindings)
			if !state.satisfiesBound(concrete, bound) {
				state.reportError(
					diagCodeConstraintViolation,
					fmt.Sprintf("type `%s` does not satisfy %s", concrete.String(), describeTraitBound(bound)),
					"constraint not satisfied",
					"",
					callSpan,
				)
			}
		}
	}
}

func describeTraitBound(bound *TraitBoundInfo) string {
	if bound.Trait != nil {
		return fmt.Sprintf("trait `%s`", bound.Trait.Name)
	}

	if bound.Callable != nil {
		return fmt.Sprintf("callable `%s`", formatFuncType(bound.Callable))
	}

	return "trait constraint"
}

func (state *analyzer) checkTraitStaticCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	traitInfo *TraitInfo,
) *Type {
	traitMethod, found := traitInfo.Method(sel.Member.Name)
	if !found {
		return state.types.Invalid()
	}

	fnType := traitMethod.Symbol.Type.Func
	argTypes := state.evaluateCallArgs(call)
	countMatch := state.checkArgCount(call, len(fnType.Params), traitInfo.Name+"."+traitMethod.Name)
	state.checkNamedArgLabels(call, fnType.Params, traitInfo.Name+"."+traitMethod.Name)

	selfType := state.inferTraitStaticSelf(fnType, argTypes)

	if countMatch && !selfType.IsInvalid() && !selfType.ContainsTypeParam() && !state.typeHasTrait(selfType, traitInfo) {
		state.reportError(
			diagCodeConstraintViolation,
			fmt.Sprintf("type `%s` does not implement trait `%s`", selfType.String(), traitInfo.Name),
			"trait not implemented",
			"",
			call.Span(),
		)
	}

	bindings := buildSelfParamBindings(fnType, selfType)
	if countMatch {
		state.checkFuncArgTypes(call, fnType.Params, argTypes, bindings)
	}

	retType := state.types.Substitute(fnType.Return, bindings)

	callInfo := newBaseCallInfo(CallTraitMethod, retType)
	callInfo.Target = traitMethod.Symbol
	callInfo.Trait = traitInfo
	callInfo.TraitMethod = traitMethod.Name
	callInfo.TraitSelfType = selfType
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) inferTraitStaticSelf(fnType *FuncTypeInfo, argTypes []*Type) *Type {
	for idx, param := range fnType.Params {
		if idx < len(argTypes) && param.Type.Kind == TypeTypeParam && param.Type.Name == typeNameSelf {
			return argTypes[idx]
		}
	}

	return state.types.Invalid()
}

func (state *analyzer) checkIndirectCall(call *ast.CallExpr, fnType *FuncTypeInfo) *Type {
	argTypes := state.evaluateCallArgs(call)
	countMatch := state.checkArgCount(call, len(fnType.Params), "function")
	state.checkNamedArgLabels(call, fnType.Params, "function")

	if countMatch {
		state.checkFuncArgTypes(call, fnType.Params, argTypes, nil)
	}

	state.currentMod.Info.Calls[call] = newBaseCallInfo(CallIndirect, fnType.Return)

	return fnType.Return
}

func (state *analyzer) checkTypeParamCallable(call *ast.CallExpr, typeParam *Type) (*Type, bool) {
	for _, bound := range state.boundsForTypeParam(typeParam) {
		if bound.Callable != nil {
			return state.checkIndirectCall(call, bound.Callable), true
		}
	}

	return nil, false
}
