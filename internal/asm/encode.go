package asm

import (
	"encoding/binary"
	"math"
)

// x86-64 encoding constants per Intel SDM Vol. 2 / AMD64 APM Vol. 3.
const (
	pfxLock   byte = 0xF0
	pfxRepNE  byte = 0xF2
	pfxRep    byte = 0xF3
	pfxOp16   byte = 0x66
	pfxREX    byte = 0x40
	rexW      byte = 0x08
	rexR      byte = 0x04
	rexX      byte = 0x02
	rexB      byte = 0x01
	escTwoB   byte = 0x0F
	sibAbs32  byte = 0x25
	sibNoIdx  byte = 0x24
	rmMask    byte = 0x07
	modShift       = 6
	regShift       = 3
	scaleShft      = 6
	modMem    byte = 0x00
	modDisp8  byte = 0x01
	modDisp32 byte = 0x02
	modReg    byte = 0x03
	rmSIB     byte = 0x04
	rmDisp32  byte = 0x05

	opMovRM8      byte = 0x88
	opMovRM       byte = 0x89
	opMovMR8      byte = 0x8A
	opMovMR       byte = 0x8B
	opMovImm8Base byte = 0xB0
	opMovImmBase  byte = 0xB8
	opMovMemImm8  byte = 0xC6
	opMovMemImm   byte = 0xC7
	opLea         byte = 0x8D
	opXchgRM8     byte = 0x86
	opXchgRM      byte = 0x87
	opPushRegBase byte = 0x50
	opPopRegBase  byte = 0x58
	opPushImm8    byte = 0x6A
	opPushImm32   byte = 0x68
	opPopMem      byte = 0x8F
	opMovSXD      byte = 0x63
	opCallRel32   byte = 0xE8
	opJmpRel32    byte = 0xE9
	opGroupFF     byte = 0xFF
	opRet         byte = 0xC3
	opNop         byte = 0x90
	opInt3        byte = 0xCC
	opCbw         byte = 0x98
	opCwd         byte = 0x99

	op2Syscall  byte = 0x05
	op2UD2      byte = 0x0B
	op2JccBase  byte = 0x80
	op2SetBase  byte = 0x90
	op2CmovBase byte = 0x40
	op2MovZX8   byte = 0xB6
	op2MovZX16  byte = 0xB7
	op2MovSX8   byte = 0xBE
	op2MovSX16  byte = 0xBF
	op2Bswap    byte = 0xC8

	extPushMem  byte = 6
	extCallInd  byte = 2
	extJmpInd   byte = 4
	minImm8          = -128
	maxImm8          = 127
	rel32Length      = 4
)

type fixupKind uint8

const (
	fixupBranchRel32 fixupKind = iota
	fixupCallPLT32
	fixupRIPRel32
	fixupImm32S
	fixupImm32U
	fixupImm64
)

type instFixup struct {
	kind      fixupKind
	offset    uint64
	endOffset uint64
	expr      *exprNode
}

type encodedInst struct {
	bytes  []byte
	fixups []instFixup
}

type encState struct {
	filename string
	line     int
	constCtx evalContext
	buf      []byte
	fixups   []instFixup
}

func encodeInstruction(filename string, line int, inst instStmt, constCtx evalContext) (encodedInst, error) {
	enc := &encState{
		filename: filename,
		line:     line,
		constCtx: constCtx,
		buf:      nil,
		fixups:   nil,
	}

	err := enc.emitInst(inst)
	if err != nil {
		return encodedInst{}, err
	}

	endOff := lenToUint64(len(enc.buf))
	for idx := range enc.fixups {
		enc.fixups[idx].endOffset = endOff
	}

	return encodedInst{bytes: enc.buf, fixups: enc.fixups}, nil
}

func (e *encState) emitInst(inst instStmt) error {
	e.emitLegacyPrefixes(inst.prefixes)

	if e.encodeZeroOperand(inst) {
		return nil
	}

	if handled, err := e.encodeControl(inst); handled {
		return err
	}

	if handled, err := e.encodeDataMove(inst); handled {
		return err
	}

	if handled, err := e.encodeSSE(inst); handled {
		return err
	}

	return e.encodeALUAndMisc(inst)
}

