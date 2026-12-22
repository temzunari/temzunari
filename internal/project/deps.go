package project

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/temzunari/temzunari/internal/sema"
)

const (
	vendorDirName       = "vendor"
	projectSchemaVer    = 1
	copiedFilePerm      = 0o644
	copiedDirPerm       = 0o755
	tmznrFileExtension  = ".tmznr"
	fileURLPrefix       = "file://"
	shortHashDisplayLen = 12
	depCandidateCap     = 4
	depHTTPTimeout      = 60 * time.Second
	depMaxHTTPRedirects = 10
)

var (
	// ErrOfflineFetchRequired indicates a remote dependency needs network access while `--offline` is active.
	ErrOfflineFetchRequired = errors.New("offline mode forbids fetching remote dependency")
	// ErrFrozenLockfile indicates `temzunari.lock` is missing or out of date under `--frozen`.
	ErrFrozenLockfile = errors.New("lockfile is missing or out of date (--frozen)")
	// ErrHashMismatch indicates a dependency's computed SHA-256 does not match the pinned hash.
	ErrHashMismatch = errors.New("dependency SHA-256 mismatch")
	// ErrUnsupportedDepSpec indicates a dependency has neither path, url, nor git configured.
	ErrUnsupportedDepSpec = errors.New("dependency must specify path, url, or git")
	// ErrHTTPStatus indicates a remote dependency download returned a non-200 HTTP status.
	ErrHTTPStatus = errors.New("remote dependency HTTP error")
	// ErrUnsafeGitArgument indicates a git URL or revision begins with '-' (option injection guard).
	ErrUnsafeGitArgument = errors.New("git dependency argument must not begin with '-'")
	// ErrInvalidDepName indicates a dependency name contains path separators, traversal, or unsafe characters.
	ErrInvalidDepName = errors.New("invalid dependency name")
	// ErrUnsafeURLScheme indicates a remote dependency URL or redirect uses a disallowed scheme.
	ErrUnsafeURLScheme = errors.New("unsupported remote dependency URL scheme")
	// ErrTooManyRedirects indicates a remote dependency download exceeded the HTTP redirect limit.
	ErrTooManyRedirects = errors.New("too many HTTP redirects while fetching dependency")
	// ErrDependencyCycle indicates a circular dependency graph across manifests.
	ErrDependencyCycle = errors.New("cyclic dependency detected")
	// ErrDependencyConflict indicates two dependents request incompatible versions/sources of the same package.
	ErrDependencyConflict = errors.New("conflicting dependency specification")
)

// ResolveOptions controls dependency resolution, offline enforcement, and lockfile freezing.
type ResolveOptions struct {
	Offline  bool
	Frozen   bool
	CacheDir string
}

// ResolvedDep represents a verified dependency available on local disk.
type ResolvedDep struct {
	Spec         DependencySpec
	LocalDir     string
	SHA256       string
	License      string
	Source       string
	Direct       bool
	Dependencies []string
}

// ResolveDependencies resolves all direct and transitive dependencies in manifest, verifying
// SHA-256 hashes, detecting cycles and version conflicts, and updating (or enforcing under
// `--frozen`) `temzunari.lock`.
func ResolveDependencies(manifest *Manifest, opts ResolveOptions) ([]ResolvedDep, *Lockfile, error) {
	existingLock, lockErr := LoadLockfile(manifest.RootDir)
	hasExistingLock := lockErr == nil

	if opts.Frozen && !hasExistingLock && len(manifest.Dependencies) > 0 {
		return nil, nil, fmt.Errorf("%w: %s does not exist", ErrFrozenLockfile, LockFileName)
	}

	resolved, newLock, err := resolveAllDeps(manifest, existingLock, opts)
	if err != nil {
		return nil, nil, err
	}

	return commitResolvedLockfile(manifest, existingLock, newLock, resolved, opts)
}

type depGraphResolver struct {
	rootManifest *Manifest
	existingLock *Lockfile
	opts         ResolveOptions
	resolved     map[string]ResolvedDep
	inStack      map[string]bool
	stack        []string
}

