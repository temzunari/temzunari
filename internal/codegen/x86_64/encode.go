package x86_64

import (
	"encoding/binary"
	"fmt"
	"math"

	"github.com/temzunari/temzunari/internal/ir"
)

// x86-64 ISA encoding constants (Intel SDM Vol. 2 / AMD64 APM Vol. 3).
const (
	prefixOpSize16 byte = 0x66
	prefixREXBase  byte = 0x40
	rexBitW        byte = 0x08
	rexBitR        byte = 0x04
	rexBitB        byte = 0x01
	prefixTwoByte  byte = 0x0F

	opAddRM8       byte = 0x00
	opAddRM        byte = 0x01
	opOrRM8        byte = 0x08
	opOrRM         byte = 0x09
	opAndRM8       byte = 0x20
	opAndRM        byte = 0x21
	opSubRM8       byte = 0x28
	opSubRM        byte = 0x29
	opXorRM8       byte = 0x30
	opXorRM        byte = 0x31
	opCmpRM8       byte = 0x38
	opCmpRM        byte = 0x39
	opPushBase     byte = 0x50
	opPopBase      byte = 0x58
	opMovSXD       byte = 0x63
	opALUImm8Ext8  byte = 0x80
	opALUImm32     byte = 0x81
	opALUImm8      byte = 0x83
	opTestRM8      byte = 0x84
	opTestRM       byte = 0x85
	opMovStore8    byte = 0x88
	opMovStore     byte = 0x89
	opMovLoad      byte = 0x8B
	opLea          byte = 0x8D
	opMovImmBase   byte = 0xB8
	opRet          byte = 0xC3
	opMovImmSign32 byte = 0xC7
	opCallRel32    byte = 0xE8
	opJmpRel32     byte = 0xE9
	opShiftCL8     byte = 0xD2
	opShiftCL      byte = 0xD3
	opUnary8       byte = 0xF6
	opUnary        byte = 0xF7
	opCallFF       byte = 0xFF
	opCdq          byte = 0x99
	opRepPrefix    byte = 0xF3
	opF2Prefix     byte = 0xF2
	opMovsb        byte = 0xA4
	opStosb        byte = 0xAA

	op2Syscall    byte = 0x05
	op2UD2        byte = 0x0B
	op2UComiSSSD  byte = 0x2E
	op2AddSSSD    byte = 0x58
	op2MulSSSD    byte = 0x59
	op2SubSSSD    byte = 0x5C
	op2DivSSSD    byte = 0x5E
	op2MovDQToXMM byte = 0x6E
	op2MovDQToGPR byte = 0x7E
	op2JccBase    byte = 0x80
	op2SetCCBase  byte = 0x90
	op2IMulRM     byte = 0xAF
	op2MovZX8     byte = 0xB6
	op2MovZX16    byte = 0xB7
	op2MovSX8     byte = 0xBE
	op2MovSX16    byte = 0xBF

	modMem      byte = 0x00
	modDisp8    byte = 0x01
	modDisp32   byte = 0x02
	modReg      byte = 0x03
	sibNoIndex  byte = 0x24
	rmMask      byte = 0x07
	regShift    byte = 3
	modShift    byte = 6
	extRegSplit byte = 8
	rex8Split   byte = 4
	rmRSPOrR12  byte = 4
	rmRBPOrR13  byte = 5

	aluExtAdd    byte = 0
	aluExtSub    byte = 5
	aluExtCmp    byte = 7
	unaryExtNot  byte = 2
	unaryExtMul  byte = 4
	unaryExtIMul byte = 5
	unaryExtDiv  byte = 6
	unaryExtIDiv byte = 7
	shiftExtShl  byte = 4
	shiftExtShr  byte = 5
	shiftExtSar  byte = 7
	callExtReg   byte = 2

	floatBinAdd int64 = 0
	floatBinSub int64 = 1
	floatBinMul int64 = 2
	floatBinDiv int64 = 3

	pcRelAddend int64 = -4
	funcAlign         = 16
	nopByte     byte  = 0x90
	rel32Bytes        = 4
	byteMask          = 0xFF
)

type branchPatch struct {
	patchOffset int
	targetBlock int
}

func noBranchPatch() branchPatch {
	return branchPatch{patchOffset: 0, targetBlock: 0}
}

type encoder struct {
	code   []byte
	relocs []TextReloc
}

