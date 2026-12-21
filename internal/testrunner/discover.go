// Package testrunner implements Temzunari's unified `@test`, `@expect_trap`, `@bench`,
// `@fuzz`, and DocTest runner using a cargo-nextest style Process-Per-Test isolation model.
package testrunner

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

// ItemKind distinguishes `@test`, `@bench`, and `@fuzz` functions.
type ItemKind uint8

const (
	// KindTest represents a `@test` or `@expect_trap` test function.
	KindTest ItemKind = iota + 1
	// KindBench represents a `@bench` benchmark function.
	KindBench
	// KindFuzz represents a `@fuzz` fuzz target function.
	KindFuzz
)

// DiscoveredItem describes a single attributed test, benchmark, or fuzz function in a `.tmznr` file.
type DiscoveredItem struct {
	FilePath      string
	Name          string
	DisplayName   string
	Kind          ItemKind
	ExpectTrap    bool
	ExpectTrapMsg string
	ParamName     string
	ParamCount    int
	TakesCtxPtr   bool
	TakesCtxVal   bool
}

// ErrDiscoverySyntax indicates a source file failed parsing during test discovery.
var ErrDiscoverySyntax = errors.New("syntax errors while discovering tests")

// ErrInvalidTestSignature indicates a `@test` or `@expect_trap` function has an unsupported parameter signature.
var ErrInvalidTestSignature = errors.New("invalid test function signature")

// DiscoverFiles finds all `.tmznr` source files (including `*_test.tmznr`) under targetPath.
func DiscoverFiles(targetPath string) ([]string, error) {
	info, err := os.Stat(targetPath)
	if err != nil {
		return nil, fmt.Errorf("stat %q: %w", targetPath, err)
	}

	if !info.IsDir() {
		return []string{targetPath}, nil
	}

	var files []string

	err = filepath.WalkDir(targetPath, func(path string, entry fs.DirEntry, walkErr error) error {
		return visitDiscoverEntry(path, entry, walkErr, &files)
	})
	if err != nil {
		return nil, fmt.Errorf("discover .tmznr files in %q: %w", targetPath, err)
	}

	slices.Sort(files)

	return files, nil
}

func visitDiscoverEntry(path string, entry fs.DirEntry, walkErr error, files *[]string) error {
	if walkErr != nil {
		return walkErr
	}

	if entry.IsDir() {
		if isSkippedDiscoverDir(entry.Name()) {
			return filepath.SkipDir
		}

		return nil
	}

	if strings.HasSuffix(entry.Name(), ".tmznr") && entry.Name() != "build.tmznr" {
		*files = append(*files, path)
	}

	return nil
}

func isSkippedDiscoverDir(base string) bool {
	return base == ".git" || base == "vendor" || base == "target" || base == "testdata"
}

// DiscoverItems parses a `.tmznr` file and returns all `@test`, `@expect_trap`, `@bench`, and `@fuzz` functions.
func DiscoverItems(filePath, content string) ([]DiscoveredItem, error) {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(filePath, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", filePath, err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		return nil, fmt.Errorf("lower %q: %w", filePath, err)
	}

	if bag.HasErrors() {
		return nil, fmt.Errorf("%w: %q", ErrDiscoverySyntax, filePath)
	}

	baseMod := strings.TrimSuffix(filepath.Base(filePath), ".tmznr")

	var items []DiscoveredItem

	for _, decl := range astFile.Decls {
		fnDecl, ok := decl.(*ast.FunctionDecl)
		if !ok || !fnDecl.Name.IsValid() {
			continue
		}

		if item, matched := classifyAttributedFunc(filePath, baseMod, fnDecl); matched {
			items = append(items, item)
		}
	}

	return items, nil
}

type parsedFuncAttrs struct {
	isTest     bool
	expectTrap bool
	trapMsg    string
	isBench    bool
	isFuzz     bool
}

func parseFuncAttrs(attrs []*ast.Attribute) parsedFuncAttrs {
	var parsed parsedFuncAttrs

	for _, attr := range attrs {
		if attr == nil {
			continue
		}

		switch attr.Name.Name {
		case "test":
			parsed.isTest = true
		case "expect_trap":
			parsed.isTest = true
			parsed.expectTrap = true

			if strLit, ok := attr.Arg.(*ast.StringLit); ok {
				parsed.trapMsg = string(strLit.Value)
			}
		case "bench":
			parsed.isBench = true
		case "fuzz":
			parsed.isFuzz = true
		}
	}

	return parsed
}

