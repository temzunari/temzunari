.section .rodata.str1.1,"aMS",@progbits,1
tmz_str_full:
	.asciz "temzunari"
tmz_str_mid:
	.asciz "zunari"
tmz_str_tail:
	.asciz "ari"

.section .tdata,"awT",@progbits
.align 8
tls_gd_var:
	.quad 100
tls_ld_var:
	.quad 250
tls_ie_var:
	.quad 70

.section .text.tmz_check_tail_merge
.globl tmz_check_tail_merge
.type tmz_check_tail_merge, @function
tmz_check_tail_merge:
	.cfi_startproc
	endbr64
	leaq tmz_str_full(%rip), %rax
	leaq tmz_str_mid(%rip), %rcx
	leaq tmz_str_tail(%rip), %rdx
	movzbq (%rcx), %r8
	subq %rax, %rcx
	subq %rax, %rdx
	imulq $10, %rcx, %rcx
	addq %rdx, %rcx
	leaq (%rcx,%r8,1), %rax
	ret
	.cfi_endproc
.size tmz_check_tail_merge, .-tmz_check_tail_merge

.section .text.tmz_tls_sum_and_mutate
.globl tmz_tls_sum_and_mutate
.type tmz_tls_sum_and_mutate, @function
tmz_tls_sum_and_mutate:
	.cfi_startproc
	endbr64
	movq %rdi, %r10
	data16 leaq tls_gd_var@TLSGD(%rip), %rdi
	.word 0x6666
	rex64 call __tls_get_addr@PLT
	addq %r10, (%rax)
	movq (%rax), %r8
	leaq tls_ld_var@TLSLD(%rip), %rdi
	call __tls_get_addr@PLT
	movq tls_ld_var@DTPOFF(%rax), %r9
	movq %fs:0, %rcx
	addq tls_ie_var@GOTTPOFF(%rip), %rcx
	movq (%rcx), %rax
	addq %r8, %rax
	addq %r9, %rax
	ret
	.cfi_endproc
.size tmz_tls_sum_and_mutate, .-tmz_tls_sum_and_mutate

.section .text.tmz_got_target
.globl tmz_got_target
.type tmz_got_target, @function
tmz_got_target:
	.cfi_startproc
	endbr64
	leaq 10(%rdi,%rdi,2), %rax
	ret
	.cfi_endproc
.size tmz_got_target, .-tmz_got_target

.section .text.tmz_got_tail
.globl tmz_got_tail
.type tmz_got_tail, @function
tmz_got_tail:
	.cfi_startproc
	endbr64
	leaq 5(%rdi), %rax
	ret
	.cfi_endproc
.size tmz_got_tail, .-tmz_got_tail

.section .text.tmz_got_caller
.globl tmz_got_caller
.type tmz_got_caller, @function
tmz_got_caller:
	.cfi_startproc
	endbr64
	call *tmz_got_target@GOTPCREL(%rip)
	movq tmz_got_target@GOTPCREL(%rip), %rcx
	testq %rcx, %rcx
	movq %rax, %rdi
	jmp *tmz_got_tail@GOTPCREL(%rip)
	.cfi_endproc
.size tmz_got_caller, .-tmz_got_caller

.section .text.tmz_fn_ptrs_distinct
.globl tmz_fn_ptrs_distinct
.type tmz_fn_ptrs_distinct, @function
tmz_fn_ptrs_distinct:
	.cfi_startproc
	endbr64
	xorl %eax, %eax
	cmpq %rsi, %rdi
	setne %al
	ret
	.cfi_endproc
.size tmz_fn_ptrs_distinct, .-tmz_fn_ptrs_distinct

.section .note.GNU-stack,"",@progbits
