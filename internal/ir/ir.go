// Package ir defines the Data-Oriented SSA Low-level Intermediate Representation (LIR)
// with Basic Block Arguments, Braun et al. (2013) on-the-fly SSA construction,
// dominance verification, and textual dumping for `--emit=ir`.
package ir

import "errors"

// Type identifies a machine-independent scalar SSA value type.
type Type uint8

const (
	// TypeVoid represents the absence of a value.
	TypeVoid Type = iota
	// TypeI8 represents an 8-bit integer value.
	TypeI8
	// TypeI16 represents a 16-bit integer value.
	TypeI16
	// TypeI32 represents a 32-bit integer value.
	TypeI32
	// TypeI64 represents a 64-bit integer value.
	TypeI64
	// TypeF32 represents a 32-bit IEEE 754 floating-point value.
	TypeF32
	// TypeF64 represents a 64-bit IEEE 754 floating-point value.
	TypeF64
	// TypePtr represents a pointer-sized memory address (64-bit on x86-64).
	TypePtr
	// TypeV128 represents a 128-bit SIMD vector value (SSE2 XMM: v4i32 or v2f64).
	TypeV128
)

// ByteSize returns the storage byte width of typ on a 64-bit target.
func (typ Type) ByteSize() uint64 {
	const (
		size1  = 1
		size2  = 2
		size4  = 4
		size8  = 8
		size16 = 16
	)

	switch typ {
	case TypeVoid:
		return 0
	case TypeI8:
		return size1
	case TypeI16:
		return size2
	case TypeI32, TypeF32:
		return size4
	case TypeI64, TypeF64, TypePtr:
		return size8
	case TypeV128:
		return size16
	default:
		return 0
	}
}

// String renders typ as a concise IR type mnemonic.
func (typ Type) String() string {
	names := [...]string{
		TypeVoid: "void",
		TypeI8:   "i8",
		TypeI16:  "i16",
		TypeI32:  "i32",
		TypeI64:  "i64",
		TypeF32:  "f32",
		TypeF64:  "f64",
		TypePtr:  "ptr",
		TypeV128: "v128",
	}

	if int(typ) < len(names) && names[typ] != "" {
		return names[typ]
	}

	return "<invalid>"
}

// BlockID densely indexes a Block inside a Func.
type BlockID uint32

// ValueID densely indexes an SSA Value inside a Func.
type ValueID uint32

// InstID densely indexes an Inst inside a Func.
type InstID uint32

// StackSlotID densely indexes a StackSlot inside a Func.
type StackSlotID uint32

// DataID densely indexes a DataObject inside a Module.
type DataID uint32

// FuncID densely indexes a Func inside a Module.
type FuncID uint32

// NoFuncID marks the absence of an entry function (e.g. library objects/archives without `main`).
const NoFuncID FuncID = ^FuncID(0)

const (
	// NoBlockID represents an unset BlockID.
	NoBlockID BlockID = ^BlockID(0)
	// NoValueID represents the absence of an SSA Value.
	NoValueID ValueID = ^ValueID(0)
	// NoInstID represents an unset InstID.
	NoInstID InstID = ^InstID(0)
	// NoDataID represents an unset DataID.
	NoDataID DataID = ^DataID(0)
)

var (
	// ErrNilMIR indicates LowerFromMIR received a nil MIR program.
	ErrNilMIR = errors.New("ir.LowerFromMIR requires a non-nil mir.Program")
	// ErrUnsupportedMIR indicates a MIR construct not yet lowered to SSA IR.
	ErrUnsupportedMIR = errors.New("unsupported MIR construct in SSA IR lowering")
	// ErrInvariant indicates an internal invariant violation during SSA construction.
	ErrInvariant = errors.New("SSA IR invariant violated")
	// ErrVerify indicates an SSA IR module failed structural, type, or dominance verification.
	ErrVerify = errors.New("SSA IR verification failed")
)

// Op identifies an SSA IR instruction or block terminator opcode.
type Op uint8

