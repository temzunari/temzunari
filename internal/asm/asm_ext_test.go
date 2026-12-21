package asm_test

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/asm"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	simdBMI2ATTSrc = `.text
.globl simd_bmi2_att
simd_bmi2_att:
	endbr64
	# SSE4.1 / SSE4.2
	crc32b %al, %edx
	crc32b %r8b, %r9
	crc32b (%rsi), %edx
	crc32w %ax, %edx
	crc32l %ecx, %edx
	crc32q %rcx, %rdx
	crc32q 8(%rsi), %r10
	popcntq %rdi, %rax
	pminsd %xmm1, %xmm0
	pmaxsd %xmm9, %xmm8
	pmulld (%rsi), %xmm2
	roundss $8, %xmm1, %xmm0
	roundsd $9, (%rdi), %xmm10
	pcmpestri $0x08, %xmm1, %xmm0
	pcmpestrm $0x40, (%rsi), %xmm2
	pcmpistri $0x18, %xmm3, %xmm4
	pcmpistrm $0x00, %xmm5, %xmm6

	# AVX / AVX2 (2-byte and 3-byte VEX, xmm and ymm0-ymm15)
	vmovdqu (%rdi), %ymm0
	vmovdqu %ymm0, (%rsi)
	vmovdqa 32(%rdi), %ymm8
	vmovdqa %ymm8, 32(%rsi)
	vmovaps %ymm1, %ymm2
	vmovups (%rax), %xmm3
	vmovapd %xmm4, %xmm5
	vmovupd %ymm15, (%r12,%r13,2)
	vpaddd %ymm2, %ymm1, %ymm0
	vpsubd %ymm10, %ymm9, %ymm8
	vpaddq (%rdi), %ymm3, %ymm4
	vpsubq %xmm5, %xmm6, %xmm7
	vpmulld %ymm2, %ymm1, %ymm0
	vpminsd %ymm11, %ymm12, %ymm13
	vpmaxsd (%rsi), %ymm14, %ymm15
	vaddpd %ymm2, %ymm1, %ymm0
	vsubpd %ymm3, %ymm2, %ymm1
	vmulpd %ymm10, %ymm9, %ymm8
	vdivpd (%rdi), %ymm4, %ymm5
	vaddps %xmm1, %xmm2, %xmm3
	vmulps %ymm4, %ymm5, %ymm6
	vpxor %ymm1, %ymm2, %ymm0
	vpand %ymm1, %ymm2, %ymm3
	vpor %ymm4, %ymm5, %ymm6
	vzeroupper
	vzeroall

	# BMI2 (32-bit and 64-bit, reg and mem)
	bzhil %ecx, %edx, %eax
	bzhiq %r8, (%rdi), %r9
	pdepl %ecx, %edx, %eax
	pdepq (%rsi), %r10, %r11
	pextl %ecx, %edx, %eax
	pextq %r12, %r13, %r14
	rorxl $5, %edx, %eax
	rorxq $13, 16(%rdi), %r15
	sarxl %ecx, %edx, %eax
	sarxq %r8, (%rsi), %r9
	shlxl %ecx, %edx, %eax
	shlxq %r10, %r11, %r12
	shrxl %ecx, %edx, %eax
	shrxq %r13, (%rdi), %r14
	mulxl %ecx, %edx, %eax
	mulxq (%rsi), %r8, %r9
	ret
`

	simdBMI2IntelSrc = `.intel_syntax noprefix
.text
.globl simd_bmi2_intel
simd_bmi2_intel:
	crc32 edx, al
	crc32 rdx, rcx
	pminsd xmm0, xmm1
	roundsd xmm0, xmm1, 8
	pcmpestri xmm0, xmm1, 8
	vmovdqu ymm0, ymmword ptr [rdi]
	vpaddd ymm0, ymm1, ymm2
	vaddpd ymm8, ymm9, ymm10
	vpxor ymm0, ymm1, ymm2
	vzeroupper
	bzhi rax, rbx, rcx
	pdep r8, r9, r10
	pext eax, ebx, ecx
	rorx r11, r12, 7
	sarx rax, qword ptr [rdi], rcx
	shlx rdx, rsi, rdi
	shrx eax, dword ptr [rsi], ecx
	mulx rax, rbx, rcx
	ret
