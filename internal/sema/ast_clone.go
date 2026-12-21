package sema

import (
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
)

func cloneFunctionDecl(decl *ast.FunctionDecl) *ast.FunctionDecl {
	if decl == nil {
		return nil
	}

	return &ast.FunctionDecl{
		Base:           decl.Base,
		Attributes:     cloneAttributes(decl.Attributes),
		Public:         decl.Public,
		PackageVisible: decl.PackageVisible,
		IsConst:        decl.IsConst,
		ExternABI:      decl.ExternABI,
		IsVariadic:     decl.IsVariadic,
		Name:           decl.Name,
		TypeParams:     cloneTypeParamSlice(decl.TypeParams),
		Params:         cloneParamSlice(decl.Params),
		ReturnType:     cloneTypeExpr(decl.ReturnType),
		Where:          cloneWherePredicates(decl.Where),
		Body:           cloneBlockStmt(decl.Body, nil, nil),
	}
}

func cloneTypeParamSlice(params []*ast.TypeParam) []*ast.TypeParam {
	if params == nil {
		return nil
	}

	cloned := make([]*ast.TypeParam, len(params))

	for idx, typeParam := range params {
		if typeParam == nil {
			continue
		}

		cloned[idx] = &ast.TypeParam{
			Base:      typeParam.Base,
			IsConst:   typeParam.IsConst,
			Name:      typeParam.Name,
			ConstType: cloneTypeExpr(typeParam.ConstType),
			Default:   cloneTypeExpr(typeParam.Default),
		}
	}

	return cloned
}

func cloneAttributes(attrs []*ast.Attribute) []*ast.Attribute {
	if attrs == nil {
		return nil
	}

	cloned := make([]*ast.Attribute, len(attrs))

	for idx, attr := range attrs {
		if attr == nil {
			continue
		}

		cloned[idx] = &ast.Attribute{
			Base:   attr.Base,
			IsFile: attr.IsFile,
			Name:   attr.Name,
			Arg:    cloneExpr(attr.Arg, nil, nil),
		}
	}

	return cloned
}

func cloneAssocTypeDecls(decls []*ast.AssocTypeDecl) []*ast.AssocTypeDecl {
	if decls == nil {
		return nil
	}

	cloned := make([]*ast.AssocTypeDecl, len(decls))

	for idx, item := range decls {
		if item == nil {
			continue
		}

		cloned[idx] = &ast.AssocTypeDecl{
			Base:       item.Base,
			Attributes: cloneAttributes(item.Attributes),
			Name:       item.Name,
			Type:       cloneTypeExpr(item.Type),
		}
	}

	return cloned
}

func cloneDeclNode(decl ast.Decl) ast.Decl {
	if decl == nil {
		return nil
	}

	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		return cloneFunctionDecl(typed)
	case *ast.ConstDecl:
		copied := *typed
		copied.Attributes = cloneAttributes(typed.Attributes)
		copied.BindingPattern = clonePattern(typed.BindingPattern, nil, nil)
		copied.Type = cloneTypeExpr(typed.Type)
		copied.Init = cloneExpr(typed.Init, nil, nil)

		return &copied
	case *ast.VarDecl:
		copied := *typed
		copied.Attributes = cloneAttributes(typed.Attributes)
		copied.BindingPattern = clonePattern(typed.BindingPattern, nil, nil)
		copied.Type = cloneTypeExpr(typed.Type)
		copied.Init = cloneExpr(typed.Init, nil, nil)

		return &copied
	case *ast.TypeDecl:
		copied := *typed
		copied.Attributes = cloneAttributes(typed.Attributes)
		copied.TypeParams = cloneTypeParamSlice(typed.TypeParams)
		copied.Body = cloneTypeExpr(typed.Body)

		return &copied
	case *ast.ImplementDecl:
		return cloneImplementDeclNode(typed)
	case *ast.TraitDecl:
		return cloneTraitDeclNode(typed)
	default:
		return cloneExtendedDeclNode(decl)
	}
}

