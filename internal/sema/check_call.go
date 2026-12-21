package sema

import (
	"fmt"
	"math"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

func (state *analyzer) checkCallExpr(call *ast.CallExpr) *Type {
	return state.checkCallExprWithExpected(call, nil)
}

func (state *analyzer) checkCallExprWithExpected(call *ast.CallExpr, expected *Type) *Type {
	if ld, isLD := call.Callee.(*ast.LeadingDotExpr); isLD {
		return state.checkLeadingDotCall(call, ld, expected)
	}

	var calleeType *Type

	if sel, isSel := call.Callee.(*ast.SelectorExpr); isSel {
		retType, baseType, handled := state.checkMethodCallExpr(call, sel, expected)
		if handled {
			return retType
		}

		calleeType = state.checkSelectorExprWithBase(sel, baseType, expected)
		state.currentMod.Info.ExprTypes[sel] = calleeType
	} else {
		calleeType = state.checkExprWithExpected(call.Callee, expected)
	}

	calleeSym := state.currentMod.Info.Uses[call.Callee]

	if sel, isSel := call.Callee.(*ast.SelectorExpr); isSel {
		if retType, handled := state.checkSelectorCalleeCall(call, sel, calleeType, calleeSym, expected); handled {
			return retType
		}
	}

	if calleeType.IsInvalid() {
		state.checkCallArgsOnly(call)

		return state.types.Invalid()
	}

	if retType, handled := state.dispatchValueOrMetaCall(call, calleeType, calleeSym, expected); handled {
		state.checkConstFuncPurity(call, state.currentMod.Info.Calls[call])

		return retType
	}

	state.checkCallArgsOnly(call)
	state.reportError(
		diagCodeNotCallable,
		fmt.Sprintf("expression of type `%s` is not callable", calleeType.String()),
		"cannot call this expression",
		"",
		call.Callee.Span(),
	)

	return state.types.Invalid()
}

func (state *analyzer) checkSelectorCalleeCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	calleeType *Type,
	calleeSym *Symbol,
	expected *Type,
) (*Type, bool) {
	baseType := state.currentMod.Info.ExprTypes[sel.BaseExpr]
	if baseType != nil && baseType.Kind == TypeTrait && baseType.Trait != nil {
		return state.checkTraitStaticCall(call, sel, baseType.Trait), true
	}

	if variant, isEnumVal := state.currentMod.Info.EnumValues[sel]; isEnumVal {
		enumTarget := unwrapMetaTarget(calleeType)
		if enumTarget.IsEnum() && enumTarget.Enum != nil {
			return state.checkEnumVariantCall(call, sel, enumTarget, variant, expected), true
		}
	}

	if isBuiltinMetaTarget(calleeSym, calleeType) {
		if calleeSym.Builtin == BuiltinUnsafeCellNew {
			return state.checkUnsafeCellNewCall(call, calleeType.MetaTarget, expected), true
		}

		if calleeType.MetaTarget.IsFloat() {
			return state.checkFloatAssocMethodCall(call, calleeType.MetaTarget, calleeSym.Builtin), true
		}

		return state.checkIntAssocMethodCall(call, calleeType.MetaTarget, calleeSym.Builtin), true
	}

	return nil, false
}

func isBuiltinMetaTarget(calleeSym *Symbol, calleeType *Type) bool {
	return calleeSym != nil && calleeSym.Kind == SymBuiltinFunc &&
		calleeType.Kind == TypeMeta && calleeType.MetaTarget != nil
}

func unwrapMetaTarget(typ *Type) *Type {
	if typ != nil && typ.Kind == TypeMeta && typ.MetaTarget != nil {
		return typ.MetaTarget
	}

	return typ
}

func (state *analyzer) dispatchValueOrMetaCall(
	call *ast.CallExpr,
	calleeType *Type,
	calleeSym *Symbol,
	expected *Type,
) (*Type, bool) {
	if calleeType.Kind == TypeFunc {
		if calleeSym == nil || (calleeSym.Kind != SymFunc && calleeSym.Kind != SymBuiltinFunc) {
			return state.checkIndirectCall(call, calleeType.Func), true
		}

		return state.checkFuncCallWithExpected(call, calleeSym, calleeType.Func, expected), true
	}

	if calleeType.Kind == TypeTypeParam {
		return state.checkTypeParamCallable(call, calleeType)
	}

	if calleeType.Kind == TypeMeta && calleeType.MetaTarget != nil {
		return state.checkMetaCalleeCall(call, calleeSym, calleeType.MetaTarget, expected)
	}

	return nil, false
}

