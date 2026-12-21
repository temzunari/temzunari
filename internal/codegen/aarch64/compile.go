// Package aarch64 implements a zero-dependency Pure Go ARMv8-A (AArch64) backend
// targeting `aarch64-linux`, `aarch64-freestanding`, and `aarch64-macos`.
package aarch64

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/obj/macho"
)

const (
	emAArch64     uint16 = 183
	elfTypeExec   uint16 = 2
	elfHeaderSize        = 64
	elfPhdrSize          = 56
	elfClass64    byte   = 2
	elfData2LSB   byte   = 1
	elfVersionCur byte   = 1
	elfPtLoad     uint32 = 1
	elfPtGNUStack uint32 = 0x6474e551
	elfPfX        uint32 = 1
	elfPfW        uint32 = 2
	elfPfR        uint32 = 4
	baseVAddr     uint64 = 0x400000
	pageSize      uint64 = 0x1000
	elfTextAlign  uint64 = 16
	elfRoAlign    uint64 = 8
	elfStackAlign uint64 = 16

	linuxAArch64SysExitGroup uint16 = 94
	aarch64SyscallReg        uint32 = 8
	aarch64InstBytes         int64  = 4
	aarch64MaxParamRegs             = 8
	aarch64FirstScratchReg   uint32 = 9
	aarch64LastScratchReg    uint32 = 15

	aarch64OpBL       uint32 = 0x94000000
	aarch64BLImmMask  int64  = 0x03FFFFFF
	aarch64OpSvc0     uint32 = 0xD4000001
	aarch64OpStpFrame uint32 = 0xA9BF7BFD // stp x29, x30, [sp, #-16]!
	aarch64OpMovFrame uint32 = 0x910003FD // mov x29, sp
	aarch64OpLdpFrame uint32 = 0xA8C17BFD // ldp x29, x30, [sp], #16
	aarch64OpRet      uint32 = 0xD65F03C0 // ret
	aarch64OpAddReg   uint32 = 0x8B000000 // add xd, xn, xm
	aarch64OpSubReg   uint32 = 0xCB000000 // sub xd, xn, xm
	aarch64OpOrrReg   uint32 = 0xAA0003E0 // orr xd, xzr, xm (mov xd, xm)
	aarch64OpMovZ     uint32 = 0xD2800000 // movz xd, #imm16
	aarch64OpMovK     uint32 = 0xF2800000 // movk xd, #imm16, lsl #(hw*16)
	aarch64RmShift    uint32 = 16
	aarch64RnShift    uint32 = 5
	aarch64Imm16Shift uint32 = 5
	aarch64HwShift    uint32 = 21
	aarch64RegMask    uint32 = 31
	aarch64Imm16Mask  uint64 = 0xffff
	aarch64ImmChunks   uint32 = 4
	aarch64ChunkBits   uint32 = 16
	aarch64BLSignShift uint   = 25
)

// ErrNilModule indicates Compile received a nil IR module.
var ErrNilModule = errors.New("aarch64: nil IR module")

// ErrUnsupportedIR indicates the AArch64 backend encountered an IR construct it cannot lower safely.
var ErrUnsupportedIR = errors.New("aarch64: unsupported IR construct")

type aarch64CallPatch struct {
	offset int
	callee ir.FuncID
}

// CompiledCode holds encoded AArch64 machine instructions and read-only data.
type CompiledCode struct {
	Text        []byte
	Rodata      []byte
	EntryOffset uint64
	Symbols     []macho.Symbol
}

