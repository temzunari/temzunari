package cst

import (
	"slices"

	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

// Block is a typed CST wrapper over a NodeBlock node.
type Block struct {
	syntax *Node
}

// AsBlock casts node to Block when its kind is NodeBlock.
func AsBlock(node *Node) (Block, bool) {
	if node == nil || node.kind != NodeBlock {
		return Block{syntax: nil}, false
	}

	return Block{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (block Block) Syntax() *Node { return block.syntax }

// Span returns the full source.Span of the block.
func (block Block) Span() source.Span { return block.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the block.
func (block Block) TrimmedSpan() source.Span { return block.syntax.TrimmedSpan() }

// LBraceToken returns the opening `{` token.
func (block Block) LBraceToken() (*Token, bool) {
	return block.syntax.FirstToken(lexer.TokenLBrace)
}

// RBraceToken returns the closing `}` token.
func (block Block) RBraceToken() (*Token, bool) {
	return block.syntax.FirstToken(lexer.TokenRBrace)
}

// Statements returns all direct statement child nodes inside the block in source order.
func (block Block) Statements() []*Node {
	if block.syntax == nil {
		return nil
	}

	var stmts []*Node

	for _, child := range block.syntax.children {
		if child.node != nil && child.node.kind.IsStmt() {
			stmts = append(stmts, child.node)
		}
	}

	return stmts
}

// VarDecl is a typed CST wrapper over a NodeVarDecl node (`var name: Type = expr;`).
type VarDecl struct {
	syntax *Node
}

// AsVarDecl casts node to VarDecl when its kind is NodeVarDecl.
func AsVarDecl(node *Node) (VarDecl, bool) {
	if node == nil || node.kind != NodeVarDecl {
		return VarDecl{syntax: nil}, false
	}

	return VarDecl{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (decl VarDecl) Syntax() *Node { return decl.syntax }

// Span returns the full source.Span of the variable declaration.
func (decl VarDecl) Span() source.Span { return decl.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the variable declaration.
func (decl VarDecl) TrimmedSpan() source.Span { return decl.syntax.TrimmedSpan() }

// PublicToken returns the optional `public` modifier token.
func (decl VarDecl) PublicToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordPublic)
}

// VarToken returns the `var` keyword token.
func (decl VarDecl) VarToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordVar)
}

// Name returns the variable name identifier token.
func (decl VarDecl) Name() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenIdent)
}

// Type returns the optional explicit type syntax node.
func (decl VarDecl) Type() (*Node, bool) {
	return firstTypeChild(decl.syntax)
}

// EqualToken returns the `=` token.
func (decl VarDecl) EqualToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenEqual)
}

// Value returns the initializer expression node.
func (decl VarDecl) Value() (*Node, bool) {
	return firstExprChild(decl.syntax)
}

// SemicolonToken returns the terminating `;` token.
func (decl VarDecl) SemicolonToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenSemicolon)
}

// ConstDecl is a typed CST wrapper over a NodeConstDecl node (`const name: Type = expr;`).
type ConstDecl struct {
	syntax *Node
}

// AsConstDecl casts node to ConstDecl when its kind is NodeConstDecl.
func AsConstDecl(node *Node) (ConstDecl, bool) {
	if node == nil || node.kind != NodeConstDecl {
		return ConstDecl{syntax: nil}, false
	}

	return ConstDecl{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (decl ConstDecl) Syntax() *Node { return decl.syntax }

// Span returns the full source.Span of the constant declaration.
func (decl ConstDecl) Span() source.Span { return decl.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the constant declaration.
func (decl ConstDecl) TrimmedSpan() source.Span { return decl.syntax.TrimmedSpan() }

// PublicToken returns the optional `public` modifier token.
func (decl ConstDecl) PublicToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordPublic)
}

// ConstToken returns the `const` keyword token.
func (decl ConstDecl) ConstToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordConst)
}

// Name returns the constant name identifier token.
func (decl ConstDecl) Name() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenIdent)
}

// Type returns the optional explicit type syntax node.
func (decl ConstDecl) Type() (*Node, bool) {
	return firstTypeChild(decl.syntax)
}

// EqualToken returns the `=` token.
func (decl ConstDecl) EqualToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenEqual)
}

// Value returns the initializer expression node.
func (decl ConstDecl) Value() (*Node, bool) {
	return firstExprChild(decl.syntax)
}

// SemicolonToken returns the terminating `;` token.
func (decl ConstDecl) SemicolonToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenSemicolon)
}

// ReturnStmt is a typed CST wrapper over a NodeReturnStmt node.
type ReturnStmt struct {
	syntax *Node
}

