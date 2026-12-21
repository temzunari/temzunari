package sema

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	pointerByteSize   = 8
	sliceByteSize     = 16
	bitsPerByte       = 8
	fatPointerWords   = 2
	decimalNumberBase = 10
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
	Origin     *Symbol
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
	Module            ModuleID
	Decl              *ast.ImplementDecl
	TypeParams        []*Type
	Trait             *TraitInfo
	TraitArgs         []*Type
	Target            *Type
	Bounds            map[*Type][]*TraitBoundInfo
	AssocTypes        map[string]*Type
	Methods           map[string]*Symbol
	MethodList        []*Symbol
	DefaultMethodSyms map[*Symbol]bool
}

// DynTraitInfo describes a trait object type (`dyn Trait<Args, Assoc = T>`).
type DynTraitInfo struct {
	Trait         *TraitInfo
	TypeArgs      []*Type
	AssocBindings map[string]*Type
}

// ConstValInfo stores a concrete compile-time constant generic argument value.
type ConstValInfo struct {
	Type     *Type
	IntVal   int64
	UintVal  uint64
	BoolVal  bool
	IsSigned bool
}

// IsMultiPointer reports whether typ is an arithmetic multi-element pointer (`[*]T` or `[*]const T`).
func (typ *Type) IsMultiPointer() bool {
	return typ != nil && typ.Kind == TypePointer && typ.PtrMulti
}

// IsSinglePointer reports whether typ is a single-object pointer (`*T` or `*const T`).
func (typ *Type) IsSinglePointer() bool {
	return typ != nil && typ.Kind == TypePointer && !typ.PtrMulti
}

// IsDynPointer reports whether typ is a trait object fat pointer (`*dyn Trait` or `*const dyn Trait`).
func (typ *Type) IsDynPointer() bool {
	return typ != nil && typ.Kind == TypePointer && !typ.PtrMulti &&
		typ.PtrElem != nil && typ.PtrElem.Kind == TypeDynTrait
}

