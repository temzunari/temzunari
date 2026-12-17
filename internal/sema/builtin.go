package sema

import (
	"github.com/temzunari/temzunari/internal/source"
)

const (
	builtinModulePath = "builtin"
	paramNameValue    = "value"
	paramNameFormat   = "format"
	typeNameSelf      = "Self"
	typeNameArch      = "Arch"
	fieldNameArch      = "arch"
	typeNameOption     = "Option"
	orderingTagLess    = 0
	orderingTagEqual   = 1
	orderingTagGreater = 2
)

func zeroSpan() source.Span {
	return source.Span{
		File:  source.NoFileID,
		Start: 0,
		End:   0,
	}
}

func newBaseSymbol(
	symID SymbolID,
	kind SymbolKind,
	name string,
	modID ModuleID,
	span source.Span,
) *Symbol {
	return &Symbol{
		ID:           symID,
		Kind:         kind,
		Name:         name,
		Module:       modID,
		Public:       false,
		Mutable:      false,
		Type:         nil,
		Span:         span,
		Decl:         nil,
		IsGlobal:     false,
		IsExtern:     false,
		ExternSymbol: "",
		IsConstFunc:  false,
		Builtin:      BuiltinNone,
		TargetModule: NoModuleID,
		OwnerImpl:    nil,
	}
}

func newFuncTypeInfo(
	typeParams []*Type,
	params []*ParamInfo,
	ret *Type,
	bounds map[*Type][]*TraitBoundInfo,
) *FuncTypeInfo {
	return &FuncTypeInfo{
		TypeParams: typeParams,
		Params:     params,
		Return:     ret,
		Bounds:     bounds,
		IsClosure:  false,
		Captures:   nil,
	}
}

func newBaseCallInfo(kind CallKind, returnType *Type) *CallInfo {
	return &CallInfo{
		Kind:          kind,
		Target:        nil,
		TargetType:    nil,
		Builtin:       BuiltinNone,
		TypeArgs:      nil,
		ImplTypeArgs:  nil,
		Instantiation: NoInstantiationID,
		ReturnType:    returnType,
		Receiver:      nil,
		AutoAddr:      false,
		AutoDeref:     false,
		EnumVariant:   nil,
		Trait:         nil,
		TraitMethod:   "",
		TraitSelfType: nil,
	}
}

func newSimpleTraitBound(trait *TraitInfo) *TraitBoundInfo {
	return &TraitBoundInfo{
		Trait:            trait,
		TypeArgs:         nil,
		AssocConstraints: nil,
		Callable:         nil,
	}
}

func newUnitVariant(name string, tag uint16) *VariantInfo {
	return &VariantInfo{
		Name:   name,
		Tag:    tag,
		Fields: nil,
		Decl:   nil,
	}
}

type symbolAllocator struct {
	next SymbolID
}

func newSymbolAllocator() *symbolAllocator {
	return &symbolAllocator{next: 1}
}

func (alloc *symbolAllocator) nextID() SymbolID {
	id := alloc.next
	alloc.next++

	return id
}

func newUniverseScope(types *TypeTable, alloc *symbolAllocator) (*Scope, *BuiltinTraits) {
	universe := NewScope(nil)

	definePrimitiveType := func(name string, typ *Type) {
		sym := newBaseSymbol(alloc.nextID(), SymType, name, NoModuleID, zeroSpan())
		sym.Public = true
		sym.Type = typ
		_, _ = universe.Define(sym)
	}

	definePrimitiveType("Bool", types.Bool())
	definePrimitiveType("Byte", types.Byte())
	definePrimitiveType("Float32", types.Float(Float32))
	definePrimitiveType("Float64", types.Float(Float64))

	for kind := Int8; kind < intKindCount; kind++ {
		definePrimitiveType(kind.String(), types.Int(kind))
	}

	defineLenBuiltin(universe, types, alloc)
	builtinTraits := defineUniverseTraits(universe, types, alloc)

	return universe, builtinTraits
}

