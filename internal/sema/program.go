package sema

import (
	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

// CallKind classifies what a resolved CallExpr invokes.
type CallKind uint8

const (
	// CallInvalid indicates a call that failed semantic validation.
	CallInvalid CallKind = iota
	// CallFunc invokes a user-defined or std function or method.
	CallFunc
	// CallBuiltin invokes a primitive function in the virtual `builtin` module or universe.
	CallBuiltin
	// CallStructCtor constructs a struct value from named field arguments.
	CallStructCtor
	// CallEnumCtor constructs an enum variant value with payload fields.
	CallEnumCtor
	// CallIntCast explicitly converts an integer value to another integer type losslessly.
	CallIntCast
	// CallDistinctCast explicitly converts between a distinct type and its underlying type.
	CallDistinctCast
	// CallIndirect invokes a function pointer or closure value.
	CallIndirect
	// CallTraitMethod invokes a trait method (statically dispatched on monomorphized receiver/target type).
	CallTraitMethod
)

// CallInfo records the resolved target and generic instantiation for a CallExpr.
type CallInfo struct {
	Kind          CallKind
	Target        *Symbol
	TargetType    *Type
	Builtin       BuiltinID
	TypeArgs      []*Type
	ImplTypeArgs  []*Type
	Instantiation InstantiationID
	ReturnType    *Type
	Receiver      ast.Expr
	AutoAddr      bool
	AutoDeref     bool
	EnumVariant   *VariantInfo
	Trait         *TraitInfo
	TraitMethod   string
	TraitSelfType *Type
}

// TraitOpInfo records a trait-dispatched binary operator (`<`, `<=`, `>`, `>=`, `==`, `!=`).
type TraitOpInfo struct {
	Trait      *TraitInfo
	MethodName string
	SelfType   *Type
	Op         ast.BinaryOp
}

// ClosureInfo records semantic metadata for a single anonymous function / closure literal.
type ClosureInfo struct {
	Expr       *ast.FuncLitExpr
	FuncInfo   *FuncInfo
	Captures   []*CaptureInfo
	Type       *Type
}

// BuiltinTraits holds references to universe-defined ordering/equality traits and types.
type BuiltinTraits struct {
	Ordering  *Type
	PartialEq *TraitInfo
	Eq        *TraitInfo
	PartialOrd *TraitInfo
	Ord       *TraitInfo
}

// Instantiation records a concrete monomorphization of a generic function requested by call sites.
type Instantiation struct {
	ID       InstantiationID
	Func     *Symbol
	TypeArgs []*Type
	CallSpan source.Span
}

// FuncInfo records semantic metadata for a single function or method declaration.
type FuncInfo struct {
	Symbol       *Symbol
	Decl         *ast.FunctionDecl
	Params       []*Symbol
	Captures     []*Symbol
	OwnerImpl    *ImplInfo
	IsClosure    bool
	ClosureLit   *ast.FuncLitExpr
	IsExtern     bool
	ExternSymbol string
}

// AsmImportInfo records a resolved `import asm` block and its external assembly file path.
type AsmImportInfo struct {
	SourcePath string
	Alias      string
	ModuleID   ModuleID
	OwnerDir   string
	Decl       *ast.ImportAsmDecl
}

// TypeInfo maps AST nodes within a single module to their resolved types, symbols, and call targets.
type TypeInfo struct {
	ExprTypes      map[ast.Expr]*Type
	TypeExprTypes  map[ast.TypeExpr]*Type
	Defs           map[ast.Node]*Symbol
	Uses           map[ast.Expr]*Symbol
	Calls           map[*ast.CallExpr]*CallInfo
	NegIntLits      map[*ast.UnaryExpr]int64
	EnumValues      map[ast.Expr]*VariantInfo
	Closures       map[*ast.FuncLitExpr]*ClosureInfo
	TraitOps       map[*ast.BinaryExpr]*TraitOpInfo
	PatternEnums   map[*ast.Pattern]*VariantInfo
	PatternBindings map[*ast.Pattern]*Symbol
	ForInElemTypes map[*ast.ForInStmt]*Type
	ForInIterNext  map[*ast.ForInStmt]*CallInfo
	TryKinds       map[*ast.TryExpr]*Type
}

func newTypeInfo() *TypeInfo {
	return &TypeInfo{
		ExprTypes:       make(map[ast.Expr]*Type),
		TypeExprTypes:   make(map[ast.TypeExpr]*Type),
		Defs:            make(map[ast.Node]*Symbol),
		Uses:            make(map[ast.Expr]*Symbol),
		Calls:           make(map[*ast.CallExpr]*CallInfo),
		NegIntLits:      make(map[*ast.UnaryExpr]int64),
		EnumValues:      make(map[ast.Expr]*VariantInfo),
		Closures:        make(map[*ast.FuncLitExpr]*ClosureInfo),
		TraitOps:        make(map[*ast.BinaryExpr]*TraitOpInfo),
		PatternEnums:    make(map[*ast.Pattern]*VariantInfo),
		PatternBindings: make(map[*ast.Pattern]*Symbol),
		ForInElemTypes:  make(map[*ast.ForInStmt]*Type),
		ForInIterNext:   make(map[*ast.ForInStmt]*CallInfo),
		TryKinds:        make(map[*ast.TryExpr]*Type),
	}
}

// Module holds the resolved declarations, scopes, and type annotations of a single source module.
type Module struct {
	ID         ModuleID
	Path       string
	File       *source.File
	AST        *ast.File
	Scope      *Scope
	Imports    map[string]ModuleID
	AsmImports []*AsmImportInfo
	Globals    []*Symbol
	Funcs      []*FuncInfo
	TypeDecls  []*Symbol
	Traits     []*TraitInfo
	Impls      []*ImplInfo
	Info       *TypeInfo
}

// Program is the complete result of semantic analysis across an entry module and all its dependencies.
type Program struct {
	Entry          ModuleID
	Modules        []*Module
	ModulesByID    map[ModuleID]*Module
	Types          *TypeTable
	BuiltinTraits  *BuiltinTraits
	Impls          []*ImplInfo
	Instantiations []*Instantiation
}

// EntryModule returns the resolved entry module of program, or nil if unavailable.
func (program *Program) EntryModule() *Module {
	if program == nil {
		return nil
	}

	return program.ModulesByID[program.Entry]
}

// ModuleByPath returns the loaded module matching path, or (nil, false) if not loaded.
func (program *Program) ModuleByPath(path string) (*Module, bool) {
	if program == nil {
		return nil, false
	}

	for _, mod := range program.Modules {
		if mod.Path == path {
			return mod, true
		}
	}

	return nil, false
}

// LookupTraitImpl finds a concrete `implement Trait for Type` matching (traitInfo, concreteType).
func (program *Program) LookupTraitImpl(traitInfo *TraitInfo, concreteType *Type) (*ImplInfo, map[*Type]*Type) {
	if program == nil || traitInfo == nil || concreteType == nil {
		return nil, nil
	}

	for _, impl := range program.Impls {
		if impl.Trait != traitInfo {
			continue
		}

		if program.Types.Identical(impl.Target, concreteType) {
			return impl, nil
		}

		if len(impl.TypeParams) > 0 {
			bindings := make(map[*Type]*Type)
			if matchTypePattern(program.Types, impl.Target, concreteType, bindings) {
				return impl, bindings
			}
		}
	}

	return nil, nil
}

// LookupInherentMethod finds a method defined in an inherent `implement Target` block.
func (program *Program) LookupInherentMethod(
	concreteType *Type,
	methodName string,
) (*Symbol, *ImplInfo, map[*Type]*Type) {
	if program == nil || concreteType == nil {
		return nil, nil, nil
	}

	for _, impl := range program.Impls {
		if impl.Trait != nil {
			continue
		}

		sym, found := impl.Methods[methodName]
		if !found {
			continue
		}

		if program.Types.Identical(impl.Target, concreteType) {
			return sym, impl, nil
		}

		if len(impl.TypeParams) > 0 {
			bindings := make(map[*Type]*Type)
			if matchTypePattern(program.Types, impl.Target, concreteType, bindings) {
				return sym, impl, bindings
			}
		}
	}

	return nil, nil, nil
}

func matchTypePattern(types *TypeTable, pattern, actual *Type, bindings map[*Type]*Type) bool {
	if pattern == nil || actual == nil {
		return false
	}

	if pattern.Kind == TypeTypeParam {
		if existing, ok := bindings[pattern]; ok {
			return types.Identical(existing, actual)
		}

		bindings[pattern] = actual

		return true
	}

	if pattern.Kind != actual.Kind {
		return false
	}

	return matchCompoundTypePattern(types, pattern, actual, bindings)
}

func matchCompoundTypePattern(types *TypeTable, pattern, actual *Type, bindings map[*Type]*Type) bool {
	switch pattern.Kind {
	case TypeSlice:
		return matchSlicePattern(types, pattern, actual, bindings)
	case TypeArray:
		return matchArrayPattern(types, pattern, actual, bindings)
	case TypePointer:
		return matchPointerPattern(types, pattern, actual, bindings)
	case TypeStruct:
		return matchStructPattern(types, pattern.Struct, actual.Struct, bindings)
	case TypeEnum:
		return matchEnumPattern(types, pattern.Enum, actual.Enum, bindings)
	case TypeInvalid, TypeVoid, TypeBool, TypeInt, TypeFloat,
		TypeDistinct, TypeFunc, TypeTypeParam, TypeTrait, TypeModule, TypeMeta:
		return types.Identical(pattern, actual)
	}

	return types.Identical(pattern, actual)
}

func matchSlicePattern(types *TypeTable, pattern, actual *Type, bindings map[*Type]*Type) bool {
	return pattern.SliceConst == actual.SliceConst &&
		matchTypePattern(types, pattern.SliceElem, actual.SliceElem, bindings)
}

func matchArrayPattern(types *TypeTable, pattern, actual *Type, bindings map[*Type]*Type) bool {
	return pattern.ArrayLen == actual.ArrayLen &&
		matchTypePattern(types, pattern.ArrayElem, actual.ArrayElem, bindings)
}

func matchPointerPattern(types *TypeTable, pattern, actual *Type, bindings map[*Type]*Type) bool {
	return pattern.PtrConst == actual.PtrConst &&
		matchTypePattern(types, pattern.PtrElem, actual.PtrElem, bindings)
}

func matchStructPattern(types *TypeTable, pattern, actual *StructInfo, bindings map[*Type]*Type) bool {
	if pattern == nil || actual == nil || pattern.Origin != actual.Origin {
		return false
	}

	if len(pattern.TypeArgs) != len(actual.TypeArgs) {
		return false
	}

	for idx := range pattern.TypeArgs {
		if !matchTypePattern(types, pattern.TypeArgs[idx], actual.TypeArgs[idx], bindings) {
			return false
		}
	}

	return true
}

func matchEnumPattern(types *TypeTable, pattern, actual *EnumInfo, bindings map[*Type]*Type) bool {
	if pattern == nil || actual == nil || pattern.Origin != actual.Origin {
		return false
	}

	if len(pattern.TypeArgs) != len(actual.TypeArgs) {
		return false
	}

	for idx := range pattern.TypeArgs {
		if !matchTypePattern(types, pattern.TypeArgs[idx], actual.TypeArgs[idx], bindings) {
			return false
		}
	}

	return true
}
