package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/executil"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/obj/dwarf5"
	"github.com/temzunari/temzunari/internal/project"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/target"
	"github.com/temzunari/temzunari/internal/watch"
)

const (
	tmznrExt       = ".tmznr"
	packageKindLib = "lib"
	signalExitBase = 128
)

type buildFlags struct {
	inputPath        string
	outputPath       string
	modeRaw          string
	emitRaw          string
	targetRaw        string
	colorRaw         string
	diagFormatRaw    string
	maxErrorsRaw     string
	stripRaw         string
	debugInfoRaw     string
	splitDebugPath   string
	timingsSet       bool
	timingsPath      string
	sizeReport       bool
	statsReport      bool
	jsonOutput       bool
	emitSFrame       bool
	noPIE            bool
	noCET            bool
	noRELRO          bool
	noStackClash     bool
	stackProtector   *bool
	linkPaths        []string
	remaps           []driver.PathRemap
	offline          bool
	frozen           bool
	ignoreMinVersion bool
	watchMode        bool
	quiet            bool
	verbose          bool
	passArgs         []string
}

func runCompile(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseBuildFlags(args, true)
	if err != nil {
		return err
	}

	if parsed.inputPath == "" {
		return fmt.Errorf("%w: compile requires an input .tmznr file", ErrUsage)
	}

	return executeCompile(driver.NewCompiler(), parsed, nil, stdout, stderr)
}

func runBuild(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseBuildFlags(args, false)
	if err != nil {
		return err
	}

	compiler := driver.NewCompiler()
	cache := project.OpenBuildCache("")

	buildOnce := func() error {
		return executeProjectBuild(compiler, cache, parsed, stdout, stderr)
	}

	if parsed.watchMode {
		return runWatchLoop(resolveWatchDir(parsed.inputPath), buildOnce, parsed.quiet, stderr)
	}

	return buildOnce()
}

func runCheck(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseBuildFlags(args, false)
	if err != nil {
		return err
	}

	compiler := driver.NewCompiler()

	checkOnce := func() error {
		return executeCheck(compiler, parsed, stdout, stderr)
	}

	if parsed.watchMode {
		return runWatchLoop(resolveWatchDir(parsed.inputPath), checkOnce, parsed.quiet, stderr)
	}

	return checkOnce()
}

func executeCheck(
	compiler *driver.Compiler,
	parsed buildFlags,
	stdout, stderr io.Writer,
) error {
	workspace, isWS, err := tryLoadVirtualWorkspace(parsed.inputPath)
	if err != nil {
		return err
	}

	if isWS {
		return executeWorkspaceCheck(compiler, workspace, parsed, stdout, stderr)
	}

	return executeSingleCheck(compiler, parsed, stdout, stderr)
}

func executeSingleCheck(
	compiler *driver.Compiler,
	parsed buildFlags,
	stdout, stderr io.Writer,
) error {
	inputs, prepErr := resolveEntryAndDeps(parsed, false)
	if prepErr != nil {
		return prepErr
	}

	effective := applyManifestTargetFallback(parsed, inputs.manifest)

	opts, optErr := buildDriverOptions(effective, inputs.entryPath, stdout, stderr)
	if optErr != nil {
		return optErr
	}

	opts.CheckOnly = true
	opts.OutputPath = ""

	if inputs.manifest != nil && inputs.manifest.Package.Kind == packageKindLib {
		opts.NoRequireMain = true
	}

	if effective.verbose && !effective.quiet {
		logErr := writeVerboseLine(stderr, "check target=%s entry=%s", opts.Target.Name, inputs.entryPath)
		if logErr != nil {
			return logErr
		}
	}

	raw, readErr := readCLIFile(inputs.entryPath)
	if readErr != nil {
		return readErr
	}

	compErr := compiler.CompileSource(inputs.entryPath, string(raw), inputs.loader, opts)
	if compErr != nil {
		return fmt.Errorf("check %q: %w", inputs.entryPath, compErr)
	}

	return nil
}

func runRun(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseBuildFlags(args, false)
	if err != nil {
		return err
	}

	compiler := driver.NewCompiler()
	cache := project.OpenBuildCache("")

	runOnce := func() error {
		return executeCachedRun(compiler, cache, parsed, stdout, stderr)
	}

	if parsed.watchMode {
		return runWatchLoop(resolveWatchDir(parsed.inputPath), runOnce, parsed.quiet, stderr)
	}

	return runOnce()
}

