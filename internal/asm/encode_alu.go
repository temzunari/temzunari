package asm

import (
	"math"
	"strings"
)

const (
	opAddRM8  byte = 0x00
	opAddRM   byte = 0x01
	opAddMR8  byte = 0x02
	opAddMR   byte = 0x03
	opOrRM8   byte = 0x08
	opOrRM    byte = 0x09
	opOrMR8   byte = 0x0A
	opOrMR    byte = 0x0B
	opAdcRM8  byte = 0x10
	opAdcRM   byte = 0x11
	opAdcMR8  byte = 0x12
	opAdcMR   byte = 0x13
	opSbbRM8  byte = 0x18
	opSbbRM   byte = 0x19
	opSbbMR8  byte = 0x1A
	opSbbMR   byte = 0x1B
	opAndRM8  byte = 0x20
	opAndRM   byte = 0x21
	opAndMR8  byte = 0x22
	opAndMR   byte = 0x23
	opSubRM8  byte = 0x28
	opSubRM   byte = 0x29
	opSubMR8  byte = 0x2A
	opSubMR   byte = 0x2B
	opXorRM8  byte = 0x30
	opXorRM   byte = 0x31
	opXorMR8  byte = 0x32
	opXorMR   byte = 0x33
	opCmpRM8  byte = 0x38
	opCmpRM   byte = 0x39
	opCmpMR8  byte = 0x3A
	opCmpMR   byte = 0x3B

	opALUImm8Ext8 byte = 0x80
	opALUImm32    byte = 0x81
	opALUImm8     byte = 0x83
	opTestRM8     byte = 0x84
	opTestRM      byte = 0x85
	opShift18     byte = 0xD0
	opShift1      byte = 0xD1
	opShiftCL8    byte = 0xD2
	opShiftCL     byte = 0xD3
	opShiftImm8   byte = 0xC0
	opShiftImm    byte = 0xC1
	opUnary8      byte = 0xF6
	opUnary       byte = 0xF7
	opIncDec8     byte = 0xFE
	opIncDec      byte = 0xFF
	opIMulImm32   byte = 0x69
	opIMulImm8    byte = 0x6B
	op2IMulRM     byte = 0xAF
	op2BitTest    byte = 0xA3
	op2BitSet     byte = 0xAB
	op2BitReset   byte = 0xB3
	op2BitComp    byte = 0xBB
	op2BitImm     byte = 0xBA
	op2BSF        byte = 0xBC
	op2BSR        byte = 0xBD
	op2Popcnt     byte = 0xB8
	op2Cmpxchg8   byte = 0xB0
	op2Cmpxchg    byte = 0xB1
	op2Xadd8      byte = 0xC0
	op2Xadd       byte = 0xC1
	op3Crc32Byte  byte = 0xF0
	op3Crc32Word  byte = 0xF1

	extAdd     byte = 0
	extOr      byte = 1
	extAdc     byte = 2
	extSbb     byte = 3
	extAnd     byte = 4
	extSub     byte = 5
	extXor     byte = 6
	extCmp     byte = 7
	extRol     byte = 0
	extRor     byte = 1
	extShl     byte = 4
	extShr     byte = 5
	extSar     byte = 7
	extBitTest byte = 4
	extBitSet  byte = 5
	extBitRst  byte = 6
	extBitCmp  byte = 7
	extTestImm byte = 0
	extNot     byte = 2
	extNeg     byte = 3
	extMul     byte = 4
	extIMul    byte = 5
	extDiv     byte = 6
	extIDiv    byte = 7
	extInc     byte = 0
	extDec     byte = 1
)

type aluOpSpec struct {
	rmReg8 byte
	rmReg  byte
	regRM8 byte
	regRM  byte
	immExt byte
}

