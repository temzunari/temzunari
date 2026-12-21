package dwarf5_test

import (
	"bytes"
	"debug/dwarf"
	"encoding/binary"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/temzunari/temzunari/internal/obj/dwarf5"
)

const testTypeInt64 = "Int64"

func sampleTypes() []dwarf5.TypeInfo {
	return []dwarf5.TypeInfo{
		{
			Kind:     dwarf5.TypeBase,
			Name:     testTypeInt64,
			ByteSize: 8,
			Encoding: dwarf5.EncSigned,
			ElemType: -1,
			Fields:   nil,
		},
		{
			Kind:     dwarf5.TypeStruct,
			Name:     "Point",
			ByteSize: 16,
			Encoding: 0,
			ElemType: -1,
			Fields: []dwarf5.FieldInfo{
				{Name: "x", TypeIdx: 0, Offset: 0},
				{Name: "y", TypeIdx: 0, Offset: 8},
			},
		},
	}
}

func sampleUnit() dwarf5.Unit {
	return dwarf5.Unit{
		Producer: "temzunari 0.1.0",
		CompDir:  "/workspace/demo",
		MainFile: "main.tmznr",
		Files:    []string{"main.tmznr"},
		LowPC:    0x401000,
		HighPC:   0x401040,
		Types:    sampleTypes(),
		Funcs: []dwarf5.FuncInfo{
			{
				Name:        "main",
				LinkageName: "tmznr__main__main",
				FileIdx:     0,
				Line:        3,
				LowPC:       0x401000,
				HighPC:      0x401040,
				RetTypeIdx:  0,
				Vars: []dwarf5.VarInfo{
					{
						Name: "arg0", FileIdx: 0, Line: 3, TypeIdx: 0,
						IsParam: true, InReg: true, DwarfReg: 5, FrameOffset: 0, Ranges: nil,
					},
					{
						Name: "total", FileIdx: 0, Line: 4, TypeIdx: 0,
						IsParam: false, InReg: false, DwarfReg: 0, FrameOffset: -8,
						Ranges: []dwarf5.LocRange{{
							StartPC: 0x401008, EndPC: 0x401038,
							InReg: false, DwarfReg: 0, FrameOffset: -8,
						}},
					},
				},
				Lines: []dwarf5.LineRow{
					{Address: 0x401000, FileIdx: 0, Line: 3, Column: 1, IsStmt: true},
					{Address: 0x401010, FileIdx: 0, Line: 4, Column: 5, IsStmt: true},
					{Address: 0x401020, FileIdx: 0, Line: 5, Column: 5, IsStmt: true},
				},
			},
		},
	}
}

func TestBuildFullDWARF5ParsedByStdlibDebugDwarf(t *testing.T) {
	t.Parallel()

	secs := dwarf5.Build(sampleUnit(), dwarf5.LevelFull)
	if len(secs.DebugInfo) == 0 || len(secs.DebugLine) == 0 ||
		len(secs.DebugLoclists) == 0 || len(secs.DebugNames) == 0 {
		t.Fatal("expected all DWARF 5 sections to be populated")
	}

	data, err := dwarf.New(
		secs.DebugAbbrev, nil, nil, secs.DebugInfo,
		secs.DebugLine, nil, nil, secs.DebugStr,
	)
	if err != nil {
		t.Fatalf("debug/dwarf.New failed: %v", err)
	}

	err = data.AddSection(".debug_line_str", secs.DebugLineStr)
	if err != nil {
		t.Fatalf("AddSection(.debug_line_str) failed: %v", err)
	}

	verifyDIEsAndLineTable(t, data)

	if ver := binary.LittleEndian.Uint16(secs.DebugLoclists[4:6]); ver != 5 {
		t.Fatalf(".debug_loclists version = %d, want 5", ver)
	}

	if ver := binary.LittleEndian.Uint16(secs.DebugNames[4:6]); ver != 5 {
		t.Fatalf(".debug_names version = %d, want 5", ver)
	}
}

