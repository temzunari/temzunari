package project

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxArchiveExtractBytes = 256 * 1024 * 1024
	maxArchiveEntryCount   = 10000
	gzipMagicLen           = 2
	zipMagicLen            = 4
	gzipMagicByte0         = 0x1f
	gzipMagicByte1         = 0x8b
	zipMagicByte0          = 'P'
	zipMagicByte1          = 'K'
	zipMagicByte2          = 0x03
	zipMagicByte3          = 0x04
)

var (
	// ErrPathTraversal indicates an archive entry attempted to escape its extraction root (zip-slip/tar-slip).
	ErrPathTraversal = errors.New("archive entry escapes destination directory")
	// ErrArchiveTooLarge indicates an archive exceeds safe extraction size or file count limits.
	ErrArchiveTooLarge = errors.New("archive exceeds maximum safe extraction limits")
)

type archiveFormat uint8

const (
	archiveFormatNone archiveFormat = iota
	archiveFormatTarGz
	archiveFormatZip
)

// ExtractArchive detects `.tar.gz`/`.tgz` or `.zip` archives by URL hint or magic bytes
// and extracts them safely into destDir with zip-slip/tar-slip and decompression-bomb guards.
// Returns (false, nil) if data is not a recognized archive format.
func ExtractArchive(data []byte, urlHint, destDir string) (bool, error) {
	format := detectArchiveFormat(data, urlHint)
	if format == archiveFormatNone {
		return false, nil
	}

	mkErr := os.MkdirAll(destDir, copiedDirPerm)
	if mkErr != nil {
		return true, fmt.Errorf("create archive extraction dir %q: %w", destDir, mkErr)
	}

	var extractErr error

	switch format {
	case archiveFormatTarGz:
		extractErr = extractTarGz(data, destDir)
	case archiveFormatZip:
		extractErr = extractZip(data, destDir)
	case archiveFormatNone:
		return false, nil
	}

	if extractErr != nil {
		return true, extractErr
	}

	unwrapErr := unwrapSingleRootDir(destDir)
	if unwrapErr != nil {
		return true, unwrapErr
	}

	return true, nil
}

func detectArchiveFormat(data []byte, urlHint string) archiveFormat {
	if fmtFromURL := detectArchiveFormatByURL(urlHint); fmtFromURL != archiveFormatNone {
		return fmtFromURL
	}

	return detectArchiveFormatByMagic(data)
}

func detectArchiveFormatByURL(urlHint string) archiveFormat {
	cleanURL := strings.ToLower(stripURLQueryFragment(urlHint))

	if strings.HasSuffix(cleanURL, ".tar.gz") || strings.HasSuffix(cleanURL, ".tgz") {
		return archiveFormatTarGz
	}

	if strings.HasSuffix(cleanURL, ".zip") {
		return archiveFormatZip
	}

	return archiveFormatNone
}

func detectArchiveFormatByMagic(data []byte) archiveFormat {
	if len(data) >= gzipMagicLen && data[0] == gzipMagicByte0 && data[1] == gzipMagicByte1 {
		return archiveFormatTarGz
	}

	if len(data) >= zipMagicLen &&
		data[0] == zipMagicByte0 && data[1] == zipMagicByte1 &&
		data[2] == zipMagicByte2 && data[3] == zipMagicByte3 {
		return archiveFormatZip
	}

	return archiveFormatNone
}

func stripURLQueryFragment(raw string) string {
	trimmed := raw
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		trimmed = trimmed[:idx]
	}

	return trimmed
}

