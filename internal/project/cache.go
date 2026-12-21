package project

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
)

const (
	cacheDirPerm   = 0o755
	cacheExecPerm  = 0o755
	minCacheKeyLen = 2
)

// ErrInvalidCacheKey indicates a build cache key is too short or contains unsafe path characters.
var ErrInvalidCacheKey = errors.New("invalid cache key")

// BuildCache implements a SHA-256 content-addressed disk cache for compiled Temzunari artifacts.
type BuildCache struct {
	dir    string
	hits   atomic.Int64
	misses atomic.Int64
}

// DefaultCacheDir resolves the default disk cache directory (`TEMZUNARI_CACHE_DIR` ->
// `$XDG_CACHE_HOME/temzunari` -> `~/.cache/temzunari` -> temp dir fallback).
func DefaultCacheDir() string {
	if env := os.Getenv("TEMZUNARI_CACHE_DIR"); env != "" {
		return env
	}

	if xdg := os.Getenv("XDG_CACHE_HOME"); xdg != "" {
		return filepath.Join(xdg, "temzunari")
	}

	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		return filepath.Join(home, ".cache", "temzunari")
	}

	return filepath.Join(os.TempDir(), "temzunari-cache")
}

// OpenBuildCache initializes a BuildCache rooted at dir (or DefaultCacheDir if empty).
func OpenBuildCache(dir string) *BuildCache {
	if dir == "" {
		dir = DefaultCacheDir()
	}

	return &BuildCache{
		dir:    dir,
		hits:   atomic.Int64{},
		misses: atomic.Int64{},
	}
}

// ComputeArtifactKey computes a deterministic SHA-256 cache key for a build invocation.
func ComputeArtifactKey(compilerVer, targetStr, modeStr, extraFlags string, fileHashes map[string]string) string {
	hasher := sha256.New()
	hasher.Write([]byte("temzunari-cache-v1\x00"))
	hasher.Write([]byte(compilerVer + "\x00" + targetStr + "\x00" + modeStr + "\x00" + extraFlags + "\x00"))

	keys := make([]string, 0, len(fileHashes))
	for k := range fileHashes {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	for _, k := range keys {
		hasher.Write([]byte(k + "=" + fileHashes[k] + "\x00"))
	}

	return hex.EncodeToString(hasher.Sum(nil))
}

func isValidCacheKey(key string) bool {
	if len(key) < minCacheKeyLen {
		return false
	}

	if strings.ContainsAny(key, `/\`) || key == ".." || strings.Contains(key, "..") {
		return false
	}

	return filepath.Base(key) == key
}

// ArtifactPath returns the cached binary path for key and whether it already exists on disk.
func (cache *BuildCache) ArtifactPath(key string) (string, bool) {
	if cache == nil || !isValidCacheKey(key) {
		return "", false
	}

	path := filepath.Join(cache.dir, "artifacts", key[:minCacheKeyLen], key)

	info, err := os.Stat(path)
	if err == nil && !info.IsDir() {
		cache.hits.Add(1)

		return path, true
	}

	cache.misses.Add(1)

	return path, false
}

// Store atomically copies builtBinaryPath into the disk cache under key and returns the cached path.
func (cache *BuildCache) Store(key, builtBinaryPath string) (string, error) {
	if cache == nil || key == "" {
		return builtBinaryPath, nil
	}

	if !isValidCacheKey(key) {
		return "", fmt.Errorf("%w: %q (must be at least %d safe characters)", ErrInvalidCacheKey, key, minCacheKeyLen)
	}

	destPath := filepath.Join(cache.dir, "artifacts", key[:minCacheKeyLen], key)

	mkErr := os.MkdirAll(filepath.Dir(destPath), cacheDirPerm)
	if mkErr != nil {
		return "", fmt.Errorf("create cache dir: %w", mkErr)
	}

	data, err := readLocalFileSafe(builtBinaryPath)
	if err != nil {
		return "", fmt.Errorf("read built artifact %q: %w", builtBinaryPath, err)
	}

	writeErr := writeLocalFileSafe(destPath, data, cacheExecPerm)
	if writeErr != nil {
		return "", fmt.Errorf("write cached artifact %q: %w", destPath, writeErr)
	}

	return destPath, nil
}

// CopyFromCache atomically copies a cached artifact to dstPath with executable permissions.
func (cache *BuildCache) CopyFromCache(cachedPath, dstPath string) error {
	data, err := readLocalFileSafe(cachedPath)
	if err != nil {
		return fmt.Errorf("read cached artifact %q: %w", cachedPath, err)
	}

	writeErr := writeLocalFileSafe(dstPath, data, cacheExecPerm)
	if writeErr != nil {
		return fmt.Errorf("install cached artifact to %q: %w", dstPath, writeErr)
	}

	return nil
}

func readFileInDir(rootDir, relPath string) ([]byte, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, fmt.Errorf("open root %q: %w", rootDir, err)
	}

	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(relPath)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", relPath, err)
	}

	return data, nil
}

func readLocalFileSafe(filePath string) ([]byte, error) {
	return readFileInDir(filepath.Dir(filePath), filepath.Base(filePath))
}

// writeLocalFileSafe writes data to a temporary file in the destination directory and atomically
// renames it into place, preventing partial writes, cache corruption, and ETXTBSY on Linux.
func writeLocalFileSafe(filePath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(filePath)

	mkErr := os.MkdirAll(dir, cacheDirPerm)
	if mkErr != nil {
		return fmt.Errorf("create parent dir %q: %w", dir, mkErr)
	}

	tmpFile, err := os.CreateTemp(dir, ".tmznr-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file in %q: %w", dir, err)
	}

	tmpPath := tmpFile.Name()
	committed := false

	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	_, writeErr := tmpFile.Write(data)
	chmodErr := tmpFile.Chmod(perm)
	closeErr := tmpFile.Close()

	if writeErr != nil {
		return fmt.Errorf("write temp file for %q: %w", filePath, writeErr)
	}

	if chmodErr != nil {
		return fmt.Errorf("chmod temp file for %q: %w", filePath, chmodErr)
	}

	if closeErr != nil {
		return fmt.Errorf("close temp file for %q: %w", filePath, closeErr)
	}

	renameErr := os.Rename(tmpPath, filePath)
	if renameErr != nil {
		return fmt.Errorf("rename temp file to %q: %w", filePath, renameErr)
	}

	committed = true

	return nil
}

// Stats returns the accumulated hit and miss counters.
func (cache *BuildCache) Stats() (int, int) {
	if cache == nil {
		return 0, 0
	}

	return int(cache.hits.Load()), int(cache.misses.Load())
}
