// Package cli implements the unified `temzunari` command-line interface covering
// build, run, test, bench, fuzz, check, fmt, fix, doc, vendor, tree, verify,
// completion, init, explain, version, help, and low-level compile.
package cli

import (
	"errors"
	"fmt"
	"io"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/driver"
)

// Exit codes following clig.dev automation/AI-friendly conventions.
const (
	ExitCodeSuccess = 0
	ExitCodeFailure = 1
	ExitCodeUsage   = 2
)

// ErrUsage indicates invalid CLI arguments, unknown subcommands, or invalid config flags (exit code 2).
var ErrUsage = errors.New("invalid CLI usage")

// ExitCodeError wraps a subprocess failure while preserving the child process's exit code.
type ExitCodeError struct {
	Code int
	Err  error
}

// Error returns the wrapped error message or a formatted status code message.
func (err *ExitCodeError) Error() string {
	if err == nil {
		return ""
	}

	if err.Err != nil {
		return err.Err.Error()
	}

	return fmt.Sprintf("process exited with status %d", err.Code)
}

// Unwrap returns the underlying error wrapped by ExitCodeError.
func (err *ExitCodeError) Unwrap() error {
	if err == nil {
		return nil
	}

	return err.Err
}

// ExitCode maps a CLI error to the standardized Temzunari exit code (0=ok, 1=compile/test/verify fail, 2=usage),
// or preserves the exact exit status when err wraps an *ExitCodeError.
func ExitCode(err error) int {
	if err == nil {
		return ExitCodeSuccess
	}

	if exitCodeErr, ok := errors.AsType[*ExitCodeError](err); ok {
		return exitCodeErr.Code
	}

	if errors.Is(err, ErrUsage) {
		return ExitCodeUsage
	}

	return ExitCodeFailure
}

// FlagSpec describes a single CLI flag for help text and shell completion auto-generation.
type FlagSpec struct {
	Name        string
	Description string
	HasValue    bool
}

// CommandSpec declaratively defines a CLI subcommand (single source of truth for help & completions).
type CommandSpec struct {
	Name    string
	Summary string
	Usage   string
	Flags   []FlagSpec
}

const (
	flagMode              = "--mode"
	flagTarget            = "--target"
	flagEmit              = "--emit"
	flagColor             = "--color"
	flagDiagFormat        = "--diag-format"
	flagMaxErrors         = "--max-errors"
	flagWatch             = "--watch"
	flagOffline           = "--offline"
	flagFrozen            = "--frozen"
	flagQuiet             = "--quiet"
	flagVerbose           = "--verbose"
	flagJSON              = "--json"
	flagFilter            = "--filter"
	flagSeed              = "--seed"
	flagFormat            = "--format"
	flagIters             = "--iters"
	flagTimeout           = "--timeout"
	flagHelp              = "--help"
	flagHelpShort         = "-h"
	flagNoPIE             = "--no-pie"
	flagNoCET             = "--no-cet"
	flagNoRELRO           = "--no-relro"
	flagNoStackClash      = "--no-stack-clash"
	flagStackProtector    = "--stack-protector"
	flagNoStackProtector  = "--no-stack-protector"
	flagAllowLegacyTests  = "--allow-legacy-tests"
	flagLink              = "--link"
	flagIgnoreMinVersion  = "--ignore-min-version"
	flagSplitDebug        = "--split-debug"
	flagStrip             = "--strip"
	flagDebugInfo         = "--debug-info"
	flagSFrame            = "--sframe"
	flagRemapPathPrefix   = "--remap-path-prefix"
	flagTimings           = "--timings"
	flagSizeReport        = "--size-report"
	flagStats             = "--stats"
	flagVersion           = "--version"
	flagVersionShort      = "-V"
	subcmdHelp            = "help"
	subcmdVersion         = "version"
	descOffline           = "Forbid network access"
	descFrozen            = "Forbid lockfile updates"
	descQuiet             = "Suppress non-error output"
	descVerbose           = "Enable verbose logging"
	descBuildMode         = "Build mode (debug|release-safe|release-fast)"
	descColor             = "Color output (auto|always|never)"
	descDiagFormat        = "Diagnostics format (human|json|sarif)"
	descMaxErrors         = "Maximum errors to display"
	descEmit              = "Emit artifact (mir|ir|asm|layout|obj|archive)"
	descIgnoreMinVersion  = "Ignore minimum_temzunari_version check"
	descTarget            = "Target triple (<arch>-<os>)"
	descLink              = "Extra object (.o) or static archive (.a) to link"
	descNoPIE             = "Disable Static-PIE position-independent executable"
	descNoCET             = "Disable Intel CET (IBT/SHSTK) hardening"
	descNoRELRO           = "Disable PT_GNU_RELRO read-only relocations"
	descNoStackClash      = "Disable 4 KiB stack-clash probing"
	descStackProtector    = "Enable stack canary protection"
	descNoStackProtector  = "Disable stack canary protection"
	commandSpecCap        = 18
)