func cloneImplementDeclNode(typed *ast.ImplementDecl) *ast.ImplementDecl {
	copied := *typed
	copied.Attributes = cloneAttributes(typed.Attributes)
	copied.TypeParams = cloneTypeParamSlice(typed.TypeParams)
	copied.Trait = cloneTypeExpr(typed.Trait)
	copied.Target = cloneTypeExpr(typed.Target)
	copied.Where = cloneWherePredicates(typed.Where)
	copied.AssocTypes = cloneAssocTypeDecls(typed.AssocTypes)
	copied.Methods = cloneFunctionDecls(typed.Methods)

	return &copied
}

func cloneTraitDeclNode(typed *ast.TraitDecl) *ast.TraitDecl {
	supers := make([]*ast.TraitBound, len(typed.SuperTraits))
	for idx, sup := range typed.SuperTraits {
		supers[idx] = cloneTraitBound(sup)
	}

	copied := *typed
	copied.Attributes = cloneAttributes(typed.Attributes)
	copied.TypeParams = cloneTypeParamSlice(typed.TypeParams)
	copied.SuperTraits = supers
	copied.Where = cloneWherePredicates(typed.Where)
	copied.AssocTypes = cloneAssocTypeDecls(typed.AssocTypes)
	copied.Methods = cloneFunctionDecls(typed.Methods)

	return &copied
}

func cloneExtendedDeclNode(decl ast.Decl) ast.Decl {
	switch typed := decl.(type) {
	case *ast.ImportDecl:
		return cloneImportDeclNode(typed)
	case *ast.ImportAsmDecl:
		return cloneImportAsmDeclNode(typed)
	case *ast.StaticIfDecl:
		return cloneStaticIfDeclNode(typed)
	case *ast.StaticSwitchDecl:
		return cloneStaticSwitchDeclNode(typed)
	case *ast.StaticForDecl:
		return &ast.StaticForDecl{
			Base:       typed.Base,
			Attributes: cloneAttributes(typed.Attributes),
			Binding:    typed.Binding,
			Iter:       cloneExpr(typed.Iter, nil, nil),
			Body:       cloneDeclSlice(typed.Body),
		}
	case *ast.MacroCallDecl:
		return &ast.MacroCallDecl{
			Base: typed.Base,
			Call: cloneMacroCallExprNode(typed.Call, nil, nil),
		}
	case *ast.BadDecl:
		copied := *typed

		return &copied
	default:
		return decl
	}
}

func cloneDeclSlice(decls []ast.Decl) []ast.Decl {
	if decls == nil {
		return nil
	}

	cloned := make([]ast.Decl, len(decls))
	for idx, item := range decls {
		cloned[idx] = cloneDeclNode(item)
	}

	return cloned
}

func cloneImportDeclNode(typed *ast.ImportDecl) *ast.ImportDecl {
	var aliasCopy *ast.Ident

	if typed.Alias != nil {
		copied := *typed.Alias
		aliasCopy = &copied
	}

	var items []*ast.ImportItem

	if typed.Items != nil {
		items = make([]*ast.ImportItem, len(typed.Items))

		for idx, item := range typed.Items {
			if item == nil {
				continue
			}

			var itemAlias *ast.Ident

			if item.Alias != nil {
				copied := *item.Alias
				itemAlias = &copied
			}

			items[idx] = &ast.ImportItem{Base: item.Base, Name: item.Name, Alias: itemAlias}
		}
	}

	return &ast.ImportDecl{
		Base:           typed.Base,
		Public:         typed.Public,
		PackageVisible: typed.PackageVisible,
		Path:           cloneASTPath(typed.Path),
		Alias:          aliasCopy,
		Items:          items,
	}
}

func cloneImportAsmDeclNode(typed *ast.ImportAsmDecl) *ast.ImportAsmDecl {
	items := make([]*ast.AsmItem, len(typed.Items))

	for idx, item := range typed.Items {
		if item == nil {
			continue
		}

		items[idx] = &ast.AsmItem{
			Base:       item.Base,
			Kind:       item.Kind,
			Name:       item.Name,
			Params:     cloneParamSlice(item.Params),
			ReturnType: cloneTypeExpr(item.ReturnType),
			Type:       cloneTypeExpr(item.Type),
			Symbol:     item.Symbol,
		}
	}

	return &ast.ImportAsmDecl{
		Base:  typed.Base,
		Path:  typed.Path,
		Alias: typed.Alias,
		Items: items,
	}
}

