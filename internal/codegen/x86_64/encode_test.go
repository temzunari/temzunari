package x86_64_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	encodeTestPerm = 0o600
	probeMsgSym    = ".Lmsg"
)

func buildDiffProbeFunc() *x86_64.MachFunc {
	return &x86_64.MachFunc{
		Name:             "diff_probe",
		Global:           true,
		Naked:            false,
		OmitFramePointer:  false,
		DisableStackClash: false,
		Blocks: []x86_64.MachBlock{
			{
				ID:     0,
				Label:  ".L0",
				Params: nil,
				Insts:  diffProbeEntryInsts(),
				Succs:  []int{1},
			},
			{
				ID:     1,
				Label:  ".L1",
				Params: nil,
				Insts:  diffProbeExitInsts(),
				Succs:  nil,
			},
		},
		NextVReg:     0,
		VRegBanks:    nil,
		StackSlots:   nil,
		SlotOffsets:  nil,
		FrameSize:         0,
		CalleeSaved:       nil,
		SwitchTables:      nil,
		UseStackProtector: false,
		HasCanary:         false,
		CanaryOffset:      0,
	}
}

func diffProbeEntryInsts() []x86_64.MachInst {
	setLT := testMachInst(x86_64.MOpSetCC, x86_64.Size8, x86_64.PReg(x86_64.RSI), x86_64.NoReg(), 0, 0, "")
	setLT.CC = x86_64.CCL

	jneExit := testMachInst(x86_64.MOpJcc, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, "")
	jneExit.CC = x86_64.CCNE
	jneExit.TargetBlock = 1

	return []x86_64.MachInst{
		testMachInst(x86_64.MOpPush, x86_64.Size64, x86_64.NoReg(), x86_64.PReg(x86_64.RBP), 0, 0, ""),
		testMachInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RBP), x86_64.PReg(x86_64.RSP), 0, 0, ""),
		testMachInst(x86_64.MOpPush, x86_64.Size64, x86_64.NoReg(), x86_64.PReg(x86_64.R12), 0, 0, ""),
		testMachInst(x86_64.MOpMovRI, x86_64.Size32, x86_64.PReg(x86_64.RAX), x86_64.NoReg(), 42, 0, ""),
		testMachInst(x86_64.MOpMovRI, x86_64.Size64, x86_64.PReg(x86_64.R12), x86_64.NoReg(), 0x1122334455667788, 0, ""),
		testMachInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.PReg(x86_64.R12), 0, 0, ""),
		testMachInst(x86_64.MOpSubRI, x86_64.Size64, x86_64.PReg(x86_64.RSP), x86_64.NoReg(), 16, 0, ""),
		testMachInst(x86_64.MOpMovStore, x86_64.Size64, x86_64.PReg(x86_64.RSP), x86_64.PReg(x86_64.RAX), 0, 0, ""),
		testMachInst(x86_64.MOpMovStore, x86_64.Size64, x86_64.PReg(x86_64.RBP), x86_64.PReg(x86_64.R12), 0, -8, ""),
		testMachInst(x86_64.MOpMovLoad, x86_64.Size64, x86_64.PReg(x86_64.R13), x86_64.PReg(x86_64.RBP), 0, 0, ""),
		testMachInst(x86_64.MOpMovLoad, x86_64.Size8, x86_64.PReg(x86_64.RCX), x86_64.PReg(x86_64.R12), 0, 0, ""),
		testMachInst(x86_64.MOpIMulRR, x86_64.Size64, x86_64.PReg(x86_64.RDX), x86_64.PReg(x86_64.RSI), 0, 0, ""),
		testMachInst(x86_64.MOpCmpRR, x86_64.Size64, x86_64.PReg(x86_64.RDI), x86_64.PReg(x86_64.RSI), 0, 0, ""),
		setLT,
		testMachInst(x86_64.MOpLeaRip, x86_64.Size64, x86_64.PReg(x86_64.RDI), x86_64.NoReg(), 0, 0, probeMsgSym),
		jneExit,
		testMachInst(x86_64.MOpCallSym, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, "ext_fn"),
		testMachInst(x86_64.MOpAndRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.PReg(x86_64.RBX), 0, 0, ""),
		testMachInst(x86_64.MOpOrRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.PReg(x86_64.RCX), 0, 0, ""),
		testMachInst(x86_64.MOpNotR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpShlCL, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpShrCL, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpSarCL, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpCwdCdqCqo, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpIDivR, x86_64.Size64, x86_64.NoReg(), x86_64.PReg(x86_64.RCX), 0, 0, ""),
		testMachInst(x86_64.MOpDivR, x86_64.Size64, x86_64.NoReg(), x86_64.PReg(x86_64.RCX), 0, 0, ""),
		testMachInst(x86_64.MOpMulR, x86_64.Size64, x86_64.NoReg(), x86_64.PReg(x86_64.RCX), 0, 0, ""),
		testMachInst(x86_64.MOpCallReg, x86_64.Size64, x86_64.NoReg(), x86_64.PReg(x86_64.R11), 0, 0, ""),
		testMachInst(x86_64.MOpRepMovsb, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpRepStosb, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpFloatBin, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.PReg(x86_64.RBX), 0, 0, ""),
		testMachInst(x86_64.MOpFloatCmp, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.PReg(x86_64.RBX), 0, 0, ""),
		testMachInst(x86_64.MOpSyscall, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
	}
}

