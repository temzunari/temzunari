package ast

// FloatSuffix identifies the explicit floating-point type suffix (`f32` or `f64`).
type FloatSuffix uint8

const (
	// FloatSuffixInvalid represents a missing or unknown float literal suffix.
	FloatSuffixInvalid FloatSuffix = iota
	// FloatSuffixF32 represents the `f32` (Float32) suffix.
	FloatSuffixF32
	// FloatSuffixF64 represents the `f64` (Float64) suffix.
	FloatSuffixF64
)

// String returns the literal suffix spelling (`f32` or `f64`).
func (suffix FloatSuffix) String() string {
	switch suffix {
	case FloatSuffixF32:
		return "f32"
	case FloatSuffixF64:
		return "f64"
	case FloatSuffixInvalid:
		return invalidName
	default:
		return invalidName
	}
}

// TypeName returns the canonical Temzunari type name for suffix.
func (suffix FloatSuffix) TypeName() string {
	switch suffix {
	case FloatSuffixF32:
		return "Float32"
	case FloatSuffixF64:
		return "Float64"
	case FloatSuffixInvalid:
		return invalidName
	default:
		return invalidName
	}
}

// Attribute represents an item or file attribute such as `@when(cond)`.
type Attribute struct {
	Base

	IsFile bool
	Name   Ident
	Arg    Expr
}

// AssocTypeBinding represents an associated type equality constraint (`Item = Int32`).
type AssocTypeBinding struct {
	Base

	Name Ident
	Type TypeExpr
}

// TraitBound represents a single bound in a `where` clause or trait supertrait list.
// Exactly one of Named or Func is non-nil for a valid bound.
type TraitBound struct {
	Base

	Named *NamedType
	Func  *FuncType
}

// WherePredicate represents a single predicate (`T: Ord + fmt.Display`) in a `where` clause.
type WherePredicate struct {
	Base

	Target Ident
	Bounds []*TraitBound
}

// EnumVariant represents a single variant declaration inside an EnumType.
type EnumVariant struct {
	Base

	Name   Ident
	Fields []*Param
}

// EnumType represents an enum definition body (`enum { ... }`).
type EnumType struct {
	Base

	Variants []*EnumVariant
}

func (*EnumType) typeExprNode() {}

// ArrayType represents a fixed-size array type (`[N]T`).
type ArrayType struct {
	Base

	Len  Expr
	Elem TypeExpr
}

func (*ArrayType) typeExprNode() {}

// PointerType represents a non-null single-object pointer type (`*T` or `*const T`).
type PointerType struct {
	Base

	Const bool
	Elem  TypeExpr
}

func (*PointerType) typeExprNode() {}

// FuncType represents a function pointer or callable signature type (`function(x: Int32): Bool`).
type FuncType struct {
	Base

	Params     []*Param
	ReturnType TypeExpr
}

func (*FuncType) typeExprNode() {}

// AssocTypeDecl represents an associated type declaration (`type Item;`) or binding (`type Item = Int32;`).
type AssocTypeDecl struct {
	Base

	Name Ident
	Type TypeExpr
}

func (*AssocTypeDecl) declNode() {}

// TraitDecl represents a top-level trait declaration.
type TraitDecl struct {
	Base

	Attributes  []*Attribute
	Public      bool
	Name        Ident
	TypeParams  []*TypeParam
	SuperTraits []*TraitBound
	Where       []*WherePredicate
	AssocTypes  []*AssocTypeDecl
	Methods     []*FunctionDecl
}

func (*TraitDecl) declNode() {}

// ImplementDecl represents an inherent (`implement Type { ... }`) or trait (`implement Trait for Type { ... }`) block.
type ImplementDecl struct {
	Base

	Attributes []*Attribute
	TypeParams []*TypeParam
	Trait      TypeExpr
	Target     TypeExpr
	Where      []*WherePredicate
	AssocTypes []*AssocTypeDecl
	Methods    []*FunctionDecl
}

func (*ImplementDecl) declNode() {}

// StaticIfDecl represents a compile-time `static if` declaration block.
type StaticIfDecl struct {
	Base

	Attributes []*Attribute
	Cond       Expr
	Then       []Decl
	ElseIf     *StaticIfDecl
	Else       []Decl
}

func (*StaticIfDecl) declNode() {}

// StaticSwitchCase represents a single `case` or `default` arm inside StaticSwitchDecl.
type StaticSwitchCase struct {
	Base

	IsDefault bool
	Patterns  []*Pattern
	Decls     []Decl
}

// StaticSwitchDecl represents a compile-time `static switch` declaration block.
type StaticSwitchDecl struct {
	Base

	Attributes []*Attribute
	Target     Expr
	Cases      []*StaticSwitchCase
}

func (*StaticSwitchDecl) declNode() {}

// MacroParam represents a single parameter of a hygienic macro declaration.
type MacroParam struct {
	Base

	Variadic  bool
	Name      Ident
	Kind      Ident
	ValueType TypeExpr
}

// MacroDecl represents a top-level hygienic macro declaration.
type MacroDecl struct {
	Base

	Attributes   []*Attribute
	Public       bool
	Name         Ident
	TypeParams   []*TypeParam
	Params       []*MacroParam
	Binders      []*MacroParam
	BlockParam   *MacroParam
	BoundBinders []Ident
	ReturnType   TypeExpr
	Body         *BlockStmt
}

func (*MacroDecl) declNode() {}

// MacroCallDecl represents a top-level macro invocation (`define_tag!(...);`).
type MacroCallDecl struct {
	Base

	Call *MacroCallExpr
}

func (*MacroCallDecl) declNode() {}