func lookupALUOp(mnem string) (aluOpSpec, bool) {
	type entry struct {
		name string
		spec aluOpSpec
	}

	table := [...]entry{
		{name: "add", spec: aluOpSpec{rmReg8: opAddRM8, rmReg: opAddRM, regRM8: opAddMR8, regRM: opAddMR, immExt: extAdd}},
		{name: "or", spec: aluOpSpec{rmReg8: opOrRM8, rmReg: opOrRM, regRM8: opOrMR8, regRM: opOrMR, immExt: extOr}},
		{name: "adc", spec: aluOpSpec{rmReg8: opAdcRM8, rmReg: opAdcRM, regRM8: opAdcMR8, regRM: opAdcMR, immExt: extAdc}},
		{name: "sbb", spec: aluOpSpec{rmReg8: opSbbRM8, rmReg: opSbbRM, regRM8: opSbbMR8, regRM: opSbbMR, immExt: extSbb}},
		{name: "and", spec: aluOpSpec{rmReg8: opAndRM8, rmReg: opAndRM, regRM8: opAndMR8, regRM: opAndMR, immExt: extAnd}},
		{name: "sub", spec: aluOpSpec{rmReg8: opSubRM8, rmReg: opSubRM, regRM8: opSubMR8, regRM: opSubMR, immExt: extSub}},
		{name: "xor", spec: aluOpSpec{rmReg8: opXorRM8, rmReg: opXorRM, regRM8: opXorMR8, regRM: opXorMR, immExt: extXor}},
		{name: "cmp", spec: aluOpSpec{rmReg8: opCmpRM8, rmReg: opCmpRM, regRM8: opCmpMR8, regRM: opCmpMR, immExt: extCmp}},
	}

	for idx := range table {
		if table[idx].name == mnem {
			return table[idx].spec, true
		}
	}

	return aluOpSpec{rmReg8: 0, rmReg: 0, regRM8: 0, regRM: 0, immExt: 0}, false
}

func (e *encState) encodeALUAndMisc(inst instStmt) error {
	if hasVectorOperand(inst.operands) {
		return asmErr(ErrOperand, e.filename, e.line, "%s does not accept vector operands", inst.mnemonic)
	}

	if spec, ok := lookupALUOp(inst.mnemonic); ok {
		return e.encodeBinaryALU(inst, spec)
	}

	if ext, ok := lookupShiftExt(inst.mnemonic); ok {
		return e.encodeShift(inst, ext)
	}

	if strings.HasPrefix(inst.mnemonic, "set") {
		if condCode, ok := lookupCondCode(inst.mnemonic[3:]); ok {
			return e.encodeSetcc(inst, condCode)
		}
	}

	if strings.HasPrefix(inst.mnemonic, "cmov") {
		if condCode, ok := lookupCondCode(inst.mnemonic[4:]); ok {
			return e.encodeCmovcc(inst, condCode)
		}
	}

	return e.encodeSpecialALU(inst)
}

func (e *encState) encodeSpecialALU(inst instStmt) error {
	switch inst.mnemonic {
	case "test":
		return e.encodeTest(inst)
	case "imul":
		return e.encodeIMul(inst)
	case "mul":
		return e.encodeUnaryF6F7(inst, extMul)
	case "div":
		return e.encodeUnaryF6F7(inst, extDiv)
	case "idiv":
		return e.encodeUnaryF6F7(inst, extIDiv)
	case "not":
		return e.encodeUnaryF6F7(inst, extNot)
	case "neg":
		return e.encodeUnaryF6F7(inst, extNeg)
	default:
		return e.encodeSpecialALUExtra(inst)
	}
}

