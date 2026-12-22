// Package mir defines the Mid-level Intermediate Representation (MIR), a place-based
// non-SSA control-flow graph where control flow, short-circuit logic, and safety
// checks are made explicit before SSA construction.
package mir

import (
	"errors"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

// BuildMode controls safety-check insertion and optimization level across the backend.
type BuildMode uint8

const (
	// ModeDebug inserts all runtime safety checks and keeps optimizations minimal.
	ModeDebug BuildMode = iota
	// ModeReleaseSafe keeps runtime safety checks while enabling optimizations.
	ModeReleaseSafe
	// ModeReleaseFast omits runtime safety checks and enables full optimizations.
	ModeReleaseFast
)

// ChecksEnabled reports whether runtime safety assertions should be emitted for mode.
func (mode BuildMode) ChecksEnabled() bool {
	return mode == ModeDebug || mode == ModeReleaseSafe
}

// String returns the CLI flag spelling for mode.
func (mode BuildMode) String() string {
	switch mode {
	case ModeDebug:
		return "debug"
	case ModeReleaseSafe:
		return "release-safe"
	case ModeReleaseFast:
		return "release-fast"
	default:
		return "unknown"
	}
}

// ParseBuildMode parses a CLI --mode value into a BuildMode.
func ParseBuildMode(raw string) (BuildMode, error) {
	switch raw {
	case "", "debug":
		return ModeDebug, nil
	case "release-safe":
		return ModeReleaseSafe, nil
	case "release-fast":
		return ModeReleaseFast, nil
	default:
		return ModeDebug, ErrInvalidBuildMode
	}
}

// TrapCode identifies a runtime trap category matching Temzunari diagnostics.
type TrapCode uint8

const (
	// TrapNone indicates no trap.
	TrapNone TrapCode = iota
	// TrapDivByZero represents division or remainder by zero (R0001).
	TrapDivByZero
	// TrapIntOverflow represents arithmetic overflow (R0002).
	TrapIntOverflow
	// TrapIndexOutOfBounds represents slice or array bounds violation (R0003).
	TrapIndexOutOfBounds
	// TrapInvalidFormat represents an invalid format string (R0004).
	TrapInvalidFormat
	// TrapInvalidHandle represents an invalid I/O handle (R0005).
	TrapInvalidHandle
)

// Code returns the canonical diagnostic code (e.g. "R0001") for trap.
func (trap TrapCode) Code() string {
	switch trap {
	case TrapNone:
		return ""
	case TrapDivByZero:
		return "R0001"
	case TrapIntOverflow:
		return "R0002"
	case TrapIndexOutOfBounds:
		return "R0003"
	case TrapInvalidFormat:
		return "R0004"
	case TrapInvalidHandle:
		return "R0005"
	default:
		return "R9999"
	}
}

// LocalID identifies a local variable, parameter, or temporary slot inside a MIR Func.
type LocalID uint32

// BlockID identifies a basic block inside a MIR Func.
type BlockID uint32

// NoBlockID represents an unset or invalid block reference.
const NoBlockID BlockID = ^BlockID(0)

// FuncID identifies a function within a MIR Program.
type FuncID uint32

// NoFuncID marks the absence of an entry function (e.g. library crates compiled without `main`).
const NoFuncID FuncID = ^FuncID(0)

// GlobalID identifies a module-level global variable or constant within a MIR Program.
type GlobalID uint32

// NoGlobalID represents an unset global reference.
const NoGlobalID GlobalID = ^GlobalID(0)

// CastKind classifies an explicit type conversion in MIR.
type CastKind uint8

const (
	// CastIntWiden performs a lossless integer widening conversion.
	CastIntWiden CastKind = iota
	// CastIntTrunc truncates an integer to a narrower or same-width integer type.
	CastIntTrunc
	// CastBitCast reinterprets the bit pattern between same-width types.
	CastBitCast
	// CastDistinct converts between a nominal distinct type and its underlying type.
	CastDistinct
)

var (
	// ErrNilUnit indicates Build received a nil *mono.Unit.
	ErrNilUnit = errors.New("mir.Build requires a non-nil mono.Unit")
	// ErrInvalidBuildMode indicates an unrecognized build mode string.
	ErrInvalidBuildMode = errors.New("invalid build mode (expected debug, release-safe, or release-fast)")
	// ErrUnsupportedNode indicates an AST construct not yet supported by the MIR builder.
	ErrUnsupportedNode = errors.New("unsupported AST construct in MIR lowering")
	// ErrInvariant indicates a compiler invariant violation during MIR construction.
	ErrInvariant = errors.New("MIR builder invariant violated")
	// ErrVerify indicates a MIR program failed structural or type verification.
	ErrVerify = errors.New("MIR verification failed")
	// ErrEscape indicates a pointer or slice to a local stack variable escapes its function.
	ErrEscape = errors.New("local variable address escapes function")
)

// Local describes a single typed storage location inside a MIR function.
type Local struct {
	ID         LocalID
	Name       string
	Type       *sema.Type
	IsParam    bool
	IsEnvParam bool
	Mutable    bool
	AddrTaken  bool
	Span       source.Span
}

// Global describes a single module-level static variable or constant.
type Global struct {
	ID            GlobalID
	LinkName      string
	Type          *sema.Type
	Mutable       bool
	IsExtern      bool
	IsThreadLocal bool
	ExternSymbol  string
}

// ProjectionKind classifies a single step inside a Place projection chain.
type ProjectionKind uint8

const (
	// ProjField accesses a struct field by declaration index.
	ProjField ProjectionKind = iota
	// ProjDeref dereferences a pointer place.
	ProjDeref
	// ProjIndex accesses a slice or array element using IndexLocal.
	ProjIndex
	// ProjEnumField accesses a payload field of an enum variant.
	ProjEnumField
)

// Projection describes one access step on a Place.
type Projection struct {
	Kind       ProjectionKind
	FieldIndex int
	VariantTag uint16
	IndexLocal LocalID
	ResultType *sema.Type
}

// Place identifies a memory or local location that can be read from or written to.
type Place struct {
	IsGlobal    bool
	Global      GlobalID
	Local       LocalID
	Projections []Projection
}

// LocalPlace constructs a direct Place referring to local without projections.
func LocalPlace(local LocalID) Place {
	return Place{
		IsGlobal:    false,
		Global:      NoGlobalID,
		Local:       local,
		Projections: nil,
	}
}

// GlobalPlace constructs a direct Place referring to global without projections.
func GlobalPlace(global GlobalID) Place {
	return Place{
		IsGlobal:    true,
		Global:      global,
		Local:       0,
		Projections: nil,
	}
}

// OperandKind classifies an Operand value.
type OperandKind uint8

const (
	// OperandPlace reads the value currently stored in a Place.
	OperandPlace OperandKind = iota
	// OperandConstInt represents a typed integer constant.
	OperandConstInt
	// OperandConstBool represents a boolean constant.
	OperandConstBool
	// OperandConstBytes represents an immutable byte slice constant (`[]const Byte`).
	OperandConstBytes
	// OperandConstZero represents a zero-initialized value of Type.
	OperandConstZero
	// OperandConstFloat represents a typed floating-point constant.
	OperandConstFloat
	// OperandFuncAddr represents the address of a monomorphized function.
	OperandFuncAddr
)

// Operand represents a value consumed by an Rvalue or Terminator.
type Operand struct {
	Kind     OperandKind
	Place    Place
	IntVal   uint64
	FloatVal float64
	BoolVal  bool
	Bytes    []byte
	FuncID   FuncID
	Type     *sema.Type
}

// PlaceOperand creates an Operand reading from place.
func PlaceOperand(place Place, typ *sema.Type) Operand {
	return Operand{
		Kind:     OperandPlace,
		Place:    place,
		IntVal:   0,
		FloatVal: 0,
		BoolVal:  false,
		Bytes:    nil,
		FuncID:   0,
		Type:     typ,
	}
}

// IntOperand creates an integer constant Operand.
func IntOperand(val uint64, typ *sema.Type) Operand {
	return Operand{
		Kind:     OperandConstInt,
		Place:    LocalPlace(0),
		IntVal:   val,
		FloatVal: 0,
		BoolVal:  false,
		Bytes:    nil,
		FuncID:   0,
		Type:     typ,
	}
}

// BoolOperand creates a boolean constant Operand.
func BoolOperand(val bool, typ *sema.Type) Operand {
	return Operand{
		Kind:     OperandConstBool,
		Place:    LocalPlace(0),
		IntVal:   0,
		FloatVal: 0,
		BoolVal:  val,
		Bytes:    nil,
		FuncID:   0,
		Type:     typ,
	}
}

// BytesOperand creates a byte slice constant Operand.
func BytesOperand(data []byte, typ *sema.Type) Operand {
	return Operand{
		Kind:     OperandConstBytes,
		Place:    LocalPlace(0),
		IntVal:   0,
		FloatVal: 0,
		BoolVal:  false,
		Bytes:    data,
		FuncID:   0,
		Type:     typ,
	}
}

// ZeroOperand creates a zero-initialized constant Operand.
func ZeroOperand(typ *sema.Type) Operand {
	return Operand{
		Kind:     OperandConstZero,
		Place:    LocalPlace(0),
		IntVal:   0,
		FloatVal: 0,
		BoolVal:  false,
		Bytes:    nil,
		FuncID:   0,
		Type:     typ,
	}
}

// FloatOperand creates a floating-point constant Operand.
func FloatOperand(val float64, typ *sema.Type) Operand {
	return Operand{
		Kind:     OperandConstFloat,
		Place:    LocalPlace(0),
		IntVal:   0,
		FloatVal: val,
		BoolVal:  false,
		Bytes:    nil,
		FuncID:   0,
		Type:     typ,
	}
}

// FuncAddrOperand creates a function-pointer constant Operand.
func FuncAddrOperand(fnID FuncID, typ *sema.Type) Operand {
	return Operand{
		Kind:     OperandFuncAddr,
		Place:    LocalPlace(0),
		IntVal:   0,
		FloatVal: 0,
		BoolVal:  false,
		Bytes:    nil,
		FuncID:   fnID,
		Type:     typ,
	}
}

// RvalueKind classifies the right-hand side of a MIR assignment statement.
type RvalueKind uint8

const (
	// RvalueUse copies or moves a single Operand.
	RvalueUse RvalueKind = iota
	// RvalueBinary applies a binary operator to LHS and RHS.
	RvalueBinary
	// RvalueUnary applies a unary operator to Operand.
	RvalueUnary
	// RvalueStruct constructs a struct aggregate from field Operands in declaration order.
	RvalueStruct
	// RvalueSliceLen extracts the USize length of a slice or fixed array.
	RvalueSliceLen
	// RvalueSliceIndex reads an element from a slice at Index (bounds checked prior).
	RvalueSliceIndex
	// RvalueSubslice produces a subslice view Base[Low:High] (bounds checked prior).
	RvalueSubslice
	// RvalueAddrOf takes the address of Place.
	RvalueAddrOf
	// RvalueArray constructs a fixed-size array from element Operands.
	RvalueArray
	// RvalueEnum constructs a tagged enum variant with VariantTag and payload Operands.
	RvalueEnum
	// RvalueEnumTag extracts the integer discriminant tag of an enum Operand.
	RvalueEnumTag
	// RvalueCast performs an explicit type conversion.
	RvalueCast
	// RvalueClosure constructs a closure value `{fn_ptr, captures...}`.
	RvalueClosure
	// RvalueMakeDyn constructs a 16-byte `*dyn Trait` fat pointer `{data_ptr, vtable_ptr}`.
	RvalueMakeDyn
)

// Rvalue represents a pure or trap-checked computation assigned to a Place.
type Rvalue struct {
	Kind       RvalueKind
	Operand    Operand
	LHS        Operand
	RHS        Operand
	Low        Operand
	High       Operand
	Place      Place
	BinOp      ast.BinaryOp
	UnOp       ast.UnaryOp
	CastKind   CastKind
	VariantTag uint16
	FuncID     FuncID
	DynVTable  string
	Checked    bool
	Operands   []Operand
	ResultType *sema.Type
}

// StmtKind classifies a non-terminating MIR statement inside a BasicBlock.
type StmtKind uint8

const (
	// StmtAssign evaluates Value and stores it into Dst.
	StmtAssign StmtKind = iota
	// StmtNop is a no-op placeholder statement.
	StmtNop
)

// Stmt is a single non-terminating statement within a MIR BasicBlock.
type Stmt struct {
	Kind  StmtKind
	Dst   Place
	Value Rvalue
	Span  source.Span
}

// TermKind classifies how a BasicBlock transfers control.
type TermKind uint8

const (
	// TermInvalid indicates an unterminated block (rejected by Verify).
	TermInvalid TermKind = iota
	// TermGoto unconditionally jumps to Target.
	TermGoto
	// TermBranch jumps to TrueTarget if Cond is true, else FalseTarget.
	TermBranch
	// TermCall invokes a monomorphized user/std function and resumes at Next.
	TermCall
	// TermCallIndirect invokes a function pointer or closure value and resumes at Next.
	TermCallIndirect
	// TermCallDyn invokes a trait object method via vtable slot dispatch and resumes at Next.
	TermCallDyn
	// TermCallBuiltin invokes a compiler builtin primitive and resumes at Next.
	TermCallBuiltin
	// TermAssert traps with Code/Msg if Cond is false, else resumes at Next.
	TermAssert
	// TermReturn returns from the current function (optionally with Value).
	TermReturn
	// TermUnreachable indicates control cannot legally reach this point.
	TermUnreachable
)

// Terminator ends a BasicBlock and specifies all outgoing CFG edges.
type Terminator struct {
	Kind        TermKind
	Target      BlockID
	TrueTarget  BlockID
	FalseTarget BlockID
	Cond        Operand
	Callee      FuncID
	CalleeOp    Operand
	IsClosure   bool
	VTableSlot  uint32
	DynTrait    *sema.TraitInfo
	DynRetType  *sema.Type
	Builtin     sema.BuiltinID
	TypeArgs    []*sema.Type
	Args        []Operand
	HasDst      bool
	Dst         Place
	HasValue    bool
	Value       Operand
	Trap        TrapCode
	TrapMsg     string
	Span        source.Span
}

// BasicBlock is a straight-line sequence of MIR statements ending in a single Terminator.
type BasicBlock struct {
	ID    BlockID
	Stmts []Stmt
	Term  Terminator
}

// Func represents a single monomorphized function in MIR form.
type Func struct {
	ID            FuncID
	InstanceID    mono.InstanceID
	LinkName      string
	DisplayName   string
	IsExtern      bool
	IsVariadic    bool
	ExternSymbol  string
	HasClosureEnv bool
	ParamCount    int
	ParamNames    []string
	ReturnType    *sema.Type
	ReturnCapture *sema.CaptureSet
	Locals        []Local
	Blocks        []BasicBlock
	EntryBlock    BlockID
}

// VTable describes a static vtable blob emitted in `.rodata` for `*dyn Trait` dispatch.
type VTable struct {
	Symbol  string
	Trait   *sema.TraitInfo
	Size    uint64
	Align   uint64
	Methods []FuncID
}

// Program is the complete MIR representation of a monomorphized Temzunari program.
type Program struct {
	Mode        BuildMode
	EntryFunc   FuncID
	HasInitFunc bool
	InitFunc    FuncID
	Funcs       []*Func
	VTables     []VTable
	Globals     []Global
	Types       *sema.TypeTable
}
