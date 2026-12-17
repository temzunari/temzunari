// Package ast defines Temzunari's typed abstract syntax tree (AST),
// CST-to-AST lowering with literal and syntax-level validation,
// tree traversal, and human-readable debug dumping.
package ast

import (
	"errors"
	"strings"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/source"
)

var (
	// ErrNilTree indicates Lower received a nil *cst.Tree.
	ErrNilTree = errors.New("ast lowering requires a non-nil CST tree")
	// ErrNoSourceFile indicates the CST tree has no associated *source.File.
	ErrNoSourceFile = errors.New("ast lowering requires a CST tree with an associated source file")
	// ErrInvalidRoot indicates the CST tree root is missing or not a NodeSourceFile.
	ErrInvalidRoot = errors.New("ast lowering requires a NodeSourceFile CST root")
)

// Node is the common interface implemented by all Temzunari AST nodes.
type Node interface {
	Span() source.Span
	Syntax() *cst.Node
}

// Decl is implemented by all top-level declaration AST nodes.
type Decl interface {
	Node
	declNode()
}

// Stmt is implemented by all statement AST nodes.
type Stmt interface {
	Node
	stmtNode()
}

// Expr is implemented by all expression AST nodes.
type Expr interface {
	Node
	exprNode()
}

// TypeExpr is implemented by all type syntax AST nodes.
type TypeExpr interface {
	Node
	typeExprNode()
}

// Base holds source location metadata and an optional CST back-reference
// embedded by every AST node.
type Base struct {
	NodeSpan source.Span
	CST      *cst.Node
}

// Span returns the trimmed source span covering the AST node.
func (base Base) Span() source.Span {
	return base.NodeSpan
}

// Syntax returns the originating CST node, or nil for synthetic AST nodes.
func (base Base) Syntax() *cst.Node {
	return base.CST
}

func newBase(span source.Span, syntax *cst.Node) Base {
	return Base{
		NodeSpan: span,
		CST:      syntax,
	}
}

func zeroSpan() source.Span {
	return source.Span{
		File:  source.NoFileID,
		Start: 0,
		End:   0,
	}
}

// Ident represents an identifier name anchored to its source span.
type Ident struct {
	Name string
	Span source.Span
}

// IsValid reports whether ident carries a non-empty identifier name.
func (ident Ident) IsValid() bool {
	return ident.Name != ""
}

// Path represents a dot-separated identifier path (e.g. `std.fmt` or `io.Writer`).
type Path struct {
	Segments []Ident
	Span     source.Span
}

// IsValid reports whether path contains at least one valid segment.
func (path Path) IsValid() bool {
	return len(path.Segments) > 0 && path.Segments[0].IsValid()
}

// String formats path by joining its segment names with `.`.
func (path Path) String() string {
	if len(path.Segments) == 0 {
		return ""
	}

	parts := make([]string, len(path.Segments))
	for idx, seg := range path.Segments {
		parts[idx] = seg.Name
	}

	return strings.Join(parts, ".")
}

// File is the root AST node representing a single Temzunari source file.
type File struct {
	Base

	FileID source.FileID
	Decls  []Decl
}

// Imports returns all top-level import declarations in source order.
func (file *File) Imports() []*ImportDecl {
	if file == nil {
		return nil
	}

	var imports []*ImportDecl

	for _, decl := range file.Decls {
		if importDecl, ok := decl.(*ImportDecl); ok {
			imports = append(imports, importDecl)
		}
	}

	return imports
}