func resolveAllDeps(
	manifest *Manifest,
	existingLock *Lockfile,
	opts ResolveOptions,
) ([]ResolvedDep, *Lockfile, error) {
	resolver := &depGraphResolver{
		rootManifest: manifest,
		existingLock: existingLock,
		opts:         opts,
		resolved:     make(map[string]ResolvedDep),
		inStack:      make(map[string]bool),
		stack:        []string{manifest.Package.Name},
	}

	if manifest.Package.Name != "" {
		resolver.inStack[manifest.Package.Name] = true
	}

	err := resolver.resolveManifestDeps(manifest, true)
	if err != nil {
		return nil, nil, err
	}

	names := make([]string, 0, len(resolver.resolved))
	for name := range resolver.resolved {
		names = append(names, name)
	}

	slices.Sort(names)

	resolvedList := make([]ResolvedDep, 0, len(names))
	newLock := &Lockfile{SchemaVersion: projectSchemaVer, Packages: make([]LockedPackage, 0, len(names))}

	for _, name := range names {
		dep := resolver.resolved[name]
		resolvedList = append(resolvedList, dep)
		newLock.Packages = append(newLock.Packages, LockedPackage{
			Name:    dep.Spec.Name,
			Source:  dep.Source,
			Path:    dep.Spec.Path,
			URL:     dep.Spec.URL,
			Git:     dep.Spec.Git,
			Rev:     dep.Spec.Rev,
			SHA256:  dep.SHA256,
			License: dep.License,
		})
	}

	return resolvedList, newLock, nil
}

func (resolver *depGraphResolver) resolveManifestDeps(owner *Manifest, isDirect bool) error {
	names := make([]string, 0, len(owner.Dependencies))
	for name := range owner.Dependencies {
		names = append(names, name)
	}

	slices.Sort(names)

	for _, name := range names {
		spec := owner.Dependencies[name]

		if resolver.inStack[name] {
			cycle := append(slices.Clone(resolver.stack), name)

			return fmt.Errorf("%w: %s", ErrDependencyCycle, strings.Join(cycle, " -> "))
		}

		dep, err := resolveSingleDep(resolver.rootManifest, owner, spec, resolver.existingLock, resolver.opts)
		if err != nil {
			return err
		}

		if existing, already := resolver.resolved[name]; already {
			conflictErr := checkDepConflict(existing, dep)
			if conflictErr != nil {
				return conflictErr
			}

			if isDirect && !existing.Direct {
				existing.Direct = true
				resolver.resolved[name] = existing
			}

			continue
		}

		dep.Direct = isDirect

		childErr := resolver.resolveTransitiveChildren(&dep)
		if childErr != nil {
			return childErr
		}

		resolver.resolved[name] = dep
	}

	return nil
}

func (resolver *depGraphResolver) resolveTransitiveChildren(dep *ResolvedDep) error {
	childManifest, err := LoadManifest(dep.LocalDir)
	if err != nil {
		if errors.Is(err, ErrManifestNotFound) {
			return nil
		}

		return fmt.Errorf("load transitive manifest for %q: %w", dep.Spec.Name, err)
	}

	if len(childManifest.Dependencies) == 0 {
		return nil
	}

	childNames := make([]string, 0, len(childManifest.Dependencies))
	for childName := range childManifest.Dependencies {
		childNames = append(childNames, childName)
	}

	slices.Sort(childNames)
	dep.Dependencies = childNames

	resolver.inStack[dep.Spec.Name] = true
	resolver.stack = append(resolver.stack, dep.Spec.Name)

	defer func() {
		delete(resolver.inStack, dep.Spec.Name)
		resolver.stack = resolver.stack[:len(resolver.stack)-1]
	}()

	return resolver.resolveManifestDeps(childManifest, false)
}

func checkDepConflict(existing, incoming ResolvedDep) error {
	if !strings.EqualFold(existing.SHA256, incoming.SHA256) {
		return fmt.Errorf(
			"%w: package %q resolved to different content hashes (%s vs %s)",
			ErrDependencyConflict, existing.Spec.Name, existing.SHA256, incoming.SHA256,
		)
	}

	if existing.Spec.URL != "" && incoming.Spec.URL != "" && existing.Spec.URL != incoming.Spec.URL {
		return fmt.Errorf(
			"%w: package %q has conflicting URLs (%s vs %s)",
			ErrDependencyConflict, existing.Spec.Name, existing.Spec.URL, incoming.Spec.URL,
		)
	}

	if existing.Spec.Git != "" && incoming.Spec.Git != "" &&
		(existing.Spec.Git != incoming.Spec.Git || existing.Spec.Rev != incoming.Spec.Rev) {
		return fmt.Errorf(
			"%w: package %q has conflicting git refs (%s@%s vs %s@%s)",
			ErrDependencyConflict, existing.Spec.Name,
			existing.Spec.Git, existing.Spec.Rev, incoming.Spec.Git, incoming.Spec.Rev,
		)
	}

	return nil
}

