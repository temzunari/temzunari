package lsp

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

type symbolIdentity struct {
	filePath string
	start    int
	end      int
	kind     sema.SymbolKind
	name     string
	builtin  sema.BuiltinID
	valid    bool
}

func makeSymbolIdentity(fileSet *source.FileSet, sym *sema.Symbol) symbolIdentity {
	if sym == nil {
		return emptySymbolIdentity()
	}

	if fileSet != nil && sym.Span.IsValid() {
		if file, ok := fileSet.File(sym.Span.File); ok {
			return symbolIdentity{
				filePath: filepath.Clean(file.Path()),
				start:    sym.Span.Start,
				end:      sym.Span.End,
				kind:     sym.Kind,
				name:     sym.Name,
				builtin:  sym.Builtin,
				valid:    true,
			}
		}
	}

	if sym.Builtin != sema.BuiltinNone {
		return symbolIdentity{
			filePath: "",
			start:    0,
			end:      0,
			kind:     sym.Kind,
			name:     sym.Name,
			builtin:  sym.Builtin,
			valid:    true,
		}
	}

	return emptySymbolIdentity()
}

func emptySymbolIdentity() symbolIdentity {
	return symbolIdentity{
		filePath: "",
		start:    0,
		end:      0,
		kind:     0,
		name:     "",
		builtin:  sema.BuiltinNone,
		valid:    false,
	}
}

func sameCanonicalSymbol(
	targetID symbolIdentity,
	originSnap *DocSnapshot,
	targetSym *sema.Symbol,
	doc *DocSnapshot,
	cand *sema.Symbol,
) bool {
	if cand == nil {
		return false
	}

	if doc == originSnap && targetSym != nil &&
		targetSym.ID != sema.NoSymbolID && cand.ID != sema.NoSymbolID {
		return cand.ID == targetSym.ID
	}

	if !targetID.valid {
		return false
	}

	candID := makeSymbolIdentity(doc.FileSet, cand)

	return candID.valid && candID == targetID
}

func identSpanForExpr(expr ast.Expr) source.Span {
	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		if typed.Member.Span.IsValid() {
			return typed.Member.Span
		}

		return typed.Span()
	case *ast.LeadingDotExpr:
		if typed.Member.Span.IsValid() {
			return typed.Member.Span
		}

		return typed.Span()
	default:
		return expr.Span()
	}
}

func resolveSymbolAtPosition(snap *DocSnapshot, pos Position) (*sema.Symbol, source.Span) {
	entry := entryModuleWithInfo(snap)
	if entry == nil || snap.SrcFile == nil {
		return nil, zeroSpan()
	}

	offset := positionToByteOffset(snap.SrcFile, pos)
	fileID := snap.SrcFile.ID()

	if sym, span := resolveSemanticSymbolAtOffset(entry.Info, fileID, offset); sym != nil {
		return sym, span
	}

	word, wordSpan := wordAtOffset(snap.SrcFile, offset)
	if word != "" && entry.Scope != nil {
		if sym, ok := entry.Scope.LookupReadOnly(word); ok {
			return sym, wordSpan
		}
	}

	return nil, zeroSpan()
}

func resolveSemanticSymbolAtOffset(
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span) {
	if sym, span := findSmallestUseAtOffset(info.Uses, fileID, offset); sym != nil {
		return sym, span
	}

	if sym, span := findDefAtOffset(info.Defs, fileID, offset); sym != nil {
		return sym, span
	}

	if sym, span := findPatternBindingAtOffset(info.PatternBindings, fileID, offset); sym != nil {
		return sym, span
	}

	if sym, span := findTypeExprSymbolAtOffset(info.TypeExprTypes, fileID, offset); sym != nil {
		return sym, span
	}

	return findCallArgLabelSymbolAtOffset(info, fileID, offset)
}

