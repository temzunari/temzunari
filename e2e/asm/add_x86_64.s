.text
.globl tmznr_add
.type tmznr_add, @function
tmznr_add:
	endbr64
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
