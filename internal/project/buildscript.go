package project

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	buildScriptOutKeyLen = 12
	stepDirectiveParts   = 4
)

// ErrBuildScriptDenied indicates an external dependency contains a `build.tmznr`
// that is not explicitly allowlisted in `[security] allow_build_scripts`.
var ErrBuildScriptDenied = errors.New("external dependency build.tmznr is denied by default security policy")

// BuildScriptOptions configures native compilation, caching, and capability sandboxing for `build.tmznr`.
type BuildScriptOptions struct {
	CacheDir string
	OutDir   string
	Policy   *SandboxPolicy
}

// BuildScriptResult holds the explicit capability outputs produced by a `build.tmznr` evaluation.
type BuildScriptResult struct {
	Executed       bool
	CacheKey       string
	ExtraLinkPaths []string
	Defines        map[string]string
	WatchedPaths   []string
	WatchedEnvVars []string
	Steps          []BuildStep
	GeneratedFiles []string
	Sandbox        SandboxReport
	Stdout         string
	Stderr         string
}

// CheckExternalBuildScriptBoundary enforces the security boundary for all external dependencies:
// root project `build.tmznr` is allowed, while dependency `build.tmznr` is DENIED by default
// unless explicitly listed in `[security] allow_build_scripts`.
func CheckExternalBuildScriptBoundary(root *Manifest, deps []ResolvedDep) error {
	if root == nil {
		return nil
	}

	allowed := make(map[string]bool, len(root.Security.AllowBuildScripts))
	for _, name := range root.Security.AllowBuildScripts {
		allowed[name] = true
	}

	for _, dep := range deps {
		scriptName, hasScript := detectExternalBuildScript(dep.LocalDir)
		if !hasScript {
			continue
		}

		if !allowed[dep.Spec.Name] {
			return fmt.Errorf(
				"%w: dependency %q has %s; add %q to [security] allow_build_scripts in %s to permit",
				ErrBuildScriptDenied, dep.Spec.Name, scriptName, dep.Spec.Name, ManifestFileName,
			)
		}
	}

	return nil
}

func detectExternalBuildScript(depDir string) (string, bool) {
	_, statErr := os.Stat(filepath.Join(depDir, BuildScriptFileName))
	if statErr == nil {
		return BuildScriptFileName, true
	}

	depManifest, err := LoadManifest(depDir)
	if err == nil && depManifest.Build.Script != "" {
		return depManifest.Build.Script, true
	}

	return "", false
}

// ComputeBuildScriptCacheKey computes a deterministic SHA-256 key over `build.tmznr`,
// declared watch paths, and declared environment variable values (capability-isolated).
func ComputeBuildScriptCacheKey(manifest *Manifest) (string, bool, error) {
	if manifest == nil {
		return "", false, nil
	}

	scriptRel := manifest.Build.Script
	if scriptRel == "" {
		scriptRel = BuildScriptFileName
	}

	scriptBytes, err := readFileInDir(manifest.RootDir, scriptRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}

		return "", false, fmt.Errorf("read build script %q: %w", scriptRel, err)
	}

	hasher := sha256.New()
	hasher.Write([]byte("build.tmznr\x00"))
	hasher.Write(scriptBytes)

	watchPaths := slices.Clone(manifest.Build.WatchPaths)
	slices.Sort(watchPaths)

	for _, rel := range watchPaths {
		hasher.Write([]byte("path:" + rel + "\x00"))

		data, readErr := readFileInDir(manifest.RootDir, rel)
		if readErr == nil {
			hasher.Write(data)
		}
	}

	envVars := slices.Clone(manifest.Build.EnvVars)
	slices.Sort(envVars)

	for _, envKey := range envVars {
		hasher.Write([]byte("env:" + envKey + "=" + os.Getenv(envKey) + "\x00"))
	}

	return hex.EncodeToString(hasher.Sum(nil)), true, nil
}

// EvaluateBuildScript compiles and runs a project's opt-in `build.tmznr` natively (Linux x86-64)
// inside a Landlock LSM + seccomp-bpf capability sandbox (ADR-12), evaluates its declarative
// build step DAG, and returns the emitted defines, link paths, generated files, and sandbox telemetry.
func EvaluateBuildScript(manifest *Manifest) (BuildScriptResult, error) {
	return EvaluateBuildScriptWithOptions(manifest, BuildScriptOptions{
		CacheDir: "",
		OutDir:   "",
		Policy:   nil,
	})
}

