package driver

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/obj/dwarf5"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	dwarfRegRDI            uint8 = 5
	dwarfRegRSI            uint8 = 4
	dwarfRegRDX            uint8 = 1
	dwarfRegRCX            uint8 = 2
	dwarfRegR8             uint8 = 8
	dwarfRegR9             uint8 = 9
	dwarfRegXMM0           uint8 = 17
	dwarfMaxXMMArgRegs           = 8
	dwarfStackArgBaseOff   int64 = 16
	dwarfSlotStep          int64 = 8
	dwarfDefaultSize             = 8
	dwarfVoidRetTypeIdx          = -1
	dwarfMaxLineRowsPerFn        = 256
)

// ResolveDebugLevel returns the effective DWARF 5 level for mode unless overridden explicitly.
func ResolveDebugLevel(mode mir.BuildMode, override *dwarf5.Level) dwarf5.Level {
	if override != nil {
		return *override
	}

	switch mode {
	case mir.ModeDebug:
		return dwarf5.LevelFull
	case mir.ModeReleaseSafe:
		return dwarf5.LevelLine
	case mir.ModeReleaseFast:
		return dwarf5.LevelNone
	default:
		return dwarf5.LevelFull
	}
}

func buildDWARFBuilder(
	displayPath string,
	semaProg *sema.Program,
	layouts *layout.Engine,
	compiled *x86_64.CompiledObject,
	level dwarf5.Level,
	remaps []PathRemap,
) linker.DWARFBuilderFunc {
	if level == dwarf5.LevelNone || semaProg == nil || compiled == nil {
		return nil
	}

	return func(textVAddr, textSize uint64, symVAddrs map[string]uint64) []linker.ExtraSection {
		unit := constructDWARFUnit(displayPath, semaProg, layouts, compiled, textVAddr, textSize, symVAddrs, remaps)
		secs := dwarf5.Build(unit, level)

		return dwarfSectionsToExtra(secs)
	}
}

func constructDWARFUnit(
	displayPath string,
	semaProg *sema.Program,
	layouts *layout.Engine,
	compiled *x86_64.CompiledObject,
	textVAddr, textSize uint64,
	symVAddrs map[string]uint64,
	remaps []PathRemap,
) dwarf5.Unit {
	absPath, err := filepath.Abs(displayPath)
	if err != nil {
		absPath = displayPath
	}

	remappedEntry := ApplyPathRemap(absPath, remaps)
	compDir := filepath.ToSlash(filepath.Dir(remappedEntry))
	mainFile := filepath.Base(remappedEntry)

	fileIndex := map[string]uint64{mainFile: 0}
	files := []string{mainFile}

	internFile := func(srcFile *source.File) uint64 {
		if srcFile == nil {
			return 0
		}

		mapped := ApplyPathRemap(srcFile.Path(), remaps)
		if idx, exists := fileIndex[mapped]; exists {
			return idx
		}

		idx := uint64(len(files))
		fileIndex[mapped] = idx

		files = append(files, mapped)

		return idx
	}

	typeBuilder := newDWARFTypeBuilder(layouts)
	typeBuilder.registerModuleTypes(semaProg)

	symSizeByName := make(map[string]uint64, len(compiled.TextSymbols))
	for _, sym := range compiled.TextSymbols {
		symSizeByName[sym.Name] = sym.Size
	}

	funcs := collectDWARFFuncs(semaProg, symVAddrs, symSizeByName, internFile, typeBuilder)

	return dwarf5.Unit{
		Producer: "temzunari",
		CompDir:  compDir,
		MainFile: mainFile,
		Files:    files,
		LowPC:    textVAddr,
		HighPC:   textVAddr + textSize,
		Types:    typeBuilder.types,
		Funcs:    funcs,
	}
}

type dwarfTypeBuilder struct {
	layouts   *layout.Engine
	types     []dwarf5.TypeInfo
	typeIndex map[string]int
}

