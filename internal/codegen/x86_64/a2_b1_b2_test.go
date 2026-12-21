package x86_64_test

import (
	"encoding/binary"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

func newTestIRFunc(id ir.FuncID, name string, params, rets []ir.Type) *ir.Func {
	return &ir.Func{
		ID:          id,
		LinkName:    name,
		DisplayName: name,
		IsExtern:    false,
		IsVariadic:  false,
		ParamTypes:  params,
		ParamABI:    nil,
		ReturnTypes: rets,
		EntryBlock:  0,
		Blocks:      nil,
		Insts:       nil,
		Values:      nil,
		StackSlots:  nil,
	}
}

func TestDisp32OverflowReturnsError(t *testing.T) {
	t.Parallel()

	const hugeOffset = uint64(math.MaxInt32) + 1

	cases := []struct {
		name  string
		build func() *ir.Module
	}{
		{name: "load_disp_overflow", build: func() *ir.Module { return buildOverflowLoadModule(hugeOffset) }},
		{name: "store_disp_overflow", build: func() *ir.Module { return buildOverflowStoreModule(hugeOffset) }},
		{name: "vload128_disp_overflow", build: func() *ir.Module { return buildOverflowVLoadModule(hugeOffset) }},
		{
			name:  "stack_slot_id_overflow",
			build: func() *ir.Module { return buildOverflowStackSlotModule(uint32(math.MaxInt32) + 1) },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := x86_64.SelectModule(tc.build())
			if !errors.Is(err, x86_64.ErrUnsupportedIR) {
				t.Fatalf("expected ErrUnsupportedIR for disp32 overflow, got %v", err)
			}
		})
	}
}

func buildOverflowLoadModule(hugeOffset uint64) *ir.Module {
	mod := ir.NewModule()
	irFn := newTestIRFunc(0, "load_ovf", []ir.Type{ir.TypePtr}, []ir.Type{ir.TypeI64})
	bb0 := irFn.NewBlock()
	ptr := irFn.NewBlockParam(bb0, ir.TypePtr)
	val := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	loadInst := makeIRInst(ir.OpLoad, ir.TypeI64, val, []ir.ValueID{ptr})
	loadInst.ImmInt = hugeOffset
	irFn.AppendInst(bb0, loadInst)
	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{val}))
	mod.Funcs = []*ir.Func{irFn}

	return mod
}

func buildOverflowStoreModule(hugeOffset uint64) *ir.Module {
	mod := ir.NewModule()
	irFn := newTestIRFunc(0, "store_ovf", []ir.Type{ir.TypePtr, ir.TypeI64}, nil)
	bb0 := irFn.NewBlock()
	ptr := irFn.NewBlockParam(bb0, ir.TypePtr)
	val := irFn.NewBlockParam(bb0, ir.TypeI64)
	storeInst := makeIRInst(ir.OpStore, ir.TypeVoid, ir.NoValueID, []ir.ValueID{ptr, val})
	storeInst.ImmInt = hugeOffset
	irFn.AppendInst(bb0, storeInst)
	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, nil))
	mod.Funcs = []*ir.Func{irFn}

	return mod
}

func buildOverflowVLoadModule(hugeOffset uint64) *ir.Module {
	mod := ir.NewModule()
	irFn := newTestIRFunc(0, "vload_ovf", []ir.Type{ir.TypePtr}, []ir.Type{ir.TypeV128})
	bb0 := irFn.NewBlock()
	ptr := irFn.NewBlockParam(bb0, ir.TypePtr)
	vec := irFn.NewValue(ir.TypeV128, bb0, ir.NoInstID)
	loadInst := makeIRInst(ir.OpVLoad128, ir.TypeV128, vec, []ir.ValueID{ptr})
	loadInst.ImmInt = hugeOffset
	irFn.AppendInst(bb0, loadInst)
	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{vec}))
	mod.Funcs = []*ir.Func{irFn}

	return mod
}

func buildOverflowStackSlotModule(hugeSlot uint32) *ir.Module {
	mod := ir.NewModule()
	irFn := newTestIRFunc(0, "slot_ovf", nil, []ir.Type{ir.TypePtr})
	bb0 := irFn.NewBlock()
	ptr := irFn.NewValue(ir.TypePtr, bb0, ir.NoInstID)
	slotInst := makeIRInst(ir.OpStackAddr, ir.TypePtr, ptr, nil)
	slotInst.SlotID = ir.StackSlotID(hugeSlot)
	irFn.AppendInst(bb0, slotInst)
	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{ptr}))
	mod.Funcs = []*ir.Func{irFn}

	return mod
}

func TestSelectReturnXMMCountBoundary(t *testing.T) {
	t.Parallel()

	// 2 XMM return values should succeed.
	okMod := ir.NewModule()
	okFn := newTestIRFunc(0, "ret_two_f64", []ir.Type{ir.TypeF64, ir.TypeF64}, []ir.Type{ir.TypeF64, ir.TypeF64})
	bbOk := okFn.NewBlock()
	f0 := okFn.NewBlockParam(bbOk, ir.TypeF64)
	f1 := okFn.NewBlockParam(bbOk, ir.TypeF64)
	okFn.AppendInst(bbOk, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{f0, f1}))
	okMod.Funcs = []*ir.Func{okFn}
	verifyIRAndCodegen(t, okMod)

	// 3 scalar floats must return ErrUnsupportedIR rather than panicking.
	badMod := ir.NewModule()
	badFn := newTestIRFunc(
		0, "ret_three_f64",
		[]ir.Type{ir.TypeF64, ir.TypeF64, ir.TypeF64},
		[]ir.Type{ir.TypeF64, ir.TypeF64, ir.TypeF64},
	)
	bbBad := badFn.NewBlock()
	b0 := badFn.NewBlockParam(bbBad, ir.TypeF64)
	b1 := badFn.NewBlockParam(bbBad, ir.TypeF64)
	b2 := badFn.NewBlockParam(bbBad, ir.TypeF64)
	badFn.AppendInst(bbBad, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{b0, b1, b2}))
	badMod.Funcs = []*ir.Func{badFn}

	_, err := x86_64.SelectModule(badMod)
	if !errors.Is(err, x86_64.ErrUnsupportedIR) {
		t.Fatalf("expected ErrUnsupportedIR for 3 XMM returns, got %v", err)
	}
}

