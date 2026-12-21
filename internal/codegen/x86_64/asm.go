package x86_64

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

const (
	gasASCIIPrintableMin = 0x20
	gasASCIIPrintableMax = 0x7E
	gasQuadRelocWidth    = 8
	gasBytesPerLine      = 16
)

// FormatAsm renders mod into GAS-compatible Intel-syntax x86-64 assembly text for `--emit=asm`.
func FormatAsm(mod *MachModule) string {
	if mod == nil {
		return ""
	}

	var out strings.Builder

	out.WriteString(".intel_syntax noprefix\n")

	formatRodataSection(&out, mod.Rodata)
	formatBssSections(&out, mod.Bss)
	formatTextSection(&out, mod)

	return out.String()
}

func formatRodataSection(out *strings.Builder, rodata []DataBlob) {
	if len(rodata) == 0 {
		return
	}

	out.WriteString(".section .rodata\n")

	for _, blob := range rodata {
		if blob.Align > 1 {
			fmt.Fprintf(out, ".balign %d\n", blob.Align)
		}

		fmt.Fprintf(out, "%s:\n", blob.Symbol)
		writeGasDataBlob(out, blob.Bytes, blob.Relocs)
	}

	out.WriteByte('\n')
}

func formatBssSections(out *strings.Builder, bss []BssBlob) {
	if len(bss) == 0 {
		return
	}

	var (
		regular []BssBlob
		tls     []BssBlob
	)

	for _, blob := range bss {
		if blob.IsThreadLocal {
			tls = append(tls, blob)
		} else {
			regular = append(regular, blob)
		}
	}

	if len(regular) > 0 {
		out.WriteString(".section .bss\n")
		writeBssBlobs(out, regular)
		out.WriteByte('\n')
	}

	if len(tls) > 0 {
		out.WriteString(".section .tbss,\"awT\",@nobits\n")
		writeBssBlobs(out, tls)
		out.WriteByte('\n')
	}
}

func writeBssBlobs(out *strings.Builder, blobs []BssBlob) {
	for _, blob := range blobs {
		if blob.Global {
			fmt.Fprintf(out, ".globl %s\n", blob.Symbol)
		}

		if blob.Align > 1 {
			fmt.Fprintf(out, ".balign %d\n", blob.Align)
		}

		fmt.Fprintf(out, "%s:\n    .zero %d\n", blob.Symbol, blob.Size)
	}
}

func writeGasDataBlob(out *strings.Builder, data []byte, relocs []DataReloc) {
	if len(data) == 0 {
		return
	}

	if len(relocs) == 0 {
		writeGasBytes(out, data)

		return
	}

	sorted := append([]DataReloc(nil), relocs...)
	slices.SortFunc(sorted, func(left, right DataReloc) int {
		return cmp.Compare(left.Offset, right.Offset)
	})

	cursor := uint64(0)
	total := uint64(len(data))

	for _, rel := range sorted {
		if rel.Offset < cursor || rel.Offset+gasQuadRelocWidth > total {
			continue
		}

		if rel.Offset > cursor {
			writeGasBytes(out, data[cursor:rel.Offset])
		}

		writeGasQuadReloc(out, rel)
		cursor = rel.Offset + gasQuadRelocWidth
	}

	if cursor < total {
		writeGasBytes(out, data[cursor:])
	}
}

func writeGasQuadReloc(out *strings.Builder, rel DataReloc) {
	switch {
	case rel.Addend == 0:
		fmt.Fprintf(out, "    .quad %s\n", rel.Symbol)
	case rel.Addend > 0:
		fmt.Fprintf(out, "    .quad %s + %d\n", rel.Symbol, rel.Addend)
	default:
		fmt.Fprintf(out, "    .quad %s - %d\n", rel.Symbol, -rel.Addend)
	}
}

// writeGasBytes emits GAS-compatible `.ascii` for printable ASCII text and `.byte` for binary bytes.
func writeGasBytes(out *strings.Builder, data []byte) {
	if len(data) == 0 {
		return
	}

	if isGasPrintableASCII(data) {
		writeGasASCII(out, data)

		return
	}

	writeGasHexBytes(out, data)
}

