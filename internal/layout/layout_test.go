package layout_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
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