func (e *encState) emitLegacyPrefixes(pfx instPrefix) {
	if pfx&prefixLock != 0 {
		e.buf = append(e.buf, pfxLock)
	}

	if pfx&prefixRep != 0 {
		e.buf = append(e.buf, pfxRep)
	}

	if pfx&prefixRepNE != 0 {
		e.buf = append(e.buf, pfxRepNE)
	}
}

func (e *encState) encodeZeroOperand(inst instStmt) bool {
	if len(inst.operands) != 0 {
		return false
	}

	fixed := map[string][]byte{
		"nop":     {opNop},
		mnemRet:   {opRet},
		"int3":    {opInt3},
		"ud2":     {escTwoB, op2UD2},
		"syscall": {escTwoB, op2Syscall},
		"hlt":     {0xF4},
		"pause":   {pfxRep, opNop},
		"cpuid":   {escTwoB, 0xA2},
		"rdtsc":   {escTwoB, 0x31},
		"lfence":  {escTwoB, 0xAE, 0xE8},
		"mfence":  {escTwoB, 0xAE, 0xF0},
		"sfence":  {escTwoB, 0xAE, 0xF8},
		"cld":     {0xFC},
		"std":     {0xFD},
		"clc":     {0xF8},
		"stc":     {0xF9},
		"cmc":     {0xF5},
		mnemCbw:   {pfxOp16, opCbw},
		mnemCwde:  {opCbw},
		mnemCdqe:  {pfxREX | rexW, opCbw},
		mnemCwd:   {pfxOp16, opCwd},
		mnemCdq:   {opCwd},
		mnemCqo:   {pfxREX | rexW, opCwd},
		"movsb":   {0xA4},
		"movsw":   {pfxOp16, 0xA5},
		"movsl":   {0xA5},
		mnemMovSD: {0xA5},
		"movsq":   {pfxREX | rexW, 0xA5},
		"stosb":   {0xAA},
		"stosw":   {pfxOp16, 0xAB},
		"stosl":   {0xAB},
		"stosd":   {0xAB},
		"stosq":   {pfxREX | rexW, 0xAB},
		"scasb":   {0xAE},
		"scasw":   {pfxOp16, 0xAF},
		"scasl":   {0xAF},
		"scasd":   {0xAF},
		"scasq":   {pfxREX | rexW, 0xAF},
		"cmpsb":   {0xA6},
		"cmpsw":   {pfxOp16, 0xA7},
		"cmpsl":   {0xA7},
		"cmpsd":   {0xA7},
		"cmpsq":   {pfxREX | rexW, 0xA7},
	}

	if raw, ok := fixed[inst.mnemonic]; ok {
		e.buf = append(e.buf, raw...)

		return true
	}

	return false
}

func (e *encState) encodeControl(inst instStmt) (bool, error) {
	if inst.mnemonic == mnemJmp {
		return true, e.encodeJumpOrCall(inst, true)
	}

	if inst.mnemonic == mnemCall {
		return true, e.encodeJumpOrCall(inst, false)
	}

	if len(inst.mnemonic) > 1 && inst.mnemonic[0] == 'j' {
		if condCode, ok := lookupCondCode(inst.mnemonic[1:]); ok {
			return true, e.encodeJcc(inst, condCode)
		}
	}

	return false, nil
}

