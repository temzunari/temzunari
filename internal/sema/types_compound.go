package sema

import (
	"fmt"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	pointerByteSize = 8
	sliceByteSize   = 16
	bitsPerByte     = 8
)

// FloatKind identifies a concrete IEEE 754 floating-point type.
type FloatKind uint8

const (
	// FloatInvalid represents a non-float type.
	FloatInvalid FloatKind = iota
	// Float32 represents the 32-bit floating-point type `Float32`.
	Float32
	// Float64 represents the 64-bit floating-point type `Float64`.
	Float64

	floatKindCount
)

// BitWidth returns the bit width of kind (32 or 64).
func (kind FloatKind) BitWidth() int {
	switch kind {
	case Float32:
		return bitWidth32
	case Float64:
		return bitWidth64
	case FloatInvalid, floatKindCount:
		return 0
	}

	return 0
}

// String returns the canonical Temzunari type name for kind.
func (kind FloatKind) String() string {
	switch kind {
	case Float32:
		return "Float32"
	case Float64:
		return "Float64"
	case FloatInvalid, floatKindCount:
		return "<invalid float>"
	}

	return "<invalid float>"
}

// FloatKindFromSuffix maps an AST float literal suffix to FloatKind.
func FloatKindFromSuffix(suffix ast.FloatSuffix) FloatKind {
	switch suffix {
	case ast.FloatSuffixF32:
		return Float32
	case ast.FloatSuffixF64:
		return Float64
	case ast.FloatSuffixInvalid:
		return FloatInvalid
	}

	return FloatInvalid
}

// VariantInfo describes a single variant in an enum type.
type VariantInfo struct {
	Name   string
	Tag    uint16
	Fields []*ParamInfo
	Decl   *ast.EnumVariant
}

// EnumInfo describes a nominal algebraic data type (enum) definition or instantiation.
type EnumInfo struct {
	Name       string
	Module     ModuleID
	ModulePath string
	Origin     *Symbol
	Decl       *ast.TypeDecl
	TypeParams []*Type
	TypeArgs   []*Type
	Variants   []*VariantInfo
}

// Variant looks up an enum variant by name.
func (info *EnumInfo) Variant(name string) (*VariantInfo, bool) {
	if info == nil {
		return nil, false
	}

	for _, variant := range info.Variants {
		if variant.Name == name {
			return variant, true
		}
	}

	return nil, false
}

// DistinctInfo describes a nominal distinct type (`type Port UInt16;`).
type DistinctInfo struct {
	Name       string
	Module     ModuleID
	ModulePath string
	Decl       *ast.TypeDecl
	Underlying *Type
}

// TraitBoundInfo represents a resolved trait or callable constraint in a `where` clause.
type TraitBoundInfo struct {
	Trait            *TraitInfo
	TypeArgs         []*Type
	AssocConstraints map[string]*Type
	Callable         *FuncTypeInfo
}

// TraitMethodInfo describes a method declared inside a trait.
type TraitMethodInfo struct {
	Name       string
	Symbol     *Symbol
	HasDefault bool
	Decl       *ast.FunctionDecl
}

// TraitInfo describes a resolved trait declaration.
type TraitInfo struct {
	Name        string
	Module      ModuleID
	ModulePath  string
	Symbol      *Symbol
	Decl        *ast.TraitDecl
	TypeParams  []*Type
	SuperTraits []*TraitBoundInfo
	AssocTypes  []string
	Methods     []*TraitMethodInfo
}

// Method looks up a trait method by name.
func (info *TraitInfo) Method(name string) (*TraitMethodInfo, bool) {
	if info == nil {
		return nil, false
	}

	for _, method := range info.Methods {
		if method.Name == name {
			return method, true
		}
	}

	return nil, false
}

// HasAssocType reports whether the trait declares an associated type with the given name.
func (info *TraitInfo) HasAssocType(name string) bool {
	if info == nil {
		return false
	}

	return slices.Contains(info.AssocTypes, name)
}

// CaptureInfo describes a single variable captured by a closure.
type CaptureInfo struct {
	Name      string
	Symbol    *Symbol
	ByPointer bool
	Type      *Type
	Span      source.Span
}

