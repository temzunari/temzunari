package sema

import (
	"fmt"
	"math"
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
	sym.PackageVisible = decl.PackageVisible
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
		Module:            mod.ID,
		Decl:              decl,
		TypeParams:        nil,
		Trait:             nil,
		TraitArgs:         nil,
		Target:            nil,
		Bounds:            nil,
		AssocTypes:        make(map[string]*Type),
		Methods:           make(map[string]*Symbol),
		MethodList:        nil,
		DefaultMethodSyms: make(map[*Symbol]bool),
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

	selfType := newSimpleTypeParam(state.types, typeNameSelf, info.Symbol.ID)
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
	state.resolvedTraits[info] = true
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
			impl.AssocTypes[assoc.Name.Name] = state.resolveTypeArgExpr(assoc.Type, implScope)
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

		args := make([]*Type, len(namedTrait.TypeArgs))
		for idx, argExpr := range namedTrait.TypeArgs {
			args[idx] = state.resolveTypeArgExpr(argExpr, implScope)
		}

		if len(impl.Trait.TypeParams) > 0 {
			if filled, ok := state.fillDefaultTypeArgs(impl.Trait.TypeParams, args); ok {
				impl.TraitArgs = filled
			} else if len(args) > 0 {
				impl.TraitArgs = args
			}
		}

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
	mSym.PackageVisible = mDecl.PackageVisible
	mSym.Decl = mDecl
	mSym.IsConstFunc = mDecl.IsConst
	mSym.OwnerImpl = impl
	mod.Info.Defs[mDecl] = mSym

	mScope := NewScope(implScope)
	mTypeParams := state.resolveTypeParams(mDecl.TypeParams, mSym.ID, mod.ID, mScope, mod.Info)
	params := state.resolveFuncParams(mDecl.Params, mScope)
	retScope := state.makeCaptureReturnScope(mScope, params, mod.ID)

	retType := state.types.Void()
	if mDecl.ReturnType != nil {
		retType = state.resolveTypeExpr(mDecl.ReturnType, retScope)
	}

	bounds := state.resolveWherePredicates(mDecl.Where, mScope)

	allTypeParams := append(slices.Clone(impl.TypeParams), mTypeParams...)
	allBounds := mergeBounds(impl.Bounds, bounds)
	fnTypeInfo := newFuncTypeInfo(allTypeParams, params, retType, allBounds)
	fnTypeInfo.ReturnCapture = state.extractTypeExprCapture(mDecl.ReturnType)
	mSym.Type = state.types.NewFunc(fnTypeInfo)

	if prev, exists := impl.Methods[mDecl.Name.Name]; exists {
		state.reportDuplicate(mDecl.Name.Name, mDecl.Name.Span, prev.Span)

		return
	}

	impl.Methods[mDecl.Name.Name] = mSym
	impl.MethodList = append(impl.MethodList, mSym)
}

