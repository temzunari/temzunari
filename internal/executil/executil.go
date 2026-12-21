// Package executil provides helpers for executing freshly written binaries
// without failing on transient Linux ETXTBSY ("text file busy") races caused
// by concurrent fork/exec calls inheriting write file descriptors
// (see https://github.com/golang/go/issues/22315).
package executil

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"
)

const (
	// maxRetryAttempts bounds total start attempts (initial attempt + 6 retries,
	// sleeping 5ms + 10ms + 20ms + 40ms + 80ms + 160ms = 315ms worst case).
	maxRetryAttempts  = 7
	initialRetryDelay = 5 * time.Millisecond
)

// RetryTextFileBusy executes action and retries with exponential backoff only
// when action returns syscall.ETXTBSY. Any other error is returned immediately.
func RetryTextFileBusy(ctx context.Context, action func() error) error {
	var lastErr error

	for attempt := range maxRetryAttempts {
		ctxErr := ctx.Err()
		if ctxErr != nil {
			return fmt.Errorf("context canceled before retry: %w", ctxErr)
		}

		err := action()
		if err == nil {
			return nil
		}

		if !errors.Is(err, syscall.ETXTBSY) {
			return err
		}

		lastErr = err

		if attempt == maxRetryAttempts-1 {
			break
		}

		waitErr := sleepWithContext(ctx, initialRetryDelay<<attempt)
		if waitErr != nil {
			return waitErr
		}
	}

	return fmt.Errorf("text file busy after %d attempts: %w", maxRetryAttempts, lastErr)
}

// Start creates and starts a command via buildCmd, retrying transient
// syscall.ETXTBSY failures.
func Start(ctx context.Context, buildCmd func() *exec.Cmd) (*exec.Cmd, error) {
	var started *exec.Cmd

	err := RetryTextFileBusy(ctx, func() error {
		cmd := buildCmd()

		startErr := cmd.Start()
		if startErr != nil {
			return fmt.Errorf("start command: %w", startErr)
		}

		started = cmd

		return nil
	})
	if err != nil {
		return nil, err
	}

	return started, nil
}

// Run creates and runs a command via buildCmd, retrying transient
// syscall.ETXTBSY start failures.
func Run(ctx context.Context, buildCmd func() *exec.Cmd) error {
	return RetryTextFileBusy(ctx, func() error {
		runErr := buildCmd().Run()
		if runErr != nil {
			return fmt.Errorf("run command: %w", runErr)
		}

		return nil
	})
}

// Output creates and runs a command via buildCmd and returns its standard
// output, retrying transient syscall.ETXTBSY start failures.
func Output(ctx context.Context, buildCmd func() *exec.Cmd) ([]byte, error) {
	var out []byte

	err := RetryTextFileBusy(ctx, func() error {
		var runErr error

		out, runErr = buildCmd().Output()
		if runErr != nil {
			return fmt.Errorf("command output: %w", runErr)
		}

		return nil
	})

	return out, err
}

// CombinedOutput creates and runs a command via buildCmd and returns its
// combined standard output and standard error, retrying transient
// syscall.ETXTBSY start failures.
func CombinedOutput(ctx context.Context, buildCmd func() *exec.Cmd) ([]byte, error) {
	var out []byte

	err := RetryTextFileBusy(ctx, func() error {
		var runErr error

		out, runErr = buildCmd().CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("command combined output: %w", runErr)
		}

		return nil
	})

	return out, err
}

func sleepWithContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return fmt.Errorf("wait for retry backoff: %w", ctx.Err())
	case <-timer.C:
		return nil
	}
}