func TestXMMSpillSlot16ByteAlignment(t *testing.T) {
	t.Parallel()

	for _, omitFP := range []bool{false, true} {
		name := "fp_preserved"
		if omitFP {
			name = "fp_omitted"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			machFunc := buildXMMSpillPressureFunc(omitFP)

			err := x86_64.AllocateRegistersAndVerify(machFunc)
			if err != nil {
				t.Fatalf("AllocateRegistersAndVerify failed: %v", err)
			}

			verifyXMMSpillOffsetsAligned16(t, machFunc, omitFP)
		})
	}
}

func buildXMMSpillPressureFunc(omitFP bool) *x86_64.MachFunc {
	const (
		numLiveXMM = 16
		sseAddF64  = 4
	)

	var machFunc x86_64.MachFunc

	machFunc.Name = "xmm_spill_align"
	machFunc.Global = true
	machFunc.OmitFramePointer = omitFP
	// Single 8-byte stack slot + callee-saved GPR across call creates an odd multiple of 8 bytes before spills.
	machFunc.StackSlots = []ir.StackSlot{{ID: 0, Size: 8, Align: 8}}

	blk := x86_64.MachBlock{ID: 0, Label: ".Lxmm_entry", Params: nil, Insts: nil, Succs: nil}

	// Keep 1 GPR live across a call so 1 callee-saved reg (RBX, 8 bytes) is pushed.
	liveGPR := machFunc.NewVReg()
	blk.Insts = append(blk.Insts,
		testMachInst(x86_64.MOpMovRI, x86_64.Size64, x86_64.VRegOf(liveGPR), x86_64.NoReg(), 7, 0, ""),
	)

	xmmRegs := make([]x86_64.VReg, numLiveXMM)

	for idx := range numLiveXMM {
		xr := machFunc.NewVRegBank(x86_64.BankXMM)
		xmmRegs[idx] = xr
		blk.Insts = append(blk.Insts, testMachInst(
			x86_64.MOpMovXMMFromGPR, x86_64.Size64, x86_64.VRegOf(xr), x86_64.VRegOf(liveGPR), 0, 0, "",
		))
	}

	callInst := testMachInst(x86_64.MOpCallSym, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, "helper")
	callInst.CallRets = []x86_64.PhysReg{x86_64.RAX}
	blk.Insts = append(blk.Insts, callInst)

	acc := machFunc.NewVRegBank(x86_64.BankXMM)
	blk.Insts = append(blk.Insts,
		testMachInst(x86_64.MOpMovXMMRR, x86_64.Size128, x86_64.VRegOf(acc), x86_64.VRegOf(xmmRegs[0]), 0, 0, ""),
	)

	for idx := 1; idx < numLiveXMM; idx++ {
		blk.Insts = append(blk.Insts, testMachInst(
			x86_64.MOpSSEBin, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(xmmRegs[idx]), sseAddF64, 0, "",
		))
	}

	blk.Insts = append(blk.Insts,
		testMachInst(x86_64.MOpMovXMMRR, x86_64.Size128, x86_64.PReg(x86_64.XMM0), x86_64.VRegOf(acc), 0, 0, ""),
		testMachInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.VRegOf(liveGPR), 0, 0, ""),
		testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
	)

	machFunc.Blocks = []x86_64.MachBlock{blk}

	return &machFunc
}

func verifyXMMSpillOffsetsAligned16(t *testing.T, machFunc *x86_64.MachFunc, omitFP bool) {
	t.Helper()

	wantBase := x86_64.RBP
	if omitFP {
		wantBase = x86_64.RSP
	}

	xmmSpillCount := 0

	for _, blk := range machFunc.Blocks {
		for idx := range blk.Insts {
			disp, isSpill := xmmSpillDisp(&blk.Insts[idx], wantBase)
			if !isSpill {
				continue
			}

			xmmSpillCount++

			if disp%16 != 0 {
				t.Fatalf("XMM spill disp %d is not 16-byte aligned (base=%s)", disp, wantBase.Name64())
			}
		}
	}

	if xmmSpillCount == 0 {
		t.Fatal("expected at least one XMM spill load/store under 16 live XMM vregs across call")
	}
}

func xmmSpillDisp(inst *x86_64.MachInst, wantBase x86_64.PhysReg) (int32, bool) {
	if inst.Op == x86_64.MOpMovXMMLoad && inst.Src.IsPhys && inst.Src.Phys == wantBase {
		return inst.Disp, true
	}

	if inst.Op == x86_64.MOpMovXMMStore && inst.Dst.IsPhys && inst.Dst.Phys == wantBase {
		return inst.Disp, true
	}

	return 0, false
}

func TestRuntimeStartRelocMmapAndTLSAlign(t *testing.T) {
	t.Parallel()

	mod := buildIdentityI32Module("main")

	compiled, err := x86_64.Compile(mod)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}

	for _, snippet := range []string{
		".L_start_trap:",
		"cmp edx, 0",
		"cmp edx, 8",
		"jne .L_start_trap",
		"cmp rax, -4095",
		"jae .L_start_trap",
		"mov r15, QWORD PTR [rbx + 24]",
		"add rsi, r15",
		"and rax, rdx",
	} {
		if !strings.Contains(compiled.AsmText, snippet) {
			t.Fatalf("_start asm missing %q:\n%s", snippet, compiled.AsmText)
		}
	}
}