func (state *analyzer) fillImplDefaultMethods(mod *Module, impl *ImplInfo, implScope *Scope) {
	if impl.Trait == nil {
		return
	}

	selfSym := newBaseSymbol(state.alloc.nextID(), SymType, typeNameSelf, mod.ID, impl.Decl.Target.Span())
	selfSym.Type = impl.Target
	defaultParent := state.makeDefaultMethodScope(mod, impl, implScope, selfSym)

	for _, traitMethod := range impl.Trait.Methods {
		if _, overridden := impl.Methods[traitMethod.Name]; overridden {
			continue
		}

		if !traitMethod.HasDefault || traitMethod.Decl == nil {
			continue
		}

		mDecl := cloneFunctionDecl(traitMethod.Decl)
		state.copyMacroHygiene(traitMethod.Decl, mDecl)
		mSym := newBaseSymbol(state.alloc.nextID(), SymFunc, traitMethod.Name, mod.ID, mDecl.Name.Span)
		mSym.Public = true
		mSym.Decl = mDecl
		mSym.IsConstFunc = mDecl.IsConst
		mSym.OwnerImpl = impl
		mod.Info.Defs[mDecl] = mSym

		mScope := NewScope(defaultParent)
		mTypeParams := state.resolveTypeParams(mDecl.TypeParams, mSym.ID, mod.ID, mScope, mod.Info)
		params := state.resolveFuncParams(mDecl.Params, mScope)
		retScope := state.makeCaptureReturnScope(mScope, params, mod.ID)

		retType := state.types.Void()
		if mDecl.ReturnType != nil {
			retType = state.resolveTypeExpr(mDecl.ReturnType, retScope)
		}

		mBounds := state.resolveWherePredicates(mDecl.Where, mScope)

		allTypeParams := append(slices.Clone(impl.TypeParams), mTypeParams...)
		allBounds := mergeBounds(impl.Bounds, mBounds)
		fnTypeInfo := newFuncTypeInfo(allTypeParams, params, retType, allBounds)
		fnTypeInfo.ReturnCapture = state.extractTypeExprCapture(mDecl.ReturnType)
		mSym.Type = state.types.NewFunc(fnTypeInfo)

		impl.Methods[traitMethod.Name] = mSym
		impl.MethodList = append(impl.MethodList, mSym)
		impl.DefaultMethodSyms[mSym] = true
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

		checkScope := state.resolveMethodCheckScope(mod, impl, implScope, selfSym, mSym)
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
	mSym *Symbol,
) *Scope {
	if impl.Trait == nil || !impl.DefaultMethodSyms[mSym] {
		return implScope
	}

	return state.makeDefaultMethodScope(mod, impl, implScope, selfSym)
}

func (state *analyzer) makeDefaultMethodScope(
	mod *Module,
	impl *ImplInfo,
	implScope *Scope,
	selfSym *Symbol,
) *Scope {
	baseScope := state.makeCrossModuleDefaultScope(mod, impl, implScope, selfSym)
	if impl.Trait == nil || len(impl.Trait.TypeParams) == 0 || len(impl.TraitArgs) == 0 {
		return baseScope
	}

	traitArgScope := NewScope(baseScope)

	for idx, tp := range impl.Trait.TypeParams {
		if idx >= len(impl.TraitArgs) || tp == nil || impl.TraitArgs[idx] == nil {
			continue
		}

		argSym := newBaseSymbol(state.alloc.nextID(), SymType, tp.Name, mod.ID, impl.Decl.Span())
		argSym.Type = impl.TraitArgs[idx]
		_, _ = traitArgScope.Define(argSym)
	}

	return traitArgScope
}

func (state *analyzer) makeCrossModuleDefaultScope(
	mod *Module,
	impl *ImplInfo,
	implScope *Scope,
	selfSym *Symbol,
) *Scope {
	if impl.Trait == nil || impl.Trait.Module == mod.ID {
		return implScope
	}

	traitMod, exists := state.program.ModulesByID[impl.Trait.Module]
	if !exists {
		return implScope
	}

	crossScope := NewScope(traitMod.Scope)

	for _, typeParam := range impl.Decl.TypeParams {
		if tpSym, ok := mod.Info.Defs[typeParam]; ok {
			_, _ = crossScope.Define(tpSym)
		}
	}

	_, _ = crossScope.Define(selfSym)

	return crossScope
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
		ExternABI:    "",
		ExternSymbol: "",
		IsVariadic:    false,
		CanIgnoreUse:  false,
		IsTest:        false,
		ExpectTrap:    false,
		ExpectTrapMsg: "",
		IsBench:       false,
		IsFuzz:        false,
	}
	mod.Funcs = append(mod.Funcs, fnInfo)

	prevFunc := state.currentFunc
	prevScope := state.currentScope
	prevLoop := state.loopDepth
	prevLabels := state.loopLabels
	prevBreaks := state.breakTargets

	state.currentFunc = fnInfo
	state.currentScope = fnScope
	state.loopDepth = 0
	state.loopLabels = nil
	state.breakTargets = nil

	if decl.Body != nil {
		state.checkBlockStatements(decl.Body, fnScope)
		state.checkFuncReturnReachability(sym, fnType, decl)
		state.checkFuncCaptureSafety(fnInfo)
	}

	state.currentFunc = prevFunc
	state.currentScope = prevScope
	state.loopDepth = prevLoop
	state.loopLabels = prevLabels
	state.breakTargets = prevBreaks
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
		typeArgs = append(typeArgs, state.resolveTypeArgExpr(arg, scope))
	}

	var assoc map[string]*Type
	if len(boundAST.Named.AssocBindings) > 0 {
		assoc = make(map[string]*Type, len(boundAST.Named.AssocBindings))
		for _, binding := range boundAST.Named.AssocBindings {
			assoc[binding.Name.Name] = state.resolveTypeArgExpr(binding.Type, scope)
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
	if ident, ok := arrType.Len.(*ast.IdentExpr); ok {
		if sym, found := scope.Lookup(ident.Name); found && sym.Kind == SymTypeParam && sym.Type.IsConstParam() {
			elem := state.resolveValueTypeExpr(arrType.Elem, scope)
			resolved := state.types.ArrayWithParam(elem, sym.Type)
			state.currentMod.Info.TypeExprTypes[arrType] = resolved

			return resolved
		}
	}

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
	var elem *Type

	if !ptrType.IsMulti {
		if dynNode, ok := ptrType.Elem.(*ast.DynTraitType); ok {
			elem = state.resolveDynTraitTypeExpr(dynNode, scope)
		}
	}

	if elem == nil {
		elem = state.resolveValueTypeExpr(ptrType.Elem, scope)
	}

	var resolved *Type
	if ptrType.IsMulti {
		resolved = state.types.MultiPointer(elem, ptrType.Const)
	} else {
		resolved = state.types.Pointer(elem, ptrType.Const)
	}

	state.currentMod.Info.TypeExprTypes[ptrType] = resolved

	return resolved
}

func (state *analyzer) resolveDynTraitTypeExpr(dynType *ast.DynTraitType, scope *Scope) *Type {
	if dynType == nil || dynType.Trait == nil || !dynType.Trait.Path.IsValid() {
		return state.types.Invalid()
	}

	sym := state.lookupNamedTypeSymbol(dynType.Trait.Path, scope)
	if sym == nil || sym.Kind != SymTrait || sym.Type == nil || sym.Type.Trait == nil {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("`%s` is not a trait", dynType.Trait.Path.String()),
			"expected a trait after `dyn`",
			"",
			dynType.Span(),
		)

		return state.types.Invalid()
	}

	traitInfo := sym.Type.Trait
	typeArgs := state.resolveTypeExprSlice(dynType.Trait.TypeArgs, scope)
	assoc := state.resolveDynAssocBindings(dynType.Trait.AssocBindings, scope)

	if traitInfo.Decl == nil || state.resolvedTraits[traitInfo] {
		state.validatedDynExpr[dynType] = true
		state.validateDynCompatible(traitInfo, dynType.Span())
	} else {
		state.pendingDynChecks = append(state.pendingDynChecks, pendingDynCheck{
			node:  dynType,
			trait: traitInfo,
		})
	}

	resolved := state.types.NewDynTrait(&DynTraitInfo{
		Trait:         traitInfo,
		TypeArgs:      typeArgs,
		AssocBindings: assoc,
	})
	state.currentMod.Info.TypeExprTypes[dynType] = resolved

	return resolved
}