// Compile lowers an SSA ir.Module into native AArch64 (ARMv8-A 64-bit) machine code.
func Compile(mod *ir.Module, freestanding bool) (*CompiledCode, error) {
	if mod == nil {
		return nil, ErrNilModule
	}

	var (
		code        []byte
		syms        []macho.Symbol
		callPatches []aarch64CallPatch
		funcOffsets = make(map[ir.FuncID]uint64)
	)

	startBLOff := -1

	if !freestanding {
		startBLOff = len(code)
		code, syms = emitLinuxStartStub(code, syms, mod.EntryReturnKind)
	}

	for _, irFunc := range mod.Funcs {
		if irFunc == nil || irFunc.IsExtern {
			continue
		}

		off := uint64(len(code))
		funcOffsets[irFunc.ID] = off
		syms = append(syms, macho.Symbol{Name: irFunc.LinkName, Section: 1, Offset: off, Global: true})

		fnCode, fnPatches, err := encodeSimpleAArch64Func(irFunc, len(code))
		if err != nil {
			return nil, err
		}

		code = append(code, fnCode...)
		callPatches = append(callPatches, fnPatches...)
	}

	err := patchAArch64Calls(code, callPatches, funcOffsets)
	if err != nil {
		return nil, err
	}

	entryOff, err := patchEntryAndOffset(code, startBLOff, funcOffsets, mod.EntryFunc)
	if err != nil {
		return nil, err
	}

	rodata := collectRodata(mod.ReadOnlyData)

	return &CompiledCode{
		Text:        code,
		Rodata:      rodata,
		EntryOffset: entryOff,
		Symbols:     syms,
	}, nil
}

func emitLinuxStartStub(
	code []byte,
	syms []macho.Symbol,
	retKind ir.EntryReturnKind,
) ([]byte, []macho.Symbol) {
	// Emit `_start` for Linux AArch64 hosted targets:
	//   bl <entry_main>  (patched after lowering functions)
	//   mov x8, #94      (SYS_exit_group)
	//   svc #0
	syms = append(syms, macho.Symbol{Name: "_start", Section: 1, Offset: 0, Global: true})
	code = appendU32(code, aarch64OpBL)
	code = appendU32(code, encMovZ(aarch64SyscallReg, linuxAArch64SysExitGroup))

	if retKind == ir.EntryRetVoid {
		code = appendU32(code, encMovZ(0, 0)) // mov x0, #0
	}

	code = appendU32(code, aarch64OpSvc0)

	return code, syms
}

func patchAArch64Calls(
	code []byte,
	patches []aarch64CallPatch,
	funcOffsets map[ir.FuncID]uint64,
) error {
	for _, patch := range patches {
		targetOff, ok := funcOffsets[patch.callee]
		if !ok {
			return fmt.Errorf("%w: unresolved call target fn%d", ErrUnsupportedIR, patch.callee)
		}

		err := patchBLInstruction(code, patch.offset, targetOff)
		if err != nil {
			return err
		}
	}

	return nil
}

func patchBLInstruction(code []byte, blOff int, targetOff uint64) error {
	if blOff < 0 || blOff+4 > len(code) {
		return fmt.Errorf("%w: invalid bl patch offset %d", ErrUnsupportedIR, blOff)
	}

	deltaBytes := signedOffsetDiff(targetOff, uint64(blOff))
	deltaWords := deltaBytes / aarch64InstBytes

	const (
		minBLImm26 = -(1 << aarch64BLSignShift)
		maxBLImm26 = (1 << aarch64BLSignShift) - 1
	)

	if deltaWords < minBLImm26 || deltaWords > maxBLImm26 {
		return fmt.Errorf("%w: bl displacement out of range (%d words)", ErrUnsupportedIR, deltaWords)
	}

	imm26 := deltaWords & aarch64BLImmMask
	blInst := aarch64OpBL | uint32(imm26)
	binary.LittleEndian.PutUint32(code[blOff:blOff+4], blInst)

	return nil
}

func patchEntryAndOffset(
	code []byte,
	startBLOff int,
	funcOffsets map[ir.FuncID]uint64,
	entryFunc ir.FuncID,
) (uint64, error) {
	mainOff, hasMain := funcOffsets[entryFunc]
	if !hasMain {
		return 0, nil
	}

	if startBLOff < 0 {
		return mainOff, nil
	}

	err := patchBLInstruction(code, startBLOff, mainOff)
	if err != nil {
		return 0, err
	}

	return 0, nil
}

func signedOffsetDiff(target, origin uint64) int64 {
	if target >= origin {
		diff := target - origin
		if diff <= math.MaxInt64 {
			return int64(diff)
		}

		return math.MaxInt64
	}

	diff := origin - target
	if diff <= math.MaxInt64 {
		return -int64(diff)
	}

	return math.MinInt64
}

