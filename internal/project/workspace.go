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

	return &Workspace{
		RootDir:      rootManifest.RootDir,
		RootManifest: rootManifest,
		Members:      members,
	}, nil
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

	rel, err := filepath.Rel(absRoot, absCand)
	if err != nil {
		return "", fmt.Errorf("relative path %q: %w", candidate, err)
	}

	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %q", ErrWorkspacePathEscape, candidate)
	}

	return absCand, nil
}

func hasGlobMeta(pattern string) bool {
	return strings.ContainsAny(pattern, "*?[")
}
