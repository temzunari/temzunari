package layout

import "github.com/temzunari/temzunari/internal/sema"

// ABIClass identifies a System V AMD64 psABI §3.2.3 eightbyte parameter class.
type ABIClass uint8

const (
	// ABINoClass represents an unclassified/padding eightbyte.
	ABINoClass ABIClass = iota
	// ABIInteger represents an eightbyte passed/returned in a general-purpose register.
	ABIInteger
	// ABISSE represents an eightbyte passed/returned in an XMM register.
	ABISSE
	// ABIMemory represents a type that must be passed on the stack / returned via hidden sret pointer.
	ABIMemory
)

const (
	sysvEightbyteSize = 8
	sysvMaxRegAggSize = 16
)

// SysVABIInfo holds the System V AMD64 psABI §3.2.3 classification of a Temzunari type.
type SysVABIInfo struct {
	InMemory   bool
	Size       uint64
	Align      uint64
	Eightbytes []ABIClass
}

// ClassifySysVAMD64 classifies typ according to the System V AMD64 psABI §3.2.3 algorithm.
func (engine *Engine) ClassifySysVAMD64(typ *sema.Type) (SysVABIInfo, error) {
	if typ == nil || typ.IsVoid() {
		return SysVABIInfo{InMemory: false, Size: 0, Align: 1, Eightbytes: nil}, nil
	}

	tLayout, err := engine.LayoutOf(typ)
	if err != nil {
		return SysVABIInfo{InMemory: true, Size: 0, Align: 1, Eightbytes: nil}, err
	}

	if tLayout.Size == 0 {
		return SysVABIInfo{InMemory: false, Size: 0, Align: tLayout.Align, Eightbytes: nil}, nil
	}

	base := unwrapDistinctType(typ)
	if isMemoryOnlySysVType(base, tLayout.Size) {
		return SysVABIInfo{InMemory: true, Size: tLayout.Size, Align: tLayout.Align, Eightbytes: nil}, nil
	}

	var classes [2]ABIClass

	err = engine.classifyTypeIntoEightbytes(base, 0, &classes)
	if err != nil {
		return SysVABIInfo{InMemory: true, Size: tLayout.Size, Align: tLayout.Align, Eightbytes: nil}, err
	}

	return finalizeSysVEightbytes(tLayout, classes), nil
}

func isMemoryOnlySysVType(base *sema.Type, size uint64) bool {
	if size > sysvMaxRegAggSize {
		return true
	}

	return base != nil && base.Kind == sema.TypeFunc && base.Func != nil && base.Func.IsClosure
}

func finalizeSysVEightbytes(tLayout *TypeLayout, classes [2]ABIClass) SysVABIInfo {
	numEB := 1
	if tLayout.Size > sysvEightbyteSize {
		numEB = 2
	}

	out := make([]ABIClass, numEB)

	for idx, cls := range classes[:numEB] {
		if cls == ABIMemory {
			return SysVABIInfo{InMemory: true, Size: tLayout.Size, Align: tLayout.Align, Eightbytes: nil}
		}

		if cls == ABINoClass {
			cls = ABIInteger
		}

		out[idx] = cls
	}

	return SysVABIInfo{
		InMemory:   false,
		Size:       tLayout.Size,
		Align:      tLayout.Align,
		Eightbytes: out,
	}
}

func unwrapDistinctType(typ *sema.Type) *sema.Type {
	for typ != nil && typ.Kind == sema.TypeDistinct && typ.Distinct != nil {
		typ = typ.Distinct.Underlying
	}

	return typ
}

func mergeABIClass(existing, added ABIClass) ABIClass {
	if existing == added {
		return existing
	}

	if existing == ABINoClass {
		return added
	}

	if added == ABINoClass {
		return existing
	}

	if existing == ABIMemory || added == ABIMemory {
		return ABIMemory
	}

	if existing == ABIInteger || added == ABIInteger {
		return ABIInteger
	}

	return ABISSE
}

func markEightbyte(classes *[2]ABIClass, offset uint64, cls ABIClass) {
	idx := offset / sysvEightbyteSize
	if idx < uint64(len(classes)) {
		classes[idx] = mergeABIClass(classes[idx], cls)
	}
}

