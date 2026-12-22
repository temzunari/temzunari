package mir_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func buildMIRFromSource(t *testing.T, src string, mode mir.BuildMode) (*mir.Program, error) {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("mir_case.tmznr", src)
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
		EntryModulePath: "mir_escape_main",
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

	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	built, buildErr := mir.Build(unit, engine, mode)
	if buildErr != nil {
		return nil, fmt.Errorf("mir.Build: %w", buildErr)
	}

	return built, nil
}

type escapeCase struct {
	name string
	src  string
}

func escapePathCases() []escapeCase {
	return []escapeCase{
		{
			name: "direct_return_local_addr",
			src:  "function leak(): *Int64 { var x = 1i64; return &x; }\nfunction main() { _ = leak(); }\n",
		},
		{
			name: "struct_field_escape",
			src: "type Hold struct { p: *Int64 }\n" +
				"function leak(): Hold { var x = 1i64; return Hold(p: &x); }\nfunction main() { _ = leak(); }\n",
		},
		{
			name: "direct_call_stash_to_global",
			src: "var g_val: Int64 = 0i64;\nvar g_ptr: *Int64 = &g_val;\n" +
				"function stash(p: *Int64) { g_ptr = p; }\n" +
				"function leak() { var x = 7i64; stash(p: &x); }\nfunction main() { leak(); }\n",
		},
		{
			name: "indirect_call_stash_to_global",
			src: "var g_val: Int64 = 0i64;\nvar g_ptr: *Int64 = &g_val;\n" +
				"function stash(p: *Int64) { g_ptr = p; }\n" +
				"function leak(f: function(p: *Int64)) { var x = 7i64; f(p: &x); }\n" +
				"function main() { leak(f: stash); }\n",
		},
		{
			name: "out_param_escape",
			src: "var g_val: Int64 = 0i64;\n" +
				"function store_out(dst: **Int64, p: *Int64) { dst.* = p; }\n" +
				"function leak(out: **Int64) { var x = 9i64; store_out(dst: out, p: &x); }\n" +
				"function main() { var slot: *Int64 = &g_val; leak(out: &slot); }\n",
		},
		{
			name: "multi_ptr_index_escape",
			src: "import builtin;\nvar g_val: Int64 = 0i64;\n" +
				"function leak(dst: [*]*Int64) { var x = 11i64; dst[0usize] = &x; }\n" +
				"function main() { var slot: *Int64 = &g_val; " +
				"const mp: [*]*Int64 = builtin.multi_from_single<*Int64>(ptr: &slot); leak(dst: mp); }\n",
		},
	}
}

func TestEscapeAnalysisDetectsAllEscapePaths(t *testing.T) {
	t.Parallel()

	for _, testCase := range escapePathCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, err := buildMIRFromSource(t, testCase.src, mir.ModeDebug)
			if !errors.Is(err, mir.ErrEscape) {
				t.Fatalf("case %s: err = %v, want mir.ErrEscape", testCase.name, err)
			}
		})
	}
}

func TestEscapeAnalysisNoFalsePositivesAndDeferOrder(t *testing.T) {
	t.Parallel()

	src := `type Res enum {
    Ok(v: Int64)
    Err(code: Int64)
}

type Counter struct {
    n: Int64
}

implement Counter {
    function read_val(self: *const Self): Res {
        if (self.*.n == 0i64) {
            return Res.Err(code: 1i64);
        }
        return Res.Ok(v: self.*.n);
    }
}

function with_defer(x: Int64): Int64 {
    var acc = x;
    defer {
        acc = acc + 1i64;
    }
    return acc;
}

function main() {
    const c = Counter(n: 5i64);
    const r = c.read_val();
    const d = with_defer(x: 10i64);
    _ = r;
    _ = d;
}
`

	prog, err := buildMIRFromSource(t, src, mir.ModeDebug)
	if err != nil {
		t.Fatalf("unexpected build error: %v", err)
	}

	verifyErr := mir.Verify(prog)
	if verifyErr != nil {
		t.Fatalf("mir.Verify failed: %v", verifyErr)
	}
}

func TestMIRVerifyRejectsMalformedProgram(t *testing.T) {
	t.Parallel()

	var (
		blk   mir.BasicBlock
		badFn mir.Func
		prog  mir.Program
	)

	blk.ID = 0
	badFn.LinkName = "broken"
	badFn.Blocks = []mir.BasicBlock{blk}
	prog.Funcs = []*mir.Func{&badFn}

	err := mir.Verify(&prog)
	if err == nil {
		t.Fatal("expected mir.Verify error for block with invalid terminator")
	}
}

func TestEscapeAnalysisAllowsUnsafeCellGetterWriteWithoutFalsePositive(t *testing.T) {
	t.Parallel()

	src := `
type Holder struct {
	ptr: *Int32
}

type CellBox struct {
	cell: UnsafeCell<Holder>
}

implement CellBox {
	function get_mut(self: *const Self): *Holder {
		return self.cell.get();
	}
}

function update_via_getter(target: *Int32) {
	var initial = 1i32;
	var box = CellBox(cell: UnsafeCell.new(value: Holder(ptr: &initial)));
	const inner = box.get_mut();
	inner.ptr = target;
}

function main() {
	var local_val = 42i32;
	update_via_getter(target: &local_val);
}
`

	prog, err := buildMIRFromSource(t, src, mir.ModeDebug)
	if err != nil {
		t.Fatalf("unexpected escape false positive on UnsafeCell getter write: %v", err)
	}

	verifyErr := mir.Verify(prog)
	if verifyErr != nil {
		t.Fatalf("mir.Verify failed: %v", verifyErr)
	}
}
