.section .rodata
.align 4
.globl tmznr_ops_scale
.type tmznr_ops_scale, @object
tmznr_ops_scale:
	.long 3
.size tmznr_ops_scale, .-tmznr_ops_scale

.section .data
.align 4
.globl tmznr_ops_counter
.type tmznr_ops_counter, @object
tmznr_ops_counter:
	.long 10
.size tmznr_ops_counter, .-tmznr_ops_counter

.section .bss
.align 4
ops_scratch:
	.zero 4

.text
.globl tmznr_sum_and_bump
.type tmznr_sum_and_bump, @function
tmznr_sum_and_bump:
	endbr64
	pushq %rbx
	xorl %eax, %eax
	xorl %ebx, %ebx
1:
	cmpl %edi, %ebx
	jge 2f
	incl %ebx
	addl %ebx, %eax
	jmp 1b
2:
	addl tmznr_ops_counter(%rip), %eax
	movl %eax, tmznr_ops_counter(%rip)
	movl %eax, ops_scratch(%rip)
	movl ops_scratch(%rip), %eax
	popq %rbx
	ret
.size tmznr_sum_and_bump, .-tmznr_sum_and_bump

.intel_syntax noprefix
.globl tmznr_scale_add
.type tmznr_scale_add, @function
tmznr_scale_add:
	endbr64
	mov eax, edi
	imul eax, dword ptr [rip + tmznr_ops_scale]
	add eax, esi
	ret
.size tmznr_scale_add, .-tmznr_scale_add
.att_syntax prefix

.section .note.GNU-stack,"",@progbits