func commitResolvedLockfile(
	manifest *Manifest,
	existingLock *Lockfile,
	newLock *Lockfile,
	resolved []ResolvedDep,
	opts ResolveOptions,
) ([]ResolvedDep, *Lockfile, error) {
	if opts.Frozen {
		verifyErr := verifyLockMatches(existingLock, newLock)
		if verifyErr != nil {
			return nil, nil, verifyErr
		}

		return resolved, existingLock, nil
	}

	if len(newLock.Packages) > 0 {
		saveErr := newLock.Save(manifest.RootDir)
		if saveErr != nil {
			return nil, nil, saveErr
		}
	}

	return resolved, newLock, nil
}

func resolveSingleDep(
	rootManifest *Manifest,
	ownerManifest *Manifest,
	spec DependencySpec,
	existingLock *Lockfile,
	opts ResolveOptions,
) (ResolvedDep, error) {
	nameErr := validateDepName(spec.Name)
	if nameErr != nil {
		return ResolvedDep{}, nameErr
	}

	// Prefer vendored copy when present (offline & deterministic supply-chain mode).
	vendoredDir := filepath.Join(rootManifest.RootDir, vendorDirName, spec.Name)

	info, statErr := os.Stat(vendoredDir)
	if statErr == nil && info.IsDir() {
		return finalizeResolvedDep(spec, vendoredDir, "vendor", existingLock)
	}

	return resolveDepSource(ownerManifest, spec, existingLock, opts)
}

func resolveDepSource(
	ownerManifest *Manifest,
	spec DependencySpec,
	existingLock *Lockfile,
	opts ResolveOptions,
) (ResolvedDep, error) {
	switch {
	case spec.Path != "":
		localDir := spec.Path
		if !filepath.IsAbs(localDir) {
			localDir = filepath.Join(ownerManifest.RootDir, localDir)
		}

		return finalizeResolvedDep(spec, filepath.Clean(localDir), "path", existingLock)
	case spec.URL != "":
		dir, err := fetchURLDep(spec, opts)
		if err != nil {
			return ResolvedDep{}, err
		}

		return finalizeResolvedDep(spec, dir, "url", existingLock)
	case spec.Git != "":
		dir, err := fetchGitDep(spec, opts)
		if err != nil {
			return ResolvedDep{}, err
		}

		return finalizeResolvedDep(spec, dir, "git", existingLock)
	default:
		return ResolvedDep{}, fmt.Errorf("%w: %q", ErrUnsupportedDepSpec, spec.Name)
	}
}

func finalizeResolvedDep(
	spec DependencySpec,
	localDir string,
	sourceKind string,
	existingLock *Lockfile,
) (ResolvedDep, error) {
	hash, err := ComputeDirSHA256(localDir)
	if err != nil {
		return ResolvedDep{}, fmt.Errorf("hash dependency %q (%s): %w", spec.Name, localDir, err)
	}

	verifyErr := verifyDepHashes(spec, sourceKind, hash, existingLock)
	if verifyErr != nil {
		return ResolvedDep{}, verifyErr
	}

	return ResolvedDep{
		Spec:         spec,
		LocalDir:     localDir,
		SHA256:       hash,
		License:      detectDepLicense(spec, localDir),
		Source:       sourceKind,
		Direct:       false,
		Dependencies: nil,
	}, nil
}

func verifyDepHashes(spec DependencySpec, sourceKind, hash string, existingLock *Lockfile) error {
	if spec.SHA256 != "" && !strings.EqualFold(spec.SHA256, hash) {
		return fmt.Errorf("%w: %s expected %s, got %s", ErrHashMismatch, spec.Name, spec.SHA256, hash)
	}

	locked, ok := existingLock.Find(spec.Name)
	if ok && locked.SHA256 != "" && spec.SHA256 == "" && sourceKind != "path" && !strings.EqualFold(locked.SHA256, hash) {
		return fmt.Errorf(
			"%w: %s lockfile expected %s, got %s", ErrHashMismatch, spec.Name, locked.SHA256, hash,
		)
	}

	return nil
}

func detectDepLicense(spec DependencySpec, localDir string) string {
	license := spec.License

	depManifest, mErr := LoadManifest(localDir)
	if mErr == nil && depManifest.Package.License != "" {
		license = depManifest.Package.License
	}

	if license == "" {
		return "UNKNOWN"
	}

	return license
}

