package asm_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/asm"
	"github.com/temzunari/temzunari/internal/executil"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	testObjFilePerm = 0o600

	attRunSampleSrc = `
.equ SYS_WRITE, 1
.equ SYS_EXIT_GROUP, 231
.equ LOOP_MAX, 5

.section .rodata
msg:
	.ascii "ok\n"
.align 4
ro_bias:
	.long 17

.section .data
.align 4
mut_seed:
	.long 10

.section .bss
.align 8
scratch:
	.zero 8

.text
.globl _start
.type _start, @function
_start:
	movq $LOOP_MAX, %rdi
	call sum_1_to_n
	addl mut_seed(%rip), %eax
	addl ro_bias(%rip), %eax
	movl %eax, scratch(%rip)
	movl $SYS_WRITE, %eax
	movl $1, %edi
	leaq msg(%rip), %rsi
	movl $3, %edx
	syscall
	movl scratch(%rip), %edi
	movl $SYS_EXIT_GROUP, %eax
	syscall
.size _start, .-_start

.type sum_1_to_n, @function
sum_1_to_n:
	pushq %rbx
	xorl %eax, %eax
	xorl %ebx, %ebx
1:
	incl %ebx
	addl %ebx, %eax
	cmpl %edi, %ebx
	jl 1b
	popq %rbx
	ret
.size sum_1_to_n, .-sum_1_to_n
`

	intelRunSampleSrc = `
.intel_syntax noprefix
.section .data
.align 4
base_val:
	.long 20

.section .text
.globl _start
_start:
	sub rsp, 16
	mov dword ptr [rsp + 4], 11
	mov ecx, dword ptr [rsp + 4]
	imul eax, ecx, 2
	add eax, dword ptr [rip + base_val]
	mov edi, eax
	add rsp, 16
	mov eax, 231
	syscall
`

	comprehensiveProbeSrc = `
.section .rodata
.align 8
fn_table:
	.quad probe_fn
	.quad probe_fn + 4
msg_str:
	.asciz "hello\n"

.section .data
.align 4
.weak weak_counter
weak_counter:
	.long 1

.text
.globl probe_fn
.type probe_fn, @function
probe_fn:
	pushq %rbp
	movq %rsp, %rbp
	pushq %r12
	movq $0x1122334455667788, %r12
	movl $1, weak_counter(%rip)
	leaq msg_str(%rip), %rdi
	movq (%rsp), %rax
	movq (%rbp), %r13
	movl 8(%rdi,%rsi,4), %ecx
	movzbl (%r12), %edx
	movslq %edx, %rdx
	addq %r12, %rax
	subq $16, %rsp
	imulq $3, %rax, %rbx
	cqo
	idivq %rcx
	shlq $2, %rax
	shrq %cl, %rax
	sarq $1, %rax
	bswapq %rax
	popcntq %rax, %r8
	tzcntq %rax, %r9
	lzcntq %rax, %r10
	cmpl %esi, %edi
	setl %sil
	cmovgq %rax, %r11
	lock xaddl %ecx, weak_counter(%rip)
	lock cmpxchgl %edx, weak_counter(%rip)
	movq %rax, %xmm0
	movq %rbx, %xmm1
	addsd %xmm1, %xmm0
	subsd %xmm1, %xmm0
	mulsd %xmm1, %xmm0
	divsd %xmm1, %xmm0
	ucomisd %xmm1, %xmm0
	pxor %xmm2, %xmm2
	cvtsi2sdq %rax, %xmm3
	cvttsd2siq %xmm3, %rax
	rep movsb
	rep stosb
	call ext_helper
	je 1f
	jmp 1f
1:
	addq $16, %rsp
	popq %r12
	popq %rbp
	ret
.size probe_fn, .-probe_fn
`
)

