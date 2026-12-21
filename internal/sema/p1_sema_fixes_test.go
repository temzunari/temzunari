package sema_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const codeInvalidLabel = "E0328"

type p1DiagCase struct {
	name     string
	src      string
	wantCode string
}

func analyzeP1Program(t *testing.T, src string, loader sema.ModuleSourceFunc) (*sema.Program, *diag.Bag) {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("p1_case.tmznr", src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	if loader == nil {
		loader = sema.NewFSLoader(".")
	}

	prog, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          loader,
		EntryModulePath: "p1_main",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     true,
		TestMode:        false,
	})
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}

	return prog, bag
}

func runP1DiagCases(t *testing.T, cases []p1DiagCase) {
	t.Helper()

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, bag := analyzeP1Program(t, testCase.src, nil)
			if !hasDiagCode(bag, testCase.wantCode) {
				t.Fatalf("%s: expected %s, got %+v", testCase.name, testCase.wantCode, bag.Diagnostics())
			}
		})
	}
}

func assertDiagWithSecondary(t *testing.T, bag *diag.Bag, wantCode string) {
	t.Helper()

	for _, entry := range bag.Diagnostics() {
		if entry.Code != wantCode {
			continue
		}

		for _, lbl := range entry.Labels {
			if lbl.Style == diag.LabelSecondary && lbl.Span.IsValid() {
				return
			}
		}

		t.Fatalf("diagnostic %s missing valid secondary label: %+v", wantCode, entry)
	}

	t.Fatalf("expected diagnostic %s with secondary label, got %+v", wantCode, bag.Diagnostics())
}

func TestP1BreakContinueOutsideLoopAndClosure(t *testing.T) {
	t.Parallel()

	runP1DiagCases(t, []p1DiagCase{
		{
			name:     "break_inside_labeled_block_without_label",
			src:      "function bad(): Int32 { const x = blk: { break; }; return x; }\n",
			wantCode: codeInvalidLabel,
		},
		{
			name:     "continue_inside_closure_inside_loop",
			src:      "function bad() { for (true) { const f = function () { continue; }; _ = f; } }\n",
			wantCode: codeInvalidLabel,
		},
		{
			name:     "break_inside_closure_inside_loop",
			src:      "function bad() { for (true) { const f = function () { break; }; _ = f; } }\n",
			wantCode: codeInvalidLabel,
		},
	})
}

func TestP1MultiPointerIndexedAssignment(t *testing.T) {
	t.Parallel()

	mismatch := `
function bad(p: [*]Int32) {
    p[0usize] = true;
}
`
	_, bag := analyzeP1Program(t, mismatch, nil)
	assertDiagWithSecondary(t, bag, codeTypeMismatch)

	immutable := `
function bad(p: [*]const Int32) {
    p[0usize] = 1i32;
}
`
	_, bag = analyzeP1Program(t, immutable, nil)
	assertDiagWithSecondary(t, bag, codeImmutableAssign)

	valid := `
function good(p: [*]Int32) {
    p[0usize] = 42i32;
}
`
	_, bag = analyzeP1Program(t, valid, nil)

	if bag.HasErrors() {
		t.Fatalf("expected valid [*]Int32 indexed assignment, got %+v", bag.Diagnostics())
	}
}

func p1TraitSupertraitCases() []p1DiagCase {
	return []p1DiagCase{
		{
			name: "blanket_impl_missing_supertrait_where_bound",
			src: `
trait Base { function base(self: *const Self): Int32; }
trait Sub: Base { function sub(self: *const Self): Int32; }
implement<T> Sub for T {
    function sub(self: *const Self): Int32 { _ = self; return 1i32; }
}
`,
			wantCode: codeConstraintViolation,
		},
		{
			name: "blanket_impl_wrong_type_param_where_bound",
			src: `
trait Base { function base(self: *const Self): Int32; }
trait Sub: Base { function sub(self: *const Self): Int32; }
type Pair<A, B> struct {
    a: A
    b: B
}
implement<T, U> Sub for Pair<T, U> where U: Base {
    function sub(self: *const Self): Int32 { _ = self; return 1i32; }
}
`,
			wantCode: codeConstraintViolation,
		},
		{
			name: "overlapping_const_generic_array_impl",
			src: `
trait Tag { function tag(self: *const Self): Int32; }
implement<T, const N: USize> Tag for [N]T {
    function tag(self: *const Self): Int32 { _ = self; return 1i32; }
}
implement Tag for [4usize]Int32 {
    function tag(self: *const Self): Int32 { _ = self; return 2i32; }
}
`,
			wantCode: codeDuplicateDecl,
		},
	}
}

