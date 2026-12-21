//go:build linux

package watch_test

import (
	"errors"
	"syscall"
	"testing"

	"github.com/temzunari/temzunari/internal/watch"
)

func TestWrapInotifyAddWatchErrorENOSPC(t *testing.T) {
	t.Parallel()

	err := watch.WrapInotifyAddWatchErrorForTest("/tmp/demo", syscall.ENOSPC)
	if !errors.Is(err, watch.ErrWatchLimitExceeded) {
		t.Fatalf("expected ErrWatchLimitExceeded for ENOSPC, got %v", err)
	}

	enoentErr := watch.WrapInotifyAddWatchErrorForTest("/tmp/gone", syscall.ENOENT)
	if enoentErr != nil {
		t.Fatalf("expected nil for transient ENOENT, got %v", enoentErr)
	}

	eaccesErr := watch.WrapInotifyAddWatchErrorForTest("/tmp/denied", syscall.EACCES)
	if eaccesErr == nil {
		t.Fatal("expected error for EACCES, got nil")
	}
}