func cloneStaticIfDeclNode(typed *ast.StaticIfDecl) *ast.StaticIfDecl {
	if typed == nil {
		return nil
	}

	return &ast.StaticIfDecl{
		Base:       typed.Base,
		Attributes: cloneAttributes(typed.Attributes),
		Cond:       cloneExpr(typed.Cond, nil, nil),
		Then:       cloneDeclSlice(typed.Then),
		ElseIf:     cloneStaticIfDeclNode(typed.ElseIf),
		Else:       cloneDeclSlice(typed.Else),
	}
}

func cloneStaticSwitchDeclNode(typed *ast.StaticSwitchDecl) *ast.StaticSwitchDecl {
	cases := make([]*ast.StaticSwitchCase, len(typed.Cases))

	for idx, arm := range typed.Cases {
		if arm == nil {
			continue
		}

		cases[idx] = &ast.StaticSwitchCase{
			Base:      arm.Base,
			IsDefault: arm.IsDefault,
			Patterns:  clonePatterns(arm.Patterns, nil, nil),
			Decls:     cloneDeclSlice(arm.Decls),
		}
	}

	return &ast.StaticSwitchDecl{
		Base:       typed.Base,
		Attributes: cloneAttributes(typed.Attributes),
		Target:     cloneExpr(typed.Target, nil, nil),
		Cases:      cases,
	}
}

func cloneFunctionDecls(methods []*ast.FunctionDecl) []*ast.FunctionDecl {
	cloned := make([]*ast.FunctionDecl, len(methods))
	for idx, method := range methods {
		cloned[idx] = cloneFunctionDecl(method)
	}

	return cloned
}

func cloneParamSlice(params []*ast.Param) []*ast.Param {
	cloned := make([]*ast.Param, len(params))

	for idx, param := range params {
		if param == nil {
			continue
		}

		cloned[idx] = &ast.Param{
			Base:      param.Base,
			OmitLabel: param.OmitLabel,
			Name:      param.Name,
			Type:      cloneTypeExpr(param.Type),
		}
	}

	return cloned
}

func cloneWherePredicates(preds []*ast.WherePredicate) []*ast.WherePredicate {
	if len(preds) == 0 {
		return nil
	}

	cloned := make([]*ast.WherePredicate, len(preds))

	for idx, pred := range preds {
		if pred == nil {
			continue
		}

		bounds := make([]*ast.TraitBound, len(pred.Bounds))
		for bIdx, bound := range pred.Bounds {
			bounds[bIdx] = cloneTraitBound(bound)
		}

		cloned[idx] = &ast.WherePredicate{
			Base:   pred.Base,
			Target: pred.Target,
			Bounds: bounds,
		}
	}

	return cloned
}

func cloneTraitBound(bound *ast.TraitBound) *ast.TraitBound {
	if bound == nil {
		return nil
	}

	var (
		named    *ast.NamedType
		funcType *ast.FuncType
	)

	if bound.Named != nil {
		if cloned, ok := cloneTypeExpr(bound.Named).(*ast.NamedType); ok {
			named = cloned
		}
	}

	if bound.Func != nil {
		if cloned, ok := cloneTypeExpr(bound.Func).(*ast.FuncType); ok {
			funcType = cloned
		}
	}

	return &ast.TraitBound{
		Base:  bound.Base,
		Named: named,
		Func:  funcType,
	}
}

func cloneASTPath(path ast.Path) ast.Path {
	copied := path
	copied.Segments = slices.Clone(path.Segments)

	return copied
}

func cloneTypeExpr(typ ast.TypeExpr) ast.TypeExpr {
	if typ == nil {
		return nil
	}

	switch typed := typ.(type) {
	case *ast.NamedType:
		return cloneNamedTypeNode(typed)
	case *ast.SliceType:
		return &ast.SliceType{Base: typed.Base, Const: typed.Const, Elem: cloneTypeExpr(typed.Elem)}
	case *ast.ArrayType:
		return &ast.ArrayType{Base: typed.Base, Len: cloneExpr(typed.Len, nil, nil), Elem: cloneTypeExpr(typed.Elem)}
	case *ast.PointerType:
		return &ast.PointerType{
			Base:    typed.Base,
			Const:   typed.Const,
			IsMulti: typed.IsMulti,
			Elem:    cloneTypeExpr(typed.Elem),
		}
	case *ast.FuncType:
		return &ast.FuncType{
			Base:       typed.Base,
			Params:     cloneParamSlice(typed.Params),
			ReturnType: cloneTypeExpr(typed.ReturnType),
		}
	default:
		return cloneExtendedTypeExpr(typ)
	}
}

