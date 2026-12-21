package sema_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	codeModuleNotFound       = "E0301"
	codeDuplicateDecl        = "E0302"
	codeCyclicImport         = "E0303"
	codeUndefinedSymbol      = "E0304"
	codeInaccessibleItem     = "E0305"
	codePrivateStructCtor    = "E0306"
	codeTypeMismatch         = "E0307"
	codeInvalidOperator      = "E0308"
	codeVoidValueUse         = "E0309"
	codeNotCallable          = "E0310"
	codeWrongArgCount        = "E0311"
	codeImmutableAssign      = "E0312"
	codeInvalidReturn        = "E0313"
	codeNonBoolCondition     = "E0314"
	codeArgLabelMismatch     = "E0315"
	codeSliceComparison      = "E0316"
	codeConflictingTypeInfer = "E0317"
	codeCannotInferTypeParam = "E0318"
	codeConstraintViolation  = "E0319"
	codeMissingReturn        = "E0320"
	codeRecursiveType        = "E0321"
	codeInvalidMain          = "E0322"
	mainModulePath           = "main"
)

func readE2EFile(t *testing.T, relPath string) string {
	t.Helper()

	root, err := os.OpenRoot(filepath.Join("..", "..", "e2e"))
	if err != nil {
		t.Fatalf("open e2e root: %v", err)
	}

	data, readErr := root.ReadFile(relPath)
	closeErr := root.Close()

	if readErr != nil {
		t.Fatalf("read e2e/%s: %v", relPath, readErr)
	}

	if closeErr != nil {
		t.Fatalf("close e2e root: %v", closeErr)
	}

	return string(data)
}

func analyzeSource(
	t *testing.T,
	name string,
	content string,
	opts sema.Options,
) (*source.FileSet, *sema.Program, *diag.Bag) {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(name, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parser.Parse(%q) error: %v", name, err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("ast.Lower(%q) error: %v", name, err)
	}

	program, err := sema.AnalyzeFile(fileSet, astFile, bag, opts)
	if err != nil {
		t.Fatalf("sema.AnalyzeFile(%q) error: %v", name, err)
	}

	return fileSet, program, bag
}

func analyzeClean(t *testing.T, name, content string, opts sema.Options) *sema.Program {
	t.Helper()

	fileSet, program, bag := analyzeSource(t, name, content, opts)
	if bag.HasErrors() {
		renderer := diag.NewRendererWithOptions(diag.RenderOptions{Color: false, TabWidth: 0})
		t.Fatalf("unexpected diagnostics for %q:\n%s", name, renderer.FormatAll(fileSet, bag.Diagnostics()))
	}

	return program
}

func hasDiagCode(bag *diag.Bag, code string) bool {
	for _, item := range bag.Diagnostics() {
		if item.Code == code {
			return true
		}
	}

	return false
}

func findFuncInfo(mod *sema.Module, name string) *sema.FuncInfo {
	for _, fnInfo := range mod.Funcs {
		if fnInfo.Symbol.Name == name {
			return fnInfo
		}
	}

	return nil
}

func TestAnalyzeHelloE2E(t *testing.T) {
	t.Parallel()

	content := readE2EFile(t, "hello/hello.tmznr")

	program := analyzeClean(t, "e2e/hello/hello.tmznr", content, sema.Options{
		Loader:          nil,
		EntryModulePath: "",
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})

	wantModules := []string{"builtin", "std.option", "std.result", "std.io", "std.fmt", mainModulePath}
	for _, wantPath := range wantModules {
		if _, ok := program.ModuleByPath(wantPath); !ok {
			t.Fatalf("expected module %q to be loaded", wantPath)
		}
	}

	if program.Modules[0].Path != "builtin" {
		t.Fatalf("Modules[0].Path = %q, want %q", program.Modules[0].Path, "builtin")
	}

	if entry := program.EntryModule(); entry == nil || entry.Path != mainModulePath {
		t.Fatalf("EntryModule = %v, want %s", entry, mainModulePath)
	}

	if !hasFuncInstantiation(program, "write", program.Types.ConstBytes()) {
		t.Fatalf("expected write<[]const Byte> instantiation in %d instantiations", len(program.Instantiations))
	}
}