func (state *analyzer) checkMetaCalleeCall(
	call *ast.CallExpr,
	calleeSym *Symbol,
	target *Type,
	expected *Type,
) (*Type, bool) {
	switch target.Kind {
	case TypeStruct:
		return state.checkStructCtorCall(call, calleeSym, target, expected), true
	case TypeInt:
		return state.checkIntCastCall(call, target), true
	case TypeFloat:
		return state.checkFloatCastCall(call, target), true
	case TypeVoid:
		return state.checkVoidLitCall(call), true
	case TypeDistinct:
		return state.checkDistinctCastCall(call, target), true
	case TypeInvalid, TypeNever, TypeBool, TypeSlice, TypeArray, TypePointer,
		TypeEnum, TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return nil, false
	}

	return nil, false
}

func (state *analyzer) checkCallArgsOnly(call *ast.CallExpr) {
	for _, typeArg := range call.TypeArgs {
		_ = state.resolveTypeExpr(typeArg, state.currentScope)
	}

	for _, arg := range call.Args {
		_ = state.checkExpr(arg.Value)
	}
}

func (state *analyzer) checkLeadingDotCall(
	call *ast.CallExpr,
	leadingDot *ast.LeadingDotExpr,
	expected *Type,
) *Type {
	calleeType := state.checkLeadingDotExpr(leadingDot, expected)
	state.currentMod.Info.ExprTypes[leadingDot] = calleeType

	variant, isEnumVal := state.currentMod.Info.EnumValues[leadingDot]
	enumTarget := unwrapMetaTarget(calleeType)

	if isEnumVal && enumTarget != nil && enumTarget.IsEnum() && enumTarget.Enum != nil {
		return state.checkEnumVariantCall(call, leadingDot, enumTarget, variant, expected)
	}

	state.checkCallArgsOnly(call)

	return state.types.Invalid()
}

func (state *analyzer) checkFuncCallWithExpected(
	call *ast.CallExpr,
	calleeSym *Symbol,
	fnType *FuncTypeInfo,
	expected *Type,
) *Type {
	calleeName := "function"
	calleeSpan := zeroSpan()

	if calleeSym != nil {
		calleeName = calleeSym.Name
		calleeSpan = calleeSym.Span
	}

	explicitTypeArgs := state.resolveCallTypeArgs(call, fnType, calleeName)
	preBindings := state.precomputeCallParamBindings(fnType, explicitTypeArgs, expected)
	argTypes := state.evaluateCallArgsWithExpected(call, fnType.Params, preBindings)
	countMatch := state.checkCallArgCountAndLabels(call, fnType, calleeName, calleeSpan)

	bindings, resolvedArgs, typeArgsOK := state.bindFuncCallTypes(
		call,
		fnType,
		explicitTypeArgs,
		argTypes,
		expected,
		calleeName,
	)

	if countMatch && typeArgsOK {
		state.checkCallArgTypesForSignature(call, fnType, argTypes, bindings)
		state.checkCallBounds(fnType.Bounds, bindings, call.Span())
	}

	retType := state.types.Substitute(fnType.Return, bindings)
	callKind, builtinID := resolveCallDispatchKind(calleeSym)

	if builtinID == BuiltinLen && countMatch && len(argTypes) == 1 && !argTypes[0].IsInvalid() {
		if !argTypes[0].IsSlice() && !argTypes[0].IsArray() {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("`len` expects a slice or array, found `%s`", argTypes[0].String()),
				"expected slice or array",
				"",
				call.Args[0].Value.Span(),
			)
		}
	}

	instID := state.finalizeGenericCall(call, calleeSym, builtinID, resolvedArgs, typeArgsOK)

	callInfo := newBaseCallInfo(callKind, retType)
	callInfo.Target = calleeSym
	callInfo.Builtin = builtinID
	callInfo.TypeArgs = resolvedArgs
	callInfo.ImplTypeArgs = state.resolveStaticMethodImplArgs(call, calleeSym)
	callInfo.Instantiation = instID
	state.currentMod.Info.Calls[call] = callInfo

	return retType
}

func (state *analyzer) resolveStaticMethodImplArgs(call *ast.CallExpr, calleeSym *Symbol) []*Type {
	if calleeSym == nil || calleeSym.OwnerImpl == nil || len(calleeSym.OwnerImpl.TypeParams) == 0 {
		return nil
	}

	metaTarget := state.callSelectorMetaTarget(call)
	if metaTarget == nil {
		return nil
	}

	return extractImplTypeArgs(state.types, calleeSym.OwnerImpl, metaTarget)
}

func (state *analyzer) callSelectorMetaTarget(call *ast.CallExpr) *Type {
	sel, isSel := call.Callee.(*ast.SelectorExpr)
	if !isSel {
		return nil
	}

	baseType := state.currentMod.Info.ExprTypes[sel.BaseExpr]
	if baseType == nil || baseType.Kind != TypeMeta {
		return nil
	}

	return baseType.MetaTarget
}

func extractImplTypeArgs(types *TypeTable, implInfo *ImplInfo, target *Type) []*Type {
	bindings := make(map[*Type]*Type, len(implInfo.TypeParams))
	if !matchTypePattern(types, implInfo.Target, target, bindings) {
		return nil
	}

	implArgs := make([]*Type, len(implInfo.TypeParams))

	for idx, typeParam := range implInfo.TypeParams {
		bound, ok := bindings[typeParam]
		if !ok {
			return nil
		}

		implArgs[idx] = bound
	}

	return implArgs
}