func defineLenBuiltin(universe *Scope, types *TypeTable, alloc *symbolAllocator) {
	lenSymID := alloc.nextID()
	lenTypeParam := types.NewTypeParam(&TypeParamInfo{
		Name:  "T",
		Index: 0,
		Owner: lenSymID,
	})
	lenSym := newBaseSymbol(lenSymID, SymBuiltinFunc, BuiltinLen.String(), NoModuleID, zeroSpan())
	lenSym.Public = true
	lenSym.Builtin = BuiltinLen
	lenSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{lenTypeParam},
		[]*ParamInfo{
			{Name: paramNameValue, Type: lenTypeParam, Span: zeroSpan()},
		},
		types.Int(USize),
		nil,
	))
	_, _ = universe.Define(lenSym)
}

func defineUniverseTraits(universe *Scope, types *TypeTable, alloc *symbolAllocator) *BuiltinTraits {
	orderingType := defineOrderingEnum(universe, types, alloc)
	partialEq, eqTrait := defineEqTraits(universe, types, alloc)
	partialOrd, ord := defineOrdTraits(universe, types, alloc, partialEq, eqTrait, orderingType)

	return &BuiltinTraits{
		Ordering:   orderingType,
		PartialEq:  partialEq,
		Eq:         eqTrait,
		PartialOrd: partialOrd,
		Ord:        ord,
	}
}

func defineOrderingEnum(universe *Scope, types *TypeTable, alloc *symbolAllocator) *Type {
	orderingSym := newBaseSymbol(alloc.nextID(), SymType, "Ordering", NoModuleID, zeroSpan())
	orderingSym.Public = true

	orderingInfo := &EnumInfo{
		Name:       "Ordering",
		Module:     NoModuleID,
		ModulePath: "",
		Origin:     orderingSym,
		Decl:       nil,
		TypeParams: nil,
		TypeArgs:   nil,
		Variants: []*VariantInfo{
			newUnitVariant("Less", orderingTagLess),
			newUnitVariant("Equal", orderingTagEqual),
			newUnitVariant("Greater", orderingTagGreater),
		},
	}
	orderingType := types.NewEnum(orderingInfo)
	orderingSym.Type = orderingType
	_, _ = universe.Define(orderingSym)

	return orderingType
}

func defineEqTraits(universe *Scope, types *TypeTable, alloc *symbolAllocator) (*TraitInfo, *TraitInfo) {
	partialEq := makeBuiltinTrait(universe, types, alloc, "PartialEq", nil)
	selfPEq := types.NewTypeParam(&TypeParamInfo{Name: typeNameSelf, Index: 0, Owner: partialEq.Symbol.ID})
	partialEq.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "eq", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: "a", Type: selfPEq, Span: zeroSpan()},
				{Name: "b", Type: selfPEq, Span: zeroSpan()},
			},
			types.Bool(),
			nil,
		))),
	}

	eq := makeBuiltinTrait(universe, types, alloc, "Eq", []*TraitBoundInfo{newSimpleTraitBound(partialEq)})

	return partialEq, eq
}

func defineOrdTraits(
	universe *Scope,
	types *TypeTable,
	alloc *symbolAllocator,
	partialEq *TraitInfo,
	eqTrait *TraitInfo,
	orderingType *Type,
) (*TraitInfo, *TraitInfo) {
	partialOrd := makeBuiltinTrait(
		universe,
		types,
		alloc,
		"PartialOrd",
		[]*TraitBoundInfo{newSimpleTraitBound(partialEq)},
	)
	selfPOrd := types.NewTypeParam(&TypeParamInfo{Name: typeNameSelf, Index: 0, Owner: partialOrd.Symbol.ID})
	partialOrd.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "partial_compare", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: "a", Type: selfPOrd, Span: zeroSpan()},
				{Name: "b", Type: selfPOrd, Span: zeroSpan()},
			},
			types.Invalid(), // Dynamically matched against Option<Ordering>
			nil,
		))),
	}

	ord := makeBuiltinTrait(
		universe,
		types,
		alloc,
		"Ord",
		[]*TraitBoundInfo{newSimpleTraitBound(partialOrd), newSimpleTraitBound(eqTrait)},
	)
	selfOrd := types.NewTypeParam(&TypeParamInfo{Name: typeNameSelf, Index: 0, Owner: ord.Symbol.ID})
	ord.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "compare", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: "a", Type: selfOrd, Span: zeroSpan()},
				{Name: "b", Type: selfOrd, Span: zeroSpan()},
			},
			orderingType,
			nil,
		))),
	}

	return partialOrd, ord
}

