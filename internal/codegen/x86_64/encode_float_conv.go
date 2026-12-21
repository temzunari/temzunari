package x86_64

import (
	"encoding/binary"
	"fmt"
)

const (
	fconvSI32ToF32 int64 = iota
	fconvSI64ToF32
	fconvSI32ToF64
	fconvSI64ToF64
	fconvUI32ToF32
	fconvUI64ToF32
	fconvUI32ToF64
	fconvUI64ToF64
	fconvF32ToSI32
	fconvF32ToSI64
	fconvF64ToSI32
	fconvF64ToSI64
	fconvF32ToUI32
	fconvF32ToUI64
	fconvF64ToUI32
	fconvF64ToUI64
	fconvF32ToF64
	fconvF64ToF32
)

const (
	op2CvtSI2SSSD  byte = 0x2A
	op2CvttSSSD2SI byte = 0x2C
	op2CvtSS2SD    byte = 0x5A

	opPushRegBase byte = 0x50
	opPopRegBase  byte = 0x58
	opShrOne      byte = 0xD1
	opAluImm8     byte = 0x83
	opJmpRel8     byte = 0xEB
	opJccRel8Base byte = 0x70
	opOrRR        byte = 0x09
	opXorRR       byte = 0x31
	opTestRR      byte = 0x85
	opMovRR       byte = 0x89

	aluExtAnd byte = 4
	ccJAE     byte = 0x3
	ccJS      byte = 0x8

	f32TwoPow63Bits uint32 = 0x5F000000
	f64TwoPow63Bits uint64 = 0x43E0000000000000
	signBit64U64    uint64 = 1 << 63
)

func (enc *encoder) encodeFloatConv(inst *MachInst) error {
	switch inst.Imm {
	case fconvF32ToF64, fconvF64ToF32:
		return enc.encodeFPWidthConv(inst)
	case fconvSI32ToF32, fconvSI64ToF32, fconvSI32ToF64, fconvSI64ToF64,
		fconvUI32ToF32, fconvUI32ToF64, fconvUI64ToF32, fconvUI64ToF64:
		return enc.encodeIntToFloatConv(inst)
	case fconvF32ToSI32, fconvF32ToSI64, fconvF64ToSI32, fconvF64ToSI64,
		fconvF32ToUI32, fconvF64ToUI32, fconvF32ToUI64, fconvF64ToUI64:
		return enc.encodeFloatToIntConv(inst)
	default:
		return fmt.Errorf("%w: unknown float conversion kind %d", ErrEncode, inst.Imm)
	}
}

func (enc *encoder) encodeFPWidthConv(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	prefix := opF2Prefix // cvtsd2ss
	if inst.Imm == fconvF32ToF64 {
		prefix = opRepPrefix // cvtss2sd
	}

	enc.code = append(enc.code, prefix)
	enc.emitREXRaw(false, dst, src)
	enc.code = append(enc.code, prefixTwoByte, op2CvtSS2SD, modRM(modReg, dst, src))

	return nil
}

func (enc *encoder) encodeIntToFloatConv(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	return enc.emitIntToFloatKind(inst.Imm, dst, src)
}

func (enc *encoder) emitIntToFloatKind(kind int64, dst byte, src PhysReg) error {
	if enc.emitSignedIntToFloatKind(kind, dst, src) {
		return nil
	}

	switch kind {
	case fconvUI32ToF32:
		enc.emitMovReg32(ScratchRegA, src)
		enc.emitCvtSI2SSSD(dst, ScratchRegA, true, false)
	case fconvUI32ToF64:
		enc.emitMovReg32(ScratchRegA, src)
		enc.emitCvtSI2SSSD(dst, ScratchRegA, true, true)
	case fconvUI64ToF32:
		enc.emitU64ToFloat(dst, src, false)
	case fconvUI64ToF64:
		enc.emitU64ToFloat(dst, src, true)
	default:
		return fmt.Errorf("%w: unknown int-to-float conversion kind %d", ErrEncode, kind)
	}

	return nil
}

func (enc *encoder) emitSignedIntToFloatKind(kind int64, dst byte, src PhysReg) bool {
	switch kind {
	case fconvSI32ToF32:
		enc.emitCvtSI2SSSD(dst, src, false, false)
	case fconvSI64ToF32:
		enc.emitCvtSI2SSSD(dst, src, true, false)
	case fconvSI32ToF64:
		enc.emitCvtSI2SSSD(dst, src, false, true)
	case fconvSI64ToF64:
		enc.emitCvtSI2SSSD(dst, src, true, true)
	default:
		return false
	}

	return true
}

