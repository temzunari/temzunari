// Package sema implements name resolution, module loading, visibility checking,
// and static type checking for Temzunari ASTs, producing typed metadata ready
// for the register-based bytecode VM compiler and future compiler backends.
package sema

import (
	"math"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	bitWidth8  = 8
	bitWidth16 = 16
	bitWidth32 = 32
	bitWidth64 = 64

	invalidTypeName = "<invalid>"
)

// TypeKind classifies the structural category of a resolved Temzunari type.
type TypeKind uint8

const (
	// TypeInvalid is a poison type used during error recovery to suppress cascading diagnostics.
	TypeInvalid TypeKind = iota
	// TypeVoid represents the absence of a value (e.g. a function without a return type).
	TypeVoid
	// TypeNever represents the uninhabited bottom type for diverging expressions/functions.
	TypeNever
	// TypeBool represents the boolean type `Bool`.
	TypeBool
	// TypeInt represents a fixed-width or pointer-sized integer type.
	TypeInt
	// TypeFloat represents a 32-bit or 64-bit IEEE 754 floating-point type.
	TypeFloat
	// TypeSlice represents a slice type (`[]T` or `[]const T`).
	TypeSlice
	// TypeArray represents a fixed-size array type (`[N]T`).
	TypeArray
	// TypePointer represents a non-null single-object pointer (`*T` or `*const T`).
	TypePointer
	// TypeStruct represents a nominally typed struct definition.
	TypeStruct
	// TypeEnum represents a nominally typed algebraic data type (enum).
	TypeEnum
	// TypeDistinct represents a nominal distinct type (`type Port UInt16;`).
	TypeDistinct
	// TypeFunc represents a function signature or closure type.
	TypeFunc
	// TypeTypeParam represents an unsubstituted generic type parameter (`T`).
	TypeTypeParam
	// TypeTrait represents a trait declaration reference.
	TypeTrait
	// TypeDynTrait represents a dynamically dispatched trait object (`dyn Trait<...>`).
	TypeDynTrait
	// TypeConstVal represents a concrete compile-time constant generic argument value.
	TypeConstVal
	// TypeModule represents a module namespace referenced in expressions.
	TypeModule
	// TypeMeta represents a type referenced as a value (for constructors and explicit conversions).
	TypeMeta
)

// IntKind identifies one of Temzunari's concrete integer types.
type IntKind uint8

const (
	// IntInvalid represents a non-integer or unrecognized integer kind.
	IntInvalid IntKind = iota
	// Int8 represents the signed 8-bit integer type `Int8`.
	Int8
	// Int16 represents the signed 16-bit integer type `Int16`.
	Int16
	// Int32 represents the signed 32-bit integer type `Int32`.
	Int32
	// Int64 represents the signed 64-bit integer type `Int64`.
	Int64
	// ISize represents the signed 64-bit pointer-sized integer type `ISize`.
	ISize
	// UInt8 represents the unsigned 8-bit integer type `UInt8` (aliased as `Byte`).
	UInt8
	// UInt16 represents the unsigned 16-bit integer type `UInt16`.
	UInt16
	// UInt32 represents the unsigned 32-bit integer type `UInt32`.
	UInt32
	// UInt64 represents the unsigned 64-bit integer type `UInt64`.
	UInt64
	// USize represents the unsigned 64-bit pointer-sized integer type `USize`.
	USize

	intKindCount
)

// IsSigned reports whether kind is a signed integer type.
func (kind IntKind) IsSigned() bool {
	return kind >= Int8 && kind <= ISize
}

// BitWidth returns the bit width of kind (64 for pointer-sized ISize/USize).
func (kind IntKind) BitWidth() int {
	widths := [...]int{
		IntInvalid: 0,
		Int8:       bitWidth8,
		Int16:      bitWidth16,
		Int32:      bitWidth32,
		Int64:      bitWidth64,
		ISize:      bitWidth64,
		UInt8:      bitWidth8,
		UInt16:     bitWidth16,
		UInt32:     bitWidth32,
		UInt64:     bitWidth64,
		USize:      bitWidth64,
	}

	idx := int(kind)
	if idx < 0 || idx >= len(widths) {
		return 0
	}

	return widths[idx]
}

