package layout_test

import (
	"slices"
	"testing"

	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/sema"
)

const sysvStructsSrc = `
@packed
type PackedUnaligned struct {
    tag: UInt8
    val: UInt64
}

type S3 struct {
    a: UInt8
    b: UInt8
    c: UInt8
}

type S5 struct {
    a: UInt32
    b: UInt8
}

type S6 struct {
    a: UInt32
    b: UInt16
}

type S7 struct {
    a: UInt32
    b: UInt16
    c: UInt8
}

type S9 struct {
    a: UInt64
    b: UInt8
}

type S15 struct {
    a: UInt64
    b: UInt32
    c: UInt16
    d: UInt8
}

type S16Int struct {
    a: UInt64
    b: UInt64
}

type S17 struct {
    a: UInt64
    b: UInt64
    c: UInt8
}

type PairF32 struct {
    x: Float32
    y: Float32
}

type MixedF64I64 struct {
    x: Float64
    y: Int64
}

type MixedF32I32 struct {
    x: Float32
    y: Int32
}

type Arr2F64 struct {
    data: [2usize]Float64
}

type Arr3I64 struct {
    data: [3usize]Int64
}

type Empty struct {}

type UnitEnum enum {
    A
    B
}

type TaggedEnum enum {
    Empty
    Num(v: Int64)
}
`

func TestClassifySysVAMD64Aggregates(t *testing.T) {
	t.Parallel()

	prog := analyzeLayoutSource(t, sysvStructsSrc)
	entry := prog.EntryModule()

	cases := []struct {
		name      string
		wantMem   bool
		wantClass []layout.ABIClass
	}{
		{name: "PackedUnaligned", wantMem: true, wantClass: nil},
		{name: "S3", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger}},
		{name: "S5", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger}},
		{name: "S6", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger}},
		{name: "S7", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger}},
		{name: "S9", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger, layout.ABIInteger}},
		{name: "S15", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger, layout.ABIInteger}},
		{name: "S16Int", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger, layout.ABIInteger}},
		{name: "S17", wantMem: true, wantClass: nil},
		{name: "PairF32", wantMem: false, wantClass: []layout.ABIClass{layout.ABISSE}},
		{name: "MixedF64I64", wantMem: false, wantClass: []layout.ABIClass{layout.ABISSE, layout.ABIInteger}},
		{name: "MixedF32I32", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger}},
		{name: "Arr2F64", wantMem: false, wantClass: []layout.ABIClass{layout.ABISSE, layout.ABISSE}},
		{name: "Arr3I64", wantMem: true, wantClass: nil},
		{name: "Empty", wantMem: false, wantClass: nil},
		{name: "UnitEnum", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger}},
		{name: "TaggedEnum", wantMem: false, wantClass: []layout.ABIClass{layout.ABIInteger, layout.ABIInteger}},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			engine := layout.NewEngine(layout.TargetLinuxAMD64())

			sym, found := entry.Scope.LookupLocal(testCase.name)
			if !found {
				t.Fatalf("missing type %s", testCase.name)
			}

			info, err := engine.ClassifySysVAMD64(sym.Type)
			if err != nil {
				t.Fatalf("ClassifySysVAMD64(%s) failed: %v", testCase.name, err)
			}

			if info.InMemory != testCase.wantMem || !slices.Equal(info.Eightbytes, testCase.wantClass) {
				t.Fatalf("%s: got InMemory=%v Eightbytes=%v, want InMemory=%v Eightbytes=%v",
					testCase.name, info.InMemory, info.Eightbytes, testCase.wantMem, testCase.wantClass)
			}
		})
	}
}

func TestClassifySysVAMD64ClosureAndPrimitives(t *testing.T) {
	t.Parallel()

	types := sema.NewTypeTable()
	engine := layout.NewEngine(layout.TargetLinuxAMD64())

	var (
		param       sema.ParamInfo
		funcInfo    sema.FuncTypeInfo
		closureType sema.Type
	)

	param.Type = types.Int(sema.Int64)
	funcInfo.Params = []*sema.ParamInfo{&param}
	funcInfo.Return = types.Int(sema.Int64)
	funcInfo.IsClosure = true
	closureType.Kind = sema.TypeFunc
	closureType.Func = &funcInfo

	closureInfo, err := engine.ClassifySysVAMD64(&closureType)
	if err != nil {
		t.Fatalf("ClassifySysVAMD64(closure) failed: %v", err)
	}

	if !closureInfo.InMemory {
		t.Fatalf("closure should be ABIMemory, got %+v", closureInfo)
	}

	var (
		field  sema.FieldInfo
		sInfo  sema.StructInfo
		holder sema.Type
	)

	field.Name = "cb"
	field.Type = &closureType
	sInfo.Name = "ClosureHolder"
	sInfo.Fields = []*sema.FieldInfo{&field}
	holder.Kind = sema.TypeStruct
	holder.Name = "ClosureHolder"
	holder.Struct = &sInfo

	holderInfo, err := engine.ClassifySysVAMD64(&holder)
	if err != nil {
		t.Fatalf("ClassifySysVAMD64(ClosureHolder) failed: %v", err)
	}

	if !holderInfo.InMemory {
		t.Fatalf("struct containing closure should be ABIMemory, got %+v", holderInfo)
	}

	voidInfo, err := engine.ClassifySysVAMD64(types.Void())
	if err != nil || voidInfo.InMemory || len(voidInfo.Eightbytes) != 0 {
		t.Fatalf("unexpected void classification: %+v err=%v", voidInfo, err)
	}
}