func makeBuiltinTrait(
	universe *Scope,
	types *TypeTable,
	alloc *symbolAllocator,
	name string,
	supers []*TraitBoundInfo,
) *TraitInfo {
	sym := newBaseSymbol(alloc.nextID(), SymTrait, name, NoModuleID, zeroSpan())
	sym.Public = true

	info := &TraitInfo{
		Name:        name,
		Module:      NoModuleID,
		ModulePath:  "",
		Symbol:      sym,
		Decl:        nil,
		TypeParams:  nil,
		SuperTraits: supers,
		AssocTypes:  nil,
		Methods:     nil,
	}
	sym.Type = types.NewTrait(info)
	_, _ = universe.Define(sym)

	return info
}

func makeBuiltinTraitMethod(alloc *symbolAllocator, name string, fnType *Type) *TraitMethodInfo {
	sym := newBaseSymbol(alloc.nextID(), SymFunc, name, NoModuleID, zeroSpan())
	sym.Public = true
	sym.Type = fnType

	return &TraitMethodInfo{
		Name:       name,
		Symbol:     sym,
		HasDefault: false,
		Decl:       nil,
	}
}

func newBuiltinModule(types *TypeTable, universe *Scope, alloc *symbolAllocator) *Module {
	modScope := NewScope(universe)

	mod := &Module{
		ID:         BuiltinModuleID,
		Path:       builtinModulePath,
		File:       nil,
		AST:        nil,
		Scope:      modScope,
		Imports:    make(map[string]ModuleID),
		AsmImports: nil,
		Globals:    nil,
		Funcs:      nil,
		TypeDecls:  nil,
		Traits:     nil,
		Impls:      nil,
		Info:       newTypeInfo(),
	}

	defineTypeQueryBuiltin(modScope, types, alloc, BuiltinSizeOf)
	defineTypeQueryBuiltin(modScope, types, alloc, BuiltinAlignOf)
	defineSyscallBuiltins(modScope, types, alloc)
	defineSliceLowLevelBuiltins(modScope, types, alloc)
	defineSimpleBuiltin(modScope, alloc, BuiltinTrap, types.NewFunc(newFuncTypeInfo(
		nil,
		[]*ParamInfo{
			{Name: "message", Type: types.ConstBytes(), Span: zeroSpan()},
		},
		types.Void(),
		nil,
	)))
	defineBuiltinTargetSymbols(modScope, types, alloc)

	return mod
}

func defineSimpleBuiltin(modScope *Scope, alloc *symbolAllocator, builtinID BuiltinID, fnType *Type) {
	sym := newBaseSymbol(alloc.nextID(), SymBuiltinFunc, builtinID.String(), BuiltinModuleID, zeroSpan())
	sym.Public = true
	sym.Type = fnType
	sym.Builtin = builtinID
	_, _ = modScope.Define(sym)
}

func defineTypeQueryBuiltin(modScope *Scope, types *TypeTable, alloc *symbolAllocator, builtinID BuiltinID) {
	symID := alloc.nextID()
	typeParam := types.NewTypeParam(&TypeParamInfo{
		Name:  "T",
		Index: 0,
		Owner: symID,
	})
	sym := newBaseSymbol(symID, SymBuiltinFunc, builtinID.String(), BuiltinModuleID, zeroSpan())
	sym.Public = true
	sym.Builtin = builtinID
	sym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{typeParam},
		nil,
		types.Int(USize),
		nil,
	))
	_, _ = modScope.Define(sym)
}

func defineSyscallBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	argNames := []string{"a1", "a2", "a3", "a4", "a5", "a6"}
	syscallIDs := []BuiltinID{
		BuiltinSyscall0,
		BuiltinSyscall1,
		BuiltinSyscall2,
		BuiltinSyscall3,
		BuiltinSyscall4,
		BuiltinSyscall5,
		BuiltinSyscall6,
	}

	usizeType := types.Int(USize)
	isizeType := types.Int(ISize)

	for arity, builtinID := range syscallIDs {
		params := make([]*ParamInfo, 0, 1+arity)
		params = append(params, &ParamInfo{Name: "num", Type: usizeType, Span: zeroSpan()})

		for idx := range min(arity, len(argNames)) {
			params = append(params, &ParamInfo{Name: argNames[idx], Type: usizeType, Span: zeroSpan()})
		}

		defineSimpleBuiltin(modScope, alloc, builtinID, types.NewFunc(newFuncTypeInfo(
			nil,
			params,
			isizeType,
			nil,
		)))
	}
}

func defineSliceLowLevelBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	ptrSymID := alloc.nextID()
	tpPtr := types.NewTypeParam(&TypeParamInfo{Name: "T", Index: 0, Owner: ptrSymID})
	ptrSym := newBaseSymbol(ptrSymID, SymBuiltinFunc, BuiltinSlicePtr.String(), BuiltinModuleID, zeroSpan())
	ptrSym.Public = true
	ptrSym.Builtin = BuiltinSlicePtr
	ptrSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpPtr},
		[]*ParamInfo{
			{Name: "slice", Type: types.Slice(tpPtr, true), Span: zeroSpan()},
		},
		types.Int(USize),
		nil,
	))
	_, _ = modScope.Define(ptrSym)

	fromRawSymID := alloc.nextID()
	tpRaw := types.NewTypeParam(&TypeParamInfo{Name: "T", Index: 0, Owner: fromRawSymID})
	fromRawSym := newBaseSymbol(fromRawSymID, SymBuiltinFunc, BuiltinSliceFromRaw.String(), BuiltinModuleID, zeroSpan())
	fromRawSym.Public = true
	fromRawSym.Builtin = BuiltinSliceFromRaw
	fromRawSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpRaw},
		[]*ParamInfo{
			{Name: "ptr", Type: types.Int(USize), Span: zeroSpan()},
			{Name: "len", Type: types.Int(USize), Span: zeroSpan()},
		},
		types.Slice(tpRaw, false),
		nil,
	))
	_, _ = modScope.Define(fromRawSym)
}

func defineBuiltinTargetSymbols(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	archType := defineBuiltinArchEnum(modScope, types, alloc)
	targetStruct := defineBuiltinTargetStruct(modScope, types, alloc, archType)

	targetConstSym := newBaseSymbol(alloc.nextID(), SymConst, "target", BuiltinModuleID, zeroSpan())
	targetConstSym.Public = true
	targetConstSym.Type = targetStruct
	_, _ = modScope.Define(targetConstSym)
}

func defineBuiltinArchEnum(modScope *Scope, types *TypeTable, alloc *symbolAllocator) *Type {
	archSym := newBaseSymbol(alloc.nextID(), SymType, typeNameArch, BuiltinModuleID, zeroSpan())
	archSym.Public = true

	archInfo := &EnumInfo{
		Name:       typeNameArch,
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     archSym,
		Decl:       nil,
		TypeParams: nil,
		TypeArgs:   nil,
		Variants: []*VariantInfo{
			newUnitVariant("X86_64", 0),
			newUnitVariant("Arm64", 1),
		},
	}
	archType := types.NewEnum(archInfo)
	archSym.Type = archType
	_, _ = modScope.Define(archSym)

	return archType
}

func defineBuiltinTargetStruct(
	modScope *Scope,
	types *TypeTable,
	alloc *symbolAllocator,
	archType *Type,
) *Type {
	targetTypeSym := newBaseSymbol(alloc.nextID(), SymType, "Target", BuiltinModuleID, zeroSpan())
	targetTypeSym.Public = true

	archFieldSym := newBaseSymbol(alloc.nextID(), SymField, fieldNameArch, BuiltinModuleID, zeroSpan())
	archFieldSym.Public = true
	archFieldSym.Type = archType

	targetStruct := types.NewStruct(&StructInfo{
		Name:       "Target",
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     targetTypeSym,
		Decl:       nil,
		TypeParams: nil,
		TypeArgs:   nil,
		Fields: []*FieldInfo{
			{
				Name:   fieldNameArch,
				Public: true,
				Type:   archType,
				Index:  0,
				Decl:   nil,
				Symbol: archFieldSym,
			},
		},
	})
	targetTypeSym.Type = targetStruct
	_, _ = modScope.Define(targetTypeSym)

	return targetStruct
}
