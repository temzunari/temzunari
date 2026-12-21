// Package dwarf5 implements a zero-dependency Pure Go DWARF Version 5 debug information
// emitter generating `.debug_line`, `.debug_line_str`, `.debug_info`, `.debug_abbrev`,
// `.debug_str`, `.debug_loclists`, and `.debug_names` sections.
package dwarf5

import (
	"encoding/binary"
	"errors"
	"math"
)

// Level controls how much DWARF 5 information is emitted.
type Level uint8

const (
	// LevelNone emits no DWARF sections.
	LevelNone Level = iota
	// LevelLine emits `.debug_line`, `.debug_line_str`, and minimal CU DIEs for backtraces/addr2line.
	LevelLine
	// LevelFull emits complete DWARF 5 info including types, functions, parameters, locals,
	// `.debug_loclists`, and `.debug_names`.
	LevelFull
)

// ErrInvalidLevel indicates an unrecognized --debug-info value.
var ErrInvalidLevel = errors.New("invalid debug-info level (expected none, line, or full)")

// ParseLevel parses a CLI --debug-info flag value.
func ParseLevel(raw string) (Level, error) {
	switch raw {
	case "", "full":
		return LevelFull, nil
	case "line":
		return LevelLine, nil
	case "none":
		return LevelNone, nil
	default:
		return LevelNone, ErrInvalidLevel
	}
}

// TypeEncoding matches DWARF DW_ATE_* base type encoding constants.
type TypeEncoding uint8

const (
	// EncAddress represents DW_ATE_address (0x01).
	EncAddress TypeEncoding = 0x01
	// EncBoolean represents DW_ATE_boolean (0x02).
	EncBoolean TypeEncoding = 0x02
	// EncFloat represents DW_ATE_float (0x04).
	EncFloat TypeEncoding = 0x04
	// EncSigned represents DW_ATE_signed (0x05).
	EncSigned TypeEncoding = 0x05
	// EncUnsigned represents DW_ATE_unsigned (0x07).
	EncUnsigned TypeEncoding = 0x07
)

// TypeKind distinguishes base, pointer, and composite DWARF type DIEs.
type TypeKind uint8

const (
	// TypeBase emits a DW_TAG_base_type DIE.
	TypeBase TypeKind = iota
	// TypePointer emits a DW_TAG_pointer_type DIE.
	TypePointer
	// TypeStruct emits a DW_TAG_structure_type DIE with DW_TAG_member children.
	TypeStruct
	// TypeArray emits a DW_TAG_array_type DIE with a DW_TAG_subrange_type child.
	TypeArray
	// TypeSlice emits a DW_TAG_structure_type DIE representing a fat-pointer slice (`ptr`, `len`).
	TypeSlice
	// TypeEnum emits a DW_TAG_enumeration_type DIE with DW_TAG_enumerator children.
	TypeEnum
)

// FieldInfo describes a single field of a TypeStruct.
type FieldInfo struct {
	Name    string
	TypeIdx int
	Offset  uint64
}

// TypeInfo describes a DWARF type referenced by functions, parameters, and variables.
type TypeInfo struct {
	Kind     TypeKind
	Name     string
	ByteSize uint64
	Encoding TypeEncoding
	ElemType int
	Fields   []FieldInfo
}

// NewPointerType constructs a DWARF pointer type pointing to elemTypeIdx (-1 for void*).
func NewPointerType(name string, elemTypeIdx int) TypeInfo {
	return TypeInfo{
		Kind:     TypePointer,
		Name:     name,
		ByteSize: uint64(dwarfAddrSize8),
		Encoding: 0,
		ElemType: elemTypeIdx,
		Fields:   nil,
	}
}

// NewArrayType constructs a fixed-length DWARF array type with count elements of elemTypeIdx.
func NewArrayType(name string, elemTypeIdx int, count, byteSize uint64) TypeInfo {
	return TypeInfo{
		Kind:     TypeArray,
		Name:     name,
		ByteSize: byteSize,
		Encoding: 0,
		ElemType: elemTypeIdx,
		Fields: []FieldInfo{
			{Name: "", TypeIdx: elemTypeIdx, Offset: count},
		},
	}
}

