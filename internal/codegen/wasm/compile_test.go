package wasm_test

import (
	"bytes"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/wasm"
	"github.com/temzunari/temzunari/internal/ir"
)

func newWasmFunc(id ir.FuncID, name string, params, rets []ir.Type) *ir.Func {
	var irFunc ir.Func

	irFunc.ID = id
	irFunc.LinkName = name
	irFunc.ParamTypes = params
	irFunc.ReturnTypes = rets

	return &irFunc
}

func addWasmVal(irFunc *ir.Func, typ ir.Type) ir.ValueID {
	valID := ir.ValueID(min(len(irFunc.Values), 1<<30))

	var val ir.Value

	val.ID = valID
	val.Type = typ
	irFunc.Values = append(irFunc.Values, val)

	return valID
}

func addWasmInst(irFunc *ir.Func, opcode ir.Op, typ ir.Type, res ir.ValueID, args ...ir.ValueID) ir.InstID {
	instID := ir.InstID(min(len(irFunc.Insts), 1<<30))

	var inst ir.Inst

	inst.ID = instID
	inst.Op = opcode
	inst.Type = typ
	inst.Result = res
	inst.Args = args
	irFunc.Insts = append(irFunc.Insts, inst)

	return instID
}

func addWasmBlock(irFunc *ir.Func, params []ir.ValueID, insts []ir.InstID, term ir.InstID) {
	var blk ir.Block

	blk.ID = ir.BlockID(min(len(irFunc.Blocks), 1<<30))
	blk.Params = params
	blk.Insts = insts
	blk.Term = term
	irFunc.Blocks = append(irFunc.Blocks, blk)
}

func buildCalcWasmFunc() *ir.Func {
	calcFn := newWasmFunc(0, "calc", []ir.Type{ir.TypeI64, ir.TypeI64}, []ir.Type{ir.TypeI64})
	lhs, rhs := addWasmVal(calcFn, ir.TypeI64), addWasmVal(calcFn, ir.TypeI64)
	sum, diff := addWasmVal(calcFn, ir.TypeI64), addWasmVal(calcFn, ir.TypeI64)
	prod, copied := addWasmVal(calcFn, ir.TypeI64), addWasmVal(calcFn, ir.TypeI64)
	instAdd := addWasmInst(calcFn, ir.OpAdd, ir.TypeI64, sum, lhs, rhs)
	instSub := addWasmInst(calcFn, ir.OpSub, ir.TypeI64, diff, sum, rhs)
	instMul := addWasmInst(calcFn, ir.OpMul, ir.TypeI64, prod, diff, lhs)
	instCopy := addWasmInst(calcFn, ir.OpCopy, ir.TypeI64, copied, prod)
	retInst := addWasmInst(calcFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, copied)
	addWasmBlock(calcFn, []ir.ValueID{lhs, rhs}, []ir.InstID{instAdd, instSub, instMul, instCopy}, retInst)

	return calcFn
}

func buildValidWasmModule() *ir.Module {
	mainFn := newWasmFunc(1, "main", nil, []ir.Type{ir.TypeI32})
	arg0, arg1, callRes := addWasmVal(mainFn, ir.TypeI64), addWasmVal(mainFn, ir.TypeI64), addWasmVal(mainFn, ir.TypeI64)
	flt32, flt64 := addWasmVal(mainFn, ir.TypeF32), addWasmVal(mainFn, ir.TypeF64)
	roPtr, globPtr := addWasmVal(mainFn, ir.TypePtr), addWasmVal(mainFn, ir.TypePtr)
	retVal := addWasmVal(mainFn, ir.TypeI32)

	inst0 := addWasmInst(mainFn, ir.OpConstInt, ir.TypeI64, arg0)
	mainFn.Insts[inst0].ImmInt = 10
	inst1 := addWasmInst(mainFn, ir.OpConstInt, ir.TypeI64, arg1)
	mainFn.Insts[inst1].ImmInt = 20
	inst2 := addWasmInst(mainFn, ir.OpCall, ir.TypeI64, callRes, arg0, arg1)
	mainFn.Insts[inst2].Callee = 0
	inst3 := addWasmInst(mainFn, ir.OpConstFloat, ir.TypeF32, flt32)
	mainFn.Insts[inst3].ImmInt = uint64(math.Float32bits(1.5))
	inst4 := addWasmInst(mainFn, ir.OpConstFloat, ir.TypeF64, flt64)
	mainFn.Insts[inst4].ImmInt = math.Float64bits(2.5)
	inst5 := addWasmInst(mainFn, ir.OpDataAddr, ir.TypePtr, roPtr)
	inst6 := addWasmInst(mainFn, ir.OpGlobalAddr, ir.TypePtr, globPtr)
	mainFn.Insts[inst6].RuntimeSym = "g_counter"
	inst7 := addWasmInst(mainFn, ir.OpConstInt, ir.TypeI32, retVal)
	mainFn.Insts[inst7].ImmInt = 42
	jmpInst := addWasmInst(mainFn, ir.OpJump, ir.TypeVoid, ir.NoValueID)
	mainFn.Insts[jmpInst].Target = 1
	retInst := addWasmInst(mainFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, retVal)
	addWasmBlock(mainFn, nil, []ir.InstID{inst0, inst1, inst2, inst3, inst4, inst5, inst6, inst7}, jmpInst)
	addWasmBlock(mainFn, nil, nil, retInst)

	var (
		roData ir.DataObject
		glob   ir.GlobalObject
		mod    ir.Module
	)

	roData.Symbol = ".Lro0"
	roData.Bytes = []byte("wasm")
	roData.Align = 4
	glob.Symbol = "g_counter"
	glob.Size = 8
	glob.Align = 8
	mod.EntryFunc = 1
	mod.Funcs = []*ir.Func{buildCalcWasmFunc(), mainFn}
	mod.ReadOnlyData = []ir.DataObject{roData}
	mod.Globals = []ir.GlobalObject{glob}

	return &mod
}

