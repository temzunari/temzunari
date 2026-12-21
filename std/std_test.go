package std_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
	"github.com/temzunari/temzunari/std"
)

type stdLayer int

const (
	layerCore stdLayer = iota + 1
	layerAlloc
	layerOS
)

func stdModuleLayers() map[string]stdLayer {
	return map[string]stdLayer{
		"std.atomic":      layerCore,
		"std.bits":        layerCore,
		"std.encoding":    layerCore,
		"std.hash":        layerCore,
		"std.iter":        layerCore,
		"std.macro":       layerCore,
		"std.math":        layerCore,
		"std.mmio":        layerCore,
		"std.option":      layerCore,
		"std.parse":       layerCore,
		"std.rand":        layerCore,
		"std.range":       layerCore,
		"std.result":      layerCore,
		"std.slices":      layerCore,
		"std.toml":        layerCore,
		"std.utf8":        layerCore,
		"std.collections": layerAlloc,
		"std.mem":         layerAlloc,
		"std.path":        layerAlloc,
		"std.cli":         layerOS,
		"std.fmt":         layerOS,
		"std.fs":          layerOS,
		"std.heap":        layerOS,
		"std.io":          layerOS,
		"std.json":        layerOS,
		"std.net":         layerOS,
		"std.os":          layerOS,
		"std.process":     layerOS,
		"std.start":       layerOS,
		"std.sync":        layerOS,
		"std.testing":     layerOS,
		"std.thread":      layerOS,
		"std.time":        layerOS,
	}
}

func TestReadModuleKnownModules(t *testing.T) {
	t.Parallel()

	cases := []struct {
		modulePath  string
		wantVirtual string
	}{
		{modulePath: "std.io", wantVirtual: "std/io.tmznr"},
		{modulePath: "std.fmt", wantVirtual: "std/fmt.tmznr"},
		{modulePath: "std.heap", wantVirtual: "std/heap.tmznr"},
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

func TestEmbeddedModulesFullPipeline(t *testing.T) {
	t.Parallel()

	paths, err := std.ModulePaths()
	if err != nil {
		t.Fatalf("ModulePaths() error: %v", err)
	}

	cache := sema.NewParsedModuleCache()

	for _, modulePath := range paths {
		t.Run(modulePath, func(t *testing.T) {
			t.Parallel()

			assertModuleFullPipeline(t, modulePath, cache)
		})
	}
}

func TestStdThreeLayerDependencyBoundaries(t *testing.T) {
	t.Parallel()

	paths, err := std.ModulePaths()
	if err != nil {
		t.Fatalf("ModulePaths() error: %v", err)
	}

	layers := stdModuleLayers()

	for _, modulePath := range paths {
		t.Run(modulePath, func(t *testing.T) {
			t.Parallel()

			assertModuleLayerBoundary(t, modulePath, layers)
		})
	}
}

func assertEmbeddedModuleClean(t *testing.T, modulePath string) {
	t.Helper()

	astFile, _ := parseEmbeddedModule(t, modulePath)

	if len(astFile.Decls) == 0 {
		t.Fatalf("expected declarations in %q", modulePath)
	}
}

func parseEmbeddedModule(t *testing.T, modulePath string) (*ast.File, string) {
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

	return astFile, content
}

func assertModuleFullPipeline(t *testing.T, modulePath string, cache *sema.ParsedModuleCache) {
	t.Helper()

	entrySrc := "import " + modulePath + ";\nfunction main() {}\n"
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("std_pipeline_"+modulePath+".tmznr", entrySrc)
	bag := diag.NewBag()

	tree, parseErr := parser.Parse(srcFile, bag)
	if parseErr != nil {
		t.Fatalf("parser.Parse(%q) error: %v", modulePath, parseErr)
	}

	astFile, lowerErr := ast.Lower(tree, bag)
	if lowerErr != nil {
		t.Fatalf("ast.Lower(%q) error: %v", modulePath, lowerErr)
	}

	semaProg, semaErr := sema.AnalyzeFileWithCache(fileSet, astFile, bag, sema.Options{
		Loader:          nil,
		EntryModulePath: "main",
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     true,
		TestMode:        false,
	}, cache)
	if semaErr != nil {
		t.Fatalf("sema.AnalyzeFileWithCache(%q) error: %v", modulePath, semaErr)
	}

	if bag.HasErrors() {
		renderer := diag.NewRendererWithOptions(diag.RenderOptions{Color: false, TabWidth: 0})
		t.Fatalf("sema diagnostics for %q:\n%s", modulePath, renderer.FormatAll(fileSet, bag.Diagnostics()))
	}

	verifyMIRAndIR(t, modulePath, semaProg)
}

func verifyMIRAndIR(t *testing.T, modulePath string, semaProg *sema.Program) {
	t.Helper()

	unit, monoErr := mono.Collect(semaProg)
	if monoErr != nil {
		t.Fatalf("mono.Collect(%q) error: %v", modulePath, monoErr)
	}

	layouts := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, mirErr := mir.Build(unit, layouts, mir.ModeDebug)
	if mirErr != nil {
		t.Fatalf("mir.Build(%q) error: %v", modulePath, mirErr)
	}

	verifyMirErr := mir.Verify(mirProg)
	if verifyMirErr != nil {
		t.Fatalf("mir.Verify(%q) error: %v", modulePath, verifyMirErr)
	}

	irMod, irErr := ir.LowerFromMIR(mirProg, layouts)
	if irErr != nil {
		t.Fatalf("ir.LowerFromMIR(%q) error: %v", modulePath, irErr)
	}

	verifyIRErr := ir.Verify(irMod)
	if verifyIRErr != nil {
		t.Fatalf("ir.Verify(%q) error: %v", modulePath, verifyIRErr)
	}
}

func assertModuleLayerBoundary(t *testing.T, modulePath string, layers map[string]stdLayer) {
	t.Helper()

	myLayer, classified := layers[modulePath]
	if !classified {
		t.Fatalf("module %q is missing from ADR-10 3-layer classification table", modulePath)
	}

	astFile, content := parseEmbeddedModule(t, modulePath)

	if myLayer != layerOS && strings.Contains(content, "builtin.syscall") {
		t.Fatalf("non-OS module %q (layer %d) must not invoke builtin.syscall directly", modulePath, myLayer)
	}

	for _, decl := range astFile.Decls {
		imp, isImport := decl.(*ast.ImportDecl)
		if !isImport {
			continue
		}

		impPath := imp.Path.String()
		if impPath == "builtin" {
			continue
		}

		depLayer, ok := layers[impPath]
		if !ok {
			t.Fatalf("module %q imports unclassified module %q", modulePath, impPath)
		}

		if depLayer > myLayer {
			t.Fatalf("ADR-10 layer violation: %q (layer %d) cannot import %q (layer %d)",
				modulePath, myLayer, impPath, depLayer)
		}
	}
}
