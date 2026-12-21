package sema

import (
	"github.com/temzunari/temzunari/internal/source"
)

const (
	builtinModulePath   = "builtin"
	builtinNameLen      = "len"
	builtinNameSizeOf   = "size_of"
	builtinNameAlignOf  = "align_of"
	builtinNameTypeInfo = "type_info"
	paramNameValue      = "value"
	paramNameFormat     = "format"
	paramNamePtr        = "ptr"
	paramNameOrder      = "order"
	paramNameSelf       = "self"
	paramNameIndex      = "index"
	typeNameSelf        = "Self"
	typeNameVoid        = "Void"
	typeNameNever       = "Never"
	typeNameArch        = "Arch"
	fieldNameArch       = "arch"
	fieldNameAlign      = "align"
	typeNameOption      = "Option"
	typeNameResult      = "Result"
	typeNameUnsafeCell  = "UnsafeCell"
	typeNameFieldInfo   = "FieldInfo"
	fieldNameName       = "name"
	fieldNameTypeName   = "type_name"
	fieldNameOffset     = "offset"
	fieldNameSize       = "size"
	fieldNameIsPublic   = "is_public"
	orderingTagLess     = 0
	orderingTagEqual    = 1
	orderingTagGreater  = 2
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
		ID:            symID,
		Kind:          kind,
		Name:          name,
		Module:         modID,
		Public:         false,
		PackageVisible: false,
		Mutable:        false,
		Type:          nil,
		Span:          span,
		Decl:          nil,
		IsGlobal:      false,
		IsThreadLocal: false,
		CanIgnoreUse:  false,
		IsExtern:      false,
		ExternSymbol:  "",
		IsConstFunc:   false,
		Builtin:       BuiltinNone,
		TargetModule:  NoModuleID,
		OwnerImpl:     nil,
		Used:          false,
		DocComment:    "",
	}
}

func newSimpleTypeParam(types *TypeTable, name string, owner SymbolID) *Type {
	return types.NewTypeParam(&TypeParamInfo{
		Name:      name,
		Index:     0,
		Owner:     owner,
		IsConst:   false,
		ConstType: nil,
		Default:   nil,
	})
}

func newUnitVariants(names ...string) []*VariantInfo {
	variants := make([]*VariantInfo, 0, len(names))

	var tag uint16

	for _, name := range names {
		variants = append(variants, newUnitVariant(name, tag))
		tag++
	}

	return variants
}

type builtinFieldDef struct {
	name string
	typ  *Type
}

func makeBuiltinStructFields(alloc *symbolAllocator, defs ...builtinFieldDef) []*FieldInfo {
	fields := make([]*FieldInfo, len(defs))

	for idx, def := range defs {
		fSym := newBaseSymbol(alloc.nextID(), SymField, def.name, BuiltinModuleID, zeroSpan())
		fSym.Public = true
		fSym.Type = def.typ
		fields[idx] = &FieldInfo{
			Name:           def.name,
			Public:         true,
			PackageVisible: false,
			Type:           def.typ,
			Index:          idx,
			Decl:           nil,
			Symbol:         fSym,
		}
	}

	return fields
}

