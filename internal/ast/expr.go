package ast

import "github.com/temzunari/temzunari/internal/source"

// CallExpr represents a function or constructor call (`callee<T>(label: expr, ...)`).
type CallExpr struct {
	Base

	Callee   Expr
	TypeArgs []TypeExpr
	Args     []*CallArg
}

func (*CallExpr) exprNode() {}

// CallArg represents a single argument inside a CallExpr.
// Label is nil only for syntax-recovered positional arguments (already diagnosed by the parser).
type CallArg struct {
	Base

	Label *Ident
	Value Expr
}

// SelectorExpr represents member or module item selection (`base.member`).
type SelectorExpr struct {
	Base

	BaseExpr Expr
	Member   Ident
}

func (*SelectorExpr) exprNode() {}

// BinaryExpr represents an infix binary operator expression (`left op right`).
type BinaryExpr struct {
	Base

	Left   Expr
	Op     BinaryOp
	OpSpan source.Span
	Right  Expr
}

func (*BinaryExpr) exprNode() {}

// UnaryExpr represents a prefix unary operator expression (`op operand`).
type UnaryExpr struct {
	Base

	Op      UnaryOp
	OpSpan  source.Span
	Operand Expr
}

func (*UnaryExpr) exprNode() {}

// ParenExpr represents an explicitly parenthesized expression (`(expr)`).
type ParenExpr struct {
	Base

	Expr Expr
}

func (*ParenExpr) exprNode() {}

// IdentExpr represents an identifier reference expression.
type IdentExpr struct {
	Base

	Name string
}

func (*IdentExpr) exprNode() {}

// IntLit represents a validated integer literal with its parsed unsigned magnitude,
// numeric radix (2, 8, 10, or 16), and mandatory explicit IntSuffix.
type IntLit struct {
	Base

	Raw    string
	Value  uint64
	Radix  int
	Suffix IntSuffix
}

func (*IntLit) exprNode() {}

// StringLit represents a validated string literal decoded into raw bytes (`[]const Byte`).
type StringLit struct {
	Base

	Raw   string
	Value []byte
}

func (*StringLit) exprNode() {}

// BoolLit represents a boolean literal (`true` or `false`).
type BoolLit struct {
	Base

	Value bool
}

func (*BoolLit) exprNode() {}

// BadExpr is a placeholder AST node representing a missing, malformed, or invalid expression.
type BadExpr struct {
	Base
}

func (*BadExpr) exprNode() {}