const (
	// OpInvalid represents an uninitialized instruction.
	OpInvalid Op = iota
	// OpConstInt materializes an integer constant.
	OpConstInt
	// OpConstFloat materializes a 32-bit or 64-bit IEEE 754 float constant (bits in ImmInt).
	OpConstFloat
	// OpDataAddr materializes the address of a Module read-only DataObject.
	OpDataAddr
	// OpGlobalAddr materializes the address of a global variable or external data symbol (RuntimeSym).
	OpGlobalAddr
	// OpFuncAddr materializes the address of a function (Callee).
	OpFuncAddr
	// OpStackAddr materializes the address of a function StackSlot.
	OpStackAddr
	// OpCopy copies an SSA value.
	OpCopy
	// OpAdd computes wrapping integer or pointer addition.
	OpAdd
	// OpSub computes wrapping integer subtraction.
	OpSub
	// OpMul computes wrapping integer multiplication.
	OpMul
	// OpSDiv computes signed integer division.
	OpSDiv
	// OpUDiv computes unsigned integer division.
	OpUDiv
	// OpSRem computes signed integer remainder.
	OpSRem
	// OpURem computes unsigned integer remainder.
	OpURem
	// OpAnd computes bitwise AND.
	OpAnd
	// OpOr computes bitwise OR.
	OpOr
	// OpXor computes bitwise XOR.
	OpXor
	// OpShl computes logical shift left.
	OpShl
	// OpLShr computes logical (unsigned) shift right.
	OpLShr
	// OpAShr computes arithmetic (signed) shift right.
	OpAShr
	// OpBitNot computes bitwise NOT.
	OpBitNot
	// OpCheckedAdd computes addition and traps on signed/unsigned overflow.
	OpCheckedAdd
	// OpCheckedSub computes subtraction and traps on signed/unsigned overflow.
	OpCheckedSub
	// OpCheckedMul computes multiplication and traps on signed/unsigned overflow.
	OpCheckedMul
	// OpFAdd computes floating-point addition.
	OpFAdd
	// OpFSub computes floating-point subtraction.
	OpFSub
	// OpFMul computes floating-point multiplication.
	OpFMul
	// OpFDiv computes floating-point division.
	OpFDiv
	// OpFNeg computes floating-point negation.
	OpFNeg
	// OpICmp compares two integer or pointer values, producing an i8 (0 or 1).
	OpICmp
	// OpFCmp compares two floating-point values, producing an i8 (0 or 1).
	OpFCmp
	// OpLoad loads a scalar value of Inst.Type from ptr + ImmInt.
	OpLoad
	// OpStore stores Args[1] into Args[0] + ImmInt.
	OpStore
	// OpVolatileLoad performs a non-elidable volatile load of Inst.Type from Args[0].
	OpVolatileLoad
	// OpVolatileStore performs a non-elidable volatile store of Args[1] into Args[0].
	OpVolatileStore
	// OpAtomicLoad performs an atomic load of Inst.Type from Args[0] with ordering AtomicOrder(ImmInt).
	OpAtomicLoad
	// OpAtomicStore performs an atomic store of Args[1] into Args[0] with ordering AtomicOrder(ImmInt).
	OpAtomicStore
	// OpAtomicRmwAdd atomically adds Args[1] to *Args[0] and returns the previous value.
	OpAtomicRmwAdd
	// OpAtomicRmwSub atomically subtracts Args[1] from *Args[0] and returns the previous value.
	OpAtomicRmwSub
	// OpAtomicRmwAnd atomically ANDs Args[1] into *Args[0] and returns the previous value.
	OpAtomicRmwAnd
	// OpAtomicRmwOr atomically ORs Args[1] into *Args[0] and returns the previous value.
	OpAtomicRmwOr
	// OpAtomicRmwXor atomically XORs Args[1] into *Args[0] and returns the previous value.
	OpAtomicRmwXor
	// OpAtomicXchg atomically swaps Args[1] into *Args[0] and returns the previous value.
	OpAtomicXchg
	// OpAtomicCmpXchg atomically compares *Args[0] with Args[1] and if equal stores Args[2], returning previous value.
	OpAtomicCmpXchg
	// OpAtomicFence emits a memory ordering fence with ordering AtomicOrder(ImmInt).
	OpAtomicFence
	// OpMemCopy copies ImmInt bytes from Args[1] to Args[0].
	OpMemCopy
	// OpMemZero zeroes ImmInt bytes starting at Args[0].
	OpMemZero
	// OpZExt zero-extends Args[0] to Inst.Type.
	OpZExt
	// OpSExt sign-extends Args[0] to Inst.Type.
	OpSExt
	// OpTrunc truncates Args[0] to Inst.Type.
	OpTrunc
	// OpBitCast reinterprets the bit pattern of Args[0] as Inst.Type (same byte width).
	OpBitCast
	// OpSIToFP converts a signed integer Args[0] to floating-point Inst.Type.
	OpSIToFP
	// OpUIToFP converts an unsigned integer Args[0] to floating-point Inst.Type.
	OpUIToFP
	// OpFPToSI converts a floating-point Args[0] to signed integer Inst.Type (truncating toward zero).
	OpFPToSI
	// OpFPToUI converts a floating-point Args[0] to unsigned integer Inst.Type (truncating toward zero).
	OpFPToUI
	// OpFPExt widens an f32 Args[0] to f64.
	OpFPExt
	// OpFPTrunc narrows an f64 Args[0] to f32.
	OpFPTrunc
	// OpVLoad128 loads an unaligned 128-bit vector from Args[0] + ImmInt.
	OpVLoad128
	// OpVStore128 stores 128-bit vector Args[1] into Args[0] + ImmInt.
	OpVStore128
	// OpVAddI32 computes 4-lane packed i32 addition (SSE2 paddd).
	OpVAddI32
	// OpVSubI32 computes 4-lane packed i32 subtraction (SSE2 psubd).
	OpVSubI32
	// OpVAddF64 computes 2-lane packed f64 addition (SSE2 addpd).
	OpVAddF64
	// OpVMulF64 computes 2-lane packed f64 multiplication (SSE2 mulpd).
	OpVMulF64
	// OpVSplatI32 broadcasts scalar i32 Args[0] across all 4 lanes of a v128.
	OpVSplatI32
	// OpVSplatF64 broadcasts scalar f64 Args[0] across both lanes of a v128.
	OpVSplatF64
	// OpVExtractLane extracts lane ImmInt from v128 Args[0] as scalar Inst.Type (i32 or f64).
	OpVExtractLane
	// OpCall invokes FuncID Callee with Args and defines Result / ExtraResults.
	OpCall
	// OpCallIndirect invokes function pointer Args[0] with Args[1:] and defines Result / ExtraResults.
	OpCallIndirect
	// OpCallRuntime invokes a compiler runtime symbol (RuntimeSym) with Args.
	OpCallRuntime
	// OpSyscall invokes an OS system call directly (Args[0]=num, Args[1..6]=a1..a6 -> i64).
	OpSyscall
	// OpTrap invokes the runtime trap handler with message DataID and never returns.
	OpTrap
	// OpJump unconditionally branches to Target passing TargetArgs to Target.Params.
	OpJump
	// OpBranch branches to Target (TargetArgs) if Args[0] != 0, else ElseTarget (ElseArgs).
	OpBranch
	// OpSwitch performs a multi-way integer branch on Args[0] using SwitchCases, falling back to Target.
	OpSwitch
	// OpReturn returns zero or more scalar values (Args) from the current function.
	OpReturn
	// OpUnreachable marks an unreachable control-flow end.
	OpUnreachable
)