func newFuncTypeInfo(
	typeParams []*Type,
	params []*ParamInfo,
	ret *Type,
	bounds map[*Type][]*TraitBoundInfo,
) *FuncTypeInfo {
	return &FuncTypeInfo{
		TypeParams:    typeParams,
		Params:        params,
		Return:        ret,
		ReturnCapture: nil,
		Bounds:        bounds,
		IsClosure:     false,
		Captures:      nil,
		ExternABI:     "",
		IsVariadic:    false,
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
		TraitArgs:     nil,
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

	definePrimitiveType("Void", types.Void())
	definePrimitiveType("Never", types.Never())
	definePrimitiveType("Bool", types.Bool())
	definePrimitiveType("Byte", types.Byte())
	definePrimitiveType("Float32", types.Float(Float32))
	definePrimitiveType("Float64", types.Float(Float64))

	for kind := Int8; kind < intKindCount; kind++ {
		definePrimitiveType(kind.String(), types.Int(kind))
	}

	defineLenBuiltin(universe, types, alloc)
	defineUnsafeCellType(universe, types, alloc)
	builtinTraits := defineUniverseTraits(universe, types, alloc)

	return universe, builtinTraits
}

func defineUnsafeCellType(universe *Scope, types *TypeTable, alloc *symbolAllocator) {
	symID := alloc.nextID()
	typeParam := newSimpleTypeParam(types, "T", symID)
	cellSym := newBaseSymbol(symID, SymType, typeNameUnsafeCell, BuiltinModuleID, zeroSpan())
	cellSym.Public = true

	valFieldSym := newBaseSymbol(alloc.nextID(), SymField, paramNameValue, BuiltinModuleID, zeroSpan())
	valFieldSym.Public = false
	valFieldSym.Mutable = true
	valFieldSym.Type = typeParam

	cellInfo := &StructInfo{
		Name:       typeNameUnsafeCell,
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     cellSym,
		Decl:       nil,
		IsTuple:    false,
		TypeParams: []*Type{typeParam},
		TypeArgs:   []*Type{typeParam},
		Fields: []*FieldInfo{
			{
				Name:           paramNameValue,
				Public:         false,
				PackageVisible: false,
				Type:           typeParam,
				Index:          0,
				Decl:           nil,
				Symbol:         valFieldSym,
			},
		},
	}
	cellSym.Type = types.NewStruct(cellInfo)
	_, _ = universe.Define(cellSym)
}

func isUnsafeCellType(typ *Type) bool {
	return typ != nil && typ.Kind == TypeStruct && typ.Struct != nil &&
		typ.Struct.Module == BuiltinModuleID && typ.Struct.Name == typeNameUnsafeCell
}

func defineLenBuiltin(universe *Scope, types *TypeTable, alloc *symbolAllocator) {
	lenSymID := alloc.nextID()
	lenTypeParam := newSimpleTypeParam(types, "T", lenSymID)
	lenSym := newBaseSymbol(lenSymID, SymBuiltinFunc, BuiltinLen.String(), NoModuleID, zeroSpan())
	lenSym.Public = true
	lenSym.Builtin = BuiltinLen
	lenSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{lenTypeParam},
		[]*ParamInfo{
			{Name: paramNameValue, Type: lenTypeParam, Span: zeroSpan(), OmitLabel: false},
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
	fromTrait := defineFromTrait(universe, types, alloc)
	indexTrait, indexMutTrait := defineIndexTraits(universe, types, alloc)
	callableTrait := defineCallableTrait(universe, types, alloc)
	sendTrait := makeBuiltinTrait(universe, types, alloc, "Send", nil)
	syncTrait := makeBuiltinTrait(universe, types, alloc, "Sync", nil)
	sizedTrait := makeBuiltinTrait(universe, types, alloc, "Sized", nil)

	return &BuiltinTraits{
		Ordering:   orderingType,
		PartialEq:  partialEq,
		Eq:         eqTrait,
		PartialOrd: partialOrd,
		Ord:        ord,
		From:       fromTrait,
		Index:      indexTrait,
		IndexMut:   indexMutTrait,
		Callable:   callableTrait,
		Send:       sendTrait,
		Sync:       syncTrait,
		Sized:      sizedTrait,
	}
}

func defineFromTrait(universe *Scope, types *TypeTable, alloc *symbolAllocator) *TraitInfo {
	fromTrait := makeBuiltinTrait(universe, types, alloc, "From", nil)
	tpT := newSimpleTypeParam(types, "T", fromTrait.Symbol.ID)
	fromTrait.TypeParams = []*Type{tpT}
	selfFrom := newSimpleTypeParam(types, typeNameSelf, fromTrait.Symbol.ID)
	fromTrait.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "from", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: paramNameValue, Type: tpT, Span: zeroSpan(), OmitLabel: false},
			},
			selfFrom,
			nil,
		))),
	}

	return fromTrait
}