// CommandSpecs returns the authoritative command definition table.
func CommandSpecs() []CommandSpec {
	specs := make([]CommandSpec, 0, commandSpecCap)
	specs = append(specs, buildCommandSpecs()...)
	specs = append(specs, compileCommandSpecs()...)
	specs = append(specs, testCommandSpecs()...)
	specs = append(specs, codeToolCommandSpecs()...)
	specs = append(specs, depCommandSpecs()...)
	specs = append(specs, metaCommandSpecs()...)

	return specs
}

func securityFlagSpecs() []FlagSpec {
	return []FlagSpec{
		{Name: flagNoPIE, Description: descNoPIE, HasValue: false},
		{Name: flagNoCET, Description: descNoCET, HasValue: false},
		{Name: flagNoRELRO, Description: descNoRELRO, HasValue: false},
		{Name: flagNoStackClash, Description: descNoStackClash, HasValue: false},
		{Name: flagStackProtector, Description: descStackProtector, HasValue: false},
		{Name: flagNoStackProtector, Description: descNoStackProtector, HasValue: false},
	}
}

const (
	buildFlagsCap   = 29
	runFlagsCap     = 18
	compileFlagsCap = 27
)

func buildCommandSpecs() []CommandSpec {
	flags := make([]FlagSpec, 0, buildFlagsCap)
	flags = append(flags,
		FlagSpec{Name: "-o", Description: "Output binary or artifact path", HasValue: true},
		FlagSpec{Name: flagMode, Description: descBuildMode, HasValue: true},
		FlagSpec{Name: flagTarget, Description: descTarget, HasValue: true},
		FlagSpec{Name: flagStrip, Description: "Strip symbols/debug (none|debug|all)", HasValue: true},
		FlagSpec{Name: flagDebugInfo, Description: "DWARF 5 level (none|line|full)", HasValue: true},
		FlagSpec{Name: flagSplitDebug, Description: "Write separate .debug file with .gnu_debuglink", HasValue: true},
		FlagSpec{Name: flagSFrame, Description: "Emit Linux SFrame V3 .sframe unwind section", HasValue: false},
		FlagSpec{Name: flagRemapPathPrefix, Description: "Remap source path prefix FROM=TO", HasValue: true},
		FlagSpec{Name: flagEmit, Description: descEmit, HasValue: true},
		FlagSpec{Name: flagLink, Description: descLink, HasValue: true},
	)
	flags = append(flags, securityFlagSpecs()...)
	flags = append(flags,
		FlagSpec{
			Name:        flagTimings,
			Description: "Show phase timings or write Perfetto JSON (--timings=<path>)",
			HasValue:    false,
		},
		FlagSpec{Name: flagSizeReport, Description: "Print binary size breakdown", HasValue: false},
		FlagSpec{Name: flagStats, Description: "Print compiler statistics", HasValue: false},
		FlagSpec{Name: flagJSON, Description: "Emit JSON for stats/size reports", HasValue: false},
		FlagSpec{Name: flagWatch, Description: "Watch source files and rebuild on change", HasValue: false},
		FlagSpec{Name: flagOffline, Description: descOffline, HasValue: false},
		FlagSpec{Name: flagFrozen, Description: descFrozen, HasValue: false},
		FlagSpec{Name: flagIgnoreMinVersion, Description: descIgnoreMinVersion, HasValue: false},
		FlagSpec{Name: flagColor, Description: descColor, HasValue: true},
		FlagSpec{Name: flagDiagFormat, Description: descDiagFormat, HasValue: true},
		FlagSpec{Name: flagMaxErrors, Description: descMaxErrors, HasValue: true},
		FlagSpec{Name: flagQuiet, Description: descQuiet, HasValue: false},
		FlagSpec{Name: flagVerbose, Description: descVerbose, HasValue: false},
	)

	return []CommandSpec{
		{
			Name:    "build",
			Summary: "Build the current project or target source file",
			Usage:   "temzunari build [path] [flags]",
			Flags:   flags,
		},
	}
}