func buildIdentityI32Module(name string) *ir.Module {
	mod := ir.NewModule()
	fn := buildIdentityI32Func(0, name)
	mod.Funcs = []*ir.Func{fn}
	mod.EntryFunc = 0

	return mod
}

func TestSFrameV3StructureFlagsAndRelocs(t *testing.T) {
	t.Parallel()

	const (
		flagFDESorted   = 0x01
		flagFP          = 0x02
		flagPCRel       = 0x04
		sframeHdrSize   = 28
		sframeFDEIdxLen = 16
	)

	mod := buildIdentityI32Module("main")

	compiledFP, err := x86_64.CompileWithOptions(mod, x86_64.CompileOptions{
		EmitAsm: false, StackProtector: false, Freestanding: false,
		PreserveFramePointer: true, EmitSFrame: true, NoCET: false, NoStackClash: false,
	})
	if err != nil {
		t.Fatalf("CompileWithOptions(FP) failed: %v", err)
	}

	verifySFrameHeaderV3(
		t, compiledFP.SFrame, compiledFP.SFrameRelocs, compiledFP.TextSymbols,
		flagFDESorted|flagFP|flagPCRel, 0xf0, sframeHdrSize, sframeFDEIdxLen,
	)

	compiledNoFP, err := x86_64.CompileWithOptions(mod, x86_64.CompileOptions{
		EmitAsm: false, StackProtector: false, Freestanding: false,
		PreserveFramePointer: false, EmitSFrame: true, NoCET: false, NoStackClash: false,
	})
	if err != nil {
		t.Fatalf("CompileWithOptions(no-FP) failed: %v", err)
	}

	verifySFrameHeaderV3(
		t, compiledNoFP.SFrame, compiledNoFP.SFrameRelocs, compiledNoFP.TextSymbols,
		flagFDESorted|flagPCRel, 0x00, sframeHdrSize, sframeFDEIdxLen,
	)

	verifyNakedOnlySFrameV3(t, flagFDESorted|flagPCRel, sframeHdrSize, sframeFDEIdxLen)
}

func verifyNakedOnlySFrameV3(t *testing.T, wantFlags byte, hdrSize, fdeIdxLen int) {
	t.Helper()

	nakedMod := &x86_64.MachModule{
		EntrySymbol: "naked_only",
		EmitCET:     false,
		Funcs: []*x86_64.MachFunc{{
			Name: "naked_only", Global: true, Naked: true, OmitFramePointer: false, DisableStackClash: false,
			Blocks: []x86_64.MachBlock{{
				ID: 0, Label: ".Lnaked", Params: nil, Succs: nil,
				Insts: []x86_64.MachInst{testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, "")},
			}},
			NextVReg: 0, VRegBanks: nil, StackSlots: nil, SlotOffsets: nil, FrameSize: 0,
			CalleeSaved: nil, SwitchTables: nil, UseStackProtector: false, HasCanary: false, CanaryOffset: 0,
		}},
		Rodata: nil,
		Bss:    nil,
	}

	_, nakedSyms, _, encErr := x86_64.EncodeModule(nakedMod)
	if encErr != nil {
		t.Fatalf("EncodeModule(naked) failed: %v", encErr)
	}

	nakedSFrame, nakedRelocs := x86_64.BuildSFrameV3WithRelocs(nakedMod, nakedSyms)
	verifySFrameHeaderV3(t, nakedSFrame, nakedRelocs, nakedSyms, wantFlags, 0x00, hdrSize, fdeIdxLen)
}

func verifySFrameHeaderV3(
	t *testing.T,
	data []byte,
	relocs []x86_64.DataReloc,
	syms []x86_64.TextSymbol,
	wantFlags, wantFixedFP byte,
	hdrSize, fdeIdxLen int,
) {
	t.Helper()

	verifySFramePreamble(t, data, wantFlags, wantFixedFP, hdrSize)

	numFDEs := binary.LittleEndian.Uint32(data[8:12])
	numFREs := binary.LittleEndian.Uint32(data[12:16])
	freLen := binary.LittleEndian.Uint32(data[16:20])
	fdeOff := binary.LittleEndian.Uint32(data[20:24])
	freOff := binary.LittleEndian.Uint32(data[24:28])

	if int(numFDEs) != len(syms) || fdeOff != 0 || int(freOff) != len(syms)*fdeIdxLen {
		t.Fatalf("header counts mismatch: numFDEs=%d fdeOff=%d freOff=%d", numFDEs, fdeOff, freOff)
	}

	if len(data) != hdrSize+int(freOff)+int(freLen) {
		t.Fatalf("total sframe size = %d, want %d", len(data), hdrSize+int(freOff)+int(freLen))
	}

	sumFREs := sumSFrameV3FRECounts(data, len(syms), hdrSize, fdeIdxLen, int(freOff))
	if numFREs != sumFREs || numFREs == freLen {
		t.Fatalf("sfh_num_fres = %d (sum=%d), sfh_fre_len = %d", numFREs, sumFREs, freLen)
	}

	verifySFrameRelocs(t, relocs, syms, hdrSize, fdeIdxLen)
}

func verifySFramePreamble(t *testing.T, data []byte, wantFlags, wantFixedFP byte, hdrSize int) {
	t.Helper()

	if len(data) < hdrSize {
		t.Fatalf("sframe too short: %d", len(data))
	}

	if magic := binary.LittleEndian.Uint16(data[0:2]); magic != 0xdee2 {
		t.Fatalf("magic = 0x%x, want 0xdee2", magic)
	}

	if data[2] != 3 || data[3] != wantFlags || data[5] != wantFixedFP {
		t.Fatalf("version=%d flags=0x%02x fpOff=0x%02x", data[2], data[3], data[5])
	}
}