func (e *encState) encodeJumpOrCall(inst instStmt, isJmp bool) error {
	if len(inst.operands) != opCountOne {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 1 operand", inst.mnemonic)
	}

	target := inst.operands[0]
	if target.kind == opSym {
		opcode := opCallRel32
		fixKind := fixupCallPLT32

		if isJmp {
			opcode = opJmpRel32
			fixKind = fixupBranchRel32
		}

		e.buf = append(e.buf, opcode)
		e.emitRel32Placeholder(fixKind, target.expr)

		return nil
	}

	ext := extCallInd
	if isJmp {
		ext = extJmpInd
	}

	if target.kind == opReg {
		if target.reg.class != regGPR || target.reg.size != size64 {
			return asmErr(ErrOperand, e.filename, e.line, "indirect %s requires 64-bit register", inst.mnemonic)
		}

		return e.emitOpcodeRegRM(sizeNone, false, opGroupFF, ext, target)
	}

	if target.kind == opMem {
		return e.emitOpcodeRegRM(sizeNone, false, opGroupFF, ext, target)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid %s target operand", inst.mnemonic)
}

func (e *encState) encodeJcc(inst instStmt, condCode byte) error {
	if len(inst.operands) != opCountOne || inst.operands[0].kind != opSym {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects a branch label operand", inst.mnemonic)
	}

	e.buf = append(e.buf, escTwoB, op2JccBase|condCode)
	e.emitRel32Placeholder(fixupBranchRel32, inst.operands[0].expr)

	return nil
}

func (e *encState) encodeDataMove(inst instStmt) (bool, error) {
	if inst.mnemonic == mnemMovQ {
		if hasXMMOperand(inst.operands) {
			return false, nil
		}

		inst.opSize = size64

		return true, e.encodeMov(inst)
	}

	handlers := map[string]func(instStmt) error{
		"mov":      e.encodeMov,
		mnemMovAbs: e.encodeMovAbs,
		mnemMovZX:  func(ins instStmt) error { return e.encodeMovExtend(ins, false) },
		mnemMovSX:  func(ins instStmt) error { return e.encodeMovExtend(ins, true) },
		mnemMovSXD: e.encodeMovSXD,
		"lea":      e.encodeLea,
		"xchg":     e.encodeXchg,
		"push":     e.encodePush,
		"pop":      e.encodePop,
		"bswap":    e.encodeBswap,
	}

	if handler, ok := handlers[inst.mnemonic]; ok {
		return true, handler(inst)
	}

	return false, nil
}

func (e *encState) encodeMov(inst instStmt) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "mov expects 2 operands")
	}

	dst, src := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	if src.kind == opImm {
		return e.encodeMovImm(dst, src.expr, size)
	}

	return e.encodeMovRegMem(dst, src, size)
}

func (e *encState) encodeMovImm(dst operand, expr *exprNode, size uint8) error {
	if dst.kind == opReg {
		return e.encodeMovRegImm(dst.reg, expr, size)
	}

	if dst.kind == opMem {
		return e.encodeMovMemImm(dst, expr, size)
	}

	return asmErr(ErrOperand, e.filename, e.line, "unsupported mov immediate destination")
}

func (e *encState) encodeMovRegMem(dst, src operand, size uint8) error {
	if dst.kind == opReg && (src.kind == opReg || src.kind == opMem) {
		opcode := opMovMR
		if size == size8 {
			opcode = opMovMR8
		}

		return e.emitOpcodeRegObjRM(size, false, opcode, dst.reg, src)
	}

	if dst.kind == opMem && src.kind == opReg {
		opcode := opMovRM
		if size == size8 {
			opcode = opMovRM8
		}

		return e.emitOpcodeRegObjRM(size, false, opcode, src.reg, dst)
	}

	return asmErr(ErrOperand, e.filename, e.line, "unsupported mov operand combination")
}

func (e *encState) encodeMovRegImm(dst regInfo, expr *exprNode, size uint8) error {
	if dst.class != regGPR {
		return asmErr(ErrOperand, e.filename, e.line, "mov immediate requires GPR destination")
	}

	val, isConst := e.tryEvalConst(expr)

	if size == size64 {
		if isConst && val >= math.MinInt32 && val <= math.MaxInt32 {
			return e.encodeMovRegImmSign32(dst, val)
		}

		return e.encodeMovAbsReg(dst, expr, val, isConst)
	}

	if size == size16 {
		e.buf = append(e.buf, pfxOp16)
	}

	err := e.emitREX(false, false, false, dst.isExtended(), dst.needREX, dst.high8)
	if err != nil {
		return err
	}

	baseOp := opMovImmBase
	if size == size8 {
		baseOp = opMovImm8Base
	}

	e.buf = append(e.buf, baseOp|(dst.num&rmMask))

	return e.emitImmExpr(expr, size, fixupImm32U)
}

func (e *encState) encodeMovRegImmSign32(dst regInfo, val int64) error {
	err := e.emitREX(true, false, false, dst.isExtended(), false, false)
	if err != nil {
		return err
	}

	e.buf = append(e.buf, opMovMemImm, modRM(modReg, 0, dst.num))
	e.emitU32(int64ToU32(val))

	return nil
}

func (e *encState) encodeMovAbs(inst instStmt) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg || inst.operands[1].kind != opImm {
		return asmErr(ErrOperand, e.filename, e.line, "movabs expects reg64, imm64")
	}

	dst := inst.operands[0].reg
	if dst.class != regGPR || dst.size != size64 {
		return asmErr(ErrOperand, e.filename, e.line, "movabs requires 64-bit GPR")
	}

	val, isConst := e.tryEvalConst(inst.operands[1].expr)

	return e.encodeMovAbsReg(dst, inst.operands[1].expr, val, isConst)
}

