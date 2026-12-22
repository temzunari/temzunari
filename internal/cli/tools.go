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
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/temzunari/temzunari/internal/docgen"
	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/fix"
	"github.com/temzunari/temzunari/internal/formatter"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/project"
	"github.com/temzunari/temzunari/internal/testrunner"
)

var (
	// ErrFormatCheckFailed indicates `--check` found unformatted files.
	ErrFormatCheckFailed = errors.New("formatting check failed")
	// ErrTestsFailed indicates one or more tests failed.
	ErrTestsFailed = errors.New("one or more tests failed")
	// ErrFuzzCrashFound indicates the fuzzer discovered a crashing/trapping input.
	ErrFuzzCrashFound = errors.New("fuzzer found a crashing input")
	// ErrUnsafeOpenTarget indicates an unsafe target passed to browser opening.
	ErrUnsafeOpenTarget = errors.New("refusing to open target starting with '-'")
)

const (
	defaultCLITestTimeout = 30 * time.Second
	formattedFilePerm     = 0o644
)

type testCmdFlags struct {
	targetPath       string
	filter           string
	modeRaw          string
	timeoutRaw       string
	seedRaw          string
	formatRaw        string
	docOnly          bool
	allowLegacyTests bool
	watchMode        bool
	quiet            bool
	verbose          bool
}

func parseTestFlags(args []string) (testCmdFlags, error) {
	parsed := testCmdFlags{
		targetPath:       ".",
		filter:           "",
		modeRaw:          "",
		timeoutRaw:       "",
		seedRaw:          "",
		formatRaw:        "",
		docOnly:          false,
		allowLegacyTests: false,
		watchMode:        false,
		quiet:            false,
		verbose:          false,
	}
	hasTarget := false
	valueSpecs := [...]struct {
		name     string
		target   *string
		nonEmpty bool
	}{
		{name: flagFilter, target: &parsed.filter, nonEmpty: false},
		{name: flagMode, target: &parsed.modeRaw, nonEmpty: true},
		{name: flagTimeout, target: &parsed.timeoutRaw, nonEmpty: true},
		{name: flagSeed, target: &parsed.seedRaw, nonEmpty: true},
		{name: flagFormat, target: &parsed.formatRaw, nonEmpty: false},
	}

	for idx := 0; idx < len(args); idx++ {
		consumed, matched, err := consumeAnyValueFlag(args, idx, valueSpecs[:])
		if matched {
			if err != nil {
				return parsed, err
			}

			idx += consumed

			continue
		}

		argErr := applyTestFlagArg(args[idx], &parsed, &hasTarget)
		if argErr != nil {
			return parsed, argErr
		}
	}

	return parsed, nil
}

func applyTestFlagArg(arg string, parsed *testCmdFlags, hasTarget *bool) error {
	switch arg {
	case "--doc":
		parsed.docOnly = true
	case flagAllowLegacyTests:
		parsed.allowLegacyTests = true
	case flagWatch:
		parsed.watchMode = true
	case flagQuiet, "-q":
		parsed.quiet = true
	case flagVerbose, "-v":
		parsed.verbose = true
	default:
		if strings.HasPrefix(arg, "-") {
			return fmt.Errorf("%w: unknown test flag %q", ErrUsage, arg)
		}

		if !*hasTarget {
			parsed.targetPath = arg
			*hasTarget = true
		}
	}

	return nil
}

func consumeAnyValueFlag(args []string, idx int, specs []struct {
	name     string
	target   *string
	nonEmpty bool
}) (int, bool, error) {
	for _, spec := range specs {
		if consumed, matched, err := consumeValueFlag(args, idx, spec.name, spec.target, spec.nonEmpty); matched {
			return consumed, true, err
		}
	}

	return 0, false, nil
}

func runTest(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseTestFlags(args)
	if err != nil {
		return err
	}

	mode, err := mir.ParseBuildMode(parsed.modeRaw)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUsage, err)
	}

	outFmt, err := testrunner.ParseOutputFormat(parsed.formatRaw)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUsage, err)
	}

	timeout, err := parseOptionalDuration(parsed.timeoutRaw, defaultCLITestTimeout)
	if err != nil {
		return err
	}

	seed, err := parseOptionalSeed(parsed.seedRaw)
	if err != nil {
		return err
	}

	compiler := driver.NewCompiler()

	execOnce := func() error {
		return executeTestRunOnce(compiler, parsed, mode, outFmt, timeout, seed, stdout, stderr)
	}

	if parsed.watchMode {
		return runWatchLoop(resolveWatchDir(parsed.targetPath), execOnce, parsed.quiet, stderr)
	}

	return execOnce()
}