func TestAnalyzeSumOddE2E(t *testing.T) {
	t.Parallel()

	content := readE2EFile(t, "control_flow/sum_odd.tmznr")

	program := analyzeClean(t, "e2e/control_flow/sum_odd.tmznr", content, sema.Options{
		Loader:          nil,
		EntryModulePath: "",
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})

	entry := program.EntryModule()
	sumOdd := findFuncInfo(entry, "sum_odd")

	if sumOdd == nil {
		t.Fatal("sum_odd FuncInfo not found")
	}

	if len(sumOdd.Params) != 1 {
		t.Fatalf("sum_odd Params=%d, want 1", len(sumOdd.Params))
	}

	if !hasFuncInstantiation(program, "write", program.Types.Int(sema.Int32)) {
		t.Fatalf("expected write<Int32> instantiation in %d instantiations", len(program.Instantiations))
	}
}

func hasFuncInstantiation(program *sema.Program, name string, wantArg *sema.Type) bool {
	for _, inst := range program.Instantiations {
		if inst.Func != nil && inst.Func.Name == name &&
			len(inst.TypeArgs) == 1 && program.Types.Identical(inst.TypeArgs[0], wantArg) {
			return true
		}
	}

	return false
}

func visibilityFixtureLoader() sema.ModuleSourceFunc {
	counterSrc := `import util.step;

const secret_bias: Int32 = 10i32;

public type Counter struct {
    public value: Int32
    secret: Int32
}

function add_secret(x: Int32): Int32 {
    return x + secret_bias;
}

public function make_counter(start: Int32): Counter {
    return Counter(value: start, secret: add_secret(x: start));
}

public function advance(c: Counter): Counter {
    return Counter(value: c.value + step.default_step, secret: c.secret);
}

public function total(c: Counter): Int32 {
    return c.value + c.secret;
}
`
	stepSrc := "public const default_step: Int32 = 2i32;\n"

	return sema.NewMemoryLoader(map[string]string{
		"counter":   counterSrc,
		"util.step": stepSrc,
	})
}

func TestAnalyzeVisibilityValid(t *testing.T) {
	t.Parallel()

	validMain := `import counter;
import std.fmt;
import std.io;
import util.step as s;

function main() {
    const out = io.stdout();
    const first = counter.make_counter(start: 5i32);
    const next = counter.advance(c: first);
    fmt.write(to: out, format: "{}\n", value: s.default_step);
    fmt.write(to: out, format: "{}\n", value: next.value);
    fmt.write(to: out, format: "{}\n", value: counter.total(c: next));
}
`

	_ = analyzeClean(t, "main.tmznr", validMain, sema.Options{
		Loader:          visibilityFixtureLoader(),
		EntryModulePath: "",
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
}

func TestAnalyzeVisibilityRejected(t *testing.T) {
	t.Parallel()

	loader := visibilityFixtureLoader()
	rejectedCases := []struct {
		name     string
		stmt     string
		wantCode string
	}{
		{
			name:     "private const",
			stmt:     `const x = counter.secret_bias;`,
			wantCode: codeInaccessibleItem,
		},
		{
			name:     "private function",
			stmt:     `const x = counter.add_secret(x: 1i32);`,
			wantCode: codeInaccessibleItem,
		},
		{
			name:     "private struct field",
			stmt:     `const c = counter.make_counter(start: 1i32); const x = c.secret;`,
			wantCode: codeInaccessibleItem,
		},
		{
			name:     "construct struct with private fields",
			stmt:     `const c = counter.Counter(value: 1i32, secret: 2i32);`,
			wantCode: codePrivateStructCtor,
		},
	}

	for _, testCase := range rejectedCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "import counter;\nfunction main() {\n    " + testCase.stmt + "\n}\n"
			_, _, bag := analyzeSource(t, "main.tmznr", src, sema.Options{
				Loader:          loader,
				EntryModulePath: "",
				RequireMain:     true,
				Target:          target.LinuxAMD64(),
				AllowUnused:     false,
				TestMode:        false,
			})

			if !hasDiagCode(bag, testCase.wantCode) {
				t.Fatalf("expected %s, got %+v", testCase.wantCode, bag.Diagnostics())
			}
		})
	}
}

