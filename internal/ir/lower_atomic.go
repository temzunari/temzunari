package ir

import (
	"fmt"

	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/sema"
)

func isAtomicOrVolatileBuiltin(kind sema.BuiltinID) bool {
	switch kind {
	case sema.BuiltinVolatileLoad, sema.BuiltinVolatileStore,
		sema.BuiltinAtomicLoad, sema.BuiltinAtomicStore,
		sema.BuiltinAtomicRmwAdd, sema.BuiltinAtomicRmwSub,
		sema.BuiltinAtomicRmwAnd, sema.BuiltinAtomicRmwOr,
		sema.BuiltinAtomicRmwXor, sema.BuiltinAtomicXchg,
		sema.BuiltinAtomicCmpXchg, sema.BuiltinAtomicFence:
		return true
	case sema.BuiltinNone, sema.BuiltinLen, sema.BuiltinSizeOf, sema.BuiltinAlignOf,
		sema.BuiltinSyscall0, sema.BuiltinSyscall1, sema.BuiltinSyscall2, sema.BuiltinSyscall3,
		sema.BuiltinSyscall4, sema.BuiltinSyscall5, sema.BuiltinSyscall6,
		sema.BuiltinSlicePtr, sema.BuiltinSliceFromRaw, sema.BuiltinTrap,
		sema.BuiltinIntTryFrom, sema.BuiltinIntTruncate, sema.BuiltinIntBitCast,
		sema.BuiltinIntWrappingAdd, sema.BuiltinIntWrappingSub, sema.BuiltinIntWrappingMul,
		sema.BuiltinIntSaturatingAdd, sema.BuiltinIntSaturatingSub,
		sema.BuiltinIntCheckedAdd, sema.BuiltinIntCheckedSub, sema.BuiltinIntCheckedMul,
		sema.BuiltinPrimCompare, sema.BuiltinPrimEq, sema.BuiltinMultiFromSingle,
		sema.BuiltinPtrFromAddr, sema.BuiltinPtrToAddr, sema.BuiltinTypeInfo,
		sema.BuiltinF64ToBits, sema.BuiltinF64FromBits, sema.BuiltinF32ToBits, sema.BuiltinF32FromBits,
		sema.BuiltinF64ToU64, sema.BuiltinF64ToI64, sema.BuiltinF64FromU64, sema.BuiltinF64FromI64,
		sema.BuiltinF64FromF32, sema.BuiltinF32FromF64,
		sema.BuiltinUnsafeCellNew, sema.BuiltinUnsafeCellGet, sema.BuiltinUnsafeCellIntoInner:
		return false
	}

	return false
}

func atomicRmwOpForBuiltin(kind sema.BuiltinID) (Op, bool) {
	if kind == sema.BuiltinAtomicRmwAdd {
		return OpAtomicRmwAdd, true
	}

	if kind == sema.BuiltinAtomicRmwSub {
		return OpAtomicRmwSub, true
	}

	if kind == sema.BuiltinAtomicRmwAnd {
		return OpAtomicRmwAnd, true
	}

	if kind == sema.BuiltinAtomicRmwOr {
		return OpAtomicRmwOr, true
	}

	if kind == sema.BuiltinAtomicRmwXor {
		return OpAtomicRmwXor, true
	}

	if kind == sema.BuiltinAtomicXchg {
		return OpAtomicXchg, true
	}

	return OpInvalid, false
}

func (lowerer *funcLowerer) lowerBuiltinAtomicOrVolatile(term mir.Terminator, irBB BlockID) error {
	rmwOp, isRmw := atomicRmwOpForBuiltin(term.Builtin)
	if isRmw {
		return lowerer.lowerBuiltinAtomicRmw(term, irBB, rmwOp)
	}

	if term.Builtin == sema.BuiltinVolatileLoad {
		return lowerer.lowerBuiltinVolatileOrAtomicLoad(term, irBB, false)
	}

	if term.Builtin == sema.BuiltinVolatileStore {
		return lowerer.lowerBuiltinVolatileOrAtomicStore(term, irBB, false)
	}

	if term.Builtin == sema.BuiltinAtomicLoad {
		return lowerer.lowerBuiltinVolatileOrAtomicLoad(term, irBB, true)
	}

	if term.Builtin == sema.BuiltinAtomicStore {
		return lowerer.lowerBuiltinVolatileOrAtomicStore(term, irBB, true)
	}

	if term.Builtin == sema.BuiltinAtomicCmpXchg {
		return lowerer.lowerBuiltinAtomicCmpXchg(term, irBB)
	}

	if term.Builtin == sema.BuiltinAtomicFence {
		return lowerer.lowerBuiltinAtomicFence(term, irBB)
	}

	return fmt.Errorf("%w: atomic/volatile builtin `%s`", ErrUnsupportedMIR, term.Builtin.String())
}