`

	macroReptIfRunSrc = `.equ USE_DOUBLE, 1
.equ ITER_COUNT, 3

.macro ADD_VAL reg, delta=1
	.if \delta > 0
		addl $\delta, \reg
	.else
		subl $1, \reg
	.endif
.endm

.macro MAKE_HELPER name, retv
helper_\name\():
	movl $\retv, %eax
L_done_\@:
	ret
.endm

.text
	MAKE_HELPER alpha, 10
	MAKE_HELPER beta, 20

.globl _start
_start:
	call helper_alpha
	movl %eax, %ebx
	call helper_beta
	addl %eax, %ebx

	.rept ITER_COUNT
		ADD_VAL %ebx, 2
	.endr

	.if USE_DOUBLE == 1 && !0
		ADD_VAL %ebx, 6
	.elseif USE_DOUBLE == 2
		addl $99, %ebx
	.else
		addl $50, %ebx
	.endif

	.ifdef USE_DOUBLE
		.rept 0
			addl $100, %ebx
		.endr
	.endif

	.ifndef UNDEFINED_FLAG
		movl %ebx, %edi
	.endif

	movl $231, %eax
	syscall
`

	cfiLocSampleSrc = `.file 1 "sample_cfi.s"
.text
.globl cfi_demo
.type cfi_demo, @function
cfi_demo:
	.cfi_startproc
	.loc 1 10 0
	pushq %rbp
	.cfi_def_cfa_offset 16
	.cfi_offset %rbp, -16
	.loc 1 11 4
	movq %rsp, %rbp
	.cfi_def_cfa_register %rbp
	.loc 1 12 4
	movl %edi, %eax
	addl $1, %eax
	.cfi_remember_state
	popq %rbp
	.cfi_def_cfa %rsp, 8
	.cfi_restore %rbp
	ret
	.cfi_restore_state
	.cfi_endproc
.size cfi_demo, .-cfi_demo
`
)

func TestMinInt64DivModOverflow(t *testing.T) {
	t.Parallel()

	errCases := []struct {
		name string
		src  string
	}{
		{name: "min_int64_div_neg1", src: ".data\n.quad (-9223372036854775808) / (-1)\n"},
		{name: "min_int64_mod_neg1", src: ".data\n.quad (-9223372036854775808) % (-1)\n"},
		{name: "shift_min_div_neg1", src: ".data\n.quad (1 << 63) / (-1)\n"},
		{name: "shift_min_mod_neg1", src: ".data\n.quad (1 << 63) % (-1)\n"},
	}

	for _, testCase := range errCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := asm.Assemble(testCase.name+".s", testCase.src)
			if !errors.Is(err, asm.ErrSyntax) {
				t.Fatalf("Assemble(%s) err = %v, want %v", testCase.name, err, asm.ErrSyntax)
			}
		})
	}

	obj, err := asm.Assemble("valid_div.s", ".data\n.quad (1 << 63) / 2\n")
	if err != nil {
		t.Fatalf("valid MinInt64 / 2 failed: %v", err)
	}

	wantBits := uint64(0xC000000000000000)
	if got := binary.LittleEndian.Uint64(obj.Data); got != wantBits {
		t.Fatalf("got 0x%x, want 0x%x", got, wantBits)
	}
}

func TestSpaceZeroSizeBound(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "data_space_100m", src: ".data\n.space 100000000\n"},
		{name: "rodata_zero_1g", src: ".rodata\n.zero 1 << 30\n"},
		{name: "bss_zero_huge", src: ".bss\n.zero 1 << 40\n"},
		{name: "cumulative_exceed", src: ".data\n.space 40000000\n.space 40000000\n"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := asm.Assemble(testCase.name+".s", testCase.src)
			if !errors.Is(err, asm.ErrDirective) {
				t.Fatalf("Assemble(%s) err = %v, want %v", testCase.name, err, asm.ErrDirective)
			}
		})
	}

	obj, err := asm.Assemble("ok_space.s", ".data\n.space 16, 0xAB\n")
	if err != nil {
		t.Fatalf("valid .space failed: %v", err)
	}

	if len(obj.Data) != 16 || obj.Data[0] != 0xAB || obj.Data[15] != 0xAB {
		t.Fatalf("unexpected .space data: %x", obj.Data)
	}
}

func TestUndefinedWeakSymbolBinding(t *testing.T) {
	t.Parallel()

	src := `.text
