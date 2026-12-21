package asm

import "math"

const (
	vexPrefix2B byte = 0xC5
	vexPrefix3B byte = 0xC4

	vexMap0F   byte = 0x01
	vexMap0F38 byte = 0x02
	vexMap0F3A byte = 0x03

	vexPPNone byte = 0x00
	vexPP66   byte = 0x01
	vexPPF3   byte = 0x02
	vexPPF2   byte = 0x03

	vexRBitShift  = 7
	vexXBitShift  = 6
	vexBBitShift  = 5
	vexWBitShift  = 7
	vexVvvvShift  = 3
	vexLBitShift  = 2
	vexVvvvMask   = 0x0F
	vexUnusedVvvv = 0

	opVexPAddB  byte = 0xFC
	opVexPAddW  byte = 0xFD
	opVexPAddD  byte = 0xFE
	opVexPAddQ  byte = 0xD4
	opVexPSubB  byte = 0xF8
	opVexPSubW  byte = 0xF9
	opVexPSubD  byte = 0xFA
	opVexPSubQ  byte = 0xFB
	opVexBmiF5  byte = 0xF5
	opVexBmiF6  byte = 0xF6
	opVexBmiF7  byte = 0xF7
	opVexRorxF0 byte = 0xF0
)

type vexMoveSpec struct {
	pp      byte
	loadOp  byte
	storeOp byte
}

type vexALUSpec struct {
	mapSel     byte
	pp         byte
	opcode     byte
	scalarOnly bool
}

type bmi2Spec struct {
	pp        byte
	opcode    byte
	rmFirst   bool // true for bzhi/sarx/shlx/shrx: dst, src1(r/m), src2(vvvv)
	isRorxImm bool
}

func (e *encState) encodeVEX(inst instStmt) (bool, error) {
	if spec, ok := lookupVEXMoveSpec(inst.mnemonic); ok {
		return true, e.encodeVEXMove(inst, spec)
	}

	if spec, ok := lookupVEXALUSpec(inst.mnemonic); ok {
		return true, e.encodeVEXALU(inst, spec)
	}

	if spec, ok := lookupBMI2Spec(inst.mnemonic); ok {
		return true, e.encodeBMI2(inst, spec)
	}

	return false, nil
}

func lookupVEXMoveSpec(mnem string) (vexMoveSpec, bool) {
	type entry struct {
		name string
		spec vexMoveSpec
	}

	table := [...]entry{
		{name: "vmovdqu", spec: vexMoveSpec{pp: vexPPF3, loadOp: op2MovDQALoad, storeOp: op2MovDQAStore}},
		{name: "vmovdqa", spec: vexMoveSpec{pp: vexPP66, loadOp: op2MovDQALoad, storeOp: op2MovDQAStore}},
		{name: "vmovaps", spec: vexMoveSpec{pp: vexPPNone, loadOp: op2MovAPXLoad, storeOp: op2MovAPXStore}},
		{name: "vmovups", spec: vexMoveSpec{pp: vexPPNone, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore}},
		{name: "vmovapd", spec: vexMoveSpec{pp: vexPP66, loadOp: op2MovAPXLoad, storeOp: op2MovAPXStore}},
		{name: "vmovupd", spec: vexMoveSpec{pp: vexPP66, loadOp: op2MovSSSDLoad, storeOp: op2MovSSSDStore}},
	}

	for idx := range table {
		if table[idx].name == mnem {
			return table[idx].spec, true
		}
	}

	return vexMoveSpec{pp: 0, loadOp: 0, storeOp: 0}, false
}

func lookupVEXALUSpec(mnem string) (vexALUSpec, bool) {
	if spec, ok := lookupVEXIntSpec(mnem); ok {
		return spec, true
	}

	return lookupVEXFloatSpec(mnem)
}

