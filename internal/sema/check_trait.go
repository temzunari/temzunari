package sema

import (
	"fmt"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

func (state *analyzer) collectTraitSymbol(mod *Module, decl *ast.TraitDecl) {
	if !decl.Name.IsValid() {
		return
	}

	sym := newBaseSymbol(state.alloc.nextID(), SymTrait, decl.Name.Name, mod.ID, decl.Name.Span)
	sym.Public = decl.Public
	sym.Decl = decl

	info := &TraitInfo{
		Name:        decl.Name.Name,
		Module:      mod.ID,
		ModulePath:  mod.Path,
		Symbol:      sym,
		Decl:        decl,
		TypeParams:  nil,
		SuperTraits: nil,
		AssocTypes:  nil,
		Methods:     nil,
	}
	sym.Type = state.types.NewTrait(info)

	if prev, inserted := mod.Scope.Define(sym); !inserted {
		state.reportDuplicate(decl.Name.Name, decl.Name.Span, prev.Span)

		return
	}

	mod.Info.Defs[decl] = sym
	mod.Traits = append(mod.Traits, info)
}

func (state *analyzer) collectImplementDecl(mod *Module, decl *ast.ImplementDecl) {
	impl := &ImplInfo{
		Module:     mod.ID,
		Decl:       decl,
		TypeParams: nil,
		Trait:      nil,
		TraitArgs:  nil,
		Target:     nil,
		Bounds:     nil,
		AssocTypes: make(map[string]*Type),
		Methods:    make(map[string]*Symbol),
		MethodList: nil,
	}
	mod.Impls = append(mod.Impls, impl)
}

func (state *analyzer) resolveEnumVariants(mod *Module, sym *Symbol, decl *ast.TypeDecl, enumType *ast.EnumType) {
	if sym.Type == nil || sym.Type.Enum == nil {
		return
	}

	info := sym.Type.Enum
	if info.Variants != nil {
		return
	}

	scope := NewScope(mod.Scope)
	typeParams := state.resolveTypeParams(decl.TypeParams, sym.ID, mod.ID, scope, mod.Info)
	info.TypeParams = typeParams
	info.TypeArgs = slices.Clone(typeParams)
	info.Origin = sym

	seen := make(map[string]source.Span, len(enumType.Variants))
	variants := make([]*VariantInfo, 0, len(enumType.Variants))

	for idx, vDecl := range enumType.Variants {
		if !vDecl.Name.IsValid() {
			continue
		}

		if prevSpan, dup := seen[vDecl.Name.Name]; dup {
			state.reportDuplicate(vDecl.Name.Name, vDecl.Name.Span, prevSpan)

			continue
		}

		seen[vDecl.Name.Name] = vDecl.Name.Span
		fields := state.resolveFuncParams(vDecl.Fields, scope)
		variants = append(variants, &VariantInfo{
			Name:   vDecl.Name.Name,
			Tag:    uint16(idx),
			Fields: fields,
			Decl:   vDecl,
		})
	}

	info.Variants = variants
	mod.Info.TypeExprTypes[enumType] = sym.Type
}

func (state *analyzer) resolveTraitSignature(mod *Module, info *TraitInfo) {
	decl := info.Decl
	if decl == nil {
		return
	}

	traitScope := NewScope(mod.Scope)
	info.TypeParams = state.resolveTypeParams(decl.TypeParams, info.Symbol.ID, mod.ID, traitScope, mod.Info)

	selfType := state.types.NewTypeParam(&TypeParamInfo{
		Name:  typeNameSelf,
		Index: 0,
		Owner: info.Symbol.ID,
	})
	selfSym := newBaseSymbol(state.alloc.nextID(), SymTypeParam, typeNameSelf, mod.ID, decl.Name.Span)
	selfSym.Type = selfType
	_, _ = traitScope.Define(selfSym)

	for _, assoc := range decl.AssocTypes {
		if assoc.Name.IsValid() {
			info.AssocTypes = append(info.AssocTypes, assoc.Name.Name)
		}
	}

	for _, sup := range decl.SuperTraits {
		bound := state.resolveTraitBound(sup, traitScope)
		if bound != nil {
			info.SuperTraits = append(info.SuperTraits, bound)
		}
	}

	prevTrait := state.currentTrait
	prevSelf := state.currentSelf
	state.currentTrait = info
	state.currentSelf = selfType

	for _, mDecl := range decl.Methods {
		state.resolveTraitMethodSignature(mod, info, traitScope, mDecl)
	}

	state.currentTrait = prevTrait
	state.currentSelf = prevSelf
}

func (state *analyzer) resolveTraitMethodSignature(
	mod *Module,
	info *TraitInfo,
	traitScope *Scope,
	mDecl *ast.FunctionDecl,
) {
	if !mDecl.Name.IsValid() {
		return
	}

	mSym := newBaseSymbol(state.alloc.nextID(), SymFunc, mDecl.Name.Name, mod.ID, mDecl.Name.Span)
	mSym.Public = true
	mSym.Decl = mDecl
	mSym.IsConstFunc = mDecl.IsConst
	mod.Info.Defs[mDecl] = mSym

	mScope := NewScope(traitScope)
	mTypeParams := state.resolveTypeParams(mDecl.TypeParams, mSym.ID, mod.ID, mScope, mod.Info)
	params := state.resolveFuncParams(mDecl.Params, mScope)

	retType := state.types.Void()
	if mDecl.ReturnType != nil {
		retType = state.resolveTypeExpr(mDecl.ReturnType, mScope)
	}

	bounds := state.resolveWherePredicates(mDecl.Where, mScope)
	mSym.Type = state.types.NewFunc(newFuncTypeInfo(mTypeParams, params, retType, bounds))

	info.Methods = append(info.Methods, &TraitMethodInfo{
		Name:       mDecl.Name.Name,
		Symbol:     mSym,
		HasDefault: mDecl.Body != nil,
		Decl:       mDecl,
	})
}

func (state *analyzer) resolveImplementSignature(mod *Module, impl *ImplInfo) {
	decl := impl.Decl
	if decl == nil {
		return
	}

	implScope := NewScope(mod.Scope)
	ownerID := state.alloc.nextID()
	impl.TypeParams = state.resolveTypeParams(decl.TypeParams, ownerID, mod.ID, implScope, mod.Info)

	targetType := state.resolveValueTypeExpr(decl.Target, implScope)
	impl.Target = targetType
	state.resolveImplTraitRef(impl, decl.Trait, implScope)

	selfSym := newBaseSymbol(state.alloc.nextID(), SymType, typeNameSelf, mod.ID, decl.Target.Span())
	selfSym.Type = targetType
	_, _ = implScope.Define(selfSym)

	impl.Bounds = state.resolveWherePredicates(decl.Where, implScope)

	prevImpl := state.currentImpl
	prevSelf := state.currentSelf
	state.currentImpl = impl
	state.currentSelf = targetType

	for _, assoc := range decl.AssocTypes {
		if assoc.Name.IsValid() && assoc.Type != nil {
			impl.AssocTypes[assoc.Name.Name] = state.resolveValueTypeExpr(assoc.Type, implScope)
		}
	}

	for _, mDecl := range decl.Methods {
		state.resolveImplMethodSignature(mod, impl, implScope, mDecl)
	}

	state.fillImplDefaultMethods(mod, impl, implScope)

	state.currentImpl = prevImpl
	state.currentSelf = prevSelf

	state.program.Impls = append(state.program.Impls, impl)
}

func (state *analyzer) resolveImplTraitRef(impl *ImplInfo, traitExpr ast.TypeExpr, implScope *Scope) {
	namedTrait, ok := traitExpr.(*ast.NamedType)
	if !ok {
		return
	}

	traitSym := state.lookupNamedTypeSymbol(namedTrait.Path, implScope)
	if traitSym == nil {
		return
	}

	if traitSym.Kind == SymTrait && traitSym.Type != nil {
		impl.Trait = traitSym.Type.Trait

		return
	}

	state.reportError(
		diagCodeTypeMismatch,
		fmt.Sprintf("`%s` is not a trait", namedTrait.Path.String()),
		"expected a trait name",
		"",
		traitExpr.Span(),
	)
}

func (state *analyzer) resolveImplMethodSignature(
	mod *Module,
	impl *ImplInfo,
	implScope *Scope,
	mDecl *ast.FunctionDecl,
) {
	if !mDecl.Name.IsValid() {
		return
	}

	mSym := newBaseSymbol(state.alloc.nextID(), SymFunc, mDecl.Name.Name, mod.ID, mDecl.Name.Span)
	mSym.Public = mDecl.Public || impl.Trait != nil
	mSym.Decl = mDecl
	mSym.IsConstFunc = mDecl.IsConst
	mSym.OwnerImpl = impl
	mod.Info.Defs[mDecl] = mSym

	mScope := NewScope(implScope)
	mTypeParams := state.resolveTypeParams(mDecl.TypeParams, mSym.ID, mod.ID, mScope, mod.Info)
	params := state.resolveFuncParams(mDecl.Params, mScope)

	retType := state.types.Void()
	if mDecl.ReturnType != nil {
		retType = state.resolveTypeExpr(mDecl.ReturnType, mScope)
	}

	bounds := state.resolveWherePredicates(mDecl.Where, mScope)

	allTypeParams := append(slices.Clone(impl.TypeParams), mTypeParams...)
	allBounds := mergeBounds(impl.Bounds, bounds)
	mSym.Type = state.types.NewFunc(newFuncTypeInfo(allTypeParams, params, retType, allBounds))

	impl.Methods[mDecl.Name.Name] = mSym
	impl.MethodList = append(impl.MethodList, mSym)
}

func (state *analyzer) fillImplDefaultMethods(mod *Module, impl *ImplInfo, implScope *Scope) {
	if impl.Trait == nil {
		return
	}

	for _, traitMethod := range impl.Trait.Methods {
		if _, overridden := impl.Methods[traitMethod.Name]; overridden {
			continue
		}

		if !traitMethod.HasDefault || traitMethod.Decl == nil {
			continue
		}

		mDecl := traitMethod.Decl
		mSym := newBaseSymbol(state.alloc.nextID(), SymFunc, traitMethod.Name, mod.ID, mDecl.Name.Span)
		mSym.Public = true
		mSym.Decl = mDecl
		mSym.OwnerImpl = impl

		mScope := NewScope(implScope)
		params := state.resolveFuncParams(mDecl.Params, mScope)

		retType := state.types.Void()
		if mDecl.ReturnType != nil {
			retType = state.resolveTypeExpr(mDecl.ReturnType, mScope)
		}

		mSym.Type = state.types.NewFunc(newFuncTypeInfo(
			slices.Clone(impl.TypeParams),
			params,
			retType,
			impl.Bounds,
		))

		impl.Methods[traitMethod.Name] = mSym
		impl.MethodList = append(impl.MethodList, mSym)
	}
}

func (state *analyzer) checkImplementBodies(mod *Module, impl *ImplInfo) {
	if impl == nil || impl.Decl == nil {
		return
	}

	implScope := NewScope(mod.Scope)

	for _, typeParam := range impl.Decl.TypeParams {
		if tpSym, ok := mod.Info.Defs[typeParam]; ok {
			_, _ = implScope.Define(tpSym)
		}
	}

	selfSym := newBaseSymbol(state.alloc.nextID(), SymType, typeNameSelf, mod.ID, impl.Decl.Target.Span())
	selfSym.Type = impl.Target
	_, _ = implScope.Define(selfSym)

	prevImpl := state.currentImpl
	prevSelf := state.currentSelf
	state.currentImpl = impl
	state.currentSelf = impl.Target

	for _, mSym := range impl.MethodList {
		mDecl, ok := mSym.Decl.(*ast.FunctionDecl)
		if !ok || mDecl == nil || mDecl.Body == nil {
			continue
		}

		checkScope := state.resolveMethodCheckScope(mod, impl, implScope, selfSym, mDecl)
		state.checkMethodBody(mod, mSym, mDecl, checkScope)
	}

	state.currentImpl = prevImpl
	state.currentSelf = prevSelf
}

func (state *analyzer) resolveMethodCheckScope(
	mod *Module,
	impl *ImplInfo,
	implScope *Scope,
	selfSym *Symbol,
	mDecl *ast.FunctionDecl,
) *Scope {
	if impl.Trait == nil || impl.Trait.Module == mod.ID || !isDefaultTraitMethod(impl, mDecl) {
		return implScope
	}

	traitMod, exists := state.program.ModulesByID[impl.Trait.Module]
	if !exists {
		return implScope
	}

	checkScope := NewScope(traitMod.Scope)
	_, _ = checkScope.Define(selfSym)

	return checkScope
}

func isDefaultTraitMethod(impl *ImplInfo, decl *ast.FunctionDecl) bool {
	if impl.Trait == nil {
		return false
	}

	for _, tm := range impl.Trait.Methods {
		if tm.Decl == decl {
			return true
		}
	}

	return false
}

func (state *analyzer) checkMethodBody(mod *Module, sym *Symbol, decl *ast.FunctionDecl, parentScope *Scope) {
	if sym.Type == nil || sym.Type.Func == nil {
		return
	}

	fnType := sym.Type.Func
	fnScope, paramSyms := state.prepareMethodScope(mod, decl, fnType, parentScope)

	fnInfo := &FuncInfo{
		Symbol:       sym,
		Decl:         decl,
		Params:       paramSyms,
		Captures:     nil,
		OwnerImpl:    sym.OwnerImpl,
		IsClosure:    false,
		ClosureLit:   nil,
		IsExtern:     false,
		ExternSymbol: "",
	}
	mod.Funcs = append(mod.Funcs, fnInfo)

	prevFunc := state.currentFunc
	prevScope := state.currentScope
	prevLoop := state.loopDepth

	state.currentFunc = fnInfo
	state.currentScope = fnScope
	state.loopDepth = 0

	if decl.Body != nil {
		state.checkBlockStatements(decl.Body, fnScope)
		state.checkFuncReturnReachability(sym, fnType, decl)
	}

	state.currentFunc = prevFunc
	state.currentScope = prevScope
	state.loopDepth = prevLoop
}

func (state *analyzer) prepareMethodScope(
	mod *Module,
	decl *ast.FunctionDecl,
	fnType *FuncTypeInfo,
	parentScope *Scope,
) (*Scope, []*Symbol) {
	fnScope := NewScope(parentScope)

	for _, typeParam := range decl.TypeParams {
		if tpSym, exists := mod.Info.Defs[typeParam]; exists {
			_, _ = fnScope.Define(tpSym)
		}
	}

	paramSyms := make([]*Symbol, 0, len(fnType.Params))

	for idx, param := range decl.Params {
		if idx >= len(fnType.Params) || !param.Name.IsValid() {
			continue
		}

		paramInfo := fnType.Params[idx]
		paramSym := newBaseSymbol(state.alloc.nextID(), SymParam, paramInfo.Name, mod.ID, paramInfo.Span)
		paramSym.Type = paramInfo.Type
		paramSym.Decl = param
		_, _ = fnScope.Define(paramSym)
		mod.Info.Defs[param] = paramSym
		paramSyms = append(paramSyms, paramSym)
	}

	return fnScope, paramSyms
}

func (state *analyzer) resolveWherePredicates(preds []*ast.WherePredicate, scope *Scope) map[*Type][]*TraitBoundInfo {
	if len(preds) == 0 {
		return nil
	}

	result := make(map[*Type][]*TraitBoundInfo, len(preds))

	for _, pred := range preds {
		if !pred.Target.IsValid() {
			continue
		}

		sym, ok := scope.Lookup(pred.Target.Name)
		if !ok || sym.Kind != SymTypeParam || sym.Type == nil {
			state.reportError(
				diagCodeUndefinedSymbol,
				fmt.Sprintf("unknown type parameter `%s` in `where` clause", pred.Target.Name),
				"not a generic type parameter in scope",
				"",
				pred.Target.Span,
			)

			continue
		}

		for _, boundAST := range pred.Bounds {
			bound := state.resolveTraitBound(boundAST, scope)
			if bound != nil {
				result[sym.Type] = append(result[sym.Type], bound)
			}
		}
	}

	return result
}

func (state *analyzer) resolveTraitBound(boundAST *ast.TraitBound, scope *Scope) *TraitBoundInfo {
	if boundAST == nil {
		return nil
	}

	if boundAST.Func != nil {
		fnTyp := state.resolveFuncTypeExpr(boundAST.Func, scope)
		if fnTyp.IsInvalid() || fnTyp.Func == nil {
			return nil
		}

		return &TraitBoundInfo{
			Trait:            nil,
			TypeArgs:         nil,
			AssocConstraints: nil,
			Callable:         fnTyp.Func,
		}
	}

	return state.resolveNamedTraitBound(boundAST, scope)
}

func (state *analyzer) resolveNamedTraitBound(boundAST *ast.TraitBound, scope *Scope) *TraitBoundInfo {
	if boundAST.Named == nil || !boundAST.Named.Path.IsValid() {
		return nil
	}

	sym := state.lookupNamedTypeSymbol(boundAST.Named.Path, scope)
	if sym == nil {
		return nil
	}

	if sym.Kind != SymTrait || sym.Type == nil || sym.Type.Trait == nil {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("`%s` is not a trait", boundAST.Named.Path.String()),
			"expected a trait name in constraint bound",
			"",
			boundAST.Span(),
		)

		return nil
	}

	var typeArgs []*Type
	for _, arg := range boundAST.Named.TypeArgs {
		typeArgs = append(typeArgs, state.resolveValueTypeExpr(arg, scope))
	}

	var assoc map[string]*Type
	if len(boundAST.Named.AssocBindings) > 0 {
		assoc = make(map[string]*Type, len(boundAST.Named.AssocBindings))
		for _, binding := range boundAST.Named.AssocBindings {
			assoc[binding.Name.Name] = state.resolveValueTypeExpr(binding.Type, scope)
		}
	}

	return &TraitBoundInfo{
		Trait:            sym.Type.Trait,
		TypeArgs:         typeArgs,
		AssocConstraints: assoc,
		Callable:         nil,
	}
}