func TestAssembleAddSample(t *testing.T) {
	t.Parallel()

	src := `.text
.globl tmznr_add
.type tmznr_add, @function
tmznr_add:
	movl %edi, %eax
	addl %esi, %eax
	ret
.size tmznr_add, .-tmznr_add

.section .rodata
.align 4
.globl tmznr_bias
.type tmznr_bias, @object
tmznr_bias:
	.long 2
.size tmznr_bias, .-tmznr_bias

.section .note.GNU-stack,"",@progbits
`

	obj, err := asm.Assemble("add_x86_64.s", src)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}

	if len(obj.Text) != 5 {
		t.Fatalf("unexpected text length %d (%x), want 5", len(obj.Text), obj.Text)
	}

	if len(obj.Rodata) != 4 || binary.LittleEndian.Uint32(obj.Rodata) != 2 {
		t.Fatalf("rodata = %x, want little-endian 2", obj.Rodata)
	}

	byName := indexSymbols(obj.Symbols)
	assertSymbol(t, byName, "tmznr_add", elf64.SectionText, 5, true, true)
	assertSymbol(t, byName, "tmznr_bias", elf64.SectionRodata, 4, true, false)
}

func assertSymbol(
	t *testing.T,
	byName map[string]elf64.Symbol,
	name string,
	wantSec elf64.SectionKind,
	wantSize uint64,
	wantGlobal, wantFunc bool,
) {
	t.Helper()

	sym, found := byName[name]
	if !found {
		t.Fatalf("missing symbol %q", name)
	}

	if sym.Section != wantSec || sym.Size != wantSize || sym.Global != wantGlobal || sym.IsFunc != wantFunc {
		t.Fatalf("symbol %q = %+v, want sec=%v size=%d global=%v func=%v",
			name, sym, wantSec, wantSize, wantGlobal, wantFunc)
	}
}

func TestAssembleATTSyntaxLinkAndRun(t *testing.T) {
	t.Parallel()

	stdout, exitCode := assembleLinkAndRun(t, "att_prog.s", attRunSampleSrc)
	if stdout != "ok\n" {
		t.Fatalf("stdout = %q, want %q", stdout, "ok\n")
	}

	if exitCode != 42 {
		t.Fatalf("exitCode = %d, want 42", exitCode)
	}
}

func TestAssembleIntelSyntaxLinkAndRun(t *testing.T) {
	t.Parallel()

	stdout, exitCode := assembleLinkAndRun(t, "intel_prog.s", intelRunSampleSrc)
	if stdout != "" {
		t.Fatalf("stdout = %q, want empty", stdout)
	}

	if exitCode != 42 {
		t.Fatalf("exitCode = %d, want 42", exitCode)
	}
}

func TestAssembleComprehensiveEncodingVerifiedByTools(t *testing.T) {
	t.Parallel()

	raw, err := asm.AssembleELF64("probe.s", comprehensiveProbeSrc)
	if err != nil {
		t.Fatalf("AssembleELF64 failed: %v", err)
	}

	objPath := filepath.Join(t.TempDir(), "probe.o")

	writeErr := os.WriteFile(objPath, raw, testObjFilePerm)
	if writeErr != nil {
		t.Fatalf("write obj: %v", writeErr)
	}

	verifyWithObjdump(t, objPath)
	verifyWithReadelf(t, objPath)
}

func TestAssembleErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		want error
	}{
		{name: "unterminated_string", src: ".rodata\n.ascii \"abc\n", want: asm.ErrSyntax},
		{name: "unterminated_comment", src: "/* unclosed", want: asm.ErrSyntax},
		{name: "unknown_directive", src: ".bogus_dir 1\n", want: asm.ErrDirective},
		{name: "unknown_instruction", src: ".text\nfoobar %rax, %rbx\n", want: asm.ErrEncode},
		{name: "unknown_register", src: ".text\nmovq %r99, %rax\n", want: asm.ErrOperand},
		{name: "rsp_index", src: ".text\nmovq (%rax,%rsp,4), %rbx\n", want: asm.ErrOperand},
		{name: "high8_with_rex", src: ".text\nmovb %ah, %r8b\n", want: asm.ErrEncode},
		{name: "duplicate_label", src: ".text\nfoo:\nnop\nfoo:\nret\n", want: asm.ErrDuplicateSymbol},
		{name: "undef_num_label", src: ".text\njmp 9f\n", want: asm.ErrUndefinedSymbol},
		{name: "div_by_zero", src: ".rodata\n.long 1 / 0\n", want: asm.ErrSyntax},
		{name: "nonzero_bss", src: ".bss\n.long 1\n", want: asm.ErrDirective},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := asm.Assemble(testCase.name+".s", testCase.src)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("Assemble(%s) err = %v, want %v", testCase.name, err, testCase.want)
			}
		})
	}
}