func p1TraitMethodSignatureCases() []p1DiagCase {
	return []p1DiagCase{
		{
			name: "trait_method_param_name_mismatch",
			src: `
trait Calc { function add(self: *const Self, delta: Int32): Int32; }
type Num struct { v: Int32 }
implement Calc for Num {
    function add(self: *const Self, amount: Int32): Int32 { return self.v + amount; }
}
`,
			wantCode: "E0315",
		},
		{
			name: "trait_method_generic_param_count_mismatch",
			src: `
trait Mapper { function map<U>(self: *const Self, x: U): U; }
type Id struct {}
implement Mapper for Id {
    function map(self: *const Self, x: Int32): Int32 { _ = self; return x; }
}
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "trait_method_const_mismatch",
			src: `
trait ConstEval { const function val(self: Self): Int32; }
type One struct {}
implement ConstEval for One {
    function val(self: Self): Int32 { _ = self; return 1i32; }
}
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "duplicate_method_in_impl_block",
			src: `
type Counter struct { n: Int32 }
implement Counter {
    function inc(self: *Self) { self.n += 1i32; }
    function inc(self: *Self) { self.n += 2i32; }
}
`,
			wantCode: codeDuplicateDecl,
		},
	}
}

func TestP1TraitSupertraitAndSignatureChecks(t *testing.T) {
	t.Parallel()

	runP1DiagCases(t, p1TraitSupertraitCases())
	runP1DiagCases(t, p1TraitMethodSignatureCases())

	validBlanket := `
trait Base { function base(self: *const Self): Int32; }
trait Sub: Base { function sub(self: *const Self): Int32; }
implement<T> Sub for T where T: Base {
    function sub(self: *const Self): Int32 { return self.base(); }
}
`
	_, bag := analyzeP1Program(t, validBlanket, nil)

	if bag.HasErrors() {
		t.Fatalf("expected valid blanket impl with where T: Base, got %+v", bag.Diagnostics())
	}
}

func TestP1DynTraitSupertraitAndEmptyMethod(t *testing.T) {
	t.Parallel()

	badSuperEmptySub := `
trait NonDynSuper {
    function make(): Self;
}
trait EmptySub: NonDynSuper {}
function bad(x: *const dyn EmptySub) { _ = x; }
`
	_, bag := analyzeP1Program(t, badSuperEmptySub, nil)

	if !hasDiagCode(bag, "E0343") {
		t.Fatalf("expected E0343 for *const dyn EmptySub with non-dyn supertrait, got %+v", bag.Diagnostics())
	}
}

func TestP1DynTraitGenericAssocCoercion(t *testing.T) {
	t.Parallel()

	genericAssocCoerce := `
trait Source {
    type Item;
    function next(self: *Self): Self.Item;
}
type Boxed<T> struct { public val: T }
implement<T> Source for Boxed<T> {
    type Item = T;
    function next(self: *Self): T { return self.val; }
}
function take_i32(s: *dyn Source<Item = Int32>): Int32 { return s.next(); }
function ok(): Int32 {
    var b = Boxed<Int32>(val: 7i32);
    return take_i32(s: &b);
}
`
	_, bag := analyzeP1Program(t, genericAssocCoerce, nil)

	if bag.HasErrors() {
		t.Fatalf("expected generic impl assoc coercion to pass, got %+v", bag.Diagnostics())
	}

	wrongAssocCoerce := `
trait Source {
    type Item;
    function next(self: *Self): Self.Item;
}
type Boxed<T> struct { public val: T }
implement<T> Source for Boxed<T> {
    type Item = T;
    function next(self: *Self): T { return self.val; }
}
function take_bool(s: *dyn Source<Item = Bool>): Bool { return s.next(); }
function bad(): Bool {
    var b = Boxed<Int32>(val: 7i32);
    return take_bool(s: &b);
}
`
	_, bag = analyzeP1Program(t, wrongAssocCoerce, nil)

	if !hasDiagCode(bag, codeTypeMismatch) {
		t.Fatalf("expected E0307 for mismatched generic assoc type in dyn coercion, got %+v", bag.Diagnostics())
	}
}

