//go:build linux

package project

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"syscall"
)

// Linux kernel Landlock LSM & seccomp-bpf UAPI constants (x86-64).
// Primary sources:
//   - Linux Kernel Documentation: Documentation/userspace-api/landlock.rst
//   - Linux Kernel UAPI headers: <linux/landlock.h>, <linux/seccomp.h>, <linux/filter.h>, <linux/audit.h>
const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	prSetSeccomp    = 22
	prSetNoNewPrivs = 38

	seccompModeFilter = 2

	landlockCreateRulesetVersion = 1 << 0
	landlockRulePathBeneath      = 1

	landlockAccessFSExecute    = uint64(1) << 0
	landlockAccessFSWriteFile  = uint64(1) << 1
	landlockAccessFSReadFile   = uint64(1) << 2
	landlockAccessFSReadDir    = uint64(1) << 3
	landlockAccessFSRemoveDir  = uint64(1) << 4
	landlockAccessFSRemoveFile = uint64(1) << 5
	landlockAccessFSMakeChar   = uint64(1) << 6
	landlockAccessFSMakeDir    = uint64(1) << 7
	landlockAccessFSMakeReg    = uint64(1) << 8
	landlockAccessFSMakeSock   = uint64(1) << 9
	landlockAccessFSMakeFIFO   = uint64(1) << 10
	landlockAccessFSMakeBlock  = uint64(1) << 11
	landlockAccessFSMakeSym    = uint64(1) << 12
	landlockAccessFSRefer      = uint64(1) << 13
	landlockAccessFSTruncate   = uint64(1) << 14
	landlockAccessFSIoctlDev   = uint64(1) << 15

	landlockAccessNetBindTCP    = uint64(1) << 0
	landlockAccessNetConnectTCP = uint64(1) << 1

	landlockABIV2 = 2
	landlockABIV3 = 3
	landlockABIV4 = 4
	landlockABIV5 = 5

	landlockRulesetAttrV1Size  = 8
	landlockRulesetAttrV4Size  = 16
	landlockPathBeneathAttrLen = 12

	openFlagPath = 0x200000 // O_PATH on Linux x86-64

	auditArchX86_64 = uint32(0xc000003e) // EM_X86_64 | __AUDIT_ARCH_64BIT | __AUDIT_ARCH_LE

	seccompDataNROffset   = 0
	seccompDataArchOffset = 4

	seccompRetKillProcess = uint32(0x80000000)
	seccompRetErrno       = uint32(0x00050000)
	seccompRetAllow       = uint32(0x7fff0000)

	sockFprogSizeBytes = 16
	sockFprogPtrOffset = 8

	// Additional Linux x86-64 syscall numbers not defined in Go's legacy syscall package.
	sysSetns        = 308
	sysFinitModule  = 313
	sysBPF          = 321
	sysIOUringSetup = 425
	sysMountSetattr = 442
)

// QueryLandlockABI probes the running Linux kernel for the highest supported Landlock ABI version.
func QueryLandlockABI() (int, bool) {
	abi, _, errno := syscall.Syscall(
		sysLandlockCreateRuleset,
		0,
		0,
		landlockCreateRulesetVersion,
	)
	if errno != 0 {
		return 0, false
	}

	return int(abi), true
}

func landlockHandledAccessForABI(abi int) (uint64, uint64, uintptr) {
	fsMask := landlockAccessFSExecute |
		landlockAccessFSWriteFile |
		landlockAccessFSReadFile |
		landlockAccessFSReadDir |
		landlockAccessFSRemoveDir |
		landlockAccessFSRemoveFile |
		landlockAccessFSMakeChar |
		landlockAccessFSMakeDir |
		landlockAccessFSMakeReg |
		landlockAccessFSMakeSock |
		landlockAccessFSMakeFIFO |
		landlockAccessFSMakeBlock |
		landlockAccessFSMakeSym

	if abi >= landlockABIV2 {
		fsMask |= landlockAccessFSRefer
	}

	if abi >= landlockABIV3 {
		fsMask |= landlockAccessFSTruncate
	}

	if abi >= landlockABIV5 {
		fsMask |= landlockAccessFSIoctlDev
	}

	var netMask uint64

	attrSize := uintptr(landlockRulesetAttrV1Size)

	if abi >= landlockABIV4 {
		netMask = landlockAccessNetBindTCP | landlockAccessNetConnectTCP
		attrSize = uintptr(landlockRulesetAttrV4Size)
	}

	return fsMask, netMask, attrSize
}

