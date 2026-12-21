package ir_test

import (
	"path/filepath"
	"strconv"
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
)

func buildIRForTest(t *testing.T, src string) *ir.Module {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("opt_test.tmznr", src)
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
	if err != nil {
		t.Fatalf("sema failed: %v", err)
	}

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %v", bag.Diagnostics())
	}

	unit, err := mono.Collect(prog)
	if err != nil {
		t.Fatalf("mono collect failed: %v", err)
	}

	layouts := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, err := mir.Build(unit, layouts, mir.ModeReleaseFast)
	if err != nil {
		t.Fatalf("mir build failed: %v", err)
	}

	irMod, err := ir.LowerFromMIR(mirProg, layouts)
	if err != nil {
		t.Fatalf("ir lower failed: %v", err)
	}

	err = ir.Verify(irMod)
	if err != nil {
		t.Fatalf("initial ir verify failed: %v", err)
	}

	return irMod
}

func countReachableInsts(irFunc *ir.Func) int {
	total := 0
	for _, blockID := range ir.ComputeRPO(irFunc) {
		total += len(irFunc.Blocks[blockID].Insts) + 1
	}

	return total
}

func TestPassInlining(t *testing.T) {
	t.Parallel()

	src := `function add_one(x: Int32): Int32 {
    return x + 1i32;
}

function main() {
    const _a = add_one(x: 41i32);
}
`

	mod := buildIRForTest(t, src)
	mainFn := mod.Funcs[mod.EntryFunc]

	hasCall := func(irFunc *ir.Func) bool {
		for _, blockID := range ir.ComputeRPO(irFunc) {
			for _, id := range irFunc.Blocks[blockID].Insts {
				if irFunc.Insts[id].Op == ir.OpCall {
					return true
				}
			}
		}

		return false
	}

	if !hasCall(mainFn) {
		t.Fatalf("expected OpCall in main before inlining:\n%s", ir.Format(mod))
	}

	if !ir.PassInliningForTest(mod) {
		t.Fatalf("expected passInlining to inline add_one")
	}

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("verify after passInlining failed: %v", err)
	}

	if hasCall(mainFn) {
		t.Fatalf("expected add_one call to be inlined:\n%s", ir.Format(mod))
	}
}

func newTestFunc(name string, params, rets []ir.Type) *ir.Func {
	irFunc := &ir.Func{
		ID:          0,
		LinkName:    name,
		DisplayName: name,
		IsExtern:    false,
		IsVariadic:  false,
		ParamTypes:  params,
		ParamABI:    nil,
		ReturnTypes: rets,
		EntryBlock:  0,
		Blocks:      nil,
		Insts:       nil,
		Values:      nil,
		StackSlots:  nil,
	}

	entryBB := irFunc.NewBlock()
	irFunc.EntryBlock = entryBB

	for _, paramType := range params {
		irFunc.NewBlockParam(entryBB, paramType)
	}

	return irFunc
}