// NewSliceType constructs a DWARF slice composite type (`ptr` at offset 0, `len` at offset 8).
func NewSliceType(name string, ptrTypeIdx, lenTypeIdx int) TypeInfo {
	const (
		sliceByteSize = uint64(16)
		sliceLenOff   = uint64(8)
	)

	return TypeInfo{
		Kind:     TypeSlice,
		Name:     name,
		ByteSize: sliceByteSize,
		Encoding: 0,
		ElemType: ptrTypeIdx,
		Fields: []FieldInfo{
			{Name: "ptr", TypeIdx: ptrTypeIdx, Offset: 0},
			{Name: "len", TypeIdx: lenTypeIdx, Offset: sliceLenOff},
		},
	}
}

// NewEnumType constructs a DWARF enumeration type with named enumerator constants.
func NewEnumType(name string, byteSize uint64, enc TypeEncoding, variants []FieldInfo) TypeInfo {
	return TypeInfo{
		Kind:     TypeEnum,
		Name:     name,
		ByteSize: byteSize,
		Encoding: enc,
		ElemType: -1,
		Fields:   variants,
	}
}

// LocRange describes a PC-range location entry for `.debug_loclists`.
type LocRange struct {
	StartPC     uint64
	EndPC       uint64
	InReg       bool
	DwarfReg    uint8
	FrameOffset int64
}

// VarInfo describes a function parameter or local variable DIE.
type VarInfo struct {
	Name        string
	FileIdx     uint64
	Line        uint64
	TypeIdx     int
	IsParam     bool
	InReg       bool
	DwarfReg    uint8
	FrameOffset int64
	Ranges      []LocRange
}

// LineRow maps a machine code virtual address to a source file index, line, and column.
type LineRow struct {
	Address uint64
	FileIdx uint64
	Line    uint64
	Column  uint64
	IsStmt  bool
}

// FuncInfo describes a single compiled function (`DW_TAG_subprogram`).
type FuncInfo struct {
	Name        string
	LinkageName string
	FileIdx     uint64
	Line        uint64
	LowPC       uint64
	HighPC      uint64
	RetTypeIdx  int
	Vars        []VarInfo
	Lines       []LineRow
}

// Unit describes a compilation unit to serialize into DWARF 5 sections.
type Unit struct {
	Producer string
	CompDir  string
	MainFile string
	Files    []string
	LowPC    uint64
	HighPC   uint64
	Types    []TypeInfo
	Funcs    []FuncInfo
}

// Sections holds the serialized DWARF 5 ELF section payloads.
type Sections struct {
	DebugLine     []byte
	DebugLineStr  []byte
	DebugInfo     []byte
	DebugAbbrev   []byte
	DebugStr      []byte
	DebugLoclists []byte
	DebugNames    []byte
}