type seenDIEFlags struct {
	cu    *dwarf.Entry
	fn    bool
	param bool
	local bool
	typ   bool
}

func collectSeenDIEs(t *testing.T, data *dwarf.Data) seenDIEFlags {
	t.Helper()

	var seen seenDIEFlags

	reader := data.Reader()

	for {
		entry, err := reader.Next()
		if err != nil {
			t.Fatalf("DWARF reader.Next failed: %v", err)
		}

		if entry == nil {
			return seen
		}

		recordSeenDIE(&seen, entry)
	}
}

func recordSeenDIE(seen *seenDIEFlags, entry *dwarf.Entry) {
	name, _ := entry.Val(dwarf.AttrName).(string)

	switch {
	case entry.Tag == dwarf.TagCompileUnit:
		seen.cu = entry
	case entry.Tag == dwarf.TagSubprogram && name == "main":
		seen.fn = true
	case entry.Tag == dwarf.TagFormalParameter && name == "arg0":
		seen.param = true
	case entry.Tag == dwarf.TagVariable && name == "total":
		seen.local = true
	case entry.Tag == dwarf.TagStructType && name == "Point":
		seen.typ = true
	}
}

func verifyDIEsAndLineTable(t *testing.T, data *dwarf.Data) {
	t.Helper()

	seen := collectSeenDIEs(t, data)
	if seen.cu == nil || !seen.fn || !seen.param || !seen.local || !seen.typ {
		t.Fatalf("missing DIEs: %+v", seen)
	}

	lineReader, err := data.LineReader(seen.cu)
	if err != nil || lineReader == nil {
		t.Fatalf("LineReader failed: err=%v lr=%v", err, lineReader)
	}

	var lineEntry dwarf.LineEntry

	err = lineReader.SeekPC(0x401010, &lineEntry)
	if err != nil {
		t.Fatalf("SeekPC(0x401010) failed: %v", err)
	}

	if lineEntry.Line != 4 {
		t.Fatalf("SeekPC(0x401010) line = %d, want 4", lineEntry.Line)
	}
}

func TestBuildLineOnlyDWARF5(t *testing.T) {
	t.Parallel()

	secs := dwarf5.Build(sampleUnit(), dwarf5.LevelLine)
	if len(secs.DebugLine) == 0 || len(secs.DebugInfo) == 0 {
		t.Fatal("expected .debug_line and minimal .debug_info for LevelLine")
	}

	if len(secs.DebugLoclists) != 0 || len(secs.DebugNames) != 0 {
		t.Fatal("expected no .debug_loclists or .debug_names for LevelLine")
	}
}

func buildForwardAndCompositeTypes() []dwarf5.TypeInfo {
	// Deliberately place forward and mutually recursive references BEFORE their targets:
	// 0: Struct Node { next: *Node (1), value: Int64 (6), color: Color (4) }
	// 1: Pointer -> Node (0)
	// 2: Array [4]Int64 -> elem Int64 (6)
	// 3: Slice []Int64 -> ptr *Int64 (7), len USize (8)
	// 4: Enum Color { Red=0, Green=1, Blue=2 }
	// 5: Void pointer (*void)
	// 6: Base Int64
	// 7: Pointer -> Int64 (6)
	// 8: Base USize
	return []dwarf5.TypeInfo{
		{
			Kind: dwarf5.TypeStruct, Name: "Node", ByteSize: 24, Encoding: 0, ElemType: -1,
			Fields: []dwarf5.FieldInfo{
				{Name: "next", TypeIdx: 1, Offset: 0},
				{Name: "value", TypeIdx: 6, Offset: 8},
				{Name: "color", TypeIdx: 4, Offset: 16},
			},
		},
		dwarf5.NewPointerType("*Node", 0),
		dwarf5.NewArrayType("[4]Int64", 6, 4, 32),
		dwarf5.NewSliceType("[]Int64", 7, 8),
		dwarf5.NewEnumType("Color", 1, dwarf5.EncUnsigned, []dwarf5.FieldInfo{
			{Name: "Red", TypeIdx: -1, Offset: 0},
			{Name: "Green", TypeIdx: -1, Offset: 1},
			{Name: "Blue", TypeIdx: -1, Offset: 2},
		}),
		dwarf5.NewPointerType("*void", -1),
		{Kind: dwarf5.TypeBase, Name: testTypeInt64, ByteSize: 8, Encoding: dwarf5.EncSigned, ElemType: -1, Fields: nil},
		dwarf5.NewPointerType("*Int64", 6),
		{Kind: dwarf5.TypeBase, Name: "USize", ByteSize: 8, Encoding: dwarf5.EncUnsigned, ElemType: -1, Fields: nil},
	}
}