func newDWARFTypeBuilder(layouts *layout.Engine) *dwarfTypeBuilder {
	baseSpecs := [...]struct {
		name string
		size uint64
		enc  dwarf5.TypeEncoding
	}{
		{"Int64", 8, dwarf5.EncSigned},
		{"Int32", 4, dwarf5.EncSigned},
		{"Int16", 2, dwarf5.EncSigned},
		{"Int8", 1, dwarf5.EncSigned},
		{"UInt64", 8, dwarf5.EncUnsigned},
		{"UInt32", 4, dwarf5.EncUnsigned},
		{"UInt16", 2, dwarf5.EncUnsigned},
		{"UInt8", 1, dwarf5.EncUnsigned},
		{"Byte", 1, dwarf5.EncUnsigned},
		{"USize", 8, dwarf5.EncUnsigned},
		{"ISize", 8, dwarf5.EncSigned},
		{"Bool", 1, dwarf5.EncBoolean},
		{"Float32", 4, dwarf5.EncFloat},
		{"Float64", 8, dwarf5.EncFloat},
	}

	builder := &dwarfTypeBuilder{
		layouts:   layouts,
		types:     make([]dwarf5.TypeInfo, 0, len(baseSpecs)+dwarfDefaultSize),
		typeIndex: make(map[string]int, len(baseSpecs)+dwarfDefaultSize),
	}

	for _, spec := range baseSpecs {
		builder.typeIndex[spec.name] = len(builder.types)
		builder.types = append(builder.types, dwarf5.TypeInfo{
			Kind:     dwarf5.TypeBase,
			Name:     spec.name,
			ByteSize: spec.size,
			Encoding: spec.enc,
			ElemType: -1,
			Fields:   nil,
		})
	}

	return builder
}

func (tb *dwarfTypeBuilder) registerModuleTypes(semaProg *sema.Program) {
	for _, mod := range semaProg.Modules {
		if mod == nil {
			continue
		}

		for _, sym := range mod.TypeDecls {
			if sym == nil || sym.Type == nil {
				continue
			}

			if isGenericDeclType(sym.Type) {
				continue
			}

			tb.internType(sym.Type)
		}
	}
}

func isGenericDeclType(typ *sema.Type) bool {
	if typ.Struct != nil && len(typ.Struct.TypeParams) > 0 {
		return true
	}

	if typ.Enum != nil && len(typ.Enum.TypeParams) > 0 {
		return true
	}

	return false
}

func (tb *dwarfTypeBuilder) internType(typ *sema.Type) int {
	if isVoidOrInvalidDWARFType(typ) {
		return dwarfVoidRetTypeIdx
	}

	if typ.ContainsTypeParam() {
		return 0
	}

	key := typ.String()
	if idx, ok := tb.typeIndex[key]; ok {
		return idx
	}

	return tb.internCompositeType(key, typ)
}

func isVoidOrInvalidDWARFType(typ *sema.Type) bool {
	return typ == nil || typ.IsInvalid() || typ.IsVoid() || typ.IsNever()
}

func (tb *dwarfTypeBuilder) internCompositeType(key string, typ *sema.Type) int {
	switch typ.Kind {
	case sema.TypePointer:
		return tb.internPointerType(key, typ)
	case sema.TypeSlice:
		return tb.internSliceType(key, typ)
	case sema.TypeArray:
		return tb.internArrayType(key, typ)
	case sema.TypeStruct:
		return tb.internStructType(key, typ)
	case sema.TypeEnum:
		return tb.internEnumType(key, typ)
	case sema.TypeDistinct:
		return tb.internDistinctType(key, typ)
	case sema.TypeInvalid, sema.TypeVoid, sema.TypeNever, sema.TypeBool, sema.TypeInt,
		sema.TypeFloat, sema.TypeFunc, sema.TypeTypeParam, sema.TypeTrait,
		sema.TypeDynTrait, sema.TypeConstVal, sema.TypeModule, sema.TypeMeta:
		return 0
	}

	return 0
}

func (tb *dwarfTypeBuilder) internDistinctType(key string, typ *sema.Type) int {
	if typ.Distinct == nil || typ.Distinct.Underlying == nil {
		return 0
	}

	idx := tb.internType(typ.Distinct.Underlying)
	tb.typeIndex[key] = idx

	return idx
}

