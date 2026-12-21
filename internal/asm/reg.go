package asm

import "strings"

type regClass uint8

const (
	regNone regClass = iota
	regGPR
	regXMM
	regYMM
	regRIP
)

const (
	sizeNone uint8 = 0
	size8    uint8 = 1
	size16   uint8 = 2
	size32   uint8 = 4
	size64   uint8 = 8
	size128  uint8 = 16
	size256  uint8 = 32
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
	maxVecRegNum    uint8 = 15
	dwarfRegRIP     uint8 = 16
	dwarfRegXMMBase uint8 = 17
)

type regInfo struct {
	class   regClass
	num     uint8
	size    uint8
	high8   bool
	needREX bool
}

type regEntry struct {
	name string
	info regInfo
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

func ymmReg(num uint8) regInfo {
	return regInfo{class: regYMM, num: num, size: size256, high8: false, needREX: false}
}

func lookupReg(raw string) (regInfo, bool) {
	name := strings.ToLower(raw)

	if reg, ok := lookupNumberedReg(name); ok {
		return reg, true
	}

	if reg, ok := lookupGPR64And32(name); ok {
		return reg, true
	}

	if reg, ok := lookupGPR16And8(name); ok {
		return reg, true
	}

	if name == "rip" {
		return regInfo{class: regRIP, num: 0, size: size64, high8: false, needREX: false}, true
	}

	return noReg(), false
}

func lookupNumberedReg(name string) (regInfo, bool) {
	if strings.HasPrefix(name, "xmm") {
		if num, ok := parseRegNum(name[3:], 0, maxVecRegNum); ok {
			return xmmReg(num), true
		}

		return noReg(), false
	}

	if strings.HasPrefix(name, "ymm") {
		if num, ok := parseRegNum(name[3:], 0, maxVecRegNum); ok {
			return ymmReg(num), true
		}

		return noReg(), false
	}

	if len(name) >= opCountTwo && name[0] == 'r' && isDigit(name[1]) {
		return lookupExtGPR(name[1:])
	}

	return noReg(), false
}

func lookupExtGPR(tail string) (regInfo, bool) {
	last := tail[len(tail)-1]

	size := size64
	digits := tail

	switch last {
	case 'd':
		size = size32
		digits = tail[:len(tail)-1]
	case 'w':
		size = size16
		digits = tail[:len(tail)-1]
	case 'b':
		size = size8
		digits = tail[:len(tail)-1]
	}

	num, ok := parseRegNum(digits, extRegThreshold, maxVecRegNum)
	if !ok {
		return noReg(), false
	}

	return gpr(num, size), true
}

func parseRegNum(digits string, minNum, maxNum uint8) (uint8, bool) {
	if len(digits) == 0 || len(digits) > opCountTwo {
		return 0, false
	}

	if len(digits) == opCountTwo && digits[0] == '0' {
		return 0, false
	}

	var acc uint8

	for idx := range len(digits) {
		ch := digits[idx]
		if !isDigit(ch) {
			return 0, false
		}

		acc = acc*baseDec + (ch - '0')
	}

	if acc < minNum || acc > maxNum {
		return 0, false
	}

	return acc, true
}

func lookupGPR64And32(name string) (regInfo, bool) {
	entries := [...]regEntry{
		{name: "rax", info: gpr(regNumRAX, size64)}, {name: "rcx", info: gpr(regNumRCX, size64)},
		{name: "rdx", info: gpr(regNumRDX, size64)}, {name: "rbx", info: gpr(regNumRBX, size64)},
		{name: "rsp", info: gpr(regNumRSP, size64)}, {name: "rbp", info: gpr(regNumRBP, size64)},
		{name: "rsi", info: gpr(regNumRSI, size64)}, {name: "rdi", info: gpr(regNumRDI, size64)},
		{name: "eax", info: gpr(regNumRAX, size32)}, {name: "ecx", info: gpr(regNumRCX, size32)},
		{name: "edx", info: gpr(regNumRDX, size32)}, {name: "ebx", info: gpr(regNumRBX, size32)},
		{name: "esp", info: gpr(regNumRSP, size32)}, {name: "ebp", info: gpr(regNumRBP, size32)},
		{name: "esi", info: gpr(regNumRSI, size32)}, {name: "edi", info: gpr(regNumRDI, size32)},
	}

	for idx := range entries {
		if entries[idx].name == name {
			return entries[idx].info, true
		}
	}

	return noReg(), false
}

func lookupGPR16And8(name string) (regInfo, bool) {
	entries := [...]regEntry{
		{name: "ax", info: gpr(regNumRAX, size16)}, {name: "cx", info: gpr(regNumRCX, size16)},
		{name: "dx", info: gpr(regNumRDX, size16)}, {name: "bx", info: gpr(regNumRBX, size16)},
		{name: "sp", info: gpr(regNumRSP, size16)}, {name: "bp", info: gpr(regNumRBP, size16)},
		{name: "si", info: gpr(regNumRSI, size16)}, {name: "di", info: gpr(regNumRDI, size16)},
		{name: "al", info: gpr(regNumRAX, size8)}, {name: "cl", info: gpr(regNumRCX, size8)},
		{name: "dl", info: gpr(regNumRDX, size8)}, {name: "bl", info: gpr(regNumRBX, size8)},
		{name: "spl", info: gprLowREX(regNumRSP)}, {name: "bpl", info: gprLowREX(regNumRBP)},
		{name: "sil", info: gprLowREX(regNumRSI)}, {name: "dil", info: gprLowREX(regNumRDI)},
		{name: "ah", info: gprHigh8(regNumRSP)}, {name: "ch", info: gprHigh8(regNumRBP)},
		{name: "dh", info: gprHigh8(regNumRSI)}, {name: "bh", info: gprHigh8(regNumRDI)},
	}

	for idx := range entries {
		if entries[idx].name == name {
			return entries[idx].info, true
		}
	}

	return noReg(), false
}

// dwarfRegNum maps an x86-64 register to its System V AMD64 DWARF register number (Fig. 3.36).
func dwarfRegNum(reg regInfo) (uint8, bool) {
	if reg.class == regRIP {
		return dwarfRegRIP, true
	}

	if reg.class == regXMM || reg.class == regYMM {
		return dwarfRegXMMBase + reg.num, true
	}

	if reg.class != regGPR {
		return 0, false
	}

	// DWARF x86-64 swaps RCX (2) and RDX (1) relative to hardware opcode numbers.
	dwarfGPR := [16]uint8{
		0, 2, 1, 3, 7, 6, 4, 5,
		8, 9, 10, 11, 12, 13, 14, 15,
	}

	return dwarfGPR[reg.num], true
}