func buildCompositeUnit() dwarf5.Unit {
	return dwarf5.Unit{
		Producer: "temzunari",
		CompDir:  "/src",
		MainFile: "node.tmznr",
		Files:    []string{"node.tmznr", "helper.tmznr"},
		LowPC:    0x402000,
		HighPC:   0x402080,
		Types:    buildForwardAndCompositeTypes(),
		Funcs: []dwarf5.FuncInfo{
			{
				Name: "Node", LinkageName: "tmznr__Node_ctor", FileIdx: 0, Line: 10,
				LowPC: 0x402000, HighPC: 0x402040, RetTypeIdx: 0,
				Vars: []dwarf5.VarInfo{
					{
						Name: "self", FileIdx: 0, Line: 10, TypeIdx: 1,
						IsParam: true, InReg: true, DwarfReg: 5, FrameOffset: 0,
						Ranges: []dwarf5.LocRange{
							{StartPC: 0x402000, EndPC: 0x402010, InReg: true, DwarfReg: 5, FrameOffset: 0},
							{StartPC: 0x402010, EndPC: 0x402040, InReg: false, DwarfReg: 0, FrameOffset: -8},
						},
					},
				},
				Lines: []dwarf5.LineRow{
					{Address: 0x402020, FileIdx: 1, Line: 20, Column: 4, IsStmt: true},
					{Address: 0x402000, FileIdx: 0, Line: 10, Column: 1, IsStmt: true},
				},
			},
			{
				Name: "noop", LinkageName: "tmznr__noop", FileIdx: 0, Line: 30,
				LowPC: 0x402040, HighPC: 0x402080, RetTypeIdx: -1,
				Vars:  nil,
				Lines: nil,
			},
		},
	}
}

func TestTwoPassForwardTypeRefsAndCompositeDIEs(t *testing.T) {
	t.Parallel()

	secs := dwarf5.Build(buildCompositeUnit(), dwarf5.LevelFull)

	data, err := dwarf.New(
		secs.DebugAbbrev, nil, nil, secs.DebugInfo,
		secs.DebugLine, nil, nil, secs.DebugStr,
	)
	if err != nil {
		t.Fatalf("dwarf.New failed: %v", err)
	}

	err = data.AddSection(".debug_line_str", secs.DebugLineStr)
	if err != nil {
		t.Fatalf("AddSection(.debug_line_str): %v", err)
	}

	entriesByOff, dieOffByName := indexAllDIEs(t, data)
	verifyForwardTypeResolution(t, entriesByOff, dieOffByName)
	verifyCompositeTagsAndRetType(t, entriesByOff, dieOffByName)
	verifyDebugNamesHashTable(t, secs, entriesByOff)
}

func indexAllDIEs(t *testing.T, data *dwarf.Data) (map[dwarf.Offset]*dwarf.Entry, map[string]dwarf.Offset) {
	t.Helper()

	byOff := make(map[dwarf.Offset]*dwarf.Entry)
	byName := make(map[string]dwarf.Offset)
	reader := data.Reader()

	for {
		entry, err := reader.Next()
		if err != nil {
			t.Fatalf("reader.Next: %v", err)
		}

		if entry == nil {
			return byOff, byName
		}

		byOff[entry.Offset] = entry

		if name, ok := entry.Val(dwarf.AttrName).(string); ok && name != "" {
			key := entry.Tag.String() + ":" + name
			byName[key] = entry.Offset
		}
	}
}