func (lowerer *funcLowerer) resolveAtomicElemIRType(term mir.Terminator) (Type, error) {
	if len(term.TypeArgs) == 0 {
		return TypeVoid, fmt.Errorf("%w: atomic/volatile builtin missing type argument", ErrInvariant)
	}

	cls, parts, err := classifyType(term.TypeArgs[0], lowerer.layouts)
	if err != nil {
		return TypeVoid, err
	}

	if cls != classScalar || len(parts) != 1 {
		return TypeVoid, fmt.Errorf(
			"%w: atomic/volatile operation requires scalar type, got %s",
			ErrUnsupportedMIR, term.TypeArgs[0].String(),
		)
	}

	return parts[0], nil
}

func (lowerer *funcLowerer) resolveOrderOperand(op mir.Operand, irBB BlockID) uint64 {
	vals, err := lowerer.lowerOperand(op, irBB)
	if err != nil || len(vals) != 1 {
		return uint64(OrderSeqCst)
	}

	val := lowerer.fn.Values[vals[0]]
	if !val.IsParam && val.DefInst != NoInstID && int(val.DefInst) < len(lowerer.fn.Insts) {
		def := &lowerer.fn.Insts[val.DefInst]
		if def.Op == OpConstInt && def.ImmInt <= uint64(OrderSeqCst) {
			return def.ImmInt
		}
	}

	return uint64(OrderSeqCst)
}