func lookupVEXIntSpec(mnem string) (vexALUSpec, bool) {
	type entry struct {
		name string
		spec vexALUSpec
	}

	table := [...]entry{
		{name: "vpaddb", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPAddB, scalarOnly: false}},
		{name: "vpaddw", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPAddW, scalarOnly: false}},
		{name: "vpaddd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPAddD, scalarOnly: false}},
		{name: "vpaddq", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPAddQ, scalarOnly: false}},
		{name: "vpsubb", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPSubB, scalarOnly: false}},
		{name: "vpsubw", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPSubW, scalarOnly: false}},
		{name: "vpsubd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPSubD, scalarOnly: false}},
		{name: "vpsubq", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: opVexPSubQ, scalarOnly: false}},
		{name: "vpmulld", spec: vexALUSpec{mapSel: vexMap0F38, pp: vexPP66, opcode: op3PMullD, scalarOnly: false}},
		{name: "vpminsd", spec: vexALUSpec{mapSel: vexMap0F38, pp: vexPP66, opcode: op3PMinSD, scalarOnly: false}},
		{name: "vpmaxsd", spec: vexALUSpec{mapSel: vexMap0F38, pp: vexPP66, opcode: op3PMaxSD, scalarOnly: false}},
		{name: "vpand", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2PAnd, scalarOnly: false}},
		{name: "vpor", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2POr, scalarOnly: false}},
		{name: "vpxor", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2PXor, scalarOnly: false}},
	}

	for idx := range table {
		if table[idx].name == mnem {
			return table[idx].spec, true
		}
	}

	return vexALUSpec{mapSel: 0, pp: 0, opcode: 0, scalarOnly: false}, false
}

func lookupVEXFloatSpec(mnem string) (vexALUSpec, bool) {
	type entry struct {
		name string
		spec vexALUSpec
	}

	table := [...]entry{
		{name: "vaddps", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPNone, opcode: op2AddS, scalarOnly: false}},
		{name: "vaddpd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2AddS, scalarOnly: false}},
		{name: "vsubps", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPNone, opcode: op2SubS, scalarOnly: false}},
		{name: "vsubpd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2SubS, scalarOnly: false}},
		{name: "vmulps", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPNone, opcode: op2MulS, scalarOnly: false}},
		{name: "vmulpd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2MulS, scalarOnly: false}},
		{name: "vdivps", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPNone, opcode: op2DivS, scalarOnly: false}},
		{name: "vdivpd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2DivS, scalarOnly: false}},
		{name: "vxorps", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPNone, opcode: op2XorP, scalarOnly: false}},
		{name: "vxorpd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPP66, opcode: op2XorP, scalarOnly: false}},
		{name: "vaddss", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF3, opcode: op2AddS, scalarOnly: true}},
		{name: "vaddsd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF2, opcode: op2AddS, scalarOnly: true}},
		{name: "vsubss", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF3, opcode: op2SubS, scalarOnly: true}},
		{name: "vsubsd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF2, opcode: op2SubS, scalarOnly: true}},
		{name: "vmulss", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF3, opcode: op2MulS, scalarOnly: true}},
		{name: "vmulsd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF2, opcode: op2MulS, scalarOnly: true}},
		{name: "vdivss", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF3, opcode: op2DivS, scalarOnly: true}},
		{name: "vdivsd", spec: vexALUSpec{mapSel: vexMap0F, pp: vexPPF2, opcode: op2DivS, scalarOnly: true}},
	}

	for idx := range table {
		if table[idx].name == mnem {
			return table[idx].spec, true
		}
	}

	return vexALUSpec{mapSel: 0, pp: 0, opcode: 0, scalarOnly: false}, false
}

func lookupBMI2Spec(mnem string) (bmi2Spec, bool) {
	switch mnem {
	case "bzhi":
		return bmi2Spec{pp: vexPPNone, opcode: opVexBmiF5, rmFirst: true, isRorxImm: false}, true
	case "pdep":
		return bmi2Spec{pp: vexPPF2, opcode: opVexBmiF5, rmFirst: false, isRorxImm: false}, true
	case "pext":
		return bmi2Spec{pp: vexPPF3, opcode: opVexBmiF5, rmFirst: false, isRorxImm: false}, true
	case "mulx":
		return bmi2Spec{pp: vexPPF2, opcode: opVexBmiF6, rmFirst: false, isRorxImm: false}, true
	case "shlx":
		return bmi2Spec{pp: vexPP66, opcode: opVexBmiF7, rmFirst: true, isRorxImm: false}, true
	case "sarx":
		return bmi2Spec{pp: vexPPF3, opcode: opVexBmiF7, rmFirst: true, isRorxImm: false}, true
	case "shrx":
		return bmi2Spec{pp: vexPPF2, opcode: opVexBmiF7, rmFirst: true, isRorxImm: false}, true
	case "rorx":
		return bmi2Spec{pp: vexPPF2, opcode: opVexRorxF0, rmFirst: false, isRorxImm: true}, true
	default:
		return bmi2Spec{pp: 0, opcode: 0, rmFirst: false, isRorxImm: false}, false
	}
}

func isVecRegOp(oper operand) bool {
	return oper.kind == opReg && (oper.reg.class == regXMM || oper.reg.class == regYMM)
}