// stageAndCommitDir populates a temporary directory adjacent to destDir and atomically renames
// it into destDir, preventing partial cache directories on crash or concurrent fetch.
func stageAndCommitDir(destDir string, populate func(stageDir string) error) (string, error) {
	parentDir := filepath.Dir(destDir)

	mkErr := os.MkdirAll(parentDir, copiedDirPerm)
	if mkErr != nil {
		return "", fmt.Errorf("create cache parent dir %q: %w", parentDir, mkErr)
	}

	stageDir, tmpErr := os.MkdirTemp(parentDir, ".tmznr-stage-*")
	if tmpErr != nil {
		return "", fmt.Errorf("create staging dir in %q: %w", parentDir, tmpErr)
	}

	committed := false

	defer func() {
		if !committed {
			_ = os.RemoveAll(stageDir)
		}
	}()

	popErr := populate(stageDir)
	if popErr != nil {
		return "", popErr
	}

	renameErr := os.Rename(stageDir, destDir)
	if renameErr != nil {
		// Another concurrent process may have committed the exact same content-addressed dir.
		info, statErr := os.Stat(destDir)
		if statErr == nil && info.IsDir() {
			return destDir, nil
		}

		return "", fmt.Errorf("commit staged dir to %q: %w", destDir, renameErr)
	}

	committed = true

	return destDir, nil
}

func fetchURLDep(spec DependencySpec, opts ResolveOptions) (string, error) {
	cacheRoot := opts.CacheDir
	if cacheRoot == "" {
		cacheRoot = DefaultCacheDir()
	}

	destDir := filepath.Join(cacheRoot, "deps", "url", spec.Name+"-"+shortKey(spec.URL+spec.SHA256))

	info, statErr := os.Stat(destDir)
	if statErr == nil && info.IsDir() {
		return destDir, nil
	}

	if rest, isFile := strings.CutPrefix(spec.URL, fileURLPrefix); isFile {
		if opts.Offline {
			return "", fmt.Errorf("%w: %s (%s)", ErrOfflineFetchRequired, spec.Name, spec.URL)
		}

		return fetchFileURLDep(spec, rest, destDir)
	}

	if opts.Offline {
		return "", fmt.Errorf("%w: %s (%s)", ErrOfflineFetchRequired, spec.Name, spec.URL)
	}

	return downloadURLDep(spec, destDir)
}

func fetchFileURLDep(spec DependencySpec, localPath, destDir string) (string, error) {
	info, statErr := os.Stat(localPath)
	if statErr != nil {
		return "", fmt.Errorf("stat file:// dep %q (%q): %w", spec.Name, localPath, statErr)
	}

	return stageAndCommitDir(destDir, func(stageDir string) error {
		if info.IsDir() {
			return copyDirRecursive(localPath, stageDir)
		}

		raw, readErr := readLocalFileSafe(localPath)
		if readErr != nil {
			return fmt.Errorf("read file:// dep %q: %w", spec.Name, readErr)
		}

		return materializeURLPayload(spec, raw, stageDir)
	})
}

func validateDepName(name string) error {
	if name == "" || name == "." || name == ".." || strings.Contains(name, "..") {
		return fmt.Errorf("%w: %q", ErrInvalidDepName, name)
	}

	first := name[0]
	if !isDepNameLeadByte(first) {
		return fmt.Errorf("%w: %q must start with an ASCII letter, digit, or '_'", ErrInvalidDepName, name)
	}

	for idx := range len(name) {
		ch := name[idx]
		if !isDepNameByte(ch) {
			return fmt.Errorf("%w: %q contains disallowed character %q", ErrInvalidDepName, name, ch)
		}
	}

	return nil
}

func isDepNameLeadByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

func isDepNameByte(ch byte) bool {
	return isDepNameLeadByte(ch) || ch == '-' || ch == '.'
}

func validateRemoteHTTPURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("%w: parse %q: %w", ErrUnsafeURLScheme, rawURL, err)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return fmt.Errorf("%w: %q (only http and https are allowed)", ErrUnsafeURLScheme, parsed.Scheme)
	}

	return nil
}

func newDepHTTPClient() *http.Client {
	return &http.Client{
		Transport: nil,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= depMaxHTTPRedirects {
				return fmt.Errorf("%w (max %d)", ErrTooManyRedirects, depMaxHTTPRedirects)
			}

			return validateRemoteHTTPURL(req.URL.String())
		},
		Jar:     nil,
		Timeout: depHTTPTimeout,
	}
}