func (state *analyzer) resolveTypeExprSlice(exprs []ast.TypeExpr, scope *Scope) []*Type {
	resolved := make([]*Type, len(exprs))
	for idx, argAST := range exprs {
		resolved[idx] = state.resolveTypeArgExpr(argAST, scope)
	}

	return resolved
}

func (state *analyzer) resolveDynAssocBindings(
	bindings []*ast.AssocTypeBinding,
	scope *Scope,
) map[string]*Type {
	if len(bindings) == 0 {
		return nil
	}

	assoc := make(map[string]*Type, len(bindings))
	for _, binding := range bindings {
		assoc[binding.Name.Name] = state.resolveValueTypeExpr(binding.Type, scope)
	}

	return assoc
}

func (state *analyzer) resolveConstArgTypeExpr(constArg *ast.ConstArgType, _ *Scope) *Type {
	if constArg == nil || constArg.Expr == nil {
		return state.types.Invalid()
	}

	val, ok := state.evalComptimeExpr(state.currentMod, constArg.Expr, nil, 0)
	if !ok {
		state.reportError(
			diagCodeInvalidConstExpr,
			"const generic argument must be a compile-time constant",
			"cannot evaluate at compile time",
			"",
			constArg.Span(),
		)

		return state.types.Invalid()
	}

	info, valid := state.constValInfoFromComptime(val)
	if !valid {
		state.reportError(
			diagCodeInvalidConstExpr,
			"unsupported const generic argument value",
			"expected integer or boolean constant",
			"",
			constArg.Span(),
		)

		return state.types.Invalid()
	}

	resolved := state.types.NewConstVal(info)
	state.currentMod.Info.TypeExprTypes[constArg] = resolved

	return resolved
}

func (state *analyzer) constValInfoFromComptime(val comptimeVal) (*ConstValInfo, bool) {
	switch val.kind {
	case ctBool:
		return &ConstValInfo{
			Type:     state.types.Bool(),
			IntVal:   0,
			UintVal:  0,
			BoolVal:  val.boolVal,
			IsSigned: false,
		}, true
	case ctInt:
		var uintVal uint64
		if val.intVal >= 0 {
			uintVal = uint64(val.intVal)
		}

		kind := val.intKind
		if kind == IntInvalid {
			kind = Int64
		}

		return &ConstValInfo{
			Type:     state.types.Int(kind),
			IntVal:   val.intVal,
			UintVal:  uintVal,
			BoolVal:  false,
			IsSigned: true,
		}, true
	case ctUint:
		var intVal int64
		if val.uintVal <= math.MaxInt64 {
			intVal = int64(val.uintVal)
		}

		kind := val.intKind
		if kind == IntInvalid {
			kind = USize
		}

		return &ConstValInfo{
			Type:     state.types.Int(kind),
			IntVal:   intVal,
			UintVal:  val.uintVal,
			BoolVal:  false,
			IsSigned: false,
		}, true
	case ctInvalid, ctFloat, ctBytes, ctEnumVariant, ctArray, ctStruct:
		return nil, false
	}

	return nil, false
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
		return newSimpleTypeParam(state.types, "Self."+member, state.currentTrait.Symbol.ID), true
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

	if state.program.BuiltinTraits != nil {
		if targetTrait == state.program.BuiltinTraits.Send {
			return state.isTypeSend(typ)
		}

		if targetTrait == state.program.BuiltinTraits.Sync {
			return state.isTypeSync(typ)
		}
	}

	if impl, _ := state.program.LookupTraitImpl(targetTrait, typ); impl != nil {
		return true
	}

	return state.subtraitImplMatches(typ, targetTrait)
}

func (state *analyzer) typeParamHasTrait(typ *Type, targetTrait *TraitInfo) bool {
	if state.program.BuiltinTraits != nil && targetTrait == state.program.BuiltinTraits.Sized {
		return true
	}

	for _, bound := range state.boundsForTypeParam(typ) {
		if traitImplies(bound.Trait, targetTrait) {
			return true
		}
	}

	return false
}

func (state *analyzer) subtraitImplMatches(typ *Type, targetTrait *TraitInfo) bool {
	state.program.syncImplIndex()

	for _, traitInfo := range state.program.indexedTraits {
		if !traitImplies(traitInfo, targetTrait) {
			continue
		}

		for _, impl := range state.program.traitImplIndex[traitInfo] {
			bindings, matched := state.program.matchImplTargetAndArgs(impl, nil, typ)
			if !matched {
				continue
			}

			if state.program.implBoundsSatisfied(impl, bindings, 1) {
				return true
			}
		}
	}

	return false
}

func (state *analyzer) primitiveSatisfiesTrait(typ *Type, targetTrait *TraitInfo) bool {
	builtins := state.program.BuiltinTraits
	if builtins == nil {
		return false
	}

	if targetTrait == builtins.Sized {
		return typ.Kind != TypeDynTrait
	}

	if typ.Kind == TypeInt || typ.Kind == TypeBool || typ == builtins.Ordering {
		return isTotalOrderOrEqTrait(targetTrait, builtins)
	}

	if typ.Kind == TypeFloat {
		return targetTrait == builtins.PartialEq || targetTrait == builtins.PartialOrd
	}

	return false
}

