package ast

import "github.com/temzunari/temzunari/internal/source"

// BlockStmt represents a brace-delimited block of statements (`{ ... }`).
type BlockStmt struct {
	Base

	Stmts []Stmt
}

func (*BlockStmt) stmtNode() {}

// ReturnStmt represents a return statement (`return;` or `return expr;`).
type ReturnStmt struct {
	Base

	Value Expr
}

func (*ReturnStmt) stmtNode() {}

// IfStmt represents an if statement with an optional else branch.
// When present, Else is a *BlockStmt, another *IfStmt (for `else if`), or *BadStmt on recovery.
type IfStmt struct {
	Base

	Pattern *Pattern
	Cond    Expr
	Then    *BlockStmt
	Else    Stmt
}

func (*IfStmt) stmtNode() {}

// ForStmt represents a for loop statement (`for { ... }`, `for (cond) { ... }`,
// or `for (init; cond; post) { ... }`).
type ForStmt struct {
	Base

	Label *Ident
	Init  Stmt
	Cond  Expr
	Post  Stmt
	Body  *BlockStmt
}

func (*ForStmt) stmtNode() {}

// BreakStmt represents a `break;` or `break label;` statement inside a loop.
type BreakStmt struct {
	Base

	Label         *Ident
	ExplicitLabel bool
	Value         Expr
}

func (*BreakStmt) stmtNode() {}

// ContinueStmt represents a `continue;` or `continue label;` statement inside a loop.
type ContinueStmt struct {
	Base

	Label *Ident
}

func (*ContinueStmt) stmtNode() {}

// AssignStmt represents a plain or compound assignment statement (`sum += n;`).
type AssignStmt struct {
	Base

	Target Expr
	Op     AssignOp
	OpSpan source.Span
	Value  Expr
}

func (*AssignStmt) stmtNode() {}

// IncDecStmt represents an increment or decrement statement (`n++` or `n--`).
type IncDecStmt struct {
	Base

	Target Expr
	Op     IncDecOp
	OpSpan source.Span
}

func (*IncDecStmt) stmtNode() {}

// ExprStmt represents an expression evaluated as a statement.
type ExprStmt struct {
	Base

	Expr Expr
}

func (*ExprStmt) stmtNode() {}

// BadStmt is a placeholder AST node representing a malformed statement.
type BadStmt struct {
	Base
}

func (*BadStmt) stmtNode() {}
