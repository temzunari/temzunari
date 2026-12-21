package sema_test

import (
	"math"
	"testing"

	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/target"
)

type diagTestCase struct {
	name     string
	src      string
	wantCode string
}

func runDiagCases(t *testing.T, cases []diagTestCase) {
	t.Helper()

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, _, bag := analyzeSource(t, testCase.name+".tmznr", testCase.src, sema.Options{
				Loader:          nil,
				EntryModulePath: "",
				RequireMain:     false,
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

func TestTypeCheckOperatorsAndConversions(t *testing.T) {
	t.Parallel()

	src := `function check_all(flag: Bool, a: Int32, b: Int32, port: UInt16, raw: []Byte): Int32 {
    var ro: []const Byte = raw;
    var _ro2: []const UInt8 = ro;
    var byteVal: Byte = 255u8;
    var u8Val: UInt8 = byteVal;

    var sum = a + b - a * b / 2i32 % 3i32;
    const bits = (a & b) | (a ^ b) | (~a) | (+b) | (-a);
    const shifted = (a << 1i32) >> 1i32;
    const cmp = (a < b) && (a <= b) || (a > b) || (a >= b) || (a == b) || (a != b) || (!flag == false);
    const wide = UInt32(value: port) + UInt32(value: u8Val);

    if (cmp && wide > 0u32) {
        sum += shifted;
        sum -= 1i32;
        sum++;
        sum--;
    }

    return sum + bits;
}
`

	_ = analyzeClean(t, "ops.tmznr", src, sema.Options{
		Loader:          nil,
		EntryModulePath: "",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
}

func TestTypeCheckNegatedSignedMinLiterals(t *testing.T) {
	t.Parallel()

	src := `function mins() {
    const _a = -128i8;
    const _b = -32768i16;
    const _c = -2147483648i32;
    const _d = -9223372036854775808i64;
    const _e = -42i32;
}
`

	program := analyzeClean(t, "mins.tmznr", src, sema.Options{
		Loader:          nil,
		EntryModulePath: "",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})

	entry := program.EntryModule()
	if len(entry.Info.NegIntLits) != 5 {
		t.Fatalf("len(NegIntLits) = %d, want 5", len(entry.Info.NegIntLits))
	}

	got := make(map[int64]bool, len(entry.Info.NegIntLits))
	for _, value := range entry.Info.NegIntLits {
		got[value] = true
	}

	wants := []int64{math.MinInt8, math.MinInt16, math.MinInt32, math.MinInt64, -42}
	for _, want := range wants {
		if !got[want] {
			t.Fatalf("missing folded negative literal %d in %v", want, got)
		}
	}
}

func TestTypeCheckOperatorAndAssignDiagnostics(t *testing.T) {
	t.Parallel()

	runDiagCases(t, []diagTestCase{
		{
			name:     "unsigned negation rejected",
			src:      "function f() { const x = -1u32; }\n",
			wantCode: codeInvalidOperator,
		},
		{
			name:     "mismatched integer binary operands",
			src:      "function f() { const x = 1i32 + 2i64; }\n",
			wantCode: codeTypeMismatch,
		},
		{
			name:     "non-string slice equality rejected",
			src:      "function f(a: []const Int32, b: []const Int32): Bool { return a == b; }\n",
			wantCode: codeSliceComparison,
		},
		{
			name:     "const slice to mutable slice rejected",
			src:      "function f(s: []const Byte) { var m: []Byte = s; }\n",
			wantCode: codeTypeMismatch,
		},
		{
			name:     "assign to const rejected",
			src:      "function f() { const c: Int32 = 1i32; c = 2i32; }\n",
			wantCode: codeImmutableAssign,
		},
		{
			name:     "assign to parameter rejected",
			src:      "function f(x: Int32) { x = 2i32; }\n",
			wantCode: codeImmutableAssign,
		},
		{
			name:     "inc non-integer rejected",
			src:      "function f() { var flag = true; flag++; }\n",
			wantCode: codeInvalidOperator,
		},
		{
			name:     "undefined identifier",
			src:      "function f() { const x = nope; }\n",
			wantCode: codeUndefinedSymbol,
		},
	})
}

func TestTypeCheckCallAndGenericDiagnostics(t *testing.T) {
	t.Parallel()

	runDiagCases(t, []diagTestCase{
		{
			name: "named arg label order mismatch",
			src: "function add(a: Int32, b: Int32): Int32 { return a + b; }\n" +
				"function f() { const v = add(b: 1i32, a: 2i32); }\n",
			wantCode: codeArgLabelMismatch,
		},
		{
			name:     "wrong argument count",
			src:      "function add(a: Int32, b: Int32): Int32 { return a + b; }\nfunction f() { const x = add(a: 1i32); }\n",
			wantCode: codeWrongArgCount,
		},
		{
			name:     "not callable expression",
			src:      "function f() { const x = 1i32; const y = x(); }\n",
			wantCode: codeNotCallable,
		},
		{
			name:     "generic conflicting type inference",
			src:      "function same<T>(a: T, b: T): T { return a; }\nfunction f() { const x = same(a: 1i32, b: 2u32); }\n",
			wantCode: codeConflictingTypeInfer,
		},
		{
			name:     "generic cannot infer unused type param",
			src:      "function phantom<T>() {}\nfunction f() { phantom(); }\n",
			wantCode: codeCannotInferTypeParam,
		},
		{
			name: "fmt.write rejects non-Display struct value",
			src: "import std.fmt;\nimport std.io;\ntype NoDisplay struct { x: Int32 }\n" +
				"function main() {\n" +
				"    const out = io.stdout();\n" +
				"    fmt.write(to: out, format: \"{}\", value: NoDisplay(x: 1i32));\n" +
				"}\n",
			wantCode: codeConstraintViolation,
		},
		{
			name: "fmt.write rejects struct value",
			src: "import std.fmt;\nimport std.io;\ntype Pair struct { a: Int32 }\n" +
				"function main() {\n" +
				"    const out = io.stdout();\n" +
				"    const p = Pair(a: 1i32);\n" +
				"    fmt.write(to: out, format: \"{}\", value: p);\n" +
				"}\n",
			wantCode: codeConstraintViolation,
		},
	})
}

func TestTypeCheckControlFlowAndCycleDiagnostics(t *testing.T) {
	t.Parallel()

	runDiagCases(t, []diagTestCase{
		{
			name:     "non-bool if condition",
			src:      "function f() { if (1i32) {} }\n",
			wantCode: codeNonBoolCondition,
		},
		{
			name:     "non-bool for condition",
			src:      "function f() { for (var n = 0i32; n; n++) {} }\n",
			wantCode: codeNonBoolCondition,
		},
		{
			name:     "void value use rejected",
			src:      "function g() {}\nfunction f() { const x = g(); }\n",
			wantCode: codeVoidValueUse,
		},
		{
			name:     "return value in void function",
			src:      "function f() { return 1i32; }\n",
			wantCode: codeInvalidReturn,
		},
		{
			name:     "bare return in value function",
			src:      "function f(): Int32 { return; }\n",
			wantCode: codeInvalidReturn,
		},
		{
			name:     "missing return on branch",
			src:      "function f(b: Bool): Int32 { if (b) { return 1i32; } }\n",
			wantCode: codeMissingReturn,
		},
		{
			name:     "recursive struct value cycle",
			src:      "type Node struct { next: Node }\n",
			wantCode: codeRecursiveType,
		},
		{
			name:     "cyclic type alias",
			src:      "type A B\ntype B A\n",
			wantCode: codeRecursiveType,
		},
		{
			name:     "cyclic global initialization",
			src:      "const a = b;\nconst b = a;\n",
			wantCode: codeRecursiveType,
		},
	})
}

func TestTypeCheckReturnReachabilityAndStructMutation(t *testing.T) {
	t.Parallel()

	src := `type Box struct {
    value: Int32
    children: []Box
}

function choose(flag: Bool): Int32 {
    if (flag) {
        return 1i32;
    } else {
        return 2i32;
    }
}

function spin(): Int32 {
    for {
        return 0i32;
    }
}

function mutate() {
    var b = Box(value: 10i32, children: b_empty());
    b.value = 20i32;
    b.value += 5i32;
    b.value++;
}

function b_empty(): []Box {
    var empty: []Box;
    return empty;
}

const forward_ref = target_val + 1i32;
const target_val = 41i32;
`

	_ = analyzeClean(t, "reach.tmznr", src, sema.Options{
		Loader:          nil,
		EntryModulePath: "",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
}

func TestTypeCheckRecoveryOnMalformedAST(t *testing.T) {
	t.Parallel()

	src := `function broken(x: Int32): Int32 {
    const y = 1 + ;
    const z = missing_var;
    return x;
}
`

	_, program, bag := analyzeSource(t, "broken.tmznr", src, sema.Options{
		Loader:          nil,
		EntryModulePath: "",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})

	if program == nil {
		t.Fatal("expected non-nil Program even with syntax/semantic errors")
	}

	if !hasDiagCode(bag, codeUndefinedSymbol) {
		t.Fatalf(
			"expected semantic error %s after syntax recovery, got %+v",
			codeUndefinedSymbol,
			bag.Diagnostics(),
		)
	}
}
