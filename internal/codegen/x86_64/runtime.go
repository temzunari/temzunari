package x86_64

import "github.com/temzunari/temzunari/internal/ir"

const (
	entrySymbolName        = "_start"
	initSPSymbolName       = "__tmznr_init_sp"
	getInitSPSymbolName    = "__tmznr_get_init_sp"
	imageBasePtrSymbolName = "__tmznr_image_base_ptr"
	tlsInfoPtrSymbolName   = "__tmznr_tls_info_ptr"
	cloneThreadSymbolName  = "__tmznr_clone_thread"
	stackChkFailSymbolName = "__stack_chk_fail"
	stackChkMsgSymbolName  = ".L_tmznr_stack_chk_msg"
	stackChkMsgText        = "stack smashing detected\n"
	relaDynStartSymbol     = "__re" + "la_dyn_start"
	relaDynEndSymbol       = "__re" + "la_dyn_end"

	linuxSysWrite     = 1
	linuxSysMmap      = 9
	linuxSysMprotect  = 10
	linuxSysClone     = 56
	linuxSysExit      = 60
	linuxSysArchPrctl = 158
	linuxSysExitGroup = 231

	linuxStderrFD      = 2
	linuxEINTR         = -4
	linuxMaxErrno      = -4095
	linuxProtRead      = 1
	linuxProtReadWrite = 3
	linuxMapPrivAnon   = 0x22
	linuxArchSetFS     = 0x1002
	linuxATRandom      = 25
	tcbReserveBytes    = 64
	tcbCanaryOffset    = 0x28
	relaInfoOffset     = 8
	relaAddendOffset   = 16
	relaDynStride      = 24
	relaTypeNone       = 0
	relaTypeRelative   = 8
	auxvPairStride     = 16
	ptrShiftLog2       = 3
	tlsInfoMemSzOff    = 16
	tlsInfoAlignOff    = 24
	fallbackCanary     = 0x595e9fbd94fda766

	trapExitStatus     = 1
	stackChkExitStatus = 134
)

const (
	startBBEntry = iota
	startBBRelaLoop
	startBBRelaNext
	startBBRelro
	startBBAuxvScan
	startBBEnvSkip
	startBBAuxvLoop
	startBBAuxvNext
	startBBTLSSetup
	startBBTcbFinish
	startBBInitArray
	startBBCallMain
	startBBFiniArray
	startBBExit
	startBBTrap
)

// buildStartStub creates the no-libc Linux x86-64 `_start` runtime bootstrap:
// saves initial stack pointer (argc/argv/envp/auxv), applies Static-PIE R_X86_64_RELATIVE
// self-relocations, enforces RELRO via mprotect, initializes Variant II TLS + FS:[0x28] stack canary
// from AT_RANDOM via mmap + arch_prctl, runs .init_array / __tmznr_init_globals / main / .fini_array,
// and exits with main's exit code.
func buildStartStub(
	mainSym string,
	hasInit bool,
	initSym string,
	retKind ir.EntryReturnKind,
	entryResultSize uint64,
) *MachFunc {
	blocks := make([]MachBlock, 0, startBBTrap+1)
	blocks = append(blocks, buildStartRelocBlocks()...)
	blocks = append(blocks, buildStartAuxvBlocks()...)
	blocks = append(blocks, buildStartTLSBlocks()...)
	blocks = append(blocks, buildStartMainBlocks(mainSym, hasInit, initSym, retKind, entryResultSize)...)

	return newNakedStubFunc(entrySymbolName, blocks)
}