func (tb *dwarfTypeBuilder) internPointerType(key string, typ *sema.Type) int {
	idx := len(tb.types)
	tb.typeIndex[key] = idx
	tb.types = append(tb.types, dwarf5.NewPointerType(key, -1))

	elemIdx := tb.internType(typ.PtrElem)
	tb.types[idx].ElemType = elemIdx

	return idx
}

func (tb *dwarfTypeBuilder) internSliceType(key string, typ *sema.Type) int {
	idx := len(tb.types)
	tb.typeIndex[key] = idx
	tb.types = append(tb.types, dwarf5.NewSliceType(key, -1, tb.typeIndex["USize"]))

	elemIdx := tb.internType(typ.SliceElem)
	ptrKey := "*" + key
	ptrIdx := len(tb.types)
	tb.types = append(tb.types, dwarf5.NewPointerType(ptrKey, elemIdx))
	tb.types[idx] = dwarf5.NewSliceType(key, ptrIdx, tb.typeIndex["USize"])

	return idx
}

func (tb *dwarfTypeBuilder) internArrayType(key string, typ *sema.Type) int {
	idx := len(tb.types)
	tb.typeIndex[key] = idx
	tb.types = append(tb.types, dwarf5.NewArrayType(key, 0, typ.ArrayLen, 0))

	elemIdx := max(tb.internType(typ.ArrayElem), 0)
	byteSize := uint64(0)

	if tb.layouts != nil {
		lay, err := tb.layouts.LayoutOf(typ)
		if err == nil {
			byteSize = lay.Size
		}
	}

	tb.types[idx] = dwarf5.NewArrayType(key, elemIdx, typ.ArrayLen, byteSize)

	return idx
}

func (tb *dwarfTypeBuilder) internStructType(key string, typ *sema.Type) int {
	idx := len(tb.types)
	tb.typeIndex[key] = idx
	tb.types = append(tb.types, dwarf5.TypeInfo{
		Kind:     dwarf5.TypeStruct,
		Name:     key,
		ByteSize: 0,
		Encoding: 0,
		ElemType: -1,
		Fields:   nil,
	})

	size := uint64(0)

	var fields []dwarf5.FieldInfo

	if tb.layouts != nil {
		lay, err := tb.layouts.LayoutOf(typ)
		if err == nil {
			size = lay.Size
			fields = make([]dwarf5.FieldInfo, 0, len(lay.Fields))

			for _, fieldLay := range lay.Fields {
				fieldTypeIdx := max(tb.internType(fieldLay.Type), 0)
				fields = append(fields, dwarf5.FieldInfo{
					Name:    fieldLay.Name,
					TypeIdx: fieldTypeIdx,
					Offset:  fieldLay.Offset,
				})
			}
		}
	}

	tb.types[idx].ByteSize = size
	tb.types[idx].Fields = fields

	return idx
}

func (tb *dwarfTypeBuilder) internEnumType(key string, typ *sema.Type) int {
	idx := len(tb.types)
	tb.typeIndex[key] = idx
	tb.types = append(tb.types, dwarf5.NewEnumType(key, 1, dwarf5.EncUnsigned, nil))

	size := uint64(1)

	if tb.layouts != nil {
		lay, err := tb.layouts.LayoutOf(typ)
		if err == nil && lay.Size > 0 {
			size = lay.Size
		}
	}

	var variants []dwarf5.FieldInfo

	if typ.Enum != nil {
		variants = make([]dwarf5.FieldInfo, 0, len(typ.Enum.Variants))
		for vIdx, variant := range typ.Enum.Variants {
			variants = append(variants, dwarf5.FieldInfo{
				Name:    variant.Name,
				TypeIdx: 0,
				Offset:  uint64(max(vIdx, 0)),
			})
		}
	}

	tb.types[idx] = dwarf5.NewEnumType(key, size, dwarf5.EncUnsigned, variants)

	return idx
}

