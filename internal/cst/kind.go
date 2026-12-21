// Package cst defines Temzunari's lossless concrete syntax tree (CST),
// its checkpoint-capable builder, traversal utilities, and typed node wrappers.
package cst

import "slices"

// NodeKind identifies the syntactic category of an internal CST Node.
type NodeKind uint16

const (
	// NodeInvalid represents an uninitialized or unknown CST node kind.
	NodeInvalid NodeKind = iota
	// NodeError wraps skipped or malformed tokens produced during error recovery.
	NodeError
	// NodeSourceFile is the root node representing an entire Temzunari source file.
	NodeSourceFile

	// NodeAttribute represents an item attribute (`@when(cond)`).
	NodeAttribute
	// NodeImportDecl represents an import declaration (e.g. `import std.fmt;`).
	NodeImportDecl
	// NodeImportList represents a selective import list (`{Vec, HashMap as Map}`).
	NodeImportList
	// NodeImportItem represents a single entry inside a selective import list.
	NodeImportItem
	// NodeImportAsmDecl represents an external assembly import (`import asm "file.s" as alias { ... }`).
	NodeImportAsmDecl
	// NodeAsmItem represents a single symbol binding inside an `import asm` block.
	NodeAsmItem
	// NodePath represents a dot-separated identifier path (e.g. `std.fmt` or `io.Writer`).
	NodePath
	// NodeFunctionDecl represents a function declaration.
	NodeFunctionDecl
	// NodeTypeParamList represents a generic type parameter list (`<T, U>`).
	NodeTypeParamList
	// NodeTypeParam represents a single generic type parameter (`T`).
	NodeTypeParam
	// NodeParamList represents a function parameter list (`(a: Int32, b: Int32)`).
	NodeParamList
	// NodeParam represents a single parameter (`limit: Int32`).
	NodeParam
	// NodeReturnType represents an optional function return type clause (`: Int32`).
	NodeReturnType
	// NodeWhereClause represents a `where` constraint clause (`where T: Ord + Display`).
	NodeWhereClause
	// NodeWherePredicate represents a single constraint predicate (`T: Ord + Display`).
	NodeWherePredicate
	// NodeTraitBound represents a single trait or callable bound (`Ord`, `StepSource<Item = Int32>`, `function(...)`).
	NodeTraitBound
	// NodeAssocTypeBinding represents an associated type binding inside a bound (`Item = Int32`).
	NodeAssocTypeBinding
	// NodeTypeDecl represents a top-level type declaration (`type Writer struct { ... }`).
	NodeTypeDecl
	// NodeStructType represents a struct definition body (`struct { ... }`).
	NodeStructType
	// NodeFieldDecl represents a single field inside a struct definition.
	NodeFieldDecl
	// NodeEnumType represents an enum definition body (`enum { ... }`).
	NodeEnumType
	// NodeEnumVariant represents a single variant inside an enum definition.
	NodeEnumVariant
	// NodeTraitDecl represents a trait declaration (`trait StepSource { ... }`).
	NodeTraitDecl
	// NodeAssocTypeDecl represents an associated type declaration or binding (`type Item;` or `type Item = Int32;`).
	NodeAssocTypeDecl
	// NodeImplementDecl represents an inherent or trait implementation block (`implement ... { ... }`).
	NodeImplementDecl
	// NodeStaticIfDecl represents a compile-time `static if` declaration.
	NodeStaticIfDecl
	// NodeStaticSwitchDecl represents a compile-time `static switch` declaration.
	NodeStaticSwitchDecl
	// NodeStaticSwitchCase represents a case/default branch inside `static switch`.
	NodeStaticSwitchCase
	// NodeStaticForDecl represents a compile-time `static for` declaration.
	NodeStaticForDecl
	// NodeMacroDecl represents a hygienic macro declaration (`macro name(...) { ... }`).
	NodeMacroDecl
	// NodeMacroParam represents a macro parameter (`$data: value<T>`, `...$fields: value<Int32>`).
	NodeMacroParam
	// NodeMacroBinderClause represents a trailing binder parameter clause (`|$item: binder|`).
	NodeMacroBinderClause
	// NodeMacroBlockParam represents a trailing block parameter (`$body: block binds($item)`).
	NodeMacroBlockParam
	// NodeMacroCallDecl represents a top-level macro invocation (`define_tag!(...);`).
	NodeMacroCallDecl

	// NodeBlock represents a brace-delimited block of statements (`{ ... }`).
	NodeBlock
	// NodeVarDecl represents a mutable variable declaration (`var x: T = expr;` or `var x = expr;`).
	NodeVarDecl
	// NodeConstDecl represents a constant declaration (`const c: T = expr;`).
	NodeConstDecl
	// NodeReturnStmt represents a return statement (`return expr;`).
	NodeReturnStmt
	// NodeIfStmt represents an if statement with an optional else clause.
	NodeIfStmt
	// NodeElseClause represents an else branch (`else { ... }` or `else if ...`).
	NodeElseClause
	// NodeForStmt represents a for loop statement.
	NodeForStmt
	// NodeForInStmt represents a `for (const x in expr)` iteration loop.
	NodeForInStmt
	// NodeWhileLetStmt represents a `while let pat = expr { ... }` loop.
	NodeWhileLetStmt
	// NodeForInit wraps the initializer clause of a for loop.
	NodeForInit
	// NodeForCond wraps the condition expression of a for loop.
	NodeForCond
	// NodeForPost wraps the post-iteration statement of a for loop.
	NodeForPost
	// NodeBreakStmt represents a break statement (`break;` or `break label;`).
	NodeBreakStmt
	// NodeContinueStmt represents a continue statement (`continue;` or `continue label;`).
	NodeContinueStmt
	// NodeDeferStmt represents a `defer` or `errdefer` statement.
	NodeDeferStmt
	// NodeSwitchStmt represents a `switch` statement.
	NodeSwitchStmt
	// NodeSwitchCase represents a single `case` or `default` arm in a switch statement or expression.
	NodeSwitchCase
	// NodePattern represents a match pattern in a `case` arm.
	NodePattern
	// NodeVariantPatternArg represents a named field sub-pattern inside an enum variant pattern.
	NodeVariantPatternArg
	// NodeAssignStmt represents a plain or compound assignment statement (`sum += n;`).
	NodeAssignStmt
	// NodeIncDecStmt represents an increment or decrement statement (`n++`, `n--`).
	NodeIncDecStmt
	// NodeExprStmt represents an expression evaluated as a statement.
	NodeExprStmt
	// NodeMetaVarStmt represents a macro splice statement (`$body`) inside a `quote` block.
	NodeMetaVarStmt
	// NodeStaticIfStmt represents a block-level `static if` statement.
	NodeStaticIfStmt
	// NodeStaticForStmt represents a block-level `static for` statement.
	NodeStaticForStmt
	// NodeStaticSwitchStmt represents a block-level `static switch` statement.
	NodeStaticSwitchStmt
	// NodeSlicePattern represents a slice or array destructuring pattern (`[a, .., b]`).
	NodeSlicePattern
	// NodeTuplePattern represents a tuple destructuring pattern (`(a, b)`).
	NodeTuplePattern

	// NodeCallExpr represents a function or constructor call expression.
	NodeCallExpr
	// NodeArgList represents a parenthesized argument list (`(to: out, ...)`).
	NodeArgList
	// NodeArg represents a single call argument (with optional `label:` prefix for error recovery).
	NodeArg
	// NodeSelectorExpr represents a member selection expression (`io.stdout`).
	NodeSelectorExpr
	// NodeLeadingDotExpr represents a leading-dot enum shorthand (`.None`, `.Some`).
	NodeLeadingDotExpr
	// NodeDerefExpr represents a Zig-style postfix dereference (`p.*`).
	NodeDerefExpr
	// NodeTryExpr represents a postfix error-propagation expression (`expr?`).
	NodeTryExpr
	// NodeIndexExpr represents an indexing expression (`a[i]`).
	NodeIndexExpr
	// NodeSliceExpr represents a slicing expression (`a[low:high]`).
	NodeSliceExpr
	// NodeTypeInstExpr represents an explicit generic instantiation (`Countdown<Int32>`).
	NodeTypeInstExpr
	// NodeArrayLitExpr represents a fixed-size array literal (`[4usize]Byte{10u8, 20u8}`).
	NodeArrayLitExpr
	// NodeFuncLitExpr represents an anonymous function / closure expression.
	NodeFuncLitExpr
	// NodeCaptureList represents an explicit closure capture list (`[threshold, &sum]`).
	NodeCaptureList
	// NodeCaptureItem represents a single entry in a closure capture list (`x` or `&x`).
	NodeCaptureItem
	// NodeSwitchExpr represents a `switch` expression.
	NodeSwitchExpr
	// NodeIfExpr represents an `if` / `if let` expression.
	NodeIfExpr
	// NodeLabeledBlockExpr represents a Zig-style labeled block expression (`blk: { ... }`) or block expression.
	NodeLabeledBlockExpr
	// NodeIsExpr represents a pattern test expression (`expr is Pattern` or `matches!(expr, Pattern)`).
	NodeIsExpr
	// NodeLoopExpr represents a value-producing loop expression (`for (...) { break val; }`).
	NodeLoopExpr
	// NodeMacroCallExpr represents a macro invocation expression (`fmt.write!(...)`, `each!(...) |x| { ... }`).
	NodeMacroCallExpr
	// NodeMacroArgBinder represents a caller binder list (`|item|`) in a macro invocation.
	NodeMacroArgBinder
	// NodeQuoteExpr represents a `quote [expr|stmt|decl] { ... }` expression.
	NodeQuoteExpr
	// NodeMetaVarExpr represents a macro meta-variable reference (`$data`).
	NodeMetaVarExpr
	// NodeBinaryExpr represents an infix binary operator expression (`a + b`).
	NodeBinaryExpr
	// NodeUnaryExpr represents a prefix unary operator expression (`-x`, `!cond`, `&x`).
	NodeUnaryExpr
	// NodeParenExpr represents a parenthesized expression (`(expr)`).
	NodeParenExpr
	// NodeTupleExpr represents a tuple literal expression (`()`, `(a,)`, `(a, b)`).
	NodeTupleExpr
	// NodeRangeExpr represents a first-class range expression (`a..b`, `a..=b`).
	NodeRangeExpr
	// NodeIdentExpr represents an identifier reference expression.
	NodeIdentExpr
	// NodeLiteralExpr represents a literal value expression (int, float, byte, string, bool).
	NodeLiteralExpr

	// NodeNamedType represents a named type reference with optional generic arguments.
	NodeNamedType
	// NodeSliceType represents a slice type (`[]T` or `[]const T`).
	NodeSliceType
	// NodeArrayType represents a fixed-size array type (`[N]T`).
	NodeArrayType
	// NodePointerType represents a single-object pointer type (`*T` or `*const T`).
	NodePointerType
	// NodeMultiPointerType represents an arithmetic multi-element pointer type (`[*]T` or `[*]const T`).
	NodeMultiPointerType
	// NodeDynTraitType represents a trait object type (`dyn Trait`).
	NodeDynTraitType
	// NodeConstArgType represents a compile-time constant expression in a generic argument list.
	NodeConstArgType
	// NodeFuncType represents a function type (`function(item: Int32): Bool`).
	NodeFuncType
	// NodeTupleType represents a tuple type (`()`, `(A, B)`).
	NodeTupleType
	// NodeCapturingType represents a System Capless capturing type (`T^`, `T^{s}`, `T^{a, b*}`).
	NodeCapturingType
	// NodeCaptureSet represents a `{s, a*}` capture set annotation on a capturing type.
	NodeCaptureSet
	// NodeTypeArgList represents a generic type argument list (`<Int32>`).
	NodeTypeArgList

	nodeKindCount
)

