package lsp

import (
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/docgen"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	lspCompletionMethod     = 2
	lspCompletionEnumMember = 20
	lspInlayKindParameter   = 2
)

func computeCompletions(snap *DocSnapshot, pos Position) []CompletionItem {
	if snap == nil || snap.SrcFile == nil {
		return nil
	}

	offset := positionToByteOffset(snap.SrcFile, pos)
	prefix, prefixStart := prefixBeforeOffset(snap.SrcFile, offset)

	if dotIdx, isDot := findDotCompletionIndex(snap.SrcFile.Content(), prefixStart); isDot {
		return computeDotCompletions(snap, dotIdx, prefix)
	}

	items := make([]CompletionItem, 0, completionInitCap)
	seen := make(map[string]bool)

	addItem := func(label string, kind int, detail, doc string) {
		if label == "" || seen[label] || (prefix != "" && !strings.HasPrefix(label, prefix)) {
			return
		}

		seen[label] = true

		items = append(items, CompletionItem{
			Label:         label,
			Kind:          kind,
			Detail:        detail,
			Documentation: doc,
		})
	}

	appendLocalCompletions(snap, offset, addItem)
	appendScopeCompletions(snap, addItem)
	appendKeywordCompletions(addItem)

	slices.SortFunc(items, func(left, right CompletionItem) int {
		return strings.Compare(left.Label, right.Label)
	})

	return items
}

func prefixBeforeOffset(file *source.File, offset int) (string, int) {
	text := file.Content()
	clamped := min(max(0, offset), len(text))
	start := clamped

	for start > 0 && isIdentByte(text[start-1]) {
		start--
	}

	return text[start:clamped], start
}

func findDotCompletionIndex(content string, prefixStart int) (int, bool) {
	idx := min(prefixStart, len(content))
	for idx > 0 && (content[idx-1] == ' ' || content[idx-1] == '\t') {
		idx--
	}

	if idx == 0 || content[idx-1] != '.' {
		return 0, false
	}

	// Exclude range operators `..` / `..=`.
	if idx >= 2 && content[idx-2] == '.' {
		return 0, false
	}

	return idx - 1, true
}

func computeDotCompletions(snap *DocSnapshot, dotIdx int, prefix string) []CompletionItem {
	entry := entryModuleWithInfo(snap)
	if entry == nil || snap.Program == nil {
		return nil
	}

	recvType := resolveReceiverTypeBeforeDot(snap, entry, dotIdx)
	if recvType == nil || recvType.IsInvalid() {
		return nil
	}

	items := make([]CompletionItem, 0, completionInitCap)
	seen := make(map[string]bool)

	addItem := func(label string, kind int, detail, doc string) {
		if label == "" || seen[label] || (prefix != "" && !strings.HasPrefix(label, prefix)) {
			return
		}

		seen[label] = true

		items = append(items, CompletionItem{
			Label:         label,
			Kind:          kind,
			Detail:        detail,
			Documentation: doc,
		})
	}

	collectMembersForType(snap.Program, entry, recvType, addItem)

	slices.SortFunc(items, func(left, right CompletionItem) int {
		return strings.Compare(left.Label, right.Label)
	})

	return items
}

func resolveReceiverTypeBeforeDot(snap *DocSnapshot, entry *sema.Module, dotIdx int) *sema.Type {
	content := snap.SrcFile.Content()
	fileID := snap.SrcFile.ID()

	recvEnd := dotIdx
	for recvEnd > 0 && (content[recvEnd-1] == ' ' || content[recvEnd-1] == '\t') {
		recvEnd--
	}

	if typ := findExprTypeEndingAt(entry.Info.ExprTypes, fileID, recvEnd); typ != nil {
		return typ
	}

	if recvEnd > 0 && isIdentByte(content[recvEnd-1]) {
		identStart := recvEnd
		for identStart > 0 && isIdentByte(content[identStart-1]) {
			identStart--
		}

		name := content[identStart:recvEnd]
		if sym := lookupSymbolInScopeAtOffset(snap, entry, name, identStart); sym != nil {
			return typeForReceiverSymbol(sym)
		}
	}

	return nil
}

func findExprTypeEndingAt(exprTypes map[ast.Expr]*sema.Type, fileID source.FileID, endOff int) *sema.Type {
	var (
		bestType *sema.Type
		bestSpan int
	)

	for expr, typ := range exprTypes {
		if expr == nil || typ == nil || typ.IsInvalid() {
			continue
		}

		span := expr.Span()
		if span.File != fileID || span.End != endOff {
			continue
		}

		width := span.End - span.Start
		if width > bestSpan {
			bestSpan = width
			bestType = typ
		}
	}

	return bestType
}