func sumSFrameV3FRECounts(data []byte, numSyms, hdrSize, fdeIdxLen, freOff int) uint32 {
	var sumFREs uint32

	for idx := range numSyms {
		idxOff := hdrSize + idx*fdeIdxLen
		freSubOff := binary.LittleEndian.Uint32(data[idxOff+12 : idxOff+16])
		attrOff := hdrSize + freOff + int(freSubOff)
		sumFREs += uint32(binary.LittleEndian.Uint16(data[attrOff : attrOff+2]))
	}

	return sumFREs
}

func verifySFrameRelocs(t *testing.T, relocs []x86_64.DataReloc, syms []x86_64.TextSymbol, hdrSize, fdeIdxLen int) {
	t.Helper()

	if len(relocs) != len(syms) {
		t.Fatalf("relocs count = %d, want %d", len(relocs), len(syms))
	}

	for idx, rel := range relocs {
		wantOff := uint64(max(hdrSize+idx*fdeIdxLen, 0))
		if rel.Offset != wantOff || rel.Symbol != syms[idx].Name {
			t.Fatalf("reloc[%d] = %+v, want offset=%d sym=%q", idx, rel, wantOff, syms[idx].Name)
		}
	}
}

func TestCheckerRejectsUninitializedVRegAndVerifiesStackArgs(t *testing.T) {
	t.Parallel()

	// 1. Uninitialized VReg must be rejected by checker (no silent symUnknown skip).
	var badFn x86_64.MachFunc

	badFn.Name = "uninit_vreg"
	badFn.Global = true
	undef := badFn.NewVReg()
	badFn.Blocks = []x86_64.MachBlock{{
		ID: 0, Label: ".Lbad", Params: nil, Succs: nil,
		Insts: []x86_64.MachInst{
			testMachInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.VRegOf(undef), 0, 0, ""),
			testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
		},
	}}

	err := x86_64.AllocateRegistersAndVerify(&badFn)
	if !errors.Is(err, x86_64.ErrVerifyRegAlloc) {
		t.Fatalf("expected ErrVerifyRegAlloc for uninitialized VReg, got %v", err)
	}

	// 2. Function with 8 GPR args + 10 float args (both register & stack args) passes checker cleanly.
	mod := ir.NewModule()
	paramTypes := make([]ir.Type, 0, 18)

	for range 8 {
		paramTypes = append(paramTypes, ir.TypeI64)
	}

	for range 10 {
		paramTypes = append(paramTypes, ir.TypeF64)
	}

	irFn := newTestIRFunc(0, "many_args", paramTypes, []ir.Type{ir.TypeF64})
	bb0 := irFn.NewBlock()

	params := make([]ir.ValueID, len(paramTypes))
	for idx, typ := range paramTypes {
		params[idx] = irFn.NewBlockParam(bb0, typ)
	}

	gSum := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypeI64, gSum, []ir.ValueID{params[0], params[7]}))

	gAsF := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpSIToFP, ir.TypeF64, gAsF, []ir.ValueID{gSum}))

	fSum1 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFAdd, ir.TypeF64, fSum1, []ir.ValueID{params[8], params[17]}))

	fSum2 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFAdd, ir.TypeF64, fSum2, []ir.ValueID{fSum1, gAsF}))
	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{fSum2}))

	mod.Funcs = []*ir.Func{irFn}
	verifyIRAndCodegen(t, mod)
}

func TestFormatAsmGASEscapingCETAndBssSections(t *testing.T) {
	t.Parallel()

	const demoSym = "demo"

	mod := &x86_64.MachModule{
		EntrySymbol: demoSym,
		EmitCET:     true,
		Funcs: []*x86_64.MachFunc{{
			Name: demoSym, Global: true, Naked: true, OmitFramePointer: false, DisableStackClash: false,
			Blocks: []x86_64.MachBlock{{
				ID: 0, Label: ".Ldemo_0", Params: nil, Succs: nil,
				Insts: []x86_64.MachInst{testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, "")},
			}},
			NextVReg: 0, VRegBanks: nil, StackSlots: nil, SlotOffsets: nil, FrameSize: 0,
			CalleeSaved: nil, SwitchTables: nil, UseStackProtector: false, HasCanary: false, CanaryOffset: 0,
		}},
		Rodata: []x86_64.DataBlob{
			{Symbol: ".Lstr", Bytes: []byte("hi \"gas\"\n\\ok"), Align: 1, Relocs: nil},
			{Symbol: ".Lbin", Bytes: []byte{0x00, 0x07, 0xff}, Align: 4, Relocs: nil},
			{
				Symbol: ".Lvtable",
				Bytes:  make([]byte, 16),
				Align:  8,
				Relocs: []x86_64.DataReloc{
					{Offset: 0, Symbol: demoSym, Addend: 0},
					{Offset: 8, Symbol: ".Lstr", Addend: 4},
				},
			},
		},
		Bss: []x86_64.BssBlob{
			{Symbol: "g_counter", Size: 8, Align: 8, Global: true, IsThreadLocal: false},
			{Symbol: "g_tls_var", Size: 16, Align: 16, Global: true, IsThreadLocal: true},
		},
	}

	asm := x86_64.FormatAsm(mod)
	for _, want := range []string{
		`.ascii "hi \"gas\"\n\\ok"`,
		".byte 0x00, 0x07, 0xff",
		".quad demo",
		".quad .Lstr + 4",
		".section .bss",
		"g_counter:\n    .zero 8",
		`.section .tbss,"awT",@nobits`,
		"g_tls_var:\n    .zero 16",
		"    endbr64\n",
	} {
		if !strings.Contains(asm, want) {
			t.Fatalf("FormatAsm missing %q:\n%s", want, asm)
		}
	}
}