// ImplInfo records an inherent or trait `implement` block.
type ImplInfo struct {
	Module     ModuleID
	Decl       *ast.ImplementDecl
	TypeParams []*Type
	Trait      *TraitInfo
	TraitArgs  []*Type
	Target     *Type
	Bounds     map[*Type][]*TraitBoundInfo
	AssocTypes map[string]*Type
	Methods    map[string]*Symbol
	MethodList []*Symbol
}

// IsFloat reports whether typ is Float32 or Float64.
func (typ *Type) IsFloat() bool {
	return typ != nil && typ.Kind == TypeFloat
}

// IsArray reports whether typ is a fixed-size array type (`[N]T`).
func (typ *Type) IsArray() bool {
	return typ != nil && typ.Kind == TypeArray
}

// IsPointer reports whether typ is a single-object pointer (`*T` or `*const T`).
func (typ *Type) IsPointer() bool {
	return typ != nil && typ.Kind == TypePointer
}

// IsEnum reports whether typ is an enum ADT type.
func (typ *Type) IsEnum() bool {
	return typ != nil && typ.Kind == TypeEnum
}

// IsDistinct reports whether typ is a nominal distinct type.
func (typ *Type) IsDistinct() bool {
	return typ != nil && typ.Kind == TypeDistinct
}

// IsTrait reports whether typ is a trait reference.
func (typ *Type) IsTrait() bool {
	return typ != nil && typ.Kind == TypeTrait
}

// Float returns the canonical float type for kind.
func (table *TypeTable) Float(kind FloatKind) *Type {
	if kind <= FloatInvalid || kind >= floatKindCount {
		return table.invalid
	}

	return table.floats[kind]
}

// Array returns the interned fixed-size array type `[length]elem`.
func (table *TypeTable) Array(elem *Type, length uint64) *Type {
	if elem.IsInvalid() {
		return table.invalid
	}

	key := arrayCacheKey{elem: elem, length: length}
	if existing, ok := table.arrays[key]; ok {
		return existing
	}

	created := newBaseType(TypeArray, "", NoModuleID)
	created.ArrayElem = elem
	created.ArrayLen = length
	table.arrays[key] = created

	return created
}

// Pointer returns the interned pointer type (`*elem` or `*const elem`).
func (table *TypeTable) Pointer(elem *Type, isConst bool) *Type {
	if elem.IsInvalid() {
		return table.invalid
	}

	key := pointerCacheKey{elem: elem, isConst: isConst}
	if existing, ok := table.pointers[key]; ok {
		return existing
	}

	created := newBaseType(TypePointer, "", NoModuleID)
	created.PtrElem = elem
	created.PtrConst = isConst
	table.pointers[key] = created

	return created
}

// NewEnum allocates a nominal enum type.
func (table *TypeTable) NewEnum(info *EnumInfo) *Type {
	typ := newBaseType(TypeEnum, info.Name, info.Module)
	typ.Enum = info

	return typ
}

// NewDistinct allocates a nominal distinct type.
func (table *TypeTable) NewDistinct(info *DistinctInfo) *Type {
	typ := newBaseType(TypeDistinct, info.Name, info.Module)
	typ.Distinct = info

	return typ
}

// NewTrait allocates a trait type wrapper.
func (table *TypeTable) NewTrait(info *TraitInfo) *Type {
	typ := newBaseType(TypeTrait, info.Name, info.Module)
	typ.Trait = info

	return typ
}

// InstantiateStruct returns the interned concrete instantiation of a generic struct type.
func (table *TypeTable) InstantiateStruct(base *Type, typeArgs []*Type) *Type {
	if base == nil || base.Kind != TypeStruct || base.Struct == nil {
		return table.invalid
	}

	if len(base.Struct.TypeParams) == 0 || len(typeArgs) == 0 {
		return base
	}

	origin := base.Struct.Origin
	if origin == nil {
		return base
	}

	key := makeInstantiationKey(origin.ID, typeArgs)
	if existing, ok := table.structInsts[key]; ok {
		return existing
	}

	bindings := buildTypeBindings(base.Struct.TypeParams, typeArgs)
	instInfo := &StructInfo{
		Name:       base.Struct.Name,
		Module:     base.Struct.Module,
		ModulePath: base.Struct.ModulePath,
		Origin:     origin,
		Decl:       base.Struct.Decl,
		TypeParams: base.Struct.TypeParams,
		TypeArgs:   append([]*Type(nil), typeArgs...),
		Fields:     nil,
	}

	instType := table.NewStruct(instInfo)
	table.structInsts[key] = instType

	if len(base.Struct.Fields) > 0 {
		fields := make([]*FieldInfo, len(base.Struct.Fields))
		for idx, field := range base.Struct.Fields {
			fields[idx] = &FieldInfo{
				Name:   field.Name,
				Public: field.Public,
				Type:   table.Substitute(field.Type, bindings),
				Index:  field.Index,
				Decl:   field.Decl,
				Symbol: field.Symbol,
			}
		}

		instInfo.Fields = fields
	}

	return instType
}