// IsValid reports whether kind is a known non-invalid NodeKind.
func (kind NodeKind) IsValid() bool {
	return kind > NodeInvalid && kind < nodeKindCount
}

// IsDecl reports whether kind represents a top-level or local declaration node.
func (kind NodeKind) IsDecl() bool {
	return slices.Contains([]NodeKind{
		NodeImportDecl,
		NodeImportAsmDecl,
		NodeFunctionDecl,
		NodeTypeDecl,
		NodeTraitDecl,
		NodeAssocTypeDecl,
		NodeImplementDecl,
		NodeStaticIfDecl,
		NodeStaticSwitchDecl,
		NodeStaticForDecl,
		NodeMacroDecl,
		NodeMacroCallDecl,
		NodeVarDecl,
		NodeConstDecl,
	}, kind)
}

// IsStmt reports whether kind represents a statement node (including local declarations and blocks).
func (kind NodeKind) IsStmt() bool {
	return kind >= NodeBlock && kind <= NodeStaticSwitchStmt &&
		kind != NodeElseClause &&
		kind != NodeForInit &&
		kind != NodeForCond &&
		kind != NodeForPost &&
		kind != NodeSwitchCase &&
		kind != NodePattern &&
		kind != NodeVariantPatternArg
}

// IsExpr reports whether kind represents an expression node.
func (kind NodeKind) IsExpr() bool {
	return kind >= NodeCallExpr && kind <= NodeLiteralExpr &&
		kind != NodeArgList &&
		kind != NodeArg &&
		kind != NodeCaptureList &&
		kind != NodeCaptureItem &&
		kind != NodeMacroArgBinder
}