func executeTestRunOnce(
	compiler *driver.Compiler,
	parsed testCmdFlags,
	mode mir.BuildMode,
	outFmt testrunner.OutputFormat,
	timeout time.Duration,
	seed uint64,
	stdout, stderr io.Writer,
) error {
	workspace, isWS, err := tryLoadVirtualWorkspace(parsed.targetPath)
	if err != nil {
		return err
	}

	if isWS {
		return executeWorkspaceTest(compiler, workspace, parsed, mode, outFmt, timeout, seed, stdout, stderr)
	}

	return executeSingleTestRun(compiler, parsed, mode, outFmt, timeout, seed, stdout, stderr)
}

func executeSingleTestRun(
	compiler *driver.Compiler,
	parsed testCmdFlags,
	mode mir.BuildMode,
	outFmt testrunner.OutputFormat,
	timeout time.Duration,
	seed uint64,
	stdout, stderr io.Writer,
) error {
	loader, loadErr := resolveToolLoader(parsed.targetPath)
	if loadErr != nil {
		return loadErr
	}

	if parsed.verbose && !parsed.quiet {
		logErr := writeVerboseLine(stderr, "test path=%s mode=%s filter=%q strict_tc=%t",
			parsed.targetPath, mode.String(), parsed.filter, !parsed.allowLegacyTests)
		if logErr != nil {
			return logErr
		}
	}

	testOut := selectQuietWriter(stdout, parsed.quiet && outFmt == testrunner.FormatHuman)

	summary, runErr := testrunner.RunTests(testrunner.RunOptions{
		TargetPath:        parsed.targetPath,
		Filter:            parsed.filter,
		Mode:              mode,
		Timeout:           timeout,
		Seed:              seed,
		Format:            outFmt,
		DocOnly:           parsed.docOnly,
		IncludeDoc:        true,
		Loader:            loader.fn,
		Stdout:            testOut,
		Stderr:            stderr,
		FuzzIters:         0,
		BenchIters:        0,
		Compiler:          compiler,
		StrictTestContext: !parsed.allowLegacyTests,
	})
	if runErr != nil {
		return fmt.Errorf("run tests: %w", runErr)
	}

	if summary.Failed > 0 {
		return fmt.Errorf("%w: %d failed", ErrTestsFailed, summary.Failed)
	}

	return nil
}

func selectQuietWriter(writer io.Writer, quiet bool) io.Writer {
	if quiet {
		return io.Discard
	}

	return writer
}

func parseOptionalDuration(raw string, fallback time.Duration) (time.Duration, error) {
	if raw == "" {
		return fallback, nil
	}

	parsedDur, err := time.ParseDuration(raw)
	if err != nil || parsedDur <= 0 {
		return 0, fmt.Errorf("%w: invalid %s %q", ErrUsage, flagTimeout, raw)
	}

	return parsedDur, nil
}

func parseOptionalSeed(seedRaw string) (uint64, error) {
	if seedRaw == "" {
		return 0, nil
	}

	parsedSeed, err := strconv.ParseUint(seedRaw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: invalid --seed %q: %w", ErrUsage, seedRaw, err)
	}

	return parsedSeed, nil
}

func parseOptionalPositiveIters(itersRaw string) (int, error) {
	if itersRaw == "" {
		return 0, nil
	}

	val, err := strconv.Atoi(itersRaw)
	if err != nil || val <= 0 {
		return 0, fmt.Errorf("%w: invalid --iters %q", ErrUsage, itersRaw)
	}

	return val, nil
}

type benchCmdFlags struct {
	targetPath string
	filter     string
	itersRaw   string
	formatRaw  string
	quiet      bool
	verbose    bool
}

