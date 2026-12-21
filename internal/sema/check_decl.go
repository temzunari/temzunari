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
		state.collectGlobalBinding(mod, typed, typed.Name, typed.Public, typed.PackageVisible, true)
	case *ast.ConstDecl:
		state.collectGlobalBinding(mod, typed, typed.Name, typed.Public, typed.PackageVisible, false)
	case *ast.BadDecl:
		return
	}
}

func (state *analyzer) collectImportSymbol(mod *Module, decl *ast.ImportDecl) {
	if !decl.Path.IsValid() || len(decl.Items) > 0 {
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
	sym.Public = decl.Public
	sym.PackageVisible = decl.PackageVisible
	sym.Type = state.types.ModuleType(targetID, targetPath)
	sym.Decl = decl
	sym.TargetModule = targetID

	if prev, inserted := mod.Scope.Define(sym); !inserted {
		state.reportDuplicate(bindName, bindSpan, prev.Span)

		return
	}

	if decl.Public {
		mod.Reexports[bindName] = targetID
	}

	mod.Info.Defs[decl] = sym
}

func (state *analyzer) collectSelectiveImports(mod *Module) {
	if mod == nil || mod.AST == nil {
		return
	}

	for _, decl := range mod.AST.Decls {
		imp, ok := decl.(*ast.ImportDecl)
		if !ok || !imp.Path.IsValid() || len(imp.Items) == 0 {
			continue
		}

		state.collectSelectiveImportDecl(mod, imp)
	}
}

func (state *analyzer) collectSelectiveImportDecl(mod *Module, imp *ast.ImportDecl) {
	targetID, exists := mod.Imports[imp.Path.String()]
	if !exists || !targetID.IsValid() {
		return
	}

	targetMod, hasMod := state.program.ModulesByID[targetID]
	if !hasMod || targetMod == nil {
		return
	}

	for _, item := range imp.Items {
		state.bindSelectiveImportItem(mod, targetMod, imp, item)
	}
}

func (state *analyzer) bindSelectiveImportItem(
	mod *Module,
	targetMod *Module,
	imp *ast.ImportDecl,
	item *ast.ImportItem,
) {
	if item == nil || !item.Name.IsValid() {
		return
	}

	targetSym, found := targetMod.Scope.LookupLocal(item.Name.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("module `%s` has no item `%s`", targetMod.Path, item.Name.Name),
			"undefined item in module",
			"",
			item.Name.Span,
		)

		return
	}

	if !state.isModuleItemVisible(targetMod, item.Name.Name, targetSym) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("item `%s.%s` is private", targetMod.Path, item.Name.Name),
			"not accessible from this module",
			fmt.Sprintf("mark `%s` with `public` or `package` in module `%s`", item.Name.Name, targetMod.Path),
			item.Name.Span,
		)

		return
	}

	bindName := item.Name.Name
	bindSpan := item.Name.Span

	if item.Alias != nil && item.Alias.IsValid() {
		bindName = item.Alias.Name
		bindSpan = item.Alias.Span
	}

	if prev, inserted := mod.Scope.DefineAs(bindName, targetSym); !inserted {
		state.reportDuplicate(bindName, bindSpan, prev.Span)

		return
	}

	if imp.Public {
		mod.ReexportSymbols[bindName] = targetSym
	}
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
		Imports:           make(map[string]ModuleID),
		Reexports:         make(map[string]ModuleID),
		ReexportSymbols:   make(map[string]*Symbol),
		UsedImportAliases: make(map[string]bool),
		DocComment:        "",
		AsmImports:        nil,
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
			Name:      param.Name.Name,
			Type:      paramType,
			Span:      param.Span(),
			OmitLabel: param.OmitLabel,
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
		ExternABI:    "",
		ExternSymbol: item.Symbol,
		IsVariadic:   false,
		CanIgnoreUse: false,
		IsTest:        false,
		ExpectTrap:    false,
		ExpectTrapMsg: "",
		IsBench:       false,
		IsFuzz:        false,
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
	state.validateAttributes(decl.Attributes)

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
			IsTuple:    false,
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
	sym.PackageVisible = decl.PackageVisible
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
	state.validateAttributes(decl.Attributes)

	if !decl.Name.IsValid() {
		return
	}

	sym := newBaseSymbol(state.alloc.nextID(), SymFunc, decl.Name.Name, mod.ID, decl.Name.Span)
	sym.Public = decl.Public
	sym.PackageVisible = decl.PackageVisible
	sym.Decl = decl
	sym.IsConstFunc = decl.IsConst
	sym.CanIgnoreUse = hasAttributeName(decl.Attributes, "can_ignore_use")

	if decl.ExternABI != "" {
		sym.ExternSymbol = decl.Name.Name
		if decl.Body == nil {
			sym.IsExtern = true
		}
	}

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
	isPackageVisible bool,
	isMutable bool,
) {
	var attrs []*ast.Attribute
	if varDecl, ok := decl.(*ast.VarDecl); ok {
		attrs = varDecl.Attributes
	} else if constDecl, ok := decl.(*ast.ConstDecl); ok {
		attrs = constDecl.Attributes
	}

	state.validateAttributes(attrs)

	if !name.IsValid() {
		return
	}

	kind := SymConst
	if isMutable {
		kind = SymVar
	}

	sym := newBaseSymbol(state.alloc.nextID(), kind, name.Name, mod.ID, name.Span)
	sym.Public = isPublic
	sym.PackageVisible = isPackageVisible
	sym.Mutable = isMutable
	sym.Decl = decl
	sym.IsGlobal = true
	sym.IsThreadLocal = hasAttributeName(attrs, "thread_local")

	if sym.IsThreadLocal && !isMutable {
		state.reportError(
			diagCodeUnknownAttribute,
			"`@thread_local` can only be applied to `var` declarations",
			"use `@thread_local var` instead of `const`",
			"",
			name.Span,
		)
	}

	if prev, inserted := mod.Scope.Define(sym); !inserted {
		state.reportDuplicate(name.Name, name.Span, prev.Span)

		return
	}

	mod.Info.Defs[decl] = sym
	mod.Globals = append(mod.Globals, sym)
}

