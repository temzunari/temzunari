package ir_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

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
)

func TestPassInstCombineStrengthReduction(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function compute(x: UInt32): UInt32 {
    const a = x * 8u32;
    const b = a / 4u32;
    const c = b % 16u32;
    return (c + 0u32) ^ 0u32;
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: compute(x: 13u32));
}
`

	unoptMod := buildIRForTest(t, src)
	optMod := buildIRForTest(t, src)

	err := ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
	if err != nil {
		t.Fatalf("OptimizeAndVerifyPerPass failed: %v", err)
	}

	unoptRes, unoptErr := newIRInterpreter(unoptMod).run()
	optRes, optErr := newIRInterpreter(optMod).run()

	if unoptErr != nil || optErr != nil {
		t.Fatalf("interp error: unopt=%v opt=%v", unoptErr, optErr)
	}

	compareExecResults(t, "instcombine", unoptRes, optRes)

	if optRes.Stdout != "10\n" {
		t.Fatalf("stdout = %q, want %q", optRes.Stdout, "10\n")
	}
}

func TestPassFormSwitchAndInterpreterEquivalence(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function classify(n: Int32): Int32 {
    if (n == 0i32) {
        return 10i32;
    } else if (n == 1i32) {
        return 20i32;
    } else if (n == 2i32) {
        return 30i32;
    } else if (n == 3i32) {
        return 40i32;
    }
    return 99i32;
}

function main() {
    var sum = 0i32;
    for (var i = 0i32; i < 6i32; i++) {
        sum += classify(n: i);
    }
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: sum);
}
`

	unoptMod := buildIRForTest(t, src)
	optMod := buildIRForTest(t, src)

	err := ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
	if err != nil {
		t.Fatalf("OptimizeAndVerifyPerPass failed: %v", err)
	}

	formatted := ir.Format(optMod)
	if !strings.Contains(formatted, "switch ") {
		t.Fatalf("expected passFormSwitches to form OpSwitch:\n%s", formatted)
	}

	unoptRes, unoptErr := newIRInterpreter(unoptMod).run()
	optRes, optErr := newIRInterpreter(optMod).run()

	if unoptErr != nil || optErr != nil {
		t.Fatalf("interp error: unopt=%v opt=%v", unoptErr, optErr)
	}

	compareExecResults(t, "form_switch", unoptRes, optRes)

	if optRes.Stdout != "298\n" {
		t.Fatalf("stdout = %q, want %q", optRes.Stdout, "298\n")
	}
}

func TestPassSelfTailCallElimination(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function sum_tail(n: Int64, acc: Int64): Int64 {
    if (n <= 0i64) {
        return acc;
    }
    return sum_tail(n: n - 1i64, acc: acc + n);
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: sum_tail(n: 100i64, acc: 0i64));
}
`

	unoptMod := buildIRForTest(t, src)
	optMod := buildIRForTest(t, src)

	err := ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
	if err != nil {
		t.Fatalf("OptimizeAndVerifyPerPass failed: %v", err)
	}

	assertNoSelfCall(t, optMod, "sum_tail")

	unoptRes, unoptErr := newIRInterpreter(unoptMod).run()
	optRes, optErr := newIRInterpreter(optMod).run()

	if unoptErr != nil || optErr != nil {
		t.Fatalf("interp error: unopt=%v opt=%v", unoptErr, optErr)
	}

	compareExecResults(t, "self_tco", unoptRes, optRes)

	if optRes.Stdout != "5050\n" {
		t.Fatalf("stdout = %q, want %q", optRes.Stdout, "5050\n")
	}
}

func TestPassLoopVectorizeSSE2AndEquivalence(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function vec_add_and_sum(): Int32 {
    var a: [16usize]Int32;
    var b: [16usize]Int32;
    var c: [16usize]Int32;

    for (var i = 0usize; i < 16usize; i++) {
        a[i] = Int32.truncate(value: i);
        b[i] = Int32.truncate(value: i) * 2i32;
    }

    for (var j = 0usize; j < 16usize; j++) {
        c[j] = a[j] + b[j];
    }

    var total = 0i32;
    for (var k = 0usize; k < 16usize; k++) {
        total += c[k];
    }

    return total;
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: vec_add_and_sum());
}
`

	unoptMod := buildIRForTest(t, src)
	optMod := buildIRForTest(t, src)

	err := ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
	if err != nil {
		t.Fatalf("OptimizeAndVerifyPerPass failed: %v", err)
	}

	unoptRes, unoptErr := newIRInterpreter(unoptMod).run()
	optRes, optErr := newIRInterpreter(optMod).run()

	if unoptErr != nil || optErr != nil {
		t.Fatalf("interp error: unopt=%v opt=%v", unoptErr, optErr)
	}

	compareExecResults(t, "loop_vectorize", unoptRes, optRes)

	if optRes.Stdout != "360\n" {
		t.Fatalf("stdout = %q, want %q", optRes.Stdout, "360\n")
	}
}