// DWARF Version 5 standard constants (dwarfstd.org).
const (
	dwarfVersion5      uint16 = 5
	dwarfAddrSize8     uint8  = 8
	dwarfSegSelSize0   uint8  = 0
	dwarfUTCompile     uint8  = 0x01
	dwarfLangC11       uint16 = 0x001d
	dwarfChildrenNo    uint8  = 0x00
	dwarfChildrenYes   uint8  = 0x01
	dwarfEndOfChildren uint8  = 0x00

	// Tags.
	dwTagArrayType       uint64 = 0x01
	dwTagEnumerationType uint64 = 0x04
	dwTagCompileUnit     uint64 = 0x11
	dwTagSubprogram      uint64 = 0x2e
	dwTagFormalParameter uint64 = 0x05
	dwTagVariable        uint64 = 0x34
	dwTagBaseType        uint64 = 0x24
	dwTagPointerType     uint64 = 0x0f
	dwTagStructureType   uint64 = 0x13
	dwTagMember          uint64 = 0x0d
	dwTagSubrangeType    uint64 = 0x21
	dwTagEnumerator      uint64 = 0x28

	// Attributes.
	dwAtLocation          uint64 = 0x02
	dwAtName              uint64 = 0x03
	dwAtByteSize          uint64 = 0x0b
	dwAtStmtList          uint64 = 0x10
	dwAtLowPC             uint64 = 0x11
	dwAtHighPC            uint64 = 0x12
	dwAtLanguage          uint64 = 0x13
	dwAtCompDir           uint64 = 0x1b
	dwAtConstValue        uint64 = 0x1c
	dwAtProducer          uint64 = 0x25
	dwAtCount             uint64 = 0x37
	dwAtDataMemberLoc     uint64 = 0x38
	dwAtDeclFile          uint64 = 0x3a
	dwAtDeclLine          uint64 = 0x3b
	dwAtExternal          uint64 = 0x3f
	dwAtEncoding          uint64 = 0x3e
	dwAtFrameBase         uint64 = 0x40
	dwAtType              uint64 = 0x49
	dwAtLinkageName       uint64 = 0x6e
	dwAtLoclistsBase      uint64 = 0x8c
	dwAtDeclColumn        uint64 = 0x39
	dwAtSibling           uint64 = 0x01
	dwAtArtificial        uint64 = 0x34
	dwAtAccessibility     uint64 = 0x32
	dwAtCallingConvention uint64 = 0x36

	// Forms.
	dwFormAddr       uint64 = 0x01
	dwFormData1      uint64 = 0x0b
	dwFormData2      uint64 = 0x05
	dwFormData4      uint64 = 0x06
	dwFormData8      uint64 = 0x07
	dwFormStrp       uint64 = 0x0e
	dwFormUdata      uint64 = 0x0f
	dwFormRef4       uint64 = 0x13
	dwFormSecOffset  uint64 = 0x17
	dwFormExprloc    uint64 = 0x18
	dwFormFlagPres   uint64 = 0x19
	dwFormLineStrp   uint64 = 0x1f
	dwFormLoclistx   uint64 = 0x22
	dwFormRnglistx   uint64 = 0x23
	dwFormImplicitC0 uint64 = 0x21

	// Expression opcodes.
	dwOpReg0  uint8 = 0x50
	dwOpRegx  uint8 = 0x90
	dwOpFbreg uint8 = 0x91
	dwOpBreg6 uint8 = 0x76 // RBP + sleb128

	// Loclists entry kinds (DWARF 5).
	dwLLEEndOfList   uint8 = 0x00
	dwLLEOffsetPair  uint8 = 0x04
	dwLLEBaseAddress uint8 = 0x06

	// Abbreviation codes.
	abbrevCompileUnit     uint64 = 1
	abbrevBaseType        uint64 = 2
	abbrevPointerType     uint64 = 3
	abbrevStructType      uint64 = 4
	abbrevMember          uint64 = 5
	abbrevSubprogram      uint64 = 6
	abbrevParamExpr       uint64 = 7
	abbrevVarExpr         uint64 = 8
	abbrevVarLoclist      uint64 = 9
	abbrevVoidPointerType uint64 = 10
	abbrevArrayType       uint64 = 11
	abbrevSubrangeType    uint64 = 12
	abbrevEnumType        uint64 = 13
	abbrevEnumerator      uint64 = 14
	abbrevSubprogramTyped uint64 = 15
	abbrevParamLoclist    uint64 = 16

	// LEB128 constants.
	lebLow7Mask  uint8 = 0x7f
	lebContBit   uint8 = 0x80
	lebSignBit   uint8 = 0x40
	lebShiftBits uint  = 7
	maxInlineReg uint8 = 31
)

type strTable struct {
	buf     []byte
	offsets map[string]uint32
}

func newStrTable() *strTable {
	return &strTable{
		buf:     []byte{0},
		offsets: map[string]uint32{"": 0},
	}
}

func (tab *strTable) add(text string) uint32 {
	if off, exists := tab.offsets[text]; exists {
		return off
	}

	off := clampU32(len(tab.buf))
	tab.buf = append(tab.buf, text...)
	tab.buf = append(tab.buf, 0)
	tab.offsets[text] = off

	return off
}

