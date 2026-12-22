package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/project"
	"github.com/temzunari/temzunari/internal/sema"
)

const (
	cacheHashExtsCount = 5
	cacheKeyDisplayLen = 12
)

type resolvedBuildInputs struct {
	entryPath  string
	rootDir    string
	loader     sema.ModuleSourceFunc
	extraLinks []string
	deps       []project.ResolvedDep
	manifest   *project.Manifest
}

func isCacheTrackedFile(name string) bool {
	if name == project.ManifestFileName || name == project.LockFileName {
		return true
	}

	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case tmznrExt, ".s", ".asm", ".o", ".a":
		return true
	default:
		return false
	}
}

func isSkippedCacheWalkDir(name string) bool {
	return name == ".git" || name == "target" || name == ".temzunari"
}

func computeBuildCacheKey(
	inputs resolvedBuildInputs,
	parsed buildFlags,
	opts driver.CompileOptions,
) (string, error) {
	fileHashes := make(map[string]string, cacheHashExtsCount)

	err := collectDirFileHashes(inputs.rootDir, fileHashes)
	if err != nil {
		return "", err
	}

	for _, dep := range inputs.deps {
		if dep.LocalDir == "" {
			continue
		}

		depErr := collectDirFileHashes(dep.LocalDir, fileHashes)
		if depErr != nil {
			return "", depErr
		}
	}

	err = hashSingleCacheFile(inputs.entryPath, fileHashes)
	if err != nil {
		return "", err
	}

	for _, linkPath := range opts.ExtraLinkPaths {
		linkErr := hashSingleCacheFile(linkPath, fileHashes)
		if linkErr != nil {
			return "", linkErr
		}
	}

	watchErr := hashManifestWatchPaths(inputs.manifest, fileHashes)
	if watchErr != nil {
		return "", watchErr
	}

	extraFlags := encodeCacheFlags(inputs.manifest, parsed, opts)

	return project.ComputeArtifactKey(
		project.CompilerVersion(),
		opts.Target.Name,
		opts.Mode.String(),
		extraFlags,
		fileHashes,
	), nil
}

func collectDirFileHashes(rootDir string, fileHashes map[string]string) error {
	if rootDir == "" {
		return nil
	}

	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return fmt.Errorf("resolve cache root %q: %w", rootDir, err)
	}

	info, statErr := os.Stat(absRoot)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return fmt.Errorf("stat cache root %q: %w", absRoot, statErr)
	}

	if info == nil || !info.IsDir() {
		return nil
	}

	walkErr := filepath.WalkDir(absRoot, func(path string, entry fs.DirEntry, inErr error) error {
		return visitCacheWalkEntry(absRoot, path, entry, inErr, fileHashes)
	})
	if walkErr != nil {
		return fmt.Errorf("hash files under %q: %w", absRoot, walkErr)
	}

	return nil
}

func visitCacheWalkEntry(
	absRoot, path string,
	entry fs.DirEntry,
	inErr error,
	fileHashes map[string]string,
) error {
	if inErr != nil {
		return inErr
	}

	if entry.IsDir() {
		if path != absRoot && isSkippedCacheWalkDir(entry.Name()) {
			return filepath.SkipDir
		}

		return nil
	}

	if !isCacheTrackedFile(entry.Name()) {
		return nil
	}

	return hashSingleCacheFile(path, fileHashes)
}

func hashSingleCacheFile(filePath string, fileHashes map[string]string) error {
	if filePath == "" {
		return nil
	}

	absPath, err := filepath.Abs(filePath)
	if err != nil {
		return fmt.Errorf("resolve path %q: %w", filePath, err)
	}

	if _, exists := fileHashes[absPath]; exists {
		return nil
	}

	data, err := readCLIFile(absPath)
	if err != nil {
		return err
	}

	sum := sha256.Sum256(data)
	fileHashes[absPath] = hex.EncodeToString(sum[:])

	return nil
}

func hashManifestWatchPaths(manifest *project.Manifest, fileHashes map[string]string) error {
	if manifest == nil || len(manifest.Build.WatchPaths) == 0 {
		return nil
	}

	for _, rel := range manifest.Build.WatchPaths {
		full := rel
		if !filepath.IsAbs(full) {
			full = filepath.Join(manifest.RootDir, full)
		}

		info, statErr := os.Stat(full)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				fileHashes["watch:"+full] = "missing"

				continue
			}

			return fmt.Errorf("stat build watch path %q: %w", full, statErr)
		}

		if info.IsDir() {
			dirErr := collectDirFileHashes(full, fileHashes)
			if dirErr != nil {
				return dirErr
			}

			continue
		}

		fileErr := hashSingleCacheFile(full, fileHashes)
		if fileErr != nil {
			return fileErr
		}
	}

	return nil
}