func compileCommandSpecs() []CommandSpec {
	return []CommandSpec{
		runCommandSpec(),
		checkCommandSpec(),
		compileCommandSpec(),
	}
}

func runCommandSpec() CommandSpec {
	runFlags := make([]FlagSpec, 0, runFlagsCap)
	runFlags = append(runFlags,
		FlagSpec{Name: flagMode, Description: descBuildMode, HasValue: true},
		FlagSpec{Name: flagTarget, Description: descTarget, HasValue: true},
		FlagSpec{Name: flagLink, Description: descLink, HasValue: true},
	)
	runFlags = append(runFlags, securityFlagSpecs()...)
	runFlags = append(runFlags,
		FlagSpec{Name: flagWatch, Description: "Re-run on file changes", HasValue: false},
		FlagSpec{Name: flagOffline, Description: descOffline, HasValue: false},
		FlagSpec{Name: flagFrozen, Description: descFrozen, HasValue: false},
		FlagSpec{Name: flagIgnoreMinVersion, Description: descIgnoreMinVersion, HasValue: false},
		FlagSpec{Name: flagColor, Description: descColor, HasValue: true},
		FlagSpec{Name: flagDiagFormat, Description: descDiagFormat, HasValue: true},
		FlagSpec{Name: flagMaxErrors, Description: descMaxErrors, HasValue: true},
		FlagSpec{Name: flagQuiet, Description: descQuiet, HasValue: false},
		FlagSpec{Name: flagVerbose, Description: descVerbose, HasValue: false},
	)

	return CommandSpec{
		Name:    "run",
		Summary: "Compile (via SHA-256 cache) and run a project or single .tmznr script",
		Usage:   "temzunari run [path.tmznr] [flags] [-- args...]",
		Flags:   runFlags,
	}
}

func checkCommandSpec() CommandSpec {
	return CommandSpec{
		Name:    "check",
		Summary: "Typecheck and validate syntax/semantics without code generation",
		Usage:   "temzunari check [path] [flags]",
		Flags: []FlagSpec{
			{Name: flagTarget, Description: descTarget, HasValue: true},
			{Name: flagWatch, Description: "Re-check on file changes", HasValue: false},
			{Name: flagOffline, Description: descOffline, HasValue: false},
			{Name: flagFrozen, Description: descFrozen, HasValue: false},
			{Name: flagIgnoreMinVersion, Description: descIgnoreMinVersion, HasValue: false},
			{Name: flagColor, Description: descColor, HasValue: true},
			{Name: flagDiagFormat, Description: descDiagFormat, HasValue: true},
			{Name: flagMaxErrors, Description: descMaxErrors, HasValue: true},
			{Name: flagQuiet, Description: descQuiet, HasValue: false},
			{Name: flagVerbose, Description: descVerbose, HasValue: false},
		},
	}
}

