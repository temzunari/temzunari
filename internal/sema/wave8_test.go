package sema_test

import (
	"testing"
)

func TestWave8OverlappingBlanketImplRejected(t *testing.T) {
	t.Parallel()

	blanketVsConcrete := `
trait Show {
    function show(self: *const Self): Int32;
}

implement<T> Show for T {
    function show(self: *const Self): Int32 {
        _ = self;
        return 0i32;
    }
}

implement Show for Int32 {
    function show(self: *const Self): Int32 {
        return self.*;
    }
}
`
	if bag := analyzeWave5Snippet(t, blanketVsConcrete); !hasDiagCode(bag, "E0302") {
		t.Fatalf("expected E0302 overlapping blanket+concrete impl error, got %+v", bag.Diagnostics())
	}

	sliceOverlap := `
trait Tag {
    function tag(self: *const Self): Int32;
}

implement<T> Tag for []T {
    function tag(self: *const Self): Int32 {
        _ = self;
        return 1i32;
    }
}

implement Tag for []Int32 {
    function tag(self: *const Self): Int32 {
        _ = self;
        return 2i32;
    }
}
`
	if bag := analyzeWave5Snippet(t, sliceOverlap); !hasDiagCode(bag, "E0302") {
		t.Fatalf("expected E0302 overlapping generic slice impl error, got %+v", bag.Diagnostics())
	}
}

func TestWave8DisjointFromImplAllowed(t *testing.T) {
	t.Parallel()

	src := `
type ErrA struct { code: Int32 }
type ErrB struct { code: Int32 }

implement From<ErrA> for ErrB {
    function from(value: ErrA): ErrB {
        return ErrB(code: value.code);
    }
}
`

	bag := analyzeWave5Snippet(t, src)
	if bag.HasErrors() {
		t.Fatalf("disjoint From<ErrA> for ErrB must not conflict with reflexive From<T> for T, got %+v", bag.Diagnostics())
	}
}

func TestWave8DynTraitEqualityRejected(t *testing.T) {
	t.Parallel()

	src := `
trait Foo {
    function f(self: *const Self): Int32;
}

function cmp(a: *const dyn Foo, b: *const dyn Foo): Bool {
    return a == b;
}
`

	bag := analyzeWave5Snippet(t, src)
	if !bag.HasErrors() {
		t.Fatal("ADR-07 requires `*dyn Trait == *dyn Trait` to be a compile error")
	}
}

func TestWave8ThreadSpawnSendAndSyncEnforced(t *testing.T) {
	t.Parallel()

	nonSend := `
import std.thread;

function worker(arg: USize) { _ = arg; }

function bad(p: *Int32) {
    _ = thread.spawn_send<*Int32>(entry: worker, arg: 0usize, proof: p);
}
`
	if bag := analyzeWave5Snippet(t, nonSend); !hasDiagCode(bag, "E0319") {
		t.Fatalf("expected E0319 when passing !Send raw pointer to thread.spawn_send, got %+v", bag.Diagnostics())
	}

	nonSync := `
import std.thread;

function worker(arg: USize) { _ = arg; }

function bad_sync(s: *thread.Scope) {
    const cell = UnsafeCell.new(value: 1i32);
    _ = s.spawn_shared<UnsafeCell<Int32>>(shared: &cell, entry: worker, arg: 0usize);
}
`
	if bag := analyzeWave5Snippet(t, nonSync); !hasDiagCode(bag, "E0319") {
		t.Fatalf("expected E0319 when passing !Sync UnsafeCell to Scope.spawn_shared, got %+v", bag.Diagnostics())
	}
}
