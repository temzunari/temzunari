package main

import (
	"bytes"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/temzunari/temzunari/internal/driver"
)

const (
	e2eRootDir         = "e2e"
	tmznrExtension     = ".tmznr"
	outputHeader       = "// Output:"
	compileErrorHeader = "// CompileError:"
	trapHeader         = "// Trap:"
	commentPrefix      = "//"
	flagModeDebug      = "--mode=" + modeDebug
	flagModeSafe       = "--mode=" + modeReleaseSafe
	flagModeFast       = "--mode=" + modeReleaseFast
)

type e2eExpectationKind uint8

const (
	expectOutput e2eExpectationKind = iota + 1
	expectCompileError
	expectTrap
)

type e2eExpectation struct {
	kind           e2eExpectationKind
	expectedOutput string
	hasOutput      bool
	patterns       []string
}

type e2eSample struct {
	relSlash    string
	fullPath    string
	expectation e2eExpectation
}

func TestE2E(t *testing.T) {
	t.Parallel()

	samples := discoverE2ESamples(t)
	if len(samples) == 0 {
		t.Fatal("no E2E samples with expectation headers found under e2e/")
	}

	modes := []string{modeDebug, modeReleaseSafe, modeReleaseFast}

	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			for _, sample := range samples {
				if mode == modeReleaseFast && sample.expectation.kind == expectTrap {
					continue
				}

				t.Run(sample.relSlash, func(t *testing.T) {
					t.Parallel()
					runCompiledE2ESample(t, sample, mode)
				})
			}
		})
	}
}

func TestCompileE2EHelloWorldStaticBinary(t *testing.T) {
	t.Parallel()

	helloPath := filepath.Join(e2eRootDir, "hello", "hello.tmznr")
	modes := []string{modeDebug, modeReleaseSafe, modeReleaseFast}

	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()

			outBin := filepath.Join(t.TempDir(), "hello_"+mode)

			var stdout, stderr bytes.Buffer

			err := run([]string{compileSubcommand, helloPath, "-o", outBin, "--mode=" + mode}, &stdout, &stderr)
			if err != nil {
				t.Fatalf("temzunari compile (%s) failed: %v\nstderr:\n%s", mode, err, stderr.String())
			}

			if stderr.Len() != 0 {
				t.Fatalf("unexpected compile stderr (%s): %s", mode, stderr.String())
			}

			var runOut, runErr bytes.Buffer

			execErr := runCompiledBinary(t, outBin, &runOut, &runErr)
			if execErr != nil {
				t.Fatalf("running compiled binary (%s) failed: %v\nstdout: %q\nstderr: %q",
					mode, execErr, runOut.String(), runErr.String())
			}

			if runOut.String() != "hello world\n" {
				t.Fatalf("binary stdout (%s) = %q, want %q", mode, runOut.String(), "hello world\n")
			}

			if runErr.Len() != 0 {
				t.Fatalf("unexpected binary stderr (%s): %q", mode, runErr.String())
			}

			verifyStaticNoLibcBinary(t, outBin)
		})
	}
}

func TestCompileE2EInvalidFormatTraps(t *testing.T) {
	t.Parallel()

	tempDir := t.TempDir()
	srcPath := filepath.Join(tempDir, "bad_fmt.tmznr")
	outBin := filepath.Join(tempDir, "bad_fmt")
	src := `import std.fmt;
import std.io;

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "unclosed {", value: "x");
}
`

	writeErr := os.WriteFile(srcPath, []byte(src), testFilePerm)
	if writeErr != nil {
		t.Fatalf("write source: %v", writeErr)
	}

	var stdout, stderr bytes.Buffer

	compErr := run([]string{compileSubcommand, srcPath, "-o", outBin}, &stdout, &stderr)
	if compErr != nil {
		t.Fatalf("compile failed: %v\nstderr:\n%s", compErr, stderr.String())
	}

	var runOut, runErr bytes.Buffer

	execErr := runCompiledBinary(t, outBin, &runOut, &runErr)

	var exitErr *exec.ExitError
	if !errors.As(execErr, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("expected non-zero trap exit, got err=%v", execErr)
	}

	if !strings.Contains(runErr.String(), "R0004") {
		t.Fatalf("expected R0004 trap in stderr, got %q", runErr.String())
	}
}

