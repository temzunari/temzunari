package testrunner

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/sema"
)

// DocTestMode classifies the execution rule of a fenced code block inside `///` or `//!` comments.
type DocTestMode uint8

const (
	// DocTestRun compiles and executes the example (default for ```tmznr).
	DocTestRun DocTestMode = iota
	// DocTestNoRun compiles without executing (```tmznr,no_run).
	DocTestNoRun
	// DocTestCompileFail asserts that compilation fails (```tmznr,compile_fail).
	DocTestCompileFail
	// DocTestIgnore skips execution and marks the doctest skipped (```tmznr,ignore).
	DocTestIgnore
)

// DocTestCase represents a single fenced Temzunari snippet extracted from doc comments.
type DocTestCase struct {
	FilePath string
	Line     int
	Name     string
	Mode     DocTestMode
	Code     string
}

// ExtractDocTests scans `///` and `//!` doc comments in content for fenced ```tmznr code blocks.
func ExtractDocTests(filePath, content string) []DocTestCase {
	lines := strings.Split(content, "\n")

	var (
		cases     []DocTestCase
		inBlock   bool
		blockMode DocTestMode
		blockLine int
		codeLines []string
	)

	for idx, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		docBody, isDoc := stripDocCommentPrefix(trimmed)

		if !isDoc {
			inBlock = false
			codeLines = nil

			continue
		}

		bodyTrimmed := strings.TrimSpace(docBody)
		if !inBlock {
			if mode, matched := parseDocTestFenceHeader(bodyTrimmed); matched {
				inBlock = true
				blockMode = mode
				blockLine = idx + 1
				codeLines = nil
			}

			continue
		}

		if strings.HasPrefix(bodyTrimmed, "```") {
			base := filepath.Base(filePath)
			cases = append(cases, DocTestCase{
				FilePath: filePath,
				Line:     blockLine,
				Name:     fmt.Sprintf("doctest::%s:%d", base, blockLine),
				Mode:     blockMode,
				Code:     strings.Join(codeLines, "\n") + "\n",
			})
			inBlock = false
			codeLines = nil

			continue
		}

		codeLines = append(codeLines, docBody)
	}

	return cases
}

func stripDocCommentPrefix(trimmed string) (string, bool) {
	if strings.HasPrefix(trimmed, "///") && !strings.HasPrefix(trimmed, "////") {
		body := strings.TrimPrefix(trimmed, "///")
		if strings.HasPrefix(body, " ") {
			return body[1:], true
		}

		return body, true
	}

	if body, ok := strings.CutPrefix(trimmed, "//!"); ok {
		return strings.TrimPrefix(body, " "), true
	}

	return "", false
}

func parseDocTestFenceHeader(line string) (DocTestMode, bool) {
	if !strings.HasPrefix(line, "```") {
		return DocTestRun, false
	}

	info := strings.TrimSpace(strings.TrimPrefix(line, "```"))
	if info == "" {
		return DocTestRun, false
	}

	parts := strings.Split(info, ",")
	lang := strings.TrimSpace(parts[0])

	if lang != "tmznr" && lang != "temzunari" {
		return DocTestRun, false
	}

	mode := DocTestRun

	for _, attr := range parts[1:] {
		switch strings.TrimSpace(attr) {
		case "no_run":
			mode = DocTestNoRun
		case "compile_fail":
			mode = DocTestCompileFail
		case "ignore":
			mode = DocTestIgnore
		}
	}

	return mode, true
}

func runDocTestCase(
	compiler *driver.Compiler,
	workDir string,
	docCase DocTestCase,
	loader sema.ModuleSourceFunc,
	timeout time.Duration,
) TestResult {
	start := time.Now()

	if docCase.Mode == DocTestIgnore {
		return TestResult{Name: docCase.Name, Status: StatusSkipped, DurationMs: 0, Message: "ignored"}
	}

	outBin := filepath.Join(workDir, fmt.Sprintf("doctest_%d", docCase.Line))

	var stderr bytes.Buffer

	opts := driver.DefaultCompileOptions(nil, &stderr)
	opts.OutputPath = outBin
	opts.Mode = mir.ModeDebug
	opts.AllowUnused = true
	opts.CheckOnly = docCase.Mode == DocTestNoRun || docCase.Mode == DocTestCompileFail

	resolvedLoader := loader
	if resolvedLoader == nil {
		resolvedLoader = sema.NewFSLoader(filepath.Dir(docCase.FilePath))
	}

	compErr := compiler.CompileSource(docCase.FilePath, wrapDocTestCode(docCase.Code), resolvedLoader, opts)
	elapsed := time.Since(start).Milliseconds()

	if res, done := evalDocTestCompile(docCase, compErr, stderr.String(), elapsed); done {
		return res
	}

	return execDocTestBinary(docCase.Name, outBin, timeout, start)
}

func evalDocTestCompile(docCase DocTestCase, compErr error, stderrText string, elapsed int64) (TestResult, bool) {
	if docCase.Mode == DocTestCompileFail {
		if compErr == nil {
			return TestResult{
				Name:       docCase.Name,
				Status:     StatusFailed,
				DurationMs: elapsed,
				Message:    "doctest marked compile_fail unexpectedly succeeded",
			}, true
		}

		return TestResult{Name: docCase.Name, Status: StatusPassed, DurationMs: elapsed, Message: ""}, true
	}

	if compErr != nil {
		return TestResult{
			Name:       docCase.Name,
			Status:     StatusFailed,
			DurationMs: elapsed,
			Message:    fmt.Sprintf("compile failed: %v\n%s", compErr, stderrText),
		}, true
	}

	if docCase.Mode == DocTestNoRun {
		return TestResult{Name: docCase.Name, Status: StatusPassed, DurationMs: elapsed, Message: ""}, true
	}

	return TestResult{Name: "", Status: StatusPassed, DurationMs: 0, Message: ""}, false
}

func execDocTestBinary(name, outBin string, timeout time.Duration, start time.Time) TestResult {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	stdoutBytes, stderrBytes, runErr := runHarnessBinary(ctx, outBin, nil)
	elapsed := time.Since(start).Milliseconds()

	if runErr != nil {
		return TestResult{
			Name:       name,
			Status:     StatusFailed,
			DurationMs: elapsed,
			Message:    fmt.Sprintf("doctest execution failed: %v\n%s%s", runErr, string(stdoutBytes), string(stderrBytes)),
		}
	}

	return TestResult{Name: name, Status: StatusPassed, DurationMs: elapsed, Message: ""}
}

func wrapDocTestCode(code string) string {
	shebang, bodySrc := SplitShebang(code)
	if strings.Contains(bodySrc, "function main(") {
		return shebang + bodySrc
	}

	var (
		imports []string
		body    []string
	)

	for line := range strings.SplitSeq(bodySrc, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "import ") {
			imports = append(imports, line)
		} else {
			body = append(body, line)
		}
	}

	var builder strings.Builder

	builder.WriteString(shebang)

	for _, imp := range imports {
		builder.WriteString(imp)
		builder.WriteByte('\n')
	}

	builder.WriteString("function main() {\n")
	builder.WriteString(strings.Join(body, "\n"))
	builder.WriteString("\n}\n")

	return builder.String()
}