func typeForReceiverSymbol(sym *sema.Symbol) *sema.Type {
	if sym == nil {
		return nil
	}

	if sym.Kind == sema.SymModule {
		return &sema.Type{
			Kind:          sema.TypeModule,
			Name:          sym.Name,
			IntKind:       sema.IntInvalid,
			FloatKind:     sema.FloatInvalid,
			SliceElem:     nil,
			SliceConst:    false,
			ArrayElem:     nil,
			ArrayLen:      0,
			ArrayLenParam: nil,
			PtrElem:       nil,
			PtrConst:      false,
			PtrMulti:      false,
			Struct:        nil,
			Enum:          nil,
			Distinct:      nil,
			Trait:         nil,
			DynTrait:      nil,
			ConstVal:      nil,
			Func:          nil,
			TypeParam:     nil,
			ModuleID:      sym.TargetModule,
			MetaTarget:    nil,
		}
	}

	if sym.Kind == sema.SymType && sym.Type != nil {
		return &sema.Type{
			Kind:          sema.TypeMeta,
			Name:          sym.Name,
			IntKind:       sema.IntInvalid,
			FloatKind:     sema.FloatInvalid,
			SliceElem:     nil,
			SliceConst:    false,
			ArrayElem:     nil,
			ArrayLen:      0,
			ArrayLenParam: nil,
			PtrElem:       nil,
			PtrConst:      false,
			PtrMulti:      false,
			Struct:        nil,
			Enum:          nil,
			Distinct:      nil,
			Trait:         nil,
			DynTrait:      nil,
			ConstVal:      nil,
			Func:          nil,
			TypeParam:     nil,
			ModuleID:      sema.NoModuleID,
			MetaTarget:    sym.Type,
		}
	}

	return sym.Type
}

func collectMembersForType(
	prog *sema.Program,
	entry *sema.Module,
	recvType *sema.Type,
	addItem func(label string, kind int, detail, doc string),
) {
	if recvType.Kind == sema.TypeModule {
		collectModuleMembers(prog, entry, recvType.ModuleID, addItem)

		return
	}

	if recvType.Kind == sema.TypeMeta && recvType.MetaTarget != nil {
		collectStaticTypeMembers(prog, entry, recvType.MetaTarget, addItem)

		return
	}

	targetType := derefSinglePointer(recvType)
	collectStructFields(entry, targetType, addItem)
	collectDynTraitMethods(targetType, addItem)
	collectImplMethods(prog, entry, targetType, true, addItem)
}

func derefSinglePointer(typ *sema.Type) *sema.Type {
	if typ.IsSinglePointer() && typ.PtrElem != nil {
		return typ.PtrElem
	}

	return typ
}

func collectStructFields(
	entry *sema.Module,
	targetType *sema.Type,
	addItem func(label string, kind int, detail, doc string),
) {
	if targetType.Kind != sema.TypeStruct || targetType.Struct == nil {
		return
	}

	for _, field := range targetType.Struct.Fields {
		if !field.Public && targetType.Struct.Module != entry.ID {
			continue
		}

		detail := ""
		if field.Type != nil {
			detail = field.Type.String()
		}

		doc := ""
		if field.Symbol != nil {
			doc = field.Symbol.DocComment
		}

		addItem(field.Name, lspCompletionField, detail, doc)
	}
}

func collectDynTraitMethods(
	targetType *sema.Type,
	addItem func(label string, kind int, detail, doc string),
) {
	if targetType.Kind != sema.TypeDynTrait || targetType.DynTrait == nil || targetType.DynTrait.Trait == nil {
		return
	}

	for _, method := range targetType.DynTrait.Trait.Methods {
		if method.Symbol != nil {
			addItem(method.Name, lspCompletionMethod, docgen.FormatSymbolSignature(method.Symbol), method.Symbol.DocComment)
		}
	}
}

func collectModuleMembers(
	prog *sema.Program,
	entry *sema.Module,
	modID sema.ModuleID,
	addItem func(label string, kind int, detail, doc string),
) {
	targetMod := prog.ModulesByID[modID]
	if targetMod == nil || targetMod.Scope == nil {
		return
	}

	for _, sym := range targetMod.Scope.Symbols() {
		if sym.Kind == sema.SymModule {
			continue
		}

		if !sym.Public && targetMod.ID != entry.ID {
			continue
		}

		addItem(sym.Name, completionKindForSymbol(sym.Kind), docgen.FormatSymbolSignature(sym), sym.DocComment)
	}
}

func collectStaticTypeMembers(
	prog *sema.Program,
	entry *sema.Module,
	metaTarget *sema.Type,
	addItem func(label string, kind int, detail, doc string),
) {
	if metaTarget.Kind == sema.TypeEnum && metaTarget.Enum != nil {
		for _, variant := range metaTarget.Enum.Variants {
			addItem(variant.Name, lspCompletionEnumMember, formatVariantDetail(variant), "")
		}
	}

	collectImplMethods(prog, entry, metaTarget, false, addItem)
}

func formatVariantDetail(variant *sema.VariantInfo) string {
	if len(variant.Fields) == 0 {
		return variant.Name
	}

	var buf strings.Builder

	buf.WriteString(variant.Name)
	buf.WriteByte('(')

	for idx, field := range variant.Fields {
		if idx > 0 {
			buf.WriteString(", ")
		}

		buf.WriteString(field.Name)
		buf.WriteString(": ")

		if field.Type != nil {
			buf.WriteString(field.Type.String())
		}
	}

	buf.WriteByte(')')

	return buf.String()
}