.weak opt_hook
.globl caller
caller:
	call opt_hook
	ret

.data
.weak opt_data
.quad opt_data
`
	wantNames := []string{"opt_hook", "opt_data"}

	obj, err := asm.Assemble("weak_undef.s", src)
	if err != nil {
		t.Fatalf("Assemble failed: %v", err)
	}

	assertLegacyWeakUndef(t, obj.Symbols, wantNames)

	raw, err := asm.AssembleELF64("weak_undef.s", src)
	if err != nil {
		t.Fatalf("AssembleELF64 failed: %v", err)
	}

	assertELFWeakUndef(t, raw, wantNames)
}

func assertLegacyWeakUndef(t *testing.T, syms []elf64.Symbol, names []string) {
	t.Helper()

	byName := indexSymbols(syms)
	for _, name := range names {
		sym, ok := byName[name]
		if !ok {
			t.Fatalf("missing weak symbol %q in elf64.Object", name)
		}

		if !sym.Weak || sym.Section != elf64.SectionUndef {
			t.Fatalf("symbol %q = %+v, want Weak=true Section=SectionUndef", name, sym)
		}
	}
}

func assertELFWeakUndef(t *testing.T, raw []byte, names []string) {
	t.Helper()

	elfFile := openTestELF(t, raw)

	syms, err := elfFile.Symbols()
	if err != nil {
		t.Fatalf("read ELF symbols: %v", err)
	}

	found := map[string]elf.Symbol{}
	for _, sym := range syms {
		found[sym.Name] = sym
	}

	for _, name := range names {
		sym, ok := found[name]
		if !ok {
			t.Fatalf("missing weak symbol %q in ELF symtab", name)
		}

		if elf.ST_BIND(sym.Info) != elf.STB_WEAK || sym.Section != elf.SHN_UNDEF {
			t.Fatalf("ELF sym %q: bind=%v sec=%v, want STB_WEAK SHN_UNDEF",
				name, elf.ST_BIND(sym.Info), sym.Section)
		}
	}
}

const validOperandOpsSrc = `.text
	pushw (%rax)
	popw (%rax)
	pushq (%rax)
	popq (%rax)
	pushw $5
	pushw $0x1234
	movsxd %edx, %rax
	movslq (%rsi), %rax
	bt %rcx, %rax
	bt %rcx, (%rdi)
	bts %ecx, (%rdi)
	btr $3, %rax
	btc $7, %eax
	jmp . + 2
	ret
