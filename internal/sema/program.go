package sema

import (
	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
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
	// CallFloatCast explicitly converts a numeric value to a floating-point type (`Float32`/`Float64`).
	CallFloatCast
	// CallVoidLit constructs the zero-sized `Void()` unit value.
	CallVoidLit
	// CallDistinctCast explicitly converts between a distinct type and its underlying type.
	CallDistinctCast
	// CallIndirect invokes a function pointer or closure value.
	CallIndirect
	// CallTraitMethod invokes a trait method (statically dispatched on monomorphized receiver/target type).
	CallTraitMethod
	// CallDynMethod invokes a trait method dynamically through a `*dyn Trait` vtable.
	CallDynMethod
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
	TraitArgs     []*Type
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

// BuiltinTraits holds references to universe-defined ordering/equality/marker traits and types.
type BuiltinTraits struct {
	Ordering   *Type
	PartialEq  *TraitInfo
	Eq         *TraitInfo
	PartialOrd *TraitInfo
	Ord        *TraitInfo
	From       *TraitInfo
	Index      *TraitInfo
	IndexMut   *TraitInfo
	Callable   *TraitInfo
	Send       *TraitInfo
	Sync       *TraitInfo
	Sized      *TraitInfo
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
	ExternABI    string
	ExternSymbol string
	IsVariadic    bool
	CanIgnoreUse  bool
	IsTest        bool
	ExpectTrap    bool
	ExpectTrapMsg string
	IsBench       bool
	IsFuzz        bool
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
	ExprTypes        map[ast.Expr]*Type
	TypeExprTypes    map[ast.TypeExpr]*Type
	TypeExprCaptures map[ast.TypeExpr]*CaptureSet
	Defs           map[ast.Node]*Symbol
	Uses           map[ast.Expr]*Symbol
	Calls           map[*ast.CallExpr]*CallInfo
	NegIntLits      map[*ast.UnaryExpr]int64
	EnumValues      map[ast.Expr]*VariantInfo
	Closures       map[*ast.FuncLitExpr]*ClosureInfo
	TraitOps       map[*ast.BinaryExpr]*TraitOpInfo
	PatternEnums    map[*ast.Pattern]*VariantInfo
	PatternStructs  map[*ast.Pattern]*StructInfo
	PatternBindings map[*ast.Pattern]*Symbol
	DiscardStmts    map[*ast.AssignStmt]bool
	DynCoercions    map[ast.Expr]*Type
	ForInElemTypes  map[*ast.ForInStmt]*Type
	ForInIterNext   map[*ast.ForInStmt]*CallInfo
	TryKinds        map[*ast.TryExpr]*Type
	TryFromCalls    map[*ast.TryExpr]*CallInfo
	IndexCalls     map[*ast.IndexExpr]*CallInfo
	IndexMutCalls  map[*ast.IndexExpr]*CallInfo
	BreakValueSyms map[*ast.BreakStmt]*Symbol
}

func newTypeInfo() *TypeInfo {
	return &TypeInfo{
		ExprTypes:        make(map[ast.Expr]*Type),
		TypeExprTypes:    make(map[ast.TypeExpr]*Type),
		TypeExprCaptures: make(map[ast.TypeExpr]*CaptureSet),
		Defs:            make(map[ast.Node]*Symbol),
		Uses:            make(map[ast.Expr]*Symbol),
		Calls:           make(map[*ast.CallExpr]*CallInfo),
		NegIntLits:      make(map[*ast.UnaryExpr]int64),
		EnumValues:      make(map[ast.Expr]*VariantInfo),
		Closures:        make(map[*ast.FuncLitExpr]*ClosureInfo),
		TraitOps:        make(map[*ast.BinaryExpr]*TraitOpInfo),
		PatternEnums:    make(map[*ast.Pattern]*VariantInfo),
		PatternStructs:  make(map[*ast.Pattern]*StructInfo),
		PatternBindings: make(map[*ast.Pattern]*Symbol),
		DiscardStmts:    make(map[*ast.AssignStmt]bool),
		DynCoercions:    make(map[ast.Expr]*Type),
		ForInElemTypes:  make(map[*ast.ForInStmt]*Type),
		ForInIterNext:   make(map[*ast.ForInStmt]*CallInfo),
		TryKinds:        make(map[*ast.TryExpr]*Type),
		TryFromCalls:    make(map[*ast.TryExpr]*CallInfo),
		IndexCalls:      make(map[*ast.IndexExpr]*CallInfo),
		IndexMutCalls:   make(map[*ast.IndexExpr]*CallInfo),
		BreakValueSyms:  make(map[*ast.BreakStmt]*Symbol),
	}
}

// Module holds the resolved declarations, scopes, and type annotations of a single source module.
type Module struct {
	ID         ModuleID
	Path       string
	File       *source.File
	AST        *ast.File
	Scope      *Scope
	Imports           map[string]ModuleID
	Reexports         map[string]ModuleID
	ReexportSymbols   map[string]*Symbol
	UsedImportAliases map[string]bool
	DocComment        string
	AsmImports        []*AsmImportInfo
	Globals    []*Symbol
	Funcs      []*FuncInfo
	TypeDecls  []*Symbol
	Traits     []*TraitInfo
	Impls      []*ImplInfo
	Info       *TypeInfo
}

// Program is the complete result of semantic analysis across an entry module and all its dependencies.
type Program struct {
	Entry            ModuleID
	Target           target.Spec
	Modules          []*Module
	ModulesByID      map[ModuleID]*Module
	Types            *TypeTable
	BuiltinTraits    *BuiltinTraits
	Impls            []*ImplInfo
	Instantiations   []*Instantiation
	traitImplIndex   map[*TraitInfo][]*ImplInfo
	indexedTraits    []*TraitInfo
	traitMethodIndex map[string][]*ImplInfo
	inherentIndex    map[string][]*ImplInfo
	indexedImplCount int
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
	return program.lookupTraitImplWithArgs(traitInfo, nil, concreteType, 0)
}

// LookupTraitImplWithArgs finds a concrete `implement Trait<Args...> for Type`
// matching (traitInfo, traitArgs, concreteType).
func (program *Program) LookupTraitImplWithArgs(
	traitInfo *TraitInfo,
	traitArgs []*Type,
	concreteType *Type,
) (*ImplInfo, map[*Type]*Type) {
	return program.lookupTraitImplWithArgs(traitInfo, traitArgs, concreteType, 0)
}

// LookupInherentMethod finds a method defined in an inherent `implement Target` block.
func (program *Program) LookupInherentMethod(
	concreteType *Type,
	methodName string,
) (*Symbol, *ImplInfo, map[*Type]*Type) {
	if program == nil || concreteType == nil {
		return nil, nil, nil
	}

	program.syncImplIndex()

	for _, impl := range program.inherentIndex[methodName] {
		sym, found := impl.Methods[methodName]
		if !found {
			continue
		}

		bindings, matched := program.matchImplTargetAndArgs(impl, nil, concreteType)
		if !matched {
			continue
		}

		if !program.implBoundsSatisfied(impl, bindings, 1) {
			continue
		}

		return sym, impl, bindings
	}

	return nil, nil, nil
}

const maxImplBoundCheckDepth = 16

func (program *Program) syncImplIndex() {
	if program == nil || program.indexedImplCount >= len(program.Impls) {
		return
	}

	program.ensureImplIndexMaps()

	for idx := program.indexedImplCount; idx < len(program.Impls); idx++ {
		program.indexSingleImpl(program.Impls[idx])
	}

	program.indexedImplCount = len(program.Impls)
}

func (program *Program) ensureImplIndexMaps() {
	if program.traitImplIndex == nil {
		program.traitImplIndex = make(map[*TraitInfo][]*ImplInfo)
	}

	if program.traitMethodIndex == nil {
		program.traitMethodIndex = make(map[string][]*ImplInfo)
	}

	if program.inherentIndex == nil {
		program.inherentIndex = make(map[string][]*ImplInfo)
	}
}

func (program *Program) indexSingleImpl(impl *ImplInfo) {
	if impl.Trait != nil {
		if _, seen := program.traitImplIndex[impl.Trait]; !seen {
			program.indexedTraits = append(program.indexedTraits, impl.Trait)
		}

		program.traitImplIndex[impl.Trait] = append(program.traitImplIndex[impl.Trait], impl)

		for methodName := range impl.Methods {
			program.traitMethodIndex[methodName] = append(program.traitMethodIndex[methodName], impl)
		}

		return
	}

	for methodName := range impl.Methods {
		program.inherentIndex[methodName] = append(program.inherentIndex[methodName], impl)
	}
}

func (program *Program) lookupTraitImplWithArgs(
	traitInfo *TraitInfo,
	traitArgs []*Type,
	concreteType *Type,
	depth int,
) (*ImplInfo, map[*Type]*Type) {
	if program == nil || traitInfo == nil || concreteType == nil || depth > maxImplBoundCheckDepth {
		return nil, nil
	}

	program.syncImplIndex()

	for _, impl := range program.traitImplIndex[traitInfo] {
		bindings, matched := program.matchImplTargetAndArgs(impl, traitArgs, concreteType)
		if !matched {
			continue
		}

		if !program.implBoundsSatisfied(impl, bindings, depth+1) {
			continue
		}

		return impl, bindings
	}

	return nil, nil
}

func (program *Program) matchImplTargetAndArgs(
	impl *ImplInfo,
	traitArgs []*Type,
	concreteType *Type,
) (map[*Type]*Type, bool) {
	if len(impl.TypeParams) == 0 {
		if !program.Types.Identical(impl.Target, concreteType) {
			return nil, false
		}

		if len(traitArgs) > 0 && !program.typeSlicesIdentical(impl.TraitArgs, traitArgs) {
			return nil, false
		}

		return nil, true
	}

	bindings := make(map[*Type]*Type)
	if !matchTypePattern(program.Types, impl.Target, concreteType, bindings) {
		return nil, false
	}

	if len(traitArgs) > 0 {
		if len(impl.TraitArgs) != len(traitArgs) {
			return nil, false
		}

		for idx := range traitArgs {
			if !matchTypePattern(program.Types, impl.TraitArgs[idx], traitArgs[idx], bindings) {
				return nil, false
			}
		}
	}

	return bindings, true
}

func (program *Program) typeSlicesIdentical(left, right []*Type) bool {
	if len(left) != len(right) {
		return false
	}

	for idx := range left {
		if !program.Types.Identical(left[idx], right[idx]) {
			return false
		}
	}

	return true
}

func (program *Program) implBoundsSatisfied(impl *ImplInfo, bindings map[*Type]*Type, depth int) bool {
	if impl == nil || len(impl.Bounds) == 0 {
		return true
	}

	if depth > maxImplBoundCheckDepth {
		return false
	}

	for typeParam, boundList := range impl.Bounds {
		if !program.typeParamBoundsSatisfied(typeParam, boundList, bindings, depth) {
			return false
		}
	}

	return true
}

func (program *Program) typeParamBoundsSatisfied(
	typeParam *Type,
	boundList []*TraitBoundInfo,
	bindings map[*Type]*Type,
	depth int,
) bool {
	concrete, ok := bindings[typeParam]
	if !ok || concrete == nil {
		return false
	}

	if concrete.IsInvalid() || concrete.ContainsTypeParam() {
		return true
	}

	for _, bound := range boundList {
		if !program.typeSatisfiesBoundDepth(concrete, bound, bindings, depth) {
			return false
		}
	}

	return true
}

func (program *Program) typeSatisfiesBoundDepth(
	concrete *Type,
	bound *TraitBoundInfo,
	bindings map[*Type]*Type,
	depth int,
) bool {
	if bound == nil || bound.Trait == nil {
		return true
	}

	if program.primitiveHasTrait(concrete, bound.Trait) {
		return true
	}

	subArgs := make([]*Type, len(bound.TypeArgs))
	for idx, arg := range bound.TypeArgs {
		subArgs[idx] = program.Types.Substitute(arg, bindings)
	}

	impl, implBindings := program.lookupTraitImplWithArgs(bound.Trait, subArgs, concrete, depth)
	if impl == nil {
		return false
	}

	for assocName, rawWant := range bound.AssocConstraints {
		wantType := program.Types.Substitute(rawWant, bindings)

		actualAssoc, ok := impl.AssocTypes[assocName]
		if !ok {
			return false
		}

		resolved := program.Types.Substitute(actualAssoc, implBindings)
		if !program.Types.Identical(wantType, resolved) {
			return false
		}
	}

	return true
}

func (program *Program) primitiveHasTrait(typ *Type, targetTrait *TraitInfo) bool {
	builtins := program.BuiltinTraits
	if builtins == nil || typ == nil {
		return false
	}

	if typ.Kind == TypeFloat {
		return targetTrait == builtins.PartialEq || targetTrait == builtins.PartialOrd
	}

	if typ.Kind == TypeInt || typ.Kind == TypeBool || typ == builtins.Ordering {
		return isBuiltinOrderingOrEqTrait(builtins, targetTrait)
	}

	return false
}

func isBuiltinOrderingOrEqTrait(builtins *BuiltinTraits, targetTrait *TraitInfo) bool {
	return targetTrait == builtins.PartialEq || targetTrait == builtins.Eq ||
		targetTrait == builtins.PartialOrd || targetTrait == builtins.Ord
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
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat,
		TypeDistinct, TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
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