func writeGasASCII(out *strings.Builder, data []byte) {
	out.WriteString("    .ascii \"")

	for _, octet := range data {
		switch octet {
		case '\\':
			out.WriteString("\\\\")
		case '"':
			out.WriteString("\\\"")
		case '\n':
			out.WriteString("\\n")
		case '\r':
			out.WriteString("\\r")
		case '\t':
			out.WriteString("\\t")
		default:
			out.WriteByte(octet)
		}
	}

	out.WriteString("\"\n")
}

func writeGasHexBytes(out *strings.Builder, data []byte) {
	for start := 0; start < len(data); start += gasBytesPerLine {
		end := min(start+gasBytesPerLine, len(data))

		out.WriteString("    .byte ")

		for idx := start; idx < end; idx++ {
			if idx > start {
				out.WriteString(", ")
			}

			fmt.Fprintf(out, "0x%02x", data[idx])
		}

		out.WriteByte('\n')
	}
}

func isGasPrintableASCII(data []byte) bool {
	for _, b := range data {
		if b >= gasASCIIPrintableMin && b <= gasASCIIPrintableMax {
			continue
		}

		if b == '\n' || b == '\r' || b == '\t' {
			continue
		}

		return false
	}

	return true
}

func formatTextSection(out *strings.Builder, mod *MachModule) {
	out.WriteString(".section .text\n")

	for _, machFunc := range mod.Funcs {
		if machFunc.Global {
			fmt.Fprintf(out, ".globl %s\n", machFunc.Name)
		}

		fmt.Fprintf(out, "%s:\n", machFunc.Name)

		switchTargets := collectSwitchTargets(machFunc, len(machFunc.Blocks), mod.EmitCET)

		for blockIdx := range machFunc.Blocks {
			block := &machFunc.Blocks[blockIdx]
			fmt.Fprintf(out, "%s:\n", block.Label)

			if mod.EmitCET && (blockIdx == 0 || switchTargets[blockIdx]) {
				out.WriteString("    endbr64\n")
			}

			for instIdx := range block.Insts {
				fmt.Fprintf(out, "    %s\n", formatMachInst(machFunc, &block.Insts[instIdx]))
			}
		}

		out.WriteByte('\n')
	}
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
	handlers := [...]func(*MachInst) string{
		MOpMovRR:         formatMovRRAsm,
		MOpMovRI:         formatMovRIAsm,
		MOpMovLoad:       formatLoadAsm,
		MOpMovStore:      formatStoreAsm,
		MOpLeaRip:        formatLeaRipAsm,
		MOpLeaMem:        formatLeaMemAsm,
		MOpLeaStackSlot:  formatLeaStackSlotAsm,
		MOpMovZX:         formatMovZXAsm,
		MOpMovSX:         formatMovSXAsm,
		MOpMovGPRToXMM:   formatMovGPRToXMMAsm,
		MOpMovXMMToGPR:   formatMovXMMToGPRAsm,
		MOpMovXMMFromGPR: formatMovXMMFromGPRAsm,
		MOpMovGPRFromXMM: formatMovGPRFromXMMAsm,
		MOpMovXMMRR:      formatMovXMMRRAsm,
		MOpMovXMMLoad:    formatMovXMMLoadAsm,
		MOpMovXMMStore:   formatMovXMMStoreAsm,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](inst), true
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
		memSizeKeyword(inst.Size),
		formatMemSIB(inst.Dst, inst.Index, inst.Scale, inst.Disp),
		regForSize(inst.Src, inst.Size),
	)
}

func formatLeaRipAsm(inst *MachInst) string {
	return fmt.Sprintf("lea %s, [rip + %s]", regForSize(inst.Dst, Size64), inst.Sym)
}

func formatLeaMemAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"lea %s, %s",
		regForSize(inst.Dst, Size64), formatMemSIB(inst.Src, inst.Index, inst.Scale, inst.Disp),
	)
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

