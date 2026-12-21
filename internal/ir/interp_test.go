package ir_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
)

const (
	interpRegionShift  = 32
	interpOffsetMask   = uint64(0xFFFF_FFFF)
	interpMaxSteps     = 2_000_000
	interpMaxCallDepth = 256

	sysWrite     = 1
	sysMmap      = 9
	sysMunmap    = 11
	sysExit      = 60
	sysExitGroup = 231

	shiftMask32 = 31
	shiftMask64 = 63

	maskU8  = uint64(0xFF)
	maskU16 = uint64(0xFFFF)
	maskU32 = uint64(0xFFFF_FFFF)
	signBit64 = uint64(1) << 63
	signBit32 = uint64(1) << 31
	signBit16 = uint64(1) << 15
	signBit8  = uint64(1) << 7
)

var (
	errInterpStepLimit = errors.New("ir interpreter exceeded step limit")
	errInterpCallDepth = errors.New("ir interpreter exceeded call depth")
	errInterpMemFault  = errors.New("ir interpreter memory fault")
	errInterpBadOp             = errors.New("ir interpreter unsupported or invalid op")
	errInterpUnsupportedSyscall = errors.New("ir interpreter unsupported syscall")
	errInterpUnreach           = errors.New("ir interpreter reached unreachable")
)

type memRegion struct {
	data     []byte
	readOnly bool
	freed    bool
	isFunc   bool
	funcID   ir.FuncID
}

type execResult struct {
	Stdout       string
	Stderr       string
	Trapped      bool
	TrapMsg      string
	ExitCode     int64
	ReturnVals   []uint64
	SyscallCount int
}

type irInterpreter struct {
	mod       *ir.Module
	regions   []memRegion
	roPtrs    []uint64
	globPtrs  map[string]uint64
	funcPtrs  []uint64
	stdout    bytes.Buffer
	stderr    bytes.Buffer
	trapped   bool
	trapMsg   string
	exited    bool
	exitCode  int64
	steps     int
	callDepth int
	syscalls  int
}

func makeRegionPtr(regionID uint32) uint64 {
	return uint64(regionID) << interpRegionShift
}

func splitPtr(ptr uint64) (uint32, uint64) {
	return uint32((ptr >> interpRegionShift) & maskU32), ptr & interpOffsetMask
}

func intToU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if uint64(val) > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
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

func u64ToSigned(val uint64) int64 {
	if val <= math.MaxInt64 {
		return int64(val)
	}

	inv := ^val
	if inv > math.MaxInt64 {
		return math.MinInt64
	}

	return -int64(inv) - 1
}

func newIRInterpreter(mod *ir.Module) *irInterpreter {
	interp := &irInterpreter{
		mod:       mod,
		regions:   []memRegion{{data: nil, readOnly: true, freed: true, isFunc: false, funcID: 0}},
		roPtrs:    make([]uint64, len(mod.ReadOnlyData)),
		globPtrs:  make(map[string]uint64, len(mod.Globals)),
		funcPtrs:  make([]uint64, len(mod.Funcs)),
		stdout:    bytes.Buffer{},
		stderr:    bytes.Buffer{},
		trapped:   false,
		trapMsg:   "",
		exited:    false,
		exitCode:  0,
		steps:     0,
		callDepth: 0,
		syscalls:  0,
	}

	funcPtrByName := make(map[string]uint64, len(mod.Funcs))

	for idx, fn := range mod.Funcs {
		regID := interp.allocRegion(nil, true, true, ir.FuncID(intToU32(idx)))
		ptr := makeRegionPtr(regID)
		interp.funcPtrs[idx] = ptr
		funcPtrByName[fn.LinkName] = ptr
	}

	for idx, ro := range mod.ReadOnlyData {
		buf := append([]byte(nil), ro.Bytes...)
		for _, rel := range ro.Relocs {
			if targetPtr, ok := funcPtrByName[rel.Symbol]; ok && rel.Offset+8 <= uint64(len(buf)) {
				binary.LittleEndian.PutUint64(buf[rel.Offset:rel.Offset+8], targetPtr)
			}
		}

		regID := interp.allocRegion(buf, true, false, 0)
		interp.roPtrs[idx] = makeRegionPtr(regID)
	}

	for _, glob := range mod.Globals {
		size := max(glob.Size, 1)
		regID := interp.allocRegion(make([]byte, size), false, false, 0)
		interp.globPtrs[glob.Symbol] = makeRegionPtr(regID)
	}

	return interp
}

func (interp *irInterpreter) allocRegion(data []byte, readOnly, isFunc bool, funcID ir.FuncID) uint32 {
	regID := intToU32(len(interp.regions))
	interp.regions = append(interp.regions, memRegion{
		data:     data,
		readOnly: readOnly,
		freed:    false,
		isFunc:   isFunc,
		funcID:   funcID,
	})

	return regID
}

func (interp *irInterpreter) run() (execResult, error) {
	if interp.mod.HasInitFunc {
		_, err := interp.callFunc(interp.mod.InitFunc, nil)
		if err != nil {
			return execResult{}, err
		}

		if interp.trapped || interp.exited {
			return interp.result(nil), nil
		}
	}

	retVals, err := interp.callFunc(interp.mod.EntryFunc, nil)
	if err != nil {
		return execResult{}, err
	}

	return interp.result(retVals), nil
}

func (interp *irInterpreter) result(retVals []uint64) execResult {
	return execResult{
		Stdout:       interp.stdout.String(),
		Stderr:       interp.stderr.String(),
		Trapped:      interp.trapped,
		TrapMsg:      interp.trapMsg,
		ExitCode:     interp.exitCode,
		ReturnVals:   retVals,
		SyscallCount: interp.syscalls,
	}
}

func (interp *irInterpreter) callFunc(funcID ir.FuncID, args []uint64) ([]uint64, error) {
	irFunc, err := interp.enterCall(funcID)
	if err != nil {
		return nil, err
	}

	defer func() {
		interp.callDepth--
	}()

	slotRegions, slotPtrs := interp.allocFrameSlots(irFunc)
	defer interp.freeFrameSlots(slotRegions)

	vals, err := initFrameValues(irFunc, args)
	if err != nil {
		return nil, err
	}

	return interp.execFuncLoop(irFunc, vals, slotPtrs)
}

func (interp *irInterpreter) enterCall(funcID ir.FuncID) (*ir.Func, error) {
	if int(funcID) >= len(interp.mod.Funcs) {
		return nil, fmt.Errorf("%w: invalid func id %d", errInterpBadOp, funcID)
	}

	interp.callDepth++
	if interp.callDepth > interpMaxCallDepth {
		interp.callDepth--

		return nil, errInterpCallDepth
	}

	irFunc := interp.mod.Funcs[funcID]
	if irFunc.IsExtern {
		interp.callDepth--

		return nil, fmt.Errorf("%w: extern function `%s` cannot be interpreted", errInterpBadOp, irFunc.LinkName)
	}

	return irFunc, nil
}

func (interp *irInterpreter) allocFrameSlots(irFunc *ir.Func) ([]uint32, []uint64) {
	slotRegions := make([]uint32, len(irFunc.StackSlots))
	slotPtrs := make([]uint64, len(irFunc.StackSlots))

	for idx, slot := range irFunc.StackSlots {
		regID := interp.allocRegion(make([]byte, slot.Size), false, false, 0)
		slotRegions[idx] = regID
		slotPtrs[idx] = makeRegionPtr(regID)
	}

	return slotRegions, slotPtrs
}

func (interp *irInterpreter) freeFrameSlots(slotRegions []uint32) {
	for _, regID := range slotRegions {
		interp.regions[regID].freed = true
	}
}