func TestPassSROA(t *testing.T) {
	t.Parallel()

	// Build a minimal SSA function with a non-escaping stack slot holding two i32 fields.
	mod := ir.NewModule()
	irFunc := newTestFunc("sroa_test", []ir.Type{ir.TypeI32, ir.TypeI32}, []ir.Type{ir.TypeI32})
	mod.Funcs = append(mod.Funcs, irFunc)

	entryBB := irFunc.EntryBlock
	param0 := irFunc.Blocks[entryBB].Params[0]
	param1 := irFunc.Blocks[entryBB].Params[1]
	slot := irFunc.NewStackSlot(8, 4)

	base := irFunc.NewValue(ir.TypePtr, entryBB, ir.NoInstID)
	stackInst := makeTestInst(ir.OpStackAddr, ir.TypePtr, base, nil)
	stackInst.SlotID = slot
	irFunc.AppendInst(entryBB, stackInst)

	four := irFunc.NewValue(ir.TypeI64, entryBB, ir.NoInstID)
	fourInst := makeTestInst(ir.OpConstInt, ir.TypeI64, four, nil)
	fourInst.ImmInt = 4
	irFunc.AppendInst(entryBB, fourInst)

	ptr1 := irFunc.NewValue(ir.TypePtr, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpAdd, ir.TypePtr, ptr1, []ir.ValueID{base, four}))

	irFunc.AppendInst(entryBB, makeTestInst(ir.OpStore, ir.TypeI32, ir.NoValueID, []ir.ValueID{base, param0}))
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpStore, ir.TypeI32, ir.NoValueID, []ir.ValueID{ptr1, param1}))

	ld0 := irFunc.NewValue(ir.TypeI32, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpLoad, ir.TypeI32, ld0, []ir.ValueID{base}))

	ld1 := irFunc.NewValue(ir.TypeI32, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpLoad, ir.TypeI32, ld1, []ir.ValueID{ptr1}))

	sum := irFunc.NewValue(ir.TypeI32, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpAdd, ir.TypeI32, sum, []ir.ValueID{ld0, ld1}))
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{sum}))

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("initial verify failed: %v", err)
	}

	if !ir.PassSROAForTest(irFunc) {
		t.Fatal("expected passSROA to promote stack slot accesses to SSA")
	}

	ir.PassDCEForTest(irFunc)

	err = ir.Verify(mod)
	if err != nil {
		t.Fatalf("post-SROA verify failed: %v", err)
	}

	for _, id := range irFunc.Blocks[entryBB].Insts {
		op := irFunc.Insts[id].Op
		if op == ir.OpLoad || op == ir.OpStore {
			t.Fatalf("expected all loads/stores eliminated by SROA, still found %s:\n%s", op, ir.Format(mod))
		}
	}
}

func TestPassSCCPAndSimplifyCFG(t *testing.T) {
	t.Parallel()

	src := `function compute(): Int32 {
    const x = 10i32 + 20i32;
    if (x == 30i32) {
        return x * 2i32;
    } else {
        return 999i32;
    }
}

function main() {
    const _v = compute();
}
`

	mod := buildIRForTest(t, src)

	err := ir.OptimizeAndVerify(mod, ir.OptRelease)
	if err != nil {
		t.Fatalf("OptimizeAndVerify failed: %v", err)
	}

	mainFn := mod.Funcs[mod.EntryFunc]
	if len(mainFn.Blocks) != 1 {
		t.Fatalf("expected constant branch to fold to 1 block, got %d:\n%s", len(mainFn.Blocks), ir.Format(mod))
	}
}

func TestPassGVN(t *testing.T) {
	t.Parallel()

	mod := ir.NewModule()
	irFunc := newTestFunc("gvn_test", []ir.Type{ir.TypeI32, ir.TypeI32}, []ir.Type{ir.TypeI32})
	mod.Funcs = append(mod.Funcs, irFunc)

	entryBB := irFunc.EntryBlock
	param0 := irFunc.Blocks[entryBB].Params[0]
	param1 := irFunc.Blocks[entryBB].Params[1]

	add1 := irFunc.NewValue(ir.TypeI32, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpAdd, ir.TypeI32, add1, []ir.ValueID{param0, param1}))

	// Commutative duplicate: param1 + param0 should value-number identically to param0 + param1.
	add2 := irFunc.NewValue(ir.TypeI32, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpAdd, ir.TypeI32, add2, []ir.ValueID{param1, param0}))

	res := irFunc.NewValue(ir.TypeI32, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpMul, ir.TypeI32, res, []ir.ValueID{add1, add2}))
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{res}))

	if !ir.PassGVNForTest(irFunc) {
		t.Fatal("expected passGVN to eliminate duplicate commutative add")
	}

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("post-GVN verify failed: %v", err)
	}

	addCount := 0

	for _, id := range irFunc.Blocks[entryBB].Insts {
		if irFunc.Insts[id].Op == ir.OpAdd {
			addCount++
		}
	}

	if addCount != 1 {
		t.Fatalf("expected 1 OpAdd after GVN, got %d", addCount)
	}
}

