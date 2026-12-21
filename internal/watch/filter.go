// Package watch implements zero-dependency file watching for `--watch` mode using
// Linux `syscall.InotifyInit1` on Linux and lightweight polling on other OSes.
package watch

import (
	"errors"
	"strings"
)

// ErrWatchLimitExceeded indicates the OS inotify watch limit (ENOSPC) was reached.
var ErrWatchLimitExceeded = errors.New(
	"inotify watch limit reached (ENOSPC): increase fs.inotify.max_user_watches",
)

// isWatchedFile reports whether name is a source, assembly, or manifest file that triggers rebuilds.
func isWatchedFile(name string) bool {
	return name == "temzunari.toml" ||
		strings.HasSuffix(name, ".tmznr") ||
		strings.HasSuffix(name, ".s") ||
		strings.HasSuffix(name, ".asm")
}

// isIgnoredDir reports whether a directory basename should be skipped from recursive watching.
func isIgnoredDir(name string) bool {
	return name == ".git" || name == "vendor" || name == "target"
}
