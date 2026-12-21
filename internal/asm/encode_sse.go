package asm

import "math"

const (
	op2MovDQToXMM   byte = 0x6E
	op2MovDQFromXMM byte = 0x7E
	op2MovQXX       byte = 0x7E
	op2MovQXXStore  byte = 0xD6
	op2MovSSSDLoad  byte = 0x10
	op2MovSSSDStore byte = 0x11
	op2MovAPXLoad   byte = 0x28
	op2MovAPXStore  byte = 0x29
	op2MovDQALoad   byte = 0x6F
	op2MovDQAStore  byte = 0x7F
	op2UComi        byte = 0x2E
	op2Sqrt         byte = 0x51
	op2XorP         byte = 0x57
	op2AddS         byte = 0x58
	op2MulS         byte = 0x59
	op2CvtF2F       byte = 0x5A
	op2SubS         byte = 0x5C
	op2DivS         byte = 0x5E
	op2CvtSI2F      byte = 0x2A
	op2CvtTTF2SI    byte = 0x2C
	op2PAnd         byte = 0xDB
	op2POr          byte = 0xEB
	op2PXor         byte = 0xEF

	op3PMinSD    byte = 0x39
	op3PMinUD    byte = 0x3B
	op3PMaxSD    byte = 0x3D
	op3PMaxUD    byte = 0x3F
	op3PMullD    byte = 0x40
	op3RoundSS   byte = 0x0A
	op3RoundSD   byte = 0x0B
	op3PCmpEstrm byte = 0x60
	op3PCmpEstri byte = 0x61
	op3PCmpIstrm byte = 0x62
	op3PCmpIstri byte = 0x63
)

type sseBinSpec struct {
	prefix byte
	opcode byte
}

func lookupSSEBinSpec(mnem string) (sseBinSpec, bool) {
	type entry struct {
		name string
		spec sseBinSpec
	}

	table := [...]entry{
		{name: "addss", spec: sseBinSpec{prefix: pfxRep, opcode: op2AddS}},
		{name: "addsd", spec: sseBinSpec{prefix: pfxRepNE, opcode: op2AddS}},
		{name: "subss", spec: sseBinSpec{prefix: pfxRep, opcode: op2SubS}},
		{name: "subsd", spec: sseBinSpec{prefix: pfxRepNE, opcode: op2SubS}},
		{name: "mulss", spec: sseBinSpec{prefix: pfxRep, opcode: op2MulS}},
		{name: "mulsd", spec: sseBinSpec{prefix: pfxRepNE, opcode: op2MulS}},
		{name: "divss", spec: sseBinSpec{prefix: pfxRep, opcode: op2DivS}},
		{name: "divsd", spec: sseBinSpec{prefix: pfxRepNE, opcode: op2DivS}},
		{name: "sqrtss", spec: sseBinSpec{prefix: pfxRep, opcode: op2Sqrt}},
		{name: "sqrtsd", spec: sseBinSpec{prefix: pfxRepNE, opcode: op2Sqrt}},
		{name: "ucomiss", spec: sseBinSpec{prefix: 0, opcode: op2UComi}},
		{name: "ucomisd", spec: sseBinSpec{prefix: pfxOp16, opcode: op2UComi}},
		{name: "pxor", spec: sseBinSpec{prefix: pfxOp16, opcode: op2PXor}},
		{name: "por", spec: sseBinSpec{prefix: pfxOp16, opcode: op2POr}},
		{name: "pand", spec: sseBinSpec{prefix: pfxOp16, opcode: op2PAnd}},
		{name: "xorps", spec: sseBinSpec{prefix: 0, opcode: op2XorP}},
		{name: "xorpd", spec: sseBinSpec{prefix: pfxOp16, opcode: op2XorP}},
		{name: "cvtss2sd", spec: sseBinSpec{prefix: pfxRep, opcode: op2CvtF2F}},
		{name: "cvtsd2ss", spec: sseBinSpec{prefix: pfxRepNE, opcode: op2CvtF2F}},
	}

	for idx := range table {
		if table[idx].name == mnem {
			return table[idx].spec, true
		}
	}

	return sseBinSpec{prefix: 0, opcode: 0}, false
}

type sseMoveSpec struct {
	prefix  byte
	loadOp  byte
	storeOp byte
}

func lookupSSEMoveSpec(mnem string) (sseMoveSpec, bool) {
	type entry struct {
		name string
		spec sseMoveSpec
	}

	table := [...]entry{
		{name: "movss", spec: sseMoveSpec{prefix: pfxRep, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore}},
		{name: mnemMovSD, spec: sseMoveSpec{prefix: pfxRepNE, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore}},
		{name: "movups", spec: sseMoveSpec{prefix: 0, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore}},
		{name: "movupd", spec: sseMoveSpec{prefix: pfxOp16, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore}},
		{name: "movaps", spec: sseMoveSpec{prefix: 0, loadOp: op2MovAPXLoad, storeOp: op2MovAPXStore}},
		{name: "movapd", spec: sseMoveSpec{prefix: pfxOp16, loadOp: op2MovAPXLoad, storeOp: op2MovAPXStore}},
		{name: "movdqa", spec: sseMoveSpec{prefix: pfxOp16, loadOp: op2MovDQALoad, storeOp: op2MovDQAStore}},
		{name: "movdqu", spec: sseMoveSpec{prefix: pfxRep, loadOp: op2MovDQALoad, storeOp: op2MovDQAStore}},
	}

	for idx := range table {
		if table[idx].name == mnem {
			return table[idx].spec, true
		}
	}

	return sseMoveSpec{prefix: 0, loadOp: 0, storeOp: 0}, false
}