func TestAnalyzeFSLoader(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	utilDir := filepath.Join(dir, "util")

	err := os.MkdirAll(utilDir, 0o750)
	if err != nil {
		t.Fatalf("mkdir %q: %v", utilDir, err)
	}

	stepPath := filepath.Join(utilDir, "step.tmznr")

	err = os.WriteFile(stepPath, []byte("public const delta: Int32 = 3i32;\n"), 0o600)
	if err != nil {
		t.Fatalf("write %q: %v", stepPath, err)
	}

	mainSrc := `import std.fmt;
import std.io;
import util.step as s;

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: s.delta);
}
`

	program := analyzeClean(t, filepath.Join(dir, "main.tmznr"), mainSrc, sema.Options{
		Loader:          sema.NewFSLoader(dir),
		EntryModulePath: "",
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})

	if _, ok := program.ModuleByPath("util.step"); !ok {
		t.Fatal("expected util.step module to be loaded")
	}
}

func TestAnalyzeMissingAndCyclicModules(t *testing.T) {
	t.Parallel()

	t.Run("missing module", func(t *testing.T) {
		t.Parallel()

		_, _, bag := analyzeSource(t, "main.tmznr", "import nope.missing;\nfunction main() {}\n", sema.Options{
			Loader:          nil,
			EntryModulePath: "",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		})

		if !hasDiagCode(bag, codeModuleNotFound) {
			t.Fatalf("expected %s, got %+v", codeModuleNotFound, bag.Diagnostics())
		}
	})

	t.Run("cyclic import", func(t *testing.T) {
		t.Parallel()

		loader := sema.NewMemoryLoader(map[string]string{
			"a": "import b;\npublic const x: Int32 = 1i32;\n",
			"b": "import a;\npublic const y: Int32 = 2i32;\n",
		})

		_, _, bag := analyzeSource(t, "main.tmznr", "import a;\nfunction main() {}\n", sema.Options{
			Loader:          loader,
			EntryModulePath: "",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		})

		if !hasDiagCode(bag, codeCyclicImport) {
			t.Fatalf("expected %s, got %+v", codeCyclicImport, bag.Diagnostics())
		}
	})
}

func TestAnalyzeDuplicateAndMainErrors(t *testing.T) {
	t.Parallel()

	t.Run("duplicate declarations", func(t *testing.T) {
		t.Parallel()

		src := "const dup: Int32 = 1i32;\nconst dup: Int32 = 2i32;\nfunction main() { var x = 1i32; var x = 2i32; }\n"
		_, _, bag := analyzeSource(t, "dup.tmznr", src, sema.Options{
			Loader:          nil,
			EntryModulePath: "",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		})

		count := 0

		for _, item := range bag.Diagnostics() {
			if item.Code == codeDuplicateDecl {
				count++
			}
		}

		if count != 2 {
			t.Fatalf("expected 2 %s diagnostics, got %d: %+v", codeDuplicateDecl, count, bag.Diagnostics())
		}
	})

	t.Run("missing and invalid main", func(t *testing.T) {
		t.Parallel()

		_, _, missingBag := analyzeSource(t, "nomain.tmznr", "function helper() {}\n", sema.Options{
			Loader:          nil,
			EntryModulePath: "",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		})
		if !hasDiagCode(missingBag, codeInvalidMain) {
			t.Fatalf("expected %s for missing main, got %+v", codeInvalidMain, missingBag.Diagnostics())
		}

		_, _, badSigBag := analyzeSource(t, "badmain.tmznr", "function main(x: Int32): Int32 { return x; }\n", sema.Options{
			Loader:          nil,
			EntryModulePath: "",
			RequireMain:     true,
			Target:          target.LinuxAMD64(),
			AllowUnused:     false,
			TestMode:        false,
		})
		if !hasDiagCode(badSigBag, codeInvalidMain) {
			t.Fatalf("expected %s for bad main signature, got %+v", codeInvalidMain, badSigBag.Diagnostics())
		}
	})
}

func TestAnalyzeNilArguments(t *testing.T) {
	t.Parallel()

	emptyOpts := sema.Options{
		Loader:          nil,
		EntryModulePath: "",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	}

	var emptyFile ast.File

	_, errNilFS := sema.AnalyzeFile(nil, &emptyFile, nil, emptyOpts)
	if !errors.Is(errNilFS, sema.ErrNilFileSet) {
		t.Fatalf("expected ErrNilFileSet, got %v", errNilFS)
	}

	_, errNilFile := sema.AnalyzeFile(source.NewFileSet(), nil, nil, emptyOpts)
	if !errors.Is(errNilFile, sema.ErrNilEntryFile) {
		t.Fatalf("expected ErrNilEntryFile, got %v", errNilFile)
	}
}