func executeCachedRun(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	parsed buildFlags,
	stdout, stderr io.Writer,
) (retErr error) {
	inputs, err := resolveEntryAndDeps(parsed, true)
	if err != nil {
		return err
	}

	effective := applyManifestTargetFallback(parsed, inputs.manifest)
	effective.inputPath = inputs.entryPath
	effective.linkPaths = append(effective.linkPaths, inputs.extraLinks...)

	opts, err := buildDriverOptions(effective, inputs.entryPath, stdout, stderr)
	if err != nil {
		return err
	}

	key, err := computeBuildCacheKey(inputs, effective, opts)
	if err != nil {
		return err
	}

	binPath, hit := cache.ArtifactPath(key)

	logErr := logVerboseCacheLookup(effective, stderr, "run", opts, key, hit, "entry="+inputs.entryPath)
	if logErr != nil {
		return logErr
	}

	if !hit {
		builtPath, cleanup, buildErr := compileRunArtifactToCache(
			compiler, cache, key, effective, inputs.loader, stdout, stderr,
		)
		if buildErr != nil {
			return buildErr
		}

		defer func() {
			cleanErr := cleanup()
			if cleanErr != nil {
				retErr = errors.Join(retErr, cleanErr)
			}
		}()

		binPath = builtPath
	}

	return execRunBinary(binPath, inputs.entryPath, effective.passArgs, stdout, stderr)
}

func logVerboseCacheLookup(
	parsed buildFlags,
	stderr io.Writer,
	cmd string,
	opts driver.CompileOptions,
	key string,
	hit bool,
	detail string,
) error {
	if !parsed.verbose || parsed.quiet {
		return nil
	}

	status := "miss"
	if hit {
		status = "hit"
	}

	return writeVerboseLine(stderr, "%s target=%s mode=%s cache=%s key=%s %s",
		cmd, opts.Target.Name, opts.Mode.String(), status, shortCacheKey(key), detail)
}

func compileRunArtifactToCache(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	key string,
	parsed buildFlags,
	loader sema.ModuleSourceFunc,
	stdout, stderr io.Writer,
) (string, func() error, error) {
	tmpDir, tmpErr := os.MkdirTemp("", "tmznr-run-*")
	if tmpErr != nil {
		return "", nil, fmt.Errorf("create run temp dir: %w", tmpErr)
	}

	cleanup := func() error {
		rmErr := os.RemoveAll(tmpDir)
		if rmErr != nil {
			return fmt.Errorf("remove run temp dir %q: %w", tmpDir, rmErr)
		}

		return nil
	}

	tmpBin := filepath.Join(tmpDir, "app")
	parsedCopy := parsed
	parsedCopy.outputPath = tmpBin

	compErr := executeCompile(compiler, parsedCopy, loader, stdout, stderr)
	if compErr != nil {
		return "", nil, errors.Join(compErr, cleanup())
	}

	stored, storeErr := cache.Store(key, tmpBin)
	if storeErr == nil {
		return stored, cleanup, nil
	}

	if parsed.verbose && !parsed.quiet {
		logErr := writeVerboseLine(stderr, "run cache store skipped: %v", storeErr)
		if logErr != nil {
			return "", nil, errors.Join(logErr, cleanup())
		}
	}

	return tmpBin, cleanup, nil
}

func execRunBinary(binPath, entryPath string, passArgs []string, stdout, stderr io.Writer) error {
	cmdArgs := make([]string, 0, 1+len(passArgs))
	cmdArgs = append(cmdArgs, binPath)
	cmdArgs = append(cmdArgs, passArgs...)

	runErr := executil.Run(context.Background(), func() *exec.Cmd {
		cmd := new(exec.Cmd)
		cmd.Path = binPath
		cmd.Args = cmdArgs
		cmd.Stdin = os.Stdin
		cmd.Stdout = stdout
		cmd.Stderr = stderr

		return cmd
	})
	if runErr != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
			return &ExitCodeError{
				Code: resolveSubprocessExitCode(exitErr),
				Err:  fmt.Errorf("run %q: %w", entryPath, runErr),
			}
		}

		return fmt.Errorf("run %q: %w", entryPath, runErr)
	}

	return nil
}

