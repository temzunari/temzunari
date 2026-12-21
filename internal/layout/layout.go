// Package layout computes target-specific size, alignment, and field offsets for concrete Temzunari types.
package layout

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	bitsPerByte   = 8
	sliceFields   = 2
	maxTagUint8   = math.MaxUint8 + 1
	maxTagUint16  = math.MaxUint16 + 1
	tagSizeByte      = 1
	tagSizeWord      = 2
	tagSizeDWord     = 4
	defaultAlign1    = 1
	maxExplicitAlign = uint64(1) << 29

	layoutAttrName = "layout"
	reprAttrName   = "repr"
	packedAttrName = "packed"
	alignAttrName  = "align"
	cLayoutArgName = "c"
)

var (
	// ErrInvalidType indicates LayoutOf received a nil, invalid, generic, or non-value type.
	ErrInvalidType = errors.New("cannot compute layout for non-concrete or invalid type")
	// ErrCyclicType indicates a recursive type definition was encountered during layout calculation.
	ErrCyclicType = errors.New("cyclic type layout detected")
	// ErrLayoutOverflow indicates a computed type size or alignment exceeded uint64 bounds.
	ErrLayoutOverflow = errors.New("type layout size overflow")
	// ErrInvalidLayoutAttr indicates a type declaration carries an invalid or unsupported layout attribute.
	ErrInvalidLayoutAttr = errors.New("invalid layout attribute")
)

// Target describes ABI-level scalar sizing parameters for a compilation target.
type Target struct {
	Spec         target.Spec
	Name         string
	PointerSize  uint64
	PointerAlign uint64
	MaxAlign     uint64
}

// TargetFromSpec converts a target.Spec into a layout Target.
func TargetFromSpec(spec target.Spec) Target {
	if spec.PointerSize == 0 {
		spec = target.LinuxAMD64()
	}

	return Target{
		Spec:         spec,
		Name:         spec.Name,
		PointerSize:  spec.PointerSize,
		PointerAlign: spec.PointerAlign,
		MaxAlign:     spec.MaxAlign,
	}
}

// TargetLinuxAMD64 returns the System V AMD64 Linux target layout parameters.
func TargetLinuxAMD64() Target {
	return TargetFromSpec(target.LinuxAMD64())
}

// FieldLayout describes the physical offset and size of a single struct or variant payload field.
type FieldLayout struct {
	Name      string
	DeclIndex int
	Offset    uint64
	Size      uint64
	Align     uint64
	Type      *sema.Type
}

// VariantLayout describes the payload layout of a single enum variant.
type VariantLayout struct {
	Name   string
	Tag    uint16
	Fields []FieldLayout
	Size   uint64
	Align  uint64
}

// TypeLayout holds the computed memory layout of a concrete Temzunari type.
type TypeLayout struct {
	Type          *sema.Type
	Size          uint64
	Align         uint64
	IsCLayout     bool
	Fields        []FieldLayout
	TagSize       uint64
	PayloadOffset uint64
	Variants      []VariantLayout
}

func zeroFieldLayout() FieldLayout {
	return FieldLayout{
		Name:      "",
		DeclIndex: 0,
		Offset:    0,
		Size:      0,
		Align:     0,
		Type:      nil,
	}
}

// FieldByDeclIndex returns the FieldLayout corresponding to the source declaration index.
func (typeLayout *TypeLayout) FieldByDeclIndex(declIdx int) (FieldLayout, bool) {
	if typeLayout == nil {
		return zeroFieldLayout(), false
	}

	for _, field := range typeLayout.Fields {
		if field.DeclIndex == declIdx {
			return field, true
		}
	}

	return zeroFieldLayout(), false
}

// FieldByName returns the FieldLayout with the given field name.
func (typeLayout *TypeLayout) FieldByName(name string) (FieldLayout, bool) {
	if typeLayout == nil {
		return zeroFieldLayout(), false
	}

	for _, field := range typeLayout.Fields {
		if field.Name == name {
			return field, true
		}
	}

	return zeroFieldLayout(), false
}

