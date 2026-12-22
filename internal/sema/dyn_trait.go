package sema

import (
	"fmt"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

// DynMethodEntry describes a single dispatchable method slot in a trait's vtable.
type DynMethodEntry struct {
	Trait  *TraitInfo
	Method *TraitMethodInfo
	Slot   uint32
}

type dynMethodCollector struct {
	entries  []DynMethodEntry
	visited  map[*TraitInfo]bool
	seen     map[string]bool
	nextSlot uint32
}

// CollectDynMethods returns the ordered list of vtable-dispatchable methods for traitInfo
// (supertrait methods first, then traitInfo's own dispatchable methods).
func CollectDynMethods(traitInfo *TraitInfo) []DynMethodEntry {
	if traitInfo == nil {
		return nil
	}

	collector := &dynMethodCollector{
		entries:  nil,
		visited:  make(map[*TraitInfo]bool),
		seen:     make(map[string]bool),
		nextSlot: 0,
	}
	collector.visit(traitInfo)

	return collector.entries
}

func (collector *dynMethodCollector) visit(cur *TraitInfo) {
	if cur == nil || collector.visited[cur] {
		return
	}

	collector.visited[cur] = true

	for _, sup := range cur.SuperTraits {
		if sup != nil && sup.Trait != nil {
			collector.visit(sup.Trait)
		}
	}

	collector.appendTraitMethods(cur)
}

func (collector *dynMethodCollector) appendTraitMethods(cur *TraitInfo) {
	for _, method := range cur.Methods {
		if method == nil || collector.seen[method.Name] || methodRequiresSizedSelf(method) {
			continue
		}

		collector.seen[method.Name] = true
		entry := DynMethodEntry{
			Trait:  cur,
			Method: method,
			Slot:   collector.nextSlot,
		}
		collector.entries = append(collector.entries, entry)
		collector.nextSlot++
	}
}

// LookupDynMethodSlot finds a dispatchable method entry by name on traitInfo.
func LookupDynMethodSlot(traitInfo *TraitInfo, name string) (DynMethodEntry, bool) {
	for _, entry := range CollectDynMethods(traitInfo) {
		if entry.Method.Name == name {
			return entry, true
		}
	}

	return DynMethodEntry{Trait: nil, Method: nil, Slot: 0}, false
}

func methodRequiresSizedSelf(method *TraitMethodInfo) bool {
	if method == nil || method.Decl == nil {
		return false
	}

	for _, pred := range method.Decl.Where {
		if pred == nil || pred.Target.Name != typeNameSelf {
			continue
		}

		for _, bound := range pred.Bounds {
			if bound != nil && bound.Named != nil && bound.Named.Path.String() == "Sized" {
				return true
			}
		}
	}

	return false
}

func isTraitMethodDynCompatible(method *TraitMethodInfo) (string, bool) {
	if method == nil || method.Symbol == nil || method.Symbol.Type == nil || method.Symbol.Type.Func == nil {
		return "", true
	}

	if methodRequiresSizedSelf(method) {
		return "", true
	}

	fnType := method.Symbol.Type.Func
	if len(fnType.TypeParams) > 0 {
		return fmt.Sprintf("method `%s` has generic type parameters", method.Name), false
	}

	if !hasValidDynReceiver(fnType) {
		return fmt.Sprintf("method `%s` must take `*Self` or `*const Self` as its receiver", method.Name), false
	}

	return checkDynMethodSelfLeak(method.Name, fnType)
}

func hasValidDynReceiver(fnType *FuncTypeInfo) bool {
	if len(fnType.Params) == 0 || fnType.Params[0].Type == nil || !fnType.Params[0].Type.IsSinglePointer() {
		return false
	}

	recvElem := fnType.Params[0].Type.PtrElem

	return recvElem != nil && recvElem.Kind == TypeTypeParam && recvElem.Name == typeNameSelf
}

func checkDynMethodSelfLeak(methodName string, fnType *FuncTypeInfo) (string, bool) {
	for idx := 1; idx < len(fnType.Params); idx++ {
		if typeMentionsBareSelf(fnType.Params[idx].Type) {
			return fmt.Sprintf("method `%s` mentions `Self` in parameter `%s`", methodName, fnType.Params[idx].Name), false
		}
	}

	if typeMentionsBareSelf(fnType.Return) {
		return fmt.Sprintf("method `%s` mentions `Self` in its return type", methodName), false
	}

	return "", true
}

func typeMentionsBareSelf(typ *Type) bool {
	if typ == nil {
		return false
	}

	switch typ.Kind {
	case TypeTypeParam:
		return typ.Name == typeNameSelf
	case TypeSlice:
		return typeMentionsBareSelf(typ.SliceElem)
	case TypeArray:
		return typeMentionsBareSelf(typ.ArrayElem)
	case TypePointer:
		return typeMentionsBareSelf(typ.PtrElem)
	case TypeStruct, TypeEnum, TypeFunc:
		return compoundMentionsBareSelf(typ)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat,
		TypeDistinct, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return false
	}

	return false
}

func compoundMentionsBareSelf(typ *Type) bool {
	switch typ.Kind {
	case TypeStruct:
		return typ.Struct != nil && slices.ContainsFunc(typ.Struct.TypeArgs, typeMentionsBareSelf)
	case TypeEnum:
		return typ.Enum != nil && slices.ContainsFunc(typ.Enum.TypeArgs, typeMentionsBareSelf)
	case TypeFunc:
		return funcTypeMentionsBareSelf(typ.Func)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice, TypeArray,
		TypePointer, TypeDistinct, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return false
	}

	return false
}

func funcTypeMentionsBareSelf(fnInfo *FuncTypeInfo) bool {
	if fnInfo == nil {
		return false
	}

	for _, param := range fnInfo.Params {
		if typeMentionsBareSelf(param.Type) {
			return true
		}
	}

	return typeMentionsBareSelf(fnInfo.Return)
}

func (state *analyzer) validateDynCompatible(traitInfo *TraitInfo, span source.Span) {
	if traitInfo == nil {
		return
	}

	_ = state.validateDynCompatibleVisited(traitInfo, traitInfo, make(map[*TraitInfo]bool), span)
}

func (state *analyzer) validateDynCompatibleVisited(
	root *TraitInfo,
	cur *TraitInfo,
	visited map[*TraitInfo]bool,
	span source.Span,
) bool {
	if cur == nil || visited[cur] {
		return true
	}

	visited[cur] = true

	for _, sup := range cur.SuperTraits {
		if sup != nil && sup.Trait != nil {
			if !state.validateDynCompatibleVisited(root, sup.Trait, visited, span) {
				return false
			}
		}
	}

	for _, method := range cur.Methods {
		if reason, ok := isTraitMethodDynCompatible(method); !ok {
			msg := fmt.Sprintf("trait `%s` is not dyn-compatible: %s", root.Name, reason)
			if cur != root {
				msg = fmt.Sprintf("trait `%s` is not dyn-compatible: supertrait `%s` %s", root.Name, cur.Name, reason)
			}

			state.reportError(
				diagCodeNotDynCompatible,
				msg,
				"cannot construct `dyn` trait object for this trait",
				"add `where Self: Sized` to non-dispatchable methods or use `*Self`/`*const Self` receivers",
				span,
			)

			return false
		}
	}

	return true
}

func (state *analyzer) validateModuleDynTypes(_ *Module) {
	if len(state.pendingDynChecks) == 0 {
		return
	}

	remaining := state.pendingDynChecks[:0]

	for _, entry := range state.pendingDynChecks {
		if entry.node == nil || entry.trait == nil || state.validatedDynExpr[entry.node] {
			continue
		}

		if entry.trait.Decl != nil && !state.resolvedTraits[entry.trait] {
			remaining = append(remaining, entry)

			continue
		}

		state.validatedDynExpr[entry.node] = true
		state.validateDynCompatible(entry.trait, entry.node.Span())
	}

	state.pendingDynChecks = remaining
}

// CanCoerceToDyn reports whether a pointer `src` can coerce to a trait object pointer `dst`.
func (program *Program) CanCoerceToDyn(dst, src *Type) bool {
	if !isDynCoercionCandidate(program, dst, src) {
		return false
	}

	if src.PtrConst && !dst.PtrConst {
		return false
	}

	if src.IsDynPointer() {
		if program.Types.Identical(dst.PtrElem, src.PtrElem) {
			return dst.PtrConst && !src.PtrConst
		}

		return program.canUpcastDyn(dst.PtrElem.DynTrait, src.PtrElem.DynTrait)
	}

	return program.canCoerceConcreteToDyn(dst.PtrElem.DynTrait, src.PtrElem)
}

// IsDynUpcastPrefix reports whether `sub` has `sup` as a supertrait whose vtable methods
// occupy an exact prefix of `sub`'s vtable layout, enabling zero-cost `*dyn Sub` -> `*dyn Sup` upcasting.
func IsDynUpcastPrefix(sub, sup *TraitInfo) bool {
	if sub == nil || sup == nil || sub == sup {
		return false
	}

	if !hasTransitiveSuperTrait(sub, sup, make(map[*TraitInfo]bool)) {
		return false
	}

	subMethods := CollectDynMethods(sub)
	supMethods := CollectDynMethods(sup)

	if len(subMethods) < len(supMethods) {
		return false
	}

	for idx, supEntry := range supMethods {
		if subMethods[idx].Trait != supEntry.Trait || subMethods[idx].Method.Name != supEntry.Method.Name {
			return false
		}
	}

	return true
}

func hasTransitiveSuperTrait(sub, target *TraitInfo, visited map[*TraitInfo]bool) bool {
	if sub == nil || visited[sub] {
		return false
	}

	visited[sub] = true

	for _, sup := range sub.SuperTraits {
		if sup == nil || sup.Trait == nil {
			continue
		}

		if sup.Trait == target || hasTransitiveSuperTrait(sup.Trait, target, visited) {
			return true
		}
	}

	return false
}

func (program *Program) canUpcastDyn(dstDyn, srcDyn *DynTraitInfo) bool {
	if dstDyn == nil || srcDyn == nil || !IsDynUpcastPrefix(srcDyn.Trait, dstDyn.Trait) {
		return false
	}

	for assocName, wantTyp := range dstDyn.AssocBindings {
		gotTyp, exists := srcDyn.AssocBindings[assocName]
		if !exists || !program.Types.Identical(gotTyp, wantTyp) {
			return false
		}
	}

	return true
}

func isDynCoercionCandidate(program *Program, dst, src *Type) bool {
	return program != nil && dst != nil && src != nil && dst.IsDynPointer() && src.IsSinglePointer()
}

func (program *Program) canCoerceConcreteToDyn(dynInfo *DynTraitInfo, concrete *Type) bool {
	if dynInfo == nil || dynInfo.Trait == nil {
		return false
	}

	impl, implBindings := program.LookupTraitImplWithArgs(dynInfo.Trait, dynInfo.TypeArgs, concrete)
	if impl == nil {
		return false
	}

	for assocName, expectedType := range dynInfo.AssocBindings {
		actualAssoc, exists := impl.AssocTypes[assocName]
		if !exists {
			return false
		}

		resolvedAssoc := program.Types.Substitute(actualAssoc, implBindings)
		if !program.Types.Identical(resolvedAssoc, expectedType) {
			return false
		}
	}

	return true
}

func (state *analyzer) checkAssignableExpr(dst, src *Type, expr ast.Expr) bool {
	if state.types.Assignable(dst, src) {
		return true
	}

	if state.program.CanCoerceToDyn(dst, src) {
		if expr != nil && state.currentMod != nil {
			if !src.IsDynPointer() || !state.types.Identical(dst.PtrElem, src.PtrElem) {
				state.currentMod.Info.DynCoercions[expr] = dst
			}
		}

		return true
	}

	return false
}

func (state *analyzer) checkDynMethodCall(
	call *ast.CallExpr,
	sel *ast.SelectorExpr,
	baseType *Type,
	expected *Type,
) *Type {
	_ = expected
	dynInfo := baseType.PtrElem.DynTrait
	traitInfo := dynInfo.Trait

	entry, found := LookupDynMethodSlot(traitInfo, sel.Member.Name)
	if !found {
		state.reportMissingDynMethod(traitInfo, sel)

		return state.types.Invalid()
	}

	fnType := entry.Method.Symbol.Type.Func
	state.checkDynReceiverMutability(baseType, fnType.Params[0].Type, sel, traitInfo)

	expectedParams, retType := state.instantiateDynMethodSig(entry, fnType, dynInfo)

	if len(call.Args) != len(expectedParams) {
		state.reportErrorWithSecondary(
			diagCodeWrongArgCount,
			fmt.Sprintf("method `%s` expects %d argument(s), got %d", sel.Member.Name, len(expectedParams), len(call.Args)),
			"wrong number of arguments",
			"",
			call.Span(),
			entry.Method.Symbol.Span,
			fmt.Sprintf("method `%s` declared here", sel.Member.Name),
		)

		return retType
	}

	state.checkDynMethodCallArgs(call, expectedParams)

	state.currentMod.Info.Calls[call] = &CallInfo{
		Kind:          CallDynMethod,
		Target:        entry.Method.Symbol,
		TargetType:    baseType,
		Builtin:       BuiltinNone,
		TypeArgs:      nil,
		ImplTypeArgs:  nil,
		Instantiation: NoInstantiationID,
		ReturnType:    retType,
		Receiver:      sel.BaseExpr,
		AutoAddr:      false,
		AutoDeref:     false,
		EnumVariant:   nil,
		Trait:         traitInfo,
		TraitArgs:     dynInfo.TypeArgs,
		TraitMethod:   sel.Member.Name,
		TraitSelfType: baseType.PtrElem,
	}

	return retType
}

func (state *analyzer) reportMissingDynMethod(traitInfo *TraitInfo, sel *ast.SelectorExpr) {
	if method, exists := traitInfo.Method(sel.Member.Name); exists && methodRequiresSizedSelf(method) {
		state.reportError(
			diagCodeNotDynCompatible,
			fmt.Sprintf(
				"method `%s.%s` requires `Self: Sized` and cannot be called on `*dyn %s`",
				traitInfo.Name,
				sel.Member.Name,
				traitInfo.Name,
			),
			"non-dispatchable method",
			"",
			sel.Member.Span,
		)

		return
	}

	state.reportError(
		diagCodeUndefinedSymbol,
		fmt.Sprintf("trait `%s` has no method `%s`", traitInfo.Name, sel.Member.Name),
		"unknown trait method",
		"",
		sel.Member.Span,
	)
}

func (state *analyzer) checkDynReceiverMutability(
	baseType *Type,
	recvPtr *Type,
	sel *ast.SelectorExpr,
	traitInfo *TraitInfo,
) {
	if baseType.PtrConst && !recvPtr.PtrConst {
		state.reportErrorWithSecondary(
			diagCodeImmutableAssign,
			fmt.Sprintf("cannot call mutable method `%s` on `*const dyn %s`", sel.Member.Name, traitInfo.Name),
			"receiver is read-only",
			"",
			sel.Span(),
			state.baseBindingDeclSpan(sel.BaseExpr),
			"immutable receiver declared here",
		)
	}
}

func (state *analyzer) instantiateDynMethodSig(
	entry DynMethodEntry,
	fnType *FuncTypeInfo,
	dynInfo *DynTraitInfo,
) ([]*ParamInfo, *Type) {
	bindings := state.buildDynMethodBindings(entry.Trait, dynInfo)

	expectedParams := make([]*ParamInfo, 0, len(fnType.Params)-1)

	for idx := 1; idx < len(fnType.Params); idx++ {
		param := fnType.Params[idx]
		paramType := state.substituteDynAssoc(state.types.Substitute(param.Type, bindings), dynInfo.AssocBindings)
		expectedParams = append(expectedParams, &ParamInfo{
			Name:      param.Name,
			Type:      paramType,
			Span:      param.Span,
			OmitLabel: param.OmitLabel,
		})
	}

	retType := state.substituteDynAssoc(state.types.Substitute(fnType.Return, bindings), dynInfo.AssocBindings)

	return expectedParams, retType
}

func (state *analyzer) buildDynMethodBindings(methodTrait *TraitInfo, dynInfo *DynTraitInfo) map[*Type]*Type {
	rootBindings := make(map[*Type]*Type, len(dynInfo.Trait.TypeParams))

	for idx, typeParam := range dynInfo.Trait.TypeParams {
		if idx < len(dynInfo.TypeArgs) {
			rootBindings[typeParam] = dynInfo.TypeArgs[idx]
		}
	}

	if methodTrait == dynInfo.Trait {
		return rootBindings
	}

	visited := make(map[*TraitInfo]bool)
	if sub, ok := state.findSuperTraitBindings(dynInfo.Trait, rootBindings, methodTrait, visited); ok {
		return sub
	}

	return rootBindings
}

func (state *analyzer) findSuperTraitBindings(
	curTrait *TraitInfo,
	curBindings map[*Type]*Type,
	target *TraitInfo,
	visited map[*TraitInfo]bool,
) (map[*Type]*Type, bool) {
	if curTrait == nil || visited[curTrait] {
		return nil, false
	}

	visited[curTrait] = true

	for _, superBound := range curTrait.SuperTraits {
		if superBound == nil || superBound.Trait == nil {
			continue
		}

		nextBindings := make(map[*Type]*Type, len(superBound.Trait.TypeParams))

		for idx, tp := range superBound.Trait.TypeParams {
			if idx < len(superBound.TypeArgs) {
				nextBindings[tp] = state.types.Substitute(superBound.TypeArgs[idx], curBindings)
			}
		}

		if superBound.Trait == target {
			return nextBindings, true
		}

		if found, ok := state.findSuperTraitBindings(superBound.Trait, nextBindings, target, visited); ok {
			return found, true
		}
	}

	return nil, false
}

func (state *analyzer) checkDynMethodCallArgs(call *ast.CallExpr, expectedParams []*ParamInfo) {
	for idx, arg := range call.Args {
		param := expectedParams[idx]
		if arg.Label != nil && arg.Label.IsValid() && arg.Label.Name != param.Name {
			state.reportErrorWithSecondary(
				diagCodeArgLabelMismatch,
				fmt.Sprintf("argument label `%s` does not match parameter `%s`", arg.Label.Name, param.Name),
				fmt.Sprintf("expected `%s:`", param.Name),
				"",
				arg.Label.Span,
				param.Span,
				fmt.Sprintf("parameter `%s` declared here", param.Name),
			)
		}

		argType := state.checkExprWithExpected(arg.Value, param.Type)
		if !argType.IsInvalid() && !state.checkAssignableExpr(param.Type, argType, arg.Value) {
			state.reportErrorWithSecondary(
				diagCodeTypeMismatch,
				fmt.Sprintf("argument `%s` expects `%s`, found `%s`", param.Name, param.Type.String(), argType.String()),
				"mismatched argument type",
				"",
				arg.Value.Span(),
				param.Span,
				fmt.Sprintf("parameter `%s` declared here", param.Name),
			)
		}
	}
}

func (state *analyzer) substituteDynAssoc(typ *Type, assoc map[string]*Type) *Type {
	if typ == nil || len(assoc) == 0 {
		return typ
	}

	if typ.Kind == TypeTypeParam {
		if assocName, ok := strings.CutPrefix(typ.Name, "Self."); ok {
			if bound, exists := assoc[assocName]; exists {
				return bound
			}
		}

		return typ
	}

	return state.substituteDynAssocCompound(typ, assoc)
}

func (state *analyzer) substituteDynAssocCompound(typ *Type, assoc map[string]*Type) *Type {
	switch typ.Kind {
	case TypeSlice:
		elem := state.substituteDynAssoc(typ.SliceElem, assoc)
		if elem != typ.SliceElem {
			return state.types.Slice(elem, typ.SliceConst)
		}
	case TypePointer:
		return state.substituteDynAssocPointer(typ, assoc)
	case TypeArray:
		return state.substituteDynAssocArray(typ, assoc)
	case TypeStruct:
		return state.substituteDynAssocStruct(typ, assoc)
	case TypeEnum:
		return state.substituteDynAssocEnum(typ, assoc)
	case TypeFunc:
		return state.substituteDynAssocFunc(typ, assoc)
	case TypeDynTrait:
		return state.substituteDynAssocDynTrait(typ, assoc)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat,
		TypeDistinct, TypeTypeParam, TypeTrait, TypeConstVal, TypeModule, TypeMeta:
		return typ
	}

	return typ
}

func (state *analyzer) substituteDynAssocArray(typ *Type, assoc map[string]*Type) *Type {
	elem := state.substituteDynAssoc(typ.ArrayElem, assoc)
	if elem == typ.ArrayElem {
		return typ
	}

	if typ.ArrayLenParam != nil {
		return state.types.ArrayWithParam(elem, typ.ArrayLenParam)
	}

	return state.types.Array(elem, typ.ArrayLen)
}

func (state *analyzer) substituteDynAssocFunc(typ *Type, assoc map[string]*Type) *Type {
	if typ.Func == nil {
		return typ
	}

	changed := false
	nextParams := make([]*ParamInfo, len(typ.Func.Params))

	for idx, param := range typ.Func.Params {
		sub := state.substituteDynAssoc(param.Type, assoc)
		if sub != param.Type {
			changed = true
		}

		nextParams[idx] = &ParamInfo{
			Name:      param.Name,
			Type:      sub,
			Span:      param.Span,
			OmitLabel: param.OmitLabel,
		}
	}

	nextRet := state.substituteDynAssoc(typ.Func.Return, assoc)
	if !changed && nextRet == typ.Func.Return {
		return typ
	}

	cloned := *typ.Func
	cloned.Params = nextParams
	cloned.Return = nextRet

	return state.types.NewFunc(&cloned)
}

func (state *analyzer) substituteDynAssocDynTrait(typ *Type, assoc map[string]*Type) *Type {
	if typ.DynTrait == nil {
		return typ
	}

	nextArgs, argsChanged := state.substituteDynAssocList(typ.DynTrait.TypeArgs, assoc)
	assocChanged := false
	nextAssoc := make(map[string]*Type, len(typ.DynTrait.AssocBindings))

	for k, v := range typ.DynTrait.AssocBindings {
		sub := state.substituteDynAssoc(v, assoc)
		nextAssoc[k] = sub

		if sub != v {
			assocChanged = true
		}
	}

	if !argsChanged && !assocChanged {
		return typ
	}

	return state.types.NewDynTrait(&DynTraitInfo{
		Trait:         typ.DynTrait.Trait,
		TypeArgs:      nextArgs,
		AssocBindings: nextAssoc,
	})
}

func (state *analyzer) substituteDynAssocPointer(typ *Type, assoc map[string]*Type) *Type {
	elem := state.substituteDynAssoc(typ.PtrElem, assoc)
	if elem == typ.PtrElem {
		return typ
	}

	if typ.PtrMulti {
		return state.types.MultiPointer(elem, typ.PtrConst)
	}

	return state.types.Pointer(elem, typ.PtrConst)
}

func (state *analyzer) substituteDynAssocStruct(typ *Type, assoc map[string]*Type) *Type {
	if typ.Struct == nil || len(typ.Struct.TypeArgs) == 0 || typ.Struct.Origin == nil {
		return typ
	}

	nextArgs, changed := state.substituteDynAssocList(typ.Struct.TypeArgs, assoc)
	if !changed {
		return typ
	}

	return state.types.InstantiateStruct(typ.Struct.Origin.Type, nextArgs)
}

func (state *analyzer) substituteDynAssocEnum(typ *Type, assoc map[string]*Type) *Type {
	if typ.Enum == nil || len(typ.Enum.TypeArgs) == 0 || typ.Enum.Origin == nil {
		return typ
	}

	nextArgs, changed := state.substituteDynAssocList(typ.Enum.TypeArgs, assoc)
	if !changed {
		return typ
	}

	return state.types.InstantiateEnum(typ.Enum.Origin.Type, nextArgs)
}

func (state *analyzer) substituteDynAssocList(args []*Type, assoc map[string]*Type) ([]*Type, bool) {
	changed := false
	nextArgs := make([]*Type, len(args))

	for idx, arg := range args {
		sub := state.substituteDynAssoc(arg, assoc)
		nextArgs[idx] = sub

		if sub != arg {
			changed = true
		}
	}

	return nextArgs, changed
}
