package ast

func isNilCompoundNode(node Node) bool {
	if isNilCompoundDeclOrType(node) {
		return true
	}

	return isNilCompoundStmtOrExpr(node)
}

func isNilCompoundDeclOrType(node Node) bool {
	return isNilClauseOrCompoundType(node) || isNilItemDecl(node) || isNilMacroDecl(node)
}

func isNilClauseOrCompoundType(node Node) bool {
	switch typed := node.(type) {
	case *Attribute:
		return typed == nil
	case *AssocTypeBinding:
		return typed == nil
	case *TraitBound:
		return typed == nil
	case *WherePredicate:
		return typed == nil
	case *EnumVariant:
		return typed == nil
	case *EnumType:
		return typed == nil
	default:
		return false
	}
}

func isNilItemDecl(node Node) bool {
	switch typed := node.(type) {
	case *ArrayType:
		return typed == nil
	case *PointerType:
		return typed == nil
	case *DynTraitType:
		return typed == nil
	case *ConstArgType:
		return typed == nil
	case *FuncType:
		return typed == nil
	case *TupleType:
		return typed == nil
	case *CapturingType:
		return typed == nil
	default:
		return isNilTraitOrImplDecl(node)
	}
}

func isNilTraitOrImplDecl(node Node) bool {
	switch typed := node.(type) {
	case *AssocTypeDecl:
		return typed == nil
	case *TraitDecl:
		return typed == nil
	case *ImplementDecl:
		return typed == nil
	default:
		return false
	}
}

func isNilMacroDecl(node Node) bool {
	switch typed := node.(type) {
	case *StaticIfDecl:
		return typed == nil
	case *StaticSwitchCase:
		return typed == nil
	case *StaticSwitchDecl:
		return typed == nil
	case *StaticForDecl:
		return typed == nil
	case *MacroParam:
		return typed == nil
	case *MacroDecl:
		return typed == nil
	case *MacroCallDecl:
		return typed == nil
	default:
		return false
	}
}

func isNilCompoundStmtOrExpr(node Node) bool {
	return isNilControlOrPatternNode(node) || isNilPostfixExpr(node) || isNilStructuredExpr(node)
}

func isNilControlOrPatternNode(node Node) bool {
	return isNilControlNode(node) || isNilPatternNode(node)
}

func isNilControlNode(node Node) bool {
	switch typed := node.(type) {
	case *ForInStmt:
		return typed == nil
	case *WhileLetStmt:
		return typed == nil
	case *DeferStmt:
		return typed == nil
	case *SwitchStmt:
		return typed == nil
	case *MetaVarStmt:
		return typed == nil
	case *StaticIfStmt:
		return typed == nil
	case *StaticForStmt:
		return typed == nil
	case *StaticSwitchStmt:
		return typed == nil
	default:
		return false
	}
}

func isNilPatternNode(node Node) bool {
	switch typed := node.(type) {
	case *VariantPatternArg:
		return typed == nil
	case *Pattern:
		return typed == nil
	case *SwitchCase:
		return typed == nil
	default:
		return false
	}
}

func isNilPostfixExpr(node Node) bool {
	switch typed := node.(type) {
	case *FloatLit:
		return typed == nil
	case *ByteLit:
		return typed == nil
	case *LeadingDotExpr:
		return typed == nil
	case *DerefExpr:
		return typed == nil
	case *TryExpr:
		return typed == nil
	case *IndexExpr:
		return typed == nil
	case *SliceExpr:
		return typed == nil
	case *TypeInstExpr:
		return typed == nil
	default:
		return false
	}
}

func isNilStructuredExpr(node Node) bool {
	switch typed := node.(type) {
	case *ArrayLitExpr:
		return typed == nil
	case *CaptureItem:
		return typed == nil
	case *FuncLitExpr:
		return typed == nil
	case *SwitchExpr:
		return typed == nil
	case *TupleExpr:
		return typed == nil
	case *RangeExpr:
		return typed == nil
	default:
		return isNilMacroExpr(node)
	}
}