// Build serializes unit into DWARF Version 5 ELF sections at the requested level.
func Build(unit Unit, level Level) Sections {
	if level == LevelNone {
		return Sections{
			DebugLine:     nil,
			DebugLineStr:  nil,
			DebugInfo:     nil,
			DebugAbbrev:   nil,
			DebugStr:      nil,
			DebugLoclists: nil,
			DebugNames:    nil,
		}
	}

	if unit.Producer == "" {
		unit.Producer = "temzunari"
	}

	if unit.CompDir == "" {
		unit.CompDir = "."
	}

	if len(unit.Files) == 0 && unit.MainFile != "" {
		unit.Files = []string{unit.MainFile}
	}

	debugStr := newStrTable()
	debugLineStr := newStrTable()

	debugLine := buildDebugLine(unit, debugLineStr)
	debugAbbrev := buildDebugAbbrev()

	var (
		debugLoclists []byte
		debugInfo     []byte
		debugNames    []byte
	)

	if level == LevelLine {
		debugInfo = buildLineOnlyDebugInfo(unit, debugStr)
	} else {
		locBuilder := newLoclistsBuilder(unit.LowPC)
		infoBytes, indexed := buildFullDebugInfo(unit, debugStr, locBuilder)
		debugInfo = infoBytes
		debugLoclists = locBuilder.finish()
		debugNames = buildDebugNames(debugStr, indexed)
	}

	return Sections{
		DebugLine:     debugLine,
		DebugLineStr:  debugLineStr.buf,
		DebugInfo:     debugInfo,
		DebugAbbrev:   debugAbbrev,
		DebugStr:      debugStr.buf,
		DebugLoclists: debugLoclists,
		DebugNames:    debugNames,
	}
}

func appendULEB128(buf []byte, val uint64) []byte {
	for {
		chunk := byte(val & uint64(lebLow7Mask))
		val >>= lebShiftBits

		if val != 0 {
			chunk |= lebContBit
		}

		buf = append(buf, chunk)
		if val == 0 {
			return buf
		}
	}
}

func appendSLEB128(buf []byte, val int64) []byte {
	for {
		chunk := byte(val & int64(lebLow7Mask))
		val >>= lebShiftBits

		done := (val == 0 && (chunk&lebSignBit) == 0) ||
			(val == -1 && (chunk&lebSignBit) != 0)
		if !done {
			chunk |= lebContBit
		}

		buf = append(buf, chunk)
		if done {
			return buf
		}
	}
}

func clampU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if uint64(val) > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func appendAttrPair(buf []byte, attr, form uint64) []byte {
	buf = appendULEB128(buf, attr)

	return appendULEB128(buf, form)
}

func appendAbbrevDecl(buf []byte, code, tag uint64, hasChildren uint8, pairs [][2]uint64) []byte {
	buf = appendULEB128(buf, code)
	buf = appendULEB128(buf, tag)
	buf = append(buf, hasChildren)

	for _, pair := range pairs {
		buf = appendAttrPair(buf, pair[0], pair[1])
	}

	buf = appendAttrPair(buf, 0, 0)

	return buf
}

func buildDebugAbbrev() []byte {
	var buf []byte

	buf = appendTypeAbbrevs(buf)
	buf = appendCompositeTypeAbbrevs(buf)
	buf = appendFuncAndVarAbbrevs(buf)

	return append(buf, 0) // end of abbreviation table
}

func appendTypeAbbrevs(buf []byte) []byte {
	buf = appendAbbrevDecl(buf, abbrevCompileUnit, dwTagCompileUnit, dwarfChildrenYes, [][2]uint64{
		{dwAtProducer, dwFormStrp},
		{dwAtLanguage, dwFormData2},
		{dwAtName, dwFormStrp},
		{dwAtCompDir, dwFormStrp},
		{dwAtLowPC, dwFormAddr},
		{dwAtHighPC, dwFormData8},
		{dwAtStmtList, dwFormSecOffset},
	})
	buf = appendAbbrevDecl(buf, abbrevBaseType, dwTagBaseType, dwarfChildrenNo, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtEncoding, dwFormData1},
		{dwAtByteSize, dwFormUdata},
	})
	buf = appendAbbrevDecl(buf, abbrevPointerType, dwTagPointerType, dwarfChildrenNo, [][2]uint64{
		{dwAtByteSize, dwFormUdata},
		{dwAtType, dwFormRef4},
	})
	buf = appendAbbrevDecl(buf, abbrevStructType, dwTagStructureType, dwarfChildrenYes, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtByteSize, dwFormUdata},
	})

	return appendAbbrevDecl(buf, abbrevMember, dwTagMember, dwarfChildrenNo, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtType, dwFormRef4},
		{dwAtDataMemberLoc, dwFormUdata},
	})
}

