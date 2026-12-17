package mono_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

func analyzeHelloProgram(t *testing.T) *sema.Program {
	t.Helper()

	helloDir := filepath.Join("..", "..", "e2e", "hello")

	root, err := os.OpenRoot(helloDir)
	if err != nil {
		t.Fatalf("open hello dir: %v", err)
	}

	defer func() {
		closeErr := root.Close()
		if closeErr != nil {
			t.Errorf("close hello dir: %v", closeErr)
		}
	}()

	content, err := root.ReadFile("hello.tmznr")
	if err != nil {
		t.Fatalf("read hello.tmznr: %v", err)
	}

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(filepath.Join(helloDir, "hello.tmznr"), string(content))
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	semaProg, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          sema.NewFSLoader(helloDir),
		EntryModulePath: "main",
		RequireMain:     true,
	})
	if err != nil {
		t.Fatalf("analyze failed: %v", err)
	}

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %v", bag.Diagnostics())
	}

	return semaProg
}

func TestCollectHelloWorldReachableInstances(t *testing.T) {
	t.Parallel()

	semaProg := analyzeHelloProgram(t)

	unit, err := mono.Collect(semaProg)
	if err != nil {
		t.Fatalf("mono.Collect failed: %v", err)
	}

	const expectedInstances = 6
	if len(unit.Instances) != expectedInstances {
		names := make([]string, 0, len(unit.Instances))
		for _, inst := range unit.Instances {
			names = append(names, inst.DisplayName+" ("+inst.LinkName+")")
		}

		t.Fatalf("got %d instances (%s), want %d", len(unit.Instances), strings.Join(names, ", "), expectedInstances)
	}

	seenLink := make(map[string]bool, len(unit.Instances))
	for _, inst := range unit.Instances {
		if seenLink[inst.LinkName] {
			t.Fatalf("duplicate link name %q", inst.LinkName)
		}

		seenLink[inst.LinkName] = true
	}

	if unit.EntryInstance() == nil || unit.EntryInstance().LinkName != "tmznr__main__main" {
		t.Fatalf("unexpected entry instance: %+v", unit.EntryInstance())
	}
}