func resolveSubprocessExitCode(exitErr *exec.ExitError) int {
	code := exitErr.ExitCode()
	if code >= 0 {
		return code
	}

	if waitStatus, ok := exitErr.Sys().(syscall.WaitStatus); ok && waitStatus.Signaled() {
		return signalExitBase + int(waitStatus.Signal())
	}

	return ExitCodeFailure
}

func readCLIFile(filePath string) ([]byte, error) {
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open dir %q: %w", dir, err)
	}

	data, readErr := root.ReadFile(base)
	closeErr := root.Close()

	if readErr != nil {
		return nil, fmt.Errorf("read %q: %w", filePath, readErr)
	}

	if closeErr != nil {
		return nil, fmt.Errorf("close dir %q: %w", dir, closeErr)
	}

	return data, nil
}

func executeProjectBuild(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	parsed buildFlags,
	stdout, stderr io.Writer,
) error {
	workspace, isWS, err := tryLoadVirtualWorkspace(parsed.inputPath)
	if err != nil {
		return err
	}

	if isWS {
		return executeWorkspaceBuild(compiler, cache, workspace, parsed, stdout, stderr)
	}

	return executeSingleProjectBuild(compiler, cache, parsed, stdout, stderr)
}

func executeSingleProjectBuild(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	parsed buildFlags,
	stdout, stderr io.Writer,
) error {
	inputs, err := resolveEntryAndDeps(parsed, false)
	if err != nil {
		return err
	}

	effective := applyManifestTargetFallback(parsed, inputs.manifest)
	effective.inputPath = inputs.entryPath
	effective.linkPaths = append(effective.linkPaths, inputs.extraLinks...)

	opts, err := buildDriverOptions(effective, inputs.entryPath, stdout, stderr)
	if err != nil {
		return err
	}

	if inputs.manifest != nil && inputs.manifest.Package.Kind == packageKindLib {
		opts.NoRequireMain = true
	}

	return executeSingleBuildWithCache(compiler, cache, inputs, effective, opts, stdout, stderr)
}

func executeSingleBuildWithCache(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	inputs resolvedBuildInputs,
	effective buildFlags,
	opts driver.CompileOptions,
	stdout, stderr io.Writer,
) error {
	canUseCache := isBuildCacheEligible(cache, effective, opts)
	if !canUseCache {
		if effective.verbose && !effective.quiet {
			logErr := writeVerboseLine(stderr, "build target=%s mode=%s cache=bypass entry=%s out=%s",
				opts.Target.Name, opts.Mode.String(), inputs.entryPath, opts.OutputPath)
			if logErr != nil {
				return logErr
			}
		}

		return compileWithPreparedOpts(compiler, nil, "", effective, inputs.loader, opts, stdout, stderr)
	}

	key, err := computeBuildCacheKey(inputs, effective, opts)
	if err != nil {
		return err
	}

	cachedPath, hit := cache.ArtifactPath(key)

	logErr := logVerboseCacheLookup(effective, stderr, "build", opts, key, hit, "out="+opts.OutputPath)
	if logErr != nil {
		return logErr
	}

	if hit {
		return handleBuildCacheHit(cache, cachedPath, effective, opts, stdout, stderr)
	}

	return compileWithPreparedOpts(compiler, cache, key, effective, inputs.loader, opts, stdout, stderr)
}

func isBuildCacheEligible(cache *project.BuildCache, parsed buildFlags, opts driver.CompileOptions) bool {
	return cache != nil && opts.Emit == driver.EmitNone && opts.SplitDebugPath == "" && !parsed.sizeReport
}

func handleBuildCacheHit(
	cache *project.BuildCache,
	cachedPath string,
	parsed buildFlags,
	opts driver.CompileOptions,
	stdout, stderr io.Writer,
) error {
	copyErr := cache.CopyFromCache(cachedPath, opts.OutputPath)
	if copyErr != nil {
		return fmt.Errorf("restore cached build to %q: %w", opts.OutputPath, copyErr)
	}

	if parsed.timingsSet {
		opts.Timings = driver.NewCompileTimings()
	}

	if parsed.statsReport {
		hits, misses := cache.Stats()
		stats := driver.CompileStats{
			ASTDecls:         0,
			MonoFuncs:        0,
			IRInstsBeforeOpt: 0,
			IRInstsAfterOpt:  0,
			CacheHits:        hits,
			CacheMisses:      misses,
			PeakAllocBytes:   0,
			TotalAllocBytes:  0,
		}
		stats.CaptureMemStats()
		opts.Stats = &stats
	}

	return emitObservabilityReports(parsed, opts, stdout, stderr)
}