func buildStartRelocBlocks() []MachBlock {
	entryInsts := []MachInst{
		makeXorRR(RBP, RBP),
		makeMovRR64(PReg(R15), PReg(RSP)),
		makeAndRI(RSP, -stackAlign16),
		makeLeaRip(PReg(RAX), initSPSymbolName),
		makeMovStore(Size64, PReg(RAX), PReg(R15), 0),
		makeLeaRip(PReg(R12), "__tmznr_image_base"),
		makeLeaRip(PReg(R13), relaDynStartSymbol),
		makeLeaRip(PReg(R14), relaDynEndSymbol),
	}

	relaLoopInsts := []MachInst{
		makeOpRR(MOpCmpRR, Size64, PReg(R13), PReg(R14)),
		makeJccInst(CCAE, startBBRelro),
		// Relocation type occupies the low 32 bits of the ELF64 reloc entry's r_info field.
		makeMovLoad(Size32, PReg(RDX), PReg(R13), relaInfoOffset),
		makeOpRI(MOpCmpRI, Size32, PReg(RDX), relaTypeNone),
		makeJccInst(CCE, startBBRelaNext),
		makeOpRI(MOpCmpRI, Size32, PReg(RDX), relaTypeRelative),
		makeJccInst(CCNE, startBBTrap),
		makeMovLoad(Size64, PReg(RAX), PReg(R13), 0),
		makeMovLoad(Size64, PReg(RCX), PReg(R13), relaAddendOffset),
		makeOpRR(MOpAddRR, Size64, PReg(RAX), PReg(R12)),
		makeOpRR(MOpAddRR, Size64, PReg(RCX), PReg(R12)),
		makeMovStore(Size64, PReg(RAX), PReg(RCX), 0),
		makeJmpInst(startBBRelaNext),
	}

	relaNextInsts := []MachInst{
		makeAddRI(R13, relaDynStride),
		makeJmpInst(startBBRelaLoop),
	}

	relroInsts := []MachInst{
		makeLeaRip(PReg(RDI), "__relro_start"),
		makeLeaRip(PReg(RSI), "__relro_end"),
		makeOpRR(MOpSubRR, Size64, PReg(RSI), PReg(RDI)),
		makeOpRR(MOpTestRR, Size64, PReg(RSI), PReg(RSI)),
		makeJccInst(CCE, startBBAuxvScan),
		makeMovRI(PReg(RAX), linuxSysMprotect),
		makeMovRI(PReg(RDX), linuxProtRead),
		makeSyscallInst(),
	}

	return []MachBlock{
		newStubBlock(startBBEntry, ".L_start_entry", entryInsts),
		newStubBlock(startBBRelaLoop, ".L_start_reloc_loop", relaLoopInsts),
		newStubBlock(startBBRelaNext, ".L_start_reloc_next", relaNextInsts),
		newStubBlock(startBBRelro, ".L_start_relro", relroInsts),
	}
}

func buildStartAuxvBlocks() []MachBlock {
	auxvScanInsts := []MachInst{
		makeMovLoad(Size64, PReg(RAX), PReg(R15), 0),
		makeLeaMem(PReg(R13), PReg(R15), slotSizeBytes),
		makeAddRI(RAX, 1),
		makeShiftRI(MOpShlRI, Size64, PReg(RAX), ptrShiftLog2),
		makeOpRR(MOpAddRR, Size64, PReg(R13), PReg(RAX)),
		makeMovRI(PReg(R14), fallbackCanary),
	}

	envSkipInsts := []MachInst{
		makeMovLoad(Size64, PReg(RAX), PReg(R13), 0),
		makeAddRI(R13, slotSizeBytes),
		makeOpRR(MOpTestRR, Size64, PReg(RAX), PReg(RAX)),
		makeJccInst(CCNE, startBBEnvSkip),
	}

	auxvLoopInsts := []MachInst{
		makeMovLoad(Size64, PReg(RAX), PReg(R13), 0),
		makeOpRR(MOpTestRR, Size64, PReg(RAX), PReg(RAX)),
		makeJccInst(CCE, startBBTLSSetup),
		makeCmpRI64(PReg(RAX), linuxATRandom),
		makeJccInst(CCNE, startBBAuxvNext),
		makeMovLoad(Size64, PReg(RCX), PReg(R13), slotSizeBytes),
		makeMovLoad(Size64, PReg(R14), PReg(RCX), 0),
	}

	auxvNextInsts := []MachInst{
		makeAddRI(R13, auxvPairStride),
		makeJmpInst(startBBAuxvLoop),
	}

	return []MachBlock{
		newStubBlock(startBBAuxvScan, ".L_start_auxv_scan", auxvScanInsts),
		newStubBlock(startBBEnvSkip, ".L_start_env_skip", envSkipInsts),
		newStubBlock(startBBAuxvLoop, ".L_start_auxv_loop", auxvLoopInsts),
		newStubBlock(startBBAuxvNext, ".L_start_auxv_next", auxvNextInsts),
	}
}