func (e *encState) encodeMovAbsReg(dst regInfo, expr *exprNode, val int64, isConst bool) error {
	err := e.emitREX(true, false, false, dst.isExtended(), false, false)
	if err != nil {
		return err
	}

	e.buf = append(e.buf, opMovImmBase|(dst.num&rmMask))

	if isConst {
		e.emitU64(int64ToU64(val))

		return nil
	}

	e.fixups = append(e.fixups, instFixup{
		kind: fixupImm64, offset: lenToUint64(len(e.buf)), endOffset: 0, expr: expr,
	})
	e.emitU64(0)

	return nil
}

func (e *encState) encodeMovMemImm(dst operand, expr *exprNode, size uint8) error {
	opcode := opMovMemImm
	immSize := size

	switch size {
	case size8:
		opcode = opMovMemImm8
	case size64:
		immSize = size32
	}

	err := e.emitOpcodeRegRM(size, false, opcode, 0, dst)
	if err != nil {
		return err
	}

	return e.emitImmExpr(expr, immSize, fixupImm32S)
}

func (e *encState) encodeMovExtend(inst instStmt, signed bool) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects reg, r/m", inst.mnemonic)
	}

	dst := inst.operands[0].reg
	src := inst.operands[1]

	srcSize := inst.srcSize
	if srcSize == sizeNone {
		srcSize = inferOperandSize(src)
	}

	dstSize := inst.opSize
	if dstSize == sizeNone {
		dstSize = dst.size
	}

	if srcSize != size8 && srcSize != size16 {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires 8-bit or 16-bit source", inst.mnemonic)
	}

	op2 := selectExtendOpcode(signed, srcSize)

	return e.emitOpcodeRegObjRM(dstSize, true, op2, dst, src)
}

func selectExtendOpcode(signed bool, srcSize uint8) byte {
	if signed {
		if srcSize == size16 {
			return op2MovSX16
		}

		return op2MovSX8
	}

	if srcSize == size16 {
		return op2MovZX16
	}

	return op2MovZX8
}

func (e *encState) encodeMovSXD(inst instStmt) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "movsxd expects reg64, r/m32")
	}

	return e.emitOpcodeRegObjRM(size64, false, opMovSXD, inst.operands[0].reg, inst.operands[1])
}

func (e *encState) encodeLea(inst instStmt) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg || inst.operands[1].kind != opMem {
		return asmErr(ErrOperand, e.filename, e.line, "lea expects reg, mem")
	}

	dst := inst.operands[0].reg

	size := inst.opSize
	if size == sizeNone {
		size = dst.size
	}

	return e.emitOpcodeRegObjRM(size, false, opLea, dst, inst.operands[1])
}

func (e *encState) encodeXchg(inst instStmt) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "xchg expects 2 operands")
	}

	dst, src := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	opcode := opXchgRM
	if size == size8 {
		opcode = opXchgRM8
	}

	if dst.kind == opReg && (src.kind == opReg || src.kind == opMem) {
		return e.emitOpcodeRegObjRM(size, false, opcode, dst.reg, src)
	}

	if dst.kind == opMem && src.kind == opReg {
		return e.emitOpcodeRegObjRM(size, false, opcode, src.reg, dst)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid xchg operands")
}

func (e *encState) encodePush(inst instStmt) error {
	if len(inst.operands) != opCountOne {
		return asmErr(ErrOperand, e.filename, e.line, "push expects 1 operand")
	}

	target := inst.operands[0]

	switch target.kind {
	case opReg:
		return e.encodePushPopReg(target.reg, opPushRegBase, "push")
	case opImm:
		return e.encodePushImm(target.expr)
	case opMem:
		return e.emitOpcodeRegRM(sizeNone, false, opGroupFF, extPushMem, target)
	case opNone, opSym:
		return asmErr(ErrOperand, e.filename, e.line, "invalid push operand")
	default:
		return asmErr(ErrOperand, e.filename, e.line, "invalid push operand")
	}
}