func collectImplMethods(
	prog *sema.Program,
	entry *sema.Module,
	targetType *sema.Type,
	instanceOnly bool,
	addItem func(label string, kind int, detail, doc string),
) {
	for _, impl := range prog.Impls {
		if impl == nil || impl.Target == nil || !implTargetMatches(impl.Target, targetType) {
			continue
		}

		collectMethodsFromImpl(impl, entry, instanceOnly, addItem)
	}
}

func collectMethodsFromImpl(
	impl *sema.ImplInfo,
	entry *sema.Module,
	instanceOnly bool,
	addItem func(label string, kind int, detail, doc string),
) {
	for _, methodSym := range impl.MethodList {
		if !isMethodVisibleForCompletion(impl, entry, methodSym, instanceOnly) {
			continue
		}

		addItem(methodSym.Name, lspCompletionMethod, docgen.FormatSymbolSignature(methodSym), methodSym.DocComment)
	}
}

func isMethodVisibleForCompletion(
	impl *sema.ImplInfo,
	entry *sema.Module,
	methodSym *sema.Symbol,
	instanceOnly bool,
) bool {
	if methodSym == nil {
		return false
	}

	if impl.Trait == nil && !methodSym.Public && impl.Module != entry.ID {
		return false
	}

	return !instanceOnly || methodHasSelfReceiver(methodSym)
}

func implTargetMatches(implTarget, concrete *sema.Type) bool {
	if implTarget == nil || concrete == nil {
		return false
	}

	if implTarget.Kind == sema.TypeTypeParam {
		return true
	}

	if implTarget.Kind != concrete.Kind {
		return false
	}

	return matchSameKindTarget(implTarget, concrete)
}

func matchSameKindTarget(implTarget, concrete *sema.Type) bool {
	switch implTarget.Kind {
	case sema.TypeStruct:
		return structTypesMatch(implTarget.Struct, concrete.Struct)
	case sema.TypeEnum:
		return enumTypesMatch(implTarget.Enum, concrete.Enum)
	case sema.TypeDistinct:
		return distinctTypesMatch(implTarget.Distinct, concrete.Distinct)
	case sema.TypeInt:
		return implTarget.IntKind == concrete.IntKind
	case sema.TypeFloat:
		return implTarget.FloatKind == concrete.FloatKind
	case sema.TypeSlice:
		return implTargetMatches(implTarget.SliceElem, concrete.SliceElem)
	case sema.TypePointer:
		return implTargetMatches(implTarget.PtrElem, concrete.PtrElem)
	case sema.TypeInvalid, sema.TypeVoid, sema.TypeNever, sema.TypeBool, sema.TypeArray,
		sema.TypeFunc, sema.TypeTypeParam, sema.TypeTrait, sema.TypeDynTrait,
		sema.TypeConstVal, sema.TypeModule, sema.TypeMeta:
		return true
	default:
		return true
	}
}

func structTypesMatch(left, right *sema.StructInfo) bool {
	return left != nil && right != nil && left.Name == right.Name && left.Module == right.Module
}

func enumTypesMatch(left, right *sema.EnumInfo) bool {
	return left != nil && right != nil && left.Name == right.Name && left.Module == right.Module
}

func distinctTypesMatch(left, right *sema.DistinctInfo) bool {
	return left != nil && right != nil && left.Name == right.Name && left.Module == right.Module
}

func methodHasSelfReceiver(sym *sema.Symbol) bool {
	if sym == nil || sym.Type == nil || sym.Type.Func == nil || len(sym.Type.Func.Params) == 0 {
		return false
	}

	return sym.Type.Func.Params[0].Name == "self"
}

func appendLocalCompletions(
	snap *DocSnapshot,
	offset int,
	addItem func(label string, kind int, detail, doc string),
) {
	locals := collectLocalSymbolsAtOffset(snap, offset)

	// Iterate in reverse so innermost shadowed locals win first.
	for _, sym := range slices.Backward(locals) {
		detail := ""

		if sym.Type != nil && !sym.Type.IsInvalid() {
			detail = sym.Type.String()
		}

		addItem(sym.Name, completionKindForSymbol(sym.Kind), detail, sym.DocComment)
	}
}

func lookupSymbolInScopeAtOffset(
	snap *DocSnapshot,
	entry *sema.Module,
	name string,
	offset int,
) *sema.Symbol {
	locals := collectLocalSymbolsAtOffset(snap, offset)
	for _, sym := range slices.Backward(locals) {
		if sym.Name == name {
			return sym
		}
	}

	if entry != nil && entry.Scope != nil {
		if sym, ok := entry.Scope.LookupReadOnly(name); ok {
			return sym
		}
	}

	return nil
}