func encodeCacheFlags(manifest *project.Manifest, parsed buildFlags, opts driver.CompileOptions) string {
	stackProt := "auto"

	if opts.StackProtector != nil {
		if *opts.StackProtector {
			stackProt = "on"
		} else {
			stackProt = "off"
		}
	}

	debugInfo := parsed.debugInfoRaw
	if debugInfo == "" {
		debugInfo = "default"
	}

	remaps := make([]string, 0, len(opts.RemapPrefixes))
	for _, rule := range opts.RemapPrefixes {
		remaps = append(remaps, rule.From+"="+rule.To)
	}

	slices.Sort(remaps)

	links := slices.Clone(opts.ExtraLinkPaths)
	slices.Sort(links)

	envParts := encodeTrackedEnvFlags(manifest)

	return strings.Join([]string{
		"nopie=" + boolFlagStr(opts.NoPIE),
		"nocet=" + boolFlagStr(opts.NoCET),
		"norelro=" + boolFlagStr(opts.NoRELRO),
		"nostackclash=" + boolFlagStr(opts.NoStackClash),
		"stackprot=" + stackProt,
		"strip=" + parsed.stripRaw,
		"debug=" + debugInfo,
		"splitdebug=" + opts.SplitDebugPath,
		"sframe=" + boolFlagStr(opts.EmitSFrame),
		"remaps=" + strings.Join(remaps, ","),
		"links=" + strings.Join(links, ","),
		"env=" + envParts,
	}, ";")
}

func encodeTrackedEnvFlags(manifest *project.Manifest) string {
	parts := []string{"BUILD_PATH_PREFIX_MAP=" + os.Getenv("BUILD_PATH_PREFIX_MAP")}

	if manifest != nil && len(manifest.Build.EnvVars) > 0 {
		names := slices.Clone(manifest.Build.EnvVars)
		slices.Sort(names)

		for _, name := range names {
			parts = append(parts, name+"="+os.Getenv(name))
		}
	}

	return strings.Join(parts, ",")
}

func boolFlagStr(val bool) string {
	if val {
		return "1"
	}

	return "0"
}

func shortCacheKey(key string) string {
	if len(key) <= cacheKeyDisplayLen {
		return key
	}

	return key[:cacheKeyDisplayLen]
}

type resolvedToolLoader struct {
	fn sema.ModuleSourceFunc
}

// resolveToolLoader locates an enclosing `temzunari.toml` manifest for targetPath, resolves its
// dependencies, and returns a project-aware module loader. When no manifest exists, fn is nil so
// callers fall back to file-local `sema.NewFSLoader`.
func resolveToolLoader(targetPath string) (resolvedToolLoader, error) {
	searchDir, err := resolveManifestSearchDir(targetPath)
	if err != nil {
		return resolvedToolLoader{fn: nil}, err
	}

	manifest, found, err := findEnclosingManifest(searchDir)
	if err != nil {
		return resolvedToolLoader{fn: nil}, err
	}

	if !found {
		return resolvedToolLoader{fn: nil}, nil
	}

	deps, _, depErr := project.ResolveDependencies(manifest, project.ResolveOptions{
		Offline:  false,
		Frozen:   false,
		CacheDir: "",
	})
	if depErr != nil {
		return resolvedToolLoader{fn: nil}, fmt.Errorf("resolve project dependencies: %w", depErr)
	}

	return resolvedToolLoader{fn: project.NewProjectModuleLoader(manifest.RootDir, deps)}, nil
}

func resolveManifestSearchDir(targetPath string) (string, error) {
	candidate := targetPath
	if candidate == "" {
		candidate = "."
	}

	absPath, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve path %q: %w", candidate, err)
	}

	info, statErr := os.Stat(absPath)
	if statErr == nil && !info.IsDir() {
		return filepath.Dir(absPath), nil
	}

	if strings.HasSuffix(absPath, tmznrExt) {
		return filepath.Dir(absPath), nil
	}

	return absPath, nil
}

func findEnclosingManifest(startDir string) (*project.Manifest, bool, error) {
	cur := startDir

	for {
		manifest, err := project.LoadManifest(cur)
		if err == nil {
			return manifest, true, nil
		}

		if !errors.Is(err, project.ErrManifestNotFound) {
			return nil, false, fmt.Errorf("load manifest in %q: %w", cur, err)
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return nil, false, nil
		}

		cur = parent
	}
}