func (state *analyzer) bindFuncCallTypes(
	call *ast.CallExpr,
	fnType *FuncTypeInfo,
	explicitTypeArgs []*Type,
	argTypes []*Type,
	expected *Type,
	calleeName string,
) (map[*Type]*Type, []*Type, bool) {
	if len(fnType.TypeParams) == 0 {
		return nil, nil, true
	}

	return state.resolveGenericCallTypes(call, fnType, explicitTypeArgs, argTypes, expected, calleeName)
}

func resolveCallDispatchKind(calleeSym *Symbol) (CallKind, BuiltinID) {
	if calleeSym != nil && calleeSym.Kind == SymBuiltinFunc {
		return CallBuiltin, calleeSym.Builtin
	}

	return CallFunc, BuiltinNone
}

func (state *analyzer) evaluateCallArgs(call *ast.CallExpr) []*Type {
	return state.evaluateCallArgsWithExpected(call, nil, nil)
}

func (state *analyzer) precomputeCallParamBindings(
	fnType *FuncTypeInfo,
	explicitTypeArgs []*Type,
	expected *Type,
) map[*Type]*Type {
	if len(fnType.TypeParams) == 0 {
		return nil
	}

	bindings := make(map[*Type]*Type, len(fnType.TypeParams))

	if len(explicitTypeArgs) == len(fnType.TypeParams) {
		for idx, tp := range fnType.TypeParams {
			bindings[tp] = explicitTypeArgs[idx]
		}

		return bindings
	}

	if expected != nil && !expected.IsInvalid() {
		_ = state.unifyTypeParam(fnType.Return, expected, bindings, zeroSpan())
	}

	return bindings
}

func (state *analyzer) evaluateCallArgsWithExpected(
	call *ast.CallExpr,
	params []*ParamInfo,
	bindings map[*Type]*Type,
) []*Type {
	argTypes := make([]*Type, len(call.Args))

	for idx, arg := range call.Args {
		var argExpected *Type

		if idx < len(params) && params[idx] != nil && params[idx].Type != nil {
			cand := state.types.Substitute(params[idx].Type, bindings)
			if !cand.ContainsTypeParam() && !cand.IsInvalid() {
				argExpected = cand
			}
		}

		argType := state.checkExprWithExpected(arg.Value, argExpected)
		argTypes[idx] = state.rejectNonValueType(argType, arg.Value.Span())
	}

	return argTypes
}

func (state *analyzer) resolveCallTypeArgs(
	call *ast.CallExpr,
	fnType *FuncTypeInfo,
	calleeName string,
) []*Type {
	if len(call.TypeArgs) == 0 {
		return nil
	}

	resolved := make([]*Type, len(call.TypeArgs))
	for idx, typeArg := range call.TypeArgs {
		resolved[idx] = state.resolveTypeArgExpr(typeArg, state.currentScope)
	}

	filled, ok := state.fillDefaultTypeArgs(fnType.TypeParams, resolved)
	if !ok {
		state.reportError(
			diagCodeWrongArgCount,
			fmt.Sprintf("`%s` expects %d type argument(s), got %d", calleeName, len(fnType.TypeParams), len(call.TypeArgs)),
			"wrong number of type arguments",
			"",
			call.Span(),
		)

		return nil
	}

	if !state.validateGenericTypeArgs(fnType.TypeParams, filled, call.TypeArgs, call.Span()) {
		return nil
	}

	return filled
}

func (state *analyzer) checkArgCount(call *ast.CallExpr, wantCount int, targetName string) bool {
	return state.checkArgCountWithDecl(call, wantCount, targetName, zeroSpan())
}

func (state *analyzer) checkArgCountWithDecl(
	call *ast.CallExpr,
	wantCount int,
	targetName string,
	declSpan source.Span,
) bool {
	if len(call.Args) == wantCount {
		return true
	}

	state.reportErrorWithSecondary(
		diagCodeWrongArgCount,
		fmt.Sprintf("`%s` expects %d argument(s), got %d", targetName, wantCount, len(call.Args)),
		fmt.Sprintf("expected %d argument(s)", wantCount),
		"",
		call.Span(),
		declSpan,
		fmt.Sprintf("`%s` defined here", targetName),
	)

	return false
}