func parseBenchFlags(args []string) (benchCmdFlags, error) {
	parsed := benchCmdFlags{
		targetPath: ".",
		filter:     "",
		itersRaw:   "",
		formatRaw:  "",
		quiet:      false,
		verbose:    false,
	}
	hasTarget := false
	specs := [...]struct {
		name     string
		target   *string
		nonEmpty bool
	}{
		{name: flagFilter, target: &parsed.filter, nonEmpty: false},
		{name: flagIters, target: &parsed.itersRaw, nonEmpty: true},
		{name: flagFormat, target: &parsed.formatRaw, nonEmpty: false},
	}

	for idx := 0; idx < len(args); idx++ {
		consumed, matched, err := consumeAnyValueFlag(args, idx, specs[:])
		if matched {
			if err != nil {
				return parsed, err
			}

			idx += consumed

			continue
		}

		switch args[idx] {
		case flagQuiet, "-q":
			parsed.quiet = true
		case flagVerbose, "-v":
			parsed.verbose = true
		default:
			if strings.HasPrefix(args[idx], "-") {
				return parsed, fmt.Errorf("%w: unknown bench flag %q", ErrUsage, args[idx])
			}

			if !hasTarget {
				parsed.targetPath = args[idx]
				hasTarget = true
			}
		}
	}

	return parsed, nil
}

func runBench(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseBenchFlags(args)
	if err != nil {
		return err
	}

	outFmt, err := testrunner.ParseOutputFormat(parsed.formatRaw)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUsage, err)
	}

	iters, err := parseOptionalPositiveIters(parsed.itersRaw)
	if err != nil {
		return err
	}

	return executeBenchmarks(parsed, outFmt, iters, stdout, stderr)
}

func executeBenchmarks(
	parsed benchCmdFlags,
	outFmt testrunner.OutputFormat,
	iters int,
	stdout, stderr io.Writer,
) error {
	workspace, isWS, err := tryLoadVirtualWorkspace(parsed.targetPath)
	if err != nil {
		return err
	}

	if isWS {
		return executeWorkspaceBench(workspace, parsed, outFmt, iters, stdout, stderr)
	}

	return executeSingleBenchmarks(parsed, outFmt, iters, stdout, stderr)
}

func executeSingleBenchmarks(
	parsed benchCmdFlags,
	outFmt testrunner.OutputFormat,
	iters int,
	stdout, stderr io.Writer,
) error {
	loader, err := resolveToolLoader(parsed.targetPath)
	if err != nil {
		return err
	}

	if parsed.verbose && !parsed.quiet {
		logErr := writeVerboseLine(stderr, "bench path=%s filter=%q iters=%d",
			parsed.targetPath, parsed.filter, iters)
		if logErr != nil {
			return logErr
		}
	}

	benchOut := selectQuietWriter(stdout, parsed.quiet && outFmt == testrunner.FormatHuman)

	_, err = testrunner.RunBenchmarks(testrunner.RunOptions{
		TargetPath:        parsed.targetPath,
		Filter:            parsed.filter,
		Mode:              mir.ModeReleaseFast,
		Timeout:           0,
		Seed:              0,
		Format:            outFmt,
		DocOnly:           false,
		IncludeDoc:        false,
		Loader:            loader.fn,
		Stdout:            benchOut,
		Stderr:            stderr,
		FuzzIters:         0,
		BenchIters:        iters,
		Compiler:          driver.NewCompiler(),
		StrictTestContext: false,
	})
	if err != nil {
		return fmt.Errorf("run benchmarks: %w", err)
	}

	return nil
}

type fuzzCmdFlags struct {
	targetPath string
	filter     string
	seedRaw    string
	itersRaw   string
	timeoutRaw string
	quiet      bool
	verbose    bool
}