func collectRodata(blobs []ir.DataObject) []byte {
	var rodata []byte
	for _, obj := range blobs {
		rodata = append(rodata, obj.Bytes...)
	}

	return rodata
}

// WriteStaticELF serializes compiled AArch64 code into a static ELF64 `EM_AARCH64` executable.
func WriteStaticELF(compiled *CompiledCode) []byte {
	const phdrCount = 2 // PT_LOAD (text+rodata), PT_GNU_STACK

	hdrSize := uint64(elfHeaderSize + phdrCount*elfPhdrSize)
	textOff := alignU64(hdrSize, elfTextAlign)
	roOff := alignU64(textOff+uint64(len(compiled.Text)), elfRoAlign)
	totalSize := roOff + uint64(len(compiled.Rodata))

	out := make([]byte, totalSize)
	copy(out[0:4], []byte{0x7f, 'E', 'L', 'F'})
	out[4] = elfClass64
	out[5] = elfData2LSB
	out[6] = elfVersionCur
	binary.LittleEndian.PutUint16(out[16:18], elfTypeExec)
	binary.LittleEndian.PutUint16(out[18:20], emAArch64)
	binary.LittleEndian.PutUint32(out[20:24], uint32(elfVersionCur))
	binary.LittleEndian.PutUint64(out[24:32], baseVAddr+textOff+compiled.EntryOffset)
	binary.LittleEndian.PutUint64(out[32:40], elfHeaderSize)
	binary.LittleEndian.PutUint16(out[52:54], elfHeaderSize)
	binary.LittleEndian.PutUint16(out[54:56], elfPhdrSize)
	binary.LittleEndian.PutUint16(out[56:58], phdrCount)

	// PT_LOAD (R|X)
	loadPhdr := out[elfHeaderSize : elfHeaderSize+elfPhdrSize]
	binary.LittleEndian.PutUint32(loadPhdr[0:4], elfPtLoad)
	binary.LittleEndian.PutUint32(loadPhdr[4:8], elfPfR|elfPfX)
	binary.LittleEndian.PutUint64(loadPhdr[8:16], 0)
	binary.LittleEndian.PutUint64(loadPhdr[16:24], baseVAddr)
	binary.LittleEndian.PutUint64(loadPhdr[24:32], baseVAddr)
	binary.LittleEndian.PutUint64(loadPhdr[32:40], totalSize)
	binary.LittleEndian.PutUint64(loadPhdr[40:48], totalSize)
	binary.LittleEndian.PutUint64(loadPhdr[48:56], pageSize)

	// PT_GNU_STACK (R|W, NX)
	stackPhdr := out[elfHeaderSize+elfPhdrSize : elfHeaderSize+2*elfPhdrSize]
	binary.LittleEndian.PutUint32(stackPhdr[0:4], elfPtGNUStack)
	binary.LittleEndian.PutUint32(stackPhdr[4:8], elfPfR|elfPfW)
	binary.LittleEndian.PutUint64(stackPhdr[48:56], elfStackAlign)

	copy(out[textOff:], compiled.Text)
	copy(out[roOff:], compiled.Rodata)

	return out
}

// WriteMachO serializes compiled AArch64 code into a 64-bit Mach-O relocatable object.
func WriteMachO(compiled *CompiledCode) []byte {
	return macho.WriteObject(macho.Object{
		Text:    compiled.Text,
		Rodata:  compiled.Rodata,
		Symbols: compiled.Symbols,
	})
}

type aarch64RegAlloc struct {
	valReg  map[ir.ValueID]uint32
	nextReg uint32
}

func newAArch64RegAlloc(paramCount int) (*aarch64RegAlloc, error) {
	if paramCount > aarch64MaxParamRegs {
		return nil, fmt.Errorf("%w: %d parameters exceed %d register limit",
			ErrUnsupportedIR, paramCount, aarch64MaxParamRegs)
	}

	valReg := make(map[ir.ValueID]uint32, paramCount)
	for pIdx := range paramCount {
		valReg[ir.ValueID(pIdx)] = uint32(pIdx)
	}

	return &aarch64RegAlloc{
		valReg:  valReg,
		nextReg: aarch64FirstScratchReg,
	}, nil
}

