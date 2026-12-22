package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/temzunari/temzunari/internal/buildinfo"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/project"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	initDirPerm  = 0o755
	initFilePerm = 0o644
)

type initFlags struct {
	isLib     bool
	targetRaw string
	pkgName   string
	dir       string
}

func parseInitFlags(args []string) (initFlags, error) {
	parsed := initFlags{isLib: false, targetRaw: "", pkgName: "", dir: "."}

	for idx := 0; idx < len(args); idx++ {
		if c, ok, err := consumeValueFlag(args, idx, flagTarget, &parsed.targetRaw, false); ok {
			if err != nil {
				return parsed, err
			}

			idx += c

			continue
		}

		if c, ok, err := consumeValueFlag(args, idx, "--name", &parsed.pkgName, true); ok {
			if err != nil {
				return parsed, err
			}

			idx += c

			continue
		}

		switch args[idx] {
		case "--bin":
			parsed.isLib = false
		case "--lib":
			parsed.isLib = true
		default:
			if strings.HasPrefix(args[idx], "-") {
				return parsed, fmt.Errorf("%w: unknown init flag %q", ErrUsage, args[idx])
			}

			parsed.dir = args[idx]
		}
	}

	return parsed, nil
}

func runInit(args []string, stdout io.Writer) error {
	parsed, err := parseInitFlags(args)
	if err != nil {
		return err
	}

	targetSpec, err := target.Parse(parsed.targetRaw)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUsage, err)
	}

	absDir, err := filepath.Abs(parsed.dir)
	if err != nil {
		return fmt.Errorf("resolve init dir %q: %w", parsed.dir, err)
	}

	pkgName := parsed.pkgName
	if pkgName == "" {
		pkgName = filepath.Base(absDir)
	}

	srcDir := filepath.Join(absDir, "src")

	mkErr := os.MkdirAll(srcDir, initDirPerm)
	if mkErr != nil {
		return fmt.Errorf("create src dir: %w", mkErr)
	}

	kind := "bin"
	entryRel := "src/main.tmznr"
	entryContent := renderInitBinSource(targetSpec)

	if parsed.isLib {
		kind = packageKindLib
		entryRel = "src/lib.tmznr"
		entryContent = renderInitLibSource(pkgName)
	}

	files := map[string]string{
		filepath.Join(absDir, project.ManifestFileName): renderInitTOML(pkgName, kind, entryRel, parsed.targetRaw),
		filepath.Join(absDir, entryRel):                 entryContent,
		filepath.Join(absDir, ".gitignore"):             "/target\n*.debug\n",
	}

	for path, content := range files {
		writeErr := os.WriteFile(path, []byte(content), initFilePerm)
		if writeErr != nil {
			return fmt.Errorf("write %q: %w", path, writeErr)
		}
	}

	_, writeErr := fmt.Fprintf(stdout, "Initialized Temzunari %s project %q (%s-%s) in %s\n",
		kind, pkgName, targetSpec.Arch.String(), targetSpec.OS.String(), absDir)
	if writeErr != nil {
		return fmt.Errorf("write init summary: %w", writeErr)
	}

	return nil
}

func renderInitTOML(name, kind, entryRel, targetRaw string) string {
	var builder strings.Builder

	builder.WriteString("[package]\n")
	fmt.Fprintf(&builder, "name = %q\n", name)
	builder.WriteString("version = \"0.1.0\"\n")
	builder.WriteString("license = \"MIT\"\n")
	fmt.Fprintf(&builder, "kind = %q\n", kind)
	fmt.Fprintf(&builder, "entry = %q\n", entryRel)
	fmt.Fprintf(&builder, "minimum_temzunari_version = %q\n", project.CompilerVersion())

	if targetRaw != "" {
		fmt.Fprintf(&builder, "target = %q\n", targetRaw)
	}

	builder.WriteString("\n[dependencies]\n")

	return builder.String()
}

