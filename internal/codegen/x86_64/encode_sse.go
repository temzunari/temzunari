package x86_64

import "fmt"

// SSE2 native XMM operation kinds carried in MOpSSEBin.Imm.
const (
	sseBinAddF32  int64 = 0
	sseBinSubF32  int64 = 1
	sseBinMulF32  int64 = 2
	sseBinDivF32  int64 = 3
	sseBinAddF64  int64 = 4
	sseBinSubF64  int64 = 5
	sseBinMulF64  int64 = 6
	sseBinDivF64  int64 = 7
	sseBinVAddI32 int64 = 8
	sseBinVSubI32 int64 = 9
	sseBinVAddF64 int64 = 10
	sseBinVMulF64 int64 = 11
	sseBinPXor    int64 = 12
)

const (
	op2MovSSSDLoad  byte = 0x10
	op2MovSSSDStore byte = 0x11
	op2UnpckLPD     byte = 0x14
	op2UnpckHPD     byte = 0x15
	op2MovDQAULoad  byte = 0x6F
	op2PShufD       byte = 0x70
	op2MovDQAUStore byte = 0x7F
	op2PXor         byte = 0xEF
	op2PSubD        byte = 0xFA
	op2PAddD        byte = 0xFE
)

func requireXMM(reg Reg) (byte, error) {
	if !reg.IsPhys || !reg.Phys.IsXMM() {
		return 0, fmt.Errorf("%w: expected physical XMM register, got %s", ErrEncode, reg.String())
	}

	return reg.Phys.XMMIdx(), nil
}

func (enc *encoder) emitREXRaw(wide bool, regIdx, rmIdx byte) {
	enc.emitREXRawWithIndex(wide, regIdx, 0, false, rmIdx)
}

func (enc *encoder) emitREXRawWithIndex(wide bool, regIdx, indexIdx byte, hasIndex bool, rmIdx byte) {
	var rex byte
	if wide {
		rex |= rexBitW
	}

	if regIdx >= extRegSplit {
		rex |= rexBitR
	}

	if hasIndex && indexIdx >= extRegSplit {
		rex |= rexBitX
	}

	if rmIdx >= extRegSplit {
		rex |= rexBitB
	}

	if rex != 0 {
		enc.code = append(enc.code, prefixREXBase|rex)
	}
}

func (enc *encoder) encodeMovXMMRR(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	// movdqa xmmDst, xmmSrc -> 66 [REX] 0F 6F /r
	enc.code = append(enc.code, prefixOpSize16)
	enc.emitREXRaw(false, dst, src)
	enc.code = append(enc.code, prefixTwoByte, op2MovDQAULoad, modRM(modReg, dst, src))

	return nil
}

func (enc *encoder) encodeMovXMMLoad(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	base, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	index, hasIndex, err := requireOptionalIndex(inst)
	if err != nil {
		return err
	}

	prefix, op2 := sseLoadPrefixOp(inst.Size)
	enc.code = append(enc.code, prefix)
	enc.emitREXRawWithIndex(false, dst, byte(index), hasIndex, byte(base))
	enc.code = append(enc.code, prefixTwoByte, op2)

	return enc.emitMemOperandSIB(PhysReg(dst), base, index, inst.Scale, inst.Disp)
}

func sseLoadPrefixOp(size OpSize) (byte, byte) {
	if size == Size32 {
		return opRepPrefix, op2MovSSSDLoad
	}

	if size == Size64 {
		return opF2Prefix, op2MovSSSDLoad
	}

	return opRepPrefix, op2MovDQAULoad
}

func (enc *encoder) encodeMovXMMStore(inst *MachInst) error {
	base, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	index, hasIndex, err := requireOptionalIndex(inst)
	if err != nil {
		return err
	}

	prefix, op2 := sseStorePrefixOp(inst.Size)
	enc.code = append(enc.code, prefix)
	enc.emitREXRawWithIndex(false, src, byte(index), hasIndex, byte(base))
	enc.code = append(enc.code, prefixTwoByte, op2)

	return enc.emitMemOperandSIB(PhysReg(src), base, index, inst.Scale, inst.Disp)
}

func sseStorePrefixOp(size OpSize) (byte, byte) {
	if size == Size32 {
		return opRepPrefix, op2MovSSSDStore
	}

	if size == Size64 {
		return opF2Prefix, op2MovSSSDStore
	}

	return opRepPrefix, op2MovDQAUStore
}

