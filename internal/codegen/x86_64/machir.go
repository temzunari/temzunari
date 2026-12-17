package x86_64

import "github.com/temzunari/temzunari/internal/ir"

// OpSize specifies the operand bit width of a MachInst.
type OpSize uint8

const (
	// Size8 represents an 8-bit operand.
	Size8 OpSize = 1
	// Size16 represents a 16-bit operand.
	Size16 OpSize = 2
	// Size32 represents a 32-bit operand.
	Size32 OpSize = 4
	// Size64 represents a 64-bit operand.
	Size64 OpSize = 8
)

// CondCode identifies an x86-64 EFLAGS branch/set condition using its 4-bit hardware encoding.
type CondCode uint8

const (
	// CCO tests overflow (OF == 1).
	CCO CondCode = 0x0
	// CCB tests unsigned below / carry (CF == 1).
	CCB CondCode = 0x2
	// CCAE tests unsigned above-or-equal / not carry (CF == 0).
	CCAE CondCode = 0x3
	// CCE tests equal / zero (ZF == 1).
	CCE CondCode = 0x4
	// CCNE tests not equal / not zero (ZF == 0).
	CCNE CondCode = 0x5
	// CCBE tests unsigned below-or-equal (CF == 1 || ZF == 1).
	CCBE CondCode = 0x6
	// CCA tests unsigned above (CF == 0 && ZF == 0).
	CCA CondCode = 0x7
	// CCP tests parity / unordered float (PF == 1).
	CCP CondCode = 0xA
	// CCNP tests not parity / ordered float (PF == 0).
	CCNP CondCode = 0xB
	// CCL tests signed less (SF != OF).
	CCL CondCode = 0xC
	// CCGE tests signed greater-or-equal (SF == OF).
	CCGE CondCode = 0xD
	// CCLE tests signed less-or-equal (ZF == 1 || SF != OF).
	CCLE CondCode = 0xE
	// CCG tests signed greater (ZF == 0 && SF == OF).
	CCG CondCode = 0xF
)

// Mnemonic returns the x86-64 condition suffix (e.g. "e", "ne", "l", "b").
func (cc CondCode) Mnemonic() string {
	names := map[CondCode]string{
		CCO:  "o",
		CCB:  "b",
		CCAE: "ae",
		CCE:  "e",
		CCNE: "ne",
		CCBE: "be",
		CCA:  "a",
		CCP:  "p",
		CCNP: "np",
		CCL:  "l",
		CCGE: "ge",
		CCLE: "le",
		CCG:  "g",
	}

	if name, ok := names[cc]; ok {
		return name
	}

	return "?"
}

// MachOp identifies a low-level x86-64 machine instruction or pre-regalloc pseudo-instruction.
type MachOp uint8

const (
	// MOpMovRR copies Src to Dst (`mov dst, src`).
	MOpMovRR MachOp = iota
	// MOpMovRI loads a 64-bit/32-bit immediate into Dst (`mov dst, imm`).
	MOpMovRI
	// MOpMovLoad loads from memory `[Src + Disp]` into Dst with zero-extension for < 64-bit.
	MOpMovLoad
	// MOpMovStore stores Src into memory `[Dst + Disp]`.
	MOpMovStore
	// MOpLeaRip computes RIP-relative address of Sym into Dst (`lea dst, [rip + sym]`).
	MOpLeaRip
	// MOpLeaMem computes effective address `[Src + Disp]` into Dst (`lea dst, [src + disp]`).
	MOpLeaMem
	// MOpLeaStackSlot computes effective address of function StackSlot[Disp] into Dst (resolved in regalloc).
	MOpLeaStackSlot
	// MOpAddRR computes `Dst = Dst + Src` (`add dst, src`).
	MOpAddRR
	// MOpAddRI computes `Dst = Dst + Imm` (`add dst, imm32`).
	MOpAddRI
	// MOpSubRR computes `Dst = Dst - Src` (`sub dst, src`).
	MOpSubRR
	// MOpSubRI computes `Dst = Dst - Imm` (`sub dst, imm32`).
	MOpSubRI
	// MOpIMulRR computes `Dst = Dst * Src` (`imul dst, src`).
	MOpIMulRR
	// MOpMulR computes unsigned `RDX:RAX = RAX * Src` (`mul src`).
	MOpMulR
	// MOpIMul1R computes signed `RDX:RAX = RAX * Src` (`imul src`).
	MOpIMul1R
	// MOpCwdCdqCqo sign-extends RAX into RDX:RAX (`cwd`/`cdq`/`cqo`).
	MOpCwdCdqCqo
	// MOpIDivR computes signed `RAX = RDX:RAX / Src, RDX = rem` (`idiv src`).
	MOpIDivR
	// MOpDivR computes unsigned `RAX = RDX:RAX / Src, RDX = rem` (`div src`).
	MOpDivR
	// MOpAndRR computes `Dst = Dst & Src` (`and dst, src`).
	MOpAndRR
	// MOpOrRR computes `Dst = Dst | Src` (`or dst, src`).
	MOpOrRR
	// MOpXorRR computes `Dst = Dst ^ Src` (`xor dst, src`).
	MOpXorRR
	// MOpNotR computes `Dst = ~Dst` (`not dst`).
	MOpNotR
	// MOpShlCL computes `Dst = Dst << cl` (`shl dst, cl`).
	MOpShlCL
	// MOpShrCL computes `Dst = Dst >> cl` logical (`shr dst, cl`).
	MOpShrCL
	// MOpSarCL computes `Dst = Dst >> cl` arithmetic (`sar dst, cl`).
	MOpSarCL
	// MOpCmpRR compares `Dst` and `Src` (`cmp dst, src`).
	MOpCmpRR
	// MOpCmpRI compares `Dst` and `Imm` (`cmp dst, imm32`).
	MOpCmpRI
	// MOpTestRR tests `Dst & Src` (`test dst, src`).
	MOpTestRR
	// MOpSetCC sets Dst to 1 if CC holds else 0 (`setcc dst8; movzx dst32, dst8`).
	MOpSetCC
	// MOpFloatBin computes SSE2 scalar float arithmetic (Imm: 0=add,1=sub,2=mul,3=div) on GPR-held IEEE754 bits.
	MOpFloatBin
	// MOpFloatCmp compares GPR-held IEEE754 float values Dst and Src (`ucomiss`/`ucomisd`).
	MOpFloatCmp
	// MOpFloatSetCC sets Dst to 1/0 from EFLAGS after MOpFloatCmp according to Imm (ir.CmpPred).
	MOpFloatSetCC
	// MOpMovGPRToXMM moves 32/64-bit value from GPR Src to XMM register Imm (`movd`/`movq`).
	MOpMovGPRToXMM
	// MOpMovXMMToGPR moves 32/64-bit value from XMM register Imm to GPR Dst (`movd`/`movq`).
	MOpMovXMMToGPR
	// MOpMovZX zero-extends Src (Size) into Dst (64-bit).
	MOpMovZX
	// MOpMovSX sign-extends Src (Size) into Dst (64-bit).
	MOpMovSX
	// MOpRepMovsb executes `rep movsb` (copies RCX bytes from [RSI] to [RDI]).
	MOpRepMovsb
	// MOpRepStosb executes `rep stosb` (stores AL into RCX bytes at [RDI]).
	MOpRepStosb
	// MOpPush pushes Src onto the stack (`push src`).
	MOpPush
	// MOpPop pops the stack top into Dst (`pop dst`).
	MOpPop
	// MOpCallSym invokes external/local symbol Sym (`call sym`).
	MOpCallSym
	// MOpCallReg invokes function address held in Src (`call src`).
	MOpCallReg
	// MOpSyscall executes Linux x86-64 `syscall`.
	MOpSyscall
	// MOpJmp unconditionally jumps to local TargetBlock (`jmp label`).
	MOpJmp
	// MOpJcc conditionally jumps to local TargetBlock (`jcc label`).
	MOpJcc
	// MOpRet returns from the current function (`ret`).
	MOpRet
	// MOpUD2 executes an undefined instruction trap (`ud2`).
	MOpUD2
	// MOpParallelCopy performs simultaneous assignments (resolved by Windmill after regalloc).
	MOpParallelCopy
)