func findSmallestUseAtOffset(
	uses map[ast.Expr]*sema.Symbol,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span) {
	var (
		bestSym  *sema.Symbol
		bestSpan source.Span
		bestLen  = int(^uint(0) >> 1)
	)

	for expr, sym := range uses {
		if expr == nil || sym == nil {
			continue
		}

		span := identSpanForExpr(expr)
		if span.File == fileID && offset >= span.Start && offset <= span.End {
			width := span.End - span.Start
			if width < bestLen {
				bestLen = width
				bestSym = sym
				bestSpan = span
			}
		}
	}

	return bestSym, bestSpan
}

func findDefAtOffset(
	defs map[ast.Node]*sema.Symbol,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span) {
	var (
		bestSym  *sema.Symbol
		bestSpan source.Span
		bestLen  = int(^uint(0) >> 1)
	)

	for _, sym := range defs {
		if sym == nil || !sym.Span.IsValid() || sym.Span.File != fileID {
			continue
		}

		if offset >= sym.Span.Start && offset <= sym.Span.End {
			width := sym.Span.End - sym.Span.Start
			if width < bestLen {
				bestLen = width
				bestSym = sym
				bestSpan = sym.Span
			}
		}
	}

	return bestSym, bestSpan
}

func findPatternBindingAtOffset(
	bindings map[*ast.Pattern]*sema.Symbol,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span) {
	for _, sym := range bindings {
		if sym == nil || !sym.Span.IsValid() || sym.Span.File != fileID {
			continue
		}

		if offset >= sym.Span.Start && offset <= sym.Span.End {
			return sym, sym.Span
		}
	}

	return nil, zeroSpan()
}

func findTypeExprSymbolAtOffset(
	typeExprs map[ast.TypeExpr]*sema.Type,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span) {
	var (
		bestSym  *sema.Symbol
		bestSpan source.Span
		bestLen  = int(^uint(0) >> 1)
	)

	for typeExpr, typ := range typeExprs {
		origin, segSpan, ok := matchNamedTypeAtOffset(typeExpr, typ, fileID, offset)
		if !ok {
			continue
		}

		width := segSpan.End - segSpan.Start
		if width < bestLen {
			bestLen = width
			bestSym = origin
			bestSpan = segSpan
		}
	}

	return bestSym, bestSpan
}

func matchNamedTypeAtOffset(
	typeExpr ast.TypeExpr,
	typ *sema.Type,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span, bool) {
	named, ok := typeExpr.(*ast.NamedType)
	if !ok || typ == nil || len(named.Path.Segments) == 0 {
		return nil, zeroSpan(), false
	}

	seg := named.Path.Segments[len(named.Path.Segments)-1]
	if !spanContainsOffset(seg.Span, fileID, offset) {
		return nil, zeroSpan(), false
	}

	origin := resolveTypeOrigin(typ)
	if origin == nil {
		return nil, zeroSpan(), false
	}

	return origin, seg.Span, true
}

func findCallArgLabelSymbolAtOffset(
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span) {
	for callExpr, callInfo := range info.Calls {
		if sym, span := matchCallArgsLabelAtOffset(callExpr, callInfo, fileID, offset); sym != nil {
			return sym, span
		}
	}

	return nil, zeroSpan()
}

func matchCallArgsLabelAtOffset(
	callExpr *ast.CallExpr,
	callInfo *sema.CallInfo,
	fileID source.FileID,
	offset int,
) (*sema.Symbol, source.Span) {
	if callExpr == nil || callInfo == nil {
		return nil, zeroSpan()
	}

	for _, arg := range callExpr.Args {
		if arg.Label == nil || !spanContainsOffset(arg.Label.Span, fileID, offset) {
			continue
		}

		if sym := symbolForCallArgLabel(callInfo, arg.Label.Name); sym != nil {
			return sym, arg.Label.Span
		}
	}

	return nil, zeroSpan()
}