// EvaluateBuildScriptWithOptions runs `build.tmznr` with explicit cache, output directory, and sandbox policy.
func EvaluateBuildScriptWithOptions(manifest *Manifest, opts BuildScriptOptions) (BuildScriptResult, error) {
	key, exists, err := ComputeBuildScriptCacheKey(manifest)
	if err != nil || !exists {
		return emptyBuildScriptResult(), err
	}

	scriptRel := manifest.Build.Script
	if scriptRel == "" {
		scriptRel = BuildScriptFileName
	}

	raw, err := readFileInDir(manifest.RootDir, scriptRel)
	if err != nil {
		return BuildScriptResult{}, fmt.Errorf("read build script: %w", err)
	}

	outDir := opts.OutDir
	if outDir == "" {
		outDir = filepath.Join(manifest.RootDir, "target", "build-out", key[:min(buildScriptOutKeyLen, len(key))])
	}

	mkErr := os.MkdirAll(outDir, copiedDirPerm)
	if mkErr != nil {
		return BuildScriptResult{}, fmt.Errorf("create build script out dir %q: %w", outDir, mkErr)
	}

	if isCommentDirectiveOnlyScript(string(raw)) {
		return evaluateCommentDirectives(manifest, key, outDir, string(raw))
	}

	scriptPath := filepath.Join(manifest.RootDir, scriptRel)

	return compileAndRunNativeBuildScript(manifest, scriptPath, key, outDir, opts)
}

func emptyBuildScriptResult() BuildScriptResult {
	return BuildScriptResult{
		Executed:       false,
		CacheKey:       "",
		ExtraLinkPaths: nil,
		Defines:        nil,
		WatchedPaths:   nil,
		WatchedEnvVars: nil,
		Steps:          nil,
		GeneratedFiles: nil,
		Sandbox: SandboxReport{
			NoNewPrivsActive:   false,
			LandlockSupported:  false,
			LandlockActive:     false,
			LandlockABIVersion: 0,
			SeccompActive:      false,
			DeniedSyscalls:     0,
			Diagnostics:        nil,
		},
		Stdout: "",
		Stderr: "",
	}
}

func isCommentDirectiveOnlyScript(src string) bool {
	for line := range strings.SplitSeq(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}

		return false
	}

	return true
}

func evaluateCommentDirectives(
	manifest *Manifest,
	cacheKey, outDir, src string,
) (BuildScriptResult, error) {
	res := newBaseBuildScriptResult(manifest, cacheKey)
	dag := NewBuildDAG()

	for line := range strings.SplitSeq(src, "\n") {
		trimmed := strings.TrimSpace(line)
		if directive, ok := strings.CutPrefix(trimmed, "// "); ok {
			parseErr := applyBuildDirective(manifest.RootDir, directive, &res, dag)
			if parseErr != nil {
				return BuildScriptResult{}, parseErr
			}
		}
	}

	execErr := finalizeBuildScriptDAG(context.Background(), outDir, dag, &res)
	if execErr != nil {
		return BuildScriptResult{}, execErr
	}

	return res, nil
}

func compileAndRunNativeBuildScript(
	manifest *Manifest,
	scriptPath, cacheKey, outDir string,
	opts BuildScriptOptions,
) (BuildScriptResult, error) {
	binPath, err := compileBuildScriptBinary(scriptPath, cacheKey, opts.CacheDir)
	if err != nil {
		return BuildScriptResult{}, err
	}

	policy := DefaultBuildSandboxPolicy(manifest, binPath, outDir)
	if opts.Policy != nil {
		policy = *opts.Policy
		if len(policy.ExecPaths) == 0 {
			policy.ExecPaths = []string{binPath}
		}
	}

	env := BuildFilteredEnv(policy.AllowedEnvVars, map[string]string{
		"TEMZUNARI_MANIFEST_DIR": manifest.RootDir,
		"TEMZUNARI_OUT_DIR":      outDir,
		"TEMZUNARI_PKG_NAME":     manifest.Package.Name,
		"TEMZUNARI_PKG_VERSION":  manifest.Package.Version,
	})

	execRes, runErr := RunSandboxed(context.Background(), binPath, manifest.RootDir, env, policy)

	res := newBaseBuildScriptResult(manifest, cacheKey)
	res.Sandbox = execRes.Report
	res.Stdout = execRes.Stdout
	res.Stderr = execRes.Stderr

	if runErr != nil {
		return res, runErr
	}

	dag := NewBuildDAG()

	for line := range strings.SplitSeq(execRes.Stdout, "\n") {
		parseErr := applyBuildDirective(manifest.RootDir, strings.TrimSpace(line), &res, dag)
		if parseErr != nil {
			return res, parseErr
		}
	}

	execErr := finalizeBuildScriptDAG(context.Background(), outDir, dag, &res)
	if execErr != nil {
		return res, execErr
	}

	return res, nil
}