// EncodeModule encodes every allocated MachFunc in mod into `.text` bytes,
// function symbols, and relocation entries.
func EncodeModule(mod *MachModule) ([]byte, []TextSymbol, []TextReloc, error) {
	enc := &encoder{
		code:   nil,
		relocs: nil,
	}

	symbols := make([]TextSymbol, 0, len(mod.Funcs))

	for _, machFunc := range mod.Funcs {
		enc.alignTo(funcAlign)
		startOffset := uint64(len(enc.code))

		err := enc.encodeFunc(machFunc)
		if err != nil {
			return nil, nil, nil, err
		}

		endOffset := uint64(len(enc.code))
		symbols = append(symbols, TextSymbol{
			Name:   machFunc.Name,
			Offset: startOffset,
			Size:   endOffset - startOffset,
			Global: machFunc.Global,
		})
	}

	return enc.code, symbols, enc.relocs, nil
}

func (enc *encoder) alignTo(align int) {
	for len(enc.code)%align != 0 {
		enc.code = append(enc.code, nopByte)
	}
}

func (enc *encoder) encodeFunc(machFunc *MachFunc) error {
	blockOffsets := make([]int, len(machFunc.Blocks))

	var patches []branchPatch

	for blockIdx := range machFunc.Blocks {
		blockOffsets[blockIdx] = len(enc.code)
		block := &machFunc.Blocks[blockIdx]

		for instIdx := range block.Insts {
			patch, hasPatch, err := enc.encodeInst(&block.Insts[instIdx])
			if err != nil {
				return fmt.Errorf("%w in `%s`: %w", ErrEncode, machFunc.Name, err)
			}

			if hasPatch {
				patches = append(patches, patch)
			}
		}
	}

	for _, patch := range patches {
		if patch.targetBlock < 0 || patch.targetBlock >= len(blockOffsets) {
			return fmt.Errorf("%w: invalid branch target block %d", ErrEncode, patch.targetBlock)
		}

		targetOff := blockOffsets[patch.targetBlock]
		rel := targetOff - (patch.patchOffset + rel32Bytes)
		binary.LittleEndian.PutUint32(enc.code[patch.patchOffset:patch.patchOffset+rel32Bytes], signedToU32(int64(rel)))
	}

	return nil
}

func (enc *encoder) encodeInst(inst *MachInst) (branchPatch, bool, error) {
	if patch, hasPatch, handled := enc.encodeControlInst(inst); handled {
		return patch, hasPatch, nil
	}

	if handled, err := enc.encodeDataMoveInst(inst); handled {
		return noBranchPatch(), false, err
	}

	return noBranchPatch(), false, enc.encodeAluOrMiscInst(inst)
}

func (enc *encoder) encodeControlInst(inst *MachInst) (branchPatch, bool, bool) {
	fixedBytes := map[MachOp][]byte{
		MOpSyscall:  {prefixTwoByte, op2Syscall},
		MOpRepMovsb: {opRepPrefix, opMovsb},
		MOpRepStosb: {opRepPrefix, opStosb},
		MOpRet:      {opRet},
		MOpUD2:      {prefixTwoByte, op2UD2},
	}

	if raw, ok := fixedBytes[inst.Op]; ok {
		enc.code = append(enc.code, raw...)

		return noBranchPatch(), false, true
	}

	if inst.Op == MOpCallSym {
		enc.encodeCallSym(inst.Sym)

		return noBranchPatch(), false, true
	}

	if inst.Op == MOpCwdCdqCqo {
		enc.encodeCwdCdqCqo(inst.Size)

		return noBranchPatch(), false, true
	}

	if inst.Op == MOpJmp || inst.Op == MOpJcc {
		return enc.encodeBranch(inst), true, true
	}

	return noBranchPatch(), false, false
}

func (enc *encoder) encodeCwdCdqCqo(size OpSize) {
	switch size {
	case Size16:
		enc.code = append(enc.code, prefixOpSize16, opCdq)
	case Size32:
		enc.code = append(enc.code, opCdq)
	case Size8, Size64:
		enc.code = append(enc.code, prefixREXBase|rexBitW, opCdq)
	default:
		enc.code = append(enc.code, prefixREXBase|rexBitW, opCdq)
	}
}

