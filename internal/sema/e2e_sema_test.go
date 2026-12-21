package sema_test

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func TestE2EFilesSema(t *testing.T) {
	t.Parallel()

	e2eRoot := filepath.Join("..", "..", "e2e")

	root, err := os.OpenRoot(e2eRoot)
	if err != nil {
		t.Fatalf("open e2e root: %v", err)
	}

	defer func() {
		closeErr := root.Close()
		if closeErr != nil {
			t.Errorf("close e2e root: %v", closeErr)
		}
	}()

	walkErr := filepath.WalkDir(e2eRoot, func(path string, entry fs.DirEntry, walkStepErr error) error {
		return walkE2EEntry(t, e2eRoot, root, path, entry, walkStepErr)
	})
	if walkErr != nil {
		t.Fatalf("walk e2e: %v", walkErr)
	}
}

func walkE2EEntry(
	t *testing.T,
	e2eRoot string,
	root *os.Root,
	path string,
	entry fs.DirEntry,
	walkStepErr error,
) error {
	t.Helper()

	if walkStepErr != nil {
		return walkStepErr
	}

	if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".tmznr") {
		return nil
	}

	rel, relErr := filepath.Rel(e2eRoot, path)
	if relErr != nil {
		return fmt.Errorf("relative path for %s: %w", path, relErr)
	}

	relSlash := filepath.ToSlash(rel)

	data, readErr := root.ReadFile(rel)
	if readErr != nil {
		return fmt.Errorf("read %s: %w", rel, readErr)
	}

	src := string(data)
	hasOutput := strings.Contains(src, "// Output:")
	hasCompileErr := strings.Contains(src, "// CompileError:")
	hasTrap := strings.Contains(src, "// Trap:")

	if !hasOutput && !hasCompileErr && !hasTrap {
		return nil
	}

	t.Run(relSlash, func(t *testing.T) {
		t.Parallel()
		runE2EFile(t, relSlash, path, src, hasCompileErr)
	})

	return nil
}

func runE2EFile(t *testing.T, relSlash, path, src string, hasCompileErr bool) {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(relSlash, src)
	bag := diag.NewBag()

	tree, parseErr := parser.Parse(srcFile, bag)
	if parseErr != nil {
		t.Fatalf("parse error: %v", parseErr)
	}

	astFile, lowerErr := ast.Lower(tree, bag)
	if lowerErr != nil {
		t.Fatalf("lower error: %v", lowerErr)
	}

	_, semaErr := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          sema.NewFSLoader(filepath.Dir(path)),
		EntryModulePath: mainModulePath,
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
	if semaErr != nil {
		t.Fatalf("sema error: %v", semaErr)
	}

	renderer := diag.NewRendererWithOptions(diag.RenderOptions{Color: false, TabWidth: 0})
	rendered := renderer.FormatAll(fileSet, bag.Diagnostics())

	if hasCompileErr {
		assertE2ECompileErr(t, relSlash, src, bag, rendered)

		return
	}

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics for %s:\n%s", relSlash, rendered)
	}
}

func assertE2ECompileErr(t *testing.T, relSlash, src string, bag *diag.Bag, rendered string) {
	t.Helper()

	patterns := extractCompileErrPatterns(src)
	if !bag.HasErrors() {
		// Escape analysis is unified in MIR (`mir.Verify` -> E0325) rather than Sema AST.
		for _, pat := range patterns {
			if pat == "escape" || pat == "E0325" {
				return
			}
		}

		t.Fatalf("expected compile error for %s, got clean analysis", relSlash)
	}

	for _, pat := range patterns {
		if pat != "" && !strings.Contains(rendered, pat) {
			t.Fatalf("compile error for %s missing %q:\n%s", relSlash, pat, rendered)
		}
	}
}

func extractCompileErrPatterns(src string) []string {
	lines := strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n")
	idx := -1

	for i, line := range lines {
		if strings.TrimSpace(line) == "// CompileError:" {
			idx = i

			break
		}
	}

	if idx < 0 {
		return nil
	}

	var patterns []string

	for i := idx + 1; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "//") {
			break
		}

		rest := strings.TrimPrefix(trimmed, "//")
		rest = strings.TrimPrefix(rest, " ")
		patterns = append(patterns, rest)
	}

	return patterns
}
