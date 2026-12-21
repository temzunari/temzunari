package x86_64

import "fmt"

const (
	prefixLock      byte = 0xF0
	opXchgRM8       byte = 0x86
	opXchgRM        byte = 0x87
	op2XAddRM8      byte = 0xC0
	op2XAddRM       byte = 0xC1
	op2CmpXchgRM8   byte = 0xB0
	op2CmpXchgRM    byte = 0xB1
	rel8JumpLen          = 2
)

func (enc *encoder) encodeAtomicInst(inst *MachInst) (bool, error) {
	if inst.Op == MOpAtomicXchg {
		return true, enc.encodeAtomicXchg(inst)
	}

	if inst.Op == MOpAtomicXAdd {
		return true, enc.encodeAtomicXAdd(inst)
	}

	if inst.Op == MOpAtomicCmpXchg {
		return true, enc.encodeAtomicCmpXchg(inst)
	}

	if inst.Op == MOpAtomicRmwBit {
		return true, enc.encodeAtomicRmwBit(inst)
	}

	return false, nil
}

func (enc *encoder) encodeAtomicXchg(inst *MachInst) error {
	reg, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	base, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	switch inst.Size {
	case Size8:
		enc.emitREX(false, reg, base, true)
		enc.code = append(enc.code, opXchgRM8)
	case Size16:
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREX(false, reg, base, false)
		enc.code = append(enc.code, opXchgRM)
	case Size32:
		enc.emitREX(false, reg, base, false)
		enc.code = append(enc.code, opXchgRM)
	case Size64, Size128:
		enc.emitREX(true, reg, base, false)
		enc.code = append(enc.code, opXchgRM)
	}

	enc.emitMemOperand(reg, base, 0)

	return nil
}

func (enc *encoder) encodeAtomicXAdd(inst *MachInst) error {
	reg, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	base, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	enc.code = append(enc.code, prefixLock)

	switch inst.Size {
	case Size8:
		enc.emitREX(false, reg, base, true)
		enc.code = append(enc.code, prefixTwoByte, op2XAddRM8)
	case Size16:
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREX(false, reg, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2XAddRM)
	case Size32:
		enc.emitREX(false, reg, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2XAddRM)
	case Size64, Size128:
		enc.emitREX(true, reg, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2XAddRM)
	}

	enc.emitMemOperand(reg, base, 0)

	return nil
}

func (enc *encoder) encodeAtomicCmpXchg(inst *MachInst) error {
	base, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	enc.encodeLockCmpXchgRegs(inst.Size, base, src)

	return nil
}

func (enc *encoder) encodeLockCmpXchgRegs(size OpSize, base, src PhysReg) {
	enc.code = append(enc.code, prefixLock)

	switch size {
	case Size8:
		enc.emitREX(false, src, base, true)
		enc.code = append(enc.code, prefixTwoByte, op2CmpXchgRM8)
	case Size16:
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREX(false, src, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2CmpXchgRM)
	case Size32:
		enc.emitREX(false, src, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2CmpXchgRM)
	case Size64, Size128:
		enc.emitREX(true, src, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2CmpXchgRM)
	}

	enc.emitMemOperand(src, base, 0)
}

func (enc *encoder) encodeAtomicRmwBit(inst *MachInst) error {
	base, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	operand, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	var aluOp MachOp

	switch inst.Imm {
	case atomicBitAnd:
		aluOp = MOpAndRR
	case atomicBitOr:
		aluOp = MOpOrRR
	case atomicBitXor:
		aluOp = MOpXorRR
	default:
		return fmt.Errorf("%w: unknown atomic_rmw_bit kind %d", ErrEncode, inst.Imm)
	}

	// 1. Load initial value from [base] into RAX.
	loadInst := makeMovLoad(inst.Size, PReg(RAX), PReg(base), 0)

	err = enc.encodeMovLoad(&loadInst)
	if err != nil {
		return err
	}

	// 2. CAS retry loop: R11 = RAX; R11 = R11 op operand; lock cmpxchg [base], R11; jne loop.
	loopStart := len(enc.code)

	movInst := makeMovRR64(PReg(R11), PReg(RAX))

	err = enc.encodeMovRR(&movInst)
	if err != nil {
		return err
	}

	aluInst := makeOpRR(aluOp, inst.Size, PReg(R11), PReg(operand))

	err = enc.encodeAluRR(&aluInst)
	if err != nil {
		return err
	}

	enc.encodeLockCmpXchgRegs(inst.Size, base, R11)

	rel := loopStart - (len(enc.code) + rel8JumpLen)
	enc.code = append(enc.code, opJccRel8Base|byte(CCNE), signedToByte(int64(rel)))

	return nil
}
