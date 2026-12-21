// Package wasm implements a zero-dependency Pure Go WebAssembly (wasm32) binary module
// backend targeting `wasm32-freestanding` and `wasm32-wasi`.
package wasm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"

	"github.com/temzunari/temzunari/internal/ir"
)

const (
	secType     byte = 1
	secImport   byte = 2
	secFunction byte = 3
	secMemory   byte = 5
	secExport   byte = 7
	secCode     byte = 10
	secData     byte = 11

	valTypeI32 byte = 0x7f
	valTypeI64 byte = 0x7e
	valTypeF32 byte = 0x7d
	valTypeF64 byte = 0x7c

	wasmFuncTypeTag     byte   = 0x60
	wasmImportKindFunc  byte   = 0x00
	wasmExportKindFunc  byte   = 0x00
	wasmExportKindMem   byte   = 0x02
	wasmMemLimitsMin    byte   = 0x00
	wasmMinMemoryPages  uint64 = 2
	wasmDataActiveMem0  byte   = 0x00
	wasmOpUnreachable   byte   = 0x00
	wasmOpEnd           byte   = 0x0b
	wasmOpReturn        byte   = 0x0f
	wasmOpCall          byte   = 0x10
	wasmOpLocalGet      byte   = 0x20
	wasmOpLocalSet      byte   = 0x21
	wasmOpI32Const      byte   = 0x41
	wasmOpI64Const      byte   = 0x42
	wasmOpF32Const      byte   = 0x43
	wasmOpF64Const      byte   = 0x44
	wasmOpI32Add        byte   = 0x6a
	wasmOpI32Sub        byte   = 0x6b
	wasmOpI32Mul        byte   = 0x6c
	wasmOpI64Add        byte   = 0x7c
	wasmOpI64Sub        byte   = 0x7d
	wasmOpI64Mul        byte   = 0x7e
	lebLow7Mask         byte   = 0x7f
	lebContBit          byte   = 0x80
	lebSignBit          byte   = 0x40
	lebShiftBits        uint   = 7
	wasmFloat32ByteSize        = 4
	wasmFloat64ByteSize        = 8
	wasmZeroImmByte     byte   = 0x00

	dataBaseOffset uint32 = 1024
)

// ErrNilModule indicates Compile received a nil IR module.
var ErrNilModule = errors.New("wasm: nil IR module")

// ErrUnsupportedIR indicates the WebAssembly backend encountered an IR construct it cannot lower safely.
var ErrUnsupportedIR = errors.New("wasm: unsupported IR construct")

// Options configures WebAssembly module emission.
type Options struct {
	WASI bool
}

type wasmModulePlan struct {
	roOffs     []uint32
	globOffs   map[string]uint32
	typeBodies [][]byte
	funcTypes  []uint32
	funcIndex  map[ir.FuncID]uint32
	definedFns []*ir.Func
}

// Compile compiles an SSA ir.Module into a valid WebAssembly 1.0 binary module (`\x00asm\x01\x00\x00\x00`).
func Compile(mod *ir.Module, opts Options) ([]byte, error) {
	if mod == nil {
		return nil, ErrNilModule
	}

	plan, err := buildWasmPlan(mod, opts)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	// WebAssembly magic + version 1.
	out.Write([]byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00})

	writeTypeSection(&out, plan.typeBodies)

	if opts.WASI {
		writeWASIImportSection(&out)
	}

	writeFunctionSection(&out, plan.funcTypes)
	writeMemorySection(&out)
	writeExportSection(&out, mod.EntryFunc, plan.funcIndex, opts.WASI)

	err = writeCodeSection(&out, &plan)
	if err != nil {
		return nil, err
	}

	if len(mod.ReadOnlyData) > 0 {
		writeDataSection(&out, mod.ReadOnlyData, plan.roOffs)
	}

	return out.Bytes(), nil
}