func collectDWARFFuncs(
	semaProg *sema.Program,
	symVAddrs map[string]uint64,
	symSizeByName map[string]uint64,
	internFile func(*source.File) uint64,
	typeBuilder *dwarfTypeBuilder,
) []dwarf5.FuncInfo {
	sortedSyms := make([]string, 0, len(symVAddrs))
	for symName := range symVAddrs {
		sortedSyms = append(sortedSyms, symName)
	}

	slices.Sort(sortedSyms)

	var (
		funcs    []dwarf5.FuncInfo
		seen     = make(map[string]bool, len(sortedSyms))
		symIndex = buildMonomorphizedSymIndex(sortedSyms)
	)

	for _, mod := range semaProg.Modules {
		if mod == nil || mod.File == nil {
			continue
		}

		fileIdx := internFile(mod.File)

		for _, fnInfo := range mod.Funcs {
			ownerPrefix := ""
			if fnInfo != nil && fnInfo.OwnerImpl != nil {
				ownerPrefix = implOwnerMangleHint(fnInfo.OwnerImpl)
			}

			funcs = appendMatchedDWARFFuncs(
				funcs, seen, mod, fnInfo, ownerPrefix, fileIdx, symIndex, symVAddrs, symSizeByName, typeBuilder,
			)
		}
	}

	return funcs
}

func buildMonomorphizedSymIndex(sortedSyms []string) map[string][]string {
	index := make(map[string][]string, len(sortedSyms))

	for _, symName := range sortedSyms {
		if !strings.HasPrefix(symName, "tmznr__") {
			continue
		}

		rest := strings.TrimPrefix(symName, "tmznr__")

		modPart, _, found := strings.Cut(rest, "__")
		if !found {
			continue
		}

		prefix := "tmznr__" + modPart + "__"
		index[prefix] = append(index[prefix], symName)
	}

	return index
}

func implOwnerMangleHint(implInfo *sema.ImplInfo) string {
	if implInfo.Target == nil {
		return ""
	}

	if implInfo.Target.Struct != nil {
		return implInfo.Target.Struct.Name
	}

	if implInfo.Target.Enum != nil {
		return implInfo.Target.Enum.Name
	}

	return ""
}

func appendMatchedDWARFFuncs(
	funcs []dwarf5.FuncInfo,
	seen map[string]bool,
	mod *sema.Module,
	fnInfo *sema.FuncInfo,
	ownerHint string,
	fileIdx uint64,
	symIndex map[string][]string,
	symVAddrs map[string]uint64,
	symSizeByName map[string]uint64,
	typeBuilder *dwarfTypeBuilder,
) []dwarf5.FuncInfo {
	if fnInfo == nil || fnInfo.Symbol == nil {
		return funcs
	}

	matched := findLinkedFuncSymbols(mod.Path, fnInfo, ownerHint, symIndex, symVAddrs)
	for _, linkName := range matched {
		if seen[linkName] {
			continue
		}

		seen[linkName] = true

		funcs = append(funcs, buildDWARFFuncForSymbol(
			mod, fnInfo, linkName, fileIdx, symVAddrs, symSizeByName, typeBuilder,
		))
	}

	return funcs
}

func findLinkedFuncSymbols(
	modPath string,
	fnInfo *sema.FuncInfo,
	ownerHint string,
	symIndex map[string][]string,
	symVAddrs map[string]uint64,
) []string {
	mangledMod := strings.ReplaceAll(modPath, ".", "_")
	mangledModDouble := strings.ReplaceAll(modPath, ".", "__")
	fnName := fnInfo.Symbol.Name

	exact := matchExactLinkedSymbols(
		mangledMod, mangledModDouble, fnName, fnInfo.ExternSymbol, ownerHint, symVAddrs,
	)
	if len(exact) > 0 {
		return exact
	}

	return matchMonomorphizedSymbols(mangledMod, mangledModDouble, fnName, ownerHint, symIndex)
}