func defineIndexTraits(universe *Scope, types *TypeTable, alloc *symbolAllocator) (*TraitInfo, *TraitInfo) {
	indexTrait := makeBuiltinTrait(universe, types, alloc, "Index", nil)
	tpIdx := newSimpleTypeParam(types, "Idx", indexTrait.Symbol.ID)
	indexTrait.TypeParams = []*Type{tpIdx}
	indexTrait.AssocTypes = []string{"Output"}

	selfIdx := newSimpleTypeParam(types, typeNameSelf, indexTrait.Symbol.ID)
	outputAssoc := newSimpleTypeParam(types, "Self.Output", indexTrait.Symbol.ID)
	indexTrait.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, paramNameIndex, types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: paramNameSelf, Type: types.Pointer(selfIdx, true), Span: zeroSpan(), OmitLabel: false},
				{Name: paramNameIndex, Type: tpIdx, Span: zeroSpan(), OmitLabel: false},
			},
			types.Pointer(outputAssoc, true),
			nil,
		))),
	}

	indexMutTrait := makeBuiltinTrait(universe, types, alloc, "IndexMut", nil)
	tpIdxMut := newSimpleTypeParam(types, "Idx", indexMutTrait.Symbol.ID)
	indexMutTrait.TypeParams = []*Type{tpIdxMut}
	indexMutTrait.SuperTraits = []*TraitBoundInfo{
		{
			Trait:            indexTrait,
			TypeArgs:         []*Type{tpIdxMut},
			AssocConstraints: nil,
			Callable:         nil,
		},
	}

	selfIdxMut := newSimpleTypeParam(types, typeNameSelf, indexMutTrait.Symbol.ID)
	outputAssocMut := newSimpleTypeParam(types, "Self.Output", indexMutTrait.Symbol.ID)
	indexMutTrait.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "index_mut", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: paramNameSelf, Type: types.Pointer(selfIdxMut, false), Span: zeroSpan(), OmitLabel: false},
				{Name: paramNameIndex, Type: tpIdxMut, Span: zeroSpan(), OmitLabel: false},
			},
			types.Pointer(outputAssocMut, false),
			nil,
		))),
	}

	return indexTrait, indexMutTrait
}