func isTotalOrderOrEqTrait(targetTrait *TraitInfo, builtins *BuiltinTraits) bool {
	return targetTrait == builtins.PartialEq || targetTrait == builtins.Eq ||
		targetTrait == builtins.PartialOrd || targetTrait == builtins.Ord
}

func traitImplies(sub, sup *TraitInfo) bool {
	return traitImpliesVisited(sub, sup, make(map[*TraitInfo]bool))
}

func traitImpliesVisited(sub, sup *TraitInfo, visited map[*TraitInfo]bool) bool {
	if sub == nil || sup == nil {
		return false
	}

	if sub == sup {
		return true
	}

	if visited[sub] {
		return false
	}

	visited[sub] = true

	for _, bound := range sub.SuperTraits {
		if traitImpliesVisited(bound.Trait, sup, visited) {
			return true
		}
	}

	return false
}

func (state *analyzer) checkTraitSuperCycles(mod *Module) {
	for _, traitInfo := range mod.Traits {
		if traitInfo == nil || traitInfo.Decl == nil {
			continue
		}

		for _, superBound := range traitInfo.SuperTraits {
			if superBound == nil || superBound.Trait == nil {
				continue
			}

			if traitImplies(superBound.Trait, traitInfo) {
				state.reportError(
					diagCodeConstraintViolation,
					fmt.Sprintf("cyclic supertrait hierarchy involving trait `%s`", traitInfo.Name),
					"supertrait cycle detected",
					"break the cycle between traits",
					traitInfo.Decl.Name.Span,
				)

				break
			}
		}
	}
}

func (state *analyzer) validateModuleImpls(mod *Module) {
	for _, impl := range mod.Impls {
		if impl == nil || impl.Decl == nil || impl.Trait == nil || impl.Target == nil || impl.Target.IsInvalid() {
			continue
		}

		state.checkDuplicateTraitImpl(impl)
		state.checkImplTraitArgs(impl)
		state.checkImplAssocTypes(impl)
		state.checkImplMethods(impl)
		state.checkImplSuperTraits(impl)
	}
}

func (state *analyzer) checkDuplicateTraitImpl(impl *ImplInfo) {
	state.program.syncImplIndex()

	for _, other := range state.program.traitImplIndex[impl.Trait] {
		if other == impl || other.Target == nil {
			continue
		}

		if !state.traitImplsOverlap(impl, other) {
			continue
		}

		if shouldDeferOverlapDiag(impl, other) {
			continue
		}

		otherSpan := zeroSpan()
		if other.Decl != nil {
			otherSpan = other.Decl.Span()
		}

		state.reportErrorWithSecondary(
			diagCodeDuplicateDecl,
			fmt.Sprintf(
				"conflicting implementation of trait `%s` for `%s` (overlaps with `%s`)",
				impl.Trait.Name,
				impl.Target.String(),
				other.Target.String(),
			),
			"overlapping trait implementation",
			"remove one of the conflicting implementations or make their target types disjoint",
			impl.Decl.Span(),
			otherSpan,
			"conflicting implementation declared here",
		)

		return
	}
}

func shouldDeferOverlapDiag(impl, other *ImplInfo) bool {
	if other.Module == impl.Module && other.Decl != nil && other.Decl.Span().Start > impl.Decl.Span().Start {
		return true
	}

	return other.Module > impl.Module
}

func (state *analyzer) traitImplsOverlap(left, right *ImplInfo) bool {
	if len(left.TraitArgs) != len(right.TraitArgs) {
		return false
	}

	subst := make(map[*Type]*Type)
	if !state.unifyCoherenceTypes(left.Target, right.Target, subst) {
		return false
	}

	for idx := range left.TraitArgs {
		if !state.unifyCoherenceTypes(left.TraitArgs[idx], right.TraitArgs[idx], subst) {
			return false
		}
	}

	return true
}

func (state *analyzer) unifyCoherenceTypes(left, right *Type, subst map[*Type]*Type) bool {
	left = derefCoherenceVar(left, subst)
	right = derefCoherenceVar(right, subst)

	if left == nil || right == nil || left.IsInvalid() || right.IsInvalid() {
		return false
	}

	if state.types.Identical(left, right) {
		return true
	}

	if left.Kind == TypeTypeParam {
		return bindCoherenceVar(left, right, subst)
	}

	if right.Kind == TypeTypeParam {
		return bindCoherenceVar(right, left, subst)
	}

	if left.Kind != right.Kind {
		return false
	}

	return state.unifyCoherenceComposite(left, right, subst)
}

func derefCoherenceVar(typ *Type, subst map[*Type]*Type) *Type {
	for typ != nil && typ.Kind == TypeTypeParam {
		next, ok := subst[typ]
		if !ok || next == typ {
			break
		}

		typ = next
	}

	return typ
}

func bindCoherenceVar(tp, target *Type, subst map[*Type]*Type) bool {
	if coherenceOccursIn(tp, target, subst) {
		return false
	}

	subst[tp] = target

	return true
}

func coherenceOccursIn(typeVar, typ *Type, subst map[*Type]*Type) bool {
	typ = derefCoherenceVar(typ, subst)
	if typ == nil {
		return false
	}

	if typ == typeVar {
		return true
	}

	return coherenceOccursInChildren(typeVar, typ, subst)
}