func (state *analyzer) checkNamedArgLabels(call *ast.CallExpr, params []*ParamInfo, targetName string) {
	for idx := 0; idx < len(call.Args) && idx < len(params); idx++ {
		arg := call.Args[idx]
		param := params[idx]

		if arg.Label == nil || !arg.Label.IsValid() {
			if param.OmitLabel {
				continue
			}

			state.reportErrorWithSecondary(
				diagCodePositionalArg,
				fmt.Sprintf("argument %d of `%s` requires label `%s:`", idx+1, targetName, param.Name),
				fmt.Sprintf("expected `%s: <expr>`", param.Name),
				fmt.Sprintf("add label `%s:` or mark parameter `_%s` in the declaration", param.Name, " "+param.Name),
				arg.Span(),
				param.Span,
				fmt.Sprintf("parameter `%s` declared here", param.Name),
			)

			continue
		}

		if arg.Label.Name != param.Name {
			msg := fmt.Sprintf(
				"argument %d of `%s` must be labeled `%s`, found `%s`",
				idx+1,
				targetName,
				param.Name,
				arg.Label.Name,
			)
			state.reportErrorWithSecondary(
				diagCodeArgLabelMismatch,
				msg,
				fmt.Sprintf("expected label `%s`", param.Name),
				"named arguments must match parameter names in definition order",
				arg.Label.Span,
				param.Span,
				fmt.Sprintf("parameter `%s` declared here", param.Name),
			)
		}
	}
}

func (state *analyzer) resolveGenericCallTypes(
	call *ast.CallExpr,
	fnType *FuncTypeInfo,
	explicitTypeArgs []*Type,
	argTypes []*Type,
	expected *Type,
	calleeName string,
) (map[*Type]*Type, []*Type, bool) {
	bindings := make(map[*Type]*Type, len(fnType.TypeParams))

	if len(explicitTypeArgs) == len(fnType.TypeParams) {
		for idx, typeParam := range fnType.TypeParams {
			bindings[typeParam] = explicitTypeArgs[idx]
		}

		return bindings, explicitTypeArgs, true
	}

	if len(call.TypeArgs) > 0 {
		return nil, nil, false
	}

	limit := min(len(argTypes), len(fnType.Params))
	for idx := range limit {
		if argTypes[idx].IsInvalid() {
			continue
		}

		if !state.unifyTypeParam(fnType.Params[idx].Type, argTypes[idx], bindings, call.Args[idx].Value.Span()) {
			return nil, nil, false
		}
	}

	if expected != nil && !expected.IsInvalid() {
		_ = state.unifyTypeParam(fnType.Return, expected, bindings, call.Span())
	}

	state.inferTypeParamsFromBounds(fnType.Bounds, bindings, call.Span())

	resolved, allBound := state.collectBoundTypeParams(call, fnType.TypeParams, bindings, calleeName)
	if !allBound {
		return nil, nil, false
	}

	return bindings, resolved, true
}

func (state *analyzer) collectBoundTypeParams(
	call *ast.CallExpr,
	typeParams []*Type,
	bindings map[*Type]*Type,
	calleeName string,
) ([]*Type, bool) {
	resolved := make([]*Type, len(typeParams))
	allBound := true

	for idx, typeParam := range typeParams {
		bound, ok := bindings[typeParam]
		if !ok {
			state.reportError(
				diagCodeCannotInferTypeParam,
				fmt.Sprintf("cannot infer type parameter `%s` in call to `%s`", typeParam.Name, calleeName),
				fmt.Sprintf("type parameter `%s` could not be inferred", typeParam.Name),
				fmt.Sprintf("specify the type argument explicitly, e.g. `%s<...>(...)`", calleeName),
				call.Span(),
			)

			allBound = false

			continue
		}

		resolved[idx] = bound
	}

	return resolved, allBound
}

func (state *analyzer) unifyTypeParam(
	pattern *Type,
	actual *Type,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	if pattern == nil || actual.IsInvalid() {
		return true
	}

	if pattern.Kind == TypeTypeParam {
		return state.bindInferredTypeParam(pattern, actual, bindings, argSpan)
	}

	if pattern.Kind != actual.Kind {
		return true
	}

	return state.unifyCompoundTypeParam(pattern, actual, bindings, argSpan)
}

func (state *analyzer) unifyCompoundTypeParam(
	pattern *Type,
	actual *Type,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	switch pattern.Kind {
	case TypeSlice:
		return state.unifyTypeParam(pattern.SliceElem, actual.SliceElem, bindings, argSpan)
	case TypeArray:
		return state.unifyArrayTypeParam(pattern, actual, bindings, argSpan)
	case TypePointer:
		return state.unifyTypeParam(pattern.PtrElem, actual.PtrElem, bindings, argSpan)
	case TypeStruct:
		return state.unifyStructTypeArgs(pattern.Struct, actual.Struct, bindings, argSpan)
	case TypeEnum:
		return state.unifyEnumTypeArgs(pattern.Enum, actual.Enum, bindings, argSpan)
	case TypeFunc:
		return state.unifyFuncType(pattern.Func, actual.Func, bindings, argSpan)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat,
		TypeDistinct, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return true
	}

	return true
}

