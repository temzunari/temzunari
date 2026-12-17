package x86_64

import "github.com/temzunari/temzunari/internal/ir"

const (
	entrySymbolName  = "_start"
	startStubInitCap = 8

	linuxSysWrite     = 1
	linuxSysExitGroup = 231
	linuxStderrFD     = 2
	trapExitStatus    = 1
)

// buildStartStub creates the no-libc Linux x86-64 `_start` entry point.
func buildStartStub(mainSym string, hasInit bool, initSym string) *MachFunc {
	insts := make([]MachInst, 0, startStubInitCap)
	insts = append(insts, makeXorRR(RBP, RBP))

	if hasInit && initSym != "" {
		insts = append(insts, makeCallInst(initSym))
	}

	insts = append(insts,
		makeCallInst(mainSym),
		makeMovRI(PReg(RAX), linuxSysExitGroup),
		makeXorRR(RDI, RDI),
		makeSyscallInst(),
		makeUD2(),
	)

	return &MachFunc{
		Name:   entrySymbolName,
		Global: true,
		Blocks: []MachBlock{
			{
				ID:     0,
				Label:  ".L_start_entry",
				Params: nil,
				Insts:  insts,
				Succs:  nil,
			},
		},
		NextVReg:    0,
		StackSlots:  nil,
		SlotOffsets: nil,
		FrameSize:   0,
		CalleeSaved: nil,
	}
}

func buildRuntimeStubs() []*MachFunc {
	return []*MachFunc{buildTrapStub()}
}

// buildTrapStub emits `__tmznr_trap(ptr: rdi, len: rsi)`.
func buildTrapStub() *MachFunc {
	return &MachFunc{
		Name:   ir.RuntimeTrap,
		Global: true,
		Blocks: []MachBlock{
			{
				ID:     0,
				Label:  ".L_trap_entry",
				Params: nil,
				Insts: []MachInst{
					makeMovRR64(PReg(RDX), PReg(RSI)),
					makeMovRR64(PReg(RSI), PReg(RDI)),
					makeMovRI(PReg(RDI), linuxStderrFD),
					makeMovRI(PReg(RAX), linuxSysWrite),
					makeSyscallInst(),
					makeMovRI(PReg(RAX), linuxSysExitGroup),
					makeMovRI(PReg(RDI), trapExitStatus),
					makeSyscallInst(),
					makeUD2(),
				},
				Succs: nil,
			},
		},
		NextVReg:    0,
		StackSlots:  nil,
		SlotOffsets: nil,
		FrameSize:   0,
		CalleeSaved: nil,
	}
}

func makeXorRR(dst, src PhysReg) MachInst {
	return MachInst{
		Op: MOpXorRR, Size: Size32, Dst: PReg(dst), Src: PReg(src),
		Imm: 0, Disp: 0, CC: CCO, Sym: "", TargetBlock: 0, Copies: nil, CallArgs: nil, CallRets: nil,
	}
}

func makeAddRI(dst PhysReg, imm int64) MachInst {
	return MachInst{
		Op: MOpAddRI, Size: Size64, Dst: PReg(dst), Src: NoReg(),
		Imm: imm, Disp: 0, CC: CCO, Sym: "", TargetBlock: 0, Copies: nil, CallArgs: nil, CallRets: nil,
	}
}

func makeSubRI(dst PhysReg, imm int64) MachInst {
	return MachInst{
		Op: MOpSubRI, Size: Size64, Dst: PReg(dst), Src: NoReg(),
		Imm: imm, Disp: 0, CC: CCO, Sym: "", TargetBlock: 0, Copies: nil, CallArgs: nil, CallRets: nil,
	}
}

func makeCallInst(sym string) MachInst {
	return MachInst{
		Op: MOpCallSym, Size: Size64, Dst: NoReg(), Src: NoReg(),
		Imm: 0, Disp: 0, CC: CCO, Sym: sym, TargetBlock: 0, Copies: nil, CallArgs: nil, CallRets: nil,
	}
}

func makeSyscallInst() MachInst {
	return MachInst{
		Op: MOpSyscall, Size: Size64, Dst: NoReg(), Src: NoReg(),
		Imm: 0, Disp: 0, CC: CCO, Sym: "", TargetBlock: 0, Copies: nil, CallArgs: nil, CallRets: nil,
	}
}
