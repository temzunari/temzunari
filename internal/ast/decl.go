package ast

// ImportItem represents a single imported item inside a selective import (`Vec` or `Vec as MyVec`).
type ImportItem struct {
	Base

	Name  Ident
	Alias *Ident
}

// ImportDecl represents a module import declaration (`import std.fmt;`, `import std.collections.{Vec, HashMap};`,
// or `public import util.step as s;`).
type ImportDecl struct {
	Base

	Public         bool
	PackageVisible bool
	Path           Path
	Alias          *Ident
	Items          []*ImportItem
}

func (*ImportDecl) declNode() {}

// AsmItemKind classifies an external symbol binding inside an `import asm` block.
type AsmItemKind uint8

const (
	// AsmItemFunc binds an external assembly function symbol.
	AsmItemFunc AsmItemKind = iota + 1
	// AsmItemConst binds an external read-only assembly data symbol.
	AsmItemConst
	// AsmItemVar binds an external mutable assembly data symbol.
	AsmItemVar
)

// AsmItem represents a single symbol binding inside an `import asm` declaration.
type AsmItem struct {
	Base

	Kind       AsmItemKind
	Name       Ident
	Params     []*Param
	ReturnType TypeExpr
	Type       TypeExpr
	Symbol     string
}

// ImportAsmDecl represents an external assembly import (`import asm "file.s" as alias { ... }`).
type ImportAsmDecl struct {
	Base

	Path  string
	Alias Ident
	Items []*AsmItem
}

func (*ImportAsmDecl) declNode() {}

// FunctionDecl represents a top-level function declaration.
type FunctionDecl struct {
	Base

	Attributes     []*Attribute
	Public         bool
	PackageVisible bool
	IsConst        bool
	ExternABI      string
	IsVariadic     bool
	Name           Ident
	TypeParams     []*TypeParam
	Params         []*Param
	ReturnType     TypeExpr
	Where          []*WherePredicate
	Body           *BlockStmt
}

func (*FunctionDecl) declNode() {}

// TypeParam represents a single generic type or const parameter (`T`, `T = Int32`, or `const N: USize`).
type TypeParam struct {
	Base

	IsConst   bool
	Name      Ident
	ConstType TypeExpr
	Default   TypeExpr
}

// Param represents a single function parameter (`limit: Int32` or `_ item: T`).
type Param struct {
	Base

	OmitLabel bool
	Name      Ident
	Type      TypeExpr
}

// TypeDecl represents a top-level type declaration (`type Writer struct { ... }`).
type TypeDecl struct {
	Base

	Attributes     []*Attribute
	Public         bool
	PackageVisible bool
	Name           Ident
	TypeParams     []*TypeParam
	Body           TypeExpr
}

func (*TypeDecl) declNode() {}

// FieldDecl represents a single field inside a StructType (`public value: Int32`).
type FieldDecl struct {
	Base

	Public         bool
	PackageVisible bool
	Name           Ident
	Type           TypeExpr
}

// VarDecl represents a mutable variable declaration (`var x: T = expr;`).
// It may appear either as a top-level Decl or as a block-level Stmt.
type VarDecl struct {
	Base

	Attributes     []*Attribute
	Public         bool
	PackageVisible bool
	MetaName       bool
	Name           Ident
	BindingPattern *Pattern
	Type           TypeExpr
	Init           Expr
}

func (*VarDecl) declNode() {}
func (*VarDecl) stmtNode() {}

// ConstDecl represents a constant declaration (`const c: T = expr;`).
// It may appear either as a top-level Decl or as a block-level Stmt.
type ConstDecl struct {
	Base

	Attributes     []*Attribute
	Public         bool
	PackageVisible bool
	MetaName       bool
	Name           Ident
	BindingPattern *Pattern
	Type           TypeExpr
	Init           Expr
}

func (*ConstDecl) declNode() {}
func (*ConstDecl) stmtNode() {}

// BadDecl is a placeholder AST node representing a malformed top-level declaration.
type BadDecl struct {
	Base
}

func (*BadDecl) declNode() {}