func (state *analyzer) checkCallArgCountAndLabels(
	call *ast.CallExpr,
	fnType *FuncTypeInfo,
	calleeName string,
	calleeSpan source.Span,
) bool {
	if !fnType.IsVariadic {
		countMatch := state.checkArgCountWithDecl(call, len(fnType.Params), calleeName, calleeSpan)
		state.checkNamedArgLabels(call, fnType.Params, calleeName)

		return countMatch
	}

	countMatch := len(call.Args) >= len(fnType.Params)
	if !countMatch {
		state.reportErrorWithSecondary(
			diagCodeWrongArgCount,
			fmt.Sprintf(
				"variadic function `%s` expects at least %d argument(s), got %d",
				calleeName,
				len(fnType.Params),
				len(call.Args),
			),
			fmt.Sprintf("expected at least %d argument(s)", len(fnType.Params)),
			"",
			call.Span(),
			calleeSpan,
			fmt.Sprintf("`%s` defined here", calleeName),
		)
	}

	fixedCall := *call
	if len(call.Args) > len(fnType.Params) {
		fixedCall.Args = call.Args[:len(fnType.Params)]
	}

	state.checkNamedArgLabels(&fixedCall, fnType.Params, calleeName)

	return countMatch
}

func (state *analyzer) checkCallArgTypesForSignature(
	call *ast.CallExpr,
	fnType *FuncTypeInfo,
	argTypes []*Type,
	bindings map[*Type]*Type,
) {
	checkedArgs := argTypes
	if fnType.IsVariadic && len(argTypes) > len(fnType.Params) {
		checkedArgs = argTypes[:len(fnType.Params)]
	}

	state.checkFuncArgTypes(call, fnType.Params, checkedArgs, bindings)
}

func (state *analyzer) unifyArrayTypeParam(
	pattern *Type,
	actual *Type,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	elemOK := state.unifyTypeParam(pattern.ArrayElem, actual.ArrayElem, bindings, argSpan)

	if pattern.ArrayLenParam != nil && actual.ArrayLenParam == nil {
		var signedLen int64
		if actual.ArrayLen <= math.MaxInt64 {
			signedLen = int64(actual.ArrayLen)
		}

		constVal := state.types.NewConstVal(&ConstValInfo{
			Type:     state.types.Int(USize),
			IntVal:   signedLen,
			UintVal:  actual.ArrayLen,
			BoolVal:  false,
			IsSigned: false,
		})
		if !state.bindInferredTypeParam(pattern.ArrayLenParam, constVal, bindings, argSpan) {
			elemOK = false
		}
	}

	return elemOK
}

func (state *analyzer) bindInferredTypeParam(
	pattern *Type,
	actual *Type,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	existing, exists := bindings[pattern]
	if !exists {
		bindings[pattern] = actual

		return true
	}

	if !state.types.Identical(existing, actual) {
		state.reportError(
			diagCodeConflictingTypeInfer,
			fmt.Sprintf("conflicting types inferred for `%s`: `%s` vs `%s`", pattern.Name, existing.String(), actual.String()),
			fmt.Sprintf("inferred `%s` here, conflicting with `%s`", actual.String(), existing.String()),
			"",
			argSpan,
		)

		return false
	}

	return true
}

func (state *analyzer) unifyStructTypeArgs(
	pattern *StructInfo,
	actual *StructInfo,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	if pattern == nil || actual == nil {
		return true
	}

	if pattern.IsTuple && actual.IsTuple {
		if len(pattern.TypeArgs) != len(actual.TypeArgs) {
			return true
		}

		matched := true

		for idx := range pattern.TypeArgs {
			if !state.unifyTypeParam(pattern.TypeArgs[idx], actual.TypeArgs[idx], bindings, argSpan) {
				matched = false
			}
		}

		return matched
	}

	if pattern.Origin != actual.Origin {
		return true
	}

	return state.unifyTypeArgList(pattern.TypeArgs, actual.TypeArgs, bindings, argSpan)
}

func (state *analyzer) unifyEnumTypeArgs(
	pattern *EnumInfo,
	actual *EnumInfo,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	if pattern == nil || actual == nil || pattern.Origin != actual.Origin {
		return true
	}

	return state.unifyTypeArgList(pattern.TypeArgs, actual.TypeArgs, bindings, argSpan)
}

func (state *analyzer) unifyTypeArgList(
	patternArgs []*Type,
	actualArgs []*Type,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	limit := min(len(patternArgs), len(actualArgs))
	for idx := range limit {
		if !state.unifyTypeParam(patternArgs[idx], actualArgs[idx], bindings, argSpan) {
			return false
		}
	}

	return true
}

func (state *analyzer) unifyFuncType(
	pattern *FuncTypeInfo,
	actual *FuncTypeInfo,
	bindings map[*Type]*Type,
	argSpan source.Span,
) bool {
	if pattern == nil || actual == nil {
		return true
	}

	limit := min(len(pattern.Params), len(actual.Params))
	for idx := range limit {
		if !state.unifyTypeParam(pattern.Params[idx].Type, actual.Params[idx].Type, bindings, argSpan) {
			return false
		}
	}

	return state.unifyTypeParam(pattern.Return, actual.Return, bindings, argSpan)
}

