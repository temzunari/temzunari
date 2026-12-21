package sema

import (
	"fmt"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	outerDocPrefix    = "///"
	innerDocPrefix    = "//!"
	quadSlashPrefix   = "////"
	docLinkOpenToken  = "[`"
	docLinkCloseToken = "`]"
	docFencePrefix    = "```"
)

type docBlock struct {
	startLine int
	endLine   int
	text      string
	span      source.Span
}

// DocLink represents a single intra-doc cross-link (`[`Symbol`]`) parsed from a doc comment.
type DocLink struct {
	Target string
	Span   source.Span
}

// ParseDocLinks extracts all `[`Symbol`]` intra-doc cross-links from Markdown doc text,
// skipping fenced code blocks (``` ... ```).
func ParseDocLinks(docText string, baseSpan source.Span) []DocLink {
	var links []DocLink

	inFence := false

	for line := range strings.SplitSeq(docText, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, docFencePrefix) {
			inFence = !inFence

			continue
		}

		if inFence {
			continue
		}

		links = appendLineDocLinks(links, line, baseSpan)
	}

	return links
}

func appendLineDocLinks(links []DocLink, line string, baseSpan source.Span) []DocLink {
	rest := line

	for {
		_, afterOpen, hasOpen := strings.Cut(rest, docLinkOpenToken)
		if !hasOpen {
			return links
		}

		rawTarget, afterClose, hasClose := strings.Cut(afterOpen, docLinkCloseToken)
		if !hasClose {
			return links
		}

		target := strings.TrimSpace(rawTarget)
		if target != "" {
			links = append(links, DocLink{
				Target: target,
				Span:   baseSpan,
			})
		}

		rest = afterClose
	}
}

func (state *analyzer) extractAndValidateDocComments(mod *Module) {
	if mod == nil || mod.File == nil || mod.AST == nil {
		return
	}

	moduleDoc, moduleSpan, blocks := scanDocBlocks(mod.File)
	if moduleDoc != "" {
		mod.DocComment = moduleDoc
		state.validateDocLinks(mod, moduleDoc, moduleSpan)
	}

	declByLine := indexDocumentableDeclLines(mod)

	for _, block := range blocks {
		targetSym, found := findTargetSymbolForDocBlock(mod.File, block.endLine, declByLine)
		if !found {
			diagnostic := diag.New(
				diag.SeverityError,
				"dangling doc comment (`///`) is not attached to a declaration",
			).
				WithCode(diagCodeDanglingDoc).
				WithPrimaryLabel(block.span, "no documentable item immediately follows this `///` block").
				WithHelp("place `///` directly above an item, use `//!` for module docs, or `//` for comments")
			state.addDiag(diagnostic)

			continue
		}

		targetSym.DocComment = block.text
		state.validateDocLinks(mod, block.text, block.span)
	}
}

type docScanner struct {
	fileID      source.FileID
	modLines    []string
	modStartOff int
	modEndOff   int
	blocks      []docBlock
	curLines    []string
	curStartLn  int
	curStartOff int
	curEndOff   int
}

func (scanner *docScanner) flushOuter(endLine int) {
	if len(scanner.curLines) == 0 {
		return
	}

	scanner.blocks = append(scanner.blocks, docBlock{
		startLine: scanner.curStartLn,
		endLine:   endLine,
		text:      strings.Join(scanner.curLines, "\n"),
		span:      source.Span{File: scanner.fileID, Start: scanner.curStartOff, End: scanner.curEndOff},
	})
	scanner.curLines = nil
}

func (scanner *docScanner) feedLine(lineNum, offset int, rawLine string) {
	lineLen := len(rawLine)
	trimmed := strings.TrimSpace(rawLine)

	switch {
	case strings.HasPrefix(trimmed, innerDocPrefix):
		scanner.flushOuter(lineNum - 1)

		if scanner.modStartOff < 0 {
			scanner.modStartOff = offset
		}

		scanner.modEndOff = offset + lineLen

		body := trimDocBody(trimmed, innerDocPrefix)
		scanner.modLines = append(scanner.modLines, body)
	case strings.HasPrefix(trimmed, outerDocPrefix) && !strings.HasPrefix(trimmed, quadSlashPrefix):
		if len(scanner.curLines) == 0 {
			scanner.curStartLn = lineNum
			scanner.curStartOff = offset
		}

		scanner.curEndOff = offset + lineLen

		body := trimDocBody(trimmed, outerDocPrefix)
		scanner.curLines = append(scanner.curLines, body)
	default:
		scanner.flushOuter(lineNum - 1)
	}
}

func scanDocBlocks(file *source.File) (string, source.Span, []docBlock) {
	lines := strings.Split(file.Content(), "\n")
	scanner := docScanner{
		fileID:      file.ID(),
		modLines:    nil,
		modStartOff: -1,
		modEndOff:   0,
		blocks:      nil,
		curLines:    nil,
		curStartLn:  0,
		curStartOff: 0,
		curEndOff:   0,
	}
	offset := 0

	for idx, rawLine := range lines {
		scanner.feedLine(idx+1, offset, rawLine)
		offset += len(rawLine) + 1
	}

	scanner.flushOuter(len(lines))

	modSpan := source.Span{File: source.NoFileID, Start: 0, End: 0}
	if scanner.modStartOff >= 0 {
		modSpan = source.Span{File: file.ID(), Start: scanner.modStartOff, End: scanner.modEndOff}
	}

	return strings.Join(scanner.modLines, "\n"), modSpan, scanner.blocks
}

func trimDocBody(trimmedLine, prefix string) string {
	body := strings.TrimPrefix(trimmedLine, prefix)
	if strings.HasPrefix(body, " ") {
		return body[1:]
	}

	return body
}

