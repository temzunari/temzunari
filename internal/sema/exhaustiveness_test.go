package sema_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
)

func diagMessagesWithCode(bag *diag.Bag, code string) []string {
	var out []string

	for _, item := range bag.Diagnostics() {
		if item.Code == code {
			out = append(out, item.Message)
		}
	}

	return out
}

func TestMarangetNestedTupleEnumExhaustive(t *testing.T) {
	t.Parallel()

	src := `
function classify(pair: (Option<Bool>, Bool)): Int32 {
    return switch (pair) {
        case (.Some(true), true): 1i32,
        case (.Some(true), false): 2i32,
        case (.Some(false), _): 3i32,
        case (.None, _): 4i32,
    };
}
`

	bag := analyzeWave5Snippet(t, src)
	if bag.HasErrors() {
		t.Fatalf("expected exhaustive nested tuple+enum switch, got errors: %+v", bag.Diagnostics())
	}

	if bag.WarningCount() != 0 {
		t.Fatalf("expected 0 warnings, got %+v", bag.Diagnostics())
	}
}

func TestMarangetNestedTupleMissingWitness(t *testing.T) {
	t.Parallel()

	src := `
function classify(pair: (Option<Bool>, Bool)): Int32 {
    return switch (pair) {
        case (.Some(true), true): 1i32,
        case (.Some(false), _): 2i32,
        case (.None, _): 3i32,
    };
}
`

	bag := analyzeWave5Snippet(t, src)
	if !hasDiagCode(bag, "E0326") {
		t.Fatalf("expected E0326 non-exhaustive switch, got %+v", bag.Diagnostics())
	}

	msgs := diagMessagesWithCode(bag, "E0326")
	if len(msgs) == 0 || !strings.Contains(msgs[0], "Option.Some(true)") || !strings.Contains(msgs[0], "false") {
		t.Fatalf("expected witness mentioning Option.Some(true) and false, got %v", msgs)
	}
}

func TestMarangetByteRangeExhaustiveAndGap(t *testing.T) {
	t.Parallel()

	exhaustiveSrc := `
function classify(b: Byte): Int32 {
    return switch (b) {
        case 0u8..=127u8: 0i32,
        case 128u8..=255u8: 1i32,
    };
}
`
	if bag := analyzeWave5Snippet(t, exhaustiveSrc); bag.HasErrors() || bag.WarningCount() != 0 {
		t.Fatalf("expected exhaustive Byte range switch with 0 warnings, got %+v", bag.Diagnostics())
	}

	gapSrc := `
function classify(b: Byte): Int32 {
    return switch (b) {
        case 0u8..=100u8: 0i32,
        case 150u8..=255u8: 1i32,
    };
}
`

	gapBag := analyzeWave5Snippet(t, gapSrc)
	if !hasDiagCode(gapBag, "E0326") {
		t.Fatalf("expected E0326 for missing byte range 101..=149, got %+v", gapBag.Diagnostics())
	}

	msgs := diagMessagesWithCode(gapBag, "E0326")
	if len(msgs) == 0 || !strings.Contains(msgs[0], "101..=149") {
		t.Fatalf("expected missing witness 101..=149, got %v", msgs)
	}
}

func TestMarangetUnreachableArmWarnings(t *testing.T) {
	t.Parallel()

	src := `
function classify(b: Byte): Int32 {
    return switch (b) {
        case 0u8..=100u8: 0i32,
        case 50u8..=80u8: 1i32,
        case 101u8..=255u8: 2i32,
        default: 3i32,
    };
}
`

	bag := analyzeWave5Snippet(t, src)
	if bag.HasErrors() {
		t.Fatalf("unreachable arms should warn (not error), got %+v", bag.Diagnostics())
	}

	warnings := diagMessagesWithCode(bag, "W0301")
	if len(warnings) != 2 {
		t.Fatalf("expected 2 W0301 warnings (overlapping range + redundant default), got %d: %v", len(warnings), warnings)
	}
}

func TestMarangetGuardDoesNotSatisfyExhaustiveness(t *testing.T) {
	t.Parallel()

	src := `
function classify(opt: Option<Int32>): Int32 {
    return switch (opt) {
        case .Some(x) if x > 0i32: x,
        case .None: 0i32,
    };
}
`

	bag := analyzeWave5Snippet(t, src)
	if !hasDiagCode(bag, "E0326") {
		t.Fatalf("guarded arm must not satisfy exhaustiveness, got %+v", bag.Diagnostics())
	}
}

func TestMarangetStructAndSliceExhaustiveness(t *testing.T) {
	t.Parallel()

	src := `
type Flags struct {
    a: Bool
    b: Bool
}

function f(fl: Flags): Int32 {
    return switch (fl) {
        case Flags(a: true, b: true): 1i32,
        case Flags(a: true, b: false): 2i32,
        case Flags(a: false, b: _): 3i32,
    };
}

function g(xs: []const Int32): Int32 {
    return switch (xs) {
        case []: 0i32,
        case [_, ..]: 1i32,
    };
}
`

	bag := analyzeWave5Snippet(t, src)
	if bag.HasErrors() || bag.WarningCount() != 0 {
		t.Fatalf("expected exhaustive struct and slice switches, got %+v", bag.Diagnostics())
	}
}