func appendTestJump(irFunc *ir.Func, from, target ir.BlockID, args []ir.ValueID) {
	jumpInst := makeTestInst(ir.OpJump, ir.TypeVoid, ir.NoValueID, nil)
	jumpInst.Target = target
	jumpInst.TargetArgs = args
	irFunc.AppendInst(from, jumpInst)
}

func buildLICMTestModule() (*ir.Module, *ir.Func, ir.BlockID, ir.ValueID) {
	// Build a simple natural loop: bb0 (preheader) -> bb1 (header) -> bb2 (body) -> bb1, bb1 -> bb3 (exit).
	mod := ir.NewModule()
	irFunc := newTestFunc("licm_test", []ir.Type{ir.TypeI32, ir.TypeI32}, []ir.Type{ir.TypeI32})
	mod.Funcs = append(mod.Funcs, irFunc)

	bb0 := irFunc.EntryBlock
	bb1 := irFunc.NewBlock()
	bb2 := irFunc.NewBlock()
	bb3 := irFunc.NewBlock()

	paramA := irFunc.Blocks[bb0].Params[0]
	paramN := irFunc.Blocks[bb0].Params[1]

	zero := irFunc.NewValue(ir.TypeI32, bb0, ir.NoInstID)
	irFunc.AppendInst(bb0, makeTestInst(ir.OpConstInt, ir.TypeI32, zero, nil))

	one := irFunc.NewValue(ir.TypeI32, bb0, ir.NoInstID)
	oneInst := makeTestInst(ir.OpConstInt, ir.TypeI32, one, nil)
	oneInst.ImmInt = 1
	irFunc.AppendInst(bb0, oneInst)
	appendTestJump(irFunc, bb0, bb1, []ir.ValueID{zero, zero})

	iVal := irFunc.NewBlockParam(bb1, ir.TypeI32)
	accVal := irFunc.NewBlockParam(bb1, ir.TypeI32)
	cond := irFunc.NewValue(ir.TypeI8, bb1, ir.NoInstID)
	cmpInst := makeTestInst(ir.OpICmp, ir.TypeI8, cond, []ir.ValueID{iVal, paramN})
	cmpInst.CmpPred = ir.CmpSLt
	irFunc.AppendInst(bb1, cmpInst)

	loopBranch := makeTestInst(ir.OpBranch, ir.TypeVoid, ir.NoValueID, []ir.ValueID{cond})
	loopBranch.Target = bb2
	loopBranch.ElseTarget = bb3
	irFunc.AppendInst(bb1, loopBranch)

	// Loop-invariant computation inside bb2: paramA * paramA.
	inv := irFunc.NewValue(ir.TypeI32, bb2, ir.NoInstID)
	irFunc.AppendInst(bb2, makeTestInst(ir.OpMul, ir.TypeI32, inv, []ir.ValueID{paramA, paramA}))

	nextAcc := irFunc.NewValue(ir.TypeI32, bb2, ir.NoInstID)
	irFunc.AppendInst(bb2, makeTestInst(ir.OpAdd, ir.TypeI32, nextAcc, []ir.ValueID{accVal, inv}))

	nextI := irFunc.NewValue(ir.TypeI32, bb2, ir.NoInstID)
	irFunc.AppendInst(bb2, makeTestInst(ir.OpAdd, ir.TypeI32, nextI, []ir.ValueID{iVal, one}))
	appendTestJump(irFunc, bb2, bb1, []ir.ValueID{nextI, nextAcc})

	irFunc.AppendInst(bb3, makeTestInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, []ir.ValueID{accVal}))

	return mod, irFunc, bb0, inv
}

