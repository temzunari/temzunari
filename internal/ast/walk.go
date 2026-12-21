package ast

// Walk performs a pre-order depth-first traversal starting at node.
// Returning false from visit skips descending into that node's children.
// Nil nodes and typed-nil node pointers are ignored.
func Walk(node Node, visit func(Node) bool) {
	if node == nil || visit == nil || isNilNode(node) {
		return
	}

	if !visit(node) {
		return
	}

	walkChildren(node, visit)
}

func isNilNode(node Node) bool {
	return isNilDecl(node) || isNilTypeOrControlStmt(node) || isNilSimpleStmtOrExpr(node) || isNilCompoundNode(node)
}

func isNilDecl(node Node) bool {
	if isNilTopLevelDecl(node) {
		return true
	}

	return isNilDeclMember(node)
}

func isNilTopLevelDecl(node Node) bool {
	switch typed := node.(type) {
	case *File:
		return typed == nil
	case *ImportDecl:
		return typed == nil
	case *FunctionDecl:
		return typed == nil
	case *TypeDecl:
		return typed == nil
	case *VarDecl:
		return typed == nil
	case *ConstDecl:
		return typed == nil
	case *BadDecl:
		return typed == nil
	default:
		return false
	}
}

func isNilDeclMember(node Node) bool {
	switch typed := node.(type) {
	case *TypeParam:
		return typed == nil
	case *Param:
		return typed == nil
	case *FieldDecl:
		return typed == nil
	case *ImportAsmDecl:
		return typed == nil
	case *AsmItem:
		return typed == nil
	default:
		return false
	}
}

func isNilTypeOrControlStmt(node Node) bool {
	if isNilType(node) {
		return true
	}

	return isNilControlStmt(node)
}

func isNilType(node Node) bool {
	switch typed := node.(type) {
	case *NamedType:
		return typed == nil
	case *SliceType:
		return typed == nil
	case *StructType:
		return typed == nil
	case *BadType:
		return typed == nil
	default:
		return false
	}
}

func isNilControlStmt(node Node) bool {
	switch typed := node.(type) {
	case *BlockStmt:
		return typed == nil
	case *ReturnStmt:
		return typed == nil
	case *IfStmt:
		return typed == nil
	case *ForStmt:
		return typed == nil
	case *BreakStmt:
		return typed == nil
	case *ContinueStmt:
		return typed == nil
	default:
		return false
	}
}

func isNilSimpleStmtOrExpr(node Node) bool {
	if isNilSimpleStmt(node) {
		return true
	}

	if isNilCompoundExpr(node) {
		return true
	}

	return isNilLeafExpr(node)
}

func isNilSimpleStmt(node Node) bool {
	switch typed := node.(type) {
	case *AssignStmt:
		return typed == nil
	case *IncDecStmt:
		return typed == nil
	case *ExprStmt:
		return typed == nil
	case *BadStmt:
		return typed == nil
	default:
		return false
	}
}

func isNilCompoundExpr(node Node) bool {
	switch typed := node.(type) {
	case *CallExpr:
		return typed == nil
	case *CallArg:
		return typed == nil
	case *SelectorExpr:
		return typed == nil
	case *BinaryExpr:
		return typed == nil
	case *UnaryExpr:
		return typed == nil
	case *ParenExpr:
		return typed == nil
	default:
		return false
	}
}

func isNilLeafExpr(node Node) bool {
	switch typed := node.(type) {
	case *IdentExpr:
		return typed == nil
	case *IntLit:
		return typed == nil
	case *StringLit:
		return typed == nil
	case *BoolLit:
		return typed == nil
	case *BadExpr:
		return typed == nil
	default:
		return false
	}
}

func walkChildren(node Node, visit func(Node) bool) {
	if walkDeclChildren(node, visit) {
		return
	}

	if walkTypeChildren(node, visit) {
		return
	}

	if walkStmtChildren(node, visit) {
		return
	}

	if walkExprChildren(node, visit) {
		return
	}

	walkCompoundChildren(node, visit)
}

func walkDeclChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *File:
		walkFileDecls(typed, visit)

		return true
	case *ImportAsmDecl:
		walkImportAsmDecl(typed, visit)

		return true
	case *AsmItem:
		walkAsmItem(typed, visit)

		return true
	case *FunctionDecl:
		walkFunctionDecl(typed, visit)

		return true
	case *TypeDecl:
		walkTypeDecl(typed, visit)

		return true
	case *TypeParam:
		Walk(typed.Default, visit)

		return true
	case *Param:
		Walk(typed.Type, visit)

		return true
	case *FieldDecl:
		Walk(typed.Type, visit)

		return true
	default:
		return walkBindingDeclChildren(node, visit)
	}
}