func (e *encState) encodePushImm(expr *exprNode) error {
	val, isConst := e.tryEvalConst(expr)
	if isConst && val >= minImm8 && val <= maxImm8 {
		e.buf = append(e.buf, opPushImm8, int64LowByte(val))

		return nil
	}

	e.buf = append(e.buf, opPushImm32)

	return e.emitImmExpr(expr, size32, fixupImm32S)
}

func (e *encState) encodePushPopReg(reg regInfo, baseOp byte, name string) error {
	if reg.class != regGPR || (reg.size != size64 && reg.size != size16) {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires 64-bit or 16-bit GPR", name)
	}

	if reg.size == size16 {
		e.buf = append(e.buf, pfxOp16)
	}

	err := e.emitREX(false, false, false, reg.isExtended(), false, false)
	if err != nil {
		return err
	}

	e.buf = append(e.buf, baseOp|(reg.num&rmMask))

	return nil
}

func (e *encState) encodePop(inst instStmt) error {
	if len(inst.operands) != opCountOne {
		return asmErr(ErrOperand, e.filename, e.line, "pop expects 1 operand")
	}

	target := inst.operands[0]
	if target.kind == opReg {
		return e.encodePushPopReg(target.reg, opPopRegBase, "pop")
	}

	if target.kind == opMem {
		return e.emitOpcodeRegRM(sizeNone, false, opPopMem, 0, target)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid pop operand")
}

func (e *encState) encodeBswap(inst instStmt) error {
	if len(inst.operands) != opCountOne || inst.operands[0].kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "bswap expects 32-bit or 64-bit GPR")
	}

	reg := inst.operands[0].reg
	if reg.class != regGPR || (reg.size != size32 && reg.size != size64) {
		return asmErr(ErrOperand, e.filename, e.line, "bswap requires 32-bit or 64-bit GPR")
	}

	err := e.emitREX(reg.size == size64, false, false, reg.isExtended(), false, false)
	if err != nil {
		return err
	}

	e.buf = append(e.buf, escTwoB, op2Bswap|(reg.num&rmMask))

	return nil
}

func (e *encState) emitOpcodeRegObjRM(size uint8, twoByte bool, opcode byte, reg regInfo, rmOp operand) error {
	if size == size16 {
		e.buf = append(e.buf, pfxOp16)
	}

	wBit := size == size64

	return e.emitPrefixedModRM(0, wBit, twoByte, opcode, reg.num, reg.isExtended(), reg.needREX, reg.high8, rmOp)
}

func (e *encState) emitOpcodeRegRM(size uint8, twoByte bool, opcode, regExt byte, rmOp operand) error {
	if size == size16 {
		e.buf = append(e.buf, pfxOp16)
	}

	wBit := size == size64

	return e.emitPrefixedModRM(0, wBit, twoByte, opcode, regExt, false, false, false, rmOp)
}

func (e *encState) emitPrefixedModRM(
	mandatoryPfx byte,
	wBit, twoByte bool,
	opcode, regField byte,
	regExt, regNeedREX, regHigh8 bool,
	rmOp operand,
) error {
	if mandatoryPfx != 0 {
		e.buf = append(e.buf, mandatoryPfx)
	}

	if rmOp.kind == opReg {
		err := e.emitREX(
			wBit, regExt, false, rmOp.reg.isExtended(),
			regNeedREX || rmOp.reg.needREX, regHigh8 || rmOp.reg.high8,
		)
		if err != nil {
			return err
		}

		if twoByte {
			e.buf = append(e.buf, escTwoB)
		}

		e.buf = append(e.buf, opcode, modRM(modReg, regField, rmOp.reg.num))

		return nil
	}

	if rmOp.kind != opMem {
		return asmErr(ErrOperand, e.filename, e.line, "expected register or memory operand")
	}

	return e.emitMemModRM(wBit, twoByte, opcode, regField, regExt, regNeedREX, regHigh8, rmOp.mem)
}

func (e *encState) emitMemModRM(
	wBit, twoByte bool,
	opcode, regField byte,
	regExt, regNeedREX, regHigh8 bool,
	mem memOperand,
) error {
	xBit := mem.index.isValid() && mem.index.isExtended()
	bBit := mem.base.isValid() && mem.base.isExtended()

	err := e.emitREX(wBit, regExt, xBit, bBit, regNeedREX, regHigh8)
	if err != nil {
		return err
	}

	if twoByte {
		e.buf = append(e.buf, escTwoB)
	}

	e.buf = append(e.buf, opcode)

	return e.emitMemAddressing(regField, mem)
}