func matchExactLinkedSymbols(
	mangledMod, mangledModDouble, fnName, externSym, ownerHint string,
	symVAddrs map[string]uint64,
) []string {
	exactCandidates := []string{
		"tmznr__" + mangledMod + "__" + fnName,
		"tmznr__" + mangledModDouble + "__" + fnName,
		externSym,
		fnName,
	}

	if ownerHint != "" {
		exactCandidates = append(exactCandidates,
			"tmznr__"+mangledMod+"__"+ownerHint+"__"+fnName,
			"tmznr__"+mangledModDouble+"__"+ownerHint+"__"+fnName,
		)
	}

	var out []string

	for _, cand := range exactCandidates {
		if cand == "" {
			continue
		}

		if _, exists := symVAddrs[cand]; exists {
			out = append(out, cand)
		}
	}

	return out
}

func matchMonomorphizedSymbols(
	mangledMod, mangledModDouble, fnName, ownerHint string,
	symIndex map[string][]string,
) []string {
	modPrefixSingle := "tmznr__" + mangledMod + "__"
	modPrefixDouble := "tmznr__" + mangledModDouble + "__"
	suffixExact := "__" + fnName
	infixMarker := "__" + fnName + "__"

	firstModSeg, _, _ := strings.Cut(mangledModDouble, "__")
	bucketKeyDouble := "tmznr__" + firstModSeg + "__"

	candidates := symIndex[modPrefixSingle]
	if bucketKeyDouble != modPrefixSingle {
		candidates = append(slices.Clone(candidates), symIndex[bucketKeyDouble]...)
	}

	var out []string

	for _, symName := range candidates {
		if !strings.HasPrefix(symName, modPrefixSingle) && !strings.HasPrefix(symName, modPrefixDouble) {
			continue
		}

		if ownerHint != "" && !strings.Contains(symName, ownerHint) {
			continue
		}

		if strings.HasSuffix(symName, suffixExact) || strings.Contains(symName, infixMarker) {
			out = append(out, symName)
		}
	}

	return out
}

func buildDWARFFuncForSymbol(
	mod *sema.Module,
	fnInfo *sema.FuncInfo,
	linkName string,
	fileIdx uint64,
	symVAddrs map[string]uint64,
	symSizeByName map[string]uint64,
	typeBuilder *dwarfTypeBuilder,
) dwarf5.FuncInfo {
	lowPC := symVAddrs[linkName]
	size := max(symSizeByName[linkName], 1)
	highPC := lowPC + size
	line := declLineNumber(mod.File, fnInfo.Symbol.Span)

	retTypeIdx := dwarfVoidRetTypeIdx

	if fnInfo.Symbol != nil && fnInfo.Symbol.Type != nil && fnInfo.Symbol.Type.Func != nil {
		retType := fnInfo.Symbol.Type.Func.Return
		if retType != nil && !retType.IsVoid() && !retType.IsNever() {
			retTypeIdx = typeBuilder.internType(retType)
		}
	}

	vars := buildDWARFFuncVars(mod, fnInfo, fileIdx, lowPC, highPC, typeBuilder)
	lines := buildDWARFFuncLines(mod.File, fnInfo, fileIdx, line, lowPC, size)

	return dwarf5.FuncInfo{
		Name:        fnInfo.Symbol.Name,
		LinkageName: linkName,
		FileIdx:     fileIdx,
		Line:        line,
		LowPC:       lowPC,
		HighPC:      highPC,
		RetTypeIdx:  retTypeIdx,
		Vars:        vars,
		Lines:       lines,
	}
}