func coherenceOccursInChildren(typeVar, typ *Type, subst map[*Type]*Type) bool {
	switch typ.Kind {
	case TypePointer:
		return coherenceOccursIn(typeVar, typ.PtrElem, subst)
	case TypeSlice:
		return coherenceOccursIn(typeVar, typ.SliceElem, subst)
	case TypeArray:
		return coherenceOccursInArray(typeVar, typ, subst)
	case TypeStruct:
		return typ.Struct != nil && coherenceOccursInSlice(typeVar, typ.Struct.TypeArgs, subst)
	case TypeEnum:
		return typ.Enum != nil && coherenceOccursInSlice(typeVar, typ.Enum.TypeArgs, subst)
	case TypeFunc:
		return coherenceOccursInFunc(typeVar, typ.Func, subst)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeDistinct,
		TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return false
	}

	return false
}

func coherenceOccursInArray(typeVar, typ *Type, subst map[*Type]*Type) bool {
	return coherenceOccursIn(typeVar, typ.ArrayElem, subst) ||
		coherenceOccursIn(typeVar, typ.ArrayLenParam, subst)
}

func coherenceOccursInFunc(typeVar *Type, fnInfo *FuncTypeInfo, subst map[*Type]*Type) bool {
	if fnInfo == nil {
		return false
	}

	for _, param := range fnInfo.Params {
		if coherenceOccursIn(typeVar, param.Type, subst) {
			return true
		}
	}

	return coherenceOccursIn(typeVar, fnInfo.Return, subst)
}

func coherenceOccursInSlice(tp *Type, elems []*Type, subst map[*Type]*Type) bool {
	for _, elem := range elems {
		if coherenceOccursIn(tp, elem, subst) {
			return true
		}
	}

	return false
}

func (state *analyzer) unifyCoherenceComposite(left, right *Type, subst map[*Type]*Type) bool {
	switch left.Kind {
	case TypePointer, TypeSlice, TypeArray:
		return state.unifyCoherenceContainer(left, right, subst)
	case TypeStruct:
		return state.unifyCoherenceStruct(left.Struct, right.Struct, subst)
	case TypeEnum:
		return state.unifyCoherenceEnum(left.Enum, right.Enum, subst)
	case TypeFunc:
		return state.unifyCoherenceFunc(left.Func, right.Func, subst)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeDistinct,
		TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return false
	}

	return false
}

func (state *analyzer) unifyCoherenceFunc(left, right *FuncTypeInfo, subst map[*Type]*Type) bool {
	if left == nil || right == nil || len(left.Params) != len(right.Params) {
		return false
	}

	for idx := range left.Params {
		if !state.unifyCoherenceTypes(left.Params[idx].Type, right.Params[idx].Type, subst) {
			return false
		}
	}

	return state.unifyCoherenceTypes(left.Return, right.Return, subst)
}

func (state *analyzer) unifyCoherenceContainer(left, right *Type, subst map[*Type]*Type) bool {
	if left.Kind == TypePointer {
		return left.PtrConst == right.PtrConst && left.PtrMulti == right.PtrMulti &&
			state.unifyCoherenceTypes(left.PtrElem, right.PtrElem, subst)
	}

	if left.Kind == TypeSlice {
		return left.SliceConst == right.SliceConst &&
			state.unifyCoherenceTypes(left.SliceElem, right.SliceElem, subst)
	}

	if !state.unifyCoherenceArrayLen(left, right, subst) {
		return false
	}

	return state.unifyCoherenceTypes(left.ArrayElem, right.ArrayElem, subst)
}

func (state *analyzer) unifyCoherenceArrayLen(left, right *Type, subst map[*Type]*Type) bool {
	if left.ArrayLenParam == nil && right.ArrayLenParam == nil {
		return left.ArrayLen == right.ArrayLen
	}

	leftLen := left.ArrayLenParam
	if leftLen == nil {
		leftLen = state.makeUsizeConstVal(left.ArrayLen)
	}

	rightLen := right.ArrayLenParam
	if rightLen == nil {
		rightLen = state.makeUsizeConstVal(right.ArrayLen)
	}

	return state.unifyCoherenceTypes(leftLen, rightLen, subst)
}

func (state *analyzer) makeUsizeConstVal(val uint64) *Type {
	var signed int64
	if val <= math.MaxInt64 {
		signed = int64(val)
	}

	return state.types.NewConstVal(&ConstValInfo{
		Type:     state.types.Int(USize),
		IntVal:   signed,
		UintVal:  val,
		BoolVal:  false,
		IsSigned: false,
	})
}

func (state *analyzer) unifyCoherenceStruct(left, right *StructInfo, subst map[*Type]*Type) bool {
	if left == nil || right == nil || left.IsTuple != right.IsTuple || len(left.TypeArgs) != len(right.TypeArgs) {
		return false
	}

	if !left.IsTuple && left.Origin != right.Origin {
		return false
	}

	for idx := range left.TypeArgs {
		if !state.unifyCoherenceTypes(left.TypeArgs[idx], right.TypeArgs[idx], subst) {
			return false
		}
	}

	return true
}

func (state *analyzer) unifyCoherenceEnum(left, right *EnumInfo, subst map[*Type]*Type) bool {
	if left == nil || right == nil || left.Origin != right.Origin || len(left.TypeArgs) != len(right.TypeArgs) {
		return false
	}

	for idx := range left.TypeArgs {
		if !state.unifyCoherenceTypes(left.TypeArgs[idx], right.TypeArgs[idx], subst) {
			return false
		}
	}

	return true
}