func TestPassLICM(t *testing.T) {
	t.Parallel()

	mod, irFunc, bb0, inv := buildLICMTestModule()

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("initial verify failed: %v", err)
	}

	if !ir.PassLICMForTest(irFunc) {
		t.Fatal("expected passLICM to hoist loop-invariant mul to preheader")
	}

	err = ir.Verify(mod)
	if err != nil {
		t.Fatalf("post-LICM verify failed: %v", err)
	}

	if irFunc.Values[inv].DefBlock != bb0 {
		t.Fatalf("expected invariant value v%d hoisted to bb0, still in bb%d", inv, irFunc.Values[inv].DefBlock)
	}
}

func TestPassDSEAndDCE(t *testing.T) {
	t.Parallel()

	mod := ir.NewModule()
	irFunc := newTestFunc("dse_dce_test", []ir.Type{ir.TypePtr, ir.TypeI32, ir.TypeI32}, nil)
	mod.Funcs = append(mod.Funcs, irFunc)

	entryBB := irFunc.EntryBlock
	ptr := irFunc.Blocks[entryBB].Params[0]
	val1 := irFunc.Blocks[entryBB].Params[1]
	val2 := irFunc.Blocks[entryBB].Params[2]

	// Dead arithmetic.
	dead := irFunc.NewValue(ir.TypeI32, entryBB, ir.NoInstID)
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpAdd, ir.TypeI32, dead, []ir.ValueID{val1, val2}))

	// Overwritten dead store followed by live store to same address & type.
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpStore, ir.TypeI32, ir.NoValueID, []ir.ValueID{ptr, val1}))
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpStore, ir.TypeI32, ir.NoValueID, []ir.ValueID{ptr, val2}))
	irFunc.AppendInst(entryBB, makeTestInst(ir.OpReturn, ir.TypeVoid, ir.NoValueID, nil))

	if !ir.PassDSEForTest(irFunc) {
		t.Fatal("expected passDSE to remove overwritten store")
	}

	if !ir.PassDCEForTest(irFunc) {
		t.Fatal("expected passDCE to remove dead add")
	}

	err := ir.Verify(mod)
	if err != nil {
		t.Fatalf("post-DSE/DCE verify failed: %v", err)
	}

	if len(irFunc.Blocks[entryBB].Insts) != 1 || irFunc.Insts[irFunc.Blocks[entryBB].Insts[0]].Op != ir.OpStore {
		t.Fatalf("expected only 1 live store remaining, got:\n%s", ir.Format(mod))
	}
}

func TestOptimizeReducesInstructionCount(t *testing.T) {
	t.Parallel()

	src := `function double(x: Int32): Int32 {
    return x + x;
}

function main() {
    var acc = 0i32;
    const factor = 3i32 + 4i32;
    for (var i = 0i32; i < 10i32; i++) {
        const k = factor * 2i32;
        acc = acc + double(x: k);
    }
}
`

	mod := buildIRForTest(t, src)

	before := 0

	for _, irFunc := range mod.Funcs {
		if irFunc != nil && !irFunc.IsExtern {
			before += countReachableInsts(irFunc)
		}
	}

	err := ir.OptimizeAndVerify(mod, ir.OptRelease)
	if err != nil {
		t.Fatalf("OptimizeAndVerify failed: %v", err)
	}

	afterMain := countReachableInsts(mod.Funcs[mod.EntryFunc])
	if afterMain >= before {
		t.Fatalf("expected optimization to reduce instruction count: before=%d afterMain=%d", before, afterMain)
	}

	if strings.Contains(ir.Format(mod), "call tmznr__main__double") {
		t.Fatalf("expected helper `double` to be inlined into main")
	}
}