// MinSigned returns the minimum representable signed value for signed integer kinds,
// or 0 for unsigned or invalid kinds.
func (kind IntKind) MinSigned() int64 {
	switch kind {
	case Int8:
		return math.MinInt8
	case Int16:
		return math.MinInt16
	case Int32:
		return math.MinInt32
	case Int64, ISize:
		return math.MinInt64
	case IntInvalid, UInt8, UInt16, UInt32, UInt64, USize, intKindCount:
		return 0
	default:
		return 0
	}
}

// MaxSignedMagnitude returns the maximum positive magnitude for signed integer kinds as uint64.
func (kind IntKind) MaxSignedMagnitude() uint64 {
	switch kind {
	case Int8:
		return math.MaxInt8
	case Int16:
		return math.MaxInt16
	case Int32:
		return math.MaxInt32
	case Int64, ISize:
		return math.MaxInt64
	case IntInvalid, UInt8, UInt16, UInt32, UInt64, USize, intKindCount:
		return 0
	default:
		return 0
	}
}

// String returns the canonical Temzunari type name for kind.
func (kind IntKind) String() string {
	names := [...]string{
		IntInvalid: "<invalid int>",
		Int8:       "Int8",
		Int16:      "Int16",
		Int32:      "Int32",
		Int64:      "Int64",
		ISize:      "ISize",
		UInt8:      "UInt8",
		UInt16:     "UInt16",
		UInt32:     "UInt32",
		UInt64:     "UInt64",
		USize:      "USize",
	}

	idx := int(kind)
	if idx < 0 || idx >= len(names) {
		return "<invalid int>"
	}

	return names[idx]
}

// IntKindFromSuffix converts an AST integer literal suffix into its corresponding IntKind.
func IntKindFromSuffix(suffix ast.IntSuffix) IntKind {
	mapping := [...]IntKind{
		ast.IntSuffixInvalid: IntInvalid,
		ast.IntSuffixI8:      Int8,
		ast.IntSuffixI16:     Int16,
		ast.IntSuffixI32:     Int32,
		ast.IntSuffixI64:     Int64,
		ast.IntSuffixISize:   ISize,
		ast.IntSuffixU8:      UInt8,
		ast.IntSuffixU16:     UInt16,
		ast.IntSuffixU32:     UInt32,
		ast.IntSuffixU64:     UInt64,
		ast.IntSuffixUSize:   USize,
	}

	idx := int(suffix)
	if idx < 0 || idx >= len(mapping) {
		return IntInvalid
	}

	return mapping[idx]
}

// FieldInfo describes a single resolved field in a struct type.
type FieldInfo struct {
	Name           string
	Public         bool
	PackageVisible bool
	Type           *Type
	Index          int
	Decl           *ast.FieldDecl
	Symbol         *Symbol
}

// StructInfo describes a nominal struct type definition (or structural tuple when IsTuple is true).
type StructInfo struct {
	Name       string
	Module     ModuleID
	ModulePath string
	Origin     *Symbol
	Decl       *ast.TypeDecl
	IsTuple    bool
	TypeParams []*Type
	TypeArgs   []*Type
	Fields     []*FieldInfo
}

// Field looks up a field by name in structInfo.
func (structInfo *StructInfo) Field(name string) (*FieldInfo, bool) {
	if structInfo == nil {
		return nil, false
	}

	for _, field := range structInfo.Fields {
		if field.Name == name {
			return field, true
		}
	}

	return nil, false
}

// HasPrivateFields reports whether any field of structInfo is non-public.
func (structInfo *StructInfo) HasPrivateFields() bool {
	if structInfo == nil {
		return false
	}

	for _, field := range structInfo.Fields {
		if !field.Public {
			return true
		}
	}

	return false
}

// ParamInfo describes a single parameter in a resolved function signature.
type ParamInfo struct {
	Name      string
	Type      *Type
	Span      source.Span
	OmitLabel bool
}

// FuncTypeInfo describes a resolved function signature, optionally generic.
type FuncTypeInfo struct {
	TypeParams    []*Type
	Params        []*ParamInfo
	Return        *Type
	ReturnCapture *CaptureSet
	Bounds        map[*Type][]*TraitBoundInfo
	IsClosure     bool
	Captures      []*CaptureInfo
	ExternABI     string
	IsVariadic    bool
}

// TypeParamInfo describes a generic type or const parameter bound to a declaration.
type TypeParamInfo struct {
	Name      string
	Index     int
	Owner     SymbolID
	IsConst   bool
	ConstType *Type
	Default   *Type
}