func parseFuzzFlags(args []string) (fuzzCmdFlags, error) {
	parsed := fuzzCmdFlags{
		targetPath: ".",
		filter:     "",
		seedRaw:    "",
		itersRaw:   "",
		timeoutRaw: "",
		quiet:      false,
		verbose:    false,
	}
	hasTarget := false
	specs := [...]struct {
		name     string
		target   *string
		nonEmpty bool
	}{
		{name: flagFilter, target: &parsed.filter, nonEmpty: false},
		{name: flagSeed, target: &parsed.seedRaw, nonEmpty: true},
		{name: flagIters, target: &parsed.itersRaw, nonEmpty: true},
		{name: flagTimeout, target: &parsed.timeoutRaw, nonEmpty: true},
	}

	for idx := 0; idx < len(args); idx++ {
		consumed, matched, err := consumeAnyValueFlag(args, idx, specs[:])
		if matched {
			if err != nil {
				return parsed, err
			}

			idx += consumed

			continue
		}

		switch args[idx] {
		case flagQuiet, "-q":
			parsed.quiet = true
		case flagVerbose, "-v":
			parsed.verbose = true
		default:
			if strings.HasPrefix(args[idx], "-") {
				return parsed, fmt.Errorf("%w: unknown fuzz flag %q", ErrUsage, args[idx])
			}

			if !hasTarget {
				parsed.targetPath = args[idx]
				hasTarget = true
			}
		}
	}

	return parsed, nil
}

func runFuzz(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseFuzzFlags(args)
	if err != nil {
		return err
	}

	seed, err := parseOptionalSeed(parsed.seedRaw)
	if err != nil {
		return err
	}

	iters, err := parseOptionalPositiveIters(parsed.itersRaw)
	if err != nil {
		return err
	}

	timeout, err := parseOptionalDuration(parsed.timeoutRaw, 0)
	if err != nil {
		return err
	}

	return executeFuzzTargets(parsed, seed, iters, timeout, stdout, stderr)
}

func executeFuzzTargets(
	parsed fuzzCmdFlags,
	seed uint64,
	iters int,
	timeout time.Duration,
	stdout, stderr io.Writer,
) error {
	workspace, isWS, err := tryLoadVirtualWorkspace(parsed.targetPath)
	if err != nil {
		return err
	}

	if isWS {
		return executeWorkspaceFuzz(workspace, parsed, seed, iters, timeout, stdout, stderr)
	}

	return executeSingleFuzzTargets(parsed, seed, iters, timeout, stdout, stderr)
}

func executeSingleFuzzTargets(
	parsed fuzzCmdFlags,
	seed uint64,
	iters int,
	timeout time.Duration,
	stdout, stderr io.Writer,
) error {
	loader, err := resolveToolLoader(parsed.targetPath)
	if err != nil {
		return err
	}

	if parsed.verbose && !parsed.quiet {
		logErr := writeVerboseLine(stderr, "fuzz path=%s filter=%q iters=%d timeout=%s",
			parsed.targetPath, parsed.filter, iters, timeout)
		if logErr != nil {
			return logErr
		}
	}

	reports, err := testrunner.RunFuzz(testrunner.RunOptions{
		TargetPath:        parsed.targetPath,
		Filter:            parsed.filter,
		Mode:              mir.ModeReleaseSafe,
		Timeout:           timeout,
		Seed:              seed,
		Format:            testrunner.FormatHuman,
		DocOnly:           false,
		IncludeDoc:        false,
		Loader:            loader.fn,
		Stdout:            selectQuietWriter(stdout, parsed.quiet),
		Stderr:            stderr,
		FuzzIters:         iters,
		BenchIters:        0,
		Compiler:          driver.NewCompiler(),
		StrictTestContext: false,
	})
	if err != nil {
		return fmt.Errorf("run fuzz: %w", err)
	}

	for _, rep := range reports {
		if rep.CrashPath != "" {
			return fmt.Errorf("%w: %s -> %s", ErrFuzzCrashFound, rep.TargetName, rep.CrashPath)
		}
	}

	return nil
}

func runFmt(args []string, stdout, stderr io.Writer) error {
	var (
		checkOnly bool
		showDiff  bool
		fromStdin bool
		paths     []string
	)

	for _, arg := range args {
		switch arg {
		case "--check":
			checkOnly = true
		case "--diff":
			showDiff = true
		case "--stdin":
			fromStdin = true
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("%w: unknown fmt flag %q", ErrUsage, arg)
			}

			paths = append(paths, arg)
		}
	}

	if fromStdin {
		return formatStdin(checkOnly, showDiff, stdout)
	}

	if len(paths) == 0 {
		paths = []string{"."}
	}

	return formatPaths(paths, checkOnly, showDiff, stdout, stderr)
}