`

func TestOperandValidationFixes(t *testing.T) {
	t.Parallel()

	errCases := []struct {
		name string
		src  string
		want error
	}{
		{name: "const_jmp", src: ".text\njmp 0x1000\n", want: asm.ErrOperand},
		{name: "const_jcc", src: ".text\nje 16\n", want: asm.ErrOperand},
		{name: "const_call", src: ".text\ncall 0\n", want: asm.ErrOperand},
		{name: "const_equ_jmp", src: ".equ T, 42\n.text\njmp T\n", want: asm.ErrOperand},
		{name: "movsxd_att_reg64_src", src: ".text\nmovsxd %rax, %rbx\n", want: asm.ErrOperand},
		{name: "movsxd_att_reg16_src", src: ".text\nmovsxd %ax, %rbx\n", want: asm.ErrOperand},
		{name: "movsxd_att_reg8_src", src: ".text\nmovsxd %al, %rbx\n", want: asm.ErrOperand},
		{name: "movsxd_intel_reg64_src", src: ".intel_syntax noprefix\n.text\nmovsxd rax, rbx\n", want: asm.ErrOperand},
		{name: "movsxd_intel_reg32_dst", src: ".intel_syntax noprefix\n.text\nmovsxd eax, ebx\n", want: asm.ErrOperand},
		{
			name: "movsxd_intel_qword_mem",
			src:  ".intel_syntax noprefix\n.text\nmovsxd rax, qword ptr [rsi]\n",
			want: asm.ErrOperand,
		},
		{name: "pushw_reg64", src: ".text\npushw %rax\n", want: asm.ErrOperand},
		{name: "popw_reg64", src: ".text\npopw %rax\n", want: asm.ErrOperand},
		{name: "pushq_reg16", src: ".text\npushq %ax\n", want: asm.ErrOperand},
		{name: "popq_reg16", src: ".text\npopq %ax\n", want: asm.ErrOperand},
		{name: "pushl_reg32", src: ".text\npushl %eax\n", want: asm.ErrOperand},
		{name: "popl_mem", src: ".text\npopl (%rax)\n", want: asm.ErrOperand},
		{name: "push_dword_ptr", src: ".intel_syntax noprefix\n.text\npush dword ptr [rax]\n", want: asm.ErrOperand},
		{name: "pop_dword_ptr", src: ".intel_syntax noprefix\n.text\npop dword ptr [rax]\n", want: asm.ErrOperand},
		{name: "bt_width_mismatch_32_64", src: ".text\nbt %ecx, %rax\n", want: asm.ErrOperand},
		{name: "bts_width_mismatch_16_64", src: ".text\nbts %cx, %rax\n", want: asm.ErrOperand},
		{name: "btr_width_8bit", src: ".text\nbtr %cl, %al\n", want: asm.ErrOperand},
		{name: "btc_width_mismatch_64_32", src: ".text\nbtc %rcx, %eax\n", want: asm.ErrOperand},
	}

	for _, testCase := range errCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := asm.Assemble(testCase.name+".s", testCase.src)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("Assemble(%s) err = %v, want %v", testCase.name, err, testCase.want)
			}
		})
	}

	assertMatchesGAS(t, "valid_ops.s", validOperandOpsSrc)
}

func TestEndbr64AndCETPropertyNote(t *testing.T) {
	t.Parallel()

	src := `.text
.globl _start
_start:
	endbr64
	movl $60, %eax
	xorl %edi, %edi
	syscall
`

	raw, err := asm.AssembleELF64("cet_test.s", src)
	if err != nil {
		t.Fatalf("AssembleELF64 failed: %v", err)
	}

	elfFile := openTestELF(t, raw)
	assertEndbr64Text(t, elfFile)
	assertCETPropertyNote(t, elfFile)
	assertLinkedPreservesCET(t, raw)
}

func assertEndbr64Text(t *testing.T, elfFile *elf.File) {
	t.Helper()

	textSec := elfFile.Section(".text")
	if textSec == nil {
		t.Fatal("missing .text section")
	}

	textBytes, err := textSec.Data()
	if err != nil {
		t.Fatalf("read .text: %v", err)
	}

	wantPrefix := []byte{0xF3, 0x0F, 0x1E, 0xFA}
	if !bytes.HasPrefix(textBytes, wantPrefix) {
		t.Fatalf(".text starts with %x, want endbr64 %x", textBytes, wantPrefix)
	}
}

func assertCETPropertyNote(t *testing.T, elfFile *elf.File) {
	t.Helper()

	propSec := elfFile.Section(".note.gnu.property")
	if propSec == nil {
		t.Fatal("missing .note.gnu.property section")
	}

	if propSec.Type != elf.SHT_NOTE || propSec.Flags&elf.SHF_ALLOC == 0 {
		t.Fatalf(".note.gnu.property type=%v flags=%v, want SHT_NOTE SHF_ALLOC", propSec.Type, propSec.Flags)
	}

	propData, err := propSec.Data()
	if err != nil {
		t.Fatalf("read .note.gnu.property: %v", err)
	}

	wantNote := elf64.BuildGNUPropertyCETNote(elf64.GNUPropertyX86Feature1IBT | elf64.GNUPropertyX86Feature1SHSTK)
	if !bytes.Equal(propData, wantNote) {
		t.Fatalf(".note.gnu.property = %x, want %x", propData, wantNote)
	}
}

func assertLinkedPreservesCET(t *testing.T, raw []byte) {
	t.Helper()

	binPath := filepath.Join(t.TempDir(), "cet_bin")

	linkErr := linker.LinkContext(t.Context(), linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: "cet_test.s", Bytes: raw}},
		ObjectPaths:     nil,
		OutputPath:      binPath,
		EntrySymbol:     "_start",
		GCSections:      false,
		PIE:             false,
		NoRELRO:         false,
		Strip:           linker.StripNone,
		SplitDebugPath:  "",
		ExtraSections:   nil,
		DWARFBuilder:    nil,
		Report:          nil,
	})
	if linkErr != nil {
		t.Fatalf("link CET object failed: %v", linkErr)
	}

	// #nosec G304 -- binPath is inside t.TempDir().
	binRaw, readErr := os.ReadFile(binPath)
	if readErr != nil {
		t.Fatalf("read linked binary: %v", readErr)
	}

	binELF := openTestELF(t, binRaw)
	if binELF.Section(".note.gnu.property") == nil {
		t.Fatal("linked binary missing .note.gnu.property (CET disabled!)")
	}
}

func TestShortBranchRelaxation(t *testing.T) {
	t.Parallel()

	shortSrc := `.text