func appendCompositeTypeAbbrevs(buf []byte) []byte {
	buf = appendAbbrevDecl(buf, abbrevVoidPointerType, dwTagPointerType, dwarfChildrenNo, [][2]uint64{
		{dwAtByteSize, dwFormUdata},
	})
	buf = appendAbbrevDecl(buf, abbrevArrayType, dwTagArrayType, dwarfChildrenYes, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtType, dwFormRef4},
		{dwAtByteSize, dwFormUdata},
	})
	buf = appendAbbrevDecl(buf, abbrevSubrangeType, dwTagSubrangeType, dwarfChildrenNo, [][2]uint64{
		{dwAtCount, dwFormUdata},
	})
	buf = appendAbbrevDecl(buf, abbrevEnumType, dwTagEnumerationType, dwarfChildrenYes, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtEncoding, dwFormData1},
		{dwAtByteSize, dwFormUdata},
	})

	return appendAbbrevDecl(buf, abbrevEnumerator, dwTagEnumerator, dwarfChildrenNo, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtConstValue, dwFormUdata},
	})
}

func appendFuncAndVarAbbrevs(buf []byte) []byte {
	buf = appendAbbrevDecl(buf, abbrevSubprogram, dwTagSubprogram, dwarfChildrenYes, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtLinkageName, dwFormStrp},
		{dwAtDeclFile, dwFormUdata},
		{dwAtDeclLine, dwFormUdata},
		{dwAtLowPC, dwFormAddr},
		{dwAtHighPC, dwFormData8},
		{dwAtFrameBase, dwFormExprloc},
		{dwAtExternal, dwFormFlagPres},
	})
	buf = appendAbbrevDecl(buf, abbrevSubprogramTyped, dwTagSubprogram, dwarfChildrenYes, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtLinkageName, dwFormStrp},
		{dwAtDeclFile, dwFormUdata},
		{dwAtDeclLine, dwFormUdata},
		{dwAtLowPC, dwFormAddr},
		{dwAtHighPC, dwFormData8},
		{dwAtFrameBase, dwFormExprloc},
		{dwAtType, dwFormRef4},
		{dwAtExternal, dwFormFlagPres},
	})
	buf = appendAbbrevDecl(buf, abbrevParamExpr, dwTagFormalParameter, dwarfChildrenNo, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtDeclFile, dwFormUdata},
		{dwAtDeclLine, dwFormUdata},
		{dwAtType, dwFormRef4},
		{dwAtLocation, dwFormExprloc},
	})
	buf = appendAbbrevDecl(buf, abbrevParamLoclist, dwTagFormalParameter, dwarfChildrenNo, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtDeclFile, dwFormUdata},
		{dwAtDeclLine, dwFormUdata},
		{dwAtType, dwFormRef4},
		{dwAtLocation, dwFormSecOffset},
	})
	buf = appendAbbrevDecl(buf, abbrevVarExpr, dwTagVariable, dwarfChildrenNo, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtDeclFile, dwFormUdata},
		{dwAtDeclLine, dwFormUdata},
		{dwAtType, dwFormRef4},
		{dwAtLocation, dwFormExprloc},
	})

	return appendAbbrevDecl(buf, abbrevVarLoclist, dwTagVariable, dwarfChildrenNo, [][2]uint64{
		{dwAtName, dwFormStrp},
		{dwAtDeclFile, dwFormUdata},
		{dwAtDeclLine, dwFormUdata},
		{dwAtType, dwFormRef4},
		{dwAtLocation, dwFormSecOffset},
	})
}

func appendU16(buf []byte, val uint16) []byte {
	return binary.LittleEndian.AppendUint16(buf, val)
}

func appendU32(buf []byte, val uint32) []byte {
	return binary.LittleEndian.AppendUint32(buf, val)
}

func appendU64(buf []byte, val uint64) []byte {
	return binary.LittleEndian.AppendUint64(buf, val)
}