func (state *analyzer) resolveFuncTypeExpr(fnType *ast.FuncType, scope *Scope) *Type {
	params := state.resolveFuncParams(fnType.Params, scope)

	retType := state.types.Void()
	if fnType.ReturnType != nil {
		retType = state.resolveTypeExpr(fnType.ReturnType, scope)
	}

	resolved := state.types.NewFunc(newFuncTypeInfo(nil, params, retType, nil))
	state.currentMod.Info.TypeExprTypes[fnType] = resolved

	return resolved
}

func (state *analyzer) resolveArrayTypeExpr(arrType *ast.ArrayType, scope *Scope) *Type {
	length, ok := state.evalComptimeUint64(state.currentMod, arrType.Len, arrType.Len.Span())
	if !ok {
		return state.types.Invalid()
	}

	elem := state.resolveValueTypeExpr(arrType.Elem, scope)
	resolved := state.types.Array(elem, length)
	state.currentMod.Info.TypeExprTypes[arrType] = resolved

	return resolved
}

func (state *analyzer) resolvePointerTypeExpr(ptrType *ast.PointerType, scope *Scope) *Type {
	elem := state.resolveValueTypeExpr(ptrType.Elem, scope)
	resolved := state.types.Pointer(elem, ptrType.Const)
	state.currentMod.Info.TypeExprTypes[ptrType] = resolved

	return resolved
}