func classifyAttributedFunc(filePath, baseMod string, fnDecl *ast.FunctionDecl) (DiscoveredItem, bool) {
	parsed := parseFuncAttrs(fnDecl.Attributes)

	kind, matched := resolveDiscoveredKind(parsed)
	if !matched {
		return emptyDiscoveredItem(), false
	}

	item := DiscoveredItem{
		FilePath:      filePath,
		Name:          fnDecl.Name.Name,
		DisplayName:   baseMod + "::" + fnDecl.Name.Name,
		Kind:          kind,
		ExpectTrap:    parsed.expectTrap,
		ExpectTrapMsg: parsed.trapMsg,
		ParamName:     "",
		ParamCount:    len(fnDecl.Params),
		TakesCtxPtr:   false,
		TakesCtxVal:   false,
	}

	if len(fnDecl.Params) == 1 {
		param := fnDecl.Params[0]
		item.ParamName = param.Name.Name

		if _, isPtr := param.Type.(*ast.PointerType); isPtr {
			item.TakesCtxPtr = true
		} else {
			item.TakesCtxVal = true
		}
	}

	return item, true
}

func resolveDiscoveredKind(parsed parsedFuncAttrs) (ItemKind, bool) {
	switch {
	case parsed.isFuzz:
		return KindFuzz, true
	case parsed.isBench:
		return KindBench, true
	case parsed.isTest:
		return KindTest, true
	default:
		return KindTest, false
	}
}

func emptyDiscoveredItem() DiscoveredItem {
	return DiscoveredItem{
		FilePath:      "",
		Name:          "",
		DisplayName:   "",
		Kind:          KindTest,
		ExpectTrap:    false,
		ExpectTrapMsg: "",
		ParamName:     "",
		ParamCount:    0,
		TakesCtxPtr:   false,
		TakesCtxVal:   false,
	}
}

// ValidateTestItem validates a discovered `@test` / `@expect_trap` function's signature.
// By-value `TestContext` parameters are always rejected because copying `TestContext` breaks
// `DebugAllocator` leak detection. When strictTestContext is true (ADR-11), parameterless
// `@test` functions are also rejected.
func ValidateTestItem(item DiscoveredItem, strictTestContext bool) error {
	if item.Kind != KindTest {
		return nil
	}

	if item.ParamCount > 1 {
		return fmt.Errorf(
			"%w: %s (%s): `@test` accepts at most 1 parameter (`tc: *testing.TestContext`), got %d",
			ErrInvalidTestSignature, item.DisplayName, item.FilePath, item.ParamCount,
		)
	}

	if item.TakesCtxVal {
		paramName := item.ParamName
		if paramName == "" {
			paramName = "tc"
		}

		return fmt.Errorf(
			"%w: %s (%s): TestContext must be passed by pointer (`%s: *testing.TestContext`), "+
				"not by value; by-value copies break DebugAllocator leak detection",
			ErrInvalidTestSignature, item.DisplayName, item.FilePath, paramName,
		)
	}

	if strictTestContext && !item.TakesCtxPtr {
		return fmt.Errorf(
			"%w: %s (%s): strict ADR-11 mode requires `@test` functions to take `*testing.TestContext` "+
				"(e.g. `function %s(tc: *testing.TestContext)`)",
			ErrInvalidTestSignature, item.DisplayName, item.FilePath, item.Name,
		)
	}

	return nil
}

// SplitShebang separates a leading `#!...` interpreter directive line on line 1 from the
// remaining source body so synthesized harnesses can prepend `import` statements safely.
func SplitShebang(src string) (string, string) {
	if !strings.HasPrefix(src, "#!") {
		return "", src
	}

	if nlIdx := strings.IndexByte(src, '\n'); nlIdx >= 0 {
		return src[:nlIdx+1], src[nlIdx+1:]
	}

	return src + "\n", ""
}

// StripMainFunction removes any top-level `function main(...) { ... }` declaration from content
// so inline tests in executable source files can be linked with a synthesized test harness `main()`.
func StripMainFunction(filePath, content string) string {
	astFile := parseASTForStrip(filePath, content)
	if astFile == nil {
		return content
	}

	for _, decl := range astFile.Decls {
		fnDecl, ok := decl.(*ast.FunctionDecl)
		if !ok || fnDecl.Name.Name != "main" {
			continue
		}

		span := fnDecl.Span()
		if span.Start >= 0 && span.End <= len(content) && span.Start < span.End {
			return content[:span.Start] + content[span.End:]
		}
	}

	return content
}

func parseASTForStrip(filePath, content string) *ast.File {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(filePath, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil || bag.HasErrors() {
		return nil
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil || bag.HasErrors() {
		return nil
	}

	return astFile
}