func buildWasmPlan(mod *ir.Module, opts Options) (wasmModulePlan, error) {
	roOffs, globOffs := layoutLinearMemory(mod)

	var (
		typeBodies [][]byte
		funcTypes  []uint32
		funcIndex  = make(map[ir.FuncID]uint32)
		definedFns []*ir.Func
	)

	importCount := uint32(0)

	if opts.WASI {
		// Import 0: wasi_snapshot_preview1.proc_exit (i32) -> ()
		typeBodies = append(typeBodies, encodeFuncType([]byte{valTypeI32}, nil))
		importCount = 1
	}

	for _, irFunc := range mod.Funcs {
		if irFunc == nil || irFunc.IsExtern {
			continue
		}

		params, err := wasmParamTypes(irFunc.ParamTypes)
		if err != nil {
			return wasmModulePlan{}, fmt.Errorf("plan %s params: %w", irFunc.LinkName, err)
		}

		results, err := wasmParamTypes(irFunc.ReturnTypes)
		if err != nil {
			return wasmModulePlan{}, fmt.Errorf("plan %s returns: %w", irFunc.LinkName, err)
		}

		idx := importCount + lenToU32(len(definedFns))
		funcIndex[irFunc.ID] = idx

		definedFns = append(definedFns, irFunc)
		typeIdx := lenToU32(len(typeBodies))
		typeBodies = append(typeBodies, encodeFuncType(params, results))
		funcTypes = append(funcTypes, typeIdx)
	}

	return wasmModulePlan{
		roOffs:     roOffs,
		globOffs:   globOffs,
		typeBodies: typeBodies,
		funcTypes:  funcTypes,
		funcIndex:  funcIndex,
		definedFns: definedFns,
	}, nil
}

func layoutLinearMemory(mod *ir.Module) ([]uint32, map[string]uint32) {
	roOffs := make([]uint32, len(mod.ReadOnlyData))
	cursor := dataBaseOffset

	for idx, obj := range mod.ReadOnlyData {
		align := clampU64ToU32(max(obj.Align, 1))
		cursor = alignU32(cursor, align)
		roOffs[idx] = cursor
		cursor += lenToU32(len(obj.Bytes))
	}

	globOffs := make(map[string]uint32, len(mod.Globals))

	for _, glob := range mod.Globals {
		align := clampU64ToU32(max(glob.Align, 1))
		cursor = alignU32(cursor, align)
		globOffs[glob.Symbol] = cursor
		cursor += clampU64ToU32(max(glob.Size, 1))
	}

	return roOffs, globOffs
}

func wasmParamTypes(types []ir.Type) ([]byte, error) {
	out := make([]byte, len(types))

	for idx, typ := range types {
		wType, err := irTypeToWasm(typ)
		if err != nil {
			return nil, err
		}

		out[idx] = wType
	}

	return out, nil
}

func writeTypeSection(out *bytes.Buffer, typeBodies [][]byte) {
	var typeSec bytes.Buffer

	appendULEB128(&typeSec, uint64(len(typeBodies)))

	for _, body := range typeBodies {
		typeSec.Write(body)
	}

	writeSection(out, secType, typeSec.Bytes())
}

func writeWASIImportSection(out *bytes.Buffer) {
	var impSec bytes.Buffer

	appendULEB128(&impSec, 1)
	writeName(&impSec, "wasi_snapshot_preview1")
	writeName(&impSec, "proc_exit")
	impSec.WriteByte(wasmImportKindFunc)
	appendULEB128(&impSec, 0)
	writeSection(out, secImport, impSec.Bytes())
}

func writeFunctionSection(out *bytes.Buffer, funcTypes []uint32) {
	var fnSec bytes.Buffer

	appendULEB128(&fnSec, uint64(len(funcTypes)))

	for _, funcTypeIdx := range funcTypes {
		appendULEB128(&fnSec, uint64(funcTypeIdx))
	}

	writeSection(out, secFunction, fnSec.Bytes())
}

func writeMemorySection(out *bytes.Buffer) {
	// Section 5: Memory section (minimum 2 pages = 128 KiB).
	var memSec bytes.Buffer

	appendULEB128(&memSec, 1)
	memSec.WriteByte(wasmMemLimitsMin)
	appendULEB128(&memSec, wasmMinMemoryPages)
	writeSection(out, secMemory, memSec.Bytes())
}