func applyManifestTargetFallback(parsed buildFlags, manifest *project.Manifest) buildFlags {
	if parsed.targetRaw == "" && manifest != nil && manifest.Package.Target != "" {
		parsed.targetRaw = manifest.Package.Target
	}

	return parsed
}

func resolveEntryAndDeps(
	parsed buildFlags,
	allowSingleFile bool,
) (resolvedBuildInputs, error) {
	if parsed.inputPath != "" && strings.HasSuffix(parsed.inputPath, tmznrExt) {
		absPath, err := filepath.Abs(parsed.inputPath)
		if err != nil {
			return resolvedBuildInputs{}, fmt.Errorf("resolve %q: %w", parsed.inputPath, err)
		}

		dir := filepath.Dir(absPath)

		return resolvedBuildInputs{
			entryPath:  absPath,
			rootDir:    dir,
			loader:     sema.NewFSLoader(dir),
			extraLinks: nil,
			deps:       nil,
			manifest:   nil,
		}, nil
	}

	dir := parsed.inputPath
	if dir == "" {
		dir = "."
	}

	manifest, err := project.LoadManifest(dir)
	if err != nil {
		if allowSingleFile && parsed.inputPath != "" {
			absPath, absErr := filepath.Abs(parsed.inputPath)
			if absErr != nil {
				return resolvedBuildInputs{}, fmt.Errorf("resolve %q: %w", parsed.inputPath, absErr)
			}

			fileDir := filepath.Dir(absPath)

			return resolvedBuildInputs{
				entryPath:  absPath,
				rootDir:    fileDir,
				loader:     sema.NewFSLoader(fileDir),
				extraLinks: nil,
				deps:       nil,
				manifest:   nil,
			}, nil
		}

		return resolvedBuildInputs{}, fmt.Errorf("load manifest: %w", err)
	}

	return resolveProjectManifestDeps(manifest, parsed)
}

func resolveProjectManifestDeps(
	manifest *project.Manifest,
	parsed buildFlags,
) (resolvedBuildInputs, error) {
	minErr := project.CheckMinVersion(
		project.CompilerVersion(),
		manifest.Package.MinimumTemzunariVersion,
		parsed.ignoreMinVersion,
	)
	if minErr != nil {
		return resolvedBuildInputs{}, fmt.Errorf("check min version: %w", minErr)
	}

	deps, _, depErr := project.ResolveDependencies(manifest, project.ResolveOptions{
		Offline:  parsed.offline,
		Frozen:   parsed.frozen,
		CacheDir: "",
	})
	if depErr != nil {
		return resolvedBuildInputs{}, fmt.Errorf("resolve dependencies: %w", depErr)
	}

	secErr := project.CheckExternalBuildScriptBoundary(manifest, deps)
	if secErr != nil {
		return resolvedBuildInputs{}, fmt.Errorf("build script boundary: %w", secErr)
	}

	buildRes, buildErr := project.EvaluateBuildScript(manifest)
	if buildErr != nil {
		return resolvedBuildInputs{}, fmt.Errorf("evaluate build script: %w", buildErr)
	}

	entryPath := filepath.Join(manifest.RootDir, manifest.Package.Entry)
	loader := project.NewProjectModuleLoader(manifest.RootDir, deps)

	return resolvedBuildInputs{
		entryPath:  entryPath,
		rootDir:    manifest.RootDir,
		loader:     loader,
		extraLinks: buildRes.ExtraLinkPaths,
		deps:       deps,
		manifest:   manifest,
	}, nil
}