func TestCompileValidFreestandingAndWASI(t *testing.T) {
	t.Parallel()

	_, err := wasm.Compile(nil, wasm.Options{WASI: false})
	if !errors.Is(err, wasm.ErrNilModule) {
		t.Fatalf("Compile(nil) err = %v, want ErrNilModule", err)
	}

	mod := buildValidWasmModule()
	magic := []byte{0x00, 'a', 's', 'm', 0x01, 0x00, 0x00, 0x00}

	for _, wasi := range []bool{false, true} {
		out, compErr := wasm.Compile(mod, wasm.Options{WASI: wasi})
		if compErr != nil {
			t.Fatalf("Compile(wasi=%v) failed: %v", wasi, compErr)
		}

		if len(out) < len(magic) || !bytes.Equal(out[:len(magic)], magic) {
			t.Fatalf("invalid wasm header: %x", out[:min(len(out), 8)])
		}

		if wasi && !bytes.Contains(out, []byte("wasi_snapshot_preview1")) {
			t.Fatal("WASI build missing wasi_snapshot_preview1 import")
		}

		if info := wasm.FormatInfo(out); !strings.Contains(info, "wasm32 binary") {
			t.Fatalf("FormatInfo = %q, unexpected", info)
		}
	}
}

func buildUnsupportedWasmCases() []struct {
	name string
	fn   *ir.Func
} {
	v128Fn := newWasmFunc(0, "simd", []ir.Type{ir.TypeV128}, []ir.Type{ir.TypeV128})
	vecVal := addWasmVal(v128Fn, ir.TypeV128)
	addWasmBlock(v128Fn, []ir.ValueID{vecVal}, nil, addWasmInst(v128Fn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, vecVal))

	divFn := newWasmFunc(0, "div_fn", []ir.Type{ir.TypeI32, ir.TypeI32}, []ir.Type{ir.TypeI32})
	lhs, rhs, quot := addWasmVal(divFn, ir.TypeI32), addWasmVal(divFn, ir.TypeI32), addWasmVal(divFn, ir.TypeI32)
	divInst := addWasmInst(divFn, ir.OpSDiv, ir.TypeI32, quot, lhs, rhs)
	divRet := addWasmInst(divFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, quot)
	addWasmBlock(divFn, []ir.ValueID{lhs, rhs}, []ir.InstID{divInst}, divRet)

	brFn := newWasmFunc(0, "br_fn", []ir.Type{ir.TypeI32}, []ir.Type{ir.TypeI32})
	condVal := addWasmVal(brFn, ir.TypeI32)
	brInst := addWasmInst(brFn, ir.OpBranch, ir.TypeVoid, ir.NoValueID, condVal)
	brFn.Insts[brInst].Target = 1
	brFn.Insts[brInst].ElseTarget = 2
	addWasmBlock(brFn, []ir.ValueID{condVal}, nil, brInst)
	addWasmBlock(brFn, nil, nil, addWasmInst(brFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, condVal))
	addWasmBlock(brFn, nil, nil, addWasmInst(brFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, condVal))

	extFn := newWasmFunc(0, "ext_call", nil, []ir.Type{ir.TypeI32})
	extVal := addWasmVal(extFn, ir.TypeI32)
	extCall := addWasmInst(extFn, ir.OpCall, ir.TypeI32, extVal)
	extFn.Insts[extCall].Callee = 77
	addWasmBlock(extFn, nil, []ir.InstID{extCall}, addWasmInst(extFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, extVal))

	globFn := newWasmFunc(0, "bad_glob", nil, []ir.Type{ir.TypePtr})
	globVal := addWasmVal(globFn, ir.TypePtr)
	globInst := addWasmInst(globFn, ir.OpGlobalAddr, ir.TypePtr, globVal)
	globFn.Insts[globInst].RuntimeSym = "missing"
	addWasmBlock(globFn, nil, []ir.InstID{globInst}, addWasmInst(globFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, globVal))

	return []struct {
		name string
		fn   *ir.Func
	}{
		{name: "unsupported_v128_type", fn: v128Fn},
		{name: "unsupported_op_div", fn: divFn},
		{name: "unsupported_branch", fn: brFn},
		{name: "call_undefined_extern", fn: extFn},
		{name: "unknown_global_addr", fn: globFn},
	}
}

func TestCompileRejectsUnsupportedIR(t *testing.T) {
	t.Parallel()

	for _, testCase := range buildUnsupportedWasmCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var mod ir.Module

			mod.EntryFunc = 0
			mod.Funcs = []*ir.Func{testCase.fn}

			_, err := wasm.Compile(&mod, wasm.Options{WASI: false})
			if !errors.Is(err, wasm.ErrUnsupportedIR) {
				t.Fatalf("Compile(%s) err = %v, want ErrUnsupportedIR", testCase.name, err)
			}
		})
	}
}