.globl short_fn
short_fn:
	xorl %eax, %eax
1:
	incl %eax
	cmpl $5, %eax
	jl 1b
	je 2f
	jmp 2f
2:
	ret
`
	assertMatchesGAS(t, "short_branch.s", shortSrc)

	obj, err := asm.Assemble("short_branch.s", shortSrc)
	if err != nil {
		t.Fatalf("Assemble short_branch failed: %v", err)
	}

	if !bytes.Contains(obj.Text, []byte{0xEB, 0x00}) {
		t.Fatalf("expected short jmp rel8 (EB 00) in %x", obj.Text)
	}

	longSrc := `.text
.globl _start
_start:
	xorl %eax, %eax
	cmpl $0, %eax
	je far_target
	jmp far_target
	.space 180, 0x90
far_target:
	movl $42, %edi
	movl $231, %eax
	syscall
`
	assertMatchesGAS(t, "long_branch.s", longSrc)

	_, exitCode := assembleLinkAndRun(t, "long_branch.s", longSrc)
	if exitCode != 42 {
		t.Fatalf("long branch exitCode = %d, want 42", exitCode)
	}

	assertWeakAndExternalBranchesStayRel32(t)
}

func assertWeakAndExternalBranchesStayRel32(t *testing.T) {
	t.Helper()

	weakExtSrc := `.text
.weak local_weak
local_weak:
	ret
.globl caller
caller:
	jmp local_weak
	je ext_target
`

	weakObj, err := asm.Assemble("weak_ext_branch.s", weakExtSrc)
	if err != nil {
		t.Fatalf("Assemble weak_ext_branch failed: %v", err)
	}

	if len(weakObj.Relocs) != 2 {
		t.Fatalf("got %d relocs, want 2 (%+v)", len(weakObj.Relocs), weakObj.Relocs)
	}
}

func TestForwardEquInAlignAndSpace(t *testing.T) {
	t.Parallel()

	src := `.data
	.byte 0x11
	.align MY_ALIGN
aligned_buf:
	.space TOTAL_SIZE, FILL_BYTE
	.equ TOTAL_SIZE, PART_A + PART_B
	.equ PART_A, 12
	.equ PART_B, 20
	.equ MY_ALIGN, 16
	.equ FILL_BYTE, 0x5A