func buildStartTLSBlocks() []MachBlock {
	tlsSetupInsts := []MachInst{
		makeLeaRip(PReg(RBX), "__tmznr_tls_info"),
		makeMovLoad(Size64, PReg(RCX), PReg(RBX), tlsInfoMemSzOff), // tls_memsz
		makeMovLoad(Size64, PReg(R15), PReg(RBX), tlsInfoAlignOff), // tls_align (>=1, power of 2)
		makeMovRR64(PReg(RDX), PReg(R15)),
		makeSubRI(RDX, 1),
		makeOpRR(MOpAddRR, Size64, PReg(RCX), PReg(RDX)),
		makeOpR(MOpNotR, Size64, PReg(RDX)),
		makeOpRR(MOpAndRR, Size64, PReg(RCX), PReg(RDX)),
		makeMovRR64(PReg(R13), PReg(RCX)), // aligned_tls_memsz
		// Over-allocate by (tls_align - 1) so tls_align > 4096 can be aligned up safely.
		makeLeaMem(PReg(RSI), PReg(RCX), tcbReserveBytes),
		makeOpRR(MOpAddRR, Size64, PReg(RSI), PReg(R15)),
		makeSubRI(RSI, 1),
		makeXorRR(RDI, RDI),
		makeMovRI(PReg(RDX), linuxProtReadWrite),
		makeMovRI(PReg(R10), linuxMapPrivAnon),
		makeMovRI(PReg(RegR8), -1),
		makeXorRR(RegR9, RegR9),
		makeMovRI(PReg(RAX), linuxSysMmap),
		makeSyscallInst(),
		// Linux x86-64 syscalls signal errors in [-4095..-1] (unsigned >= -4095).
		makeCmpRI64(PReg(RAX), linuxMaxErrno),
		makeJccInst(CCAE, startBBTrap),
		// Align mmap base up to tls_align: tls_start = (rax + (tls_align - 1)) & ~(tls_align - 1).
		makeMovRR64(PReg(RDX), PReg(R15)),
		makeSubRI(RDX, 1),
		makeOpRR(MOpAddRR, Size64, PReg(RAX), PReg(RDX)),
		makeOpR(MOpNotR, Size64, PReg(RDX)),
		makeOpRR(MOpAndRR, Size64, PReg(RAX), PReg(RDX)),
		makeMovRR64(PReg(RDI), PReg(RAX)),                        // tls_start
		makeOpRR(MOpAddRR, Size64, PReg(R13), PReg(RAX)),         // r13 = tcb_ptr (tls_align-aligned)
		makeMovLoad(Size64, PReg(RCX), PReg(RBX), slotSizeBytes), // tls_filesz
		makeOpRR(MOpTestRR, Size64, PReg(RCX), PReg(RCX)),
		makeJccInst(CCE, startBBTcbFinish),
		makeMovLoad(Size64, PReg(RSI), PReg(RBX), 0), // tls_image_rel
		makeOpRR(MOpAddRR, Size64, PReg(RSI), PReg(R12)),
		baseMachInst(MOpRepMovsb, Size64),
	}

	tcbFinishInsts := []MachInst{
		makeMovStore(Size64, PReg(R13), PReg(R13), 0),               // fs:[0] = tcb_ptr
		makeMovStore(Size64, PReg(R13), PReg(R14), tcbCanaryOffset), // fs:[0x28] = stack canary
		makeMovRI(PReg(RAX), linuxSysArchPrctl),
		makeMovRI(PReg(RDI), linuxArchSetFS),
		makeMovRR64(PReg(RSI), PReg(R13)),
		makeSyscallInst(),
		makeCmpRI64(PReg(RAX), linuxMaxErrno),
		makeJccInst(CCAE, startBBTrap),
		makeLeaRip(PReg(R13), "__init_array_start"),
		makeLeaRip(PReg(R14), "__init_array_end"),
	}

	return []MachBlock{
		newStubBlock(startBBTLSSetup, ".L_start_tls_setup", tlsSetupInsts),
		newStubBlock(startBBTcbFinish, ".L_start_tcb_finish", tcbFinishInsts),
	}
}

