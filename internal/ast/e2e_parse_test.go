package ast_test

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
	"github.com/temzunari/temzunari/internal/source"
)

type e2eSourceFile struct {
	name    string
	content string
}

func TestE2EFilesParseAndLowerCleanly(t *testing.T) {
	t.Parallel()

	e2eRoot := filepath.Join("..", "..", "e2e")

	files, err := collectE2EFiles(e2eRoot)
	if err != nil {
		t.Fatalf("collect e2e files: %v", err)
	}

	if len(files) == 0 {
		t.Fatal("expected to test at least one .tmznr file")
	}

	for _, file := range files {
		t.Run(file.name, func(t *testing.T) {
			t.Parallel()

			assertE2EFileParsesAndLowers(t, file.name, file.content)
		})
	}
}

func collectE2EFiles(e2eRoot string) ([]e2eSourceFile, error) {
	root, err := os.OpenRoot(e2eRoot)
	if err != nil {
		return nil, fmt.Errorf("open e2e root: %w", err)
	}

	var files []e2eSourceFile

	walkErr := filepath.WalkDir(e2eRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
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

		files = append(files, e2eSourceFile{
			name:    relSlash,
			content: string(data),
		})

		return nil
	})

	closeErr := root.Close()

	if walkErr != nil {
		return nil, fmt.Errorf("walk e2e: %w", walkErr)
	}

	if closeErr != nil {
		return nil, fmt.Errorf("close e2e root: %w", closeErr)
	}

	return files, nil
}

func assertE2EFileParsesAndLowers(t *testing.T, relSlash string, content string) {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(relSlash, content)
	bag := diag.NewBag()

	tree, parseErr := parser.Parse(srcFile, bag)
	if parseErr != nil {
		t.Fatalf("parse error: %v", parseErr)
	}

	reconstructed, textErr := tree.Text()
	if textErr != nil {
		t.Fatalf("tree text error: %v", textErr)
	}

	if reconstructed != content {
		t.Fatalf("CST lossless roundtrip failed for %s", relSlash)
	}

	astFile, lowerErr := ast.Lower(tree, bag)
	if lowerErr != nil {
		t.Fatalf("lower error: %v", lowerErr)
	}

	if astFile == nil {
		t.Fatalf("nil AST file for %s", relSlash)
	}

	if bag.HasErrors() {
		var builder strings.Builder

		renderer := diag.NewRenderer()
		_ = renderer.RenderAll(&builder, fileSet, bag.Diagnostics())
		t.Fatalf("unexpected parse/lower diagnostics for %s:\n%s", relSlash, builder.String())
	}
}
