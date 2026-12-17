package sema

import (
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

func (state *analyzer) checkReturnEscape(expr ast.Expr) {
	if expr == nil {
		return
	}

	if localSym := state.findEscapingLocal(expr); localSym != nil {
		state.reportError(
			diagCodeLocalEscape,
			fmt.Sprintf("reference to local variable `%s` cannot escape function", localSym.Name),
			"dangling pointer or slice to local variable escapes here",
			"return a value by copy or allocate storage from a caller-provided allocator",
			expr.Span(),
		)
	}
}

func (state *analyzer) findEscapingLocal(expr ast.Expr) *Symbol {
	if expr == nil {
		return nil
	}

	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.findEscapingLocal(typed.Expr)
	case *ast.UnaryExpr:
		if typed.Op == ast.UnaryAddr {
			return state.localRootSymbol(typed.Operand)
		}
	case *ast.SliceExpr:
		targetType := state.currentMod.Info.ExprTypes[typed.Target]
		if targetType != nil && targetType.IsArray() {
			return state.localRootSymbol(typed.Target)
		}
	case *ast.CallExpr:
		return state.findEscapingCallLocal(typed)
	}

	return nil
}

func (state *analyzer) findEscapingCallLocal(call *ast.CallExpr) *Symbol {
	callInfo := state.currentMod.Info.Calls[call]
	if callInfo == nil || (callInfo.Kind != CallStructCtor && callInfo.Kind != CallEnumCtor) {
		return nil
	}

	for _, arg := range call.Args {
		if sym := state.findEscapingLocal(arg.Value); sym != nil {
			return sym
		}
	}

	return nil
}

func (state *analyzer) localRootSymbol(expr ast.Expr) *Symbol {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.localRootSymbol(typed.Expr)
	case *ast.IdentExpr:
		sym := state.currentMod.Info.Uses[typed]
		if isLocalValueSymbol(sym) {
			return sym
		}
	case *ast.SelectorExpr:
		baseType := state.currentMod.Info.ExprTypes[typed.BaseExpr]
		if baseType != nil && baseType.IsPointer() {
			return nil
		}

		return state.localRootSymbol(typed.BaseExpr)
	case *ast.IndexExpr:
		baseType := state.currentMod.Info.ExprTypes[typed.Target]
		if baseType != nil && baseType.IsSlice() {
			return nil
		}

		return state.localRootSymbol(typed.Target)
	}

	return nil
}

func isLocalValueSymbol(sym *Symbol) bool {
	if sym == nil || sym.IsGlobal {
		return false
	}

	return sym.Kind == SymVar || sym.Kind == SymConst || sym.Kind == SymParam
}