// Engine computes and caches TypeLayout values for a single Target.
type Engine struct {
	target   Target
	cache    map[*sema.Type]*TypeLayout
	inFlight map[*sema.Type]bool
}

// NewEngine creates a new layout Engine configured for target.
func NewEngine(target Target) *Engine {
	return &Engine{
		target:   target,
		cache:    make(map[*sema.Type]*TypeLayout),
		inFlight: make(map[*sema.Type]bool),
	}
}

// Target returns the target configuration used by engine.
func (engine *Engine) Target() Target {
	return engine.target
}

// LayoutOf returns the cached or freshly computed TypeLayout for typ.
func (engine *Engine) LayoutOf(typ *sema.Type) (*TypeLayout, error) {
	if typ == nil {
		return nil, fmt.Errorf("%w: <nil>", ErrInvalidType)
	}

	if cached, ok := engine.cache[typ]; ok {
		return cached, nil
	}

	if engine.inFlight[typ] {
		return nil, fmt.Errorf("%w: %s", ErrCyclicType, typ.String())
	}

	engine.inFlight[typ] = true
	defer delete(engine.inFlight, typ)

	computed, err := engine.compute(typ)
	if err != nil {
		return nil, err
	}

	engine.cache[typ] = computed

	return computed, nil
}

func (engine *Engine) compute(typ *sema.Type) (*TypeLayout, error) {
	if scalarLayout, handled, err := engine.computeScalar(typ); handled {
		return scalarLayout, err
	}

	return engine.computeComposite(typ)
}

func (engine *Engine) computeScalar(typ *sema.Type) (*TypeLayout, bool, error) {
	switch typ.Kind {
	case sema.TypeVoid, sema.TypeNever:
		return newScalarLayout(typ, 0, defaultAlign1), true, nil
	case sema.TypeBool:
		return newScalarLayout(typ, 1, 1), true, nil
	case sema.TypeInt:
		res, err := engine.computeInt(typ)

		return res, true, err
	case sema.TypeFloat:
		res, err := engine.computeFloat(typ)

		return res, true, err
	case sema.TypePointer:
		return engine.computePointer(typ), true, nil
	case sema.TypeFunc:
		return engine.computeFuncPointer(typ)
	case sema.TypeSlice, sema.TypeArray, sema.TypeDistinct, sema.TypeStruct, sema.TypeEnum,
		sema.TypeInvalid, sema.TypeTypeParam, sema.TypeTrait, sema.TypeDynTrait,
		sema.TypeConstVal, sema.TypeModule, sema.TypeMeta:
		return nil, false, nil
	}

	return nil, false, nil
}

func (engine *Engine) computePointer(typ *sema.Type) *TypeLayout {
	if typ.IsDynPointer() {
		return engine.computeDynPointer(typ)
	}

	return newScalarLayout(typ, engine.target.PointerSize, engine.target.PointerAlign)
}

func (engine *Engine) computeFuncPointer(typ *sema.Type) (*TypeLayout, bool, error) {
	if typ.Func == nil || !typ.Func.IsClosure {
		return newScalarLayout(typ, engine.target.PointerSize, engine.target.PointerAlign), true, nil
	}

	return nil, false, nil
}

func (engine *Engine) computeComposite(typ *sema.Type) (*TypeLayout, error) {
	switch typ.Kind {
	case sema.TypeSlice:
		return engine.computeSlice(typ), nil
	case sema.TypeArray:
		return engine.computeArray(typ)
	case sema.TypeDistinct:
		return engine.computeDistinct(typ)
	case sema.TypeStruct:
		return engine.computeStruct(typ)
	case sema.TypeEnum:
		return engine.computeEnum(typ)
	case sema.TypeFunc:
		return engine.computeClosure(typ)
	case sema.TypeInvalid, sema.TypeVoid, sema.TypeNever, sema.TypeBool, sema.TypeInt, sema.TypeFloat,
		sema.TypePointer, sema.TypeTypeParam, sema.TypeTrait, sema.TypeDynTrait,
		sema.TypeConstVal, sema.TypeModule, sema.TypeMeta:
		return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
	}

	return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
}