func (engine *Engine) classifyTypeIntoEightbytes(typ *sema.Type, baseOff uint64, classes *[2]ABIClass) error {
	base := unwrapDistinctType(typ)
	if base == nil || base.IsVoid() {
		return nil
	}

	if classifyScalarIntoEightbytes(base, baseOff, classes) {
		return nil
	}

	if base.Kind == sema.TypeSlice || base.IsDynPointer() {
		markEightbyte(classes, baseOff, ABIInteger)
		markEightbyte(classes, baseOff+sysvEightbyteSize, ABIInteger)

		return nil
	}

	return engine.classifyAggregateIntoEightbytes(base, baseOff, classes)
}

func (engine *Engine) classifyAggregateIntoEightbytes(base *sema.Type, baseOff uint64, classes *[2]ABIClass) error {
	if base.Kind == sema.TypeArray {
		return engine.classifyArrayIntoEightbytes(base, baseOff, classes)
	}

	if base.Kind == sema.TypeStruct && base.Struct != nil {
		return engine.classifyStructIntoEightbytes(base, baseOff, classes)
	}

	if base.Kind == sema.TypeEnum && base.Enum != nil {
		return engine.classifyEnumIntoEightbytes(base, baseOff, classes)
	}

	markEightbyte(classes, baseOff, ABIMemory)

	return nil
}

func classifyScalarIntoEightbytes(base *sema.Type, baseOff uint64, classes *[2]ABIClass) bool {
	if base.IsDynPointer() {
		return false
	}

	if base.Kind == sema.TypeFunc && base.Func != nil && base.Func.IsClosure {
		return false
	}

	if base.Kind == sema.TypeBool || base.Kind == sema.TypeInt ||
		base.Kind == sema.TypePointer || base.Kind == sema.TypeFunc {
		markEightbyte(classes, baseOff, ABIInteger)

		return true
	}

	if base.Kind == sema.TypeFloat {
		markEightbyte(classes, baseOff, ABISSE)

		return true
	}

	return false
}

func (engine *Engine) classifyArrayIntoEightbytes(arrType *sema.Type, baseOff uint64, classes *[2]ABIClass) error {
	if arrType.ArrayLen == 0 {
		return nil
	}

	elemLayout, err := engine.LayoutOf(arrType.ArrayElem)
	if err != nil {
		return err
	}

	if elemLayout.Size == 0 {
		return nil
	}

	stride, err := AlignUp(elemLayout.Size, elemLayout.Align)
	if err != nil {
		return err
	}

	for idx := range arrType.ArrayLen {
		err = engine.classifyTypeIntoEightbytes(arrType.ArrayElem, baseOff+idx*stride, classes)
		if err != nil {
			return err
		}
	}

	return nil
}

func (engine *Engine) classifyStructIntoEightbytes(structType *sema.Type, baseOff uint64, classes *[2]ABIClass) error {
	tLayout, err := engine.LayoutOf(structType)
	if err != nil {
		return err
	}

	for declIdx, field := range structType.Struct.Fields {
		fLayout, ok := tLayout.FieldByDeclIndex(declIdx)
		if !ok {
			continue
		}

		// Use the field type's natural ABI alignment (not fLayout.Align, which is clamped to 1
		// for `@packed` structs) so unaligned packed fields force ABIMemory per SysV psABI §3.2.3.
		fieldTypeLayout, err := engine.LayoutOf(field.Type)
		if err != nil {
			return err
		}

		fieldOff := baseOff + fLayout.Offset
		if fieldTypeLayout.Align > 1 && fieldOff%fieldTypeLayout.Align != 0 {
			classes[0] = ABIMemory

			continue
		}

		err = engine.classifyTypeIntoEightbytes(field.Type, fieldOff, classes)
		if err != nil {
			return err
		}
	}

	return nil
}

func (engine *Engine) classifyEnumIntoEightbytes(enumType *sema.Type, baseOff uint64, classes *[2]ABIClass) error {
	tLayout, err := engine.LayoutOf(enumType)
	if err != nil {
		return err
	}

	if tLayout.TagSize > 0 {
		markEightbyte(classes, baseOff, ABIInteger)
	}

	for varIdx, variant := range enumType.Enum.Variants {
		if varIdx >= len(tLayout.Variants) {
			break
		}

		vLayout := tLayout.Variants[varIdx]
		for _, fLayout := range vLayout.Fields {
			if fLayout.DeclIndex < 0 || fLayout.DeclIndex >= len(variant.Fields) {
				continue
			}

			fieldOff := baseOff + tLayout.PayloadOffset + fLayout.Offset

			err = engine.classifyTypeIntoEightbytes(variant.Fields[fLayout.DeclIndex].Type, fieldOff, classes)
			if err != nil {
				return err
			}
		}
	}

	return nil
}
