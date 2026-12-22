package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

var (
	// ErrNotAWorkspace indicates a manifest does not declare any `[workspace] members`.
	ErrNotAWorkspace = errors.New("temzunari.toml does not declare [workspace] members")
	// ErrWorkspaceMemberNotFound indicates a declared workspace member path or glob matched no packages.
	ErrWorkspaceMemberNotFound = errors.New("workspace member not found")
	// ErrWorkspacePathEscape indicates a workspace member path escapes the workspace root directory.
	ErrWorkspacePathEscape = errors.New("workspace member path escapes workspace root")
	// ErrWorkspaceCycle indicates a cyclic path dependency between workspace members.
	ErrWorkspaceCycle = errors.New("cyclic workspace path dependency")
)

// WorkspaceMember represents a single resolved package inside a `[workspace]`.
type WorkspaceMember struct {
	RelPath  string
	Dir      string
	Manifest *Manifest
}

// Workspace represents a multi-package Temzunari workspace anchored at RootDir.
type Workspace struct {
	RootDir      string
	RootManifest *Manifest
	Members      []WorkspaceMember
}

// FindWorkspaceRoot walks upward from startDir looking for an enclosing `temzunari.toml`
// that declares `[workspace] members`.
func FindWorkspaceRoot(startDir string) (string, *Manifest, bool, error) {
	cur, err := filepath.Abs(startDir)
	if err != nil {
		return "", nil, false, fmt.Errorf("resolve start dir %q: %w", startDir, err)
	}

	for {
		manifest, loadErr := LoadManifest(cur)
		if loadErr == nil && len(manifest.WorkspaceMembers) > 0 {
			return cur, manifest, true, nil
		}

		if loadErr != nil && !errors.Is(loadErr, ErrManifestNotFound) {
			return "", nil, false, loadErr
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return "", nil, false, nil
		}

		cur = parent
	}
}

// LoadWorkspace loads the root workspace manifest at rootDir and resolves all `[workspace] members`
// (supporting both explicit relative paths and glob patterns such as `crates/*`).
func LoadWorkspace(rootDir string) (*Workspace, error) {
	rootManifest, err := LoadManifest(rootDir)
	if err != nil {
		return nil, err
	}

	if len(rootManifest.WorkspaceMembers) == 0 {
		return nil, fmt.Errorf("%w in %q", ErrNotAWorkspace, rootManifest.RootDir)
	}

	excluded, err := expandWorkspaceExclude(rootManifest.RootDir, rootManifest.WorkspaceExclude)
	if err != nil {
		return nil, err
	}

	members, err := collectWorkspaceMembers(rootManifest, excluded)
	if err != nil {
		return nil, err
	}

	slices.SortFunc(members, func(left, right WorkspaceMember) int {
		return strings.Compare(left.RelPath, right.RelPath)
	})

	ordered, sortErr := topoSortWorkspaceMembers(members)
	if sortErr != nil {
		return nil, sortErr
	}

	return &Workspace{
		RootDir:      rootManifest.RootDir,
		RootManifest: rootManifest,
		Members:      ordered,
	}, nil
}

func topoSortWorkspaceMembers(members []WorkspaceMember) ([]WorkspaceMember, error) {
	if len(members) <= 1 {
		return members, nil
	}

	dirToIdx := make(map[string]int, len(members))
	for idx, member := range members {
		dirToIdx[filepath.Clean(member.Dir)] = idx
	}

	inDegree, dependents := buildWorkspaceDepGraph(members, dirToIdx)

	return runKahnTopoSort(members, inDegree, dependents)
}