func formatStdin(checkOnly, showDiff bool, stdout io.Writer) error {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}

	formatted, err := formatter.Format("<stdin>", string(raw))
	if err != nil {
		return fmt.Errorf("format stdin: %w", err)
	}

	if showDiff {
		_, writeErr := io.WriteString(stdout, formatter.UnifiedDiff("<stdin>", string(raw), formatted))
		if writeErr != nil {
			return fmt.Errorf("write stdin diff: %w", writeErr)
		}
	} else if !checkOnly {
		_, writeErr := io.WriteString(stdout, formatted)
		if writeErr != nil {
			return fmt.Errorf("write formatted stdin: %w", writeErr)
		}
	}

	if checkOnly && formatted != string(raw) {
		return ErrFormatCheckFailed
	}

	return nil
}

func formatPaths(paths []string, checkOnly, showDiff bool, stdout, stderr io.Writer) error {
	needsFormat := false

	for _, root := range paths {
		files, err := testrunner.DiscoverFiles(root)
		if err != nil {
			return fmt.Errorf("discover files in %q: %w", root, err)
		}

		for _, filePath := range files {
			changed, fmtErr := formatSingleFile(filePath, checkOnly, showDiff, stdout, stderr)
			if fmtErr != nil {
				return fmtErr
			}

			if changed {
				needsFormat = true
			}
		}
	}

	if checkOnly && needsFormat {
		return ErrFormatCheckFailed
	}

	return nil
}

func formatSingleFile(filePath string, checkOnly, showDiff bool, stdout, stderr io.Writer) (bool, error) {
	raw, readErr := readCLIFile(filePath)
	if readErr != nil {
		return false, readErr
	}

	before := string(raw)

	after, fmtErr := formatter.Format(filePath, before)
	if fmtErr != nil {
		return false, fmt.Errorf("format %q: %w", filePath, fmtErr)
	}

	if before == after {
		return false, nil
	}

	if showDiff {
		_, writeErr := io.WriteString(stdout, formatter.UnifiedDiff(filePath, before, after))
		if writeErr != nil {
			return false, fmt.Errorf("write diff for %q: %w", filePath, writeErr)
		}
	}

	if checkOnly {
		_, writeErr := fmt.Fprintf(stderr, "unformatted: %s\n", filePath)
		if writeErr != nil {
			return false, fmt.Errorf("write unformatted notice for %q: %w", filePath, writeErr)
		}

		return true, nil
	}

	if !showDiff {
		perm := preservedFilePerm(filePath, formattedFilePerm)

		writeErr := os.WriteFile(filePath, []byte(after), perm)
		if writeErr != nil {
			return false, fmt.Errorf("write %q: %w", filePath, writeErr)
		}
	}

	return true, nil
}

func preservedFilePerm(filePath string, fallback os.FileMode) os.FileMode {
	info, err := os.Stat(filePath)
	if err != nil {
		return fallback
	}

	perm := info.Mode().Perm()
	if perm == 0 {
		return fallback
	}

	return perm
}

func runFix(args []string, stdout, _ io.Writer) error {
	var (
		dryRun     bool
		allowDirty bool
		paths      []string
	)

	for _, arg := range args {
		switch arg {
		case "--dry-run":
			dryRun = true
		case "--allow-dirty":
			allowDirty = true
		default:
			if strings.HasPrefix(arg, "-") {
				return fmt.Errorf("%w: unknown fix flag %q", ErrUsage, arg)
			}

			paths = append(paths, arg)
		}
	}

	if len(paths) == 0 {
		paths = []string{"."}
	}

	return applyFixToPaths(paths, dryRun, allowDirty, stdout)
}

func applyFixToPaths(paths []string, dryRun, allowDirty bool, stdout io.Writer) error {
	var allFiles []string

	for _, root := range paths {
		files, err := testrunner.DiscoverFiles(root)
		if err != nil {
			return fmt.Errorf("discover files in %q: %w", root, err)
		}

		allFiles = append(allFiles, files...)
	}

	if len(allFiles) == 0 {
		return nil
	}

	loader, err := resolveToolLoader(paths[0])
	if err != nil {
		return err
	}

	_, fixErr := fix.ApplyFixes(allFiles, fix.Options{
		DryRun:     dryRun,
		AllowDirty: allowDirty,
		Loader:     loader.fn,
		Stdout:     stdout,
	})
	if fixErr != nil {
		return fmt.Errorf("fix: %w", fixErr)
	}

	return nil
}

