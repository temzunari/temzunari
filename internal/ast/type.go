package ast

// NamedType represents a simple or qualified type reference with optional generic arguments
// (e.g. `Int32`, `io.Writer`, `option.Option<Int32>`).
type NamedType struct {
	Base

	Path          Path
	TypeArgs      []TypeExpr
	AssocBindings []*AssocTypeBinding
}

func (*NamedType) typeExprNode() {}

// SliceType represents a slice type (`[]T` or `[]const T`).
type SliceType struct {
	Base

	Const bool
	Elem  TypeExpr
}

func (*SliceType) typeExprNode() {}

// StructType represents a struct definition body (`struct { ... }`).
type StructType struct {
	Base

	Fields []*FieldDecl
}

func (*StructType) typeExprNode() {}

// BadType is a placeholder AST node representing a missing or malformed type expression.
type BadType struct {
	Base
}

func (*BadType) typeExprNode() {}