func walkImportAsmDecl(decl *ImportAsmDecl, visit func(Node) bool) {
	for _, item := range decl.Items {
		Walk(item, visit)
	}
}

func walkAsmItem(item *AsmItem, visit func(Node) bool) {
	for _, param := range item.Params {
		Walk(param, visit)
	}

	Walk(item.ReturnType, visit)
	Walk(item.Type, visit)
}

func walkBindingDeclChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *VarDecl:
		Walk(typed.BindingPattern, visit)
		Walk(typed.Type, visit)
		Walk(typed.Init, visit)

		return true
	case *ConstDecl:
		Walk(typed.BindingPattern, visit)
		Walk(typed.Type, visit)
		Walk(typed.Init, visit)

		return true
	default:
		return false
	}
}

func walkFileDecls(file *File, visit func(Node) bool) {
	for _, decl := range file.Decls {
		Walk(decl, visit)
	}
}

func walkFunctionDecl(decl *FunctionDecl, visit func(Node) bool) {
	for _, typeParam := range decl.TypeParams {
		Walk(typeParam, visit)
	}

	for _, param := range decl.Params {
		Walk(param, visit)
	}

	Walk(decl.ReturnType, visit)

	if decl.Body != nil {
		Walk(decl.Body, visit)
	}
}

func walkTypeDecl(decl *TypeDecl, visit func(Node) bool) {
	for _, typeParam := range decl.TypeParams {
		Walk(typeParam, visit)
	}

	Walk(decl.Body, visit)
}

func walkTypeChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *NamedType:
		for _, typeArg := range typed.TypeArgs {
			Walk(typeArg, visit)
		}

		return true
	case *SliceType:
		Walk(typed.Elem, visit)

		return true
	case *StructType:
		for _, field := range typed.Fields {
			Walk(field, visit)
		}

		return true
	default:
		return false
	}
}

func walkStmtChildren(node Node, visit func(Node) bool) bool {
	if walkControlStmtChildren(node, visit) {
		return true
	}

	return walkSimpleStmtChildren(node, visit)
}

func walkControlStmtChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *BlockStmt:
		for _, stmt := range typed.Stmts {
			Walk(stmt, visit)
		}

		return true
	case *ReturnStmt:
		Walk(typed.Value, visit)

		return true
	case *IfStmt:
		walkIfStmt(typed, visit)

		return true
	case *ForStmt:
		walkForStmt(typed, visit)

		return true
	case *BreakStmt:
		Walk(typed.Value, visit)

		return true
	default:
		return false
	}
}

func walkIfStmt(stmt *IfStmt, visit func(Node) bool) {
	Walk(stmt.Pattern, visit)
	Walk(stmt.Cond, visit)

	if stmt.Then != nil {
		Walk(stmt.Then, visit)
	}

	Walk(stmt.Else, visit)
}

func walkForStmt(stmt *ForStmt, visit func(Node) bool) {
	Walk(stmt.Init, visit)
	Walk(stmt.Cond, visit)
	Walk(stmt.Post, visit)

	if stmt.Body != nil {
		Walk(stmt.Body, visit)
	}
}

func walkSimpleStmtChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *AssignStmt:
		Walk(typed.Target, visit)
		Walk(typed.Value, visit)

		return true
	case *IncDecStmt:
		Walk(typed.Target, visit)

		return true
	case *ExprStmt:
		Walk(typed.Expr, visit)

		return true
	default:
		return false
	}
}

func walkExprChildren(node Node, visit func(Node) bool) bool {
	switch typed := node.(type) {
	case *CallExpr:
		walkCallExpr(typed, visit)

		return true
	case *CallArg:
		Walk(typed.Value, visit)

		return true
	case *SelectorExpr:
		Walk(typed.BaseExpr, visit)

		return true
	case *BinaryExpr:
		Walk(typed.Left, visit)
		Walk(typed.Right, visit)

		return true
	case *UnaryExpr:
		Walk(typed.Operand, visit)

		return true
	case *ParenExpr:
		Walk(typed.Expr, visit)

		return true
	default:
		return false
	}
}

func walkCallExpr(expr *CallExpr, visit func(Node) bool) {
	Walk(expr.Callee, visit)

	for _, typeArg := range expr.TypeArgs {
		Walk(typeArg, visit)
	}

	for _, arg := range expr.Args {
		Walk(arg, visit)
	}
}