type docCmdFlags struct {
	symbolQuery string
	targetPath  string
	asHTML      bool
	outDir      string
	serve       bool
	addr        string
	openBrowser bool
	asJSON      bool
}

func parseDocFlags(args []string) (docCmdFlags, error) {
	parsed := docCmdFlags{
		symbolQuery: "",
		targetPath:  ".",
		asHTML:      false,
		outDir:      "target/doc",
		serve:       false,
		addr:        "127.0.0.1:0",
		openBrowser: false,
		asJSON:      false,
	}
	specs := [...]struct {
		name     string
		target   *string
		nonEmpty bool
	}{
		{name: "-o", target: &parsed.outDir, nonEmpty: true},
		{name: "--addr", target: &parsed.addr, nonEmpty: true},
		{name: "--path", target: &parsed.targetPath, nonEmpty: true},
	}

	for idx := 0; idx < len(args); idx++ {
		consumed, matched, err := consumeAnyValueFlag(args, idx, specs[:])
		if matched {
			if err != nil {
				return parsed, err
			}

			idx += consumed

			continue
		}

		flagErr := applyDocArg(args[idx], &parsed)
		if flagErr != nil {
			return parsed, flagErr
		}
	}

	return parsed, nil
}

func applyDocArg(arg string, parsed *docCmdFlags) error {
	switch arg {
	case "--html":
		parsed.asHTML = true
	case "--serve":
		parsed.serve = true
	case "--open":
		parsed.openBrowser = true
	case flagJSON:
		parsed.asJSON = true
	default:
		if strings.HasPrefix(arg, "-") {
			return fmt.Errorf("%w: unknown doc flag %q", ErrUsage, arg)
		}

		info, statErr := os.Stat(arg)
		if statErr == nil && (info.IsDir() || strings.HasSuffix(arg, tmznrExt)) {
			parsed.targetPath = arg
		} else {
			parsed.symbolQuery = arg
		}
	}

	return nil
}

func runDoc(args []string, stdout, stderr io.Writer) error {
	parsed, err := parseDocFlags(args)
	if err != nil {
		return err
	}

	files, err := testrunner.DiscoverFiles(parsed.targetPath)
	if err != nil {
		return fmt.Errorf("discover files in %q: %w", parsed.targetPath, err)
	}

	loader, err := resolveToolLoader(parsed.targetPath)
	if err != nil {
		return err
	}

	docs, err := docgen.ExtractFromFiles(files, loader.fn)
	if err != nil {
		return fmt.Errorf("extract docs: %w", err)
	}

	return emitDocsOutput(parsed, docs, stdout, stderr)
}

func emitDocsOutput(parsed docCmdFlags, docs *docgen.PackageDocs, stdout, stderr io.Writer) error {
	switch {
	case parsed.serve:
		return serveDocsLive(docs, parsed.addr, parsed.openBrowser, stdout, stderr)
	case parsed.asHTML:
		genErr := docgen.GenerateHTML(docs, parsed.outDir)
		if genErr != nil {
			return fmt.Errorf("generate html docs: %w", genErr)
		}

		indexPath := filepath.Join(parsed.outDir, "index.html")

		_, writeErr := fmt.Fprintf(stdout, "Generated HTML docs in %s\n", indexPath)
		if writeErr != nil {
			return fmt.Errorf("write html docs notice: %w", writeErr)
		}

		if parsed.openBrowser {
			return openDocTarget(indexPath)
		}

		return nil
	case parsed.asJSON:
		jsonErr := docgen.WriteJSON(stdout, docs)
		if jsonErr != nil {
			return fmt.Errorf("write doc json: %w", jsonErr)
		}

		return nil
	default:
		_, writeErr := io.WriteString(stdout, docgen.FormatTerminal(docs, parsed.symbolQuery))
		if writeErr != nil {
			return fmt.Errorf("write terminal docs: %w", writeErr)
		}

		return nil
	}
}