func (enc *encoder) encodeBranch(inst *MachInst) branchPatch {
	if inst.Op == MOpJmp {
		enc.code = append(enc.code, opJmpRel32)
	} else {
		enc.code = append(enc.code, prefixTwoByte, op2JccBase|byte(inst.CC))
	}

	patchOff := len(enc.code)
	enc.emitU32(0)

	return branchPatch{patchOffset: patchOff, targetBlock: inst.TargetBlock}
}

func (enc *encoder) encodeDataMoveInst(inst *MachInst) (bool, error) {
	handlers := map[MachOp]func(*MachInst) error{
		MOpMovRR:       enc.encodeMovRR,
		MOpMovRI:       enc.encodeMovRI,
		MOpMovLoad:     enc.encodeMovLoad,
		MOpMovStore:    enc.encodeMovStore,
		MOpLeaRip:      enc.encodeLeaRip,
		MOpLeaMem:      enc.encodeLeaMem,
		MOpMovZX:       func(ins *MachInst) error { return enc.encodeExtend(ins, false) },
		MOpMovSX:       func(ins *MachInst) error { return enc.encodeExtend(ins, true) },
		MOpMovGPRToXMM: func(ins *MachInst) error { return enc.encodeMovGPRXMM(ins, true) },
		MOpMovXMMToGPR: func(ins *MachInst) error { return enc.encodeMovGPRXMM(ins, false) },
	}

	if handler, ok := handlers[inst.Op]; ok {
		return true, handler(inst)
	}

	return false, nil
}

func (enc *encoder) encodeUnaryOrShiftInst(inst *MachInst) (bool, error) {
	if inst.Op == MOpNotR {
		return true, enc.encodeUnaryExt(inst.Dst, inst.Size, unaryExtNot)
	}

	unarySrcExt := map[MachOp]byte{
		MOpMulR:   unaryExtMul,
		MOpIMul1R: unaryExtIMul,
		MOpDivR:   unaryExtDiv,
		MOpIDivR:  unaryExtIDiv,
	}

	if ext, ok := unarySrcExt[inst.Op]; ok {
		return true, enc.encodeUnaryExt(inst.Src, inst.Size, ext)
	}

	shiftExt := map[MachOp]byte{
		MOpShlCL: shiftExtShl,
		MOpShrCL: shiftExtShr,
		MOpSarCL: shiftExtSar,
	}

	if ext, ok := shiftExt[inst.Op]; ok {
		return true, enc.encodeShiftCL(inst.Dst, inst.Size, ext)
	}

	return false, nil
}

func (enc *encoder) encodeAluOrMiscInst(inst *MachInst) error {
	if handled, err := enc.encodeUnaryOrShiftInst(inst); handled {
		return err
	}

	handlers := map[MachOp]func(*MachInst) error{
		MOpAddRR:        enc.encodeAluRR,
		MOpSubRR:        enc.encodeAluRR,
		MOpAndRR:        enc.encodeAluRR,
		MOpOrRR:         enc.encodeAluRR,
		MOpXorRR:        enc.encodeAluRR,
		MOpCmpRR:        enc.encodeAluRR,
		MOpTestRR:       enc.encodeAluRR,
		MOpIMulRR:       enc.encodeIMulRR,
		MOpAddRI:        enc.encodeAluRI,
		MOpSubRI:        enc.encodeAluRI,
		MOpCmpRI:        enc.encodeAluRI,
		MOpSetCC:        enc.encodeSetCC,
		MOpFloatBin:     enc.encodeFloatBin,
		MOpFloatCmp:     enc.encodeFloatCmp,
		MOpFloatSetCC:   enc.encodeFloatSetCC,
		MOpCallReg:      enc.encodeCallReg,
		MOpPush:         enc.encodePushPop,
		MOpPop:          enc.encodePushPop,
		MOpParallelCopy: enc.encodeUnresolvedParallelCopy,
	}

	if handler, ok := handlers[inst.Op]; ok {
		return handler(inst)
	}

	return fmt.Errorf("%w: unexpected MachOp %d", ErrEncode, inst.Op)
}

func (enc *encoder) encodeUnresolvedParallelCopy(_ *MachInst) error {
	return fmt.Errorf("%w: unresolved MOpParallelCopy reached encoder", ErrEncode)
}