// RegCopy represents one parallel assignment `Dst <- Src` before register allocation.
type RegCopy struct {
	Dst Reg
	Src Reg
}

// MachInst is a single machine instruction in a MachBlock.
type MachInst struct {
	Op          MachOp
	Size        OpSize
	Dst         Reg
	Src         Reg
	Imm         int64
	Disp        int32
	CC          CondCode
	Sym         string
	TargetBlock int
	Copies      []RegCopy
	CallArgs    []PhysReg
	CallRets    []PhysReg
}

// MachBlock is a labeled sequence of MachInsts within a MachFunc.
type MachBlock struct {
	ID     int
	Label  string
	Params []VReg
	Insts  []MachInst
	Succs  []int
}

// MachFunc represents a single compiled function in MachIR form.
type MachFunc struct {
	Name        string
	Global      bool
	Blocks      []MachBlock
	NextVReg    VReg
	StackSlots  []ir.StackSlot
	SlotOffsets []int32
	FrameSize   int32
	CalleeSaved []PhysReg
}

// NewVReg allocates a fresh virtual register in fn.
func (fn *MachFunc) NewVReg() VReg {
	id := fn.NextVReg
	fn.NextVReg++

	return id
}

// DataBlob represents a named immutable byte blob emitted into `.rodata`.
type DataBlob struct {
	Symbol string
	Bytes  []byte
	Align  uint64
}

// BssBlob represents a named zero-initialized global reservation placed in `.bss`.
type BssBlob struct {
	Symbol string
	Size   uint64
	Align  uint64
	Global bool
}

// MachModule holds all functions and static data blobs ready for encoding.
type MachModule struct {
	EntrySymbol string
	Funcs       []*MachFunc
	Rodata      []DataBlob
	Bss         []BssBlob
}

// RelocKind classifies an x86-64 ELF relocation emitted by the Pure Go encoder.
type RelocKind uint8

const (
	// RelocPC32 represents R_X86_64_PC32 (RIP-relative 32-bit signed displacement).
	RelocPC32 RelocKind = iota
	// RelocPLT32 represents R_X86_64_PLT32 (32-bit PC-relative call target).
	RelocPLT32
)

// TextReloc records a relocation entry inside `.text`.
type TextReloc struct {
	Offset uint64
	Symbol string
	Kind   RelocKind
	Addend int64
}

// TextSymbol records a function symbol definition inside `.text`.
type TextSymbol struct {
	Name   string
	Offset uint64
	Size   uint64
	Global bool
}

// CompiledObject is the machine-code artifact emitted by x86_64.Compile, ready for elf64.WriteObject.
type CompiledObject struct {
	EntrySymbol string
	Text        []byte
	TextSymbols []TextSymbol
	TextRelocs  []TextReloc
	Rodata      []DataBlob
	Bss         []BssBlob
	AsmText     string
}
