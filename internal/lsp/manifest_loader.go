package lsp

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	lspManifestFileName   = "temzunari.toml"
	maxWorkspaceIndexFile = 256
)

type lspManifestInfo struct {
	rootDir   string
	targetStr string
	depDirs   map[string]string
}

func discoverEnclosingManifest(startDir string) *lspManifestInfo {
	if startDir == "" {
		return nil
	}

	cur, err := filepath.Abs(startDir)
	if err != nil {
		return nil
	}

	for {
		content, ok := readFileSafe(cur, lspManifestFileName)
		if ok {
			info := parseLSPManifest(cur, content)
			collectTransitiveDepDirs(info, make(map[string]bool))

			return info
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return nil
		}

		cur = parent
	}
}

func parseLSPManifest(rootDir, content string) *lspManifestInfo {
	info := &lspManifestInfo{
		rootDir:   rootDir,
		targetStr: "",
		depDirs:   make(map[string]string),
	}

	section := ""

	for line := range strings.SplitSeq(content, "\n") {
		trimmed := stripTOMLComment(line)
		if trimmed == "" {
			continue
		}

		if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
			section = strings.TrimSpace(trimmed[1 : len(trimmed)-1])

			continue
		}

		parseManifestLine(info, section, trimmed)
	}

	return info
}

func parseManifestLine(info *lspManifestInfo, section, line string) {
	key, val, ok := strings.Cut(line, "=")
	if !ok {
		return
	}

	key = strings.TrimSpace(key)
	val = strings.TrimSpace(val)

	if section == "package" && key == "target" {
		info.targetStr = trimTOMLQuotes(val)

		return
	}

	if section != "dependencies" {
		return
	}

	if depDir, found := resolveLSPDepDir(info.rootDir, key, val); found {
		info.depDirs[key] = depDir
	}
}

func resolveLSPDepDir(rootDir, name, val string) (string, bool) {
	vendorDir := filepath.Join(rootDir, "vendor", name)

	stat, statErr := os.Stat(vendorDir)
	if statErr == nil && stat.IsDir() {
		return vendorDir, true
	}

	relPath := extractInlinePathField(val)
	if relPath == "" {
		return "", false
	}

	full := relPath
	if !filepath.IsAbs(full) {
		full = filepath.Join(rootDir, full)
	}

	return filepath.Clean(full), true
}

func extractInlinePathField(val string) string {
	_, rest, found := strings.Cut(val, "path")
	if !found {
		return ""
	}

	rest = strings.TrimSpace(rest)

	afterEq, hasEq := strings.CutPrefix(rest, "=")
	if !hasEq {
		return ""
	}

	afterEq = strings.TrimSpace(afterEq)
	if len(afterEq) < 2 || (afterEq[0] != '"' && afterEq[0] != '\'') {
		return ""
	}

	quote := afterEq[0]

	end := strings.IndexByte(afterEq[1:], quote)
	if end < 0 {
		return ""
	}

	return afterEq[1 : 1+end]
}

func collectTransitiveDepDirs(info *lspManifestInfo, visited map[string]bool) {
	if info == nil || visited[info.rootDir] {
		return
	}

	visited[info.rootDir] = true

	queue := make([]string, 0, len(info.depDirs))
	for _, depDir := range info.depDirs {
		queue = append(queue, depDir)
	}

	for _, depDir := range queue {
		if visited[depDir] {
			continue
		}

		content, ok := readFileSafe(depDir, lspManifestFileName)
		if !ok {
			continue
		}

		child := parseLSPManifest(depDir, content)
		collectTransitiveDepDirs(child, visited)

		for depName, childDepDir := range child.depDirs {
			if _, exists := info.depDirs[depName]; !exists {
				info.depDirs[depName] = childDepDir
			}
		}
	}
}

func stripTOMLComment(line string) string {
	inQuote := byte(0)

	for idx := range len(line) {
		byteCh := line[idx]
		if inQuote != 0 {
			if byteCh == inQuote {
				inQuote = 0
			}

			continue
		}

		if byteCh == '"' || byteCh == '\'' {
			inQuote = byteCh

			continue
		}

		if byteCh == '#' {
			return strings.TrimSpace(line[:idx])
		}
	}

	return strings.TrimSpace(line)
}

func trimTOMLQuotes(val string) string {
	if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
		return val[1 : len(val)-1]
	}

	return val
}

func readFileSafe(dir, name string) (string, bool) {
	root, openErr := os.OpenRoot(dir)
	if openErr != nil {
		return "", false
	}

	data, readErr := root.ReadFile(name)
	closeErr := root.Close()

	if readErr != nil || closeErr != nil {
		return "", false
	}

	return string(data), true
}

func resolveManifestTarget(manifest *lspManifestInfo) target.Spec {
	if manifest != nil && manifest.targetStr != "" {
		spec, err := target.Parse(manifest.targetStr)
		if err == nil {
			return spec
		}
	}

	return target.LinuxAMD64()
}