func requirePhys(reg Reg) (PhysReg, error) {
	if !reg.IsPhys || reg.Phys == NoPhysReg {
		return NoPhysReg, fmt.Errorf("%w: expected physical register, got %s", ErrEncode, reg.String())
	}

	return reg.Phys, nil
}

func (enc *encoder) encodeMovRR(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	wide := inst.Size == Size64

	if inst.Size == Size16 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREX(wide, src, dst, inst.Size == Size8)

	if inst.Size == Size8 {
		enc.code = append(enc.code, opMovStore8)
	} else {
		enc.code = append(enc.code, opMovStore)
	}

	enc.code = append(enc.code, modRM(modReg, byte(src), byte(dst)))

	return nil
}

func (enc *encoder) encodeMovRI(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	imm := inst.Imm
	if imm >= 0 && imm <= math.MaxUint32 {
		enc.emitREX(false, 0, dst, false)
		enc.code = append(enc.code, opMovImmBase|(byte(dst)&rmMask))
		enc.emitU32(uint32(imm))

		return nil
	}

	if imm >= math.MinInt32 && imm <= math.MaxInt32 {
		enc.emitREX(true, 0, dst, false)
		enc.code = append(enc.code, opMovImmSign32, modRM(modReg, 0, byte(dst)))
		enc.emitU32(signedToU32(imm))

		return nil
	}

	enc.emitREX(true, 0, dst, false)
	enc.code = append(enc.code, opMovImmBase|(byte(dst)&rmMask))
	enc.emitU64(signedToU64(imm))

	return nil
}

func (enc *encoder) encodeMovLoad(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	base, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	switch inst.Size {
	case Size8:
		enc.emitREX(false, dst, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2MovZX8)
	case Size16:
		enc.emitREX(false, dst, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2MovZX16)
	case Size32:
		enc.emitREX(false, dst, base, false)
		enc.code = append(enc.code, opMovLoad)
	case Size64:
		enc.emitREX(true, dst, base, false)
		enc.code = append(enc.code, opMovLoad)
	}

	enc.emitMemOperand(dst, base, inst.Disp)

	return nil
}

func (enc *encoder) encodeMovStore(inst *MachInst) error {
	base, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	switch inst.Size {
	case Size8:
		enc.emitREX(false, src, base, true)
		enc.code = append(enc.code, opMovStore8)
	case Size16:
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREX(false, src, base, false)
		enc.code = append(enc.code, opMovStore)
	case Size32:
		enc.emitREX(false, src, base, false)
		enc.code = append(enc.code, opMovStore)
	case Size64:
		enc.emitREX(true, src, base, false)
		enc.code = append(enc.code, opMovStore)
	}

	enc.emitMemOperand(src, base, inst.Disp)

	return nil
}

func (enc *encoder) encodeLeaRip(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	enc.emitREX(true, dst, 0, false)
	enc.code = append(enc.code, opLea, modRM(modMem, byte(dst), rmRBPOrR13))

	relocOffset := uint64(len(enc.code))
	enc.emitU32(0)
	enc.relocs = append(enc.relocs, TextReloc{
		Offset: relocOffset,
		Symbol: inst.Sym,
		Kind:   RelocPC32,
		Addend: pcRelAddend,
	})

	return nil
}

func (enc *encoder) encodeLeaMem(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	base, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	enc.emitREX(true, dst, base, false)
	enc.code = append(enc.code, opLea)
	enc.emitMemOperand(dst, base, inst.Disp)

	return nil
}

func (enc *encoder) encodeAluRR(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	if inst.Size == Size16 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREX(inst.Size == Size64, src, dst, inst.Size == Size8)
	enc.code = append(enc.code, aluOpcodeRR(inst.Op, inst.Size == Size8))
	enc.code = append(enc.code, modRM(modReg, byte(src), byte(dst)))

	return nil
}

func aluOpcodeRR(machOp MachOp, isByte bool) byte {
	type opPair struct {
		byteOp byte
		wideOp byte
	}

	table := map[MachOp]opPair{
		MOpAddRR:  {byteOp: opAddRM8, wideOp: opAddRM},
		MOpSubRR:  {byteOp: opSubRM8, wideOp: opSubRM},
		MOpAndRR:  {byteOp: opAndRM8, wideOp: opAndRM},
		MOpOrRR:   {byteOp: opOrRM8, wideOp: opOrRM},
		MOpXorRR:  {byteOp: opXorRM8, wideOp: opXorRM},
		MOpCmpRR:  {byteOp: opCmpRM8, wideOp: opCmpRM},
		MOpTestRR: {byteOp: opTestRM8, wideOp: opTestRM},
	}

	pair, ok := table[machOp]
	if !ok {
		return 0
	}

	if isByte {
		return pair.byteOp
	}

	return pair.wideOp
}

