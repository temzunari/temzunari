package asm_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/asm"
)

const benchAsmSrc = `
.section .rodata
.align 4
.globl bench_bias
.type bench_bias, @object
bench_bias:
	.long 2
.size bench_bias, .-bench_bias

.text
.globl bench_add_loop
.type bench_add_loop, @function
bench_add_loop:
	pushq %rbp
	movq %rsp, %rbp
	xorl %eax, %eax
	xorl %ecx, %ecx
1:
	addl %edi, %eax
	addl bench_bias(%rip), %eax
	incl %ecx
	cmpl %esi, %ecx
	jl 1b
	popq %rbp
	ret
.size bench_add_loop, .-bench_add_loop
`

func BenchmarkAssembleELF64(b *testing.B) {
	b.SetBytes(int64(len(benchAsmSrc)))
	b.ReportAllocs()

	totalBytes := 0

	for b.Loop() {
		raw, err := asm.AssembleELF64("bench.s", benchAsmSrc)
		if err != nil {
			b.Fatalf("AssembleELF64 failed: %v", err)
		}

		totalBytes += len(raw)
	}

	if totalBytes == 0 {
		b.Fatal("expected non-zero object bytes")
	}
}
