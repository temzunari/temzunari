package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/temzunari/temzunari/internal/buildinfo"
)

const (
	// ManifestFileName is the declarative project manifest file name.
	ManifestFileName = "temzunari.toml"
	// LockFileName is the deterministic dependency lockfile name.
	LockFileName = "temzunari.lock"
	// BuildScriptFileName is the opt-in Temzunari build script file name.
	BuildScriptFileName = "build.tmznr"
)

// CompilerVersion returns the semantic version of the running Temzunari toolchain.
func CompilerVersion() string {
	return buildinfo.Current().Version
}

var (
	// ErrManifestNotFound indicates no `temzunari.toml` exists in the target directory.
	ErrManifestNotFound = errors.New("temzunari.toml not found")
	// ErrMinimumVersionMismatch indicates the running compiler is older than `minimum_temzunari_version`.
	ErrMinimumVersionMismatch = errors.New("temzunari version does not meet minimum_temzunari_version")
)

// PackageMeta describes the `[package]` section of `temzunari.toml`.
type PackageMeta struct {
	Name                    string
	Version                 string
	License                 string
	Entry                   string
	Kind                    string // "bin" or "lib"
	Target                  string
	MinimumTemzunariVersion string
}

// DependencySpec describes a single decentralized dependency entry under `[dependencies]`.
type DependencySpec struct {
	Name    string
	Path    string
	URL     string
	Git     string
	Rev     string
	SHA256  string
	License string
}

// BuildConfig describes the `[build]` section of `temzunari.toml`.
type BuildConfig struct {
	Script     string
	WatchPaths []string
	EnvVars    []string
}

// SecurityConfig describes the `[security]` boundary in `temzunari.toml`.
type SecurityConfig struct {
	AllowBuildScripts []string
}

// Manifest represents a parsed `temzunari.toml` project or workspace manifest.
type Manifest struct {
	RootDir               string
	Package               PackageMeta
	Dependencies          map[string]DependencySpec
	WorkspaceMembers      []string
	WorkspaceExclude      []string
	WorkspaceDependencies map[string]DependencySpec
	Build                 BuildConfig
	Security              SecurityConfig
}

// LoadManifest reads and parses `temzunari.toml` from dir.
func LoadManifest(dir string) (*Manifest, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve project dir %q: %w", dir, err)
	}

	manifestPath := filepath.Join(absDir, ManifestFileName)

	data, err := readFileInDir(absDir, ManifestFileName)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w in %q", ErrManifestNotFound, absDir)
		}

		return nil, fmt.Errorf("read %q: %w", manifestPath, err)
	}

	return ParseManifest(absDir, string(data))
}

// ParseManifest parses `temzunari.toml` text anchored at rootDir.
func ParseManifest(rootDir, content string) (*Manifest, error) {
	doc, err := ParseTOML(content)
	if err != nil {
		return nil, err
	}

	manifest := &Manifest{
		RootDir: rootDir,
		Package: PackageMeta{
			Name:                    "",
			Version:                 "0.1.0",
			License:                 "MIT",
			Entry:                   "",
			Kind:                    "bin",
			Target:                  "",
			MinimumTemzunariVersion: "",
		},
		Dependencies:          make(map[string]DependencySpec),
		WorkspaceMembers:      nil,
		WorkspaceExclude:      nil,
		WorkspaceDependencies: make(map[string]DependencySpec),
		Build:                 BuildConfig{Script: "", WatchPaths: nil, EnvVars: nil},
		Security:              SecurityConfig{AllowBuildScripts: nil},
	}

	populatePackageMeta(&manifest.Package, doc.Tables["package"])
	populateDependencies(manifest.Dependencies, doc.Tables["dependencies"])
	populateWorkspace(manifest, doc.Tables["workspace"])
	populateDependencies(manifest.WorkspaceDependencies, doc.Tables["workspace.dependencies"])
	populateBuildConfig(&manifest.Build, doc.Tables["build"])
	populateSecurityConfig(&manifest.Security, doc.Tables["security"])

	if manifest.Package.Entry == "" {
		if manifest.Package.Kind == "lib" {
			manifest.Package.Entry = "src/lib.tmznr"
		} else {
			manifest.Package.Entry = "src/main.tmznr"
		}
	}

	return manifest, nil
}