func TestScalarFloatNativeXMMAllocation(t *testing.T) {
	t.Parallel()

	mod := buildScalarFloatSuiteModule()
	compiled := verifyIRAndCodegen(t, mod)

	for _, forbidden := range []string{"# float_bin", "# float_cmp"} {
		if strings.Contains(compiled.AsmText, forbidden) {
			t.Fatalf("expected native XMM scalar float ops, found legacy %q:\n%s", forbidden, compiled.AsmText)
		}
	}

	for _, want := range []string{"addsd", "mulsd", "ucomisd", "pxor", "movsd"} {
		if !strings.Contains(compiled.AsmText, want) {
			t.Fatalf("expected %q in scalar float asm:\n%s", want, compiled.AsmText)
		}
	}

	verifyObjectWithObjdump(t, compiled, nil)
}

func buildScalarFloatSuiteModule() *ir.Module {
	mod := ir.NewModule()
	irFn := newTestIRFunc(
		0, "float_suite",
		[]ir.Type{ir.TypeF64, ir.TypeF32, ir.TypeI64, ir.TypePtr},
		[]ir.Type{ir.TypeF64},
	)
	bb0 := irFn.NewBlock()
	argF64 := irFn.NewBlockParam(bb0, ir.TypeF64)
	argF32 := irFn.NewBlockParam(bb0, ir.TypeF32)
	argI64 := irFn.NewBlockParam(bb0, ir.TypeI64)
	argPtr := irFn.NewBlockParam(bb0, ir.TypePtr)

	backF64 := appendFloatArithAndMemOps(irFn, bb0, argF64, argF32, argI64, argPtr)
	finalSum := appendFloatConvAndVecOps(irFn, bb0, backF64, argF64)

	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{finalSum}))
	mod.Funcs = []*ir.Func{irFn}

	return mod
}

func appendFloatArithAndMemOps(
	irFn *ir.Func,
	bb0 ir.BlockID,
	argF64, argF32, argI64, argPtr ir.ValueID,
) ir.ValueID {
	extF64 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFPExt, ir.TypeF64, extF64, []ir.ValueID{argF32}))

	cF64 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	constInst := makeIRInst(ir.OpConstFloat, ir.TypeF64, cF64, nil)
	constInst.ImmInt = math.Float64bits(2.5)
	irFn.AppendInst(bb0, constInst)

	prod := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFMul, ir.TypeF64, prod, []ir.ValueID{argF64, cF64}))

	neg := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFNeg, ir.TypeF64, neg, []ir.ValueID{prod}))

	fromU64 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpUIToFP, ir.TypeF64, fromU64, []ir.ValueID{argI64}))

	sum := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFAdd, ir.TypeF64, sum, []ir.ValueID{neg, extF64}))

	sum2 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFAdd, ir.TypeF64, sum2, []ir.ValueID{sum, fromU64}))
	irFn.AppendInst(bb0, makeIRInst(ir.OpStore, ir.TypeVoid, ir.NoValueID, []ir.ValueID{argPtr, sum2}))

	loaded := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpLoad, ir.TypeF64, loaded, []ir.ValueID{argPtr}))

	bitsVal := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpBitCast, ir.TypeI64, bitsVal, []ir.ValueID{loaded}))

	backF64 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpBitCast, ir.TypeF64, backF64, []ir.ValueID{bitsVal}))

	return backF64
}

func appendFloatConvAndVecOps(irFn *ir.Func, bb0 ir.BlockID, backF64, argF64 ir.ValueID) ir.ValueID {
	cmpRes := irFn.NewValue(ir.TypeI8, bb0, ir.NoInstID)
	fcmp := makeIRInst(ir.OpFCmp, ir.TypeI8, cmpRes, []ir.ValueID{backF64, argF64})
	fcmp.CmpPred = ir.CmpSLt
	irFn.AppendInst(bb0, fcmp)

	toU64 := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFPToUI, ir.TypeI64, toU64, []ir.ValueID{backF64}))

	asF32 := irFn.NewValue(ir.TypeF32, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFPTrunc, ir.TypeF32, asF32, []ir.ValueID{backF64}))

	splat := irFn.NewValue(ir.TypeV128, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpVSplatF64, ir.TypeV128, splat, []ir.ValueID{backF64}))

	lane1 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	extLane := makeIRInst(ir.OpVExtractLane, ir.TypeF64, lane1, []ir.ValueID{splat})
	extLane.ImmInt = 1
	irFn.AppendInst(bb0, extLane)

	backF64FromU := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpSIToFP, ir.TypeF64, backF64FromU, []ir.ValueID{toU64}))
	asF64Again := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFPExt, ir.TypeF64, asF64Again, []ir.ValueID{asF32}))
	finalSum := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFAdd, ir.TypeF64, finalSum, []ir.ValueID{lane1, backF64FromU}))
	finalSum2 := irFn.NewValue(ir.TypeF64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFAdd, ir.TypeF64, finalSum2, []ir.ValueID{finalSum, asF64Again}))

	return finalSum2
}