func initFrameValues(irFunc *ir.Func, args []uint64) ([]uint64, error) {
	vals := make([]uint64, len(irFunc.Values))
	entry := &irFunc.Blocks[irFunc.EntryBlock]

	if len(args) != len(entry.Params) {
		return nil, fmt.Errorf(
			"%w: func `%s` arg count %d != %d",
			errInterpBadOp, irFunc.LinkName, len(args), len(entry.Params),
		)
	}

	for idx, paramID := range entry.Params {
		vals[paramID] = maskTypeVal(irFunc.Values[paramID].Type, args[idx])
	}

	return vals, nil
}

func (interp *irInterpreter) execFuncLoop(irFunc *ir.Func, vals, slotPtrs []uint64) ([]uint64, error) {
	curBlock := irFunc.EntryBlock
	v128Vals := make(map[ir.ValueID][2]uint64)

	for {
		blk := &irFunc.Blocks[curBlock]

		for _, instID := range blk.Insts {
			err := interp.stepInst(irFunc, &irFunc.Insts[instID], vals, v128Vals, slotPtrs)
			if err != nil {
				return nil, err
			}

			if interp.trapped || interp.exited {
				return nil, nil
			}
		}

		nextBlock, retVals, done, err := interp.stepTerm(irFunc, &irFunc.Insts[blk.Term], vals, v128Vals)
		if err != nil {
			return nil, err
		}

		if done || interp.trapped || interp.exited {
			return retVals, nil
		}

		curBlock = nextBlock
	}
}

func (interp *irInterpreter) stepInst(
	irFunc *ir.Func,
	inst *ir.Inst,
	vals []uint64,
	v128Vals map[ir.ValueID][2]uint64,
	slotPtrs []uint64,
) error {
	interp.steps++
	if interp.steps > interpMaxSteps {
		return errInterpStepLimit
	}

	handled, err := interp.stepVectorInst(inst, vals, v128Vals)
	if handled || err != nil {
		return err
	}

	handled, err = interp.stepValueOrMemInst(irFunc, inst, vals, v128Vals, slotPtrs)
	if handled || err != nil {
		return err
	}

	return interp.stepComputeOrCallInst(irFunc, inst, vals)
}

func (interp *irInterpreter) stepVectorInst(
	inst *ir.Inst,
	vals []uint64,
	v128Vals map[ir.ValueID][2]uint64,
) (bool, error) {
	if inst.Op == ir.OpVLoad128 || inst.Op == ir.OpVStore128 {
		return true, interp.stepVectorMemInst(inst, vals, v128Vals)
	}

	if inst.Op == ir.OpVAddI32 || inst.Op == ir.OpVSubI32 || inst.Op == ir.OpVAddF64 || inst.Op == ir.OpVMulF64 {
		v128Vals[inst.Result] = evalVectorBinOp(inst.Op, v128Vals[inst.Args[0]], v128Vals[inst.Args[1]])

		return true, nil
	}

	if inst.Op == ir.OpVSplatI32 {
		const (
			laneMask32  = uint64(^uint32(0))
			laneShift32 = 32
		)

		lane := vals[inst.Args[0]] & laneMask32
		packed := lane | (lane << laneShift32)
		v128Vals[inst.Result] = [2]uint64{packed, packed}

		return true, nil
	}

	if inst.Op == ir.OpVSplatF64 {
		lane := vals[inst.Args[0]]
		v128Vals[inst.Result] = [2]uint64{lane, lane}

		return true, nil
	}

	if inst.Op == ir.OpVExtractLane {
		vals[inst.Result] = evalVectorExtract(inst.Type, v128Vals[inst.Args[0]], inst.ImmInt)

		return true, nil
	}

	return false, nil
}

func (interp *irInterpreter) stepVectorMemInst(
	inst *ir.Inst,
	vals []uint64,
	v128Vals map[ir.ValueID][2]uint64,
) error {
	const v128Bytes = 16

	if inst.Op == ir.OpVLoad128 {
		buf, err := interp.resolveMemRange(vals[inst.Args[0]], inst.ImmInt, v128Bytes, false)
		if err != nil {
			return err
		}

		v128Vals[inst.Result] = [2]uint64{
			binary.LittleEndian.Uint64(buf[0:8]),
			binary.LittleEndian.Uint64(buf[8:16]),
		}

		return nil
	}

	buf, err := interp.resolveMemRange(vals[inst.Args[0]], inst.ImmInt, v128Bytes, true)
	if err != nil {
		return err
	}

	vec := v128Vals[inst.Args[1]]
	binary.LittleEndian.PutUint64(buf[0:8], vec[0])
	binary.LittleEndian.PutUint64(buf[8:16], vec[1])

	return nil
}

func evalVectorBinOp(vecOp ir.Op, lhs, rhs [2]uint64) [2]uint64 {
	if vecOp == ir.OpVAddI32 || vecOp == ir.OpVSubI32 {
		return evalVectorI32BinOp(vecOp, lhs, rhs)
	}

	var out [2]uint64

	for word := range 2 {
		flA := math.Float64frombits(lhs[word])
		flB := math.Float64frombits(rhs[word])

		if vecOp == ir.OpVAddF64 {
			out[word] = math.Float64bits(flA + flB)
		} else {
			out[word] = math.Float64bits(flA * flB)
		}
	}

	return out
}

func evalVectorI32BinOp(vecOp ir.Op, lhs, rhs [2]uint64) [2]uint64 {
	const (
		laneMask32  = uint64(^uint32(0))
		laneShift32 = 32
	)

	var out [2]uint64

	for word := range 2 {
		loA := uint32(lhs[word] & laneMask32)
		hiA := uint32((lhs[word] >> laneShift32) & laneMask32)
		loB := uint32(rhs[word] & laneMask32)
		hiB := uint32((rhs[word] >> laneShift32) & laneMask32)

		var loR, hiR uint32
		if vecOp == ir.OpVAddI32 {
			loR, hiR = loA+loB, hiA+hiB
		} else {
			loR, hiR = loA-loB, hiA-hiB
		}

		out[word] = uint64(loR) | (uint64(hiR) << laneShift32)
	}

	return out
}

func evalVectorExtract(typ ir.Type, vec [2]uint64, lane uint64) uint64 {
	const (
		laneMask32  = uint64(^uint32(0))
		laneShift32 = 32
	)

	if typ == ir.TypeF64 {
		return vec[lane&1]
	}

	word := (lane >> 1) & 1
	shift := (lane & 1) * laneShift32

	return (vec[word] >> shift) & laneMask32
}