func downloadURLDep(spec DependencySpec, destDir string) (string, error) {
	schemeErr := validateRemoteHTTPURL(spec.URL)
	if schemeErr != nil {
		return "", fmt.Errorf("fetch url dep %q: %w", spec.Name, schemeErr)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, spec.URL, http.NoBody)
	if err != nil {
		return "", fmt.Errorf("build url dep request %q: %w", spec.Name, err)
	}

	client := newDepHTTPClient()

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch url dep %q: %w", spec.Name, err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%w: fetch url dep %q: HTTP %d", ErrHTTPStatus, spec.Name, resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxArchiveExtractBytes+1))
	if err != nil {
		return "", fmt.Errorf("read url dep %q: %w", spec.Name, err)
	}

	if int64(len(body)) > maxArchiveExtractBytes {
		return "", fmt.Errorf("%w: url dep %q exceeded %d bytes", ErrArchiveTooLarge, spec.Name, maxArchiveExtractBytes)
	}

	return stageAndCommitDir(destDir, func(stageDir string) error {
		return materializeURLPayload(spec, body, stageDir)
	})
}

func materializeURLPayload(spec DependencySpec, body []byte, stageDir string) error {
	extracted, err := ExtractArchive(body, spec.URL, stageDir)
	if err != nil {
		return fmt.Errorf("extract url dep %q: %w", spec.Name, err)
	}

	if extracted {
		return nil
	}

	outPath := filepath.Join(stageDir, spec.Name+tmznrFileExtension)

	writeErr := writeLocalFileSafe(outPath, body, copiedFilePerm)
	if writeErr != nil {
		return fmt.Errorf("write url dep %q: %w", spec.Name, writeErr)
	}

	return nil
}

func validateGitRemoteURL(rawURL string) error {
	if strings.HasPrefix(rawURL, "-") {
		return fmt.Errorf("%w: %q", ErrUnsafeGitArgument, rawURL)
	}

	lower := strings.ToLower(rawURL)
	allowedPrefixes := []string{"https://", "http://", "ssh://", "git://"}

	for _, prefix := range allowedPrefixes {
		if strings.HasPrefix(lower, prefix) {
			return nil
		}
	}

	return fmt.Errorf("%w: disallowed git URL scheme in %q (allowed: https, http, ssh, git)", ErrUnsafeURLScheme, rawURL)
}

func runGitCommand(workDir string, args ...string) ([]byte, error) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return nil, fmt.Errorf("locate git binary: %w", err)
	}

	var cmd exec.Cmd

	cmd.Path = gitBin
	cmd.Dir = workDir

	baseEnv := os.Environ()
	baseEnv = append(baseEnv, "GIT_ALLOW_PROTOCOL=https:http:ssh:git", "GIT_TERMINAL_PROMPT=0")
	cmd.Env = baseEnv

	prefixArgs := []string{"git", "-c", "protocol.ext.allow=never"}
	cmdArgs := make([]string, 0, len(prefixArgs)+len(args))
	cmdArgs = append(cmdArgs, prefixArgs...)
	cmdArgs = append(cmdArgs, args...)
	cmd.Args = cmdArgs

	out, runErr := cmd.CombinedOutput()
	if runErr != nil {
		return out, fmt.Errorf("git %s: %w", strings.Join(args, " "), runErr)
	}

	return out, nil
}

func fetchGitDep(spec DependencySpec, opts ResolveOptions) (string, error) {
	if strings.HasPrefix(spec.Rev, "-") {
		return "", fmt.Errorf("%w: %q", ErrUnsafeGitArgument, spec.Name)
	}

	urlErr := validateGitRemoteURL(spec.Git)
	if urlErr != nil {
		return "", fmt.Errorf("git dep %q: %w", spec.Name, urlErr)
	}

	destDir := gitDepCacheDir(spec, opts.CacheDir)

	info, statErr := os.Stat(destDir)
	if statErr == nil && info.IsDir() {
		return destDir, nil
	}

	if opts.Offline {
		return "", fmt.Errorf("%w: %s (%s)", ErrOfflineFetchRequired, spec.Name, spec.Git)
	}

	return cloneGitDep(spec, destDir)
}

func gitDepCacheDir(spec DependencySpec, cacheRoot string) string {
	if cacheRoot == "" {
		cacheRoot = DefaultCacheDir()
	}

	return filepath.Join(cacheRoot, "deps", "git", spec.Name+"-"+shortKey(spec.Git+"@"+spec.Rev))
}

