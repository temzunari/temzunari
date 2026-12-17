package asm

import "strings"

type regClass uint8

const (
	regNone regClass = iota
	regGPR
	regXMM
	regRIP
)

const (
	sizeNone uint8 = 0
	size8    uint8 = 1
	size16   uint8 = 2
	size32   uint8 = 4
	size64   uint8 = 8
	size128  uint8 = 16
)

const (
	regNumRAX uint8 = 0
	regNumRCX uint8 = 1
	regNumRDX uint8 = 2
	regNumRBX uint8 = 3
	regNumRSP uint8 = 4
	regNumRBP uint8 = 5
	regNumRSI uint8 = 6
	regNumRDI uint8 = 7
	regNumR8  uint8 = 8
	regNumR9  uint8 = 9
	regNumR10 uint8 = 10
	regNumR11 uint8 = 11
	regNumR12 uint8 = 12
	regNumR13 uint8 = 13
	regNumR14 uint8 = 14
	regNumR15 uint8 = 15

	extRegThreshold uint8 = 8
)

type regInfo struct {
	class   regClass
	num     uint8
	size    uint8
	high8   bool
	needREX bool
}

func noReg() regInfo {
	return regInfo{class: regNone, num: 0, size: sizeNone, high8: false, needREX: false}
}

func (reg regInfo) isValid() bool {
	return reg.class != regNone
}

func (reg regInfo) isExtended() bool {
	return reg.num >= extRegThreshold
}

func gpr(num, size uint8) regInfo {
	return regInfo{class: regGPR, num: num, size: size, high8: false, needREX: false}
}

func gprLowREX(num uint8) regInfo {
	return regInfo{class: regGPR, num: num, size: size8, high8: false, needREX: true}
}

func gprHigh8(num uint8) regInfo {
	return regInfo{class: regGPR, num: num, size: size8, high8: true, needREX: false}
}

func xmmReg(num uint8) regInfo {
	return regInfo{class: regXMM, num: num, size: size128, high8: false, needREX: false}
}

func lookupReg(raw string) (regInfo, bool) {
	name := strings.ToLower(raw)

	if reg, ok := lookupGPR64And32(name); ok {
		return reg, true
	}

	if reg, ok := lookupGPR16And8(name); ok {
		return reg, true
	}

	if reg, ok := lookupSpecialAndXMM(name); ok {
		return reg, true
	}

	return noReg(), false
}

func lookupGPR64And32(name string) (regInfo, bool) {
	table := map[string]regInfo{
		"rax": gpr(regNumRAX, size64), "rcx": gpr(regNumRCX, size64),
		"rdx": gpr(regNumRDX, size64), "rbx": gpr(regNumRBX, size64),
		"rsp": gpr(regNumRSP, size64), "rbp": gpr(regNumRBP, size64),
		"rsi": gpr(regNumRSI, size64), "rdi": gpr(regNumRDI, size64),
		"r8": gpr(regNumR8, size64), "r9": gpr(regNumR9, size64),
		"r10": gpr(regNumR10, size64), "r11": gpr(regNumR11, size64),
		"r12": gpr(regNumR12, size64), "r13": gpr(regNumR13, size64),
		"r14": gpr(regNumR14, size64), "r15": gpr(regNumR15, size64),
		"eax": gpr(regNumRAX, size32), "ecx": gpr(regNumRCX, size32),
		"edx": gpr(regNumRDX, size32), "ebx": gpr(regNumRBX, size32),
		"esp": gpr(regNumRSP, size32), "ebp": gpr(regNumRBP, size32),
		"esi": gpr(regNumRSI, size32), "edi": gpr(regNumRDI, size32),
		"r8d": gpr(regNumR8, size32), "r9d": gpr(regNumR9, size32),
		"r10d": gpr(regNumR10, size32), "r11d": gpr(regNumR11, size32),
		"r12d": gpr(regNumR12, size32), "r13d": gpr(regNumR13, size32),
		"r14d": gpr(regNumR14, size32), "r15d": gpr(regNumR15, size32),
	}

	reg, ok := table[name]

	return reg, ok
}

func lookupGPR16And8(name string) (regInfo, bool) {
	table := map[string]regInfo{
		"ax": gpr(regNumRAX, size16), "cx": gpr(regNumRCX, size16),
		"dx": gpr(regNumRDX, size16), "bx": gpr(regNumRBX, size16),
		"sp": gpr(regNumRSP, size16), "bp": gpr(regNumRBP, size16),
		"si": gpr(regNumRSI, size16), "di": gpr(regNumRDI, size16),
		"r8w": gpr(regNumR8, size16), "r9w": gpr(regNumR9, size16),
		"r10w": gpr(regNumR10, size16), "r11w": gpr(regNumR11, size16),
		"r12w": gpr(regNumR12, size16), "r13w": gpr(regNumR13, size16),
		"r14w": gpr(regNumR14, size16), "r15w": gpr(regNumR15, size16),
		"al": gpr(regNumRAX, size8), "cl": gpr(regNumRCX, size8),
		"dl": gpr(regNumRDX, size8), "bl": gpr(regNumRBX, size8),
		"spl": gprLowREX(regNumRSP), "bpl": gprLowREX(regNumRBP),
		"sil": gprLowREX(regNumRSI), "dil": gprLowREX(regNumRDI),
		"r8b": gpr(regNumR8, size8), "r9b": gpr(regNumR9, size8),
		"r10b": gpr(regNumR10, size8), "r11b": gpr(regNumR11, size8),
		"r12b": gpr(regNumR12, size8), "r13b": gpr(regNumR13, size8),
		"r14b": gpr(regNumR14, size8), "r15b": gpr(regNumR15, size8),
		"ah": gprHigh8(regNumRSP), "ch": gprHigh8(regNumRBP),
		"dh": gprHigh8(regNumRSI), "bh": gprHigh8(regNumRDI),
	}

	reg, ok := table[name]

	return reg, ok
}

func lookupSpecialAndXMM(name string) (regInfo, bool) {
	if name == "rip" {
		return regInfo{class: regRIP, num: 0, size: size64, high8: false, needREX: false}, true
	}

	table := map[string]regInfo{
		"xmm0": xmmReg(regNumRAX), "xmm1": xmmReg(regNumRCX),
		"xmm2": xmmReg(regNumRDX), "xmm3": xmmReg(regNumRBX),
		"xmm4": xmmReg(regNumRSP), "xmm5": xmmReg(regNumRBP),
		"xmm6": xmmReg(regNumRSI), "xmm7": xmmReg(regNumRDI),
		"xmm8": xmmReg(regNumR8), "xmm9": xmmReg(regNumR9),
		"xmm10": xmmReg(regNumR10), "xmm11": xmmReg(regNumR11),
		"xmm12": xmmReg(regNumR12), "xmm13": xmmReg(regNumR13),
		"xmm14": xmmReg(regNumR14), "xmm15": xmmReg(regNumR15),
	}

	reg, ok := table[name]

	return reg, ok
}