func (enc *encoder) encodeSSEBin(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	type sseSpec struct {
		prefix byte
		op2    byte
		valid  bool
	}

	table := [...]sseSpec{
		sseBinAddF32:  {prefix: opRepPrefix, op2: op2AddSSSD, valid: true},
		sseBinSubF32:  {prefix: opRepPrefix, op2: op2SubSSSD, valid: true},
		sseBinMulF32:  {prefix: opRepPrefix, op2: op2MulSSSD, valid: true},
		sseBinDivF32:  {prefix: opRepPrefix, op2: op2DivSSSD, valid: true},
		sseBinAddF64:  {prefix: opF2Prefix, op2: op2AddSSSD, valid: true},
		sseBinSubF64:  {prefix: opF2Prefix, op2: op2SubSSSD, valid: true},
		sseBinMulF64:  {prefix: opF2Prefix, op2: op2MulSSSD, valid: true},
		sseBinDivF64:  {prefix: opF2Prefix, op2: op2DivSSSD, valid: true},
		sseBinVAddI32: {prefix: prefixOpSize16, op2: op2PAddD, valid: true},
		sseBinVSubI32: {prefix: prefixOpSize16, op2: op2PSubD, valid: true},
		sseBinVAddF64: {prefix: prefixOpSize16, op2: op2AddSSSD, valid: true},
		sseBinVMulF64: {prefix: prefixOpSize16, op2: op2MulSSSD, valid: true},
		sseBinPXor:    {prefix: prefixOpSize16, op2: op2PXor, valid: true},
	}

	if inst.Imm < 0 || int(inst.Imm) >= len(table) || !table[inst.Imm].valid {
		return fmt.Errorf("%w: unsupported SSE bin op %d", ErrEncode, inst.Imm)
	}

	spec := table[inst.Imm]
	enc.code = append(enc.code, spec.prefix)
	enc.emitREXRaw(false, dst, src)
	enc.code = append(enc.code, prefixTwoByte, spec.op2, modRM(modReg, dst, src))

	return nil
}

func (enc *encoder) encodeSSECmp(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	if inst.Size == Size64 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREXRaw(false, dst, src)
	enc.code = append(enc.code, prefixTwoByte, op2UComiSSSD, modRM(modReg, dst, src))

	return nil
}

func (enc *encoder) encodeSqrtF(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	prefix := opRepPrefix
	if inst.Size == Size64 {
		prefix = opF2Prefix
	}

	enc.code = append(enc.code, prefix)
	enc.emitREXRaw(false, dst, src)
	enc.code = append(enc.code, prefixTwoByte, op2SqrtSSSD, modRM(modReg, dst, src))

	return nil
}

func (enc *encoder) encodeVSplatI32(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	// movd xmmDst, gprSrc -> 66 [REX] 0F 6E /r
	enc.code = append(enc.code, prefixOpSize16)
	enc.emitREXRaw(false, dst, byte(src))
	enc.code = append(enc.code, prefixTwoByte, op2MovDQToXMM, modRM(modReg, dst, byte(src)))

	const splatAllLanes byte = 0x00

	// Broadcast lane 0 to all 4 lanes via pshufd (66 [REX] 0F 70 /r 00).
	enc.code = append(enc.code, prefixOpSize16)
	enc.emitREXRaw(false, dst, dst)
	enc.code = append(enc.code, prefixTwoByte, op2PShufD, modRM(modReg, dst, dst), splatAllLanes)

	return nil
}

func (enc *encoder) encodeVSplatF64(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	// movdqa xmmDst, xmmSrc (if different) -> 66 [REX] 0F 6F /r
	if dst != src {
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREXRaw(false, dst, src)
		enc.code = append(enc.code, prefixTwoByte, op2MovDQAULoad, modRM(modReg, dst, src))
	}

	// unpcklpd xmmDst, xmmDst -> 66 [REX] 0F 14 /r
	enc.code = append(enc.code, prefixOpSize16)
	enc.emitREXRaw(false, dst, dst)
	enc.code = append(enc.code, prefixTwoByte, op2UnpckLPD, modRM(modReg, dst, dst))

	return nil
}

func (enc *encoder) encodeVExtractLane(inst *MachInst) error {
	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	if inst.Size == Size64 {
		dst, dstErr := requireXMM(inst.Dst)
		if dstErr != nil {
			return dstErr
		}

		return enc.encodeVExtractF64(dst, src, inst.Imm)
	}

	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	return enc.encodeVExtractI32(dst, src, inst.Imm)
}

func (enc *encoder) encodeVExtractI32(dst PhysReg, src byte, lane int64) error {
	const maxI32Lane = 3
	if lane < 0 || lane > maxI32Lane {
		return fmt.Errorf("%w: i32 lane %d out of range", ErrEncode, lane)
	}

	useXMM := src

	if lane != 0 {
		scratch := ScratchXMM0.XMMIdx()
		// pshufd xmm14, src, lane -> puts lane into slot 0
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREXRaw(false, scratch, src)
		enc.code = append(enc.code, prefixTwoByte, op2PShufD, modRM(modReg, scratch, src), byte(lane))
		useXMM = scratch
	}

	// movd dst32, useXMM -> 66 [REX] 0F 7E /r
	enc.code = append(enc.code, prefixOpSize16)
	enc.emitREXRaw(false, useXMM, byte(dst))
	enc.code = append(enc.code, prefixTwoByte, op2MovDQToGPR, modRM(modReg, useXMM, byte(dst)))

	return nil
}

func (enc *encoder) encodeVExtractF64(dst, src byte, lane int64) error {
	if lane < 0 || lane > 1 {
		return fmt.Errorf("%w: f64 lane %d out of range", ErrEncode, lane)
	}

	if dst != src {
		// movdqa xmmDst, xmmSrc
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREXRaw(false, dst, src)
		enc.code = append(enc.code, prefixTwoByte, op2MovDQAULoad, modRM(modReg, dst, src))
	}

	if lane == 1 {
		// unpckhpd xmmDst, xmmDst -> moves high f64 lane into low lane
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREXRaw(false, dst, dst)
		enc.code = append(enc.code, prefixTwoByte, op2UnpckHPD, modRM(modReg, dst, dst))
	}

	return nil
}