func renderInitBinSource(spec target.Spec) string {
	if spec.OS == target.OSFreestanding || spec.OS == target.OSUEFI {
		return "//! Freestanding entry point.\n\n" +
			"import std.testing;\n\n" +
			"/// Kernel / freestanding entry point.\n" +
			"public function main(): Int32 {\n" +
			"    return 0i32;\n" +
			"}\n\n" +
			"@test\n" +
			"function test_smoke(tc: *testing.TestContext) {\n" +
			"    _ = tc;\n" +
			"    _ = main();\n" +
			"}\n"
	}

	if spec.Arch == target.ArchWasm32 {
		return "//! WebAssembly (WASI) entry point.\n\n" +
			"/// Adds two integers.\n" +
			"public function add(a: Int32, b: Int32): Int32 {\n" +
			"    return a + b;\n" +
			"}\n\n" +
			"function main(): Int32 {\n" +
			"    return add(a: 20i32, b: 22i32);\n" +
			"}\n"
	}

	return "//! Temzunari application entry point.\n\n" +
		"import std.fmt;\n" +
		"import std.io;\n" +
		"import std.testing;\n\n" +
		"/// Returns the greeting value.\n" +
		"public function add(a: Int64, b: Int64): Int64 {\n" +
		"    return a + b;\n" +
		"}\n\n" +
		"function main() {\n" +
		"    const out = io.stdout();\n" +
		"    fmt.write(to: out, format: \"Hello, Temzunari! ({})\\n\", value: add(a: 20i64, b: 22i64));\n" +
		"}\n\n" +
		"@test\n" +
		"function test_add(tc: *testing.TestContext) {\n" +
		"    _ = tc.allocator();\n" +
		"    testing.expect_eq_i64(actual: add(a: 20i64, b: 22i64), expected: 42i64, message: \"add mismatch\");\n" +
		"}\n"
}

func renderInitLibSource(name string) string {
	return fmt.Sprintf("//! Library module `%s`.\n\n", name) +
		"import std.testing;\n\n" +
		"/// Adds two 64-bit integers.\n" +
		"public function add(a: Int64, b: Int64): Int64 {\n" +
		"    return a + b;\n" +
		"}\n\n" +
		"@test\n" +
		"function test_add(tc: *testing.TestContext) {\n" +
		"    _ = tc.allocator();\n" +
		"    testing.expect_eq_i64(actual: add(a: 2i64, b: 3i64), expected: 5i64, message: \"add mismatch\");\n" +
		"}\n"
}

func runExplain(args []string, stdout io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: usage: temzunari explain <code|--list>", ErrUsage)
	}

	if args[0] == "--list" {
		for _, entry := range diag.AllCodes() {
			_, err := fmt.Fprintf(stdout, "%-6s [%-7s] %s\n", entry.Code, entry.Category, entry.Title)
			if err != nil {
				return fmt.Errorf("write error code list: %w", err)
			}
		}

		return nil
	}

	exp, ok := diag.ExplainCode(args[0])
	if !ok {
		return fmt.Errorf("%w: unknown diagnostic code %q (run `temzunari explain --list`)", ErrUsage, args[0])
	}

	_, err := io.WriteString(stdout, diag.FormatExplanation(exp))
	if err != nil {
		return fmt.Errorf("write explanation: %w", err)
	}

	return nil
}