func executeCompile(
	compiler *driver.Compiler,
	parsed buildFlags,
	loader sema.ModuleSourceFunc,
	stdout, stderr io.Writer,
) error {
	opts, err := buildDriverOptions(parsed, parsed.inputPath, stdout, stderr)
	if err != nil {
		return err
	}

	if parsed.verbose && !parsed.quiet {
		logErr := writeVerboseLine(stderr, "compile target=%s mode=%s input=%s out=%s",
			opts.Target.Name, opts.Mode.String(), parsed.inputPath, opts.OutputPath)
		if logErr != nil {
			return logErr
		}
	}

	return compileWithPreparedOpts(compiler, nil, "", parsed, loader, opts, stdout, stderr)
}

func compileWithPreparedOpts(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	cacheKey string,
	parsed buildFlags,
	loader sema.ModuleSourceFunc,
	opts driver.CompileOptions,
	stdout, stderr io.Writer,
) error {
	attachObservabilityCollectors(parsed, &opts)

	compErr := invokeDriverCompile(compiler, parsed.inputPath, loader, opts)
	if compErr != nil {
		return compErr
	}

	storeErr := storeBuildCacheArtifact(cache, cacheKey, parsed, opts, stderr)
	if storeErr != nil {
		return storeErr
	}

	return emitObservabilityReports(parsed, opts, stdout, stderr)
}

func attachObservabilityCollectors(parsed buildFlags, opts *driver.CompileOptions) {
	if parsed.timingsSet {
		opts.Timings = driver.NewCompileTimings()
	}

	if parsed.statsReport {
		var stats driver.CompileStats

		opts.Stats = &stats
	}

	if parsed.sizeReport {
		var report linker.LinkReport

		opts.LinkReport = &report
	}
}

func invokeDriverCompile(
	compiler *driver.Compiler,
	inputPath string,
	loader sema.ModuleSourceFunc,
	opts driver.CompileOptions,
) error {
	if loader == nil {
		err := compiler.CompileFile(inputPath, opts)
		if err != nil {
			return fmt.Errorf("compile %q: %w", inputPath, err)
		}

		return nil
	}

	raw, readErr := readCLIFile(inputPath)
	if readErr != nil {
		return readErr
	}

	err := compiler.CompileSource(inputPath, string(raw), loader, opts)
	if err != nil {
		return fmt.Errorf("compile %q: %w", inputPath, err)
	}

	return nil
}

func storeBuildCacheArtifact(
	cache *project.BuildCache,
	cacheKey string,
	parsed buildFlags,
	opts driver.CompileOptions,
	stderr io.Writer,
) error {
	if cache == nil || cacheKey == "" || opts.OutputPath == "" {
		return nil
	}

	_, storeErr := cache.Store(cacheKey, opts.OutputPath)
	if storeErr != nil && parsed.verbose && !parsed.quiet {
		logErr := writeVerboseLine(stderr, "build cache store skipped: %v", storeErr)
		if logErr != nil {
			return logErr
		}
	}

	if opts.Stats != nil {
		hits, misses := cache.Stats()
		opts.Stats.CacheHits = hits
		opts.Stats.CacheMisses = misses
	}

	return nil
}

func emitObservabilityReports(
	parsed buildFlags,
	opts driver.CompileOptions,
	stdout, stderr io.Writer,
) error {
	if parsed.timingsSet && opts.Timings != nil {
		timingsErr := emitTimingsReport(parsed, opts.Timings, stderr)
		if timingsErr != nil {
			return timingsErr
		}
	}

	if parsed.sizeReport && opts.LinkReport != nil {
		sizeErr := driver.WriteSizeReport(stdout, opts.LinkReport, parsed.jsonOutput, 0)
		if sizeErr != nil {
			return fmt.Errorf("write size report: %w", sizeErr)
		}
	}

	if parsed.statsReport && opts.Stats != nil {
		statsErr := emitStatsReport(parsed.jsonOutput, opts.Stats, stdout, stderr)
		if statsErr != nil {
			return statsErr
		}
	}

	return nil
}

func emitTimingsReport(parsed buildFlags, timings *driver.CompileTimings, stderr io.Writer) error {
	if parsed.timingsPath == "" {
		if !parsed.quiet {
			sumErr := timings.WriteSummary(stderr)
			if sumErr != nil {
				return fmt.Errorf("write timings summary: %w", sumErr)
			}
		}

		return nil
	}

	traceFile, err := os.Create(parsed.timingsPath)
	if err != nil {
		return fmt.Errorf("create timings trace %q: %w", parsed.timingsPath, err)
	}

	writeErr := timings.WriteChromeTraceJSON(traceFile)
	closeErr := traceFile.Close()

	if writeErr != nil {
		return fmt.Errorf("write timings trace %q: %w", parsed.timingsPath, writeErr)
	}

	if closeErr != nil {
		return fmt.Errorf("close timings trace: %w", closeErr)
	}

	return nil
}

