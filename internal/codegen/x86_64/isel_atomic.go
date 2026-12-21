package x86_64

import "github.com/temzunari/temzunari/internal/ir"

const (
	atomicBitAnd int64 = 0
	atomicBitOr  int64 = 1
	atomicBitXor int64 = 2
)

func (sel *funcSelector) selectVolatileOrAtomicLoad(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	ptr := VRegOf(sel.vregOf[inst.Args[0]])
	size := irTypeToOpSize(inst.Type)

	// On x86-64 TSO, naturally aligned loads already provide Acquire/SeqCst load ordering;
	// compiler reordering is prevented by SSA IR optimization barriers.
	if isXMMABIType(inst.Type) {
		sel.appendInst(machBB, makeMovXMMLoad(size, dst, ptr, 0))
	} else {
		sel.appendInst(machBB, makeMovLoad(size, dst, ptr, 0))
	}

	return nil
}

func (sel *funcSelector) selectVolatileOrAtomicStore(machBB int, inst *ir.Inst) error {
	ptr := VRegOf(sel.vregOf[inst.Args[0]])
	val := VRegOf(sel.vregOf[inst.Args[1]])
	valType := sel.irFn.Values[inst.Args[1]].Type
	size := irTypeToOpSize(valType)

	if isXMMABIType(valType) {
		sel.appendInst(machBB, makeMovXMMStore(size, ptr, val, 0))
	} else {
		sel.appendInst(machBB, makeMovStore(size, ptr, val, 0))
	}

	if inst.Op == ir.OpAtomicStore && inst.ImmInt == uint64(ir.OrderSeqCst) {
		sel.appendInst(machBB, baseMachInst(MOpMFence, Size64))
	}

	return nil
}

func (sel *funcSelector) selectAtomicRmw(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	ptr := VRegOf(sel.vregOf[inst.Args[0]])
	val := VRegOf(sel.vregOf[inst.Args[1]])
	size := irTypeToOpSize(inst.Type)

	if inst.Op == ir.OpAtomicXchg {
		sel.appendInst(machBB, makeMovRR64(dst, val))
		sel.appendInst(machBB, makeOpRR(MOpAtomicXchg, size, dst, ptr))

		return nil
	}

	if inst.Op == ir.OpAtomicRmwAdd {
		sel.appendInst(machBB, makeMovRR64(dst, val))
		sel.appendInst(machBB, makeOpRR(MOpAtomicXAdd, size, dst, ptr))

		return nil
	}

	if inst.Op == ir.OpAtomicRmwSub {
		sel.appendInst(machBB, makeMovRI(dst, 0))
		sel.appendInst(machBB, makeOpRR(MOpSubRR, size, dst, val))
		sel.appendInst(machBB, makeOpRR(MOpAtomicXAdd, size, dst, ptr))

		return nil
	}

	bitOp, ok := atomicBitOpKind(inst.Op)
	if !ok {
		return nil
	}

	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: PReg(RDX), Src: ptr},
		{Dst: PReg(RCX), Src: val},
	}))

	bitInst := makeOpRR(MOpAtomicRmwBit, size, PReg(RDX), PReg(RCX))
	bitInst.Imm = bitOp
	sel.appendInst(machBB, bitInst)
	sel.appendInst(machBB, makeMovRR64(dst, PReg(RAX)))

	return nil
}

func atomicBitOpKind(opcode ir.Op) (int64, bool) {
	if opcode == ir.OpAtomicRmwAnd {
		return atomicBitAnd, true
	}

	if opcode == ir.OpAtomicRmwOr {
		return atomicBitOr, true
	}

	if opcode == ir.OpAtomicRmwXor {
		return atomicBitXor, true
	}

	return 0, false
}

func (sel *funcSelector) selectAtomicCmpXchg(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	ptr := VRegOf(sel.vregOf[inst.Args[0]])
	expected := VRegOf(sel.vregOf[inst.Args[1]])
	desired := VRegOf(sel.vregOf[inst.Args[2]])
	size := irTypeToOpSize(inst.Type)

	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: PReg(RAX), Src: expected},
		{Dst: PReg(RCX), Src: desired},
		{Dst: PReg(RDX), Src: ptr},
	}))
	sel.appendInst(machBB, makeOpRR(MOpAtomicCmpXchg, size, PReg(RDX), PReg(RCX)))
	sel.appendInst(machBB, makeMovRR64(dst, PReg(RAX)))

	return nil
}

func (sel *funcSelector) selectAtomicFence(machBB int, inst *ir.Inst) error {
	if inst.ImmInt == uint64(ir.OrderSeqCst) {
		sel.appendInst(machBB, baseMachInst(MOpMFence, Size64))
	}

	return nil
}
