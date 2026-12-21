package ir_test

import (
	"slices"
	"testing"

	"github.com/temzunari/temzunari/internal/ir"
)

type fuzzByteReader struct {
	data []byte
	pos  int
}

func (reader *fuzzByteReader) nextByte() byte {
	if len(reader.data) == 0 {
		return 0
	}

	val := reader.data[reader.pos%len(reader.data)]
	reader.pos++

	return val
}

func fuzzMakeInst(opcode ir.Op, typ ir.Type, res ir.ValueID, args ...ir.ValueID) ir.Inst {
	var inst ir.Inst

	inst.Op = opcode
	inst.Type = typ
	inst.Result = res
	inst.Args = args

	return inst
}

func buildRandomStructuredIRModule(data []byte) *ir.Module {
	reader := &fuzzByteReader{data: data, pos: 0}
	mod := ir.NewModule()

	var irFunc ir.Func

	irFunc.ID = 0
	irFunc.LinkName = "fuzz_entry"
	irFunc.DisplayName = "fuzz_entry"
	irFunc.ReturnTypes = []ir.Type{ir.TypeI64}
	irFunc.StackSlots = []ir.StackSlot{
		{ID: 0, Size: 8, Align: 8},
		{ID: 1, Size: 8, Align: 8},
	}

	bbEntry := irFunc.NewBlock()
	bbLoop := irFunc.NewBlock()
	bbThen := irFunc.NewBlock()
	bbElse := irFunc.NewBlock()
	bbLatch := irFunc.NewBlock()
	bbExit := irFunc.NewBlock()
	irFunc.EntryBlock = bbEntry

	cInit := emitFuzzConst(&irFunc, bbEntry, uint64(reader.nextByte()))
	cLimit := emitFuzzConst(&irFunc, bbEntry, uint64(1+reader.nextByte()%12))
	cZero := emitFuzzConst(&irFunc, bbEntry, 0)
	cOne := emitFuzzConst(&irFunc, bbEntry, 1)
	slot0 := emitFuzzStackAddr(&irFunc, bbEntry, 0)
	slot1 := emitFuzzStackAddr(&irFunc, bbEntry, 1)
	irFunc.AppendInst(bbEntry, fuzzMakeInst(ir.OpStore, ir.TypeVoid, ir.NoValueID, slot0, cInit))
	irFunc.AppendInst(bbEntry, fuzzMakeInst(ir.OpStore, ir.TypeVoid, ir.NoValueID, slot1, cLimit))

	jmpLoop := fuzzMakeInst(ir.OpJump, ir.TypeVoid, ir.NoValueID)
	jmpLoop.Target = bbLoop
	jmpLoop.TargetArgs = []ir.ValueID{cZero, cInit}
	irFunc.AppendInst(bbEntry, jmpLoop)

	idxVal, accVal, odd := buildFuzzLoopHeader(&irFunc, bbLoop, bbThen, bbExit, cLimit)
	buildFuzzLoopBody(&irFunc, reader, bbThen, bbElse, bbLatch, bbLoop, idxVal, accVal, odd, cZero, cOne, slot0, slot1)
	buildFuzzExitBlock(&irFunc, bbExit, slot0)

	mod.Funcs = []*ir.Func{&irFunc}
	mod.EntryFunc = 0

	return mod
}

func buildFuzzLoopHeader(
	irFunc *ir.Func,
	bbLoop, bbThen, bbExit ir.BlockID,
	cLimit ir.ValueID,
) (ir.ValueID, ir.ValueID, ir.ValueID) {
	idxVal := irFunc.NewBlockParam(bbLoop, ir.TypeI64)
	accVal := irFunc.NewBlockParam(bbLoop, ir.TypeI64)
	cond := irFunc.NewValue(ir.TypeI8, bbLoop, ir.NoInstID)
	cmpInst := fuzzMakeInst(ir.OpICmp, ir.TypeI8, cond, idxVal, cLimit)
	cmpInst.CmpPred = ir.CmpSLt
	irFunc.AppendInst(bbLoop, cmpInst)

	mask := emitFuzzConst(irFunc, bbLoop, 1)
	odd := irFunc.NewValue(ir.TypeI64, bbLoop, ir.NoInstID)
	irFunc.AppendInst(bbLoop, fuzzMakeInst(ir.OpAnd, ir.TypeI64, odd, idxVal, mask))

	brExit := fuzzMakeInst(ir.OpBranch, ir.TypeVoid, ir.NoValueID, cond)
	brExit.Target = bbThen
	brExit.ElseTarget = bbExit
	brExit.ElseArgs = []ir.ValueID{accVal}
	irFunc.AppendInst(bbLoop, brExit)

	return idxVal, accVal, odd
}