func collectLocalSymbolsAtOffset(snap *DocSnapshot, offset int) []*sema.Symbol {
	entry := entryModuleWithInfo(snap)
	if entry == nil || snap.AST == nil || snap.SrcFile == nil {
		return nil
	}

	var locals []*sema.Symbol

	fileID := snap.SrcFile.ID()
	info := entry.Info

	for _, decl := range snap.AST.Decls {
		collectLocalsInDecl(decl, info, fileID, offset, &locals)
	}

	return locals
}

func collectLocalsInDecl(
	decl ast.Decl,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		collectLocalsInFuncDecl(typed, info, fileID, offset, out)
	case *ast.ImplementDecl:
		for _, method := range typed.Methods {
			collectLocalsInFuncDecl(method, info, fileID, offset, out)
		}
	case *ast.TraitDecl:
		for _, method := range typed.Methods {
			collectLocalsInFuncDecl(method, info, fileID, offset, out)
		}
	}
}

func collectLocalsInFuncDecl(
	fnDecl *ast.FunctionDecl,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if fnDecl == nil || fnDecl.Body == nil || !spanContainsOffset(fnDecl.Body.Span(), fileID, offset) {
		return
	}

	for _, param := range fnDecl.Params {
		if sym := info.Defs[param]; sym != nil {
			*out = append(*out, sym)
		}
	}

	collectLocalsInBlock(fnDecl.Body, info, fileID, offset, out)
}

func collectLocalsInBlock(
	block *ast.BlockStmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if block == nil || !spanContainsOffset(block.Span(), fileID, offset) {
		return
	}

	for _, stmt := range block.Stmts {
		if stmt == nil {
			continue
		}

		stmtSpan := stmt.Span()
		if stmtSpan.File == fileID && stmtSpan.Start > offset {
			break
		}

		collectLocalsInStmt(stmt, info, fileID, offset, out)
	}
}

func collectLocalsInStmt(
	stmt ast.Stmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	switch typed := stmt.(type) {
	case *ast.VarDecl:
		appendLocalBinding(typed, typed.BindingPattern, info, out)
		collectLocalsInExpr(typed.Init, info, fileID, offset, out)
	case *ast.ConstDecl:
		appendLocalBinding(typed, typed.BindingPattern, info, out)
		collectLocalsInExpr(typed.Init, info, fileID, offset, out)
	case *ast.BlockStmt:
		collectLocalsInBlock(typed, info, fileID, offset, out)
	case *ast.IfStmt:
		collectLocalsInIfStmt(typed, info, fileID, offset, out)
	case *ast.ForStmt, *ast.ForInStmt, *ast.WhileLetStmt, *ast.SwitchStmt, *ast.DeferStmt:
		collectLocalsInControlStmt(stmt, info, fileID, offset, out)
	case *ast.ExprStmt:
		collectLocalsInExpr(typed.Expr, info, fileID, offset, out)
	case *ast.ReturnStmt:
		collectLocalsInExpr(typed.Value, info, fileID, offset, out)
	}
}

func collectLocalsInIfStmt(
	ifStmt *ast.IfStmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if ifStmt.Then != nil && spanContainsOffset(ifStmt.Then.Span(), fileID, offset) {
		appendPatternLocals(ifStmt.Pattern, info, out)
		collectLocalsInBlock(ifStmt.Then, info, fileID, offset, out)

		return
	}

	if ifStmt.Else != nil && spanContainsOffset(ifStmt.Else.Span(), fileID, offset) {
		collectLocalsInStmt(ifStmt.Else, info, fileID, offset, out)
	}
}

func collectLocalsInControlStmt(
	stmt ast.Stmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	switch typed := stmt.(type) {
	case *ast.ForStmt:
		collectLocalsInForStmt(typed, info, fileID, offset, out)
	case *ast.ForInStmt:
		collectLocalsInForInStmt(typed, info, fileID, offset, out)
	case *ast.WhileLetStmt:
		collectLocalsInWhileLetStmt(typed, info, fileID, offset, out)
	case *ast.SwitchStmt:
		collectLocalsInSwitchStmt(typed, info, fileID, offset, out)
	case *ast.DeferStmt:
		if typed.Body != nil && spanContainsOffset(typed.Body.Span(), fileID, offset) {
			collectLocalsInStmt(typed.Body, info, fileID, offset, out)
		}
	}
}

func collectLocalsInForStmt(
	forStmt *ast.ForStmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if !spanContainsOffset(forStmt.Span(), fileID, offset) {
		return
	}

	if forStmt.Init != nil && forStmt.Init.Span().Start <= offset {
		collectLocalsInStmt(forStmt.Init, info, fileID, offset, out)
	}

	collectLocalsInBlock(forStmt.Body, info, fileID, offset, out)
}

func collectLocalsInForInStmt(
	forIn *ast.ForInStmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if forIn.Body == nil || !spanContainsOffset(forIn.Body.Span(), fileID, offset) {
		return
	}

	if sym := info.Defs[forIn]; sym != nil {
		*out = append(*out, sym)
	}

	collectLocalsInBlock(forIn.Body, info, fileID, offset, out)
}