func (enc *encoder) encodeIMulRR(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	if inst.Size == Size16 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREX(inst.Size == Size64, dst, src, false)
	enc.code = append(enc.code, prefixTwoByte, op2IMulRM, modRM(modReg, byte(dst), byte(src)))

	return nil
}

func (enc *encoder) encodeAluRI(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	extTable := map[MachOp]byte{
		MOpAddRI: aluExtAdd,
		MOpSubRI: aluExtSub,
		MOpCmpRI: aluExtCmp,
	}

	ext, ok := extTable[inst.Op]
	if !ok {
		ext = aluExtAdd
	}

	if inst.Size == Size8 {
		enc.emitREX(false, 0, dst, true)
		enc.code = append(enc.code, opALUImm8Ext8, modRM(modReg, ext, byte(dst)), signedToByte(inst.Imm))

		return nil
	}

	if inst.Size == Size16 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREX(inst.Size == Size64, 0, dst, false)

	if inst.Imm >= math.MinInt8 && inst.Imm <= math.MaxInt8 {
		enc.code = append(enc.code, opALUImm8, modRM(modReg, ext, byte(dst)), signedToByte(inst.Imm))

		return nil
	}

	enc.code = append(enc.code, opALUImm32, modRM(modReg, ext, byte(dst)))
	enc.emitU32(signedToU32(inst.Imm))

	return nil
}

func (enc *encoder) encodeSetCC(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	enc.emitREX(false, 0, dst, true)
	enc.code = append(enc.code, prefixTwoByte, op2SetCCBase|byte(inst.CC), modRM(modReg, 0, byte(dst)))

	enc.emitREX(false, dst, dst, true)
	enc.code = append(enc.code, prefixTwoByte, op2MovZX8, modRM(modReg, byte(dst), byte(dst)))

	return nil
}

func (enc *encoder) encodeExtend(inst *MachInst, signed bool) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	op8, op16 := op2MovZX8, op2MovZX16
	if signed {
		op8, op16 = op2MovSX8, op2MovSX16
	}

	switch inst.Size {
	case Size8:
		enc.emitREX(signed, dst, src, true)
		enc.code = append(enc.code, prefixTwoByte, op8, modRM(modReg, byte(dst), byte(src)))
	case Size16:
		enc.emitREX(signed, dst, src, false)
		enc.code = append(enc.code, prefixTwoByte, op16, modRM(modReg, byte(dst), byte(src)))
	case Size32:
		if signed {
			enc.emitREX(true, dst, src, false)
			enc.code = append(enc.code, opMovSXD, modRM(modReg, byte(dst), byte(src)))
		} else {
			enc.emitREX(false, src, dst, false)
			enc.code = append(enc.code, opMovStore, modRM(modReg, byte(src), byte(dst)))
		}
	case Size64:
		enc.emitREX(true, src, dst, false)
		enc.code = append(enc.code, opMovStore, modRM(modReg, byte(src), byte(dst)))
	}

	return nil
}

func (enc *encoder) encodePushPop(inst *MachInst) error {
	var (
		reg    PhysReg
		err    error
		opcode byte
	)

	if inst.Op == MOpPush {
		reg, err = requirePhys(inst.Src)
		opcode = opPushBase
	} else {
		reg, err = requirePhys(inst.Dst)
		opcode = opPopBase
	}

	if err != nil {
		return err
	}

	if byte(reg) >= extRegSplit {
		enc.code = append(enc.code, prefixREXBase|rexBitB)
	}

	enc.code = append(enc.code, opcode|(byte(reg)&rmMask))

	return nil
}

func (enc *encoder) encodeCallSym(sym string) {
	enc.code = append(enc.code, opCallRel32)
	relocOffset := uint64(len(enc.code))
	enc.emitU32(0)
	enc.relocs = append(enc.relocs, TextReloc{
		Offset: relocOffset,
		Symbol: sym,
		Kind:   RelocPLT32,
		Addend: pcRelAddend,
	})
}