func isNilMacroExpr(node Node) bool {
	switch typed := node.(type) {
	case *MacroCallExpr:
		return typed == nil
	case *QuoteExpr:
		return typed == nil
	case *MetaVarExpr:
		return typed == nil
	case *IfExpr:
		return typed == nil
	case *LabeledBlockExpr:
		return typed == nil
	case *IsExpr:
		return typed == nil
	case *LoopExpr:
		return typed == nil
	default:
		return false
	}
}

func walkCompoundChildren(node Node, visit func(Node) bool) {
	if walkCompoundDeclChildren(node, visit) {
		return
	}

	if walkCompoundTypeOrStmtChildren(node, visit) {
		return
	}

	walkCompoundExprChildren(node, visit)
}

func walkCompoundDeclChildren(node Node, visit func(Node) bool) bool {
	if walkClauseChildren(node, visit) {
		return true
	}

	return walkItemDeclChildren(node, visit)
}

func walkClauseChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *Attribute:
		Walk(typed.Arg, visit)

		return true
	case *AssocTypeBinding:
		Walk(typed.Type, visit)

		return true
	case *TraitBound:
		Walk(typed.Named, visit)
		Walk(typed.Func, visit)

		return true
	case *WherePredicate:
		for _, bound := range typed.Bounds {
			Walk(bound, visit)
		}

		return true
	case *AssocTypeDecl:
		for _, attr := range typed.Attributes {
			Walk(attr, visit)
		}

		Walk(typed.Type, visit)

		return true
	default:
		return false
	}
}

func walkItemDeclChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *TraitDecl:
		walkTraitDecl(typed, visit)

		return true
	case *ImplementDecl:
		walkImplementDecl(typed, visit)

		return true
	case *StaticIfDecl:
		walkStaticIfDecl(typed, visit)

		return true
	case *StaticSwitchDecl:
		walkStaticSwitchDecl(typed, visit)

		return true
	case *StaticForDecl:
		walkStaticForDecl(typed, visit)

		return true
	case *MacroDecl:
		walkMacroDecl(typed, visit)

		return true
	case *MacroCallDecl:
		Walk(typed.Call, visit)

		return true
	default:
		return false
	}
}

func walkTraitDecl(decl *TraitDecl, visit func(Node) bool) {
	for _, attr := range decl.Attributes {
		Walk(attr, visit)
	}

	for _, tp := range decl.TypeParams {
		Walk(tp, visit)
	}

	for _, sup := range decl.SuperTraits {
		Walk(sup, visit)
	}

	for _, pred := range decl.Where {
		Walk(pred, visit)
	}

	for _, assoc := range decl.AssocTypes {
		Walk(assoc, visit)
	}

	for _, method := range decl.Methods {
		Walk(method, visit)
	}
}

func walkImplementDecl(decl *ImplementDecl, visit func(Node) bool) {
	for _, attr := range decl.Attributes {
		Walk(attr, visit)
	}

	for _, tp := range decl.TypeParams {
		Walk(tp, visit)
	}

	Walk(decl.Trait, visit)
	Walk(decl.Target, visit)

	for _, pred := range decl.Where {
		Walk(pred, visit)
	}

	for _, assoc := range decl.AssocTypes {
		Walk(assoc, visit)
	}

	for _, method := range decl.Methods {
		Walk(method, visit)
	}
}

func walkStaticIfDecl(decl *StaticIfDecl, visit func(Node) bool) {
	Walk(decl.Cond, visit)

	for _, item := range decl.Then {
		Walk(item, visit)
	}

	Walk(decl.ElseIf, visit)

	for _, item := range decl.Else {
		Walk(item, visit)
	}
}

func walkStaticSwitchDecl(decl *StaticSwitchDecl, visit func(Node) bool) {
	Walk(decl.Target, visit)

	for _, arm := range decl.Cases {
		for _, pat := range arm.Patterns {
			Walk(pat, visit)
		}

		for _, item := range arm.Decls {
			Walk(item, visit)
		}
	}
}

func walkStaticForDecl(decl *StaticForDecl, visit func(Node) bool) {
	Walk(decl.Iter, visit)

	for _, item := range decl.Body {
		Walk(item, visit)
	}
}