func (e *encState) encodeVEXMove(inst instStmt, spec vexMoveSpec) error {
	if len(inst.operands) != opCountTwo {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 2 operands", inst.mnemonic)
	}

	dst, src := inst.operands[0], inst.operands[1]

	if isVecRegOp(dst) && (isVecRegOp(src) || src.kind == opMem) {
		return e.encodeVEXMoveLoad(inst.mnemonic, spec, dst.reg, src)
	}

	if dst.kind == opMem && isVecRegOp(src) {
		err := e.checkVecMemHint(src.reg, dst, inst.mnemonic)
		if err != nil {
			return err
		}

		return e.emitVEXModRM(vexMap0F, spec.pp, src.reg.class == regYMM, false, vexUnusedVvvv, spec.storeOp, src.reg, dst)
	}

	return asmErr(ErrOperand, e.filename, e.line, "invalid %s operands", inst.mnemonic)
}

func (e *encState) encodeVEXMoveLoad(mnem string, spec vexMoveSpec, dst regInfo, src operand) error {
	if src.kind == opReg && src.reg.class != dst.class {
		return asmErr(ErrOperand, e.filename, e.line, "%s register width mismatch", mnem)
	}

	err := e.checkVecMemHint(dst, src, mnem)
	if err != nil {
		return err
	}

	return e.emitVEXModRM(vexMap0F, spec.pp, dst.class == regYMM, false, vexUnusedVvvv, spec.loadOp, dst, src)
}

func (e *encState) checkVecMemHint(vecReg regInfo, memOp operand, mnem string) error {
	if memOp.kind != opMem || memOp.mem.sizeHint == sizeNone {
		return nil
	}

	if memOp.mem.sizeHint != vecReg.size {
		return asmErr(ErrOperand, e.filename, e.line, "%s memory size hint mismatch", mnem)
	}

	return nil
}

func (e *encState) encodeVEXALU(inst instStmt, spec vexALUSpec) error {
	if len(inst.operands) != opCountThree {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 3 operands", inst.mnemonic)
	}

	dst, src1, src2 := inst.operands[0], inst.operands[1], inst.operands[2]
	if !isVecRegOp(dst) || !isVecRegOp(src1) || dst.reg.class != src1.reg.class {
		return asmErr(ErrOperand, e.filename, e.line, "%s requires matching vector registers", inst.mnemonic)
	}

	if spec.scalarOnly && dst.reg.class != regXMM {
		return asmErr(ErrOperand, e.filename, e.line, "%s only supports XMM registers", inst.mnemonic)
	}

	if src2.kind == opReg {
		if src2.reg.class != dst.reg.class {
			return asmErr(ErrOperand, e.filename, e.line, "%s operand vector width mismatch", inst.mnemonic)
		}
	} else if src2.kind != opMem {
		return asmErr(ErrOperand, e.filename, e.line, "%s third operand must be vector register or memory", inst.mnemonic)
	}

	lBit := dst.reg.class == regYMM

	return e.emitVEXModRM(spec.mapSel, spec.pp, lBit, false, src1.reg.num, spec.opcode, dst.reg, src2)
}

func (e *encState) encodeBMI2(inst instStmt, spec bmi2Spec) error {
	if len(inst.operands) != opCountThree {
		return asmErr(ErrOperand, e.filename, e.line, "%s expects 3 operands", inst.mnemonic)
	}

	if spec.isRorxImm {
		return e.encodeRorx(inst)
	}

	dst, vvvvOp, rmOp := selectBMI2Operands(inst.operands, spec.rmFirst)

	size, err := e.validateBMI2Operands(inst.mnemonic, inst.opSize, dst, vvvvOp, rmOp)
	if err != nil {
		return err
	}

	return e.emitVEXModRM(vexMap0F38, spec.pp, false, size == size64, vvvvOp.reg.num, spec.opcode, dst.reg, rmOp)
}

func selectBMI2Operands(ops []operand, rmFirst bool) (operand, operand, operand) {
	if rmFirst {
		return ops[0], ops[2], ops[1]
	}

	return ops[0], ops[1], ops[2]
}

func (e *encState) validateBMI2Operands(
	mnem string,
	explicitSize uint8,
	dst, vvvvOp, rmOp operand,
) (uint8, error) {
	if !isGPRRegOp(dst) || !isGPRRegOp(vvvvOp) {
		return sizeNone, asmErr(ErrOperand, e.filename, e.line, "%s requires GPR operands", mnem)
	}

	if rmOp.kind != opMem && !isGPRRegOp(rmOp) {
		return sizeNone, asmErr(ErrOperand, e.filename, e.line, "%s requires GPR or memory operand", mnem)
	}

	size, err := e.resolveOpSize(explicitSize, dst, vvvvOp, rmOp)
	if err != nil {
		return sizeNone, err
	}

	if size != size32 && size != size64 {
		return sizeNone, asmErr(ErrOperand, e.filename, e.line, "%s requires 32-bit or 64-bit operands", mnem)
	}

	return size, nil
}