func compileCommandSpec() CommandSpec {
	compileFlags := make([]FlagSpec, 0, compileFlagsCap)
	compileFlags = append(compileFlags,
		FlagSpec{Name: "-o", Description: "Output path", HasValue: true},
		FlagSpec{Name: flagMode, Description: descBuildMode, HasValue: true},
		FlagSpec{Name: flagEmit, Description: descEmit, HasValue: true},
		FlagSpec{Name: flagTarget, Description: descTarget, HasValue: true},
		FlagSpec{Name: flagStrip, Description: "Strip symbols/debug (none|debug|all)", HasValue: true},
		FlagSpec{Name: flagDebugInfo, Description: "DWARF 5 level (none|line|full)", HasValue: true},
		FlagSpec{Name: flagSplitDebug, Description: "Write separate .debug file with .gnu_debuglink", HasValue: true},
		FlagSpec{Name: flagSFrame, Description: "Emit Linux SFrame V3 .sframe unwind section", HasValue: false},
		FlagSpec{Name: flagRemapPathPrefix, Description: "Remap source path prefix FROM=TO", HasValue: true},
		FlagSpec{Name: flagLink, Description: descLink, HasValue: true},
	)
	compileFlags = append(compileFlags, securityFlagSpecs()...)
	compileFlags = append(compileFlags,
		FlagSpec{
			Name:        flagTimings,
			Description: "Show phase timings or write Perfetto JSON (--timings=<path>)",
			HasValue:    false,
		},
		FlagSpec{Name: flagSizeReport, Description: "Print binary size breakdown", HasValue: false},
		FlagSpec{Name: flagStats, Description: "Print compiler statistics", HasValue: false},
		FlagSpec{Name: flagJSON, Description: "Emit JSON for stats/size reports", HasValue: false},
		FlagSpec{Name: flagColor, Description: descColor, HasValue: true},
		FlagSpec{Name: flagDiagFormat, Description: descDiagFormat, HasValue: true},
		FlagSpec{Name: flagMaxErrors, Description: descMaxErrors, HasValue: true},
		FlagSpec{Name: flagQuiet, Description: descQuiet, HasValue: false},
		FlagSpec{Name: flagVerbose, Description: descVerbose, HasValue: false},
	)

	return CommandSpec{
		Name:    "compile",
		Summary: "Low-level single-file compiler invocation",
		Usage:   "temzunari compile <path.tmznr> [-o <out>] [--mode=...] [--emit=...] [--target=...]",
		Flags:   compileFlags,
	}
}

func testCommandSpecs() []CommandSpec {
	return []CommandSpec{
		{
			Name:    "test",
			Summary: "Run @test, @expect_trap, and DocTests with Process-Per-Test isolation",
			Usage:   "temzunari test [path] [flags]",
			Flags: []FlagSpec{
				{Name: flagFilter, Description: "Run tests matching substring", HasValue: true},
				{Name: flagMode, Description: "Build mode (debug|release-safe|release-fast)", HasValue: true},
				{Name: flagTimeout, Description: "Per-test timeout (e.g. 10s)", HasValue: true},
				{Name: flagSeed, Description: "Deterministic RNG seed", HasValue: true},
				{Name: flagFormat, Description: "Output format (human|json|junit)", HasValue: true},
				{Name: "--doc", Description: "Run DocTests only", HasValue: false},
				{
					Name:        flagAllowLegacyTests,
					Description: "Allow parameterless @test functions without *testing.TestContext",
					HasValue:    false,
				},
				{Name: flagWatch, Description: "Re-run tests on file changes", HasValue: false},
				{Name: flagQuiet, Description: descQuiet, HasValue: false},
				{Name: flagVerbose, Description: descVerbose, HasValue: false},
			},
		},
		{
			Name:    "bench",
			Summary: "Run @bench functions with benchstat-compatible output",
			Usage:   "temzunari bench [path] [flags]",
			Flags: []FlagSpec{
				{Name: flagFilter, Description: "Filter benchmarks by name", HasValue: true},
				{Name: flagIters, Description: "Iterations per benchmark", HasValue: true},
				{Name: flagFormat, Description: "Output format (human|json)", HasValue: true},
				{Name: flagQuiet, Description: descQuiet, HasValue: false},
				{Name: flagVerbose, Description: descVerbose, HasValue: false},
			},
		},
		{
			Name:    "fuzz",
			Summary: "Run coverage/mutation fuzzing on @fuzz targets",
			Usage:   "temzunari fuzz [path] [flags]",
			Flags: []FlagSpec{
				{Name: flagFilter, Description: "Filter fuzz targets by name", HasValue: true},
				{Name: flagSeed, Description: "Fuzzer RNG seed", HasValue: true},
				{Name: flagIters, Description: "Maximum fuzz executions", HasValue: true},
				{Name: flagTimeout, Description: "Per-input fuzz timeout (e.g. 2s)", HasValue: true},
				{Name: flagQuiet, Description: descQuiet, HasValue: false},
				{Name: flagVerbose, Description: descVerbose, HasValue: false},
			},
		},
	}
}