func cloneExtendedTypeExpr(typ ast.TypeExpr) ast.TypeExpr {
	switch typed := typ.(type) {
	case *ast.TupleType:
		elems := make([]ast.TypeExpr, len(typed.Elems))
		for idx, elem := range typed.Elems {
			elems[idx] = cloneTypeExpr(elem)
		}

		return &ast.TupleType{Base: typed.Base, Elems: elems}
	case *ast.CapturingType:
		return &ast.CapturingType{
			Base:      typed.Base,
			Inner:     cloneTypeExpr(typed.Inner),
			Universal: typed.Universal,
			Captures:  slices.Clone(typed.Captures),
		}
	case *ast.StructType:
		return cloneStructTypeNode(typed)
	case *ast.EnumType:
		return cloneEnumTypeNode(typed)
	default:
		return cloneSpecialTypeExpr(typ)
	}
}

func cloneSpecialTypeExpr(typ ast.TypeExpr) ast.TypeExpr {
	switch typed := typ.(type) {
	case *ast.DynTraitType:
		var clonedTrait *ast.NamedType
		if typed.Trait != nil {
			clonedTrait = cloneNamedTypeNode(typed.Trait)
		}

		return &ast.DynTraitType{Base: typed.Base, Trait: clonedTrait}
	case *ast.ConstArgType:
		return &ast.ConstArgType{Base: typed.Base, Expr: cloneExpr(typed.Expr, nil, nil)}
	case *ast.BadType:
		copied := *typed

		return &copied
	default:
		return typ
	}
}

func cloneStructTypeNode(typed *ast.StructType) *ast.StructType {
	fields := make([]*ast.FieldDecl, len(typed.Fields))

	for idx, field := range typed.Fields {
		if field == nil {
			continue
		}

		fields[idx] = &ast.FieldDecl{
			Base:           field.Base,
			Public:         field.Public,
			PackageVisible: field.PackageVisible,
			Name:           field.Name,
			Type:           cloneTypeExpr(field.Type),
		}
	}

	return &ast.StructType{Base: typed.Base, Fields: fields}
}

func cloneEnumTypeNode(typed *ast.EnumType) *ast.EnumType {
	variants := make([]*ast.EnumVariant, len(typed.Variants))

	for idx, variant := range typed.Variants {
		if variant == nil {
			continue
		}

		variants[idx] = &ast.EnumVariant{
			Base:   variant.Base,
			Name:   variant.Name,
			Fields: cloneParamSlice(variant.Fields),
		}
	}

	return &ast.EnumType{Base: typed.Base, Variants: variants}
}

func cloneNamedTypeNode(typed *ast.NamedType) *ast.NamedType {
	args := make([]ast.TypeExpr, len(typed.TypeArgs))
	for idx, arg := range typed.TypeArgs {
		args[idx] = cloneTypeExpr(arg)
	}

	assocs := make([]*ast.AssocTypeBinding, len(typed.AssocBindings))

	for idx, assoc := range typed.AssocBindings {
		if assoc == nil {
			continue
		}

		assocs[idx] = &ast.AssocTypeBinding{
			Base: assoc.Base,
			Name: assoc.Name,
			Type: cloneTypeExpr(assoc.Type),
		}
	}

	return &ast.NamedType{
		Base:          typed.Base,
		Path:          cloneASTPath(typed.Path),
		TypeArgs:      args,
		AssocBindings: assocs,
	}
}

func cloneBlockStmt(blk *ast.BlockStmt, env map[string]macroVal, renames map[string]string) *ast.BlockStmt {
	if blk == nil {
		return nil
	}

	stmts := make([]ast.Stmt, len(blk.Stmts))
	for idx, stmt := range blk.Stmts {
		stmts[idx] = cloneStmtFull(stmt, env, renames)
	}

	return &ast.BlockStmt{
		Base:  blk.Base,
		Stmts: stmts,
	}
}

func cloneStmtFull(stmt ast.Stmt, env map[string]macroVal, renames map[string]string) ast.Stmt {
	if stmt == nil {
		return nil
	}

	if cloned, ok := cloneBindingOrFlowStmt(stmt, env, renames); ok {
		return cloned
	}

	return cloneCompoundOrSimpleStmt(stmt, env, renames)
}