func collectLocalsInWhileLetStmt(
	whileLet *ast.WhileLetStmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if whileLet.Body == nil || !spanContainsOffset(whileLet.Body.Span(), fileID, offset) {
		return
	}

	appendPatternLocals(whileLet.Pattern, info, out)
	collectLocalsInBlock(whileLet.Body, info, fileID, offset, out)
}

func collectLocalsInSwitchStmt(
	swStmt *ast.SwitchStmt,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	for _, arm := range swStmt.Cases {
		if !spanContainsOffset(arm.Span(), fileID, offset) {
			continue
		}

		for _, pat := range arm.Patterns {
			appendPatternLocals(pat, info, out)
		}

		for _, armStmt := range arm.Stmts {
			if armStmt.Span().Start <= offset {
				collectLocalsInStmt(armStmt, info, fileID, offset, out)
			}
		}
	}
}

func collectLocalsInExpr(
	expr ast.Expr,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if expr == nil || !spanContainsOffset(expr.Span(), fileID, offset) {
		return
	}

	switch typed := expr.(type) {
	case *ast.FuncLitExpr:
		collectLocalsInFuncLit(typed, info, fileID, offset, out)
	case *ast.LabeledBlockExpr:
		collectLocalsInBlock(typed.Body, info, fileID, offset, out)
	case *ast.CallExpr:
		for _, arg := range typed.Args {
			collectLocalsInExpr(arg.Value, info, fileID, offset, out)
		}
	}
}

func collectLocalsInFuncLit(
	lit *ast.FuncLitExpr,
	info *sema.TypeInfo,
	fileID source.FileID,
	offset int,
	out *[]*sema.Symbol,
) {
	if lit.Body == nil || !spanContainsOffset(lit.Body.Span(), fileID, offset) {
		return
	}

	for _, param := range lit.Params {
		if sym := info.Defs[param]; sym != nil {
			*out = append(*out, sym)
		}
	}

	collectLocalsInBlock(lit.Body, info, fileID, offset, out)
}

func appendLocalBinding(decl ast.Node, pat *ast.Pattern, info *sema.TypeInfo, out *[]*sema.Symbol) {
	if sym := info.Defs[decl]; sym != nil {
		*out = append(*out, sym)
	}

	appendPatternLocals(pat, info, out)
}

func appendPatternLocals(pat *ast.Pattern, info *sema.TypeInfo, out *[]*sema.Symbol) {
	if pat == nil {
		return
	}

	if sym := info.PatternBindings[pat]; sym != nil {
		*out = append(*out, sym)
	}

	for _, elem := range pat.TupleElems {
		appendPatternLocals(elem, info, out)
	}

	for _, arg := range pat.VariantArgs {
		appendPatternLocals(arg.Pattern, info, out)
	}

	for _, elem := range pat.SlicePrefix {
		appendPatternLocals(elem, info, out)
	}

	for _, elem := range pat.SliceSuffix {
		appendPatternLocals(elem, info, out)
	}
}

func spanContainsOffset(span source.Span, fileID source.FileID, offset int) bool {
	return span.IsValid() && span.File == fileID && offset >= span.Start && offset <= span.End
}

// computeSignatureHelp resolves the enclosing call at pos and returns parameter signature metadata.
func computeSignatureHelp(snap *DocSnapshot, pos Position) *SignatureHelp {
	entry := entryModuleWithInfo(snap)
	if entry == nil || snap.SrcFile == nil {
		return nil
	}

	offset := positionToByteOffset(snap.SrcFile, pos)
	openParen, commaCount, activeLabel, ok := findEnclosingCallContext(snap.SrcFile.Content(), offset)

	if !ok {
		return nil
	}

	sigInfo, params, found := resolveSignatureForCall(snap, entry, openParen)
	if !found {
		return nil
	}

	activeIdx := selectActiveParamIndex(params, commaCount, activeLabel)

	return &SignatureHelp{
		Signatures:      []SignatureInformation{sigInfo},
		ActiveSignature: 0,
		ActiveParameter: activeIdx,
	}
}

type delimiterDepth struct {
	paren   int
	bracket int
	brace   int
}

func (depth *delimiterDepth) isTopLevel() bool {
	return depth.paren == 0 && depth.bracket == 0 && depth.brace == 0
}

func (depth *delimiterDepth) stepBackward(char byte) bool {
	switch char {
	case ')':
		depth.paren++
	case '(':
		if depth.isTopLevel() {
			return true
		}

		depth.paren = max(0, depth.paren-1)
	case ']':
		depth.bracket++
	case '[':
		depth.bracket = max(0, depth.bracket-1)
	case '}':
		depth.brace++
	case '{':
		depth.brace = max(0, depth.brace-1)
	}

	return false
}

func findEnclosingCallContext(content string, offset int) (int, int, string, bool) {
	idx := min(max(0, offset), len(content))
	depth := delimiterDepth{paren: 0, bracket: 0, brace: 0}
	commas := 0
	lastSep := idx

	for pos := idx - 1; pos >= 0; pos-- {
		char := content[pos]
		if char == ',' && depth.isTopLevel() {
			if commas == 0 {
				lastSep = pos
			}

			commas++

			continue
		}

		if depth.stepBackward(char) {
			label := extractActiveArgLabel(content[pos+1 : lastSep])

			return pos, commas, label, true
		}
	}

	return 0, 0, "", false
}

