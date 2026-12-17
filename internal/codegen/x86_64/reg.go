// Package x86_64 implements instruction selection (MachIR), System V AMD64 ABI lowering,
// Wimmer & Franz (2010) SSA Linear Scan register allocation, Rideau et al. (2008) Windmill
// parallel copy resolution, textual assembly formatting, and Pure Go x86-64 machine encoding.
package x86_64

import (
	"errors"
	"fmt"
)

// PhysReg identifies one of the 16 x86-64 general-purpose registers by hardware encoding (0..15).
type PhysReg uint8

const (
	// RAX is general-purpose register 0 (primary return value / syscall number).
	RAX PhysReg = 0
	// RCX is general-purpose register 1 (4th integer argument / syscall clobber).
	RCX PhysReg = 1
	// RDX is general-purpose register 2 (3rd integer argument / secondary return value).
	RDX PhysReg = 2
	// RBX is general-purpose register 3 (callee-saved).
	RBX PhysReg = 3
	// RSP is general-purpose register 4 (stack pointer).
	RSP PhysReg = 4
	// RBP is general-purpose register 5 (frame pointer, callee-saved).
	RBP PhysReg = 5
	// RSI is general-purpose register 6 (2nd integer argument).
	RSI PhysReg = 6
	// RDI is general-purpose register 7 (1st integer argument).
	RDI PhysReg = 7
	// RegR8 is general-purpose register 8 (5th integer argument).
	RegR8 PhysReg = 8
	// RegR9 is general-purpose register 9 (6th integer argument).
	RegR9 PhysReg = 9
	// R10 is general-purpose register 10 (reserved scratch register 1).
	R10 PhysReg = 10
	// R11 is general-purpose register 11 (reserved scratch register 2 / syscall clobber).
	R11 PhysReg = 11
	// R12 is general-purpose register 12 (callee-saved).
	R12 PhysReg = 12
	// R13 is general-purpose register 13 (callee-saved).
	R13 PhysReg = 13
	// R14 is general-purpose register 14 (callee-saved).
	R14 PhysReg = 14
	// R15 is general-purpose register 15 (callee-saved).
	R15 PhysReg = 15

	// NoPhysReg represents an unassigned or invalid physical register.
	NoPhysReg PhysReg = 0xFF
)

// ScratchRegA and ScratchRegB are reserved for spill reloads and Windmill cycle breaking.
const (
	ScratchRegA = R11
	ScratchRegB = R10
)

// System V AMD64 ABI register classifications.
func abiArgRegs() []PhysReg {
	return []PhysReg{RDI, RSI, RDX, RCX, RegR8, RegR9}
}

func abiRetRegs() []PhysReg {
	return []PhysReg{RAX, RDX}
}

func callerSavedRegs() []PhysReg {
	return []PhysReg{RAX, RCX, RDX, RSI, RDI, RegR8, RegR9, R10, R11}
}

func allocatableRegs() []PhysReg {
	return []PhysReg{RAX, RCX, RDX, RSI, RDI, RegR8, RegR9, RBX, R12, R13, R14, R15}
}

func isCalleeSaved(reg PhysReg) bool {
	switch reg {
	case RBX, RBP, R12, R13, R14, R15:
		return true
	case RAX, RCX, RDX, RSP, RSI, RDI, RegR8, RegR9, R10, R11, NoPhysReg:
		return false
	default:
		return false
	}
}

// Name64 returns the 64-bit Intel syntax name for reg (e.g. "rax").
func (reg PhysReg) Name64() string {
	names := [...]string{
		RAX: "rax", RCX: "rcx", RDX: "rdx", RBX: "rbx",
		RSP: "rsp", RBP: "rbp", RSI: "rsi", RDI: "rdi",
		RegR8: "r8", RegR9: "r9", R10: "r10", R11: "r11",
		R12: "r12", R13: "r13", R14: "r14", R15: "r15",
	}

	if int(reg) >= len(names) {
		return "r?"
	}

	return names[reg]
}

// Name32 returns the 32-bit Intel syntax name for reg (e.g. "eax").
func (reg PhysReg) Name32() string {
	names := [...]string{
		RAX: "eax", RCX: "ecx", RDX: "edx", RBX: "ebx",
		RSP: "esp", RBP: "ebp", RSI: "esi", RDI: "edi",
		RegR8: "r8d", RegR9: "r9d", R10: "r10d", R11: "r11d",
		R12: "r12d", R13: "r13d", R14: "r14d", R15: "r15d",
	}

	if int(reg) >= len(names) {
		return "e?"
	}

	return names[reg]
}

// Name16 returns the 16-bit Intel syntax name for reg (e.g. "ax").
func (reg PhysReg) Name16() string {
	names := [...]string{
		RAX: "ax", RCX: "cx", RDX: "dx", RBX: "bx",
		RSP: "sp", RBP: "bp", RSI: "si", RDI: "di",
		RegR8: "r8w", RegR9: "r9w", R10: "r10w", R11: "r11w",
		R12: "r12w", R13: "r13w", R14: "r14w", R15: "r15w",
	}

	if int(reg) >= len(names) {
		return "?w"
	}

	return names[reg]
}

// Name8 returns the low 8-bit Intel syntax name for reg (e.g. "al", "sil").
func (reg PhysReg) Name8() string {
	names := [...]string{
		RAX: "al", RCX: "cl", RDX: "dl", RBX: "bl",
		RSP: "spl", RBP: "bpl", RSI: "sil", RDI: "dil",
		RegR8: "r8b", RegR9: "r9b", R10: "r10b", R11: "r11b",
		R12: "r12b", R13: "r13b", R14: "r14b", R15: "r15b",
	}

	if int(reg) >= len(names) {
		return "?b"
	}

	return names[reg]
}

// VReg identifies a virtual register before register allocation.
type VReg uint32

// Reg unifies physical and virtual registers in MachIR instructions.
type Reg struct {
	IsPhys bool
	Phys   PhysReg
	Virt   VReg
}

// PReg wraps a physical register as a Reg.
func PReg(phys PhysReg) Reg {
	return Reg{IsPhys: true, Phys: phys, Virt: 0}
}

// VRegOf wraps a virtual register as a Reg.
func VRegOf(virt VReg) Reg {
	return Reg{IsPhys: false, Phys: NoPhysReg, Virt: virt}
}

// NoReg represents an unused register operand.
func NoReg() Reg {
	return Reg{IsPhys: true, Phys: NoPhysReg, Virt: 0}
}

// IsValid reports whether reg names a real physical or virtual register.
func (reg Reg) IsValid() bool {
	return !reg.IsPhys || reg.Phys != NoPhysReg
}

// String renders reg for diagnostics and assembly formatting.
func (reg Reg) String() string {
	if !reg.IsValid() {
		return "<none>"
	}

	if reg.IsPhys {
		return reg.Phys.Name64()
	}

	return fmt.Sprintf("vr%d", reg.Virt)
}

var (
	// ErrNilIR indicates Compile received a nil *ir.Module.
	ErrNilIR = errors.New("x86_64.Compile requires a non-nil ir.Module")
	// ErrUnsupportedIR indicates an SSA IR instruction not yet supported by x86-64 codegen.
	ErrUnsupportedIR = errors.New("unsupported SSA IR construct in x86-64 codegen")
	// ErrEncode indicates a machine-code encoding invariant failure.
	ErrEncode = errors.New("x86-64 machine code encoding error")
	// ErrRegAlloc indicates a register allocation invariant failure.
	ErrRegAlloc = errors.New("x86-64 register allocation error")
)
