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

func analyzeWave5Snippet(t *testing.T, src string) *diag.Bag {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add("wave5_test.tmznr", src)
	bag := diag.NewBag()

	tree, err := parser.Parse(file, bag)
	if err != nil {
		t.Fatalf("parser.Parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("ast.Lower failed: %v", err)
	}

	_, err = sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          nil,
		EntryModulePath: "main",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     true,
		TestMode:        false,
	})
	if err != nil {
		t.Fatalf("AnalyzeFile returned unexpected Go error: %v", err)
	}

	return bag
}

func TestWave5CaplessEscapeRejection(t *testing.T) {
	t.Parallel()

	src := `
function bad_pick(a: []const Byte, b: []const Byte): []const Byte^{a} {
    return b;
}
`

	bag := analyzeWave5Snippet(t, src)
	if !bag.HasErrors() {
		t.Fatal("expected E0325 capture-set escape error, got none")
	}

	found := false

	for _, item := range bag.Diagnostics() {
		if item.Code == "E0325" {
			found = true

			break
		}
	}

	if !found {
		t.Fatalf("expected E0325 diagnostic, got %+v", bag.Diagnostics())
	}
}

func TestWave5CaplessLocalAnnotationMismatch(t *testing.T) {
	t.Parallel()

	src := `
function bad_local(a: []const Byte, b: []const Byte): []const Byte^{a, b} {
    const x: []const Byte^{a} = b;
    return x;
}
`

	bag := analyzeWave5Snippet(t, src)
	if !bag.HasErrors() {
		t.Fatal("expected E0325 local capture annotation mismatch error, got none")
	}
}

func TestWave5CaplessReachCapabilityAllowed(t *testing.T) {
	t.Parallel()

	src := `
function ok_reach(a: []const Byte): []const Byte^{a*} {
    const alias = a;
    return alias;
}
`

	bag := analyzeWave5Snippet(t, src)
	if bag.HasErrors() {
		t.Fatalf("expected no errors for reach capability, got %+v", bag.Diagnostics())
	}
}

func TestWave5UnsafeCellSendAndNotSync(t *testing.T) {
	t.Parallel()

	sendOK := `
function require_send<T>(_ x: T) where T: Send {
    _ = x;
}

function test_send() {
    const cell = UnsafeCell.new(value: 1i32);
    require_send(cell);
}
`
	if bag := analyzeWave5Snippet(t, sendOK); bag.HasErrors() {
		t.Fatalf("UnsafeCell<Int32> should satisfy Send, got %+v", bag.Diagnostics())
	}

	syncBad := `
function require_sync<T>(_ x: T) where T: Sync {
    _ = x;
}

function test_not_sync() {
    const cell = UnsafeCell.new(value: 1i32);
    require_sync(cell);
}
`
	if bag := analyzeWave5Snippet(t, syncBad); !bag.HasErrors() {
		t.Fatal("UnsafeCell<Int32> must be !Sync, but type-checking succeeded")
	}
}
