package sema

import (
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/target"
)

func makeBoundedMarkerFixture() (*Program, *ImplInfo, *Type, *TypeTable) {
	types := NewTypeTable()
	tpT := newSimpleTypeParam(types, "T", 1)
	traitSym := newBaseSymbol(2, SymTrait, "Marker", 1, zeroSpan())
	markerTrait := &TraitInfo{
		Name:        "Marker",
		Module:      1,
		ModulePath:  "m",
		Symbol:      traitSym,
		Decl:        nil,
		TypeParams:  nil,
		SuperTraits: nil,
		AssocTypes:  nil,
		Methods:     nil,
	}

	impl := &ImplInfo{
		Module:            1,
		Decl:              nil,
		TypeParams:        []*Type{tpT},
		Trait:             markerTrait,
		TraitArgs:         nil,
		Target:            tpT,
		Bounds:            map[*Type][]*TraitBoundInfo{tpT: {newSimpleTraitBound(markerTrait)}},
		AssocTypes:        nil,
		Methods:           nil,
		MethodList:        nil,
		DefaultMethodSyms: nil,
	}

	prog := &Program{
		Entry:            1,
		Target:           target.LinuxAMD64(),
		Modules:          nil,
		ModulesByID:      nil,
		Types:            types,
		BuiltinTraits:    nil,
		Impls:            []*ImplInfo{impl},
		Instantiations:   nil,
		traitImplIndex:   nil,
		indexedTraits:    nil,
		traitMethodIndex: nil,
		inherentIndex:    nil,
		indexedImplCount: 0,
	}

	return prog, impl, tpT, types
}

func TestP1ImplBoundsSatisfiedDepthAndUnbound(t *testing.T) {
	t.Parallel()

	prog, impl, tpT, types := makeBoundedMarkerFixture()

	if prog.implBoundsSatisfied(impl, map[*Type]*Type{tpT: types.Int(Int32)}, maxImplBoundCheckDepth+1) {
		t.Fatal("expected implBoundsSatisfied to return false on depth overflow")
	}

	if prog.implBoundsSatisfied(impl, map[*Type]*Type{}, 0) {
		t.Fatal("expected implBoundsSatisfied to return false when bounded type parameter is unbound")
	}

	if prog.implBoundsSatisfied(impl, map[*Type]*Type{tpT: nil}, 0) {
		t.Fatal("expected implBoundsSatisfied to return false when bounded type parameter is nil")
	}

	if !prog.implBoundsSatisfied(impl, map[*Type]*Type{tpT: types.Invalid()}, 0) {
		t.Fatal("expected implBoundsSatisfied to remain tolerant of TypeInvalid")
	}

	if !prog.implBoundsSatisfied(impl, map[*Type]*Type{tpT: newSimpleTypeParam(types, "U", 3)}, 0) {
		t.Fatal("expected implBoundsSatisfied to remain tolerant of TypeTypeParam")
	}
}

func TestP1ASTCloneTypesAndStmtsIndependent(t *testing.T) {
	t.Parallel()

	span := zeroSpan()
	base := astBase(span)
	ident := ast.Ident{Name: "X", Span: span}

	structType := &ast.StructType{
		Base: base,
		Fields: []*ast.FieldDecl{
			{Base: base, Public: true, PackageVisible: false, Name: ident, Type: &ast.NamedType{
				Base:          base,
				Path:          ast.Path{Segments: []ast.Ident{ident}, Span: span},
				TypeArgs:      nil,
				AssocBindings: nil,
			}},
		},
	}

	clonedStruct, isStruct := cloneTypeExpr(structType).(*ast.StructType)
	if !isStruct || clonedStruct == structType || clonedStruct.Fields[0] == structType.Fields[0] {
		t.Fatal("expected StructType clone to allocate independent pointers")
	}

	breakStmt := &ast.BreakStmt{
		Base:          base,
		Label:         &ast.Ident{Name: "blk", Span: span},
		ExplicitLabel: true,
		Value:         &ast.IntLit{Base: base, Raw: "1i32", Value: 1, Suffix: ast.IntSuffixI32, Radix: 10},
	}

	clonedBreak, isBreak := cloneStmtFull(breakStmt, nil, nil).(*ast.BreakStmt)
	if !isBreak || clonedBreak == breakStmt || clonedBreak.Value == breakStmt.Value ||
		clonedBreak.Label == breakStmt.Label {
		t.Fatal("expected BreakStmt clone to deeply clone Label and Value")
	}
}

func TestP1ASTCloneCompoundExprsIndependent(t *testing.T) {
	t.Parallel()

	base := astBase(zeroSpan())
	tupleExpr := &ast.TupleExpr{
		Base:  base,
		Elems: []ast.Expr{&ast.BoolLit{Base: base, Value: true}},
	}

	clonedTuple, isTuple := cloneExpr(tupleExpr, nil, nil).(*ast.TupleExpr)
	if !isTuple || clonedTuple == tupleExpr || clonedTuple.Elems[0] == tupleExpr.Elems[0] {
		t.Fatal("expected TupleExpr clone to allocate independent element pointers")
	}

	rangeExpr := &ast.RangeExpr{
		Base:      base,
		Start:     &ast.IntLit{Base: base, Raw: "0usize", Value: 0, Suffix: ast.IntSuffixUSize, Radix: 10},
		End:       &ast.IntLit{Base: base, Raw: "10usize", Value: 10, Suffix: ast.IntSuffixUSize, Radix: 10},
		Inclusive: true,
	}

	clonedRange, isRange := cloneExpr(rangeExpr, nil, nil).(*ast.RangeExpr)
	if !isRange || clonedRange == rangeExpr || clonedRange.Start == rangeExpr.Start ||
		clonedRange.End == rangeExpr.End {
		t.Fatal("expected RangeExpr clone to allocate independent endpoint pointers")
	}
}