func buildProjectAwareOverlayLoader(
	entryDir string,
	rootDir string,
	manifest *lspManifestInfo,
	overlayByPath map[string]string,
) sema.ModuleSourceFunc {
	bases := collectSearchBases(entryDir, rootDir, manifest)
	fsLoader := sema.NewFSLoader(entryDir)
	rootLoader := sema.NewFSLoader(rootDir)

	return func(modPath string) (string, string, bool, error) {
		if path, text, ok := lookupOverlayOrDepModule(modPath, bases, manifest, overlayByPath); ok {
			return path, text, true, nil
		}

		foundPath, src, foundFS, fsErr := fsLoader(modPath)
		if foundFS {
			if text, hasOverlay := overlayByPath[filepath.Clean(foundPath)]; hasOverlay {
				return foundPath, text, true, nil
			}

			return foundPath, src, true, nil
		}

		if fsErr != nil {
			return foundPath, src, foundFS, fsErr
		}

		if rootDir != "" {
			return rootLoader(modPath)
		}

		return "", "", false, nil
	}
}

func collectSearchBases(entryDir, rootDir string, manifest *lspManifestInfo) []string {
	const maxSearchBases = 5

	bases := make([]string, 0, maxSearchBases)
	addBase := func(dir string) {
		if dir != "" {
			bases = append(bases, filepath.Clean(dir))
		}
	}

	addBase(entryDir)

	if manifest != nil {
		addBase(filepath.Join(manifest.rootDir, "src"))
		addBase(manifest.rootDir)
	}

	addBase(rootDir)

	if rootDir != "" {
		addBase(filepath.Join(rootDir, "src"))
	}

	return bases
}

func lookupOverlayOrDepModule(
	modPath string,
	bases []string,
	manifest *lspManifestInfo,
	overlayByPath map[string]string,
) (string, string, bool) {
	rel := filepath.Join(strings.Split(modPath, ".")...) + ".tmznr"

	for _, base := range bases {
		cand := filepath.Clean(filepath.Join(base, rel))
		if text, ok := overlayByPath[cand]; ok {
			return cand, text, true
		}

		if text, ok := readDiskFileIfExists(cand); ok {
			return cand, text, true
		}
	}

	if manifest == nil {
		return "", "", false
	}

	return lookupDepModule(modPath, manifest, overlayByPath)
}

func lookupDepModule(
	modPath string,
	manifest *lspManifestInfo,
	overlayByPath map[string]string,
) (string, string, bool) {
	parts := strings.Split(modPath, ".")
	if len(parts) == 0 {
		return "", "", false
	}

	depDir, ok := manifest.depDirs[parts[0]]
	if !ok {
		return "", "", false
	}

	candidates := depModuleCandidates(depDir, parts[1:])
	for _, cand := range candidates {
		clean := filepath.Clean(cand)
		if text, hasOverlay := overlayByPath[clean]; hasOverlay {
			return clean, text, true
		}

		if text, exists := readDiskFileIfExists(clean); exists {
			return clean, text, true
		}
	}

	return "", "", false
}

func depModuleCandidates(depDir string, subParts []string) []string {
	if len(subParts) == 0 {
		return []string{
			filepath.Join(depDir, "src", "lib.tmznr"),
			filepath.Join(depDir, "lib.tmznr"),
		}
	}

	rel := filepath.Join(subParts...) + ".tmznr"

	return []string{
		filepath.Join(depDir, "src", rel),
		filepath.Join(depDir, rel),
	}
}

func readDiskFileIfExists(path string) (string, bool) {
	return readFileSafe(filepath.Dir(path), filepath.Base(path))
}

func isSkippedWorkspaceDir(name string) bool {
	return name == ".git" || name == "target" || name == "vendor" || name == ".temzunari"
}

// IndexWorkspaceFiles loads unopened `.tmznr` files under rootDir once for workspace-wide queries.
func (db *Database) IndexWorkspaceFiles() {
	db.mu.RLock()
	rootDir := db.rootDir
	indexed := db.workspaceIndexed
	db.mu.RUnlock()

	if rootDir == "" || indexed {
		return
	}

	var paths []string

	walkErr := filepath.WalkDir(rootDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return filepath.SkipDir
		}

		if entry.IsDir() {
			if isSkippedWorkspaceDir(entry.Name()) {
				return filepath.SkipDir
			}

			return nil
		}

		if strings.HasSuffix(entry.Name(), ".tmznr") && len(paths) < maxWorkspaceIndexFile {
			paths = append(paths, path)
		}

		return nil
	})
	if walkErr != nil {
		return
	}

	db.mu.Lock()
	db.workspaceIndexed = true
	db.mu.Unlock()

	for _, path := range paths {
		db.LoadDiskFileIfNeeded(path)
	}
}