func buildWorkspaceDepGraph(members []WorkspaceMember, dirToIdx map[string]int) ([]int, [][]int) {
	inDegree := make([]int, len(members))
	dependents := make([][]int, len(members))

	for idx, member := range members {
		if member.Manifest == nil {
			continue
		}

		seen := make(map[int]bool)

		for _, dep := range member.Manifest.Dependencies {
			if dep.Path == "" {
				continue
			}

			depDir := filepath.Clean(filepath.Join(member.Dir, dep.Path))

			depIdx, ok := dirToIdx[depDir]
			if !ok || depIdx == idx || seen[depIdx] {
				continue
			}

			seen[depIdx] = true

			dependents[depIdx] = append(dependents[depIdx], idx)
			inDegree[idx]++
		}
	}

	return inDegree, dependents
}

func runKahnTopoSort(members []WorkspaceMember, inDegree []int, dependents [][]int) ([]WorkspaceMember, error) {
	ready := make([]int, 0, len(members))

	for idx, deg := range inDegree {
		if deg == 0 {
			ready = append(ready, idx)
		}
	}

	ordered := make([]WorkspaceMember, 0, len(members))

	for len(ready) > 0 {
		slices.Sort(ready)
		cur := ready[0]
		ready = ready[1:]

		ordered = append(ordered, members[cur])

		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				ready = append(ready, next)
			}
		}
	}

	if len(ordered) != len(members) {
		return nil, ErrWorkspaceCycle
	}

	return ordered, nil
}

func collectWorkspaceMembers(rootManifest *Manifest, excluded map[string]bool) ([]WorkspaceMember, error) {
	seenDirs := make(map[string]bool)

	var members []WorkspaceMember

	for _, pattern := range rootManifest.WorkspaceMembers {
		matchedDirs, matchErr := resolveWorkspaceMemberPattern(rootManifest.RootDir, pattern)
		if matchErr != nil {
			return nil, matchErr
		}

		for _, memberDir := range matchedDirs {
			if excluded[memberDir] || seenDirs[memberDir] {
				continue
			}

			member, loadErr := loadSingleWorkspaceMember(rootManifest.RootDir, memberDir)
			if loadErr != nil {
				return nil, loadErr
			}

			seenDirs[memberDir] = true

			members = append(members, member)
		}
	}

	return members, nil
}

func loadSingleWorkspaceMember(rootDir, memberDir string) (WorkspaceMember, error) {
	memberManifest, mErr := LoadManifest(memberDir)
	if mErr != nil {
		return WorkspaceMember{}, fmt.Errorf("load workspace member %q: %w", memberDir, mErr)
	}

	relPath, relErr := filepath.Rel(rootDir, memberDir)
	if relErr != nil {
		return WorkspaceMember{}, fmt.Errorf("relative workspace member %q: %w", memberDir, relErr)
	}

	return WorkspaceMember{
		RelPath:  filepath.ToSlash(relPath),
		Dir:      memberDir,
		Manifest: memberManifest,
	}, nil
}

// MemberByName looks up a workspace member by its `[package] name`.
func (ws *Workspace) MemberByName(name string) (WorkspaceMember, bool) {
	if ws == nil {
		return WorkspaceMember{RelPath: "", Dir: "", Manifest: nil}, false
	}

	for _, member := range ws.Members {
		if member.Manifest != nil && member.Manifest.Package.Name == name {
			return member, true
		}
	}

	return WorkspaceMember{RelPath: "", Dir: "", Manifest: nil}, false
}

func expandWorkspaceExclude(rootDir string, patterns []string) (map[string]bool, error) {
	excluded := make(map[string]bool)

	for _, pattern := range patterns {
		if hasGlobMeta(pattern) {
			matches, globErr := filepath.Glob(filepath.Join(rootDir, filepath.FromSlash(pattern)))
			if globErr != nil {
				return nil, fmt.Errorf("invalid workspace exclude glob %q: %w", pattern, globErr)
			}

			for _, match := range matches {
				absMatch, absErr := filepath.Abs(match)
				if absErr == nil {
					excluded[absMatch] = true
				}
			}

			continue
		}

		absExcl, absErr := filepath.Abs(filepath.Join(rootDir, filepath.FromSlash(pattern)))
		if absErr == nil {
			excluded[absExcl] = true
		}
	}

	return excluded, nil
}