func TestP1CrossModuleDefaultMethodPreservesImplTypeArgs(t *testing.T) {
	t.Parallel()

	loader := func(modPath string) (string, string, bool, error) {
		if modPath == "dep" {
			return "dep.tmznr", `
public trait Producer<U> {
    function produce(self: *const Self): U;
    function produce_again(self: *const Self): U {
        return self.produce();
    }
}
`, true, nil
		}

		return sema.NewFSLoader(".")(modPath)
	}

	src := `
import dep;

type Holder<T> struct {
    public item: T
}

implement<T> dep.Producer<T> for Holder<T> {
    function produce(self: *const Self): T {
        return self.item;
    }
}

function use_holder(): Int32 {
    const h = Holder<Int32>(item: 9i32);
    return h.produce_again();
}
`
	_, bag := analyzeP1Program(t, src, loader)

	if bag.HasErrors() {
		t.Fatalf("expected cross-module default trait method to preserve impl type args, got %+v", bag.Diagnostics())
	}
}

func TestP1PartialOrdBindingAndDispatch(t *testing.T) {
	t.Parallel()

	valid := `
type Score struct {
    public n: Int32
    public valid: Bool
}
implement PartialEq for Score {
    function eq(a: Score, b: Score): Bool { return a.valid && b.valid && a.n == b.n; }
}
implement PartialOrd for Score {
    function partial_compare(a: Score, b: Score): Option<Ordering> {
        if (!a.valid || !b.valid) { return Option<Ordering>.None; }
        if (a.n < b.n) { return Option<Ordering>.Some(value: Ordering.Less); }
        if (a.n > b.n) { return Option<Ordering>.Some(value: Ordering.Greater); }
        return Option<Ordering>.Some(value: Ordering.Equal);
    }
}
function check_cmp(x: Score, y: Score): Bool {
    const direct: Option<Ordering> = PartialOrd.partial_compare(a: x, b: y);
    const via_op = x < y && x <= y && y > x && y >= x;
    return switch (direct) {
        case .Some(value: _): via_op,
        case .None: false,
    };
}
`
	prog, bag := analyzeP1Program(t, valid, nil)

	if bag.HasErrors() {
		t.Fatalf("expected PartialOrd direct call and operator dispatch to succeed, got %+v", bag.Diagnostics())
	}

	entry := prog.EntryModule()
	if entry == nil || len(entry.Info.TraitOps) < 4 {
		t.Fatalf("expected at least 4 PartialOrd TraitOps recorded, got %d", len(entry.Info.TraitOps))
	}

	for _, op := range entry.Info.TraitOps {
		if op.Trait == prog.BuiltinTraits.PartialOrd && op.MethodName != "partial_compare" {
			t.Fatalf("unexpected PartialOrd method name: %q", op.MethodName)
		}
	}
}

func TestP1PartialOrdWrongReturnRejected(t *testing.T) {
	t.Parallel()

	wrongRet := `
type Bad struct { public n: Int32 }
implement PartialEq for Bad {
    function eq(a: Bad, b: Bad): Bool { return a.n == b.n; }
}
implement PartialOrd for Bad {
    function partial_compare(a: Bad, b: Bad): Int32 { _ = a; _ = b; return 0i32; }
}
`
	_, bag := analyzeP1Program(t, wrongRet, nil)

	if !hasDiagCode(bag, codeTypeMismatch) {
		t.Fatalf("expected E0307 for wrong PartialOrd.partial_compare return type, got %+v", bag.Diagnostics())
	}
}

func TestP1SendSyncVisitedPairBug(t *testing.T) {
	t.Parallel()

	src := `
import std.thread;

type SyncOnly struct {
    raw: *Int32
}

implement Sync for SyncOnly {}

type Mixed struct {
    shared_slice: []const SyncOnly
    owned: SyncOnly
}

function worker(arg: USize) { _ = arg; }

function bad(m: Mixed) {
    _ = thread.spawn_send<Mixed>(entry: worker, arg: 0usize, proof: m);
}
`
	_, bag := analyzeP1Program(t, src, nil)

	if !hasDiagCode(bag, codeConstraintViolation) {
		t.Fatalf("expected E0319: Sync && !Send type must not falsely pass Send via visited cache, got %+v",
			bag.Diagnostics())
	}
}