func (enc *encoder) encodeCallReg(inst *MachInst) error {
	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	if byte(src) >= extRegSplit {
		enc.code = append(enc.code, prefixREXBase|rexBitB)
	}

	enc.code = append(enc.code, opCallFF, modRM(modReg, callExtReg, byte(src)))

	return nil
}

func (enc *encoder) encodeUnaryExt(reg Reg, size OpSize, ext byte) error {
	phys, err := requirePhys(reg)
	if err != nil {
		return err
	}

	if size == Size16 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREX(size == Size64, 0, phys, size == Size8)

	if size == Size8 {
		enc.code = append(enc.code, opUnary8, modRM(modReg, ext, byte(phys)))
	} else {
		enc.code = append(enc.code, opUnary, modRM(modReg, ext, byte(phys)))
	}

	return nil
}

func (enc *encoder) encodeShiftCL(reg Reg, size OpSize, ext byte) error {
	phys, err := requirePhys(reg)
	if err != nil {
		return err
	}

	if size == Size16 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREX(size == Size64, 0, phys, size == Size8)

	if size == Size8 {
		enc.code = append(enc.code, opShiftCL8, modRM(modReg, ext, byte(phys)))
	} else {
		enc.code = append(enc.code, opShiftCL, modRM(modReg, ext, byte(phys)))
	}

	return nil
}

func (enc *encoder) emitMovXMMFromGPR(xmm byte, gpr PhysReg, is64 bool) {
	enc.code = append(enc.code, prefixOpSize16)
	enc.emitREX(is64, PhysReg(xmm), gpr, false)
	enc.code = append(enc.code, prefixTwoByte, op2MovDQToXMM, modRM(modReg, xmm, byte(gpr)))
}

func (enc *encoder) emitMovGPRFromXMM(gpr PhysReg, xmm byte, is64 bool) {
	enc.code = append(enc.code, prefixOpSize16)
	enc.emitREX(is64, PhysReg(xmm), gpr, false)
	enc.code = append(enc.code, prefixTwoByte, op2MovDQToGPR, modRM(modReg, xmm, byte(gpr)))
}

func (enc *encoder) encodeMovGPRXMM(inst *MachInst, toXMM bool) error {
	is64 := inst.Size == Size64
	xmm := signedToByte(inst.Imm) & rmMask

	if toXMM {
		src, err := requirePhys(inst.Src)
		if err != nil {
			return err
		}

		enc.emitMovXMMFromGPR(xmm, src, is64)

		return nil
	}

	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	enc.emitMovGPRFromXMM(dst, xmm, is64)

	return nil
}

func (enc *encoder) encodeFloatBin(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	is64 := inst.Size == Size64
	enc.emitMovXMMFromGPR(0, dst, is64)
	enc.emitMovXMMFromGPR(1, src, is64)

	prefix := opRepPrefix // F3 for ss
	if is64 {
		prefix = opF2Prefix // F2 for sd
	}

	var sseOp byte

	switch inst.Imm {
	case floatBinAdd:
		sseOp = op2AddSSSD
	case floatBinSub:
		sseOp = op2SubSSSD
	case floatBinMul:
		sseOp = op2MulSSSD
	case floatBinDiv:
		sseOp = op2DivSSSD
	default:
		return fmt.Errorf("%w: unknown float op %d", ErrEncode, inst.Imm)
	}

	enc.code = append(enc.code, prefix, prefixTwoByte, sseOp, modRM(modReg, 0, 1))
	enc.emitMovGPRFromXMM(dst, 0, is64)

	return nil
}

func (enc *encoder) encodeFloatCmp(inst *MachInst) error {
	lhs, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	rhs, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	is64 := inst.Size == Size64
	enc.emitMovXMMFromGPR(0, lhs, is64)
	enc.emitMovXMMFromGPR(1, rhs, is64)

	if is64 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.code = append(enc.code, prefixTwoByte, op2UComiSSSD, modRM(modReg, 0, 1))

	return nil
}