func cloneBindingOrFlowStmt(stmt ast.Stmt, env map[string]macroVal, renames map[string]string) (ast.Stmt, bool) {
	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		return cloneBlockStmt(typed, env, renames), true
	case *ast.VarDecl:
		return &ast.VarDecl{
			Base:           typed.Base,
			Attributes:     slices.Clone(typed.Attributes),
			Public:         typed.Public,
			PackageVisible: typed.PackageVisible,
			Name:           typed.Name,
			BindingPattern: clonePattern(typed.BindingPattern, env, renames),
			MetaName:       typed.MetaName,
			Type:           cloneTypeExpr(typed.Type),
			Init:           cloneExpr(typed.Init, env, renames),
		}, true
	case *ast.ConstDecl:
		return &ast.ConstDecl{
			Base:           typed.Base,
			Attributes:     slices.Clone(typed.Attributes),
			Public:         typed.Public,
			PackageVisible: typed.PackageVisible,
			Name:           typed.Name,
			BindingPattern: clonePattern(typed.BindingPattern, env, renames),
			MetaName:       typed.MetaName,
			Type:           cloneTypeExpr(typed.Type),
			Init:           cloneExpr(typed.Init, env, renames),
		}, true
	case *ast.ReturnStmt:
		return &ast.ReturnStmt{Base: typed.Base, Value: cloneExpr(typed.Value, env, renames)}, true
	case *ast.IfStmt:
		return &ast.IfStmt{
			Base:    typed.Base,
			Pattern: clonePattern(typed.Pattern, env, renames),
			Cond:    cloneExpr(typed.Cond, env, renames),
			Then:    cloneBlockStmt(typed.Then, env, renames),
			Else:    cloneStmtFull(typed.Else, env, renames),
		}, true
	case *ast.ForStmt:
		return cloneForStmtNode(typed, env, renames), true
	default:
		return nil, false
	}
}

func cloneForStmtNode(typed *ast.ForStmt, env map[string]macroVal, renames map[string]string) *ast.ForStmt {
	var labelCopy *ast.Ident

	if typed.Label != nil {
		copied := *typed.Label
		labelCopy = &copied
	}

	return &ast.ForStmt{
		Base:  typed.Base,
		Label: labelCopy,
		Init:  cloneStmtFull(typed.Init, env, renames),
		Cond:  cloneExpr(typed.Cond, env, renames),
		Post:  cloneStmtFull(typed.Post, env, renames),
		Body:  cloneBlockStmt(typed.Body, env, renames),
	}
}

func cloneCompoundOrSimpleStmt(stmt ast.Stmt, env map[string]macroVal, renames map[string]string) ast.Stmt {
	if cloned, ok := cloneControlLeafStmt(stmt, env, renames); ok {
		return cloned
	}

	return cloneAssignOrExprStmt(stmt, env, renames)
}

func cloneControlLeafStmt(stmt ast.Stmt, env map[string]macroVal, renames map[string]string) (ast.Stmt, bool) {
	switch typed := stmt.(type) {
	case *ast.ForInStmt:
		return cloneForInStmtNode(typed, env, renames), true
	case *ast.WhileLetStmt:
		return cloneWhileLetStmtNode(typed, env, renames), true
	case *ast.DeferStmt:
		return &ast.DeferStmt{
			Base:  typed.Base,
			IsErr: typed.IsErr,
			Body:  cloneStmtFull(typed.Body, env, renames),
		}, true
	case *ast.SwitchStmt:
		return &ast.SwitchStmt{
			Base:   typed.Base,
			Target: cloneExpr(typed.Target, env, renames),
			Cases:  cloneSwitchCases(typed.Cases, env, renames),
		}, true
	case *ast.BreakStmt:
		return cloneBreakStmtNode(typed, env, renames), true
	case *ast.ContinueStmt:
		return cloneContinueStmtNode(typed), true
	default:
		return cloneStaticOrMetaStmt(stmt, env, renames)
	}
}