func TestP1ConstGenericsAndStructCtorInference(t *testing.T) {
	t.Parallel()

	runP1DiagCases(t, []p1DiagCase{
		{
			name: "type_passed_to_const_param",
			src: `
type Buf<T, const N: USize> struct { data: [N]T }
function bad(b: Buf<Int32, Int32>) { _ = b; }
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "const_passed_to_type_param",
			src: `
type Buf<T, const N: USize> struct { data: [N]T }
function bad(b: Buf<4usize, 4usize>) { _ = b; }
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "wrong_int_width_const_generic_arg",
			src: `
type Buf<T, const N: USize> struct { data: [N]T }
function bad(b: Buf<Int32, 4u8>) { _ = b; }
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "uninferred_generic_struct_ctor",
			src: `
type Phantom<T> struct { public tag: Int32 }
function bad() {
    const p = Phantom(tag: 1i32);
    _ = p;
}
`,
			wantCode: "E0318",
		},
	})
}

func p1PatternCases() []p1DiagCase {
	return []p1DiagCase{
		{
			name: "duplicate_binding_in_struct_pattern",
			src: `
type Point struct {
    public x: Int32
    public y: Int32
}
function bad(p: Point): Int32 {
    return switch (p) {
        case Point(x: a, y: a): a,
    };
}
`,
			wantCode: codeDuplicateDecl,
		},
		{
			name: "fixed_array_slice_pattern_wrong_exact_len",
			src: `
function bad(arr: [3usize]Int32): Int32 {
    return switch (arr) {
        case [a, b]: a + b,
        default: 0i32,
    };
}
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "fixed_array_slice_pattern_rest_exceeds_len",
			src: `
function bad(arr: [2usize]Int32): Int32 {
    return switch (arr) {
        case [a, b, c, ..]: a + b + c,
        default: 0i32,
    };
}
`,
			wantCode: codeTypeMismatch,
		},
	}
}

func p1ForInAndFallibleCases() []p1DiagCase {
	return []p1DiagCase{
		{
			name: "for_in_bad_next_signature",
			src: `
type BadIter struct { public n: Int32 }
implement BadIter {
    function next(self: *Self, extra: Int32): Option<Int32> {
        _ = self;
        _ = extra;
        return Option<Int32>.None;
    }
}
function bad(it: BadIter) { for (const x in it) { _ = x; } }
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "for_in_fake_local_option_rejected",
			src: `
type FakeOpt<T> enum { Some(value: T) None }
type FakeIter struct { public n: Int32 }
implement FakeIter {
    function next(self: *Self): FakeOpt<Int32> { _ = self; return FakeOpt<Int32>.None; }
}
function bad(it: FakeIter) { for (const x in it) { _ = x; } }
`,
			wantCode: codeTypeMismatch,
		},
		{
			name: "try_operator_on_local_fake_result_rejected",
			src: `
type Result<T, E> enum { Ok(value: T) Err(error: E) }
function bad(r: Result<Int32, Int32>): Result<Int32, Int32> {
    const v = r?;
    return Result<Int32, Int32>.Ok(value: v);
}
`,
			wantCode: "E0329",
		},
		{
			name: "errdefer_in_non_fallible_function_rejected",
			src: `
function cleanup() {}
function bad(): Int32 {
    errdefer cleanup();
    return 1i32;
}
`,
			wantCode: codeInvalidReturn,
		},
	}
}

func TestP1PatternsForInOriginAndErrdefer(t *testing.T) {
	t.Parallel()

	runP1DiagCases(t, p1PatternCases())
	runP1DiagCases(t, p1ForInAndFallibleCases())
}

func TestP1SwitchExprRecordsDynCoercions(t *testing.T) {
	t.Parallel()

	switchDyn := `
trait Show { function show(self: *const Self): Int32; }
type Dog struct { public v: Int32 }
type Cat struct { public v: Int32 }
implement Show for Dog { function show(self: *const Self): Int32 { return self.v; } }
implement Show for Cat { function show(self: *const Self): Int32 { return self.v; } }

function pick(flag: Bool, d: Dog, c: Cat): Int32 {
    const s: *const dyn Show = switch (flag) {
        case true: &d,
        case false: &c,
    };
    return s.show();
}
`
	prog, bag := analyzeP1Program(t, switchDyn, nil)

	if bag.HasErrors() {
		t.Fatalf("expected switch dyn coercion to succeed, got %+v", bag.Diagnostics())
	}

	if len(prog.EntryModule().Info.DynCoercions) < 2 {
		t.Fatalf("expected DynCoercions recorded for both switch arms, got %d",
			len(prog.EntryModule().Info.DynCoercions))
	}
}

const p1NestedStaticAndMacroSrc = `
const FLAG: Bool = true;

macro emit_inner() {
    return quote {
        static if (FLAG) {
            const inner_ok: Int32 = 10i32;
            _ = inner_ok;
        }
    };
}

macro emit_outer() {
    return quote {
        emit_inner!();
    };
}

function test_nested(cond: Bool, n: Int32): Int32 {
    emit_outer!();

    if (!cond) {
        return 0i32;
    } else if (cond) {
        static if (FLAG) {
            const x: Int32 = 1i32;
            _ = x;
        }
    }

    switch (n) {
    case 1i32:
        static if (FLAG) {
            const y: Int32 = 2i32;
            _ = y;
        }
    default:
        defer {
            static if (FLAG) {
                const z: Int32 = 3i32;
                _ = z;
            }
        }
    }

    const cl = function (): Int32 {
        static if (FLAG) {
            return 42i32;
        } else {
            return 0i32;
        }
    };

    return cl();
}
`

func TestP1NestedStaticAndMacroFixpoint(t *testing.T) {
	t.Parallel()

	_, bag := analyzeP1Program(t, p1NestedStaticAndMacroSrc, nil)

	if bag.HasErrors() {
		t.Fatalf("expected nested static if and multi-pass macro expansion to succeed, got %+v", bag.Diagnostics())
	}
}

func p1MultispanCases() []p1DiagCase {
	return []p1DiagCase{
		{
			name:     "type_mismatch_binding_init",
			src:      "function f() { const x: Int32 = true; _ = x; }\n",
			wantCode: codeTypeMismatch,
		},
		{
			name:     "type_mismatch_return",
			src:      "function f(): Int32 { return true; }\n",
			wantCode: codeTypeMismatch,
		},
		{
			name:     "type_mismatch_assign",
			src:      "function f() { var x: Int32 = 1i32; x = true; }\n",
			wantCode: codeTypeMismatch,
		},
		{
			name:     "type_mismatch_call_arg",
			src:      "function g(val: Int32) { _ = val; }\nfunction f() { g(val: true); }\n",
			wantCode: codeTypeMismatch,
		},
		{
			name:     "immutable_assign_const",
			src:      "function f() { const x = 1i32; x = 2i32; }\n",
			wantCode: codeImmutableAssign,
		},
		{
			name:     "immutable_assign_param",
			src:      "function f(x: Int32) { x = 2i32; }\n",
			wantCode: codeImmutableAssign,
		},
		{
			name:     "wrong_arg_count",
			src:      "function g(a: Int32, b: Int32) { _ = a; _ = b; }\nfunction f() { g(a: 1i32); }\n",
			wantCode: "E0311",
		},
		{
			name:     "arg_label_mismatch",
			src:      "function g(val: Int32) { _ = val; }\nfunction f() { g(wrong: 1i32); }\n",
			wantCode: "E0315",
		},
		{
			name:     "missing_arg_label",
			src:      "function g(val: Int32) { _ = val; }\nfunction f() { g(1i32); }\n",
			wantCode: "E0106",
		},
		{
			name:     "errdefer_non_fallible",
			src:      "function cleanup() {}\nfunction f(): Int32 { errdefer cleanup(); return 0i32; }\n",
			wantCode: codeInvalidReturn,
		},
	}
}

func TestP1MultispanSecondaryLabels(t *testing.T) {
	t.Parallel()

	for _, testCase := range p1MultispanCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, bag := analyzeP1Program(t, testCase.src, nil)
			assertDiagWithSecondary(t, bag, testCase.wantCode)

			for _, entry := range bag.Diagnostics() {
				if entry.Code == testCase.wantCode && strings.TrimSpace(entry.Message) == "" {
					t.Fatalf("empty message for %s", testCase.name)
				}
			}
		})
	}
}