// Type represents a resolved, interned Temzunari type.
type Type struct {
	Kind          TypeKind
	Name          string
	IntKind       IntKind
	FloatKind     FloatKind
	SliceElem     *Type
	SliceConst    bool
	ArrayElem     *Type
	ArrayLen      uint64
	ArrayLenParam *Type
	PtrElem       *Type
	PtrConst      bool
	PtrMulti      bool
	Struct        *StructInfo
	Enum          *EnumInfo
	Distinct      *DistinctInfo
	Trait         *TraitInfo
	DynTrait      *DynTraitInfo
	ConstVal      *ConstValInfo
	Func          *FuncTypeInfo
	TypeParam     *TypeParamInfo
	ModuleID      ModuleID
	MetaTarget    *Type
}

// IsInvalid reports whether typ is nil or the poison TypeInvalid.
func (typ *Type) IsInvalid() bool {
	return typ == nil || typ.Kind == TypeInvalid
}

// IsInt reports whether typ is a concrete integer type.
func (typ *Type) IsInt() bool {
	return typ != nil && typ.Kind == TypeInt
}

// IsSignedInt reports whether typ is a signed integer type.
func (typ *Type) IsSignedInt() bool {
	return typ.IsInt() && typ.IntKind.IsSigned()
}

// IsBool reports whether typ is Bool.
func (typ *Type) IsBool() bool {
	return typ != nil && typ.Kind == TypeBool
}

// IsVoid reports whether typ is Void.
func (typ *Type) IsVoid() bool {
	return typ != nil && typ.Kind == TypeVoid
}

// IsNever reports whether typ is Never (the uninhabited bottom type).
func (typ *Type) IsNever() bool {
	return typ != nil && typ.Kind == TypeNever
}

// IsSlice reports whether typ is a slice type (`[]T` or `[]const T`).
func (typ *Type) IsSlice() bool {
	return typ != nil && typ.Kind == TypeSlice
}

// IsByteSlice reports whether typ is `[]Byte` or `[]const Byte`.
func (typ *Type) IsByteSlice() bool {
	return typ.IsSlice() && typ.SliceElem != nil &&
		typ.SliceElem.Kind == TypeInt && typ.SliceElem.IntKind == UInt8
}

// ContainsTypeParam reports whether typ or any of its nested components contains a TypeTypeParam.
func (typ *Type) ContainsTypeParam() bool {
	if typ == nil {
		return false
	}

	switch typ.Kind {
	case TypeTypeParam:
		return true
	case TypeSlice:
		return typ.SliceElem.ContainsTypeParam()
	case TypeArray:
		return typ.ArrayElem.ContainsTypeParam() || typ.ArrayLenParam != nil
	case TypePointer:
		return typ.PtrElem.ContainsTypeParam()
	case TypeStruct, TypeEnum, TypeFunc, TypeDynTrait, TypeMeta:
		return namedOrFuncContainsTypeParam(typ)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeDistinct, TypeTrait, TypeConstVal, TypeModule:
		return false
	}

	return false
}

func namedOrFuncContainsTypeParam(typ *Type) bool {
	switch typ.Kind {
	case TypeStruct:
		return structContainsTypeParam(typ.Struct)
	case TypeEnum:
		return enumContainsTypeParam(typ.Enum)
	case TypeFunc:
		return funcTypeContainsTypeParam(typ.Func)
	case TypeDynTrait:
		return dynTraitContainsTypeParam(typ.DynTrait)
	case TypeMeta:
		return typ.MetaTarget.ContainsTypeParam()
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice, TypeArray,
		TypePointer, TypeDistinct, TypeTypeParam, TypeTrait, TypeConstVal, TypeModule:
		return false
	}

	return false
}

func structContainsTypeParam(info *StructInfo) bool {
	if info == nil {
		return false
	}

	for _, arg := range info.TypeArgs {
		if arg.ContainsTypeParam() {
			return true
		}
	}

	return false
}

func enumContainsTypeParam(info *EnumInfo) bool {
	if info == nil {
		return false
	}

	for _, arg := range info.TypeArgs {
		if arg.ContainsTypeParam() {
			return true
		}
	}

	return false
}

func funcTypeContainsTypeParam(info *FuncTypeInfo) bool {
	if info == nil {
		return false
	}

	for _, param := range info.Params {
		if param.Type.ContainsTypeParam() {
			return true
		}
	}

	return info.Return.ContainsTypeParam()
}

// String renders typ in human-readable Temzunari syntax for diagnostics and debugging.
func (typ *Type) String() string {
	if typ == nil {
		return invalidTypeName
	}

	if label, ok := formatScalarType(typ); ok {
		return label
	}

	return formatCompoundType(typ)
}

