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
	rexBitX        byte = 0x02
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
	opShiftImm8    byte = 0xC0
	opShiftImm     byte = 0xC1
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
	op2SqrtSSSD   byte = 0x51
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
	op2PopCnt     byte = 0xB8
	op2TZCnt      byte = 0xBC
	op2LZCnt      byte = 0xBD
	op2MovSX8     byte = 0xBE
	op2MovSX16    byte = 0xBF
	op2BSwapBase  byte = 0xC8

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
	aluExtOr     byte = 1
	aluExtSub    byte = 5
	aluExtXor    byte = 6
	aluExtCmp    byte = 7
	unaryExtNot  byte = 2
	unaryExtMul  byte = 4
	unaryExtIMul byte = 5
	unaryExtDiv  byte = 6
	unaryExtIDiv byte = 7
	shiftExtRol    byte = 0
	shiftExtShl    byte = 4
	shiftExtShr    byte = 5
	shiftExtSar    byte = 7
	bswap16RotBits byte = 8
	callExtReg     byte = 2
	sibScaleShift  byte = 6

	floatBinAdd int64 = 0
	floatBinSub int64 = 1
	floatBinMul int64 = 2
	floatBinDiv int64 = 3

	pcRelAddend int64 = -4
	funcAlign         = 16
	nopByte     byte  = 0x90
	rel32Bytes        = 4
	byteMask          = 0xFF
	maxBranchRelax    = 16
	switchDispToTable = 10
)

type branchPatch struct {
	branchIdx   int
	patchOffset int
	targetBlock int
	isShort     bool
}

type switchTablePatch struct {
	tableStart int
	targets    []int
}

func noBranchPatch() branchPatch {
	return branchPatch{branchIdx: 0, patchOffset: 0, targetBlock: 0, isShort: false}
}

type encoder struct {
	code    []byte
	relocs  []TextReloc
	emitCET bool
}