func newScalarLayout(typ *sema.Type, size, align uint64) *TypeLayout {
	return &TypeLayout{
		Type:          typ,
		Size:          size,
		Align:         align,
		IsCLayout:     false,
		Fields:        nil,
		TagSize:       0,
		PayloadOffset: 0,
		Variants:      nil,
	}
}

func (engine *Engine) computeInt(typ *sema.Type) (*TypeLayout, error) {
	if typ.IntKind == sema.ISize || typ.IntKind == sema.USize {
		return newScalarLayout(typ, engine.target.PointerSize, engine.target.PointerAlign), nil
	}

	bits := typ.IntKind.BitWidth()
	if bits <= 0 {
		return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
	}

	size := uint64(bits) / bitsPerByte

	return newScalarLayout(typ, size, clampAlign(size, engine.target.MaxAlign)), nil
}

func (engine *Engine) computeFloat(typ *sema.Type) (*TypeLayout, error) {
	bits := typ.FloatKind.BitWidth()
	if bits <= 0 {
		return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
	}

	size := uint64(bits) / bitsPerByte

	return newScalarLayout(typ, size, clampAlign(size, engine.target.MaxAlign)), nil
}

func (engine *Engine) computeSlice(typ *sema.Type) *TypeLayout {
	ptrSize := engine.target.PointerSize
	ptrAlign := engine.target.PointerAlign

	return &TypeLayout{
		Type:      typ,
		Size:      ptrSize * sliceFields,
		Align:     ptrAlign,
		IsCLayout: false,
		Fields: []FieldLayout{
			{
				Name:      "ptr",
				DeclIndex: 0,
				Offset:    0,
				Size:      ptrSize,
				Align:     ptrAlign,
				Type:      typ.SliceElem,
			},
			{
				Name:      "len",
				DeclIndex: 1,
				Offset:    ptrSize,
				Size:      ptrSize,
				Align:     ptrAlign,
				Type:      nil,
			},
		},
		TagSize:       0,
		PayloadOffset: 0,
		Variants:      nil,
	}
}

func (engine *Engine) computeArray(typ *sema.Type) (*TypeLayout, error) {
	elemLayout, err := engine.LayoutOf(typ.ArrayElem)
	if err != nil {
		return nil, err
	}

	stride, err := alignUp(elemLayout.Size, elemLayout.Align)
	if err != nil {
		return nil, err
	}

	totalSize, err := checkedMul(typ.ArrayLen, stride)
	if err != nil {
		return nil, err
	}

	return newScalarLayout(typ, totalSize, elemLayout.Align), nil
}

func (engine *Engine) computeDistinct(typ *sema.Type) (*TypeLayout, error) {
	if typ.Distinct == nil || typ.Distinct.Underlying == nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
	}

	underlying, err := engine.LayoutOf(typ.Distinct.Underlying)
	if err != nil {
		return nil, err
	}

	copied := *underlying
	copied.Type = typ

	return &copied, nil
}

func (engine *Engine) computeDynPointer(typ *sema.Type) *TypeLayout {
	ptrSize := engine.target.PointerSize
	ptrAlign := engine.target.PointerAlign

	return &TypeLayout{
		Type:      typ,
		Size:      sliceFields * ptrSize,
		Align:     ptrAlign,
		IsCLayout: false,
		Fields: []FieldLayout{
			{
				Name:      "data",
				DeclIndex: 0,
				Offset:    0,
				Size:      ptrSize,
				Align:     ptrAlign,
				Type:      nil,
			},
			{
				Name:      "vtable",
				DeclIndex: 1,
				Offset:    ptrSize,
				Size:      ptrSize,
				Align:     ptrAlign,
				Type:      nil,
			},
		},
		TagSize:       0,
		PayloadOffset: 0,
		Variants:      nil,
	}
}