func serveDocsLive(
	docs *docgen.PackageDocs,
	addr string,
	openBrowser bool,
	stdout, stderr io.Writer,
) (retErr error) {
	ctx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()

	url, stopSrv, serveErr := docgen.ServeHTML(ctx, docs, addr)
	if serveErr != nil {
		return fmt.Errorf("serve html docs: %w", serveErr)
	}

	defer func() {
		stopErr := stopSrv()
		if stopErr != nil {
			retErr = errors.Join(retErr, fmt.Errorf("stop doc server: %w", stopErr))
		}
	}()

	_, writeErr := fmt.Fprintf(stdout, "Serving Temzunari docs at %s (press Ctrl+C to stop)\n", url)
	if writeErr != nil {
		return fmt.Errorf("write serve notice: %w", writeErr)
	}

	if openBrowser {
		openErr := openDocTarget(url)
		if openErr != nil && stderr != nil {
			_, logErr := fmt.Fprintf(stderr, "doc --open: %v\n", openErr)
			if logErr != nil {
				return fmt.Errorf("write open warning: %w", logErr)
			}
		}
	}

	<-ctx.Done()

	return nil
}

func openDocTarget(target string) error {
	if strings.HasPrefix(target, "-") {
		return fmt.Errorf("%w: %q", ErrUnsafeOpenTarget, target)
	}

	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil
	}

	openerName := "xdg-open"
	if runtime.GOOS == "darwin" {
		openerName = "open"
	}

	openerPath, err := exec.LookPath(openerName)
	if err != nil {
		return fmt.Errorf("locate %s: %w", openerName, err)
	}

	var cmd exec.Cmd

	cmd.Path = openerPath
	cmd.Args = []string{openerPath, target}

	startErr := cmd.Start()
	if startErr != nil {
		return fmt.Errorf("launch %s for %q: %w", openerName, target, startErr)
	}

	return nil
}

func runVendor(args []string, stdout, _ io.Writer) error {
	opts, dir, _, err := parseDepCmdFlags(args)
	if err != nil {
		return err
	}

	manifest, err := project.LoadManifest(dir)
	if err != nil {
		return fmt.Errorf("load manifest: %w", err)
	}

	deps, err := project.Vendor(manifest, opts)
	if err != nil {
		return fmt.Errorf("vendor dependencies: %w", err)
	}

	_, writeErr := fmt.Fprintf(stdout, "Vendored %d dependency package(s) into vendor/\n", len(deps))
	if writeErr != nil {
		return fmt.Errorf("write vendor summary: %w", writeErr)
	}

	return nil
}

func runTree(args []string, stdout, _ io.Writer) error {
	opts, dir, asJSON, err := parseDepCmdFlags(args)
	if err != nil {
		return err
	}

	manifest, err := project.LoadManifest(dir)
	if err != nil {
		return fmt.Errorf("load manifest: %w", err)
	}

	deps, _, err := project.ResolveDependencies(manifest, opts)
	if err != nil {
		return fmt.Errorf("resolve dependencies: %w", err)
	}

	writeErr := project.WriteTree(stdout, manifest, deps, asJSON)
	if writeErr != nil {
		return fmt.Errorf("write dependency tree: %w", writeErr)
	}

	return nil
}

func runVerify(args []string, stdout, _ io.Writer) error {
	opts, dir, asJSON, err := parseDepCmdFlags(args)
	if err != nil {
		return err
	}

	manifest, err := project.LoadManifest(dir)
	if err != nil {
		return fmt.Errorf("load manifest: %w", err)
	}

	deps, _, err := project.ResolveDependencies(manifest, opts)
	if err != nil {
		return fmt.Errorf("resolve dependencies: %w", err)
	}

	writeErr := project.WriteVerifyReport(stdout, manifest, deps, asJSON)
	if writeErr != nil {
		return fmt.Errorf("write verify report: %w", writeErr)
	}

	return nil
}

func parseDepCmdFlags(args []string) (project.ResolveOptions, string, bool, error) {
	opts := project.ResolveOptions{Offline: false, Frozen: false, CacheDir: ""}
	dir := "."
	asJSON := false

	for _, arg := range args {
		switch arg {
		case flagOffline:
			opts.Offline = true
		case flagFrozen:
			opts.Frozen = true
		case flagJSON:
			asJSON = true
		default:
			if strings.HasPrefix(arg, "-") {
				return opts, dir, asJSON, fmt.Errorf("%w: unknown flag %q", ErrUsage, arg)
			}

			dir = arg
		}
	}

	return opts, dir, asJSON, nil
}