func defineCallableTrait(universe *Scope, types *TypeTable, alloc *symbolAllocator) *TraitInfo {
	callableTrait := makeBuiltinTrait(universe, types, alloc, "Callable", nil)
	tpArgs := newSimpleTypeParam(types, "Args", callableTrait.Symbol.ID)
	callableTrait.TypeParams = []*Type{tpArgs}
	callableTrait.AssocTypes = []string{"Output"}

	selfParam := newSimpleTypeParam(types, typeNameSelf, callableTrait.Symbol.ID)
	outputAssoc := newSimpleTypeParam(types, "Self.Output", callableTrait.Symbol.ID)
	callableTrait.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "call", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: paramNameSelf, Type: types.Pointer(selfParam, false), Span: zeroSpan(), OmitLabel: false},
				{Name: "args", Type: tpArgs, Span: zeroSpan(), OmitLabel: false},
			},
			outputAssoc,
			nil,
		))),
	}

	return callableTrait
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
	selfPEq := newSimpleTypeParam(types, typeNameSelf, partialEq.Symbol.ID)
	partialEq.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "eq", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: "a", Type: selfPEq, Span: zeroSpan(), OmitLabel: false},
				{Name: "b", Type: selfPEq, Span: zeroSpan(), OmitLabel: false},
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
	selfPOrd := newSimpleTypeParam(types, typeNameSelf, partialOrd.Symbol.ID)
	partialOrd.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "partial_compare", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: "a", Type: selfPOrd, Span: zeroSpan(), OmitLabel: false},
				{Name: "b", Type: selfPOrd, Span: zeroSpan(), OmitLabel: false},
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
	selfOrd := newSimpleTypeParam(types, typeNameSelf, ord.Symbol.ID)
	ord.Methods = []*TraitMethodInfo{
		makeBuiltinTraitMethod(alloc, "compare", types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{
				{Name: "a", Type: selfOrd, Span: zeroSpan(), OmitLabel: false},
				{Name: "b", Type: selfOrd, Span: zeroSpan(), OmitLabel: false},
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
		Imports:           make(map[string]ModuleID),
		Reexports:         make(map[string]ModuleID),
		ReexportSymbols:   make(map[string]*Symbol),
		UsedImportAliases: make(map[string]bool),
		DocComment:        "",
		AsmImports:        nil,
		Globals:    nil,
		Funcs:      nil,
		TypeDecls:  nil,
		Traits:     nil,
		Impls:      nil,
		Info:       newTypeInfo(),
	}

	defineTypeQueryBuiltin(modScope, types, alloc, BuiltinSizeOf)
	defineTypeQueryBuiltin(modScope, types, alloc, BuiltinAlignOf)
	defineTypeInfoBuiltins(modScope, types, alloc)
	defineSyscallBuiltins(modScope, types, alloc)
	defineSliceLowLevelBuiltins(modScope, types, alloc)
	definePointerLowLevelBuiltins(modScope, types, alloc)
	defineAtomicAndVolatileBuiltins(modScope, types, alloc)
	defineFloatConvBuiltins(modScope, types, alloc)
	defineSimpleBuiltin(modScope, alloc, BuiltinTrap, types.NewFunc(newFuncTypeInfo(
		nil,
		[]*ParamInfo{
			{Name: "message", Type: types.ConstBytes(), Span: zeroSpan(), OmitLabel: false},
		},
		types.Never(),
		nil,
	)))
	defineBuiltinTargetSymbols(modScope, types, alloc)

	if cellSym, ok := universe.LookupLocal(typeNameUnsafeCell); ok {
		_, _ = modScope.Define(cellSym)
	}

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
	typeParam := newSimpleTypeParam(types, "T", symID)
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
		params = append(params, &ParamInfo{Name: "num", Type: usizeType, Span: zeroSpan(), OmitLabel: false})

		for idx := range min(arity, len(argNames)) {
			params = append(params, &ParamInfo{Name: argNames[idx], Type: usizeType, Span: zeroSpan(), OmitLabel: false})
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
	tpPtr := newSimpleTypeParam(types, "T", ptrSymID)
	ptrSym := newBaseSymbol(ptrSymID, SymBuiltinFunc, BuiltinSlicePtr.String(), BuiltinModuleID, zeroSpan())
	ptrSym.Public = true
	ptrSym.Builtin = BuiltinSlicePtr
	ptrSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpPtr},
		[]*ParamInfo{
			{Name: "slice", Type: types.Slice(tpPtr, true), Span: zeroSpan(), OmitLabel: false},
		},
		types.Int(USize),
		nil,
	))
	_, _ = modScope.Define(ptrSym)

	fromRawSymID := alloc.nextID()
	tpRaw := newSimpleTypeParam(types, "T", fromRawSymID)
	fromRawSym := newBaseSymbol(fromRawSymID, SymBuiltinFunc, BuiltinSliceFromRaw.String(), BuiltinModuleID, zeroSpan())
	fromRawSym.Public = true
	fromRawSym.Builtin = BuiltinSliceFromRaw
	fromRawSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpRaw},
		[]*ParamInfo{
			{Name: paramNamePtr, Type: types.Int(USize), Span: zeroSpan(), OmitLabel: false},
			{Name: builtinNameLen, Type: types.Int(USize), Span: zeroSpan(), OmitLabel: false},
		},
		types.Slice(tpRaw, false),
		nil,
	))
	_, _ = modScope.Define(fromRawSym)
}

func defineBuiltinTargetSymbols(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	archType := defineBuiltinArchEnum(modScope, types, alloc)
	osType := defineBuiltinOSEnum(modScope, types, alloc)
	targetStruct := defineBuiltinTargetStruct(modScope, types, alloc, archType, osType)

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
		Variants: newUnitVariants("X86_64", "Arm64", "Wasm32"),
	}
	archType := types.NewEnum(archInfo)
	archSym.Type = archType
	_, _ = modScope.Define(archSym)

	return archType
}