func (e *encState) encodeSpecialALUExtra(inst instStmt) error {
	switch inst.mnemonic {
	case "inc":
		return e.encodeIncDec(inst, extInc)
	case "dec":
		return e.encodeIncDec(inst, extDec)
	case mnemBt, mnemBts, mnemBtr, mnemBtc:
		return e.encodeBitTest(inst)
	case mnemBsf, mnemBsr, mnemLzcnt, mnemTzcnt, mnemPopcnt:
		return e.encodeBitScan(inst)
	case mnemCrc32:
		return e.encodeCrc32(inst)
	case "xadd":
		return e.encodeAtomicRMReg(inst, op2Xadd8, op2Xadd)
	case "cmpxchg":
		return e.encodeAtomicRMReg(inst, op2Cmpxchg8, op2Cmpxchg)
	default:
		return asmErr(ErrEncode, e.filename, e.line, "unsupported instruction %q", inst.mnemonic)
	}
}

func (e *encState) encodeBinaryALU(inst instStmt, spec aluOpSpec) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 2 operands", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	if src.kind == opImm {
		return e.encodeALUImm(dst, src.expr, size, spec.immExt)
	}

	return e.encodeALURegMem(inst.mnemonic, dst, src, size, spec)
}

func (e *encState) encodeALURegMem(mnem string, dst, src operand, size uint8, spec aluOpSpec) error {
	if (dst.kind == opReg || dst.kind == opMem) && src.kind == opReg {
		opcode := spec.rmReg
		if size == size8 {
			opcode = spec.rmReg8
		}

		return e.emitOpcodeRegObjRM(size, false, opcode, src.reg, dst)
	}

	if dst.kind == opReg && src.kind == opMem {
		opcode := spec.regRM
		if size == size8 {
			opcode = spec.regRM8
		}

		return e.emitOpcodeRegObjRM(size, false, opcode, dst.reg, src)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid %s operand combination", mnem)
}

func (e *encState) encodeALUImm(dst operand, expr *exprNode, size, ext byte) error {
	if size == size8 {
		err := e.emitOpcodeRegRM(size8, false, opALUImm8Ext8, ext, dst)
		if err != nil {
			return err
		}

		return e.emitImmExpr(expr, size8, fixupImm32S)
	}

	val, isConst := e.tryEvalConst(expr)
	if isConst && val >= minImm8 && val <= maxImm8 {
		err := e.emitOpcodeRegRM(size, false, opALUImm8, ext, dst)
		if err != nil {
			return err
		}

		e.buf = append(e.buf, int64LowByte(val))

		return nil
	}

	err := e.emitOpcodeRegRM(size, false, opALUImm32, ext, dst)
	if err != nil {
		return err
	}

	immSize, err := e.resolveALUImmSize(size, isConst, val)
	if err != nil {
		return err
	}

	return e.emitImmExpr(expr, immSize, fixupImm32S)
}

func (e *encState) resolveALUImmSize(size uint8, isConst bool, val int64) (uint8, error) {
	if size != size64 {
		return size, nil
	}

	if isConst && (val < math.MinInt32 || val > math.MaxInt32) {
		return 0, asmErr(ErrOperand, e.filename, e.line, "64-bit ALU immediate %d overflows signed int32", val)
	}

	return size32, nil
}

func (e *encState) encodeTest(inst instStmt) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "test expects 2 operands")
	}

	dst, src := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	if src.kind == opImm {
		return e.encodeTestImm(dst, src.expr, size)
	}

	opcode := opTestRM
	if size == size8 {
		opcode = opTestRM8
	}

	if (dst.kind == opReg || dst.kind == opMem) && src.kind == opReg {
		return e.emitOpcodeRegObjRM(size, false, opcode, src.reg, dst)
	}

	if dst.kind == opReg && src.kind == opMem {
		return e.emitOpcodeRegObjRM(size, false, opcode, dst.reg, src)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid test operands")
}

func (e *encState) encodeTestImm(dst operand, expr *exprNode, size uint8) error {
	opcode := opUnary
	immSize := size

	switch size {
	case size8:
		opcode = opUnary8
	case size64:
		immSize = size32
	}

	err := e.emitOpcodeRegRM(size, false, opcode, extTestImm, dst)
	if err != nil {
		return err
	}

	return e.emitImmExpr(expr, immSize, fixupImm32S)
}