func landlockFileOnlyMask() uint64 {
	return landlockAccessFSExecute |
		landlockAccessFSWriteFile |
		landlockAccessFSReadFile |
		landlockAccessFSTruncate |
		landlockAccessFSIoctlDev
}

const (
	x32SyscallBit           = uint32(0x40000000)
	sysOpenByHandleAt       = uint32(304)
	sysProcessVMReadv       = uint32(310)
	sysProcessVMWritev      = uint32(311)
	sysMemfdCreate          = uint32(319)
	sysExecveat             = uint32(322)
	maxSandboxOutputBytes   = 16 << 20 // 16 MiB cap per stream to prevent OOM DoS
)

// DeniedSyscallsForPolicy returns the x86-64 syscall numbers blocked with EPERM by seccomp-bpf.
func DeniedSyscallsForPolicy(policy SandboxPolicy) []uint32 {
	denied := []uint32{
		syscall.SYS_PTRACE,
		syscall.SYS_MOUNT,
		syscall.SYS_UMOUNT2,
		sysMountSetattr,
		syscall.SYS_PIVOT_ROOT,
		syscall.SYS_CHROOT,
		syscall.SYS_REBOOT,
		syscall.SYS_KEXEC_LOAD,
		syscall.SYS_INIT_MODULE,
		sysFinitModule,
		sysBPF,
		sysIOUringSetup,
		sysOpenByHandleAt,
		sysProcessVMReadv,
		sysProcessVMWritev,
		sysMemfdCreate,
		sysExecveat,
		syscall.SYS_SETUID,
		syscall.SYS_SETGID,
		syscall.SYS_SETREUID,
		syscall.SYS_SETREGID,
		syscall.SYS_SETRESUID,
		syscall.SYS_SETRESGID,
		syscall.SYS_UNSHARE,
		sysSetns,
		syscall.SYS_SWAPON,
		syscall.SYS_SWAPOFF,
		syscall.SYS_SETHOSTNAME,
		syscall.SYS_SETDOMAINNAME,
	}

	if !policy.AllowNetwork {
		denied = append(denied,
			syscall.SYS_SOCKET,
			syscall.SYS_SOCKETPAIR,
			syscall.SYS_CONNECT,
			syscall.SYS_BIND,
			syscall.SYS_LISTEN,
			syscall.SYS_ACCEPT,
			syscall.SYS_ACCEPT4,
			syscall.SYS_SENDTO,
			syscall.SYS_RECVFROM,
		)
	}

	return denied
}

func seccompBPFHeader() []syscall.SockFilter {
	return []syscall.SockFilter{
		{
			Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS,
			Jt:   0, Jf: 0,
			K: seccompDataArchOffset,
		},
		{
			Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K,
			Jt:   1, Jf: 0,
			K: auditArchX86_64,
		},
		{
			Code: syscall.BPF_RET | syscall.BPF_K,
			Jt:   0, Jf: 0,
			K: seccompRetKillProcess,
		},
		{
			Code: syscall.BPF_LD | syscall.BPF_W | syscall.BPF_ABS,
			Jt:   0, Jf: 0,
			K: seccompDataNROffset,
		},
		{
			Code: syscall.BPF_JMP | syscall.BPF_JGE | syscall.BPF_K,
			Jt:   0, Jf: 1,
			K: x32SyscallBit,
		},
		{
			Code: syscall.BPF_RET | syscall.BPF_K,
			Jt:   0, Jf: 0,
			K: seccompRetKillProcess,
		},
	}
}

// BuildSeccompBPFProgram compiles policy into a Linux cBPF seccomp filter program for x86-64.
func BuildSeccompBPFProgram(policy SandboxPolicy) []syscall.SockFilter {
	denied := DeniedSyscallsForPolicy(policy)
	header := seccompBPFHeader()

	const footerInsns = 2

	prog := make([]syscall.SockFilter, 0, len(header)+len(denied)+footerInsns)
	prog = append(prog, header...)

	totalDenied := len(denied)
	for idx, syscallNum := range denied {
		// Jump target is the ERRNO return instruction, located (totalDenied - idx) instructions ahead.
		jumpTrue := totalDenied - idx
		prog = append(prog, syscall.SockFilter{
			Code: syscall.BPF_JMP | syscall.BPF_JEQ | syscall.BPF_K,
			Jt:   clampJumpByte(jumpTrue),
			Jf:   0,
			K:    syscallNum,
		})
	}

	prog = append(prog,
		syscall.SockFilter{
			Code: syscall.BPF_RET | syscall.BPF_K,
			Jt:   0, Jf: 0,
			K: seccompRetAllow,
		},
		syscall.SockFilter{
			Code: syscall.BPF_RET | syscall.BPF_K,
			Jt:   0, Jf: 0,
			K: seccompRetErrno | uint32(syscall.EPERM),
		},
	)

	return prog
}