func runVersion(args []string, stdout io.Writer) error {
	verbose := false
	asJSON := false

	for _, arg := range args {
		switch arg {
		case flagVerbose, "-v":
			verbose = true
		case flagJSON:
			asJSON = true
		default:
			return fmt.Errorf("%w: unknown version flag %q", ErrUsage, arg)
		}
	}

	info := buildinfo.Current()
	if asJSON {
		raw, err := json.MarshalIndent(info.ToMap(), "", "  ")
		if err != nil {
			return fmt.Errorf("marshal version json: %w", err)
		}

		_, writeErr := io.WriteString(stdout, string(raw)+"\n")
		if writeErr != nil {
			return fmt.Errorf("write version json: %w", writeErr)
		}

		return nil
	}

	var builder strings.Builder

	fmt.Fprintf(&builder, "temzunari %s\n", info.Version)

	if verbose {
		fmt.Fprintf(&builder, "commit: %s\n", info.Commit)
		fmt.Fprintf(&builder, "build_date: %s\n", info.BuildDate)
		fmt.Fprintf(&builder, "stage: %s\n", info.BuildStage)
		fmt.Fprintf(&builder, "bootstrap_origin: %s\n", info.BootstrapOrigin)
		fmt.Fprintf(&builder, "runtime: %s\n", info.Runtime)
		fmt.Fprintf(&builder, "host: %s\n", info.Host)
		fmt.Fprintf(&builder, "targets: %s\n", strings.Join(info.Targets, ", "))
		fmt.Fprintf(&builder, "backends: %s (zero external dependencies)\n", strings.Join(info.Backends, ", "))
	}

	_, err := io.WriteString(stdout, builder.String())
	if err != nil {
		return fmt.Errorf("write version info: %w", err)
	}

	return nil
}

func runCompletion(args []string, stdout io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("%w: usage: temzunari completion <bash|zsh|fish>", ErrUsage)
	}

	specs := CommandSpecs()

	var script string

	switch args[0] {
	case "bash":
		script = generateBashCompletion(specs)
	case "zsh":
		script = generateZshCompletion(specs)
	case "fish":
		script = generateFishCompletion(specs)
	default:
		return fmt.Errorf("%w: unsupported shell %q (expected bash, zsh, or fish)", ErrUsage, args[0])
	}

	_, err := io.WriteString(stdout, script)
	if err != nil {
		return fmt.Errorf("write %s completion: %w", args[0], err)
	}

	return nil
}

func generateBashCompletion(specs []CommandSpec) string {
	subcmds := make([]string, 0, len(specs))

	var cases strings.Builder

	for _, spec := range specs {
		subcmds = append(subcmds, spec.Name)

		flagNames := make([]string, 0, len(spec.Flags))
		for _, fl := range spec.Flags {
			flagNames = append(flagNames, fl.Name)
		}

		fmt.Fprintf(&cases,
			"        %s)\n            COMPREPLY=( $(compgen -W %q -- \"$cur\") )\n"+
				"            return 0\n            ;;\n",
			spec.Name, strings.Join(flagNames, " "))
	}

	return fmt.Sprintf(`# bash completion for temzunari (auto-generated)
_temzunari_complete() {
    local cur prev cmd
    cur="${COMP_WORDS[COMP_CWORD]}"
    cmd="${COMP_WORDS[1]}"
    if [[ ${COMP_CWORD} -eq 1 ]]; then
        COMPREPLY=( $(compgen -W "%s" -- "$cur") )
        return 0
    fi
    case "$cmd" in
%s    esac
}
complete -F _temzunari_complete temzunari
`, strings.Join(subcmds, " "), cases.String())
}

func generateZshCompletion(specs []CommandSpec) string {
	var builder strings.Builder

	builder.WriteString("#compdef temzunari\n# zsh completion for temzunari (auto-generated)\n")
	builder.WriteString("_temzunari() {\n")
	builder.WriteString("  local context state state_descr line\n")
	builder.WriteString("  typeset -A opt_args\n")
	builder.WriteString("  local -a commands\n")
	builder.WriteString("  commands=(\n")

	for _, spec := range specs {
		fmt.Fprintf(&builder, "    '%s:%s'\n", spec.Name, sanitizeZshText(spec.Summary))
	}

	builder.WriteString("  )\n")
	builder.WriteString("  _arguments -C '1: :->command' '*::arg:->args'\n")
	builder.WriteString("  case $state in\n")
	builder.WriteString("    (command)\n")
	builder.WriteString("      _describe 'command' commands\n")
	builder.WriteString("      ;;\n")
	builder.WriteString("    (args)\n")
	builder.WriteString("      case $line[1] in\n")

	for _, spec := range specs {
		writeZshSubcommandCase(&builder, spec)
	}

	builder.WriteString("      esac\n")
	builder.WriteString("      ;;\n")
	builder.WriteString("  esac\n")
	builder.WriteString("}\n_temzunari \"$@\"\n")

	return builder.String()
}