// IsTerminator reports whether op terminates a BasicBlock.
func (op Op) IsTerminator() bool {
	return op == OpJump || op == OpBranch || op == OpSwitch || op == OpReturn || op == OpUnreachable || op == OpTrap
}

// IsAtomicOrVolatile reports whether op is a volatile or atomic memory/fence operation
// that must act as an optimization barrier (never elided, hoisted, reordered, or forwarded across).
func (op Op) IsAtomicOrVolatile() bool {
	return op >= OpVolatileLoad && op <= OpAtomicFence
}

// AtomicOrder identifies one of the 5 RC11 memory orderings.
type AtomicOrder uint8

const (
	// OrderMonotonic provides atomicity without inter-thread happens-before synchronization.
	OrderMonotonic AtomicOrder = 0
	// OrderAcquire prevents subsequent memory operations from being reordered before this load/fence.
	OrderAcquire AtomicOrder = 1
	// OrderRelease prevents prior memory operations from being reordered after this store/fence.
	OrderRelease AtomicOrder = 2
	// OrderAcqRel combines Acquire and Release semantics on read-modify-write ops and fences.
	OrderAcqRel AtomicOrder = 3
	// OrderSeqCst provides full sequential consistency across all threads.
	OrderSeqCst AtomicOrder = 4
)