func (interp *irInterpreter) stepValueOrMemInst(
	irFunc *ir.Func,
	inst *ir.Inst,
	vals []uint64,
	v128Vals map[ir.ValueID][2]uint64,
	slotPtrs []uint64,
) (bool, error) {
	switch inst.Op {
	case ir.OpConstInt, ir.OpConstFloat:
		vals[inst.Result] = maskTypeVal(inst.Type, inst.ImmInt)

		return true, nil
	case ir.OpDataAddr:
		vals[inst.Result] = interp.roPtrs[inst.DataID]

		return true, nil
	case ir.OpGlobalAddr:
		ptr, ok := interp.globPtrs[inst.RuntimeSym]
		if !ok {
			return true, fmt.Errorf("%w: unknown global `%s`", errInterpMemFault, inst.RuntimeSym)
		}

		vals[inst.Result] = ptr

		return true, nil
	case ir.OpFuncAddr:
		vals[inst.Result] = interp.funcPtrs[inst.Callee]

		return true, nil
	case ir.OpStackAddr:
		vals[inst.Result] = slotPtrs[inst.SlotID]

		return true, nil
	case ir.OpCopy:
		copyValue(inst, vals, v128Vals)

		return true, nil
	case ir.OpLoad, ir.OpStore, ir.OpMemCopy, ir.OpMemZero,
		ir.OpVolatileLoad, ir.OpVolatileStore, ir.OpAtomicLoad, ir.OpAtomicStore,
		ir.OpAtomicRmwAdd, ir.OpAtomicRmwSub, ir.OpAtomicRmwAnd, ir.OpAtomicRmwOr,
		ir.OpAtomicRmwXor, ir.OpAtomicXchg, ir.OpAtomicCmpXchg, ir.OpAtomicFence:
		return true, interp.stepMemInst(irFunc, inst, vals)
	case ir.OpInvalid, ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpSDiv, ir.OpUDiv, ir.OpSRem, ir.OpURem,
		ir.OpAnd, ir.OpOr, ir.OpXor, ir.OpShl, ir.OpLShr, ir.OpAShr, ir.OpBitNot,
		ir.OpCheckedAdd, ir.OpCheckedSub, ir.OpCheckedMul,
		ir.OpFAdd, ir.OpFSub, ir.OpFMul, ir.OpFDiv, ir.OpFNeg, ir.OpICmp, ir.OpFCmp,
		ir.OpZExt, ir.OpSExt, ir.OpTrunc,
		ir.OpBitCast, ir.OpSIToFP, ir.OpUIToFP, ir.OpFPToSI, ir.OpFPToUI, ir.OpFPExt, ir.OpFPTrunc,
		ir.OpVLoad128, ir.OpVStore128, ir.OpVAddI32, ir.OpVSubI32, ir.OpVAddF64, ir.OpVMulF64,
		ir.OpVSplatI32, ir.OpVSplatF64, ir.OpVExtractLane,
		ir.OpCall, ir.OpCallIndirect, ir.OpCallRuntime,
		ir.OpSyscall, ir.OpTrap, ir.OpJump, ir.OpBranch, ir.OpSwitch, ir.OpReturn, ir.OpUnreachable:
		return false, nil
	}

	return false, nil
}

func copyValue(inst *ir.Inst, vals []uint64, v128Vals map[ir.ValueID][2]uint64) {
	if inst.Type == ir.TypeV128 {
		v128Vals[inst.Result] = v128Vals[inst.Args[0]]

		return
	}

	vals[inst.Result] = maskTypeVal(inst.Type, vals[inst.Args[0]])
}

func (interp *irInterpreter) stepMemInst(irFunc *ir.Func, inst *ir.Inst, vals []uint64) error {
	switch inst.Op {
	case ir.OpLoad:
		return interp.execLoadScalar(inst, vals, inst.ImmInt)
	case ir.OpStore:
		valType := irFunc.Values[inst.Args[1]].Type

		return interp.storeScalar(vals[inst.Args[0]], inst.ImmInt, valType, vals[inst.Args[1]])
	case ir.OpMemCopy:
		return interp.execMemCopy(vals[inst.Args[0]], vals[inst.Args[1]], inst.ImmInt)
	case ir.OpMemZero:
		return interp.execMemZero(vals[inst.Args[0]], inst.ImmInt)
	case ir.OpVolatileLoad, ir.OpAtomicLoad, ir.OpVolatileStore, ir.OpAtomicStore,
		ir.OpAtomicRmwAdd, ir.OpAtomicRmwSub, ir.OpAtomicRmwAnd,
		ir.OpAtomicRmwOr, ir.OpAtomicRmwXor, ir.OpAtomicXchg,
		ir.OpAtomicCmpXchg, ir.OpAtomicFence:
		return interp.stepAtomicOrVolatileInst(irFunc, inst, vals)
	case ir.OpInvalid, ir.OpConstInt, ir.OpConstFloat, ir.OpDataAddr, ir.OpGlobalAddr, ir.OpFuncAddr,
		ir.OpStackAddr, ir.OpCopy, ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpSDiv, ir.OpUDiv, ir.OpSRem,
		ir.OpURem, ir.OpAnd, ir.OpOr, ir.OpXor, ir.OpShl, ir.OpLShr, ir.OpAShr, ir.OpBitNot,
		ir.OpCheckedAdd, ir.OpCheckedSub, ir.OpCheckedMul, ir.OpFAdd, ir.OpFSub, ir.OpFMul, ir.OpFDiv,
		ir.OpFNeg, ir.OpICmp, ir.OpFCmp, ir.OpZExt, ir.OpSExt, ir.OpTrunc,
		ir.OpBitCast, ir.OpSIToFP, ir.OpUIToFP, ir.OpFPToSI, ir.OpFPToUI, ir.OpFPExt, ir.OpFPTrunc,
		ir.OpVLoad128, ir.OpVStore128, ir.OpVAddI32, ir.OpVSubI32, ir.OpVAddF64, ir.OpVMulF64,
		ir.OpVSplatI32, ir.OpVSplatF64, ir.OpVExtractLane,
		ir.OpCall, ir.OpCallIndirect,
		ir.OpCallRuntime, ir.OpSyscall, ir.OpTrap, ir.OpJump, ir.OpBranch, ir.OpSwitch, ir.OpReturn, ir.OpUnreachable:
		return fmt.Errorf("%w: unexpected mem op %s", errInterpBadOp, inst.Op.String())
	}

	return nil
}

func (interp *irInterpreter) execLoadScalar(inst *ir.Inst, vals []uint64, offset uint64) error {
	loaded, err := interp.loadScalar(vals[inst.Args[0]], offset, inst.Type)
	if err != nil {
		return err
	}

	vals[inst.Result] = loaded

	return nil
}

func (interp *irInterpreter) stepAtomicOrVolatileInst(irFunc *ir.Func, inst *ir.Inst, vals []uint64) error {
	if inst.Op == ir.OpVolatileLoad || inst.Op == ir.OpAtomicLoad {
		return interp.execLoadScalar(inst, vals, 0)
	}

	if inst.Op == ir.OpVolatileStore || inst.Op == ir.OpAtomicStore {
		valType := irFunc.Values[inst.Args[1]].Type

		return interp.storeScalar(vals[inst.Args[0]], 0, valType, vals[inst.Args[1]])
	}

	if inst.Op == ir.OpAtomicCmpXchg {
		return interp.execAtomicCmpXchg(inst, vals)
	}

	if inst.Op == ir.OpAtomicFence {
		return nil
	}

	return interp.execAtomicRmw(inst, vals)
}

func evalAtomicRmwOp(irOp ir.Op, oldVal, arg uint64) (uint64, bool) {
	if irOp == ir.OpAtomicRmwAdd {
		return oldVal + arg, true
	}

	if irOp == ir.OpAtomicRmwSub {
		return oldVal - arg, true
	}

	if irOp == ir.OpAtomicRmwAnd {
		return oldVal & arg, true
	}

	if irOp == ir.OpAtomicRmwOr {
		return oldVal | arg, true
	}

	if irOp == ir.OpAtomicRmwXor {
		return oldVal ^ arg, true
	}

	if irOp == ir.OpAtomicXchg {
		return arg, true
	}

	return 0, false
}

func (interp *irInterpreter) execAtomicRmw(inst *ir.Inst, vals []uint64) error {
	ptr := vals[inst.Args[0]]
	arg := maskTypeVal(inst.Type, vals[inst.Args[1]])

	oldVal, err := interp.loadScalar(ptr, 0, inst.Type)
	if err != nil {
		return err
	}

	newVal, ok := evalAtomicRmwOp(inst.Op, oldVal, arg)
	if !ok {
		return fmt.Errorf("%w: unexpected atomic RMW op %s", errInterpBadOp, inst.Op.String())
	}

	err = interp.storeScalar(ptr, 0, inst.Type, maskTypeVal(inst.Type, newVal))
	if err != nil {
		return err
	}

	vals[inst.Result] = oldVal

	return nil
}

