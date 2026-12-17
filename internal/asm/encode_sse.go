package asm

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
)

type sseBinSpec struct {
	prefix byte
	opcode byte
}

func lookupSSEBinSpec(mnem string) (sseBinSpec, bool) {
	table := map[string]sseBinSpec{
		"addss":    {prefix: pfxRep, opcode: op2AddS},
		"addsd":    {prefix: pfxRepNE, opcode: op2AddS},
		"subss":    {prefix: pfxRep, opcode: op2SubS},
		"subsd":    {prefix: pfxRepNE, opcode: op2SubS},
		"mulss":    {prefix: pfxRep, opcode: op2MulS},
		"mulsd":    {prefix: pfxRepNE, opcode: op2MulS},
		"divss":    {prefix: pfxRep, opcode: op2DivS},
		"divsd":    {prefix: pfxRepNE, opcode: op2DivS},
		"sqrtss":   {prefix: pfxRep, opcode: op2Sqrt},
		"sqrtsd":   {prefix: pfxRepNE, opcode: op2Sqrt},
		"ucomiss":  {prefix: 0, opcode: op2UComi},
		"ucomisd":  {prefix: pfxOp16, opcode: op2UComi},
		"pxor":     {prefix: pfxOp16, opcode: op2PXor},
		"por":      {prefix: pfxOp16, opcode: op2POr},
		"pand":     {prefix: pfxOp16, opcode: op2PAnd},
		"xorps":    {prefix: 0, opcode: op2XorP},
		"xorpd":    {prefix: pfxOp16, opcode: op2XorP},
		"cvtss2sd": {prefix: pfxRep, opcode: op2CvtF2F},
		"cvtsd2ss": {prefix: pfxRepNE, opcode: op2CvtF2F},
	}

	spec, ok := table[mnem]

	return spec, ok
}

type sseMoveSpec struct {
	prefix  byte
	loadOp  byte
	storeOp byte
}

func lookupSSEMoveSpec(mnem string) (sseMoveSpec, bool) {
	table := map[string]sseMoveSpec{
		"movss":  {prefix: pfxRep, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore},
		mnemMovSD: {prefix: pfxRepNE, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore},
		"movups": {prefix: 0, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore},
		"movupd": {prefix: pfxOp16, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore},
		"movaps": {prefix: 0, loadOp: op2MovAPXLoad, storeOp: op2MovAPXStore},
		"movapd": {prefix: pfxOp16, loadOp: op2MovAPXLoad, storeOp: op2MovAPXStore},
		"movdqa": {prefix: pfxOp16, loadOp: op2MovDQALoad, storeOp: op2MovDQAStore},
		"movdqu": {prefix: pfxRep, loadOp: op2MovDQALoad, storeOp: op2MovDQAStore},
	}

	spec, ok := table[mnem]

	return spec, ok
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

	return e.emitPrefixedModRM(pfxOp16, isQuad, true, op2MovDQToXMM, dst.num, dst.isExtended(), false, false, src)
}

func (e *encState) encodeMovDQFromXMM(dst operand, src regInfo, isQuad bool) error {
	if isQuad && dst.kind == opMem {
		return e.emitPrefixedModRM(
			pfxOp16, false, true, op2MovQXXStore, src.num, src.isExtended(), false, false, dst,
		)
	}

	return e.emitPrefixedModRM(
		pfxOp16, isQuad, true, op2MovDQFromXMM, src.num, src.isExtended(), false, false, dst,
	)
}

func isXMMOp(oper operand) bool {
	return oper.kind == opReg && oper.reg.class == regXMM
}

func (e *encState) encodeSSEMove(inst instStmt, spec sseMoveSpec) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 2 operands", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	if isXMMOp(dst) {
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
	if len(inst.operands) != opCountTwo || !isXMMOp(inst.operands[0]) {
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
	if dst.size != size32 && dst.size != size64 {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires 32-bit or 64-bit GPR destination", inst.mnemonic)
	}

	return e.emitPrefixedModRM(pfx, dst.size == size64, true, op2CvtTTF2SI, dst.num, dst.isExtended(), false, false, src)
}