func formatMovXMMFromGPRAsm(inst *MachInst) string {
	if inst.Size == Size32 {
		return fmt.Sprintf("movd %s, %s", inst.Dst.String(), regForSize(inst.Src, Size32))
	}

	return fmt.Sprintf("movq %s, %s", inst.Dst.String(), regForSize(inst.Src, Size64))
}

func formatMovGPRFromXMMAsm(inst *MachInst) string {
	if inst.Size == Size32 {
		return fmt.Sprintf("movd %s, %s", regForSize(inst.Dst, Size32), inst.Src.String())
	}

	return fmt.Sprintf("movq %s, %s", regForSize(inst.Dst, Size64), inst.Src.String())
}

func formatMovXMMRRAsm(inst *MachInst) string {
	return fmt.Sprintf("movdqa %s, %s", inst.Dst.String(), inst.Src.String())
}

func sseMemMnemonic(size OpSize) string {
	switch size {
	case Size32:
		return "movss"
	case Size64:
		return "movsd"
	case Size8, Size16, Size128:
		return "movdqu"
	default:
		return "movdqu"
	}
}

func formatMovXMMLoadAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"%s %s, %s",
		sseMemMnemonic(inst.Size), inst.Dst.String(), formatMemSIB(inst.Src, inst.Index, inst.Scale, inst.Disp),
	)
}

func formatMovXMMStoreAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"%s %s, %s",
		sseMemMnemonic(inst.Size), formatMemSIB(inst.Dst, inst.Index, inst.Scale, inst.Disp), inst.Src.String(),
	)
}

func formatAluAsm(inst *MachInst) (string, bool) {
	rrMnemonics := [...]string{
		MOpAddRR:  "add",
		MOpSubRR:  "sub",
		MOpIMulRR: "imul",
		MOpAndRR:  "and",
		MOpOrRR:   "or",
		MOpXorRR:  "xor",
		MOpCmpRR:  "cmp",
		MOpTestRR: "test",
		MOpLZCnt:  "lzcnt",
		MOpTZCnt:  "tzcnt",
		MOpPopCnt: "popcnt",
	}

	if int(inst.Op) < len(rrMnemonics) && rrMnemonics[inst.Op] != "" {
		return fmt.Sprintf(
			"%s %s, %s",
			rrMnemonics[inst.Op], regForSize(inst.Dst, inst.Size), regForSize(inst.Src, inst.Size),
		), true
	}

	riMnemonics := [...]string{
		MOpAddRI: "add",
		MOpSubRI: "sub",
		MOpAndRI: "and",
		MOpOrRI:  "or",
		MOpXorRI: "xor",
		MOpCmpRI: "cmp",
		MOpShlRI: "shl",
		MOpShrRI: "shr",
		MOpSarRI: "sar",
	}

	if int(inst.Op) < len(riMnemonics) && riMnemonics[inst.Op] != "" {
		return fmt.Sprintf("%s %s, %d", riMnemonics[inst.Op], regForSize(inst.Dst, inst.Size), inst.Imm), true
	}

	return formatSpecialAluAsm(inst)
}

func formatSpecialAluAsm(inst *MachInst) (string, bool) {
	unarySrcMnemonics := [...]string{
		MOpMulR:   "mul",
		MOpIMul1R: "imul",
		MOpIDivR:  "idiv",
		MOpDivR:   "div",
	}

	if int(inst.Op) < len(unarySrcMnemonics) && unarySrcMnemonics[inst.Op] != "" {
		return unarySrcMnemonics[inst.Op] + " " + regForSize(inst.Src, inst.Size), true
	}

	shiftMnemonics := [...]string{
		MOpShlCL: "shl",
		MOpShrCL: "shr",
		MOpSarCL: "sar",
	}

	if int(inst.Op) < len(shiftMnemonics) && shiftMnemonics[inst.Op] != "" {
		return fmt.Sprintf("%s %s, cl", shiftMnemonics[inst.Op], regForSize(inst.Dst, inst.Size)), true
	}

	handlers := [...]func(*MachInst) string{
		MOpNotR:         formatNotAsm,
		MOpBSwap:        formatBSwapAsm,
		MOpCwdCdqCqo:    formatCwdCdqCqoAsm,
		MOpFloatBin:     formatFloatBinAsm,
		MOpSSEBin:       formatSSEBinAsm,
		MOpFloatCmp:     formatFloatCmpAsm,
		MOpSSECmp:       formatSSECmpAsm,
		MOpSqrtF:        formatSqrtFAsm,
		MOpFloatSetCC:   formatFloatSetCCAsm,
		MOpFloatConv:    formatFloatConvAsm,
		MOpVSplatI32:    formatVSplatI32Asm,
		MOpVSplatF64:    formatVSplatF64Asm,
		MOpVExtractLane: formatVExtractLaneAsm,
		MOpSetCC:        formatSetCCAsm,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](inst), true
	}

	return "", false
}