func emitStatsReport(asJSON bool, stats *driver.CompileStats, stdout, stderr io.Writer) error {
	if asJSON {
		err := stats.WriteJSON(stdout)
		if err != nil {
			return fmt.Errorf("write stats json: %w", err)
		}

		return nil
	}

	err := stats.WriteHuman(stderr)
	if err != nil {
		return fmt.Errorf("write stats summary: %w", err)
	}

	return nil
}

func writeVerboseLine(stderr io.Writer, format string, args ...any) error {
	if stderr == nil {
		return nil
	}

	prefix := "[temzunari] "
	if isTerminal(stderr) {
		prefix = "\x1b[2m[temzunari]\x1b[0m "
	}

	_, err := fmt.Fprintf(stderr, prefix+format+"\n", args...)
	if err != nil {
		return fmt.Errorf("write verbose log: %w", err)
	}

	return nil
}

type parsedDriverEnumFlags struct {
	mode       mir.BuildMode
	emit       driver.EmitKind
	targetSpec target.Spec
	colorMode  diag.ColorMode
	diagFmt    diag.Format
	stripMode  linker.StripMode
}

func parseDriverEnumFlags(parsed buildFlags) (parsedDriverEnumFlags, error) {
	mode, err := mir.ParseBuildMode(parsed.modeRaw)
	if err != nil {
		return parsedDriverEnumFlags{}, fmt.Errorf("%w: %w", ErrUsage, err)
	}

	emit, err := driver.ParseEmitKind(parsed.emitRaw)
	if err != nil {
		return parsedDriverEnumFlags{}, fmt.Errorf("%w: %w", ErrUsage, err)
	}

	targetSpec, err := target.Parse(parsed.targetRaw)
	if err != nil {
		return parsedDriverEnumFlags{}, fmt.Errorf("%w: %w", ErrUsage, err)
	}

	colorMode, err := diag.ParseColorMode(parsed.colorRaw)
	if err != nil {
		return parsedDriverEnumFlags{}, fmt.Errorf("%w: %w", ErrUsage, err)
	}

	diagFmt, err := diag.ParseFormat(parsed.diagFormatRaw)
	if err != nil {
		return parsedDriverEnumFlags{}, fmt.Errorf("%w: %w", ErrUsage, err)
	}

	stripMode, err := linker.ParseStripMode(parsed.stripRaw)
	if err != nil {
		return parsedDriverEnumFlags{}, fmt.Errorf("%w: %w", ErrUsage, err)
	}

	return parsedDriverEnumFlags{
		mode:       mode,
		emit:       emit,
		targetSpec: targetSpec,
		colorMode:  colorMode,
		diagFmt:    diagFmt,
		stripMode:  stripMode,
	}, nil
}

func buildDriverOptions(
	parsed buildFlags,
	inputPath string,
	stdout, stderr io.Writer,
) (driver.CompileOptions, error) {
	enums, err := parseDriverEnumFlags(parsed)
	if err != nil {
		return driver.CompileOptions{}, err
	}

	var debugLevel *dwarf5.Level

	if parsed.debugInfoRaw != "" {
		lvl, parseErr := dwarf5.ParseLevel(parsed.debugInfoRaw)
		if parseErr != nil {
			return driver.CompileOptions{}, fmt.Errorf("%w: %w", ErrUsage, parseErr)
		}

		debugLevel = &lvl
	}

	maxErrors, err := parseOptionalMaxErrors(parsed.maxErrorsRaw)
	if err != nil {
		return driver.CompileOptions{}, err
	}

	outputPath := resolveDefaultBuildOutputPath(parsed.outputPath, inputPath, enums.emit)

	opts := driver.DefaultCompileOptions(stdout, stderr)
	opts.OutputPath = outputPath
	opts.Mode = enums.mode
	opts.Emit = enums.emit
	opts.Target = enums.targetSpec
	opts.NoPIE = parsed.noPIE
	opts.NoCET = parsed.noCET
	opts.NoRELRO = parsed.noRELRO
	opts.NoStackClash = parsed.noStackClash
	opts.StackProtector = parsed.stackProtector
	opts.ExtraLinkPaths = parsed.linkPaths
	opts.ColorMode = enums.colorMode
	opts.UseColorMode = true
	opts.DiagFormat = enums.diagFmt
	opts.MaxErrors = maxErrors
	opts.DebugLevel = debugLevel
	opts.Strip = enums.stripMode
	opts.SplitDebugPath = parsed.splitDebugPath
	opts.EmitSFrame = parsed.emitSFrame
	opts.RemapPrefixes = parsed.remaps

	return opts, nil
}