func formatScalarType(typ *Type) (string, bool) {
	switch typ.Kind {
	case TypeInvalid:
		return invalidTypeName, true
	case TypeVoid:
		return typeNameVoid, true
	case TypeNever:
		return typeNameNever, true
	case TypeBool:
		return "Bool", true
	case TypeInt:
		return typ.IntKind.String(), true
	case TypeFloat:
		return typ.FloatKind.String(), true
	case TypeTypeParam:
		return typ.Name, true
	case TypeSlice, TypeArray, TypePointer, TypeStruct, TypeEnum, TypeDistinct, TypeTrait,
		TypeDynTrait, TypeConstVal, TypeFunc, TypeModule, TypeMeta:
		return "", false
	default:
		return unknownTypeName, true
	}
}

const unknownTypeName = "<unknown>"

func formatCompoundType(typ *Type) string {
	switch typ.Kind {
	case TypeSlice:
		return formatSliceType(typ)
	case TypeArray:
		return formatArrayType(typ)
	case TypePointer:
		return formatPointerType(typ)
	case TypeStruct:
		return formatStructType(typ)
	case TypeEnum:
		return formatEnumType(typ)
	case TypeDistinct, TypeTrait, TypeDynTrait, TypeConstVal, TypeFunc, TypeModule, TypeMeta:
		return formatNamedOrSpecialType(typ)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeTypeParam:
		return invalidTypeName
	}

	return unknownTypeName
}

func formatNamedOrSpecialType(typ *Type) string {
	switch typ.Kind {
	case TypeDistinct:
		return typ.Name
	case TypeTrait:
		return "trait " + typ.Name
	case TypeDynTrait:
		return formatDynTraitType(typ.DynTrait)
	case TypeConstVal:
		return formatConstValType(typ.ConstVal)
	case TypeFunc:
		return formatFuncType(typ.Func)
	case TypeModule:
		return "module " + typ.Name
	case TypeMeta:
		return "type " + typ.MetaTarget.String()
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice, TypeArray,
		TypePointer, TypeStruct, TypeEnum, TypeTypeParam:
		return invalidTypeName
	}

	return unknownTypeName
}

func formatSliceType(typ *Type) string {
	elemName := typ.SliceElem.String()
	if typ.SliceElem != nil && typ.SliceElem.Kind == TypeInt && typ.SliceElem.IntKind == UInt8 {
		elemName = "Byte"
	}

	if typ.SliceConst {
		return "[]const " + elemName
	}

	return "[]" + elemName
}

func formatStructType(typ *Type) string {
	if typ.Struct == nil {
		return typ.Name
	}

	if typ.Struct.IsTuple {
		return typ.Struct.Name
	}

	name := typ.Struct.Name
	if typ.Struct.ModulePath != "" && typ.Struct.ModulePath != "main" {
		name = typ.Struct.ModulePath + "." + name
	}

	if len(typ.Struct.TypeArgs) > 0 {
		name += formatTypeArgsList(typ.Struct.TypeArgs)
	}

	return name
}

func formatFuncType(info *FuncTypeInfo) string {
	if info == nil {
		return "function()"
	}

	var builder strings.Builder

	builder.WriteString("function")

	if len(info.TypeParams) > 0 {
		builder.WriteByte('<')

		for idx, typeParam := range info.TypeParams {
			if idx > 0 {
				builder.WriteString(", ")
			}

			builder.WriteString(typeParam.String())
		}

		builder.WriteByte('>')
	}

	builder.WriteByte('(')

	for idx, param := range info.Params {
		if idx > 0 {
			builder.WriteString(", ")
		}

		builder.WriteString(param.Name)
		builder.WriteString(": ")
		builder.WriteString(param.Type.String())
	}

	builder.WriteByte(')')

	if info.Return != nil && !info.Return.IsVoid() {
		builder.WriteString(": ")
		builder.WriteString(info.Return.String())
	}

	return builder.String()
}

type sliceCacheKey struct {
	elem    *Type
	isConst bool
}

type arrayCacheKey struct {
	elem   *Type
	length uint64
}

type arrayParamCacheKey struct {
	elem  *Type
	param *Type
}

type pointerCacheKey struct {
	elem    *Type
	isConst bool
	isMulti bool
}