func (engine *Engine) computeStruct(typ *sema.Type) (*TypeLayout, error) {
	if typ.Struct == nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
	}

	attrs, err := parseStructLayoutAttrs(typ.Struct.Decl)
	if err != nil {
		return nil, err
	}

	entries, err := engine.collectStructFieldEntries(typ.Struct.Fields, attrs.isPacked)
	if err != nil {
		return nil, err
	}

	autoPack := !attrs.isCLayout && !attrs.isPacked

	fields, totalSize, maxAlign, err := packFields(entries, autoPack)
	if err != nil {
		return nil, err
	}

	if attrs.explicitAlign > maxAlign {
		maxAlign = attrs.explicitAlign

		totalSize, err = alignUp(totalSize, maxAlign)
		if err != nil {
			return nil, err
		}
	}

	return &TypeLayout{
		Type:          typ,
		Size:          totalSize,
		Align:         maxAlign,
		IsCLayout:     attrs.isCLayout || attrs.isPacked,
		Fields:        fields,
		TagSize:       0,
		PayloadOffset: 0,
		Variants:      nil,
	}, nil
}

func (engine *Engine) collectStructFieldEntries(
	fields []*sema.FieldInfo,
	isPacked bool,
) ([]fieldEntry, error) {
	entries := make([]fieldEntry, 0, len(fields))

	for idx, field := range fields {
		fieldLayout, err := engine.LayoutOf(field.Type)
		if err != nil {
			return nil, err
		}

		fAlign := fieldLayout.Align
		if isPacked {
			fAlign = defaultAlign1
		}

		entries = append(entries, fieldEntry{
			name:      field.Name,
			declIndex: idx,
			typ:       field.Type,
			size:      fieldLayout.Size,
			align:     fAlign,
		})
	}

	return entries, nil
}

func (engine *Engine) computeClosure(typ *sema.Type) (*TypeLayout, error) {
	if typ.Func == nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
	}

	// Layout: field 0 = function pointer (8 bytes, offset 0), fields 1..N = captured values in order.
	entries := make([]fieldEntry, 0, 1+len(typ.Func.Captures))
	entries = append(entries, fieldEntry{
		name:      "__fn_ptr",
		declIndex: 0,
		typ:       nil,
		size:      engine.target.PointerSize,
		align:     engine.target.PointerAlign,
	})

	for idx, capInfo := range typ.Func.Captures {
		capLayout, err := engine.LayoutOf(capInfo.Type)
		if err != nil {
			return nil, err
		}

		entries = append(entries, fieldEntry{
			name:      capInfo.Name,
			declIndex: idx + 1,
			typ:       capInfo.Type,
			size:      capLayout.Size,
			align:     capLayout.Align,
		})
	}

	// Preserve declaration order so __fn_ptr is guaranteed at offset 0.
	fields, totalSize, maxAlign, err := packFields(entries, false)
	if err != nil {
		return nil, err
	}

	return &TypeLayout{
		Type:          typ,
		Size:          totalSize,
		Align:         maxAlign,
		IsCLayout:     false,
		Fields:        fields,
		TagSize:       0,
		PayloadOffset: 0,
		Variants:      nil,
	}, nil
}