func assertNoSelfCall(t *testing.T, optMod *ir.Module, nameSubstr string) {
	t.Helper()

	for _, irFunc := range optMod.Funcs {
		if irFunc == nil || !strings.Contains(irFunc.LinkName, nameSubstr) {
			continue
		}

		for _, blockID := range ir.ComputeRPO(irFunc) {
			for _, id := range irFunc.Blocks[blockID].Insts {
				inst := irFunc.Insts[id]
				if inst.Op == ir.OpCall && inst.Callee == irFunc.ID {
					t.Fatalf("expected self tail call in %s to be eliminated:\n%s", irFunc.LinkName, ir.Format(optMod))
				}
			}
		}
	}
}

const expectedAnswer42 = "42\n"

func TestSCCPRewritesConstantBlockParam(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function pick_const(flag: Bool): Int64 {
    var x = 42i64;
    if (flag) {
        x = 42i64;
    } else {
        x = 42i64;
    }

    return x;
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: pick_const(flag: true));
}
`
	runOptEquivalence(t, "sccp_const_param", src, expectedAnswer42)
}

func TestLoopPassesHandleMultipleLoopsInSingleFunc(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function two_loops(): Int32 {
    var a: [16usize]Int32;
    var b: [16usize]Int32;
    var c: [16usize]Int32;
    var d: [16usize]Int32;

    for (var i = 0usize; i < 16usize; i++) {
        a[i] = 1i32;
        b[i] = 2i32;
    }

    for (var i = 0usize; i < 16usize; i++) {
        c[i] = a[i] + b[i];
    }

    for (var j = 0usize; j < 16usize; j++) {
        d[j] = c[j] + b[j];
    }

    var sum = 0i32;
    for (var k = 0usize; k < 4usize; k++) {
        sum += d[k];
    }

    for (var m = 4usize; m < 8usize; m++) {
        sum += d[m];
    }

    return sum;
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: two_loops());
}
`
	optMod := runOptEquivalence(t, "multi_loops", src, "40\n")

	// Verify both 16-element loops were vectorized (at least two OpVAddI32 instructions).
	vaddCount := countOpInFunc(optMod, "two_loops", ir.OpVAddI32)
	if vaddCount < 2 {
		t.Fatalf("expected >= 2 vectorized OpVAddI32 loops, got %d:\n%s", vaddCount, ir.Format(optMod))
	}
}

func runOptEquivalence(t *testing.T, label, src, wantStdout string) *ir.Module {
	t.Helper()

	unoptMod := buildIRForTest(t, src)
	optMod := buildIRForTest(t, src)

	err := ir.OptimizeAndVerifyPerPass(optMod, ir.OptRelease)
	if err != nil {
		t.Fatalf("OptimizeAndVerifyPerPass failed: %v", err)
	}

	unoptRes, unoptErr := newIRInterpreter(unoptMod).run()
	optRes, optErr := newIRInterpreter(optMod).run()

	if unoptErr != nil || optErr != nil {
		t.Fatalf("interp error: unopt=%v opt=%v", unoptErr, optErr)
	}

	compareExecResults(t, label, unoptRes, optRes)

	if optRes.Stdout != wantStdout {
		t.Fatalf("stdout = %q, want %q", optRes.Stdout, wantStdout)
	}

	return optMod
}