func extractTarGz(data []byte, destDir string) error {
	gzReader, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("open gzip stream: %w", err)
	}

	defer func() { _ = gzReader.Close() }()

	tarReader := tar.NewReader(gzReader)

	var (
		totalBytes int64
		entryCount int
	)

	for {
		hdr, nextErr := tarReader.Next()
		if errors.Is(nextErr, io.EOF) {
			return nil
		}

		if nextErr != nil {
			return fmt.Errorf("read tar entry: %w", nextErr)
		}

		entryCount++
		if entryCount > maxArchiveEntryCount {
			return fmt.Errorf("%w: too many tar entries (>%d)", ErrArchiveTooLarge, maxArchiveEntryCount)
		}

		written, writeErr := extractTarEntry(tarReader, hdr, destDir, maxArchiveExtractBytes-totalBytes)
		if writeErr != nil {
			return writeErr
		}

		totalBytes += written
	}
}

func extractTarEntry(reader io.Reader, hdr *tar.Header, destDir string, remainingBytes int64) (int64, error) {
	skipHeader, hdrErr := validateTarHeaderType(hdr)
	if hdrErr != nil || skipHeader {
		return 0, hdrErr
	}

	if strings.Contains(hdr.Name, "..") {
		return 0, fmt.Errorf("%w: %q", ErrPathTraversal, hdr.Name)
	}

	targetPath, skip, err := safeArchiveEntryPath(destDir, hdr.Name)
	if err != nil || skip {
		return 0, err
	}

	if hdr.Typeflag == tar.TypeDir {
		mkErr := os.MkdirAll(targetPath, copiedDirPerm)
		if mkErr != nil {
			return 0, fmt.Errorf("mkdir %q: %w", targetPath, mkErr)
		}

		return 0, nil
	}

	return writeBoundedArchiveFile(reader, targetPath, remainingBytes)
}

func validateTarHeaderType(hdr *tar.Header) (bool, error) {
	if hdr.Typeflag == tar.TypeSymlink || hdr.Typeflag == tar.TypeLink {
		return false, fmt.Errorf("%w: symlink/hardlink %q is forbidden in dependency archives", ErrPathTraversal, hdr.Name)
	}

	if hdr.Typeflag == tar.TypeXGlobalHeader || hdr.Typeflag == tar.TypeXHeader {
		return true, nil
	}

	if hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
		return true, nil
	}

	return false, nil
}

func extractZip(data []byte, destDir string) error {
	zipReader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("open zip archive: %w", err)
	}

	if len(zipReader.File) > maxArchiveEntryCount {
		return fmt.Errorf("%w: too many zip entries (>%d)", ErrArchiveTooLarge, maxArchiveEntryCount)
	}

	var totalBytes int64

	for _, file := range zipReader.File {
		written, writeErr := extractZipEntry(file, destDir, maxArchiveExtractBytes-totalBytes)
		if writeErr != nil {
			return writeErr
		}

		totalBytes += written
	}

	return nil
}

func extractZipEntry(file *zip.File, destDir string, remainingBytes int64) (int64, error) {
	if file.Mode()&os.ModeSymlink != 0 {
		return 0, fmt.Errorf("%w: symlink %q is forbidden in dependency archives", ErrPathTraversal, file.Name)
	}

	if strings.Contains(file.Name, "..") {
		return 0, fmt.Errorf("%w: %q", ErrPathTraversal, file.Name)
	}

	targetPath, skip, err := safeArchiveEntryPath(destDir, file.Name)
	if err != nil {
		return 0, err
	}

	if skip {
		return 0, nil
	}

	if file.FileInfo().IsDir() {
		mkErr := os.MkdirAll(targetPath, copiedDirPerm)
		if mkErr != nil {
			return 0, fmt.Errorf("mkdir %q: %w", targetPath, mkErr)
		}

		return 0, nil
	}

	entryReader, openErr := file.Open()
	if openErr != nil {
		return 0, fmt.Errorf("open zip entry %q: %w", file.Name, openErr)
	}

	defer func() { _ = entryReader.Close() }()

	return writeBoundedArchiveFile(entryReader, targetPath, remainingBytes)
}