func cloneWhileLetStmtNode(
	typed *ast.WhileLetStmt,
	env map[string]macroVal,
	renames map[string]string,
) *ast.WhileLetStmt {
	var labelCopy *ast.Ident

	if typed.Label != nil {
		copied := *typed.Label
		labelCopy = &copied
	}

	return &ast.WhileLetStmt{
		Base:    typed.Base,
		Label:   labelCopy,
		Pattern: clonePattern(typed.Pattern, env, renames),
		Target:  cloneExpr(typed.Target, env, renames),
		Body:    cloneBlockStmt(typed.Body, env, renames),
	}
}

func cloneStaticOrMetaStmt(stmt ast.Stmt, env map[string]macroVal, renames map[string]string) (ast.Stmt, bool) {
	switch typed := stmt.(type) {
	case *ast.StaticIfStmt:
		return cloneStaticIfStmtNode(typed, env, renames), true
	case *ast.StaticForStmt:
		return &ast.StaticForStmt{
			Base:    typed.Base,
			Binding: typed.Binding,
			Iter:    cloneExpr(typed.Iter, env, renames),
			Body:    cloneBlockStmt(typed.Body, env, renames),
		}, true
	case *ast.StaticSwitchStmt:
		return &ast.StaticSwitchStmt{
			Base:   typed.Base,
			Target: cloneExpr(typed.Target, env, renames),
			Cases:  cloneSwitchCases(typed.Cases, env, renames),
		}, true
	case *ast.MetaVarStmt:
		copied := *typed

		return &copied, true
	default:
		return nil, false
	}
}

func cloneStaticIfStmtNode(
	typed *ast.StaticIfStmt,
	env map[string]macroVal,
	renames map[string]string,
) *ast.StaticIfStmt {
	if typed == nil {
		return nil
	}

	return &ast.StaticIfStmt{
		Base:   typed.Base,
		Cond:   cloneExpr(typed.Cond, env, renames),
		Then:   cloneBlockStmt(typed.Then, env, renames),
		ElseIf: cloneStaticIfStmtNode(typed.ElseIf, env, renames),
		Else:   cloneBlockStmt(typed.Else, env, renames),
	}
}

func cloneAssignOrExprStmt(stmt ast.Stmt, env map[string]macroVal, renames map[string]string) ast.Stmt {
	switch typed := stmt.(type) {
	case *ast.AssignStmt:
		return &ast.AssignStmt{
			Base:   typed.Base,
			Target: cloneExpr(typed.Target, env, renames),
			Op:     typed.Op,
			OpSpan: typed.OpSpan,
			Value:  cloneExpr(typed.Value, env, renames),
		}
	case *ast.IncDecStmt:
		return &ast.IncDecStmt{
			Base:   typed.Base,
			Target: cloneExpr(typed.Target, env, renames),
			Op:     typed.Op,
			OpSpan: typed.OpSpan,
		}
	case *ast.ExprStmt:
		return &ast.ExprStmt{Base: typed.Base, Expr: cloneExpr(typed.Expr, env, renames)}
	case *ast.BadStmt:
		copied := *typed

		return &copied
	default:
		return stmt
	}
}

func cloneBreakStmtNode(typed *ast.BreakStmt, env map[string]macroVal, renames map[string]string) *ast.BreakStmt {
	copied := *typed

	if typed.Label != nil {
		lbl := *typed.Label
		copied.Label = &lbl
	}

	copied.Value = cloneExpr(typed.Value, env, renames)

	return &copied
}

func cloneContinueStmtNode(typed *ast.ContinueStmt) *ast.ContinueStmt {
	copied := *typed

	if typed.Label != nil {
		lbl := *typed.Label
		copied.Label = &lbl
	}

	return &copied
}

func cloneForInStmtNode(typed *ast.ForInStmt, env map[string]macroVal, renames map[string]string) *ast.ForInStmt {
	var labelCopy *ast.Ident

	if typed.Label != nil {
		copied := *typed.Label
		labelCopy = &copied
	}

	return &ast.ForInStmt{
		Base:    typed.Base,
		Label:   labelCopy,
		Mutable: typed.Mutable,
		Binding: typed.Binding,
		Iter:    cloneExpr(typed.Iter, env, renames),
		Body:    cloneBlockStmt(typed.Body, env, renames),
	}
}

