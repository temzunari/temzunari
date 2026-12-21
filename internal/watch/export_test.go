//go:build linux

package watch

// WrapInotifyAddWatchErrorForTest exposes wrapInotifyAddWatchError to package watch_test.
func WrapInotifyAddWatchErrorForTest(path string, err error) error {
	return wrapInotifyAddWatchError(path, err)
}