func buildDWARFFuncVars(
	mod *sema.Module,
	fnInfo *sema.FuncInfo,
	fileIdx uint64,
	lowPC, highPC uint64,
	typeBuilder *dwarfTypeBuilder,
) []dwarf5.VarInfo {
	intArgRegs := [...]uint8{dwarfRegRDI, dwarfRegRSI, dwarfRegRDX, dwarfRegRCX, dwarfRegR8, dwarfRegR9}
	vars := make([]dwarf5.VarInfo, 0, len(fnInfo.Params))

	intIdx := 0
	xmmIdx := 0
	stackIdx := 0

	for _, param := range fnInfo.Params {
		if param == nil {
			continue
		}

		inReg, dwarfReg, frameOff := classifyDWARFParamLocation(
			param.Type, intArgRegs[:], &intIdx, &xmmIdx, &stackIdx,
		)
		typeIdx := max(typeBuilder.internType(param.Type), 0)

		vars = append(vars, dwarf5.VarInfo{
			Name:        param.Name,
			FileIdx:     fileIdx,
			Line:        declLineNumber(mod.File, param.Span),
			TypeIdx:     typeIdx,
			IsParam:     true,
			InReg:       inReg,
			DwarfReg:    dwarfReg,
			FrameOffset: frameOff,
			Ranges: []dwarf5.LocRange{
				{
					StartPC:     lowPC,
					EndPC:       highPC,
					InReg:       inReg,
					DwarfReg:    dwarfReg,
					FrameOffset: frameOff,
				},
			},
		})
	}

	return appendDWARFLocalVars(vars, mod, fnInfo, fileIdx, lowPC, highPC, typeBuilder)
}

func classifyDWARFParamLocation(
	paramType *sema.Type,
	intArgRegs []uint8,
	intIdx, xmmIdx, stackIdx *int,
) (bool, uint8, int64) {
	if paramType != nil && paramType.IsFloat() {
		xmmRegs := [...]uint8{
			dwarfRegXMM0, dwarfRegXMM0 + 1, dwarfRegXMM0 + 2, dwarfRegXMM0 + 3,
			dwarfRegXMM0 + 4, dwarfRegXMM0 + 5, dwarfRegXMM0 + 6, dwarfRegXMM0 + 7,
		}
		if *xmmIdx < len(xmmRegs) {
			reg := xmmRegs[*xmmIdx]
			*xmmIdx++

			return true, reg, 0
		}

		off := dwarfStackArgBaseOff + int64(*stackIdx)*dwarfSlotStep
		*stackIdx++

		return false, 0, off
	}

	if *intIdx < len(intArgRegs) {
		reg := intArgRegs[*intIdx]
		*intIdx++

		return true, reg, 0
	}

	off := dwarfStackArgBaseOff + int64(*stackIdx)*dwarfSlotStep
	*stackIdx++

	return false, 0, off
}

func appendDWARFLocalVars(
	vars []dwarf5.VarInfo,
	mod *sema.Module,
	fnInfo *sema.FuncInfo,
	fileIdx uint64,
	lowPC, highPC uint64,
	typeBuilder *dwarfTypeBuilder,
) []dwarf5.VarInfo {
	if fnInfo.Decl == nil || fnInfo.Decl.Body == nil {
		return vars
	}

	localIdx := 0

	ast.Walk(fnInfo.Decl.Body, func(node ast.Node) bool {
		switch decl := node.(type) {
		case *ast.VarDecl:
			if decl.Name.IsValid() && decl.Name.Name != "_" {
				localIdx++
				vars = append(vars, makeDWARFLocalVar(
					mod, decl, decl.Name.Name, decl.Span(), fileIdx, lowPC, highPC, localIdx, typeBuilder,
				))
			}
		case *ast.ConstDecl:
			if decl.Name.IsValid() && decl.Name.Name != "_" {
				localIdx++
				vars = append(vars, makeDWARFLocalVar(
					mod, decl, decl.Name.Name, decl.Span(), fileIdx, lowPC, highPC, localIdx, typeBuilder,
				))
			}
		default:
		}

		return true
	})

	return vars
}

func makeDWARFLocalVar(
	mod *sema.Module,
	declNode ast.Node,
	name string,
	span source.Span,
	fileIdx uint64,
	lowPC, highPC uint64,
	localIdx int,
	typeBuilder *dwarfTypeBuilder,
) dwarf5.VarInfo {
	typeIdx := 0

	if mod != nil && mod.Info != nil {
		if sym, ok := mod.Info.Defs[declNode]; ok && sym != nil && sym.Type != nil {
			typeIdx = max(typeBuilder.internType(sym.Type), 0)
		}
	}

	frameOff := -int64(localIdx) * dwarfSlotStep

	return dwarf5.VarInfo{
		Name:        name,
		FileIdx:     fileIdx,
		Line:        declLineNumber(mod.File, span),
		TypeIdx:     typeIdx,
		IsParam:     false,
		InReg:       false,
		DwarfReg:    0,
		FrameOffset: frameOff,
		Ranges: []dwarf5.LocRange{
			{
				StartPC:     lowPC,
				EndPC:       highPC,
				InReg:       false,
				DwarfReg:    0,
				FrameOffset: frameOff,
			},
		},
	}
}