func indexDocumentableDeclLines(mod *Module) map[int]*Symbol {
	result := make(map[int]*Symbol)

	for _, decl := range mod.AST.Decls {
		recordDeclLine(mod, decl, result)
	}

	return result
}

func recordDeclLine(mod *Module, decl ast.Decl, result map[int]*Symbol) {
	recordNodeSymLine(mod, decl, result)

	switch typed := decl.(type) {
	case *ast.ImplementDecl:
		recordMethodDeclLines(mod, typed.Methods, result)
	case *ast.TraitDecl:
		recordMethodDeclLines(mod, typed.Methods, result)
	}
}

func recordMethodDeclLines(mod *Module, methods []*ast.FunctionDecl, result map[int]*Symbol) {
	for _, method := range methods {
		recordNodeSymLine(mod, method, result)
	}
}

func recordNodeSymLine(mod *Module, node ast.Node, result map[int]*Symbol) {
	sym, ok := mod.Info.Defs[node]
	if !ok || sym == nil {
		return
	}

	if line, valid := spanStartLine(mod.File, node.Span()); valid {
		result[line] = sym
	}
}

func spanStartLine(file *source.File, span source.Span) (int, bool) {
	if file == nil || !span.IsValid() || span.File != file.ID() {
		return 0, false
	}

	spanRange, err := file.SpanRange(span)
	if err != nil {
		return 0, false
	}

	return spanRange.Start.Line, true
}

func findTargetSymbolForDocBlock(file *source.File, endLine int, declByLine map[int]*Symbol) (*Symbol, bool) {
	// Allow zero or more attribute lines (`@test`, `@repr(...)`) between `///` and the declaration,
	// but reject blank lines, non-attribute comments, or EOF.
	for nextLine := endLine + 1; ; nextLine++ {
		if sym, ok := declByLine[nextLine]; ok {
			return sym, true
		}

		text, err := file.LineText(nextLine)
		if err != nil {
			return nil, false
		}

		trimmed := strings.TrimSpace(text)
		if !strings.HasPrefix(trimmed, "@") {
			return nil, false
		}
	}
}

func (state *analyzer) validateDocLinks(mod *Module, docText string, span source.Span) {
	links := ParseDocLinks(docText, span)
	for _, link := range links {
		if state.resolveDocLinkTarget(mod, link.Target) {
			continue
		}

		diagnostic := diag.New(
			diag.SeverityError,
			fmt.Sprintf("unresolved intra-doc link `[`%s`]`", link.Target),
		).
			WithCode(diagCodeBrokenDocLink).
			WithPrimaryLabel(link.Span, fmt.Sprintf("symbol `%s` not found in scope", link.Target)).
			WithHelp("check the symbol spelling or qualify it with an imported module name")
		state.addDiag(diagnostic)
	}
}

func (state *analyzer) resolveDocLinkTarget(mod *Module, target string) bool {
	if mod == nil || mod.Scope == nil || target == "" {
		return false
	}

	parts := strings.Split(target, ".")
	headSym, ok := mod.Scope.LookupReadOnly(parts[0])

	if !ok || headSym == nil {
		return false
	}

	if len(parts) == 1 {
		return true
	}

	return state.resolveQualifiedDocLink(headSym, parts[1:])
}

func (state *analyzer) resolveQualifiedDocLink(headSym *Symbol, rest []string) bool {
	if headSym.Kind == SymModule && headSym.TargetModule.IsValid() {
		return state.resolveModuleDocPath(headSym.TargetModule, rest)
	}

	if headSym.Kind == SymType || headSym.Kind == SymTrait {
		return state.resolveTypeMemberDocLink(headSym, rest[0])
	}

	return false
}

func (state *analyzer) resolveModuleDocPath(modID ModuleID, rest []string) bool {
	targetMod, ok := state.program.ModulesByID[modID]
	if !ok || targetMod == nil || len(rest) == 0 {
		return false
	}

	sym, found := targetMod.Scope.LookupLocal(rest[0])
	if !found || sym == nil {
		return false
	}

	if len(rest) == 1 {
		return true
	}

	return state.resolveTypeMemberDocLink(sym, rest[1])
}

func (state *analyzer) resolveTypeMemberDocLink(typeSym *Symbol, memberName string) bool {
	if typeSym == nil || typeSym.Type == nil {
		return false
	}

	if hasDirectTypeMember(typeSym, memberName) {
		return true
	}

	return state.hasImplMethod(typeSym.Name, memberName)
}

func hasDirectTypeMember(typeSym *Symbol, memberName string) bool {
	if typeSym.Type.Struct != nil && hasStructField(typeSym.Type.Struct, memberName) {
		return true
	}

	if typeSym.Type.Enum != nil && hasEnumVariant(typeSym.Type.Enum, memberName) {
		return true
	}

	return typeSym.Kind == SymTrait && typeSym.Type.Trait != nil && hasTraitMethod(typeSym.Type.Trait, memberName)
}

func hasStructField(info *StructInfo, name string) bool {
	for _, field := range info.Fields {
		if field.Name == name {
			return true
		}
	}

	return false
}

func hasEnumVariant(info *EnumInfo, name string) bool {
	for _, variant := range info.Variants {
		if variant.Name == name {
			return true
		}
	}

	return false
}

func hasTraitMethod(info *TraitInfo, name string) bool {
	for _, method := range info.Methods {
		if method.Name == name {
			return true
		}
	}

	return false
}

func (state *analyzer) hasImplMethod(typeName, methodName string) bool {
	for _, impl := range state.program.Impls {
		if impl.Target == nil || impl.Target.String() != typeName {
			continue
		}

		for _, method := range impl.MethodList {
			if method.Name == methodName {
				return true
			}
		}
	}

	return false
}