func (e *encState) encodeIMul(inst instStmt) error {
	switch len(inst.operands) {
	case opCountOne:
		return e.encodeUnaryF6F7(inst, extIMul)
	case opCountTwo:
		return e.encodeIMulTwo(inst)
	case opCountThree:
		return e.encodeIMulThree(inst)
	default:
		return asmErr(ErrOperand, e.filename, e.line, "imul expects 1, 2, or 3 operands")
	}
}

func (e *encState) encodeIMulTwo(inst instStmt) error {
	dst, src := inst.operands[0], inst.operands[1]
	if dst.kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "2-operand imul requires register destination")
	}

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	if src.kind == opImm {
		return e.encodeIMul3(dst.reg, dst, src.expr, size)
	}

	return e.emitOpcodeRegObjRM(size, true, op2IMulRM, dst.reg, src)
}

func (e *encState) encodeIMulThree(inst instStmt) error {
	dst, src, imm := inst.operands[0], inst.operands[1], inst.operands[2]
	if dst.kind != opReg || imm.kind != opImm {
		return asmErr(ErrOperand, e.filename, e.line, "3-operand imul requires reg, r/m, imm")
	}

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	return e.encodeIMul3(dst.reg, src, imm.expr, size)
}

func (e *encState) encodeIMul3(dst regInfo, src operand, imm *exprNode, size uint8) error {
	val, isConst := e.tryEvalConst(imm)
	if isConst && val >= minImm8 && val <= maxImm8 {
		err := e.emitOpcodeRegObjRM(size, false, opIMulImm8, dst, src)
		if err != nil {
			return err
		}

		e.buf = append(e.buf, int64LowByte(val))

		return nil
	}

	err := e.emitOpcodeRegObjRM(size, false, opIMulImm32, dst, src)
	if err != nil {
		return err
	}

	immSize := size
	if size == size64 {
		immSize = size32
	}

	return e.emitImmExpr(imm, immSize, fixupImm32S)
}

func (e *encState) encodeUnaryF6F7(inst instStmt, ext byte) error {
	if len(inst.operands) != opCountOne {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 1 operand", inst.mnemonic)
	}

	target := inst.operands[0]

	size, err := e.resolveOpSize(inst.opSize, target)
	if err != nil {
		return err
	}

	opcode := opUnary
	if size == size8 {
		opcode = opUnary8
	}

	return e.emitOpcodeRegRM(size, false, opcode, ext, target)
}

func (e *encState) encodeIncDec(inst instStmt, ext byte) error {
	if len(inst.operands) != opCountOne {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 1 operand", inst.mnemonic)
	}

	target := inst.operands[0]

	size, err := e.resolveOpSize(inst.opSize, target)
	if err != nil {
		return err
	}

	opcode := opIncDec
	if size == size8 {
		opcode = opIncDec8
	}

	return e.emitOpcodeRegRM(size, false, opcode, ext, target)
}

func lookupShiftExt(mnem string) (byte, bool) {
	switch mnem {
	case "rol":
		return extRol, true
	case "ror":
		return extRor, true
	case "shl", "sal":
		return extShl, true
	case "shr":
		return extShr, true
	case "sar":
		return extSar, true
	default:
		return 0, false
	}
}

func (e *encState) encodeShift(inst instStmt, ext byte) error {
	if len(inst.operands) == opCountOne {
		size, err := e.resolveOpSize(inst.opSize, inst.operands[0])
		if err != nil {
			return err
		}

		return e.encodeShiftByOne(inst.operands[0], size, ext)
	}

	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 1 or 2 operands", inst.mnemonic)
	}

	dst, cnt := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst)
	if err != nil {
		return err
	}

	if cnt.kind == opReg {
		return e.encodeShiftByCL(dst, cnt.reg, size, ext)
	}

	if cnt.kind != opImm {
		return asmErr(ErrOperand, e.filename, e.line, "shift count must be cl or immediate")
	}

	return e.encodeShiftByImm(dst, cnt.expr, size, ext)
}

