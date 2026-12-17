package cst

import (
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

// CallExpr is a typed CST wrapper over a NodeCallExpr node (`callee<T>(args...)`).
type CallExpr struct {
	syntax *Node
}

// AsCallExpr casts node to CallExpr when its kind is NodeCallExpr.
func AsCallExpr(node *Node) (CallExpr, bool) {
	if node == nil || node.kind != NodeCallExpr {
		return CallExpr{syntax: nil}, false
	}

	return CallExpr{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (expr CallExpr) Syntax() *Node { return expr.syntax }

// Span returns the full source.Span of the call expression.
func (expr CallExpr) Span() source.Span { return expr.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the call expression.
func (expr CallExpr) TrimmedSpan() source.Span { return expr.syntax.TrimmedSpan() }

// Callee returns the expression being invoked.
func (expr CallExpr) Callee() (*Node, bool) {
	return firstExprChild(expr.syntax)
}

// TypeArgs returns the optional explicit generic type argument list.
func (expr CallExpr) TypeArgs() (TypeArgList, bool) {
	child, ok := expr.syntax.FirstChildNode(NodeTypeArgList)
	if !ok {
		return TypeArgList{syntax: nil}, false
	}

	return TypeArgList{syntax: child}, true
}

// Args returns the parenthesized argument list.
func (expr CallExpr) Args() (ArgList, bool) {
	child, ok := expr.syntax.FirstChildNode(NodeArgList)
	if !ok {
		return ArgList{syntax: nil}, false
	}

	return ArgList{syntax: child}, true
}

// ArgList is a typed CST wrapper over a NodeArgList node.
type ArgList struct {
	syntax *Node
}

// AsArgList casts node to ArgList when its kind is NodeArgList.
func AsArgList(node *Node) (ArgList, bool) {
	if node == nil || node.kind != NodeArgList {
		return ArgList{syntax: nil}, false
	}

	return ArgList{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (list ArgList) Syntax() *Node { return list.syntax }

// Span returns the full source.Span of the argument list.
func (list ArgList) Span() source.Span { return list.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the argument list.
func (list ArgList) TrimmedSpan() source.Span { return list.syntax.TrimmedSpan() }

// LParenToken returns the opening `(` token.
func (list ArgList) LParenToken() (*Token, bool) {
	return list.syntax.FirstToken(lexer.TokenLParen)
}

// RParenToken returns the closing `)` token.
func (list ArgList) RParenToken() (*Token, bool) {
	return list.syntax.FirstToken(lexer.TokenRParen)
}

// Args returns all argument nodes in source order.
func (list ArgList) Args() []Arg {
	if list.syntax == nil {
		return nil
	}

	var args []Arg

	for _, child := range list.syntax.children {
		if arg, ok := AsArg(child.node); ok {
			args = append(args, arg)
		}
	}

	return args
}

// Arg is a typed CST wrapper over a NodeArg node (`label: expr` or recovered `expr`).
type Arg struct {
	syntax *Node
}

// AsArg casts node to Arg when its kind is NodeArg.
func AsArg(node *Node) (Arg, bool) {
	if node == nil || node.kind != NodeArg {
		return Arg{syntax: nil}, false
	}

	return Arg{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (arg Arg) Syntax() *Node { return arg.syntax }

// Span returns the full source.Span of the argument.
func (arg Arg) Span() source.Span { return arg.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the argument.
func (arg Arg) TrimmedSpan() source.Span { return arg.syntax.TrimmedSpan() }

// Label returns the argument label identifier token preceding `:`, if present.
func (arg Arg) Label() (*Token, bool) {
	if arg.syntax == nil {
		return nil, false
	}

	var candidate *Token

	for _, child := range arg.syntax.children {
		if child.token == nil {
			continue
		}

		if child.token.raw.Kind == lexer.TokenIdent && candidate == nil {
			candidate = child.token

			continue
		}

		if child.token.raw.Kind == lexer.TokenColon {
			if candidate != nil {
				return candidate, true
			}

			return nil, false
		}
	}

	return nil, false
}

// ColonToken returns the `:` separator token between label and value, if present.
func (arg Arg) ColonToken() (*Token, bool) {
	return arg.syntax.FirstToken(lexer.TokenColon)
}

// Value returns the argument value expression node.
func (arg Arg) Value() (*Node, bool) {
	return firstExprChild(arg.syntax)
}

// SelectorExpr is a typed CST wrapper over a NodeSelectorExpr node (`base.member`).
type SelectorExpr struct {
	syntax *Node
}

// AsSelectorExpr casts node to SelectorExpr when its kind is NodeSelectorExpr.
func AsSelectorExpr(node *Node) (SelectorExpr, bool) {
	if node == nil || node.kind != NodeSelectorExpr {
		return SelectorExpr{syntax: nil}, false
	}

	return SelectorExpr{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (expr SelectorExpr) Syntax() *Node { return expr.syntax }

// Span returns the full source.Span of the selector expression.
func (expr SelectorExpr) Span() source.Span { return expr.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the selector expression.
func (expr SelectorExpr) TrimmedSpan() source.Span { return expr.syntax.TrimmedSpan() }

// Base returns the receiver/module expression preceding `.`.
func (expr SelectorExpr) Base() (*Node, bool) {
	return firstExprChild(expr.syntax)
}

// DotToken returns the `.` token.
func (expr SelectorExpr) DotToken() (*Token, bool) {
	return expr.syntax.FirstToken(lexer.TokenDot)
}

// Member returns the selected member identifier token following `.`.
func (expr SelectorExpr) Member() (*Token, bool) {
	return firstTokenAfterKind(expr.syntax, lexer.TokenDot, lexer.TokenIdent)
}

// BinaryExpr is a typed CST wrapper over a NodeBinaryExpr node (`left op right`).
type BinaryExpr struct {
	syntax *Node
}

// AsBinaryExpr casts node to BinaryExpr when its kind is NodeBinaryExpr.
func AsBinaryExpr(node *Node) (BinaryExpr, bool) {
	if node == nil || node.kind != NodeBinaryExpr {
		return BinaryExpr{syntax: nil}, false
	}

	return BinaryExpr{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (expr BinaryExpr) Syntax() *Node { return expr.syntax }

// Span returns the full source.Span of the binary expression.
func (expr BinaryExpr) Span() source.Span { return expr.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the binary expression.
func (expr BinaryExpr) TrimmedSpan() source.Span { return expr.syntax.TrimmedSpan() }

// Left returns the left-hand operand expression node preceding the operator token.
func (expr BinaryExpr) Left() (*Node, bool) {
	if expr.syntax == nil {
		return nil, false
	}

	for _, child := range expr.syntax.children {
		if child.token != nil && !child.token.IsTrivia() {
			return nil, false
		}

		if child.node != nil && child.node.kind.IsExpr() {
			return child.node, true
		}
	}

	return nil, false
}

// Operator returns the infix operator token.
func (expr BinaryExpr) Operator() (*Token, bool) {
	if expr.syntax == nil {
		return nil, false
	}

	for _, child := range expr.syntax.children {
		if child.token != nil && !child.token.IsTrivia() {
			return child.token, true
		}
	}

	return nil, false
}

// Right returns the right-hand operand expression node following the operator token.
func (expr BinaryExpr) Right() (*Node, bool) {
	if expr.syntax == nil {
		return nil, false
	}

	seenOp := false

	for _, child := range expr.syntax.children {
		if child.token != nil && !child.token.IsTrivia() {
			seenOp = true

			continue
		}

		if seenOp && child.node != nil && child.node.kind.IsExpr() {
			return child.node, true
		}
	}

	return nil, false
}

// UnaryExpr is a typed CST wrapper over a NodeUnaryExpr node (`op operand`).
type UnaryExpr struct {
	syntax *Node
}

// AsUnaryExpr casts node to UnaryExpr when its kind is NodeUnaryExpr.
func AsUnaryExpr(node *Node) (UnaryExpr, bool) {
	if node == nil || node.kind != NodeUnaryExpr {
		return UnaryExpr{syntax: nil}, false
	}

	return UnaryExpr{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (expr UnaryExpr) Syntax() *Node { return expr.syntax }

// Span returns the full source.Span of the unary expression.
func (expr UnaryExpr) Span() source.Span { return expr.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the unary expression.
func (expr UnaryExpr) TrimmedSpan() source.Span { return expr.syntax.TrimmedSpan() }

// Operator returns the prefix operator token.
func (expr UnaryExpr) Operator() (*Token, bool) {
	if expr.syntax == nil {
		return nil, false
	}

	for _, child := range expr.syntax.children {
		if child.token != nil && !child.token.IsTrivia() {
			return child.token, true
		}
	}

	return nil, false
}

// Operand returns the operand expression node.
func (expr UnaryExpr) Operand() (*Node, bool) {
	return firstExprChild(expr.syntax)
}

// ParenExpr is a typed CST wrapper over a NodeParenExpr node (`(expr)`).
type ParenExpr struct {
	syntax *Node
}

// AsParenExpr casts node to ParenExpr when its kind is NodeParenExpr.
func AsParenExpr(node *Node) (ParenExpr, bool) {
	if node == nil || node.kind != NodeParenExpr {
		return ParenExpr{syntax: nil}, false
	}

	return ParenExpr{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (expr ParenExpr) Syntax() *Node { return expr.syntax }

// Span returns the full source.Span of the parenthesized expression.
func (expr ParenExpr) Span() source.Span { return expr.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the parenthesized expression.
func (expr ParenExpr) TrimmedSpan() source.Span { return expr.syntax.TrimmedSpan() }

// LParenToken returns the opening `(` token.
func (expr ParenExpr) LParenToken() (*Token, bool) {
	return expr.syntax.FirstToken(lexer.TokenLParen)
}

// Expr returns the inner expression node.
func (expr ParenExpr) Expr() (*Node, bool) {
	return firstExprChild(expr.syntax)
}

// RParenToken returns the closing `)` token.
func (expr ParenExpr) RParenToken() (*Token, bool) {
	return expr.syntax.FirstToken(lexer.TokenRParen)
}

// IdentExpr is a typed CST wrapper over a NodeIdentExpr node.
type IdentExpr struct {
	syntax *Node
}

// AsIdentExpr casts node to IdentExpr when its kind is NodeIdentExpr.
func AsIdentExpr(node *Node) (IdentExpr, bool) {
	if node == nil || node.kind != NodeIdentExpr {
		return IdentExpr{syntax: nil}, false
	}

	return IdentExpr{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (expr IdentExpr) Syntax() *Node { return expr.syntax }

// Span returns the full source.Span of the identifier expression.
func (expr IdentExpr) Span() source.Span { return expr.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the identifier expression.
func (expr IdentExpr) TrimmedSpan() source.Span { return expr.syntax.TrimmedSpan() }

// Token returns the identifier leaf token.
func (expr IdentExpr) Token() (*Token, bool) {
	if tok, ok := expr.syntax.FirstToken(lexer.TokenIdent); ok {
		return tok, true
	}

	return expr.syntax.FirstToken(lexer.TokenKeywordMacro)
}

// LiteralExpr is a typed CST wrapper over a NodeLiteralExpr node.
type LiteralExpr struct {
	syntax *Node
}

// AsLiteralExpr casts node to LiteralExpr when its kind is NodeLiteralExpr.
func AsLiteralExpr(node *Node) (LiteralExpr, bool) {
	if node == nil || node.kind != NodeLiteralExpr {
		return LiteralExpr{syntax: nil}, false
	}

	return LiteralExpr{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (expr LiteralExpr) Syntax() *Node { return expr.syntax }

// Span returns the full source.Span of the literal expression.
func (expr LiteralExpr) Span() source.Span { return expr.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the literal expression.
func (expr LiteralExpr) TrimmedSpan() source.Span { return expr.syntax.TrimmedSpan() }

// Token returns the literal value leaf token (int, string, true, or false).
func (expr LiteralExpr) Token() (*Token, bool) {
	if expr.syntax == nil {
		return nil, false
	}

	for _, child := range expr.syntax.children {
		if child.token != nil && child.token.raw.Kind.IsLiteral() {
			return child.token, true
		}
	}

	return nil, false
}
