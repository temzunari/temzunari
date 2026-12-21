package x86_64_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
)

func buildHighPressureFunc() *x86_64.MachFunc {
	machFunc := &x86_64.MachFunc{
		Name:              "pressure_test",
		Global:            true,
		Naked:             false,
		OmitFramePointer:  false,
		DisableStackClash: false,
		Blocks:            []x86_64.MachBlock{
			{ID: 0, Label: ".Lentry", Params: nil, Insts: nil, Succs: nil},
		},
		NextVReg:          0,
		VRegBanks:         nil,
		StackSlots:        nil,
		SlotOffsets:       nil,
		FrameSize:         0,
		CalleeSaved:       nil,
		SwitchTables:      nil,
		UseStackProtector: false,
		HasCanary:         false,
		CanaryOffset:      0,
	}

	const liveCount = 16

	vregs := make([]x86_64.VReg, liveCount)

	for idx := range liveCount {
		vreg := machFunc.NewVReg()
		vregs[idx] = vreg
		machFunc.Blocks[0].Insts = append(machFunc.Blocks[0].Insts, testMachInst(
			x86_64.MOpMovRI, x86_64.Size32, x86_64.VRegOf(vreg), x86_64.NoReg(), int64(idx+1), 0, "",
		))
	}

	machFunc.Blocks[0].Insts = append(machFunc.Blocks[0].Insts, testMachInst(
		x86_64.MOpCallSym, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, "helper",
	))

	acc := machFunc.NewVReg()
	machFunc.Blocks[0].Insts = append(machFunc.Blocks[0].Insts, testMachInst(
		x86_64.MOpMovRI, x86_64.Size32, x86_64.VRegOf(acc), x86_64.NoReg(), 0, 0, "",
	))

	for _, vreg := range vregs {
		machFunc.Blocks[0].Insts = append(machFunc.Blocks[0].Insts, testMachInst(
			x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(vreg), 0, 0, "",
		))
	}

	machFunc.Blocks[0].Insts = append(machFunc.Blocks[0].Insts,
		testMachInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.VRegOf(acc), 0, 0, ""),
		testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
	)

	return machFunc
}

func testMachInst(
	machOp x86_64.MachOp,
	size x86_64.OpSize,
	dst, src x86_64.Reg,
	imm int64,
	disp int32,
	sym string,
) x86_64.MachInst {
	return x86_64.MachInst{
		Op:          machOp,
		Size:        size,
		Dst:         dst,
		Src:         src,
		Index:       x86_64.NoReg(),
		Scale:       0,
		Imm:         imm,
		Disp:        disp,
		CC:          x86_64.CCO,
		Sym:         sym,
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func TestLinearScanHandlesHighRegisterPressureAndCallClobbers(t *testing.T) {
	t.Parallel()

	machFunc := buildHighPressureFunc()

	err := x86_64.AllocateRegistersAndVerify(machFunc)
	if err != nil {
		t.Fatalf("AllocateRegistersAndVerify failed: %v", err)
	}

	if len(machFunc.CalleeSaved) == 0 {
		t.Fatal("expected callee-saved registers to be used across call")
	}

	if machFunc.FrameSize <= 0 {
		t.Fatalf("expected non-zero spill frame size for 16 live vregs, got %d", machFunc.FrameSize)
	}

	code, _, _, encErr := x86_64.EncodeModule(&x86_64.MachModule{
		EntrySymbol: "pressure_test",
		Funcs:       []*x86_64.MachFunc{machFunc},
		Rodata:      nil,
		Bss:         nil,
		EmitCET:     false,
	})
	if encErr != nil {
		t.Fatalf("EncodeModule after regalloc failed: %v", encErr)
	}

	if len(code) == 0 {
		t.Fatal("expected non-empty machine code")
	}
}