func (enc *encoder) encodeFloatToIntConv(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	return enc.emitFloatToIntKind(inst.Imm, dst, src)
}

func (enc *encoder) emitFloatToIntKind(kind int64, dst PhysReg, src byte) error {
	if enc.emitFloatToSignedIntKind(kind, dst, src) {
		return nil
	}

	switch kind {
	case fconvF32ToUI32:
		enc.emitCvttSSSD2SI(dst, src, false, true)
		enc.emitMovReg32(dst, dst)
	case fconvF64ToUI32:
		enc.emitCvttSSSD2SI(dst, src, true, true)
		enc.emitMovReg32(dst, dst)
	case fconvF32ToUI64:
		enc.emitFloatToU64(dst, src, false)
	case fconvF64ToUI64:
		enc.emitFloatToU64(dst, src, true)
	default:
		return fmt.Errorf("%w: unknown float-to-int conversion kind %d", ErrEncode, kind)
	}

	return nil
}

func (enc *encoder) emitFloatToSignedIntKind(kind int64, dst PhysReg, src byte) bool {
	switch kind {
	case fconvF32ToSI32:
		enc.emitCvttSSSD2SI(dst, src, false, false)
	case fconvF32ToSI64:
		enc.emitCvttSSSD2SI(dst, src, false, true)
	case fconvF64ToSI32:
		enc.emitCvttSSSD2SI(dst, src, true, false)
	case fconvF64ToSI64:
		enc.emitCvttSSSD2SI(dst, src, true, true)
	default:
		return false
	}

	return true
}

func (enc *encoder) emitCvtSI2SSSD(xmm byte, src PhysReg, src64, dst64 bool) {
	prefix := opRepPrefix
	if dst64 {
		prefix = opF2Prefix
	}

	enc.code = append(enc.code, prefix)
	enc.emitREXRaw(src64, xmm, byte(src))
	enc.code = append(enc.code, prefixTwoByte, op2CvtSI2SSSD, modRM(modReg, xmm, byte(src)))
}

func (enc *encoder) emitCvttSSSD2SI(dst PhysReg, xmm byte, src64, dst64 bool) {
	prefix := opRepPrefix
	if src64 {
		prefix = opF2Prefix
	}

	enc.code = append(enc.code, prefix)
	enc.emitREXRaw(dst64, byte(dst), xmm)
	enc.code = append(enc.code, prefixTwoByte, op2CvttSSSD2SI, modRM(modReg, byte(dst), xmm))
}

func pickFloatConvTmpReg(avoidA, avoidB PhysReg) PhysReg {
	if avoidA != RAX && avoidB != RAX {
		return RAX
	}

	if avoidA != RCX && avoidB != RCX {
		return RCX
	}

	return RDX
}

// emitU64ToFloat converts unsigned 64-bit GPR `src` into native XMM register `dst`
// without clobbering any allocatable XMM registers (`XMM0..XMM13`).
func (enc *encoder) emitU64ToFloat(dst byte, src PhysReg, dst64 bool) {
	tmp1 := ScratchRegA
	tmp2 := pickFloatConvTmpReg(tmp1, src)
	prefix := opRepPrefix

	if dst64 {
		prefix = opF2Prefix
	}

	enc.emitREX(true, src, src, false)
	enc.code = append(enc.code, opTestRR, modRM(modReg, byte(src), byte(src)))

	jsOff := enc.emitShortJccPlaceholder(ccJS)
	enc.emitCvtSI2SSSD(dst, src, true, dst64)
	jmpDoneOff := enc.emitShortJmpPlaceholder()

	enc.patchShortBranch(jsOff)
	enc.emitPushReg(tmp2)
	enc.emitMovReg64(tmp1, src)
	enc.emitMovReg64(tmp2, src)
	enc.emitREX(true, 0, tmp1, false)
	enc.code = append(enc.code, opShrOne, modRM(modReg, shiftExtShr, byte(tmp1)))
	enc.emitREX(true, 0, tmp2, false)
	enc.code = append(enc.code, opAluImm8, modRM(modReg, aluExtAnd, byte(tmp2)), 1)
	enc.emitREX(true, tmp2, tmp1, false)
	enc.code = append(enc.code, opOrRR, modRM(modReg, byte(tmp2), byte(tmp1)))
	enc.emitPopReg(tmp2)
	enc.emitCvtSI2SSSD(dst, tmp1, true, dst64)
	enc.code = append(enc.code, prefix)
	enc.emitREXRaw(false, dst, dst)
	enc.code = append(enc.code, prefixTwoByte, op2AddSSSD, modRM(modReg, dst, dst))

	enc.patchShortBranch(jmpDoneOff)
}