// IsType reports whether kind represents a type syntax node.
func (kind NodeKind) IsType() bool {
	return slices.Contains([]NodeKind{
		NodeNamedType,
		NodeSliceType,
		NodeArrayType,
		NodePointerType,
		NodeMultiPointerType,
		NodeDynTraitType,
		NodeConstArgType,
		NodeFuncType,
		NodeTupleType,
		NodeCapturingType,
		NodeStructType,
		NodeEnumType,
	}, kind)
}

// String returns a stable human-readable name for kind.
func (kind NodeKind) String() string {
	if kind >= nodeKindCount {
		return "UNKNOWN"
	}

	if kind <= NodeMacroCallDecl {
		return declNodeName(kind)
	}

	if kind <= NodeTuplePattern {
		return stmtNodeName(kind)
	}

	return exprAndTypeNodeName(kind)
}

func declNodeName(kind NodeKind) string {
	names := [...]string{
		NodeInvalid:           "INVALID",
		NodeError:             "ERROR",
		NodeSourceFile:        "SOURCE_FILE",
		NodeAttribute:         "ATTRIBUTE",
		NodeImportDecl:        "IMPORT_DECL",
		NodeImportList:        "IMPORT_LIST",
		NodeImportItem:        "IMPORT_ITEM",
		NodeImportAsmDecl:     "IMPORT_ASM_DECL",
		NodeAsmItem:           "ASM_ITEM",
		NodePath:              "PATH",
		NodeFunctionDecl:      "FUNCTION_DECL",
		NodeTypeParamList:     "TYPE_PARAM_LIST",
		NodeTypeParam:         "TYPE_PARAM",
		NodeParamList:         "PARAM_LIST",
		NodeParam:             "PARAM",
		NodeReturnType:        "RETURN_TYPE",
		NodeWhereClause:       "WHERE_CLAUSE",
		NodeWherePredicate:    "WHERE_PREDICATE",
		NodeTraitBound:        "TRAIT_BOUND",
		NodeAssocTypeBinding:  "ASSOC_TYPE_BINDING",
		NodeTypeDecl:          "TYPE_DECL",
		NodeStructType:        "STRUCT_TYPE",
		NodeFieldDecl:         "FIELD_DECL",
		NodeEnumType:          "ENUM_TYPE",
		NodeEnumVariant:       "ENUM_VARIANT",
		NodeTraitDecl:         "TRAIT_DECL",
		NodeAssocTypeDecl:     "ASSOC_TYPE_DECL",
		NodeImplementDecl:     "IMPLEMENT_DECL",
		NodeStaticIfDecl:      "STATIC_IF_DECL",
		NodeStaticSwitchDecl:  "STATIC_SWITCH_DECL",
		NodeStaticSwitchCase:  "STATIC_SWITCH_CASE",
		NodeStaticForDecl:     "STATIC_FOR_DECL",
		NodeMacroDecl:         "MACRO_DECL",
		NodeMacroParam:        "MACRO_PARAM",
		NodeMacroBinderClause: "MACRO_BINDER_CLAUSE",
		NodeMacroBlockParam:   "MACRO_BLOCK_PARAM",
		NodeMacroCallDecl:     "MACRO_CALL_DECL",
	}

	return names[kind]
}

