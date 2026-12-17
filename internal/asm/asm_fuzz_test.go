package asm_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/asm"
)

func FuzzAssemble(f *testing.F) {
	f.Add(".text\n.globl f\nf:\n\tmovl %edi, %eax\n\tret\n")
	f.Add(".intel_syntax noprefix\nmov rax, qword ptr [rbp - 8]\nret\n")
	f.Add(".rodata\n.align 4\nx:\n\t.long 1 + 2 * 3\n\t.asciz \"hi\\n\"\n")
	f.Add(".data\n.quad foo + 8\n.bss\n.zero 16\n")
	f.Add("")

	f.Fuzz(func(_ *testing.T, src string) {
		_, err := asm.AssembleELF64("fuzz.s", src)
		if err != nil {
			return
		}
	})
}