// InstantiateEnum returns the interned concrete instantiation of a generic enum type.
func (table *TypeTable) InstantiateEnum(base *Type, typeArgs []*Type) *Type {
	if base == nil || base.Kind != TypeEnum || base.Enum == nil {
		return table.invalid
	}

	if len(base.Enum.TypeParams) == 0 || len(typeArgs) == 0 {
		return base
	}

	origin := base.Enum.Origin
	if origin == nil {
		return base
	}

	key := makeInstantiationKey(origin.ID, typeArgs)
	if existing, ok := table.enumInsts[key]; ok {
		return existing
	}

	bindings := buildTypeBindings(base.Enum.TypeParams, typeArgs)
	instInfo := &EnumInfo{
		Name:       base.Enum.Name,
		Module:     base.Enum.Module,
		ModulePath: base.Enum.ModulePath,
		Origin:     origin,
		Decl:       base.Enum.Decl,
		TypeParams: base.Enum.TypeParams,
		TypeArgs:   append([]*Type(nil), typeArgs...),
		Variants:   nil,
	}

	instType := table.NewEnum(instInfo)
	table.enumInsts[key] = instType

	if len(base.Enum.Variants) > 0 {
		instInfo.Variants = table.instantiateEnumVariants(base.Enum.Variants, bindings)
	}

	return instType
}

// CanZeroInit reports whether a variable of type typ can be declared without an initializer.
func (table *TypeTable) CanZeroInit(typ *Type) bool {
	if typ.IsInvalid() {
		return true
	}

	switch typ.Kind {
	case TypeBool, TypeInt, TypeFloat, TypeSlice:
		return true
	case TypeArray:
		return table.CanZeroInit(typ.ArrayElem)
	case TypeDistinct:
		return typ.Distinct != nil && table.CanZeroInit(typ.Distinct.Underlying)
	case TypeStruct:
		return table.canZeroInitStruct(typ.Struct)
	case TypeInvalid, TypePointer, TypeEnum, TypeFunc, TypeTypeParam, TypeTrait, TypeModule, TypeMeta, TypeVoid:
		return false
	}

	return false
}

// IsLosslessIntConversion reports whether converting src -> dst never loses range or sign.
func IsLosslessIntConversion(dst, src IntKind) bool {
	if dst == IntInvalid || src == IntInvalid {
		return false
	}

	if dst == src {
		return true
	}

	dstSigned := dst.IsSigned()
	srcSigned := src.IsSigned()

	if dstSigned == srcSigned {
		return dst.BitWidth() >= src.BitWidth()
	}

	if dstSigned && !srcSigned {
		return dst.BitWidth() > src.BitWidth()
	}

	return false
}

// SizeOf returns the compile-time byte size of typ for `builtin.size_of<T>()`.
func (table *TypeTable) SizeOf(typ *Type) uint64 {
	if typ == nil {
		return 0
	}

	switch typ.Kind {
	case TypeBool:
		return 1
	case TypeInt:
		return bitWidthToBytes(typ.IntKind.BitWidth())
	case TypeFloat:
		return bitWidthToBytes(typ.FloatKind.BitWidth())
	case TypePointer, TypeFunc:
		return pointerByteSize
	case TypeSlice:
		return sliceByteSize
	case TypeArray:
		return typ.ArrayLen * table.SizeOf(typ.ArrayElem)
	case TypeDistinct, TypeStruct, TypeEnum:
		return table.nominalSizeOf(typ)
	case TypeInvalid, TypeVoid, TypeTypeParam, TypeTrait, TypeModule, TypeMeta:
		return 0
	}

	return 0
}