func stmtNodeName(kind NodeKind) string {
	names := [...]string{
		0:                                 "BLOCK",
		NodeVarDecl - NodeBlock:           "VAR_DECL",
		NodeConstDecl - NodeBlock:         "CONST_DECL",
		NodeReturnStmt - NodeBlock:        "RETURN_STMT",
		NodeIfStmt - NodeBlock:            "IF_STMT",
		NodeElseClause - NodeBlock:        "ELSE_CLAUSE",
		NodeForStmt - NodeBlock:           "FOR_STMT",
		NodeForInStmt - NodeBlock:         "FOR_IN_STMT",
		NodeWhileLetStmt - NodeBlock:      "WHILE_LET_STMT",
		NodeForInit - NodeBlock:           "FOR_INIT",
		NodeForCond - NodeBlock:           "FOR_COND",
		NodeForPost - NodeBlock:           "FOR_POST",
		NodeBreakStmt - NodeBlock:         "BREAK_STMT",
		NodeContinueStmt - NodeBlock:      "CONTINUE_STMT",
		NodeDeferStmt - NodeBlock:         "DEFER_STMT",
		NodeSwitchStmt - NodeBlock:        "SWITCH_STMT",
		NodeSwitchCase - NodeBlock:        "SWITCH_CASE",
		NodePattern - NodeBlock:           "PATTERN",
		NodeVariantPatternArg - NodeBlock: "VARIANT_PATTERN_ARG",
		NodeAssignStmt - NodeBlock:        "ASSIGN_STMT",
		NodeIncDecStmt - NodeBlock:        "INC_DEC_STMT",
		NodeExprStmt - NodeBlock:          "EXPR_STMT",
		NodeMetaVarStmt - NodeBlock:       "META_VAR_STMT",
		NodeStaticIfStmt - NodeBlock:      "STATIC_IF_STMT",
		NodeStaticForStmt - NodeBlock:     "STATIC_FOR_STMT",
		NodeStaticSwitchStmt - NodeBlock:  "STATIC_SWITCH_STMT",
		NodeSlicePattern - NodeBlock:      "SLICE_PATTERN",
		NodeTuplePattern - NodeBlock:      "TUPLE_PATTERN",
	}

	return names[kind-NodeBlock]
}

