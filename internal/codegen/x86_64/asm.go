package x86_64

import (
	"fmt"
	"strings"
)

// FormatAsm renders mod into Intel-syntax x86-64 assembly text for `--emit=asm`.
func FormatAsm(mod *MachModule) string {
	if mod == nil {
		return ""
	}

	var out strings.Builder

	out.WriteString(".intel_syntax noprefix\n")

	if len(mod.Rodata) > 0 {
		out.WriteString(".section .rodata\n")

		for _, blob := range mod.Rodata {
			fmt.Fprintf(&out, "%s:\n    .ascii %q\n", blob.Symbol, string(blob.Bytes))
		}

		out.WriteByte('\n')
	}

	out.WriteString(".section .text\n")

	for _, machFunc := range mod.Funcs {
		if machFunc.Global {
			fmt.Fprintf(&out, ".globl %s\n", machFunc.Name)
		}

		fmt.Fprintf(&out, "%s:\n", machFunc.Name)

		for blockIdx := range machFunc.Blocks {
			block := &machFunc.Blocks[blockIdx]
			fmt.Fprintf(&out, "%s:\n", block.Label)

			for instIdx := range block.Insts {
				fmt.Fprintf(&out, "    %s\n", formatMachInst(machFunc, &block.Insts[instIdx]))
			}
		}

		out.WriteByte('\n')
	}

	return out.String()
}

func formatMachInst(machFunc *MachFunc, inst *MachInst) string {
	if text, ok := formatDataMoveAsm(inst); ok {
		return text
	}

	if text, ok := formatAluAsm(inst); ok {
		return text
	}

	return formatControlAsm(machFunc, inst)
}

func formatDataMoveAsm(inst *MachInst) (string, bool) {
	handlers := map[MachOp]func(*MachInst) string{
		MOpMovRR:        formatMovRRAsm,
		MOpMovRI:        formatMovRIAsm,
		MOpMovLoad:      formatLoadAsm,
		MOpMovStore:     formatStoreAsm,
		MOpLeaRip:       formatLeaRipAsm,
		MOpLeaMem:       formatLeaMemAsm,
		MOpLeaStackSlot: formatLeaStackSlotAsm,
		MOpMovZX:        formatMovZXAsm,
		MOpMovSX:        formatMovSXAsm,
		MOpMovGPRToXMM:  formatMovGPRToXMMAsm,
		MOpMovXMMToGPR:  formatMovXMMToGPRAsm,
	}

	if handler, ok := handlers[inst.Op]; ok {
		return handler(inst), true
	}

	return "", false
}

func formatMovRRAsm(inst *MachInst) string {
	return fmt.Sprintf("mov %s, %s", regForSize(inst.Dst, inst.Size), regForSize(inst.Src, inst.Size))
}

func formatMovRIAsm(inst *MachInst) string {
	return fmt.Sprintf("mov %s, %d", regForSize(inst.Dst, inst.Size), inst.Imm)
}

func formatStoreAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"mov %s %s, %s",
		memSizeKeyword(inst.Size), formatMem(inst.Dst, inst.Disp), regForSize(inst.Src, inst.Size),
	)
}

func formatLeaRipAsm(inst *MachInst) string {
	return fmt.Sprintf("lea %s, [rip + %s]", regForSize(inst.Dst, Size64), inst.Sym)
}

func formatLeaMemAsm(inst *MachInst) string {
	return fmt.Sprintf("lea %s, %s", regForSize(inst.Dst, Size64), formatMem(inst.Src, inst.Disp))
}

func formatLeaStackSlotAsm(inst *MachInst) string {
	return fmt.Sprintf("lea %s, [slot %d]", regForSize(inst.Dst, Size64), inst.Disp)
}

func formatMovGPRToXMMAsm(inst *MachInst) string {
	if inst.Size == Size32 {
		return fmt.Sprintf("movd xmm%d, %s", inst.Imm, regForSize(inst.Src, Size32))
	}

	return fmt.Sprintf("movq xmm%d, %s", inst.Imm, regForSize(inst.Src, Size64))
}