// IsTuple reports whether typ is a structural tuple type `(A, B)`.
func (typ *Type) IsTuple() bool {
	return typ != nil && typ.Kind == TypeStruct && typ.Struct != nil && typ.Struct.IsTuple
}

// TypeTable interns canonical Temzunari types for a semantic analysis session.
type TypeTable struct {
	invalid     *Type
	void        *Type
	never       *Type
	boolType    *Type
	ints        [intKindCount]*Type
	floats      [floatKindCount]*Type
	constBytes  *Type
	slices      map[sliceCacheKey]*Type
	arrays      map[arrayCacheKey]*Type
	arrayParams map[arrayParamCacheKey]*Type
	pointers    map[pointerCacheKey]*Type
	structInsts map[string]*Type
	enumInsts   map[string]*Type
	tuples      map[string]*Type
	metas       map[*Type]*Type
	modules     map[ModuleID]*Type
	pointerSize uint64
	instDepth   int
}

// NewTypeTable creates a TypeTable pre-populated with all primitive types.
func NewTypeTable() *TypeTable {
	table := &TypeTable{
		invalid:     newSimpleType(TypeInvalid, invalidTypeName),
		void:        newSimpleType(TypeVoid, "Void"),
		never:       newSimpleType(TypeNever, typeNameNever),
		boolType:    newSimpleType(TypeBool, "Bool"),
		ints:        [intKindCount]*Type{},
		floats:      [floatKindCount]*Type{},
		constBytes:  nil,
		slices:      make(map[sliceCacheKey]*Type),
		arrays:      make(map[arrayCacheKey]*Type),
		arrayParams: make(map[arrayParamCacheKey]*Type),
		pointers:    make(map[pointerCacheKey]*Type),
		structInsts: make(map[string]*Type),
		enumInsts:   make(map[string]*Type),
		tuples:      make(map[string]*Type),
		metas:       make(map[*Type]*Type),
		modules:     make(map[ModuleID]*Type),
		pointerSize: pointerByteSize,
		instDepth:   0,
	}

	for kind := Int8; kind < intKindCount; kind++ {
		intType := newBaseType(TypeInt, kind.String(), NoModuleID)
		intType.IntKind = kind
		table.ints[kind] = intType
	}

	for kind := Float32; kind < floatKindCount; kind++ {
		floatType := newBaseType(TypeFloat, kind.String(), NoModuleID)
		floatType.FloatKind = kind
		table.floats[kind] = floatType
	}

	table.constBytes = table.Slice(table.ints[UInt8], true)

	return table
}

func newBaseType(kind TypeKind, name string, modID ModuleID) *Type {
	return &Type{
		Kind:          kind,
		Name:          name,
		IntKind:       IntInvalid,
		FloatKind:     FloatInvalid,
		SliceElem:     nil,
		SliceConst:    false,
		ArrayElem:     nil,
		ArrayLen:      0,
		ArrayLenParam: nil,
		PtrElem:       nil,
		PtrConst:      false,
		PtrMulti:      false,
		Struct:        nil,
		Enum:          nil,
		Distinct:      nil,
		Trait:         nil,
		DynTrait:      nil,
		ConstVal:      nil,
		Func:          nil,
		TypeParam:     nil,
		ModuleID:      modID,
		MetaTarget:    nil,
	}
}

func newSimpleType(kind TypeKind, name string) *Type {
	return newBaseType(kind, name, NoModuleID)
}

// Invalid returns the canonical poison type.
func (table *TypeTable) Invalid() *Type {
	return table.invalid
}

// Void returns the canonical Void type.
func (table *TypeTable) Void() *Type {
	return table.void
}

// Never returns the canonical Never bottom type.
func (table *TypeTable) Never() *Type {
	return table.never
}

// Bool returns the canonical Bool type.
func (table *TypeTable) Bool() *Type {
	return table.boolType
}

// Int returns the canonical integer type for kind, or Invalid if kind is invalid.
func (table *TypeTable) Int(kind IntKind) *Type {
	if kind <= IntInvalid || kind >= intKindCount {
		return table.invalid
	}

	return table.ints[kind]
}

// Byte returns the canonical Byte type (identical to UInt8).
func (table *TypeTable) Byte() *Type {
	return table.ints[UInt8]
}

// ConstBytes returns the canonical `[]const Byte` type used for string literals.
func (table *TypeTable) ConstBytes() *Type {
	return table.constBytes
}