func lookupSSE4BinOpcode(mnem string) (byte, bool) {
	switch mnem {
	case "pminsd":
		return op3PMinSD, true
	case "pminud":
		return op3PMinUD, true
	case "pmaxsd":
		return op3PMaxSD, true
	case "pmaxud":
		return op3PMaxUD, true
	case "pmulld":
		return op3PMullD, true
	default:
		return 0, false
	}
}

func lookupSSE4ImmOpcode(mnem string) (byte, bool) {
	switch mnem {
	case "roundss":
		return op3RoundSS, true
	case "roundsd":
		return op3RoundSD, true
	case "pcmpestrm":
		return op3PCmpEstrm, true
	case "pcmpestri":
		return op3PCmpEstri, true
	case "pcmpistrm":
		return op3PCmpIstrm, true
	case "pcmpistri":
		return op3PCmpIstri, true
	default:
		return 0, false
	}
}

func (e *encState) encodeSSE(inst instStmt) (bool, error) {
	if inst.mnemonic == "movd" || inst.mnemonic == mnemMovQ {
		return true, e.encodeMovDQ(inst, inst.mnemonic == mnemMovQ)
	}

	if spec, ok := lookupSSEMoveSpec(inst.mnemonic); ok {
		return true, e.encodeSSEMove(inst, spec)
	}

	if spec, ok := lookupSSEBinSpec(inst.mnemonic); ok {
		return true, e.encodeSSEBin(inst, spec)
	}

	if op3, ok := lookupSSE4BinOpcode(inst.mnemonic); ok {
		return true, e.encodeSSE4Bin(inst, op3)
	}

	if op3, ok := lookupSSE4ImmOpcode(inst.mnemonic); ok {
		return true, e.encodeSSE4Imm(inst, op3)
	}

	return e.encodeSSEConvert(inst)
}

func (e *encState) encodeSSEConvert(inst instStmt) (bool, error) {
	switch inst.mnemonic {
	case mnemCvtSI2SS:
		return true, e.encodeCvtIntToFloat(inst, pfxRep)
	case mnemCvtSI2SD:
		return true, e.encodeCvtIntToFloat(inst, pfxRepNE)
	case mnemCvtTTSS2I:
		return true, e.encodeCvtFloatToInt(inst, pfxRep)
	case mnemCvtTTSD2I:
		return true, e.encodeCvtFloatToInt(inst, pfxRepNE)
	default:
		return false, nil
	}
}

func (e *encState) encodeSSE4Bin(inst instStmt, opcode byte) error {
	if len(inst.operands) != opCountTwo || !isXMMOp(inst.operands[0]) || !isXMMOrMemOp(inst.operands[1]) {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects xmm, xmm/mem", inst.mnemonic)
	}

	return e.emitThreeByteModRM(false, pfxOp16, false, esc38, opcode, inst.operands[0].reg, inst.operands[1])
}

func (e *encState) encodeSSE4Imm(inst instStmt, opcode byte) error {
	if len(inst.operands) != opCountThree ||
		!isXMMOp(inst.operands[0]) ||
		!isXMMOrMemOp(inst.operands[1]) ||
		inst.operands[2].kind != opImm {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects xmm, xmm/mem, imm8", inst.mnemonic)
	}

	immVal, isConst := e.tryEvalConst(inst.operands[2].expr)
	if !isConst || immVal < 0 || immVal > math.MaxUint8 {
		return asmErr(ErrOperand, e.filename, e.line, "%s immediate must be constant in [0..255]", inst.mnemonic)
	}

	err := e.emitThreeByteModRM(false, pfxOp16, false, esc3A, opcode, inst.operands[0].reg, inst.operands[1])
	if err != nil {
		return err
	}

	e.buf = append(e.buf, int64LowByte(immVal))

	return nil
}

func (e *encState) encodeMovDQ(inst instStmt, isQuad bool) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 2 operands", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	if isXMMOp(dst) {
		return e.encodeMovDQToXMM(inst.mnemonic, dst.reg, src, isQuad)
	}

	if isXMMOp(src) {
		return e.encodeMovDQFromXMM(dst, src.reg, isQuad)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid %s operands", inst.mnemonic)
}