func buildStartMainBlocks(
	mainSym string,
	hasInit bool,
	initSym string,
	retKind ir.EntryReturnKind,
	entryResultSize uint64,
) []MachBlock {
	initArrayInsts := []MachInst{
		makeOpRR(MOpCmpRR, Size64, PReg(R13), PReg(R14)),
		makeJccInst(CCAE, startBBCallMain),
		makeMovLoad(Size64, PReg(RAX), PReg(R13), 0),
		makeCallRegInst(PReg(RAX)),
		makeAddRI(R13, slotSizeBytes),
		makeJmpInst(startBBInitArray),
	}

	callMainInsts := buildCallMainInsts(mainSym, hasInit, initSym, retKind, entryResultSize)

	finiArrayInsts := []MachInst{
		makeOpRR(MOpCmpRR, Size64, PReg(R14), PReg(R13)),
		makeJccInst(CCBE, startBBExit),
		makeSubRI(R14, slotSizeBytes),
		makeMovLoad(Size64, PReg(RAX), PReg(R14), 0),
		makeCallRegInst(PReg(RAX)),
		makeJmpInst(startBBFiniArray),
	}

	exitInsts := []MachInst{
		makeMovRR64(PReg(RDI), PReg(R12)),
		makeMovRI(PReg(RAX), linuxSysExitGroup),
		makeSyscallInst(),
		makeUD2(),
	}

	trapInsts := []MachInst{
		makeMovRI(PReg(RDI), trapExitStatus),
		makeMovRI(PReg(RAX), linuxSysExitGroup),
		makeSyscallInst(),
		makeUD2(),
	}

	return []MachBlock{
		newStubBlock(startBBInitArray, ".L_start_init_array", initArrayInsts),
		newStubBlock(startBBCallMain, ".L_start_call_main", callMainInsts),
		newStubBlock(startBBFiniArray, ".L_start_fini_array", finiArrayInsts),
		newStubBlock(startBBExit, ".L_start_exit", exitInsts),
		newStubBlock(startBBTrap, ".L_start_trap", trapInsts),
	}
}

func buildCallMainInsts(
	mainSym string,
	hasInit bool,
	initSym string,
	retKind ir.EntryReturnKind,
	entryResultSize uint64,
) []MachInst {
	var callMainInsts []MachInst
	if hasInit && initSym != "" {
		callMainInsts = append(callMainInsts, makeCallInst(initSym))
	}

	if retKind == ir.EntryRetResultSRet {
		sretBytes := alignEntrySRetSize(entryResultSize)
		callMainInsts = append(callMainInsts,
			makeSubRI(RSP, sretBytes),
			makeMovRR64(PReg(RDI), PReg(RSP)),
			makeLeaRip(PReg(RSI), initSPSymbolName),
			makeMovLoad(Size64, PReg(RSI), PReg(RSI), 0),
			makeCallInst(mainSym),
			makeMovLoad(Size8, PReg(RAX), PReg(RAX), 0),
			makeAndRI(RAX, 1),
			makeMovRR64(PReg(R12), PReg(RAX)),
			makeAddRI(RSP, sretBytes),
		)
	} else {
		callMainInsts = append(callMainInsts,
			makeLeaRip(PReg(RDI), initSPSymbolName),
			makeMovLoad(Size64, PReg(RDI), PReg(RDI), 0),
			makeCallInst(mainSym),
		)

		switch retKind {
		case ir.EntryRetVoid, ir.EntryRetResultSRet:
			callMainInsts = append(callMainInsts, makeXorRR(R12, R12))
		case ir.EntryRetInt:
			callMainInsts = append(callMainInsts, makeMovRR64(PReg(R12), PReg(RAX)))
		case ir.EntryRetResult:
			callMainInsts = append(callMainInsts,
				makeAndRI(RAX, 1),
				makeMovRR64(PReg(R12), PReg(RAX)),
			)
		}
	}

	callMainInsts = append(callMainInsts,
		makeLeaRip(PReg(R13), "__fini_array_start"),
		makeLeaRip(PReg(R14), "__fini_array_end"),
	)

	return callMainInsts
}

func alignEntrySRetSize(size uint64) int64 {
	const maxSRetSize = 1 << 20

	clamped := min(size, maxSRetSize)
	rounded := ((clamped + stackAlign16 - 1) / stackAlign16) * stackAlign16

	return max(int64(stackAlign16), int64(rounded))
}