func cloneSwitchCases(
	cases []*ast.SwitchCase,
	env map[string]macroVal,
	renames map[string]string,
) []*ast.SwitchCase {
	cloned := make([]*ast.SwitchCase, len(cases))

	for idx, arm := range cases {
		if arm == nil {
			continue
		}

		pats := make([]*ast.Pattern, len(arm.Patterns))
		for pIdx, pat := range arm.Patterns {
			pats[pIdx] = clonePattern(pat, env, renames)
		}

		stmts := make([]ast.Stmt, len(arm.Stmts))
		for sIdx, sub := range arm.Stmts {
			stmts[sIdx] = cloneStmtFull(sub, env, renames)
		}

		cloned[idx] = &ast.SwitchCase{
			Base:      arm.Base,
			IsDefault: arm.IsDefault,
			Patterns:  pats,
			Guard:     cloneExpr(arm.Guard, env, renames),
			Stmts:     stmts,
			Value:     cloneExpr(arm.Value, env, renames),
		}
	}

	return cloned
}

func clonePattern(pat *ast.Pattern, env map[string]macroVal, renames map[string]string) *ast.Pattern {
	if pat == nil {
		return nil
	}

	args := make([]*ast.VariantPatternArg, len(pat.VariantArgs))

	for idx, arg := range pat.VariantArgs {
		if arg == nil {
			continue
		}

		args[idx] = &ast.VariantPatternArg{
			Base:    arg.Base,
			Label:   arg.Label,
			Pattern: clonePattern(arg.Pattern, env, renames),
		}
	}

	return &ast.Pattern{
		Base:           pat.Base,
		Kind:           pat.Kind,
		Name:           pat.Name,
		Path:           cloneASTPath(pat.Path),
		IsLeadingDot:   pat.IsLeadingDot,
		Literal:        cloneExpr(pat.Literal, env, renames),
		RangeEnd:       cloneExpr(pat.RangeEnd, env, renames),
		RangeExclusive: pat.RangeExclusive,
		VariantArgs:    args,
		HasRest:        pat.HasRest,
		SlicePrefix:    clonePatterns(pat.SlicePrefix, env, renames),
		SliceSuffix:    clonePatterns(pat.SliceSuffix, env, renames),
		TupleElems:     clonePatterns(pat.TupleElems, env, renames),
	}
}

func clonePatterns(pats []*ast.Pattern, env map[string]macroVal, renames map[string]string) []*ast.Pattern {
	if pats == nil {
		return nil
	}

	cloned := make([]*ast.Pattern, len(pats))
	for idx, pat := range pats {
		cloned[idx] = clonePattern(pat, env, renames)
	}

	return cloned
}

func cloneExtendedExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) (ast.Expr, bool) {
	switch typed := expr.(type) {
	case *ast.ArrayLitExpr:
		return cloneArrayLitExprNode(typed, env, renames), true
	case *ast.TypeInstExpr:
		args := make([]ast.TypeExpr, len(typed.TypeArgs))
		for idx, arg := range typed.TypeArgs {
			args[idx] = cloneTypeExpr(arg)
		}

		return &ast.TypeInstExpr{
			Base:     typed.Base,
			Target:   cloneExpr(typed.Target, env, renames),
			TypeArgs: args,
		}, true
	case *ast.FuncLitExpr:
		return cloneFuncLitExprNode(typed, env, renames), true
	case *ast.MacroCallExpr:
		return cloneMacroCallExprNode(typed, env, renames), true
	case *ast.BadExpr:
		copied := *typed

		return &copied, true
	default:
		return nil, false
	}
}

func cloneArrayLitExprNode(
	typed *ast.ArrayLitExpr,
	env map[string]macroVal,
	renames map[string]string,
) *ast.ArrayLitExpr {
	elems := make([]ast.Expr, len(typed.Elems))
	for idx, elem := range typed.Elems {
		elems[idx] = cloneExpr(elem, env, renames)
	}

	var arrType *ast.ArrayType

	if typed.Type != nil {
		if clonedType, ok := cloneTypeExpr(typed.Type).(*ast.ArrayType); ok {
			arrType = clonedType
		}
	}

	return &ast.ArrayLitExpr{Base: typed.Base, Type: arrType, Elems: elems}
}