func extractActiveArgLabel(segment string) string {
	// Look at text after the last top-level comma up to cursor.
	lastComma := strings.LastIndexByte(segment, ',')
	if lastComma >= 0 {
		segment = segment[lastComma+1:]
	}

	trimmed := strings.TrimSpace(segment)
	colonIdx := strings.IndexByte(trimmed, ':')

	if colonIdx <= 0 {
		return ""
	}

	candidate := strings.TrimSpace(trimmed[:colonIdx])
	if isValidIdentifier(candidate) {
		return candidate
	}

	return ""
}

func resolveSignatureForCall(
	snap *DocSnapshot,
	entry *sema.Module,
	openParen int,
) (SignatureInformation, []string, bool) {
	fileID := snap.SrcFile.ID()

	// 1. Check resolved CallExpr nodes whose callee ends right before openParen.
	for callExpr, callInfo := range entry.Info.Calls {
		if callExpr == nil || callInfo == nil || callExpr.Callee == nil {
			continue
		}

		cSpan := callExpr.Callee.Span()
		if cSpan.File == fileID && cSpan.End <= openParen && openParen <= callExpr.Span().End {
			if sig, names, ok := buildSignatureFromCallInfo(callInfo); ok {
				return sig, names, true
			}
		}
	}

	// 2. Fallback for incomplete calls (no closing paren yet): resolve callee before `(`.
	return resolveIncompleteCallSignature(snap, entry, openParen)
}

func buildSignatureFromCallInfo(callInfo *sema.CallInfo) (SignatureInformation, []string, bool) {
	if callInfo.Kind == sema.CallStructCtor && callInfo.TargetType != nil && callInfo.TargetType.Struct != nil {
		return buildStructCtorSignature(callInfo.TargetType.Struct)
	}

	if callInfo.Kind == sema.CallEnumCtor && callInfo.EnumVariant != nil {
		return buildVariantCtorSignature(callInfo.EnumVariant)
	}

	if callInfo.Target != nil && callInfo.Target.Type != nil && callInfo.Target.Type.Func != nil {
		skipSelf := callInfo.Receiver != nil && methodHasSelfReceiver(callInfo.Target)

		return buildFuncSignatureInfo(
			callInfo.Target.Name,
			callInfo.Target.Type.Func,
			callInfo.Target.DocComment,
			skipSelf,
		)
	}

	return emptySignatureInfo(), nil, false
}

func resolveIncompleteCallSignature(
	snap *DocSnapshot,
	entry *sema.Module,
	openParen int,
) (SignatureInformation, []string, bool) {
	content := snap.SrcFile.Content()
	calleeName, identStart, ok := extractCalleeNameBeforeParen(content, openParen)

	if !ok {
		return emptySignatureInfo(), nil, false
	}

	if dotIdx, isDot := findDotCompletionIndex(content, identStart); isDot {
		recvType := resolveReceiverTypeBeforeDot(snap, entry, dotIdx)
		if recvType != nil {
			return resolveMemberSignature(snap.Program, recvType, calleeName)
		}
	}

	sym := lookupSymbolInScopeAtOffset(snap, entry, calleeName, identStart)

	return signatureFromSymbol(sym)
}

func extractCalleeNameBeforeParen(content string, openParen int) (string, int, bool) {
	calleeEnd := openParen
	for calleeEnd > 0 && (content[calleeEnd-1] == ' ' || content[calleeEnd-1] == '\t') {
		calleeEnd--
	}

	identStart := calleeEnd
	for identStart > 0 && isIdentByte(content[identStart-1]) {
		identStart--
	}

	if identStart == calleeEnd {
		return "", 0, false
	}

	return content[identStart:calleeEnd], identStart, true
}

func signatureFromSymbol(sym *sema.Symbol) (SignatureInformation, []string, bool) {
	if sym == nil {
		return emptySignatureInfo(), nil, false
	}

	if sym.Kind == sema.SymType && sym.Type != nil && sym.Type.Struct != nil {
		return buildStructCtorSignature(sym.Type.Struct)
	}

	if sym.Type != nil && sym.Type.Func != nil {
		return buildFuncSignatureInfo(sym.Name, sym.Type.Func, sym.DocComment, false)
	}

	return emptySignatureInfo(), nil, false
}

func resolveMemberSignature(
	prog *sema.Program,
	recvType *sema.Type,
	memberName string,
) (SignatureInformation, []string, bool) {
	if prog == nil || recvType == nil {
		return emptySignatureInfo(), nil, false
	}

	if recvType.Kind == sema.TypeModule {
		return resolveModuleMemberSignature(prog, recvType.ModuleID, memberName)
	}

	isStatic := recvType.Kind == sema.TypeMeta && recvType.MetaTarget != nil
	target := unwrapMemberTarget(recvType, isStatic)

	if isStatic && target.Kind == sema.TypeEnum && target.Enum != nil {
		if variant, ok := target.Enum.Variant(memberName); ok {
			return buildVariantCtorSignature(variant)
		}
	}

	return resolveImplMethodSignature(prog, target, memberName, isStatic)
}