func writeExportSection(
	out *bytes.Buffer,
	entryFunc ir.FuncID,
	funcIndex map[ir.FuncID]uint32,
	wasi bool,
) {
	var expSec bytes.Buffer

	entryIdx, hasEntry := funcIndex[entryFunc]

	expCount := uint64(1)
	if hasEntry {
		expCount++
	}

	appendULEB128(&expSec, expCount)
	writeName(&expSec, "memory")
	expSec.WriteByte(wasmExportKindMem)
	appendULEB128(&expSec, 0)

	if hasEntry {
		expName := "main"
		if wasi {
			expName = "_start"
		}

		writeName(&expSec, expName)
		expSec.WriteByte(wasmExportKindFunc)
		appendULEB128(&expSec, uint64(entryIdx))
	}

	writeSection(out, secExport, expSec.Bytes())
}

func writeCodeSection(out *bytes.Buffer, plan *wasmModulePlan) error {
	var codeSec bytes.Buffer

	appendULEB128(&codeSec, uint64(len(plan.definedFns)))

	for _, fn := range plan.definedFns {
		body, err := encodeWasmFuncBody(fn, plan.funcIndex, plan.roOffs, plan.globOffs)
		if err != nil {
			return fmt.Errorf("encode %s: %w", fn.LinkName, err)
		}

		appendULEB128(&codeSec, uint64(len(body)))
		codeSec.Write(body)
	}

	writeSection(out, secCode, codeSec.Bytes())

	return nil
}

func writeDataSection(out *bytes.Buffer, blobs []ir.DataObject, roOffs []uint32) {
	var dataSec bytes.Buffer

	appendULEB128(&dataSec, uint64(len(blobs)))

	for idx, obj := range blobs {
		dataSec.WriteByte(wasmDataActiveMem0)
		dataSec.WriteByte(wasmOpI32Const)
		appendSLEB128(&dataSec, int64(roOffs[idx]))
		dataSec.WriteByte(wasmOpEnd)
		appendULEB128(&dataSec, uint64(len(obj.Bytes)))
		dataSec.Write(obj.Bytes)
	}

	writeSection(out, secData, dataSec.Bytes())
}

func irTypeToWasm(typ ir.Type) (byte, error) {
	switch typ {
	case ir.TypeI8, ir.TypeI16, ir.TypeI32, ir.TypePtr, ir.TypeVoid:
		return valTypeI32, nil
	case ir.TypeI64:
		return valTypeI64, nil
	case ir.TypeF32:
		return valTypeF32, nil
	case ir.TypeF64:
		return valTypeF64, nil
	case ir.TypeV128:
		return 0, fmt.Errorf("%w: SIMD TypeV128 is not supported on wasm32 MVP", ErrUnsupportedIR)
	default:
		return 0, fmt.Errorf("%w: unknown IR type %v", ErrUnsupportedIR, typ)
	}
}

func encodeFuncType(params, results []byte) []byte {
	var buf bytes.Buffer

	buf.WriteByte(wasmFuncTypeTag)
	appendULEB128(&buf, uint64(len(params)))
	buf.Write(params)
	appendULEB128(&buf, uint64(len(results)))
	buf.Write(results)

	return buf.Bytes()
}

func encodeWasmFuncBody(
	irFunc *ir.Func,
	funcIndex map[ir.FuncID]uint32,
	roOffs []uint32,
	globOffs map[string]uint32,
) ([]byte, error) {
	var body bytes.Buffer

	err := emitLocalDecls(&body, irFunc)
	if err != nil {
		return nil, err
	}

	if len(irFunc.Blocks) > 0 {
		err = emitWasmLinearBlocks(&body, irFunc, funcIndex, roOffs, globOffs)
		if err != nil {
			return nil, err
		}
	}

	// Default zero return values for fallthrough safety.
	for _, rTyp := range irFunc.ReturnTypes {
		wType, typeErr := irTypeToWasm(rTyp)
		if typeErr != nil {
			return nil, typeErr
		}

		emitZeroConst(&body, wType)
	}

	body.WriteByte(wasmOpEnd)

	return body.Bytes(), nil
}

