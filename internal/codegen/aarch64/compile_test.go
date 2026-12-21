package aarch64_test

import (
	"bytes"
	"debug/elf"
	"debug/macho"
	"errors"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/aarch64"
	"github.com/temzunari/temzunari/internal/ir"
)

func newTestFunc(id ir.FuncID, name string, params, rets []ir.Type) *ir.Func {
	var irFunc ir.Func

	irFunc.ID = id
	irFunc.LinkName = name
	irFunc.ParamTypes = params
	irFunc.ReturnTypes = rets

	return &irFunc
}

func addTestVal(irFunc *ir.Func, typ ir.Type) ir.ValueID {
	valID := ir.ValueID(min(len(irFunc.Values), 1<<30))

	var val ir.Value

	val.ID = valID
	val.Type = typ
	irFunc.Values = append(irFunc.Values, val)

	return valID
}

func addTestInst(irFunc *ir.Func, opcode ir.Op, typ ir.Type, res ir.ValueID, args ...ir.ValueID) ir.InstID {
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

func addTestBlock(irFunc *ir.Func, params []ir.ValueID, insts []ir.InstID, term ir.InstID) {
	var blk ir.Block

	blk.ID = ir.BlockID(min(len(irFunc.Blocks), 1<<30))
	blk.Params = params
	blk.Insts = insts
	blk.Term = term
	irFunc.Blocks = append(irFunc.Blocks, blk)
}

func buildValidAArch64Module() *ir.Module {
	addFn := newTestFunc(0, "add_fn", []ir.Type{ir.TypeI64, ir.TypeI64}, []ir.Type{ir.TypeI64})
	lhs, rhs := addTestVal(addFn, ir.TypeI64), addTestVal(addFn, ir.TypeI64)
	sum, diff, copied := addTestVal(addFn, ir.TypeI64), addTestVal(addFn, ir.TypeI64), addTestVal(addFn, ir.TypeI64)
	instAdd := addTestInst(addFn, ir.OpAdd, ir.TypeI64, sum, lhs, rhs)
	instSub := addTestInst(addFn, ir.OpSub, ir.TypeI64, diff, sum, rhs)
	instCopy := addTestInst(addFn, ir.OpCopy, ir.TypeI64, copied, diff)
	retAdd := addTestInst(addFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, copied)
	addTestBlock(addFn, []ir.ValueID{lhs, rhs}, []ir.InstID{instAdd, instSub, instCopy}, retAdd)

	mainFn := newTestFunc(1, "main_fn", nil, []ir.Type{ir.TypeI64})
	arg0, arg1, res := addTestVal(mainFn, ir.TypeI64), addTestVal(mainFn, ir.TypeI64), addTestVal(mainFn, ir.TypeI64)
	mc0 := addTestInst(mainFn, ir.OpConstInt, ir.TypeI64, arg0)
	mainFn.Insts[mc0].ImmInt = 0x0001_0002_0003_0004
	mc1 := addTestInst(mainFn, ir.OpConstInt, ir.TypeI64, arg1)
	mainFn.Insts[mc1].ImmInt = 22
	callI := addTestInst(mainFn, ir.OpCall, ir.TypeI64, res, arg0, arg1)
	mainFn.Insts[callI].Callee = 0
	jmpI := addTestInst(mainFn, ir.OpJump, ir.TypeVoid, ir.NoValueID)
	mainFn.Insts[jmpI].Target = 1
	retMain := addTestInst(mainFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, res)
	addTestBlock(mainFn, nil, []ir.InstID{mc0, mc1, callI}, jmpI)
	addTestBlock(mainFn, nil, nil, retMain)

	var roData ir.DataObject

	roData.ID = 0
	roData.Symbol = ".Lro0"
	roData.Bytes = []byte("abc\x00")
	roData.Align = 4

	var mod ir.Module

	mod.EntryFunc = 1
	mod.EntryReturnKind = ir.EntryRetVoid
	mod.Funcs = []*ir.Func{addFn, mainFn}
	mod.ReadOnlyData = []ir.DataObject{roData}

	return &mod
}

func TestCompileAndEmitELFAndMachO(t *testing.T) {
	t.Parallel()

	_, err := aarch64.Compile(nil, false)
	if !errors.Is(err, aarch64.ErrNilModule) {
		t.Fatalf("Compile(nil) err = %v, want ErrNilModule", err)
	}

	mod := buildValidAArch64Module()
	verifyAArch64ELF(t, mod)
	verifyAArch64MachO(t, mod)
}

func verifyAArch64ELF(t *testing.T, mod *ir.Module) {
	t.Helper()

	compiled, err := aarch64.Compile(mod, false)
	if err != nil {
		t.Fatalf("Compile(hosted) failed: %v", err)
	}

	elfFile, err := elf.NewFile(bytes.NewReader(aarch64.WriteStaticELF(compiled)))
	if err != nil {
		t.Fatalf("elf.NewFile failed: %v", err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close elfFile: %v", closeErr)
		}
	}()

	if elfFile.Machine != elf.EM_AARCH64 || elfFile.Type != elf.ET_EXEC {
		t.Fatalf("ELF machine=%v type=%v, want EM_AARCH64/ET_EXEC", elfFile.Machine, elfFile.Type)
	}
}

func verifyAArch64MachO(t *testing.T, mod *ir.Module) {
	t.Helper()

	compiled, err := aarch64.Compile(mod, true)
	if err != nil {
		t.Fatalf("Compile(freestanding) failed: %v", err)
	}

	machoFile, err := macho.NewFile(bytes.NewReader(aarch64.WriteMachO(compiled)))
	if err != nil {
		t.Fatalf("macho.NewFile failed: %v", err)
	}

	defer func() {
		closeErr := machoFile.Close()
		if closeErr != nil {
			t.Errorf("close machoFile: %v", closeErr)
		}
	}()

	if machoFile.Cpu != macho.CpuArm64 {
		t.Fatalf("Mach-O cpu = %v, want CpuArm64", machoFile.Cpu)
	}
}

func buildUnsupportedAArch64Cases() []struct {
	name string
	fn   *ir.Func
} {
	mulFn := newTestFunc(0, "mul_fn", []ir.Type{ir.TypeI64, ir.TypeI64}, []ir.Type{ir.TypeI64})
	lhs, rhs, prod := addTestVal(mulFn, ir.TypeI64), addTestVal(mulFn, ir.TypeI64), addTestVal(mulFn, ir.TypeI64)
	instMul := addTestInst(mulFn, ir.OpMul, ir.TypeI64, prod, lhs, rhs)
	retMul := addTestInst(mulFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, prod)
	addTestBlock(mulFn, []ir.ValueID{lhs, rhs}, []ir.InstID{instMul}, retMul)

	brFn := newTestFunc(0, "br_fn", []ir.Type{ir.TypeI32}, []ir.Type{ir.TypeI32})
	condVal := addTestVal(brFn, ir.TypeI32)
	brInst := addTestInst(brFn, ir.OpBranch, ir.TypeVoid, ir.NoValueID, condVal)
	brFn.Insts[brInst].Target = 1
	brFn.Insts[brInst].ElseTarget = 2
	brRet1 := addTestInst(brFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, condVal)
	brRet2 := addTestInst(brFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, condVal)
	addTestBlock(brFn, []ir.ValueID{condVal}, nil, brInst)
	addTestBlock(brFn, nil, nil, brRet1)
	addTestBlock(brFn, nil, nil, brRet2)

	spillFn := newTestFunc(0, "spill_fn", nil, []ir.Type{ir.TypeI64})
	insts := make([]ir.InstID, 0, 8)

	var lastVal ir.ValueID

	for range 8 {
		val := addTestVal(spillFn, ir.TypeI64)
		insts = append(insts, addTestInst(spillFn, ir.OpConstInt, ir.TypeI64, val))
		lastVal = val
	}

	retSpill := addTestInst(spillFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, lastVal)
	addTestBlock(spillFn, nil, insts, retSpill)

	f64Fn := newTestFunc(0, "f64_fn", []ir.Type{ir.TypeF64}, []ir.Type{ir.TypeF64})
	fpParam := addTestVal(f64Fn, ir.TypeF64)
	retFloat := addTestInst(f64Fn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, fpParam)
	addTestBlock(f64Fn, []ir.ValueID{fpParam}, nil, retFloat)

	extFn := newTestFunc(0, "ext_call", nil, []ir.Type{ir.TypeI64})
	extRes := addTestVal(extFn, ir.TypeI64)
	extCall := addTestInst(extFn, ir.OpCall, ir.TypeI64, extRes)
	extFn.Insts[extCall].Callee = 99
	retExt := addTestInst(extFn, ir.OpReturn, ir.TypeVoid, ir.NoValueID, extRes)
	addTestBlock(extFn, nil, []ir.InstID{extCall}, retExt)

	return []struct {
		name string
		fn   *ir.Func
	}{
		{name: "unsupported_op_mul", fn: mulFn},
		{name: "unsupported_branch", fn: brFn},
		{name: "register_exhaustion", fn: spillFn},
		{name: "unsupported_float_type", fn: f64Fn},
		{name: "unresolved_callee", fn: extFn},
	}
}

func TestCompileRejectsUnsupportedIR(t *testing.T) {
	t.Parallel()

	for _, testCase := range buildUnsupportedAArch64Cases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			var mod ir.Module

			mod.EntryFunc = 0
			mod.Funcs = []*ir.Func{testCase.fn}

			_, err := aarch64.Compile(&mod, true)
			if !errors.Is(err, aarch64.ErrUnsupportedIR) {
				t.Fatalf("Compile(%s) err = %v, want ErrUnsupportedIR", testCase.name, err)
			}
		})
	}
}