// emitFloatToU64 converts native XMM float `src` into unsigned 64-bit GPR `dst`
// using reserved scratch registers (`R10`, `XMM14`, `XMM15`) without touching `XMM0..XMM13`.
func (enc *encoder) emitFloatToU64(dst PhysReg, src byte, src64 bool) {
	tmpGPR := ScratchRegB
	limXMM := ScratchXMM0.XMMIdx()
	workXMM := ScratchXMM1.XMMIdx()

	if src64 {
		enc.emitMovImm64(tmpGPR, f64TwoPow63Bits)
	} else {
		enc.emitMovImm32(tmpGPR, f32TwoPow63Bits)
	}

	enc.emitMovXMMFromGPR(limXMM, tmpGPR, src64)

	if src64 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREXRaw(false, src, limXMM)
	enc.code = append(enc.code, prefixTwoByte, op2UComiSSSD, modRM(modReg, src, limXMM))

	jaeOff := enc.emitShortJccPlaceholder(ccJAE)
	enc.emitCvttSSSD2SI(dst, src, src64, true)
	jmpDoneOff := enc.emitShortJmpPlaceholder()

	enc.patchShortBranch(jaeOff)

	if workXMM != src {
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREXRaw(false, workXMM, src)
		enc.code = append(enc.code, prefixTwoByte, op2MovDQAULoad, modRM(modReg, workXMM, src))
	}

	prefix := opRepPrefix
	if src64 {
		prefix = opF2Prefix
	}

	enc.code = append(enc.code, prefix)
	enc.emitREXRaw(false, workXMM, limXMM)
	enc.code = append(enc.code, prefixTwoByte, op2SubSSSD, modRM(modReg, workXMM, limXMM))
	enc.emitCvttSSSD2SI(dst, workXMM, src64, true)
	enc.emitMovImm64(tmpGPR, signBit64U64)
	enc.emitREX(true, tmpGPR, dst, false)
	enc.code = append(enc.code, opXorRR, modRM(modReg, byte(tmpGPR), byte(dst)))

	enc.patchShortBranch(jmpDoneOff)
}

func (enc *encoder) emitPushReg(reg PhysReg) {
	if byte(reg) >= extRegSplit {
		enc.code = append(enc.code, prefixREXBase|rexBitB)
	}

	enc.code = append(enc.code, opPushRegBase|(byte(reg)&rmMask))
}

func (enc *encoder) emitPopReg(reg PhysReg) {
	if byte(reg) >= extRegSplit {
		enc.code = append(enc.code, prefixREXBase|rexBitB)
	}

	enc.code = append(enc.code, opPopRegBase|(byte(reg)&rmMask))
}

func (enc *encoder) emitMovReg32(dst, src PhysReg) {
	enc.emitREX(false, src, dst, false)
	enc.code = append(enc.code, opMovRR, modRM(modReg, byte(src), byte(dst)))
}

func (enc *encoder) emitMovReg64(dst, src PhysReg) {
	enc.emitREX(true, src, dst, false)
	enc.code = append(enc.code, opMovRR, modRM(modReg, byte(src), byte(dst)))
}

func (enc *encoder) emitMovImm32(dst PhysReg, imm uint32) {
	if byte(dst) >= extRegSplit {
		enc.code = append(enc.code, prefixREXBase|rexBitB)
	}

	enc.code = append(enc.code, opMovImmBase|(byte(dst)&rmMask))

	var buf [4]byte

	binary.LittleEndian.PutUint32(buf[:], imm)
	enc.code = append(enc.code, buf[:]...)
}

func (enc *encoder) emitMovImm64(dst PhysReg, imm uint64) {
	rex := prefixREXBase | rexBitW
	if byte(dst) >= extRegSplit {
		rex |= rexBitB
	}

	enc.code = append(enc.code, rex, opMovImmBase|(byte(dst)&rmMask))

	var buf [8]byte

	binary.LittleEndian.PutUint64(buf[:], imm)
	enc.code = append(enc.code, buf[:]...)
}

func (enc *encoder) emitShortJccPlaceholder(cc byte) int {
	enc.code = append(enc.code, opJccRel8Base|cc, 0)

	return len(enc.code) - 1
}

func (enc *encoder) emitShortJmpPlaceholder() int {
	enc.code = append(enc.code, opJmpRel8, 0)

	return len(enc.code) - 1
}

func (enc *encoder) patchShortBranch(immOffset int) {
	delta := len(enc.code) - (immOffset + 1)
	enc.code[immOffset] = byte(delta & byteMask)
}
