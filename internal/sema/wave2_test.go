package sema_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func analyzeWave2(
	t *testing.T,
	entryPath string,
	entrySrc string,
	modules map[string]string,
	allowUnused bool,
) *diag.Bag {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(entryPath+".tmznr", entrySrc)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	opts := sema.Options{
		Loader:          sema.NewMemoryLoader(modules),
		EntryModulePath: entryPath,
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     allowUnused,
		TestMode:        false,
	}

	_, err = sema.AnalyzeFile(fileSet, astFile, bag, opts)
	if err != nil {
		t.Fatalf("analyze failed: %v", err)
	}

	return bag
}

func TestWave2SwiftLabels(t *testing.T) {
	t.Parallel()

	okBag := analyzeWave2(t, "main", `
function push(_ item: Int32, count: Int32): Int32 {
    return item + count;
}
function test(): Int32 {
    return push(10i32, count: 5i32);
}
`, nil, false)
	if okBag.HasErrors() {
		t.Fatalf("expected no errors for omitted `_` param label, got: %+v", okBag.Diagnostics())
	}

	errBag := analyzeWave2(t, "main", `
function add(a: Int32, b: Int32): Int32 {
    return a + b;
}
function test(): Int32 {
    return add(1i32, b: 2i32);
}
`, nil, false)
	if !errBag.HasErrors() {
		t.Fatalf("expected E0106 error when omitting required label")
	}

	hasE0106 := false

	for _, item := range errBag.Diagnostics() {
		if item.Code == "E0106" {
			hasE0106 = true
		}
	}

	if !hasE0106 {
		t.Fatalf("expected E0106, got: %+v", errBag.Diagnostics())
	}
}

func TestWave2PackageVisibility(t *testing.T) {
	t.Parallel()

	modules := map[string]string{
		"pkg.internal_mod": `
package type Secret struct {
    package value: Int32
}
package function make_secret(_ v: Int32): Secret {
    return Secret(value: v);
}
`,
	}

	samePkgBag := analyzeWave2(t, "pkg.user", `
import pkg.internal_mod.{Secret, make_secret};
public function read(): Int32 {
    const s: Secret = make_secret(42i32);
    return s.value;
}
`, modules, false)
	if samePkgBag.HasErrors() {
		t.Fatalf("expected same-package access to succeed, got: %+v", samePkgBag.Diagnostics())
	}

	otherPkgBag := analyzeWave2(t, "other.user", `
import pkg.internal_mod;
public function read(): Int32 {
    const s = internal_mod.make_secret(42i32);
    return s.value;
}
`, modules, false)
	if !otherPkgBag.HasErrors() {
		t.Fatalf("expected cross-package access to `package` item to fail")
	}
}

func TestWave2SelectiveImportReexport(t *testing.T) {
	t.Parallel()

	modules := map[string]string{
		"lib.core": `
public function answer(): Int32 {
    return 42i32;
}
`,
		"lib.prelude": `
public import lib.core.{answer as the_answer};
`,
	}

	bag := analyzeWave2(t, "main", `
import lib.prelude.{the_answer};
function run(): Int32 {
    return the_answer();
}
`, modules, false)
	if bag.HasErrors() {
		t.Fatalf("expected selective re-export import to succeed, got: %+v", bag.Diagnostics())
	}
}

func TestWave2DefaultTypeArguments(t *testing.T) {
	t.Parallel()

	okBag := analyzeWave2(t, "main", `
type Pair<T, U = T> struct {
    public first: T
    public second: U
}
function test(): Int32 {
    const p: Pair<Int32> = Pair<Int32>(first: 10i32, second: 32i32);
    return p.first + p.second;
}
`, nil, false)
	if okBag.HasErrors() {
		t.Fatalf("expected default type argument to succeed, got: %+v", okBag.Diagnostics())
	}

	errBag := analyzeWave2(t, "main", `
type Bad<T = Int32, U> struct {
    public a: T
    public b: U
}
`, nil, false)
	if !errBag.HasErrors() {
		t.Fatalf("expected error for non-defaulted type param following defaulted type param")
	}
}

func TestWave2ExternCGenericRejected(t *testing.T) {
	t.Parallel()

	bag := analyzeWave2(t, "main", `
extern "C" function bad_generic<T>(x: T): T;
`, nil, true)
	if !bag.HasErrors() {
		t.Fatalf("expected error for generic extern \"C\" function")
	}
}

func TestWave2UnusedVarsInForAndSwitch(t *testing.T) {
	t.Parallel()

	forBag := analyzeWave2(t, "main", `
function test() {
    for (var unused_i = 0i32; false; ) {
        break;
    }
}
`, nil, false)
	if !forBag.HasErrors() {
		t.Fatalf("expected unused variable error for `for` init variable")
	}

	forInBag := analyzeWave2(t, "main", `
function test(xs: []const Int32) {
    for (const unused_elem in xs) {
        break;
    }
}
`, nil, false)
	if !forInBag.HasErrors() {
		t.Fatalf("expected unused variable error for `for-in` binding")
	}

	switchBag := analyzeWave2(t, "main", `
function test(o: Option<Int32>): Int32 {
    switch (o) {
        case .Some(unused_v): { return 1i32; }
        case .None: { return 0i32; }
    }
}
`, nil, false)
	if !switchBag.HasErrors() {
		t.Fatalf("expected unused variable error for `switch` arm binding")
	}
}