// Slice returns the interned slice type for (elem, isConst).
func (table *TypeTable) Slice(elem *Type, isConst bool) *Type {
	if elem.IsInvalid() {
		return table.invalid
	}

	key := sliceCacheKey{
		elem:    elem,
		isConst: isConst,
	}

	if existing, ok := table.slices[key]; ok {
		return existing
	}

	created := newBaseType(TypeSlice, "", NoModuleID)
	created.SliceElem = elem
	created.SliceConst = isConst
	table.slices[key] = created

	return created
}

// NewStruct allocates a fresh nominal struct type.
func (table *TypeTable) NewStruct(info *StructInfo) *Type {
	typ := newBaseType(TypeStruct, info.Name, info.Module)
	typ.Struct = info

	return typ
}

// NewFunc allocates a function signature type.
func (table *TypeTable) NewFunc(info *FuncTypeInfo) *Type {
	typ := newBaseType(TypeFunc, "", NoModuleID)
	typ.Func = info

	return typ
}

// NewTypeParam allocates a distinct generic type parameter type.
func (table *TypeTable) NewTypeParam(info *TypeParamInfo) *Type {
	typ := newBaseType(TypeTypeParam, info.Name, NoModuleID)
	typ.TypeParam = info

	return typ
}

// ModuleType returns the interned module namespace type for modID.
func (table *TypeTable) ModuleType(modID ModuleID, path string) *Type {
	if existing, ok := table.modules[modID]; ok {
		return existing
	}

	created := newBaseType(TypeModule, path, modID)
	table.modules[modID] = created

	return created
}

// MetaType returns the interned meta-type wrapping target.
func (table *TypeTable) MetaType(target *Type) *Type {
	if target.IsInvalid() {
		return table.invalid
	}

	if existing, ok := table.metas[target]; ok {
		return existing
	}

	created := newBaseType(TypeMeta, target.Name, NoModuleID)
	created.MetaTarget = target
	table.metas[target] = created

	return created
}

// Identical reports whether left and right represent the exact same type.
func (table *TypeTable) Identical(left, right *Type) bool {
	if left == right {
		return true
	}

	if left == nil || right == nil || left.Kind != right.Kind {
		return false
	}

	switch left.Kind {
	case TypeInt:
		return left.IntKind == right.IntKind
	case TypeFloat:
		return left.FloatKind == right.FloatKind
	case TypeSlice, TypeArray, TypePointer, TypeMeta:
		return table.identicalComposite(left, right)
	case TypeStruct, TypeEnum, TypeDistinct, TypeFunc, TypeDynTrait, TypeConstVal:
		return table.identicalNominalOrFunc(left, right)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeTypeParam, TypeTrait, TypeModule:
		return false
	}

	return false
}

// Assignable reports whether a value of type src can be assigned to a slot of type dst.
// Poison (TypeInvalid) types return true to suppress cascading diagnostics.
// Mutable slices (`[]T`) widen implicitly to read-only slices (`[]const T`),
// and mutable pointers (`*T`) widen implicitly to read-only pointers (`*const T`).
func (table *TypeTable) Assignable(dst, src *Type) bool {
	if dst.IsInvalid() || src.IsInvalid() {
		return true
	}

	if src.IsNever() {
		return true
	}

	if table.Identical(dst, src) {
		return true
	}

	return table.canWidenSlice(dst, src) || table.canWidenPointer(dst, src)
}

// IsFormattable reports whether typ satisfies Phase 2's minimal `fmt.write<T>` constraint
// (`[]const Byte`, `[]Byte`, or any concrete integer type).
func (table *TypeTable) IsFormattable(typ *Type) bool {
	if typ.IsInvalid() {
		return true
	}

	if typ.Kind == TypeInt {
		return true
	}

	return typ.IsByteSlice()
}

// Substitute replaces generic TypeParam occurrences in typ according to bindings.
func (table *TypeTable) Substitute(typ *Type, bindings map[*Type]*Type) *Type {
	if typ == nil || len(bindings) == 0 {
		return typ
	}

	switch typ.Kind {
	case TypeTypeParam:
		return substituteTypeParam(typ, bindings)
	case TypeSlice, TypeArray, TypePointer, TypeMeta:
		return table.substituteWrapper(typ, bindings)
	case TypeStruct:
		return table.substituteStruct(typ, bindings)
	case TypeEnum:
		return table.substituteEnum(typ, bindings)
	case TypeFunc:
		return table.substituteFunc(typ, bindings)
	case TypeDynTrait:
		return table.substituteDynTrait(typ, bindings)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeDistinct, TypeTrait, TypeConstVal, TypeModule:
		return typ
	}

	return typ
}