func resolveDefaultBuildOutputPath(outputPath, inputPath string, emit driver.EmitKind) string {
	if outputPath != "" {
		return outputPath
	}

	switch emit {
	case driver.EmitNone:
		return defaultOutputPath(inputPath)
	case driver.EmitObj:
		return defaultOutputPath(inputPath) + ".o"
	case driver.EmitArchive:
		return "lib" + defaultOutputPath(inputPath) + ".a"
	case driver.EmitMIR, driver.EmitIR, driver.EmitAsm, driver.EmitLayout:
		return ""
	default:
		return ""
	}
}

func parseOptionalMaxErrors(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}

	val, err := strconv.Atoi(raw)
	if err != nil || val < 0 {
		return 0, fmt.Errorf("%w: invalid %s %q", ErrUsage, flagMaxErrors, raw)
	}

	return val, nil
}

func defaultOutputPath(inputPath string) string {
	base := filepath.Base(inputPath)
	trimmed := strings.TrimSuffix(base, tmznrExt)

	if trimmed == "" || trimmed == "." {
		return "a.out"
	}

	return trimmed
}

func parseBuildFlags(args []string, strictSingleInput bool) (buildFlags, error) {
	var parsed buildFlags

	for idx := 0; idx < len(args); idx++ {
		arg := args[idx]
		if arg == "--" {
			parsed.passArgs = args[idx+1:]

			break
		}

		if arg == "" {
			return parsed, fmt.Errorf("%w: empty argument", ErrUsage)
		}

		consumed, matched, err := consumeBuildValueFlag(args, idx, &parsed)
		if matched {
			if err != nil {
				return parsed, err
			}

			idx += consumed

			continue
		}

		if consumeBuildBoolFlag(arg, &parsed) {
			continue
		}

		if strings.HasPrefix(arg, "-") {
			return parsed, fmt.Errorf("%w: unknown flag %q", ErrUsage, arg)
		}

		if parsed.inputPath != "" {
			if strictSingleInput {
				return parsed, fmt.Errorf("%w: unexpected extra input %q", ErrUsage, arg)
			}

			parsed.passArgs = append(parsed.passArgs, arg)

			continue
		}

		parsed.inputPath = arg
	}

	return parsed, nil
}

func consumeBuildValueFlag(args []string, idx int, parsed *buildFlags) (int, bool, error) {
	specs := [...]struct {
		name     string
		target   *string
		nonEmpty bool
	}{
		{name: "-o", target: &parsed.outputPath, nonEmpty: true},
		{name: flagMode, target: &parsed.modeRaw, nonEmpty: false},
		{name: flagEmit, target: &parsed.emitRaw, nonEmpty: false},
		{name: flagTarget, target: &parsed.targetRaw, nonEmpty: false},
		{name: flagColor, target: &parsed.colorRaw, nonEmpty: false},
		{name: flagDiagFormat, target: &parsed.diagFormatRaw, nonEmpty: false},
		{name: flagMaxErrors, target: &parsed.maxErrorsRaw, nonEmpty: true},
		{name: flagStrip, target: &parsed.stripRaw, nonEmpty: false},
		{name: flagDebugInfo, target: &parsed.debugInfoRaw, nonEmpty: false},
		{name: flagSplitDebug, target: &parsed.splitDebugPath, nonEmpty: true},
	}

	for _, spec := range specs {
		if consumed, matched, err := consumeValueFlag(args, idx, spec.name, spec.target, spec.nonEmpty); matched {
			return consumed, true, err
		}
	}

	var linkPath string
	if consumed, matched, err := consumeValueFlag(args, idx, flagLink, &linkPath, true); matched {
		if err == nil {
			parsed.linkPaths = append(parsed.linkPaths, linkPath)
		}

		return consumed, true, err
	}

	var remapRaw string
	if consumed, matched, err := consumeValueFlag(args, idx, flagRemapPathPrefix, &remapRaw, true); matched {
		if err == nil {
			rule, ok := driver.ParseRemapPrefix(remapRaw)
			if !ok {
				return consumed, true, fmt.Errorf("%w: invalid --remap-path-prefix %q (expected FROM=TO)", ErrUsage, remapRaw)
			}

			parsed.remaps = append(parsed.remaps, rule)
		}

		return consumed, true, err
	}

	if val, ok := strings.CutPrefix(args[idx], flagTimings+"="); ok {
		parsed.timingsSet = true
		parsed.timingsPath = val

		return 0, true, nil
	}

	return 0, false, nil
}

