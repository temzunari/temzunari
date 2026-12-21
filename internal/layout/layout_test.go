package layout_test

import (
	"errors"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func analyzeLayoutSource(t *testing.T, src string) *sema.Program {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("layout_test.tmznr", src)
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
		Loader:          nil,
		EntryModulePath: "main",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        false,
	})
	if err != nil {
		t.Fatalf("analyze failed: %v", err)
	}

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %v", bag.Diagnostics())
	}

	return prog
}

func mustLayoutNamed(t *testing.T, entry *sema.Module, engine *layout.Engine, name string) *layout.TypeLayout {
	t.Helper()

	sym, found := entry.Scope.LookupLocal(name)
	if !found {
		t.Fatalf("missing %s symbol", name)
	}

	res, err := engine.LayoutOf(sym.Type)
	if err != nil {
		t.Fatalf("%s LayoutOf failed: %v", name, err)
	}

	return res
}

func TestLayoutPrimitivesAndSlices(t *testing.T) {
	t.Parallel()

	types := sema.NewTypeTable()
	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	cases := []struct {
		name      string
		typ       *sema.Type
		wantSize  uint64
		wantAlign uint64
	}{
		{name: "Void", typ: types.Void(), wantSize: 0, wantAlign: 1},
		{name: "Bool", typ: types.Bool(), wantSize: 1, wantAlign: 1},
		{name: "Int8", typ: types.Int(sema.Int8), wantSize: 1, wantAlign: 1},
		{name: "UInt16", typ: types.Int(sema.UInt16), wantSize: 2, wantAlign: 2},
		{name: "Int32", typ: types.Int(sema.Int32), wantSize: 4, wantAlign: 4},
		{name: "UInt64", typ: types.Int(sema.UInt64), wantSize: 8, wantAlign: 8},
		{name: "USize", typ: types.Int(sema.USize), wantSize: 8, wantAlign: 8},
		{name: "Float32", typ: types.Float(sema.Float32), wantSize: 4, wantAlign: 4},
		{name: "Float64", typ: types.Float(sema.Float64), wantSize: 8, wantAlign: 8},
		{name: "ConstBytes", typ: types.ConstBytes(), wantSize: 16, wantAlign: 8},
		{name: "Ptr", typ: types.Pointer(types.Int(sema.Int32), false), wantSize: 8, wantAlign: 8},
		{name: "Array4xI32", typ: types.Array(types.Int(sema.Int32), 4), wantSize: 16, wantAlign: 4},
	}

	for _, testCase := range cases {
		got, err := engine.LayoutOf(testCase.typ)
		if err != nil {
			t.Fatalf("%s: LayoutOf failed: %v", testCase.name, err)
		}

		if got.Size != testCase.wantSize || got.Align != testCase.wantAlign {
			t.Fatalf(
				"%s: got (size=%d, align=%d), want (size=%d, align=%d)",
				testCase.name,
				got.Size,
				got.Align,
				testCase.wantSize,
				testCase.wantAlign,
			)
		}
	}
}

func TestStructAutoPackAndCLayout(t *testing.T) {
	t.Parallel()

	src := `
type AutoPacked struct {
    a: UInt8
    b: UInt64
    c: UInt8
}

@layout(c)
type CCompatible struct {
    a: UInt8
    b: UInt64
    c: UInt8
}
`

	prog := analyzeLayoutSource(t, src)
	entry := prog.EntryModule()
	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	autoLayout := mustLayoutNamed(t, entry, engine, "AutoPacked")
	if autoLayout.IsCLayout || autoLayout.Size != 16 || autoLayout.Align != 8 {
		t.Fatalf("AutoPacked got (c=%v, size=%d, align=%d), want (false, 16, 8)",
			autoLayout.IsCLayout, autoLayout.Size, autoLayout.Align)
	}

	assertFieldOffset(t, autoLayout, "b", 0)
	assertFieldOffset(t, autoLayout, "a", 8)
	assertFieldOffset(t, autoLayout, "c", 9)

	cLayout := mustLayoutNamed(t, entry, engine, "CCompatible")
	if !cLayout.IsCLayout || cLayout.Size != 24 || cLayout.Align != 8 {
		t.Fatalf("CCompatible got (c=%v, size=%d, align=%d), want (true, 24, 8)",
			cLayout.IsCLayout, cLayout.Size, cLayout.Align)
	}

	assertFieldOffset(t, cLayout, "a", 0)
	assertFieldOffset(t, cLayout, "b", 8)
	assertFieldOffset(t, cLayout, "c", 16)
}

func TestEnumAndDistinctLayout(t *testing.T) {
	t.Parallel()

	src := `
type Port UInt16;

type Message enum {
    Empty
    Byte(v: UInt8)
    Wide(x: UInt64, tag: UInt8)
}
`

	prog := analyzeLayoutSource(t, src)
	entry := prog.EntryModule()
	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	portLayout := mustLayoutNamed(t, entry, engine, "Port")
	if portLayout.Size != 2 || portLayout.Align != 2 {
		t.Fatalf("Port got (size=%d, align=%d), want (2, 2)", portLayout.Size, portLayout.Align)
	}

	msgLayout := mustLayoutNamed(t, entry, engine, "Message")
	if msgLayout.TagSize != 1 || msgLayout.PayloadOffset != 8 || msgLayout.Align != 8 || msgLayout.Size != 24 {
		t.Fatalf(
			"Message got (tag=%d, payloadOffset=%d, align=%d, size=%d), want (1, 8, 8, 24)",
			msgLayout.TagSize,
			msgLayout.PayloadOffset,
			msgLayout.Align,
			msgLayout.Size,
		)
	}
}