`

	obj, err := asm.Assemble("fwd_equ.s", src)
	if err != nil {
		t.Fatalf("Assemble forward .equ failed: %v", err)
	}

	if len(obj.Data) != 48 {
		t.Fatalf("data len = %d, want 48", len(obj.Data))
	}

	if obj.DataAlign != 16 {
		t.Fatalf("DataAlign = %d, want 16", obj.DataAlign)
	}

	byName := indexSymbols(obj.Symbols)
	if sym := byName["aligned_buf"]; sym.Offset != 16 {
		t.Fatalf("aligned_buf offset = %d, want 16", sym.Offset)
	}

	for idx := 16; idx < 48; idx++ {
		if obj.Data[idx] != 0x5A {
			t.Fatalf("data[%d] = 0x%x, want 0x5A", idx, obj.Data[idx])
		}
	}
}

func TestSSE42AVX2BMI2MatchGAS(t *testing.T) {
	t.Parallel()

	assertMatchesGAS(t, "simd_bmi2_att.s", simdBMI2ATTSrc)
	assertMatchesGAS(t, "simd_bmi2_intel.s", simdBMI2IntelSrc)
}

func TestMacrosReptAndIfDirectives(t *testing.T) {
	t.Parallel()

	_, exitCode := assembleLinkAndRun(t, "macro_rept_if.s", macroReptIfRunSrc)
	if exitCode != 42 {
		t.Fatalf("macro/rept/if exitCode = %d, want 42", exitCode)
	}

	errCases := []struct {
		name string
		src  string
	}{
		{name: "unterminated_if", src: ".if 1\nnop\n"},
		{name: "stray_else", src: ".else\n"},
		{name: "stray_endif", src: ".endif\n"},
		{name: "unterminated_rept", src: ".rept 2\nnop\n"},
		{name: "negative_rept", src: ".rept -1\nnop\n.endr\n"},
		{name: "unterminated_macro", src: ".macro foo\nnop\n"},
		{name: "stray_endm", src: ".endm\n"},
		{name: "recursive_macro", src: ".macro loop_m x=1\n\tloop_m 2\n.endm\n.text\nloop_m 1\n"},
	}

	for _, testCase := range errCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := asm.Assemble(testCase.name+".s", testCase.src)
			if !errors.Is(err, asm.ErrDirective) {
				t.Fatalf("Assemble(%s) err = %v, want %v", testCase.name, err, asm.ErrDirective)
			}
		})
	}
}

func TestCustomSections(t *testing.T) {
	t.Parallel()

	src := `.section .my_ro, "a", @progbits
.align 8
.globl my_ro_val
my_ro_val:
	.quad 0x1122334455667788

.section .my_code, "ax", @progbits
.globl my_code_fn
.type my_code_fn, @function
my_code_fn:
	jmp 1f
1:
	ret

.section .my_nobits, "aw", @nobits
.globl my_buf
my_buf:
	.zero 32

.section .my_meta, "", @progbits
	.ascii "meta"

.section .tdata.custom, "awT", @progbits
.globl tls_item
tls_item:
	.long 7
