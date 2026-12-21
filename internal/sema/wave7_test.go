package sema_test

import (
	"testing"
)

func TestWave7ComptimeWidthOverflowRejected(t *testing.T) {
	t.Parallel()

	src := `
function f() {
    var arr: [200u8 + 100u8]Byte;
    _ = arr;
}
`

	bag := analyzeWave5Snippet(t, src)
	if !hasDiagCode(bag, "E0330") {
		t.Fatalf("expected E0330 for UInt8 comptime overflow, got %+v", bag.Diagnostics())
	}
}

func TestWave7ConstFuncPurityForbidsNonConstAndGlobalVar(t *testing.T) {
	t.Parallel()

	nonConstCall := `
function runtime_fn(): Int32 {
    return 1i32;
}

const function bad(): Int32 {
    return runtime_fn();
}
`
	if bag := analyzeWave5Snippet(t, nonConstCall); !hasDiagCode(bag, "E0330") {
		t.Fatalf("expected E0330 when const function calls non-const function, got %+v", bag.Diagnostics())
	}

	globalVarRead := `
var COUNTER: Int32 = 0i32;

const function bad_read(): Int32 {
    return COUNTER;
}
`
	if bag := analyzeWave5Snippet(t, globalVarRead); !hasDiagCode(bag, "E0330") {
		t.Fatalf("expected E0330 when const function reads mutable global var, got %+v", bag.Diagnostics())
	}
}

func TestWave7InvalidFormatSpecifierCompileError(t *testing.T) {
	t.Parallel()

	src := `
import std.fmt;
import std.io.{stdout};

function f() {
    const out = stdout();
    fmt.write!(to: out, format: "{x:z}\n", x: 1i32);
}
`

	bag := analyzeWave5Snippet(t, src)
	if !hasDiagCode(bag, "E0331") {
		t.Fatalf("expected E0331 for invalid format specifier `:z`, got %+v", bag.Diagnostics())
	}
}

func TestWave7SameModuleSetsOfScopesHygiene(t *testing.T) {
	t.Parallel()

	src := `
function helper(x: Int32): Int32 {
    return x + 1i32;
}

macro call_helper($v: value<Int32>) {
    return quote expr {
        helper(x: $v)
    };
}

function f(): Int32 {
    const helper = 100i32;
    return call_helper!(v: helper);
}
`

	bag := analyzeWave5Snippet(t, src)
	if bag.HasErrors() {
		t.Fatalf("same-module macro reference to `helper` must not be shadowed by caller local, got %+v", bag.Diagnostics())
	}
}