func (alloc *aarch64RegAlloc) assign(valID ir.ValueID) (uint32, error) {
	if alloc.nextReg > aarch64LastScratchReg {
		return 0, fmt.Errorf("%w: scratch register limit exceeded for v%d", ErrUnsupportedIR, valID)
	}

	reg := alloc.nextReg
	alloc.nextReg++
	alloc.valReg[valID] = reg

	return reg, nil
}

func (alloc *aarch64RegAlloc) lookup(valID ir.ValueID) (uint32, error) {
	reg, ok := alloc.valReg[valID]
	if !ok {
		return 0, fmt.Errorf("%w: value v%d is unavailable in register (live across call or undefined)",
			ErrUnsupportedIR, valID)
	}

	return reg, nil
}

func encodeSimpleAArch64Func(irFunc *ir.Func, baseOff int) ([]byte, []aarch64CallPatch, error) {
	err := validateAArch64FuncTypes(irFunc)
	if err != nil {
		return nil, nil, err
	}

	var (
		code    []byte
		patches []aarch64CallPatch
	)

	// Standard AAPCS64 frame prologue: stp x29, x30, [sp, #-16]!; mov x29, sp.
	code = appendU32(code, aarch64OpStpFrame)
	code = appendU32(code, aarch64OpMovFrame)

	if len(irFunc.Blocks) > 0 {
		alloc, err := newAArch64RegAlloc(len(irFunc.ParamTypes))
		if err != nil {
			return nil, nil, fmt.Errorf("encode %s: %w", irFunc.LinkName, err)
		}

		code, patches, err = encodeAArch64Blocks(code, irFunc, baseOff, alloc)
		if err != nil {
			return nil, nil, fmt.Errorf("encode %s: %w", irFunc.LinkName, err)
		}
	}

	// Epilogue: ldp x29, x30, [sp], #16; ret.
	code = appendU32(code, aarch64OpLdpFrame)
	code = appendU32(code, aarch64OpRet)

	return code, patches, nil
}

func validateAArch64FuncTypes(irFunc *ir.Func) error {
	if len(irFunc.ReturnTypes) > 1 {
		return fmt.Errorf("%w: multi-value returns (%d) in %s",
			ErrUnsupportedIR, len(irFunc.ReturnTypes), irFunc.LinkName)
	}

	for _, typ := range irFunc.ParamTypes {
		if !isSupportedAArch64Type(typ) {
			return fmt.Errorf("%w: unsupported parameter type %v in %s", ErrUnsupportedIR, typ, irFunc.LinkName)
		}
	}

	for _, typ := range irFunc.ReturnTypes {
		if !isSupportedAArch64Type(typ) {
			return fmt.Errorf("%w: unsupported return type %v in %s", ErrUnsupportedIR, typ, irFunc.LinkName)
		}
	}

	return nil
}

func isSupportedAArch64Type(typ ir.Type) bool {
	return typ == ir.TypeVoid || typ == ir.TypeI8 || typ == ir.TypeI16 ||
		typ == ir.TypeI32 || typ == ir.TypeI64 || typ == ir.TypePtr
}