func verifyForwardTypeResolution(
	t *testing.T,
	byOff map[dwarf.Offset]*dwarf.Entry,
	byName map[string]dwarf.Offset,
) {
	t.Helper()

	nodeOff := byName[dwarf.TagStructType.String()+":Node"]
	int64Off := byName[dwarf.TagBaseType.String()+":"+testTypeInt64]
	colorOff := byName[dwarf.TagEnumerationType.String()+":Color"]

	if nodeOff == 0 || int64Off == 0 || colorOff == 0 {
		t.Fatalf("missing expected type DIEs: Node=%#x Int64=%#x Color=%#x", nodeOff, int64Off, colorOff)
	}

	assertAllTypeAttrsResolved(t, byOff)
	assertMemberTypeTarget(t, byOff, byName, "value", int64Off)
	assertMemberTypeTarget(t, byOff, byName, "color", colorOff)

	// Verify Node.next points to *Node, whose DW_AT_type points back to Node (recursive cycle).
	nextMember := byOff[byName[dwarf.TagMember.String()+":next"]]
	ptrOff, _ := nextMember.Val(dwarf.AttrType).(dwarf.Offset)
	ptrDIE := byOff[ptrOff]

	if ptrDIE == nil || ptrDIE.Tag != dwarf.TagPointerType {
		t.Fatalf("Node.next target = %v, want TagPointerType", ptrDIE)
	}

	if pointee, _ := ptrDIE.Val(dwarf.AttrType).(dwarf.Offset); pointee != nodeOff {
		t.Fatalf("*Node DW_AT_type = %#x, want Node %#x", pointee, nodeOff)
	}
}

func assertAllTypeAttrsResolved(t *testing.T, byOff map[dwarf.Offset]*dwarf.Entry) {
	t.Helper()

	for off, entry := range byOff {
		typeVal, hasType := entry.Val(dwarf.AttrType).(dwarf.Offset)
		if !hasType {
			continue
		}

		if typeVal == 0 || byOff[typeVal] == nil {
			t.Fatalf("DIE at %#x (%v) has unresolved DW_AT_type=%#x", off, entry.Tag, typeVal)
		}
	}
}

func assertMemberTypeTarget(
	t *testing.T,
	byOff map[dwarf.Offset]*dwarf.Entry,
	byName map[string]dwarf.Offset,
	memberName string,
	wantOff dwarf.Offset,
) {
	t.Helper()

	member := byOff[byName[dwarf.TagMember.String()+":"+memberName]]
	if member == nil {
		t.Fatalf("missing member %q", memberName)
	}

	if got, _ := member.Val(dwarf.AttrType).(dwarf.Offset); got != wantOff {
		t.Fatalf("member %q DW_AT_type = %#x, want %#x", memberName, got, wantOff)
	}
}

func verifyCompositeTagsAndRetType(
	t *testing.T,
	byOff map[dwarf.Offset]*dwarf.Entry,
	byName map[string]dwarf.Offset,
) {
	t.Helper()

	if byName[dwarf.TagArrayType.String()+":[4]Int64"] == 0 {
		t.Fatal("missing DW_TAG_array_type for [4]Int64")
	}

	if byName[dwarf.TagStructType.String()+":[]Int64"] == 0 {
		t.Fatal("missing DW_TAG_structure_type for []Int64 slice")
	}

	if byName[dwarf.TagEnumerator.String()+":Blue"] == 0 {
		t.Fatal("missing DW_TAG_enumerator for Blue")
	}

	nodeFn := byOff[byName[dwarf.TagSubprogram.String()+":Node"]]
	nodeTypeOff := byName[dwarf.TagStructType.String()+":Node"]

	if retType, _ := nodeFn.Val(dwarf.AttrType).(dwarf.Offset); retType != nodeTypeOff {
		t.Fatalf("subprogram Node DW_AT_type = %#x, want %#x", retType, nodeTypeOff)
	}

	noopFn := byOff[byName[dwarf.TagSubprogram.String()+":noop"]]
	if noopFn.Val(dwarf.AttrType) != nil {
		t.Fatal("void subprogram noop should not have DW_AT_type")
	}
}