// String renders op as a lowercase IR mnemonic.
func (op Op) String() string {
	names := [...]string{
		OpInvalid: "invalid", OpConstInt: "const", OpConstFloat: "const_float",
		OpDataAddr: "data_addr", OpGlobalAddr: "global_addr", OpFuncAddr: "func_addr",
		OpStackAddr: "stack_addr", OpCopy: "copy", OpAdd: "add", OpSub: "sub",
		OpMul: "mul", OpSDiv: "sdiv", OpUDiv: "udiv", OpSRem: "srem", OpURem: "urem",
		OpAnd: "and", OpOr: "or", OpXor: "xor", OpShl: "shl", OpLShr: "lshr",
		OpAShr: "ashr", OpBitNot: "bitnot", OpCheckedAdd: "checked_add",
		OpCheckedSub: "checked_sub", OpCheckedMul: "checked_mul",
		OpFAdd: "fadd", OpFSub: "fsub", OpFMul: "fmul", OpFDiv: "fdiv", OpFNeg: "fneg",
		OpICmp: "icmp", OpFCmp: "fcmp", OpLoad: "load", OpStore: "store",
		OpVolatileLoad: "volatile_load", OpVolatileStore: "volatile_store",
		OpAtomicLoad: "atomic_load", OpAtomicStore: "atomic_store",
		OpAtomicRmwAdd: "atomic_rmw_add", OpAtomicRmwSub: "atomic_rmw_sub",
		OpAtomicRmwAnd: "atomic_rmw_and", OpAtomicRmwOr: "atomic_rmw_or",
		OpAtomicRmwXor: "atomic_rmw_xor", OpAtomicXchg: "atomic_xchg",
		OpAtomicCmpXchg: "atomic_cmpxchg", OpAtomicFence: "atomic_fence",
		OpMemCopy: "memcopy", OpMemZero: "memzero", OpZExt: "zext", OpSExt: "sext",
		OpTrunc: "trunc", OpBitCast: "bitcast", OpSIToFP: "sitofp", OpUIToFP: "uitofp",
		OpFPToSI: "fptosi", OpFPToUI: "fptoui", OpFPExt: "fpext", OpFPTrunc: "fptrunc",
		OpVLoad128: "vload128", OpVStore128: "vstore128", OpVAddI32: "vadd_i32",
		OpVSubI32: "vsub_i32", OpVAddF64: "vadd_f64", OpVMulF64: "vmul_f64",
		OpVSplatI32: "vsplat_i32", OpVSplatF64: "vsplat_f64", OpVExtractLane: "vextract_lane",
		OpCall: "call", OpCallIndirect: "call_indirect", OpCallRuntime: "call_runtime",
		OpSyscall: "syscall", OpTrap: "trap", OpJump: "jump", OpBranch: "branch",
		OpSwitch: "switch", OpReturn: "return", OpUnreachable: "unreachable",
	}

	if int(op) >= len(names) {
		return "unknown"
	}

	return names[op]
}

// CmpPred identifies an integer comparison predicate for OpICmp.
type CmpPred uint8

const (
	// CmpEq tests equality (==).
	CmpEq CmpPred = iota
	// CmpNe tests inequality (!=).
	CmpNe
	// CmpSLt tests signed less-than (<).
	CmpSLt
	// CmpSLe tests signed less-or-equal (<=).
	CmpSLe
	// CmpSGt tests signed greater-than (>).
	CmpSGt
	// CmpSGe tests signed greater-or-equal (>=).
	CmpSGe
	// CmpULt tests unsigned less-than (<).
	CmpULt
	// CmpULe tests unsigned less-or-equal (<=).
	CmpULe
	// CmpUGt tests unsigned greater-than (>).
	CmpUGt
	// CmpUGe tests unsigned greater-or-equal (>=).
	CmpUGe
)

// String renders pred as a concise predicate name.
func (pred CmpPred) String() string {
	names := [...]string{
		CmpEq:  "eq",
		CmpNe:  "ne",
		CmpSLt: "slt",
		CmpSLe: "sle",
		CmpSGt: "sgt",
		CmpSGe: "sge",
		CmpULt: "ult",
		CmpULe: "ule",
		CmpUGt: "ugt",
		CmpUGe: "uge",
	}

	if int(pred) >= len(names) {
		return "?"
	}

	return names[pred]
}

