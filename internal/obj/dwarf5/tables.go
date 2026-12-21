package dwarf5

import (
	"cmp"
	"encoding/binary"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DWARF 5 Line Number Program & Accelerator constants.
const (
	dwLineMinInstLen      uint8 = 1
	dwLineMaxOpsPerInst   uint8 = 1
	dwLineDefaultIsStmt   uint8 = 1
	dwLineBaseNeg5        byte  = 0xfb // -5 as signed byte
	dwLineRange14         uint8 = 14
	dwLineOpcodeBase13    uint8 = 13
	dwLNCTPath            uint64 = 0x01
	dwLNCTDirIndex        uint64 = 0x02
	dwLNSCopy             uint8 = 0x01
	dwLNSAdvancePC        uint8 = 0x02
	dwLNSAdvanceLine      uint8 = 0x03
	dwLNSSetFile          uint8 = 0x04
	dwLNSSetColumn        uint8 = 0x05
	dwLNSNegateStmt       uint8 = 0x06
	dwLNEEndSequence      uint8 = 0x01
	dwLNESetAddress       uint8 = 0x02
	dwLNEExtendedEscape   uint8 = 0x00
	dwLNESetAddrLen       uint8 = 9
	dwLNEStartUnitLenSize       = 4
	dwHeaderFixedBytes          = 8 // version(2)+unit_type(1)+addr_size(1)+abbrev_off(4)
	dwLoclistsHeaderFixed       = 8 // version(2)+addr_size(1)+seg_size(1)+offset_entry_count(4)
	dwIdxCompileUnit       uint64 = 1
	dwIdxDieOffset         uint64 = 3
	dwNamesAbbrevSubprog   uint64 = 1
	dwNamesAbbrevBaseType  uint64 = 2
	dwNamesAbbrevStruct    uint64 = 3
	dwNamesAbbrevEnum      uint64 = 4
	dwNamesAbbrevArray     uint64 = 5
	dwNamesAbbrevPointer   uint64 = 6
	dwNamesAugmentation           = "TMZN"
	dwNamesAugLen          uint32 = 4
	dwRegRBP               uint8  = 6
	dwFbregExprLen         uint8  = 1
	dwOpRegRBP             uint8  = dwOpReg0 + dwRegRBP
	dwUnitLenFieldSize            = 4
	dwFileFmtEntryCount    uint8  = 2
	dwSliceDefaultByteSize uint64 = 16
	dwSliceLenOffset       uint64 = 8
	dwDJBHashSeed          uint32 = 5381
	dwDJBHashMult          uint32 = 33
)

type indexedEntry struct {
	name       string
	nameOff    uint32
	dieOffset  uint32
	abbrevCode uint64
}

func buildDebugLine(unit Unit, lineStr *strTable) []byte {
	header := buildLineHeader(unit, lineStr)
	prog := buildLineProgram(unit)

	bodyLen := clampU32(len(header) + len(prog))
	out := make([]byte, 0, dwUnitLenFieldSize+len(header)+len(prog))
	out = appendU32(out, bodyLen)
	out = append(out, header...)
	out = append(out, prog...)

	return out
}

func buildLineHeader(unit Unit, lineStr *strTable) []byte {
	var hdr []byte

	hdr = appendU16(hdr, dwarfVersion5)
	hdr = append(hdr, dwarfAddrSize8, dwarfSegSelSize0)

	hdrLenPos := len(hdr)
	hdr = appendU32(hdr, 0) // header_length placeholder
	hdrBodyStart := len(hdr)

	hdr = append(hdr, dwLineMinInstLen, dwLineMaxOpsPerInst, dwLineDefaultIsStmt, dwLineBaseNeg5)
	hdr = append(hdr, dwLineRange14, dwLineOpcodeBase13)
	// Standard opcode argument counts for opcodes 1..12.
	hdr = append(hdr, 0, 1, 1, 1, 1, 0, 0, 0, 1, 0, 0, 1)

	// Directories table (1 entry: CompDir at index 0).
	hdr = append(hdr, 1) // directory_entry_format_count
	hdr = appendULEB128(hdr, dwLNCTPath)
	hdr = appendULEB128(hdr, dwFormLineStrp)
	hdr = appendULEB128(hdr, 1) // directories_count
	hdr = appendU32(hdr, lineStr.add(unit.CompDir))

	// File names table (index 0 = primary file, followed by unit.Files).
	files := unit.Files
	if len(files) == 0 {
		files = []string{unit.MainFile}
	}

	hdr = append(hdr, dwFileFmtEntryCount) // file_name_entry_format_count
	hdr = appendULEB128(hdr, dwLNCTPath)
	hdr = appendULEB128(hdr, dwFormLineStrp)
	hdr = appendULEB128(hdr, dwLNCTDirIndex)
	hdr = appendULEB128(hdr, dwFormUdata)
	hdr = appendULEB128(hdr, uint64(len(files)))

	for _, filePath := range files {
		clean := filepath.ToSlash(filePath)
		hdr = appendU32(hdr, lineStr.add(clean))
		hdr = appendULEB128(hdr, 0) // directory index 0
	}

	hdrBodyLen := clampU32(len(hdr) - hdrBodyStart)
	binary.LittleEndian.PutUint32(hdr[hdrLenPos:hdrLenPos+dwUnitLenFieldSize], hdrBodyLen)

	return hdr
}

func buildLineProgram(unit Unit) []byte {
	var prog []byte

	for _, fnInfo := range unit.Funcs {
		if fnInfo.HighPC <= fnInfo.LowPC {
			continue
		}

		rows := fnInfo.Lines
		if len(rows) == 0 {
			rows = []LineRow{{
				Address: fnInfo.LowPC,
				FileIdx: fnInfo.FileIdx,
				Line:    max(fnInfo.Line, 1),
				Column:  1,
				IsStmt:  true,
			}}
		}

		prog = appendFuncLineSequence(prog, rows, fnInfo.HighPC)
	}

	return prog
}

func appendFuncLineSequence(prog []byte, rawRows []LineRow, endPC uint64) []byte {
	rows := slices.Clone(rawRows)
	slices.SortStableFunc(rows, func(lhs, rhs LineRow) int {
		return cmp.Compare(lhs.Address, rhs.Address)
	})

	curPC := rows[0].Address
	curLine := int64(1)
	curFile := uint64(1)
	curCol := uint64(0)
	curIsStmt := true

	// Set initial PC address.
	prog = append(prog, dwLNEExtendedEscape, dwLNESetAddrLen, dwLNESetAddress)
	prog = appendU64(prog, curPC)

	for _, row := range rows {
		if row.Address > curPC {
			prog = append(prog, dwLNSAdvancePC)
			prog = appendULEB128(prog, row.Address-curPC)
			curPC = row.Address
		}

		if row.FileIdx != curFile {
			prog = append(prog, dwLNSSetFile)
			prog = appendULEB128(prog, row.FileIdx)
			curFile = row.FileIdx
		}

		targetLine := clampI64(max(row.Line, 1))
		if targetLine != curLine {
			prog = append(prog, dwLNSAdvanceLine)
			prog = appendSLEB128(prog, targetLine-curLine)
			curLine = targetLine
		}

		if row.Column != curCol {
			prog = append(prog, dwLNSSetColumn)
			prog = appendULEB128(prog, row.Column)
			curCol = row.Column
		}

		if row.IsStmt != curIsStmt {
			prog = append(prog, dwLNSNegateStmt)
			curIsStmt = row.IsStmt
		}

		prog = append(prog, dwLNSCopy)
	}

	if endPC > curPC {
		prog = append(prog, dwLNSAdvancePC)
		prog = appendULEB128(prog, endPC-curPC)
	}

	return append(prog, dwLNEExtendedEscape, 1, dwLNEEndSequence)
}

func buildLineOnlyDebugInfo(unit Unit, debugStr *strTable) []byte {
	var body []byte

	body = appendCUHeaderBody(body, unit, debugStr)
	body = append(body, dwarfEndOfChildren)

	return wrapUnitLength(body)
}

func buildFullDebugInfo(unit Unit, debugStr *strTable, locs *loclistsBuilder) ([]byte, []indexedEntry) {
	var body []byte

	body = appendCUHeaderBody(body, unit, debugStr)

	body, typeOffsets, indexed := emitAllTypeDIEs(body, unit.Types, debugStr)

	defaultTypeOff := uint32(0)
	if len(typeOffsets) > 0 {
		defaultTypeOff = typeOffsets[0]
	}

	for _, fnInfo := range unit.Funcs {
		dieOff := clampU32(dwUnitLenFieldSize + len(body))
		if fnInfo.Name != "" {
			indexed = append(indexed, indexedEntry{
				name:       fnInfo.Name,
				nameOff:    debugStr.add(fnInfo.Name),
				dieOffset:  dieOff,
				abbrevCode: dwNamesAbbrevSubprog,
			})
		}

		body = appendFuncDIE(body, fnInfo, typeOffsets, defaultTypeOff, debugStr, locs)
	}

	body = append(body, dwarfEndOfChildren)

	return wrapUnitLength(body), indexed
}

// emitAllTypeDIEs performs 2-pass type DIE serialization so forward and mutually recursive
// type references (e.g. pointer/struct/slice/array/enum cycles) resolve to exact non-zero
// DW_FORM_ref4 CU-relative DIE offsets.
func emitAllTypeDIEs(body []byte, types []TypeInfo, debugStr *strTable) ([]byte, []uint32, []indexedEntry) {
	startOff := dwUnitLenFieldSize + len(body)
	typeOffsets := make([]uint32, len(types))
	placeholder := make([]uint32, len(types))

	// Pass 1: measure exact DIE offsets (DW_FORM_ref4 and DW_FORM_strp are fixed 4-byte fields).
	var scratch []byte
	for idx, typ := range types {
		typeOffsets[idx] = clampU32(startOff + len(scratch))
		scratch = appendTypeDIE(scratch, typ, placeholder, types, debugStr)
	}

	// Pass 2: emit actual DIE bytes with resolved typeOffsets.
	indexed := make([]indexedEntry, 0, len(types))

	for idx, typ := range types {
		if typ.Name != "" {
			indexed = append(indexed, indexedEntry{
				name:       typ.Name,
				nameOff:    debugStr.add(typ.Name),
				dieOffset:  typeOffsets[idx],
				abbrevCode: typeKindNamesAbbrev(typ.Kind),
			})
		}

		body = appendTypeDIE(body, typ, typeOffsets, types, debugStr)
	}

	return body, typeOffsets, indexed
}

func typeKindNamesAbbrev(kind TypeKind) uint64 {
	switch kind {
	case TypeBase:
		return dwNamesAbbrevBaseType
	case TypePointer:
		return dwNamesAbbrevPointer
	case TypeStruct, TypeSlice:
		return dwNamesAbbrevStruct
	case TypeArray:
		return dwNamesAbbrevArray
	case TypeEnum:
		return dwNamesAbbrevEnum
	default:
		return dwNamesAbbrevStruct
	}
}

func appendCUHeaderBody(body []byte, unit Unit, debugStr *strTable) []byte {
	body = appendU16(body, dwarfVersion5)
	body = append(body, dwarfUTCompile, dwarfAddrSize8)
	body = appendU32(body, 0) // debug_abbrev_offset

	pcLen := uint64(0)
	if unit.HighPC > unit.LowPC {
		pcLen = unit.HighPC - unit.LowPC
	}

	body = appendULEB128(body, abbrevCompileUnit)
	body = appendU32(body, debugStr.add(unit.Producer))
	body = appendU16(body, dwarfLangC11)
	body = appendU32(body, debugStr.add(unit.MainFile))
	body = appendU32(body, debugStr.add(unit.CompDir))
	body = appendU64(body, unit.LowPC)
	body = appendU64(body, pcLen)
	body = appendU32(body, 0) // DW_AT_stmt_list offset 0

	return body
}

func appendTypeDIE(
	body []byte,
	typ TypeInfo,
	typeOffsets []uint32,
	allTypes []TypeInfo,
	debugStr *strTable,
) []byte {
	switch typ.Kind {
	case TypeBase:
		return appendBaseTypeDIE(body, typ, debugStr)
	case TypePointer:
		return appendPointerTypeDIE(body, typ, typeOffsets)
	case TypeStruct:
		return appendStructTypeDIE(body, typ.Name, typ.ByteSize, typ.Fields, typeOffsets, debugStr)
	case TypeSlice:
		return appendSliceTypeDIE(body, typ, typeOffsets, debugStr)
	case TypeArray:
		return appendArrayTypeDIE(body, typ, typeOffsets, allTypes, debugStr)
	case TypeEnum:
		return appendEnumTypeDIE(body, typ, debugStr)
	default:
		return body
	}
}

func appendBaseTypeDIE(body []byte, typ TypeInfo, debugStr *strTable) []byte {
	body = appendULEB128(body, abbrevBaseType)
	body = appendU32(body, debugStr.add(typ.Name))
	body = append(body, byte(typ.Encoding))

	return appendULEB128(body, max(typ.ByteSize, 1))
}

func appendPointerTypeDIE(body []byte, typ TypeInfo, typeOffsets []uint32) []byte {
	if typ.ElemType < 0 || typ.ElemType >= len(typeOffsets) {
		body = appendULEB128(body, abbrevVoidPointerType)

		return appendULEB128(body, uint64(dwarfAddrSize8))
	}

	body = appendULEB128(body, abbrevPointerType)
	body = appendULEB128(body, uint64(dwarfAddrSize8))

	return appendU32(body, typeOffsets[typ.ElemType])
}

func appendStructTypeDIE(
	body []byte,
	name string,
	byteSize uint64,
	fields []FieldInfo,
	typeOffsets []uint32,
	debugStr *strTable,
) []byte {
	body = appendULEB128(body, abbrevStructType)
	body = appendU32(body, debugStr.add(name))
	body = appendULEB128(body, byteSize)

	for _, field := range fields {
		fieldTypeOff := resolveTypeOffset(field.TypeIdx, typeOffsets)

		body = appendULEB128(body, abbrevMember)
		body = appendU32(body, debugStr.add(field.Name))
		body = appendU32(body, fieldTypeOff)
		body = appendULEB128(body, field.Offset)
	}

	return append(body, dwarfEndOfChildren)
}

func appendSliceTypeDIE(body []byte, typ TypeInfo, typeOffsets []uint32, debugStr *strTable) []byte {
	byteSize := typ.ByteSize
	if byteSize == 0 {
		byteSize = dwSliceDefaultByteSize
	}

	fields := typ.Fields
	if len(fields) == 0 {
		fields = []FieldInfo{
			{Name: "ptr", TypeIdx: typ.ElemType, Offset: 0},
			{Name: "len", TypeIdx: 0, Offset: dwSliceLenOffset},
		}
	}

	return appendStructTypeDIE(body, typ.Name, byteSize, fields, typeOffsets, debugStr)
}

func appendArrayTypeDIE(
	body []byte,
	typ TypeInfo,
	typeOffsets []uint32,
	allTypes []TypeInfo,
	debugStr *strTable,
) []byte {
	elemOff := resolveTypeOffset(typ.ElemType, typeOffsets)
	elemCount := resolveArrayCount(typ, allTypes)

	body = appendULEB128(body, abbrevArrayType)
	body = appendU32(body, debugStr.add(typ.Name))
	body = appendU32(body, elemOff)
	body = appendULEB128(body, typ.ByteSize)

	body = appendULEB128(body, abbrevSubrangeType)
	body = appendULEB128(body, elemCount)

	return append(body, dwarfEndOfChildren)
}

func resolveArrayCount(typ TypeInfo, allTypes []TypeInfo) uint64 {
	if len(typ.Fields) > 0 {
		return typ.Fields[0].Offset
	}

	if typ.ElemType >= 0 && typ.ElemType < len(allTypes) && allTypes[typ.ElemType].ByteSize > 0 {
		return typ.ByteSize / allTypes[typ.ElemType].ByteSize
	}

	return 0
}

func appendEnumTypeDIE(body []byte, typ TypeInfo, debugStr *strTable) []byte {
	enc := typ.Encoding
	if enc == 0 {
		enc = EncUnsigned
	}

	body = appendULEB128(body, abbrevEnumType)
	body = appendU32(body, debugStr.add(typ.Name))
	body = append(body, byte(enc))
	body = appendULEB128(body, max(typ.ByteSize, 1))

	for _, variant := range typ.Fields {
		body = appendULEB128(body, abbrevEnumerator)
		body = appendU32(body, debugStr.add(variant.Name))
		body = appendULEB128(body, variant.Offset)
	}

	return append(body, dwarfEndOfChildren)
}

func resolveTypeOffset(typeIdx int, typeOffsets []uint32) uint32 {
	if typeIdx >= 0 && typeIdx < len(typeOffsets) {
		return typeOffsets[typeIdx]
	}

	if len(typeOffsets) > 0 {
		return typeOffsets[0]
	}

	return 0
}

func appendFuncDIE(
	body []byte,
	fnInfo FuncInfo,
	typeOffsets []uint32,
	defaultTypeOff uint32,
	debugStr *strTable,
	locs *loclistsBuilder,
) []byte {
	pcLen := uint64(0)
	if fnInfo.HighPC > fnInfo.LowPC {
		pcLen = fnInfo.HighPC - fnInfo.LowPC
	}

	linkage := fnInfo.LinkageName
	if linkage == "" {
		linkage = fnInfo.Name
	}

	hasRetType := fnInfo.RetTypeIdx >= 0 && fnInfo.RetTypeIdx < len(typeOffsets)

	abbrev := abbrevSubprogram
	if hasRetType {
		abbrev = abbrevSubprogramTyped
	}

	body = appendULEB128(body, abbrev)
	body = appendU32(body, debugStr.add(fnInfo.Name))
	body = appendU32(body, debugStr.add(linkage))
	body = appendULEB128(body, fnInfo.FileIdx)
	body = appendULEB128(body, fnInfo.Line)
	body = appendU64(body, fnInfo.LowPC)
	body = appendU64(body, pcLen)
	// DW_AT_frame_base = DW_OP_reg6 (RBP)
	body = append(body, dwFbregExprLen, dwOpRegRBP)

	if hasRetType {
		body = appendU32(body, typeOffsets[fnInfo.RetTypeIdx])
	}
	// DW_AT_external uses DW_FORM_flag_present (0 bytes).

	for _, varInfo := range fnInfo.Vars {
		typeOff := defaultTypeOff
		if varInfo.TypeIdx >= 0 && varInfo.TypeIdx < len(typeOffsets) {
			typeOff = typeOffsets[varInfo.TypeIdx]
		}

		body = appendVarDIE(body, varInfo, typeOff, debugStr, locs)
	}

	return append(body, dwarfEndOfChildren)
}

func appendVarDIE(
	body []byte,
	varInfo VarInfo,
	typeOff uint32,
	debugStr *strTable,
	locs *loclistsBuilder,
) []byte {
	useLoclist := (!varInfo.IsParam && len(varInfo.Ranges) > 0) ||
		(varInfo.IsParam && len(varInfo.Ranges) > 1)
	if useLoclist {
		locOff := locs.addRanges(varInfo.Ranges)

		abbrev := abbrevVarLoclist
		if varInfo.IsParam {
			abbrev = abbrevParamLoclist
		}

		body = appendULEB128(body, abbrev)
		body = appendU32(body, debugStr.add(varInfo.Name))
		body = appendULEB128(body, varInfo.FileIdx)
		body = appendULEB128(body, varInfo.Line)
		body = appendU32(body, typeOff)

		return appendU32(body, locOff)
	}

	abbrev := abbrevVarExpr
	if varInfo.IsParam {
		abbrev = abbrevParamExpr
	}

	expr := encodeLocationExpr(varInfo.InReg, varInfo.DwarfReg, varInfo.FrameOffset)
	body = appendULEB128(body, abbrev)
	body = appendU32(body, debugStr.add(varInfo.Name))
	body = appendULEB128(body, varInfo.FileIdx)
	body = appendULEB128(body, varInfo.Line)
	body = appendU32(body, typeOff)
	body = appendULEB128(body, uint64(len(expr)))

	return append(body, expr...)
}

func encodeLocationExpr(inReg bool, dwarfReg uint8, frameOffset int64) []byte {
	if inReg {
		if dwarfReg <= maxInlineReg {
			return []byte{dwOpReg0 + dwarfReg}
		}

		return appendULEB128([]byte{dwOpRegx}, uint64(dwarfReg))
	}

	return appendSLEB128([]byte{dwOpBreg6}, frameOffset)
}

func wrapUnitLength(body []byte) []byte {
	out := make([]byte, 0, dwUnitLenFieldSize+len(body))
	out = appendU32(out, clampU32(len(body)))

	return append(out, body...)
}

type loclistsBuilder struct {
	baseAddr uint64
	entries  []byte
}

func newLoclistsBuilder(baseAddr uint64) *loclistsBuilder {
	return &loclistsBuilder{
		baseAddr: baseAddr,
		entries:  nil,
	}
}

func (builder *loclistsBuilder) addRanges(ranges []LocRange) uint32 {
	headerTotal := dwUnitLenFieldSize + dwLoclistsHeaderFixed
	offset := clampU32(headerTotal + len(builder.entries))

	builder.entries = append(builder.entries, dwLLEBaseAddress)
	builder.entries = appendU64(builder.entries, builder.baseAddr)

	for _, rng := range ranges {
		startOff := uint64(0)
		if rng.StartPC > builder.baseAddr {
			startOff = rng.StartPC - builder.baseAddr
		}

		endOff := startOff
		if rng.EndPC > builder.baseAddr {
			endOff = rng.EndPC - builder.baseAddr
		}

		expr := encodeLocationExpr(rng.InReg, rng.DwarfReg, rng.FrameOffset)

		builder.entries = append(builder.entries, dwLLEOffsetPair)
		builder.entries = appendULEB128(builder.entries, startOff)
		builder.entries = appendULEB128(builder.entries, endOff)
		builder.entries = appendULEB128(builder.entries, uint64(len(expr)))
		builder.entries = append(builder.entries, expr...)
	}

	builder.entries = append(builder.entries, dwLLEEndOfList)

	return offset
}

func (builder *loclistsBuilder) finish() []byte {
	if len(builder.entries) == 0 {
		// Emit minimal valid empty DWARF 5 .debug_loclists table.
		builder.entries = []byte{dwLLEEndOfList}
	}

	var body []byte

	body = appendU16(body, dwarfVersion5)
	body = append(body, dwarfAddrSize8, dwarfSegSelSize0)
	body = appendU32(body, 0) // offset_entry_count = 0
	body = append(body, builder.entries...)

	return wrapUnitLength(body)
}

func clampI64(val uint64) int64 {
	if val > math.MaxInt64 {
		return math.MaxInt64
	}

	return int64(val)
}

type debugNameGroup struct {
	name    string
	nameOff uint32
	hash    uint32
	bucket  uint32
	entries []indexedEntry
}

// buildDebugNames emits a DWARF 5 §6.1.1 compliant `.debug_names` accelerator table
// with case-folding DJB hash buckets (§7.33), deduplicated name slots, and exact DIE tags.
func buildDebugNames(_ *strTable, entries []indexedEntry) []byte {
	groups := groupDebugNames(entries)
	bucketCount := clampU32(len(groups))
	buckets := assignDebugNameBuckets(groups, bucketCount)
	abbrevTbl := buildDebugNamesAbbrev()
	entryOffsets, entryPool := buildDebugNamesPool(groups)

	var body []byte

	body = appendU16(body, dwarfVersion5)
	body = appendU16(body, 0) // padding
	body = appendU32(body, 1) // comp_unit_count
	body = appendU32(body, 0) // local_type_unit_count
	body = appendU32(body, 0) // foreign_type_unit_count
	body = appendU32(body, bucketCount)
	body = appendU32(body, clampU32(len(groups)))
	body = appendU32(body, clampU32(len(abbrevTbl)))
	body = appendU32(body, dwNamesAugLen)
	body = append(body, []byte(dwNamesAugmentation)...)
	body = appendU32(body, 0) // CU list (CU 0 at offset 0)

	for _, bucketHead := range buckets {
		body = appendU32(body, bucketHead)
	}

	if bucketCount > 0 {
		for _, grp := range groups {
			body = appendU32(body, grp.hash)
		}
	}

	for _, grp := range groups {
		body = appendU32(body, grp.nameOff)
	}

	for _, off := range entryOffsets {
		body = appendU32(body, off)
	}

	body = append(body, abbrevTbl...)
	body = append(body, entryPool...)

	return wrapUnitLength(body)
}

func groupDebugNames(entries []indexedEntry) []debugNameGroup {
	byName := make(map[string]int, len(entries))
	groups := make([]debugNameGroup, 0, len(entries))

	for _, entry := range entries {
		if entry.name == "" {
			continue
		}

		if idx, exists := byName[entry.name]; exists {
			groups[idx].entries = append(groups[idx].entries, entry)

			continue
		}

		byName[entry.name] = len(groups)
		groups = append(groups, debugNameGroup{
			name:    entry.name,
			nameOff: entry.nameOff,
			hash:    djbHashCaseFold(entry.name),
			bucket:  0,
			entries: []indexedEntry{entry},
		})
	}

	return groups
}

func assignDebugNameBuckets(groups []debugNameGroup, bucketCount uint32) []uint32 {
	if bucketCount == 0 {
		return nil
	}

	for idx := range groups {
		groups[idx].bucket = groups[idx].hash % bucketCount
	}

	slices.SortFunc(groups, func(lhs, rhs debugNameGroup) int {
		if lhs.bucket != rhs.bucket {
			return cmp.Compare(lhs.bucket, rhs.bucket)
		}

		if lhs.hash != rhs.hash {
			return cmp.Compare(lhs.hash, rhs.hash)
		}

		return strings.Compare(lhs.name, rhs.name)
	})

	buckets := make([]uint32, bucketCount)
	for idx, grp := range groups {
		if buckets[grp.bucket] == 0 {
			buckets[grp.bucket] = clampU32(idx + 1) // 1-based index per DWARF 5 §6.1.1.4.3
		}
	}

	return buckets
}

// djbHashCaseFold implements the DWARF 5 §7.33 case-folding DJB hash over UTF-8 bytes.
func djbHashCaseFold(name string) uint32 {
	hash := dwDJBHashSeed

	var utf8Buf [utf8.UTFMax]byte

	for _, ch := range name {
		folded := unicode.ToLower(ch)
		written := utf8.EncodeRune(utf8Buf[:], folded)

		for _, rawByte := range utf8Buf[:written] {
			hash = hash*dwDJBHashMult + uint32(rawByte)
		}
	}

	return hash
}

func buildDebugNamesAbbrev() []byte {
	specs := [...]struct {
		code uint64
		tag  uint64
	}{
		{dwNamesAbbrevSubprog, dwTagSubprogram},
		{dwNamesAbbrevBaseType, dwTagBaseType},
		{dwNamesAbbrevStruct, dwTagStructureType},
		{dwNamesAbbrevEnum, dwTagEnumerationType},
		{dwNamesAbbrevArray, dwTagArrayType},
		{dwNamesAbbrevPointer, dwTagPointerType},
	}

	var abbrevTbl []byte

	for _, spec := range specs {
		abbrevTbl = appendULEB128(abbrevTbl, spec.code)
		abbrevTbl = appendULEB128(abbrevTbl, spec.tag)
		abbrevTbl = appendULEB128(abbrevTbl, dwIdxCompileUnit)
		abbrevTbl = appendULEB128(abbrevTbl, dwFormUdata)
		abbrevTbl = appendULEB128(abbrevTbl, dwIdxDieOffset)
		abbrevTbl = appendULEB128(abbrevTbl, dwFormRef4)
		abbrevTbl = append(abbrevTbl, 0, 0)
	}

	return append(abbrevTbl, 0)
}

func buildDebugNamesPool(groups []debugNameGroup) ([]uint32, []byte) {
	entryOffsets := make([]uint32, len(groups))

	var entryPool []byte

	for idx, grp := range groups {
		entryOffsets[idx] = clampU32(len(entryPool))

		for _, entry := range grp.entries {
			entryPool = appendULEB128(entryPool, entry.abbrevCode)
			entryPool = appendULEB128(entryPool, 0) // CU index 0
			entryPool = appendU32(entryPool, entry.dieOffset)
		}

		entryPool = append(entryPool, 0) // end of entry list
	}

	return entryOffsets, entryPool
}