func encodeAArch64Blocks(
	code []byte,
	irFunc *ir.Func,
	baseOff int,
	alloc *aarch64RegAlloc,
) ([]byte, []aarch64CallPatch, error) {
	var patches []aarch64CallPatch

	visited := make([]bool, len(irFunc.Blocks))
	visitedCount := 0
	cur := irFunc.EntryBlock

	for {
		if int(cur) >= len(irFunc.Blocks) || visited[cur] {
			return nil, nil, fmt.Errorf("%w: non-linear control flow at bb%d", ErrUnsupportedIR, cur)
		}

		visited[cur] = true
		visitedCount++
		blk := &irFunc.Blocks[cur]

		for _, instID := range blk.Insts {
			var err error

			code, patches, err = encodeAArch64Inst(code, patches, &irFunc.Insts[instID], baseOff, alloc)
			if err != nil {
				return nil, nil, err
			}
		}

		next, done, err := encodeAArch64Term(&code, irFunc, blk, alloc)
		if err != nil {
			return nil, nil, err
		}

		if done {
			break
		}

		cur = next
	}

	if visitedCount != len(irFunc.Blocks) {
		return nil, nil, fmt.Errorf("%w: multi-branch CFG (%d/%d blocks visited)",
			ErrUnsupportedIR, visitedCount, len(irFunc.Blocks))
	}

	return code, patches, nil
}

func encodeAArch64Inst(
	code []byte,
	patches []aarch64CallPatch,
	inst *ir.Inst,
	baseOff int,
	alloc *aarch64RegAlloc,
) ([]byte, []aarch64CallPatch, error) {
	if inst.Op == ir.OpConstInt {
		dstReg, err := alloc.assign(inst.Result)
		if err != nil {
			return nil, nil, err
		}

		return encMovImm64(code, dstReg, inst.ImmInt), patches, nil
	}

	if inst.Op == ir.OpCopy {
		return encodeAArch64Copy(code, patches, inst, alloc)
	}

	if inst.Op == ir.OpAdd || inst.Op == ir.OpCheckedAdd || inst.Op == ir.OpSub || inst.Op == ir.OpCheckedSub {
		return encodeAArch64AddSub(code, patches, inst, alloc)
	}

	if inst.Op == ir.OpCall {
		return encodeAArch64Call(code, patches, inst, baseOff, alloc)
	}

	return nil, nil, fmt.Errorf("%w: unsupported opcode %v", ErrUnsupportedIR, inst.Op)
}

func encodeAArch64Copy(
	code []byte,
	patches []aarch64CallPatch,
	inst *ir.Inst,
	alloc *aarch64RegAlloc,
) ([]byte, []aarch64CallPatch, error) {
	srcReg, err := alloc.lookup(inst.Args[0])
	if err != nil {
		return nil, nil, err
	}

	dstReg, err := alloc.assign(inst.Result)
	if err != nil {
		return nil, nil, err
	}

	return appendU32(code, encMovReg(dstReg, srcReg)), patches, nil
}

func encodeAArch64AddSub(
	code []byte,
	patches []aarch64CallPatch,
	inst *ir.Inst,
	alloc *aarch64RegAlloc,
) ([]byte, []aarch64CallPatch, error) {
	lhsReg, err := alloc.lookup(inst.Args[0])
	if err != nil {
		return nil, nil, err
	}

	rhsReg, err := alloc.lookup(inst.Args[1])
	if err != nil {
		return nil, nil, err
	}

	dstReg, err := alloc.assign(inst.Result)
	if err != nil {
		return nil, nil, err
	}

	baseOp := aarch64OpAddReg
	if inst.Op == ir.OpSub || inst.Op == ir.OpCheckedSub {
		baseOp = aarch64OpSubReg
	}

	return appendU32(code, baseOp|(rhsReg<<aarch64RmShift)|(lhsReg<<aarch64RnShift)|dstReg), patches, nil
}

