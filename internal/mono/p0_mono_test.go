package mono_test

import (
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

func collectMonoFromSource(t *testing.T, src string) *mono.Unit {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("mono_case.tmznr", src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	prog, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          sema.NewFSLoader("."),
		EntryModulePath: "p0_mono_main",
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     true,
		TestMode:        false,
	})
	if err != nil || bag.HasErrors() {
		t.Fatalf("analyze failed: err=%v diags=%v", err, bag.Diagnostics())
	}

	unit, err := mono.Collect(prog)
	if err != nil {
		t.Fatalf("mono.Collect failed: %v", err)
	}

	return unit
}

func TestMonoPointerVsMultiPointerMangleDistinct(t *testing.T) {
	t.Parallel()

	src := `import builtin;

function id<T>(x: T): T {
    return x;
}

function main() {
    var v = 1i64;
    const single = id<*Int64>(x: &v);
    const mp: [*]Int64 = builtin.multi_from_single<Int64>(ptr: &v);
    const multi = id<[*]Int64>(x: mp);
    _ = single;
    _ = multi;
}
`

	unit := collectMonoFromSource(t, src)
	idLinks := make([]string, 0, 2)

	for _, inst := range unit.Instances {
		if strings.Contains(inst.LinkName, "__id__") {
			idLinks = append(idLinks, inst.LinkName)
		}
	}

	if len(idLinks) != 2 || idLinks[0] == idLinks[1] {
		t.Fatalf("expected 2 distinct mangled instances for *Int64 vs [*]Int64, got %v", idLinks)
	}
}

func TestMonoGenericImplWithGenericMethodAndVTable(t *testing.T) {
	t.Parallel()

	src := `type Box<T> struct {
    val: T
}

implement<T> Box<T> {
    function combine<U>(self: *const Self, other: U): U {
        _ = self;
        return other;
    }
}

trait Mapper<T> {
    function apply(self: *const Self, x: T): T;
}

type Adder struct {
    bias: Int64
}

implement Mapper<Int64> for Adder {
    function apply(self: *const Self, x: Int64): Int64 {
        return x + self.*.bias;
    }
}

function invoke_dyn(m: *const dyn Mapper<Int64>, x: Int64): Int64 {
    return m.apply(x: x);
}

function main() {
    const b = Box<Int64>(val: 10i64);
    const r1 = b.combine<Bool>(other: true);
    const adder = Adder(bias: 5i64);
    const r2 = invoke_dyn(m: &adder, x: 37i64);
    _ = r1;
    _ = r2;
}
`

	unit := collectMonoFromSource(t, src)
	if len(unit.VTables) == 0 {
		t.Fatal("expected at least one vtable for *const dyn Mapper<Int64>")
	}

	foundCombine := false

	for _, inst := range unit.Instances {
		if strings.Contains(inst.LinkName, "combine") {
			foundCombine = true
		}
	}

	if !foundCombine {
		t.Fatal("missing monomorphized generic method combine<Bool> on Box<Int64>")
	}
}

func TestMonoGlobalInitTraitOpRecorded(t *testing.T) {
	t.Parallel()

	src := `type Vec2 struct {
    x: Int64
}

implement PartialEq for Vec2 {
    function eq(self: Self, other: Self): Bool {
        return self.x == other.x;
    }
}

const SAME: Bool = Vec2(x: 1i64) == Vec2(x: 1i64);

function main() {
    _ = SAME;
}
`

	unit := collectMonoFromSource(t, src)
	if len(unit.GlobalTraitOps) == 0 {
		t.Fatal("expected GlobalTraitOps to record PartialEq operator used in global initializer")
	}
}