func (e *encState) emitMemAddressing(regField byte, mem memOperand) error {
	if mem.ripRel {
		if mem.base.isValid() || mem.index.isValid() {
			return asmErr(ErrOperand, e.filename, e.line, "RIP-relative operand cannot have base or index register")
		}

		e.buf = append(e.buf, modRM(modMem, regField, rmDisp32))
		e.emitRel32Placeholder(fixupRIPRel32, mem.disp)

		return nil
	}

	if !mem.base.isValid() && !mem.index.isValid() {
		e.buf = append(e.buf, modRM(modMem, regField, rmSIB), sibAbs32)

		return e.emitDisp32(mem.disp)
	}

	if mem.index.isValid() && mem.index.num == regNumRSP {
		return asmErr(ErrOperand, e.filename, e.line, "rsp cannot be used as an index register")
	}

	if !mem.base.isValid() {
		e.buf = append(e.buf, modRM(modMem, regField, rmSIB), encodeSIB(mem.scale, mem.index.num, rmDisp32))

		return e.emitDisp32(mem.disp)
	}

	return e.emitBaseMemAddressing(regField, mem)
}

func (e *encState) emitBaseMemAddressing(regField byte, mem memOperand) error {
	dispVal, hasConstDisp := e.evalMemDisp(mem.disp)
	mod := selectDispMod(mem.base, dispVal, hasConstDisp)

	e.emitModRMAndSIB(mod, regField, mem)

	if mod == modDisp8 {
		e.buf = append(e.buf, int64LowByte(dispVal))

		return nil
	}

	if mod == modDisp32 {
		return e.emitDisp32(mem.disp)
	}

	return nil
}

func (e *encState) evalMemDisp(disp *exprNode) (int64, bool) {
	if disp == nil {
		return 0, true
	}

	return e.tryEvalConst(disp)
}

func selectDispMod(base regInfo, dispVal int64, hasConstDisp bool) byte {
	needsDisp0 := (base.num & rmMask) == rmDisp32

	if hasConstDisp && dispVal == 0 && !needsDisp0 {
		return modMem
	}

	if hasConstDisp && dispVal >= minImm8 && dispVal <= maxImm8 {
		return modDisp8
	}

	return modDisp32
}

func (e *encState) emitModRMAndSIB(mod, regField byte, mem memOperand) {
	needSIB := mem.index.isValid() || (mem.base.num&rmMask) == rmSIB
	if !needSIB {
		e.buf = append(e.buf, modRM(mod, regField, mem.base.num))

		return
	}

	e.buf = append(e.buf, modRM(mod, regField, rmSIB))

	if mem.index.isValid() {
		e.buf = append(e.buf, encodeSIB(mem.scale, mem.index.num, mem.base.num))

		return
	}

	e.buf = append(e.buf, sibNoIdx)
}

func (e *encState) emitDisp32(expr *exprNode) error {
	if expr == nil {
		e.emitU32(0)

		return nil
	}

	val, isConst := e.tryEvalConst(expr)
	if isConst {
		e.emitU32(int64ToU32(val))

		return nil
	}

	e.fixups = append(e.fixups, instFixup{
		kind: fixupImm32S, offset: lenToUint64(len(e.buf)), endOffset: 0, expr: expr,
	})
	e.emitU32(0)

	return nil
}

func (e *encState) emitRel32Placeholder(kind fixupKind, expr *exprNode) {
	if expr == nil {
		e.emitU32(0)

		return
	}

	e.fixups = append(e.fixups, instFixup{
		kind: kind, offset: lenToUint64(len(e.buf)), endOffset: 0, expr: expr,
	})
	e.emitU32(0)
}

func (e *encState) emitImmExpr(expr *exprNode, size uint8, symFixup fixupKind) error {
	val, isConst := e.tryEvalConst(expr)
	if isConst {
		return e.emitConstImm(val, size)
	}

	if size != size32 && size != size64 {
		return asmErr(ErrRelocation, e.filename, e.line, "symbolic immediate requires 32-bit or 64-bit width")
	}

	if size == size64 {
		e.fixups = append(e.fixups, instFixup{
			kind: fixupImm64, offset: lenToUint64(len(e.buf)), endOffset: 0, expr: expr,
		})
		e.emitU64(0)

		return nil
	}

	e.fixups = append(e.fixups, instFixup{
		kind: symFixup, offset: lenToUint64(len(e.buf)), endOffset: 0, expr: expr,
	})
	e.emitU32(0)

	return nil
}