func substituteTypeParam(typ *Type, bindings map[*Type]*Type) *Type {
	if bound, ok := bindings[typ]; ok {
		return bound
	}

	return typ
}

func (table *TypeTable) substituteWrapper(typ *Type, bindings map[*Type]*Type) *Type {
	switch typ.Kind {
	case TypeSlice:
		elem := table.Substitute(typ.SliceElem, bindings)
		if elem == typ.SliceElem {
			return typ
		}

		return table.Slice(elem, typ.SliceConst)
	case TypeArray:
		return table.substituteArrayType(typ, bindings)
	case TypePointer:
		return table.substitutePointerType(typ, bindings)
	case TypeMeta:
		target := table.Substitute(typ.MetaTarget, bindings)
		if target == typ.MetaTarget {
			return typ
		}

		return table.MetaType(target)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeStruct,
		TypeEnum, TypeDistinct, TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule:
		return typ
	}

	return typ
}

func (table *TypeTable) substituteArrayType(typ *Type, bindings map[*Type]*Type) *Type {
	elem := table.Substitute(typ.ArrayElem, bindings)

	if typ.ArrayLenParam != nil {
		boundLen := table.Substitute(typ.ArrayLenParam, bindings)
		if boundLen != nil && boundLen.Kind == TypeConstVal && boundLen.ConstVal != nil {
			return table.Array(elem, boundLen.ConstVal.UintVal)
		}

		if elem == typ.ArrayElem && boundLen == typ.ArrayLenParam {
			return typ
		}

		return table.ArrayWithParam(elem, boundLen)
	}

	if elem == typ.ArrayElem {
		return typ
	}

	return table.Array(elem, typ.ArrayLen)
}

func (table *TypeTable) substitutePointerType(typ *Type, bindings map[*Type]*Type) *Type {
	elem := table.Substitute(typ.PtrElem, bindings)
	if elem == typ.PtrElem {
		return typ
	}

	if typ.PtrMulti {
		return table.MultiPointer(elem, typ.PtrConst)
	}

	return table.Pointer(elem, typ.PtrConst)
}

func (table *TypeTable) identicalComposite(left, right *Type) bool {
	switch left.Kind {
	case TypeSlice:
		return left.SliceConst == right.SliceConst && table.Identical(left.SliceElem, right.SliceElem)
	case TypeArray:
		return table.identicalArrayTypes(left, right)
	case TypePointer:
		return table.identicalPointerTypes(left, right)
	case TypeMeta:
		return table.Identical(left.MetaTarget, right.MetaTarget)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeStruct,
		TypeEnum, TypeDistinct, TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule:
		return false
	}

	return false
}

func (table *TypeTable) identicalArrayTypes(left, right *Type) bool {
	return left.ArrayLen == right.ArrayLen &&
		table.Identical(left.ArrayLenParam, right.ArrayLenParam) &&
		table.Identical(left.ArrayElem, right.ArrayElem)
}

func (table *TypeTable) identicalPointerTypes(left, right *Type) bool {
	return left.PtrConst == right.PtrConst &&
		left.PtrMulti == right.PtrMulti &&
		table.Identical(left.PtrElem, right.PtrElem)
}

func (table *TypeTable) identicalNominalOrFunc(left, right *Type) bool {
	switch left.Kind {
	case TypeStruct:
		return table.identicalStructs(left.Struct, right.Struct)
	case TypeEnum:
		return table.identicalEnums(left.Enum, right.Enum)
	case TypeDistinct:
		return left.Distinct != nil && left.Distinct == right.Distinct
	case TypeFunc:
		return table.identicalFuncTypes(left.Func, right.Func)
	case TypeDynTrait:
		return table.identicalDynTraits(left.DynTrait, right.DynTrait)
	case TypeConstVal:
		return table.identicalConstVals(left.ConstVal, right.ConstVal)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice,
		TypeArray, TypePointer, TypeTypeParam, TypeTrait, TypeModule, TypeMeta:
		return false
	}

	return false
}

func (table *TypeTable) identicalFuncTypes(left, right *FuncTypeInfo) bool {
	if left == nil || right == nil || left.IsClosure || right.IsClosure {
		return false
	}

	return table.funcTypesCompatible(left, right)
}