func formatMovXMMToGPRAsm(inst *MachInst) string {
	if inst.Size == Size32 {
		return fmt.Sprintf("movd %s, xmm%d", regForSize(inst.Dst, Size32), inst.Imm)
	}

	return fmt.Sprintf("movq %s, xmm%d", regForSize(inst.Dst, Size64), inst.Imm)
}

func formatAluAsm(inst *MachInst) (string, bool) {
	rrMnemonics := map[MachOp]string{
		MOpAddRR:  "add",
		MOpSubRR:  "sub",
		MOpIMulRR: "imul",
		MOpAndRR:  "and",
		MOpOrRR:   "or",
		MOpXorRR:  "xor",
		MOpCmpRR:  "cmp",
		MOpTestRR: "test",
	}

	if mnem, ok := rrMnemonics[inst.Op]; ok {
		return fmt.Sprintf("%s %s, %s", mnem, regForSize(inst.Dst, inst.Size), regForSize(inst.Src, inst.Size)), true
	}

	riMnemonics := map[MachOp]string{
		MOpAddRI: "add",
		MOpSubRI: "sub",
		MOpCmpRI: "cmp",
	}

	if mnem, ok := riMnemonics[inst.Op]; ok {
		return fmt.Sprintf("%s %s, %d", mnem, regForSize(inst.Dst, inst.Size), inst.Imm), true
	}

	return formatSpecialAluAsm(inst)
}

func formatSpecialAluAsm(inst *MachInst) (string, bool) {
	unarySrcMnemonics := map[MachOp]string{
		MOpMulR:   "mul",
		MOpIMul1R: "imul",
		MOpIDivR:  "idiv",
		MOpDivR:   "div",
	}

	if mnem, ok := unarySrcMnemonics[inst.Op]; ok {
		return mnem + " " + regForSize(inst.Src, inst.Size), true
	}

	shiftMnemonics := map[MachOp]string{
		MOpShlCL: "shl",
		MOpShrCL: "shr",
		MOpSarCL: "sar",
	}

	if mnem, ok := shiftMnemonics[inst.Op]; ok {
		return fmt.Sprintf("%s %s, cl", mnem, regForSize(inst.Dst, inst.Size)), true
	}

	handlers := map[MachOp]func(*MachInst) string{
		MOpNotR:       formatNotAsm,
		MOpCwdCdqCqo:  formatCwdCdqCqoAsm,
		MOpFloatBin:   formatFloatBinAsm,
		MOpFloatCmp:   formatFloatCmpAsm,
		MOpFloatSetCC: formatFloatSetCCAsm,
		MOpSetCC:      formatSetCCAsm,
	}

	if handler, ok := handlers[inst.Op]; ok {
		return handler(inst), true
	}

	return "", false
}

func formatNotAsm(inst *MachInst) string {
	return "not " + regForSize(inst.Dst, inst.Size)
}

func formatCwdCdqCqoAsm(inst *MachInst) string {
	switch inst.Size {
	case Size16:
		return "cwd"
	case Size32:
		return "cdq"
	case Size8, Size64:
		return "cqo"
	default:
		return "cqo"
	}
}

func formatFloatBinAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"; float_bin.%d op=%d %s, %s",
		inst.Size, inst.Imm, regForSize(inst.Dst, Size64), regForSize(inst.Src, Size64),
	)
}

func formatFloatCmpAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"; float_cmp.%d %s, %s",
		inst.Size, regForSize(inst.Dst, Size64), regForSize(inst.Src, Size64),
	)
}

func formatFloatSetCCAsm(inst *MachInst) string {
	return fmt.Sprintf("; float_setcc pred=%d %s", inst.Imm, regForSize(inst.Dst, Size8))
}

func formatSetCCAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"set%s %s; movzx %s, %s",
		inst.CC.Mnemonic(), regForSize(inst.Dst, Size8), regForSize(inst.Dst, Size32), regForSize(inst.Dst, Size8),
	)
}