func compileBuildScriptBinary(scriptPath, cacheKey, cacheDir string) (string, error) {
	cache := OpenBuildCache(cacheDir)
	binKey := ComputeArtifactKey(
		CompilerVersion(),
		"x86_64-linux-buildscript",
		"debug",
		"",
		map[string]string{"build.tmznr": cacheKey},
	)

	if cachedBin, hit := cache.ArtifactPath(binKey); hit {
		return cachedBin, nil
	}

	tmpDir, tmpErr := os.MkdirTemp("", "tmznr-buildscript-*")
	if tmpErr != nil {
		return "", fmt.Errorf("create build script temp dir: %w", tmpErr)
	}

	defer func() { _ = os.RemoveAll(tmpDir) }()

	tmpBin := filepath.Join(tmpDir, "build_script")

	var (
		compStdout bytes.Buffer
		compStderr bytes.Buffer
	)

	compOpts := driver.DefaultCompileOptions(&compStdout, &compStderr)
	compOpts.OutputPath = tmpBin
	compOpts.Mode = mir.ModeDebug
	compOpts.Target = target.LinuxAMD64()

	compiler := driver.NewCompiler()

	compErr := compiler.CompileFile(scriptPath, compOpts)
	if compErr != nil {
		return "", fmt.Errorf("compile %q: %w\n%s", scriptPath, compErr, compStderr.String())
	}

	storedPath, storeErr := cache.Store(binKey, tmpBin)
	if storeErr != nil {
		return "", fmt.Errorf("cache compiled build script: %w", storeErr)
	}

	return storedPath, nil
}

func newBaseBuildScriptResult(manifest *Manifest, cacheKey string) BuildScriptResult {
	res := emptyBuildScriptResult()
	res.Executed = true
	res.CacheKey = cacheKey
	res.Defines = make(map[string]string)
	res.WatchedPaths = slices.Clone(manifest.Build.WatchPaths)
	res.WatchedEnvVars = slices.Clone(manifest.Build.EnvVars)

	return res
}

func applyBuildDirective(rootDir, line string, res *BuildScriptResult, dag *BuildDAG) error {
	trimmed := strings.TrimSpace(line)

	switch {
	case strings.HasPrefix(trimmed, "temzunari:link="):
		appendLinkDirective(rootDir, strings.TrimPrefix(trimmed, "temzunari:link="), res)
	case strings.HasPrefix(trimmed, "temzunari:define="):
		applyDefineDirective(strings.TrimPrefix(trimmed, "temzunari:define="), res)
	case strings.HasPrefix(trimmed, "temzunari:watch-path="):
		appendUniqueString(&res.WatchedPaths, strings.TrimSpace(strings.TrimPrefix(trimmed, "temzunari:watch-path=")))
	case strings.HasPrefix(trimmed, "temzunari:watch-env="):
		appendUniqueString(&res.WatchedEnvVars, strings.TrimSpace(strings.TrimPrefix(trimmed, "temzunari:watch-env=")))
	case strings.HasPrefix(trimmed, "temzunari:generate="):
		return addGenerateDirectiveStep(strings.TrimPrefix(trimmed, "temzunari:generate="), dag)
	case strings.HasPrefix(trimmed, "temzunari:step="):
		return addDeclarativeStep(rootDir, strings.TrimPrefix(trimmed, "temzunari:step="), dag)
	}

	return nil
}

func appendLinkDirective(rootDir, raw string, res *BuildScriptResult) {
	linkPath := strings.TrimSpace(raw)
	if linkPath == "" {
		return
	}

	if !filepath.IsAbs(linkPath) {
		linkPath = filepath.Join(rootDir, linkPath)
	}

	res.ExtraLinkPaths = append(res.ExtraLinkPaths, linkPath)
}