// Runtime symbol names emitted by IR lowering and provided by the codegen runtime stub layer.
const (
	RuntimeTrap = "__tmznr_trap"
)

// Value records metadata for a single SSA ValueID defined either by an Inst or a Block Param.
type Value struct {
	ID       ValueID
	Type     Type
	DefBlock BlockID
	DefInst  InstID
	IsParam  bool
}

// StackSlot describes a fixed-size stack frame allocation inside a Func.
type StackSlot struct {
	ID    StackSlotID
	Size  uint64
	Align uint64
}

// ParamABIKind describes SysV AMD64 ABI grouping or by-value stack passing for a parameter/argument.
type ParamABIKind uint8

const (
	// ParamABIScalar is a normal standalone scalar register/stack argument.
	ParamABIScalar ParamABIKind = iota
	// ParamABIGroup2 marks the first scalar of an indivisible 2-register aggregate/slice pair.
	ParamABIGroup2
	// ParamABIByVal marks a pointer argument whose pointee (ByValSize bytes) is copied onto the caller stack.
	ParamABIByVal
)

// ParamABIInfo carries SysV AMD64 ABI metadata for a single lowered parameter or call argument.
type ParamABIInfo struct {
	Kind       ParamABIKind
	ByValSize  uint64
	ByValAlign uint64
}

// SwitchCase pairs a constant scrutinee value with its target BasicBlock in OpSwitch.
type SwitchCase struct {
	Value  uint64
	Target BlockID
}

// Inst is a single flat-array SSA instruction or terminator.
type Inst struct {
	ID           InstID
	Op           Op
	Type         Type
	Result       ValueID
	ExtraResults []ValueID
	Args         []ValueID
	CallArgABI   []ParamABIInfo
	ImmInt       uint64
	CmpPred      CmpPred
	Signed       bool
	IsTailCall   bool
	Target       BlockID
	TargetArgs   []ValueID
	ElseTarget   BlockID
	ElseArgs     []ValueID
	SwitchCases  []SwitchCase
	Callee       FuncID
	RuntimeSym   string
	DataID       DataID
	SlotID       StackSlotID
}

// Block represents a basic block with SSA Block Arguments, instructions, and a single terminator.
type Block struct {
	ID     BlockID
	Params []ValueID
	Insts  []InstID
	Term   InstID
}

// Func represents a single SSA function in flat-array form.
type Func struct {
	ID          FuncID
	LinkName    string
	DisplayName string
	IsExtern    bool
	IsVariadic  bool
	ParamTypes  []Type
	ParamABI    []ParamABIInfo
	ReturnTypes []Type
	EntryBlock  BlockID
	Blocks      []Block
	Insts       []Inst
	Values      []Value
	StackSlots  []StackSlot
	useLists    [][]InstID
	useValid    bool
}

// InvalidateUseLists marks fn's cached SSA def-use lists as stale.
func (fn *Func) InvalidateUseLists() {
	fn.useValid = false
}

// EnsureUseLists builds persistent ValueID -> []InstID use-lists on demand if not already valid.
func (fn *Func) EnsureUseLists() [][]InstID {
	if fn.useValid && len(fn.useLists) >= len(fn.Values) {
		return fn.useLists
	}

	lists := make([][]InstID, len(fn.Values))
	addUse := func(instID InstID, vals []ValueID) {
		for _, val := range vals {
			if val != NoValueID && int(val) < len(lists) {
				lists[val] = append(lists[val], instID)
			}
		}
	}

	for blockIdx := range fn.Blocks {
		blk := &fn.Blocks[blockIdx]
		for _, instID := range blk.Insts {
			addUse(instID, fn.Insts[instID].Args)
		}

		if blk.Term != NoInstID {
			term := &fn.Insts[blk.Term]
			addUse(blk.Term, term.Args)
			addUse(blk.Term, term.TargetArgs)
			addUse(blk.Term, term.ElseArgs)
		}
	}

	fn.useLists = lists
	fn.useValid = true

	return fn.useLists
}