func clampJumpByte(offset int) uint8 {
	const maxUint8 = 255

	if offset <= 0 {
		return 0
	}

	if offset > maxUint8 {
		return maxUint8
	}

	return uint8(offset)
}

type sandboxLaunchOutcome struct {
	report SandboxReport
	err    error
}

// RunSandboxed executes binPath inside a dedicated locked OS thread configured with
// PR_SET_NO_NEW_PRIVS, Linux Landlock LSM, and seccomp-bpf before spawning the child.
// Because the locked goroutine exits without unlocking its OS thread, the Go runtime
// terminates the restricted thread cleanly while keeping the parent compiler unrestricted.
func RunSandboxed(
	ctx context.Context,
	binPath, workDir string,
	env []string,
	policy SandboxPolicy,
) (SandboxExecResult, error) {
	if policy.Timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, policy.Timeout)
		defer cancel()
	}

	devNull, err := os.Open(os.DevNull)
	if err != nil {
		return SandboxExecResult{}, fmt.Errorf("open %s for sandboxed stdin: %w", os.DevNull, err)
	}

	defer func() { _ = devNull.Close() }()

	stdoutBuf := &cappedBuffer{buf: bytes.Buffer{}, limit: maxSandboxOutputBytes}
	stderrBuf := &cappedBuffer{buf: bytes.Buffer{}, limit: maxSandboxOutputBytes}

	var cmd exec.Cmd

	cmd.Path = binPath
	cmd.Args = []string{binPath}
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdin = devNull
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf

	var procAttr syscall.SysProcAttr

	procAttr.Setpgid = true
	cmd.SysProcAttr = &procAttr

	outcomeCh := make(chan sandboxLaunchOutcome, 1)

	go launchOnSandboxedThread(&cmd, policy, outcomeCh)

	outcome := <-outcomeCh
	if outcome.err != nil {
		return SandboxExecResult{
			Stdout:   "",
			Stderr:   "",
			ExitCode: -1,
			Report:   outcome.report,
		}, outcome.err
	}

	return awaitSandboxedCommand(ctx, &cmd, stdoutBuf, stderrBuf, outcome.report)
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (cb *cappedBuffer) Write(data []byte) (int, error) {
	rem := cb.limit - cb.buf.Len()
	if rem > 0 {
		take := min(len(data), rem)
		_, _ = cb.buf.Write(data[:take])
	}

	return len(data), nil
}

func (cb *cappedBuffer) String() string {
	return cb.buf.String()
}

func launchOnSandboxedThread(cmd *exec.Cmd, policy SandboxPolicy, outcomeCh chan<- sandboxLaunchOutcome) {
	// Lock this goroutine to a dedicated OS thread and NEVER unlock it:
	// Go's runtime guarantees the thread is terminated upon goroutine exit,
	// so Landlock and seccomp-bpf restrictions never leak to the parent process.
	runtime.LockOSThread()

	report, err := applyThreadSandbox(policy)
	if err != nil {
		outcomeCh <- sandboxLaunchOutcome{report: report, err: err}

		return
	}

	startErr := cmd.Start()
	if startErr != nil {
		outcomeCh <- sandboxLaunchOutcome{
			report: report,
			err:    fmt.Errorf("start sandboxed %q: %w", cmd.Path, startErr),
		}

		return
	}

	outcomeCh <- sandboxLaunchOutcome{report: report, err: nil}
}

func awaitSandboxedCommand(
	ctx context.Context,
	cmd *exec.Cmd,
	stdoutBuf, stderrBuf *cappedBuffer,
	report SandboxReport,
) (SandboxExecResult, error) {
	waitDone := make(chan struct{})

	var waitErr error

	go func() {
		waitErr = cmd.Wait()

		close(waitDone)
	}()

	select {
	case <-waitDone:
	case <-ctx.Done():
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			_ = cmd.Process.Kill()
		}

		<-waitDone

		return SandboxExecResult{
			Stdout:   stdoutBuf.String(),
			Stderr:   stderrBuf.String(),
			ExitCode: -1,
			Report:   report,
		}, fmt.Errorf("%w: %w", ErrBuildScriptFailed, ctx.Err())
	}

	exitCode := 0

	if waitErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](waitErr); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = -1
		}

		return SandboxExecResult{
			Stdout:   stdoutBuf.String(),
			Stderr:   stderrBuf.String(),
			ExitCode: exitCode,
			Report:   report,
		}, fmt.Errorf("%w: exit code %d: %w", ErrBuildScriptFailed, exitCode, waitErr)
	}

	return SandboxExecResult{
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		ExitCode: exitCode,
		Report:   report,
	}, nil
}

