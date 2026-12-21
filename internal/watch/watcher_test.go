package watch_test

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/temzunari/temzunari/internal/watch"
)

func TestWatchDetectsTemzunariFileModification(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	filePath := filepath.Join(dir, "main.tmznr")

	writeErr := os.WriteFile(filePath, []byte("function main() {}\n"), 0o600)
	if writeErr != nil {
		t.Fatalf("write initial file: %v", writeErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var count atomic.Int32

	done := make(chan error, 1)

	go func() {
		done <- watch.Watch(ctx, dir, func() {
			if count.Add(1) >= 2 {
				cancel()
			}
		})
	}()

	time.Sleep(150 * time.Millisecond)

	editErr := os.WriteFile(filePath, []byte("function main() { /* edited */ }\n"), 0o600)
	if editErr != nil {
		t.Fatalf("modify file: %v", editErr)
	}

	err := <-done
	if err != nil {
		t.Fatalf("Watch returned error: %v", err)
	}

	if count.Load() < 2 {
		t.Fatalf("expected at least 2 watch callbacks (initial + change), got %d", count.Load())
	}
}

func TestWatchDetectsNewSubdirectoryAndNestedFileChanges(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	var count atomic.Int32

	initialDone := make(chan struct{})
	done := make(chan error, 1)

	go func() {
		done <- watch.Watch(ctx, dir, func() {
			cur := count.Add(1)
			if cur == 1 {
				close(initialDone)
			}

			if cur >= 2 {
				cancel()
			}
		})
	}()

	<-initialDone

	// Create a brand new nested subdirectory AFTER Watch has already started.
	subDir := filepath.Join(dir, "sub", "deep")

	mkErr := os.MkdirAll(subDir, 0o750)
	if mkErr != nil {
		t.Fatalf("mkdir nested subdir: %v", mkErr)
	}

	// Allow inotify loop to register the new directory watch independently of file creation.
	time.Sleep(180 * time.Millisecond)

	nestedFile := filepath.Join(subDir, "helper.tmznr")

	writeErr := os.WriteFile(nestedFile, []byte("public function ok(): Int32 { return 1i32; }\n"), 0o600)
	if writeErr != nil {
		t.Fatalf("write nested tmznr file: %v", writeErr)
	}

	err := <-done
	if err != nil {
		t.Fatalf("Watch returned error: %v", err)
	}

	if count.Load() < 2 {
		t.Fatalf("expected change event from file in newly created subdir, got %d callbacks", count.Load())
	}
}

func TestWatchDetectsAssemblyFiles(t *testing.T) {
	t.Parallel()

	for _, fileName := range []string{"kernel.s", "boot.asm"} {
		t.Run(fileName, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()

			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()

			var count atomic.Int32

			initialDone := make(chan struct{})
			done := make(chan error, 1)

			go func() {
				done <- watch.Watch(ctx, dir, func() {
					cur := count.Add(1)
					if cur == 1 {
						close(initialDone)
					}

					if cur >= 2 {
						cancel()
					}
				})
			}()

			<-initialDone

			asmPath := filepath.Join(dir, fileName)

			writeErr := os.WriteFile(asmPath, []byte(".text\nnop\n"), 0o600)
			if writeErr != nil {
				t.Fatalf("write %s: %v", fileName, writeErr)
			}

			err := <-done
			if err != nil {
				t.Fatalf("Watch returned error for %s: %v", fileName, err)
			}

			if count.Load() < 2 {
				t.Fatalf("expected change callback for %s, got %d", fileName, count.Load())
			}
		})
	}
}