func (state *analyzer) checkImplTraitArgs(impl *ImplInfo) {
	want := len(impl.Trait.TypeParams)

	got := len(impl.TraitArgs)
	if want != got {
		state.reportError(
			diagCodeWrongArgCount,
			fmt.Sprintf("trait `%s` expects %d type arguments, got %d", impl.Trait.Name, want, got),
			"wrong number of trait type arguments",
			"",
			impl.Decl.Span(),
		)

		return
	}

	var argASTs []ast.TypeExpr
	if namedTrait, ok := impl.Decl.Trait.(*ast.NamedType); ok {
		argASTs = namedTrait.TypeArgs
	}

	state.validateGenericTypeArgs(impl.Trait.TypeParams, impl.TraitArgs, argASTs, impl.Decl.Span())
}

func (state *analyzer) checkImplAssocTypes(impl *ImplInfo) {
	for _, assocName := range impl.Trait.AssocTypes {
		if _, ok := impl.AssocTypes[assocName]; !ok {
			msg := fmt.Sprintf(
				"missing associated type `%s` in implementation of `%s` for `%s`",
				assocName, impl.Trait.Name, impl.Target.String(),
			)
			state.reportError(diagCodeConstraintViolation, msg, "missing associated type", "", impl.Decl.Span())
		}
	}

	for _, assocDecl := range impl.Decl.AssocTypes {
		if assocDecl.Name.IsValid() && !impl.Trait.HasAssocType(assocDecl.Name.Name) {
			msg := fmt.Sprintf("associated type `%s` is not a member of trait `%s`", assocDecl.Name.Name, impl.Trait.Name)
			state.reportError(diagCodeUndefinedSymbol, msg, "not declared in trait", "", assocDecl.Name.Span)
		}
	}
}

func (state *analyzer) checkImplMethods(impl *ImplInfo) {
	for _, traitMethod := range impl.Trait.Methods {
		implSym, ok := impl.Methods[traitMethod.Name]
		if !ok {
			msg := fmt.Sprintf(
				"missing required method `%s` in implementation of `%s` for `%s`",
				traitMethod.Name, impl.Trait.Name, impl.Target.String(),
			)
			state.reportError(diagCodeConstraintViolation, msg, "missing trait method", "", impl.Decl.Span())

			continue
		}

		if impl.DefaultMethodSyms[implSym] {
			continue
		}

		state.checkImplMethodSignatureMatch(impl, traitMethod, implSym)
	}

	for _, mDecl := range impl.Decl.Methods {
		if !mDecl.Name.IsValid() {
			continue
		}

		if _, exists := impl.Trait.Method(mDecl.Name.Name); !exists {
			state.reportError(
				diagCodeUndefinedSymbol,
				fmt.Sprintf("method `%s` is not a member of trait `%s`", mDecl.Name.Name, impl.Trait.Name),
				"not declared in trait",
				"",
				mDecl.Name.Span,
			)
		}
	}
}

func (state *analyzer) checkImplMethodSignatureMatch(impl *ImplInfo, traitMethod *TraitMethodInfo, implSym *Symbol) {
	expectedFn := funcTypeInfoOfSymbol(traitMethod.Symbol)
	actualFn := funcTypeInfoOfSymbol(implSym)

	if expectedFn == nil || actualFn == nil {
		return
	}

	state.checkImplMethodConstAndGenerics(impl, traitMethod, implSym, expectedFn, actualFn)

	if len(expectedFn.Params) != len(actualFn.Params) {
		msg := fmt.Sprintf(
			"method `%s` has %d parameters, trait `%s` expects %d",
			traitMethod.Name, len(actualFn.Params), impl.Trait.Name, len(expectedFn.Params),
		)
		state.reportErrorWithSecondary(
			diagCodeTypeMismatch,
			msg,
			"signature mismatch with trait",
			"",
			implSym.Span,
			traitMethod.Symbol.Span,
			fmt.Sprintf("trait method `%s` declared here", traitMethod.Name),
		)

		return
	}

	bindings := buildTraitImplBindings(impl, expectedFn, actualFn)
	state.checkImplMethodParamTypes(impl, traitMethod.Name, expectedFn.Params, actualFn.Params, bindings)
	state.checkImplMethodReturnType(
		impl, traitMethod.Name, expectedFn.Return, actualFn.Return, implSym.Span, traitMethod.Symbol.Span, bindings,
	)
}

func (state *analyzer) checkImplMethodConstAndGenerics(
	impl *ImplInfo,
	traitMethod *TraitMethodInfo,
	implSym *Symbol,
	expectedFn, actualFn *FuncTypeInfo,
) {
	if traitMethod.Symbol.IsConstFunc != implSym.IsConstFunc {
		msg := fmt.Sprintf(
			"method `%s` `const` qualifier does not match trait `%s`",
			traitMethod.Name, impl.Trait.Name,
		)
		state.reportErrorWithSecondary(
			diagCodeTypeMismatch,
			msg,
			"const modifier mismatch with trait",
			"",
			implSym.Span,
			traitMethod.Symbol.Span,
			fmt.Sprintf("trait method `%s` declared here", traitMethod.Name),
		)
	}

	actualMethodTPs := len(actualFn.TypeParams) - len(impl.TypeParams)
	if actualMethodTPs != len(expectedFn.TypeParams) {
		msg := fmt.Sprintf(
			"method `%s` has %d generic parameter(s), trait `%s` expects %d",
			traitMethod.Name, actualMethodTPs, impl.Trait.Name, len(expectedFn.TypeParams),
		)
		state.reportErrorWithSecondary(
			diagCodeTypeMismatch,
			msg,
			"generic parameter count mismatch with trait",
			"",
			implSym.Span,
			traitMethod.Symbol.Span,
			fmt.Sprintf("trait method `%s` declared here", traitMethod.Name),
		)
	}
}

