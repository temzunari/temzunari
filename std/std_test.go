package std_test

import (
	"slices"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/std"
)

func TestReadModuleKnownModules(t *testing.T) {
	t.Parallel()

	cases := []struct {
		modulePath  string
		wantVirtual string
	}{
		{modulePath: "std.io", wantVirtual: "std/io.tmznr"},
		{modulePath: "std.fmt", wantVirtual: "std/fmt.tmznr"},
	}

	for _, testCase := range cases {
		t.Run(testCase.modulePath, func(t *testing.T) {
			t.Parallel()

			virtualPath, content, found, err := std.ReadModule(testCase.modulePath)
			if err != nil {
				t.Fatalf("ReadModule(%q) error: %v", testCase.modulePath, err)
			}

			if !found {
				t.Fatalf("ReadModule(%q) found = false, want true", testCase.modulePath)
			}

			if virtualPath != testCase.wantVirtual {
				t.Fatalf("ReadModule(%q) virtualPath = %q, want %q", testCase.modulePath, virtualPath, testCase.wantVirtual)
			}

			if content == "" {
				t.Fatalf("ReadModule(%q) returned empty content", testCase.modulePath)
			}
		})
	}
}

func TestReadModuleRejectsInvalidOrMissingPaths(t *testing.T) {
	t.Parallel()

	cases := []string{
		"",
		"io",
		"std",
		"std.",
		"std..io",
		"std.missing",
		"std.../etc.passwd",
		"std.1bad",
	}

	for _, modulePath := range cases {
		t.Run(modulePath, func(t *testing.T) {
			t.Parallel()

			_, _, found, err := std.ReadModule(modulePath)
			if err != nil {
				t.Fatalf("ReadModule(%q) unexpected error: %v", modulePath, err)
			}

			if found {
				t.Fatalf("ReadModule(%q) found = true, want false", modulePath)
			}
		})
	}
}

func TestEmbeddedModulesParseAndLowerCleanly(t *testing.T) {
	t.Parallel()

	paths, err := std.ModulePaths()
	if err != nil {
		t.Fatalf("ModulePaths() error: %v", err)
	}

	if !slices.Contains(paths, "std.io") || !slices.Contains(paths, "std.fmt") {
		t.Fatalf("ModulePaths() = %v, expected std.io and std.fmt", paths)
	}

	for _, modulePath := range paths {
		t.Run(modulePath, func(t *testing.T) {
			t.Parallel()

			assertEmbeddedModuleClean(t, modulePath)
		})
	}
}

func assertEmbeddedModuleClean(t *testing.T, modulePath string) {
	t.Helper()

	virtualPath, content, found, readErr := std.ReadModule(modulePath)
	if readErr != nil || !found {
		t.Fatalf("ReadModule(%q) failed: found=%v err=%v", modulePath, found, readErr)
	}

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(virtualPath, content)
	bag := diag.NewBag()

	tree, parseErr := parser.Parse(srcFile, bag)
	if parseErr != nil {
		t.Fatalf("parser.Parse(%q) error: %v", virtualPath, parseErr)
	}

	astFile, lowerErr := ast.Lower(tree, bag)
	if lowerErr != nil {
		t.Fatalf("ast.Lower(%q) error: %v", virtualPath, lowerErr)
	}

	if bag.HasErrors() {
		renderer := diag.NewRendererWithOptions(diag.RenderOptions{Color: false, TabWidth: 0})
		t.Fatalf("diagnostics in %q:\n%s", virtualPath, renderer.FormatAll(fileSet, bag.Diagnostics()))
	}

	if len(astFile.Decls) == 0 {
		t.Fatalf("expected declarations in %q", virtualPath)
	}
}