func (state *analyzer) checkFuncArgTypes(
	call *ast.CallExpr,
	params []*ParamInfo,
	argTypes []*Type,
	bindings map[*Type]*Type,
) {
	for idx, param := range params {
		expected := state.types.Substitute(param.Type, bindings)
		actual := argTypes[idx]

		if !state.checkAssignableExpr(expected, actual, call.Args[idx].Value) {
			msg := fmt.Sprintf(
				"type mismatch: argument `%s` expects type `%s`, found `%s`",
				param.Name,
				expected.String(),
				actual.String(),
			)
			state.reportErrorWithSecondary(
				diagCodeTypeMismatch,
				msg,
				fmt.Sprintf("expected `%s`, found `%s`", expected.String(), actual.String()),
				"",
				call.Args[idx].Value.Span(),
				param.Span,
				fmt.Sprintf("parameter `%s` declared here", param.Name),
			)
		}
	}
}

func (state *analyzer) finalizeGenericCall(
	call *ast.CallExpr,
	calleeSym *Symbol,
	builtinID BuiltinID,
	resolvedArgs []*Type,
	typeArgsOK bool,
) InstantiationID {
	if !typeArgsOK || len(resolvedArgs) == 0 {
		return NoInstantiationID
	}

	hasUnboundParam := slices.ContainsFunc(resolvedArgs, func(arg *Type) bool {
		return arg.ContainsTypeParam()
	})

	if hasUnboundParam {
		if state.currentFunc != nil {
			ownerID := state.currentFunc.Symbol.ID
			state.typeForwards[ownerID] = append(state.typeForwards[ownerID], genericForward{
				targetFunc: calleeSym,
				builtin:    builtinID,
				typeArgs:   slices.Clone(resolvedArgs),
			})
		}

		return NoInstantiationID
	}

	if calleeSym == nil || calleeSym.Kind != SymFunc {
		return NoInstantiationID
	}

	instID := state.recordInstantiation(calleeSym, resolvedArgs, call.Span())
	state.verifyGenericForwards(calleeSym, resolvedArgs, call.Span(), make(map[SymbolID]bool))

	return instID
}

func (state *analyzer) verifyGenericForwards(
	fnSym *Symbol,
	concreteArgs []*Type,
	callSpan source.Span,
	visited map[SymbolID]bool,
) {
	if !canTraverseForwards(fnSym, visited) {
		return
	}

	visited[fnSym.ID] = true
	bindings := buildTypeBindings(fnSym.Type.Func.TypeParams, concreteArgs)

	for _, forward := range state.typeForwards[fnSym.ID] {
		state.verifySingleForward(forward, bindings, callSpan, visited)
	}
}

func canTraverseForwards(fnSym *Symbol, visited map[SymbolID]bool) bool {
	return fnSym != nil && fnSym.Type != nil && fnSym.Type.Func != nil && !visited[fnSym.ID]
}

func buildTypeBindings(typeParams []*Type, concreteArgs []*Type) map[*Type]*Type {
	bindings := make(map[*Type]*Type, len(typeParams))

	for idx, typeParam := range typeParams {
		if idx < len(concreteArgs) {
			bindings[typeParam] = concreteArgs[idx]
		}
	}

	return bindings
}

func (state *analyzer) verifySingleForward(
	forward genericForward,
	bindings map[*Type]*Type,
	callSpan source.Span,
	visited map[SymbolID]bool,
) {
	subArgs := make([]*Type, len(forward.typeArgs))
	for idx, arg := range forward.typeArgs {
		subArgs[idx] = state.types.Substitute(arg, bindings)
	}

	if forward.targetFunc != nil && forward.targetFunc.Kind == SymFunc {
		_ = state.recordInstantiation(forward.targetFunc, subArgs, callSpan)
		state.verifyGenericForwards(forward.targetFunc, subArgs, callSpan, visited)
	}
}