func codeToolCommandSpecs() []CommandSpec {
	return []CommandSpec{
		{
			Name:    "fmt",
			Summary: "Format Temzunari source files with the zero-config Wadler-Lindig formatter",
			Usage:   "temzunari fmt [--check] [--diff] [--stdin] [paths...]",
			Flags: []FlagSpec{
				{Name: "--check", Description: "Exit non-zero if any file needs formatting", HasValue: false},
				{Name: "--diff", Description: "Print unified diff of formatting changes", HasValue: false},
				{Name: "--stdin", Description: "Format source from stdin to stdout", HasValue: false},
			},
		},
		{
			Name:    "fix",
			Summary: "Automatically apply MachineApplicable fixes and modernizers",
			Usage:   "temzunari fix [--dry-run] [--allow-dirty] [paths...]",
			Flags: []FlagSpec{
				{Name: "--dry-run", Description: "Print unified diff without modifying files", HasValue: false},
				{Name: "--allow-dirty", Description: "Allow running on a dirty git working tree", HasValue: false},
			},
		},
		{
			Name:    "doc",
			Summary: "View or generate documentation from /// and //! doc comments",
			Usage:   "temzunari doc [symbol] [--html] [-o dir] [--serve] [--open] [--json]",
			Flags: []FlagSpec{
				{Name: "--html", Description: "Generate searchable static HTML site", HasValue: false},
				{Name: "-o", Description: "Output directory for --html", HasValue: true},
				{Name: "--serve", Description: "Serve HTML docs over local HTTP", HasValue: false},
				{Name: "--addr", Description: "HTTP bind address for --serve", HasValue: true},
				{Name: "--open", Description: "Open browser when generating or serving docs", HasValue: false},
				{Name: "--path", Description: "Source directory or file to document", HasValue: true},
				{Name: flagJSON, Description: "Emit machine-readable JSON docs", HasValue: false},
			},
		},
	}
}

func depCommandSpecs() []CommandSpec {
	return []CommandSpec{
		{
			Name:    "vendor",
			Summary: "Copy all resolved dependencies locally into vendor/",
			Usage:   "temzunari vendor [--offline] [--frozen] [dir]",
			Flags: []FlagSpec{
				{Name: flagOffline, Description: descOffline, HasValue: false},
				{Name: flagFrozen, Description: descFrozen, HasValue: false},
			},
		},
		{
			Name:    "tree",
			Summary: "Display dependency graph",
			Usage:   "temzunari tree [--json] [--offline] [--frozen] [dir]",
			Flags: []FlagSpec{
				{Name: flagJSON, Description: "Output JSON with schema_version", HasValue: false},
				{Name: flagOffline, Description: descOffline, HasValue: false},
				{Name: flagFrozen, Description: descFrozen, HasValue: false},
			},
		},
		{
			Name:    "verify",
			Summary: "Re-verify SHA-256 hashes of all dependencies and print license inventory",
			Usage:   "temzunari verify [--json] [--offline] [--frozen] [dir]",
			Flags: []FlagSpec{
				{Name: flagJSON, Description: "Output JSON with schema_version", HasValue: false},
				{Name: flagOffline, Description: descOffline, HasValue: false},
				{Name: flagFrozen, Description: descFrozen, HasValue: false},
			},
		},
	}
}