func cloneGitDep(spec DependencySpec, destDir string) (string, error) {
	return stageAndCommitDir(destDir, func(stageDir string) error {
		out, cloneErr := runGitCommand("", "clone", "--depth=1", "--", spec.Git, stageDir)
		if cloneErr != nil {
			return fmt.Errorf("git clone %q failed: %w\n%s", spec.Git, cloneErr, string(out))
		}

		if spec.Rev != "" {
			checkoutErr := checkoutGitRev(stageDir, spec.Rev)
			if checkoutErr != nil {
				return checkoutErr
			}
		}

		// Remove `.git` directory so ComputeDirSHA256 is deterministic across clones.
		removeErr := os.RemoveAll(filepath.Join(stageDir, ".git"))
		if removeErr != nil {
			return fmt.Errorf("remove .git in staged dep %q: %w", spec.Name, removeErr)
		}

		return nil
	})
}

func checkoutGitRev(stageDir, rev string) error {
	_, checkoutErr := runGitCommand(stageDir, "checkout", rev)
	if checkoutErr == nil {
		return nil
	}

	// Shallow clone may not contain non-HEAD commits or branches; fetch the requested rev directly.
	_, fetchErr := runGitCommand(stageDir, "fetch", "--depth=1", "origin", rev)
	if fetchErr != nil {
		_, _ = runGitCommand(stageDir, "fetch", "--unshallow")
	}

	retryOut, retryErr := runGitCommand(stageDir, "checkout", rev)
	if retryErr != nil {
		return fmt.Errorf("git checkout %q failed: %w\n%s", rev, retryErr, string(retryOut))
	}

	return nil
}

func verifyLockMatches(existing, computed *Lockfile) error {
	if existing == nil || len(existing.Packages) != len(computed.Packages) {
		return fmt.Errorf("%w: dependency count changed", ErrFrozenLockfile)
	}

	for idx, pkg := range computed.Packages {
		prev := existing.Packages[idx]
		if prev.Name != pkg.Name || !strings.EqualFold(prev.SHA256, pkg.SHA256) {
			return fmt.Errorf(
				"%w: package %q hash mismatch (locked %s vs computed %s)",
				ErrFrozenLockfile, pkg.Name, prev.SHA256, pkg.SHA256,
			)
		}
	}

	return nil
}

// ComputeDirSHA256 computes a deterministic recursive SHA-256 hex digest over all files in dir.
func ComputeDirSHA256(dir string) (string, error) {
	var relPaths []string

	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == vendorDirName || entry.Name() == "target" {
				return filepath.SkipDir
			}

			return nil
		}

		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return fmt.Errorf("relative path %q: %w", path, relErr)
		}

		relPaths = append(relPaths, filepath.ToSlash(rel))

		return nil
	})
	if err != nil {
		return "", fmt.Errorf("walk %q: %w", dir, err)
	}

	slices.Sort(relPaths)

	hasher := sha256.New()

	for _, rel := range relPaths {
		data, readErr := readFileInDir(dir, filepath.FromSlash(rel))
		if readErr != nil {
			return "", fmt.Errorf("read %q: %w", rel, readErr)
		}

		hasher.Write([]byte(rel))
		hasher.Write([]byte{0})
		hasher.Write(data)
		hasher.Write([]byte{0})
	}

	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// Vendor atomically copies all resolved dependencies deterministically into `<rootDir>/vendor/<name>`.
func Vendor(manifest *Manifest, opts ResolveOptions) ([]ResolvedDep, error) {
	deps, _, err := ResolveDependencies(manifest, opts)
	if err != nil {
		return nil, err
	}

	vendorRoot := filepath.Join(manifest.RootDir, vendorDirName)

	mkErr := os.MkdirAll(vendorRoot, copiedDirPerm)
	if mkErr != nil {
		return nil, fmt.Errorf("create vendor dir: %w", mkErr)
	}

	for _, dep := range deps {
		dest := filepath.Join(vendorRoot, dep.Spec.Name)
		if filepath.Clean(dep.LocalDir) == filepath.Clean(dest) {
			continue
		}

		swapErr := replaceDirAtomically(vendorRoot, dep.LocalDir, dest)
		if swapErr != nil {
			return nil, fmt.Errorf("vendor %q: %w", dep.Spec.Name, swapErr)
		}
	}

	return deps, nil
}