func bitWidthToBytes(bits int) uint64 {
	if bits <= 0 {
		return 0
	}

	return uint64(bits) / bitsPerByte
}

func (table *TypeTable) instantiateEnumVariants(
	baseVariants []*VariantInfo,
	bindings map[*Type]*Type,
) []*VariantInfo {
	variants := make([]*VariantInfo, len(baseVariants))

	for idx, variant := range baseVariants {
		fields := make([]*ParamInfo, len(variant.Fields))
		for fIdx, field := range variant.Fields {
			fields[fIdx] = &ParamInfo{
				Name: field.Name,
				Type: table.Substitute(field.Type, bindings),
				Span: field.Span,
			}
		}

		variants[idx] = &VariantInfo{
			Name:   variant.Name,
			Tag:    variant.Tag,
			Fields: fields,
			Decl:   variant.Decl,
		}
	}

	return variants
}

func (table *TypeTable) canZeroInitStruct(info *StructInfo) bool {
	if info == nil {
		return false
	}

	for _, field := range info.Fields {
		if !table.CanZeroInit(field.Type) {
			return false
		}
	}

	return true
}

func (table *TypeTable) nominalSizeOf(typ *Type) uint64 {
	switch typ.Kind {
	case TypeDistinct:
		if typ.Distinct != nil {
			return table.SizeOf(typ.Distinct.Underlying)
		}

		return 0
	case TypeStruct:
		return table.structSizeOf(typ.Struct)
	case TypeEnum:
		return table.enumSizeOf(typ.Enum)
	case TypeInvalid, TypeVoid, TypeBool, TypeInt, TypeFloat, TypeSlice, TypeArray,
		TypePointer, TypeFunc, TypeTypeParam, TypeTrait, TypeModule, TypeMeta:
		return 0
	}

	return 0
}

func (table *TypeTable) structSizeOf(info *StructInfo) uint64 {
	if info == nil {
		return 0
	}

	var total uint64

	for _, field := range info.Fields {
		total += table.SizeOf(field.Type)
	}

	return total
}

func (table *TypeTable) enumSizeOf(info *EnumInfo) uint64 {
	if info == nil {
		return 0
	}

	var maxPayload uint64

	for _, variant := range info.Variants {
		var size uint64

		for _, field := range variant.Fields {
			size += table.SizeOf(field.Type)
		}

		if size > maxPayload {
			maxPayload = size
		}
	}

	return pointerByteSize + maxPayload
}

func formatArrayType(typ *Type) string {
	elemName := typ.ArrayElem.String()
	if typ.ArrayElem != nil && typ.ArrayElem.Kind == TypeInt && typ.ArrayElem.IntKind == UInt8 {
		elemName = "Byte"
	}

	return fmt.Sprintf("[%dusize]%s", typ.ArrayLen, elemName)
}

func formatPointerType(typ *Type) string {
	if typ.PtrConst {
		return "*const " + typ.PtrElem.String()
	}

	return "*" + typ.PtrElem.String()
}

func formatEnumType(typ *Type) string {
	if typ.Enum == nil {
		return typ.Name
	}

	name := typ.Enum.Name
	if typ.Enum.ModulePath != "" && typ.Enum.ModulePath != "main" {
		name = typ.Enum.ModulePath + "." + name
	}

	if len(typ.Enum.TypeArgs) == 0 {
		return name
	}

	return name + formatTypeArgsList(typ.Enum.TypeArgs)
}

func formatTypeArgsList(args []*Type) string {
	var builder strings.Builder

	builder.WriteByte('<')

	for idx, arg := range args {
		if idx > 0 {
			builder.WriteString(", ")
		}

		builder.WriteString(arg.String())
	}

	builder.WriteByte('>')

	return builder.String()
}

func (table *TypeTable) funcTypesCompatible(left, right *FuncTypeInfo) bool {
	if left == nil || right == nil {
		return false
	}

	if len(left.Params) != len(right.Params) {
		return false
	}

	for idx := range left.Params {
		if !table.Identical(left.Params[idx].Type, right.Params[idx].Type) {
			return false
		}
	}

	return table.Identical(left.Return, right.Return)
}
