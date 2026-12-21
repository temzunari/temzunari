package x86_64_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/ir"
)

func TestV128LiveAcrossScalarFloatOps(t *testing.T) {
	t.Parallel()

	mod := ir.NewModule()

	var irFunc ir.Func

	irFunc.ID = 0
	irFunc.LinkName = "v128_across_float"
	irFunc.DisplayName = "v128_across_float"
	irFunc.ParamTypes = []ir.Type{ir.TypePtr, ir.TypeF64, ir.TypeF64}
	irFunc.ReturnTypes = []ir.Type{ir.TypeI32}

	bb0 := irFunc.NewBlock()
	irFunc.EntryBlock = bb0
	ptr := irFunc.NewBlockParam(bb0, ir.TypePtr)
	fltA := irFunc.NewBlockParam(bb0, ir.TypeF64)
	fltB := irFunc.NewBlockParam(bb0, ir.TypeF64)

	vec := irFunc.NewValue(ir.TypeV128, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpVLoad128, ir.TypeV128, vec, []ir.ValueID{ptr}))

	fsum := irFunc.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpFAdd, ir.TypeF64, fsum, []ir.ValueID{fltA, fltB}))

	fcmp := irFunc.NewValue(ir.TypeI8, bb0, ir.NoInstID)
	cmpInst := makeIRInst(ir.OpFCmp, ir.TypeI8, fcmp, []ir.ValueID{fsum, fltB})
	cmpInst.CmpPred = ir.CmpSLt
	irFunc.AppendInst(bb0, cmpInst)

	fconv := irFunc.NewValue(ir.TypeI32, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpFPToSI, ir.TypeI32, fconv, []ir.ValueID{fsum}))

	lane := irFunc.NewValue(ir.TypeI32, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpVExtractLane, ir.TypeI32, lane, []ir.ValueID{vec}))

	total := irFunc.NewValue(ir.TypeI32, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypeI32, total, []ir.ValueID{lane, fconv}))
	irFunc.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{total}))

	mod.Funcs = append(mod.Funcs, &irFunc)
	mod.EntryFunc = 0

	verifyIRAndCodegen(t, mod)
}

func TestV128ABIArgsReturnAndStackSpill(t *testing.T) {
	t.Parallel()

	mod := ir.NewModule()
	params := make([]ir.Type, 9)

	for idx := range params {
		params[idx] = ir.TypeV128
	}

	var callee ir.Func

	callee.ID = 0
	callee.LinkName = "v128_callee"
	callee.DisplayName = "v128_callee"
	callee.ParamTypes = params
	callee.ReturnTypes = []ir.Type{ir.TypeV128}
	bbC := callee.NewBlock()
	callee.EntryBlock = bbC

	pVals := make([]ir.ValueID, len(params))
	for idx := range params {
		pVals[idx] = callee.NewBlockParam(bbC, ir.TypeV128)
	}

	sum := callee.NewValue(ir.TypeV128, bbC, ir.NoInstID)
	callee.AppendInst(bbC, makeIRInst(ir.OpVAddI32, ir.TypeV128, sum, []ir.ValueID{pVals[0], pVals[8]}))
	callee.AppendInst(bbC, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{sum}))

	var caller ir.Func

	caller.ID = 1
	caller.LinkName = "v128_caller"
	caller.DisplayName = "v128_caller"
	caller.ParamTypes = []ir.Type{ir.TypeV128}
	caller.ReturnTypes = []ir.Type{ir.TypeV128}
	bbM := caller.NewBlock()
	caller.EntryBlock = bbM
	vArg := caller.NewBlockParam(bbM, ir.TypeV128)
	callArgs := make([]ir.ValueID, 9)

	for idx := range callArgs {
		callArgs[idx] = vArg
	}

	res := caller.NewValue(ir.TypeV128, bbM, ir.NoInstID)
	callInst := makeIRInst(ir.OpCall, ir.TypeV128, res, callArgs)
	callInst.Callee = 0
	caller.AppendInst(bbM, callInst)
	caller.AppendInst(bbM, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{res}))

	mod.Funcs = []*ir.Func{&callee, &caller}
	mod.EntryFunc = 1

	verifyIRAndCodegen(t, mod)
}