func buildFuzzLoopBody(
	irFunc *ir.Func,
	reader *fuzzByteReader,
	bbThen, bbElse, bbLatch, bbLoop ir.BlockID,
	idxVal, accVal, odd, cZero, cOne, slot0, slot1 ir.ValueID,
) {
	thenRes := emitFuzzArithChain(irFunc, bbThen, reader, accVal, idxVal, slot0)
	isOdd := irFunc.NewValue(ir.TypeI8, bbThen, ir.NoInstID)
	oddCmp := fuzzMakeInst(ir.OpICmp, ir.TypeI8, isOdd, odd, cZero)
	oddCmp.CmpPred = ir.CmpNe
	irFunc.AppendInst(bbThen, oddCmp)

	brSide := fuzzMakeInst(ir.OpBranch, ir.TypeVoid, ir.NoValueID, isOdd)
	brSide.Target = bbElse
	brSide.TargetArgs = []ir.ValueID{thenRes}
	brSide.ElseTarget = bbLatch
	brSide.ElseArgs = []ir.ValueID{thenRes}
	irFunc.AppendInst(bbThen, brSide)

	elseIn := irFunc.NewBlockParam(bbElse, ir.TypeI64)
	elseRes := emitFuzzArithChain(irFunc, bbElse, reader, elseIn, idxVal, slot1)
	jmpLatch := fuzzMakeInst(ir.OpJump, ir.TypeVoid, ir.NoValueID)
	jmpLatch.Target = bbLatch
	jmpLatch.TargetArgs = []ir.ValueID{elseRes}
	irFunc.AppendInst(bbElse, jmpLatch)

	merged := irFunc.NewBlockParam(bbLatch, ir.TypeI64)
	nextIdx := irFunc.NewValue(ir.TypeI64, bbLatch, ir.NoInstID)
	irFunc.AppendInst(bbLatch, fuzzMakeInst(ir.OpAdd, ir.TypeI64, nextIdx, idxVal, cOne))
	jmpBack := fuzzMakeInst(ir.OpJump, ir.TypeVoid, ir.NoValueID)
	jmpBack.Target = bbLoop
	jmpBack.TargetArgs = []ir.ValueID{nextIdx, merged}
	irFunc.AppendInst(bbLatch, jmpBack)
}

func buildFuzzExitBlock(irFunc *ir.Func, bbExit ir.BlockID, slot0 ir.ValueID) {
	exitAcc := irFunc.NewBlockParam(bbExit, ir.TypeI64)
	loaded0 := irFunc.NewValue(ir.TypeI64, bbExit, ir.NoInstID)
	irFunc.AppendInst(bbExit, fuzzMakeInst(ir.OpLoad, ir.TypeI64, loaded0, slot0))
	finalVal := irFunc.NewValue(ir.TypeI64, bbExit, ir.NoInstID)
	irFunc.AppendInst(bbExit, fuzzMakeInst(ir.OpXor, ir.TypeI64, finalVal, exitAcc, loaded0))
	irFunc.AppendInst(bbExit, fuzzMakeInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, finalVal))
}

func emitFuzzConst(irFunc *ir.Func, blk ir.BlockID, val uint64) ir.ValueID {
	res := irFunc.NewValue(ir.TypeI64, blk, ir.NoInstID)
	inst := fuzzMakeInst(ir.OpConstInt, ir.TypeI64, res)
	inst.ImmInt = val
	irFunc.AppendInst(blk, inst)

	return res
}

func emitFuzzStackAddr(irFunc *ir.Func, blk ir.BlockID, slot ir.StackSlotID) ir.ValueID {
	res := irFunc.NewValue(ir.TypePtr, blk, ir.NoInstID)
	inst := fuzzMakeInst(ir.OpStackAddr, ir.TypePtr, res)
	inst.SlotID = slot
	irFunc.AppendInst(blk, inst)

	return res
}

func emitFuzzArithChain(
	irFunc *ir.Func,
	blk ir.BlockID,
	reader *fuzzByteReader,
	acc, idx, slotPtr ir.ValueID,
) ir.ValueID {
	ops := []ir.Op{ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpXor, ir.OpOr, ir.OpAnd}
	cur := acc
	steps := 1 + int(reader.nextByte()%4)

	for range steps {
		sel := reader.nextByte()
		chosenOp := ops[int(sel)%len(ops)]
		rhs := idx

		if sel&0x40 != 0 {
			rhs = emitFuzzConst(irFunc, blk, uint64(reader.nextByte()))
		} else if sel&0x80 != 0 {
			loaded := irFunc.NewValue(ir.TypeI64, blk, ir.NoInstID)
			irFunc.AppendInst(blk, fuzzMakeInst(ir.OpLoad, ir.TypeI64, loaded, slotPtr))
			rhs = loaded
		}

		next := irFunc.NewValue(ir.TypeI64, blk, ir.NoInstID)
		irFunc.AppendInst(blk, fuzzMakeInst(chosenOp, ir.TypeI64, next, cur, rhs))
		cur = next

		if sel&0x20 != 0 {
			irFunc.AppendInst(blk, fuzzMakeInst(ir.OpStore, ir.TypeVoid, ir.NoValueID, slotPtr, cur))
		}
	}

	return cur
}

func FuzzOptimizeEquivalence(f *testing.F) {
	f.Add([]byte{1, 5, 0x20, 0x41, 0x82, 0x03, 0x64})
	f.Add([]byte{7, 11, 0xFF, 0xAA, 0x55, 0x13, 0x29})
	f.Add([]byte{0, 1, 2, 3, 4, 5, 6, 7})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 4 {
			return
		}

		unoptMod := buildRandomStructuredIRModule(data)
		optMod := buildRandomStructuredIRModule(data)

		err := ir.Verify(unoptMod)
		if err != nil {
			t.Fatalf("generated unopt IR failed Verify: %v", err)
		}

		unoptRes, err := newIRInterpreter(unoptMod).run()
		if err != nil {
			t.Fatalf("interpret unopt failed: %v", err)
		}

		err = ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
		if err != nil {
			t.Fatalf("OptimizeAndVerifyPerPass failed: %v", err)
		}

		optRes, err := newIRInterpreter(optMod).run()
		if err != nil {
			t.Fatalf("interpret opt failed: %v", err)
		}

		compareExecResults(t, "fuzz_opt", unoptRes, optRes)

		if !slices.Equal(unoptRes.ReturnVals, optRes.ReturnVals) {
			t.Fatalf("return value mismatch: unopt=%v opt=%v", unoptRes.ReturnVals, optRes.ReturnVals)
		}
	})
}