func (enc *encoder) encodeFloatSetCC(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	tmp := ScratchRegB
	if dst == tmp {
		tmp = ScratchRegA
	}

	emitSet := func(reg PhysReg, cc CondCode) {
		enc.emitREX(false, 0, reg, true)
		enc.code = append(enc.code, prefixTwoByte, op2SetCCBase|byte(cc), modRM(modReg, 0, byte(reg)))
	}

	pred := ir.CmpPred(signedToByte(inst.Imm))
	switch pred {
	case ir.CmpEq:
		emitSet(dst, CCE)
		emitSet(tmp, CCNP)
		enc.emitREX(false, tmp, dst, true)
		enc.code = append(enc.code, opAndRM8, modRM(modReg, byte(tmp), byte(dst)))
	case ir.CmpNe:
		emitSet(dst, CCNE)
		emitSet(tmp, CCP)
		enc.emitREX(false, tmp, dst, true)
		enc.code = append(enc.code, opOrRM8, modRM(modReg, byte(tmp), byte(dst)))
	case ir.CmpSGt, ir.CmpUGt:
		emitSet(dst, CCA)
	case ir.CmpSGe, ir.CmpUGe:
		emitSet(dst, CCAE)
	case ir.CmpSLt, ir.CmpULt:
		emitSet(dst, CCB)
		emitSet(tmp, CCNP)
		enc.emitREX(false, tmp, dst, true)
		enc.code = append(enc.code, opAndRM8, modRM(modReg, byte(tmp), byte(dst)))
	case ir.CmpSLe, ir.CmpULe:
		emitSet(dst, CCBE)
		emitSet(tmp, CCNP)
		enc.emitREX(false, tmp, dst, true)
		enc.code = append(enc.code, opAndRM8, modRM(modReg, byte(tmp), byte(dst)))
	default:
		emitSet(dst, CCE)
	}

	enc.emitREX(false, dst, dst, true)
	enc.code = append(enc.code, prefixTwoByte, op2MovZX8, modRM(modReg, byte(dst), byte(dst)))

	return nil
}

func (enc *encoder) emitREX(wide bool, reg, rmReg PhysReg, isByteReg bool) {
	var rex byte
	if wide {
		rex |= rexBitW
	}

	if byte(reg) >= extRegSplit {
		rex |= rexBitR
	}

	if byte(rmReg) >= extRegSplit {
		rex |= rexBitB
	}

	needByteREX := isByteReg && (byte(reg) >= rex8Split || byte(rmReg) >= rex8Split)
	if rex != 0 || needByteREX {
		enc.code = append(enc.code, prefixREXBase|rex)
	}
}

func (enc *encoder) emitMemOperand(reg, base PhysReg, disp int32) {
	baseLow := byte(base) & rmMask

	switch {
	case disp == 0 && baseLow != rmRBPOrR13:
		enc.code = append(enc.code, modRM(modMem, byte(reg), baseLow))
		if baseLow == rmRSPOrR12 {
			enc.code = append(enc.code, sibNoIndex)
		}
	case disp >= math.MinInt8 && disp <= math.MaxInt8:
		enc.code = append(enc.code, modRM(modDisp8, byte(reg), baseLow))
		if baseLow == rmRSPOrR12 {
			enc.code = append(enc.code, sibNoIndex)
		}

		enc.code = append(enc.code, signedToByte(int64(disp)))
	default:
		enc.code = append(enc.code, modRM(modDisp32, byte(reg), baseLow))
		if baseLow == rmRSPOrR12 {
			enc.code = append(enc.code, sibNoIndex)
		}

		enc.emitU32(signedToU32(int64(disp)))
	}
}

func modRM(mod, reg, rmVal byte) byte {
	return (mod << modShift) | ((reg & rmMask) << regShift) | (rmVal & rmMask)
}

func (enc *encoder) emitU32(val uint32) {
	var buf [4]byte

	binary.LittleEndian.PutUint32(buf[:], val)
	enc.code = append(enc.code, buf[:]...)
}

func (enc *encoder) emitU64(val uint64) {
	var buf [8]byte

	binary.LittleEndian.PutUint64(buf[:], val)
	enc.code = append(enc.code, buf[:]...)
}

func signedToU64(val int64) uint64 {
	if val >= 0 {
		return uint64(val)
	}

	neg := -(val + 1)
	if neg < 0 {
		return 0
	}

	return ^uint64(neg)
}

func signedToU32(val int64) uint32 {
	raw := signedToU64(val)

	return uint32(raw & math.MaxUint32)
}

func signedToByte(val int64) byte {
	raw := signedToU64(val)

	return byte(raw & byteMask)
}