func (e *encState) emitConstImm(val int64, size uint8) error {
	raw := int64ToU64(val)

	switch size {
	case size8:
		e.buf = append(e.buf, byte(raw&byteMask))
	case size16:
		var tmp [size16]byte

		binary.LittleEndian.PutUint16(tmp[:], uint16(raw&wordMask))
		e.buf = append(e.buf, tmp[:]...)
	case size32:
		e.emitU32(uint32(raw & math.MaxUint32))
	case size64:
		e.emitU64(raw)
	default:
		return asmErr(ErrEncode, e.filename, e.line, "invalid immediate size %d", size)
	}

	return nil
}

func (e *encState) emitREX(rexBitW, rexBitR, rexBitX, rexBitB, forceREX, hasHigh8 bool) error {
	rex := byte(0)
	if rexBitW {
		rex |= rexW
	}

	if rexBitR {
		rex |= rexR
	}

	if rexBitX {
		rex |= rexX
	}

	if rexBitB {
		rex |= rexB
	}

	if rex == 0 && !forceREX {
		return nil
	}

	if hasHigh8 {
		return asmErr(ErrEncode, e.filename, e.line, "cannot use ah/ch/dh/bh with REX prefix")
	}

	e.buf = append(e.buf, pfxREX|rex)

	return nil
}

func (e *encState) tryEvalConst(expr *exprNode) (int64, bool) {
	if expr == nil {
		return 0, true
	}

	res, err := evalExpr(expr, e.constCtx)
	if err != nil || !res.isConst() {
		return 0, false
	}

	return res.val, true
}

func (e *encState) resolveOpSize(explicit uint8, ops ...operand) (uint8, error) {
	size := explicit

	for _, oper := range ops {
		inferred := inferOperandSize(oper)
		if inferred == sizeNone {
			continue
		}

		if size == sizeNone {
			size = inferred
		} else if size != inferred {
			return sizeNone, asmErr(ErrOperand, e.filename, e.line, "operand size mismatch (%d vs %d)", size, inferred)
		}
	}

	if size == sizeNone {
		return sizeNone, asmErr(ErrOperand, e.filename, e.line, "ambiguous operand size")
	}

	return size, nil
}

func inferOperandSize(oper operand) uint8 {
	if oper.kind == opReg {
		return oper.reg.size
	}

	if oper.kind == opMem {
		return oper.mem.sizeHint
	}

	return sizeNone
}

func hasXMMOperand(ops []operand) bool {
	for _, oper := range ops {
		if oper.kind == opReg && oper.reg.class == regXMM {
			return true
		}
	}

	return false
}

func modRM(mod, reg, rmField byte) byte {
	return (mod << modShift) | ((reg & rmMask) << regShift) | (rmField & rmMask)
}

func encodeSIB(scale, index, base byte) byte {
	var scaleBits byte

	switch scale {
	case scaleTwo:
		scaleBits = 1
	case scaleFour:
		scaleBits = 2
	case scaleEight:
		scaleBits = 3
	default:
		scaleBits = 0
	}

	return (scaleBits << scaleShft) | ((index & rmMask) << regShift) | (base & rmMask)
}

func (e *encState) emitU32(val uint32) {
	var tmp [rel32Length]byte

	binary.LittleEndian.PutUint32(tmp[:], val)
	e.buf = append(e.buf, tmp[:]...)
}

func (e *encState) emitU64(val uint64) {
	var tmp [size64]byte

	binary.LittleEndian.PutUint64(tmp[:], val)
	e.buf = append(e.buf, tmp[:]...)
}

func int64LowByte(val int64) byte {
	return byte(int64ToU64(val) & byteMask)
}

func int64ToU32(val int64) uint32 {
	return uint32(int64ToU64(val) & math.MaxUint32)
}

func int64ToU64(val int64) uint64 {
	if val >= 0 {
		return uint64(val)
	}

	shifted := -(val + 1)
	if shifted < 0 {
		return 0
	}

	return ^uint64(shifted)
}

func lenToUint64(length int) uint64 {
	if length <= 0 {
		return 0
	}

	return uint64(length)
}