func resolveModuleMemberSignature(
	prog *sema.Program,
	modID sema.ModuleID,
	memberName string,
) (SignatureInformation, []string, bool) {
	mod := prog.ModulesByID[modID]
	if mod == nil || mod.Scope == nil {
		return emptySignatureInfo(), nil, false
	}

	sym, ok := mod.Scope.LookupReadOnly(memberName)
	if !ok {
		return emptySignatureInfo(), nil, false
	}

	return signatureFromSymbol(sym)
}

func unwrapMemberTarget(recvType *sema.Type, isStatic bool) *sema.Type {
	if isStatic {
		return recvType.MetaTarget
	}

	return derefSinglePointer(recvType)
}

func resolveImplMethodSignature(
	prog *sema.Program,
	target *sema.Type,
	memberName string,
	isStatic bool,
) (SignatureInformation, []string, bool) {
	for _, impl := range prog.Impls {
		if impl == nil || impl.Target == nil || !implTargetMatches(impl.Target, target) {
			continue
		}

		methodSym, ok := impl.Methods[memberName]
		if !ok || methodSym.Type == nil || methodSym.Type.Func == nil {
			continue
		}

		skipSelf := !isStatic && methodHasSelfReceiver(methodSym)

		return buildFuncSignatureInfo(methodSym.Name, methodSym.Type.Func, methodSym.DocComment, skipSelf)
	}

	return emptySignatureInfo(), nil, false
}

func buildFuncSignatureInfo(
	name string,
	fnType *sema.FuncTypeInfo,
	doc string,
	skipSelf bool,
) (SignatureInformation, []string, bool) {
	params := fnType.Params
	if skipSelf && len(params) > 0 {
		params = params[1:]
	}

	paramInfos := make([]ParameterInformation, 0, len(params))
	paramNames := make([]string, 0, len(params))

	var labelBuf strings.Builder

	labelBuf.WriteString("function ")
	labelBuf.WriteString(name)
	labelBuf.WriteByte('(')

	for idx, param := range params {
		if idx > 0 {
			labelBuf.WriteString(", ")
		}

		paramLabel := formatParamInfoLabel(param)
		labelBuf.WriteString(paramLabel)
		paramInfos = append(paramInfos, ParameterInformation{
			Label:         paramLabel,
			Documentation: "",
		})

		paramNames = append(paramNames, param.Name)
	}

	labelBuf.WriteByte(')')

	if fnType.Return != nil && !fnType.Return.IsVoid() {
		labelBuf.WriteString(": ")
		labelBuf.WriteString(fnType.Return.String())
	}

	return SignatureInformation{
		Label:         labelBuf.String(),
		Documentation: doc,
		Parameters:    paramInfos,
	}, paramNames, true
}

func buildStructCtorSignature(structInfo *sema.StructInfo) (SignatureInformation, []string, bool) {
	paramInfos := make([]ParameterInformation, 0, len(structInfo.Fields))
	paramNames := make([]string, 0, len(structInfo.Fields))

	var labelBuf strings.Builder

	labelBuf.WriteString(structInfo.Name)
	labelBuf.WriteByte('(')

	for idx, field := range structInfo.Fields {
		if idx > 0 {
			labelBuf.WriteString(", ")
		}

		pLabel := field.Name
		if field.Type != nil {
			pLabel += ": " + field.Type.String()
		}

		labelBuf.WriteString(pLabel)
		paramInfos = append(paramInfos, ParameterInformation{
			Label:         pLabel,
			Documentation: "",
		})

		paramNames = append(paramNames, field.Name)
	}

	labelBuf.WriteByte(')')

	doc := ""
	if structInfo.Origin != nil {
		doc = structInfo.Origin.DocComment
	}

	return SignatureInformation{
		Label:         labelBuf.String(),
		Documentation: doc,
		Parameters:    paramInfos,
	}, paramNames, true
}

func buildVariantCtorSignature(variant *sema.VariantInfo) (SignatureInformation, []string, bool) {
	paramInfos := make([]ParameterInformation, 0, len(variant.Fields))
	paramNames := make([]string, 0, len(variant.Fields))

	var labelBuf strings.Builder

	labelBuf.WriteString(variant.Name)
	labelBuf.WriteByte('(')

	for idx, field := range variant.Fields {
		if idx > 0 {
			labelBuf.WriteString(", ")
		}

		pLabel := formatParamInfoLabel(field)
		labelBuf.WriteString(pLabel)
		paramInfos = append(paramInfos, ParameterInformation{
			Label:         pLabel,
			Documentation: "",
		})

		paramNames = append(paramNames, field.Name)
	}

	labelBuf.WriteByte(')')

	return SignatureInformation{
		Label:         labelBuf.String(),
		Documentation: "",
		Parameters:    paramInfos,
	}, paramNames, true
}