func populatePackageMeta(meta *PackageMeta, tbl map[string]any) {
	if tbl == nil {
		return
	}

	if val, ok := tbl["name"].(string); ok {
		meta.Name = val
	}

	if val, ok := tbl["version"].(string); ok {
		meta.Version = val
	}

	if val, ok := tbl["license"].(string); ok {
		meta.License = val
	}

	if val, ok := tbl["entry"].(string); ok {
		meta.Entry = val
	}

	if val, ok := tbl["kind"].(string); ok {
		meta.Kind = val
	}

	if val, ok := tbl["target"].(string); ok {
		meta.Target = val
	}

	if val, ok := tbl["minimum_temzunari_version"].(string); ok {
		meta.MinimumTemzunariVersion = val
	}
}

func populateDependencies(deps map[string]DependencySpec, tbl map[string]any) {
	if tbl == nil {
		return
	}

	for name, rawVal := range tbl {
		deps[name] = parseDependencySpec(name, rawVal)
	}
}

func parseDependencySpec(name string, rawVal any) DependencySpec {
	spec := DependencySpec{
		Name:    name,
		Path:    "",
		URL:     "",
		Git:     "",
		Rev:     "",
		SHA256:  "",
		License: "",
	}

	switch typed := rawVal.(type) {
	case string:
		spec.Path = typed
	case map[string]any:
		spec.Path = stringField(typed, "path")
		spec.URL = stringField(typed, "url")
		spec.Git = stringField(typed, "git")
		spec.Rev = stringField(typed, "rev")
		spec.SHA256 = stringField(typed, "sha256")
		spec.License = stringField(typed, "license")
	}

	return spec
}

func populateWorkspace(manifest *Manifest, tbl map[string]any) {
	if tbl == nil {
		return
	}

	if arr, ok := tbl["members"].([]string); ok {
		manifest.WorkspaceMembers = arr
	}

	if arr, ok := tbl["exclude"].([]string); ok {
		manifest.WorkspaceExclude = arr
	}
}

func populateBuildConfig(cfg *BuildConfig, tbl map[string]any) {
	if tbl == nil {
		return
	}

	if val, ok := tbl["script"].(string); ok {
		cfg.Script = val
	}

	if arr, ok := tbl["watch_paths"].([]string); ok {
		cfg.WatchPaths = arr
	}

	if arr, ok := tbl["env_vars"].([]string); ok {
		cfg.EnvVars = arr
	}
}

func populateSecurityConfig(cfg *SecurityConfig, tbl map[string]any) {
	if tbl == nil {
		return
	}

	if arr, ok := tbl["allow_build_scripts"].([]string); ok {
		cfg.AllowBuildScripts = arr
	}
}

// CheckMinVersion verifies that currentVer satisfies minVer unless ignoreMin is true.
func CheckMinVersion(currentVer, minVer string, ignoreMin bool) error {
	if minVer == "" || ignoreMin {
		return nil
	}

	cur, okCur := parseSemVer(currentVer)
	req, okReq := parseSemVer(minVer)

	if !okCur || !okReq {
		return nil
	}

	if compareSemVer(cur, req) < 0 {
		return fmt.Errorf(
			"%w: project requires temzunari >= %s, but current version is %s "+
				"(upgrade temzunari or pass --ignore-min-version to override)",
			ErrMinimumVersionMismatch, minVer, currentVer,
		)
	}

	return nil
}

type semVer struct {
	major int
	minor int
	patch int
}

const (
	semVerMinParts   = 2
	semVerPatchParts = 3
)

func parseSemVer(raw string) (semVer, bool) {
	clean := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexAny(clean, "-+"); idx >= 0 {
		clean = clean[:idx]
	}

	parts := strings.Split(clean, ".")
	if len(parts) < semVerMinParts {
		return semVer{major: 0, minor: 0, patch: 0}, false
	}

	major, err1 := strconv.Atoi(parts[0])
	minor, err2 := strconv.Atoi(parts[1])

	if err1 != nil || err2 != nil {
		return semVer{major: 0, minor: 0, patch: 0}, false
	}

	patch := 0

	if len(parts) >= semVerPatchParts {
		parsed, err3 := strconv.Atoi(parts[2])
		if err3 != nil {
			return semVer{major: 0, minor: 0, patch: 0}, false
		}

		patch = parsed
	}

	return semVer{major: major, minor: minor, patch: patch}, true
}

func compareSemVer(left, right semVer) int {
	if left.major != right.major {
		return left.major - right.major
	}

	if left.minor != right.minor {
		return left.minor - right.minor
	}

	return left.patch - right.patch
}