func newStubBlock(id int, label string, insts []MachInst) MachBlock {
	return MachBlock{
		ID:     id,
		Label:  label,
		Params: nil,
		Insts:  insts,
		Succs:  nil,
	}
}

func newNakedStubFunc(name string, blocks []MachBlock) *MachFunc {
	return &MachFunc{
		Name:              name,
		Global:            true,
		Naked:             true,
		OmitFramePointer:  false,
		DisableStackClash: false,
		Blocks:            blocks,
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
}

func buildRuntimeStubs(rodata *[]DataBlob, freestanding bool) []*MachFunc {
	*rodata = append(*rodata, DataBlob{
		Symbol: stackChkMsgSymbolName,
		Bytes:  []byte(stackChkMsgText),
		Align:  1,
		Relocs: nil,
	})

	stubs := []*MachFunc{
		buildTrapStub(),
		buildStackChkFailStub(),
	}
	if !freestanding {
		stubs = append(stubs,
			buildGetInitSPStub(),
			buildImageBasePtrStub(),
			buildTLSInfoPtrStub(),
			buildCloneThreadStub(),
		)
	}

	return stubs
}

// buildTrapStub emits `__tmznr_trap(ptr: rdi, len: rsi)` with a full short-write and EINTR retry loop.
func buildTrapStub() *MachFunc {
	const (
		bbEntry = 0
		bbLoop  = 1
		bbExit  = 2
	)

	return newNakedStubFunc(ir.RuntimeTrap, []MachBlock{
		newStubBlock(bbEntry, ".L_trap_entry", []MachInst{
			makeMovRR64(PReg(R12), PReg(RDI)),
			makeMovRR64(PReg(R13), PReg(RSI)),
		}),
		newStubBlock(bbLoop, ".L_trap_loop", []MachInst{
			makeOpRR(MOpTestRR, Size64, PReg(R13), PReg(R13)),
			makeJccInst(CCE, bbExit),
			makeMovRI(PReg(RAX), linuxSysWrite),
			makeMovRI(PReg(RDI), linuxStderrFD),
			makeMovRR64(PReg(RSI), PReg(R12)),
			makeMovRR64(PReg(RDX), PReg(R13)),
			makeSyscallInst(),
			makeCmpRI64(PReg(RAX), linuxEINTR),
			makeJccInst(CCE, bbLoop),
			makeCmpRI64(PReg(RAX), 0),
			makeJccInst(CCLE, bbExit),
			makeOpRR(MOpAddRR, Size64, PReg(R12), PReg(RAX)),
			makeOpRR(MOpSubRR, Size64, PReg(R13), PReg(RAX)),
			makeJmpInst(bbLoop),
		}),
		newStubBlock(bbExit, ".L_trap_exit", []MachInst{
			makeMovRI(PReg(RAX), linuxSysExitGroup),
			makeMovRI(PReg(RDI), trapExitStatus),
			makeSyscallInst(),
			makeUD2(),
		}),
	})
}

// buildStackChkFailStub emits `__stack_chk_fail()` for strong stack canary violations.
func buildStackChkFailStub() *MachFunc {
	return newNakedStubFunc(stackChkFailSymbolName, []MachBlock{
		newStubBlock(0, ".L_stack_chk_fail", []MachInst{
			makeMovRI(PReg(RAX), linuxSysWrite),
			makeMovRI(PReg(RDI), linuxStderrFD),
			makeLeaRip(PReg(RSI), stackChkMsgSymbolName),
			makeMovRI(PReg(RDX), int64(len(stackChkMsgText))),
			makeSyscallInst(),
			makeMovRI(PReg(RAX), linuxSysExitGroup),
			makeMovRI(PReg(RDI), stackChkExitStatus),
			makeSyscallInst(),
			makeUD2(),
		}),
	})
}

// buildGetInitSPStub emits `__tmznr_get_init_sp() -> USize`.
func buildGetInitSPStub() *MachFunc {
	return newNakedStubFunc(getInitSPSymbolName, []MachBlock{
		newStubBlock(0, ".L_get_init_sp", []MachInst{
			makeLeaRip(PReg(RAX), initSPSymbolName),
			makeMovLoad(Size64, PReg(RAX), PReg(RAX), 0),
			baseMachInst(MOpRet, Size64),
		}),
	})
}

// buildImageBasePtrStub emits `__tmznr_image_base_ptr() -> USize` returning the runtime ELF base address.
func buildImageBasePtrStub() *MachFunc {
	return newNakedStubFunc(imageBasePtrSymbolName, []MachBlock{
		newStubBlock(0, ".L_image_base_ptr", []MachInst{
			makeLeaRip(PReg(RAX), "__tmznr_image_base"),
			baseMachInst(MOpRet, Size64),
		}),
	})
}

// buildTLSInfoPtrStub emits `__tmznr_tls_info_ptr() -> USize`.
func buildTLSInfoPtrStub() *MachFunc {
	return newNakedStubFunc(tlsInfoPtrSymbolName, []MachBlock{
		newStubBlock(0, ".L_tls_info_ptr", []MachInst{
			makeLeaRip(PReg(RAX), "__tmznr_tls_info"),
			baseMachInst(MOpRet, Size64),
		}),
	})
}

// buildCloneThreadStub emits a safe Linux x86-64 `clone(2)` thread trampoline:
// __tmznr_clone_thread(flags: rdi, stack_top: rsi, fn_ptr: rdx, arg: rcx, ctid_ptr: r8, tls_ptr: r9) -> i64.
func buildCloneThreadStub() *MachFunc {
	const (
		bbEntry  = 0
		bbChild  = 1
		bbParent = 2
	)

	return newNakedStubFunc(cloneThreadSymbolName, []MachBlock{
		newStubBlock(bbEntry, ".L_clone_entry", []MachInst{
			makeAndRI(RSI, -stackAlign16),
			makeSubRI(RSI, stackAlign16),
			makeMovStore(Size64, PReg(RSI), PReg(RDX), 0),
			makeMovStore(Size64, PReg(RSI), PReg(RCX), slotSizeBytes),
			makeMovRR64(PReg(RDX), PReg(RegR8)),
			makeMovRR64(PReg(R10), PReg(RegR8)),
			makeMovRR64(PReg(RegR8), PReg(RegR9)),
			makeMovRI(PReg(RAX), linuxSysClone),
			makeSyscallInst(),
			makeOpRR(MOpTestRR, Size64, PReg(RAX), PReg(RAX)),
			makeJccInst(CCNE, bbParent),
		}),
		newStubBlock(bbChild, ".L_clone_child", []MachInst{
			makeXorRR(RBP, RBP),
			makeMovLoad(Size64, PReg(RAX), PReg(RSP), 0),
			makeMovLoad(Size64, PReg(RDI), PReg(RSP), slotSizeBytes),
			makeAddRI(RSP, stackAlign16),
			makeCallRegInst(PReg(RAX)),
			makeXorRR(RDI, RDI),
			makeMovRI(PReg(RAX), linuxSysExit),
			makeSyscallInst(),
			makeUD2(),
		}),
		newStubBlock(bbParent, ".L_clone_parent", []MachInst{
			baseMachInst(MOpRet, Size64),
		}),
	})
}

func makeXorRR(dst, src PhysReg) MachInst {
	inst := baseMachInst(MOpXorRR, Size32)
	inst.Dst = PReg(dst)
	inst.Src = PReg(src)

	return inst
}

func makeAddRI(dst PhysReg, imm int64) MachInst {
	return makeOpRI(MOpAddRI, Size64, PReg(dst), imm)
}

func makeSubRI(dst PhysReg, imm int64) MachInst {
	return makeOpRI(MOpSubRI, Size64, PReg(dst), imm)
}

func makeCmpRI64(dst Reg, imm int64) MachInst {
	return makeOpRI(MOpCmpRI, Size64, dst, imm)
}

func makeShiftRI(op MachOp, size OpSize, dst Reg, imm int64) MachInst {
	return makeOpRI(op, size, dst, imm)
}

func makeJmpInst(targetBlock int) MachInst {
	return makeJmp(targetBlock)
}

func makeJccInst(cc CondCode, targetBlock int) MachInst {
	return makeJcc(cc, targetBlock)
}

func makeCallInst(sym string) MachInst {
	return makeCallSymWithABI(sym, nil, nil)
}

func makeCallRegInst(src Reg) MachInst {
	return makeCallRegWithABI(src, nil, nil)
}

func makeSyscallInst() MachInst {
	return baseMachInst(MOpSyscall, Size64)
}