func resolveWorkspaceMemberPattern(rootDir, pattern string) ([]string, error) {
	cleanPat := strings.TrimSpace(pattern)
	if cleanPat == "" {
		return nil, fmt.Errorf("%w: empty member entry", ErrWorkspaceMemberNotFound)
	}

	if filepath.IsAbs(cleanPat) {
		return nil, fmt.Errorf("%w: %q must be relative to workspace root", ErrWorkspacePathEscape, cleanPat)
	}

	joined := filepath.Join(rootDir, filepath.FromSlash(cleanPat))
	if !hasGlobMeta(cleanPat) {
		return resolveExplicitWorkspaceMember(rootDir, cleanPat, joined)
	}

	return resolveGlobWorkspaceMembers(rootDir, cleanPat, joined)
}

func resolveExplicitWorkspaceMember(rootDir, pattern, candidate string) ([]string, error) {
	absMember, err := ensureInsideRoot(rootDir, candidate)
	if err != nil {
		return nil, err
	}

	info, statErr := os.Stat(filepath.Join(absMember, ManifestFileName))
	if statErr != nil || info.IsDir() {
		return nil, fmt.Errorf("%w: %q has no %s", ErrWorkspaceMemberNotFound, pattern, ManifestFileName)
	}

	return []string{absMember}, nil
}

func resolveGlobWorkspaceMembers(rootDir, pattern, globPattern string) ([]string, error) {
	matches, err := filepath.Glob(globPattern)
	if err != nil {
		return nil, fmt.Errorf("invalid workspace member glob %q: %w", pattern, err)
	}

	slices.Sort(matches)

	var resolved []string

	for _, match := range matches {
		info, statErr := os.Stat(match)
		if statErr != nil || !info.IsDir() {
			continue
		}

		absMember, boundErr := ensureInsideRoot(rootDir, match)
		if boundErr != nil {
			return nil, boundErr
		}

		manifestInfo, mErr := os.Stat(filepath.Join(absMember, ManifestFileName))
		if mErr != nil || manifestInfo.IsDir() {
			continue
		}

		resolved = append(resolved, absMember)
	}

	if len(resolved) == 0 {
		return nil, fmt.Errorf("%w: glob %q matched no packages", ErrWorkspaceMemberNotFound, pattern)
	}

	return resolved, nil
}

func ensureInsideRoot(rootDir, candidate string) (string, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", fmt.Errorf("resolve root %q: %w", rootDir, err)
	}

	absCand, err := filepath.Abs(candidate)
	if err != nil {
		return "", fmt.Errorf("resolve member %q: %w", candidate, err)
	}

	if isPathEscape(absRoot, absCand) {
		return "", fmt.Errorf("%w: %q", ErrWorkspacePathEscape, candidate)
	}

	symErr := checkSymlinkInsideRoot(absRoot, absCand, candidate)
	if symErr != nil {
		return "", symErr
	}

	return absCand, nil
}

func isPathEscape(rootDir, target string) bool {
	rel, err := filepath.Rel(rootDir, target)
	if err != nil {
		return true
	}

	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func evalSymlinksIfPresent(path string) (string, bool) {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}

	return resolved, true
}

func checkSymlinkInsideRoot(absRoot, absCand, candidate string) error {
	realRoot, okRoot := evalSymlinksIfPresent(absRoot)
	realCand, okCand := evalSymlinksIfPresent(absCand)

	if okRoot && okCand && isPathEscape(realRoot, realCand) {
		return fmt.Errorf("%w: %q resolves outside workspace root via symlink", ErrWorkspacePathEscape, candidate)
	}

	return nil
}

func hasGlobMeta(pattern string) bool {
	return strings.ContainsAny(pattern, "*?[")
}