func buildBenchMIRFromSource(b *testing.B, path, src string) (*mir.Program, *layout.Engine) {
	b.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(path, src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		b.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		b.Fatalf("ast lower failed: %v", err)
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
		b.Fatalf("sema failed: err=%v diags=%v", err, bag.Diagnostics())
	}

	unit, err := mono.Collect(prog)
	if err != nil {
		b.Fatalf("mono failed: %v", err)
	}

	layouts := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, err := mir.Build(unit, layouts, mir.ModeReleaseFast)
	if err != nil {
		b.Fatalf("mir build failed: %v", err)
	}

	return mirProg, layouts
}

func buildBenchMIR(b *testing.B) (*mir.Program, *layout.Engine) {
	b.Helper()

	path := filepath.Join("..", "..", "e2e", "control_flow", "sum_odd.tmznr")

	const src = `function helper(x: Int32): Int32 {
    return (x * 2i32) + 1i32;
}

function main() {
    var sum = 0i32;
    for (var i = 0i32; i < 100i32; i++) {
        sum = sum + helper(x: i);
    }
}
`

	return buildBenchMIRFromSource(b, path, src)
}

func BenchmarkOptimizePipeline(b *testing.B) {
	mirProg, layouts := buildBenchMIR(b)

	b.ReportAllocs()

	for b.Loop() {
		irMod, lowerErr := ir.LowerFromMIR(mirProg, layouts)
		if lowerErr != nil {
			b.Fatalf("lower failed: %v", lowerErr)
		}

		optErr := ir.Optimize(irMod, ir.OptRelease)
		if optErr != nil {
			b.Fatalf("optimize failed: %v", optErr)
		}
	}
}

func buildLargeOptBenchSource(funcCount int) string {
	var builder strings.Builder

	builder.WriteString(`function combine(a: Int32, b: Int32): Int32 {
    const k = (a + b) + (b + a);
    return (k * 4i32) + 0i32;
}

`)

	for idx := range funcCount {
		idText := strconv.Itoa(idx)

		builder.WriteString("function kernel_")
		builder.WriteString(idText)
		builder.WriteString("(n: Int32, factor: Int32): Int32 {\n")
		builder.WriteString("    var acc = 0i32;\n")
		builder.WriteString("    var dead = factor * 7i32;\n")
		builder.WriteString("    for (var i = 0i32; i < n; i++) {\n")
		builder.WriteString("        const inv = factor * factor;\n")
		builder.WriteString("        const step = combine(a: i, b: inv);\n")
		builder.WriteString("        if (i >= 0i32) {\n")
		builder.WriteString("            acc = acc + step;\n")
		builder.WriteString("        } else {\n")
		builder.WriteString("            dead = dead + 1i32;\n")
		builder.WriteString("        }\n")
		builder.WriteString("    }\n")
		builder.WriteString("    return acc;\n")
		builder.WriteString("}\n\n")
	}

	builder.WriteString("function main() {\n    var total = 0i32;\n")

	for idx := range funcCount {
		idText := strconv.Itoa(idx)

		builder.WriteString("    total += kernel_")
		builder.WriteString(idText)
		builder.WriteString("(n: 64i32, factor: ")
		builder.WriteString(strconv.Itoa(idx + 3))
		builder.WriteString("i32);\n")
	}

	builder.WriteString("}\n")

	return builder.String()
}

func BenchmarkOptimizeLargeModule(b *testing.B) {
	const largeFuncCount = 16

	src := buildLargeOptBenchSource(largeFuncCount)
	mirProg, layouts := buildBenchMIRFromSource(b, "opt_large.tmznr", src)

	b.SetBytes(int64(len(src)))
	b.ReportAllocs()

	for b.Loop() {
		b.StopTimer()

		irMod, irErr := ir.LowerFromMIR(mirProg, layouts)
		if irErr != nil {
			b.Fatalf("ir lower failed: %v", irErr)
		}

		b.StartTimer()

		optErr := ir.Optimize(irMod, ir.OptRelease)
		if optErr != nil {
			b.Fatalf("optimize failed: %v", optErr)
		}
	}
}