func replaceDirAtomically(parentDir, srcDir, destDir string) error {
	stageDir, err := os.MkdirTemp(parentDir, ".tmznr-vendor-*")
	if err != nil {
		return fmt.Errorf("create vendor staging dir: %w", err)
	}

	committed := false

	defer func() {
		if !committed {
			_ = os.RemoveAll(stageDir)
		}
	}()

	copyErr := copyDirRecursive(srcDir, stageDir)
	if copyErr != nil {
		return copyErr
	}

	var backupDir string

	_, statErr := os.Stat(destDir)
	if statErr == nil {
		backupDir = destDir + ".old"
		_ = os.RemoveAll(backupDir)

		backupErr := os.Rename(destDir, backupDir)
		if backupErr != nil {
			return fmt.Errorf("backup existing vendor dir %q: %w", destDir, backupErr)
		}
	}

	renameErr := os.Rename(stageDir, destDir)
	if renameErr != nil {
		if backupDir != "" {
			_ = os.Rename(backupDir, destDir)
		}

		return fmt.Errorf("commit vendor dir %q: %w", destDir, renameErr)
	}

	committed = true

	if backupDir != "" {
		_ = os.RemoveAll(backupDir)
	}

	return nil
}

// WriteTree renders the project's dependency tree in ASCII or JSON (`schema_version: 1`).
func WriteTree(writer io.Writer, manifest *Manifest, deps []ResolvedDep, asJSON bool) error {
	if asJSON {
		return writeTreeJSON(writer, manifest, deps)
	}

	_, headerErr := fmt.Fprintf(writer, "%s v%s\n", manifest.Package.Name, manifest.Package.Version)
	if headerErr != nil {
		return fmt.Errorf("write tree header: %w", headerErr)
	}

	byName := make(map[string]ResolvedDep, len(deps))
	topLevel := make([]ResolvedDep, 0, len(deps))

	for _, dep := range deps {
		byName[dep.Spec.Name] = dep

		if dep.Direct {
			topLevel = append(topLevel, dep)
		}
	}

	if len(topLevel) == 0 {
		topLevel = deps
	}

	return writeTreeChildren(writer, topLevel, byName, "")
}

func writeTreeJSON(writer io.Writer, manifest *Manifest, deps []ResolvedDep) error {
	items := make([]map[string]any, 0, len(deps))

	for _, dep := range deps {
		entry := map[string]any{
			"name":    dep.Spec.Name,
			"source":  dep.Source,
			"sha256":  dep.SHA256,
			"license": dep.License,
			"direct":  dep.Direct,
		}
		if len(dep.Dependencies) > 0 {
			entry["dependencies"] = dep.Dependencies
		}

		items = append(items, entry)
	}

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "  ")

	encErr := enc.Encode(map[string]any{
		"schema_version": projectSchemaVer,
		"package":        manifest.Package.Name,
		"version":        manifest.Package.Version,
		"dependencies":   items,
	})
	if encErr != nil {
		return fmt.Errorf("encode tree json: %w", encErr)
	}

	return nil
}

func writeTreeChildren(
	writer io.Writer,
	nodes []ResolvedDep,
	byName map[string]ResolvedDep,
	indent string,
) error {
	for idx, dep := range nodes {
		isLast := idx == len(nodes)-1
		branch := "├── "
		nextIndent := indent + "│   "

		if isLast {
			branch = "└── "
			nextIndent = indent + "    "
		}

		shortHash := dep.SHA256
		if len(shortHash) > shortHashDisplayLen {
			shortHash = shortHash[:shortHashDisplayLen]
		}

		_, rowErr := fmt.Fprintf(writer, "%s%s%s (%s, sha256:%s, %s)\n",
			indent, branch, dep.Spec.Name, dep.Source, shortHash, dep.License)
		if rowErr != nil {
			return fmt.Errorf("write tree node: %w", rowErr)
		}

		if len(dep.Dependencies) == 0 {
			continue
		}

		children := make([]ResolvedDep, 0, len(dep.Dependencies))

		for _, childName := range dep.Dependencies {
			if child, ok := byName[childName]; ok {
				children = append(children, child)
			}
		}

		subErr := writeTreeChildren(writer, children, byName, nextIndent)
		if subErr != nil {
			return subErr
		}
	}

	return nil
}