func formatNotAsm(inst *MachInst) string {
	return "not " + regForSize(inst.Dst, inst.Size)
}

func formatBSwapAsm(inst *MachInst) string {
	if inst.Size == Size16 {
		return fmt.Sprintf("rol %s, 8", regForSize(inst.Dst, Size16))
	}

	return "bswap " + regForSize(inst.Dst, inst.Size)
}

func formatCwdCdqCqoAsm(inst *MachInst) string {
	switch inst.Size {
	case Size16:
		return "cwd"
	case Size32:
		return "cdq"
	case Size8, Size64, Size128:
		return "cqo"
	default:
		return "cqo"
	}
}

func formatSSEBinAsm(inst *MachInst) string {
	mnemonics := [...]string{
		sseBinAddF32:  "addss",
		sseBinSubF32:  "subss",
		sseBinMulF32:  "mulss",
		sseBinDivF32:  "divss",
		sseBinAddF64:  "addsd",
		sseBinSubF64:  "subsd",
		sseBinMulF64:  "mulsd",
		sseBinDivF64:  "divsd",
		sseBinVAddI32: "paddd",
		sseBinVSubI32: "psubd",
		sseBinVAddF64: "addpd",
		sseBinVMulF64: "mulpd",
		sseBinPXor:    "pxor",
	}

	if inst.Imm >= 0 && int(inst.Imm) < len(mnemonics) && mnemonics[inst.Imm] != "" {
		return fmt.Sprintf("%s %s, %s", mnemonics[inst.Imm], inst.Dst.String(), inst.Src.String())
	}

	return fmt.Sprintf("# sse_bin op=%d %s, %s", inst.Imm, inst.Dst.String(), inst.Src.String())
}

func formatSSECmpAsm(inst *MachInst) string {
	mnemonic := "ucomiss"
	if inst.Size == Size64 {
		mnemonic = "ucomisd"
	}

	return fmt.Sprintf("%s %s, %s", mnemonic, inst.Dst.String(), inst.Src.String())
}

func formatSqrtFAsm(inst *MachInst) string {
	mnemonic := "sqrtss"
	if inst.Size == Size64 {
		mnemonic = "sqrtsd"
	}

	return fmt.Sprintf("%s %s, %s", mnemonic, inst.Dst.String(), inst.Src.String())
}

func formatVSplatI32Asm(inst *MachInst) string {
	return fmt.Sprintf("# vsplat_i32 %s, %s", inst.Dst.String(), regForSize(inst.Src, Size32))
}

func formatVSplatF64Asm(inst *MachInst) string {
	return fmt.Sprintf("# vsplat_f64 %s, %s", inst.Dst.String(), inst.Src.String())
}

func formatVExtractLaneAsm(inst *MachInst) string {
	return fmt.Sprintf("# vextract_lane %s, %s[%d]", regForSize(inst.Dst, inst.Size), inst.Src.String(), inst.Imm)
}

func formatFloatBinAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"# float_bin.%d op=%d %s, %s",
		inst.Size, inst.Imm, regForSize(inst.Dst, Size64), regForSize(inst.Src, Size64),
	)
}

func formatFloatCmpAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"# float_cmp.%d %s, %s",
		inst.Size, regForSize(inst.Dst, Size64), regForSize(inst.Src, Size64),
	)
}

func formatFloatSetCCAsm(inst *MachInst) string {
	return fmt.Sprintf("# float_setcc pred=%d %s", inst.Imm, regForSize(inst.Dst, Size8))
}

func formatFloatConvAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"# float_conv kind=%d %s, %s",
		inst.Imm, regForSize(inst.Dst, Size64), regForSize(inst.Src, Size64),
	)
}

func formatSetCCAsm(inst *MachInst) string {
	return fmt.Sprintf(
		"set%s %s; movzx %s, %s",
		inst.CC.Mnemonic(), regForSize(inst.Dst, Size8), regForSize(inst.Dst, Size32), regForSize(inst.Dst, Size8),
	)
}

func formatControlAsm(machFunc *MachFunc, inst *MachInst) string {
	zeroOp := [...]string{
		MOpSyscall:      "syscall",
		MOpEndbr64:      "endbr64",
		MOpMFence:       "mfence",
		MOpRepMovsb:     "rep movsb",
		MOpRepStosb:     "rep stosb",
		MOpRet:          "ret",
		MOpUD2:          "ud2",
		MOpParallelCopy: "# parallel_copy",
	}

	if int(inst.Op) < len(zeroOp) && zeroOp[inst.Op] != "" {
		return zeroOp[inst.Op]
	}

	if text, ok := formatAtomicSecurityAsm(inst); ok {
		return text
	}

	handlers := [...]func(*MachFunc, *MachInst) string{
		MOpPush:        formatPushAsm,
		MOpPop:         formatPopAsm,
		MOpCallSym:     formatCallSymAsm,
		MOpTailCallSym: formatTailCallSymAsm,
		MOpCallReg:     formatCallRegAsm,
		MOpStackProbe:  formatStackProbeAsm,
		MOpSwitchTable: formatSwitchTableAsm,
		MOpJmp:         formatJmpAsm,
		MOpJcc:         formatJccAsm,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](machFunc, inst)
	}

	return "# unexpected"
}

func formatPushAsm(_ *MachFunc, ins *MachInst) string { return "push " + regForSize(ins.Src, Size64) }
func formatPopAsm(_ *MachFunc, ins *MachInst) string  { return "pop " + regForSize(ins.Dst, Size64) }
func formatCallSymAsm(_ *MachFunc, ins *MachInst) string {
	return "call " + ins.Sym
}
func formatTailCallSymAsm(_ *MachFunc, ins *MachInst) string { return "jmp " + ins.Sym }
func formatCallRegAsm(_ *MachFunc, ins *MachInst) string {
	return "call " + regForSize(ins.Src, Size64)
}
func formatStackProbeAsm(_ *MachFunc, ins *MachInst) string {
	return fmt.Sprintf("# stack_probe %d", ins.Imm)
}
func formatSwitchTableAsm(_ *MachFunc, ins *MachInst) string {
	return fmt.Sprintf("# switch_table #%d [%s]", ins.Imm, ins.Src.String())
}
func formatJmpAsm(fn *MachFunc, ins *MachInst) string { return "jmp " + fn.Blocks[ins.TargetBlock].Label }
func formatJccAsm(fn *MachFunc, ins *MachInst) string {
	return fmt.Sprintf("j%s %s", ins.CC.Mnemonic(), fn.Blocks[ins.TargetBlock].Label)
}

func formatAtomicSecurityAsm(inst *MachInst) (string, bool) {
	handlers := [...]func(*MachInst) string{
		MOpTLSAddr:       formatTLSAddrAsm,
		MOpCanarySet:     formatCanarySetAsm,
		MOpCanaryCheck:   formatCanaryCheckAsm,
		MOpAtomicXchg:    formatAtomicXchgAsm,
		MOpAtomicXAdd:    formatAtomicXAddAsm,
		MOpAtomicCmpXchg: formatAtomicCmpXchgAsm,
		MOpAtomicRmwBit:  formatAtomicRmwBitAsm,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](inst), true
	}

	return "", false
}