func applyThreadSandbox(policy SandboxPolicy) (SandboxReport, error) {
	report := SandboxReport{
		NoNewPrivsActive:   false,
		LandlockSupported:  false,
		LandlockActive:     false,
		LandlockABIVersion: 0,
		SeccompActive:      false,
		DeniedSyscalls:     0,
		Diagnostics:        nil,
	}

	privErr := setNoNewPrivs()
	if privErr != nil {
		return report, privErr
	}

	report.NoNewPrivsActive = true

	landlockErr := applyLandlockToThread(policy, &report)
	if landlockErr != nil {
		return report, landlockErr
	}

	seccompErr := applySeccompToThread(policy, &report)
	if seccompErr != nil {
		return report, seccompErr
	}

	return report, nil
}

func setNoNewPrivs() error {
	_, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0)
	if errno != 0 {
		return fmt.Errorf("prctl(PR_SET_NO_NEW_PRIVS): %w", errno)
	}

	return nil
}

func applyLandlockToThread(policy SandboxPolicy, report *SandboxReport) error {
	abi, supported := QueryLandlockABI()
	report.LandlockSupported = supported
	report.LandlockABIVersion = abi

	if !supported {
		msg := "landlock LSM unavailable on running kernel; continuing with seccomp-bpf + env isolation"
		report.Diagnostics = append(report.Diagnostics, msg)

		if policy.StrictLandlock {
			return fmt.Errorf("%w: landlock LSM not supported by kernel", ErrSandboxUnavailable)
		}

		return nil
	}

	rulesetFD, fsMask, err := createLandlockRuleset(abi, policy.AllowNetwork)
	if err != nil {
		return err
	}

	defer func() { _ = syscall.Close(rulesetFD) }()

	ruleErr := populateLandlockRules(rulesetFD, fsMask, policy)
	if ruleErr != nil {
		return ruleErr
	}

	_, _, restrictErrno := syscall.Syscall(sysLandlockRestrictSelf, uintptr(rulesetFD), 0, 0)
	if restrictErrno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", restrictErrno)
	}

	report.LandlockActive = true

	return nil
}

func createLandlockRuleset(abi int, allowNetwork bool) (int, uint64, error) {
	fsMask, netMask, attrSize := landlockHandledAccessForABI(abi)
	if allowNetwork {
		netMask = 0
	}

	var attrBuf [landlockRulesetAttrV4Size]byte

	binary.LittleEndian.PutUint64(attrBuf[0:8], fsMask)
	binary.LittleEndian.PutUint64(attrBuf[8:16], netMask)

	var pinner runtime.Pinner

	pinner.Pin(&attrBuf[0])
	defer pinner.Unpin()

	attrPtr := reflect.ValueOf(&attrBuf[0]).Pointer()

	fdRaw, _, errno := syscall.Syscall(sysLandlockCreateRuleset, attrPtr, attrSize, 0)

	runtime.KeepAlive(&attrBuf)

	if errno != 0 {
		return -1, 0, fmt.Errorf("landlock_create_ruleset: %w", errno)
	}

	return int(fdRaw), fsMask, nil
}

func populateLandlockRules(rulesetFD int, handledFS uint64, policy SandboxPolicy) error {
	readAccess := (landlockAccessFSReadFile | landlockAccessFSReadDir) & handledFS
	execAccess := (landlockAccessFSReadFile | landlockAccessFSExecute) & handledFS
	rwAccess := (landlockAccessFSReadFile |
		landlockAccessFSReadDir |
		landlockAccessFSWriteFile |
		landlockAccessFSMakeReg |
		landlockAccessFSMakeDir |
		landlockAccessFSRemoveFile |
		landlockAccessFSRemoveDir |
		landlockAccessFSTruncate) & handledFS

	for _, path := range policy.ReadOnlyPaths {
		err := addLandlockPathRule(rulesetFD, path, readAccess)
		if err != nil {
			return err
		}
	}

	for _, path := range policy.ReadWritePaths {
		err := addLandlockPathRule(rulesetFD, path, rwAccess)
		if err != nil {
			return err
		}
	}

	for _, path := range policy.ExecPaths {
		err := addLandlockPathRule(rulesetFD, path, execAccess)
		if err != nil {
			return err
		}
	}

	return nil
}