func (engine *Engine) computeEnum(typ *sema.Type) (*TypeLayout, error) {
	if typ.Enum == nil {
		return nil, fmt.Errorf("%w: %s", ErrInvalidType, typ.String())
	}

	attrs, err := parseEnumLayoutAttrs(typ.Enum.Decl, len(typ.Enum.Variants))
	if err != nil {
		return nil, err
	}

	variants, maxPayloadSize, maxPayloadAlign, err := engine.collectEnumVariantLayouts(
		typ.Enum.Variants,
		!attrs.isCLayout,
	)
	if err != nil {
		return nil, err
	}

	enumAlign := max(attrs.tagSize, maxPayloadAlign, attrs.explicitAlign)

	payloadOffset, err := alignUp(attrs.tagSize, maxPayloadAlign)
	if err != nil {
		return nil, err
	}

	rawSize, err := checkedAdd(payloadOffset, maxPayloadSize)
	if err != nil {
		return nil, err
	}

	totalSize, err := alignUp(rawSize, enumAlign)
	if err != nil {
		return nil, err
	}

	return &TypeLayout{
		Type:          typ,
		Size:          totalSize,
		Align:         enumAlign,
		IsCLayout:     attrs.isCLayout,
		Fields:        nil,
		TagSize:       attrs.tagSize,
		PayloadOffset: payloadOffset,
		Variants:      variants,
	}, nil
}

func (engine *Engine) collectEnumVariantLayouts(
	variants []*sema.VariantInfo,
	autoPack bool,
) ([]VariantLayout, uint64, uint64, error) {
	layouts := make([]VariantLayout, 0, len(variants))

	var (
		maxPayloadSize  uint64
		maxPayloadAlign uint64 = defaultAlign1
	)

	for _, variant := range variants {
		variantLayout, err := engine.computeEnumVariant(variant, autoPack)
		if err != nil {
			return nil, 0, 0, err
		}

		layouts = append(layouts, variantLayout)
		maxPayloadSize = max(maxPayloadSize, variantLayout.Size)
		maxPayloadAlign = max(maxPayloadAlign, variantLayout.Align)
	}

	return layouts, maxPayloadSize, maxPayloadAlign, nil
}

func (engine *Engine) computeEnumVariant(variant *sema.VariantInfo, autoPack bool) (VariantLayout, error) {
	entries := make([]fieldEntry, 0, len(variant.Fields))

	for idx, field := range variant.Fields {
		fieldLayout, err := engine.LayoutOf(field.Type)
		if err != nil {
			return VariantLayout{}, err
		}

		entries = append(entries, fieldEntry{
			name:      field.Name,
			declIndex: idx,
			typ:       field.Type,
			size:      fieldLayout.Size,
			align:     fieldLayout.Align,
		})
	}

	fields, size, align, err := packFields(entries, autoPack)
	if err != nil {
		return VariantLayout{}, err
	}

	return VariantLayout{
		Name:   variant.Name,
		Tag:    variant.Tag,
		Fields: fields,
		Size:   size,
		Align:  align,
	}, nil
}

type fieldEntry struct {
	name      string
	declIndex int
	typ       *sema.Type
	size      uint64
	align     uint64
}

func packFields(entries []fieldEntry, autoPack bool) ([]FieldLayout, uint64, uint64, error) {
	ordered := slices.Clone(entries)
	if autoPack {
		slices.SortStableFunc(ordered, func(left, right fieldEntry) int {
			if left.align != right.align {
				return cmp.Compare(right.align, left.align)
			}

			return cmp.Compare(left.declIndex, right.declIndex)
		})
	}

	fields := make([]FieldLayout, 0, len(ordered))

	var (
		offset   uint64
		maxAlign uint64 = defaultAlign1
	)

	for _, entry := range ordered {
		fieldAlign := max(entry.align, defaultAlign1)
		if fieldAlign > maxAlign {
			maxAlign = fieldAlign
		}

		alignedOffset, err := alignUp(offset, fieldAlign)
		if err != nil {
			return nil, 0, 0, err
		}

		fields = append(fields, FieldLayout{
			Name:      entry.name,
			DeclIndex: entry.declIndex,
			Offset:    alignedOffset,
			Size:      entry.size,
			Align:     fieldAlign,
			Type:      entry.typ,
		})

		nextOffset, err := checkedAdd(alignedOffset, entry.size)
		if err != nil {
			return nil, 0, 0, err
		}

		offset = nextOffset
	}

	totalSize, err := alignUp(offset, maxAlign)
	if err != nil {
		return nil, 0, 0, err
	}

	return fields, totalSize, maxAlign, nil
}