func (state *analyzer) checkStructCtorCall(
	call *ast.CallExpr,
	calleeSym *Symbol,
	structType *Type,
	expected *Type,
) *Type {
	if len(call.TypeArgs) > 0 {
		structType = state.instantiateStructWithExplicitArgs(call, structType, structType.Struct)
		if structType.IsInvalid() {
			state.checkCallArgsOnly(call)

			return state.types.Invalid()
		}
	}

	fieldParams := buildStructFieldParams(structType.Struct, call.Span())
	argTypes := state.evaluateCallArgsWithExpected(call, fieldParams, nil)

	if len(call.TypeArgs) == 0 && len(structType.Struct.TypeParams) > 0 && structType.ContainsTypeParam() {
		structType = state.inferStructCtorType(call, structType, structType.Struct, argTypes, expected)
		if structType.IsInvalid() {
			return state.types.Invalid()
		}
	}

	info := structType.Struct

	if state.hasInaccessibleFields(info) {
		state.reportError(
			diagCodePrivateStructCtor,
			fmt.Sprintf("cannot directly construct `%s` because it has private fields", info.Name),
			"struct has inaccessible fields",
			fmt.Sprintf("use a public constructor function from module `%s`", info.ModulePath),
			call.Callee.Span(),
		)

		return state.types.Invalid()
	}

	declSpan := zeroSpan()
	if info.Origin != nil {
		declSpan = info.Origin.Span
	}

	params := buildStructFieldParams(info, call.Span())
	countMatch := state.checkArgCountWithDecl(call, len(params), info.Name, declSpan)
	state.checkNamedArgLabels(call, params, info.Name)

	if countMatch {
		state.checkFuncArgTypes(call, params, argTypes, nil)
	}

	callInfo := newBaseCallInfo(CallStructCtor, structType)
	callInfo.Target = calleeSym
	callInfo.TargetType = structType
	state.currentMod.Info.Calls[call] = callInfo

	return structType
}

func (state *analyzer) hasInaccessibleFields(info *StructInfo) bool {
	if info == nil || info.Module == state.currentMod.ID {
		return false
	}

	for _, field := range info.Fields {
		if !state.isVisibleFrom(info.Module, field.Public, field.PackageVisible) {
			return true
		}
	}

	return false
}

func buildStructFieldParams(info *StructInfo, fallbackSpan source.Span) []*ParamInfo {
	if info == nil {
		return nil
	}

	params := make([]*ParamInfo, len(info.Fields))

	for idx, field := range info.Fields {
		fieldSpan := fallbackSpan
		if field.Decl != nil {
			fieldSpan = field.Decl.Name.Span
		}

		params[idx] = &ParamInfo{
			Name:      field.Name,
			Type:      field.Type,
			Span:      fieldSpan,
			OmitLabel: false,
		}
	}

	return params
}

func (state *analyzer) instantiateStructWithExplicitArgs(
	call *ast.CallExpr,
	structType *Type,
	info *StructInfo,
) *Type {
	resolved := make([]*Type, len(call.TypeArgs))
	for idx, arg := range call.TypeArgs {
		resolved[idx] = state.resolveTypeArgExpr(arg, state.currentScope)
	}

	filled, ok := state.fillDefaultTypeArgs(info.TypeParams, resolved)
	if !ok {
		declSpan := zeroSpan()
		if info.Origin != nil {
			declSpan = info.Origin.Span
		}

		state.reportErrorWithSecondary(
			diagCodeWrongArgCount,
			fmt.Sprintf("struct `%s` expects %d type argument(s), got %d", info.Name, len(info.TypeParams), len(call.TypeArgs)),
			"wrong number of type arguments",
			"",
			call.Span(),
			declSpan,
			fmt.Sprintf("struct `%s` defined here", info.Name),
		)

		return state.types.Invalid()
	}

	if !state.validateGenericTypeArgs(info.TypeParams, filled, call.TypeArgs, call.Span()) {
		return state.types.Invalid()
	}

	return state.types.InstantiateStruct(structType, filled)
}

func (state *analyzer) inferStructCtorType(
	call *ast.CallExpr,
	structType *Type,
	info *StructInfo,
	argTypes []*Type,
	expected *Type,
) *Type {
	bindings := make(map[*Type]*Type, len(info.TypeParams))

	limit := min(len(argTypes), len(info.Fields))
	for idx := range limit {
		state.unifyTypeParam(info.Fields[idx].Type, argTypes[idx], bindings, call.Args[idx].Value.Span())
	}

	if expected != nil && !expected.IsInvalid() {
		_ = state.unifyTypeParam(structType, expected, bindings, call.Span())
	}

	typeArgs, allBound := state.resolveStructCtorTypeArgs(call, info, bindings)
	if !allBound {
		return state.types.Invalid()
	}

	return state.types.InstantiateStruct(structType, typeArgs)
}

func (state *analyzer) resolveStructCtorTypeArgs(
	call *ast.CallExpr,
	info *StructInfo,
	bindings map[*Type]*Type,
) ([]*Type, bool) {
	typeArgs := make([]*Type, len(info.TypeParams))
	allBound := true

	for idx, typeParam := range info.TypeParams {
		bound, found := resolveTypeParamBinding(state.types, typeParam, bindings)
		if !found {
			state.reportError(
				diagCodeCannotInferTypeParam,
				fmt.Sprintf("cannot infer type parameter `%s` in struct constructor `%s`", typeParam.Name, info.Name),
				fmt.Sprintf("type parameter `%s` could not be inferred", typeParam.Name),
				fmt.Sprintf("specify type arguments explicitly, e.g. `%s<...>(...)`", info.Name),
				call.Span(),
			)

			allBound = false

			continue
		}

		typeArgs[idx] = bound
	}

	return typeArgs, allBound
}

