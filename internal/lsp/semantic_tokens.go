package lsp

import (
	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

// Semantic token type and modifier indices matching initialize's semanticTokensProvider legend.
const (
	semTokNamespace     = 0
	semTokType          = 1
	semTokClass         = 2
	semTokEnum          = 3
	semTokInterface     = 4
	semTokStruct        = 5
	semTokTypeParameter = 6
	semTokParameter     = 7
	semTokVariable      = 8
	semTokProperty      = 9
	semTokEnumMember    = 10
	semTokFunction      = 11
	semTokMethod        = 12
	semTokMacro         = 13
	semTokKeyword       = 14
	semTokComment       = 15
	semTokString        = 16
	semTokNumber        = 17
	semTokOperator      = 18
	semTokDecorator     = 19

	semModDeclaration    = 1 << 0
	semModDefinition     = 1 << 1
	semModReadonly       = 1 << 2
	semModStatic         = 1 << 3
	semModDefaultLibrary = 1 << 4
)

func semanticTokenTypesLegend() []string {
	return []string{
		"namespace",
		"type",
		"class",
		"enum",
		"interface",
		"struct",
		"typeParameter",
		"parameter",
		"variable",
		"property",
		"enumMember",
		"function",
		"method",
		"macro",
		"keyword",
		"comment",
		"string",
		"number",
		"operator",
		"decorator",
	}
}

func semanticTokenModifiersLegend() []string {
	return []string{
		"declaration",
		"definition",
		"readonly",
		"static",
		"defaultLibrary",
	}
}

type spanKey struct {
	start int
	end   int
}

type semTokenClass struct {
	tokType int
	mods    int
}

func computeSemanticTokens(snap *DocSnapshot) SemanticTokens {
	if snap == nil || snap.SrcFile == nil {
		return SemanticTokens{Data: nil}
	}

	semMap := buildSemanticTokenMap(snap)
	tokens := lexer.Tokenize(snap.SrcFile, nil)
	data := make([]int, 0, len(tokens)*semTokFieldsPerToken)
	prevLine := 0
	prevCol := 0
	content := snap.SrcFile.Content()

	for _, tok := range tokens {
		tokType, mods, mapped := classifyTokenWithSemantics(tok, semMap)
		if !mapped {
			continue
		}

		startPos, startOK := ByteOffsetToPosition(snap.SrcFile, tok.Span.Start)
		endPos, endOK := ByteOffsetToPosition(snap.SrcFile, tok.Span.End)

		if !startOK || !endOK || startPos.Line != endPos.Line {
			continue
		}

		length := utf16LenInString(content[tok.Span.Start:tok.Span.End])
		if length <= 0 {
			continue
		}

		deltaLine := startPos.Line - prevLine
		deltaCol := startPos.Character

		if deltaLine == 0 {
			deltaCol = startPos.Character - prevCol
		}

		data = append(data, deltaLine, deltaCol, length, tokType, mods)
		prevLine = startPos.Line
		prevCol = startPos.Character
	}

	return SemanticTokens{Data: data}
}

func classifyTokenWithSemantics(tok lexer.Token, semMap map[spanKey]semTokenClass) (int, int, bool) {
	if cls, ok := semMap[spanKey{start: tok.Span.Start, end: tok.Span.End}]; ok {
		return cls.tokType, cls.mods, true
	}

	tokType, mapped := classifyLexicalSemanticToken(tok.Kind)

	return tokType, 0, mapped
}

func buildSemanticTokenMap(snap *DocSnapshot) map[spanKey]semTokenClass {
	semMap := make(map[spanKey]semTokenClass)
	entry := entryModuleWithInfo(snap)

	if entry == nil || snap.SrcFile == nil {
		return semMap
	}

	fileID := snap.SrcFile.ID()
	info := entry.Info

	indexDefSemanticTokens(semMap, info, fileID)
	indexUseSemanticTokens(semMap, info, fileID)
	indexTypeExprSemanticTokens(semMap, info, fileID)
	indexCallAndASTSemanticTokens(semMap, snap.AST, info, fileID)

	return semMap
}

func indexDefSemanticTokens(semMap map[spanKey]semTokenClass, info *sema.TypeInfo, fileID source.FileID) {
	for _, sym := range info.Defs {
		if sym == nil || !sym.Span.IsValid() || sym.Span.File != fileID {
			continue
		}

		tokType, mods := classifySymbolSemantic(sym)
		mods |= semModDeclaration

		semMap[spanKey{start: sym.Span.Start, end: sym.Span.End}] = semTokenClass{
			tokType: tokType,
			mods:    mods,
		}
	}

	for _, sym := range info.PatternBindings {
		if sym == nil || !sym.Span.IsValid() || sym.Span.File != fileID {
			continue
		}

		tokType, mods := classifySymbolSemantic(sym)
		mods |= semModDeclaration

		semMap[spanKey{start: sym.Span.Start, end: sym.Span.End}] = semTokenClass{
			tokType: tokType,
			mods:    mods,
		}
	}
}

func indexUseSemanticTokens(semMap map[spanKey]semTokenClass, info *sema.TypeInfo, fileID source.FileID) {
	for expr, sym := range info.Uses {
		if expr == nil || sym == nil {
			continue
		}

		span := identSpanForExpr(expr)
		if !span.IsValid() || span.File != fileID {
			continue
		}

		tokType, mods := classifySymbolSemantic(sym)
		semMap[spanKey{start: span.Start, end: span.End}] = semTokenClass{
			tokType: tokType,
			mods:    mods,
		}
	}
}

func indexTypeExprSemanticTokens(semMap map[spanKey]semTokenClass, info *sema.TypeInfo, fileID source.FileID) {
	for typeExpr, typ := range info.TypeExprTypes {
		named, ok := typeExpr.(*ast.NamedType)
		if !ok || typ == nil || len(named.Path.Segments) == 0 {
			continue
		}

		lastIdx := len(named.Path.Segments) - 1

		for idx, seg := range named.Path.Segments {
			if !seg.Span.IsValid() || seg.Span.File != fileID {
				continue
			}

			if idx < lastIdx {
				semMap[spanKey{start: seg.Span.Start, end: seg.Span.End}] = semTokenClass{
					tokType: semTokNamespace,
					mods:    0,
				}

				continue
			}

			tokType, mods := classifyTypeSemantic(typ)
			semMap[spanKey{start: seg.Span.Start, end: seg.Span.End}] = semTokenClass{
				tokType: tokType,
				mods:    mods,
			}
		}
	}
}

func indexCallAndASTSemanticTokens(
	semMap map[spanKey]semTokenClass,
	astFile *ast.File,
	info *sema.TypeInfo,
	fileID source.FileID,
) {
	indexCallLabelSemanticTokens(semMap, info, fileID)

	if astFile == nil {
		return
	}

	ast.Walk(astFile, func(node ast.Node) bool {
		indexASTNodeSemanticToken(semMap, node, fileID)

		return true
	})
}

func indexCallLabelSemanticTokens(semMap map[spanKey]semTokenClass, info *sema.TypeInfo, fileID source.FileID) {
	for callExpr, callInfo := range info.Calls {
		if callExpr == nil || callInfo == nil {
			continue
		}

		labelKind := semTokParameter
		if callInfo.Kind == sema.CallStructCtor {
			labelKind = semTokProperty
		}

		for _, arg := range callExpr.Args {
			if arg.Label != nil && arg.Label.Span.IsValid() && arg.Label.Span.File == fileID {
				semMap[spanKey{start: arg.Label.Span.Start, end: arg.Label.Span.End}] = semTokenClass{
					tokType: labelKind,
					mods:    0,
				}
			}
		}
	}
}

func indexASTNodeSemanticToken(semMap map[spanKey]semTokenClass, node ast.Node, fileID source.FileID) {
	switch typed := node.(type) {
	case *ast.MacroDecl:
		recordSpanSemanticToken(semMap, typed.Name.Span, fileID, semTokMacro, semModDeclaration)
	case *ast.MacroCallExpr:
		if typed.Callee != nil {
			recordSpanSemanticToken(semMap, identSpanForExpr(typed.Callee), fileID, semTokMacro, 0)
		}
	case *ast.EnumVariant:
		recordSpanSemanticToken(semMap, typed.Name.Span, fileID, semTokEnumMember, semModDeclaration)
	}
}

func recordSpanSemanticToken(
	semMap map[spanKey]semTokenClass,
	span source.Span,
	fileID source.FileID,
	tokType int,
	mods int,
) {
	if span.IsValid() && span.File == fileID {
		semMap[spanKey{start: span.Start, end: span.End}] = semTokenClass{
			tokType: tokType,
			mods:    mods,
		}
	}
}

func classifySymbolSemantic(sym *sema.Symbol) (int, int) {
	if tokType, mods, ok := classifyTypeOrCallableSymbol(sym); ok {
		return tokType, mods
	}

	return classifyValueSymbol(sym)
}

func classifyTypeOrCallableSymbol(sym *sema.Symbol) (int, int, bool) {
	switch sym.Kind {
	case sema.SymModule:
		return semTokNamespace, 0, true
	case sema.SymTrait:
		return semTokInterface, 0, true
	case sema.SymTypeParam:
		return semTokTypeParameter, 0, true
	case sema.SymType:
		tokType, mods := classifyTypeSemantic(sym.Type)

		return tokType, mods, true
	case sema.SymFunc:
		if sym.OwnerImpl != nil {
			return semTokMethod, 0, true
		}

		return semTokFunction, 0, true
	case sema.SymBuiltinFunc:
		return semTokFunction, semModDefaultLibrary, true
	case sema.SymVar, sema.SymConst, sema.SymParam, sema.SymField, sema.SymVariant:
		return 0, 0, false
	default:
		return 0, 0, false
	}
}

func classifyValueSymbol(sym *sema.Symbol) (int, int) {
	switch sym.Kind {
	case sema.SymParam:
		return semTokParameter, semModReadonly
	case sema.SymConst:
		return semTokVariable, semModReadonly
	case sema.SymVar:
		return semTokVariable, 0
	case sema.SymField:
		return semTokProperty, 0
	case sema.SymVariant:
		return semTokEnumMember, semModReadonly
	case sema.SymModule, sema.SymType, sema.SymTypeParam, sema.SymTrait, sema.SymFunc, sema.SymBuiltinFunc:
		return semTokVariable, 0
	default:
		return semTokVariable, 0
	}
}

func classifyTypeSemantic(typ *sema.Type) (int, int) {
	if typ == nil {
		return semTokType, 0
	}

	if typ.Kind == sema.TypeMeta && typ.MetaTarget != nil {
		return classifyTypeSemantic(typ.MetaTarget)
	}

	return classifyConcreteTypeKind(typ.Kind)
}

func classifyConcreteTypeKind(kind sema.TypeKind) (int, int) {
	switch kind {
	case sema.TypeStruct:
		return semTokStruct, 0
	case sema.TypeEnum:
		return semTokEnum, 0
	case sema.TypeTrait, sema.TypeDynTrait:
		return semTokInterface, 0
	case sema.TypeTypeParam:
		return semTokTypeParameter, 0
	case sema.TypeBool, sema.TypeInt, sema.TypeFloat, sema.TypeVoid, sema.TypeNever:
		return semTokType, semModDefaultLibrary
	case sema.TypeInvalid, sema.TypeSlice, sema.TypeArray, sema.TypePointer,
		sema.TypeDistinct, sema.TypeFunc, sema.TypeConstVal, sema.TypeModule, sema.TypeMeta:
		return semTokType, 0
	default:
		return semTokType, 0
	}
}

func classifyLexicalSemanticToken(kind lexer.TokenKind) (int, bool) {
	if kind.IsKeyword() {
		return semTokKeyword, true
	}

	if isLiteralSemanticToken(kind) {
		if kind == lexer.TokenString || kind == lexer.TokenByte {
			return semTokString, true
		}

		return semTokNumber, true
	}

	if isCommentSemanticToken(kind) {
		return semTokComment, true
	}

	if kind == lexer.TokenAt {
		return semTokDecorator, true
	}

	if kind == lexer.TokenIdent {
		return semTokVariable, true
	}

	return 0, false
}