func (state *analyzer) resolveAssocTypePath(path ast.Path, scope *Scope) (*Type, bool) {
	if len(path.Segments) != qualifiedTypeSegments {
		return nil, false
	}

	head := path.Segments[0].Name
	member := path.Segments[1].Name

	if head == typeNameSelf {
		if assocTyp, ok := state.resolveSelfAssocType(member); ok {
			return assocTyp, true
		}
	}

	return state.resolveBoundedAssocType(head, member, scope)
}

func (state *analyzer) resolveSelfAssocType(member string) (*Type, bool) {
	if state.currentImpl != nil {
		if assocTyp, ok := state.currentImpl.AssocTypes[member]; ok {
			return assocTyp, true
		}
	}

	if state.currentTrait != nil && state.currentTrait.HasAssocType(member) {
		return state.types.NewTypeParam(&TypeParamInfo{
			Name:  "Self." + member,
			Index: 0,
			Owner: state.currentTrait.Symbol.ID,
		}), true
	}

	return nil, false
}

func (state *analyzer) resolveBoundedAssocType(head, member string, scope *Scope) (*Type, bool) {
	sym, ok := scope.Lookup(head)
	if !ok || sym.Kind != SymTypeParam || sym.Type == nil {
		return nil, false
	}

	for _, bound := range state.boundsForTypeParam(sym.Type) {
		if assocTyp, exists := bound.AssocConstraints[member]; exists {
			return assocTyp, true
		}
	}

	return nil, false
}