func symbolForCallArgLabel(callInfo *sema.CallInfo, label string) *sema.Symbol {
	if callInfo == nil {
		return nil
	}

	if callInfo.Kind == sema.CallStructCtor && callInfo.TargetType != nil && callInfo.TargetType.Struct != nil {
		if field, ok := callInfo.TargetType.Struct.Field(label); ok {
			return field.Symbol
		}
	}

	return nil
}

func computePrepareRename(snap *DocSnapshot, pos Position) *Range {
	if snap == nil || snap.FileSet == nil {
		return nil
	}

	sym, span := resolveSymbolAtPosition(snap, pos)
	if sym == nil || !span.IsValid() {
		return nil
	}

	if _, rng, ok := spanToLSPRange(snap.FileSet, span); ok {
		return &rng
	}

	return nil
}

func computeReferences(database *Database, snap *DocSnapshot, pos Position, includeDecl bool) []Location {
	if database == nil || snap == nil {
		return nil
	}

	targetSym, _ := resolveSymbolAtPosition(snap, pos)
	if targetSym == nil {
		return nil
	}

	targetID := makeSymbolIdentity(snap.FileSet, targetSym)
	seen := make(map[Location]bool)

	var locs []Location

	addLoc := func(loc Location) {
		if seen[loc] {
			return
		}

		seen[loc] = true

		locs = append(locs, loc)
	}

	if includeDecl && targetSym.Span.IsValid() {
		if uri, rng, ok := spanToLSPRange(snap.FileSet, targetSym.Span); ok {
			addLoc(Location{URI: uri, Range: rng})
		}
	}

	for _, doc := range database.AllSnapshots() {
		collectDocReferences(doc, snap, targetSym, targetID, includeDecl, addLoc)
	}

	sortLocations(locs)

	return locs
}

func collectDocReferences(
	doc *DocSnapshot,
	originSnap *DocSnapshot,
	targetSym *sema.Symbol,
	targetID symbolIdentity,
	includeDecl bool,
	addLoc func(Location),
) {
	entry := entryModuleWithInfo(doc)
	if entry == nil || doc.SrcFile == nil {
		return
	}

	docFileID := doc.SrcFile.ID()

	collectUseReferences(doc, originSnap, targetSym, targetID, entry.Info, docFileID, addLoc)

	if includeDecl {
		collectDefReferences(doc, originSnap, targetSym, targetID, entry.Info, docFileID, addLoc)
	}

	collectTypeAndCallReferences(doc, originSnap, targetSym, targetID, entry.Info, docFileID, addLoc)
}

func collectUseReferences(
	doc *DocSnapshot,
	originSnap *DocSnapshot,
	targetSym *sema.Symbol,
	targetID symbolIdentity,
	info *sema.TypeInfo,
	docFileID source.FileID,
	addLoc func(Location),
) {
	for expr, usedSym := range info.Uses {
		if !sameCanonicalSymbol(targetID, originSnap, targetSym, doc, usedSym) {
			continue
		}

		span := identSpanForExpr(expr)
		if span.File != docFileID {
			continue
		}

		if uri, rng, ok := spanToLSPRange(doc.FileSet, span); ok {
			addLoc(Location{URI: uri, Range: rng})
		}
	}
}

func collectDefReferences(
	doc *DocSnapshot,
	originSnap *DocSnapshot,
	targetSym *sema.Symbol,
	targetID symbolIdentity,
	info *sema.TypeInfo,
	docFileID source.FileID,
	addLoc func(Location),
) {
	for _, defSym := range info.Defs {
		if !sameCanonicalSymbol(targetID, originSnap, targetSym, doc, defSym) {
			continue
		}

		if defSym.Span.File != docFileID {
			continue
		}

		if uri, rng, ok := spanToLSPRange(doc.FileSet, defSym.Span); ok {
			addLoc(Location{URI: uri, Range: rng})
		}
	}

	for _, patSym := range info.PatternBindings {
		if !sameCanonicalSymbol(targetID, originSnap, targetSym, doc, patSym) {
			continue
		}

		if patSym.Span.File != docFileID {
			continue
		}

		if uri, rng, ok := spanToLSPRange(doc.FileSet, patSym.Span); ok {
			addLoc(Location{URI: uri, Range: rng})
		}
	}
}