type structLayoutAttrs struct {
	isCLayout     bool
	isPacked      bool
	explicitAlign uint64
}

type enumLayoutAttrs struct {
	isCLayout     bool
	tagSize       uint64
	explicitAlign uint64
}

func parseStructLayoutAttrs(decl *ast.TypeDecl) (structLayoutAttrs, error) {
	result := structLayoutAttrs{
		isCLayout:     false,
		isPacked:      false,
		explicitAlign: 0,
	}
	if decl == nil {
		return result, nil
	}

	for _, attr := range decl.Attributes {
		if attr == nil {
			continue
		}

		err := applyStructLayoutAttr(&result, attr)
		if err != nil {
			return structLayoutAttrs{}, err
		}
	}

	return result, nil
}

func applyStructLayoutAttr(dst *structLayoutAttrs, attr *ast.Attribute) error {
	switch attr.Name.Name {
	case layoutAttrName:
		if !isCLayoutIdentArg(attr.Arg) {
			return fmt.Errorf("%w: unsupported @layout argument on struct", ErrInvalidLayoutAttr)
		}

		dst.isCLayout = true
	case reprAttrName:
		if !isCLayoutStringArg(attr.Arg) {
			return fmt.Errorf("%w: unsupported @repr argument on struct (expected \"C\")", ErrInvalidLayoutAttr)
		}

		dst.isCLayout = true
	case packedAttrName:
		if attr.Arg != nil {
			return fmt.Errorf("%w: @packed does not accept arguments", ErrInvalidLayoutAttr)
		}

		dst.isPacked = true
	case alignAttrName:
		alignVal, err := validateAlignAttrArg(attr.Arg)
		if err != nil {
			return err
		}

		if alignVal > dst.explicitAlign {
			dst.explicitAlign = alignVal
		}
	}

	return nil
}

func parseEnumLayoutAttrs(decl *ast.TypeDecl, variantCount int) (enumLayoutAttrs, error) {
	result := enumLayoutAttrs{
		isCLayout:     false,
		tagSize:       tagSizeForVariantCount(variantCount),
		explicitAlign: 0,
	}
	if decl == nil {
		return result, nil
	}

	var explicitTagSize uint64

	for _, attr := range decl.Attributes {
		if attr == nil {
			continue
		}

		err := applyEnumLayoutAttr(&result, &explicitTagSize, variantCount, attr)
		if err != nil {
			return enumLayoutAttrs{}, err
		}
	}

	if explicitTagSize > 0 {
		result.tagSize = explicitTagSize
	} else if result.isCLayout {
		result.tagSize = max(result.tagSize, tagSizeDWord)
	}

	return result, nil
}

func applyEnumLayoutAttr(
	dst *enumLayoutAttrs,
	explicitTagSize *uint64,
	variantCount int,
	attr *ast.Attribute,
) error {
	switch attr.Name.Name {
	case packedAttrName:
		return fmt.Errorf("%w: @packed is not supported on enum declarations", ErrInvalidLayoutAttr)
	case layoutAttrName:
		if !isCLayoutIdentArg(attr.Arg) {
			return fmt.Errorf("%w: unsupported @layout argument on enum", ErrInvalidLayoutAttr)
		}

		dst.isCLayout = true
	case reprAttrName:
		return applyEnumReprAttr(dst, explicitTagSize, variantCount, attr.Arg)
	case alignAttrName:
		alignVal, err := validateAlignAttrArg(attr.Arg)
		if err != nil {
			return err
		}

		if alignVal > dst.explicitAlign {
			dst.explicitAlign = alignVal
		}
	}

	return nil
}