// ReplaceAllUses replaces every operand occurrence of oldVal with newVal in O(uses) time
// using persistent use-lists and keeps the use-lists synchronized.
func (fn *Func) ReplaceAllUses(oldVal, newVal ValueID) {
	if oldVal == newVal || oldVal == NoValueID || newVal == NoValueID {
		return
	}

	lists := fn.EnsureUseLists()
	if int(oldVal) >= len(lists) || len(lists[oldVal]) == 0 {
		return
	}

	if int(newVal) >= len(lists) {
		grown := make([][]InstID, len(fn.Values))
		copy(grown, lists)
		lists = grown
		fn.useLists = lists
	}

	users := lists[oldVal]
	lists[oldVal] = nil

	for _, instID := range users {
		if int(instID) < len(fn.Insts) {
			replaceInstOperands(&fn.Insts[instID], oldVal, newVal)
			lists[newVal] = append(lists[newVal], instID)
		}
	}
}

// DataReloc represents a symbol address relocation inside a read-only DataObject (e.g. vtable slot).
type DataReloc struct {
	Offset uint64
	Symbol string
	Addend int64
}

// DataObject represents an immutable byte blob placed in `.rodata`.
type DataObject struct {
	ID     DataID
	Symbol string
	Bytes  []byte
	Align  uint64
	Relocs []DataReloc
}

// GlobalObject represents a static global variable placed in `.bss`/`.tbss` (or declared extern).
type GlobalObject struct {
	Symbol        string
	Size          uint64
	Align         uint64
	IsExtern      bool
	IsThreadLocal bool
}

// EntryReturnKind describes how `_start` should extract the Linux process exit code from `main`.
type EntryReturnKind uint8

const (
	// EntryRetVoid indicates `main` returns Void (exit status 0).
	EntryRetVoid EntryReturnKind = iota
	// EntryRetInt indicates `main` returns UInt8/Int32 directly in RAX.
	EntryRetInt
	// EntryRetResult indicates `main` returns Result<T, E> in registers (exit 0 on Ok, 1 on Err).
	EntryRetResult
	// EntryRetResultSRet indicates `main` returns a >16B Result<T, E> via hidden sret pointer in RDI.
	EntryRetResultSRet
)

// Module is the complete SSA LIR compilation unit ready for optimization or target codegen.
type Module struct {
	EntryFunc       FuncID
	EntryReturnKind EntryReturnKind
	EntryResultSize uint64
	HasInitFunc     bool
	InitFunc        FuncID
	Funcs           []*Func
	Globals         []GlobalObject
	ReadOnlyData    []DataObject
	rodataDedup     map[string]DataID
}

// NewModule allocates an empty SSA Module.
func NewModule() *Module {
	return &Module{
		EntryFunc:       0,
		EntryReturnKind: EntryRetVoid,
		EntryResultSize: 0,
		HasInitFunc:     false,
		InitFunc:        0,
		Funcs:           nil,
		Globals:         nil,
		ReadOnlyData:    nil,
		rodataDedup:     make(map[string]DataID),
	}
}

func newInst(op Op, typ Type, res ValueID, args []ValueID) Inst {
	return Inst{
		ID:           NoInstID,
		Op:           op,
		Type:         typ,
		Result:       res,
		ExtraResults: nil,
		Args:         args,
		CallArgABI:   nil,
		ImmInt:       0,
		CmpPred:      CmpEq,
		Signed:       false,
		IsTailCall:   false,
		Target:       NoBlockID,
		TargetArgs:   nil,
		ElseTarget:   NoBlockID,
		ElseArgs:     nil,
		SwitchCases:  nil,
		Callee:       0,
		RuntimeSym:   "",
		DataID:       NoDataID,
		SlotID:       0,
	}
}

func clampUint32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	const maxU32 = uint64(^uint32(0))
	if uint64(val) > maxU32 {
		return ^uint32(0)
	}

	return uint32(val)
}

// InternReadOnlyData stores bytes in `.rodata` (deduplicated by content) and returns its DataID.
func (mod *Module) InternReadOnlyData(data []byte) DataID {
	key := string(data)
	if existing, ok := mod.rodataDedup[key]; ok {
		return existing
	}

	dataID := DataID(clampUint32(len(mod.ReadOnlyData)))
	mod.ReadOnlyData = append(mod.ReadOnlyData, DataObject{
		ID:     dataID,
		Symbol: formatRodataSymbol(dataID),
		Bytes:  append([]byte(nil), data...),
		Align:  1,
		Relocs: nil,
	})
	mod.rodataDedup[key] = dataID

	return dataID
}