func TestOmitFramePointerReleaseFastAndCFI(t *testing.T) {
	t.Parallel()

	verifyFramelessLeafNoFP(t)

	mod := buildNonLeafOmitFPModule()
	opts := x86_64.CompileOptions{
		EmitAsm: true, StackProtector: true, Freestanding: true,
		PreserveFramePointer: false, EmitSFrame: true, NoCET: false, NoStackClash: false,
	}

	machMod, err := x86_64.SelectModuleWithOptions(mod, opts)
	if err != nil {
		t.Fatalf("SelectModuleWithOptions(no-FP) failed: %v", err)
	}

	for _, machFn := range machMod.Funcs {
		allocErr := x86_64.AllocateRegistersAndVerify(machFn)
		if allocErr != nil {
			t.Fatalf("AllocateRegistersAndVerify(%s) failed: %v", machFn.Name, allocErr)
		}
	}

	compiled, err := x86_64.CompileWithOptions(mod, opts)
	if err != nil {
		t.Fatalf("CompileWithOptions(non-leaf no-FP) failed: %v", err)
	}

	if strings.Contains(compiled.AsmText, "push rbp") || strings.Contains(compiled.AsmText, "mov rbp, rsp") {
		t.Fatalf("expected frame pointer omitted in release-fast asm:\n%s", compiled.AsmText)
	}

	hasRSPCanary := strings.Contains(compiled.AsmText, "stack_canary_set [rsp")
	if !hasRSPCanary || len(compiled.EhFrame) == 0 || len(compiled.SFrame) == 0 {
		t.Fatalf("expected RSP canary and CFI sections in no-FP output:\n%s", compiled.AsmText)
	}

	verifyObjectWithObjdump(t, compiled, nil)
}

func verifyFramelessLeafNoFP(t *testing.T) {
	t.Helper()

	leafMod := buildIdentityI32Module("leaf_id")

	leafCompiled, err := x86_64.CompileWithOptions(leafMod, x86_64.CompileOptions{
		EmitAsm: true, StackProtector: false, Freestanding: true,
		PreserveFramePointer: false, EmitSFrame: true, NoCET: false, NoStackClash: false,
	})
	if err != nil {
		t.Fatalf("CompileWithOptions(leaf no-FP) failed: %v", err)
	}

	if strings.Contains(leafCompiled.AsmText, "push rbp") || strings.Contains(leafCompiled.AsmText, "pop rbp") {
		t.Fatalf("expected no frame pointer push/pop in leaf release-fast asm:\n%s", leafCompiled.AsmText)
	}
}

func buildNonLeafOmitFPModule() *ir.Module {
	mod := ir.NewModule()
	callee := buildEightArgCallee()

	caller := newTestIRFunc(
		1, "non_leaf_caller",
		[]ir.Type{ir.TypeI64, ir.TypeI64, ir.TypeI64, ir.TypeI64, ir.TypeI64, ir.TypeI64, ir.TypeI64},
		[]ir.Type{ir.TypeI64},
	)
	caller.StackSlots = []ir.StackSlot{{ID: 0, Size: 16, Align: 8}}

	bb0 := caller.NewBlock()

	args := make([]ir.ValueID, 7)
	for idx := range 7 {
		args[idx] = caller.NewBlockParam(bb0, ir.TypeI64)
	}

	slotPtr := caller.NewValue(ir.TypePtr, bb0, ir.NoInstID)
	caller.AppendInst(bb0, makeIRInst(ir.OpStackAddr, ir.TypePtr, slotPtr, nil))
	caller.AppendInst(bb0, makeIRInst(ir.OpStore, ir.TypeVoid, ir.NoValueID, []ir.ValueID{slotPtr, args[6]}))

	callArgs := []ir.ValueID{args[0], args[1], args[2], args[3], args[4], args[5], args[6], args[0]}
	callRes := caller.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	callInst := makeIRInst(ir.OpCall, ir.TypeI64, callRes, callArgs)
	callInst.Callee = 0
	caller.AppendInst(bb0, callInst)

	reloaded := caller.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	caller.AppendInst(bb0, makeIRInst(ir.OpLoad, ir.TypeI64, reloaded, []ir.ValueID{slotPtr}))

	sum := caller.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	caller.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypeI64, sum, []ir.ValueID{callRes, reloaded}))
	caller.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{sum}))

	mod.Funcs = []*ir.Func{callee, caller}
	mod.EntryFunc = 1

	return mod
}

func TestSIBAddressingModeFoldingAndThreeSpillStore(t *testing.T) {
	t.Parallel()

	mod := ir.NewModule()
	irFn := newTestIRFunc(0, "sib_kernel", []ir.Type{ir.TypePtr, ir.TypeI64}, []ir.Type{ir.TypeI64})
	bb0 := irFn.NewBlock()
	base := irFn.NewBlockParam(bb0, ir.TypePtr)
	idx := irFn.NewBlockParam(bb0, ir.TypeI64)

	shiftVal := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	shlAmt := makeIRInst(ir.OpConstInt, ir.TypeI64, shiftVal, nil)
	shlAmt.ImmInt = 3
	irFn.AppendInst(bb0, shlAmt)

	scaled8 := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpShl, ir.TypeI64, scaled8, []ir.ValueID{idx, shiftVal}))

	elemPtr := irFn.NewValue(ir.TypePtr, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypePtr, elemPtr, []ir.ValueID{base, scaled8}))

	loaded := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	loadInst := makeIRInst(ir.OpLoad, ir.TypeI64, loaded, []ir.ValueID{elemPtr})
	loadInst.ImmInt = 16
	irFn.AppendInst(bb0, loadInst)

	storeInst := makeIRInst(ir.OpStore, ir.TypeVoid, ir.NoValueID, []ir.ValueID{elemPtr, loaded})
	storeInst.ImmInt = 24
	irFn.AppendInst(bb0, storeInst)
	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{loaded}))

	mod.Funcs = []*ir.Func{irFn}
	compiled := verifyIRAndCodegen(t, mod)

	if !strings.Contains(compiled.AsmText, "*8 + 16]") || !strings.Contains(compiled.AsmText, "*8 + 24]") {
		t.Fatalf("expected SIB [base + index*8 + disp] folding in asm:\n%s", compiled.AsmText)
	}

	verifyObjectWithObjdump(t, compiled, []string{"*8+0x10]", "*8+0x18]"})

	// Test 3-spill SIB store (base, index, and value all spilled simultaneously).
	threeSpillFn := buildThreeSpillSIBStoreFunc()

	allocErr := x86_64.AllocateRegistersAndVerify(threeSpillFn)
	if allocErr != nil {
		t.Fatalf("AllocateRegistersAndVerify(3-spill SIB store) failed: %v", allocErr)
	}

	code, _, _, encErr := x86_64.EncodeModule(&x86_64.MachModule{
		EntrySymbol: "sib_3spill",
		EmitCET:     false,
		Funcs:       []*x86_64.MachFunc{threeSpillFn},
		Rodata:      nil,
		Bss:         nil,
	})
	if encErr != nil || len(code) == 0 {
		t.Fatalf("EncodeModule(3-spill SIB store) failed: err=%v len=%d", encErr, len(code))
	}
}