func collectTypeAndCallReferences(
	doc *DocSnapshot,
	originSnap *DocSnapshot,
	targetSym *sema.Symbol,
	targetID symbolIdentity,
	info *sema.TypeInfo,
	docFileID source.FileID,
	addLoc func(Location),
) {
	for typeExpr, typ := range info.TypeExprTypes {
		named, ok := typeExpr.(*ast.NamedType)
		if !ok || typ == nil || len(named.Path.Segments) == 0 {
			continue
		}

		origin := resolveTypeOrigin(typ)
		if !sameCanonicalSymbol(targetID, originSnap, targetSym, doc, origin) {
			continue
		}

		seg := named.Path.Segments[len(named.Path.Segments)-1]
		if seg.Span.File != docFileID {
			continue
		}

		if uri, rng, ok := spanToLSPRange(doc.FileSet, seg.Span); ok {
			addLoc(Location{URI: uri, Range: rng})
		}
	}

	collectCallArgLabelReferences(doc, originSnap, targetSym, targetID, info, docFileID, addLoc)
}

func collectCallArgLabelReferences(
	doc *DocSnapshot,
	originSnap *DocSnapshot,
	targetSym *sema.Symbol,
	targetID symbolIdentity,
	info *sema.TypeInfo,
	docFileID source.FileID,
	addLoc func(Location),
) {
	for callExpr, callInfo := range info.Calls {
		if callExpr == nil || callInfo == nil {
			continue
		}

		for _, arg := range callExpr.Args {
			if arg.Label == nil || !arg.Label.Span.IsValid() || arg.Label.Span.File != docFileID {
				continue
			}

			labelSym := symbolForCallArgLabel(callInfo, arg.Label.Name)
			if !sameCanonicalSymbol(targetID, originSnap, targetSym, doc, labelSym) {
				continue
			}

			if uri, rng, ok := spanToLSPRange(doc.FileSet, arg.Label.Span); ok {
				addLoc(Location{URI: uri, Range: rng})
			}
		}
	}
}

func sortLocations(locs []Location) {
	slices.SortFunc(locs, func(left, right Location) int {
		if cmp := strings.Compare(left.URI, right.URI); cmp != 0 {
			return cmp
		}

		if left.Range.Start.Line != right.Range.Start.Line {
			return left.Range.Start.Line - right.Range.Start.Line
		}

		if left.Range.Start.Character != right.Range.Start.Character {
			return left.Range.Start.Character - right.Range.Start.Character
		}

		if left.Range.End.Line != right.Range.End.Line {
			return left.Range.End.Line - right.Range.End.Line
		}

		return left.Range.End.Character - right.Range.End.Character
	})
}

func computeRename(db *Database, snap *DocSnapshot, pos Position, newName string) *WorkspaceEdit {
	if db == nil || snap == nil || !isValidIdentifier(newName) {
		return nil
	}

	locs := computeReferences(db, snap, pos, true)
	if len(locs) == 0 {
		return nil
	}

	changes := make(map[string][]TextEdit)
	for _, loc := range locs {
		changes[loc.URI] = append(changes[loc.URI], TextEdit{
			Range:   loc.Range,
			NewText: newName,
		})
	}

	return &WorkspaceEdit{Changes: changes}
}

func isValidIdentifier(name string) bool {
	if name == "" {
		return false
	}

	for idx := range len(name) {
		char := name[idx]
		if idx == 0 {
			if !isIdentStartByte(char) {
				return false
			}

			continue
		}

		if !isIdentByte(char) {
			return false
		}
	}

	return true
}

func isIdentStartByte(char byte) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || char == '_'
}