func (interp *irInterpreter) execAtomicCmpXchg(inst *ir.Inst, vals []uint64) error {
	ptr := vals[inst.Args[0]]
	expected := maskTypeVal(inst.Type, vals[inst.Args[1]])
	desired := maskTypeVal(inst.Type, vals[inst.Args[2]])

	oldVal, err := interp.loadScalar(ptr, 0, inst.Type)
	if err != nil {
		return err
	}

	if oldVal == expected {
		err = interp.storeScalar(ptr, 0, inst.Type, desired)
		if err != nil {
			return err
		}
	}

	vals[inst.Result] = oldVal

	return nil
}

func (interp *irInterpreter) stepComputeOrCallInst(irFunc *ir.Func, inst *ir.Inst, vals []uint64) error {
	if inst.Op == ir.OpCall || inst.Op == ir.OpCallIndirect || inst.Op == ir.OpCallRuntime || inst.Op == ir.OpSyscall {
		return interp.execCallOrSyscall(inst, vals)
	}

	return interp.stepPureComputeInst(irFunc, inst, vals)
}

func (interp *irInterpreter) stepPureComputeInst(irFunc *ir.Func, inst *ir.Inst, vals []uint64) error {
	switch inst.Op {
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpSDiv, ir.OpUDiv, ir.OpSRem, ir.OpURem,
		ir.OpAnd, ir.OpOr, ir.OpXor, ir.OpShl, ir.OpLShr, ir.OpAShr, ir.OpBitNot:
		res, err := evalIntOp(inst.Op, inst.Type, inst.Args, vals)
		if err != nil {
			return err
		}

		vals[inst.Result] = res
	case ir.OpCheckedAdd, ir.OpCheckedSub, ir.OpCheckedMul:
		res, overflow := evalCheckedArithOp(inst.Op, inst.Type, inst.Signed, vals[inst.Args[0]], vals[inst.Args[1]])
		if overflow {
			interp.triggerTrap(inst.DataID)

			return nil
		}

		vals[inst.Result] = res
	case ir.OpFAdd, ir.OpFSub, ir.OpFMul, ir.OpFDiv, ir.OpFNeg:
		vals[inst.Result] = evalFloatOp(inst.Op, inst.Type, inst.Args, vals)
	case ir.OpICmp:
		vals[inst.Result] = evalICmpOp(inst.CmpPred, irFunc.Values[inst.Args[0]].Type, vals[inst.Args[0]], vals[inst.Args[1]])
	case ir.OpFCmp:
		vals[inst.Result] = evalFCmpOp(inst.CmpPred, irFunc.Values[inst.Args[0]].Type, vals[inst.Args[0]], vals[inst.Args[1]])
	case ir.OpZExt, ir.OpSExt, ir.OpTrunc,
		ir.OpBitCast, ir.OpSIToFP, ir.OpUIToFP, ir.OpFPToSI, ir.OpFPToUI, ir.OpFPExt, ir.OpFPTrunc:
		vals[inst.Result] = evalCastOp(inst.Op, irFunc.Values[inst.Args[0]].Type, inst.Type, vals[inst.Args[0]])
	case ir.OpInvalid, ir.OpConstInt, ir.OpConstFloat, ir.OpDataAddr, ir.OpGlobalAddr, ir.OpFuncAddr,
		ir.OpStackAddr, ir.OpCopy, ir.OpLoad, ir.OpStore,
		ir.OpVolatileLoad, ir.OpVolatileStore, ir.OpAtomicLoad, ir.OpAtomicStore,
		ir.OpAtomicRmwAdd, ir.OpAtomicRmwSub, ir.OpAtomicRmwAnd, ir.OpAtomicRmwOr,
		ir.OpAtomicRmwXor, ir.OpAtomicXchg, ir.OpAtomicCmpXchg, ir.OpAtomicFence,
		ir.OpMemCopy, ir.OpMemZero,
		ir.OpVLoad128, ir.OpVStore128, ir.OpVAddI32, ir.OpVSubI32, ir.OpVAddF64, ir.OpVMulF64,
		ir.OpVSplatI32, ir.OpVSplatF64, ir.OpVExtractLane,
		ir.OpCall, ir.OpCallIndirect, ir.OpCallRuntime, ir.OpSyscall,
		ir.OpTrap, ir.OpJump, ir.OpBranch, ir.OpSwitch, ir.OpReturn, ir.OpUnreachable:
		return fmt.Errorf("%w: unexpected op %s in block body", errInterpBadOp, inst.Op.String())
	}

	return nil
}

func (interp *irInterpreter) execCallOrSyscall(inst *ir.Inst, vals []uint64) error {
	if inst.Op == ir.OpCall {
		retVals, err := interp.callFunc(inst.Callee, gatherArgs(inst.Args, vals))
		if err != nil {
			return err
		}

		assignCallResults(inst, retVals, vals)

		return nil
	}

	if inst.Op == ir.OpCallIndirect {
		return interp.execCallIndirect(inst, vals)
	}

	if inst.Op == ir.OpCallRuntime {
		return interp.execRuntimeCall(inst, vals)
	}

	res, err := interp.execSyscall(gatherArgs(inst.Args, vals))
	if err != nil {
		return err
	}

	if inst.Result != ir.NoValueID {
		vals[inst.Result] = res
	}

	return nil
}

func (interp *irInterpreter) execCallIndirect(inst *ir.Inst, vals []uint64) error {
	regID, off := splitPtr(vals[inst.Args[0]])
	if int(regID) >= len(interp.regions) || !interp.regions[regID].isFunc || off != 0 {
		return fmt.Errorf("%w: invalid indirect callee pointer 0x%x", errInterpMemFault, vals[inst.Args[0]])
	}

	retVals, err := interp.callFunc(interp.regions[regID].funcID, gatherArgs(inst.Args[1:], vals))
	if err != nil {
		return err
	}

	assignCallResults(inst, retVals, vals)

	return nil
}

func (interp *irInterpreter) execRuntimeCall(inst *ir.Inst, vals []uint64) error {
	if inst.RuntimeSym == ir.RuntimeTrap {
		msg := ""

		const minTrapArgs = 2
		if len(inst.Args) >= minTrapArgs {
			slice, err := interp.readSlice(vals[inst.Args[0]], vals[inst.Args[1]])
			if err == nil {
				msg = string(slice)
			}
		}

		interp.trapped = true
		interp.trapMsg = msg

		return nil
	}

	return fmt.Errorf("%w: unknown runtime symbol `%s`", errInterpBadOp, inst.RuntimeSym)
}

func (interp *irInterpreter) execSyscall(args []uint64) (uint64, error) {
	interp.syscalls++

	if len(args) == 0 {
		return 0, fmt.Errorf("%w: syscall with no number", errInterpBadOp)
	}

	switch args[0] {
	case sysWrite:
		return interp.execSysWrite(args)
	case sysMmap:
		return interp.execSysMmap(args)
	case sysMunmap:
		return interp.execSysMunmap(args), nil
	case sysExit, sysExitGroup:
		interp.exited = true
		if len(args) >= 2 {
			interp.exitCode = u64ToSigned(args[1])
		}

		return 0, nil
	default:
		return 0, fmt.Errorf("%w: syscall %d", errInterpUnsupportedSyscall, args[0])
	}
}

func (interp *irInterpreter) execSysWrite(args []uint64) (uint64, error) {
	const minWriteArgs = 4
	if len(args) < minWriteArgs {
		return 0, fmt.Errorf("%w: write syscall needs 4 args", errInterpBadOp)
	}

	fileDesc := args[1]
	bufPtr := args[2]
	count := args[3]

	data, err := interp.readSlice(bufPtr, count)
	if err != nil {
		return 0, err
	}

	switch fileDesc {
	case 1:
		_, _ = interp.stdout.Write(data)
	case 2:
		_, _ = interp.stderr.Write(data)
	}

	return count, nil
}