// IsConstParam reports whether typ is a const generic parameter.
func (typ *Type) IsConstParam() bool {
	return typ != nil && typ.Kind == TypeTypeParam && typ.TypeParam != nil && typ.TypeParam.IsConst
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

// SetPointerSize configures the target pointer size (in bytes) for SizeOf/AlignOf.
func (table *TypeTable) SetPointerSize(size uint64) {
	if size > 0 {
		table.pointerSize = size
	}
}

// ArrayWithParam returns an array type whose length is a const generic parameter (`[N]elem`).
func (table *TypeTable) ArrayWithParam(elem, param *Type) *Type {
	if elem.IsInvalid() {
		return table.invalid
	}

	key := arrayParamCacheKey{elem: elem, param: param}
	if existing, ok := table.arrayParams[key]; ok {
		return existing
	}

	created := newBaseType(TypeArray, "", NoModuleID)
	created.ArrayElem = elem
	created.ArrayLenParam = param
	table.arrayParams[key] = created

	return created
}

// Pointer returns the interned single-object pointer type (`*elem` or `*const elem`).
func (table *TypeTable) Pointer(elem *Type, isConst bool) *Type {
	return table.pointerInternal(elem, isConst, false)
}

// MultiPointer returns the interned multi-element pointer type (`[*]elem` or `[*]const elem`).
func (table *TypeTable) MultiPointer(elem *Type, isConst bool) *Type {
	return table.pointerInternal(elem, isConst, true)
}

func (table *TypeTable) pointerInternal(elem *Type, isConst, isMulti bool) *Type {
	if elem.IsInvalid() {
		return table.invalid
	}

	key := pointerCacheKey{elem: elem, isConst: isConst, isMulti: isMulti}
	if existing, ok := table.pointers[key]; ok {
		return existing
	}

	created := newBaseType(TypePointer, "", NoModuleID)
	created.PtrElem = elem
	created.PtrConst = isConst
	created.PtrMulti = isMulti
	table.pointers[key] = created

	return created
}

// NewDynTrait allocates a trait object type (`dyn Trait<...>`).
func (table *TypeTable) NewDynTrait(info *DynTraitInfo) *Type {
	name := ""
	modID := NoModuleID

	if info != nil && info.Trait != nil {
		name = info.Trait.Name
		modID = info.Trait.Module
	}

	typ := newBaseType(TypeDynTrait, name, modID)
	typ.DynTrait = info

	return typ
}

// NewConstVal allocates a compile-time constant generic argument type node.
func (table *TypeTable) NewConstVal(info *ConstValInfo) *Type {
	typ := newBaseType(TypeConstVal, "", NoModuleID)
	typ.ConstVal = info

	return typ
}

// Tuple returns the interned structural tuple type for elems (or Void when len(elems) == 0).
func (table *TypeTable) Tuple(elems []*Type) *Type {
	if len(elems) == 0 {
		return table.void
	}

	key := makeTupleCacheKey(elems)
	if existing, ok := table.tuples[key]; ok {
		return existing
	}

	fields := make([]*FieldInfo, len(elems))
	for idx, elem := range elems {
		fields[idx] = &FieldInfo{
			Name:           strconv.Itoa(idx),
			Public:         true,
			PackageVisible: false,
			Type:           elem,
			Index:          idx,
			Decl:           nil,
			Symbol:         nil,
		}
	}

	name := formatTupleTypeName(elems)
	info := &StructInfo{
		Name:       name,
		Module:     NoModuleID,
		ModulePath: "",
		Origin:     nil,
		Decl:       nil,
		IsTuple:    true,
		TypeParams: nil,
		TypeArgs:   slices.Clone(elems),
		Fields:     fields,
	}

	typ := table.NewStruct(info)
	table.tuples[key] = typ

	return typ
}

func makeTupleCacheKey(elems []*Type) string {
	return makeInstantiationKey(0, elems)
}

func formatTupleTypeName(elems []*Type) string {
	var buf strings.Builder

	buf.WriteByte('(')

	for idx, elem := range elems {
		if idx > 0 {
			buf.WriteString(", ")
		}

		buf.WriteString(elem.String())
	}

	if len(elems) == 1 {
		buf.WriteByte(',')
	}

	buf.WriteByte(')')

	return buf.String()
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

const maxTypeInstDepth = 64

// InstantiateStruct returns the interned concrete instantiation of a generic struct type.
func (table *TypeTable) InstantiateStruct(base *Type, typeArgs []*Type) *Type {
	if base == nil || base.Kind != TypeStruct || base.Struct == nil {
		return table.invalid
	}

	if len(base.Struct.TypeParams) == 0 || len(typeArgs) == 0 || base.Struct.Origin == nil {
		return base
	}

	return table.instantiateNominal(base.Struct.Origin, typeArgs, table.structInsts, func() *Type {
		return table.buildStructInst(base.Struct, typeArgs)
	})
}

// InstantiateEnum returns the interned concrete instantiation of a generic enum type.
func (table *TypeTable) InstantiateEnum(base *Type, typeArgs []*Type) *Type {
	if base == nil || base.Kind != TypeEnum || base.Enum == nil {
		return table.invalid
	}

	if len(base.Enum.TypeParams) == 0 || len(typeArgs) == 0 || base.Enum.Origin == nil {
		return base
	}

	return table.instantiateNominal(base.Enum.Origin, typeArgs, table.enumInsts, func() *Type {
		return table.buildEnumInst(base.Enum, typeArgs)
	})
}

func (table *TypeTable) buildStructInst(baseInfo *StructInfo, typeArgs []*Type) *Type {
	bindings := buildTypeBindings(baseInfo.TypeParams, typeArgs)
	instInfo := &StructInfo{
		Name:       baseInfo.Name,
		Module:     baseInfo.Module,
		ModulePath: baseInfo.ModulePath,
		Origin:     baseInfo.Origin,
		Decl:       baseInfo.Decl,
		IsTuple:    baseInfo.IsTuple,
		TypeParams: baseInfo.TypeParams,
		TypeArgs:   append([]*Type(nil), typeArgs...),
		Fields:     nil,
	}

	instType := table.NewStruct(instInfo)
	table.structInsts[makeInstantiationKey(baseInfo.Origin.ID, typeArgs)] = instType

	if len(baseInfo.Fields) > 0 {
		instInfo.Fields = table.instantiateStructFields(baseInfo.Fields, bindings)
	}

	return instType
}

func (table *TypeTable) instantiateStructFields(baseFields []*FieldInfo, bindings map[*Type]*Type) []*FieldInfo {
	fields := make([]*FieldInfo, len(baseFields))
	for idx, field := range baseFields {
		fields[idx] = &FieldInfo{
			Name:           field.Name,
			Public:         field.Public,
			PackageVisible: field.PackageVisible,
			Type:           table.Substitute(field.Type, bindings),
			Index:          field.Index,
			Decl:           field.Decl,
			Symbol:         field.Symbol,
		}
	}

	return fields
}

func (table *TypeTable) buildEnumInst(baseInfo *EnumInfo, typeArgs []*Type) *Type {
	bindings := buildTypeBindings(baseInfo.TypeParams, typeArgs)
	instInfo := &EnumInfo{
		Name:       baseInfo.Name,
		Module:     baseInfo.Module,
		ModulePath: baseInfo.ModulePath,
		Origin:     baseInfo.Origin,
		Decl:       baseInfo.Decl,
		TypeParams: baseInfo.TypeParams,
		TypeArgs:   append([]*Type(nil), typeArgs...),
		Variants:   nil,
	}

	instType := table.NewEnum(instInfo)
	table.enumInsts[makeInstantiationKey(baseInfo.Origin.ID, typeArgs)] = instType

	if len(baseInfo.Variants) > 0 {
		instInfo.Variants = table.instantiateEnumVariants(baseInfo.Variants, bindings)
	}

	return instType
}

func (table *TypeTable) instantiateNominal(
	origin *Symbol,
	typeArgs []*Type,
	cache map[string]*Type,
	build func() *Type,
) *Type {
	key := makeInstantiationKey(origin.ID, typeArgs)
	if existing, ok := cache[key]; ok {
		return existing
	}

	if table.instDepth >= maxTypeInstDepth {
		return table.invalid
	}

	table.instDepth++
	defer func() {
		table.instDepth--
	}()

	return build()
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
	case TypeInvalid, TypePointer, TypeEnum, TypeFunc, TypeTypeParam,
		TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta, TypeVoid, TypeNever:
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

// SizeOf returns the compile-time byte size of typ matching layout.Engine.
func (table *TypeTable) SizeOf(typ *Type) uint64 {
	size, _ := table.sizeAndAlignOf(typ, make(map[*Type]bool))

	return size
}

// AlignOf returns the compile-time byte alignment of typ matching layout.Engine.
func (table *TypeTable) AlignOf(typ *Type) uint64 {
	_, align := table.sizeAndAlignOf(typ, make(map[*Type]bool))

	return align
}

func (table *TypeTable) sizeAndAlignOf(typ *Type, visiting map[*Type]bool) (uint64, uint64) {
	if typ == nil || visiting[typ] {
		return 0, 1
	}

	if size, align, ok := table.scalarSizeAndAlignOf(typ); ok {
		return size, align
	}

	return table.compositeSizeAndAlignOf(typ, visiting)
}

func (table *TypeTable) scalarSizeAndAlignOf(typ *Type) (uint64, uint64, bool) {
	ptrSize := table.pointerSize
	if ptrSize == 0 {
		ptrSize = pointerByteSize
	}

	switch typ.Kind {
	case TypeBool:
		return 1, 1, true
	case TypeInt:
		return intSizeAndAlign(typ.IntKind, ptrSize)
	case TypeFloat:
		sz := bitWidthToBytes(typ.FloatKind.BitWidth())

		return sz, max(sz, 1), true
	case TypePointer:
		if typ.IsDynPointer() {
			return fatPointerWords * ptrSize, ptrSize, true
		}

		return ptrSize, ptrSize, true
	case TypeSlice:
		return fatPointerWords * ptrSize, ptrSize, true
	case TypeInvalid, TypeVoid, TypeNever, TypeArray, TypeStruct, TypeEnum, TypeDistinct,
		TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return 0, 1, false
	}

	return 0, 1, false
}

func intSizeAndAlign(kind IntKind, ptrSize uint64) (uint64, uint64, bool) {
	if kind == ISize || kind == USize {
		return ptrSize, ptrSize, true
	}

	sz := bitWidthToBytes(kind.BitWidth())

	return sz, max(sz, 1), true
}

func (table *TypeTable) compositeSizeAndAlignOf(typ *Type, visiting map[*Type]bool) (uint64, uint64) {
	switch typ.Kind {
	case TypeFunc:
		return table.funcSizeAndAlignOf(typ.Func, visiting)
	case TypeArray:
		elemSize, elemAlign := table.sizeAndAlignOf(typ.ArrayElem, visiting)
		stride := alignUpU64(elemSize, elemAlign)

		return typ.ArrayLen * stride, elemAlign
	case TypeDistinct, TypeStruct, TypeEnum:
		visiting[typ] = true
		defer delete(visiting, typ)

		return table.nominalSizeAndAlignOf(typ, visiting)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice, TypePointer,
		TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return 0, 1
	}

	return 0, 1
}

func (table *TypeTable) funcSizeAndAlignOf(info *FuncTypeInfo, visiting map[*Type]bool) (uint64, uint64) {
	if info == nil || !info.IsClosure || len(info.Captures) == 0 {
		return pointerByteSize, pointerByteSize
	}

	fields := make([]sizeAlignPair, 0, 1+len(info.Captures))
	fields = append(fields, sizeAlignPair{size: pointerByteSize, align: pointerByteSize})

	for _, capInfo := range info.Captures {
		if capInfo.ByPointer {
			fields = append(fields, sizeAlignPair{size: pointerByteSize, align: pointerByteSize})

			continue
		}

		sz, al := table.sizeAndAlignOf(capInfo.Type, visiting)
		fields = append(fields, sizeAlignPair{size: sz, align: al})
	}

	return layoutFieldsSequential(fields)
}

type sizeAlignPair struct {
	size  uint64
	align uint64
}

func alignUpU64(val, align uint64) uint64 {
	if align <= 1 {
		return val
	}

	rem := val % align
	if rem == 0 {
		return val
	}

	return val + (align - rem)
}

func layoutFieldsPacked(fields []sizeAlignPair) (uint64, uint64) {
	sorted := slices.Clone(fields)
	slices.SortStableFunc(sorted, func(left, right sizeAlignPair) int {
		if left.align != right.align {
			if left.align > right.align {
				return -1
			}

			return 1
		}

		if left.size != right.size {
			if left.size > right.size {
				return -1
			}

			return 1
		}

		return 0
	})

	return layoutFieldsSequential(sorted)
}

func layoutFieldsSequential(fields []sizeAlignPair) (uint64, uint64) {
	var (
		offset   uint64
		maxAlign uint64 = 1
	)

	for _, field := range fields {
		align := max(field.align, 1)
		if align > maxAlign {
			maxAlign = align
		}

		offset = alignUpU64(offset, align) + field.size
	}

	return alignUpU64(offset, maxAlign), maxAlign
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
				Name:      field.Name,
				Type:      table.Substitute(field.Type, bindings),
				Span:      field.Span,
				OmitLabel: field.OmitLabel,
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

func (table *TypeTable) nominalSizeAndAlignOf(typ *Type, visiting map[*Type]bool) (uint64, uint64) {
	switch typ.Kind {
	case TypeDistinct:
		if typ.Distinct != nil {
			return table.sizeAndAlignOf(typ.Distinct.Underlying, visiting)
		}

		return 0, 1
	case TypeStruct:
		return table.structSizeAndAlignOf(typ.Struct, visiting)
	case TypeEnum:
		return table.enumSizeAndAlignOf(typ.Enum, visiting)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat, TypeSlice, TypeArray,
		TypePointer, TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return 0, 1
	}

	return 0, 1
}

func (table *TypeTable) structSizeAndAlignOf(info *StructInfo, visiting map[*Type]bool) (uint64, uint64) {
	if info == nil {
		return 0, 1
	}

	fields := make([]sizeAlignPair, len(info.Fields))

	for idx, field := range info.Fields {
		sz, al := table.sizeAndAlignOf(field.Type, visiting)
		fields[idx] = sizeAlignPair{size: sz, align: al}
	}

	return layoutFieldsPacked(fields)
}

func (table *TypeTable) enumSizeAndAlignOf(info *EnumInfo, visiting map[*Type]bool) (uint64, uint64) {
	if info == nil || len(info.Variants) == 0 {
		return 0, 1
	}

	tagSize := enumTagByteSize(len(info.Variants))

	var (
		maxPayloadSize  uint64
		maxPayloadAlign uint64 = 1
	)

	for _, variant := range info.Variants {
		fields := make([]sizeAlignPair, len(variant.Fields))

		for idx, field := range variant.Fields {
			sz, al := table.sizeAndAlignOf(field.Type, visiting)
			fields[idx] = sizeAlignPair{size: sz, align: al}
		}

		vSize, vAlign := layoutFieldsPacked(fields)
		if vSize > maxPayloadSize {
			maxPayloadSize = vSize
		}

		if vAlign > maxPayloadAlign {
			maxPayloadAlign = vAlign
		}
	}

	enumAlign := max(tagSize, maxPayloadAlign)
	payloadOffset := alignUpU64(tagSize, maxPayloadAlign)
	totalSize := alignUpU64(payloadOffset+maxPayloadSize, enumAlign)

	return totalSize, enumAlign
}

func enumTagByteSize(variantCount int) uint64 {
	const (
		maxU8Variants  = 256
		maxU16Variants = 65536
		tagSize2       = 2
		tagSize4       = 4
	)

	if variantCount <= maxU8Variants {
		return 1
	}

	if variantCount <= maxU16Variants {
		return tagSize2
	}

	return tagSize4
}

func formatArrayType(typ *Type) string {
	elemName := typ.ArrayElem.String()
	if typ.ArrayElem != nil && typ.ArrayElem.Kind == TypeInt && typ.ArrayElem.IntKind == UInt8 {
		elemName = "Byte"
	}

	if typ.ArrayLenParam != nil {
		return fmt.Sprintf("[%s]%s", typ.ArrayLenParam.String(), elemName)
	}

	return fmt.Sprintf("[%dusize]%s", typ.ArrayLen, elemName)
}

func formatPointerType(typ *Type) string {
	prefix := "*"
	if typ.PtrMulti {
		prefix = "[*]"
	}

	if typ.PtrConst {
		return prefix + "const " + typ.PtrElem.String()
	}

	return prefix + typ.PtrElem.String()
}

func formatDynTraitType(info *DynTraitInfo) string {
	if info == nil || info.Trait == nil {
		return "dyn <invalid>"
	}

	name := "dyn " + info.Trait.Name
	if len(info.TypeArgs) > 0 {
		name += formatTypeArgsList(info.TypeArgs)
	}

	return name
}

func formatConstValType(info *ConstValInfo) string {
	if info == nil {
		return "<const>"
	}

	if info.Type != nil && info.Type.IsBool() {
		if info.BoolVal {
			return "true"
		}

		return "false"
	}

	if info.IsSigned {
		return strconv.FormatInt(info.IntVal, decimalNumberBase)
	}

	return strconv.FormatUint(info.UintVal, decimalNumberBase)
}

func dynTraitContainsTypeParam(info *DynTraitInfo) bool {
	if info == nil {
		return false
	}

	for _, arg := range info.TypeArgs {
		if arg.ContainsTypeParam() {
			return true
		}
	}

	for _, assoc := range info.AssocBindings {
		if assoc.ContainsTypeParam() {
			return true
		}
	}

	return false
}

func (table *TypeTable) substituteDynTrait(typ *Type, bindings map[*Type]*Type) *Type {
	if typ.DynTrait == nil {
		return typ
	}

	changed := false
	nextArgs := make([]*Type, len(typ.DynTrait.TypeArgs))

	for idx, arg := range typ.DynTrait.TypeArgs {
		sub := table.Substitute(arg, bindings)
		nextArgs[idx] = sub

		if sub != arg {
			changed = true
		}
	}

	var nextAssoc map[string]*Type
	if len(typ.DynTrait.AssocBindings) > 0 {
		nextAssoc = make(map[string]*Type, len(typ.DynTrait.AssocBindings))

		for key, val := range typ.DynTrait.AssocBindings {
			sub := table.Substitute(val, bindings)
			nextAssoc[key] = sub

			if sub != val {
				changed = true
			}
		}
	}

	if !changed {
		return typ
	}

	return table.NewDynTrait(&DynTraitInfo{
		Trait:         typ.DynTrait.Trait,
		TypeArgs:      nextArgs,
		AssocBindings: nextAssoc,
	})
}

func (table *TypeTable) identicalDynTraits(left, right *DynTraitInfo) bool {
	if left == right {
		return true
	}

	if left == nil || right == nil || left.Trait != right.Trait {
		return false
	}

	if len(left.TypeArgs) != len(right.TypeArgs) || len(left.AssocBindings) != len(right.AssocBindings) {
		return false
	}

	return table.identicalTypeLists(left.TypeArgs, right.TypeArgs) &&
		table.identicalAssocMaps(left.AssocBindings, right.AssocBindings)
}

func (table *TypeTable) identicalTypeLists(left, right []*Type) bool {
	for idx := range left {
		if !table.Identical(left[idx], right[idx]) {
			return false
		}
	}

	return true
}

func (table *TypeTable) identicalAssocMaps(left, right map[string]*Type) bool {
	for key, val := range left {
		other, ok := right[key]
		if !ok || !table.Identical(val, other) {
			return false
		}
	}

	return true
}

func (table *TypeTable) identicalConstVals(left, right *ConstValInfo) bool {
	if left == right {
		return true
	}

	if left == nil || right == nil {
		return false
	}

	return table.Identical(left.Type, right.Type) &&
		left.IsSigned == right.IsSigned &&
		left.IntVal == right.IntVal &&
		left.UintVal == right.UintVal &&
		left.BoolVal == right.BoolVal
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
