//go:build linux

package watch

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	inotifyBufSize   = 4096
	watchDebounce    = 80 * time.Millisecond
	inotifyPollSlice = 50 * time.Millisecond
	inotifyWatchMask = syscall.IN_MODIFY | syscall.IN_CLOSE_WRITE |
		syscall.IN_CREATE | syscall.IN_DELETE | syscall.IN_MOVED_TO | syscall.IN_MOVED_FROM
	inotifyEventMaskOffset = 4
	inotifyEventMaskEnd    = 8
	inotifyEventLenOffset  = 12
	inotifyEventLenEnd     = 16
	inotifyEventWdOffset   = 0
	inotifyEventWdEnd      = 4
)

type linuxWatcher struct {
	fd      int
	wdToDir map[int64]string
}

// Watch monitors rootDir recursively for `.tmznr`, `.s`, `.asm`, and `temzunari.toml` changes
// using Linux inotify and invokes onChange (debounced) whenever a relevant file changes,
// until ctx is canceled.
func Watch(ctx context.Context, rootDir string, onChange func()) error {
	inotifyFD, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return fmt.Errorf("inotify_init1: %w", err)
	}

	defer func() { _ = syscall.Close(inotifyFD) }()

	watcher := &linuxWatcher{
		fd:      inotifyFD,
		wdToDir: make(map[int64]string),
	}

	_, err = watcher.addRecursiveWatches(rootDir)
	if err != nil {
		return err
	}

	onChange()

	return watcher.eventLoop(ctx, onChange)
}

func (watcher *linuxWatcher) eventLoop(ctx context.Context, onChange func()) error {
	buf := make([]byte, inotifyBufSize)
	ticker := time.NewTicker(inotifyPollSlice)

	defer ticker.Stop()

	var (
		dirty     bool
		lastEvent time.Time
	)

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			matched, readErr := watcher.readInotifyEvents(buf)
			if readErr != nil {
				return readErr
			}

			if matched {
				dirty = true
				lastEvent = time.Now()
			}

			if dirty && time.Since(lastEvent) >= watchDebounce {
				dirty = false

				onChange()
			}
		}
	}
}

func (watcher *linuxWatcher) addRecursiveWatches(rootDir string) (bool, error) {
	hasWatchedFile := false

	err := filepath.WalkDir(rootDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}

			return walkErr
		}

		if !entry.IsDir() {
			if isWatchedFile(entry.Name()) {
				hasWatchedFile = true
			}

			return nil
		}

		if isIgnoredDir(entry.Name()) {
			return filepath.SkipDir
		}

		watchDesc, addErr := syscall.InotifyAddWatch(watcher.fd, path, inotifyWatchMask)
		if addErr != nil {
			return wrapInotifyAddWatchError(path, addErr)
		}

		if watchDesc >= 0 {
			watcher.wdToDir[int64(watchDesc)] = path
		}

		return nil
	})
	if err != nil {
		return hasWatchedFile, fmt.Errorf("watch dir %q: %w", rootDir, err)
	}

	return hasWatchedFile, nil
}

// wrapInotifyAddWatchError classifies inotify_add_watch errors, reporting ENOSPC explicitly
// and ignoring transient ENOENT/ENOTDIR when a directory disappears mid-walk.
func wrapInotifyAddWatchError(path string, err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return fmt.Errorf("%w: %q: %w", ErrWatchLimitExceeded, path, err)
	}

	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
		return nil
	}

	return fmt.Errorf("inotify_add_watch %q: %w", path, err)
}

func (watcher *linuxWatcher) readInotifyEvents(buf []byte) (bool, error) {
	matched := false

	for {
		bytesRead, err := syscall.Read(watcher.fd, buf)
		if err != nil {
			if errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EWOULDBLOCK) {
				return matched, nil
			}

			return matched, fmt.Errorf("read inotify events: %w", err)
		}

		if bytesRead <= 0 {
			return matched, nil
		}

		eventMatched, procErr := watcher.processEventBuffer(buf[:bytesRead])
		if procErr != nil {
			return matched, procErr
		}

		if eventMatched {
			matched = true
		}
	}
}

func (watcher *linuxWatcher) processEventBuffer(data []byte) (bool, error) {
	matched := false
	offset := 0

	for offset+syscall.SizeofInotifyEvent <= len(data) {
		watchDesc := int64(binary.LittleEndian.Uint32(data[offset+inotifyEventWdOffset : offset+inotifyEventWdEnd]))
		mask := binary.LittleEndian.Uint32(data[offset+inotifyEventMaskOffset : offset+inotifyEventMaskEnd])
		nameLen := int(binary.LittleEndian.Uint32(data[offset+inotifyEventLenOffset : offset+inotifyEventLenEnd]))
		nameStart := offset + syscall.SizeofInotifyEvent
		nameEnd := min(nameStart+nameLen, len(data))
		name := strings.TrimRight(string(data[nameStart:nameEnd]), "\x00")

		eventMatched, err := watcher.handleEvent(watchDesc, mask, name)
		if err != nil {
			return matched, err
		}

		if eventMatched {
			matched = true
		}

		offset = nameEnd
	}

	return matched, nil
}

func (watcher *linuxWatcher) handleEvent(watchDesc int64, mask uint32, name string) (bool, error) {
	if mask&syscall.IN_Q_OVERFLOW != 0 {
		return true, nil
	}

	if mask&syscall.IN_IGNORED != 0 {
		delete(watcher.wdToDir, watchDesc)

		return false, nil
	}

	if mask&syscall.IN_ISDIR != 0 {
		return watcher.handleDirEvent(watchDesc, mask, name)
	}

	return isWatchedFile(name), nil
}

func (watcher *linuxWatcher) handleDirEvent(watchDesc int64, mask uint32, name string) (bool, error) {
	if (mask&(syscall.IN_CREATE|syscall.IN_MOVED_TO)) == 0 || name == "" || isIgnoredDir(name) {
		return false, nil
	}

	parentDir, ok := watcher.wdToDir[watchDesc]
	if !ok {
		return false, nil
	}

	subDir := filepath.Join(parentDir, name)

	foundFiles, addErr := watcher.addRecursiveWatches(subDir)
	if addErr != nil {
		return false, addErr
	}

	return foundFiles, nil
}
