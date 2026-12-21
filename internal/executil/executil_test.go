package executil_test

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"testing"

	"github.com/temzunari/temzunari/internal/executil"
)

var errPermanentFailure = errors.New("permanent failure")

func TestRetryTextFileBusySucceedsAfterTransientErrors(t *testing.T) {
	t.Parallel()

	const failCount = 2

	attempts := 0

	err := executil.RetryTextFileBusy(t.Context(), func() error {
		attempts++
		if attempts <= failCount {
			return fmt.Errorf("transient start failure: %w", syscall.ETXTBSY)
		}

		return nil
	})
	if err != nil {
		t.Fatalf("RetryTextFileBusy() unexpected error: %v", err)
	}

	if attempts != failCount+1 {
		t.Fatalf("attempts = %d, want %d", attempts, failCount+1)
	}
}

func TestRetryTextFileBusyReturnsNonETXTBSYImmediately(t *testing.T) {
	t.Parallel()

	attempts := 0

	err := executil.RetryTextFileBusy(t.Context(), func() error {
		attempts++

		return errPermanentFailure
	})
	if !errors.Is(err, errPermanentFailure) {
		t.Fatalf("RetryTextFileBusy() err = %v, want %v", err, errPermanentFailure)
	}

	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1", attempts)
	}
}

func TestRetryTextFileBusyRespectsCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	attempts := 0

	err := executil.RetryTextFileBusy(ctx, func() error {
		attempts++

		return syscall.ETXTBSY
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RetryTextFileBusy() err = %v, want %v", err, context.Canceled)
	}

	if attempts != 0 {
		t.Fatalf("attempts = %d, want 0", attempts)
	}
}

func TestRunOutputAndStartHelpers(t *testing.T) {
	t.Parallel()

	truePath, lookErr := exec.LookPath("true")
	if lookErr != nil {
		t.Skip("true command not available in PATH")
	}

	runErr := executil.Run(t.Context(), func() *exec.Cmd {
		return exec.CommandContext(t.Context(), truePath)
	})
	if runErr != nil {
		t.Fatalf("Run(true) failed: %v", runErr)
	}

	out, outErr := executil.Output(t.Context(), func() *exec.Cmd {
		return exec.CommandContext(t.Context(), truePath)
	})
	if outErr != nil || len(out) != 0 {
		t.Fatalf("Output(true) = (%q, %v), want empty output and nil error", string(out), outErr)
	}

	combined, combErr := executil.CombinedOutput(t.Context(), func() *exec.Cmd {
		return exec.CommandContext(t.Context(), truePath)
	})
	if combErr != nil || len(combined) != 0 {
		t.Fatalf("CombinedOutput(true) = (%q, %v), want empty output and nil error", string(combined), combErr)
	}

	cmd, startErr := executil.Start(t.Context(), func() *exec.Cmd {
		return exec.CommandContext(t.Context(), truePath)
	})
	if startErr != nil {
		t.Fatalf("Start(true) failed: %v", startErr)
	}

	waitErr := cmd.Wait()
	if waitErr != nil {
		t.Fatalf("Wait(true) failed: %v", waitErr)
	}
}