// ForInStmt represents a `for (const x in expr) { ... }` or `for (var x in expr) { ... }` loop.
type ForInStmt struct {
	Base

	Label   *Ident
	Mutable bool
	Binding Ident
	Iter    Expr
	Body    *BlockStmt
}

func (*ForInStmt) stmtNode() {}

// DeferStmt represents a `defer` or `errdefer` statement.
type DeferStmt struct {
	Base

	IsErr bool
	Body  Stmt
}

func (*DeferStmt) stmtNode() {}

// PatternKind classifies a switch pattern.
type PatternKind uint8

const (
	// PatternInvalid represents a malformed pattern.
	PatternInvalid PatternKind = iota
	// PatternWildcard represents `_`.
	PatternWildcard
	// PatternIdent represents a simple binding identifier (`n`, `p`).
	PatternIdent
	// PatternLiteral represents a literal value (`'0'`, `true`, `42i32`, `-1i32`).
	PatternLiteral
	// PatternRange represents an inclusive range pattern (`'0'..='9'`).
	PatternRange
	// PatternVariant represents an enum variant path with optional field sub-patterns.
	PatternVariant
)

// VariantPatternArg represents a named field sub-pattern inside an enum variant pattern.
type VariantPatternArg struct {
	Base

	Label   Ident
	Pattern *Pattern
}

// Pattern represents a match pattern inside a `case` arm.
type Pattern struct {
	Base

	Kind        PatternKind
	Name        Ident
	Path        Path
	Literal     Expr
	RangeEnd    Expr
	VariantArgs []*VariantPatternArg
}

// SwitchCase represents a single `case` or `default` arm in a SwitchStmt or SwitchExpr.
type SwitchCase struct {
	Base

	IsDefault bool
	Patterns  []*Pattern
	Guard     Expr
	Stmts     []Stmt
	Value     Expr
}

// SwitchStmt represents a `switch (target) { ... }` statement.
type SwitchStmt struct {
	Base

	Target Expr
	Cases  []*SwitchCase
}

func (*SwitchStmt) stmtNode() {}

// MetaVarStmt represents a macro splice statement (`$body`) inside a `quote` block.
type MetaVarStmt struct {
	Base

	Name Ident
}

func (*MetaVarStmt) stmtNode() {}

// FloatLit represents a validated floating-point literal (`1.5f64`, `0.5f32`).
type FloatLit struct {
	Base

	Raw    string
	Value  float64
	Suffix FloatSuffix
}

func (*FloatLit) exprNode() {}

// ByteLit represents a validated ASCII byte literal (`'A'`, `'\n'`).
type ByteLit struct {
	Base

	Raw   string
	Value byte
}

func (*ByteLit) exprNode() {}

// DerefExpr represents a Zig-style postfix dereference (`p.*`).
type DerefExpr struct {
	Base

	Target Expr
}

func (*DerefExpr) exprNode() {}

// TryExpr represents a postfix error-propagation expression (`expr?`).
type TryExpr struct {
	Base

	Target Expr
}

func (*TryExpr) exprNode() {}

// IndexExpr represents an array/slice indexing expression (`a[i]`).
type IndexExpr struct {
	Base

	Target Expr
	Index  Expr
}

func (*IndexExpr) exprNode() {}

// SliceExpr represents an array/slice view expression (`a[low:high]`).
type SliceExpr struct {
	Base

	Target Expr
	Low    Expr
	High   Expr
}

func (*SliceExpr) exprNode() {}

// TypeInstExpr represents an explicit generic type instantiation (`Countdown<Int32>`).
type TypeInstExpr struct {
	Base

	Target   Expr
	TypeArgs []TypeExpr
}

func (*TypeInstExpr) exprNode() {}

// ArrayLitExpr represents a fixed-size array literal (`[4usize]Byte{10u8, 20u8}`).
type ArrayLitExpr struct {
	Base

	Type  *ArrayType
	Elems []Expr
}

func (*ArrayLitExpr) exprNode() {}

// CaptureItem represents a single entry in a closure's explicit capture list (`x` or `&x`).
type CaptureItem struct {
	Base

	ByPointer bool
	Name      Ident
}

// FuncLitExpr represents an anonymous function or closure expression.
type FuncLitExpr struct {
	Base

	Captures   []*CaptureItem
	Params     []*Param
	ReturnType TypeExpr
	Body       *BlockStmt
}

func (*FuncLitExpr) exprNode() {}

// SwitchExpr represents a `switch (target) { ... }` expression.
type SwitchExpr struct {
	Base

	Target Expr
	Cases  []*SwitchCase
}

func (*SwitchExpr) exprNode() {}

// MacroCallExpr represents a hygienic macro invocation (`fmt.write!(...)`, `each!(...) |item| { ... }`).
type MacroCallExpr struct {
	Base

	Callee  Expr
	Args    []*CallArg
	Binders []Ident
	Body    *BlockStmt
}

func (*MacroCallExpr) exprNode() {}

// QuoteKind classifies the syntax fragment produced by a `quote` expression.
type QuoteKind uint8

const (
	// QuoteKindStmt represents `quote { ... }` or `quote stmt { ... }`.
	QuoteKindStmt QuoteKind = iota
	// QuoteKindExpr represents `quote expr { ... }`.
	QuoteKindExpr
	// QuoteKindDecl represents `quote decl { ... }`.
	QuoteKindDecl
)

// QuoteExpr represents a `quote [expr|stmt|decl] { ... }` expression in a macro body.
type QuoteExpr struct {
	Base

	Kind  QuoteKind
	Expr  Expr
	Stmts []Stmt
	Decls []Decl
}

func (*QuoteExpr) exprNode() {}

// MetaVarExpr represents a macro meta-variable reference (`$data`, `$out`).
type MetaVarExpr struct {
	Base

	Name Ident
}

func (*MetaVarExpr) exprNode() {}
