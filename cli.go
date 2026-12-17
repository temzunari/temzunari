package main

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/mir"
)

const tmznrExt = ".tmznr"

var errUsage = errors.New(
	"usage: temzunari compile <path> [-o <out>] [--mode=debug|release-safe|release-fast] [--emit=mir|ir|asm]",
)

func run(args []string, stdout, stderr io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}

	switch args[0] {
	case "compile":
		return runCompile(args[1:], stdout, stderr)
	default:
		return errUsage
	}
}

func runCompile(args []string, stdout, stderr io.Writer) error {
	inputPath, opts, err := parseCompileArgs(args, stdout, stderr)
	if err != nil {
		return err
	}

	err = driver.CompileFile(inputPath, opts)
	if err != nil {
		return fmt.Errorf("compile %q: %w", inputPath, err)
	}

	return nil
}

type rawCompileFlags struct {
	inputPath  string
	outputPath string
	modeRaw    string
	emitRaw    string
}

func parseCompileArgs(args []string, stdout, stderr io.Writer) (string, driver.CompileOptions, error) {
	var parsed rawCompileFlags

	for idx := 0; idx < len(args); idx++ {
		consumed, err := consumeCompileArg(args, idx, &parsed)
		if err != nil {
			return "", driver.CompileOptions{}, err
		}

		idx += consumed
	}

	if parsed.inputPath == "" {
		return "", driver.CompileOptions{}, errUsage
	}

	return buildCompileOptions(parsed, stdout, stderr)
}

func consumeCompileArg(args []string, idx int, parsed *rawCompileFlags) (int, error) {
	arg := args[idx]

	if consumed, matched, err := consumeValueFlag(args, idx, "-o", &parsed.outputPath, true); matched {
		return consumed, err
	}

	if consumed, matched, err := consumeValueFlag(args, idx, "--mode", &parsed.modeRaw, false); matched {
		return consumed, err
	}

	if consumed, matched, err := consumeValueFlag(args, idx, "--emit", &parsed.emitRaw, false); matched {
		return consumed, err
	}

	if strings.HasPrefix(arg, "-") || parsed.inputPath != "" || arg == "" {
		return 0, errUsage
	}

	parsed.inputPath = arg

	return 0, nil
}

func consumeValueFlag(args []string, idx int, name string, target *string, nonEmpty bool) (int, bool, error) {
	arg := args[idx]

	if arg == name {
		if idx+1 >= len(args) {
			return 0, true, errUsage
		}

		val := args[idx+1]
		if nonEmpty && val == "" {
			return 0, true, errUsage
		}

		*target = val

		return 1, true, nil
	}

	prefix := name + "="
	if val, ok := strings.CutPrefix(arg, prefix); ok {
		if nonEmpty && val == "" {
			return 0, true, errUsage
		}

		*target = val

		return 0, true, nil
	}

	return 0, false, nil
}

func buildCompileOptions(
	parsed rawCompileFlags,
	stdout, stderr io.Writer,
) (string, driver.CompileOptions, error) {
	mode, err := mir.ParseBuildMode(parsed.modeRaw)
	if err != nil {
		return "", driver.CompileOptions{}, fmt.Errorf("%w: %w", errUsage, err)
	}

	emit, err := driver.ParseEmitKind(parsed.emitRaw)
	if err != nil {
		return "", driver.CompileOptions{}, fmt.Errorf("%w: %w", errUsage, err)
	}

	outputPath := parsed.outputPath
	if emit == driver.EmitNone && outputPath == "" {
		outputPath = defaultOutputPath(parsed.inputPath)
	}

	return parsed.inputPath, driver.CompileOptions{
		OutputPath: outputPath,
		Mode:       mode,
		Emit:       emit,
		Stdout:     stdout,
		Stderr:     stderr,
		Color:      false,
	}, nil
}

func defaultOutputPath(inputPath string) string {
	base := filepath.Base(inputPath)
	trimmed := strings.TrimSuffix(base, tmznrExt)

	if trimmed == "" || trimmed == "." {
		return "a.out"
	}

	return trimmed
}