func encodeAArch64Call(
	code []byte,
	patches []aarch64CallPatch,
	inst *ir.Inst,
	baseOff int,
	alloc *aarch64RegAlloc,
) ([]byte, []aarch64CallPatch, error) {
	if len(inst.Args) > aarch64MaxParamRegs {
		return nil, nil, fmt.Errorf("%w: call with %d args exceeds register limit", ErrUnsupportedIR, len(inst.Args))
	}

	argRegs := make([]uint32, len(inst.Args))

	for idx, arg := range inst.Args {
		reg, err := alloc.lookup(arg)
		if err != nil {
			return nil, nil, err
		}

		argRegs[idx] = reg
	}

	argCount := uint32(min(len(argRegs), aarch64MaxParamRegs))

	for idx, srcReg := range argRegs {
		dstReg := uint32(min(idx, aarch64MaxParamRegs))
		if srcReg < argCount && srcReg != dstReg {
			return nil, nil, fmt.Errorf("%w: overlapping call argument register shuffle", ErrUnsupportedIR)
		}

		if srcReg != dstReg {
			code = appendU32(code, encMovReg(dstReg, srcReg))
		}
	}

	patches = append(patches, aarch64CallPatch{offset: baseOff + len(code), callee: inst.Callee})
	code = appendU32(code, aarch64OpBL)

	// Caller-saved registers x0..x15 are clobbered by BL; clear live map so any cross-call use fails explicitly.
	clear(alloc.valReg)
	alloc.nextReg = aarch64FirstScratchReg

	if inst.Result != ir.NoValueID {
		dstReg, err := alloc.assign(inst.Result)
		if err != nil {
			return nil, nil, err
		}

		code = appendU32(code, encMovReg(dstReg, 0))
	}

	return code, patches, nil
}

func encodeAArch64Term(
	code *[]byte,
	irFunc *ir.Func,
	blk *ir.Block,
	alloc *aarch64RegAlloc,
) (ir.BlockID, bool, error) {
	if blk.Term == ir.NoInstID {
		return 0, false, fmt.Errorf("%w: block bb%d missing terminator", ErrUnsupportedIR, blk.ID)
	}

	term := &irFunc.Insts[blk.Term]
	if term.Op == ir.OpJump {
		if len(term.TargetArgs) != 0 || term.Target == ir.NoBlockID {
			return 0, false, fmt.Errorf("%w: jump with block arguments in bb%d", ErrUnsupportedIR, blk.ID)
		}

		return term.Target, false, nil
	}

	if term.Op != ir.OpReturn {
		return 0, false, fmt.Errorf("%w: unsupported terminator %v in bb%d", ErrUnsupportedIR, term.Op, blk.ID)
	}

	if len(term.Args) > 1 {
		return 0, false, fmt.Errorf("%w: multi-value return in bb%d", ErrUnsupportedIR, blk.ID)
	}

	if len(term.Args) == 1 {
		src, err := alloc.lookup(term.Args[0])
		if err != nil {
			return 0, false, err
		}

		if src != 0 {
			*code = appendU32(*code, encMovReg(0, src))
		}
	}

	return 0, true, nil
}

func encMovReg(dstReg, srcReg uint32) uint32 {
	// MOV Xd, Xm -> ORR Xd, XZR, Xm
	return aarch64OpOrrReg | ((srcReg & aarch64RegMask) << aarch64RmShift) | (dstReg & aarch64RegMask)
}

func encMovImm64(code []byte, dstReg uint32, imm uint64) []byte {
	code = appendU32(code, encMovZ(dstReg, uint16(imm&aarch64Imm16Mask)))

	for chunkIdx := uint32(1); chunkIdx < aarch64ImmChunks; chunkIdx++ {
		chunk := uint16((imm >> (chunkIdx * aarch64ChunkBits)) & aarch64Imm16Mask)
		if chunk == 0 {
			continue
		}

		code = appendU32(code, encMovK(dstReg, chunk, chunkIdx))
	}

	return code
}

func encMovZ(dstReg uint32, imm16 uint16) uint32 {
	// MOVZ Xd, #imm16: 0xD2800000 | (imm16 << 5) | rd
	return aarch64OpMovZ | (uint32(imm16) << aarch64Imm16Shift) | (dstReg & aarch64RegMask)
}

func encMovK(dstReg uint32, imm16 uint16, hw uint32) uint32 {
	// MOVK Xd, #imm16, LSL #(hw*16)
	return aarch64OpMovK | (hw << aarch64HwShift) | (uint32(imm16) << aarch64Imm16Shift) | (dstReg & aarch64RegMask)
}

func appendU32(buf []byte, word uint32) []byte {
	return binary.LittleEndian.AppendUint32(buf, word)
}

func alignU64(val, align uint64) uint64 {
	if align <= 1 {
		return val
	}

	rem := val % align
	if rem == 0 {
		return val
	}

	return val + (align - rem)
}