func defineBuiltinOSEnum(modScope *Scope, types *TypeTable, alloc *symbolAllocator) *Type {
	osSym := newBaseSymbol(alloc.nextID(), SymType, "OS", BuiltinModuleID, zeroSpan())
	osSym.Public = true

	osInfo := &EnumInfo{
		Name:       "OS",
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     osSym,
		Decl:       nil,
		TypeParams: nil,
		TypeArgs:   nil,
		Variants: newUnitVariants("Linux", "Freestanding", "Wasi", "UEFI", "MacOS", "Windows"),
	}
	osType := types.NewEnum(osInfo)
	osSym.Type = osType
	_, _ = modScope.Define(osSym)

	return osType
}

func defineBuiltinTargetStruct(
	modScope *Scope,
	types *TypeTable,
	alloc *symbolAllocator,
	archType *Type,
	osType *Type,
) *Type {
	targetTypeSym := newBaseSymbol(alloc.nextID(), SymType, "Target", BuiltinModuleID, zeroSpan())
	targetTypeSym.Public = true

	targetStruct := types.NewStruct(&StructInfo{
		Name:       "Target",
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     targetTypeSym,
		Decl:       nil,
		IsTuple:    false,
		TypeParams: nil,
		TypeArgs:   nil,
		Fields: makeBuiltinStructFields(
			alloc,
			builtinFieldDef{name: fieldNameArch, typ: archType},
			builtinFieldDef{name: "os", typ: osType},
			builtinFieldDef{name: "pointer_width", typ: types.Int(USize)},
		),
	})
	targetTypeSym.Type = targetStruct
	_, _ = modScope.Define(targetTypeSym)

	return targetStruct
}

func definePointerLowLevelBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	multiSymID := alloc.nextID()
	tpMulti := newSimpleTypeParam(types, "T", multiSymID)
	multiSym := newBaseSymbol(multiSymID, SymBuiltinFunc, BuiltinMultiFromSingle.String(), BuiltinModuleID, zeroSpan())
	multiSym.Public = true
	multiSym.Builtin = BuiltinMultiFromSingle
	multiSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpMulti},
		[]*ParamInfo{{Name: paramNamePtr, Type: types.Pointer(tpMulti, false), Span: zeroSpan(), OmitLabel: false}},
		types.MultiPointer(tpMulti, false),
		nil,
	))
	_, _ = modScope.Define(multiSym)

	fromAddrSymID := alloc.nextID()
	tpFromAddr := newSimpleTypeParam(types, "T", fromAddrSymID)
	fromAddrSym := newBaseSymbol(fromAddrSymID, SymBuiltinFunc, BuiltinPtrFromAddr.String(), BuiltinModuleID, zeroSpan())
	fromAddrSym.Public = true
	fromAddrSym.Builtin = BuiltinPtrFromAddr
	fromAddrSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpFromAddr},
		[]*ParamInfo{{Name: "addr", Type: types.Int(USize), Span: zeroSpan(), OmitLabel: false}},
		types.MultiPointer(tpFromAddr, false),
		nil,
	))
	_, _ = modScope.Define(fromAddrSym)

	toAddrSymID := alloc.nextID()
	tpToAddr := newSimpleTypeParam(types, "T", toAddrSymID)
	toAddrSym := newBaseSymbol(toAddrSymID, SymBuiltinFunc, BuiltinPtrToAddr.String(), BuiltinModuleID, zeroSpan())
	toAddrSym.Public = true
	toAddrSym.Builtin = BuiltinPtrToAddr
	toAddrSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpToAddr},
		[]*ParamInfo{{Name: paramNamePtr, Type: types.MultiPointer(tpToAddr, true), Span: zeroSpan(), OmitLabel: false}},
		types.Int(USize),
		nil,
	))
	_, _ = modScope.Define(toAddrSym)
}

func defineAtomicAndVolatileBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	ordType := defineAtomicOrderEnum(modScope, types, alloc)
	defineVolatileBuiltins(modScope, types, alloc)
	defineAtomicLoadStoreBuiltins(modScope, types, alloc, ordType)
	defineAtomicRMWAndFenceBuiltins(modScope, types, alloc, ordType)
}

func defineVolatileBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	vLoadID := alloc.nextID()
	tpVL := newSimpleTypeParam(types, "T", vLoadID)
	vLoadSym := newBaseSymbol(vLoadID, SymBuiltinFunc, BuiltinVolatileLoad.String(), BuiltinModuleID, zeroSpan())
	vLoadSym.Public = true
	vLoadSym.Builtin = BuiltinVolatileLoad
	vLoadSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpVL},
		[]*ParamInfo{{Name: paramNamePtr, Type: types.Pointer(tpVL, true), Span: zeroSpan(), OmitLabel: false}},
		tpVL,
		nil,
	))
	_, _ = modScope.Define(vLoadSym)

	vStoreID := alloc.nextID()
	tpVS := newSimpleTypeParam(types, "T", vStoreID)
	vStoreSym := newBaseSymbol(vStoreID, SymBuiltinFunc, BuiltinVolatileStore.String(), BuiltinModuleID, zeroSpan())
	vStoreSym.Public = true
	vStoreSym.Builtin = BuiltinVolatileStore
	vStoreSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpVS},
		[]*ParamInfo{
			{Name: paramNamePtr, Type: types.Pointer(tpVS, false), Span: zeroSpan(), OmitLabel: false},
			{Name: paramNameValue, Type: tpVS, Span: zeroSpan(), OmitLabel: false},
		},
		types.Void(),
		nil,
	))
	_, _ = modScope.Define(vStoreSym)
}

func defineAtomicLoadStoreBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator, ordType *Type) {
	aLoadID := alloc.nextID()
	tpAL := newSimpleTypeParam(types, "T", aLoadID)
	aLoadSym := newBaseSymbol(aLoadID, SymBuiltinFunc, BuiltinAtomicLoad.String(), BuiltinModuleID, zeroSpan())
	aLoadSym.Public = true
	aLoadSym.Builtin = BuiltinAtomicLoad
	aLoadSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpAL},
		[]*ParamInfo{
			{Name: paramNamePtr, Type: types.Pointer(tpAL, true), Span: zeroSpan(), OmitLabel: false},
			{Name: paramNameOrder, Type: ordType, Span: zeroSpan(), OmitLabel: false},
		},
		tpAL,
		nil,
	))
	_, _ = modScope.Define(aLoadSym)

	aStoreID := alloc.nextID()
	tpAS := newSimpleTypeParam(types, "T", aStoreID)
	aStoreSym := newBaseSymbol(aStoreID, SymBuiltinFunc, BuiltinAtomicStore.String(), BuiltinModuleID, zeroSpan())
	aStoreSym.Public = true
	aStoreSym.Builtin = BuiltinAtomicStore
	aStoreSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpAS},
		[]*ParamInfo{
			{Name: paramNamePtr, Type: types.Pointer(tpAS, false), Span: zeroSpan(), OmitLabel: false},
			{Name: paramNameValue, Type: tpAS, Span: zeroSpan(), OmitLabel: false},
			{Name: paramNameOrder, Type: ordType, Span: zeroSpan(), OmitLabel: false},
		},
		types.Void(),
		nil,
	))
	_, _ = modScope.Define(aStoreSym)
}

func defineAtomicRMWAndFenceBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator, ordType *Type) {
	rmwBuiltins := []BuiltinID{
		BuiltinAtomicRmwAdd,
		BuiltinAtomicRmwSub,
		BuiltinAtomicRmwAnd,
		BuiltinAtomicRmwOr,
		BuiltinAtomicRmwXor,
		BuiltinAtomicXchg,
	}
	for _, rmwID := range rmwBuiltins {
		symID := alloc.nextID()
		typeParam := newSimpleTypeParam(types, "T", symID)
		sym := newBaseSymbol(symID, SymBuiltinFunc, rmwID.String(), BuiltinModuleID, zeroSpan())
		sym.Public = true
		sym.Builtin = rmwID
		sym.Type = types.NewFunc(newFuncTypeInfo(
			[]*Type{typeParam},
			[]*ParamInfo{
				{Name: paramNamePtr, Type: types.Pointer(typeParam, false), Span: zeroSpan(), OmitLabel: false},
				{Name: paramNameValue, Type: typeParam, Span: zeroSpan(), OmitLabel: false},
				{Name: paramNameOrder, Type: ordType, Span: zeroSpan(), OmitLabel: false},
			},
			typeParam,
			nil,
		))
		_, _ = modScope.Define(sym)
	}

	cmpxchgID := alloc.nextID()
	tpCX := newSimpleTypeParam(types, "T", cmpxchgID)
	cmpxchgSym := newBaseSymbol(cmpxchgID, SymBuiltinFunc, BuiltinAtomicCmpXchg.String(), BuiltinModuleID, zeroSpan())
	cmpxchgSym.Public = true
	cmpxchgSym.Builtin = BuiltinAtomicCmpXchg
	cmpxchgSym.Type = types.NewFunc(newFuncTypeInfo(
		[]*Type{tpCX},
		[]*ParamInfo{
			{Name: paramNamePtr, Type: types.Pointer(tpCX, false), Span: zeroSpan(), OmitLabel: false},
			{Name: "expected", Type: tpCX, Span: zeroSpan(), OmitLabel: false},
			{Name: "desired", Type: tpCX, Span: zeroSpan(), OmitLabel: false},
			{Name: "success_order", Type: ordType, Span: zeroSpan(), OmitLabel: false},
			{Name: "failure_order", Type: ordType, Span: zeroSpan(), OmitLabel: false},
		},
		tpCX,
		nil,
	))
	_, _ = modScope.Define(cmpxchgSym)

	defineSimpleBuiltin(modScope, alloc, BuiltinAtomicFence, types.NewFunc(newFuncTypeInfo(
		nil,
		[]*ParamInfo{{Name: paramNameOrder, Type: ordType, Span: zeroSpan(), OmitLabel: false}},
		types.Void(),
		nil,
	)))
}

func defineAtomicOrderEnum(modScope *Scope, types *TypeTable, alloc *symbolAllocator) *Type {
	ordSym := newBaseSymbol(alloc.nextID(), SymType, "AtomicOrder", BuiltinModuleID, zeroSpan())
	ordSym.Public = true

	ordInfo := &EnumInfo{
		Name:       "AtomicOrder",
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     ordSym,
		Decl:       nil,
		TypeParams: nil,
		TypeArgs:   nil,
		Variants:   newUnitVariants("Monotonic", "Acquire", "Release", "AcqRel", "SeqCst"),
	}
	ordType := types.NewEnum(ordInfo)
	ordSym.Type = ordType
	_, _ = modScope.Define(ordSym)

	return ordType
}

func defineTypeInfoBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	kindType := defineTypeKindEnum(modScope, types, alloc)
	fieldInfoStruct := defineFieldInfoStruct(modScope, types, alloc)
	tiStruct := defineTypeInfoStruct(modScope, types, alloc, kindType, fieldInfoStruct)

	fnSymID := alloc.nextID()
	typeParam := newSimpleTypeParam(types, "T", fnSymID)
	fnSym := newBaseSymbol(fnSymID, SymBuiltinFunc, BuiltinTypeInfo.String(), BuiltinModuleID, zeroSpan())
	fnSym.Public = true
	fnSym.Builtin = BuiltinTypeInfo
	fnSym.Type = types.NewFunc(newFuncTypeInfo([]*Type{typeParam}, nil, tiStruct, nil))
	_, _ = modScope.Define(fnSym)
}

func defineFieldInfoStruct(modScope *Scope, types *TypeTable, alloc *symbolAllocator) *Type {
	fiSym := newBaseSymbol(alloc.nextID(), SymType, typeNameFieldInfo, BuiltinModuleID, zeroSpan())
	fiSym.Public = true

	usizeType := types.Int(USize)
	fiStruct := types.NewStruct(&StructInfo{
		Name:       typeNameFieldInfo,
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     fiSym,
		Decl:       nil,
		IsTuple:    false,
		TypeParams: nil,
		TypeArgs:   nil,
		Fields: makeBuiltinStructFields(
			alloc,
			builtinFieldDef{name: fieldNameName, typ: types.ConstBytes()},
			builtinFieldDef{name: fieldNameTypeName, typ: types.ConstBytes()},
			builtinFieldDef{name: fieldNameOffset, typ: usizeType},
			builtinFieldDef{name: fieldNameSize, typ: usizeType},
			builtinFieldDef{name: fieldNameIsPublic, typ: types.Bool()},
		),
	})
	fiSym.Type = fiStruct
	_, _ = modScope.Define(fiSym)

	return fiStruct
}