func emitWasmLinearBlocks(
	body *bytes.Buffer,
	irFunc *ir.Func,
	funcIndex map[ir.FuncID]uint32,
	roOffs []uint32,
	globOffs map[string]uint32,
) error {
	visited := make([]bool, len(irFunc.Blocks))
	visitedCount := 0
	cur := irFunc.EntryBlock

	for {
		if int(cur) >= len(irFunc.Blocks) || visited[cur] {
			return fmt.Errorf("%w: non-linear control flow at bb%d", ErrUnsupportedIR, cur)
		}

		visited[cur] = true
		visitedCount++
		blk := &irFunc.Blocks[cur]

		for _, instID := range blk.Insts {
			err := emitWasmInst(body, &irFunc.Insts[instID], funcIndex, roOffs, globOffs)
			if err != nil {
				return err
			}
		}

		next, done, err := emitWasmTerminator(body, irFunc, blk)
		if err != nil {
			return err
		}

		if done {
			break
		}

		cur = next
	}

	if visitedCount != len(irFunc.Blocks) {
		return fmt.Errorf("%w: multi-branch CFG (%d/%d blocks visited)",
			ErrUnsupportedIR, visitedCount, len(irFunc.Blocks))
	}

	return nil
}

func emitLocalDecls(body *bytes.Buffer, irFunc *ir.Func) error {
	// Allocate one Wasm local per SSA value beyond entry params.
	paramCount := lenToU32(len(irFunc.ParamTypes))
	valCount := lenToU32(len(irFunc.Values))

	extraLocals := uint32(0)
	if valCount > paramCount {
		extraLocals = valCount - paramCount
	}

	// Local declarations: one entry per extra value for simplicity and exact typing.
	appendULEB128(body, uint64(extraLocals))

	for vIdx := paramCount; vIdx < valCount; vIdx++ {
		wType, err := irTypeToWasm(irFunc.Values[vIdx].Type)
		if err != nil {
			return err
		}

		appendULEB128(body, 1)
		body.WriteByte(wType)
	}

	return nil
}

func emitWasmTerminator(body *bytes.Buffer, fn *ir.Func, blk *ir.Block) (ir.BlockID, bool, error) {
	if blk.Term == ir.NoInstID {
		return 0, false, fmt.Errorf("%w: block bb%d missing terminator", ErrUnsupportedIR, blk.ID)
	}

	term := &fn.Insts[blk.Term]
	if term.Op == ir.OpJump {
		if len(term.TargetArgs) != 0 || term.Target == ir.NoBlockID {
			return 0, false, fmt.Errorf("%w: jump with block arguments in bb%d", ErrUnsupportedIR, blk.ID)
		}

		return term.Target, false, nil
	}

	if term.Op == ir.OpReturn {
		for _, arg := range term.Args {
			emitLocalGet(body, uint32(arg))
		}

		body.WriteByte(wasmOpReturn)

		return 0, true, nil
	}

	if term.Op == ir.OpTrap || term.Op == ir.OpUnreachable {
		body.WriteByte(wasmOpUnreachable)

		return 0, true, nil
	}

	return 0, false, fmt.Errorf("%w: unsupported terminator %v in bb%d", ErrUnsupportedIR, term.Op, blk.ID)
}

func emitWasmInst(
	out *bytes.Buffer,
	inst *ir.Inst,
	funcIndex map[ir.FuncID]uint32,
	roOffs []uint32,
	globOffs map[string]uint32,
) error {
	wType, err := irTypeToWasm(inst.Type)
	if err != nil {
		return err
	}

	handled, err := emitWasmConstOrAddr(out, inst, wType, roOffs, globOffs)
	if err != nil || handled {
		return err
	}

	if emitWasmArith(out, inst, wType) {
		return nil
	}

	handled, err = emitWasmCallOrCopy(out, inst, funcIndex)
	if err != nil || handled {
		return err
	}

	return fmt.Errorf("%w: unsupported opcode %v", ErrUnsupportedIR, inst.Op)
}