func addLandlockPathRule(rulesetFD int, targetPath string, access uint64) error {
	if targetPath == "" || access == 0 {
		return nil
	}

	info, statErr := os.Stat(targetPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil
		}

		return fmt.Errorf("stat landlock path %q: %w", targetPath, statErr)
	}

	effectiveAccess := access
	if !info.IsDir() {
		effectiveAccess &= landlockFileOnlyMask()
		if effectiveAccess == 0 {
			return nil
		}
	}

	pathFD, openErr := syscall.Open(targetPath, openFlagPath|syscall.O_CLOEXEC, 0)
	if openErr != nil {
		return fmt.Errorf("open landlock path %q: %w", targetPath, openErr)
	}

	defer func() { _ = syscall.Close(pathFD) }()

	return landlockAddPathBeneathSyscall(rulesetFD, pathFD, effectiveAccess, targetPath)
}

func landlockAddPathBeneathSyscall(rulesetFD, pathFD int, access uint64, targetPath string) error {
	if pathFD < 0 || pathFD > math.MaxInt32 {
		return fmt.Errorf("%w: invalid landlock fd for %q", ErrSandboxUnavailable, targetPath)
	}

	var ruleBuf [landlockPathBeneathAttrLen]byte

	binary.LittleEndian.PutUint64(ruleBuf[0:8], access)
	putLittleEndianInt32(ruleBuf[8:12], pathFD)

	var pinner runtime.Pinner

	pinner.Pin(&ruleBuf[0])
	defer pinner.Unpin()

	rulePtr := reflect.ValueOf(&ruleBuf[0]).Pointer()

	_, _, errno := syscall.Syscall6(
		sysLandlockAddRule,
		uintptr(rulesetFD),
		landlockRulePathBeneath,
		rulePtr,
		0, 0, 0,
	)

	runtime.KeepAlive(&ruleBuf)

	if errno != 0 {
		return fmt.Errorf("landlock_add_rule %q: %w", targetPath, errno)
	}

	return nil
}

func putLittleEndianInt32(dst []byte, val int) {
	const (
		byteMask   = 0xff
		shiftByte1 = 8
		shiftByte2 = 16
		shiftByte3 = 24
	)

	dst[0] = byte(val & byteMask)
	dst[1] = byte((val >> shiftByte1) & byteMask)
	dst[2] = byte((val >> shiftByte2) & byteMask)
	dst[3] = byte((val >> shiftByte3) & byteMask)
}

func putLittleEndianUint16(dst []byte, val int) {
	const (
		byteMask   = 0xff
		shiftByte1 = 8
	)

	dst[0] = byte(val & byteMask)
	dst[1] = byte((val >> shiftByte1) & byteMask)
}

func applySeccompToThread(policy SandboxPolicy, report *SandboxReport) error {
	if runtime.GOARCH != "amd64" {
		report.Diagnostics = append(report.Diagnostics, "seccomp-bpf x86-64 filter skipped on non-amd64 host")

		return nil
	}

	filters := BuildSeccompBPFProgram(policy)
	denied := DeniedSyscallsForPolicy(policy)

	if len(filters) == 0 || len(filters) > math.MaxUint16 {
		return fmt.Errorf("%w: invalid seccomp filter length %d", ErrSandboxUnavailable, len(filters))
	}

	var pinner runtime.Pinner

	pinner.Pin(&filters[0])
	defer pinner.Unpin()

	filterPtr := reflect.ValueOf(&filters[0]).Pointer()

	var fprogBuf [sockFprogSizeBytes]byte

	putLittleEndianUint16(fprogBuf[0:2], len(filters))
	binary.LittleEndian.PutUint64(fprogBuf[sockFprogPtrOffset:sockFprogSizeBytes], uint64(filterPtr))

	pinner.Pin(&fprogBuf[0])

	fprogPtr := reflect.ValueOf(&fprogBuf[0]).Pointer()

	_, _, errno := syscall.Syscall6(
		syscall.SYS_PRCTL,
		prSetSeccomp,
		seccompModeFilter,
		fprogPtr,
		0, 0, 0,
	)

	runtime.KeepAlive(filters)
	runtime.KeepAlive(&fprogBuf)

	if errno != 0 {
		if errors.Is(errno, syscall.ENOSYS) || errors.Is(errno, syscall.EINVAL) {
			report.Diagnostics = append(report.Diagnostics, "seccomp-bpf unavailable on running kernel")

			if policy.StrictSeccomp {
				return fmt.Errorf("%w: seccomp-bpf: %w", ErrSandboxUnavailable, errno)
			}

			return nil
		}

		return fmt.Errorf("prctl(PR_SET_SECCOMP): %w", errno)
	}

	report.SeccompActive = true
	report.DeniedSyscalls = len(denied)

	return nil
}