type parsedDebugNames struct {
	bucketCount uint32
	nameCount   uint32
	buckets     []uint32
	hashes      []uint32
	strOffs     []uint32
	entryOffs   []uint32
	abbrevTags  map[uint64]dwarf.Tag
	entryPool   []byte
	debugStr    []byte
}

func parseDebugNamesTable(t *testing.T, secs dwarf5.Sections) parsedDebugNames {
	t.Helper()

	raw := secs.DebugNames
	unitLen := binary.LittleEndian.Uint32(raw[0:4])

	if int(unitLen)+4 != len(raw) {
		t.Fatalf(".debug_names unit_length=%d, len(raw)=%d", unitLen, len(raw))
	}

	ver := binary.LittleEndian.Uint16(raw[4:6])
	compUnits := binary.LittleEndian.Uint32(raw[8:12])
	bucketCount := binary.LittleEndian.Uint32(raw[20:24])
	nameCount := binary.LittleEndian.Uint32(raw[24:28])
	abbrevSize := binary.LittleEndian.Uint32(raw[28:32])
	augSize := binary.LittleEndian.Uint32(raw[32:36])

	if ver != 5 || compUnits != 1 || bucketCount == 0 || nameCount == 0 {
		t.Fatalf("unexpected .debug_names header: ver=%d cu=%d buckets=%d names=%d", ver, compUnits, bucketCount, nameCount)
	}

	pos := 36 + int(augSize) + int(compUnits)*4
	buckets, pos := readU32Slice(raw, pos, int(bucketCount))
	hashes, pos := readU32Slice(raw, pos, int(nameCount))
	strOffs, pos := readU32Slice(raw, pos, int(nameCount))
	entryOffs, pos := readU32Slice(raw, pos, int(nameCount))
	abbrevTags := parseNamesAbbrevTable(raw[pos : pos+int(abbrevSize)])
	entryPool := raw[pos+int(abbrevSize):]

	return parsedDebugNames{
		bucketCount: bucketCount,
		nameCount:   nameCount,
		buckets:     buckets,
		hashes:      hashes,
		strOffs:     strOffs,
		entryOffs:   entryOffs,
		abbrevTags:  abbrevTags,
		entryPool:   entryPool,
		debugStr:    secs.DebugStr,
	}
}

func readU32Slice(raw []byte, pos, count int) ([]uint32, int) {
	out := make([]uint32, count)
	for idx := range count {
		out[idx] = binary.LittleEndian.Uint32(raw[pos : pos+4])
		pos += 4
	}

	return out, pos
}

func parseNamesAbbrevTable(tbl []byte) map[uint64]dwarf.Tag {
	tags := make(map[uint64]dwarf.Tag)
	pos := 0

	for pos < len(tbl) {
		code, next := readULEB(tbl, pos)
		pos = next

		if code == 0 {
			break
		}

		tagVal, next := readULEB(tbl, pos)
		pos = next
		tags[code] = dwarf.Tag(tagVal & 0xffffffff)

		for pos < len(tbl) {
			attr, nextA := readULEB(tbl, pos)
			form, nextF := readULEB(tbl, nextA)
			pos = nextF

			if attr == 0 && form == 0 {
				break
			}
		}
	}

	return tags
}

func readULEB(buf []byte, pos int) (uint64, int) {
	var (
		res   uint64
		shift uint
	)

	for pos < len(buf) {
		val := buf[pos]
		pos++
		res |= uint64(val&0x7f) << shift

		if val&0x80 == 0 {
			break
		}

		shift += 7
	}

	return res, pos
}

