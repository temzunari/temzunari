package sema

import (
	"cmp"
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
	if typ, ok := state.evalControlExprWithExpected(expr, expected); ok {
		return typ
	}

	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.checkExprWithExpected(typed.Expr, expected)
	case *ast.CallExpr:
		return state.checkCallExprWithExpected(typed, expected)
	case *ast.SelectorExpr:
		return state.checkSelectorExprWithExpected(typed, expected)
	case *ast.LeadingDotExpr:
		return state.checkLeadingDotExpr(typed, expected)
	case *ast.TupleExpr:
		return state.checkTupleExpr(typed, expected)
	case *ast.RangeExpr:
		return state.checkRangeExpr(typed)
	default:
		return state.evalExprType(expr)
	}
}

func (state *analyzer) evalControlExprWithExpected(expr ast.Expr, expected *Type) (*Type, bool) {
	switch typed := expr.(type) {
	case *ast.IfExpr:
		return state.checkIfExpr(typed, expected), true
	case *ast.LabeledBlockExpr:
		return state.checkLabeledBlockExpr(typed, expected), true
	case *ast.IsExpr:
		return state.checkIsExpr(typed), true
	case *ast.LoopExpr:
		return state.checkLoopExpr(typed, expected), true
	case *ast.SwitchExpr:
		return state.checkSwitchExpr(typed, expected), true
	default:
		return nil, false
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
	if typ, ok := state.evalControlExprWithExpected(expr, nil); ok {
		return typ, true
	}

	switch typed := expr.(type) {
	case *ast.SliceExpr:
		return state.checkSliceExpr(typed), true
	case *ast.TypeInstExpr:
		return state.checkTypeInstExpr(typed), true
	case *ast.ArrayLitExpr:
		return state.checkArrayLitExpr(typed), true
	case *ast.FuncLitExpr:
		return state.checkFuncLitExpr(typed), true
	case *ast.LeadingDotExpr:
		return state.checkLeadingDotExpr(typed, nil), true
	case *ast.TupleExpr:
		return state.checkTupleExpr(typed, nil), true
	case *ast.RangeExpr:
		return state.checkRangeExpr(typed), true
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
	case *ast.SelectorExpr, *ast.IndexExpr, *ast.DerefExpr:
		if !state.isExprAddressable(target) {
			state.reportError(
				diagCodeInvalidOperator,
				"cannot take address of temporary value",
				"operand is not addressable",
				"",
				unary.Operand.Span(),
			)

			return state.types.Invalid()
		}

		if sel, ok := target.(*ast.SelectorExpr); ok && state.isPackedStructFieldAccess(sel) {
			state.reportError(
				diagCodePackedFieldAddr,
				fmt.Sprintf("cannot take address of field `%s` in `@packed` struct", sel.Member.Name),
				"taking a reference to an unaligned `@packed` field is forbidden",
				"copy the field value to a local variable instead",
				unary.Span(),
			)

			return state.types.Invalid()
		}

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

func (state *analyzer) isPackedStructFieldAccess(sel *ast.SelectorExpr) bool {
	if sel == nil {
		return false
	}

	baseType := state.currentMod.Info.ExprTypes[sel.BaseExpr]
	if baseType != nil && baseType.IsPointer() {
		baseType = baseType.PtrElem
	}

	if baseType == nil || baseType.Kind != TypeStruct || baseType.Struct == nil || baseType.Struct.Decl == nil {
		return false
	}

	return hasAttributeName(baseType.Struct.Decl.Attributes, "packed")
}

func (state *analyzer) isExprAddressable(expr ast.Expr) bool {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.isExprAddressable(typed.Expr)
	case *ast.IdentExpr:
		return state.isIdentAddressable(typed)
	case *ast.DerefExpr:
		ptrType := state.currentMod.Info.ExprTypes[typed.Target]

		return ptrType != nil && ptrType.IsPointer()
	case *ast.SelectorExpr:
		return state.isSelectorAddressable(typed)
	case *ast.IndexExpr:
		return state.isIndexAddressable(typed)
	default:
		return false
	}
}

func (state *analyzer) isIdentAddressable(ident *ast.IdentExpr) bool {
	sym, ok := state.currentMod.Info.Uses[ident]

	return ok && sym != nil && (sym.Kind == SymVar || sym.Kind == SymConst || sym.Kind == SymParam)
}

func (state *analyzer) isSelectorAddressable(sel *ast.SelectorExpr) bool {
	if sym, ok := state.currentMod.Info.Uses[sel]; ok && sym != nil && sym.IsGlobal {
		return true
	}

	baseType := state.currentMod.Info.ExprTypes[sel.BaseExpr]
	if baseType != nil && baseType.IsPointer() {
		return true
	}

	return state.isExprAddressable(sel.BaseExpr)
}

func (state *analyzer) isIndexAddressable(idx *ast.IndexExpr) bool {
	baseType := state.currentMod.Info.ExprTypes[idx.Target]
	if baseType != nil && (baseType.IsSlice() || baseType.IsPointer()) {
		return true
	}

	return state.isExprAddressable(idx.Target)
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

	if baseType.IsMultiPointer() {
		return !baseType.PtrConst
	}

	if baseType.IsArray() {
		return state.isExprMutableAddressable(idx.Target)
	}

	if state.currentMod.Info.IndexMutCalls[idx] != nil {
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
	if state.deferDepth > 0 {
		state.reportError(
			diagCodeInvalidTryOp,
			"operator `?` is not allowed inside `defer` or `errdefer`",
			"cannot propagate errors out of deferred statement",
			"",
			tryExpr.Span(),
		)

		return state.types.Invalid()
	}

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

	if isStdResultType(targetType) {
		return state.checkTryResultExpr(tryExpr, targetType, retType)
	}

	if isStdOptionType(targetType) {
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
	if !isStdResultType(retType) {
		state.reportErrorWithSecondary(
			diagCodeInvalidTryOp,
			fmt.Sprintf("`?` on `Result` requires enclosing function to return `Result`, found `%s`", retType.String()),
			"enclosing function does not return `Result`",
			"",
			tryExpr.Span(),
			state.currentFuncReturnSpan(),
			fmt.Sprintf("function returns `%s` here", retType.String()),
		)

		return state.types.Invalid()
	}

	enumInfo := targetType.Enum
	srcErr := enumInfo.TypeArgs[1]
	dstErr := retType.Enum.TypeArgs[1]

	if !state.types.Identical(srcErr, dstErr) {
		if !state.tryRecordFromConversion(tryExpr, srcErr, dstErr) {
			msg := fmt.Sprintf(
				"`?` error type `%s` does not match function return error type `%s`",
				srcErr.String(),
				dstErr.String(),
			)
			state.reportErrorWithSecondary(
				diagCodeTypeMismatch,
				msg,
				"mismatched error type",
				fmt.Sprintf("implement `From<%s>` for `%s` to convert automatically with `?`", srcErr.String(), dstErr.String()),
				tryExpr.Span(),
				state.currentFuncReturnSpan(),
				fmt.Sprintf("function returns `%s` here", retType.String()),
			)

			return state.types.Invalid()
		}
	}

	state.currentMod.Info.TryKinds[tryExpr] = targetType

	return enumInfo.TypeArgs[0]
}

func (state *analyzer) tryRecordFromConversion(tryExpr *ast.TryExpr, srcErr, dstErr *Type) bool {
	if state.program.BuiltinTraits == nil || state.program.BuiltinTraits.From == nil {
		return false
	}

	fromTrait := state.program.BuiltinTraits.From

	impl, implBindings := state.program.LookupTraitImplWithArgs(fromTrait, []*Type{srcErr}, dstErr)
	if impl == nil {
		return false
	}

	fromSym, ok := impl.Methods["from"]
	if !ok || fromSym == nil {
		return false
	}

	callInfo := newBaseCallInfo(CallTraitMethod, dstErr)
	callInfo.Target = fromSym
	callInfo.Trait = fromTrait
	callInfo.TraitArgs = []*Type{srcErr}
	callInfo.TraitMethod = "from"
	callInfo.TraitSelfType = dstErr

	if len(impl.TypeParams) > 0 {
		callInfo.ImplTypeArgs = resolveImplTypeArgSlice(impl.TypeParams, implBindings)
	}

	state.currentMod.Info.TryFromCalls[tryExpr] = callInfo

	return true
}

func (state *analyzer) checkTryOptionExpr(tryExpr *ast.TryExpr, targetType, retType *Type) *Type {
	if !isStdOptionType(retType) {
		state.reportErrorWithSecondary(
			diagCodeInvalidTryOp,
			fmt.Sprintf("`?` on `Option` requires enclosing function to return `Option`, found `%s`", retType.String()),
			"enclosing function does not return `Option`",
			"",
			tryExpr.Span(),
			state.currentFuncReturnSpan(),
			fmt.Sprintf("function returns `%s` here", retType.String()),
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.TryKinds[tryExpr] = targetType

	return targetType.Enum.TypeArgs[0]
}

func isStdOptionType(typ *Type) bool {
	return typ != nil && typ.IsEnum() && typ.Enum != nil &&
		typ.Enum.Name == typeNameOption &&
		typ.Enum.ModulePath == stdOptionPath &&
		len(typ.Enum.TypeArgs) == 1
}

func isStdResultType(typ *Type) bool {
	return typ != nil && typ.IsEnum() && typ.Enum != nil &&
		typ.Enum.Name == typeNameResult &&
		typ.Enum.ModulePath == stdResultPath &&
		len(typ.Enum.TypeArgs) == resultTypeArgCount
}

func resolveImplTypeArgSlice(typeParams []*Type, bindings map[*Type]*Type) []*Type {
	implArgs := make([]*Type, len(typeParams))

	for idx, tp := range typeParams {
		if bound, exists := bindings[tp]; exists {
			implArgs[idx] = bound
		} else {
			implArgs[idx] = tp
		}
	}

	return implArgs
}

func (state *analyzer) checkIndexExpr(idx *ast.IndexExpr) *Type {
	targetType := state.checkExpr(idx.Target)
	targetType = state.rejectNonValueType(targetType, idx.Target.Span())

	indexType := state.checkExpr(idx.Index)
	indexType = state.rejectNonValueType(indexType, idx.Index.Span())

	if targetType.IsInvalid() {
		return state.types.Invalid()
	}

	if elemType, isBuiltin := state.checkBuiltinIndexExpr(idx, targetType, indexType); isBuiltin {
		return elemType
	}

	if outType, ok := state.tryCheckIndexTraitExpr(idx, targetType, indexType); ok {
		return outType
	}

	state.reportError(
		diagCodeInvalidOperator,
		fmt.Sprintf("cannot index value of type `%s`", targetType.String()),
		"expected array, slice, multi-pointer `[*]T`, or type implementing `Index`",
		"",
		idx.Target.Span(),
	)

	return state.types.Invalid()
}

func (state *analyzer) checkBuiltinIndexExpr(idx *ast.IndexExpr, targetType, indexType *Type) (*Type, bool) {
	if !targetType.IsSlice() && !targetType.IsArray() && !targetType.IsMultiPointer() {
		return nil, false
	}

	if !indexType.IsInvalid() && (!indexType.IsInt() || indexType.IntKind != USize) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("index must have type `USize`, found `%s`", indexType.String()),
			"expected `USize`",
			"convert the index explicitly with `USize(value: ...)`",
			idx.Index.Span(),
		)
	}

	if targetType.IsSlice() {
		return targetType.SliceElem, true
	}

	if targetType.IsArray() {
		return targetType.ArrayElem, true
	}

	return targetType.PtrElem, true
}

func (state *analyzer) tryCheckIndexTraitExpr(idx *ast.IndexExpr, targetType, indexType *Type) (*Type, bool) {
	if state.program.BuiltinTraits == nil || state.program.BuiltinTraits.Index == nil || indexType.IsInvalid() {
		return nil, false
	}

	derefBase := targetType
	autoAddr := true

	if targetType.IsPointer() && !targetType.IsMultiPointer() && !targetType.IsDynPointer() {
		derefBase = targetType.PtrElem
		autoAddr = false
	}

	indexTrait := state.program.BuiltinTraits.Index

	impl, implBindings := state.program.LookupTraitImplWithArgs(indexTrait, []*Type{indexType}, derefBase)
	if impl == nil {
		return nil, false
	}

	rawOutput, hasOutput := impl.AssocTypes["Output"]
	if !hasOutput || rawOutput == nil {
		return state.types.Invalid(), true
	}

	outputType := state.types.Substitute(rawOutput, implBindings)
	indexSym := impl.Methods[paramNameIndex]

	callInfo := newBaseCallInfo(CallTraitMethod, state.types.Pointer(outputType, true))
	callInfo.Target = indexSym
	callInfo.Trait = indexTrait
	callInfo.TraitArgs = []*Type{indexType}
	callInfo.TraitMethod = paramNameIndex
	callInfo.TraitSelfType = derefBase
	callInfo.Receiver = idx.Target
	callInfo.AutoAddr = autoAddr
	state.currentMod.Info.IndexCalls[idx] = callInfo

	return outputType, true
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

	if targetType.IsMultiPointer() {
		if sliceExpr.Low == nil || sliceExpr.High == nil {
			state.reportError(
				diagCodeInvalidOperator,
				"slicing a multi-pointer `[*]T` requires explicit start and end bounds `[lo:hi]`",
				"missing slice bound",
				"specify both start and end bounds, e.g. `ptr[0usize:n]`",
				sliceExpr.Span(),
			)

			return state.types.Invalid()
		}

		return state.types.Slice(targetType.PtrElem, targetType.PtrConst)
	}

	if targetType.IsArray() {
		if !state.isExprAddressable(sliceExpr.Target) {
			state.reportError(
				diagCodeInvalidOperator,
				"cannot slice temporary array value",
				"array operand must be addressable",
				"bind the array to a local variable first",
				sliceExpr.Target.Span(),
			)

			return state.types.Invalid()
		}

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
		typeArgs[idx] = state.resolveTypeArgExpr(arg, state.currentScope)
	}

	base := targetType.MetaTarget
	if instType, ok := state.instantiateGenericMetaType(base, typeArgs, inst.TypeArgs, inst.Span()); ok {
		if instType.IsInvalid() {
			return state.types.Invalid()
		}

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

func (state *analyzer) instantiateGenericMetaType(
	base *Type,
	typeArgs []*Type,
	argASTs []ast.TypeExpr,
	span source.Span,
) (*Type, bool) {
	if base.Kind == TypeStruct && base.Struct != nil {
		if filled, ok := state.fillDefaultTypeArgs(base.Struct.TypeParams, typeArgs); ok {
			if !state.validateGenericTypeArgs(base.Struct.TypeParams, filled, argASTs, span) {
				return state.types.Invalid(), true
			}

			return state.types.InstantiateStruct(base, filled), true
		}
	}

	if base.IsEnum() && base.Enum != nil {
		if filled, ok := state.fillDefaultTypeArgs(base.Enum.TypeParams, typeArgs); ok {
			if !state.validateGenericTypeArgs(base.Enum.TypeParams, filled, argASTs, span) {
				return state.types.Invalid(), true
			}

			return state.types.InstantiateEnum(base, filled), true
		}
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

		if !state.checkAssignableExpr(arrType.ArrayElem, elemType, elem) {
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

func newClosureFuncInfo(
	closureSym *Symbol,
	lit *ast.FuncLitExpr,
	paramSyms, capSyms []*Symbol,
) *FuncInfo {
	return &FuncInfo{
		Symbol:        closureSym,
		Decl:          nil,
		Params:        paramSyms,
		Captures:      capSyms,
		OwnerImpl:     nil,
		IsClosure:     true,
		ClosureLit:    lit,
		IsExtern:      false,
		ExternABI:     "",
		ExternSymbol:  "",
		IsVariadic:    false,
		CanIgnoreUse:  false,
		IsTest:        false,
		ExpectTrap:    false,
		ExpectTrapMsg: "",
		IsBench:       false,
		IsFuzz:        false,
	}
}

func (state *analyzer) checkFuncLitExpr(lit *ast.FuncLitExpr) *Type {
	captures, allowed := state.resolveClosureCaptures(lit.Captures)

	outerScope := state.currentScope
	closureScope := state.newClosureScope()

	params := state.resolveFuncParams(lit.Params, closureScope)
	retScope := state.makeCaptureReturnScope(closureScope, params, state.currentMod.ID)

	retType := state.types.Void()
	if lit.ReturnType != nil {
		retType = state.resolveTypeExpr(lit.ReturnType, retScope)
	}

	fnType := state.types.NewFunc(&FuncTypeInfo{
		TypeParams:    nil,
		Params:        params,
		Return:        retType,
		ReturnCapture: state.extractTypeExprCapture(lit.ReturnType),
		Bounds:        nil,
		IsClosure:     len(captures) > 0,
		Captures:      captures,
		ExternABI:     "",
		IsVariadic:    false,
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

	fnInfo := newClosureFuncInfo(closureSym, lit, paramSyms, capSyms)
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
	prevBreaks := state.breakTargets

	state.currentFunc = fnInfo
	state.currentScope = closureScope
	state.loopDepth = 0
	state.loopLabels = nil
	state.breakTargets = nil
	state.closureStack = append(state.closureStack, &closureContext{
		lit:      lit,
		allowed:  allowed,
		outerTop: outerScope,
		fnInfo:   fnInfo,
	})

	if lit.Body != nil {
		state.checkBlockStatements(lit.Body, closureScope)

		if !retType.IsVoid() && !retType.IsInvalid() && !state.definitelyReturns(lit.Body) {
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
	state.breakTargets = prevBreaks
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

	return state.checkSelectorExprWithBase(sel, baseType, expected)
}

func (state *analyzer) checkSelectorExprWithBase(sel *ast.SelectorExpr, baseType, expected *Type) *Type {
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

	if targetType.IsFloat() {
		if builtinID, ok := lookupFloatAssocBuiltin(targetType.FloatKind, sel.Member.Name); ok {
			sym := newBaseSymbol(0, SymBuiltinFunc, sel.Member.Name, NoModuleID, zeroSpan())
			sym.Type = state.types.MetaType(targetType)
			sym.Builtin = builtinID
			state.currentMod.Info.Uses[sel] = sym

			return state.types.MetaType(targetType)
		}
	}

	if isUnsafeCellType(targetType) && sel.Member.Name == "new" {
		sym := newBaseSymbol(0, SymBuiltinFunc, sel.Member.Name, BuiltinModuleID, zeroSpan())
		sym.Type = state.types.MetaType(targetType)
		sym.Builtin = BuiltinUnsafeCellNew
		state.currentMod.Info.Uses[sel] = sym

		return state.types.MetaType(targetType)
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

func (state *analyzer) checkTupleExpr(expr *ast.TupleExpr, expected *Type) *Type {
	if len(expr.Elems) == 0 {
		return state.types.Void()
	}

	var expectedFields []*FieldInfo
	if expected != nil && expected.IsTuple() && len(expected.Struct.Fields) == len(expr.Elems) {
		expectedFields = expected.Struct.Fields
	}

	elemTypes := make([]*Type, len(expr.Elems))

	for idx, elemExpr := range expr.Elems {
		var elemExpected *Type
		if idx < len(expectedFields) {
			elemExpected = expectedFields[idx].Type
		}

		elemType := state.checkExprWithExpected(elemExpr, elemExpected)
		elemTypes[idx] = state.rejectNonValueType(elemType, elemExpr.Span())
	}

	return state.types.Tuple(elemTypes)
}

func (state *analyzer) checkRangeExpr(expr *ast.RangeExpr) *Type {
	startType := state.checkExpr(expr.Start)
	startType = state.rejectNonValueType(startType, expr.Start.Span())

	endType := state.checkExpr(expr.End)
	endType = state.rejectNonValueType(endType, expr.End.Span())

	if startType.IsInvalid() || endType.IsInvalid() {
		return state.types.Invalid()
	}

	if !startType.IsInt() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("range bounds must have an integer type, found `%s`", startType.String()),
			"expected integer type",
			"",
			expr.Start.Span(),
		)

		return state.types.Invalid()
	}

	if !state.types.Identical(startType, endType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("range bounds must have the same type: found `%s` and `%s`", startType.String(), endType.String()),
			fmt.Sprintf("expected `%s`", startType.String()),
			"",
			expr.End.Span(),
		)

		return state.types.Invalid()
	}

	return state.instantiateStdRangeType(startType, expr.Inclusive, expr.Span())
}

func (state *analyzer) instantiateStdRangeType(elemType *Type, inclusive bool, span source.Span) *Type {
	rangeMod, ok := state.ensureStdModule(stdRangePath)
	if !ok {
		state.reportError(
			diagCodeUndefinedSymbol,
			"`std.range` module is not available for range expressions",
			"missing `std.range`",
			"",
			span,
		)

		return state.types.Invalid()
	}

	typeName := "Range"
	if inclusive {
		typeName = "RangeInclusive"
	}

	sym, found := rangeMod.Scope.LookupLocal(typeName)
	if !found || sym.Type == nil {
		return state.types.Invalid()
	}

	return state.types.InstantiateStruct(sym.Type, []*Type{elemType})
}

func (state *analyzer) checkLeadingDotExpr(expr *ast.LeadingDotExpr, expected *Type) *Type {
	if expected == nil || !expected.IsEnum() || expected.Enum == nil {
		state.reportError(
			diagCodeCannotInferTypeParam,
			fmt.Sprintf("cannot infer enum type for leading-dot `.%s`", expr.Member.Name),
			"no expected enum type in this context",
			"add an explicit type annotation or write `EnumName."+expr.Member.Name+"`",
			expr.Span(),
		)

		return state.types.Invalid()
	}

	variant, found := expected.Enum.Variant(expr.Member.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("enum `%s` has no variant `%s`", expected.Enum.Name, expr.Member.Name),
			"unknown variant",
			"",
			expr.Member.Span,
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.EnumValues[expr] = variant

	if len(variant.Fields) == 0 {
		return expected
	}

	return state.types.MetaType(expected)
}

func (state *analyzer) checkInherentMetaSelector(sel *ast.SelectorExpr, targetType *Type) (*Type, bool) {
	sym, _, bindings := state.program.LookupInherentMethod(targetType, sel.Member.Name)
	if sym == nil {
		return nil, false
	}

	if !state.isVisibleFrom(sym.Module, sym.Public, sym.PackageVisible) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("method `%s.%s` is private", targetType.String(), sel.Member.Name),
			"not accessible from this module",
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

func lookupFloatAssocBuiltin(kind FloatKind, name string) (BuiltinID, bool) {
	switch name {
	case "from_bits":
		if kind == Float32 {
			return BuiltinF32FromBits, true
		}

		return BuiltinF64FromBits, true
	case "to_bits":
		if kind == Float32 {
			return BuiltinF32ToBits, true
		}

		return BuiltinF64ToBits, true
	default:
		return BuiltinNone, false
	}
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
	savedBreaks := state.breakTargets
	savedDefer := state.deferDepth
	savedDeferBase := state.deferLoopBase

	toAnalyze := make([]*Module, 0, len(newMods))

	for _, mod := range newMods {
		if mod.ID != BuiltinModuleID && mod.AST != nil {
			toAnalyze = append(toAnalyze, mod)
		}
	}

	if len(toAnalyze) > 0 {
		state.analyzeLoadedModules(toAnalyze)
	}

	state.currentMod = savedMod
	state.currentFunc = savedFunc
	state.currentScope = savedScope
	state.currentImpl = savedImpl
	state.currentTrait = savedTrait
	state.currentSelf = savedSelf
	state.loopDepth = savedLoop
	state.loopLabels = savedLabels
	state.breakTargets = savedBreaks
	state.deferDepth = savedDefer
	state.deferLoopBase = savedDeferBase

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
		{Name: paramNameValue, Type: targetType, Span: zeroSpan(), OmitLabel: false},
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
	calleeExpr ast.Expr,
	enumType *Type,
	variant *VariantInfo,
	expected *Type,
) *Type {
	enumType = resolveExpectedEnumType(enumType, expected)
	if concreteVar, ok := enumType.Enum.Variant(variant.Name); ok {
		variant = concreteVar
	}

	argTypes := state.evaluateEnumVariantArgs(call, variant)
	concreteEnum, resolvedVariant := state.inferEnumVariantType(call, enumType, variant, argTypes, expected)
	isVoidShorthand := len(call.Args) == 0 && len(resolvedVariant.Fields) == 1 && resolvedVariant.Fields[0].Type.IsVoid()

	countMatch := isVoidShorthand
	if !isVoidShorthand {
		countMatch = state.checkEnumVariantLabels(call, enumType.Enum.Name+"."+variant.Name, resolvedVariant)
	}

	if countMatch && !isVoidShorthand && !concreteEnum.ContainsTypeParam() {
		state.checkFuncArgTypes(call, resolvedVariant.Fields, argTypes, nil)
	}

	state.currentMod.Info.ExprTypes[calleeExpr] = concreteEnum

	callInfo := newBaseCallInfo(CallEnumCtor, concreteEnum)
	callInfo.TargetType = concreteEnum
	callInfo.EnumVariant = resolvedVariant
	state.currentMod.Info.Calls[call] = callInfo

	return concreteEnum
}

func (state *analyzer) evaluateEnumVariantArgs(call *ast.CallExpr, variant *VariantInfo) []*Type {
	argTypes := make([]*Type, len(call.Args))

	for idx, arg := range call.Args {
		var argExpected *Type

		if idx < len(variant.Fields) && !variant.Fields[idx].Type.ContainsTypeParam() {
			argExpected = variant.Fields[idx].Type
		}

		argType := state.checkExprWithExpected(arg.Value, argExpected)
		if !argType.IsVoid() {
			argType = state.rejectNonValueType(argType, arg.Value.Span())
		}

		argTypes[idx] = argType
	}

	return argTypes
}

func (state *analyzer) checkEnumVariantLabels(call *ast.CallExpr, fullName string, variant *VariantInfo) bool {
	declSpan := zeroSpan()
	if variant.Decl != nil {
		declSpan = variant.Decl.Name.Span
	}

	countMatch := state.checkArgCountWithDecl(call, len(variant.Fields), fullName, declSpan)

	labelParams := variant.Fields
	if len(labelParams) == 1 && !labelParams[0].OmitLabel {
		single := *labelParams[0]
		single.OmitLabel = true
		labelParams = []*ParamInfo{&single}
	}

	state.checkNamedArgLabels(call, labelParams, fullName)

	return countMatch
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

func (state *analyzer) checkMethodCallExpr(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	expected *Type,
) (*Type, *Type, bool) {
	baseType := state.checkExpr(sel.BaseExpr)
	if !isMethodCallableBase(baseType) {
		return nil, baseType, false
	}

	if baseType.IsDynPointer() {
		return state.checkDynMethodCall(call, sel, baseType, expected), baseType, true
	}

	methodName := sel.Member.Name

	if retType, handled := state.checkBuiltinInstanceMethod(call, sel, baseType, methodName); handled {
		return retType, baseType, true
	}

	derefBase := baseType
	if baseType.IsPointer() {
		derefBase = baseType.PtrElem
	}

	if derefBase.Kind == TypeTypeParam {
		if retTyp, ok := state.checkTypeParamMethodCall(call, sel, baseType, derefBase, methodName); ok {
			return retTyp, baseType, true
		}
	}

	if mSym, impl, implBindings := state.program.LookupInherentMethod(derefBase, methodName); mSym != nil {
		return state.checkResolvedMethodCall(call, sel, baseType, mSym, impl, implBindings, expected), baseType, true
	}

	if mSym, impl, implBindings := state.lookupTraitMethodForType(derefBase, methodName); mSym != nil {
		return state.checkResolvedMethodCall(call, sel, baseType, mSym, impl, implBindings, expected), baseType, true
	}

	return nil, baseType, false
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

	if baseType.IsFloat() && methodName == "to_bits" {
		return state.checkFloatToBitsInstanceCall(call, sel, baseType), true
	}

	if baseType.IsSlice() && methodName == "iter" {
		return state.checkSliceIterCall(call, sel, baseType), true
	}

	if retType, handled := state.checkUnsafeCellInstanceMethod(call, sel, baseType, methodName); handled {
		return retType, true
	}

	return nil, false
}

func (state *analyzer) checkUnsafeCellNewCall(
	call *ast.CallExpr,
	targetCell *Type,
	expected *Type,
) *Type {
	if targetCell == nil || targetCell.Struct == nil {
		return state.types.Invalid()
	}

	elemExpected := resolveUnsafeCellExpectedElem(targetCell, expected)
	argTypes := state.evalUnsafeCellNewArgs(call, elemExpected)
	countMatch := state.checkArgCount(call, 1, "UnsafeCell.new")
	elemType := inferUnsafeCellNewElem(state, call, elemExpected, argTypes, countMatch)

	if elemType == nil || elemType.IsInvalid() {
		return state.types.Invalid()
	}

	params := []*ParamInfo{{Name: paramNameValue, Type: elemType, Span: zeroSpan(), OmitLabel: false}}
	state.checkNamedArgLabels(call, params, "UnsafeCell.new")

	if countMatch {
		state.checkFuncArgTypes(call, params, argTypes, nil)
	}

	cellType := state.types.InstantiateStruct(targetCell, []*Type{elemType})
	callInfo := newBaseCallInfo(CallBuiltin, cellType)
	callInfo.Builtin = BuiltinUnsafeCellNew
	callInfo.TargetType = cellType
	callInfo.TypeArgs = []*Type{elemType}
	state.currentMod.Info.Calls[call] = callInfo

	return cellType
}

func (state *analyzer) evalUnsafeCellNewArgs(call *ast.CallExpr, elemExpected *Type) []*Type {
	var expectedParams []*ParamInfo
	if elemExpected != nil {
		expectedParams = []*ParamInfo{{Name: paramNameValue, Type: elemExpected, Span: zeroSpan(), OmitLabel: false}}
	}

	return state.evaluateCallArgsWithExpected(call, expectedParams, nil)
}

func inferUnsafeCellNewElem(
	state *analyzer,
	call *ast.CallExpr,
	elemExpected *Type,
	argTypes []*Type,
	countMatch bool,
) *Type {
	if elemExpected != nil && !elemExpected.ContainsTypeParam() {
		return elemExpected
	}

	if countMatch && len(argTypes) == 1 {
		return state.rejectNonValueType(argTypes[0], call.Args[0].Value.Span())
	}

	return elemExpected
}

func resolveUnsafeCellExpectedElem(targetCell, expected *Type) *Type {
	if len(targetCell.Struct.TypeArgs) == 1 && !targetCell.Struct.TypeArgs[0].ContainsTypeParam() {
		return targetCell.Struct.TypeArgs[0]
	}

	if isUnsafeCellType(expected) && len(expected.Struct.TypeArgs) == 1 {
		return expected.Struct.TypeArgs[0]
	}

	return nil
}

func (state *analyzer) checkUnsafeCellInstanceMethod(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	baseType *Type,
	methodName string,
) (*Type, bool) {
	cellType := baseType
	isPtr := false

	if baseType.IsPointer() {
		cellType = baseType.PtrElem
		isPtr = true
	}

	if !isUnsafeCellType(cellType) || len(cellType.Struct.TypeArgs) != 1 {
		return nil, false
	}

	elemType := cellType.Struct.TypeArgs[0]

	switch methodName {
	case "get":
		_ = state.evaluateCallArgs(call)
		state.checkArgCount(call, 0, "UnsafeCell.get")

		retType := state.types.Pointer(elemType, false)
		callInfo := newBaseCallInfo(CallBuiltin, retType)
		callInfo.Builtin = BuiltinUnsafeCellGet
		callInfo.TargetType = cellType
		callInfo.TypeArgs = []*Type{elemType}
		callInfo.Receiver = sel.BaseExpr
		callInfo.AutoAddr = !isPtr
		state.currentMod.Info.Calls[call] = callInfo

		return retType, true
	case "into_inner":
		_ = state.evaluateCallArgs(call)
		state.checkArgCount(call, 0, "UnsafeCell.into_inner")

		callInfo := newBaseCallInfo(CallBuiltin, elemType)
		callInfo.Builtin = BuiltinUnsafeCellIntoInner
		callInfo.TargetType = cellType
		callInfo.TypeArgs = []*Type{elemType}
		callInfo.Receiver = sel.BaseExpr
		callInfo.AutoDeref = isPtr
		state.currentMod.Info.Calls[call] = callInfo

		return elemType, true
	default:
		return nil, false
	}
}

func (state *analyzer) lookupTraitMethodForType(
	derefBase *Type,
	methodName string,
) (*Symbol, *ImplInfo, map[*Type]*Type) {
	state.program.syncImplIndex()

	for _, impl := range state.program.traitMethodIndex[methodName] {
		mSym, exists := impl.Methods[methodName]
		if !exists {
			continue
		}

		implBindings, matched := state.program.matchImplTargetAndArgs(impl, nil, derefBase)
		if !matched {
			continue
		}

		if !state.program.implBoundsSatisfied(impl, implBindings, 1) {
			continue
		}

		return mSym, impl, implBindings
	}

	return nil, nil, nil
}

func (state *analyzer) checkIntAssocMethodCall(
	call *ast.CallExpr,
	targetInt *Type,
	builtinID BuiltinID,
) *Type {
	argTypes := state.evaluateCallArgs(call)
	params := []*ParamInfo{{Name: paramNameValue, Type: targetInt, Span: zeroSpan(), OmitLabel: false}}
	countMatch := state.checkArgCount(call, 1, targetInt.String()+"."+builtinID.String())
	state.checkNamedArgLabels(call, params, targetInt.String()+"."+builtinID.String())

	var srcType *Type
	if countMatch && len(argTypes) == 1 {
		srcType = argTypes[0]
		state.checkIntAssocSourceType(call, targetInt, srcType, builtinID)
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

func (state *analyzer) checkIntAssocSourceType(
	call *ast.CallExpr,
	targetInt, srcType *Type,
	builtinID BuiltinID,
) {
	if srcType == nil || srcType.IsInvalid() {
		return
	}

	allowFloat := builtinID == BuiltinIntTruncate
	if !srcType.IsInt() && (!allowFloat || !srcType.IsFloat()) {
		expectKind := "integer"
		if allowFloat {
			expectKind = "integer or floating-point"
		}

		msg := fmt.Sprintf(
			"`%s.%s` expects an %s argument, found `%s`",
			targetInt.String(),
			builtinID.String(),
			expectKind,
			srcType.String(),
		)
		state.reportError(diagCodeTypeMismatch, msg, "expected "+expectKind, "", call.Args[0].Value.Span())

		return
	}

	if builtinID == BuiltinIntBitCast && srcType.IsInt() && srcType.IntKind.BitWidth() != targetInt.IntKind.BitWidth() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("`bit_cast` requires equal bit widths: `%s` vs `%s`", srcType.String(), targetInt.String()),
			"mismatched bit width",
			"",
			call.Args[0].Value.Span(),
		)
	}
}

func (state *analyzer) checkFloatAssocMethodCall(
	call *ast.CallExpr,
	targetFloat *Type,
	builtinID BuiltinID,
) *Type {
	argTypes := state.evaluateCallArgs(call)

	wantArgType, retType, ok := state.floatAssocBuiltinSig(targetFloat, builtinID)
	if !ok {
		return state.types.Invalid()
	}

	params := []*ParamInfo{{Name: paramNameValue, Type: wantArgType, Span: zeroSpan(), OmitLabel: false}}
	countMatch := state.checkArgCount(call, 1, targetFloat.String()+"."+builtinID.String())
	state.checkNamedArgLabels(call, params, targetFloat.String()+"."+builtinID.String())

	if countMatch {
		state.checkFuncArgTypes(call, params, argTypes, nil)
	}

	callInfo := newBaseCallInfo(CallBuiltin, retType)
	callInfo.Builtin = builtinID
	callInfo.TargetType = targetFloat
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) floatAssocBuiltinSig(targetFloat *Type, builtinID BuiltinID) (*Type, *Type, bool) {
	if builtinID == BuiltinF64FromBits {
		return state.types.Int(UInt64), targetFloat, true
	}

	if builtinID == BuiltinF32FromBits {
		return state.types.Int(UInt32), targetFloat, true
	}

	if builtinID == BuiltinF64ToBits {
		return targetFloat, state.types.Int(UInt64), true
	}

	if builtinID == BuiltinF32ToBits {
		return targetFloat, state.types.Int(UInt32), true
	}

	return nil, nil, false
}

func (state *analyzer) checkFloatToBitsInstanceCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	floatType *Type,
) *Type {
	_ = state.evaluateCallArgs(call)
	state.checkArgCount(call, 0, floatType.String()+".to_bits")

	builtinID := BuiltinF64ToBits
	retType := state.types.Int(UInt64)

	if floatType.FloatKind == Float32 {
		builtinID = BuiltinF32ToBits
		retType = state.types.Int(UInt32)
	}

	callInfo := newBaseCallInfo(CallBuiltin, retType)
	callInfo.Builtin = builtinID
	callInfo.TargetType = floatType
	callInfo.Receiver = sel.BaseExpr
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
	params := []*ParamInfo{{Name: "other", Type: intType, Span: zeroSpan(), OmitLabel: false}}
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

	state.checkArgCountWithDecl(call, len(paramsNoSelf), bound.Trait.Name+"."+methodName, traitMethod.Symbol.Span)
	state.checkNamedArgLabels(call, paramsNoSelf, bound.Trait.Name+"."+methodName)

	bindings := buildSelfParamBindings(fnType, typeParam)

	for idx, traitTP := range bound.Trait.TypeParams {
		if idx < len(bound.TypeArgs) {
			bindings[traitTP] = bound.TypeArgs[idx]
		}
	}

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
	hasSelf := len(fnType.Params) > 0 && fnType.Params[0].Name == paramNameSelf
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
		if !state.checkAssignableExpr(want, argTypes[idx], call.Args[idx].Value) {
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

	if typ.Kind == TypeTypeParam {
		if typ.Name == typeNameSelf {
			bindings[typ] = replacement
		}

		return
	}

	collectCompoundSelfParam(typ, replacement, bindings)
}

func collectCompoundSelfParam(typ *Type, replacement *Type, bindings map[*Type]*Type) {
	switch typ.Kind {
	case TypePointer:
		collectSelfParam(typ.PtrElem, replacement, bindings)
	case TypeSlice:
		collectSelfParam(typ.SliceElem, replacement, bindings)
	case TypeArray:
		collectSelfParam(typ.ArrayElem, replacement, bindings)
	case TypeEnum:
		collectEnumSelfParam(typ.Enum, replacement, bindings)
	case TypeStruct:
		collectStructSelfParam(typ.Struct, replacement, bindings)
	case TypeFunc:
		collectFuncSelfParam(typ.Func, replacement, bindings)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat,
		TypeDistinct, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
	}
}

func collectFuncSelfParam(info *FuncTypeInfo, replacement *Type, bindings map[*Type]*Type) {
	if info == nil {
		return
	}

	for _, param := range info.Params {
		collectSelfParam(param.Type, replacement, bindings)
	}

	collectSelfParam(info.Return, replacement, bindings)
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

	if substituted, ok := state.substituteTraitAssocCompound(typ, bound, bindings); ok {
		return substituted
	}

	return state.types.Substitute(typ, bindings)
}

func (state *analyzer) substituteTraitAssocCompound(
	typ *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) (*Type, bool) {
	if typ.Kind == TypePointer {
		return state.types.Pointer(state.substituteTraitAssoc(typ.PtrElem, bound, bindings), typ.PtrConst), true
	}

	if typ.Kind == TypeSlice {
		return state.types.Slice(state.substituteTraitAssoc(typ.SliceElem, bound, bindings), typ.SliceConst), true
	}

	if typ.Kind == TypeArray {
		return state.types.Array(state.substituteTraitAssoc(typ.ArrayElem, bound, bindings), typ.ArrayLen), true
	}

	return state.substituteTraitAssocNominalOrFunc(typ, bound, bindings)
}

func (state *analyzer) substituteTraitAssocNominalOrFunc(
	typ *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) (*Type, bool) {
	if typ.Kind == TypeEnum && typ.Enum != nil && len(typ.Enum.TypeArgs) > 0 {
		return state.substituteTraitAssocEnum(typ, bound, bindings), true
	}

	if typ.Kind == TypeStruct && typ.Struct != nil && len(typ.Struct.TypeArgs) > 0 {
		return state.substituteTraitAssocStruct(typ, bound, bindings), true
	}

	if typ.Kind == TypeFunc && typ.Func != nil {
		return state.substituteTraitAssocFunc(typ.Func, bound, bindings), true
	}

	return nil, false
}

func (state *analyzer) substituteTraitAssocStruct(
	typ *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) *Type {
	newArgs := make([]*Type, len(typ.Struct.TypeArgs))
	for idx, arg := range typ.Struct.TypeArgs {
		newArgs[idx] = state.substituteTraitAssoc(arg, bound, bindings)
	}

	if typ.Struct.Origin != nil && typ.Struct.Origin.Type != nil {
		return state.types.InstantiateStruct(typ.Struct.Origin.Type, newArgs)
	}

	return typ
}

func (state *analyzer) substituteTraitAssocFunc(
	info *FuncTypeInfo,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
) *Type {
	params := make([]*ParamInfo, len(info.Params))
	for idx, param := range info.Params {
		params[idx] = &ParamInfo{
			Name:      param.Name,
			Type:      state.substituteTraitAssoc(param.Type, bound, bindings),
			Span:      param.Span,
			OmitLabel: param.OmitLabel,
		}
	}

	retType := state.substituteTraitAssoc(info.Return, bound, bindings)

	return state.types.NewFunc(newFuncTypeInfo(info.TypeParams, params, retType, info.Bounds))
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
	argTypes := state.evaluateCallArgsWithExpected(call, paramsNoSelf, implBindings)
	countMatch := state.checkArgCountWithDecl(call, len(paramsNoSelf), mSym.Name, mSym.Span)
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
	if !state.isVisibleFrom(mSym.Module, mSym.Public, mSym.PackageVisible) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("method `%s` is private", mSym.Name),
			"not accessible from this module",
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
	resolved := make([]*Type, len(call.TypeArgs))
	for idx, arg := range call.TypeArgs {
		resolved[idx] = state.resolveTypeArgExpr(arg, state.currentScope)
	}

	filled, ok := state.fillDefaultTypeArgs(methodTypeParams, resolved)
	if !ok {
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
		bindings[typeParam] = filled[idx]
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

func sortedBoundTypeParams(bounds map[*Type][]*TraitBoundInfo) []*Type {
	params := make([]*Type, 0, len(bounds))
	for typeParam := range bounds {
		params = append(params, typeParam)
	}

	slices.SortFunc(params, func(left, right *Type) int {
		if left == right {
			return 0
		}

		var (
			leftOwner, rightOwner SymbolID
			leftIdx, rightIdx     int
			leftName, rightName   string
		)

		if left != nil && left.TypeParam != nil {
			leftOwner = left.TypeParam.Owner
			leftIdx = left.TypeParam.Index
			leftName = left.TypeParam.Name
		}

		if right != nil && right.TypeParam != nil {
			rightOwner = right.TypeParam.Owner
			rightIdx = right.TypeParam.Index
			rightName = right.TypeParam.Name
		}

		if leftOwner != rightOwner {
			return cmp.Compare(leftOwner, rightOwner)
		}

		if leftIdx != rightIdx {
			return cmp.Compare(leftIdx, rightIdx)
		}

		return cmp.Compare(leftName, rightName)
	})

	return params
}

func (state *analyzer) inferTypeParamsFromBounds(
	bounds map[*Type][]*TraitBoundInfo,
	bindings map[*Type]*Type,
	span source.Span,
) {
	if len(bounds) == 0 {
		return
	}

	const extraBoundPasses = 2

	orderedParams := sortedBoundTypeParams(bounds)
	maxPasses := len(orderedParams) + extraBoundPasses

	for range maxPasses {
		beforeCount := len(bindings)

		for _, typeParam := range orderedParams {
			concrete, ok := bindings[typeParam]
			if !ok || concrete == nil || concrete.IsInvalid() {
				continue
			}

			for _, bound := range bounds[typeParam] {
				state.inferFromSingleBound(concrete, bound, bindings, span)
			}
		}

		if len(bindings) == beforeCount {
			break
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
	impl, implBindings := state.program.LookupTraitImplWithArgs(bound.Trait, bound.TypeArgs, concrete)
	if impl == nil {
		return
	}

	assocNames := make([]string, 0, len(bound.AssocConstraints))
	for assocName := range bound.AssocConstraints {
		assocNames = append(assocNames, assocName)
	}

	slices.Sort(assocNames)

	for _, assocName := range assocNames {
		wantType := bound.AssocConstraints[assocName]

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

	var typeArgs []*Type
	if len(bound.TypeArgs) > 0 {
		typeArgs = make([]*Type, len(bound.TypeArgs))
		for idx, arg := range bound.TypeArgs {
			typeArgs[idx] = state.types.Substitute(arg, bindings)
		}
	}

	sub := &TraitBoundInfo{
		Trait:            bound.Trait,
		TypeArgs:         typeArgs,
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
				Name:      param.Name,
				Type:      state.types.Substitute(param.Type, bindings),
				Span:      param.Span,
				OmitLabel: param.OmitLabel,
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

	for _, typeParam := range sortedBoundTypeParams(bounds) {
		boundList := bounds[typeParam]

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
	targetName := traitInfo.Name + "." + traitMethod.Name
	countMatch := state.checkArgCountWithDecl(call, len(fnType.Params), targetName, traitMethod.Symbol.Span)
	state.checkNamedArgLabels(call, fnType.Params, targetName)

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