func TestCompileReleaseModesBehavior(t *testing.T) {
	t.Parallel()

	sumOddPath := filepath.Join(e2eRootDir, "control_flow", "sum_odd.tmznr")

	var debugIR, safeIR, fastIR, stderr bytes.Buffer

	debugErr := run([]string{compileSubcommand, sumOddPath, flagModeDebug, emitIRFlag}, &debugIR, &stderr)
	if debugErr != nil {
		t.Fatalf("emit debug ir failed: %v\n%s", debugErr, stderr.String())
	}

	safeErr := run([]string{compileSubcommand, sumOddPath, flagModeSafe, emitIRFlag}, &safeIR, &stderr)
	if safeErr != nil {
		t.Fatalf("emit release-safe ir failed: %v\n%s", safeErr, stderr.String())
	}

	fastErr := run([]string{compileSubcommand, sumOddPath, flagModeFast, emitIRFlag}, &fastIR, &stderr)
	if fastErr != nil {
		t.Fatalf("emit release-fast ir failed: %v\n%s", fastErr, stderr.String())
	}

	if !strings.Contains(safeIR.String(), "checked_add") {
		t.Fatalf("release-safe IR should preserve overflow safety checks:\n%s", safeIR.String())
	}

	if strings.Contains(fastIR.String(), "checked_add") {
		t.Fatalf("release-fast IR should omit overflow safety checks:\n%s", fastIR.String())
	}

	debugLines := strings.Count(debugIR.String(), "\n")
	fastLines := strings.Count(fastIR.String(), "\n")

	if fastLines >= debugLines {
		t.Fatalf("expected release-fast IR (%d lines) to be smaller than debug IR (%d lines)", fastLines, debugLines)
	}
}

func verifyStaticNoLibcBinary(t *testing.T, binPath string) {
	t.Helper()

	elfFile, err := elf.Open(binPath)
	if err != nil {
		t.Fatalf("debug/elf.Open(%s) failed: %v", binPath, err)
	}

	defer func() {
		closeErr := elfFile.Close()
		if closeErr != nil {
			t.Errorf("close ELF %s: %v", binPath, closeErr)
		}
	}()

	if elfFile.Class != elf.ELFCLASS64 || elfFile.Machine != elf.EM_X86_64 {
		t.Fatalf("expected ELF64 x86-64 for %s, got class=%v machine=%v", binPath, elfFile.Class, elfFile.Machine)
	}

	verifyStaticNoLibcProgs(t, binPath, elfFile.Progs)
}

func verifyStaticNoLibcProgs(t *testing.T, binPath string, progs []*elf.Prog) {
	t.Helper()

	hasLoad := false

	for _, prog := range progs {
		if prog.Type == elf.PT_INTERP || prog.Type == elf.PT_DYNAMIC {
			t.Fatalf("expected statically linked no-libc binary %s, found %v", binPath, prog.Type)
		}

		if prog.Type == elf.PT_LOAD {
			hasLoad = true
		}

		if prog.Type == elf.PT_GNU_STACK && prog.Flags&elf.PF_X != 0 {
			t.Fatalf("binary %s has executable PT_GNU_STACK", binPath)
		}
	}

	if !hasLoad {
		t.Fatalf("binary %s missing PT_LOAD program header", binPath)
	}
}

func runCompiledE2ESample(t *testing.T, sample e2eSample, mode string) {
	t.Helper()

	outBin := filepath.Join(t.TempDir(), "prog")

	var stdout, stderr bytes.Buffer

	compErr := run([]string{compileSubcommand, sample.fullPath, "-o", outBin, "--mode=" + mode}, &stdout, &stderr)

	if sample.expectation.kind == expectCompileError {
		verifyCompileErrorSample(t, sample, compErr, stdout.String(), stderr.String())

		return
	}

	if compErr != nil {
		t.Fatalf("temzunari compile (%s) %s failed: %v\nstderr:\n%s", mode, sample.fullPath, compErr, stderr.String())
	}

	if stderr.Len() != 0 {
		t.Fatalf("unexpected compile stderr (%s) for %s:\n%s", mode, sample.fullPath, stderr.String())
	}

	verifyStaticNoLibcBinary(t, outBin)

	var runOut, runErr bytes.Buffer

	execErr := runCompiledBinary(t, outBin, &runOut, &runErr)

	switch sample.expectation.kind {
	case expectOutput:
		verifyCompiledOutputSample(t, sample, mode, execErr, runOut.String(), runErr.String())
	case expectTrap:
		verifyCompiledTrapSample(t, sample, mode, execErr, runOut.String(), runErr.String())
	case expectCompileError:
		t.Fatalf("unreachable compile error branch for %s", sample.fullPath)
	}
}

