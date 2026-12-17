package sema

import (
	"fmt"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

func (state *analyzer) collectTopLevelSymbols(mod *Module) {
	for _, decl := range mod.AST.Decls {
		state.collectSingleTopLevelDecl(mod, decl)
	}
}

func (state *analyzer) collectSingleTopLevelDecl(mod *Module, decl ast.Decl) {
	switch typed := decl.(type) {
	case *ast.ImportDecl:
		state.collectImportSymbol(mod, typed)
	case *ast.ImportAsmDecl:
		state.collectImportAsmSymbol(mod, typed)
	case *ast.TypeDecl:
		state.collectTypeSymbol(mod, typed)
	case *ast.TraitDecl:
		state.collectTraitSymbol(mod, typed)
	case *ast.ImplementDecl:
		state.collectImplementDecl(mod, typed)
	case *ast.FunctionDecl:
		state.collectFuncSymbol(mod, typed)
	case *ast.VarDecl:
		state.collectGlobalBinding(mod, typed, typed.Name, typed.Public, true)
	case *ast.ConstDecl:
		state.collectGlobalBinding(mod, typed, typed.Name, typed.Public, false)
	case *ast.BadDecl:
		return
	}
}

func (state *analyzer) collectImportSymbol(mod *Module, decl *ast.ImportDecl) {
	if !decl.Path.IsValid() {
		return
	}

	targetPath := decl.Path.String()

	targetID, ok := mod.Imports[targetPath]
	if !ok || !targetID.IsValid() {
		return
	}

	bindName := decl.Path.Segments[len(decl.Path.Segments)-1].Name
	bindSpan := decl.Path.Segments[len(decl.Path.Segments)-1].Span

	if decl.Alias != nil && decl.Alias.IsValid() {
		bindName = decl.Alias.Name
		bindSpan = decl.Alias.Span
	}

	sym := newBaseSymbol(state.alloc.nextID(), SymModule, bindName, mod.ID, bindSpan)
	sym.Type = state.types.ModuleType(targetID, targetPath)
	sym.Decl = decl
	sym.TargetModule = targetID

	if prev, inserted := mod.Scope.Define(sym); !inserted {
		state.reportDuplicate(bindName, bindSpan, prev.Span)

		return
	}

	mod.Info.Defs[decl] = sym
}

func (state *analyzer) collectImportAsmSymbol(mod *Module, decl *ast.ImportAsmDecl) {
	if !decl.Alias.IsValid() {
		return
	}

	asmModID := state.loader.nextModID
	state.loader.nextModID++

	asmScope := NewScope(state.loader.universe)
	asmModPath := mod.Path + ".asm." + decl.Alias.Name
	asmMod := &Module{
		ID:         asmModID,
		Path:       asmModPath,
		File:       mod.File,
		AST:        nil,
		Scope:      asmScope,
		Imports:    make(map[string]ModuleID),
		AsmImports: nil,
		Globals:    nil,
		Funcs:      nil,
		TypeDecls:  nil,
		Traits:     nil,
		Impls:      nil,
		Info:       newTypeInfo(),
	}

	state.loader.byID[asmModID] = asmMod
	state.program.ModulesByID[asmModID] = asmMod
	state.program.Modules = append(state.program.Modules, asmMod)

	aliasSym := newBaseSymbol(state.alloc.nextID(), SymModule, decl.Alias.Name, mod.ID, decl.Alias.Span)
	aliasSym.Type = state.types.ModuleType(asmModID, asmModPath)
	aliasSym.Decl = decl
	aliasSym.TargetModule = asmModID

	if prev, inserted := mod.Scope.Define(aliasSym); !inserted {
		state.reportDuplicate(decl.Alias.Name, decl.Alias.Span, prev.Span)

		return
	}

	mod.Info.Defs[decl] = aliasSym
	mod.AsmImports = append(mod.AsmImports, &AsmImportInfo{
		SourcePath: decl.Path,
		Alias:      decl.Alias.Name,
		ModuleID:   asmModID,
		OwnerDir:   "",
		Decl:       decl,
	})
}

func (state *analyzer) resolveImportAsmDecl(mod *Module, decl *ast.ImportAsmDecl) {
	aliasSym, hasAlias := mod.Info.Defs[decl]
	if !hasAlias || aliasSym == nil || !aliasSym.TargetModule.IsValid() {
		return
	}

	asmMod, hasAsmMod := state.program.ModulesByID[aliasSym.TargetModule]
	if !hasAsmMod || asmMod == nil {
		return
	}

	for _, item := range decl.Items {
		state.resolveSingleAsmItem(mod, asmMod, item)
	}
}

func (state *analyzer) resolveSingleAsmItem(mod, asmMod *Module, item *ast.AsmItem) {
	if !item.Name.IsValid() {
		return
	}

	switch item.Kind {
	case ast.AsmItemFunc:
		state.resolveAsmFuncItem(mod, asmMod, item)
	case ast.AsmItemConst:
		state.resolveAsmGlobalItem(mod, asmMod, item, false)
	case ast.AsmItemVar:
		state.resolveAsmGlobalItem(mod, asmMod, item, true)
	}
}

func (state *analyzer) resolveAsmFuncItem(mod, asmMod *Module, item *ast.AsmItem) {
	params := make([]*ParamInfo, 0, len(item.Params))
	paramSyms := make([]*Symbol, 0, len(item.Params))

	for _, param := range item.Params {
		paramType := state.resolveValueTypeExpr(param.Type, mod.Scope)
		params = append(params, &ParamInfo{
			Name: param.Name.Name,
			Type: paramType,
			Span: param.Span(),
		})

		paramSym := newBaseSymbol(state.alloc.nextID(), SymParam, param.Name.Name, asmMod.ID, param.Name.Span)
		paramSym.Type = paramType
		paramSym.Decl = param
		paramSyms = append(paramSyms, paramSym)
	}

	retType := state.types.Void()
	if item.ReturnType != nil {
		retType = state.resolveValueTypeExpr(item.ReturnType, mod.Scope)
	}

	sym := newBaseSymbol(state.alloc.nextID(), SymFunc, item.Name.Name, asmMod.ID, item.Name.Span)
	sym.Public = true
	sym.IsExtern = true
	sym.ExternSymbol = item.Symbol
	sym.Decl = item
	sym.Type = state.types.NewFunc(newFuncTypeInfo(nil, params, retType, nil))

	if prev, inserted := asmMod.Scope.Define(sym); !inserted {
		state.reportDuplicate(item.Name.Name, item.Name.Span, prev.Span)

		return
	}

	asmMod.Funcs = append(asmMod.Funcs, &FuncInfo{
		Symbol:       sym,
		Decl:         nil,
		Params:       paramSyms,
		Captures:     nil,
		OwnerImpl:    nil,
		IsClosure:    false,
		ClosureLit:   nil,
		IsExtern:     true,
		ExternSymbol: item.Symbol,
	})
}

func (state *analyzer) resolveAsmGlobalItem(mod, asmMod *Module, item *ast.AsmItem, mutable bool) {
	kind := SymConst
	if mutable {
		kind = SymVar
	}

	valType := state.resolveValueTypeExpr(item.Type, mod.Scope)

	sym := newBaseSymbol(state.alloc.nextID(), kind, item.Name.Name, asmMod.ID, item.Name.Span)
	sym.Public = true
	sym.Mutable = mutable
	sym.IsGlobal = true
	sym.IsExtern = true
	sym.ExternSymbol = item.Symbol
	sym.Decl = item
	sym.Type = valType

	if prev, inserted := asmMod.Scope.Define(sym); !inserted {
		state.reportDuplicate(item.Name.Name, item.Name.Span, prev.Span)

		return
	}

	asmMod.Globals = append(asmMod.Globals, sym)
}

func (state *analyzer) collectTypeSymbol(mod *Module, decl *ast.TypeDecl) {
	if !decl.Name.IsValid() {
		return
	}

	var initialType *Type

	switch decl.Body.(type) {
	case *ast.StructType:
		initialType = state.types.NewStruct(&StructInfo{
			Name:       decl.Name.Name,
			Module:     mod.ID,
			ModulePath: mod.Path,
			Origin:     nil,
			Decl:       decl,
			TypeParams: nil,
			TypeArgs:   nil,
			Fields:     nil,
		})
	case *ast.EnumType:
		initialType = state.types.NewEnum(&EnumInfo{
			Name:       decl.Name.Name,
			Module:     mod.ID,
			ModulePath: mod.Path,
			Origin:     nil,
			Decl:       decl,
			TypeParams: nil,
			TypeArgs:   nil,
			Variants:   nil,
		})
	}

	sym := newBaseSymbol(state.alloc.nextID(), SymType, decl.Name.Name, mod.ID, decl.Name.Span)
	sym.Public = decl.Public
	sym.Type = initialType
	sym.Decl = decl

	if initialType != nil && initialType.Struct != nil {
		initialType.Struct.Origin = sym
	}

	if initialType != nil && initialType.Enum != nil {
		initialType.Enum.Origin = sym
	}

	if prev, inserted := mod.Scope.Define(sym); !inserted {
		state.reportDuplicate(decl.Name.Name, decl.Name.Span, prev.Span)

		return
	}

	mod.Info.Defs[decl] = sym
	mod.TypeDecls = append(mod.TypeDecls, sym)
}

func (state *analyzer) collectFuncSymbol(mod *Module, decl *ast.FunctionDecl) {
	if !decl.Name.IsValid() {
		return
	}

	sym := newBaseSymbol(state.alloc.nextID(), SymFunc, decl.Name.Name, mod.ID, decl.Name.Span)
	sym.Public = decl.Public
	sym.Decl = decl
	sym.IsConstFunc = decl.IsConst

	if prev, inserted := mod.Scope.Define(sym); !inserted {
		state.reportDuplicate(decl.Name.Name, decl.Name.Span, prev.Span)

		return
	}

	mod.Info.Defs[decl] = sym
}

func (state *analyzer) collectGlobalBinding(
	mod *Module,
	decl ast.Decl,
	name ast.Ident,
	isPublic bool,
	isMutable bool,
) {
	if !name.IsValid() {
		return
	}

	kind := SymConst
	if isMutable {
		kind = SymVar
	}

	sym := newBaseSymbol(state.alloc.nextID(), kind, name.Name, mod.ID, name.Span)
	sym.Public = isPublic
	sym.Mutable = isMutable
	sym.Decl = decl
	sym.IsGlobal = true

	if prev, inserted := mod.Scope.Define(sym); !inserted {
		state.reportDuplicate(name.Name, name.Span, prev.Span)

		return
	}

	mod.Info.Defs[decl] = sym
	mod.Globals = append(mod.Globals, sym)
}

func (state *analyzer) resolveTopLevelSignatures(mod *Module) {
	for _, decl := range mod.AST.Decls {
		if typeDecl, ok := decl.(*ast.TypeDecl); ok {
			state.resolveTypeDecl(mod, typeDecl)
		}
	}

	for _, traitInfo := range mod.Traits {
		state.resolveTraitSignature(mod, traitInfo)
	}

	for _, impl := range mod.Impls {
		state.resolveImplementSignature(mod, impl)
	}

	for _, decl := range mod.AST.Decls {
		switch typed := decl.(type) {
		case *ast.ImportAsmDecl:
			state.resolveImportAsmDecl(mod, typed)
		case *ast.FunctionDecl:
			state.resolveFuncSignature(mod, typed)
		case *ast.VarDecl:
			state.resolveGlobalDeclaredType(mod, typed, typed.Type)
		case *ast.ConstDecl:
			state.resolveGlobalDeclaredType(mod, typed, typed.Type)
		}
	}
}

func (state *analyzer) resolveGlobalDeclaredType(mod *Module, decl ast.Node, typeExpr ast.TypeExpr) {
	if typeExpr == nil {
		return
	}

	sym, ok := mod.Info.Defs[decl]
	if !ok {
		return
	}

	resolved := state.resolveValueTypeExpr(typeExpr, mod.Scope)
	sym.Type = resolved
}

func (state *analyzer) resolveTypeDecl(mod *Module, decl *ast.TypeDecl) {
	sym, ok := mod.Info.Defs[decl]
	if !ok {
		return
	}

	if structType, isStruct := decl.Body.(*ast.StructType); isStruct {
		state.resolveStructFields(mod, sym, decl, structType)

		return
	}

	if enumType, isEnum := decl.Body.(*ast.EnumType); isEnum {
		state.resolveEnumVariants(mod, sym, decl, enumType)

		return
	}

	if sym.Type != nil {
		return
	}

	if state.typeAliasStack[sym.ID] {
		state.reportError(
			diagCodeRecursiveType,
			fmt.Sprintf("cyclic type definition `%s`", sym.Name),
			"type refers to itself recursively",
			"",
			decl.Name.Span,
		)

		sym.Type = state.types.Invalid()

		return
	}

	state.typeAliasStack[sym.ID] = true
	resolved := state.resolveValueTypeExpr(decl.Body, mod.Scope)
	delete(state.typeAliasStack, sym.ID)

	if resolved.IsInvalid() {
		sym.Type = state.types.Invalid()

		return
	}

	sym.Type = state.types.NewDistinct(&DistinctInfo{
		Name:       sym.Name,
		Module:     mod.ID,
		ModulePath: mod.Path,
		Decl:       decl,
		Underlying: resolved,
	})
}

func (state *analyzer) resolveStructFields(mod *Module, sym *Symbol, decl *ast.TypeDecl, structType *ast.StructType) {
	if sym.Type == nil || sym.Type.Struct == nil {
		return
	}

	info := sym.Type.Struct
	if info.Fields != nil {
		return
	}

	fieldScope := mod.Scope
	if len(decl.TypeParams) > 0 {
		fieldScope = NewScope(mod.Scope)
		info.TypeParams = state.resolveTypeParams(decl.TypeParams, sym.ID, mod.ID, fieldScope, mod.Info)
		info.TypeArgs = append([]*Type(nil), info.TypeParams...)
	}

	info.Origin = sym
	info.Fields = state.collectStructFields(mod, structType.Fields, fieldScope)
	mod.Info.TypeExprTypes[structType] = sym.Type
}

func (state *analyzer) collectStructFields(
	mod *Module,
	fieldDecls []*ast.FieldDecl,
	fieldScope *Scope,
) []*FieldInfo {
	seen := make(map[string]source.Span, len(fieldDecls))
	fields := make([]*FieldInfo, 0, len(fieldDecls))

	for _, fieldDecl := range fieldDecls {
		if !fieldDecl.Name.IsValid() {
			continue
		}

		if prevSpan, dup := seen[fieldDecl.Name.Name]; dup {
			state.reportDuplicate(fieldDecl.Name.Name, fieldDecl.Name.Span, prevSpan)

			continue
		}

		seen[fieldDecl.Name.Name] = fieldDecl.Name.Span
		fieldType := state.resolveValueTypeExpr(fieldDecl.Type, fieldScope)

		fieldSym := newBaseSymbol(state.alloc.nextID(), SymField, fieldDecl.Name.Name, mod.ID, fieldDecl.Name.Span)
		fieldSym.Public = fieldDecl.Public
		fieldSym.Mutable = true
		fieldSym.Type = fieldType
		fieldSym.Decl = fieldDecl
		mod.Info.Defs[fieldDecl] = fieldSym

		fields = append(fields, &FieldInfo{
			Name:   fieldDecl.Name.Name,
			Public: fieldDecl.Public,
			Type:   fieldType,
			Index:  len(fields),
			Decl:   fieldDecl,
			Symbol: fieldSym,
		})
	}

	return fields
}

func (state *analyzer) resolveFuncSignature(mod *Module, decl *ast.FunctionDecl) {
	sym, ok := mod.Info.Defs[decl]
	if !ok {
		return
	}

	sigScope := NewScope(mod.Scope)
	typeParams := state.resolveTypeParams(decl.TypeParams, sym.ID, mod.ID, sigScope, mod.Info)
	params := state.resolveFuncParams(decl.Params, sigScope)

	retType := state.types.Void()
	if decl.ReturnType != nil {
		retType = state.resolveTypeExpr(decl.ReturnType, sigScope)
	}

	bounds := state.resolveWherePredicates(decl.Where, sigScope)

	sym.Type = state.types.NewFunc(newFuncTypeInfo(typeParams, params, retType, bounds))
}

func (state *analyzer) resolveTypeParams(
	astParams []*ast.TypeParam,
	owner SymbolID,
	modID ModuleID,
	scope *Scope,
	info *TypeInfo,
) []*Type {
	if len(astParams) == 0 {
		return nil
	}

	result := make([]*Type, 0, len(astParams))

	for idx, typeParam := range astParams {
		if !typeParam.Name.IsValid() {
			continue
		}

		tpType := state.types.NewTypeParam(&TypeParamInfo{
			Name:  typeParam.Name.Name,
			Index: idx,
			Owner: owner,
		})

		tpSym := newBaseSymbol(state.alloc.nextID(), SymTypeParam, typeParam.Name.Name, modID, typeParam.Name.Span)
		tpSym.Type = tpType
		tpSym.Decl = typeParam

		if prev, inserted := scope.Define(tpSym); !inserted {
			state.reportDuplicate(typeParam.Name.Name, typeParam.Name.Span, prev.Span)

			continue
		}

		info.Defs[typeParam] = tpSym

		result = append(result, tpType)
	}

	return result
}

func (state *analyzer) resolveFuncParams(astParams []*ast.Param, scope *Scope) []*ParamInfo {
	if len(astParams) == 0 {
		return nil
	}

	seen := make(map[string]source.Span, len(astParams))
	params := make([]*ParamInfo, 0, len(astParams))

	for _, param := range astParams {
		if !param.Name.IsValid() {
			continue
		}

		if prevSpan, dup := seen[param.Name.Name]; dup {
			state.reportDuplicate(param.Name.Name, param.Name.Span, prevSpan)

			continue
		}

		seen[param.Name.Name] = param.Name.Span
		paramType := state.resolveValueTypeExpr(param.Type, scope)
		params = append(params, &ParamInfo{
			Name: param.Name.Name,
			Type: paramType,
			Span: param.Name.Span,
		})
	}

	return params
}

func (state *analyzer) checkRecursiveStructs(mod *Module) {
	for _, typeSym := range mod.TypeDecls {
		if typeSym.Type == nil || typeSym.Type.Kind != TypeStruct {
			continue
		}

		visited := make(map[*Type]bool)
		if hasStructCycle(typeSym.Type, typeSym.Type, visited) {
			state.reportError(
				diagCodeRecursiveType,
				fmt.Sprintf("recursive struct `%s` has infinite size", typeSym.Name),
				"struct contains itself directly by value",
				"break the cycle using a slice or handle",
				typeSym.Span,
			)
		}
	}
}

func hasStructCycle(target *Type, current *Type, visited map[*Type]bool) bool {
	if current == nil || current.Kind != TypeStruct || current.Struct == nil {
		return false
	}

	for _, field := range current.Struct.Fields {
		if field.Type == target {
			return true
		}

		if field.Type != nil && field.Type.Kind == TypeStruct && !visited[field.Type] {
			visited[field.Type] = true

			if hasStructCycle(target, field.Type, visited) {
				return true
			}
		}
	}

	return false
}

func (state *analyzer) checkModuleBodies(mod *Module) {
	for _, decl := range mod.AST.Decls {
		switch typed := decl.(type) {
		case *ast.VarDecl:
			state.checkGlobalVarDecl(mod, typed)
		case *ast.ConstDecl:
			state.checkGlobalConstDecl(mod, typed)
		}
	}

	for _, decl := range mod.AST.Decls {
		if fnDecl, ok := decl.(*ast.FunctionDecl); ok {
			state.checkFuncBody(mod, fnDecl)
		}
	}

	for _, impl := range mod.Impls {
		state.checkImplementBodies(mod, impl)
	}
}

func (state *analyzer) checkGlobalVarDecl(mod *Module, decl *ast.VarDecl) {
	sym, ok := mod.Info.Defs[decl]
	if !ok {
		return
	}

	state.ensureGlobalChecked(mod, sym)
}

func (state *analyzer) checkGlobalConstDecl(mod *Module, decl *ast.ConstDecl) {
	sym, ok := mod.Info.Defs[decl]
	if !ok {
		return
	}

	state.ensureGlobalChecked(mod, sym)
}

func (state *analyzer) ensureGlobalChecked(mod *Module, sym *Symbol) {
	if sym == nil || !sym.IsGlobal {
		return
	}

	switch state.globalStates[sym.ID] {
	case globalChecked:
		return
	case globalChecking:
		state.reportError(
			diagCodeRecursiveType,
			fmt.Sprintf("cyclic initialization of `%s`", sym.Name),
			"initializer depends on itself",
			"",
			sym.Span,
		)

		sym.Type = state.types.Invalid()
		state.globalStates[sym.ID] = globalChecked

		return
	case globalUnchecked:
		state.globalStates[sym.ID] = globalChecking
	}

	prevMod := state.currentMod
	prevScope := state.currentScope
	state.currentMod = mod
	state.currentScope = mod.Scope

	switch decl := sym.Decl.(type) {
	case *ast.VarDecl:
		state.checkBindingInit(sym, decl.Type, decl.Init)
	case *ast.ConstDecl:
		state.checkBindingInit(sym, decl.Type, decl.Init)
	}

	state.globalStates[sym.ID] = globalChecked
	state.currentMod = prevMod
	state.currentScope = prevScope
}

func (state *analyzer) checkFuncBody(mod *Module, decl *ast.FunctionDecl) {
	sym, ok := mod.Info.Defs[decl]
	if !ok || sym.Type == nil || sym.Type.Func == nil {
		return
	}

	fnType := sym.Type.Func
	fnScope, paramSyms := state.prepareFuncScope(mod, decl, fnType)

	fnInfo := &FuncInfo{
		Symbol:       sym,
		Decl:         decl,
		Params:       paramSyms,
		Captures:     nil,
		OwnerImpl:    nil,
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

func (state *analyzer) prepareFuncScope(
	mod *Module,
	decl *ast.FunctionDecl,
	fnType *FuncTypeInfo,
) (*Scope, []*Symbol) {
	fnScope := NewScope(mod.Scope)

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

func (state *analyzer) checkFuncReturnReachability(sym *Symbol, fnType *FuncTypeInfo, decl *ast.FunctionDecl) {
	if fnType.Return.IsVoid() || fnType.Return.IsInvalid() || definitelyReturns(decl.Body) {
		return
	}

	state.reportError(
		diagCodeMissingReturn,
		fmt.Sprintf("missing return at end of function `%s`", sym.Name),
		fmt.Sprintf("function must return a value of type `%s` on all paths", fnType.Return.String()),
		"add a `return` statement covering all control-flow paths",
		decl.Name.Span,
	)
}

func (state *analyzer) checkEntryMain(entry *Module) {
	mainSym, ok := entry.Scope.LookupLocal("main")
	if !ok {
		span := zeroSpan()
		if entry.AST != nil {
			span = entry.AST.Span()
		}

		state.reportError(
			diagCodeInvalidMain,
			"entry module must define `function main()`",
			"missing `main` function",
			"add `function main() { ... }` to the entry module",
			span,
		)

		return
	}

	if mainSym.Kind != SymFunc || mainSym.Type == nil || mainSym.Type.Func == nil {
		state.reportError(
			diagCodeInvalidMain,
			"`main` must be a function",
			"expected a function declaration named `main`",
			"",
			mainSym.Span,
		)

		return
	}

	fnType := mainSym.Type.Func
	if len(fnType.TypeParams) > 0 || len(fnType.Params) > 0 || !fnType.Return.IsVoid() {
		state.reportError(
			diagCodeInvalidMain,
			"`main` must have signature `function main()`",
			fmt.Sprintf("found `%s`", mainSym.Type.String()),
			"remove type arguments, parameters, and return type from `main`",
			mainSym.Span,
		)
	}
}

func (state *analyzer) resolveValueTypeExpr(expr ast.TypeExpr, scope *Scope) *Type {
	typ := state.resolveTypeExpr(expr, scope)
	if typ.IsVoid() {
		state.reportError(
			diagCodeVoidValueUse,
			"`Void` cannot be used as a value type",
			"invalid value type",
			"",
			expr.Span(),
		)

		return state.types.Invalid()
	}

	return typ
}

func (state *analyzer) resolveTypeExpr(expr ast.TypeExpr, scope *Scope) *Type {
	if expr == nil {
		return state.types.Invalid()
	}

	switch typed := expr.(type) {
	case *ast.BadType:
		return state.types.Invalid()
	case *ast.SliceType:
		return state.resolveSliceType(typed, scope)
	case *ast.ArrayType:
		return state.resolveArrayTypeExpr(typed, scope)
	case *ast.PointerType:
		return state.resolvePointerTypeExpr(typed, scope)
	case *ast.FuncType:
		return state.resolveFuncTypeExpr(typed, scope)
	case *ast.NamedType:
		return state.resolveNamedType(typed, scope)
	case *ast.StructType:
		state.reportError(
			diagCodeTypeMismatch,
			"anonymous struct types are not supported outside `type` declarations",
			"declare a named `type ... struct { ... }` instead",
			"",
			typed.Span(),
		)

		return state.types.Invalid()
	default:
		return state.types.Invalid()
	}
}

func (state *analyzer) resolveSliceType(sliceType *ast.SliceType, scope *Scope) *Type {
	elem := state.resolveValueTypeExpr(sliceType.Elem, scope)
	resolved := state.types.Slice(elem, sliceType.Const)
	state.currentMod.Info.TypeExprTypes[sliceType] = resolved

	return resolved
}

const qualifiedTypeSegments = 2

func (state *analyzer) resolveNamedType(named *ast.NamedType, scope *Scope) *Type {
	if !named.Path.IsValid() {
		return state.types.Invalid()
	}

	if assocTyp, ok := state.resolveAssocTypePath(named.Path, scope); ok {
		state.currentMod.Info.TypeExprTypes[named] = assocTyp

		return assocTyp
	}

	sym := state.lookupNamedTypeSymbol(named.Path, scope)
	if sym == nil {
		return state.types.Invalid()
	}

	resolved := state.ensureTypeSymbolResolved(sym)
	if resolved.IsInvalid() {
		return state.types.Invalid()
	}

	if len(named.TypeArgs) > 0 {
		resolved = state.instantiateNamedTypeArgs(named, resolved, scope)
		if resolved.IsInvalid() {
			return state.types.Invalid()
		}
	}

	state.currentMod.Info.TypeExprTypes[named] = resolved

	return resolved
}

func (state *analyzer) instantiateNamedTypeArgs(named *ast.NamedType, resolved *Type, scope *Scope) *Type {
	typeArgs := make([]*Type, len(named.TypeArgs))
	for idx, argAST := range named.TypeArgs {
		typeArgs[idx] = state.resolveValueTypeExpr(argAST, scope)
	}

	if resolved.Kind == TypeStruct && resolved.Struct != nil && len(resolved.Struct.TypeParams) == len(typeArgs) {
		return state.types.InstantiateStruct(resolved, typeArgs)
	}

	if resolved.Kind == TypeEnum && resolved.Enum != nil && len(resolved.Enum.TypeParams) == len(typeArgs) {
		return state.types.InstantiateEnum(resolved, typeArgs)
	}

	state.reportError(
		diagCodeWrongArgCount,
		fmt.Sprintf("type `%s` expects different type arguments", named.Path.String()),
		"invalid type arguments",
		"",
		named.Span(),
	)

	return state.types.Invalid()
}

func (state *analyzer) lookupNamedTypeSymbol(path ast.Path, scope *Scope) *Symbol {
	switch len(path.Segments) {
	case 1:
		return state.lookupLocalTypeSymbol(path.Segments[0], scope)
	case qualifiedTypeSegments:
		return state.lookupQualifiedTypeSymbol(path.Segments[0], path.Segments[1], scope)
	default:
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("unsupported qualified type path `%s`", path.String()),
			"expected `Type` or `module.Type`",
			"",
			path.Span,
		)

		return nil
	}
}

func (state *analyzer) ensureTypeSymbolResolved(sym *Symbol) *Type {
	if sym.Kind == SymType && sym.Type == nil {
		if typeDecl, ok := sym.Decl.(*ast.TypeDecl); ok {
			if ownerMod, exists := state.program.ModulesByID[sym.Module]; exists {
				state.resolveTypeDecl(ownerMod, typeDecl)
			}
		}
	}

	if sym.Type == nil {
		return state.types.Invalid()
	}

	return sym.Type
}

func (state *analyzer) lookupLocalTypeSymbol(ident ast.Ident, scope *Scope) *Symbol {
	sym, ok := scope.Lookup(ident.Name)
	if !ok {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("undefined type `%s`", ident.Name),
			"not found in this scope",
			"",
			ident.Span,
		)

		return nil
	}

	if sym.Kind != SymType && sym.Kind != SymTypeParam && sym.Kind != SymTrait {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("`%s` is not a type", ident.Name),
			"expected a type name",
			"",
			ident.Span,
		)

		return nil
	}

	return sym
}

func (state *analyzer) lookupQualifiedTypeSymbol(modIdent, typeIdent ast.Ident, scope *Scope) *Symbol {
	targetMod := state.lookupImportedModule(modIdent, scope)
	if targetMod == nil {
		return nil
	}

	sym, found := targetMod.Scope.LookupLocal(typeIdent.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("module `%s` has no type `%s`", targetMod.Path, typeIdent.Name),
			"undefined item in module",
			"",
			typeIdent.Span,
		)

		return nil
	}

	if targetMod.ID != state.currentMod.ID && !sym.Public {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("type `%s.%s` is private", targetMod.Path, typeIdent.Name),
			"not marked `public`",
			fmt.Sprintf("mark `%s` with `public` in module `%s`", typeIdent.Name, targetMod.Path),
			typeIdent.Span,
		)

		return nil
	}

	if sym.Kind != SymType && sym.Kind != SymTrait {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("`%s.%s` is not a type", targetMod.Path, typeIdent.Name),
			"expected a type name",
			"",
			typeIdent.Span,
		)

		return nil
	}

	return sym
}

func (state *analyzer) lookupImportedModule(modIdent ast.Ident, scope *Scope) *Module {
	modSym, ok := scope.Lookup(modIdent.Name)
	if !ok {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("undefined module `%s`", modIdent.Name),
			"not imported in this module",
			"",
			modIdent.Span,
		)

		return nil
	}

	if modSym.Kind != SymModule {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("`%s` is not a module", modIdent.Name),
			"expected an imported module name",
			"",
			modIdent.Span,
		)

		return nil
	}

	return state.program.ModulesByID[modSym.TargetModule]
}