func (state *analyzer) boundsForTypeParam(typeParam *Type) []*TraitBoundInfo {
	if typeParam == nil || typeParam.Kind != TypeTypeParam {
		return nil
	}

	var bounds []*TraitBoundInfo

	if state.currentFunc != nil && state.currentFunc.Symbol != nil &&
		state.currentFunc.Symbol.Type != nil && state.currentFunc.Symbol.Type.Func != nil {
		bounds = append(bounds, state.currentFunc.Symbol.Type.Func.Bounds[typeParam]...)
	}

	if state.currentImpl != nil && state.currentImpl.Bounds != nil {
		bounds = append(bounds, state.currentImpl.Bounds[typeParam]...)
	}

	return bounds
}

func (state *analyzer) typeHasTrait(typ *Type, targetTrait *TraitInfo) bool {
	if typ == nil || typ.IsInvalid() || targetTrait == nil {
		return true
	}

	if typ.Kind == TypeTypeParam {
		return state.typeParamHasTrait(typ, targetTrait)
	}

	if state.primitiveSatisfiesTrait(typ, targetTrait) {
		return true
	}

	if impl, _ := state.program.LookupTraitImpl(targetTrait, typ); impl != nil {
		return true
	}

	return state.subtraitImplMatches(typ, targetTrait)
}