func verifyCompiledOutputSample(
	t *testing.T,
	sample e2eSample,
	mode string,
	execErr error,
	stdoutText string,
	stderrText string,
) {
	t.Helper()

	if execErr != nil {
		t.Fatalf("running compiled (%s) %s failed: %v\nstdout: %q\nstderr: %q",
			mode, sample.fullPath, execErr, stdoutText, stderrText)
	}

	if stderrText != "" {
		t.Fatalf("unexpected runtime stderr (%s) for %s: %q", mode, sample.fullPath, stderrText)
	}

	if stdoutText != sample.expectation.expectedOutput {
		t.Fatalf("output mismatch (%s) for %s:\ngot:\n%q\nwant:\n%q",
			mode, sample.fullPath, stdoutText, sample.expectation.expectedOutput)
	}
}

func verifyCompiledTrapSample(
	t *testing.T,
	sample e2eSample,
	mode string,
	execErr error,
	stdoutText string,
	stderrText string,
) {
	t.Helper()

	var exitErr *exec.ExitError
	if !errors.As(execErr, &exitErr) || exitErr.ExitCode() == 0 {
		t.Fatalf("expected non-zero trap exit (%s) for %s, got err=%v\nstdout: %q\nstderr: %q",
			mode, sample.fullPath, execErr, stdoutText, stderrText)
	}

	if sample.expectation.hasOutput && stdoutText != sample.expectation.expectedOutput {
		t.Fatalf("stdout before trap mismatch (%s) for %s:\ngot:\n%q\nwant:\n%q",
			mode, sample.fullPath, stdoutText, sample.expectation.expectedOutput)
	}

	verifyStderrPatterns(t, sample.fullPath, stderrText, sample.expectation.patterns)
}

func runCompiledBinary(tb testing.TB, binPath string, stdout, stderr *bytes.Buffer) error {
	tb.Helper()

	const (
		maxRetries        = 5
		binaryExecTimeout = 15 * time.Second
	)

	for attempt := range maxRetries {
		stdout.Reset()
		stderr.Reset()

		ctx, cancel := context.WithTimeout(tb.Context(), binaryExecTimeout)
		// #nosec G204 -- binPath is a freshly compiled executable inside t.TempDir().
		cmd := exec.CommandContext(ctx, binPath)
		cmd.Stdout = stdout
		cmd.Stderr = stderr

		err := cmd.Run()
		ctxErr := ctx.Err()

		cancel()

		if err == nil {
			return nil
		}

		if errors.Is(ctxErr, context.DeadlineExceeded) {
			return fmt.Errorf("execute %q timed out after %s: %w", binPath, binaryExecTimeout, ctxErr)
		}

		if !errors.Is(err, syscall.ETXTBSY) || attempt == maxRetries-1 {
			return fmt.Errorf("execute %q: %w", binPath, err)
		}

		time.Sleep(time.Millisecond)
	}

	return nil
}

func verifyCompileErrorSample(t *testing.T, sample e2eSample, runErr error, stdoutText, stderrText string) {
	t.Helper()

	if !errors.Is(runErr, driver.ErrDiagnostics) {
		t.Fatalf(
			"expected compile error (ErrDiagnostics) for %s, got err=%v\nstdout:\n%s\nstderr:\n%s",
			sample.fullPath,
			runErr,
			stdoutText,
			stderrText,
		)
	}

	if stdoutText != "" {
		t.Fatalf("expected empty stdout on compile error for %s, got %q", sample.fullPath, stdoutText)
	}

	verifyStderrPatterns(t, sample.fullPath, stderrText, sample.expectation.patterns)
}

func verifyStderrPatterns(t *testing.T, path, stderrText string, patterns []string) {
	t.Helper()

	if stderrText == "" {
		t.Fatalf("expected non-empty stderr for %s", path)
	}

	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}

		if !strings.Contains(stderrText, pattern) {
			t.Fatalf("stderr for %s missing expected pattern %q:\n%s", path, pattern, stderrText)
		}
	}
}

func discoverE2ESamples(t *testing.T) []e2eSample {
	t.Helper()

	root, err := os.OpenRoot(e2eRootDir)
	if err != nil {
		t.Fatalf("open %s root: %v", e2eRootDir, err)
	}

	defer func() {
		closeErr := root.Close()
		if closeErr != nil {
			t.Errorf("close %s root: %v", e2eRootDir, closeErr)
		}
	}()

	var samples []e2eSample

	walkErr := filepath.WalkDir(e2eRootDir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() || !strings.HasSuffix(entry.Name(), tmznrExtension) {
			return nil
		}

		relPath, relErr := filepath.Rel(e2eRootDir, path)
		if relErr != nil {
			return fmt.Errorf("relative path for %q: %w", path, relErr)
		}

		data, readErr := root.ReadFile(relPath)
		if readErr != nil {
			return fmt.Errorf("read %q: %w", relPath, readErr)
		}

		expectation, hasExpectation := extractSampleExpectation(string(data))
		if !hasExpectation {
			return nil
		}

		samples = append(samples, e2eSample{
			relSlash:    filepath.ToSlash(relPath),
			fullPath:    path,
			expectation: expectation,
		})

		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk %s: %v", e2eRootDir, walkErr)
	}

	return samples
}