func isGPRRegOp(oper operand) bool {
	return oper.kind == opReg && oper.reg.class == regGPR
}

func (e *encState) encodeRorx(inst instStmt) error {
	dst, src, imm := inst.operands[0], inst.operands[1], inst.operands[2]

	size, err := e.validateRorxOperands(dst, src, imm, inst.opSize)
	if err != nil {
		return err
	}

	val, isConst := e.tryEvalConst(imm.expr)
	if !isConst || val < 0 || val > math.MaxUint8 {
		return asmErr(ErrOperand, e.filename, e.line, "rorx immediate must be constant in [0..255]")
	}

	emitErr := e.emitVEXModRM(vexMap0F3A, vexPPF2, false, size == size64, vexUnusedVvvv, opVexRorxF0, dst.reg, src)
	if emitErr != nil {
		return emitErr
	}

	e.buf = append(e.buf, int64LowByte(val))

	return nil
}

func (e *encState) validateRorxOperands(dst, src, imm operand, explicitSize uint8) (uint8, error) {
	if !isGPRRegOp(dst) || imm.kind != opImm || (src.kind != opMem && !isGPRRegOp(src)) {
		return sizeNone, asmErr(ErrOperand, e.filename, e.line, "rorx expects reg32|64, r/m32|64, imm8")
	}

	size, err := e.resolveOpSize(explicitSize, dst, src)
	if err != nil {
		return sizeNone, err
	}

	if size != size32 && size != size64 {
		return sizeNone, asmErr(ErrOperand, e.filename, e.line, "rorx requires 32-bit or 64-bit operands")
	}

	return size, nil
}

func (e *encState) emitVEXModRM(
	mapSel, pfxBits byte,
	lBit, wBit bool,
	vvvv, opcode byte,
	reg regInfo,
	rmOp operand,
) error {
	var (
		xBit bool
		bBit bool
	)

	switch rmOp.kind {
	case opMem:
		err := e.emitMemAddrPrefix(rmOp.mem)
		if err != nil {
			return err
		}

		xBit = rmOp.mem.index.isValid() && rmOp.mem.index.isExtended()
		bBit = rmOp.mem.base.isValid() && rmOp.mem.base.isExtended()
	case opReg:
		bBit = rmOp.reg.isExtended()
	case opNone, opImm, opSym:
		return asmErr(ErrOperand, e.filename, e.line, "expected register or memory operand")
	default:
		return asmErr(ErrOperand, e.filename, e.line, "expected register or memory operand")
	}

	e.emitVEXPrefix(mapSel, pfxBits, lBit, wBit, reg.isExtended(), xBit, bBit, vvvv)
	e.buf = append(e.buf, opcode)

	if rmOp.kind == opReg {
		e.buf = append(e.buf, modRM(modReg, reg.num, rmOp.reg.num))

		return nil
	}

	return e.emitMemAddressing(reg.num, rmOp.mem)
}

func (e *encState) emitVEXPrefix(
	mapSel, pfxBits byte,
	lBit, wBit, rBit, xBit, bBit bool,
	vvvv byte,
) {
	invVvvv := (^vvvv) & vexVvvvMask
	lVal := boolToByte(lBit)

	// Use compact 2-byte VEX (0xC5) when map=0F and W=0, X=0, B=0.
	if mapSel == vexMap0F && !wBit && !xBit && !bBit {
		invR := boolToByte(!rBit)
		b1 := (invR << vexRBitShift) | (invVvvv << vexVvvvShift) | (lVal << vexLBitShift) | pfxBits
		e.buf = append(e.buf, vexPrefix2B, b1)

		return
	}

	invR := boolToByte(!rBit)
	invX := boolToByte(!xBit)
	invB := boolToByte(!bBit)
	wVal := boolToByte(wBit)

	b1 := (invR << vexRBitShift) | (invX << vexXBitShift) | (invB << vexBBitShift) | mapSel
	b2 := (wVal << vexWBitShift) | (invVvvv << vexVvvvShift) | (lVal << vexLBitShift) | pfxBits
	e.buf = append(e.buf, vexPrefix3B, b1, b2)
}

func boolToByte(cond bool) byte {
	if cond {
		return 1
	}

	return 0
}