func (state *analyzer) typeParamHasTrait(typ *Type, targetTrait *TraitInfo) bool {
	for _, bound := range state.boundsForTypeParam(typ) {
		if traitImplies(bound.Trait, targetTrait) {
			return true
		}
	}

	return false
}

func (state *analyzer) subtraitImplMatches(typ *Type, targetTrait *TraitInfo) bool {
	for _, impl := range state.program.Impls {
		if impl.Trait == nil || !traitImplies(impl.Trait, targetTrait) {
			continue
		}

		if state.types.Identical(impl.Target, typ) {
			return true
		}

		if len(impl.TypeParams) > 0 && matchTypePattern(state.types, impl.Target, typ, make(map[*Type]*Type)) {
			return true
		}
	}

	return false
}

func (state *analyzer) primitiveSatisfiesTrait(typ *Type, targetTrait *TraitInfo) bool {
	builtins := state.program.BuiltinTraits
	if builtins == nil {
		return false
	}

	if typ.Kind == TypeInt || typ.Kind == TypeBool || typ == builtins.Ordering {
		return targetTrait == builtins.PartialEq || targetTrait == builtins.Eq ||
			targetTrait == builtins.PartialOrd || targetTrait == builtins.Ord
	}

	if typ.Kind == TypeFloat {
		return targetTrait == builtins.PartialEq || targetTrait == builtins.PartialOrd
	}

	return false
}