func funcTypeInfoOfSymbol(sym *Symbol) *FuncTypeInfo {
	if sym == nil || sym.Type == nil {
		return nil
	}

	return sym.Type.Func
}

func (state *analyzer) checkImplMethodParamTypes(
	impl *ImplInfo,
	methodName string,
	expParams, actParams []*ParamInfo,
	bindings map[*Type]*Type,
) {
	for idx, expParam := range expParams {
		actParam := actParams[idx]
		state.checkImplMethodParamLabel(impl, methodName, idx, expParam, actParam)
		expType := state.substituteImplType(expParam.Type, impl, bindings)

		if typesMismatchConcrete(state.types, expType, actParam.Type) {
			msg := fmt.Sprintf(
				"method `%s` parameter `%s` has type `%s`, trait expects `%s`",
				methodName, actParam.Name, actParam.Type.String(), expType.String(),
			)
			state.reportErrorWithSecondary(
				diagCodeTypeMismatch,
				msg,
				"parameter type mismatch",
				"",
				actParam.Span,
				expParam.Span,
				fmt.Sprintf("trait parameter `%s` declared here", expParam.Name),
			)
		}
	}
}

func (state *analyzer) checkImplMethodParamLabel(
	impl *ImplInfo,
	methodName string,
	idx int,
	expParam, actParam *ParamInfo,
) {
	if expParam.OmitLabel != actParam.OmitLabel {
		msg := fmt.Sprintf(
			"method `%s` parameter `%s` label omission does not match trait `%s`",
			methodName, actParam.Name, impl.Trait.Name,
		)
		state.reportErrorWithSecondary(
			diagCodeArgLabelMismatch,
			msg,
			"parameter label omission mismatch",
			"",
			actParam.Span,
			expParam.Span,
			fmt.Sprintf("trait parameter `%s` declared here", expParam.Name),
		)

		return
	}

	if expParam.OmitLabel || expParam.Name == actParam.Name {
		return
	}

	if state.isBuiltinPartialEqAliasParam(impl, methodName, idx, actParam.Name) {
		return
	}

	msg := fmt.Sprintf(
		"method `%s` parameter %d is named `%s`, trait `%s` expects `%s`",
		methodName, idx+1, actParam.Name, impl.Trait.Name, expParam.Name,
	)
	state.reportErrorWithSecondary(
		diagCodeArgLabelMismatch,
		msg,
		fmt.Sprintf("expected parameter name `%s`", expParam.Name),
		"",
		actParam.Span,
		expParam.Span,
		fmt.Sprintf("trait parameter `%s` declared here", expParam.Name),
	)
}

func (state *analyzer) isBuiltinPartialEqAliasParam(
	impl *ImplInfo,
	methodName string,
	idx int,
	actualName string,
) bool {
	if state.program.BuiltinTraits == nil || impl.Trait != state.program.BuiltinTraits.PartialEq || methodName != "eq" {
		return false
	}

	return (idx == 0 && actualName == paramNameSelf) || (idx == 1 && actualName == "other")
}

func (state *analyzer) checkImplMethodReturnType(
	impl *ImplInfo,
	methodName string,
	expRaw, actRet *Type,
	span, traitMethodSpan source.Span,
	bindings map[*Type]*Type,
) {
	expRet := state.substituteImplType(expRaw, impl, bindings)
	if expRet.IsInvalid() && state.program.BuiltinTraits != nil &&
		impl.Trait == state.program.BuiltinTraits.PartialOrd &&
		methodName == "partial_compare" {
		expRet = state.ensureStdOptionType(state.program.BuiltinTraits.Ordering)
	}

	if typesMismatchConcrete(state.types, expRet, actRet) {
		msg := fmt.Sprintf(
			"method `%s` returns `%s`, trait expects `%s`",
			methodName, actRet.String(), expRet.String(),
		)
		state.reportErrorWithSecondary(
			diagCodeTypeMismatch,
			msg,
			"return type mismatch",
			"",
			span,
			traitMethodSpan,
			fmt.Sprintf("trait method `%s` declared here", methodName),
		)
	}
}

func typesMismatchConcrete(table *TypeTable, expected, actual *Type) bool {
	if expected == nil || expected.IsInvalid() || actual == nil || actual.IsInvalid() {
		return false
	}

	return !table.Identical(expected, actual)
}

func buildTraitImplBindings(impl *ImplInfo, expectedFn, actualFn *FuncTypeInfo) map[*Type]*Type {
	bindings := make(map[*Type]*Type)

	for _, param := range expectedFn.Params {
		collectSelfParam(param.Type, impl.Target, bindings)
	}

	collectSelfParam(expectedFn.Return, impl.Target, bindings)

	for idx, tp := range impl.Trait.TypeParams {
		if idx < len(impl.TraitArgs) {
			bindings[tp] = impl.TraitArgs[idx]
		}
	}

	implTPCount := len(impl.TypeParams)
	for idx, expTP := range expectedFn.TypeParams {
		if implTPCount+idx < len(actualFn.TypeParams) {
			bindings[expTP] = actualFn.TypeParams[implTPCount+idx]
		}
	}

	return bindings
}