func buildThreeSpillSIBStoreFunc() *x86_64.MachFunc {
	const pressureRegs = 15

	var machFunc x86_64.MachFunc

	machFunc.Name = "sib_3spill"
	machFunc.Global = true

	blk := x86_64.MachBlock{ID: 0, Label: ".Lsib3", Params: nil, Insts: nil, Succs: nil}

	// Define base, index, and value via non-rematerializable loads so they spill to stack slots.
	baseV := machFunc.NewVReg()
	idxV := machFunc.NewVReg()
	valV := machFunc.NewVReg()

	blk.Insts = append(blk.Insts,
		testMachInst(x86_64.MOpMovLoad, x86_64.Size64, x86_64.VRegOf(baseV), x86_64.PReg(x86_64.RDI), 0, 0, ""),
		testMachInst(x86_64.MOpMovLoad, x86_64.Size64, x86_64.VRegOf(idxV), x86_64.PReg(x86_64.RSI), 0, 0, ""),
		testMachInst(x86_64.MOpMovLoad, x86_64.Size64, x86_64.VRegOf(valV), x86_64.PReg(x86_64.RDX), 0, 0, ""),
	)

	// Force all GPRs to be occupied by shorter-lived non-remat values.
	clutter := make([]x86_64.VReg, pressureRegs)

	for idx := range pressureRegs {
		vr := machFunc.NewVReg()
		clutter[idx] = vr
		blk.Insts = append(blk.Insts, testMachInst(
			x86_64.MOpMovLoad, x86_64.Size64, x86_64.VRegOf(vr), x86_64.PReg(x86_64.RDI), 0, int32(idx*8), "",
		))
	}

	sibStore := testMachInst(x86_64.MOpMovStore, x86_64.Size64, x86_64.VRegOf(baseV), x86_64.VRegOf(valV), 0, 16, "")
	sibStore.Index = x86_64.VRegOf(idxV)
	sibStore.Scale = 8
	blk.Insts = append(blk.Insts, sibStore)

	acc := machFunc.NewVReg()
	blk.Insts = append(blk.Insts,
		testMachInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(clutter[0]), 0, 0, ""),
	)

	for idx := 1; idx < pressureRegs; idx++ {
		blk.Insts = append(blk.Insts,
			testMachInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(clutter[idx]), 0, 0, ""),
		)
	}

	blk.Insts = append(blk.Insts,
		testMachInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(baseV), 0, 0, ""),
		testMachInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(idxV), 0, 0, ""),
		testMachInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(valV), 0, 0, ""),
		testMachInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.VRegOf(acc), 0, 0, ""),
		testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
	)

	machFunc.Blocks = []x86_64.MachBlock{blk}

	return &machFunc
}

func TestHardwareMathBitIntrinsicsAndObjdump(t *testing.T) {
	t.Parallel()

	mod := buildHardwareIntrinsicsModule()
	compiled := verifyIRAndCodegen(t, mod)
	verifyObjectWithObjdump(t, compiled, []string{
		"sqrtss", "sqrtsd", "lzcnt", "tzcnt", "popcnt", "rol", "bswap",
	})
}

func buildHardwareIntrinsicsModule() *ir.Module {
	mod := ir.NewModule()
	irFn := newTestIRFunc(
		0, "hw_intrinsics",
		[]ir.Type{ir.TypeF32, ir.TypeF64, ir.TypeI32, ir.TypeI64, ir.TypeI16},
		[]ir.Type{ir.TypeI64},
	)
	bb0 := irFn.NewBlock()
	pF32 := irFn.NewBlockParam(bb0, ir.TypeF32)
	pF64 := irFn.NewBlockParam(bb0, ir.TypeF64)
	pI32 := irFn.NewBlockParam(bb0, ir.TypeI32)
	pI64 := irFn.NewBlockParam(bb0, ir.TypeI64)
	pI16 := irFn.NewBlockParam(bb0, ir.TypeI16)

	s32 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_sqrt_f32", ir.TypeF32, pF32)
	s64 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_sqrt_f64", ir.TypeF64, pF64)
	s32i := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFPToSI, ir.TypeI64, s32i, []ir.ValueID{s32}))
	s64i := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpFPToSI, ir.TypeI64, s64i, []ir.ValueID{s64}))

	bitSum := appendBitIntrinsicCalls(irFn, bb0, pI16, pI32, pI64)

	acc := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypeI64, acc, []ir.ValueID{s32i, s64i}))
	total := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypeI64, total, []ir.ValueID{acc, bitSum}))
	irFn.AppendInst(bb0, makeIRInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{total}))
	mod.Funcs = []*ir.Func{irFn}

	return mod
}

func appendIntrinsicRTCall(irFn *ir.Func, bb0 ir.BlockID, sym string, typ ir.Type, arg ir.ValueID) ir.ValueID {
	res := irFn.NewValue(typ, bb0, ir.NoInstID)
	inst := makeIRInst(ir.OpCallRuntime, typ, res, []ir.ValueID{arg})
	inst.RuntimeSym = sym
	irFn.AppendInst(bb0, inst)

	return res
}