// AddRelocData registers a named read-only data blob with optional symbol relocations (such as vtables).
func (mod *Module) AddRelocData(symbol string, data []byte, align uint64, relocs []DataReloc) DataID {
	if align == 0 {
		align = 1
	}

	dataID := DataID(clampUint32(len(mod.ReadOnlyData)))
	mod.ReadOnlyData = append(mod.ReadOnlyData, DataObject{
		ID:     dataID,
		Symbol: symbol,
		Bytes:  append([]byte(nil), data...),
		Align:  align,
		Relocs: append([]DataReloc(nil), relocs...),
	})

	return dataID
}

// LookupDataBySymbol finds a DataObject in ReadOnlyData by its exact symbol name.
func (mod *Module) LookupDataBySymbol(symbol string) (DataID, bool) {
	for _, obj := range mod.ReadOnlyData {
		if obj.Symbol == symbol {
			return obj.ID, true
		}
	}

	return NoDataID, false
}

// NewBlock appends a new empty Block to fn and returns its BlockID.
func (fn *Func) NewBlock() BlockID {
	blockID := BlockID(clampUint32(len(fn.Blocks)))
	fn.Blocks = append(fn.Blocks, Block{
		ID:     blockID,
		Params: nil,
		Insts:  nil,
		Term:   NoInstID,
	})

	return blockID
}

// NewBlockParam creates a new SSA block parameter on blockID and returns its ValueID.
func (fn *Func) NewBlockParam(blockID BlockID, typ Type) ValueID {
	valID := ValueID(clampUint32(len(fn.Values)))
	fn.Values = append(fn.Values, Value{
		ID:       valID,
		Type:     typ,
		DefBlock: blockID,
		DefInst:  NoInstID,
		IsParam:  true,
	})
	fn.Blocks[blockID].Params = append(fn.Blocks[blockID].Params, valID)

	return valID
}

// NewStackSlot allocates a stack slot in fn and returns its StackSlotID.
func (fn *Func) NewStackSlot(size, align uint64) StackSlotID {
	if align == 0 {
		align = 1
	}

	slotID := StackSlotID(clampUint32(len(fn.StackSlots)))
	fn.StackSlots = append(fn.StackSlots, StackSlot{
		ID:    slotID,
		Size:  size,
		Align: align,
	})

	return slotID
}

// NewValue allocates a fresh SSA ValueID associated with defBlock and defInst.
func (fn *Func) NewValue(typ Type, defBlock BlockID, defInst InstID) ValueID {
	valID := ValueID(clampUint32(len(fn.Values)))
	fn.Values = append(fn.Values, Value{
		ID:       valID,
		Type:     typ,
		DefBlock: defBlock,
		DefInst:  defInst,
		IsParam:  false,
	})

	return valID
}

// AppendInst appends inst to blockID and records it as either a regular instruction or terminator.
func (fn *Func) AppendInst(blockID BlockID, inst Inst) InstID {
	instID := InstID(clampUint32(len(fn.Insts)))
	inst.ID = instID

	if inst.Result != NoValueID {
		fn.Values[inst.Result].DefBlock = blockID
		fn.Values[inst.Result].DefInst = instID
	}

	for _, extra := range inst.ExtraResults {
		fn.Values[extra].DefBlock = blockID
		fn.Values[extra].DefInst = instID
	}

	fn.Insts = append(fn.Insts, inst)

	if inst.Op.IsTerminator() {
		fn.Blocks[blockID].Term = instID
	} else {
		fn.Blocks[blockID].Insts = append(fn.Blocks[blockID].Insts, instID)
	}

	fn.useValid = false

	return instID
}

// Successors returns the outgoing successor BlockIDs of blockID in deterministic order.
func (fn *Func) Successors(blockID BlockID) []BlockID {
	termID := fn.Blocks[blockID].Term
	if termID == NoInstID {
		return nil
	}

	term := &fn.Insts[termID]
	if term.Op == OpJump {
		return []BlockID{term.Target}
	}

	if term.Op == OpBranch {
		return []BlockID{term.Target, term.ElseTarget}
	}

	if term.Op == OpSwitch {
		succs := make([]BlockID, 0, 1+len(term.SwitchCases))
		succs = append(succs, term.Target)

		for _, sc := range term.SwitchCases {
			succs = append(succs, sc.Target)
		}

		return succs
	}

	return nil
}