// AsReturnStmt casts node to ReturnStmt when its kind is NodeReturnStmt.
func AsReturnStmt(node *Node) (ReturnStmt, bool) {
	if node == nil || node.kind != NodeReturnStmt {
		return ReturnStmt{syntax: nil}, false
	}

	return ReturnStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt ReturnStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the return statement.
func (stmt ReturnStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the return statement.
func (stmt ReturnStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// ReturnToken returns the `return` keyword token.
func (stmt ReturnStmt) ReturnToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenKeywordReturn)
}

// Value returns the optional returned expression node.
func (stmt ReturnStmt) Value() (*Node, bool) {
	return firstExprChild(stmt.syntax)
}

// SemicolonToken returns the terminating `;` token.
func (stmt ReturnStmt) SemicolonToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenSemicolon)
}

// IfStmt is a typed CST wrapper over a NodeIfStmt node.
type IfStmt struct {
	syntax *Node
}

// AsIfStmt casts node to IfStmt when its kind is NodeIfStmt.
func AsIfStmt(node *Node) (IfStmt, bool) {
	if node == nil || node.kind != NodeIfStmt {
		return IfStmt{syntax: nil}, false
	}

	return IfStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt IfStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the if statement.
func (stmt IfStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the if statement.
func (stmt IfStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// IfToken returns the `if` keyword token.
func (stmt IfStmt) IfToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenKeywordIf)
}

// Condition returns the condition expression node.
func (stmt IfStmt) Condition() (*Node, bool) {
	return firstExprChild(stmt.syntax)
}

// ThenBranch returns the consequent block.
func (stmt IfStmt) ThenBranch() (Block, bool) {
	child, ok := stmt.syntax.FirstChildNode(NodeBlock)
	if !ok {
		return Block{syntax: nil}, false
	}

	return Block{syntax: child}, true
}

// ElseClause returns the optional trailing else clause.
func (stmt IfStmt) ElseClause() (ElseClause, bool) {
	child, ok := stmt.syntax.FirstChildNode(NodeElseClause)
	if !ok {
		return ElseClause{syntax: nil}, false
	}

	return ElseClause{syntax: child}, true
}

// ElseClause is a typed CST wrapper over a NodeElseClause node.
type ElseClause struct {
	syntax *Node
}

// AsElseClause casts node to ElseClause when its kind is NodeElseClause.
func AsElseClause(node *Node) (ElseClause, bool) {
	if node == nil || node.kind != NodeElseClause {
		return ElseClause{syntax: nil}, false
	}

	return ElseClause{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (clause ElseClause) Syntax() *Node { return clause.syntax }

// Span returns the full source.Span of the else clause.
func (clause ElseClause) Span() source.Span { return clause.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the else clause.
func (clause ElseClause) TrimmedSpan() source.Span { return clause.syntax.TrimmedSpan() }

// ElseToken returns the `else` keyword token.
func (clause ElseClause) ElseToken() (*Token, bool) {
	return clause.syntax.FirstToken(lexer.TokenKeywordElse)
}

// Block returns the else body when it is a block (`else { ... }`).
func (clause ElseClause) Block() (Block, bool) {
	child, ok := clause.syntax.FirstChildNode(NodeBlock)
	if !ok {
		return Block{syntax: nil}, false
	}

	return Block{syntax: child}, true
}

// ElseIf returns the chained if statement when present (`else if (...) { ... }`).
func (clause ElseClause) ElseIf() (IfStmt, bool) {
	child, ok := clause.syntax.FirstChildNode(NodeIfStmt)
	if !ok {
		return IfStmt{syntax: nil}, false
	}

	return IfStmt{syntax: child}, true
}

// Body returns either the Block or chained IfStmt node inside the else clause.
func (clause ElseClause) Body() (*Node, bool) {
	if block, ok := clause.syntax.FirstChildNode(NodeBlock); ok {
		return block, true
	}

	return clause.syntax.FirstChildNode(NodeIfStmt)
}

// ForStmt is a typed CST wrapper over a NodeForStmt node.
type ForStmt struct {
	syntax *Node
}

// AsForStmt casts node to ForStmt when its kind is NodeForStmt.
func AsForStmt(node *Node) (ForStmt, bool) {
	if node == nil || node.kind != NodeForStmt {
		return ForStmt{syntax: nil}, false
	}

	return ForStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt ForStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the for statement.
func (stmt ForStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the for statement.
func (stmt ForStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// ForToken returns the `for` keyword token.
func (stmt ForStmt) ForToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenKeywordFor)
}

// Init returns the optional initializer clause.
func (stmt ForStmt) Init() (ForInit, bool) {
	child, ok := stmt.syntax.FirstChildNode(NodeForInit)
	if !ok {
		return ForInit{syntax: nil}, false
	}

	return ForInit{syntax: child}, true
}

// Cond returns the optional loop condition clause.
func (stmt ForStmt) Cond() (ForCond, bool) {
	child, ok := stmt.syntax.FirstChildNode(NodeForCond)
	if !ok {
		return ForCond{syntax: nil}, false
	}

	return ForCond{syntax: child}, true
}

// Post returns the optional post-iteration clause.
func (stmt ForStmt) Post() (ForPost, bool) {
	child, ok := stmt.syntax.FirstChildNode(NodeForPost)
	if !ok {
		return ForPost{syntax: nil}, false
	}

	return ForPost{syntax: child}, true
}

// Body returns the loop body block.
func (stmt ForStmt) Body() (Block, bool) {
	child, ok := stmt.syntax.FirstChildNode(NodeBlock)
	if !ok {
		return Block{syntax: nil}, false
	}

	return Block{syntax: child}, true
}

// ForInit is a typed CST wrapper over a NodeForInit clause.
type ForInit struct {
	syntax *Node
}

// AsForInit casts node to ForInit when its kind is NodeForInit.
func AsForInit(node *Node) (ForInit, bool) {
	if node == nil || node.kind != NodeForInit {
		return ForInit{syntax: nil}, false
	}

	return ForInit{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (clause ForInit) Syntax() *Node { return clause.syntax }

// Span returns the full source.Span of the for-init clause.
func (clause ForInit) Span() source.Span { return clause.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the for-init clause.
func (clause ForInit) TrimmedSpan() source.Span { return clause.syntax.TrimmedSpan() }

// Stmt returns the initializer statement node.
func (clause ForInit) Stmt() (*Node, bool) {
	return firstStmtChild(clause.syntax)
}

// ForCond is a typed CST wrapper over a NodeForCond clause.
type ForCond struct {
	syntax *Node
}

// AsForCond casts node to ForCond when its kind is NodeForCond.
func AsForCond(node *Node) (ForCond, bool) {
	if node == nil || node.kind != NodeForCond {
		return ForCond{syntax: nil}, false
	}

	return ForCond{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (clause ForCond) Syntax() *Node { return clause.syntax }

// Span returns the full source.Span of the for-cond clause.
func (clause ForCond) Span() source.Span { return clause.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the for-cond clause.
func (clause ForCond) TrimmedSpan() source.Span { return clause.syntax.TrimmedSpan() }

// Expr returns the loop condition expression node.
func (clause ForCond) Expr() (*Node, bool) {
	return firstExprChild(clause.syntax)
}

// ForPost is a typed CST wrapper over a NodeForPost clause.
type ForPost struct {
	syntax *Node
}

// AsForPost casts node to ForPost when its kind is NodeForPost.
func AsForPost(node *Node) (ForPost, bool) {
	if node == nil || node.kind != NodeForPost {
		return ForPost{syntax: nil}, false
	}

	return ForPost{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (clause ForPost) Syntax() *Node { return clause.syntax }

// Span returns the full source.Span of the for-post clause.
func (clause ForPost) Span() source.Span { return clause.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the for-post clause.
func (clause ForPost) TrimmedSpan() source.Span { return clause.syntax.TrimmedSpan() }

// Stmt returns the post-iteration statement node.
func (clause ForPost) Stmt() (*Node, bool) {
	return firstStmtChild(clause.syntax)
}

// BreakStmt is a typed CST wrapper over a NodeBreakStmt node.
type BreakStmt struct {
	syntax *Node
}

// AsBreakStmt casts node to BreakStmt when its kind is NodeBreakStmt.
func AsBreakStmt(node *Node) (BreakStmt, bool) {
	if node == nil || node.kind != NodeBreakStmt {
		return BreakStmt{syntax: nil}, false
	}

	return BreakStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt BreakStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the break statement.
func (stmt BreakStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the break statement.
func (stmt BreakStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// BreakToken returns the `break` keyword token.
func (stmt BreakStmt) BreakToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenKeywordBreak)
}

// SemicolonToken returns the terminating `;` token.
func (stmt BreakStmt) SemicolonToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenSemicolon)
}

// ContinueStmt is a typed CST wrapper over a NodeContinueStmt node.
type ContinueStmt struct {
	syntax *Node
}

// AsContinueStmt casts node to ContinueStmt when its kind is NodeContinueStmt.
func AsContinueStmt(node *Node) (ContinueStmt, bool) {
	if node == nil || node.kind != NodeContinueStmt {
		return ContinueStmt{syntax: nil}, false
	}

	return ContinueStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt ContinueStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the continue statement.
func (stmt ContinueStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the continue statement.
func (stmt ContinueStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// ContinueToken returns the `continue` keyword token.
func (stmt ContinueStmt) ContinueToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenKeywordContinue)
}

// SemicolonToken returns the terminating `;` token.
func (stmt ContinueStmt) SemicolonToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenSemicolon)
}

// AssignStmt is a typed CST wrapper over a NodeAssignStmt node (`target op= value;`).
type AssignStmt struct {
	syntax *Node
}

// AsAssignStmt casts node to AssignStmt when its kind is NodeAssignStmt.
func AsAssignStmt(node *Node) (AssignStmt, bool) {
	if node == nil || node.kind != NodeAssignStmt {
		return AssignStmt{syntax: nil}, false
	}

	return AssignStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt AssignStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the assignment statement.
func (stmt AssignStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the assignment statement.
func (stmt AssignStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// Target returns the left-hand side expression node before the assignment operator.
func (stmt AssignStmt) Target() (*Node, bool) {
	if stmt.syntax == nil {
		return nil, false
	}

	for _, child := range stmt.syntax.children {
		if child.token != nil && isAssignOp(child.token.raw.Kind) {
			return nil, false
		}

		if child.node != nil && child.node.kind.IsExpr() {
			return child.node, true
		}
	}

	return nil, false
}

// Operator returns the assignment or compound-assignment operator token.
func (stmt AssignStmt) Operator() (*Token, bool) {
	if stmt.syntax == nil {
		return nil, false
	}

	for _, child := range stmt.syntax.children {
		if child.token != nil && isAssignOp(child.token.raw.Kind) {
			return child.token, true
		}
	}

	return nil, false
}

// Value returns the right-hand side expression node after the assignment operator.
func (stmt AssignStmt) Value() (*Node, bool) {
	if stmt.syntax == nil {
		return nil, false
	}

	seenOp := false

	for _, child := range stmt.syntax.children {
		if child.token != nil && isAssignOp(child.token.raw.Kind) {
			seenOp = true

			continue
		}

		if seenOp && child.node != nil && child.node.kind.IsExpr() {
			return child.node, true
		}
	}

	return nil, false
}

// SemicolonToken returns the optional terminating `;` token.
func (stmt AssignStmt) SemicolonToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenSemicolon)
}

// IncDecStmt is a typed CST wrapper over a NodeIncDecStmt node (`n++` or `n--`).
type IncDecStmt struct {
	syntax *Node
}

// AsIncDecStmt casts node to IncDecStmt when its kind is NodeIncDecStmt.
func AsIncDecStmt(node *Node) (IncDecStmt, bool) {
	if node == nil || node.kind != NodeIncDecStmt {
		return IncDecStmt{syntax: nil}, false
	}

	return IncDecStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt IncDecStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the increment/decrement statement.
func (stmt IncDecStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the increment/decrement statement.
func (stmt IncDecStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// Target returns the operand expression node being incremented or decremented.
func (stmt IncDecStmt) Target() (*Node, bool) {
	return firstExprChild(stmt.syntax)
}

// Operator returns the `++` or `--` operator token.
func (stmt IncDecStmt) Operator() (*Token, bool) {
	if tok, ok := stmt.syntax.FirstToken(lexer.TokenPlusPlus); ok {
		return tok, true
	}

	return stmt.syntax.FirstToken(lexer.TokenMinusMinus)
}

// SemicolonToken returns the optional terminating `;` token.
func (stmt IncDecStmt) SemicolonToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenSemicolon)
}

// ExprStmt is a typed CST wrapper over a NodeExprStmt node.
type ExprStmt struct {
	syntax *Node
}

// AsExprStmt casts node to ExprStmt when its kind is NodeExprStmt.
func AsExprStmt(node *Node) (ExprStmt, bool) {
	if node == nil || node.kind != NodeExprStmt {
		return ExprStmt{syntax: nil}, false
	}

	return ExprStmt{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (stmt ExprStmt) Syntax() *Node { return stmt.syntax }

// Span returns the full source.Span of the expression statement.
func (stmt ExprStmt) Span() source.Span { return stmt.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the expression statement.
func (stmt ExprStmt) TrimmedSpan() source.Span { return stmt.syntax.TrimmedSpan() }

// Expr returns the evaluated expression node.
func (stmt ExprStmt) Expr() (*Node, bool) {
	return firstExprChild(stmt.syntax)
}

// SemicolonToken returns the optional terminating `;` token.
func (stmt ExprStmt) SemicolonToken() (*Token, bool) {
	return stmt.syntax.FirstToken(lexer.TokenSemicolon)
}

func isAssignOp(kind lexer.TokenKind) bool {
	assignOps := [...]lexer.TokenKind{
		lexer.TokenEqual,
		lexer.TokenPlusEqual,
		lexer.TokenMinusEqual,
		lexer.TokenStarEqual,
		lexer.TokenSlashEqual,
		lexer.TokenPercentEqual,
		lexer.TokenLessLessEqual,
		lexer.TokenGreaterGreaterEqual,
		lexer.TokenAmpEqual,
		lexer.TokenPipeEqual,
		lexer.TokenCaretEqual,
	}

	return slices.Contains(assignOps[:], kind)
}