// EncodeModule encodes every allocated MachFunc in mod into `.text` bytes,
// function symbols, and relocation entries.
func EncodeModule(mod *MachModule) ([]byte, []TextSymbol, []TextReloc, error) {
	enc := &encoder{
		code:    nil,
		relocs:  nil,
		emitCET: mod.EmitCET,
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
	blocks := eliminateFallthroughBranches(machFunc.Blocks)
	numBranches := countBranchInsts(blocks)
	useLong := make([]bool, numBranches)

	codeStart := len(enc.code)
	relocsStart := len(enc.relocs)

	for iter := range maxBranchRelax {
		enc.code = enc.code[:codeStart]
		enc.relocs = enc.relocs[:relocsStart]

		blockOffsets, patches, tablePatches, err := enc.encodeFuncPass(machFunc, blocks, useLong)
		if err != nil {
			return err
		}

		promoted, patchErr := patchFuncBranches(enc.code, blockOffsets, patches, useLong)
		if patchErr != nil {
			return patchErr
		}

		if promoted && iter+1 < maxBranchRelax {
			continue
		}

		if promoted {
			// Force all remaining branches to rel32 on the final pass.
			for idx := range useLong {
				useLong[idx] = true
			}

			enc.code = enc.code[:codeStart]
			enc.relocs = enc.relocs[:relocsStart]

			blockOffsets, patches, tablePatches, err = enc.encodeFuncPass(machFunc, blocks, useLong)
			if err != nil {
				return err
			}

			_, patchErr = patchFuncBranches(enc.code, blockOffsets, patches, useLong)
			if patchErr != nil {
				return patchErr
			}
		}

		return patchSwitchTables(enc.code, blockOffsets, tablePatches)
	}

	return nil
}

func eliminateFallthroughBranches(origBlocks []MachBlock) []MachBlock {
	blocks := make([]MachBlock, len(origBlocks))

	for blockIdx, blk := range origBlocks {
		insts := blk.Insts
		nextBlock := blockIdx + 1

		if len(insts) > 0 && nextBlock < len(origBlocks) {
			last := insts[len(insts)-1]
			if last.Op == MOpJmp && last.TargetBlock == nextBlock {
				insts = insts[:len(insts)-1]
			} else if len(insts) >= 2 && last.Op == MOpJmp {
				prev := insts[len(insts)-2]
				if prev.Op == MOpJcc && prev.TargetBlock == nextBlock {
					inverted := prev
					inverted.CC = invertCondCode(prev.CC)
					inverted.TargetBlock = last.TargetBlock
					trimmed := make([]MachInst, len(insts)-1)
					copy(trimmed, insts[:len(insts)-2])
					trimmed[len(trimmed)-1] = inverted
					insts = trimmed
				}
			}
		}

		blk.Insts = insts
		blocks[blockIdx] = blk
	}

	return blocks
}

func invertCondCode(cc CondCode) CondCode {
	return cc ^ 1
}

func countBranchInsts(blocks []MachBlock) int {
	count := 0

	for blockIdx := range blocks {
		for instIdx := range blocks[blockIdx].Insts {
			op := blocks[blockIdx].Insts[instIdx].Op
			if op == MOpJmp || op == MOpJcc {
				count++
			}
		}
	}

	return count
}

func (enc *encoder) encodeFuncPass(
	machFunc *MachFunc,
	blocks []MachBlock,
	useLong []bool,
) ([]int, []branchPatch, []switchTablePatch, error) {
	blockOffsets := make([]int, len(blocks))
	switchTargets := collectSwitchTargets(machFunc, len(blocks), enc.emitCET)

	var (
		patches      []branchPatch
		tablePatches []switchTablePatch
		branchCursor int
	)

	for blockIdx := range blocks {
		blockOffsets[blockIdx] = len(enc.code)

		if enc.emitCET && (blockIdx == 0 || switchTargets[blockIdx]) {
			enc.code = append(enc.code, endbr64B0, endbr64B1, endbr64B2, endbr64B3)
		}

		err := enc.encodeBlockInsts(
			machFunc,
			&blocks[blockIdx],
			useLong,
			&branchCursor,
			&patches,
			&tablePatches,
		)
		if err != nil {
			return nil, nil, nil, err
		}
	}

	return blockOffsets, patches, tablePatches, nil
}

func collectSwitchTargets(machFunc *MachFunc, numBlocks int, emitCET bool) []bool {
	switchTargets := make([]bool, numBlocks)
	if !emitCET {
		return switchTargets
	}

	for _, targets := range machFunc.SwitchTables {
		for _, tgt := range targets {
			if tgt >= 0 && tgt < len(switchTargets) {
				switchTargets[tgt] = true
			}
		}
	}

	return switchTargets
}

func (enc *encoder) encodeBlockInsts(
	machFunc *MachFunc,
	block *MachBlock,
	useLong []bool,
	branchCursor *int,
	patches *[]branchPatch,
	tablePatches *[]switchTablePatch,
) error {
	for instIdx := range block.Insts {
		inst := &block.Insts[instIdx]
		if inst.Op == MOpSwitchTable {
			tPatch, err := enc.encodeSwitchTable(machFunc, inst)
			if err != nil {
				return fmt.Errorf("%w in `%s`: %w", ErrEncode, machFunc.Name, err)
			}

			*tablePatches = append(*tablePatches, tPatch)

			continue
		}

		isLong := false
		curBranchIdx := *branchCursor

		if inst.Op == MOpJmp || inst.Op == MOpJcc {
			isLong = useLong[*branchCursor]
			*branchCursor++
		}

		patch, hasPatch, err := enc.encodeInst(inst, curBranchIdx, isLong)
		if err != nil {
			return fmt.Errorf("%w in `%s`: %w", ErrEncode, machFunc.Name, err)
		}

		if hasPatch {
			*patches = append(*patches, patch)
		}
	}

	return nil
}

func patchFuncBranches(
	code []byte,
	blockOffsets []int,
	patches []branchPatch,
	useLong []bool,
) (bool, error) {
	promoted := false

	for _, patch := range patches {
		if patch.targetBlock < 0 || patch.targetBlock >= len(blockOffsets) {
			return false, fmt.Errorf("%w: invalid branch target block %d", ErrEncode, patch.targetBlock)
		}

		targetOff := blockOffsets[patch.targetBlock]
		if patch.isShort {
			rel := targetOff - (patch.patchOffset + 1)
			if rel < math.MinInt8 || rel > math.MaxInt8 {
				useLong[patch.branchIdx] = true
				promoted = true

				continue
			}

			code[patch.patchOffset] = signedToByte(int64(rel))

			continue
		}

		rel := targetOff - (patch.patchOffset + rel32Bytes)
		binary.LittleEndian.PutUint32(code[patch.patchOffset:patch.patchOffset+rel32Bytes], signedToU32(int64(rel)))
	}

	return promoted, nil
}

func patchSwitchTables(code []byte, blockOffsets []int, tablePatches []switchTablePatch) error {
	for _, tPatch := range tablePatches {
		for idx, targetBlock := range tPatch.targets {
			if targetBlock < 0 || targetBlock >= len(blockOffsets) {
				return fmt.Errorf("%w: invalid switch target block %d", ErrEncode, targetBlock)
			}

			rel := blockOffsets[targetBlock] - tPatch.tableStart
			entryOff := tPatch.tableStart + idx*rel32Bytes
			binary.LittleEndian.PutUint32(code[entryOff:entryOff+rel32Bytes], signedToU32(int64(rel)))
		}
	}

	return nil
}

func (enc *encoder) encodeSwitchTable(machFunc *MachFunc, inst *MachInst) (switchTablePatch, error) {
	if inst.Imm < 0 || int(inst.Imm) >= len(machFunc.SwitchTables) {
		return switchTablePatch{tableStart: 0, targets: nil}, fmt.Errorf("%w: invalid switch table %d", ErrEncode, inst.Imm)
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return switchTablePatch{tableStart: 0, targets: nil}, err
	}

	targets := machFunc.SwitchTables[inst.Imm]

	// 1. mov r10, src (if src != r10)
	if src != ScratchRegB {
		enc.emitREX(true, src, ScratchRegB, false)
		enc.code = append(enc.code, opMovStore, modRM(modReg, byte(src), byte(ScratchRegB)))
	}

	// 2. lea r11, [rip + switchDispToTable] (7 bytes: 4C 8D 1D <disp32>)
	enc.emitREX(true, ScratchRegA, 0, false)
	enc.code = append(enc.code, opLea, modRM(modMem, byte(ScratchRegA), rmRBPOrR13))
	enc.emitU32(uint32(switchDispToTable))

	const (
		rexWRXB       byte = 0x4F
		rexWRB        byte = 0x4D
		rexB          byte = 0x41
		modRMSIBR10   byte = 0x14
		sibScale4R10  byte = 0x93
		modRMAddR11   byte = 0xD3
		modRMJmpR11   byte = 0xE3
	)

	// 3. movsxd r10, DWORD PTR [r11 + r10*4] (4 bytes: 4F 63 14 93)
	enc.code = append(enc.code, rexWRXB, opMovSXD, modRMSIBR10, sibScale4R10)

	// 4. add r11, r10 (3 bytes: 4D 01 D3)
	enc.code = append(enc.code, rexWRB, opAddRM, modRMAddR11)

	// 5. jmp r11 (3 bytes: 41 FF E3)
	enc.code = append(enc.code, rexB, opCallFF, modRMJmpR11)

	tableStart := len(enc.code)

	for range targets {
		enc.emitU32(0)
	}

	return switchTablePatch{tableStart: tableStart, targets: targets}, nil
}

func (enc *encoder) encodeInst(inst *MachInst, branchIdx int, useLong bool) (branchPatch, bool, error) {
	if patch, hasPatch, handled := enc.encodeControlInst(inst, branchIdx, useLong); handled {
		return patch, hasPatch, nil
	}

	if handled, err := enc.encodeDataMoveInst(inst); handled {
		return noBranchPatch(), false, err
	}

	if handled, err := enc.encodeAtomicInst(inst); handled {
		return noBranchPatch(), false, err
	}

	if handled, err := enc.encodeSecurityOrTLSInst(inst); handled {
		return noBranchPatch(), false, err
	}

	return noBranchPatch(), false, enc.encodeAluOrMiscInst(inst)
}

func (enc *encoder) encodeControlInst(inst *MachInst, branchIdx int, useLong bool) (branchPatch, bool, bool) {
	const (
		len1 uint8 = 1
		len2 uint8 = 2
		len3 uint8 = 3
	)

	type fixedInstBytes struct {
		n uint8
		b [3]byte
	}

	fixedBytes := [...]fixedInstBytes{
		MOpSyscall:  {n: len2, b: [3]byte{prefixTwoByte, op2Syscall, 0}},
		MOpMFence:   {n: len3, b: [3]byte{prefixTwoByte, 0xAE, 0xF0}},
		MOpRepMovsb: {n: len2, b: [3]byte{opRepPrefix, opMovsb, 0}},
		MOpRepStosb: {n: len2, b: [3]byte{opRepPrefix, opStosb, 0}},
		MOpRet:      {n: len1, b: [3]byte{opRet, 0, 0}},
		MOpUD2:      {n: len2, b: [3]byte{prefixTwoByte, op2UD2, 0}},
	}

	if int(inst.Op) < len(fixedBytes) && fixedBytes[inst.Op].n > 0 {
		entry := fixedBytes[inst.Op]
		enc.code = append(enc.code, entry.b[:entry.n]...)

		return noBranchPatch(), false, true
	}

	if inst.Op == MOpCallSym {
		enc.encodeCallSym(inst.Sym)

		return noBranchPatch(), false, true
	}

	if inst.Op == MOpTailCallSym {
		enc.encodeTailCallSym(inst.Sym)

		return noBranchPatch(), false, true
	}

	if inst.Op == MOpCwdCdqCqo {
		enc.encodeCwdCdqCqo(inst.Size)

		return noBranchPatch(), false, true
	}

	if inst.Op == MOpJmp || inst.Op == MOpJcc {
		return enc.encodeBranch(inst, branchIdx, useLong), true, true
	}

	return noBranchPatch(), false, false
}

func (enc *encoder) encodeTailCallSym(sym string) {
	enc.code = append(enc.code, opJmpRel32)
	relocOff := uint64(len(enc.code))
	enc.emitU32(0)
	enc.relocs = append(enc.relocs, TextReloc{
		Offset: relocOff,
		Symbol: sym,
		Kind:   RelocPLT32,
		Addend: pcRelAddend,
	})
}

func (enc *encoder) encodeCwdCdqCqo(size OpSize) {
	switch size {
	case Size16:
		enc.code = append(enc.code, prefixOpSize16, opCdq)
	case Size32:
		enc.code = append(enc.code, opCdq)
	case Size8, Size64, Size128:
		enc.code = append(enc.code, prefixREXBase|rexBitW, opCdq)
	default:
		enc.code = append(enc.code, prefixREXBase|rexBitW, opCdq)
	}
}

func (enc *encoder) encodeBranch(inst *MachInst, branchIdx int, useLong bool) branchPatch {
	if !useLong {
		if inst.Op == MOpJmp {
			enc.code = append(enc.code, opJmpRel8)
		} else {
			enc.code = append(enc.code, opJccRel8Base|byte(inst.CC))
		}

		patchOff := len(enc.code)
		enc.code = append(enc.code, 0)

		return branchPatch{branchIdx: branchIdx, patchOffset: patchOff, targetBlock: inst.TargetBlock, isShort: true}
	}

	if inst.Op == MOpJmp {
		enc.code = append(enc.code, opJmpRel32)
	} else {
		enc.code = append(enc.code, prefixTwoByte, op2JccBase|byte(inst.CC))
	}

	patchOff := len(enc.code)
	enc.emitU32(0)

	return branchPatch{branchIdx: branchIdx, patchOffset: patchOff, targetBlock: inst.TargetBlock, isShort: false}
}

func (enc *encoder) encodeDataMoveInst(inst *MachInst) (bool, error) {
	handlers := [...]func(*encoder, *MachInst) error{
		MOpMovRR:         (*encoder).encodeMovRR,
		MOpMovRI:         (*encoder).encodeMovRI,
		MOpMovLoad:       (*encoder).encodeMovLoad,
		MOpMovStore:      (*encoder).encodeMovStore,
		MOpLeaRip:        (*encoder).encodeLeaRip,
		MOpLeaMem:        (*encoder).encodeLeaMem,
		MOpMovZX:         (*encoder).encodeMovZX,
		MOpMovSX:         (*encoder).encodeMovSX,
		MOpMovGPRToXMM:   (*encoder).encodeMovGPRToXMM,
		MOpMovXMMToGPR:   (*encoder).encodeMovXMMToGPR,
		MOpMovXMMFromGPR: (*encoder).encodeMovXMMFromGPR,
		MOpMovGPRFromXMM: (*encoder).encodeMovGPRFromXMM,
		MOpMovXMMRR:      (*encoder).encodeMovXMMRR,
		MOpMovXMMLoad:    (*encoder).encodeMovXMMLoad,
		MOpMovXMMStore:   (*encoder).encodeMovXMMStore,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return true, handlers[inst.Op](enc, inst)
	}

	return false, nil
}

func (enc *encoder) encodeMovZX(inst *MachInst) error {
	return enc.encodeExtend(inst, false)
}

func (enc *encoder) encodeMovSX(inst *MachInst) error {
	return enc.encodeExtend(inst, true)
}

func (enc *encoder) encodeMovGPRToXMM(inst *MachInst) error {
	return enc.encodeMovGPRXMM(inst, true)
}

func (enc *encoder) encodeMovXMMToGPR(inst *MachInst) error {
	return enc.encodeMovGPRXMM(inst, false)
}

func (enc *encoder) encodeMovXMMFromGPR(inst *MachInst) error {
	dst, err := requireXMM(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requirePhys(inst.Src)
	if err != nil {
		return err
	}

	enc.emitMovXMMFromGPR(dst, src, inst.Size == Size64)

	return nil
}

func (enc *encoder) encodeMovGPRFromXMM(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	src, err := requireXMM(inst.Src)
	if err != nil {
		return err
	}

	enc.emitMovGPRFromXMM(dst, src, inst.Size == Size64)

	return nil
}

func (enc *encoder) encodeUnaryOrShiftInst(inst *MachInst) (bool, error) {
	if inst.Op == MOpNotR {
		return true, enc.encodeUnaryExt(inst.Dst, inst.Size, unaryExtNot)
	}

	type extEntry struct {
		ext   byte
		valid bool
	}

	unarySrcExt := [...]extEntry{
		MOpMulR:   {ext: unaryExtMul, valid: true},
		MOpIMul1R: {ext: unaryExtIMul, valid: true},
		MOpDivR:   {ext: unaryExtDiv, valid: true},
		MOpIDivR:  {ext: unaryExtIDiv, valid: true},
	}

	if int(inst.Op) < len(unarySrcExt) && unarySrcExt[inst.Op].valid {
		return true, enc.encodeUnaryExt(inst.Src, inst.Size, unarySrcExt[inst.Op].ext)
	}

	shiftExt := [...]extEntry{
		MOpShlCL: {ext: shiftExtShl, valid: true},
		MOpShrCL: {ext: shiftExtShr, valid: true},
		MOpSarCL: {ext: shiftExtSar, valid: true},
	}

	if int(inst.Op) < len(shiftExt) && shiftExt[inst.Op].valid {
		return true, enc.encodeShiftCL(inst.Dst, inst.Size, shiftExt[inst.Op].ext)
	}

	shiftImmExt := [...]extEntry{
		MOpShlRI: {ext: shiftExtShl, valid: true},
		MOpShrRI: {ext: shiftExtShr, valid: true},
		MOpSarRI: {ext: shiftExtSar, valid: true},
	}

	if int(inst.Op) < len(shiftImmExt) && shiftImmExt[inst.Op].valid {
		return true, enc.encodeShiftImm(inst.Dst, inst.Size, shiftImmExt[inst.Op].ext, inst.Imm)
	}

	return false, nil
}

func (enc *encoder) encodeShiftImm(dstReg Reg, size OpSize, ext byte, imm int64) error {
	dst, err := requirePhys(dstReg)
	if err != nil {
		return err
	}

	if imm < 0 || imm > math.MaxUint8 {
		return fmt.Errorf("%w: shift immediate %d out of range [0..255]", ErrEncode, imm)
	}

	if size == Size8 {
		enc.emitREX(false, 0, dst, true)
		enc.code = append(enc.code, opShiftImm8, modRM(modReg, ext, byte(dst)), byte(imm))

		return nil
	}

	if size == Size16 {
		enc.code = append(enc.code, prefixOpSize16)
	}

	enc.emitREX(size == Size64, 0, dst, false)
	enc.code = append(enc.code, opShiftImm, modRM(modReg, ext, byte(dst)), byte(imm))

	return nil
}

func (enc *encoder) encodeAluOrMiscInst(inst *MachInst) error {
	if handled, err := enc.encodeUnaryOrShiftInst(inst); handled {
		return err
	}

	handlers := [...]func(*encoder, *MachInst) error{
		MOpAddRR:        (*encoder).encodeAluRR,
		MOpSubRR:        (*encoder).encodeAluRR,
		MOpAndRR:        (*encoder).encodeAluRR,
		MOpOrRR:         (*encoder).encodeAluRR,
		MOpXorRR:        (*encoder).encodeAluRR,
		MOpCmpRR:        (*encoder).encodeAluRR,
		MOpTestRR:       (*encoder).encodeAluRR,
		MOpIMulRR:       (*encoder).encodeIMulRR,
		MOpAddRI:        (*encoder).encodeAluRI,
		MOpSubRI:        (*encoder).encodeAluRI,
		MOpAndRI:        (*encoder).encodeAluRI,
		MOpOrRI:         (*encoder).encodeAluRI,
		MOpXorRI:        (*encoder).encodeAluRI,
		MOpCmpRI:        (*encoder).encodeAluRI,
		MOpSetCC:        (*encoder).encodeSetCC,
		MOpFloatBin:     (*encoder).encodeFloatBin,
		MOpSSEBin:       (*encoder).encodeSSEBin,
		MOpFloatCmp:     (*encoder).encodeFloatCmp,
		MOpSSECmp:       (*encoder).encodeSSECmp,
		MOpSqrtF:        (*encoder).encodeSqrtF,
		MOpLZCnt:        (*encoder).encodeLZCnt,
		MOpTZCnt:        (*encoder).encodeTZCnt,
		MOpPopCnt:       (*encoder).encodePopCnt,
		MOpBSwap:        (*encoder).encodeBSwap,
		MOpFloatSetCC:   (*encoder).encodeFloatSetCC,
		MOpFloatConv:    (*encoder).encodeFloatConv,
		MOpVSplatI32:    (*encoder).encodeVSplatI32,
		MOpVSplatF64:    (*encoder).encodeVSplatF64,
		MOpVExtractLane: (*encoder).encodeVExtractLane,
		MOpCallReg:      (*encoder).encodeCallReg,
		MOpPush:         (*encoder).encodePushPop,
		MOpPop:          (*encoder).encodePushPop,
		MOpParallelCopy: (*encoder).encodeUnresolvedParallelCopy,
		MOpStackProbe:   (*encoder).encodeStackProbe,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](enc, inst)
	}

	return fmt.Errorf("%w: unexpected MachOp %d", ErrEncode, inst.Op)
}

func (enc *encoder) encodeLZCnt(inst *MachInst) error {
	return enc.encodeBitCount(inst, op2LZCnt)
}

func (enc *encoder) encodeTZCnt(inst *MachInst) error {
	return enc.encodeBitCount(inst, op2TZCnt)
}

func (enc *encoder) encodePopCnt(inst *MachInst) error {
	return enc.encodeBitCount(inst, op2PopCnt)
}

func (enc *encoder) encodeBitCount(inst *MachInst, op2 byte) error {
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

	enc.code = append(enc.code, opRepPrefix)
	enc.emitREX(inst.Size == Size64, dst, src, false)
	enc.code = append(enc.code, prefixTwoByte, op2, modRM(modReg, byte(dst), byte(src)))

	return nil
}

func (enc *encoder) encodeBSwap(inst *MachInst) error {
	dst, err := requirePhys(inst.Dst)
	if err != nil {
		return err
	}

	if inst.Size == Size16 {
		// Intel SDM leaves 16-bit BSWAP undefined; emit canonical `rol r16, 8`.
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREX(false, 0, dst, false)
		enc.code = append(enc.code, opShiftImm, modRM(modReg, shiftExtRol, byte(dst)), bswap16RotBits)

		return nil
	}

	enc.emitREX(inst.Size == Size64, 0, dst, false)
	enc.code = append(enc.code, prefixTwoByte, op2BSwapBase|(byte(dst)&rmMask))

	return nil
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

	index, hasIndex, err := requireOptionalIndex(inst)
	if err != nil {
		return err
	}

	switch inst.Size {
	case Size8:
		enc.emitREXWithIndex(false, dst, index, hasIndex, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2MovZX8)
	case Size16:
		enc.emitREXWithIndex(false, dst, index, hasIndex, base, false)
		enc.code = append(enc.code, prefixTwoByte, op2MovZX16)
	case Size32:
		enc.emitREXWithIndex(false, dst, index, hasIndex, base, false)
		enc.code = append(enc.code, opMovLoad)
	case Size64, Size128:
		enc.emitREXWithIndex(true, dst, index, hasIndex, base, false)
		enc.code = append(enc.code, opMovLoad)
	}

	return enc.emitMemOperandSIB(dst, base, index, inst.Scale, inst.Disp)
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

	index, hasIndex, err := requireOptionalIndex(inst)
	if err != nil {
		return err
	}

	switch inst.Size {
	case Size8:
		enc.emitREXWithIndex(false, src, index, hasIndex, base, true)
		enc.code = append(enc.code, opMovStore8)
	case Size16:
		enc.code = append(enc.code, prefixOpSize16)
		enc.emitREXWithIndex(false, src, index, hasIndex, base, false)
		enc.code = append(enc.code, opMovStore)
	case Size32:
		enc.emitREXWithIndex(false, src, index, hasIndex, base, false)
		enc.code = append(enc.code, opMovStore)
	case Size64, Size128:
		enc.emitREXWithIndex(true, src, index, hasIndex, base, false)
		enc.code = append(enc.code, opMovStore)
	}

	return enc.emitMemOperandSIB(src, base, index, inst.Scale, inst.Disp)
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

	index, hasIndex, err := requireOptionalIndex(inst)
	if err != nil {
		return err
	}

	enc.emitREXWithIndex(true, dst, index, hasIndex, base, false)
	enc.code = append(enc.code, opLea)

	return enc.emitMemOperandSIB(dst, base, index, inst.Scale, inst.Disp)
}

func requireOptionalIndex(inst *MachInst) (PhysReg, bool, error) {
	if inst.Scale == 0 {
		return 0, false, nil
	}

	idx, err := requirePhys(inst.Index)
	if err != nil {
		return 0, false, err
	}

	if idx == RSP {
		return 0, false, fmt.Errorf("%w: RSP cannot be encoded as SIB index register", ErrEncode)
	}

	return idx, true, nil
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
		valid  bool
	}

	table := [...]opPair{
		MOpAddRR:  {byteOp: opAddRM8, wideOp: opAddRM, valid: true},
		MOpSubRR:  {byteOp: opSubRM8, wideOp: opSubRM, valid: true},
		MOpAndRR:  {byteOp: opAndRM8, wideOp: opAndRM, valid: true},
		MOpOrRR:   {byteOp: opOrRM8, wideOp: opOrRM, valid: true},
		MOpXorRR:  {byteOp: opXorRM8, wideOp: opXorRM, valid: true},
		MOpCmpRR:  {byteOp: opCmpRM8, wideOp: opCmpRM, valid: true},
		MOpTestRR: {byteOp: opTestRM8, wideOp: opTestRM, valid: true},
	}

	if int(machOp) >= len(table) || !table[machOp].valid {
		return 0
	}

	pair := table[machOp]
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

	ext := aluRIExtFor(inst.Op)

	if inst.Size == Size8 {
		return enc.encodeAluRI8(dst, ext, inst.Imm)
	}

	err = validateAluRIImm(inst.Size, inst.Imm)
	if err != nil {
		return err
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

	if inst.Size == Size16 {
		enc.emitU16(uint16(inst.Imm & math.MaxUint16))

		return nil
	}

	enc.emitU32(signedToU32(inst.Imm))

	return nil
}

func aluRIExtFor(machOp MachOp) byte {
	if machOp == MOpSubRI {
		return aluExtSub
	}

	if machOp == MOpAndRI {
		return aluExtAnd
	}

	if machOp == MOpOrRI {
		return aluExtOr
	}

	if machOp == MOpXorRI {
		return aluExtXor
	}

	if machOp == MOpCmpRI {
		return aluExtCmp
	}

	return aluExtAdd
}

func (enc *encoder) encodeAluRI8(dst PhysReg, ext byte, imm int64) error {
	if imm < math.MinInt8 || imm > math.MaxUint8 {
		return fmt.Errorf("%w: 8-bit immediate %d out of range", ErrEncode, imm)
	}

	enc.emitREX(false, 0, dst, true)
	enc.code = append(enc.code, opALUImm8Ext8, modRM(modReg, ext, byte(dst)), signedToByte(imm))

	return nil
}

func validateAluRIImm(size OpSize, imm int64) error {
	if size == Size16 && (imm < math.MinInt16 || imm > math.MaxUint16) {
		return fmt.Errorf("%w: 16-bit immediate %d out of range", ErrEncode, imm)
	}

	if size == Size64 && (imm < math.MinInt32 || imm > math.MaxInt32) {
		return fmt.Errorf("%w: 64-bit ALU immediate %d overflows signed int32", ErrEncode, imm)
	}

	if size == Size32 && (imm < math.MinInt32 || imm > math.MaxUint32) {
		return fmt.Errorf("%w: 32-bit ALU immediate %d out of range", ErrEncode, imm)
	}

	return nil
}

func (enc *encoder) emitU16(val uint16) {
	const shiftByte = 8

	enc.code = append(enc.code, byte(val&byteMask), byte((val>>shiftByte)&byteMask))
}

func (enc *encoder) encodeStackProbe(inst *MachInst) error {
	if inst.Imm <= 0 || inst.Imm > math.MaxInt32 {
		return fmt.Errorf("%w: invalid stack probe size %d", ErrEncode, inst.Imm)
	}

	const (
		ccJBE         byte = 0x6
		opSubR64R64   byte = 0x29
		probePageSize      = uint32(stackProbePage)
	)

	// mov r11d, frameSize (zero-extends to r11)
	enc.emitMovImm32(ScratchRegA, uint32(inst.Imm))

	loopStart := len(enc.code)

	// cmp r11, 4096
	enc.emitREX(true, 0, ScratchRegA, false)
	enc.code = append(enc.code, opALUImm32, modRM(modReg, aluExtCmp, byte(ScratchRegA)))
	enc.emitU32(probePageSize)

	// jbe .rem
	jbeOff := enc.emitShortJccPlaceholder(ccJBE)

	// sub rsp, 4096
	enc.emitREX(true, 0, RSP, false)
	enc.code = append(enc.code, opALUImm32, modRM(modReg, aluExtSub, byte(RSP)))
	enc.emitU32(probePageSize)

	// mov [rsp], rbp (probe page without clobbering any register or flags)
	enc.emitREX(true, RBP, RSP, false)
	enc.code = append(enc.code, opMovRR, modRM(modMem, byte(RBP), byte(RSP)), sibNoIndex)

	// sub r11, 4096
	enc.emitREX(true, 0, ScratchRegA, false)
	enc.code = append(enc.code, opALUImm32, modRM(modReg, aluExtSub, byte(ScratchRegA)))
	enc.emitU32(probePageSize)

	// jmp .loop (backward short jump)
	jmpBackOff := enc.emitShortJmpPlaceholder()
	backDelta := loopStart - (jmpBackOff + 1)
	enc.code[jmpBackOff] = byte(backDelta & byteMask)

	// .rem: sub rsp, r11; mov [rsp], rbp
	enc.patchShortBranch(jbeOff)
	enc.emitREX(true, ScratchRegA, RSP, false)
	enc.code = append(enc.code, opSubR64R64, modRM(modReg, byte(ScratchRegA), byte(RSP)))
	enc.emitREX(true, RBP, RSP, false)
	enc.code = append(enc.code, opMovRR, modRM(modMem, byte(RBP), byte(RSP)), sibNoIndex)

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
	case Size64, Size128:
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
	const maxXMMRegIndex = 15

	if inst.Imm < 0 || inst.Imm > maxXMMRegIndex {
		return fmt.Errorf("%w: XMM register index %d out of range [0..15]", ErrEncode, inst.Imm)
	}

	is64 := inst.Size == Size64
	xmm := byte(inst.Imm)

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
	enc.emitREXWithIndex(wide, reg, 0, false, rmReg, isByteReg)
}

func (enc *encoder) emitREXWithIndex(wide bool, reg, index PhysReg, hasIndex bool, rmReg PhysReg, isByteReg bool) {
	var rex byte
	if wide {
		rex |= rexBitW
	}

	if byte(reg) >= extRegSplit {
		rex |= rexBitR
	}

	if hasIndex && byte(index) >= extRegSplit {
		rex |= rexBitX
	}

	if byte(rmReg) >= extRegSplit {
		rex |= rexBitB
	}

	needByteREX := isByteReg && (byte(reg) >= rex8Split || byte(rmReg) >= rex8Split)
	if rex != 0 || needByteREX {
		enc.code = append(enc.code, prefixREXBase|rex)
	}
}

func sibScaleBits(scale uint8) (byte, error) {
	const (
		scale1 uint8 = 1
		scale2 uint8 = 2
		scale4 uint8 = 4
		scale8 uint8 = 8
		enc2   byte  = 1
		enc4   byte  = 2
		enc8   byte  = 3
	)

	switch scale {
	case scale1:
		return 0, nil
	case scale2:
		return enc2, nil
	case scale4:
		return enc4, nil
	case scale8:
		return enc8, nil
	default:
		return 0, fmt.Errorf("%w: invalid SIB scale %d", ErrEncode, scale)
	}
}

func (enc *encoder) emitMemOperandSIB(reg, base, index PhysReg, scale uint8, disp int32) error {
	if scale == 0 {
		enc.emitMemOperand(reg, base, disp)

		return nil
	}

	sBits, err := sibScaleBits(scale)
	if err != nil {
		return err
	}

	baseLow := byte(base) & rmMask
	sib := (sBits << sibScaleShift) | ((byte(index) & rmMask) << regShift) | baseLow

	switch {
	case disp == 0 && baseLow != rmRBPOrR13:
		enc.code = append(enc.code, modRM(modMem, byte(reg), rmRSPOrR12), sib)
	case disp >= math.MinInt8 && disp <= math.MaxInt8:
		enc.code = append(enc.code, modRM(modDisp8, byte(reg), rmRSPOrR12), sib, signedToByte(int64(disp)))
	default:
		enc.code = append(enc.code, modRM(modDisp32, byte(reg), rmRSPOrR12), sib)
		enc.emitU32(signedToU32(int64(disp)))
	}

	return nil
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
