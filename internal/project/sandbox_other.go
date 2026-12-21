//go:build !linux

package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
)

// QueryLandlockABI always returns (0, false) on non-Linux operating systems.
func QueryLandlockABI() (int, bool) {
	return 0, false
}

// RunSandboxed executes binPath with filtered environment variables on non-Linux hosts.
func RunSandboxed(
	ctx context.Context,
	binPath, workDir string,
	env []string,
	policy SandboxPolicy,
) (SandboxExecResult, error) {
	report := SandboxReport{
		NoNewPrivsActive:   false,
		LandlockSupported:  false,
		LandlockActive:     false,
		LandlockABIVersion: 0,
		SeccompActive:      false,
		DeniedSyscalls:     0,
		Diagnostics:        []string{"landlock and seccomp-bpf are Linux-only; running with env isolation"},
	}

	if policy.StrictLandlock || policy.StrictSeccomp {
		return SandboxExecResult{
			Stdout: "", Stderr: "", ExitCode: -1, Report: report,
		}, fmt.Errorf("%w: Linux kernel required for Landlock/seccomp-bpf", ErrSandboxUnavailable)
	}

	if policy.Timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, policy.Timeout)
		defer cancel()
	}

	var (
		stdoutBuf bytes.Buffer
		stderrBuf bytes.Buffer
		cmd       exec.Cmd
	)

	cmd.Path = binPath
	cmd.Args = []string{binPath}
	cmd.Dir = workDir
	cmd.Env = env
	cmd.Stdout = &stdoutBuf
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return SandboxExecResult{
			Stdout: "", Stderr: "", ExitCode: -1, Report: report,
		}, fmt.Errorf("start %q: %w", binPath, err)
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		exitCode := -1
		if exitErr, ok := errors.AsType[*exec.ExitError](waitErr); ok {
			exitCode = exitErr.ExitCode()
		}

		return SandboxExecResult{
			Stdout: stdoutBuf.String(), Stderr: stderrBuf.String(), ExitCode: exitCode, Report: report,
		}, fmt.Errorf("%w: exit code %d: %w", ErrBuildScriptFailed, exitCode, waitErr)
	}

	return SandboxExecResult{
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		ExitCode: 0,
		Report:   report,
	}, nil
}