func emitWasmConstOrAddr(
	out *bytes.Buffer,
	inst *ir.Inst,
	wType byte,
	roOffs []uint32,
	globOffs map[string]uint32,
) (bool, error) {
	if inst.Op == ir.OpConstInt {
		emitConstInt(out, inst.ImmInt, wType)
		emitLocalSet(out, uint32(inst.Result))

		return true, nil
	}

	if inst.Op == ir.OpConstFloat {
		emitConstFloat(out, inst.ImmInt, wType)
		emitLocalSet(out, uint32(inst.Result))

		return true, nil
	}

	if inst.Op == ir.OpDataAddr {
		if int(inst.DataID) >= len(roOffs) {
			return false, fmt.Errorf("%w: data object %d out of range", ErrUnsupportedIR, inst.DataID)
		}

		out.WriteByte(wasmOpI32Const)
		appendSLEB128(out, int64(roOffs[inst.DataID]))
		emitLocalSet(out, uint32(inst.Result))

		return true, nil
	}

	if inst.Op == ir.OpGlobalAddr {
		off, ok := globOffs[inst.RuntimeSym]
		if !ok {
			return false, fmt.Errorf("%w: unknown global symbol %q", ErrUnsupportedIR, inst.RuntimeSym)
		}

		out.WriteByte(wasmOpI32Const)
		appendSLEB128(out, int64(off))
		emitLocalSet(out, uint32(inst.Result))

		return true, nil
	}

	return false, nil
}

func emitConstInt(out *bytes.Buffer, imm uint64, wType byte) {
	if wType == valTypeI64 {
		out.WriteByte(wasmOpI64Const)
		appendSLEB128(out, u64BitsToI64(imm))

		return
	}

	out.WriteByte(wasmOpI32Const)
	appendSLEB128(out, u64Low32ToI64(imm))
}

func emitConstFloat(out *bytes.Buffer, imm uint64, wType byte) {
	if wType == valTypeF32 {
		var buf [wasmFloat32ByteSize]byte

		out.WriteByte(wasmOpF32Const)
		binary.LittleEndian.PutUint32(buf[:], low32(imm))
		out.Write(buf[:])

		return
	}

	var buf [wasmFloat64ByteSize]byte

	out.WriteByte(wasmOpF64Const)
	binary.LittleEndian.PutUint64(buf[:], imm)
	out.Write(buf[:])
}

func emitWasmArith(out *bytes.Buffer, inst *ir.Inst, wType byte) bool {
	op32, op64, ok := wasmArithOpcodes(inst.Op)
	if !ok {
		return false
	}

	emitLocalGet(out, uint32(inst.Args[0]))
	emitLocalGet(out, uint32(inst.Args[1]))

	if wType == valTypeI64 {
		out.WriteByte(op64)
	} else {
		out.WriteByte(op32)
	}

	emitLocalSet(out, uint32(inst.Result))

	return true
}

func wasmArithOpcodes(opcode ir.Op) (byte, byte, bool) {
	if opcode == ir.OpAdd || opcode == ir.OpCheckedAdd {
		return wasmOpI32Add, wasmOpI64Add, true
	}

	if opcode == ir.OpSub || opcode == ir.OpCheckedSub {
		return wasmOpI32Sub, wasmOpI64Sub, true
	}

	if opcode == ir.OpMul || opcode == ir.OpCheckedMul {
		return wasmOpI32Mul, wasmOpI64Mul, true
	}

	return 0, 0, false
}