func walkMacroDecl(decl *MacroDecl, visit func(Node) bool) {
	for _, tp := range decl.TypeParams {
		Walk(tp, visit)
	}

	for _, param := range decl.Params {
		Walk(param.ValueType, visit)
	}

	Walk(decl.ReturnType, visit)
	Walk(decl.Body, visit)
}

func walkCompoundTypeOrStmtChildren(node Node, visit func(Node) bool) bool {
	if walkCompoundTypeChildren(node, visit) {
		return true
	}

	return walkControlAndPatternChildren(node, visit)
}

func walkCompoundTypeChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *EnumType:
		walkEnumType(typed, visit)

		return true
	case *EnumVariant:
		walkEnumVariant(typed, visit)

		return true
	case *ArrayType:
		Walk(typed.Len, visit)
		Walk(typed.Elem, visit)

		return true
	case *PointerType:
		Walk(typed.Elem, visit)

		return true
	case *DynTraitType:
		Walk(typed.Trait, visit)

		return true
	case *ConstArgType:
		Walk(typed.Expr, visit)

		return true
	case *FuncType:
		walkFuncType(typed, visit)

		return true
	default:
		return walkCompoundTypeExtra(node, visit)
	}
}

func walkCompoundTypeExtra(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *TupleType:
		walkTupleType(typed, visit)

		return true
	case *CapturingType:
		Walk(typed.Inner, visit)

		return true
	default:
		return false
	}
}

func walkTupleType(tupleType *TupleType, visit func(Node) bool) {
	for _, elem := range tupleType.Elems {
		Walk(elem, visit)
	}
}

func walkEnumType(enumType *EnumType, visit func(Node) bool) {
	for _, variant := range enumType.Variants {
		Walk(variant, visit)
	}
}

func walkEnumVariant(variant *EnumVariant, visit func(Node) bool) {
	for _, field := range variant.Fields {
		Walk(field, visit)
	}
}

func walkFuncType(funcType *FuncType, visit func(Node) bool) {
	for _, param := range funcType.Params {
		Walk(param, visit)
	}

	Walk(funcType.ReturnType, visit)
}

func walkControlAndPatternChildren(node Node, visit func(Node) bool) bool {
	if walkStaticControlChildren(node, visit) {
		return true
	}

	switch typed := node.(type) {
	case *ForInStmt:
		Walk(typed.Iter, visit)
		Walk(typed.Body, visit)

		return true
	case *WhileLetStmt:
		Walk(typed.Pattern, visit)
		Walk(typed.Target, visit)
		Walk(typed.Body, visit)

		return true
	case *DeferStmt:
		Walk(typed.Body, visit)

		return true
	case *SwitchStmt:
		walkSwitchStmt(typed, visit)

		return true
	case *SwitchCase:
		walkSwitchCase(typed, visit)

		return true
	case *Pattern:
		walkPattern(typed, visit)

		return true
	case *VariantPatternArg:
		Walk(typed.Pattern, visit)

		return true
	default:
		return false
	}
}

func walkStaticControlChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *StaticIfStmt:
		Walk(typed.Cond, visit)
		Walk(typed.Then, visit)
		Walk(typed.ElseIf, visit)
		Walk(typed.Else, visit)

		return true
	case *StaticForStmt:
		Walk(typed.Iter, visit)
		Walk(typed.Body, visit)

		return true
	case *StaticSwitchStmt:
		Walk(typed.Target, visit)

		for _, arm := range typed.Cases {
			Walk(arm, visit)
		}

		return true
	default:
		return false
	}
}

func walkSwitchStmt(stmt *SwitchStmt, visit func(Node) bool) {
	Walk(stmt.Target, visit)

	for _, arm := range stmt.Cases {
		Walk(arm, visit)
	}
}

func walkSwitchCase(arm *SwitchCase, visit func(Node) bool) {
	for _, pat := range arm.Patterns {
		Walk(pat, visit)
	}

	Walk(arm.Guard, visit)

	for _, stmt := range arm.Stmts {
		Walk(stmt, visit)
	}

	Walk(arm.Value, visit)
}