func extractSampleExpectation(src string) (e2eExpectation, bool) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")

	outLines, hasOutput := extractCommentBlock(lines, outputHeader)
	compileErrLines, hasCompileErr := extractCommentBlock(lines, compileErrorHeader)
	trapLines, hasTrap := extractCommentBlock(lines, trapHeader)

	formattedOut := formatExpectedOutput(outLines)

	if hasCompileErr {
		return e2eExpectation{
			kind:           expectCompileError,
			expectedOutput: "",
			hasOutput:      false,
			patterns:       compileErrLines,
		}, true
	}

	if hasTrap {
		return e2eExpectation{
			kind:           expectTrap,
			expectedOutput: formattedOut,
			hasOutput:      hasOutput,
			patterns:       trapLines,
		}, true
	}

	if hasOutput {
		return e2eExpectation{
			kind:           expectOutput,
			expectedOutput: formattedOut,
			hasOutput:      true,
			patterns:       nil,
		}, true
	}

	return e2eExpectation{
		kind:           0,
		expectedOutput: "",
		hasOutput:      false,
		patterns:       nil,
	}, false
}

func extractExpectedOutput(src string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")

	outLines, ok := extractCommentBlock(lines, outputHeader)
	if !ok {
		return "", false
	}

	return formatExpectedOutput(outLines), true
}

func formatExpectedOutput(lines []string) string {
	if len(lines) == 0 {
		return ""
	}

	return strings.Join(lines, "\n") + "\n"
}

func extractCommentBlock(lines []string, header string) ([]string, bool) {
	headerIdx := -1

	for idx, line := range lines {
		if strings.TrimSpace(line) == header {
			headerIdx = idx

			break
		}
	}

	if headerIdx < 0 {
		return nil, false
	}

	var blockLines []string

	for idx := headerIdx + 1; idx < len(lines); idx++ {
		trimmed := strings.TrimSpace(lines[idx])
		if !strings.HasPrefix(trimmed, commentPrefix) {
			break
		}

		rest := strings.TrimPrefix(trimmed, commentPrefix)
		rest = strings.TrimPrefix(rest, " ")
		blockLines = append(blockLines, rest)
	}

	return blockLines, true
}

func TestExtractExpectedOutput(t *testing.T) {
	t.Parallel()

	src := "function main() {}\n\n// Output:\n// line 1\n//\n// line 3\n"

	got, ok := extractExpectedOutput(src)
	if !ok {
		t.Fatal("expected Output block to be detected")
	}

	want := "line 1\n\nline 3\n"
	if got != want {
		t.Fatalf("extractExpectedOutput = %q, want %q", got, want)
	}

	if _, found := extractExpectedOutput("function helper() {}\n"); found {
		t.Fatal("unexpected Output block detection")
	}
}

func TestExtractCompileErrorAndTrapExpectations(t *testing.T) {
	t.Parallel()

	compileErrSrc := "function main() {}\n\n// CompileError:\n// E0312\n// immutable\n"

	compileExp, hasCompileExp := extractSampleExpectation(compileErrSrc)
	if !hasCompileExp || compileExp.kind != expectCompileError || len(compileExp.patterns) != 2 {
		t.Fatalf("unexpected compile error expectation: %+v (ok=%v)", compileExp, hasCompileExp)
	}

	trapSrc := "function main() {}\n\n// Output:\n// before\n\n// Trap:\n// R0001\n// division by zero\n"

	trapExp, hasTrapExp := extractSampleExpectation(trapSrc)
	if !hasTrapExp || trapExp.kind != expectTrap || !trapExp.hasOutput || trapExp.expectedOutput != "before\n" {
		t.Fatalf("unexpected trap expectation: %+v (ok=%v)", trapExp, hasTrapExp)
	}

	if len(trapExp.patterns) != 2 || trapExp.patterns[0] != "R0001" {
		t.Fatalf("unexpected trap patterns: %+v", trapExp.patterns)
	}
}