func emitWasmCallOrCopy(
	out *bytes.Buffer,
	inst *ir.Inst,
	funcIndex map[ir.FuncID]uint32,
) (bool, error) {
	if inst.Op == ir.OpCopy {
		emitLocalGet(out, uint32(inst.Args[0]))
		emitLocalSet(out, uint32(inst.Result))

		return true, nil
	}

	if inst.Op != ir.OpCall {
		return false, nil
	}

	idx, ok := funcIndex[inst.Callee]
	if !ok {
		return false, fmt.Errorf("%w: call to undefined/extern function fn%d", ErrUnsupportedIR, inst.Callee)
	}

	for _, arg := range inst.Args {
		emitLocalGet(out, uint32(arg))
	}

	out.WriteByte(wasmOpCall)
	appendULEB128(out, uint64(idx))

	if inst.Result != ir.NoValueID {
		emitLocalSet(out, uint32(inst.Result))
	}

	return true, nil
}

func emitLocalGet(out *bytes.Buffer, idx uint32) {
	out.WriteByte(wasmOpLocalGet)
	appendULEB128(out, uint64(idx))
}

func emitLocalSet(out *bytes.Buffer, idx uint32) {
	out.WriteByte(wasmOpLocalSet)
	appendULEB128(out, uint64(idx))
}

func emitZeroConst(out *bytes.Buffer, wType byte) {
	switch wType {
	case valTypeI64:
		out.WriteByte(wasmOpI64Const)
		out.WriteByte(wasmZeroImmByte)
	case valTypeF32:
		out.WriteByte(wasmOpF32Const)
		out.Write([]byte{0, 0, 0, 0})
	case valTypeF64:
		out.WriteByte(wasmOpF64Const)
		out.Write([]byte{0, 0, 0, 0, 0, 0, 0, 0})
	default:
		out.WriteByte(wasmOpI32Const)
		out.WriteByte(wasmZeroImmByte)
	}
}

func writeSection(out *bytes.Buffer, id byte, payload []byte) {
	out.WriteByte(id)
	appendULEB128(out, uint64(len(payload)))
	out.Write(payload)
}

func writeName(out *bytes.Buffer, name string) {
	appendULEB128(out, uint64(len(name)))
	out.WriteString(name)
}

func appendULEB128(out *bytes.Buffer, val uint64) {
	for {
		curByte := byte(val) & lebLow7Mask
		val >>= lebShiftBits

		if val != 0 {
			curByte |= lebContBit
		}

		out.WriteByte(curByte)

		if val == 0 {
			break
		}
	}
}

func appendSLEB128(out *bytes.Buffer, val int64) {
	for {
		low7 := val & int64(lebLow7Mask)

		var curByte byte
		if low7 >= 0 && low7 <= int64(lebLow7Mask) {
			curByte = byte(low7)
		}

		val >>= lebShiftBits

		more := (val != 0 || curByte&lebSignBit != 0) && (val != -1 || curByte&lebSignBit == 0)
		if more {
			curByte |= lebContBit
		}

		out.WriteByte(curByte)

		if !more {
			break
		}
	}
}

func lenToU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func clampU64ToU32(val uint64) uint32 {
	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func low32(val uint64) uint32 {
	masked := val & math.MaxUint32
	if masked <= math.MaxUint32 {
		return uint32(masked)
	}

	return 0
}

func u64BitsToI64(val uint64) int64 {
	if val <= math.MaxInt64 {
		return int64(val)
	}

	inv := ^val
	if inv <= math.MaxInt64 {
		return -int64(inv) - 1
	}

	return math.MinInt64
}

func u64Low32ToI64(val uint64) int64 {
	const u32Range int64 = 1 << 32

	low := val & math.MaxUint32
	if low <= math.MaxInt32 {
		return int64(low)
	}

	if low <= math.MaxUint32 {
		return int64(low) - u32Range
	}

	return 0
}

func alignU32(val, align uint32) uint32 {
	if align <= 1 {
		return val
	}

	rem := val % align
	if rem == 0 {
		return val
	}

	return val + (align - rem)
}

// FormatInfo returns a brief human-readable summary of a compiled Wasm module.
func FormatInfo(wasmBytes []byte) string {
	return fmt.Sprintf("wasm32 binary (%d bytes)", len(wasmBytes))
}
