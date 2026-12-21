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
	// BuiltinMultiFromSingle converts `*T` to `[*]T` (or `*const T` to `[*]const T`).
	BuiltinMultiFromSingle
	// BuiltinPtrFromAddr converts a `USize` address into `[*]T`.
	BuiltinPtrFromAddr
	// BuiltinPtrToAddr converts `[*]const T` or `*const T` into `USize`.
	BuiltinPtrToAddr
	// BuiltinTypeInfo returns compile-time type reflection metadata for `T`.
	BuiltinTypeInfo
	// BuiltinVolatileLoad performs a volatile memory load from `*const T`.
	BuiltinVolatileLoad
	// BuiltinVolatileStore performs a volatile memory store to `*T`.
	BuiltinVolatileStore
	// BuiltinAtomicLoad performs an atomic load with RC11 ordering.
	BuiltinAtomicLoad
	// BuiltinAtomicStore performs an atomic store with RC11 ordering.
	BuiltinAtomicStore
	// BuiltinAtomicRmwAdd performs an atomic fetch-add.
	BuiltinAtomicRmwAdd
	// BuiltinAtomicRmwSub performs an atomic fetch-sub.
	BuiltinAtomicRmwSub
	// BuiltinAtomicRmwAnd performs an atomic fetch-and.
	BuiltinAtomicRmwAnd
	// BuiltinAtomicRmwOr performs an atomic fetch-or.
	BuiltinAtomicRmwOr
	// BuiltinAtomicRmwXor performs an atomic fetch-xor.
	BuiltinAtomicRmwXor
	// BuiltinAtomicXchg performs an atomic exchange.
	BuiltinAtomicXchg
	// BuiltinAtomicCmpXchg performs an atomic compare-and-exchange.
	BuiltinAtomicCmpXchg
	// BuiltinAtomicFence emits an RC11 atomic memory fence.
	BuiltinAtomicFence
	// BuiltinF64ToBits bitcasts Float64 to UInt64.
	BuiltinF64ToBits
	// BuiltinF64FromBits bitcasts UInt64 to Float64.
	BuiltinF64FromBits
	// BuiltinF32ToBits bitcasts Float32 to UInt32.
	BuiltinF32ToBits
	// BuiltinF32FromBits bitcasts UInt32 to Float32.
	BuiltinF32FromBits
	// BuiltinF64ToU64 truncates Float64 to UInt64.
	BuiltinF64ToU64
	// BuiltinF64ToI64 truncates Float64 to Int64.
	BuiltinF64ToI64
	// BuiltinF64FromU64 converts UInt64 to Float64.
	BuiltinF64FromU64
	// BuiltinF64FromI64 converts Int64 to Float64.
	BuiltinF64FromI64
	// BuiltinF64FromF32 widens Float32 to Float64.
	BuiltinF64FromF32
	// BuiltinF32FromF64 narrows Float64 to Float32.
	BuiltinF32FromF64
	// BuiltinUnsafeCellNew constructs `UnsafeCell<T>` from an initial value.
	BuiltinUnsafeCellNew
	// BuiltinUnsafeCellGet returns a mutable `*T` to the interior value of `UnsafeCell<T>`.
	BuiltinUnsafeCellGet
	// BuiltinUnsafeCellIntoInner extracts the inner `T` value from `UnsafeCell<T>`.
	BuiltinUnsafeCellIntoInner
)

// String returns the canonical builtin function name for id.
func (id BuiltinID) String() string {
	if name, ok := coreBuiltinName(id); ok {
		return name
	}

	return lowLevelBuiltinName(id)
}

func coreBuiltinName(builtinID BuiltinID) (string, bool) {
	names := [...]string{
		BuiltinNone:             "",
		BuiltinLen:              builtinNameLen,
		BuiltinSizeOf:           builtinNameSizeOf,
		BuiltinAlignOf:          builtinNameAlignOf,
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

	if int(builtinID) < len(names) {
		return names[builtinID], true
	}

	return "", false
}

func lowLevelBuiltinName(builtinID BuiltinID) string {
	names := map[BuiltinID]string{
		BuiltinMultiFromSingle: "multi_from_single",
		BuiltinPtrFromAddr:     "ptr_from_addr",
		BuiltinPtrToAddr:       "ptr_to_addr",
		BuiltinTypeInfo:        builtinNameTypeInfo,
		BuiltinVolatileLoad:    "volatile_load",
		BuiltinVolatileStore:   "volatile_store",
		BuiltinAtomicLoad:      "atomic_load",
		BuiltinAtomicStore:     "atomic_store",
		BuiltinAtomicRmwAdd:    "atomic_rmw_add",
		BuiltinAtomicRmwSub:    "atomic_rmw_sub",
		BuiltinAtomicRmwAnd:    "atomic_rmw_and",
		BuiltinAtomicRmwOr:     "atomic_rmw_or",
		BuiltinAtomicRmwXor:    "atomic_rmw_xor",
		BuiltinAtomicXchg:      "atomic_xchg",
		BuiltinAtomicCmpXchg:   "atomic_cmpxchg",
		BuiltinAtomicFence:     "atomic_fence",
		BuiltinF64ToBits:       "f64_to_bits",
		BuiltinF64FromBits:     "f64_from_bits",
		BuiltinF32ToBits:       "f32_to_bits",
		BuiltinF32FromBits:     "f32_from_bits",
		BuiltinF64ToU64:        "f64_to_u64",
		BuiltinF64ToI64:        "f64_to_i64",
		BuiltinF64FromU64:      "f64_from_u64",
		BuiltinF64FromI64:      "f64_from_i64",
		BuiltinF64FromF32:      "f64_from_f32",
		BuiltinF32FromF64:          "f32_from_f64",
		BuiltinUnsafeCellNew:       "new",
		BuiltinUnsafeCellGet:       "get",
		BuiltinUnsafeCellIntoInner: "into_inner",
	}

	return names[builtinID]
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
	ID            SymbolID
	Kind          SymbolKind
	Name          string
	Module         ModuleID
	Public         bool
	PackageVisible bool
	Mutable        bool
	Type          *Type
	Span          source.Span
	Decl          ast.Node
	IsGlobal      bool
	IsExtern      bool
	ExternSymbol  string
	Builtin       BuiltinID
	TargetModule  ModuleID
	IsConstFunc   bool
	IsThreadLocal bool
	CanIgnoreUse  bool
	OwnerImpl     *ImplInfo
	Used          bool
	DocComment    string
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
	return scope.DefineAs(sym.Name, sym)
}

// DefineAs inserts sym into scope under name. If name already exists in scope,
// DefineAs leaves scope unchanged and returns the existing symbol and false.
func (scope *Scope) DefineAs(name string, sym *Symbol) (*Symbol, bool) {
	if existing, exists := scope.symbols[name]; exists {
		return existing, false
	}

	scope.symbols[name] = sym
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
			sym.Used = true

			return sym, true
		}
	}

	return nil, false
}

// LookupReadOnly searches for name without marking the symbol as used.
func (scope *Scope) LookupReadOnly(name string) (*Symbol, bool) {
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
