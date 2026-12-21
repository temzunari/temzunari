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
	"github.com/temzunari/temzunari/internal/target"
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
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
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

	expectedLinks := []string{
		"tmznr__main__main",
		"tmznr__std_io__stdout",
		"tmznr__std_fmt__write__T_cslice_uint8",
		"tmznr__std_fmt__validate_single_format",
		"tmznr__std_io__write_all",
		"tmznr__std_fmt__impl__Display__for__cslice_uint8__format",
		"tmznr__std_io__write_all_checked",
		"tmznr__std_io__impl__RawWriter__for__std_io_FdWriter__write_once",
		"tmznr__std_io__error_from_errno",
	}

	if len(unit.Instances) != len(expectedLinks) {
		names := make([]string, 0, len(unit.Instances))
		for _, inst := range unit.Instances {
			names = append(names, inst.DisplayName+" ("+inst.LinkName+")")
		}

		t.Fatalf("got %d instances (%s), want %d", len(unit.Instances), strings.Join(names, ", "), len(expectedLinks))
	}

	seenLink := make(map[string]bool, len(unit.Instances))
	for _, inst := range unit.Instances {
		if seenLink[inst.LinkName] {
			t.Fatalf("duplicate link name %q", inst.LinkName)
		}

		seenLink[inst.LinkName] = true
	}

	for _, want := range expectedLinks {
		if !seenLink[want] {
			t.Errorf("missing expected reachable instance %q", want)
		}
	}

	if unit.EntryInstance() == nil || unit.EntryInstance().LinkName != "tmznr__main__main" {
		t.Fatalf("unexpected entry instance: %+v", unit.EntryInstance())
	}
}