func (lowerer *funcLowerer) lowerBuiltinVolatileOrAtomicLoad(
	term mir.Terminator,
	irBB BlockID,
	isAtomic bool,
) error {
	wantArgs := 1
	if isAtomic {
		wantArgs = 2
	}

	if len(term.Args) != wantArgs {
		return fmt.Errorf("%w: load builtin expects %d argument(s)", ErrInvariant, wantArgs)
	}

	elemType, err := lowerer.resolveAtomicElemIRType(term)
	if err != nil {
		return err
	}

	ptrVals, err := lowerer.lowerOperand(term.Args[0], irBB)
	if err != nil || len(ptrVals) != 1 {
		return fmt.Errorf("%w: load builtin pointer operand", ErrInvariant)
	}

	loadOp := OpVolatileLoad
	order := uint64(0)

	if isAtomic {
		loadOp = OpAtomicLoad
		order = lowerer.resolveOrderOperand(term.Args[1], irBB)
	}

	res := lowerer.fn.NewValue(elemType, irBB, NoInstID)
	inst := newInst(loadOp, elemType, res, []ValueID{ptrVals[0]})
	inst.ImmInt = order
	lowerer.fn.AppendInst(irBB, inst)

	if term.HasDst {
		return lowerer.writePlace(term.Dst, []ValueID{res}, irBB)
	}

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinVolatileOrAtomicStore(
	term mir.Terminator,
	irBB BlockID,
	isAtomic bool,
) error {
	wantArgs := 2
	if isAtomic {
		wantArgs = 3
	}

	if len(term.Args) != wantArgs {
		return fmt.Errorf("%w: store builtin expects %d argument(s)", ErrInvariant, wantArgs)
	}

	ptrVals, err := lowerer.lowerOperand(term.Args[0], irBB)
	if err != nil || len(ptrVals) != 1 {
		return fmt.Errorf("%w: store builtin pointer operand", ErrInvariant)
	}

	valVals, err := lowerer.lowerOperand(term.Args[1], irBB)
	if err != nil || len(valVals) != 1 {
		return fmt.Errorf("%w: store builtin value operand", ErrInvariant)
	}

	storeOp := OpVolatileStore
	order := uint64(0)

	if isAtomic {
		storeOp = OpAtomicStore
		order = lowerer.resolveOrderOperand(term.Args[2], irBB)
	}

	inst := newInst(storeOp, TypeVoid, NoValueID, []ValueID{ptrVals[0], valVals[0]})
	inst.ImmInt = order
	lowerer.fn.AppendInst(irBB, inst)

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinAtomicRmw(term mir.Terminator, irBB BlockID, irOp Op) error {
	const rmwArgCount = 3

	if len(term.Args) != rmwArgCount {
		return fmt.Errorf("%w: atomic RMW expects 3 arguments", ErrInvariant)
	}

	elemType, err := lowerer.resolveAtomicElemIRType(term)
	if err != nil {
		return err
	}

	ptrVals, err := lowerer.lowerOperand(term.Args[0], irBB)
	if err != nil || len(ptrVals) != 1 {
		return fmt.Errorf("%w: atomic RMW pointer operand", ErrInvariant)
	}

	valVals, err := lowerer.lowerOperand(term.Args[1], irBB)
	if err != nil || len(valVals) != 1 {
		return fmt.Errorf("%w: atomic RMW value operand", ErrInvariant)
	}

	order := lowerer.resolveOrderOperand(term.Args[2], irBB)

	res := lowerer.fn.NewValue(elemType, irBB, NoInstID)
	inst := newInst(irOp, elemType, res, []ValueID{ptrVals[0], valVals[0]})
	inst.ImmInt = order
	lowerer.fn.AppendInst(irBB, inst)

	if term.HasDst {
		return lowerer.writePlace(term.Dst, []ValueID{res}, irBB)
	}

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinAtomicCmpXchg(term mir.Terminator, irBB BlockID) error {
	const (
		cmpxchgArgCount = 5
		failOrderShift  = 8
	)

	if len(term.Args) != cmpxchgArgCount {
		return fmt.Errorf("%w: atomic_cmpxchg expects 5 arguments", ErrInvariant)
	}

	elemType, err := lowerer.resolveAtomicElemIRType(term)
	if err != nil {
		return err
	}

	ptrVals, err := lowerer.lowerOperand(term.Args[0], irBB)
	if err != nil || len(ptrVals) != 1 {
		return fmt.Errorf("%w: atomic_cmpxchg pointer operand", ErrInvariant)
	}

	expVals, err := lowerer.lowerOperand(term.Args[1], irBB)
	if err != nil || len(expVals) != 1 {
		return fmt.Errorf("%w: atomic_cmpxchg expected operand", ErrInvariant)
	}

	desVals, err := lowerer.lowerOperand(term.Args[2], irBB)
	if err != nil || len(desVals) != 1 {
		return fmt.Errorf("%w: atomic_cmpxchg desired operand", ErrInvariant)
	}

	succOrd := lowerer.resolveOrderOperand(term.Args[3], irBB)
	failOrd := lowerer.resolveOrderOperand(term.Args[4], irBB)

	res := lowerer.fn.NewValue(elemType, irBB, NoInstID)
	inst := newInst(OpAtomicCmpXchg, elemType, res, []ValueID{ptrVals[0], expVals[0], desVals[0]})
	inst.ImmInt = succOrd | (failOrd << failOrderShift)
	lowerer.fn.AppendInst(irBB, inst)

	if term.HasDst {
		return lowerer.writePlace(term.Dst, []ValueID{res}, irBB)
	}

	return nil
}

func (lowerer *funcLowerer) lowerBuiltinAtomicFence(term mir.Terminator, irBB BlockID) error {
	if len(term.Args) != 1 {
		return fmt.Errorf("%w: atomic_fence expects 1 argument", ErrInvariant)
	}

	order := lowerer.resolveOrderOperand(term.Args[0], irBB)
	inst := newInst(OpAtomicFence, TypeVoid, NoValueID, nil)
	inst.ImmInt = order
	lowerer.fn.AppendInst(irBB, inst)

	return nil
}