func countOpInFunc(mod *ir.Module, nameSubstr string, targetOp ir.Op) int {
	count := 0

	for _, irFunc := range mod.Funcs {
		if irFunc == nil || !strings.Contains(irFunc.LinkName, nameSubstr) {
			continue
		}

		for _, blockID := range ir.ComputeRPO(irFunc) {
			for _, id := range irFunc.Blocks[blockID].Insts {
				if irFunc.Insts[id].Op == targetOp {
					count++
				}
			}
		}
	}

	return count
}

func TestPassModuleDCEPrunesInlinedHelper(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function tiny_helper(x: Int32): Int32 {
    return x + 7i32;
}

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: tiny_helper(x: 35i32));
}
`
	optMod := runOptEquivalence(t, "module_dce", src, expectedAnswer42)

	for _, irFunc := range optMod.Funcs {
		if irFunc != nil && strings.Contains(irFunc.LinkName, "tiny_helper") {
			t.Fatalf("expected inlined internal helper `tiny_helper` to be pruned by module DCE")
		}
	}
}

func TestPassDevirtualizeDynTraitVTableCall(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

trait Score {
    function score(self: *const Self): Int32;
}

type Boxed struct {
    val: Int32
}

implement Score for Boxed {
    function score(self: *const Self): Int32 {
        return self.val * 2i32;
    }
}

function main() {
    const item = Boxed(val: 21i32);
    const dyn_ref: *const dyn Score = &item;
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: dyn_ref.score());
}
`
	optMod := runOptEquivalence(t, "dyn_devirt", src, expectedAnswer42)

	if countOpInFunc(optMod, "main", ir.OpCallIndirect) != 0 {
		t.Fatalf("expected *dyn Score call in main to be devirtualized:\n%s", ir.Format(optMod))
	}
}

func TestLargeBranchyFuncReleaseSafeLinearScaling(t *testing.T) {
	t.Parallel()

	var src strings.Builder

	src.WriteString("function branchy(x: Int64): Int64 {\n    var acc = 0i64;\n")

	const numBranches = 1000
	for idx := range numBranches {
		fmt.Fprintf(&src, "    if (x == %di64) { acc = acc + %di64; }\n", idx, idx+1)
	}

	src.WriteString("    return acc;\n}\n\nfunction main() {\n    const _r = branchy(x: 42i64);\n}\n")

	optMod := buildIRForTestMode(t, src.String(), mir.ModeReleaseSafe)

	start := time.Now()
	err := ir.Optimize(optMod, ir.OptRelease)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("Optimize failed: %v", err)
	}

	err = ir.Verify(optMod)
	if err != nil {
		t.Fatalf("Verify failed: %v", err)
	}

	t.Logf("1000-branch release-safe ir.Optimize elapsed: %v", elapsed)

	// Allow headroom for parallel `-race -cover` CPU contention on CI runners while still catching O(N^2) regressions.
	const maxLinearElapsed = 15 * time.Second
	if elapsed > maxLinearElapsed {
		t.Fatalf("release-safe ir.Optimize took %v (> %v), expected near-linear time", elapsed, maxLinearElapsed)
	}
}

func buildIRForTestMode(t *testing.T, src string, mode mir.BuildMode) *ir.Module {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("opt_mode_test.tmznr", src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("ast lower failed: %v", err)
	}

	prog, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          nil,
		EntryModulePath: testEntryModule,
		RequireMain:     true,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
	if err != nil || bag.HasErrors() {
		t.Fatalf("sema failed: err=%v diags=%v", err, bag.Diagnostics())
	}

	unit, err := mono.Collect(prog)
	if err != nil {
		t.Fatalf("mono collect failed: %v", err)
	}

	layouts := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, err := mir.Build(unit, layouts, mode)
	if err != nil {
		t.Fatalf("mir build failed: %v", err)
	}

	irMod, err := ir.LowerFromMIR(mirProg, layouts)
	if err != nil {
		t.Fatalf("ir lower failed: %v", err)
	}

	return irMod
}