func defineTypeKindEnum(modScope *Scope, types *TypeTable, alloc *symbolAllocator) *Type {
	kindSym := newBaseSymbol(alloc.nextID(), SymType, "TypeKind", BuiltinModuleID, zeroSpan())
	kindSym.Public = true

	kindInfo := &EnumInfo{
		Name:       "TypeKind",
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     kindSym,
		Decl:       nil,
		TypeParams: nil,
		TypeArgs:   nil,
		Variants: newUnitVariants(
			typeNameVoid,
			"Bool",
			"Int",
			"Float",
			"Slice",
			"Array",
			"Pointer",
			"Struct",
			"Enum",
			"Distinct",
			"Func",
			"DynTrait",
		),
	}
	kindType := types.NewEnum(kindInfo)
	kindSym.Type = kindType
	_, _ = modScope.Define(kindSym)

	return kindType
}

func defineTypeInfoStruct(
	modScope *Scope,
	types *TypeTable,
	alloc *symbolAllocator,
	kindType *Type,
	fieldInfoStruct *Type,
) *Type {
	tiSym := newBaseSymbol(alloc.nextID(), SymType, "TypeInfo", BuiltinModuleID, zeroSpan())
	tiSym.Public = true

	usizeType := types.Int(USize)
	tiStruct := types.NewStruct(&StructInfo{
		Name:       "TypeInfo",
		Module:     BuiltinModuleID,
		ModulePath: builtinModulePath,
		Origin:     tiSym,
		Decl:       nil,
		IsTuple:    false,
		TypeParams: nil,
		TypeArgs:   nil,
		Fields: makeBuiltinStructFields(
			alloc,
			builtinFieldDef{name: fieldNameName, typ: types.ConstBytes()},
			builtinFieldDef{name: fieldNameSize, typ: usizeType},
			builtinFieldDef{name: fieldNameAlign, typ: usizeType},
			builtinFieldDef{name: "field_count", typ: usizeType},
			builtinFieldDef{name: "is_signed", typ: types.Bool()},
			builtinFieldDef{name: "kind", typ: kindType},
			builtinFieldDef{name: "fields", typ: types.Slice(fieldInfoStruct, true)},
		),
	})
	tiSym.Type = tiStruct
	_, _ = modScope.Define(tiSym)

	return tiStruct
}

func defineFloatConvBuiltins(modScope *Scope, types *TypeTable, alloc *symbolAllocator) {
	f64 := types.Float(Float64)
	f32 := types.Float(Float32)
	u64 := types.Int(UInt64)
	i64 := types.Int(Int64)
	u32 := types.Int(UInt32)

	convDefs := []struct {
		id  BuiltinID
		src *Type
		dst *Type
	}{
		{BuiltinF64ToBits, f64, u64},
		{BuiltinF64FromBits, u64, f64},
		{BuiltinF32ToBits, f32, u32},
		{BuiltinF32FromBits, u32, f32},
		{BuiltinF64ToU64, f64, u64},
		{BuiltinF64ToI64, f64, i64},
		{BuiltinF64FromU64, u64, f64},
		{BuiltinF64FromI64, i64, f64},
		{BuiltinF64FromF32, f32, f64},
		{BuiltinF32FromF64, f64, f32},
	}

	for _, def := range convDefs {
		defineSimpleBuiltin(modScope, alloc, def.id, types.NewFunc(newFuncTypeInfo(
			nil,
			[]*ParamInfo{{Name: paramNameValue, Type: def.src, Span: zeroSpan(), OmitLabel: false}},
			def.dst,
			nil,
		)))
	}
}