func traitImplies(sub, sup *TraitInfo) bool {
	if sub == nil || sup == nil {
		return false
	}

	if sub == sup {
		return true
	}

	for _, bound := range sub.SuperTraits {
		if traitImplies(bound.Trait, sup) {
			return true
		}
	}

	return false
}

func (state *analyzer) satisfiesBound(concrete *Type, bound *TraitBoundInfo) bool {
	if concrete.IsInvalid() || bound == nil {
		return true
	}

	if bound.Callable != nil {
		if concrete.Kind != TypeFunc || concrete.Func == nil {
			return false
		}

		return state.types.funcTypesCompatible(bound.Callable, concrete.Func)
	}

	if bound.Trait == nil {
		return true
	}

	if !state.typeHasTrait(concrete, bound.Trait) {
		return false
	}

	return state.satisfiesAssocConstraints(concrete, bound)
}

func (state *analyzer) satisfiesAssocConstraints(concrete *Type, bound *TraitBoundInfo) bool {
	if len(bound.AssocConstraints) == 0 {
		return true
	}

	impl, _ := state.program.LookupTraitImpl(bound.Trait, concrete)
	if impl == nil {
		return false
	}

	for assocName, wantType := range bound.AssocConstraints {
		gotType, ok := impl.AssocTypes[assocName]
		if !ok || !state.types.Identical(wantType, gotType) {
			return false
		}
	}

	return true
}

func mergeBounds(first, second map[*Type][]*TraitBoundInfo) map[*Type][]*TraitBoundInfo {
	if len(first) == 0 && len(second) == 0 {
		return nil
	}

	merged := make(map[*Type][]*TraitBoundInfo, len(first)+len(second))
	for k, v := range first {
		merged[k] = append(merged[k], v...)
	}

	for k, v := range second {
		merged[k] = append(merged[k], v...)
	}

	return merged
}
