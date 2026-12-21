//go:build !linux

package watch

import (
	"context"
	"io/fs"
	"path/filepath"
	"time"
)

const pollInterval = 250 * time.Millisecond

// Watch monitors rootDir via lightweight mtime polling on non-Linux platforms.
func Watch(ctx context.Context, rootDir string, onChange func()) error {
	prev := snapshotMtimes(rootDir)
	onChange()

	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			curr := snapshotMtimes(rootDir)
			if !mtimesEqual(prev, curr) {
				prev = curr

				onChange()
			}
		}
	}
}

func snapshotMtimes(rootDir string) map[string]int64 {
	res := make(map[string]int64)

	_ = filepath.WalkDir(rootDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}

		if entry.IsDir() {
			if isIgnoredDir(entry.Name()) {
				return filepath.SkipDir
			}

			return nil
		}

		if isWatchedFile(entry.Name()) {
			if info, infoErr := entry.Info(); infoErr == nil {
				res[path] = info.ModTime().UnixNano()
			}
		}

		return nil
	})

	return res
}

func mtimesEqual(left, right map[string]int64) bool {
	if len(left) != len(right) {
		return false
	}

	for key, val := range left {
		if right[key] != val {
			return false
		}
	}

	return true
}