func (interp *irInterpreter) execSysMmap(args []uint64) (uint64, error) {
	const minMmapArgs = 3
	if len(args) < minMmapArgs {
		return 0, fmt.Errorf("%w: mmap syscall needs length", errInterpBadOp)
	}

	size := max(args[2], 1)
	regID := interp.allocRegion(make([]byte, size), false, false, 0)

	return makeRegionPtr(regID), nil
}

func (interp *irInterpreter) execSysMunmap(args []uint64) uint64 {
	const minMunmapArgs = 2
	if len(args) >= minMunmapArgs {
		regID, _ := splitPtr(args[1])
		if int(regID) < len(interp.regions) {
			interp.regions[regID].freed = true
		}
	}

	return 0
}

func (interp *irInterpreter) stepTerm(
	irFunc *ir.Func,
	term *ir.Inst,
	vals []uint64,
	v128Vals map[ir.ValueID][2]uint64,
) (ir.BlockID, []uint64, bool, error) {
	interp.steps++
	if interp.steps > interpMaxSteps {
		return ir.NoBlockID, nil, false, errInterpStepLimit
	}

	switch term.Op {
	case ir.OpJump:
		applyEdgeArgs(irFunc, term.Target, term.TargetArgs, vals, v128Vals)

		return term.Target, nil, false, nil
	case ir.OpBranch:
		if vals[term.Args[0]] != 0 {
			applyEdgeArgs(irFunc, term.Target, term.TargetArgs, vals, v128Vals)

			return term.Target, nil, false, nil
		}

		applyEdgeArgs(irFunc, term.ElseTarget, term.ElseArgs, vals, v128Vals)

		return term.ElseTarget, nil, false, nil
	case ir.OpSwitch:
		return evalSwitchTerm(irFunc, term, vals), nil, false, nil
	case ir.OpReturn:
		ret := gatherArgs(term.Args, vals)

		return ir.NoBlockID, ret, true, nil
	case ir.OpTrap:
		interp.triggerTrap(term.DataID)

		return ir.NoBlockID, nil, true, nil
	case ir.OpUnreachable:
		return ir.NoBlockID, nil, false, errInterpUnreach
	case ir.OpInvalid, ir.OpConstInt, ir.OpConstFloat, ir.OpDataAddr, ir.OpGlobalAddr, ir.OpFuncAddr,
		ir.OpStackAddr, ir.OpCopy, ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpSDiv, ir.OpUDiv, ir.OpSRem,
		ir.OpURem, ir.OpAnd, ir.OpOr, ir.OpXor, ir.OpShl, ir.OpLShr, ir.OpAShr, ir.OpBitNot,
		ir.OpCheckedAdd, ir.OpCheckedSub, ir.OpCheckedMul, ir.OpFAdd, ir.OpFSub, ir.OpFMul, ir.OpFDiv,
		ir.OpFNeg, ir.OpICmp, ir.OpFCmp, ir.OpLoad, ir.OpStore,
		ir.OpVolatileLoad, ir.OpVolatileStore, ir.OpAtomicLoad, ir.OpAtomicStore,
		ir.OpAtomicRmwAdd, ir.OpAtomicRmwSub, ir.OpAtomicRmwAnd, ir.OpAtomicRmwOr,
		ir.OpAtomicRmwXor, ir.OpAtomicXchg, ir.OpAtomicCmpXchg, ir.OpAtomicFence,
		ir.OpMemCopy, ir.OpMemZero, ir.OpZExt,
		ir.OpSExt, ir.OpTrunc,
		ir.OpBitCast, ir.OpSIToFP, ir.OpUIToFP, ir.OpFPToSI, ir.OpFPToUI, ir.OpFPExt, ir.OpFPTrunc,
		ir.OpVLoad128, ir.OpVStore128, ir.OpVAddI32, ir.OpVSubI32, ir.OpVAddF64, ir.OpVMulF64,
		ir.OpVSplatI32, ir.OpVSplatF64, ir.OpVExtractLane,
		ir.OpCall, ir.OpCallIndirect, ir.OpCallRuntime, ir.OpSyscall:
		return ir.NoBlockID, nil, false, fmt.Errorf("%w: invalid terminator %s", errInterpBadOp, term.Op.String())
	}

	return ir.NoBlockID, nil, false, fmt.Errorf("%w: invalid terminator %s", errInterpBadOp, term.Op.String())
}

func evalSwitchTerm(irFunc *ir.Func, term *ir.Inst, vals []uint64) ir.BlockID {
	scrut := maskTypeVal(irFunc.Values[term.Args[0]].Type, vals[term.Args[0]])
	for _, sc := range term.SwitchCases {
		if sc.Value == scrut {
			return sc.Target
		}
	}

	return term.Target
}

func (interp *irInterpreter) triggerTrap(dataID ir.DataID) {
	interp.trapped = true
	if int(dataID) < len(interp.mod.ReadOnlyData) {
		interp.trapMsg = string(interp.mod.ReadOnlyData[dataID].Bytes)
	}
}

func applyEdgeArgs(
	irFunc *ir.Func,
	target ir.BlockID,
	edgeArgs []ir.ValueID,
	vals []uint64,
	v128Vals map[ir.ValueID][2]uint64,
) {
	snap := make([]uint64, len(edgeArgs))
	snapV128 := make([][2]uint64, len(edgeArgs))

	for idx, argID := range edgeArgs {
		snap[idx] = vals[argID]

		if irFunc.Values[argID].Type == ir.TypeV128 {
			snapV128[idx] = v128Vals[argID]
		}
	}

	params := irFunc.Blocks[target].Params
	for idx, paramID := range params {
		typ := irFunc.Values[paramID].Type
		if typ == ir.TypeV128 {
			v128Vals[paramID] = snapV128[idx]
		} else {
			vals[paramID] = maskTypeVal(typ, snap[idx])
		}
	}
}

func gatherArgs(argIDs []ir.ValueID, vals []uint64) []uint64 {
	out := make([]uint64, len(argIDs))
	for idx, id := range argIDs {
		out[idx] = vals[id]
	}

	return out
}

func assignCallResults(inst *ir.Inst, retVals, vals []uint64) {
	if inst.Result == ir.NoValueID || len(retVals) == 0 {
		return
	}

	vals[inst.Result] = retVals[0]

	for idx, extraID := range inst.ExtraResults {
		if idx+1 < len(retVals) {
			vals[extraID] = retVals[idx+1]
		}
	}
}

func (interp *irInterpreter) resolveMemRange(ptr, addOff, size uint64, write bool) ([]byte, error) {
	if size == 0 {
		return nil, nil
	}

	regID, off := splitPtr(ptr)
	if regID == 0 || int(regID) >= len(interp.regions) {
		return nil, fmt.Errorf("%w: invalid pointer region %d (ptr=0x%x)", errInterpMemFault, regID, ptr)
	}

	reg := &interp.regions[regID]

	err := checkRegionAccess(reg, regID, write)
	if err != nil {
		return nil, err
	}

	start := off + addOff
	if start < off || start > uint64(len(reg.data)) || size > uint64(len(reg.data))-start {
		return nil, fmt.Errorf(
			"%w: out-of-bounds memory access region %d [%d..%d) (len=%d)",
			errInterpMemFault, regID, start, start+size, len(reg.data),
		)
	}

	return reg.data[start : start+size], nil
}

func checkRegionAccess(reg *memRegion, regID uint32, write bool) error {
	if reg.freed || reg.isFunc {
		return fmt.Errorf("%w: use-after-free or function pointer deref (region %d)", errInterpMemFault, regID)
	}

	if write && reg.readOnly {
		return fmt.Errorf("%w: write to read-only region %d", errInterpMemFault, regID)
	}

	return nil
}

func (interp *irInterpreter) readSlice(ptr, size uint64) ([]byte, error) {
	return interp.resolveMemRange(ptr, 0, size, false)
}