func writeZshSubcommandCase(builder *strings.Builder, spec CommandSpec) {
	fmt.Fprintf(builder, "        (%s)\n", spec.Name)

	if len(spec.Flags) == 0 {
		builder.WriteString("          _files\n")
		builder.WriteString("          ;;\n")

		return
	}

	builder.WriteString("          _arguments \\\n")

	for _, fl := range spec.Flags {
		desc := sanitizeZshText(fl.Description)
		if fl.HasValue {
			fmt.Fprintf(builder, "            '%s[%s]:value:' \\\n", fl.Name, desc)
		} else {
			fmt.Fprintf(builder, "            '%s[%s]' \\\n", fl.Name, desc)
		}
	}

	builder.WriteString("            '*:file:_files'\n")
	builder.WriteString("          ;;\n")
}

func sanitizeZshText(raw string) string {
	clean := strings.ReplaceAll(raw, "'", "")
	clean = strings.ReplaceAll(clean, "[", "(")
	clean = strings.ReplaceAll(clean, "]", ")")

	return clean
}

func generateFishCompletion(specs []CommandSpec) string {
	var builder strings.Builder

	builder.WriteString("# fish completion for temzunari (auto-generated)\n")

	for _, spec := range specs {
		fmt.Fprintf(&builder, "complete -c temzunari -n '__fish_use_subcommand' -a '%s' -d '%s'\n",
			spec.Name, strings.ReplaceAll(spec.Summary, "'", ""))

		for _, flagSpec := range spec.Flags {
			trimmed := strings.TrimLeft(flagSpec.Name, "-")
			desc := strings.ReplaceAll(flagSpec.Description, "'", "")

			switch {
			case strings.HasPrefix(flagSpec.Name, "--"):
				fmt.Fprintf(&builder, "complete -c temzunari -n '__fish_seen_subcommand_from %s' -l '%s' -d '%s'\n",
					spec.Name, trimmed, desc)
			case strings.HasPrefix(flagSpec.Name, "-") && len(trimmed) == 1:
				fmt.Fprintf(&builder, "complete -c temzunari -n '__fish_seen_subcommand_from %s' -s '%s' -d '%s'\n",
					spec.Name, trimmed, desc)
			}
		}
	}

	return builder.String()
}

func runHelp(args []string, stdout io.Writer) error {
	specs := CommandSpecs()

	if len(args) > 0 && args[0] != flagHelp && args[0] != flagHelpShort {
		return writeSubcommandHelp(specs, args[0], stdout)
	}

	var builder strings.Builder

	fmt.Fprintf(&builder,
		"Temzunari Compiler & Toolchain (%s)\n\nUsage:\n  temzunari <command> [arguments]\n\nCommands:\n",
		project.CompilerVersion())

	for _, spec := range specs {
		fmt.Fprintf(&builder, "  %-12s %s\n", spec.Name, spec.Summary)
	}

	builder.WriteString("\nRun `temzunari help <command>` for command-specific flags.\n")

	_, err := io.WriteString(stdout, builder.String())
	if err != nil {
		return fmt.Errorf("write help output: %w", err)
	}

	return nil
}

func writeSubcommandHelp(specs []CommandSpec, name string, stdout io.Writer) error {
	for _, spec := range specs {
		if spec.Name != name {
			continue
		}

		var builder strings.Builder

		fmt.Fprintf(&builder, "%s — %s\n\nUsage:\n  %s\n", spec.Name, spec.Summary, spec.Usage)

		if len(spec.Flags) > 0 {
			builder.WriteString("\nFlags:\n")

			for _, fl := range spec.Flags {
				fmt.Fprintf(&builder, "  %-24s %s\n", fl.Name, fl.Description)
			}
		}

		_, err := io.WriteString(stdout, builder.String())
		if err != nil {
			return fmt.Errorf("write help for %q: %w", name, err)
		}

		return nil
	}

	return fmt.Errorf("%w: unknown subcommand %q", ErrUsage, name)
}