func writeBoundedArchiveFile(reader io.Reader, targetPath string, remainingBytes int64) (int64, error) {
	if remainingBytes < 0 {
		return 0, fmt.Errorf("%w: exceeded %d bytes", ErrArchiveTooLarge, maxArchiveExtractBytes)
	}

	limited := io.LimitReader(reader, remainingBytes+1)

	content, readErr := io.ReadAll(limited)
	if readErr != nil {
		return 0, fmt.Errorf("read archive entry %q: %w", targetPath, readErr)
	}

	if int64(len(content)) > remainingBytes {
		return 0, fmt.Errorf("%w: exceeded %d bytes", ErrArchiveTooLarge, maxArchiveExtractBytes)
	}

	writeErr := writeLocalFileSafe(targetPath, content, copiedFilePerm)
	if writeErr != nil {
		return 0, writeErr
	}

	return int64(len(content)), nil
}

func safeArchiveEntryPath(destDir, rawName string) (string, bool, error) {
	normalized := strings.ReplaceAll(rawName, "\\", "/")
	if strings.HasPrefix(normalized, "/") || strings.Contains(normalized, "\x00") || strings.Contains(normalized, "..") {
		return "", false, fmt.Errorf("%w: %q", ErrPathTraversal, rawName)
	}

	cleaned := filepath.Clean(filepath.FromSlash(normalized))
	if cleaned == "." || cleaned == "" {
		return "", true, nil
	}

	if isEscapingRelativePath(cleaned) || filepath.IsAbs(cleaned) {
		return "", false, fmt.Errorf("%w: %q", ErrPathTraversal, rawName)
	}

	targetPath, err := joinWithinDestDir(destDir, cleaned, rawName)
	if err != nil {
		return "", false, err
	}

	return targetPath, false, nil
}

func joinWithinDestDir(destDir, cleaned, rawName string) (string, error) {
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", fmt.Errorf("resolve dest dir %q: %w", destDir, err)
	}

	targetPath := filepath.Join(absDest, cleaned)

	destPrefix := absDest + string(filepath.Separator)
	if !strings.HasPrefix(targetPath, destPrefix) {
		return "", fmt.Errorf("%w: %q", ErrPathTraversal, rawName)
	}

	rel, relErr := filepath.Rel(absDest, targetPath)
	if relErr != nil || isEscapingRelativePath(rel) {
		return "", fmt.Errorf("%w: %q", ErrPathTraversal, rawName)
	}

	return targetPath, nil
}

func isEscapingRelativePath(rel string) bool {
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// unwrapSingleRootDir promotes contents of a single top-level directory (e.g. `pkg-1.0.0/`)
// when it contains a package root (`temzunari.toml` or `src/`).
func unwrapSingleRootDir(destDir string) error {
	entries, err := os.ReadDir(destDir)
	if err != nil {
		return fmt.Errorf("read extracted dir %q: %w", destDir, err)
	}

	if len(entries) != 1 || !entries[0].IsDir() {
		return nil
	}

	innerDir := filepath.Join(destDir, entries[0].Name())
	if !looksLikePackageRoot(innerDir) {
		return nil
	}

	innerEntries, err := os.ReadDir(innerDir)
	if err != nil {
		return fmt.Errorf("read archive root dir %q: %w", innerDir, err)
	}

	for _, child := range innerEntries {
		src := filepath.Join(innerDir, child.Name())
		dst := filepath.Join(destDir, child.Name())

		renameErr := os.Rename(src, dst)
		if renameErr != nil {
			return fmt.Errorf("unwrap archive entry %q: %w", child.Name(), renameErr)
		}
	}

	removeErr := os.Remove(innerDir)
	if removeErr != nil {
		return fmt.Errorf("remove unwrapped dir %q: %w", innerDir, removeErr)
	}

	return nil
}

func looksLikePackageRoot(dir string) bool {
	_, manifestErr := os.Stat(filepath.Join(dir, ManifestFileName))
	if manifestErr == nil {
		return true
	}

	info, srcErr := os.Stat(filepath.Join(dir, "src"))

	return srcErr == nil && info.IsDir()
}