func testDJBHashCaseFold(name string) uint32 {
	const (
		seed uint32 = 5381
		mult uint32 = 33
	)

	hash := seed

	var buf [utf8.UTFMax]byte

	for _, ch := range name {
		written := utf8.EncodeRune(buf[:], unicode.ToLower(ch))
		for _, rawByte := range buf[:written] {
			hash = hash*mult + uint32(rawByte)
		}
	}

	return hash
}

func (tbl *parsedDebugNames) lookup(query string) []struct {
	tag    dwarf.Tag
	dieOff dwarf.Offset
} {
	hash := testDJBHashCaseFold(query)
	bucket := hash % tbl.bucketCount
	head := tbl.buckets[bucket]

	if head == 0 {
		return nil
	}

	var results []struct {
		tag    dwarf.Tag
		dieOff dwarf.Offset
	}

	for idx := int(head - 1); idx < int(tbl.nameCount); idx++ {
		if tbl.hashes[idx]%tbl.bucketCount != bucket {
			break
		}

		if tbl.hashes[idx] != hash {
			continue
		}

		name := readCStringAt(tbl.debugStr, tbl.strOffs[idx])
		if testDJBHashCaseFold(name) != hash {
			continue
		}

		pos := int(tbl.entryOffs[idx])
		for pos < len(tbl.entryPool) {
			code, next := readULEB(tbl.entryPool, pos)
			pos = next

			if code == 0 {
				break
			}

			_, pos = readULEB(tbl.entryPool, pos) // CU index
			dieOff := dwarf.Offset(binary.LittleEndian.Uint32(tbl.entryPool[pos : pos+4]))
			pos += 4

			results = append(results, struct {
				tag    dwarf.Tag
				dieOff dwarf.Offset
			}{tag: tbl.abbrevTags[code], dieOff: dieOff})
		}
	}

	return results
}

func readCStringAt(table []byte, off uint32) string {
	if int(off) >= len(table) {
		return ""
	}

	before, _, _ := bytes.Cut(table[off:], []byte{0})

	return string(before)
}

func verifyDebugNamesHashTable(t *testing.T, secs dwarf5.Sections, byOff map[dwarf.Offset]*dwarf.Entry) {
	t.Helper()

	tbl := parseDebugNamesTable(t, secs)

	// "Node" is shared by both DW_TAG_structure_type and DW_TAG_subprogram
	// (verifies deduplicated multi-entry list and case-folded lookup).
	nodeHits := tbl.lookup("NODE")
	if len(nodeHits) != 2 {
		t.Fatalf(".debug_names lookup(\"NODE\") returned %d entries, want 2 (struct + subprogram)", len(nodeHits))
	}

	for _, hit := range nodeHits {
		die := byOff[hit.dieOff]
		if die == nil || die.Tag != hit.tag {
			t.Fatalf(".debug_names entry tag=%v off=%#x mismatches DIE %v", hit.tag, hit.dieOff, die)
		}
	}

	// Verify exact tag normalization for Int64 (base_type), Color (enumeration_type), and [4]Int64 (array_type).
	expectedTags := map[string]dwarf.Tag{
		testTypeInt64: dwarf.TagBaseType,
		"Color":    dwarf.TagEnumerationType,
		"[4]Int64": dwarf.TagArrayType,
		"noop":     dwarf.TagSubprogram,
	}

	for name, wantTag := range expectedTags {
		hits := tbl.lookup(name)
		if len(hits) != 1 || hits[0].tag != wantTag {
			t.Fatalf(".debug_names lookup(%q) = %+v, want single %v", name, hits, wantTag)
		}

		if die := byOff[hits[0].dieOff]; die == nil || die.Tag != wantTag {
			t.Fatalf(".debug_names %q points to DIE %v, want %v", name, die, wantTag)
		}
	}
}