func appendBitIntrinsicCalls(irFn *ir.Func, bb0 ir.BlockID, pI16, pI32, pI64 ir.ValueID) ir.ValueID {
	c32 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_clz_u32", ir.TypeI32, pI32)
	c64 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_clz_u64", ir.TypeI64, pI64)
	t32 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_ctz_u32", ir.TypeI32, pI32)
	t64 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_ctz_u64", ir.TypeI64, pI64)
	pop32 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_popcnt_u32", ir.TypeI32, pI32)
	pop64 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_popcnt_u64", ir.TypeI64, pI64)
	bs16 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_bswap_u16", ir.TypeI16, pI16)
	bs32 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_bswap_u32", ir.TypeI32, pI32)
	bs64 := appendIntrinsicRTCall(irFn, bb0, "__tmznr_bswap_u64", ir.TypeI64, pI64)

	acc32 := c32

	for _, val := range []ir.ValueID{t32, pop32, bs32} {
		next := irFn.NewValue(ir.TypeI32, bb0, ir.NoInstID)
		irFn.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypeI32, next, []ir.ValueID{acc32, val}))
		acc32 = next
	}

	ext32 := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpZExt, ir.TypeI64, ext32, []ir.ValueID{acc32}))
	ext16 := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
	irFn.AppendInst(bb0, makeIRInst(ir.OpZExt, ir.TypeI64, ext16, []ir.ValueID{bs16}))

	acc64 := c64

	for _, val := range []ir.ValueID{t64, pop64, bs64, ext32, ext16} {
		next := irFn.NewValue(ir.TypeI64, bb0, ir.NoInstID)
		irFn.AppendInst(bb0, makeIRInst(ir.OpAdd, ir.TypeI64, next, []ir.ValueID{acc64, val}))
		acc64 = next
	}

	return acc64
}

func TestLargeCFGLinearScanRangesOrdering(t *testing.T) {
	t.Parallel()

	const numBlocks = 128

	var machFunc x86_64.MachFunc

	machFunc.Name = "large_cfg"
	machFunc.Global = true
	machFunc.Blocks = make([]x86_64.MachBlock, numBlocks)

	acc := machFunc.NewVReg()
	step := machFunc.NewVReg()

	machFunc.Blocks[0] = x86_64.MachBlock{
		ID: 0, Label: ".Lcfg_0", Params: nil, Succs: []int{1},
		Insts: []x86_64.MachInst{
			testMachInst(x86_64.MOpMovRI, x86_64.Size64, x86_64.VRegOf(acc), x86_64.NoReg(), 1, 0, ""),
			testMachInst(x86_64.MOpMovRI, x86_64.Size64, x86_64.VRegOf(step), x86_64.NoReg(), 3, 0, ""),
			makeTestJmp(1),
		},
	}

	for idx := 1; idx < numBlocks-1; idx++ {
		machFunc.Blocks[idx] = x86_64.MachBlock{
			ID: idx, Label: ".Lcfg_mid", Params: nil, Succs: []int{idx + 1},
			Insts: []x86_64.MachInst{
				testMachInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(step), 0, 0, ""),
				makeTestJmp(idx + 1),
			},
		}
	}

	machFunc.Blocks[numBlocks-1] = x86_64.MachBlock{
		ID: numBlocks - 1, Label: ".Lcfg_end", Params: nil, Succs: nil,
		Insts: []x86_64.MachInst{
			testMachInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.VRegOf(acc), 0, 0, ""),
			testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
		},
	}

	allocErr := x86_64.AllocateRegistersAndVerify(&machFunc)
	if allocErr != nil {
		t.Fatalf("AllocateRegistersAndVerify(large CFG) failed: %v", allocErr)
	}
}

func makeTestJmp(target int) x86_64.MachInst {
	inst := testMachInst(x86_64.MOpJmp, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, "")
	inst.TargetBlock = target

	return inst
}

func verifyObjectWithObjdump(t *testing.T, compiled *x86_64.CompiledObject, expected []string) {
	t.Helper()

	objdumpPath, lookErr := exec.LookPath("objdump")
	if lookErr != nil {
		return
	}

	elfSyms := make([]elf64.Symbol, 0, len(compiled.TextSymbols))
	for _, sym := range compiled.TextSymbols {
		elfSyms = append(elfSyms, elf64.Symbol{
			Name: sym.Name, Section: elf64.SectionText, Offset: sym.Offset,
			Size: sym.Size, Global: sym.Global, Weak: false, IsFunc: true,
		})
	}

	objBytes, err := elf64.WriteObject(&elf64.Object{
		Text: compiled.Text, Rodata: nil, Data: nil, BssSize: 0,
		TextAlign: 0, RodataAlign: 0, DataAlign: 0, BssAlign: 0,
		Symbols: elfSyms, Relocs: nil, RodataRelocs: nil, DataRelocs: nil,
	})
	if err != nil {
		t.Fatalf("elf64.WriteObject failed: %v", err)
	}

	objPath := filepath.Join(t.TempDir(), "probe.o")

	writeErr := os.WriteFile(objPath, objBytes, encodeTestPerm)
	if writeErr != nil {
		t.Fatalf("write obj: %v", writeErr)
	}

	// #nosec G204 -- objdumpPath is resolved via LookPath("objdump") and objPath is in t.TempDir().
	cmd := exec.CommandContext(t.Context(), objdumpPath, "-d", "-M", "intel", objPath)

	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		t.Fatalf("objdump failed: %v\n%s", runErr, string(output))
	}

	disasm := string(output)
	if strings.Contains(disasm, "(bad)") {
		t.Fatalf("objdump found invalid encoding:\n%s", disasm)
	}

	for _, want := range expected {
		if !strings.Contains(disasm, want) {
			t.Fatalf("objdump missing %q:\n%s", want, disasm)
		}
	}
}