func (interp *irInterpreter) loadScalar(ptr, offset uint64, typ ir.Type) (uint64, error) {
	size := typ.ByteSize()

	buf, err := interp.resolveMemRange(ptr, offset, size, false)
	if err != nil {
		return 0, err
	}

	const (
		size1 = 1
		size2 = 2
		size4 = 4
		size8 = 8
	)

	switch size {
	case size1:
		return uint64(buf[0]), nil
	case size2:
		return uint64(binary.LittleEndian.Uint16(buf)), nil
	case size4:
		return uint64(binary.LittleEndian.Uint32(buf)), nil
	case size8:
		return binary.LittleEndian.Uint64(buf), nil
	default:
		return 0, fmt.Errorf("%w: load unsupported size %d", errInterpBadOp, size)
	}
}

func (interp *irInterpreter) storeScalar(ptr, offset uint64, typ ir.Type, val uint64) error {
	size := typ.ByteSize()

	buf, err := interp.resolveMemRange(ptr, offset, size, true)
	if err != nil {
		return err
	}

	const (
		size1 = 1
		size2 = 2
		size4 = 4
		size8 = 8
	)

	switch size {
	case size1:
		buf[0] = byte(val & maskU8)
	case size2:
		binary.LittleEndian.PutUint16(buf, uint16(val&maskU16))
	case size4:
		binary.LittleEndian.PutUint32(buf, uint32(val&maskU32))
	case size8:
		binary.LittleEndian.PutUint64(buf, val)
	default:
		return fmt.Errorf("%w: store unsupported size %d", errInterpBadOp, size)
	}

	return nil
}

func (interp *irInterpreter) execMemCopy(dstPtr, srcPtr, size uint64) error {
	if size == 0 {
		return nil
	}

	srcBuf, err := interp.resolveMemRange(srcPtr, 0, size, false)
	if err != nil {
		return err
	}

	dstBuf, err := interp.resolveMemRange(dstPtr, 0, size, true)
	if err != nil {
		return err
	}

	copy(dstBuf, srcBuf)

	return nil
}

func (interp *irInterpreter) execMemZero(dstPtr, size uint64) error {
	if size == 0 {
		return nil
	}

	dstBuf, err := interp.resolveMemRange(dstPtr, 0, size, true)
	if err != nil {
		return err
	}

	clear(dstBuf)

	return nil
}

func maskTypeVal(typ ir.Type, val uint64) uint64 {
	switch typ {
	case ir.TypeI8:
		return val & maskU8
	case ir.TypeI16:
		return val & maskU16
	case ir.TypeI32, ir.TypeF32:
		return val & maskU32
	case ir.TypeI64, ir.TypeF64, ir.TypePtr:
		return val
	case ir.TypeVoid, ir.TypeV128:
		return 0
	default:
		return val
	}
}

func signExtendVal(typ ir.Type, val uint64) int64 {
	switch typ {
	case ir.TypeI8:
		masked := val & maskU8
		if masked&signBit8 != 0 {
			return u64ToSigned(masked | ^maskU8)
		}

		return int64(masked)
	case ir.TypeI16:
		masked := val & maskU16
		if masked&signBit16 != 0 {
			return u64ToSigned(masked | ^maskU16)
		}

		return int64(masked)
	case ir.TypeI32:
		masked := val & maskU32
		if masked&signBit32 != 0 {
			return u64ToSigned(masked | ^maskU32)
		}

		return int64(masked)
	case ir.TypeI64, ir.TypePtr, ir.TypeVoid, ir.TypeF32, ir.TypeF64, ir.TypeV128:
		return u64ToSigned(val)
	default:
		return u64ToSigned(val)
	}
}

func shiftMaskForType(typ ir.Type) uint64 {
	if typ == ir.TypeI64 || typ == ir.TypePtr {
		return shiftMask64
	}

	return shiftMask32
}

func evalIntOp(irOp ir.Op, typ ir.Type, args []ir.ValueID, vals []uint64) (uint64, error) {
	if irOp == ir.OpBitNot {
		return maskTypeVal(typ, ^vals[args[0]]), nil
	}

	lhs := maskTypeVal(typ, vals[args[0]])
	rhs := vals[args[1]]

	if irOp == ir.OpSDiv || irOp == ir.OpSRem {
		return evalSignedDivRem(irOp, typ, lhs, rhs)
	}

	if irOp == ir.OpUDiv || irOp == ir.OpURem {
		return evalUnsignedDivRem(irOp, typ, lhs, rhs)
	}

	return evalSimpleIntOp(irOp, typ, lhs, rhs)
}

func evalSimpleIntOp(irOp ir.Op, typ ir.Type, lhs, rhs uint64) (uint64, error) {
	if irOp == ir.OpShl || irOp == ir.OpLShr || irOp == ir.OpAShr {
		return evalShiftIntOp(irOp, typ, lhs, rhs), nil
	}

	return evalArithBitIntOp(irOp, typ, lhs, rhs)
}

func evalArithBitIntOp(irOp ir.Op, typ ir.Type, lhs, rhs uint64) (uint64, error) {
	switch irOp {
	case ir.OpAdd:
		return maskTypeVal(typ, lhs+rhs), nil
	case ir.OpSub:
		return maskTypeVal(typ, lhs-rhs), nil
	case ir.OpMul:
		return maskTypeVal(typ, lhs*rhs), nil
	case ir.OpAnd:
		return maskTypeVal(typ, lhs&rhs), nil
	case ir.OpOr:
		return maskTypeVal(typ, lhs|rhs), nil
	case ir.OpXor:
		return maskTypeVal(typ, lhs^rhs), nil
	case ir.OpInvalid, ir.OpConstInt, ir.OpConstFloat, ir.OpDataAddr, ir.OpGlobalAddr, ir.OpFuncAddr,
		ir.OpStackAddr, ir.OpCopy, ir.OpSDiv, ir.OpUDiv, ir.OpSRem, ir.OpURem, ir.OpShl, ir.OpLShr, ir.OpAShr, ir.OpBitNot,
		ir.OpCheckedAdd, ir.OpCheckedSub, ir.OpCheckedMul, ir.OpFAdd, ir.OpFSub, ir.OpFMul, ir.OpFDiv,
		ir.OpFNeg, ir.OpICmp, ir.OpFCmp, ir.OpLoad, ir.OpStore,
		ir.OpVolatileLoad, ir.OpVolatileStore, ir.OpAtomicLoad, ir.OpAtomicStore,
		ir.OpAtomicRmwAdd, ir.OpAtomicRmwSub, ir.OpAtomicRmwAnd, ir.OpAtomicRmwOr,
		ir.OpAtomicRmwXor, ir.OpAtomicXchg, ir.OpAtomicCmpXchg, ir.OpAtomicFence,
		ir.OpMemCopy, ir.OpMemZero, ir.OpZExt,
		ir.OpSExt, ir.OpTrunc,
		ir.OpBitCast, ir.OpSIToFP, ir.OpUIToFP, ir.OpFPToSI, ir.OpFPToUI, ir.OpFPExt, ir.OpFPTrunc,
		ir.OpVLoad128, ir.OpVStore128, ir.OpVAddI32, ir.OpVSubI32, ir.OpVAddF64, ir.OpVMulF64,
		ir.OpVSplatI32, ir.OpVSplatF64, ir.OpVExtractLane,
		ir.OpCall, ir.OpCallIndirect, ir.OpCallRuntime, ir.OpSyscall, ir.OpTrap,
		ir.OpJump, ir.OpBranch, ir.OpSwitch, ir.OpReturn, ir.OpUnreachable:
		return 0, fmt.Errorf("%w: unexpected int op %s", errInterpBadOp, irOp.String())
	}

	return 0, fmt.Errorf("%w: unexpected int op %s", errInterpBadOp, irOp.String())
}

