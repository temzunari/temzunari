// Package std embeds Temzunari's standard library source modules.
package std

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

const (
	stdModulePrefix = "std."
	moduleExt       = ".tmznr"
)

//go:embed *.tmznr
var embeddedModules embed.FS

// ReadModule loads an embedded standard library module by its dot-separated path
// (such as "std.io" or "std.fmt"). When the module does not exist, found is false
// and err is nil.
func ReadModule(modulePath string) (string, string, bool, error) {
	relPath, ok := resolveEmbeddedPath(modulePath)
	if !ok {
		return "", "", false, nil
	}

	data, err := embeddedModules.ReadFile(relPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", "", false, nil
		}

		return "", "", false, fmt.Errorf("read embedded std module %q: %w", modulePath, err)
	}

	return "std/" + relPath, string(data), true, nil
}

// ModulePaths returns the sorted dot-separated module paths of all embedded std modules.
func ModulePaths() ([]string, error) {
	entries, err := fs.ReadDir(embeddedModules, ".")
	if err != nil {
		return nil, fmt.Errorf("list embedded std modules: %w", err)
	}

	paths := make([]string, 0, len(entries))

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		if !strings.HasSuffix(name, moduleExt) {
			continue
		}

		stem := strings.TrimSuffix(name, moduleExt)
		paths = append(paths, stdModulePrefix+stem)
	}

	return paths, nil
}

func resolveEmbeddedPath(modulePath string) (string, bool) {
	if !strings.HasPrefix(modulePath, stdModulePrefix) {
		return "", false
	}

	remainder := strings.TrimPrefix(modulePath, stdModulePrefix)
	if remainder == "" {
		return "", false
	}

	segments := strings.Split(remainder, ".")
	for _, seg := range segments {
		if !isValidModuleSegment(seg) {
			return "", false
		}
	}

	return strings.Join(segments, "/") + moduleExt, true
}

func isValidModuleSegment(segment string) bool {
	if segment == "" || !isASCIIIdentStart(segment[0]) {
		return false
	}

	for idx := 1; idx < len(segment); idx++ {
		if !isASCIIIdentPart(segment[idx]) {
			return false
		}
	}

	return true
}

func isASCIIIdentStart(char byte) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || char == '_'
}

func isASCIIIdentPart(char byte) bool {
	return isASCIIIdentStart(char) || (char >= '0' && char <= '9')
}