`

	raw, err := asm.AssembleELF64("custom_sec.s", src)
	if err != nil {
		t.Fatalf("AssembleELF64 failed: %v", err)
	}

	elfFile := openTestELF(t, raw)

	assertELFSectionSpec(t, elfFile, ".my_ro", elf.SHT_PROGBITS, elf.SHF_ALLOC, 8)
	assertELFSectionSpec(t, elfFile, ".my_code", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_EXECINSTR, 3)
	assertELFSectionSpec(t, elfFile, ".my_nobits", elf.SHT_NOBITS, elf.SHF_ALLOC|elf.SHF_WRITE, 32)
	assertELFSectionSpec(t, elfFile, ".my_meta", elf.SHT_PROGBITS, 0, 4)
	assertELFSectionSpec(t, elfFile, ".tdata.custom", elf.SHT_PROGBITS, elf.SHF_ALLOC|elf.SHF_WRITE|elf.SHF_TLS, 4)
	assertHasTLSSymbol(t, elfFile, "tls_item")
}

func assertELFSectionSpec(
	t *testing.T,
	elfFile *elf.File,
	name string,
	wantType elf.SectionType,
	wantFlags elf.SectionFlag,
	wantSize uint64,
) {
	t.Helper()

	sec := elfFile.Section(name)
	if sec == nil {
		t.Fatalf("missing custom section %q", name)
	}

	if sec.Type != wantType || sec.Flags != wantFlags || sec.Size != wantSize {
		t.Fatalf("section %q: type=%v flags=%v size=%d, want type=%v flags=%v size=%d",
			name, sec.Type, sec.Flags, sec.Size, wantType, wantFlags, wantSize)
	}
}

func assertHasTLSSymbol(t *testing.T, elfFile *elf.File, wantName string) {
	t.Helper()

	syms, err := elfFile.Symbols()
	if err != nil {
		t.Fatalf("read symbols: %v", err)
	}

	foundTLS := false

	for _, sym := range syms {
		if sym.Name == wantName && elf.ST_TYPE(sym.Info) == elf.STT_TLS {
			foundTLS = true
		}
	}

	if !foundTLS {
		t.Fatalf("expected %s to have STT_TLS type", wantName)
	}
}

func TestCFIAndLocEmitRealEhFrameAndDebugLine(t *testing.T) {
	t.Parallel()

	raw, err := asm.AssembleELF64("sample_cfi.s", cfiLocSampleSrc)
	if err != nil {
		t.Fatalf("AssembleELF64 failed: %v", err)
	}

	elfFile := openTestELF(t, raw)

	for _, secName := range []string{".eh_frame", ".rela.eh_frame", ".debug_line", ".rela.debug_line"} {
		sec := elfFile.Section(secName)
		if sec == nil || sec.Size == 0 {
			t.Fatalf("expected non-empty %s section", secName)
		}
	}

	verifyCFIAndLocWithReadelf(t, raw)
	verifyCFIErrors(t)
}

func verifyCFIAndLocWithReadelf(t *testing.T, raw []byte) {
	t.Helper()

	readelfPath, lookErr := exec.LookPath("readelf")
	if lookErr != nil {
		return
	}

	objPath := filepath.Join(t.TempDir(), "cfi_loc.o")

	writeErr := os.WriteFile(objPath, raw, testObjFilePerm)
	if writeErr != nil {
		t.Fatalf("write obj: %v", writeErr)
	}

	assertReadelfContains(t, readelfPath, objPath, "--debug-dump=frames", []string{
		"CIE", "FDE", "DW_CFA_def_cfa_offset: 16", "DW_CFA_offset: r6 (rbp)",
		"DW_CFA_def_cfa_register: r6 (rbp)", "DW_CFA_remember_state", "DW_CFA_restore: r6 (rbp)",
	})
	assertReadelfContains(t, readelfPath, objPath, "--debug-dump=decodedline", []string{
		"sample_cfi.s", "10", "11", "12",
	})
}

func assertReadelfContains(t *testing.T, readelfPath, objPath, flag string, wants []string) {
	t.Helper()

	// #nosec G204 -- readelfPath resolved via LookPath, objPath in t.TempDir().
	out, err := exec.CommandContext(t.Context(), readelfPath, flag, objPath).CombinedOutput()
	if err != nil {
		t.Fatalf("readelf %s failed: %v\n%s", flag, err, string(out))
	}

	report := string(out)
	for _, want := range wants {
		if !strings.Contains(report, want) {
			t.Fatalf("readelf %s missing %q:\n%s", flag, want, report)
		}
	}
}

func verifyCFIErrors(t *testing.T) {
	t.Helper()

	for _, bad := range []string{
		".text\n.cfi_startproc\nret\n",
		".text\n.cfi_endproc\n",
		".text\n.cfi_def_cfa_offset 16\n",
	} {
		_, cfiErr := asm.AssembleELF64("bad_cfi.s", bad)
		if !errors.Is(cfiErr, asm.ErrDirective) {
			t.Fatalf("expected ErrDirective for %q, got %v", bad, cfiErr)
		}
	}
}

func openTestELF(t *testing.T, raw []byte) *elf.File {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse ELF64: %v", err)
	}

	t.Cleanup(func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close ELF64: %v", closeErr)
		}
	})

	return elfFile
}

func assertMatchesGAS(t *testing.T, name, src string) {
	t.Helper()

	ourObj, err := asm.AssembleELF64(name, src)
	if err != nil {
		t.Fatalf("AssembleELF64(%s) failed: %v", name, err)
	}

	gasPath, lookErr := exec.LookPath("as")
	if lookErr != nil {
		t.Skip("GNU as not available")
	}

	gasObj := assembleWithGAS(t, gasPath, src)
	ourText := extractELFTextSection(t, "temzunari", ourObj)
	gasText := extractELFTextSection(t, "gas", gasObj)

	if !bytes.Equal(ourText, gasText) {
		t.Fatalf(
			"%s .text mismatch vs GNU as:\nours (%dB): %x\ngas  (%dB): %x",
			name, len(ourText), ourText, len(gasText), gasText,
		)
	}
}