func (e *encState) encodeShiftByOne(dst operand, size, ext byte) error {
	opcode := opShift1
	if size == size8 {
		opcode = opShift18
	}

	return e.emitOpcodeRegRM(size, false, opcode, ext, dst)
}

func (e *encState) encodeShiftByCL(dst operand, cntReg regInfo, size, ext byte) error {
	if cntReg.class != regGPR || cntReg.num != regNumRCX || cntReg.size != size8 {
		return asmErr(ErrOperand, e.filename, e.line, "shift count register must be cl")
	}

	opcode := opShiftCL
	if size == size8 {
		opcode = opShiftCL8
	}

	return e.emitOpcodeRegRM(size, false, opcode, ext, dst)
}

func (e *encState) encodeShiftByImm(dst operand, expr *exprNode, size, ext byte) error {
	val, isConst := e.tryEvalConst(expr)
	if !isConst {
		return asmErr(ErrOperand, e.filename, e.line, "shift immediate must be a constant")
	}

	if val < 0 || val > math.MaxUint8 {
		return asmErr(ErrOperand, e.filename, e.line, "shift immediate %d out of range [0..255]", val)
	}

	if val == 1 {
		return e.encodeShiftByOne(dst, size, ext)
	}

	opcode := opShiftImm
	if size == size8 {
		opcode = opShiftImm8
	}

	err := e.emitOpcodeRegRM(size, false, opcode, ext, dst)
	if err != nil {
		return err
	}

	e.buf = append(e.buf, int64LowByte(val))

	return nil
}

func (e *encState) encodeSetcc(inst instStmt, condCode byte) error {
	if len(inst.operands) != opCountOne {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 1 operand", inst.mnemonic)
	}

	dst := inst.operands[0]
	if dst.kind == opReg && dst.reg.size != size8 {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires 8-bit register or memory", inst.mnemonic)
	}

	return e.emitOpcodeRegRM(size8, true, op2SetBase|condCode, 0, dst)
}

func (e *encState) encodeCmovcc(inst instStmt, condCode byte) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects reg, r/m", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	if size == size8 {
		return asmErr(ErrOperand, e.filename, e.line, "%s does not support 8-bit operands", inst.mnemonic)
	}

	return e.emitOpcodeRegObjRM(size, true, op2CmovBase|condCode, dst.reg, src)
}

func lookupBitTestSpec(mnem string) [2]byte {
	switch mnem {
	case mnemBt:
		return [2]byte{op2BitTest, extBitTest}
	case mnemBts:
		return [2]byte{op2BitSet, extBitSet}
	case mnemBtr:
		return [2]byte{op2BitReset, extBitRst}
	default:
		return [2]byte{op2BitComp, extBitCmp}
	}
}

func (e *encState) encodeBitTest(inst instStmt) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 2 operands", inst.mnemonic)
	}

	dst, bit := inst.operands[0], inst.operands[1]
	spec := lookupBitTestSpec(inst.mnemonic)

	if bit.kind == opImm {
		return e.encodeBitTestImm(inst, dst, bit.expr, spec[1])
	}

	if bit.kind != opReg || bit.reg.class != regGPR {
		return asmErr(ErrOperand, e.filename, e.line, "invalid %s bit index operand", inst.mnemonic)
	}

	size, err := e.resolveOpSize(inst.opSize, dst, bit)
	if err != nil {
		return err
	}

	if size == size8 {
		return asmErr(ErrOperand, e.filename, e.line, "%s does not support 8-bit operands", inst.mnemonic)
	}

	return e.emitOpcodeRegObjRM(size, true, spec[0], bit.reg, dst)
}

