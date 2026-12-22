package lsp

import (
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/docgen"
	"github.com/temzunari/temzunari/internal/formatter"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	lspCompletionKeyword  = 14
	lspCompletionFunction = 3
	lspCompletionStruct   = 22
	lspCompletionVariable = 6
	lspCompletionField    = 5
	lspCompletionModule   = 9
	lspSymbolFunction     = 12
	lspSymbolStruct       = 23
	lspSymbolInterface    = 11
	lspSymbolVariable     = 13
	lspSymbolConstant     = 14
	lspInlayKindType      = 1
	completionInitCap     = 32
	semTokFieldsPerToken  = 5
	lspSeverityError      = 1
	lspSeverityWarning    = 2
	lspSeverityInfo       = 3
)

func zeroRange() Range {
	return Range{
		Start: Position{Line: 0, Character: 0},
		End:   Position{Line: 0, Character: 0},
	}
}

func zeroSpan() source.Span {
	return source.Span{File: 0, Start: 0, End: 0}
}

func toLSPDiagnostics(snap *DocSnapshot) []Diagnostic {
	out := make([]Diagnostic, 0, len(snap.Diagnostics))

	for _, item := range snap.Diagnostics {
		primarySpan, hasPrimary := item.PrimarySpan()
		if hasPrimary && snap.SrcFile != nil && primarySpan.File != snap.SrcFile.ID() {
			continue
		}

		rng := zeroRange()

		if hasPrimary {
			_, mapped, valid := spanToLSPRange(snap.FileSet, primarySpan)
			if valid {
				rng = mapped
			}
		}

		sev := lspDiagSeverity(item.Severity)

		var related []DiagnosticRelatedInfo

		for _, label := range item.Labels {
			if label.Style != diag.LabelSecondary {
				continue
			}

			uri, labelRng, valid := spanToLSPRange(snap.FileSet, label.Span)
			if valid {
				related = append(related, DiagnosticRelatedInfo{
					Location: Location{URI: uri, Range: labelRng},
					Message:  label.Message,
				})
			}
		}

		out = append(out, Diagnostic{
			Range:              rng,
			Severity:           sev,
			Code:               item.Code,
			Source:             "temzunari",
			Message:            item.Message,
			RelatedInformation: related,
		})
	}

	return out
}

func lspDiagSeverity(sev diag.Severity) int {
	switch sev {
	case diag.SeverityWarning:
		return lspSeverityWarning
	case diag.SeverityNote:
		return lspSeverityInfo
	case diag.SeverityError:
		return lspSeverityError
	}

	return lspSeverityError
}

func entryModuleWithInfo(snap *DocSnapshot) *sema.Module {
	if snap == nil || snap.Program == nil {
		return nil
	}

	entry := snap.Program.EntryModule()
	if entry == nil || entry.Info == nil {
		return nil
	}

	return entry
}

func wordAtOffset(file *source.File, offset int) (string, source.Span) {
	text := file.Content()
	if offset > len(text) {
		offset = len(text)
	}

	start := offset
	for start > 0 && isIdentByte(text[start-1]) {
		start--
	}

	end := offset
	for end < len(text) && isIdentByte(text[end]) {
		end++
	}

	if start == end {
		return "", zeroSpan()
	}

	return text[start:end], source.Span{File: file.ID(), Start: start, End: end}
}