func formatControlAsm(machFunc *MachFunc, inst *MachInst) string {
	zeroOp := map[MachOp]string{
		MOpSyscall:      "syscall",
		MOpRepMovsb:     "rep movsb",
		MOpRepStosb:     "rep stosb",
		MOpRet:          "ret",
		MOpUD2:          "ud2",
		MOpParallelCopy: "; parallel_copy",
	}

	if text, ok := zeroOp[inst.Op]; ok {
		return text
	}

	handlers := map[MachOp]func(*MachFunc, *MachInst) string{
		MOpPush:    func(_ *MachFunc, ins *MachInst) string { return "push " + regForSize(ins.Src, Size64) },
		MOpPop:     func(_ *MachFunc, ins *MachInst) string { return "pop " + regForSize(ins.Dst, Size64) },
		MOpCallSym: func(_ *MachFunc, ins *MachInst) string { return "call " + ins.Sym },
		MOpCallReg: func(_ *MachFunc, ins *MachInst) string { return "call " + regForSize(ins.Src, Size64) },
		MOpJmp:     func(fn *MachFunc, ins *MachInst) string { return "jmp " + fn.Blocks[ins.TargetBlock].Label },
		MOpJcc: func(fn *MachFunc, ins *MachInst) string {
			return fmt.Sprintf("j%s %s", ins.CC.Mnemonic(), fn.Blocks[ins.TargetBlock].Label)
		},
	}

	if handler, ok := handlers[inst.Op]; ok {
		return handler(machFunc, inst)
	}

	return "; unexpected"
}

func formatMovZXAsm(inst *MachInst) string {
	if inst.Size == Size32 {
		return fmt.Sprintf("mov %s, %s", regForSize(inst.Dst, Size32), regForSize(inst.Src, Size32))
	}

	return fmt.Sprintf("movzx %s, %s", regForSize(inst.Dst, Size32), regForSize(inst.Src, inst.Size))
}

func formatMovSXAsm(inst *MachInst) string {
	if inst.Size == Size32 {
		return fmt.Sprintf("movsxd %s, %s", regForSize(inst.Dst, Size64), regForSize(inst.Src, Size32))
	}

	return fmt.Sprintf("movsx %s, %s", regForSize(inst.Dst, Size64), regForSize(inst.Src, inst.Size))
}

func formatLoadAsm(inst *MachInst) string {
	switch inst.Size {
	case Size8:
		return fmt.Sprintf("movzx %s, BYTE PTR %s", regForSize(inst.Dst, Size32), formatMem(inst.Src, inst.Disp))
	case Size16:
		return fmt.Sprintf("movzx %s, WORD PTR %s", regForSize(inst.Dst, Size32), formatMem(inst.Src, inst.Disp))
	case Size32:
		return fmt.Sprintf("mov %s, DWORD PTR %s", regForSize(inst.Dst, Size32), formatMem(inst.Src, inst.Disp))
	case Size64:
		return fmt.Sprintf("mov %s, QWORD PTR %s", regForSize(inst.Dst, Size64), formatMem(inst.Src, inst.Disp))
	default:
		return fmt.Sprintf("mov %s, %s", regForSize(inst.Dst, Size64), formatMem(inst.Src, inst.Disp))
	}
}

func memSizeKeyword(size OpSize) string {
	switch size {
	case Size8:
		return "BYTE PTR"
	case Size16:
		return "WORD PTR"
	case Size32:
		return "DWORD PTR"
	case Size64:
		return "QWORD PTR"
	default:
		return "QWORD PTR"
	}
}

func formatMem(base Reg, disp int32) string {
	baseName := regForSize(base, Size64)
	if disp == 0 {
		return "[" + baseName + "]"
	}

	if disp > 0 {
		return fmt.Sprintf("[%s + %d]", baseName, disp)
	}

	return fmt.Sprintf("[%s - %d]", baseName, -disp)
}

func regForSize(reg Reg, size OpSize) string {
	if !reg.IsPhys {
		return reg.String()
	}

	switch size {
	case Size8:
		return reg.Phys.Name8()
	case Size16:
		return reg.Phys.Name16()
	case Size32:
		return reg.Phys.Name32()
	case Size64:
		return reg.Phys.Name64()
	default:
		return reg.Phys.Name64()
	}
}