func applyEnumReprAttr(
	dst *enumLayoutAttrs,
	explicitTagSize *uint64,
	variantCount int,
	arg ast.Expr,
) error {
	strLit, ok := arg.(*ast.StringLit)
	if !ok {
		return fmt.Errorf("%w: @repr on enum requires a string literal argument", ErrInvalidLayoutAttr)
	}

	reprName := string(strLit.Value)
	if reprName == "C" || reprName == "c" {
		dst.isCLayout = true

		return nil
	}

	reqTagSize, err := parseEnumReprTagSize(reprName, variantCount)
	if err != nil {
		return err
	}

	if *explicitTagSize > 0 && *explicitTagSize != reqTagSize {
		return fmt.Errorf("%w: conflicting @repr tag widths on enum", ErrInvalidLayoutAttr)
	}

	*explicitTagSize = reqTagSize

	return nil
}

func parseEnumReprTagSize(reprName string, variantCount int) (uint64, error) {
	switch reprName {
	case "u8", "i8":
		if variantCount > maxTagUint8 {
			return 0, fmt.Errorf(
				"%w: enum with %d variants does not fit in 1-byte @repr tag",
				ErrInvalidLayoutAttr,
				variantCount,
			)
		}

		return tagSizeByte, nil
	case "u16", "i16":
		if variantCount > maxTagUint16 {
			return 0, fmt.Errorf(
				"%w: enum with %d variants does not fit in 2-byte @repr tag",
				ErrInvalidLayoutAttr,
				variantCount,
			)
		}

		return tagSizeWord, nil
	case "u32", "i32":
		return tagSizeDWord, nil
	default:
		return 0, fmt.Errorf(
			"%w: unsupported @repr(%q) on enum (expected \"C\", \"u8\", \"i8\", \"u16\", \"i16\", \"u32\", or \"i32\")",
			ErrInvalidLayoutAttr,
			reprName,
		)
	}
}

func isCLayoutIdentArg(arg ast.Expr) bool {
	ident, ok := arg.(*ast.IdentExpr)

	return ok && ident.Name == cLayoutArgName
}

func isCLayoutStringArg(arg ast.Expr) bool {
	strLit, ok := arg.(*ast.StringLit)

	return ok && (string(strLit.Value) == "C" || string(strLit.Value) == "c")
}

func validateAlignAttrArg(arg ast.Expr) (uint64, error) {
	intLit, ok := arg.(*ast.IntLit)
	if !ok {
		return 0, fmt.Errorf("%w: @align requires a positive power-of-two integer literal", ErrInvalidLayoutAttr)
	}

	val := intLit.Value
	if val == 0 || (val&(val-1)) != 0 {
		return 0, fmt.Errorf("%w: @align(%d) must be a positive power of two", ErrInvalidLayoutAttr, val)
	}

	if val > maxExplicitAlign {
		return 0, fmt.Errorf("%w: @align(%d) exceeds maximum alignment %d", ErrInvalidLayoutAttr, val, maxExplicitAlign)
	}

	return val, nil
}

func tagSizeForVariantCount(count int) uint64 {
	if count <= maxTagUint8 {
		return tagSizeByte
	}

	if count <= maxTagUint16 {
		return tagSizeWord
	}

	return tagSizeDWord
}

func clampAlign(align, maxAlign uint64) uint64 {
	if align < defaultAlign1 {
		return defaultAlign1
	}

	if maxAlign > 0 && align > maxAlign {
		return maxAlign
	}

	return align
}

// AlignUp rounds value up to the next multiple of align (align must be a power of two).
func AlignUp(value, align uint64) (uint64, error) {
	return alignUp(value, align)
}

func alignUp(value, align uint64) (uint64, error) {
	if align <= 1 {
		return value, nil
	}

	rem := value % align
	if rem == 0 {
		return value, nil
	}

	pad := align - rem

	return checkedAdd(value, pad)
}

func checkedAdd(left, right uint64) (uint64, error) {
	if left > math.MaxUint64-right {
		return 0, ErrLayoutOverflow
	}

	return left + right, nil
}

func checkedMul(left, right uint64) (uint64, error) {
	if left == 0 || right == 0 {
		return 0, nil
	}

	if left > math.MaxUint64/right {
		return 0, ErrLayoutOverflow
	}

	return left * right, nil
}