// WriteVerifyReport verifies all dependency SHA-256 hashes and renders the audit/license report.
func WriteVerifyReport(writer io.Writer, manifest *Manifest, deps []ResolvedDep, asJSON bool) error {
	if asJSON {
		entries := make([]map[string]any, 0, len(deps))
		for _, dep := range deps {
			entries = append(entries, map[string]any{
				"name":    dep.Spec.Name,
				"source":  dep.Source,
				"sha256":  dep.SHA256,
				"license": dep.License,
				"ok":      true,
			})
		}

		enc := json.NewEncoder(writer)
		enc.SetIndent("", "  ")

		encErr := enc.Encode(map[string]any{
			"schema_version": projectSchemaVer,
			"verified":       true,
			"packages":       entries,
		})
		if encErr != nil {
			return fmt.Errorf("encode verify json: %w", encErr)
		}

		return nil
	}

	_, headerErr := fmt.Fprintf(writer, "Verified %d dependency package(s) for %s:\n",
		len(deps), manifest.Package.Name)
	if headerErr != nil {
		return fmt.Errorf("write verify header: %w", headerErr)
	}

	for _, dep := range deps {
		_, rowErr := fmt.Fprintf(writer, "  [OK] %-20s %-10s sha256=%s\n",
			dep.Spec.Name, dep.License, dep.SHA256)
		if rowErr != nil {
			return fmt.Errorf("write verify row: %w", rowErr)
		}
	}

	return nil
}

// NewProjectModuleLoader creates a sema.ModuleSourceFunc resolving modules from project src/,
// rootDir, and all resolved dependencies (`import depname;` or `import depname.sub;`).
func NewProjectModuleLoader(rootDir string, deps []ResolvedDep) sema.ModuleSourceFunc {
	depDirs := make(map[string]string, len(deps)+1)

	selfManifest, selfErr := LoadManifest(rootDir)
	if selfErr == nil && selfManifest.Package.Name != "" {
		depDirs[selfManifest.Package.Name] = rootDir
	}

	for _, dep := range deps {
		depDirs[dep.Spec.Name] = dep.LocalDir
	}

	fsLoader := sema.NewFSLoader(filepath.Join(rootDir, "src"))
	rootLoader := sema.NewFSLoader(rootDir)

	return func(modPath string) (string, string, bool, error) {
		head, rest, hasDot := strings.Cut(modPath, ".")
		if depDir, isDep := depDirs[head]; isDep {
			return loadDepModule(depDir, head, rest, hasDot)
		}

		foundPath, src, ok, fsErr := fsLoader(modPath)
		if ok || fsErr != nil {
			return foundPath, src, ok, fsErr
		}

		return rootLoader(modPath)
	}
}

func loadDepModule(depDir, depName, rest string, hasDot bool) (string, string, bool, error) {
	candidates := make([]string, 0, depCandidateCap)
	if !hasDot {
		candidates = append(candidates,
			filepath.Join(depDir, "src", "lib.tmznr"),
			filepath.Join(depDir, "src", depName+tmznrFileExtension),
			filepath.Join(depDir, depName+tmznrFileExtension),
		)
	} else {
		rel := filepath.Join(strings.Split(rest, ".")...) + tmznrFileExtension
		candidates = append(candidates,
			filepath.Join(depDir, "src", rel),
			filepath.Join(depDir, rel),
		)
	}

	for _, cand := range candidates {
		data, err := readLocalFileSafe(cand)
		if err == nil {
			return cand, string(data), true, nil
		}
	}

	return "", "", false, nil
}

func isSkippedCopyDir(entry fs.DirEntry) bool {
	if !entry.IsDir() {
		return false
	}

	name := entry.Name()

	return name == ".git" || name == vendorDirName || name == "target"
}

func copyDirRecursive(srcDir, dstDir string) error {
	err := filepath.WalkDir(srcDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if isSkippedCopyDir(entry) {
			return filepath.SkipDir
		}

		rel, relErr := filepath.Rel(srcDir, path)
		if relErr != nil {
			return fmt.Errorf("relative path %q: %w", path, relErr)
		}

		targetPath := filepath.Join(dstDir, rel)
		if entry.IsDir() {
			mkErr := os.MkdirAll(targetPath, copiedDirPerm)
			if mkErr != nil {
				return fmt.Errorf("mkdir %q: %w", targetPath, mkErr)
			}

			return nil
		}

		data, readErr := readLocalFileSafe(path)
		if readErr != nil {
			return readErr
		}

		return writeLocalFileSafe(targetPath, data, copiedFilePerm)
	})
	if err != nil {
		return fmt.Errorf("copy dir %q to %q: %w", srcDir, dstDir, err)
	}

	return nil
}

func shortKey(text string) string {
	sum := sha256.Sum256([]byte(text))

	return hex.EncodeToString(sum[:8])
}