func applyDefineDirective(raw string, res *BuildScriptResult) {
	if key, val, hasEq := strings.Cut(strings.TrimSpace(raw), "="); hasEq {
		res.Defines[strings.TrimSpace(key)] = strings.TrimSpace(val)
	}
}

func appendUniqueString(targetList *[]string, value string) {
	if value != "" && !slices.Contains(*targetList, value) {
		*targetList = append(*targetList, value)
	}
}

func addGenerateDirectiveStep(raw string, dag *BuildDAG) error {
	relPath, content, hasSep := strings.Cut(strings.TrimSpace(raw), "=")
	if !hasSep || strings.TrimSpace(relPath) == "" {
		return fmt.Errorf("%w: invalid temzunari:generate directive %q", ErrInvalidBuildStep, raw)
	}

	cleanRel := strings.TrimSpace(relPath)

	return dag.AddStep(BuildStep{
		ID:             "gen:" + cleanRel,
		Kind:           "generate",
		DependsOn:      nil,
		Inputs:         nil,
		Outputs:        []string{cleanRel},
		Defines:        nil,
		LinkPaths:      nil,
		GeneratedFiles: map[string]string{cleanRel: content},
		Run:            nil,
	})
}

// addDeclarativeStep parses `ID|KIND|DEPS_CSV|PAYLOAD` emitted by `build.tmznr`.
// Supported kinds: `define` (PAYLOAD is `K=V`), `link` (PAYLOAD is path), `generate` (PAYLOAD is `rel=content`).
func addDeclarativeStep(rootDir, raw string, dag *BuildDAG) error {
	parts := strings.SplitN(strings.TrimSpace(raw), "|", stepDirectiveParts)
	if len(parts) < stepDirectiveParts {
		return fmt.Errorf("%w: expected ID|KIND|DEPS|PAYLOAD in %q", ErrInvalidBuildStep, raw)
	}

	step := BuildStep{
		ID:             strings.TrimSpace(parts[0]),
		Kind:           strings.TrimSpace(parts[1]),
		DependsOn:      parseStepDepList(parts[2]),
		Inputs:         nil,
		Outputs:        nil,
		Defines:        nil,
		LinkPaths:      nil,
		GeneratedFiles: nil,
		Run:            nil,
	}

	applyStepPayload(rootDir, parts[3], &step)

	return dag.AddStep(step)
}

func parseStepDepList(depsRaw string) []string {
	trimmed := strings.TrimSpace(depsRaw)
	if trimmed == "" {
		return nil
	}

	var deps []string

	for dep := range strings.SplitSeq(trimmed, ",") {
		if cleanDep := strings.TrimSpace(dep); cleanDep != "" {
			deps = append(deps, cleanDep)
		}
	}

	return deps
}

func applyStepPayload(rootDir, payload string, step *BuildStep) {
	switch step.Kind {
	case "define":
		if key, val, ok := strings.Cut(payload, "="); ok {
			step.Defines = map[string]string{strings.TrimSpace(key): strings.TrimSpace(val)}
		}
	case "link":
		linkPath := strings.TrimSpace(payload)
		if linkPath != "" {
			if !filepath.IsAbs(linkPath) {
				linkPath = filepath.Join(rootDir, linkPath)
			}

			step.LinkPaths = []string{linkPath}
		}
	case "generate":
		if rel, content, ok := strings.Cut(payload, "="); ok {
			cleanRel := strings.TrimSpace(rel)
			step.Outputs = []string{cleanRel}
			step.GeneratedFiles = map[string]string{cleanRel: content}
		}
	}
}

func finalizeBuildScriptDAG(ctx context.Context, outDir string, dag *BuildDAG, res *BuildScriptResult) error {
	res.Steps = dag.Steps()

	execRes, err := dag.Execute(ctx, outDir)
	if err != nil {
		return err
	}

	maps.Copy(res.Defines, execRes.Defines)
	res.ExtraLinkPaths = append(res.ExtraLinkPaths, execRes.ExtraLinkPaths...)
	res.GeneratedFiles = append(res.GeneratedFiles, execRes.GeneratedFiles...)

	return nil
}