func formatParamInfoLabel(param *sema.ParamInfo) string {
	prefix := ""
	if param.OmitLabel {
		prefix = "_ "
	}

	if param.Type == nil {
		return prefix + param.Name
	}

	return prefix + param.Name + ": " + param.Type.String()
}

func selectActiveParamIndex(paramNames []string, commaCount int, activeLabel string) int {
	if len(paramNames) == 0 {
		return 0
	}

	if activeLabel != "" {
		for idx, name := range paramNames {
			if name == activeLabel {
				return idx
			}
		}
	}

	if commaCount < 0 {
		return 0
	}

	return min(commaCount, len(paramNames)-1)
}

func emptySignatureInfo() SignatureInformation {
	return SignatureInformation{
		Label:         "",
		Documentation: "",
		Parameters:    nil,
	}
}

func computeInlayHints(snap *DocSnapshot, reqRange Range) []InlayHint {
	entry := entryModuleWithInfo(snap)
	if entry == nil || snap.AST == nil || snap.SrcFile == nil {
		return nil
	}

	var hints []InlayHint

	ast.Walk(snap.AST, func(node ast.Node) bool {
		if hint, ok := extractDeclInlayHint(snap.FileSet, entry.Info, node, reqRange); ok {
			hints = append(hints, hint)
		}

		if callExpr, ok := node.(*ast.CallExpr); ok {
			hints = append(hints, extractCallArgInlayHints(snap.FileSet, entry.Info, callExpr, reqRange)...)
		}

		return true
	})

	return hints
}

func extractDeclInlayHint(
	fileSet *source.FileSet,
	info *sema.TypeInfo,
	node ast.Node,
	reqRange Range,
) (InlayHint, bool) {
	nameSpan, sym, ok := declNodeBindingInfo(info, node)
	if !ok || sym == nil || sym.Type == nil || sym.Type.IsInvalid() {
		return emptyInlayHint(), false
	}

	_, rng, valid := spanToLSPRange(fileSet, nameSpan)
	if !valid || !rangesOverlap(rng, reqRange) {
		return emptyInlayHint(), false
	}

	return InlayHint{
		Position:     rng.End,
		Label:        ": " + sym.Type.String(),
		Kind:         lspInlayKindType,
		PaddingLeft:  false,
		PaddingRight: false,
	}, true
}

func declNodeBindingInfo(info *sema.TypeInfo, node ast.Node) (source.Span, *sema.Symbol, bool) {
	switch typed := node.(type) {
	case *ast.VarDecl:
		return typed.Name.Span, info.Defs[typed], typed.Type == nil
	case *ast.ConstDecl:
		return typed.Name.Span, info.Defs[typed], typed.Type == nil
	case *ast.ForInStmt:
		return typed.Binding.Span, info.Defs[typed], true
	default:
		return zeroSpan(), nil, false
	}
}

func extractCallArgInlayHints(
	fileSet *source.FileSet,
	info *sema.TypeInfo,
	callExpr *ast.CallExpr,
	reqRange Range,
) []InlayHint {
	params := callTargetParams(info.Calls[callExpr])
	if len(params) == 0 {
		return nil
	}

	var hints []InlayHint

	for idx, arg := range callExpr.Args {
		if idx >= len(params) {
			break
		}

		if hint, ok := buildArgInlayHint(fileSet, arg, params[idx].Name, reqRange); ok {
			hints = append(hints, hint)
		}
	}

	return hints
}

func callTargetParams(callInfo *sema.CallInfo) []*sema.ParamInfo {
	if callInfo == nil || callInfo.Target == nil || callInfo.Target.Type == nil || callInfo.Target.Type.Func == nil {
		return nil
	}

	params := callInfo.Target.Type.Func.Params
	if callInfo.Receiver != nil && methodHasSelfReceiver(callInfo.Target) && len(params) > 0 {
		return params[1:]
	}

	return params
}

func buildArgInlayHint(
	fileSet *source.FileSet,
	arg *ast.CallArg,
	paramName string,
	reqRange Range,
) (InlayHint, bool) {
	if arg.Label != nil || arg.Value == nil || paramName == "" {
		return emptyInlayHint(), false
	}

	if ident, isIdent := arg.Value.(*ast.IdentExpr); isIdent && ident.Name == paramName {
		return emptyInlayHint(), false
	}

	_, rng, ok := spanToLSPRange(fileSet, arg.Value.Span())
	if !ok || !rangesOverlap(rng, reqRange) {
		return emptyInlayHint(), false
	}

	return InlayHint{
		Position:     rng.Start,
		Label:        paramName + ":",
		Kind:         lspInlayKindParameter,
		PaddingLeft:  false,
		PaddingRight: true,
	}, true
}

func emptyInlayHint() InlayHint {
	return InlayHint{
		Position:     Position{Line: 0, Character: 0},
		Label:        "",
		Kind:         0,
		PaddingLeft:  false,
		PaddingRight: false,
	}
}