func hasAttributeName(attrs []*ast.Attribute, name string) bool {
	for _, attr := range attrs {
		if attr != nil && attr.Name.Name == name {
			return true
		}
	}

	return false
}

func isKnownAttribute(name string) bool {
	switch name {
	case "when", "repr", "layout", "packed", fieldNameAlign,
		"thread_local", "can_ignore_use", "export", "noescape",
		"test", "expect_trap", "bench", "fuzz", "deprecated", "inline":
		return true
	default:
		return false
	}
}

func (state *analyzer) validateAttributes(attrs []*ast.Attribute) {
	for _, attr := range attrs {
		if attr == nil || !attr.Name.IsValid() {
			continue
		}

		if !isKnownAttribute(attr.Name.Name) {
			state.reportError(
				diagCodeUnknownAttribute,
				fmt.Sprintf("unknown attribute `@%s`", attr.Name.Name),
				"unrecognized attribute",
				"supported attributes are `@when`, `@repr`, `@layout`, `@packed`, `@align`, "+
					"`@thread_local`, `@can_ignore_use`, `@export`, `@noescape`, "+
					"`@test`, `@expect_trap`, `@bench`, `@fuzz`, `@deprecated`, and `@inline`",
				attr.Span(),
			)
		}
	}
}

func extractExpectTrapAttr(attrs []*ast.Attribute) (bool, string) {
	for _, attr := range attrs {
		if attr == nil || attr.Name.Name != "expect_trap" {
			continue
		}

		if strLit, ok := attr.Arg.(*ast.StringLit); ok {
			return true, string(strLit.Value)
		}

		return true, ""
	}

	return false, ""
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
		Origin:     sym,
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
		fieldSym.PackageVisible = fieldDecl.PackageVisible
		fieldSym.Mutable = true
		fieldSym.Type = fieldType
		fieldSym.Decl = fieldDecl
		mod.Info.Defs[fieldDecl] = fieldSym

		fields = append(fields, &FieldInfo{
			Name:           fieldDecl.Name.Name,
			Public:         fieldDecl.Public,
			PackageVisible: fieldDecl.PackageVisible,
			Type:           fieldType,
			Index:          len(fields),
			Decl:           fieldDecl,
			Symbol:         fieldSym,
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

	retScope := state.makeCaptureReturnScope(sigScope, params, mod.ID)

	retType := state.types.Void()
	if decl.ReturnType != nil {
		retType = state.resolveTypeExpr(decl.ReturnType, retScope)
	}

	bounds := state.resolveWherePredicates(decl.Where, sigScope)

	if decl.ExternABI != "" && len(decl.TypeParams) > 0 {
		state.reportError(
			diagCodeInvalidOperator,
			fmt.Sprintf("extern function `%s` cannot have generic type parameters", decl.Name.Name),
			"generic `extern` functions are not supported",
			"remove type parameters from `extern \"C\"` functions",
			decl.Name.Span,
		)
	}

	if decl.IsVariadic && (decl.ExternABI == "" || decl.Body != nil) {
		state.reportError(
			diagCodeInvalidOperator,
			fmt.Sprintf("variadic function `%s` must be an `extern` declaration without a body", decl.Name.Name),
			"variadic definitions are not supported",
			"declare variadic functions as `extern \"C\" function ...(...);`",
			decl.Name.Span,
		)
	}

	fnTypeInfo := newFuncTypeInfo(typeParams, params, retType, bounds)
	fnTypeInfo.ReturnCapture = state.extractTypeExprCapture(decl.ReturnType)
	fnTypeInfo.ExternABI = decl.ExternABI
	fnTypeInfo.IsVariadic = decl.IsVariadic
	sym.Type = state.types.NewFunc(fnTypeInfo)
}

func (state *analyzer) makeCaptureReturnScope(parent *Scope, params []*ParamInfo, modID ModuleID) *Scope {
	if len(params) == 0 {
		return parent
	}

	retScope := NewScope(parent)

	for _, param := range params {
		if param == nil || param.Name == "" {
			continue
		}

		pSym := newBaseSymbol(0, SymParam, param.Name, modID, param.Span)
		pSym.Type = param.Type
		_, _ = retScope.Define(pSym)
	}

	return retScope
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
	seenDefault := false

	for idx, typeParam := range astParams {
		if !typeParam.Name.IsValid() {
			continue
		}

		var constType *Type
		if typeParam.IsConst {
			constType = state.resolveConstTypeParamType(typeParam, scope)
		}

		defaultType, hasDefault := state.resolveTypeParamDefault(typeParam, scope, seenDefault)
		if hasDefault {
			seenDefault = true
		}

		tpType := state.types.NewTypeParam(&TypeParamInfo{
			Name:      typeParam.Name.Name,
			Index:     idx,
			Owner:     owner,
			IsConst:   typeParam.IsConst,
			ConstType: constType,
			Default:   defaultType,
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

func (state *analyzer) resolveConstTypeParamType(typeParam *ast.TypeParam, scope *Scope) *Type {
	constType := state.resolveValueTypeExpr(typeParam.ConstType, scope)
	if !constType.IsInvalid() && !constType.IsInt() && !constType.IsBool() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf(
				"const generic parameter `%s` must have an integer or `Bool` type, found `%s`",
				typeParam.Name.Name,
				constType.String(),
			),
			"unsupported const generic type",
			"use an integer type (such as `USize`, `Int32`, `Byte`) or `Bool`",
			typeParam.ConstType.Span(),
		)

		return state.types.Invalid()
	}

	return constType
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
			Name:      param.Name.Name,
			Type:      paramType,
			Span:      param.Name.Span,
			OmitLabel: param.OmitLabel,
		})
	}

	return params
}

func (state *analyzer) checkRecursiveStructs(mod *Module) {
	for _, typeSym := range mod.TypeDecls {
		if typeSym == nil || typeSym.Type == nil {
			continue
		}

		visited := make(map[*Type]bool)
		if hasValueTypeCycle(typeSym, typeSym.Type, visited) {
			state.reportError(
				diagCodeRecursiveType,
				fmt.Sprintf("recursive type `%s` has infinite size", typeSym.Name),
				"type contains itself by value",
				"break the cycle using a pointer, slice, or handle",
				typeSym.Span,
			)
		}
	}
}

func hasValueTypeCycle(targetSym *Symbol, current *Type, visited map[*Type]bool) bool {
	if current == nil || visited[current] {
		return false
	}

	visited[current] = true

	if current.Kind == TypeStruct {
		return hasStructValueCycle(targetSym, current.Struct, visited)
	}

	if current.Kind == TypeEnum {
		return hasEnumValueCycle(targetSym, current.Enum, visited)
	}

	return hasWrapperValueCycle(targetSym, current, visited)
}

func hasWrapperValueCycle(targetSym *Symbol, current *Type, visited map[*Type]bool) bool {
	if current.Kind == TypeArray && current.ArrayLen > 0 {
		return matchesTargetOrigin(targetSym, current.ArrayElem) ||
			hasValueTypeCycle(targetSym, current.ArrayElem, visited)
	}

	if current.Kind == TypeDistinct && current.Distinct != nil {
		return matchesTargetOrigin(targetSym, current.Distinct.Underlying) ||
			hasValueTypeCycle(targetSym, current.Distinct.Underlying, visited)
	}

	return false
}

func hasStructValueCycle(targetSym *Symbol, info *StructInfo, visited map[*Type]bool) bool {
	if info == nil {
		return false
	}

	for _, field := range info.Fields {
		if matchesTargetOrigin(targetSym, field.Type) || hasValueTypeCycle(targetSym, field.Type, visited) {
			return true
		}
	}

	return false
}

func hasEnumValueCycle(targetSym *Symbol, info *EnumInfo, visited map[*Type]bool) bool {
	if info == nil {
		return false
	}

	for _, variant := range info.Variants {
		for _, field := range variant.Fields {
			if matchesTargetOrigin(targetSym, field.Type) || hasValueTypeCycle(targetSym, field.Type, visited) {
				return true
			}
		}
	}

	return false
}

func matchesTargetOrigin(targetSym *Symbol, typ *Type) bool {
	if targetSym == nil || typ == nil {
		return false
	}

	if typ == targetSym.Type {
		return true
	}

	return nominalOriginOf(typ) == targetSym
}

func nominalOriginOf(typ *Type) *Symbol {
	switch typ.Kind {
	case TypeStruct:
		if typ.Struct != nil {
			return typ.Struct.Origin
		}
	case TypeEnum:
		if typ.Enum != nil {
			return typ.Enum.Origin
		}
	case TypeDistinct:
		if typ.Distinct != nil {
			return typ.Distinct.Origin
		}
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice, TypeArray,
		TypePointer, TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
	}

	return nil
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

	externSym := ""
	if decl.ExternABI != "" {
		externSym = sym.Name
	}

	expectTrap, expectTrapMsg := extractExpectTrapAttr(decl.Attributes)
	isTest := hasAttributeName(decl.Attributes, "test") || expectTrap

	fnInfo := &FuncInfo{
		Symbol:        sym,
		Decl:          decl,
		Params:        paramSyms,
		Captures:      nil,
		OwnerImpl:     nil,
		IsClosure:     false,
		ClosureLit:    nil,
		IsExtern:      decl.ExternABI != "" && decl.Body == nil,
		ExternABI:     decl.ExternABI,
		ExternSymbol:  externSym,
		IsVariadic:    decl.IsVariadic,
		CanIgnoreUse:  sym.CanIgnoreUse,
		IsTest:        isTest,
		ExpectTrap:    expectTrap,
		ExpectTrapMsg: expectTrapMsg,
		IsBench:       hasAttributeName(decl.Attributes, "bench"),
		IsFuzz:        hasAttributeName(decl.Attributes, "fuzz"),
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
	if fnType.Return.IsVoid() || fnType.Return.IsInvalid() || state.definitelyReturns(decl.Body) {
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
	if !isValidMainSignature(fnType) {
		state.reportError(
			diagCodeInvalidMain,
			"`main` must have signature `function main()` or `function main(init: std.start.Init)` " +
				"returning `Void`, `UInt8`, `Int32`, or `Result<..., E>`",
			fmt.Sprintf("found `%s`", mainSym.Type.String()),
			"use `function main()` or `function main(init: start.Init): Int32`",
			mainSym.Span,
		)
	}
}

func isValidMainSignature(fnType *FuncTypeInfo) bool {
	if fnType == nil || len(fnType.TypeParams) > 0 {
		return false
	}

	if len(fnType.Params) > 1 {
		return false
	}

	if len(fnType.Params) == 1 {
		pType := fnType.Params[0].Type
		if pType == nil || pType.Kind != TypeStruct || pType.Struct == nil ||
			pType.Struct.Name != "Init" || pType.Struct.ModulePath != "std.start" {
			return false
		}
	}

	return isValidMainReturnType(fnType.Return)
}

func isValidMainReturnType(ret *Type) bool {
	if isValidMainScalarReturn(ret) {
		return true
	}

	if isStdResultType(ret) {
		return isValidMainScalarReturn(ret.Enum.TypeArgs[0])
	}

	return false
}

func isValidMainScalarReturn(ret *Type) bool {
	if ret == nil || ret.IsVoid() {
		return true
	}

	return ret.Kind == TypeInt && (ret.IntKind == UInt8 || ret.IntKind == Int32)
}

func (state *analyzer) resolveTypeArgExpr(expr ast.TypeExpr, scope *Scope) *Type {
	typ := state.resolveTypeExpr(expr, scope)
	if typ.Kind == TypeDynTrait {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("trait object `%s` cannot be used by value", typ.String()),
			"trait objects must be behind a pointer",
			"use `*dyn Trait` or `*const dyn Trait`",
			expr.Span(),
		)

		return state.types.Invalid()
	}

	return typ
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

	if typ.Kind == TypeDynTrait {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("trait object `%s` cannot be used by value", typ.String()),
			"trait objects must be behind a pointer",
			"use `*dyn Trait` or `*const dyn Trait`",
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
	case *ast.TupleType:
		return state.resolveTupleType(typed, scope)
	case *ast.ArrayType:
		return state.resolveArrayTypeExpr(typed, scope)
	case *ast.PointerType:
		return state.resolvePointerTypeExpr(typed, scope)
	case *ast.NamedType:
		return state.resolveNamedType(typed, scope)
	default:
		return state.resolveExtendedTypeExpr(expr, scope)
	}
}

func (state *analyzer) resolveExtendedTypeExpr(expr ast.TypeExpr, scope *Scope) *Type {
	switch typed := expr.(type) {
	case *ast.DynTraitType:
		return state.resolveDynTraitTypeExpr(typed, scope)
	case *ast.ConstArgType:
		return state.resolveConstArgTypeExpr(typed, scope)
	case *ast.FuncType:
		return state.resolveFuncTypeExpr(typed, scope)
	case *ast.CapturingType:
		return state.resolveCapturingType(typed, scope)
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

func (state *analyzer) resolveTupleType(tupleType *ast.TupleType, scope *Scope) *Type {
	if len(tupleType.Elems) == 0 {
		resolved := state.types.Void()
		state.currentMod.Info.TypeExprTypes[tupleType] = resolved

		return resolved
	}

	elems := make([]*Type, len(tupleType.Elems))
	for idx, elemAST := range tupleType.Elems {
		elems[idx] = state.resolveValueTypeExpr(elemAST, scope)
	}

	resolved := state.types.Tuple(elems)
	state.currentMod.Info.TypeExprTypes[tupleType] = resolved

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

	if len(named.TypeArgs) > 0 || hasAllDefaultTypeParams(resolved) {
		resolved = state.instantiateNamedTypeArgs(named, resolved, scope)
		if resolved.IsInvalid() {
			return state.types.Invalid()
		}
	}

	state.currentMod.Info.TypeExprTypes[named] = resolved

	return resolved
}

func (state *analyzer) resolveTypeParamDefault(
	typeParam *ast.TypeParam,
	scope *Scope,
	seenDefault bool,
) (*Type, bool) {
	if typeParam.Default == nil {
		if seenDefault {
			state.reportError(
				diagCodeTypeMismatch,
				fmt.Sprintf("type parameter `%s` without a default cannot follow a defaulted type parameter", typeParam.Name.Name),
				"missing default type argument",
				"move defaulted type parameters to the end of the parameter list",
				typeParam.Name.Span,
			)
		}

		return nil, false
	}

	return state.resolveTypeArgExpr(typeParam.Default, scope), true
}

func genericTypeParamsOf(typ *Type) []*Type {
	if typ == nil {
		return nil
	}

	if typ.Kind == TypeStruct && typ.Struct != nil {
		return typ.Struct.TypeParams
	}

	if typ.Kind == TypeEnum && typ.Enum != nil {
		return typ.Enum.TypeParams
	}

	return nil
}

func hasAllDefaultTypeParams(typ *Type) bool {
	params := genericTypeParamsOf(typ)
	if len(params) == 0 {
		return false
	}

	for _, typeParam := range params {
		if typeParam == nil || typeParam.TypeParam == nil || typeParam.TypeParam.Default == nil {
			return false
		}
	}

	return true
}

func (state *analyzer) fillDefaultTypeArgs(typeParams, provided []*Type) ([]*Type, bool) {
	if len(provided) > len(typeParams) {
		return nil, false
	}

	if len(provided) == len(typeParams) {
		return provided, true
	}

	filled := make([]*Type, len(typeParams))
	bindings := make(map[*Type]*Type, len(typeParams))

	for idx, arg := range provided {
		filled[idx] = arg
		bindings[typeParams[idx]] = arg
	}

	for idx := len(provided); idx < len(typeParams); idx++ {
		typeParam := typeParams[idx]
		if typeParam == nil || typeParam.TypeParam == nil || typeParam.TypeParam.Default == nil {
			return nil, false
		}

		def := state.types.Substitute(typeParam.TypeParam.Default, bindings)
		filled[idx] = def
		bindings[typeParam] = def
	}

	return filled, true
}

func (state *analyzer) instantiateNamedTypeArgs(named *ast.NamedType, resolved *Type, scope *Scope) *Type {
	typeArgs := make([]*Type, len(named.TypeArgs))
	for idx, argAST := range named.TypeArgs {
		typeArgs[idx] = state.resolveTypeArgExpr(argAST, scope)
	}

	if resolved.Kind == TypeStruct && resolved.Struct != nil {
		if filled, ok := state.fillDefaultTypeArgs(resolved.Struct.TypeParams, typeArgs); ok {
			if !state.validateGenericTypeArgs(resolved.Struct.TypeParams, filled, named.TypeArgs, named.Span()) {
				return state.types.Invalid()
			}

			return state.types.InstantiateStruct(resolved, filled)
		}
	}

	if resolved.Kind == TypeEnum && resolved.Enum != nil {
		if filled, ok := state.fillDefaultTypeArgs(resolved.Enum.TypeParams, typeArgs); ok {
			if !state.validateGenericTypeArgs(resolved.Enum.TypeParams, filled, named.TypeArgs, named.Span()) {
				return state.types.Invalid()
			}

			return state.types.InstantiateEnum(resolved, filled)
		}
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

func (state *analyzer) validateGenericTypeArgs(
	typeParams []*Type,
	args []*Type,
	argASTs []ast.TypeExpr,
	fallbackSpan source.Span,
) bool {
	valid := true

	for idx, typeParam := range typeParams {
		if idx >= len(args) {
			break
		}

		arg := args[idx]
		if typeParam == nil || typeParam.TypeParam == nil || arg == nil || arg.IsInvalid() {
			continue
		}

		argSpan := fallbackSpan
		if idx < len(argASTs) && argASTs[idx] != nil {
			argSpan = argASTs[idx].Span()
		}

		if !state.validateSingleGenericArg(typeParam, arg, argSpan) {
			valid = false
		}
	}

	return valid
}

func (state *analyzer) validateSingleGenericArg(typeParam, arg *Type, argSpan source.Span) bool {
	if typeParam.IsConstParam() {
		return state.validateConstGenericArg(typeParam, arg, argSpan)
	}

	if arg.Kind == TypeConstVal || arg.IsConstParam() {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("type parameter `%s` expects a type, found const value `%s`", typeParam.Name, arg.String()),
			"expected a type argument, not a const value",
			"",
			argSpan,
		)

		return false
	}

	return true
}

func (state *analyzer) validateConstGenericArg(typeParam, arg *Type, argSpan source.Span) bool {
	wantType := typeParam.TypeParam.ConstType

	gotType, isConstArg := constGenericArgType(arg)
	if !isConstArg {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf(
				"const generic parameter `%s` expects a constant of type `%s`, found type `%s`",
				typeParam.Name, wantType.String(), arg.String(),
			),
			"expected a compile-time constant",
			"",
			argSpan,
		)

		return false
	}

	if typesMismatchConcrete(state.types, wantType, gotType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf(
				"const generic parameter `%s` expects type `%s`, found `%s`",
				typeParam.Name, wantType.String(), gotType.String(),
			),
			fmt.Sprintf("expected `%s`, found `%s`", wantType.String(), gotType.String()),
			"",
			argSpan,
		)

		return false
	}

	return true
}

func constGenericArgType(arg *Type) (*Type, bool) {
	if arg.Kind == TypeConstVal && arg.ConstVal != nil {
		return arg.ConstVal.Type, true
	}

	if arg.Kind == TypeTypeParam && arg.IsConstParam() {
		return arg.TypeParam.ConstType, true
	}

	return nil, false
}

func (state *analyzer) lookupNamedTypeSymbol(path ast.Path, scope *Scope) *Symbol {
	if len(path.Segments) == 1 {
		return state.lookupLocalTypeSymbol(path.Segments[0], scope)
	}

	if len(path.Segments) >= qualifiedTypeSegments {
		return state.lookupQualifiedChainTypeSymbol(path.Segments, scope)
	}

	return nil
}

func (state *analyzer) lookupQualifiedChainTypeSymbol(segments []ast.Ident, scope *Scope) *Symbol {
	if len(segments) == qualifiedTypeSegments {
		return state.lookupQualifiedTypeSymbol(segments[0], segments[1], scope)
	}

	modSym, ok := scope.Lookup(segments[0].Name)
	if !ok || modSym.Kind != SymModule {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("undefined module `%s`", segments[0].Name),
			"not an imported module",
			"",
			segments[0].Span,
		)

		return nil
	}

	curMod, exists := state.program.ModulesByID[modSym.TargetModule]
	if !exists {
		return nil
	}

	curMod = state.walkReexportedModules(curMod, segments[1:len(segments)-1])
	if curMod == nil {
		return nil
	}

	return state.lookupFinalChainTypeSymbol(curMod, segments[len(segments)-1])
}

func (state *analyzer) walkReexportedModules(curMod *Module, middle []ast.Ident) *Module {
	for _, seg := range middle {
		nextSym, found := curMod.Scope.LookupLocal(seg.Name)
		if !found || nextSym.Kind != SymModule || (curMod.ID != state.currentMod.ID && !nextSym.Public) {
			state.reportError(
				diagCodeUndefinedSymbol,
				fmt.Sprintf("module `%s` does not publicly re-export module `%s`", curMod.Path, seg.Name),
				"undefined or private re-exported module",
				"",
				seg.Span,
			)

			return nil
		}

		nextMod, okNext := state.program.ModulesByID[nextSym.TargetModule]
		if !okNext {
			return nil
		}

		curMod = nextMod
	}

	return curMod
}

func (state *analyzer) lookupFinalChainTypeSymbol(curMod *Module, lastSeg ast.Ident) *Symbol {
	sym, found := curMod.Scope.LookupLocal(lastSeg.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("module `%s` has no type `%s`", curMod.Path, lastSeg.Name),
			"undefined type in module",
			"",
			lastSeg.Span,
		)

		return nil
	}

	if !state.isModuleItemVisible(curMod, lastSeg.Name, sym) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("type `%s.%s` is private", curMod.Path, lastSeg.Name),
			"not accessible from this module",
			"",
			lastSeg.Span,
		)

		return nil
	}

	return sym
}

func (state *analyzer) ensureTypeSymbolResolved(sym *Symbol) *Type {
	if sym.Kind == SymType && !state.resolvedTypes[sym.ID] {
		state.resolvedTypes[sym.ID] = true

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

	if state.currentMod != nil && state.currentMod.UsedImportAliases != nil {
		state.currentMod.UsedImportAliases[ident.Name] = true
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

	if !state.isModuleItemVisible(targetMod, typeIdent.Name, sym) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("type `%s.%s` is private", targetMod.Path, typeIdent.Name),
			"not accessible from this module",
			fmt.Sprintf("mark `%s` with `public` or `package` in module `%s`", typeIdent.Name, targetMod.Path),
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