func evalShiftIntOp(irOp ir.Op, typ ir.Type, lhs, rhs uint64) uint64 {
	shift := rhs & shiftMaskForType(typ)
	if irOp == ir.OpShl {
		return maskTypeVal(typ, lhs<<shift)
	}

	if irOp == ir.OpLShr {
		return maskTypeVal(typ, lhs>>shift)
	}

	sLHS := signExtendVal(typ, lhs)

	return maskTypeVal(typ, signedToU64(sLHS>>shift))
}

func evalUnsignedDivRem(irOp ir.Op, typ ir.Type, lhs, rhs uint64) (uint64, error) {
	rhsMasked := maskTypeVal(typ, rhs)
	if rhsMasked == 0 {
		return 0, fmt.Errorf("%w: unsigned division by zero", errInterpBadOp)
	}

	if irOp == ir.OpUDiv {
		return maskTypeVal(typ, lhs/rhsMasked), nil
	}

	return maskTypeVal(typ, lhs%rhsMasked), nil
}

func evalSignedDivRem(irOp ir.Op, typ ir.Type, lhs, rhs uint64) (uint64, error) {
	sLHS := signExtendVal(typ, lhs)
	sRHS := signExtendVal(typ, rhs)

	if sRHS == 0 {
		return 0, fmt.Errorf("%w: signed division by zero", errInterpBadOp)
	}

	if irOp == ir.OpSDiv {
		return maskTypeVal(typ, signedToU64(sLHS/sRHS)), nil
	}

	return maskTypeVal(typ, signedToU64(sLHS%sRHS)), nil
}

func evalCheckedArithOp(irOp ir.Op, typ ir.Type, signed bool, rawL, rawR uint64) (uint64, bool) {
	if !signed {
		return evalCheckedUnsigned(irOp, typ, maskTypeVal(typ, rawL), maskTypeVal(typ, rawR))
	}

	return evalCheckedSigned(irOp, typ, signExtendVal(typ, rawL), signExtendVal(typ, rawR))
}

func evalCheckedUnsigned(irOp ir.Op, typ ir.Type, lhs, rhs uint64) (uint64, bool) {
	maxVal := maxUnsignedForType(typ)

	if irOp == ir.OpCheckedAdd {
		res := lhs + rhs

		return maskTypeVal(typ, res), res < lhs || res > maxVal
	}

	if irOp == ir.OpCheckedSub {
		res := lhs - rhs

		return maskTypeVal(typ, res), lhs < rhs
	}

	if irOp == ir.OpCheckedMul {
		if lhs == 0 || rhs == 0 {
			return 0, false
		}

		res := lhs * rhs
		overflow := res/lhs != rhs || res > maxVal

		return maskTypeVal(typ, res), overflow
	}

	return 0, true
}

func evalCheckedSigned(irOp ir.Op, typ ir.Type, lhs, rhs int64) (uint64, bool) {
	minVal, maxVal := signedBoundsForType(typ)

	if irOp == ir.OpCheckedAdd {
		return evalCheckedSignedAdd(typ, lhs, rhs, minVal, maxVal)
	}

	if irOp == ir.OpCheckedSub {
		return evalCheckedSignedSub(typ, lhs, rhs, minVal, maxVal)
	}

	return evalCheckedSignedMul(typ, lhs, rhs, minVal, maxVal)
}

func evalCheckedSignedAdd(typ ir.Type, lhs, rhs, minVal, maxVal int64) (uint64, bool) {
	if (rhs > 0 && lhs > maxVal-rhs) || (rhs < 0 && lhs < minVal-rhs) {
		return 0, true
	}

	return maskTypeVal(typ, signedToU64(lhs+rhs)), false
}

func evalCheckedSignedSub(typ ir.Type, lhs, rhs, minVal, maxVal int64) (uint64, bool) {
	if (rhs < 0 && lhs > maxVal+rhs) || (rhs > 0 && lhs < minVal+rhs) {
		return 0, true
	}

	return maskTypeVal(typ, signedToU64(lhs-rhs)), false
}

func evalCheckedSignedMul(typ ir.Type, lhs, rhs, minVal, maxVal int64) (uint64, bool) {
	if lhs == 0 || rhs == 0 {
		return 0, false
	}

	if (lhs == -1 && rhs == math.MinInt64) || (rhs == -1 && lhs == math.MinInt64) {
		return 0, true
	}

	res := lhs * rhs
	if res/lhs != rhs || res < minVal || res > maxVal {
		return 0, true
	}

	return maskTypeVal(typ, signedToU64(res)), false
}

func maxUnsignedForType(typ ir.Type) uint64 {
	switch typ {
	case ir.TypeI8:
		return math.MaxUint8
	case ir.TypeI16:
		return math.MaxUint16
	case ir.TypeI32:
		return math.MaxUint32
	case ir.TypeVoid, ir.TypeI64, ir.TypeF32, ir.TypeF64, ir.TypePtr, ir.TypeV128:
		return math.MaxUint64
	default:
		return math.MaxUint64
	}
}

func signedBoundsForType(typ ir.Type) (int64, int64) {
	switch typ {
	case ir.TypeI8:
		return math.MinInt8, math.MaxInt8
	case ir.TypeI16:
		return math.MinInt16, math.MaxInt16
	case ir.TypeI32:
		return math.MinInt32, math.MaxInt32
	case ir.TypeVoid, ir.TypeI64, ir.TypeF32, ir.TypeF64, ir.TypePtr, ir.TypeV128:
		return math.MinInt64, math.MaxInt64
	default:
		return math.MinInt64, math.MaxInt64
	}
}

func evalFloatOp(irOp ir.Op, typ ir.Type, args []ir.ValueID, vals []uint64) uint64 {
	if typ == ir.TypeF32 {
		return evalFloat32Op(irOp, args, vals)
	}

	return evalFloat64Op(irOp, args, vals)
}

func evalFloat32Op(irOp ir.Op, args []ir.ValueID, vals []uint64) uint64 {
	lhs := math.Float32frombits(uint32(vals[args[0]] & maskU32))
	if irOp == ir.OpFNeg {
		return uint64(math.Float32bits(-lhs))
	}

	rhs := math.Float32frombits(uint32(vals[args[1]] & maskU32))

	if irOp == ir.OpFAdd {
		return uint64(math.Float32bits(lhs + rhs))
	}

	if irOp == ir.OpFSub {
		return uint64(math.Float32bits(lhs - rhs))
	}

	if irOp == ir.OpFMul {
		return uint64(math.Float32bits(lhs * rhs))
	}

	if irOp == ir.OpFDiv {
		return uint64(math.Float32bits(lhs / rhs))
	}

	return 0
}

func evalFloat64Op(irOp ir.Op, args []ir.ValueID, vals []uint64) uint64 {
	lhs := math.Float64frombits(vals[args[0]])
	if irOp == ir.OpFNeg {
		return math.Float64bits(-lhs)
	}

	rhs := math.Float64frombits(vals[args[1]])

	if irOp == ir.OpFAdd {
		return math.Float64bits(lhs + rhs)
	}

	if irOp == ir.OpFSub {
		return math.Float64bits(lhs - rhs)
	}

	if irOp == ir.OpFMul {
		return math.Float64bits(lhs * rhs)
	}

	if irOp == ir.OpFDiv {
		return math.Float64bits(lhs / rhs)
	}

	return 0
}

func evalICmpOp(pred ir.CmpPred, typ ir.Type, rawL, rawR uint64) uint64 {
	unsignedL := maskTypeVal(typ, rawL)
	unsignedR := maskTypeVal(typ, rawR)
	signedL := signExtendVal(typ, rawL)
	signedR := signExtendVal(typ, rawR)

	matched := evalICmpPred(pred, unsignedL, unsignedR, signedL, signedR)
	if matched {
		return 1
	}

	return 0
}

