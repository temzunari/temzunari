package x86_64_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/ir"
)

const testTailTargetSym = "target_fn"

func makeIRInst(op ir.Op, typ ir.Type, result ir.ValueID, args []ir.ValueID) ir.Inst {
	return ir.Inst{
		ID:           0,
		Op:           op,
		Type:         typ,
		Result:       result,
		ExtraResults: nil,
		Args:         args,
		CallArgABI:   nil,
		ImmInt:       0,
		CmpPred:      0,
		Signed:       false,
		IsTailCall:   false,
		Target:       0,
		TargetArgs:   nil,
		ElseTarget:   0,
		ElseArgs:     nil,
		SwitchCases:  nil,
		Callee:       0,
		RuntimeSym:   "",
		DataID:       0,
		SlotID:       0,
	}
}

func buildSSE2VecModule() *ir.Module {
	mod := ir.NewModule()
	irFunc := &ir.Func{
		ID:          0,
		LinkName:    "vec_kernel",
		DisplayName: "vec_kernel",
		IsExtern:    false,
		IsVariadic:  false,
		ParamTypes:  []ir.Type{ir.TypePtr, ir.TypePtr, ir.TypePtr},
		ParamABI:    nil,
		ReturnTypes: []ir.Type{ir.TypeI32},
		EntryBlock:  0,
		Blocks:      nil,
		Insts:       nil,
		Values:      nil,
		StackSlots:  nil,
	}

	bb0 := irFunc.NewBlock()
	irFunc.EntryBlock = bb0
	ptrA := irFunc.NewBlockParam(bb0, ir.TypePtr)
	ptrB := irFunc.NewBlockParam(bb0, ir.TypePtr)
	ptrC := irFunc.NewBlockParam(bb0, ir.TypePtr)

	vecA := irFunc.NewValue(ir.TypeV128, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpVLoad128, ir.TypeV128, vecA, []ir.ValueID{ptrA}))

	vecB := irFunc.NewValue(ir.TypeV128, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpVLoad128, ir.TypeV128, vecB, []ir.ValueID{ptrB}))

	vecSum := irFunc.NewValue(ir.TypeV128, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpVAddI32, ir.TypeV128, vecSum, []ir.ValueID{vecA, vecB}))
	irFunc.AppendInst(bb0, makeIRInst(ir.OpVStore128, ir.TypeVoid, ir.NoValueID, []ir.ValueID{ptrC, vecSum}))

	lane0 := irFunc.NewValue(ir.TypeI32, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpVExtractLane, ir.TypeI32, lane0, []ir.ValueID{vecSum}))
	irFunc.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{lane0}))

	mod.Funcs = append(mod.Funcs, irFunc)
	mod.EntryFunc = 0

	return mod
}

func TestCodegenSSE2VectorAndDualBankRegAlloc(t *testing.T) {
	t.Parallel()

	mod := buildSSE2VecModule()

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("ir.Verify failed: %v", err)
	}

	machMod, err := x86_64.SelectModule(mod)
	if err != nil {
		t.Fatalf("SelectModule failed: %v", err)
	}

	for _, machFn := range machMod.Funcs {
		err = x86_64.AllocateRegistersAndVerify(machFn)
		if err != nil {
			t.Fatalf("AllocateRegistersAndVerify(%s) failed: %v", machFn.Name, err)
		}
	}

	text, syms, _, err := x86_64.EncodeModule(machMod)
	if err != nil {
		t.Fatalf("EncodeModule failed: %v", err)
	}

	if len(text) == 0 || len(syms) == 0 {
		t.Fatalf("expected non-empty encoded machine code, got text=%d syms=%d", len(text), len(syms))
	}
}

func buildDenseSwitchAndTailModule() *ir.Module {
	mod := ir.NewModule()
	callee := buildIdentityI32Func(0, testTailTargetSym)
	dispatcher := buildSwitchDispatcherFunc(1, "dispatch_fn", callee.ID)
	mod.Funcs = []*ir.Func{callee, dispatcher}
	mod.EntryFunc = 1

	return mod
}