func isIdentByte(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

func computeHover(snap *DocSnapshot, pos Position) *Hover {
	if snap == nil {
		return nil
	}

	sym, span := resolveSymbolAtPosition(snap, pos)
	if sym == nil {
		return nil
	}

	markdown := docgen.RenderSymbolHover(sym)
	if markdown == "" {
		return nil
	}

	var rngPtr *Range
	if _, rng, ok := spanToLSPRange(snap.FileSet, span); ok {
		rngPtr = &rng
	}

	return &Hover{
		Contents: MarkupContent{Kind: "markdown", Value: markdown},
		Range:    rngPtr,
	}
}

func computeDefinition(snap *DocSnapshot, pos Position) *Location {
	if snap == nil {
		return nil
	}

	sym, _ := resolveSymbolAtPosition(snap, pos)
	if sym == nil || !sym.Span.IsValid() {
		return nil
	}

	uri, rng, ok := spanToLSPRange(snap.FileSet, sym.Span)
	if !ok {
		return nil
	}

	return &Location{URI: uri, Range: rng}
}

func computeTypeDefinition(snap *DocSnapshot, pos Position) *Location {
	if snap == nil {
		return nil
	}

	sym, _ := resolveSymbolAtPosition(snap, pos)
	if sym == nil || sym.Type == nil {
		return nil
	}

	origin := resolveTypeOrigin(sym.Type)
	if origin == nil || !origin.Span.IsValid() {
		return nil
	}

	uri, rng, ok := spanToLSPRange(snap.FileSet, origin.Span)
	if !ok {
		return nil
	}

	return &Location{URI: uri, Range: rng}
}

func resolveTypeOrigin(typ *sema.Type) *sema.Symbol {
	if typ == nil {
		return nil
	}

	if typ.Kind == sema.TypeMeta && typ.MetaTarget != nil {
		return resolveTypeOrigin(typ.MetaTarget)
	}

	if typ.PtrElem != nil {
		return resolveTypeOrigin(typ.PtrElem)
	}

	return resolveNominalOrigin(typ)
}

func resolveNominalOrigin(typ *sema.Type) *sema.Symbol {
	switch {
	case typ.Struct != nil:
		return typ.Struct.Origin
	case typ.Enum != nil:
		return typ.Enum.Origin
	case typ.Distinct != nil:
		return typ.Distinct.Origin
	case typ.Trait != nil:
		return typ.Trait.Symbol
	case typ.DynTrait != nil && typ.DynTrait.Trait != nil:
		return typ.DynTrait.Trait.Symbol
	default:
		return nil
	}
}

func appendScopeCompletions(snap *DocSnapshot, addItem func(label string, kind int, detail, doc string)) {
	if snap.Program == nil {
		return
	}

	entry := snap.Program.EntryModule()
	if entry == nil || entry.Scope == nil {
		return
	}

	for _, sym := range entry.Scope.Symbols() {
		addItem(sym.Name, completionKindForSymbol(sym.Kind), docgen.FormatSymbolSignature(sym), sym.DocComment)
	}
}

func appendKeywordCompletions(addItem func(label string, kind int, detail, doc string)) {
	keywords := [...]string{
		"function", "type", "struct", "enum", "trait", "implement",
		"public", "package", "const", "var", "if", "else", "for", "while",
		"let", "switch", "case", "default", "return", "break", "continue",
		"defer", "errdefer", "import", "macro", "quote", "static", "where", "dyn",
	}

	for _, kw := range keywords {
		addItem(kw, lspCompletionKeyword, "keyword", "")
	}
}

func completionKindForSymbol(kind sema.SymbolKind) int {
	switch kind {
	case sema.SymFunc, sema.SymBuiltinFunc:
		return lspCompletionFunction
	case sema.SymType, sema.SymTrait, sema.SymTypeParam:
		return lspCompletionStruct
	case sema.SymField:
		return lspCompletionField
	case sema.SymModule:
		return lspCompletionModule
	case sema.SymVariant:
		return lspCompletionEnumMember
	case sema.SymVar, sema.SymConst, sema.SymParam:
		return lspCompletionVariable
	default:
		return lspCompletionVariable
	}
}

func computeFormattingEdits(snap *DocSnapshot) []TextEdit {
	if snap == nil {
		return nil
	}

	formatted, err := formatter.Format(snap.Path, snap.Content)
	if err != nil || formatted == snap.Content {
		return nil
	}

	endPos := Position{Line: strings.Count(snap.Content, "\n") + 1, Character: 0}

	if snap.SrcFile != nil {
		if pos, ok := ByteOffsetToPosition(snap.SrcFile, snap.SrcFile.Size()); ok {
			endPos = pos
		}
	}

	return []TextEdit{
		{
			Range: Range{
				Start: Position{Line: 0, Character: 0},
				End:   endPos,
			},
			NewText: formatted,
		},
	}
}

func computeCodeActions(snap *DocSnapshot, reqRange Range) []CodeAction {
	if snap == nil {
		return nil
	}

	var actions []CodeAction

	for _, item := range snap.Diagnostics {
		if !diagMatchesActionRange(snap, item, reqRange) {
			continue
		}

		actions = append(actions, suggestionsToCodeActions(snap.FileSet, item.Suggestions)...)
	}

	return actions
}

func diagMatchesActionRange(snap *DocSnapshot, item diag.Diagnostic, reqRange Range) bool {
	if len(item.Suggestions) == 0 {
		return false
	}

	pSpan, ok := item.PrimarySpan()
	if !ok {
		return true
	}

	if snap.SrcFile != nil && pSpan.File != snap.SrcFile.ID() {
		return false
	}

	_, diagRng, valid := spanToLSPRange(snap.FileSet, pSpan)

	return !valid || rangesOverlap(diagRng, reqRange)
}

func suggestionsToCodeActions(fileSet *source.FileSet, suggestions []diag.Suggestion) []CodeAction {
	var actions []CodeAction

	for _, sug := range suggestions {
		changes := make(map[string][]TextEdit)

		for _, edit := range sug.Edits {
			uri, rng, valid := spanToLSPRange(fileSet, edit.Span)
			if !valid {
				continue
			}

			changes[uri] = append(changes[uri], TextEdit{Range: rng, NewText: edit.Replacement})
		}

		if len(changes) == 0 {
			continue
		}

		actions = append(actions, CodeAction{
			Title:       sug.Message,
			Kind:        "quickfix",
			IsPreferred: sug.Applicability == diag.ApplicabilityMachineApplicable,
			Edit:        &WorkspaceEdit{Changes: changes},
		})
	}

	return actions
}

func rangesOverlap(left, right Range) bool {
	if left.End.Line < right.Start.Line || right.End.Line < left.Start.Line {
		return false
	}

	return true
}

func isLiteralSemanticToken(kind lexer.TokenKind) bool {
	return kind == lexer.TokenString || kind == lexer.TokenByte ||
		kind == lexer.TokenInt || kind == lexer.TokenFloat
}

func isCommentSemanticToken(kind lexer.TokenKind) bool {
	return kind == lexer.TokenLineComment || kind == lexer.TokenBlockComment || kind == lexer.TokenShebang
}

func computeWorkspaceSymbols(database *Database, query string) []SymbolInformation {
	database.IndexWorkspaceFiles()

	normQuery := strings.ToLower(strings.TrimSpace(query))

	var out []SymbolInformation

	for _, doc := range database.AllSnapshots() {
		if doc.Program == nil {
			continue
		}

		entry := doc.Program.EntryModule()
		if entry == nil || entry.Scope == nil {
			continue
		}

		for _, sym := range entry.Scope.Symbols() {
			if sym.Kind == sema.SymModule {
				continue
			}

			if normQuery != "" && !strings.Contains(strings.ToLower(sym.Name), normQuery) {
				continue
			}

			uri, rng, ok := spanToLSPRange(doc.FileSet, sym.Span)
			if !ok {
				continue
			}

			out = append(out, SymbolInformation{
				Name:     sym.Name,
				Kind:     lspSymbolKind(sym.Kind),
				Location: Location{URI: uri, Range: rng},
			})
		}
	}

	return out
}

func lspSymbolKind(kind sema.SymbolKind) int {
	switch kind {
	case sema.SymFunc, sema.SymBuiltinFunc:
		return lspSymbolFunction
	case sema.SymType, sema.SymTypeParam:
		return lspSymbolStruct
	case sema.SymTrait:
		return lspSymbolInterface
	case sema.SymConst:
		return lspSymbolConstant
	case sema.SymModule, sema.SymVar, sema.SymParam, sema.SymField, sema.SymVariant:
		return lspSymbolVariable
	default:
		return lspSymbolVariable
	}
}

func computePrepareCallHierarchy(snap *DocSnapshot, pos Position) []CallHierarchyItem {
	if snap == nil {
		return nil
	}

	sym, _ := resolveSymbolAtPosition(snap, pos)
	if sym == nil || sym.Kind != sema.SymFunc || !sym.Span.IsValid() {
		return nil
	}

	uri, rng, ok := spanToLSPRange(snap.FileSet, sym.Span)
	if !ok {
		return nil
	}

	return []CallHierarchyItem{
		{
			Name:           sym.Name,
			Kind:           lspSymbolFunction,
			URI:            uri,
			Range:          rng,
			SelectionRange: rng,
		},
	}
}

func computeIncomingCalls(database *Database, target CallHierarchyItem) []CallHierarchyIncomingCall {
	snaps := database.AllSnapshots()
	calls := make([]CallHierarchyIncomingCall, 0, len(snaps))

	for _, doc := range snaps {
		calls = append(calls, collectDocIncomingCalls(doc, target.Name)...)
	}

	return calls
}

func collectDocIncomingCalls(doc *DocSnapshot, targetName string) []CallHierarchyIncomingCall {
	entry := entryModuleWithInfo(doc)
	if entry == nil {
		return nil
	}

	var calls []CallHierarchyIncomingCall

	for _, fnInfo := range entry.Funcs {
		if call, ok := buildIncomingCallForFunc(doc.FileSet, entry.Info, fnInfo, targetName); ok {
			calls = append(calls, call)
		}
	}

	return calls
}

func buildIncomingCallForFunc(
	fileSet *source.FileSet,
	info *sema.TypeInfo,
	fnInfo *sema.FuncInfo,
	targetName string,
) (CallHierarchyIncomingCall, bool) {
	if fnInfo.Decl == nil || fnInfo.Decl.Body == nil || fnInfo.Symbol == nil {
		return CallHierarchyIncomingCall{From: emptyCallItem(), FromRanges: nil}, false
	}

	fromRanges := collectCallRangesToTarget(fileSet, info, fnInfo.Decl.Body, targetName)
	if len(fromRanges) == 0 {
		return CallHierarchyIncomingCall{From: emptyCallItem(), FromRanges: nil}, false
	}

	uri, rng, ok := spanToLSPRange(fileSet, fnInfo.Symbol.Span)
	if !ok {
		return CallHierarchyIncomingCall{From: emptyCallItem(), FromRanges: nil}, false
	}

	return CallHierarchyIncomingCall{
		From: CallHierarchyItem{
			Name:           fnInfo.Symbol.Name,
			Kind:           lspSymbolFunction,
			URI:            uri,
			Range:          rng,
			SelectionRange: rng,
		},
		FromRanges: fromRanges,
	}, true
}

func collectCallRangesToTarget(
	fileSet *source.FileSet,
	info *sema.TypeInfo,
	body *ast.BlockStmt,
	targetName string,
) []Range {
	var fromRanges []Range

	ast.Walk(body, func(node ast.Node) bool {
		callExpr, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}

		callInfo := info.Calls[callExpr]
		if callInfo != nil && callInfo.Target != nil && callInfo.Target.Name == targetName {
			if _, callRng, valid := spanToLSPRange(fileSet, callExpr.Span()); valid {
				fromRanges = append(fromRanges, callRng)
			}
		}

		return true
	})

	return fromRanges
}