func assembleLinkAndRun(t *testing.T, name, src string) (string, int) {
	t.Helper()

	rawObj, err := asm.AssembleELF64(name, src)
	if err != nil {
		t.Fatalf("AssembleELF64(%s) failed: %v", name, err)
	}

	binPath := filepath.Join(t.TempDir(), "prog")

	linkErr := linker.LinkContext(t.Context(), linker.Options{
		InMemoryObjects: []linker.NamedObject{
			{Name: name, Bytes: rawObj},
		},
		ObjectPaths:    nil,
		OutputPath:     binPath,
		EntrySymbol:    "_start",
		GCSections:     false,
		PIE:            false,
		NoRELRO:        false,
		Strip:          linker.StripNone,
		SplitDebugPath: "",
		ExtraSections:  nil,
		DWARFBuilder:   nil,
		Report:         nil,
	})
	if linkErr != nil {
		t.Fatalf("linker.LinkContext failed: %v", linkErr)
	}

	var stdout bytes.Buffer

	runErr := executil.Run(t.Context(), func() *exec.Cmd {
		stdout.Reset()

		// #nosec G204 -- binPath is a freshly linked test binary inside t.TempDir().
		cmd := exec.CommandContext(t.Context(), binPath)
		cmd.Stdout = &stdout

		return cmd
	})
	if runErr == nil {
		return stdout.String(), 0
	}

	if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
		return stdout.String(), exitErr.ExitCode()
	}

	t.Fatalf("run %s failed unexpectedly: %v", binPath, runErr)

	return "", -1
}

func verifyWithObjdump(t *testing.T, objPath string) {
	t.Helper()

	objdumpPath, lookErr := exec.LookPath("objdump")
	if lookErr != nil {
		t.Skip("objdump not available in PATH")
	}

	// #nosec G204 -- objdumpPath is resolved via LookPath and objPath is in t.TempDir().
	out, err := exec.CommandContext(t.Context(), objdumpPath, "-d", "-M", "intel", objPath).CombinedOutput()
	if err != nil {
		t.Fatalf("objdump failed: %v\n%s", err, string(out))
	}

	disasm := string(out)
	if strings.Contains(disasm, "(bad)") {
		t.Fatalf("objdump reported invalid encoding:\n%s", disasm)
	}

	for _, want := range []string{
		"push   rbp", "mov    rbp,rsp", "movabs r12,0x1122334455667788",
		"mov    DWORD PTR [rip+0x0],0x1", "lea    rdi,[rip+0x0]",
		"mov    ecx,DWORD PTR [rdi+rsi*4+0x8]", "movzx  edx,BYTE PTR [r12]",
		"movsxd rdx,edx", "imul   rbx,rax,0x3", "bswap  rax",
		"popcnt r8,rax", "tzcnt  r9,rax", "lzcnt  r10,rax",
		"setl   sil", "cmovg  r11,rax", "lock xadd", "lock cmpxchg",
		"addsd  xmm0,xmm1", "ucomisd xmm0,xmm1", "cvtsi2sd xmm3,rax",
		"cvttsd2si rax,xmm3", "rep movs", "rep stos", "call", "ret",
	} {
		if !strings.Contains(disasm, want) {
			t.Fatalf("objdump output missing %q:\n%s", want, disasm)
		}
	}
}

func verifyWithReadelf(t *testing.T, objPath string) {
	t.Helper()

	readelfPath, lookErr := exec.LookPath("readelf")
	if lookErr != nil {
		return
	}

	// #nosec G204 -- readelfPath is resolved via LookPath and objPath is in t.TempDir().
	out, err := exec.CommandContext(t.Context(), readelfPath, "-h", "-S", "-s", "-r", objPath).CombinedOutput()
	if err != nil {
		t.Fatalf("readelf failed: %v\n%s", err, string(out))
	}

	report := string(out)
	for _, want := range []string{
		".text", ".rodata", ".data", ".rela.text", ".rela.rodata",
		"R_X86_64_PC32", "R_X86_64_PLT32", "R_X86_64_64",
		"WEAK", "weak_counter", "probe_fn", "ext_helper",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("readelf report missing %q:\n%s", want, report)
		}
	}
}

func indexSymbols(syms []elf64.Symbol) map[string]elf64.Symbol {
	out := make(map[string]elf64.Symbol, len(syms))
	for _, sym := range syms {
		out[sym.Name] = sym
	}

	return out
}