func (e *encState) encodeMovDQToXMM(mnem string, dst regInfo, src operand, isQuad bool) error {
	if isXMMOp(src) {
		if !isQuad {
			return asmErr(ErrOperand, e.filename, e.line, "%s does not support xmm, xmm", mnem)
		}

		return e.emitPrefixedModRM(pfxRep, false, true, op2MovQXX, dst.num, dst.isExtended(), false, false, src)
	}

	if isQuad && src.kind == opMem {
		return e.emitPrefixedModRM(pfxRep, false, true, op2MovQXX, dst.num, dst.isExtended(), false, false, src)
	}

	wantSize := size32
	if isQuad {
		wantSize = size64
	}

	if src.kind == opReg {
		if src.reg.class != regGPR || src.reg.size != wantSize {
			return asmErr(ErrOperand, e.filename, e.line, "%s requires %d-byte GPR or memory source", mnem, wantSize)
		}
	} else if src.kind != opMem {
		return asmErr(ErrOperand, e.filename, e.line, "invalid %s source operand", mnem)
	}

	return e.emitPrefixedModRM(pfxOp16, isQuad, true, op2MovDQToXMM, dst.num, dst.isExtended(), false, false, src)
}

func (e *encState) encodeMovDQFromXMM(dst operand, src regInfo, isQuad bool) error {
	if isQuad && dst.kind == opMem {
		return e.emitPrefixedModRM(
			pfxOp16, false, true, op2MovQXXStore, src.num, src.isExtended(), false, false, dst,
		)
	}

	wantSize := size32
	if isQuad {
		wantSize = size64
	}

	if dst.kind == opReg {
		if dst.reg.class != regGPR || dst.reg.size != wantSize {
			return asmErr(ErrOperand, e.filename, e.line, "movd/movq destination must be %d-byte GPR", wantSize)
		}
	} else if dst.kind != opMem {
		return asmErr(ErrOperand, e.filename, e.line, "invalid movd/movq destination operand")
	}

	return e.emitPrefixedModRM(
		pfxOp16, isQuad, true, op2MovDQFromXMM, src.num, src.isExtended(), false, false, dst,
	)
}

func isXMMOp(oper operand) bool {
	return oper.kind == opReg && oper.reg.class == regXMM
}

func isXMMOrMemOp(oper operand) bool {
	return isXMMOp(oper) || oper.kind == opMem
}

func (e *encState) encodeSSEMove(inst instStmt, spec sseMoveSpec) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 2 operands", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	if isXMMOp(dst) && isXMMOrMemOp(src) {
		return e.emitPrefixedModRM(
			spec.prefix, false, true, spec.loadOp, dst.reg.num, dst.reg.isExtended(), false, false, src,
		)
	}

	if dst.kind == opMem && isXMMOp(src) {
		return e.emitPrefixedModRM(
			spec.prefix, false, true, spec.storeOp, src.reg.num, src.reg.isExtended(), false, false, dst,
		)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid %s operands", inst.mnemonic)
}

func (e *encState) encodeSSEBin(inst instStmt, spec sseBinSpec) error {
	if len(inst.operands) != opCountTwo || !isXMMOp(inst.operands[0]) || !isXMMOrMemOp(inst.operands[1]) {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects xmm, xmm/mem", inst.mnemonic)
	}

	dst, src := inst.operands[0].reg, inst.operands[1]

	return e.emitPrefixedModRM(spec.prefix, false, true, spec.opcode, dst.num, dst.isExtended(), false, false, src)
}

func (e *encState) encodeCvtIntToFloat(inst instStmt, pfx byte) error {
	if len(inst.operands) != opCountTwo || !isXMMOp(inst.operands[0]) {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects xmm, r/m32|64", inst.mnemonic)
	}

	dst, src := inst.operands[0].reg, inst.operands[1]
	if src.kind != opMem && (src.kind != opReg || src.reg.class != regGPR) {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires GPR or memory integer source", inst.mnemonic)
	}

	size, err := e.resolveOpSize(inst.opSize, src)
	if err != nil {
		return err
	}

	if size != size32 && size != size64 {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires 32-bit or 64-bit integer source", inst.mnemonic)
	}

	return e.emitPrefixedModRM(pfx, size == size64, true, op2CvtSI2F, dst.num, dst.isExtended(), false, false, src)
}

func (e *encState) encodeCvtFloatToInt(inst instStmt, pfx byte) error {
	if len(inst.operands) != opCountTwo || inst.operands[0].kind != opReg || inst.operands[0].reg.class != regGPR {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects reg32|64, xmm/mem", inst.mnemonic)
	}

	dst, src := inst.operands[0].reg, inst.operands[1]
	if !isXMMOrMemOp(src) {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires xmm or memory source", inst.mnemonic)
	}

	if dst.size != size32 && dst.size != size64 {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires 32-bit or 64-bit GPR destination", inst.mnemonic)
	}

	return e.emitPrefixedModRM(pfx, dst.size == size64, true, op2CvtTTF2SI, dst.num, dst.isExtended(), false, false, src)
}