func (state *analyzer) substituteImplType(typ *Type, impl *ImplInfo, bindings map[*Type]*Type) *Type {
	assoc := impl.AssocTypes
	if len(assoc) == 0 && impl.Trait != nil && len(impl.Trait.SuperTraits) > 0 {
		assoc = state.lookupSuperTraitAssocTypes(impl, bindings)
	}

	bound := &TraitBoundInfo{
		Trait:            impl.Trait,
		TypeArgs:         impl.TraitArgs,
		AssocConstraints: assoc,
		Callable:         nil,
	}

	return state.substituteTraitAssoc(typ, bound, bindings)
}

func (state *analyzer) lookupSuperTraitAssocTypes(impl *ImplInfo, bindings map[*Type]*Type) map[string]*Type {
	for _, superBound := range impl.Trait.SuperTraits {
		if superBound == nil || superBound.Trait == nil || len(superBound.Trait.AssocTypes) == 0 {
			continue
		}

		subArgs := make([]*Type, len(superBound.TypeArgs))
		for idx, arg := range superBound.TypeArgs {
			subArgs[idx] = state.types.Substitute(arg, bindings)
		}

		superImpl, superBindings := state.program.LookupTraitImplWithArgs(superBound.Trait, subArgs, impl.Target)
		if superImpl != nil && len(superImpl.AssocTypes) > 0 {
			resolved := make(map[string]*Type, len(superImpl.AssocTypes))
			for k, v := range superImpl.AssocTypes {
				resolved[k] = state.types.Substitute(v, superBindings)
			}

			return resolved
		}
	}

	return nil
}

func (state *analyzer) checkImplSuperTraits(impl *ImplInfo) {
	if len(impl.Trait.SuperTraits) == 0 {
		return
	}

	for _, superBound := range impl.Trait.SuperTraits {
		if superBound == nil || superBound.Trait == nil {
			continue
		}

		if state.implSatisfiesSuperBound(impl, superBound) {
			continue
		}

		// Blanket impls (`implement<T> Sub for T`) may satisfy supertraits via `where T: Super`.
		if impl.Target.Kind == TypeTypeParam && state.implTargetWhereProvidesBound(impl, superBound) {
			continue
		}

		msg := fmt.Sprintf(
			"type `%s` must implement supertrait `%s` before implementing `%s`",
			impl.Target.String(), superBound.Trait.Name, impl.Trait.Name,
		)
		state.reportError(diagCodeConstraintViolation, msg, "missing supertrait implementation", "", impl.Decl.Span())
	}
}

func (state *analyzer) implSatisfiesSuperBound(impl *ImplInfo, superBound *TraitBoundInfo) bool {
	if state.primitiveSatisfiesTrait(impl.Target, superBound.Trait) {
		return true
	}

	if state.program.BuiltinTraits != nil {
		if superBound.Trait == state.program.BuiltinTraits.Send {
			return state.isTypeSend(impl.Target)
		}

		if superBound.Trait == state.program.BuiltinTraits.Sync {
			return state.isTypeSync(impl.Target)
		}
	}

	var superArgs []*Type
	if len(superBound.TypeArgs) > 0 {
		superArgs = state.substituteSuperBoundArgs(impl, superBound)
	}

	superImpl, _ := state.program.LookupTraitImplWithArgs(superBound.Trait, superArgs, impl.Target)

	return superImpl != nil
}

func (state *analyzer) substituteSuperBoundArgs(impl *ImplInfo, superBound *TraitBoundInfo) []*Type {
	subBindings := make(map[*Type]*Type, len(impl.Trait.TypeParams))

	for idx, tp := range impl.Trait.TypeParams {
		if idx < len(impl.TraitArgs) {
			subBindings[tp] = impl.TraitArgs[idx]
		}
	}

	superArgs := make([]*Type, len(superBound.TypeArgs))
	for idx, arg := range superBound.TypeArgs {
		superArgs[idx] = state.types.Substitute(arg, subBindings)
	}

	return superArgs
}

func (state *analyzer) implTargetWhereProvidesBound(impl *ImplInfo, superBound *TraitBoundInfo) bool {
	boundList := impl.Bounds[impl.Target]
	if len(boundList) == 0 {
		return false
	}

	var wantArgs []*Type
	if len(superBound.TypeArgs) > 0 {
		wantArgs = state.substituteSuperBoundArgs(impl, superBound)
	}

	for _, bound := range boundList {
		if bound == nil || !traitImplies(bound.Trait, superBound.Trait) {
			continue
		}

		if len(wantArgs) > 0 && bound.Trait == superBound.Trait &&
			!state.program.typeSlicesIdentical(bound.TypeArgs, wantArgs) {
			continue
		}

		return true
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

	if len(bound.TypeArgs) > 0 {
		impl, _ := state.program.lookupTraitImplWithArgs(bound.Trait, bound.TypeArgs, concrete, 0)
		if impl == nil {
			return false
		}
	} else if !state.typeHasTrait(concrete, bound.Trait) {
		return false
	}

	return state.satisfiesAssocConstraints(concrete, bound)
}

func (state *analyzer) satisfiesAssocConstraints(concrete *Type, bound *TraitBoundInfo) bool {
	if len(bound.AssocConstraints) == 0 {
		return true
	}

	impl, implBindings := state.program.lookupTraitImplWithArgs(bound.Trait, bound.TypeArgs, concrete, 0)
	if impl == nil {
		return false
	}

	for assocName, wantType := range bound.AssocConstraints {
		rawGot, ok := impl.AssocTypes[assocName]
		if !ok {
			return false
		}

		gotType := state.types.Substitute(rawGot, implBindings)
		if !state.types.Identical(wantType, gotType) {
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