func emptyCallItem() CallHierarchyItem {
	return CallHierarchyItem{
		Name:           "",
		Kind:           0,
		URI:            "",
		Range:          zeroRange(),
		SelectionRange: zeroRange(),
	}
}

func computeOutgoingCalls(db *Database, sourceItem CallHierarchyItem) []CallHierarchyOutgoingCall {
	snap := db.Snapshot(sourceItem.URI)
	if snap == nil || snap.Program == nil {
		return nil
	}

	entry := snap.Program.EntryModule()
	if entry == nil || entry.Info == nil {
		return nil
	}

	var calls []CallHierarchyOutgoingCall

	for _, fnInfo := range entry.Funcs {
		if fnInfo.Symbol == nil || fnInfo.Symbol.Name != sourceItem.Name ||
			fnInfo.Decl == nil || fnInfo.Decl.Body == nil {
			continue
		}

		calls = append(calls, collectFuncOutgoingCalls(snap.FileSet, entry.Info, fnInfo.Decl.Body)...)
	}

	return calls
}

func collectFuncOutgoingCalls(
	fileSet *source.FileSet,
	info *sema.TypeInfo,
	body *ast.BlockStmt,
) []CallHierarchyOutgoingCall {
	var calls []CallHierarchyOutgoingCall

	ast.Walk(body, func(node ast.Node) bool {
		callExpr, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}

		callInfo := info.Calls[callExpr]
		if callInfo == nil || callInfo.Target == nil || !callInfo.Target.Span.IsValid() {
			return true
		}

		toURI, toRng, validTo := spanToLSPRange(fileSet, callInfo.Target.Span)
		_, callRng, validCall := spanToLSPRange(fileSet, callExpr.Span())

		if validTo && validCall {
			calls = append(calls, CallHierarchyOutgoingCall{
				To: CallHierarchyItem{
					Name:           callInfo.Target.Name,
					Kind:           lspSymbolFunction,
					URI:            toURI,
					Range:          toRng,
					SelectionRange: toRng,
				},
				FromRanges: []Range{callRng},
			})
		}

		return true
	})

	return calls
}