func diffProbeExitInsts() []x86_64.MachInst {
	return []x86_64.MachInst{
		testMachInst(x86_64.MOpAddRI, x86_64.Size64, x86_64.PReg(x86_64.RSP), x86_64.NoReg(), 16, 0, ""),
		testMachInst(x86_64.MOpPop, x86_64.Size64, x86_64.PReg(x86_64.R12), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpPop, x86_64.Size64, x86_64.PReg(x86_64.RBP), x86_64.NoReg(), 0, 0, ""),
		testMachInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg(), 0, 0, ""),
	}
}

func writeDiffProbeObject(t *testing.T) string {
	t.Helper()

	text, syms, relocs, err := x86_64.EncodeModule(&x86_64.MachModule{
		EntrySymbol: "diff_probe",
		Funcs:       []*x86_64.MachFunc{buildDiffProbeFunc()},
		Rodata:      []x86_64.DataBlob{{Symbol: probeMsgSym, Bytes: []byte("abc"), Align: 1, Relocs: nil}},
		Bss:         nil,
		EmitCET:     false,
	})
	if err != nil {
		t.Fatalf("EncodeModule failed: %v", err)
	}

	elfSyms := make([]elf64.Symbol, 0, 1+len(syms))
	elfSyms = append(elfSyms, elf64.Symbol{
		Name: probeMsgSym, Section: elf64.SectionRodata, Offset: 0, Size: 3, Global: false, Weak: false, IsFunc: false,
	})

	for _, sym := range syms {
		elfSyms = append(elfSyms, elf64.Symbol{
			Name: sym.Name, Section: elf64.SectionText, Offset: sym.Offset,
			Size: sym.Size, Global: sym.Global, Weak: false, IsFunc: true,
		})
	}

	elfRelocs := make([]elf64.Reloc, len(relocs))

	for idx, rel := range relocs {
		relType := elf64.RelocTypePC32
		if rel.Kind == x86_64.RelocPLT32 {
			relType = elf64.RelocTypePLT32
		}

		elfRelocs[idx] = elf64.Reloc{Offset: rel.Offset, Symbol: rel.Symbol, Type: relType, Addend: rel.Addend}
	}

	objBytes, err := elf64.WriteObject(&elf64.Object{
		Text: text, Rodata: []byte("abc"), Data: nil, BssSize: 0,
		TextAlign: 0, RodataAlign: 0, DataAlign: 0, BssAlign: 0,
		Symbols: elfSyms, Relocs: elfRelocs, RodataRelocs: nil, DataRelocs: nil,
	})
	if err != nil {
		t.Fatalf("WriteObject failed: %v", err)
	}

	objPath := filepath.Join(t.TempDir(), "diff_probe.o")

	writeErr := os.WriteFile(objPath, objBytes, encodeTestPerm)
	if writeErr != nil {
		t.Fatalf("write obj: %v", writeErr)
	}

	return objPath
}

func TestEncoderDifferentialAgainstObjdump(t *testing.T) {
	t.Parallel()

	objdumpPath, lookErr := exec.LookPath("objdump")
	if lookErr != nil {
		t.Skip("objdump not available in PATH")
	}

	objPath := writeDiffProbeObject(t)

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

	for _, expected := range []string{
		"push   rbp", "mov    rbp,rsp", "push   r12",
		"mov    eax,0x2a", "movabs r12,0x1122334455667788", "add    rax,r12",
		"sub    rsp,0x10", "mov    QWORD PTR [rsp],rax", "mov    QWORD PTR [rbp-0x8],r12",
		"mov    r13,QWORD PTR [rbp+0x0]", "movzx  ecx,BYTE PTR [r12]", "imul   rdx,rsi",
		"cmp    rdi,rsi", "setl   sil", "movzx  esi,sil", "lea    rdi,[rip+0x0]",
		"jne", "call", "and    rax,rbx", "or     rax,rcx", "not    rax",
		"shl    rax,cl", "shr    rax,cl", "sar    rax,cl", "cqo",
		"idiv   rcx", "div    rcx", "mul    rcx", "call   r11",
		"rep movs", "rep stos", "addsd  xmm0,xmm1", "ucomisd xmm0,xmm1",
		"syscall", "pop    r12", "pop    rbp", "ret",
	} {
		if !strings.Contains(disasm, expected) {
			t.Fatalf("objdump disassembly missing %q:\n%s", expected, disasm)
		}
	}
}