func consumeBuildBoolFlag(arg string, parsed *buildFlags) bool {
	if consumeBuildCodegenBoolFlag(arg, parsed) {
		return true
	}

	boolTargets := map[string]*bool{
		flagTimings:          &parsed.timingsSet,
		flagSizeReport:       &parsed.sizeReport,
		flagStats:            &parsed.statsReport,
		flagJSON:             &parsed.jsonOutput,
		flagSFrame:           &parsed.emitSFrame,
		flagOffline:          &parsed.offline,
		flagFrozen:           &parsed.frozen,
		flagIgnoreMinVersion: &parsed.ignoreMinVersion,
		flagWatch:            &parsed.watchMode,
		flagQuiet:            &parsed.quiet,
		"-q":                 &parsed.quiet,
		flagVerbose:          &parsed.verbose,
		"-v":                 &parsed.verbose,
	}

	if target, ok := boolTargets[arg]; ok {
		*target = true

		return true
	}

	return false
}

func consumeBuildCodegenBoolFlag(arg string, parsed *buildFlags) bool {
	switch arg {
	case flagNoPIE:
		parsed.noPIE = true
	case flagNoCET:
		parsed.noCET = true
	case flagNoRELRO:
		parsed.noRELRO = true
	case flagNoStackClash:
		parsed.noStackClash = true
	case flagStackProtector:
		val := true
		parsed.stackProtector = &val
	case flagNoStackProtector:
		val := false
		parsed.stackProtector = &val
	default:
		return false
	}

	return true
}

func consumeValueFlag(args []string, idx int, name string, target *string, nonEmpty bool) (int, bool, error) {
	arg := args[idx]

	if arg == name {
		if idx+1 >= len(args) {
			return 0, true, fmt.Errorf("%w: flag %s requires a value", ErrUsage, name)
		}

		val := args[idx+1]
		if nonEmpty && val == "" {
			return 0, true, fmt.Errorf("%w: flag %s requires a non-empty value", ErrUsage, name)
		}

		*target = val

		return 1, true, nil
	}

	if val, ok := strings.CutPrefix(arg, name+"="); ok {
		if nonEmpty && val == "" {
			return 0, true, fmt.Errorf("%w: flag %s requires a non-empty value", ErrUsage, name)
		}

		*target = val

		return 0, true, nil
	}

	return 0, false, nil
}

func resolveWatchDir(inputPath string) string {
	if inputPath == "" {
		return "."
	}

	info, err := os.Stat(inputPath)
	if err == nil && !info.IsDir() {
		return filepath.Dir(inputPath)
	}

	return inputPath
}

func runWatchLoop(rootDir string, action func() error, quiet bool, stderr io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if !quiet && stderr != nil && isTerminal(stderr) {
		_, err := fmt.Fprintf(stderr, "Watching %s for changes (press Ctrl+C to stop)...\n", rootDir)
		if err != nil {
			return fmt.Errorf("write watch banner: %w", err)
		}
	}

	err := watch.Watch(ctx, rootDir, func() {
		runErr := action()
		if runErr != nil && !errors.Is(runErr, driver.ErrDiagnostics) && stderr != nil {
			_, writeErr := fmt.Fprintf(stderr, "watch: %v\n", runErr)
			if writeErr != nil {
				return
			}
		}
	})
	if err != nil {
		return fmt.Errorf("watch %q: %w", rootDir, err)
	}

	return nil
}