func assertFieldOffset(t *testing.T, typeLayout *layout.TypeLayout, name string, want uint64) {
	t.Helper()

	field, ok := typeLayout.FieldByName(name)
	if !ok {
		t.Fatalf("field %q not found", name)
	}

	if field.Offset != want {
		t.Fatalf("field %q offset = %d, want %d", name, field.Offset, want)
	}
}

const enumReprAlignSource = `
@repr("C")
type CUnit enum {
    Alpha
    Beta
}

@repr("C")
type CPayload enum {
    Empty
    Pair(a: UInt8, b: UInt64)
}

@repr("u16")
type U16Enum enum {
    One
    Two
}

@align(64usize)
type AlignedEnum enum {
    A
    B
}

@repr("C")
@repr("u8")
@align(16usize)
type CByteAligned enum {
    X
    Y
}
`

func TestEnumReprAndAlignLayouts(t *testing.T) {
	t.Parallel()

	prog := analyzeLayoutSource(t, enumReprAlignSource)
	entry := prog.EntryModule()
	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	enumChecks := []struct {
		name        string
		wantCLayout bool
		wantTagSize uint64
		wantPayload uint64
		wantAlign   uint64
		wantSize    uint64
	}{
		{name: "CUnit", wantCLayout: true, wantTagSize: 4, wantPayload: 4, wantAlign: 4, wantSize: 4},
		{name: "CPayload", wantCLayout: true, wantTagSize: 4, wantPayload: 8, wantAlign: 8, wantSize: 24},
		{name: "U16Enum", wantCLayout: false, wantTagSize: 2, wantPayload: 2, wantAlign: 2, wantSize: 2},
		{name: "AlignedEnum", wantCLayout: false, wantTagSize: 1, wantPayload: 1, wantAlign: 64, wantSize: 64},
		{name: "CByteAligned", wantCLayout: true, wantTagSize: 1, wantPayload: 1, wantAlign: 16, wantSize: 16},
	}

	for _, check := range enumChecks {
		got := mustLayoutNamed(t, entry, engine, check.name)
		if got.IsCLayout != check.wantCLayout ||
			got.TagSize != check.wantTagSize ||
			got.PayloadOffset != check.wantPayload ||
			got.Align != check.wantAlign ||
			got.Size != check.wantSize {
			t.Fatalf(
				"%s got (c=%v tag=%d payload=%d align=%d size=%d), want (c=%v tag=%d payload=%d align=%d size=%d)",
				check.name,
				got.IsCLayout, got.TagSize, got.PayloadOffset, got.Align, got.Size,
				check.wantCLayout, check.wantTagSize, check.wantPayload, check.wantAlign, check.wantSize,
			)
		}
	}

	// Declaration order preserved in C-layout enum variant payload: a at 0, b at 8.
	cPayload := mustLayoutNamed(t, entry, engine, "CPayload")
	assertCPayloadVariantOrder(t, cPayload)
}

func assertCPayloadVariantOrder(t *testing.T, cPayload *layout.TypeLayout) {
	t.Helper()

	pairFields := cPayload.Variants[1].Fields
	if len(pairFields) != 2 || pairFields[0].Name != "a" || pairFields[0].Offset != 0 ||
		pairFields[1].Name != "b" || pairFields[1].Offset != 8 {
		t.Fatalf("CPayload.Pair unexpected C field order/offsets: %+v", pairFields)
	}
}

func TestInvalidLayoutAttributesRejected(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
		typ  string
	}{
		{name: "struct_align_zero", src: "@align(0usize)\ntype S struct { x: UInt8 }\n", typ: "S"},
		{name: "struct_align_non_pow2", src: "@align(3usize)\ntype S struct { x: UInt8 }\n", typ: "S"},
		{name: "struct_align_too_large", src: "@align(1073741824usize)\ntype S struct { x: UInt8 }\n", typ: "S"},
		{name: "struct_align_string_arg", src: "@align(\"16\")\ntype S struct { x: UInt8 }\n", typ: "S"},
		{name: "struct_align_missing_arg", src: "@align\ntype S struct { x: UInt8 }\n", typ: "S"},
		{name: "struct_align_negative", src: "@align(-8i32)\ntype S struct { x: UInt8 }\n", typ: "S"},
		{name: "struct_repr_unsupported", src: "@repr(\"rust\")\ntype S struct { x: UInt8 }\n", typ: "S"},
		{name: "enum_align_non_pow2", src: "@align(6usize)\ntype E enum { A }\n", typ: "E"},
		{name: "enum_repr_unsupported", src: "@repr(\"u64\")\ntype E enum { A }\n", typ: "E"},
		{name: "enum_repr_conflicting", src: "@repr(\"u8\")\n@repr(\"u32\")\ntype E enum { A }\n", typ: "E"},
		{name: "enum_packed_rejected", src: "@packed\ntype E enum { A }\n", typ: "E"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			prog := analyzeLayoutSource(t, testCase.src)
			entry := prog.EntryModule()
			engine := layout.NewEngine(layout.TargetLinuxAMD64())

			sym, found := entry.Scope.LookupLocal(testCase.typ)
			if !found {
				t.Fatalf("missing symbol %s", testCase.typ)
			}

			_, err := engine.LayoutOf(sym.Type)
			if !errors.Is(err, layout.ErrInvalidLayoutAttr) {
				t.Fatalf("LayoutOf(%s) err = %v, want ErrInvalidLayoutAttr", testCase.typ, err)
			}
		})
	}
}