func buildIdentityI32Func(id ir.FuncID, name string) *ir.Func {
	irFunc := &ir.Func{
		ID: id, LinkName: name, DisplayName: name, IsExtern: false, IsVariadic: false,
		ParamTypes: []ir.Type{ir.TypeI32}, ParamABI: nil, ReturnTypes: []ir.Type{ir.TypeI32},
		EntryBlock: 0, Blocks: nil, Insts: nil, Values: nil, StackSlots: nil,
	}
	cbb := irFunc.NewBlock()
	cparam := irFunc.NewBlockParam(cbb, ir.TypeI32)
	irFunc.AppendInst(cbb, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{cparam}))

	return irFunc
}

func buildSwitchDispatcherFunc(id ir.FuncID, name string, tailCallee ir.FuncID) *ir.Func {
	const caseCount = 4

	dispatcher := &ir.Func{
		ID: id, LinkName: name, DisplayName: name, IsExtern: false, IsVariadic: false,
		ParamTypes: []ir.Type{ir.TypeI32}, ParamABI: nil, ReturnTypes: []ir.Type{ir.TypeI32},
		EntryBlock: 0, Blocks: nil, Insts: nil, Values: nil, StackSlots: nil,
	}

	entry := dispatcher.NewBlock()
	tag := dispatcher.NewBlockParam(entry, ir.TypeI32)
	defBB := dispatcher.NewBlock()
	cases := make([]ir.SwitchCase, 0, caseCount)

	for idx := range uint64(caseCount) {
		armBB := dispatcher.NewBlock()
		cases = append(cases, ir.SwitchCase{Value: idx, Target: armBB})

		val := dispatcher.NewValue(ir.TypeI32, armBB, ir.NoInstID)
		cInst := makeIRInst(ir.OpConstInt, ir.TypeI32, val, nil)
		cInst.ImmInt = idx * 10
		dispatcher.AppendInst(armBB, cInst)
		dispatcher.AppendInst(armBB, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{val}))
	}

	swInst := makeIRInst(ir.OpSwitch, ir.TypeVoid, ir.NoValueID, []ir.ValueID{tag})
	swInst.Target = defBB
	swInst.SwitchCases = cases
	dispatcher.AppendInst(entry, swInst)

	tailRes := dispatcher.NewValue(ir.TypeI32, defBB, ir.NoInstID)
	callInst := makeIRInst(ir.OpCall, ir.TypeI32, tailRes, []ir.ValueID{tag})
	callInst.Callee = tailCallee
	callInst.IsTailCall = true
	dispatcher.AppendInst(defBB, callInst)
	dispatcher.AppendInst(defBB, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{tailRes}))

	return dispatcher
}

func TestCodegenDenseSwitchTableAndTailCall(t *testing.T) {
	t.Parallel()

	mod := buildDenseSwitchAndTailModule()

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("ir.Verify failed: %v", err)
	}

	machMod, err := x86_64.SelectModule(mod)
	if err != nil {
		t.Fatalf("SelectModule failed: %v", err)
	}

	foundSwitchTable, foundTailCall := allocateAndInspectSwitchTail(t, machMod)

	if !foundSwitchTable {
		t.Fatal("expected dense OpSwitch to select MOpSwitchTable")
	}

	if !foundTailCall {
		t.Fatal("expected IsTailCall OpCall to select MOpTailCallSym")
	}

	_, _, relocs, encErr := x86_64.EncodeModule(machMod)
	if encErr != nil {
		t.Fatalf("EncodeModule failed: %v", encErr)
	}

	hasTailReloc := false

	for _, rel := range relocs {
		if rel.Symbol == testTailTargetSym && rel.Kind == x86_64.RelocPLT32 {
			hasTailReloc = true
		}
	}

	if !hasTailReloc {
		t.Fatalf("expected PLT32 relocation for tail call %s, got %+v", testTailTargetSym, relocs)
	}
}

func allocateAndInspectSwitchTail(t *testing.T, machMod *x86_64.MachModule) (bool, bool) {
	t.Helper()

	foundSwitchTable := false
	foundTailCall := false

	for _, machFn := range machMod.Funcs {
		for _, blk := range machFn.Blocks {
			for _, inst := range blk.Insts {
				if inst.Op == x86_64.MOpSwitchTable {
					foundSwitchTable = true
				}

				if inst.Op == x86_64.MOpTailCallSym {
					foundTailCall = true
				}
			}
		}

		err := x86_64.AllocateRegistersAndVerify(machFn)
		if err != nil {
			t.Fatalf("AllocateRegistersAndVerify(%s) failed: %v", machFn.Name, err)
		}
	}

	return foundSwitchTable, foundTailCall
}