func cloneFuncLitExprNode(
	typed *ast.FuncLitExpr,
	env map[string]macroVal,
	renames map[string]string,
) *ast.FuncLitExpr {
	caps := make([]*ast.CaptureItem, len(typed.Captures))

	for idx, item := range typed.Captures {
		if item == nil {
			continue
		}

		copied := *item
		caps[idx] = &copied
	}

	return &ast.FuncLitExpr{
		Base:       typed.Base,
		Captures:   caps,
		Params:     cloneParamSlice(typed.Params),
		ReturnType: cloneTypeExpr(typed.ReturnType),
		Body:       cloneBlockStmt(typed.Body, env, renames),
	}
}

func cloneMacroCallExprNode(
	typed *ast.MacroCallExpr,
	env map[string]macroVal,
	renames map[string]string,
) *ast.MacroCallExpr {
	if typed == nil {
		return nil
	}

	args := make([]*ast.CallArg, len(typed.Args))

	for idx, arg := range typed.Args {
		args[idx] = cloneCallArgNode(arg, env, renames)
	}

	return &ast.MacroCallExpr{
		Base:    typed.Base,
		Callee:  cloneExpr(typed.Callee, env, renames),
		Args:    args,
		Binders: slices.Clone(typed.Binders),
		Body:    cloneBlockStmt(typed.Body, env, renames),
	}
}

func cloneCallArgNode(arg *ast.CallArg, env map[string]macroVal, renames map[string]string) *ast.CallArg {
	if arg == nil {
		return nil
	}

	var labelCopy *ast.Ident

	if arg.Label != nil {
		copied := *arg.Label
		labelCopy = &copied
	}

	return &ast.CallArg{
		Base:  arg.Base,
		Label: labelCopy,
		Value: cloneExpr(arg.Value, env, renames),
	}
}

func cloneControlOrCompositeExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) ast.Expr {
	switch typed := expr.(type) {
	case *ast.IfExpr:
		return &ast.IfExpr{
			Base:    typed.Base,
			Pattern: clonePattern(typed.Pattern, env, renames),
			Cond:    cloneExpr(typed.Cond, env, renames),
			Then:    cloneExpr(typed.Then, env, renames),
			Else:    cloneExpr(typed.Else, env, renames),
		}
	case *ast.LabeledBlockExpr:
		var labelCopy *ast.Ident

		if typed.Label != nil {
			copied := *typed.Label
			labelCopy = &copied
		}

		return &ast.LabeledBlockExpr{
			Base:     typed.Base,
			Label:    labelCopy,
			Body:     cloneBlockStmt(typed.Body, env, renames),
			TailExpr: cloneExpr(typed.TailExpr, env, renames),
		}
	case *ast.IsExpr:
		return &ast.IsExpr{
			Base:    typed.Base,
			Target:  cloneExpr(typed.Target, env, renames),
			Pattern: clonePattern(typed.Pattern, env, renames),
			Guard:   cloneExpr(typed.Guard, env, renames),
		}
	case *ast.LoopExpr:
		return &ast.LoopExpr{
			Base: typed.Base,
			Loop: cloneForStmtNode(typed.Loop, env, renames),
		}
	default:
		return cloneValueCompositeExpr(expr, env, renames)
	}
}

func cloneValueCompositeExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) ast.Expr {
	switch typed := expr.(type) {
	case *ast.LeadingDotExpr:
		copied := *typed

		return &copied
	case *ast.TupleExpr:
		elems := make([]ast.Expr, len(typed.Elems))
		for idx, elem := range typed.Elems {
			elems[idx] = cloneExpr(elem, env, renames)
		}

		return &ast.TupleExpr{Base: typed.Base, Elems: elems}
	case *ast.RangeExpr:
		return &ast.RangeExpr{
			Base:      typed.Base,
			Start:     cloneExpr(typed.Start, env, renames),
			End:       cloneExpr(typed.End, env, renames),
			Inclusive: typed.Inclusive,
		}
	case *ast.QuoteExpr:
		stmts := make([]ast.Stmt, len(typed.Stmts))
		for idx, sub := range typed.Stmts {
			stmts[idx] = cloneStmtFull(sub, env, renames)
		}

		return &ast.QuoteExpr{
			Base:  typed.Base,
			Kind:  typed.Kind,
			Expr:  cloneExpr(typed.Expr, env, renames),
			Stmts: stmts,
			Decls: cloneDeclSlice(typed.Decls),
		}
	default:
		return expr
	}
}