func evalICmpPred(pred ir.CmpPred, unsignedL, unsignedR uint64, signedL, signedR int64) bool {
	if pred == ir.CmpEq {
		return unsignedL == unsignedR
	}

	if pred == ir.CmpNe {
		return unsignedL != unsignedR
	}

	return evalICmpOrderPred(pred, unsignedL, unsignedR, signedL, signedR)
}

func evalICmpOrderPred(pred ir.CmpPred, unsignedL, unsignedR uint64, signedL, signedR int64) bool {
	switch pred {
	case ir.CmpSLt:
		return signedL < signedR
	case ir.CmpSLe:
		return signedL <= signedR
	case ir.CmpSGt:
		return signedL > signedR
	case ir.CmpSGe:
		return signedL >= signedR
	case ir.CmpULt:
		return unsignedL < unsignedR
	case ir.CmpULe:
		return unsignedL <= unsignedR
	case ir.CmpUGt:
		return unsignedL > unsignedR
	case ir.CmpUGe:
		return unsignedL >= unsignedR
	case ir.CmpEq, ir.CmpNe:
		return false
	}

	return false
}

func evalFCmpOp(pred ir.CmpPred, typ ir.Type, rawL, rawR uint64) uint64 {
	var (
		lhs float64
		rhs float64
	)

	if typ == ir.TypeF32 {
		lhs = float64(math.Float32frombits(uint32(rawL & maskU32)))
		rhs = float64(math.Float32frombits(uint32(rawR & maskU32)))
	} else {
		lhs = math.Float64frombits(rawL)
		rhs = math.Float64frombits(rawR)
	}

	matched := evalFCmpPred(pred, lhs, rhs)
	if matched {
		return 1
	}

	return 0
}

func evalFCmpPred(pred ir.CmpPred, lhs, rhs float64) bool {
	switch pred {
	case ir.CmpEq:
		return lhs == rhs
	case ir.CmpNe:
		return lhs != rhs
	case ir.CmpSLt, ir.CmpULt:
		return lhs < rhs
	case ir.CmpSLe, ir.CmpULe:
		return lhs <= rhs
	case ir.CmpSGt, ir.CmpUGt:
		return lhs > rhs
	case ir.CmpSGe, ir.CmpUGe:
		return lhs >= rhs
	}

	return false
}

func evalCastOp(irOp ir.Op, srcType, dstType ir.Type, raw uint64) uint64 {
	if irOp == ir.OpZExt {
		return maskTypeVal(dstType, maskTypeVal(srcType, raw))
	}

	if irOp == ir.OpSExt {
		return maskTypeVal(dstType, signedToU64(signExtendVal(srcType, raw)))
	}

	if irOp == ir.OpBitCast || irOp == ir.OpTrunc {
		return maskTypeVal(dstType, raw)
	}

	return evalFloatCastOp(irOp, srcType, dstType, raw)
}

func evalFloatCastOp(irOp ir.Op, srcType, dstType ir.Type, raw uint64) uint64 {
	if irOp == ir.OpSIToFP {
		sval := signExtendVal(srcType, raw)
		if dstType == ir.TypeF32 {
			return uint64(math.Float32bits(float32(sval)))
		}

		return math.Float64bits(float64(sval))
	}

	if irOp == ir.OpUIToFP {
		uval := maskTypeVal(srcType, raw)
		if dstType == ir.TypeF32 {
			return uint64(math.Float32bits(float32(uval)))
		}

		return math.Float64bits(float64(uval))
	}

	return evalFloatToIntOrWidthCast(irOp, srcType, dstType, raw)
}

func evalFloatToIntOrWidthCast(irOp ir.Op, srcType, dstType ir.Type, raw uint64) uint64 {
	fval := math.Float64frombits(raw)
	if srcType == ir.TypeF32 {
		fval = float64(math.Float32frombits(uint32(raw & maskU32)))
	}

	if irOp == ir.OpFPExt {
		return math.Float64bits(fval)
	}

	if irOp == ir.OpFPTrunc {
		return uint64(math.Float32bits(float32(fval)))
	}

	if irOp == ir.OpFPToSI {
		return maskTypeVal(dstType, signedToU64(int64(fval)))
	}

	return maskTypeVal(dstType, uint64(fval))
}

func moduleHasExternFuncs(mod *ir.Module) bool {
	for _, irFunc := range mod.Funcs {
		if irFunc != nil && irFunc.IsExtern {
			return true
		}
	}

	return false
}

func moduleEntryNeedsArgs(mod *ir.Module) bool {
	if int(mod.EntryFunc) >= len(mod.Funcs) {
		return false
	}

	entryFunc := mod.Funcs[mod.EntryFunc]
	if entryFunc == nil || int(entryFunc.EntryBlock) >= len(entryFunc.Blocks) {
		return false
	}

	return len(entryFunc.Blocks[entryFunc.EntryBlock].Params) != 0
}

func compareExecResults(t *testing.T, label string, unopt, opt execResult) {
	t.Helper()

	if unopt.Stdout != opt.Stdout {
		t.Fatalf("%s: stdout mismatch between OptNone and OptRelease:\nunopt=%q\n  opt=%q", label, unopt.Stdout, opt.Stdout)
	}

	if unopt.Stderr != opt.Stderr {
		t.Fatalf("%s: stderr mismatch:\nunopt=%q\n  opt=%q", label, unopt.Stderr, opt.Stderr)
	}

	if unopt.Trapped != opt.Trapped || unopt.TrapMsg != opt.TrapMsg {
		t.Fatalf(
			"%s: trap mismatch: unopt=(%v,%q) opt=(%v,%q)",
			label, unopt.Trapped, unopt.TrapMsg, opt.Trapped, opt.TrapMsg,
		)
	}

	if unopt.ExitCode != opt.ExitCode {
		t.Fatalf("%s: exit code mismatch: unopt=%d opt=%d", label, unopt.ExitCode, opt.ExitCode)
	}
}

func TestTranslationValidationHelloWorld(t *testing.T) {
	t.Parallel()

	semaProg := analyzeHelloForIR(t)

	unit, err := mono.Collect(semaProg)
	if err != nil {
		t.Fatalf("mono.Collect: %v", err)
	}

	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	for _, mode := range []mir.BuildMode{mir.ModeDebug, mir.ModeReleaseSafe, mir.ModeReleaseFast} {
		verifyHelloMode(t, unit, engine, mode)
	}
}

func verifyHelloMode(t *testing.T, unit *mono.Unit, engine *layout.Engine, mode mir.BuildMode) {
	t.Helper()

	mirProg, buildErr := mir.Build(unit, engine, mode)
	if buildErr != nil {
		t.Fatalf("mode %s mir.Build: %v", mode.String(), buildErr)
	}

	unoptMod, lowerErr := ir.LowerFromMIR(mirProg, engine)
	if lowerErr != nil {
		t.Fatalf("mode %s lower unopt: %v", mode.String(), lowerErr)
	}

	optMod, lowerOptErr := ir.LowerFromMIR(mirProg, engine)
	if lowerOptErr != nil {
		t.Fatalf("mode %s lower opt: %v", mode.String(), lowerOptErr)
	}

	verifyErr := ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
	if verifyErr != nil {
		t.Fatalf("mode %s OptimizeAndVerifyPerPass: %v", mode.String(), verifyErr)
	}

	unoptRes, runErr := newIRInterpreter(unoptMod).run()
	if runErr != nil {
		t.Fatalf("mode %s interp unopt: %v", mode.String(), runErr)
	}

	optRes, runOptErr := newIRInterpreter(optMod).run()
	if runOptErr != nil {
		t.Fatalf("mode %s interp opt: %v", mode.String(), runOptErr)
	}

	compareExecResults(t, mode.String(), unoptRes, optRes)

	if !strings.Contains(optRes.Stdout, "hello world") {
		t.Fatalf("mode %s: expected hello world stdout, got %q", mode.String(), optRes.Stdout)
	}
}