func buildDWARFFuncLines(
	srcFile *source.File,
	fnInfo *sema.FuncInfo,
	fileIdx uint64,
	declLine uint64,
	lowPC, size uint64,
) []dwarf5.LineRow {
	rows := []dwarf5.LineRow{
		{Address: lowPC, FileIdx: fileIdx, Line: declLine, Column: 1, IsStmt: true},
	}

	if fnInfo.Decl == nil || fnInfo.Decl.Body == nil || size <= 1 {
		return rows
	}

	stmtLines := collectFuncStmtLines(srcFile, fnInfo.Decl.Body, declLine)
	if len(stmtLines) == 0 {
		return rows
	}

	count := len(stmtLines)
	for idx := range count {
		if uint64(idx+1) >= size {
			break
		}

		addrOff := uint64(idx+1) * (size - 1) / uint64(count+1)
		if addrOff == 0 {
			addrOff = uint64(idx + 1)
		}

		addr := lowPC + min(addrOff, size-1)
		if addr <= rows[len(rows)-1].Address {
			continue
		}

		rows = append(rows, dwarf5.LineRow{
			Address: addr,
			FileIdx: fileIdx,
			Line:    stmtLines[idx].line,
			Column:  stmtLines[idx].col,
			IsStmt:  true,
		})
	}

	return rows
}

type stmtLineCol struct {
	line uint64
	col  uint64
}

func collectFuncStmtLines(srcFile *source.File, body *ast.BlockStmt, declLine uint64) []stmtLineCol {
	if srcFile == nil || body == nil {
		return nil
	}

	var out []stmtLineCol

	lastLine := declLine

	ast.Walk(body, func(node ast.Node) bool {
		if len(out) >= dwarfMaxLineRowsPerFn {
			return false
		}

		stmt, isStmt := node.(ast.Stmt)
		if !isStmt {
			return true
		}

		if _, isBlock := stmt.(*ast.BlockStmt); isBlock {
			return true
		}

		span := stmt.Span()
		if !span.IsValid() {
			return true
		}

		spanRange, err := srcFile.SpanRange(span)
		if err != nil || spanRange.Start.Line <= 0 {
			return true
		}

		lineNum := uint64(spanRange.Start.Line)
		if lineNum == lastLine {
			return true
		}

		colNum := uint64(max(spanRange.Start.Column, 1))
		out = append(out, stmtLineCol{line: lineNum, col: colNum})
		lastLine = lineNum

		return true
	})

	return out
}

func declLineNumber(srcFile *source.File, span source.Span) uint64 {
	if srcFile == nil || !span.IsValid() {
		return 1
	}

	spanRange, err := srcFile.SpanRange(span)
	if err != nil || spanRange.Start.Line <= 0 {
		return 1
	}

	return uint64(spanRange.Start.Line)
}

func dwarfSectionsToExtra(secs dwarf5.Sections) []linker.ExtraSection {
	entries := [...]struct {
		name string
		data []byte
	}{
		{name: ".debug_info", data: secs.DebugInfo},
		{name: ".debug_abbrev", data: secs.DebugAbbrev},
		{name: ".debug_str", data: secs.DebugStr},
		{name: ".debug_line", data: secs.DebugLine},
		{name: ".debug_line_str", data: secs.DebugLineStr},
		{name: ".debug_loclists", data: secs.DebugLoclists},
		{name: ".debug_names", data: secs.DebugNames},
	}

	out := make([]linker.ExtraSection, 0, len(entries))

	for _, entry := range entries {
		if len(entry.data) == 0 {
			continue
		}

		out = append(out, linker.ExtraSection{
			Name:  entry.name,
			Data:  entry.data,
			Align: 1,
		})
	}

	return out
}