func (state *analyzer) checkDeferStmt(stmt *ast.DeferStmt) {
	if stmt.Body == nil {
		return
	}

	state.checkStmt(stmt.Body)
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
		if nextElem, ok := state.resolveIteratorNextElem(iterType); ok {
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

func (state *analyzer) resolveIteratorNextElem(iterType *Type) (*Type, bool) {
	sym, _, bindings := state.program.LookupInherentMethod(iterType, "next")
	if sym == nil {
		sym = state.lookupTraitNextMethod(iterType)
	}

	if sym == nil || sym.Type == nil || sym.Type.Func == nil {
		return nil, false
	}

	retType := state.types.Substitute(sym.Type.Func.Return, bindings)
	if retType != nil && retType.IsEnum() && retType.Enum != nil &&
		retType.Enum.Name == typeNameOption && len(retType.Enum.TypeArgs) == 1 {
		return retType.Enum.TypeArgs[0], true
	}

	return nil, false
}

func (state *analyzer) lookupTraitNextMethod(iterType *Type) *Symbol {
	for _, impl := range state.program.Impls {
		if impl.Trait == nil || !state.types.Identical(impl.Target, iterType) {
			continue
		}

		if mSym, ok := impl.Methods["next"]; ok {
			return mSym
		}
	}

	return nil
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

		state.currentScope = prevScope
	}

	state.checkSwitchExhaustiveness(targetType, stmt.Cases, stmt.Span())
}

func (state *analyzer) checkSwitchExpr(expr *ast.SwitchExpr, expected *Type) *Type {
	targetType := state.checkExpr(expr.Target)
	targetType = state.rejectNonValueType(targetType, expr.Target.Span())

	resultType := expected

	for _, arm := range expr.Cases {
		armScope := NewScope(state.currentScope)
		prevScope := state.currentScope
		state.currentScope = armScope

		state.checkSwitchArmHeader(arm, targetType, armScope)

		if arm.Value != nil {
			resultType = state.mergeSwitchArmValue(arm.Value, resultType)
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

	for _, pat := range arm.Patterns {
		state.checkPattern(pat, targetType, armScope)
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

func (state *analyzer) mergeSwitchArmValue(armValue ast.Expr, resultType *Type) *Type {
	armType := state.checkExprWithExpected(armValue, resultType)
	armType = state.rejectNonValueType(armType, armValue.Span())

	if resultType == nil || resultType.IsInvalid() {
		return armType
	}

	if armType.IsInvalid() || state.types.Assignable(resultType, armType) {
		return resultType
	}

	if state.types.Assignable(armType, resultType) {
		return armType
	}

	state.reportError(
		diagCodeTypeMismatch,
		fmt.Sprintf("mismatched `switch` arm type: expected `%s`, found `%s`", resultType.String(), armType.String()),
		fmt.Sprintf("expected `%s`, found `%s`", resultType.String(), armType.String()),
		"",
		armValue.Span(),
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
		bindSym := newBaseSymbol(state.alloc.nextID(), SymConst, pat.Name.Name, state.currentMod.ID, pat.Name.Span)
		bindSym.Type = targetType
		bindSym.Decl = pat
		_, _ = armScope.Define(bindSym)
		state.currentMod.Info.PatternBindings[pat] = bindSym
	case ast.PatternLiteral:
		state.checkLiteralPattern(pat, targetType)
	case ast.PatternRange:
		state.checkRangePattern(pat, targetType)
	case ast.PatternVariant:
		state.checkVariantPattern(pat, targetType, armScope)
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
}

func (state *analyzer) checkVariantPattern(pat *ast.Pattern, targetType *Type, armScope *Scope) {
	if !targetType.IsEnum() || targetType.Enum == nil {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("variant pattern `%s` cannot match non-enum type `%s`", pat.Path.String(), targetType.String()),
			"not an enum type",
			"",
			pat.Span(),
		)

		return
	}

	segs := pat.Path.Segments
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

	enumInfo := targetType.Enum
	if !state.verifyVariantPatternEnumPrefix(pat, targetType, enumInfo) {
		return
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
		if arg.Label.Name != field.Name {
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

type switchCoverage struct {
	hasCatchAll           bool
	boolTrue              bool
	boolFalse             bool
	coveredVariants       map[string]bool
	nestedVariantCoverage map[string]map[string]bool
}

func (state *analyzer) checkSwitchExhaustiveness(targetType *Type, cases []*ast.SwitchCase, span source.Span) {
	if targetType.IsInvalid() {
		return
	}

	cov := state.collectSwitchCoverage(cases)
	if cov.hasCatchAll {
		return
	}

	if targetType.IsBool() {
		state.checkBoolSwitchExhaustiveness(cov, span)

		return
	}

	if targetType.IsEnum() && targetType.Enum != nil {
		state.checkEnumSwitchExhaustiveness(targetType, cov, span)

		return
	}

	state.reportError(
		diagCodeNonExhaustiveSwitch,
		fmt.Sprintf("non-exhaustive `switch` on `%s`: `default:` arm is required", targetType.String()),
		"switch is not exhaustive",
		"add a `default:` arm to handle remaining values",
		span,
	)
}

func (state *analyzer) collectSwitchCoverage(cases []*ast.SwitchCase) switchCoverage {
	cov := switchCoverage{
		hasCatchAll:           false,
		boolTrue:              false,
		boolFalse:             false,
		coveredVariants:       make(map[string]bool),
		nestedVariantCoverage: make(map[string]map[string]bool),
	}

	for _, arm := range cases {
		if arm.Guard != nil {
			continue
		}

		if arm.IsDefault {
			cov.hasCatchAll = true

			continue
		}

		for _, pat := range arm.Patterns {
			state.recordPatternCoverage(&cov, pat)
		}
	}

	return cov
}

func (state *analyzer) recordPatternCoverage(cov *switchCoverage, pat *ast.Pattern) {
	if pat == nil {
		return
	}

	switch pat.Kind {
	case ast.PatternWildcard, ast.PatternIdent:
		cov.hasCatchAll = true
	case ast.PatternLiteral:
		if boolLit, ok := pat.Literal.(*ast.BoolLit); ok {
			if boolLit.Value {
				cov.boolTrue = true
			} else {
				cov.boolFalse = true
			}
		}
	case ast.PatternVariant:
		state.recordVariantPatternCoverage(cov, pat)
	case ast.PatternInvalid, ast.PatternRange:
		return
	}
}

func (state *analyzer) recordVariantPatternCoverage(cov *switchCoverage, pat *ast.Pattern) {
	variant := state.currentMod.Info.PatternEnums[pat]
	if variant == nil {
		return
	}

	if variantPatternIsUnconditional(pat) {
		cov.coveredVariants[variant.Name] = true

		return
	}

	if len(pat.VariantArgs) != 1 || len(variant.Fields) != 1 || !variant.Fields[0].Type.IsEnum() {
		return
	}

	subPat := pat.VariantArgs[0].Pattern
	subVar := state.currentMod.Info.PatternEnums[subPat]

	if subVar == nil || !variantPatternIsUnconditional(subPat) {
		return
	}

	if cov.nestedVariantCoverage[variant.Name] == nil {
		cov.nestedVariantCoverage[variant.Name] = make(map[string]bool)
	}

	cov.nestedVariantCoverage[variant.Name][subVar.Name] = true
}

func (state *analyzer) checkBoolSwitchExhaustiveness(cov switchCoverage, span source.Span) {
	if cov.boolTrue && cov.boolFalse {
		return
	}

	state.reportError(
		diagCodeNonExhaustiveSwitch,
		"non-exhaustive `switch` on `Bool`: missing `true` or `false` case",
		"switch is not exhaustive",
		"cover both `true` and `false`, or add a `default:` arm",
		span,
	)
}

func (state *analyzer) checkEnumSwitchExhaustiveness(targetType *Type, cov switchCoverage, span source.Span) {
	for _, variant := range targetType.Enum.Variants {
		if cov.coveredVariants[variant.Name] || isNestedEnumVariantCovered(variant, cov.nestedVariantCoverage) {
			continue
		}

		msg := fmt.Sprintf(
			"non-exhaustive `switch` on `%s`: missing variant `%s.%s`",
			targetType.String(),
			targetType.Enum.Name,
			variant.Name,
		)
		state.reportError(
			diagCodeNonExhaustiveSwitch,
			msg,
			"switch is not exhaustive",
			fmt.Sprintf("add `case %s.%s:` or a `default:` arm", targetType.Enum.Name, variant.Name),
			span,
		)

		return
	}
}

func isNestedEnumVariantCovered(variant *VariantInfo, nested map[string]map[string]bool) bool {
	if len(variant.Fields) != 1 || !variant.Fields[0].Type.IsEnum() || variant.Fields[0].Type.Enum == nil {
		return false
	}

	subCovered := nested[variant.Name]
	for _, subV := range variant.Fields[0].Type.Enum.Variants {
		if !subCovered[subV.Name] {
			return false
		}
	}

	return true
}

func variantPatternIsUnconditional(pat *ast.Pattern) bool {
	if pat == nil {
		return false
	}

	for _, arg := range pat.VariantArgs {
		if arg.Pattern == nil {
			continue
		}

		if arg.Pattern.Kind != ast.PatternWildcard && arg.Pattern.Kind != ast.PatternIdent {
			return false
		}
	}

	return true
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
			state.reportError(
				diagCodeImmutableAssign,
				fmt.Sprintf("cannot mutate element of immutable slice `%s`", baseType.String()),
				"slice elements are `const`",
				"",
				idx.Span(),
			)

			return elemType, false
		}

		return elemType, true
	}

	if baseType.IsArray() {
		_, baseMut := state.checkAssignableTarget(idx.Target)

		return elemType, baseMut
	}

	return elemType, false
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
		state.reportError(
			diagCodeImmutableAssign,
			fmt.Sprintf("cannot assign through immutable pointer `%s`", ptrType.String()),
			"pointer target is immutable",
			"",
			deref.Span(),
		)

		return elemType, false
	}

	return elemType, true
}
