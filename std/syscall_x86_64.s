.section .text.tmznr_syscall0,"ax",@progbits
.globl tmznr_syscall0
.type tmznr_syscall0, @function
tmznr_syscall0:
	movq %rdi, %rax
	syscall
	ret
.size tmznr_syscall0, .-tmznr_syscall0

.section .text.tmznr_syscall1,"ax",@progbits
.globl tmznr_syscall1
.type tmznr_syscall1, @function
tmznr_syscall1:
	movq %rdi, %rax
	movq %rsi, %rdi
	syscall
	ret
.size tmznr_syscall1, .-tmznr_syscall1

.section .text.tmznr_syscall2,"ax",@progbits
.globl tmznr_syscall2
.type tmznr_syscall2, @function
tmznr_syscall2:
	movq %rdi, %rax
	movq %rsi, %rdi
	movq %rdx, %rsi
	syscall
	ret
.size tmznr_syscall2, .-tmznr_syscall2

.section .text.tmznr_syscall3,"ax",@progbits
.globl tmznr_syscall3
.type tmznr_syscall3, @function
tmznr_syscall3:
	movq %rdi, %rax
	movq %rsi, %rdi
	movq %rdx, %rsi
	movq %rcx, %rdx
	syscall
	ret
.size tmznr_syscall3, .-tmznr_syscall3

.section .text.tmznr_syscall4,"ax",@progbits
.globl tmznr_syscall4
.type tmznr_syscall4, @function
tmznr_syscall4:
	movq %rdi, %rax
	movq %rsi, %rdi
	movq %rdx, %rsi
	movq %rcx, %rdx
	movq %r8, %r10
	syscall
	ret
.size tmznr_syscall4, .-tmznr_syscall4

.section .text.tmznr_syscall5,"ax",@progbits
.globl tmznr_syscall5
.type tmznr_syscall5, @function
tmznr_syscall5:
	movq %rdi, %rax
	movq %rsi, %rdi
	movq %rdx, %rsi
	movq %rcx, %rdx
	movq %r8, %r10
	movq %r9, %r8
	syscall
	ret
.size tmznr_syscall5, .-tmznr_syscall5

.section .text.tmznr_syscall6,"ax",@progbits
.globl tmznr_syscall6
.type tmznr_syscall6, @function
tmznr_syscall6:
	movq %rdi, %rax
	movq %rsi, %rdi
	movq %rdx, %rsi
	movq %rcx, %rdx
	movq %r8, %r10
	movq %r9, %r8
	movq 8(%rsp), %r9
	syscall
	ret
.size tmznr_syscall6, .-tmznr_syscall6

.section .text.tmznr_rt_sigreturn,"ax",@progbits
.globl tmznr_rt_sigreturn
.type tmznr_rt_sigreturn, @function
tmznr_rt_sigreturn:
	endbr64
	movq $15, %rax
	syscall
.size tmznr_rt_sigreturn, .-tmznr_rt_sigreturn

.section .note.gnu.property,"a"
.align 8
.long 4
.long 16
.long 5
.asciz "GNU"
.long 0xc0000002
.long 4
.long 3
.long 0

.section .note.GNU-stack,"",@progbits