func (e *encState) encodeBitTestImm(inst instStmt, dst operand, expr *exprNode, ext byte) error {
	size, err := e.resolveOpSize(inst.opSize, dst)
	if err != nil {
		return err
	}

	if size == size8 {
		return asmErr(ErrOperand, e.filename, e.line, "%s does not support 8-bit operands", inst.mnemonic)
	}

	val, isConst := e.tryEvalConst(expr)
	if !isConst {
		return asmErr(ErrOperand, e.filename, e.line, "%s immediate must be constant", inst.mnemonic)
	}

	if val < 0 || val > math.MaxUint8 {
		return asmErr(ErrOperand, e.filename, e.line, "%s immediate %d out of range [0..255]", inst.mnemonic, val)
	}

	emitErr := e.emitOpcodeRegRM(size, true, op2BitImm, ext, dst)
	if emitErr != nil {
		return emitErr
	}

	e.buf = append(e.buf, int64LowByte(val))

	return nil
}

func (e *encState) encodeBitScan(inst instStmt) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects reg, r/m", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	if size == size8 {
		return asmErr(ErrOperand, e.filename, e.line, "%s does not support 8-bit operands", inst.mnemonic)
	}

	if size == size16 {
		e.buf = append(e.buf, pfxOp16)
	}

	spec := lookupBitScanSpec(inst.mnemonic)

	return e.emitPrefixedModRM(
		spec.prefix, size == size64, true, spec.opcode, dst.reg.num, dst.reg.isExtended(), false, false, src,
	)
}

func lookupBitScanSpec(mnem string) sseBinSpec {
	switch mnem {
	case mnemBsf:
		return sseBinSpec{prefix: 0, opcode: op2BSF}
	case mnemBsr:
		return sseBinSpec{prefix: 0, opcode: op2BSR}
	case mnemTzcnt:
		return sseBinSpec{prefix: pfxRep, opcode: op2BSF}
	case mnemLzcnt:
		return sseBinSpec{prefix: pfxRep, opcode: op2BSR}
	default:
		return sseBinSpec{prefix: pfxRep, opcode: op2Popcnt}
	}
}

func (e *encState) encodeCrc32(inst instStmt) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "crc32 expects reg32|64, r/m")
	}

	dst, src := inst.operands[0].reg, inst.operands[1]
	if dst.class != regGPR || (dst.size != size32 && dst.size != size64) {
		return asmErr(ErrOperand, e.filename, e.line, "crc32 destination must be 32-bit or 64-bit GPR")
	}

	srcSize, err := e.resolveOpSize(inst.opSize, src)
	if err != nil {
		return err
	}

	legacy16, opcode, ok := selectCrc32Form(dst.size, srcSize)
	if !ok {
		return asmErr(ErrOperand, e.filename, e.line, "invalid crc32 operand size combination (%d, %d)", dst.size, srcSize)
	}

	return e.emitThreeByteModRM(legacy16, pfxRepNE, dst.size == size64, esc38, opcode, dst, src)
}

func selectCrc32Form(dstSize, srcSize uint8) (bool, byte, bool) {
	if srcSize == size8 {
		return false, op3Crc32Byte, true
	}

	if srcSize == size16 && dstSize == size32 {
		return true, op3Crc32Word, true
	}

	if srcSize == size32 && dstSize == size32 {
		return false, op3Crc32Word, true
	}

	if srcSize == size64 && dstSize == size64 {
		return false, op3Crc32Word, true
	}

	return false, 0, false
}

func (e *encState) encodeAtomicRMReg(inst instStmt, op8, opWord byte) error {
	if len(inst.operands) != opCountTwo || inst.operands[1].kind != opReg {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects r/m, reg", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	size, err := e.resolveOpSize(inst.opSize, dst, src)
	if err != nil {
		return err
	}

	opcode := opWord
	if size == size8 {
		opcode = op8
	}

	return e.emitOpcodeRegObjRM(size, true, opcode, src.reg, dst)
}