func buildEightArgCallee() *ir.Func {
	eightI64 := []ir.Type{
		ir.TypeI64, ir.TypeI64, ir.TypeI64, ir.TypeI64,
		ir.TypeI64, ir.TypeI64, ir.TypeI64, ir.TypeI64,
	}

	var callee ir.Func

	callee.ID = 0
	callee.LinkName = testTailTargetSym
	callee.DisplayName = testTailTargetSym
	callee.ParamTypes = eightI64
	callee.ReturnTypes = []ir.Type{ir.TypeI64}
	bb0 := callee.NewBlock()
	callee.EntryBlock = bb0

	var lastParam ir.ValueID
	for range eightI64 {
		lastParam = callee.NewBlockParam(bb0, ir.TypeI64)
	}

	callee.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{lastParam}))

	return &callee
}

func TestStackArgTailCallFallbackPreservesRetAndIndirectCallSetsAL(t *testing.T) {
	t.Parallel()

	mod := ir.NewModule()

	var caller ir.Func

	caller.ID = 1
	caller.LinkName = "tail_fallback_caller"
	caller.DisplayName = "tail_fallback_caller"
	caller.ParamTypes = []ir.Type{ir.TypePtr, ir.TypeF64}
	caller.ReturnTypes = []ir.Type{ir.TypeI64}
	bb1 := caller.NewBlock()
	caller.EntryBlock = bb1
	fnPtr := caller.NewBlockParam(bb1, ir.TypePtr)
	fltVal := caller.NewBlockParam(bb1, ir.TypeF64)

	indRes := caller.NewValue(ir.TypeI64, bb1, ir.NoInstID)
	caller.AppendInst(bb1, makeIRInst(ir.OpCallIndirect, ir.TypeI64, indRes, []ir.ValueID{fnPtr, fltVal}))

	callArgs := []ir.ValueID{indRes, indRes, indRes, indRes, indRes, indRes, indRes, indRes}
	tailRes := caller.NewValue(ir.TypeI64, bb1, ir.NoInstID)
	tailCall := makeIRInst(ir.OpCall, ir.TypeI64, tailRes, callArgs)
	tailCall.Callee = 0
	tailCall.IsTailCall = true
	caller.AppendInst(bb1, tailCall)
	caller.AppendInst(bb1, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{tailRes}))

	mod.Funcs = []*ir.Func{buildEightArgCallee(), &caller}
	mod.EntryFunc = 1

	compiled := verifyIRAndCodegen(t, mod)
	if !strings.Contains(compiled.AsmText, "call r11") {
		t.Fatalf("expected indirect call via r11 in asm:\n%s", compiled.AsmText)
	}

	if !strings.Contains(compiled.AsmText, "call target_fn") || !strings.Contains(compiled.AsmText, "ret") {
		t.Fatalf("expected stack-arg tail call fallback to emit call + ret:\n%s", compiled.AsmText)
	}
}

func verifyIRAndCodegen(t *testing.T, mod *ir.Module) *x86_64.CompiledObject {
	t.Helper()

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("ir.Verify failed: %v", err)
	}

	machMod, err := x86_64.SelectModule(mod)
	if err != nil {
		t.Fatalf("SelectModule failed: %v", err)
	}

	for _, machFn := range machMod.Funcs {
		allocErr := x86_64.AllocateRegistersAndVerify(machFn)
		if allocErr != nil {
			t.Fatalf("AllocateRegistersAndVerify(%s) failed: %v", machFn.Name, allocErr)
		}
	}

	compiled, err := x86_64.Compile(mod)
	if err != nil {
		t.Fatalf("x86_64.Compile failed: %v", err)
	}

	return compiled
}
