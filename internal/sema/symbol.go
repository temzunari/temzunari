package sema

import (
	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

// ModuleID uniquely identifies a loaded module within a Program.
type ModuleID uint32

const (
	// NoModuleID represents the absence of a valid module reference.
	NoModuleID ModuleID = 0
	// BuiltinModuleID is the reserved ID for the virtual `builtin` module.
	BuiltinModuleID ModuleID = 1
)

// IsValid reports whether id references a real module.
func (id ModuleID) IsValid() bool {
	return id != NoModuleID
}

// SymbolID uniquely identifies a resolved declaration within a Program.
type SymbolID uint32

// NoSymbolID represents the absence of a resolved symbol.
const NoSymbolID SymbolID = 0

// InstantiationID uniquely identifies a concrete monomorphization of a generic function.
type InstantiationID uint32

// NoInstantiationID indicates a non-generic call or unresolved instantiation.
const NoInstantiationID InstantiationID = 0

// BuiltinID identifies a compiler primitive exposed by the virtual `builtin` module or universe.
type BuiltinID uint8

const (
	// BuiltinNone indicates a non-builtin symbol.
	BuiltinNone BuiltinID = iota
	// BuiltinLen represents universe `len<T>(value: ...): USize`.
	BuiltinLen
	// BuiltinSizeOf represents `builtin.size_of<T>(): USize`.
	BuiltinSizeOf
	// BuiltinAlignOf represents `builtin.align_of<T>(): USize`.
	BuiltinAlignOf
	// BuiltinSyscall0 represents `builtin.syscall0(num: USize): ISize`.
	BuiltinSyscall0
	// BuiltinSyscall1 represents `builtin.syscall1(num: USize, a1: USize): ISize`.
	BuiltinSyscall1
	// BuiltinSyscall2 represents `builtin.syscall2(num: USize, a1: USize, a2: USize): ISize`.
	BuiltinSyscall2
	// BuiltinSyscall3 represents `builtin.syscall3(num: USize, a1: USize, a2: USize, a3: USize): ISize`.
	BuiltinSyscall3
	// BuiltinSyscall4 represents `builtin.syscall4(num: USize, a1: USize, a2: USize, a3: USize, a4: USize): ISize`.
	BuiltinSyscall4
	// BuiltinSyscall5 represents `builtin.syscall5(num, a1..a5): ISize`.
	BuiltinSyscall5
	// BuiltinSyscall6 represents `builtin.syscall6(num, a1..a6): ISize`.
	BuiltinSyscall6
	// BuiltinSlicePtr represents `builtin.slice_ptr<T>(slice: []const T): USize`.
	BuiltinSlicePtr
	// BuiltinSliceFromRaw represents `builtin.slice_from_raw<T>(ptr: USize, len: USize): []T`.
	BuiltinSliceFromRaw
	// BuiltinTrap represents `builtin.trap(message: []const Byte)`.
	BuiltinTrap
	// BuiltinIntTryFrom represents `IntType.try_from(value: x): Option<IntType>`.
	BuiltinIntTryFrom
	// BuiltinIntTruncate represents `IntType.truncate(value: x): IntType`.
	BuiltinIntTruncate
	// BuiltinIntBitCast represents `IntType.bit_cast(value: x): IntType`.
	BuiltinIntBitCast
	// BuiltinIntWrappingAdd represents `x.wrapping_add(other: y)`.
	BuiltinIntWrappingAdd
	// BuiltinIntWrappingSub represents `x.wrapping_sub(other: y)`.
	BuiltinIntWrappingSub
	// BuiltinIntWrappingMul represents `x.wrapping_mul(other: y)`.
	BuiltinIntWrappingMul
	// BuiltinIntSaturatingAdd represents `x.saturating_add(other: y)`.
	BuiltinIntSaturatingAdd
	// BuiltinIntSaturatingSub represents `x.saturating_sub(other: y)`.
	BuiltinIntSaturatingSub
	// BuiltinIntCheckedAdd represents `x.checked_add(other: y): Option<T>`.
	BuiltinIntCheckedAdd
	// BuiltinIntCheckedSub represents `x.checked_sub(other: y): Option<T>`.
	BuiltinIntCheckedSub
	// BuiltinIntCheckedMul represents `x.checked_mul(other: y): Option<T>`.
	BuiltinIntCheckedMul
	// BuiltinPrimCompare represents built-in `Ord.compare` on primitive ordered types.
	BuiltinPrimCompare
	// BuiltinPrimEq represents built-in `PartialEq.eq` on primitive types.
	BuiltinPrimEq
)

// String returns the canonical builtin function name for id.
func (id BuiltinID) String() string {
	names := [...]string{
		BuiltinNone:             "",
		BuiltinLen:              "len",
		BuiltinSizeOf:           "size_of",
		BuiltinAlignOf:          "align_of",
		BuiltinSyscall0:         "syscall0",
		BuiltinSyscall1:         "syscall1",
		BuiltinSyscall2:         "syscall2",
		BuiltinSyscall3:         "syscall3",
		BuiltinSyscall4:         "syscall4",
		BuiltinSyscall5:         "syscall5",
		BuiltinSyscall6:         "syscall6",
		BuiltinSlicePtr:         "slice_ptr",
		BuiltinSliceFromRaw:     "slice_from_raw",
		BuiltinTrap:             "trap",
		BuiltinIntTryFrom:       "try_from",
		BuiltinIntTruncate:      "truncate",
		BuiltinIntBitCast:       "bit_cast",
		BuiltinIntWrappingAdd:   "wrapping_add",
		BuiltinIntWrappingSub:   "wrapping_sub",
		BuiltinIntWrappingMul:   "wrapping_mul",
		BuiltinIntSaturatingAdd: "saturating_add",
		BuiltinIntSaturatingSub: "saturating_sub",
		BuiltinIntCheckedAdd:    "checked_add",
		BuiltinIntCheckedSub:    "checked_sub",
		BuiltinIntCheckedMul:    "checked_mul",
		BuiltinPrimCompare:      "compare",
		BuiltinPrimEq:           "eq",
	}

	if int(id) >= len(names) {
		return ""
	}

	return names[id]
}

// SymbolKind classifies what a Symbol represents.
type SymbolKind uint8

const (
	// SymModule represents an imported module alias binding.
	SymModule SymbolKind = iota
	// SymType represents a primitive or user-defined type binding.
	SymType
	// SymTypeParam represents a generic type parameter binding.
	SymTypeParam
	// SymTrait represents a trait declaration.
	SymTrait
	// SymFunc represents a user-defined or std function or method declaration.
	SymFunc
	// SymBuiltinFunc represents a primitive function in the virtual `builtin` module or universe.
	SymBuiltinFunc
	// SymVar represents a mutable variable (`var`).
	SymVar
	// SymConst represents an immutable constant (`const`).
	SymConst
	// SymParam represents an immutable function parameter.
	SymParam
	// SymField represents a struct field declaration.
	SymField
	// SymVariant represents an enum variant constructor or value.
	SymVariant
)

// Symbol represents a single resolved named entity in a Temzunari program.
type Symbol struct {
	ID           SymbolID
	Kind         SymbolKind
	Name         string
	Module       ModuleID
	Public       bool
	Mutable      bool
	Type         *Type
	Span         source.Span
	Decl         ast.Node
	IsGlobal     bool
	IsExtern     bool
	ExternSymbol string
	Builtin      BuiltinID
	TargetModule ModuleID
	IsConstFunc  bool
	OwnerImpl    *ImplInfo
}

// Scope represents a lexical scope mapping identifier names to Symbols.
type Scope struct {
	parent  *Scope
	symbols map[string]*Symbol
	order   []*Symbol
}

// NewScope creates a child lexical scope nested under parent (or a root scope if parent is nil).
func NewScope(parent *Scope) *Scope {
	return &Scope{
		parent:  parent,
		symbols: make(map[string]*Symbol),
		order:   nil,
	}
}

// Parent returns the enclosing lexical scope, or nil for the root scope.
func (scope *Scope) Parent() *Scope {
	if scope == nil {
		return nil
	}

	return scope.parent
}

// Define inserts sym into scope. If a symbol with the same name already exists in scope,
// Define leaves scope unchanged and returns the existing symbol and false.
func (scope *Scope) Define(sym *Symbol) (*Symbol, bool) {
	if existing, exists := scope.symbols[sym.Name]; exists {
		return existing, false
	}

	scope.symbols[sym.Name] = sym
	scope.order = append(scope.order, sym)

	return nil, true
}

// LookupLocal looks up name only in scope without traversing parent scopes.
func (scope *Scope) LookupLocal(name string) (*Symbol, bool) {
	if scope == nil {
		return nil, false
	}

	sym, ok := scope.symbols[name]

	return sym, ok
}

// Lookup searches for name in scope and then recursively in enclosing scopes.
func (scope *Scope) Lookup(name string) (*Symbol, bool) {
	for current := scope; current != nil; current = current.parent {
		if sym, ok := current.symbols[name]; ok {
			return sym, true
		}
	}

	return nil, false
}

// Symbols returns all symbols defined directly in scope in declaration order.
func (scope *Scope) Symbols() []*Symbol {
	if scope == nil {
		return nil
	}

	return scope.order
}
