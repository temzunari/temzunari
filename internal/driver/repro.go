package driver

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/mir"
)

const extraDefaultRemaps = 2

// PathRemap maps a source path prefix From to a replacement prefix To for reproducible builds.
type PathRemap struct {
	From string
	To   string
}

// ParseRemapPrefix parses a single `FROM=TO` flag argument (for `--remap-path-prefix`).
func ParseRemapPrefix(raw string) (PathRemap, bool) {
	from, to, ok := strings.Cut(raw, "=")
	if !ok || from == "" {
		return PathRemap{From: "", To: ""}, false
	}

	return PathRemap{From: filepath.ToSlash(from), To: filepath.ToSlash(to)}, true
}

// ParseBuildPathPrefixMap parses the `BUILD_PATH_PREFIX_MAP` environment variable per
// https://reproducible-builds.org/docs/build-path/ (`dst=src:dst2=src2`, rightmost wins).
func ParseBuildPathPrefixMap(envVal string) []PathRemap {
	if envVal == "" {
		return nil
	}

	entries := strings.Split(envVal, ":")
	remaps := make([]PathRemap, 0, len(entries))

	// Specification evaluates mappings right-to-left (rightmost match takes precedence).
	for _, entry := range slices.Backward(entries) {
		dstRaw, srcRaw, ok := strings.Cut(entry, "=")
		if !ok || srcRaw == "" {
			continue
		}

		src := unescapePrefixMapComponent(srcRaw)
		dst := unescapePrefixMapComponent(dstRaw)
		remaps = append(remaps, PathRemap{
			From: filepath.ToSlash(src),
			To:   filepath.ToSlash(dst),
		})
	}

	return remaps
}

func unescapePrefixMapComponent(raw string) string {
	var builder strings.Builder

	builder.Grow(len(raw))

	for idx := 0; idx < len(raw); idx++ {
		if raw[idx] == '%' && idx+1 < len(raw) {
			switch raw[idx+1] {
			case '#':
				builder.WriteByte('%')

				idx++

				continue
			case '+':
				builder.WriteByte('=')

				idx++

				continue
			case '.':
				builder.WriteByte(':')

				idx++

				continue
			}
		}

		builder.WriteByte(raw[idx])
	}

	return builder.String()
}

// BuildPathRemapper creates the ordered path remap list for mode, rootDir, explicit CLI remaps,
// and the `BUILD_PATH_PREFIX_MAP` environment variable.
// In debug mode, local paths are kept intact by default so gdb/lldb resolve files directly.
// In release-safe / release-fast modes, rootDir is automatically normalized to `/src`.
func BuildPathRemapper(mode mir.BuildMode, rootDir string, cliRemaps []PathRemap) []PathRemap {
	remaps := make([]PathRemap, 0, len(cliRemaps)+extraDefaultRemaps)
	remaps = append(remaps, cliRemaps...)
	remaps = append(remaps, ParseBuildPathPrefixMap(os.Getenv("BUILD_PATH_PREFIX_MAP"))...)

	if mode != mir.ModeDebug && rootDir != "" {
		absRoot, err := filepath.Abs(rootDir)
		if err == nil {
			remaps = append(remaps, PathRemap{
				From: filepath.ToSlash(absRoot),
				To:   "/src",
			})
		}
	}

	return remaps
}

// ApplyPathRemap normalizes path using the first matching entry in remaps.
func ApplyPathRemap(path string, remaps []PathRemap) string {
	slash := filepath.ToSlash(path)

	for _, rule := range remaps {
		if rule.From == "" {
			continue
		}

		if slash == rule.From {
			return rule.To
		}

		prefix := strings.TrimSuffix(rule.From, "/") + "/"
		if rest, matched := strings.CutPrefix(slash, prefix); matched {
			return strings.TrimSuffix(rule.To, "/") + "/" + rest
		}
	}

	return slash
}