func formatTLSAddrAsm(ins *MachInst) string {
	dst := regForSize(ins.Dst, Size64)

	return fmt.Sprintf("mov %s, fs:[0]; lea %s, [%s + %s@tpoff]", dst, dst, dst, ins.Sym)
}

func formatCanarySetAsm(ins *MachInst) string {
	base := PReg(RBP)
	if ins.Dst.IsValid() && ins.Dst.IsPhys {
		base = ins.Dst
	}

	return "# stack_canary_set " + formatMem(base, ins.Disp)
}

func formatCanaryCheckAsm(ins *MachInst) string {
	base := PReg(RBP)
	if ins.Src.IsValid() && ins.Src.IsPhys {
		base = ins.Src
	}

	return fmt.Sprintf("# stack_canary_check %s -> %s", formatMem(base, ins.Disp), ins.Sym)
}

func formatAtomicXchgAsm(ins *MachInst) string {
	return fmt.Sprintf("xchg [%s], %s", regForSize(ins.Src, Size64), regForSize(ins.Dst, ins.Size))
}

func formatAtomicXAddAsm(ins *MachInst) string {
	return fmt.Sprintf("lock xadd [%s], %s", regForSize(ins.Src, Size64), regForSize(ins.Dst, ins.Size))
}

func formatAtomicCmpXchgAsm(ins *MachInst) string {
	return fmt.Sprintf("lock cmpxchg [%s], %s", regForSize(ins.Dst, Size64), regForSize(ins.Src, ins.Size))
}

func formatAtomicRmwBitAsm(ins *MachInst) string {
	return fmt.Sprintf(
		"# atomic_rmw_bit.%d [%s], %s",
		ins.Imm,
		regForSize(ins.Dst, Size64),
		regForSize(ins.Src, ins.Size),
	)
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
	mem := formatMemSIB(inst.Src, inst.Index, inst.Scale, inst.Disp)

	switch inst.Size {
	case Size8:
		return fmt.Sprintf("movzx %s, BYTE PTR %s", regForSize(inst.Dst, Size32), mem)
	case Size16:
		return fmt.Sprintf("movzx %s, WORD PTR %s", regForSize(inst.Dst, Size32), mem)
	case Size32:
		return fmt.Sprintf("mov %s, DWORD PTR %s", regForSize(inst.Dst, Size32), mem)
	case Size64, Size128:
		return fmt.Sprintf("mov %s, QWORD PTR %s", regForSize(inst.Dst, Size64), mem)
	default:
		return fmt.Sprintf("mov %s, %s", regForSize(inst.Dst, Size64), mem)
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
	case Size128:
		return "XMMWORD PTR"
	default:
		return "QWORD PTR"
	}
}

func formatMem(base Reg, disp int32) string {
	return formatMemSIB(base, NoReg(), 0, disp)
}

func formatMemSIB(base, index Reg, scale uint8, disp int32) string {
	var out strings.Builder

	out.WriteByte('[')
	out.WriteString(regForSize(base, Size64))

	if scale != 0 && index.IsValid() {
		out.WriteString(" + ")
		out.WriteString(regForSize(index, Size64))

		if scale > 1 {
			fmt.Fprintf(&out, "*%d", scale)
		}
	}

	switch {
	case disp > 0:
		fmt.Fprintf(&out, " + %d", disp)
	case disp < 0:
		fmt.Fprintf(&out, " - %d", -int64(disp))
	}

	out.WriteByte(']')

	return out.String()
}

func regForSize(reg Reg, size OpSize) string {
	if !reg.IsPhys {
		return reg.String()
	}

	if reg.Phys.IsXMM() {
		return reg.Phys.NameXMM()
	}

	switch size {
	case Size8:
		return reg.Phys.Name8()
	case Size16:
		return reg.Phys.Name16()
	case Size32:
		return reg.Phys.Name32()
	case Size64, Size128:
		return reg.Phys.Name64()
	default:
		return reg.Phys.Name64()
	}
}