func resolveTypeParamBinding(types *TypeTable, typeParam *Type, bindings map[*Type]*Type) (*Type, bool) {
	if bound, found := bindings[typeParam]; found {
		return bound, true
	}

	if typeParam != nil && typeParam.TypeParam != nil && typeParam.TypeParam.Default != nil {
		bound := types.Substitute(typeParam.TypeParam.Default, bindings)
		bindings[typeParam] = bound

		return bound, true
	}

	return nil, false
}

func (state *analyzer) checkIntCastCall(call *ast.CallExpr, targetType *Type) *Type {
	argTypes := state.evaluateCallArgs(call)

	if len(call.TypeArgs) > 0 {
		state.reportError(
			diagCodeWrongArgCount,
			fmt.Sprintf("integer conversion `%s` does not accept type arguments", targetType.String()),
			"unexpected type arguments",
			"",
			call.Span(),
		)
	}

	castParams := []*ParamInfo{
		{Name: paramNameValue, Type: targetType, Span: zeroSpan(), OmitLabel: false},
	}

	countMatch := state.checkArgCount(call, 1, targetType.String())
	state.checkNamedArgLabels(call, castParams, targetType.String())

	if countMatch && !argTypes[0].IsInvalid() {
		if state.checkIntCastSource(call, targetType, argTypes[0]) {
			return targetType
		}
	}

	callInfo := newBaseCallInfo(CallIntCast, targetType)
	callInfo.TargetType = targetType
	state.currentMod.Info.Calls[call] = callInfo

	return targetType
}

func (state *analyzer) checkIntCastSource(call *ast.CallExpr, targetType *Type, srcType *Type) bool {
	if srcType.IsDistinct() && srcType.Distinct != nil && state.types.Identical(srcType.Distinct.Underlying, targetType) {
		callInfo := newBaseCallInfo(CallDistinctCast, targetType)
		callInfo.TargetType = targetType
		state.currentMod.Info.Calls[call] = callInfo

		return true
	}

	if !srcType.IsInt() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("cannot convert `%s` to `%s`", srcType.String(), targetType.String()),
			"expected an integer operand",
			"",
			call.Args[0].Value.Span(),
		)

		return false
	}

	if !IsLosslessIntConversion(targetType.IntKind, srcType.IntKind) {
		state.reportError(
			diagCodeLossyConversion,
			fmt.Sprintf("conversion from `%s` to `%s` is not lossless", srcType.String(), targetType.String()),
			"narrowing or sign-changing conversion is not allowed with `T(value: x)`",
			fmt.Sprintf("use `%s.try_from(value: ...)` or `%s.truncate(value: ...)`", targetType.String(), targetType.String()),
			call.Args[0].Value.Span(),
		)
	}

	return false
}

func (state *analyzer) checkVoidLitCall(call *ast.CallExpr) *Type {
	if len(call.TypeArgs) > 0 {
		state.reportError(
			diagCodeWrongArgCount,
			"`Void()` does not accept type arguments",
			"unexpected type arguments",
			"",
			call.Span(),
		)
	}

	_ = state.evaluateCallArgs(call)
	state.checkArgCount(call, 0, "Void")

	callInfo := newBaseCallInfo(CallVoidLit, state.types.Void())
	callInfo.TargetType = state.types.Void()
	state.currentMod.Info.Calls[call] = callInfo

	return state.types.Void()
}

func (state *analyzer) checkFloatCastCall(call *ast.CallExpr, targetType *Type) *Type {
	argTypes := state.evaluateCallArgs(call)

	if len(call.TypeArgs) > 0 {
		state.reportError(
			diagCodeWrongArgCount,
			fmt.Sprintf("floating-point conversion `%s` does not accept type arguments", targetType.String()),
			"unexpected type arguments",
			"",
			call.Span(),
		)
	}

	castParams := []*ParamInfo{
		{Name: paramNameValue, Type: targetType, Span: zeroSpan(), OmitLabel: false},
	}

	countMatch := state.checkArgCount(call, 1, targetType.String())
	state.checkNamedArgLabels(call, castParams, targetType.String())

	if countMatch && !argTypes[0].IsInvalid() {
		srcType := argTypes[0]
		if srcType.IsDistinct() && srcType.Distinct != nil && state.types.Identical(srcType.Distinct.Underlying, targetType) {
			callInfo := newBaseCallInfo(CallDistinctCast, targetType)
			callInfo.TargetType = targetType
			state.currentMod.Info.Calls[call] = callInfo

			return targetType
		}

		if !srcType.IsInt() && !srcType.IsFloat() {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("cannot convert `%s` to `%s`", srcType.String(), targetType.String()),
				"expected a numeric operand",
				"",
				call.Args[0].Value.Span(),
			)
		}
	}

	callInfo := newBaseCallInfo(CallFloatCast, targetType)
	callInfo.TargetType = targetType
	state.currentMod.Info.Calls[call] = callInfo

	return targetType
}