func exprAndTypeNodeName(kind NodeKind) string {
	names := [...]string{
		0:                                   "CALL_EXPR",
		NodeArgList - NodeCallExpr:          "ARG_LIST",
		NodeArg - NodeCallExpr:              "ARG",
		NodeSelectorExpr - NodeCallExpr:     "SELECTOR_EXPR",
		NodeLeadingDotExpr - NodeCallExpr:   "LEADING_DOT_EXPR",
		NodeDerefExpr - NodeCallExpr:        "DEREF_EXPR",
		NodeTryExpr - NodeCallExpr:          "TRY_EXPR",
		NodeIndexExpr - NodeCallExpr:        "INDEX_EXPR",
		NodeSliceExpr - NodeCallExpr:        "SLICE_EXPR",
		NodeTypeInstExpr - NodeCallExpr:     "TYPE_INST_EXPR",
		NodeArrayLitExpr - NodeCallExpr:     "ARRAY_LIT_EXPR",
		NodeFuncLitExpr - NodeCallExpr:      "FUNC_LIT_EXPR",
		NodeCaptureList - NodeCallExpr:      "CAPTURE_LIST",
		NodeCaptureItem - NodeCallExpr:      "CAPTURE_ITEM",
		NodeSwitchExpr - NodeCallExpr:       "SWITCH_EXPR",
		NodeIfExpr - NodeCallExpr:           "IF_EXPR",
		NodeLabeledBlockExpr - NodeCallExpr: "LABELED_BLOCK_EXPR",
		NodeIsExpr - NodeCallExpr:           "IS_EXPR",
		NodeLoopExpr - NodeCallExpr:         "LOOP_EXPR",
		NodeMacroCallExpr - NodeCallExpr:    "MACRO_CALL_EXPR",
		NodeMacroArgBinder - NodeCallExpr:   "MACRO_ARG_BINDER",
		NodeQuoteExpr - NodeCallExpr:        "QUOTE_EXPR",
		NodeMetaVarExpr - NodeCallExpr:      "META_VAR_EXPR",
		NodeBinaryExpr - NodeCallExpr:       "BINARY_EXPR",
		NodeUnaryExpr - NodeCallExpr:        "UNARY_EXPR",
		NodeParenExpr - NodeCallExpr:        "PAREN_EXPR",
		NodeTupleExpr - NodeCallExpr:        "TUPLE_EXPR",
		NodeRangeExpr - NodeCallExpr:        "RANGE_EXPR",
		NodeIdentExpr - NodeCallExpr:        "IDENT_EXPR",
		NodeLiteralExpr - NodeCallExpr:      "LITERAL_EXPR",
		NodeNamedType - NodeCallExpr:        "NAMED_TYPE",
		NodeSliceType - NodeCallExpr:        "SLICE_TYPE",
		NodeArrayType - NodeCallExpr:        "ARRAY_TYPE",
		NodePointerType - NodeCallExpr:      "POINTER_TYPE",
		NodeMultiPointerType - NodeCallExpr: "MULTI_POINTER_TYPE",
		NodeDynTraitType - NodeCallExpr:     "DYN_TRAIT_TYPE",
		NodeConstArgType - NodeCallExpr:     "CONST_ARG_TYPE",
		NodeFuncType - NodeCallExpr:         "FUNC_TYPE",
		NodeTupleType - NodeCallExpr:        "TUPLE_TYPE",
		NodeCapturingType - NodeCallExpr:    "CAPTURING_TYPE",
		NodeCaptureSet - NodeCallExpr:       "CAPTURE_SET",
		NodeTypeArgList - NodeCallExpr:      "TYPE_ARG_LIST",
	}

	return names[kind-NodeCallExpr]
}