func metaCommandSpecs() []CommandSpec {
	return []CommandSpec{
		{
			Name:    "completion",
			Summary: "Generate shell completion script (bash|zsh|fish)",
			Usage:   "temzunari completion <bash|zsh|fish>",
			Flags:   nil,
		},
		{
			Name:    "init",
			Summary: "Initialize a new Temzunari project (--bin|--lib x --target=<arch>-<os>)",
			Usage:   "temzunari init [--bin|--lib] [--target=<arch>-<os>] [--name=<name>] [dir]",
			Flags: []FlagSpec{
				{Name: "--bin", Description: "Create a binary executable project (default)", HasValue: false},
				{Name: "--lib", Description: "Create a library project", HasValue: false},
				{Name: flagTarget, Description: "Default target triple (<arch>-<os>)", HasValue: true},
				{Name: "--name", Description: "Package name", HasValue: true},
			},
		},
		{
			Name:    "explain",
			Summary: "Show detailed offline documentation for a diagnostic error code",
			Usage:   "temzunari explain <code|--list>",
			Flags: []FlagSpec{
				{Name: "--list", Description: "List all registered error codes", HasValue: false},
			},
		},
		{
			Name:    subcmdVersion,
			Summary: "Print Temzunari version and toolchain information",
			Usage:   "temzunari version [--verbose] [--json]",
			Flags: []FlagSpec{
				{Name: flagVerbose, Description: "Show build provenance, host target, runtime, and backends", HasValue: false},
				{Name: flagJSON, Description: "Output machine-readable JSON with schema_version", HasValue: false},
			},
		},
		{
			Name:    subcmdHelp,
			Summary: "Show CLI help for temzunari or a subcommand",
			Usage:   "temzunari help [subcommand]",
			Flags:   nil,
		},
	}
}

type subcommandHandler func(args []string, stdout, stderr io.Writer) error

func subcommandTable() map[string]subcommandHandler {
	wrapOutOnly := func(fn func([]string, io.Writer) error) subcommandHandler {
		return func(args []string, stdout, _ io.Writer) error { return fn(args, stdout) }
	}

	return map[string]subcommandHandler{
		"compile":        runCompile,
		"build":          runBuild,
		"run":            runRun,
		"check":          runCheck,
		"test":           runTest,
		"bench":          runBench,
		"fuzz":           runFuzz,
		"fmt":            runFmt,
		"fix":            runFix,
		"doc":            runDoc,
		"vendor":         runVendor,
		"tree":           runTree,
		"verify":         runVerify,
		"completion":     wrapOutOnly(runCompletion),
		"init":           wrapOutOnly(runInit),
		"explain":        wrapOutOnly(runExplain),
		subcmdVersion:    wrapOutOnly(runVersion),
		flagVersion:      wrapOutOnly(runVersion),
		flagVersionShort: wrapOutOnly(runVersion),
		subcmdHelp:       wrapOutOnly(runHelp),
		flagHelp:         wrapOutOnly(runHelp),
		flagHelpShort:    wrapOutOnly(runHelp),
	}
}

// Run executes the unified Temzunari CLI with args, writing to stdout and stderr.
func Run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: missing subcommand (run `temzunari help`)", ErrUsage)
	}

	subcmd := args[0]

	handler, ok := subcommandTable()[subcmd]
	if !ok {
		return fmt.Errorf("%w: unknown subcommand %q (run `temzunari help`)", ErrUsage, subcmd)
	}

	if subcmd != subcmdHelp && subcmd != flagHelp && subcmd != flagHelpShort && hasHelpFlag(args[1:]) {
		return runHelp([]string{canonicalSubcommandName(subcmd)}, stdout)
	}

	return handler(args[1:], stdout, stderr)
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}

		if arg == flagHelp || arg == flagHelpShort {
			return true
		}
	}

	return false
}

func canonicalSubcommandName(subcmd string) string {
	if subcmd == flagVersion || subcmd == flagVersionShort {
		return subcmdVersion
	}

	return subcmd
}

// isTerminal reports whether writer is connected to an interactive terminal (TTY).
func isTerminal(writer io.Writer) bool {
	return diag.IsTerminal(writer)
}

// ShouldPrintError reports whether main() should print err to stderr (diagnostics are already rendered).
func ShouldPrintError(err error) bool {
	return err != nil && !errors.Is(err, driver.ErrDiagnostics)
}