func walkPattern(pat *Pattern, visit func(Node) bool) {
	Walk(pat.Literal, visit)
	Walk(pat.RangeEnd, visit)

	for _, arg := range pat.VariantArgs {
		Walk(arg, visit)
	}

	for _, elem := range pat.SlicePrefix {
		Walk(elem, visit)
	}

	for _, elem := range pat.SliceSuffix {
		Walk(elem, visit)
	}

	for _, elem := range pat.TupleElems {
		Walk(elem, visit)
	}
}

func walkCompoundExprChildren(node Node, visit func(Node) bool) {
	if walkPostfixExprChildren(node, visit) {
		return
	}

	walkStructuredExprChildren(node, visit)
}

func walkPostfixExprChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *LeadingDotExpr:
		return true
	case *DerefExpr:
		Walk(typed.Target, visit)

		return true
	case *TryExpr:
		Walk(typed.Target, visit)

		return true
	case *IndexExpr:
		Walk(typed.Target, visit)
		Walk(typed.Index, visit)

		return true
	case *SliceExpr:
		Walk(typed.Target, visit)
		Walk(typed.Low, visit)
		Walk(typed.High, visit)

		return true
	case *TypeInstExpr:
		Walk(typed.Target, visit)

		for _, arg := range typed.TypeArgs {
			Walk(arg, visit)
		}

		return true
	default:
		return false
	}
}

func walkStructuredExprChildren(node Node, visit func(Node) bool) {
	if walkControlExprChildren(node, visit) {
		return
	}

	switch typed := node.(type) {
	case *ArrayLitExpr:
		Walk(typed.Type, visit)
		walkExprSlice(typed.Elems, visit)
	case *FuncLitExpr:
		walkFuncLitExpr(typed, visit)
	case *MacroCallExpr:
		walkMacroCallExpr(typed, visit)
	case *QuoteExpr:
		walkQuoteExpr(typed, visit)
	case *TupleExpr:
		walkExprSlice(typed.Elems, visit)
	case *RangeExpr:
		Walk(typed.Start, visit)
		Walk(typed.End, visit)
	}
}

func walkControlExprChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *SwitchExpr:
		walkSwitchExpr(typed, visit)
	case *IfExpr:
		Walk(typed.Pattern, visit)
		Walk(typed.Cond, visit)
		Walk(typed.Then, visit)
		Walk(typed.Else, visit)
	case *LabeledBlockExpr:
		Walk(typed.Body, visit)
		Walk(typed.TailExpr, visit)
	case *IsExpr:
		Walk(typed.Target, visit)
		Walk(typed.Pattern, visit)
		Walk(typed.Guard, visit)
	case *LoopExpr:
		Walk(typed.Loop, visit)
	default:
		return false
	}

	return true
}

func walkExprSlice(exprs []Expr, visit func(Node) bool) {
	for _, elem := range exprs {
		Walk(elem, visit)
	}
}

func walkSwitchExpr(expr *SwitchExpr, visit func(Node) bool) {
	Walk(expr.Target, visit)

	for _, arm := range expr.Cases {
		Walk(arm, visit)
	}
}

func walkFuncLitExpr(expr *FuncLitExpr, visit func(Node) bool) {
	for _, capItem := range expr.Captures {
		Walk(capItem, visit)
	}

	for _, param := range expr.Params {
		Walk(param, visit)
	}

	Walk(expr.ReturnType, visit)
	Walk(expr.Body, visit)
}

func walkMacroCallExpr(expr *MacroCallExpr, visit func(Node) bool) {
	Walk(expr.Callee, visit)

	for _, arg := range expr.Args {
		Walk(arg, visit)
	}

	Walk(expr.Body, visit)
}

func walkQuoteExpr(expr *QuoteExpr, visit func(Node) bool) {
	Walk(expr.Expr, visit)

	for _, stmt := range expr.Stmts {
		Walk(stmt, visit)
	}

	for _, decl := range expr.Decls {
		Walk(decl, visit)
	}
}