func (table *TypeTable) identicalStructs(left, right *StructInfo) bool {
	if left == right {
		return true
	}

	if left == nil || right == nil {
		return false
	}

	if left.IsTuple || right.IsTuple {
		return left.IsTuple && right.IsTuple && table.identicalTypeSlice(left.TypeArgs, right.TypeArgs)
	}

	return left.Origin != nil && left.Origin == right.Origin && table.identicalTypeSlice(left.TypeArgs, right.TypeArgs)
}

func (table *TypeTable) identicalTypeSlice(left, right []*Type) bool {
	if len(left) != len(right) {
		return false
	}

	for idx := range left {
		if !table.Identical(left[idx], right[idx]) {
			return false
		}
	}

	return true
}

func (table *TypeTable) identicalEnums(left, right *EnumInfo) bool {
	if left == right {
		return true
	}

	if left == nil || right == nil || left.Origin == nil || left.Origin != right.Origin {
		return false
	}

	if len(left.TypeArgs) != len(right.TypeArgs) {
		return false
	}

	for idx := range left.TypeArgs {
		if !table.Identical(left.TypeArgs[idx], right.TypeArgs[idx]) {
			return false
		}
	}

	return true
}

func (table *TypeTable) canWidenSlice(dst, src *Type) bool {
	return dst.Kind == TypeSlice && src.Kind == TypeSlice &&
		dst.SliceConst && !src.SliceConst &&
		table.Identical(dst.SliceElem, src.SliceElem)
}

func (table *TypeTable) canWidenPointer(dst, src *Type) bool {
	return dst.Kind == TypePointer && src.Kind == TypePointer &&
		dst.PtrMulti == src.PtrMulti &&
		dst.PtrConst && !src.PtrConst &&
		table.Identical(dst.PtrElem, src.PtrElem)
}

func (table *TypeTable) substituteStruct(typ *Type, bindings map[*Type]*Type) *Type {
	if typ.Struct == nil || len(typ.Struct.TypeArgs) == 0 {
		return typ
	}

	changed := false
	nextArgs := make([]*Type, len(typ.Struct.TypeArgs))

	for idx, arg := range typ.Struct.TypeArgs {
		sub := table.Substitute(arg, bindings)
		nextArgs[idx] = sub

		if sub != arg {
			changed = true
		}
	}

	if !changed {
		return typ
	}

	if typ.Struct.IsTuple {
		return table.Tuple(nextArgs)
	}

	if typ.Struct.Origin == nil || typ.Struct.Origin.Type == nil {
		return typ
	}

	return table.InstantiateStruct(typ.Struct.Origin.Type, nextArgs)
}

func (table *TypeTable) substituteEnum(typ *Type, bindings map[*Type]*Type) *Type {
	if typ.Enum == nil || len(typ.Enum.TypeArgs) == 0 {
		return typ
	}

	changed := false
	nextArgs := make([]*Type, len(typ.Enum.TypeArgs))

	for idx, arg := range typ.Enum.TypeArgs {
		sub := table.Substitute(arg, bindings)
		nextArgs[idx] = sub

		if sub != arg {
			changed = true
		}
	}

	if !changed || typ.Enum.Origin == nil || typ.Enum.Origin.Type == nil {
		return typ
	}

	return table.InstantiateEnum(typ.Enum.Origin.Type, nextArgs)
}

func (table *TypeTable) substituteFunc(typ *Type, bindings map[*Type]*Type) *Type {
	if typ.Func == nil {
		return typ
	}

	changed := false
	nextParams := make([]*ParamInfo, len(typ.Func.Params))

	for idx, param := range typ.Func.Params {
		sub := table.Substitute(param.Type, bindings)
		if sub != param.Type {
			changed = true
		}

		nextParams[idx] = &ParamInfo{
			Name:      param.Name,
			Type:      sub,
			Span:      param.Span,
			OmitLabel: param.OmitLabel,
		}
	}

	nextRet := table.Substitute(typ.Func.Return, bindings)
	if nextRet != typ.Func.Return {
		changed = true
	}

	if !changed {
		return typ
	}

	return table.NewFunc(&FuncTypeInfo{
		TypeParams:    typ.Func.TypeParams,
		Params:        nextParams,
		Return:        nextRet,
		ReturnCapture: typ.Func.ReturnCapture,
		Bounds:        typ.Func.Bounds,
		IsClosure:     typ.Func.IsClosure,
		Captures:      typ.Func.Captures,
		ExternABI:     typ.Func.ExternABI,
		IsVariadic:    typ.Func.IsVariadic,
	})
}
