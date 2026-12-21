package ast

import (
	"fmt"
	"strings"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	diagCodeMissingIntSuffix    = "E0201"
	diagCodeUnknownIntSuffix    = "E0202"
	diagCodeMalformedIntLiteral = "E0203"
	diagCodeIntLiteralOverflow  = "E0204"
	diagCodeInvalidEscape       = "E0205"
	diagCodeInvalidAssignTarget = "E0206"
	diagCodeForPostBinding      = "E0207"
	diagCodeLoopControlOutside  = "E0208"
	diagCodeLocalPublicModifier = "E0209"
	diagCodeMaxNestingDepth     = "E0210"

	maxLowerDepth = 256
)

// Lower converts a lossless CST into a typed AST while validating literals
// and syntax-level invariants. Diagnostics are appended to bag when non-nil.
// Returned Go errors represent structural misuse (such as a nil tree or invalid spans).
func Lower(tree *cst.Tree, bag *diag.Bag) (*File, error) {
	if tree == nil {
		return nil, ErrNilTree
	}

	srcFile := tree.File()
	if srcFile == nil {
		return nil, ErrNoSourceFile
	}

	root, ok := tree.SourceFile()
	if !ok {
		return nil, ErrInvalidRoot
	}

	state := &lowerer{
		file:          srcFile,
		bag:           bag,
		loopDepth:     0,
		depth:         0,
		depthReported: false,
		err:           nil,
	}

	astFile := state.lowerSourceFile(root)

	if state.err != nil {
		return nil, state.err
	}

	return astFile, nil
}

type lowerer struct {
	file          *source.File
	bag           *diag.Bag
	loopDepth     int
	depth         int
	depthReported bool
	err           error
}

func (lower *lowerer) enterDepth(node *cst.Node) bool {
	lower.depth++
	if lower.depth <= maxLowerDepth {
		return true
	}

	if !lower.depthReported {
		lower.depthReported = true
		lower.reportError(
			diagCodeMaxNestingDepth,
			"maximum AST nesting depth exceeded",
			"nesting exceeds limit",
			"simplify deeply nested expressions, statements, or types",
			trimmedNodeSpan(node),
		)
	}

	return false
}

func (lower *lowerer) leaveDepth() {
	lower.depth--
}

type bindingParts struct {
	base     Base
	isPublic bool
	name     Ident
	declType TypeExpr
	initExpr Expr
}

func (lower *lowerer) addDiagnostic(diagnostic diag.Diagnostic) {
	if lower.bag == nil {
		return
	}

	lower.bag.Add(diagnostic)
}

func (lower *lowerer) reportError(code, message, label, help string, span source.Span) {
	diagnostic := diag.New(diag.SeverityError, message).
		WithCode(code).
		WithPrimaryLabel(span, label)

	if help != "" {
		diagnostic = diagnostic.WithHelp(help)
	}

	lower.addDiagnostic(diagnostic)
}

func (lower *lowerer) tokenText(tok *cst.Token) string {
	if tok == nil {
		return ""
	}

	text, err := tok.Text(lower.file)
	if err != nil {
		if lower.err == nil {
			lower.err = fmt.Errorf("read token text: %w", err)
		}

		return ""
	}

	return text
}

func (lower *lowerer) lowerIdent(tok *cst.Token, present bool) Ident {
	if !present || tok == nil {
		return Ident{
			Name: "",
			Span: zeroSpan(),
		}
	}

	return Ident{
		Name: lower.tokenText(tok),
		Span: tok.Span(),
	}
}

func (lower *lowerer) lowerPath(pathNode cst.Path, present bool) Path {
	if !present || pathNode.Syntax() == nil {
		return Path{
			Segments: nil,
			Span:     zeroSpan(),
		}
	}

	tokens := pathNode.Segments()
	segments := make([]Ident, 0, len(tokens))

	for _, tok := range tokens {
		segments = append(segments, lower.lowerIdent(tok, true))
	}

	return Path{
		Segments: segments,
		Span:     trimmedNodeSpan(pathNode.Syntax()),
	}
}

func (lower *lowerer) lowerSourceFile(srcFile cst.SourceFile) *File {
	childNodes := srcFile.Syntax().ChildNodes()
	decls := make([]Decl, 0, len(childNodes))

	for _, child := range childNodes {
		decls = append(decls, lower.lowerTopLevelDecl(child))
	}

	return &File{
		Base:   newBase(srcFile.Span(), srcFile.Syntax()),
		FileID: lower.file.ID(),
		Decls:  decls,
	}
}

func (lower *lowerer) lowerTopLevelDecl(node *cst.Node) Decl {
	if decl, ok := cst.AsImportDecl(node); ok {
		return lower.lowerImportDecl(decl)
	}

	if decl, ok := cst.AsFunctionDecl(node); ok {
		return lower.lowerFunctionDecl(decl)
	}

	if decl, ok := cst.AsTypeDecl(node); ok {
		return lower.lowerTypeDecl(decl)
	}

	if decl, ok := cst.AsVarDecl(node); ok {
		return lower.lowerVarDecl(decl, false)
	}

	if decl, ok := cst.AsConstDecl(node); ok {
		return lower.lowerConstDecl(decl, false)
	}

	if decl, ok := lower.lowerItemTopLevelDecl(node); ok {
		return decl
	}

	return &BadDecl{Base: newBase(trimmedNodeSpan(node), node)}
}

func (lower *lowerer) lowerItemTopLevelDecl(node *cst.Node) (Decl, bool) {
	kind := node.Kind()

	if kind == cst.NodeImportAsmDecl {
		return lower.lowerImportAsmDecl(node), true
	}

	if kind == cst.NodeTraitDecl {
		return lower.lowerTraitDecl(node), true
	}

	if kind == cst.NodeImplementDecl {
		return lower.lowerImplementDecl(node), true
	}

	if kind == cst.NodeStaticIfDecl {
		return lower.lowerStaticIfDecl(node), true
	}

	if kind == cst.NodeStaticSwitchDecl {
		return lower.lowerStaticSwitchDecl(node), true
	}

	if kind == cst.NodeStaticForDecl {
		return lower.lowerStaticForDecl(node), true
	}

	if kind == cst.NodeMacroDecl {
		return lower.lowerMacroDecl(node), true
	}

	if kind == cst.NodeMacroCallDecl {
		return lower.lowerMacroCallDecl(node), true
	}

	if kind == cst.NodeAssocTypeDecl {
		return lower.lowerAssocTypeDecl(node), true
	}

	return nil, false
}

func (lower *lowerer) lowerImportDecl(decl cst.ImportDecl) *ImportDecl {
	_, isPublic := decl.Syntax().FirstToken(lexer.TokenKeywordPublic)
	_, isPackage := decl.Syntax().FirstToken(lexer.TokenKeywordPackage)
	pathNode, hasPath := decl.Path()

	var alias *Ident

	if aliasTok, hasAlias := decl.Alias(); hasAlias {
		ident := lower.lowerIdent(aliasTok, true)
		alias = &ident
	}

	var items []*ImportItem

	if listNode, hasList := decl.ImportList(); hasList {
		items = lower.lowerImportList(listNode)
	}

	return &ImportDecl{
		Base:           newBase(trimmedNodeSpan(decl.Syntax()), decl.Syntax()),
		Public:         isPublic,
		PackageVisible: isPackage,
		Path:           lower.lowerPath(pathNode, hasPath),
		Alias:          alias,
		Items:          items,
	}
}

func (lower *lowerer) lowerImportList(listNode *cst.Node) []*ImportItem {
	var items []*ImportItem

	for _, child := range listNode.ChildNodes() {
		if child.Kind() != cst.NodeImportItem {
			continue
		}

		items = append(items, lower.lowerImportItem(child))
	}

	return items
}

func (lower *lowerer) lowerImportItem(child *cst.Node) *ImportItem {
	nameTok, aliasTok := extractImportItemTokens(child)

	var alias *Ident

	if aliasTok != nil {
		ident := lower.lowerIdent(aliasTok, true)
		alias = &ident
	}

	return &ImportItem{
		Base:  newBase(trimmedNodeSpan(child), child),
		Name:  lower.lowerIdent(nameTok, nameTok != nil),
		Alias: alias,
	}
}

func extractImportItemTokens(child *cst.Node) (*cst.Token, *cst.Token) {
	var (
		nameTok  *cst.Token
		aliasTok *cst.Token
		seenAs   bool
	)

	for _, elem := range child.NonTriviaChildren() {
		tok, ok := elem.AsToken()
		if !ok {
			continue
		}

		if tok.Kind() == lexer.TokenKeywordAs {
			seenAs = true

			continue
		}

		if tok.Kind() != lexer.TokenIdent && tok.Kind() != lexer.TokenKeywordMacro {
			continue
		}

		if !seenAs && nameTok == nil {
			nameTok = tok
		} else if seenAs && aliasTok == nil {
			aliasTok = tok
		}
	}

	return nameTok, aliasTok
}

func (lower *lowerer) lowerFunctionDecl(decl cst.FunctionDecl) *FunctionDecl {
	_, isPublic := decl.PublicToken()
	_, isPackage := decl.Syntax().FirstToken(lexer.TokenKeywordPackage)
	_, isConst := decl.Syntax().FirstToken(lexer.TokenKeywordConst)
	_, isExtern := decl.Syntax().FirstToken(lexer.TokenKeywordExtern)
	externABI := ""

	if isExtern {
		if abiTok, hasABI := decl.Syntax().FirstToken(lexer.TokenString); hasABI {
			if lit, ok := lower.lowerStringLit(abiTok, decl.Syntax()).(*StringLit); ok {
				externABI = string(lit.Value)
			}
		}
	}

	nameTok, hasName := decl.Name()
	typeParamList, hasTypeParams := decl.TypeParams()
	paramList, hasParams := decl.Params()
	isVariadic := false

	if hasParams {
		_, isVariadic = paramList.Syntax().FirstToken(lexer.TokenDotDotDot)
	}

	var returnType TypeExpr

	if retClause, hasRet := decl.ReturnType(); hasRet {
		if retTypeNode, hasRetType := retClause.Type(); hasRetType {
			returnType = lower.lowerType(retTypeNode)
		} else {
			returnType = &BadType{Base: newBase(trimmedNodeSpan(retClause.Syntax()), retClause.Syntax())}
		}
	}

	var body *BlockStmt

	if bodyNode, hasBody := decl.Body(); hasBody {
		savedDepth := lower.loopDepth
		lower.loopDepth = 0
		body = lower.lowerBlock(bodyNode)
		lower.loopDepth = savedDepth
	}

	return &FunctionDecl{
		Base:           newBase(trimmedNodeSpan(decl.Syntax()), decl.Syntax()),
		Attributes:     lower.lowerAttributes(decl.Syntax()),
		Public:         isPublic,
		PackageVisible: isPackage,
		IsConst:        isConst,
		ExternABI:  externABI,
		IsVariadic: isVariadic,
		Name:       lower.lowerIdent(nameTok, hasName),
		TypeParams: lower.lowerTypeParamList(typeParamList, hasTypeParams),
		Params:     lower.lowerParamList(paramList, hasParams),
		ReturnType: returnType,
		Where:      lower.lowerWhereClause(decl.Syntax()),
		Body:       body,
	}
}

func (lower *lowerer) lowerTypeParamList(list cst.TypeParamList, present bool) []*TypeParam {
	if !present {
		return nil
	}

	cstParams := list.Params()
	if len(cstParams) == 0 {
		return nil
	}

	params := make([]*TypeParam, 0, len(cstParams))

	for _, cstParam := range cstParams {
		_, isConst := cstParam.Syntax().FirstToken(lexer.TokenKeywordConst)
		nameTok, hasName := cstParam.Name()

		var (
			constType   TypeExpr
			defaultType TypeExpr
		)

		if isConst {
			for _, child := range cstParam.Syntax().ChildNodes() {
				if child.Kind().IsType() {
					constType = lower.lowerType(child)

					break
				}
			}

			if constType == nil {
				constType = &BadType{Base: newBase(trimmedNodeSpan(cstParam.Syntax()), cstParam.Syntax())}
			}
		} else {
			for _, child := range cstParam.Syntax().ChildNodes() {
				if child.Kind().IsType() {
					defaultType = lower.lowerType(child)

					break
				}
			}
		}

		params = append(params, &TypeParam{
			Base:      newBase(trimmedNodeSpan(cstParam.Syntax()), cstParam.Syntax()),
			IsConst:   isConst,
			Name:      lower.lowerIdent(nameTok, hasName),
			ConstType: constType,
			Default:   defaultType,
		})
	}

	return params
}

func (lower *lowerer) lowerParamList(list cst.ParamList, present bool) []*Param {
	if !present {
		return nil
	}

	cstParams := list.Params()
	if len(cstParams) == 0 {
		return nil
	}

	params := make([]*Param, 0, len(cstParams))

	for _, cstParam := range cstParams {
		_, omitLabel := cstParam.OmitLabelToken()
		nameTok, hasName := cstParam.Name()

		var paramType TypeExpr

		if typeNode, hasType := cstParam.Type(); hasType {
			paramType = lower.lowerType(typeNode)
		} else {
			paramType = &BadType{Base: newBase(trimmedNodeSpan(cstParam.Syntax()), cstParam.Syntax())}
		}

		params = append(params, &Param{
			Base:      newBase(trimmedNodeSpan(cstParam.Syntax()), cstParam.Syntax()),
			OmitLabel: omitLabel,
			Name:      lower.lowerIdent(nameTok, hasName),
			Type:      paramType,
		})
	}

	return params
}

func (lower *lowerer) lowerTypeDecl(decl cst.TypeDecl) *TypeDecl {
	_, isPublic := decl.PublicToken()
	_, isPackage := decl.Syntax().FirstToken(lexer.TokenKeywordPackage)
	nameTok, hasName := decl.Name()
	typeParamList, hasTypeParams := decl.TypeParams()

	var body TypeExpr

	if bodyNode, hasBody := decl.Body(); hasBody {
		body = lower.lowerType(bodyNode)
	} else {
		body = &BadType{Base: newBase(trimmedNodeSpan(decl.Syntax()), decl.Syntax())}
	}

	return &TypeDecl{
		Base:           newBase(trimmedNodeSpan(decl.Syntax()), decl.Syntax()),
		Attributes:     lower.lowerAttributes(decl.Syntax()),
		Public:         isPublic,
		PackageVisible: isPackage,
		Name:           lower.lowerIdent(nameTok, hasName),
		TypeParams:     lower.lowerTypeParamList(typeParamList, hasTypeParams),
		Body:           body,
	}
}

func (lower *lowerer) lowerVarDecl(decl cst.VarDecl, inBlock bool) *VarDecl {
	return lower.buildVarDecl(decl, inBlock)
}

func (lower *lowerer) buildVarDecl(decl cst.VarDecl, inBlock bool) *VarDecl {
	pubTok, isPublic := decl.PublicToken()
	nameTok, hasName := decl.Name()
	typeNode, hasType := decl.Type()
	valNode, hasVal := decl.Value()
	_, hasEqual := decl.EqualToken()

	parts := lower.lowerBindingParts(
		decl.Syntax(), "var", inBlock, pubTok, isPublic, nameTok, hasName, typeNode, hasType, valNode, hasVal, hasEqual,
	)

	return &VarDecl{
		Base:           parts.base,
		Attributes:     lower.lowerAttributes(decl.Syntax()),
		Public:         parts.isPublic,
		PackageVisible: hasToken(decl.Syntax(), lexer.TokenKeywordPackage),
		MetaName:       hasToken(decl.Syntax(), lexer.TokenDollar),
		Name:           parts.name,
		BindingPattern: lower.extractBindingPattern(decl.Syntax()),
		Type:           parts.declType,
		Init:           parts.initExpr,
	}
}

func (lower *lowerer) lowerConstDecl(decl cst.ConstDecl, inBlock bool) *ConstDecl {
	pubTok, isPublic := decl.PublicToken()
	nameTok, hasName := decl.Name()
	typeNode, hasType := decl.Type()
	valNode, hasVal := decl.Value()
	_, hasEqual := decl.EqualToken()

	parts := lower.lowerBindingParts(
		decl.Syntax(), "const", inBlock, pubTok, isPublic, nameTok, hasName, typeNode, hasType, valNode, hasVal, hasEqual,
	)

	return &ConstDecl{
		Base:           parts.base,
		Attributes:     lower.lowerAttributes(decl.Syntax()),
		Public:         parts.isPublic,
		PackageVisible: hasToken(decl.Syntax(), lexer.TokenKeywordPackage),
		MetaName:       hasToken(decl.Syntax(), lexer.TokenDollar),
		Name:           parts.name,
		BindingPattern: lower.extractBindingPattern(decl.Syntax()),
		Type:           parts.declType,
		Init:           parts.initExpr,
	}
}

func hasToken(node *cst.Node, kind lexer.TokenKind) bool {
	_, found := node.FirstToken(kind)

	return found
}

func (lower *lowerer) extractBindingPattern(node *cst.Node) *Pattern {
	patNode, hasPat := node.FirstChildNode(cst.NodeTuplePattern)
	if !hasPat {
		return nil
	}

	return lower.lowerTuplePattern(patNode, patNode, trimmedNodeSpan(patNode))
}

func (lower *lowerer) lowerBindingParts(
	syntax *cst.Node,
	keyword string,
	inBlock bool,
	pubTok *cst.Token,
	isPublic bool,
	nameTok *cst.Token,
	hasName bool,
	typeNode *cst.Node,
	hasType bool,
	valNode *cst.Node,
	hasVal bool,
	hasEqual bool,
) bindingParts {
	if inBlock && isPublic {
		lower.reportError(
			diagCodeLocalPublicModifier,
			fmt.Sprintf("`public` modifier is not allowed on local `%s` declarations", keyword),
			"unexpected `public` modifier inside block",
			fmt.Sprintf("remove `public` from the local `%s` declaration", keyword),
			pubTok.Span(),
		)
	}

	var declType TypeExpr
	if hasType {
		declType = lower.lowerType(typeNode)
	}

	var initExpr Expr

	if hasVal {
		initExpr = lower.lowerExpr(valNode)
	} else if hasEqual {
		initExpr = &BadExpr{Base: newBase(trimmedNodeSpan(syntax), syntax)}
	}

	return bindingParts{
		base:     newBase(trimmedNodeSpan(syntax), syntax),
		isPublic: isPublic,
		name:     lower.lowerIdent(nameTok, hasName),
		declType: declType,
		initExpr: initExpr,
	}
}

func (lower *lowerer) lowerType(node *cst.Node) TypeExpr {
	if node == nil {
		return &BadType{Base: newBase(zeroSpan(), nil)}
	}

	if !lower.enterDepth(node) {
		lower.leaveDepth()

		return &BadType{Base: newBase(trimmedNodeSpan(node), node)}
	}

	defer lower.leaveDepth()

	if typ := lower.lowerPrimaryType(node); typ != nil {
		return typ
	}

	return lower.lowerSecondaryType(node)
}

func (lower *lowerer) lowerPrimaryType(node *cst.Node) TypeExpr {
	if named, ok := cst.AsNamedType(node); ok {
		return lower.lowerNamedType(named)
	}

	if sliceType, ok := cst.AsSliceType(node); ok {
		return lower.lowerSliceType(sliceType)
	}

	if structType, ok := cst.AsStructType(node); ok {
		return lower.lowerStructType(structType)
	}

	if node.Kind() == cst.NodeEnumType {
		return lower.lowerEnumType(node)
	}

	if node.Kind() == cst.NodeArrayType {
		return lower.lowerArrayType(node)
	}

	return nil
}

func (lower *lowerer) lowerSecondaryType(node *cst.Node) TypeExpr {
	kind := node.Kind()

	if kind == cst.NodePointerType {
		return lower.lowerPointerType(node)
	}

	if kind == cst.NodeMultiPointerType {
		return lower.lowerMultiPointerType(node)
	}

	if kind == cst.NodeDynTraitType {
		return lower.lowerDynTraitType(node)
	}

	if kind == cst.NodeConstArgType {
		return lower.lowerConstArgType(node)
	}

	if kind == cst.NodeFuncType {
		return lower.lowerFuncType(node)
	}

	if kind == cst.NodeTupleType {
		return lower.lowerTupleType(node)
	}

	if kind == cst.NodeCapturingType {
		return lower.lowerCapturingType(node)
	}

	return &BadType{Base: newBase(trimmedNodeSpan(node), node)}
}

func (lower *lowerer) lowerNamedType(named cst.NamedType) *NamedType {
	pathNode, hasPath := named.Path()
	typeArgList, hasTypeArgs := named.TypeArgs()
	typeArgs, assocBindings := lower.lowerTypeArgListWithAssoc(typeArgList, hasTypeArgs)

	return &NamedType{
		Base:          newBase(trimmedNodeSpan(named.Syntax()), named.Syntax()),
		Path:          lower.lowerPath(pathNode, hasPath),
		TypeArgs:      typeArgs,
		AssocBindings: assocBindings,
	}
}

func (lower *lowerer) lowerTypeArgList(list cst.TypeArgList, present bool) []TypeExpr {
	if !present {
		return nil
	}

	cstTypes := list.Types()
	if len(cstTypes) == 0 {
		return nil
	}

	types := make([]TypeExpr, 0, len(cstTypes))

	for _, typeNode := range cstTypes {
		types = append(types, lower.lowerType(typeNode))
	}

	return types
}

func (lower *lowerer) lowerSliceType(sliceType cst.SliceType) *SliceType {
	_, isConst := sliceType.ConstToken()

	var elem TypeExpr

	if elemNode, hasElem := sliceType.ElementType(); hasElem {
		elem = lower.lowerType(elemNode)
	} else {
		elem = &BadType{Base: newBase(trimmedNodeSpan(sliceType.Syntax()), sliceType.Syntax())}
	}

	return &SliceType{
		Base:  newBase(trimmedNodeSpan(sliceType.Syntax()), sliceType.Syntax()),
		Const: isConst,
		Elem:  elem,
	}
}

func (lower *lowerer) lowerStructType(structType cst.StructType) *StructType {
	cstFields := structType.Fields()
	fields := make([]*FieldDecl, 0, len(cstFields))

	for _, cstField := range cstFields {
		_, isPublic := cstField.PublicToken()
		_, isPackage := cstField.Syntax().FirstToken(lexer.TokenKeywordPackage)
		nameTok, hasName := cstField.Name()

		var fieldType TypeExpr

		if typeNode, hasType := cstField.Type(); hasType {
			fieldType = lower.lowerType(typeNode)
		} else {
			fieldType = &BadType{Base: newBase(trimmedNodeSpan(cstField.Syntax()), cstField.Syntax())}
		}

		fields = append(fields, &FieldDecl{
			Base:           newBase(trimmedNodeSpan(cstField.Syntax()), cstField.Syntax()),
			Public:         isPublic,
			PackageVisible: isPackage,
			Name:           lower.lowerIdent(nameTok, hasName),
			Type:           fieldType,
		})
	}

	return &StructType{
		Base:   newBase(trimmedNodeSpan(structType.Syntax()), structType.Syntax()),
		Fields: fields,
	}
}

func (lower *lowerer) lowerBlock(block cst.Block) *BlockStmt {
	childNodes := block.Syntax().ChildNodes()
	stmts := make([]Stmt, 0, len(childNodes))

	for _, child := range childNodes {
		stmts = append(stmts, lower.lowerStmt(child))
	}

	return &BlockStmt{
		Base:  newBase(trimmedNodeSpan(block.Syntax()), block.Syntax()),
		Stmts: stmts,
	}
}

func (lower *lowerer) lowerStmt(node *cst.Node) Stmt {
	if node == nil {
		return &BadStmt{Base: newBase(zeroSpan(), nil)}
	}

	if !lower.enterDepth(node) {
		lower.leaveDepth()

		return &BadStmt{Base: newBase(trimmedNodeSpan(node), node)}
	}

	defer lower.leaveDepth()

	if stmt, ok := lower.lowerBindingOrBlockStmt(node); ok {
		return stmt
	}

	if stmt, ok := lower.lowerControlStmt(node); ok {
		return stmt
	}

	return lower.lowerSimpleOrBadStmt(node)
}

func (lower *lowerer) lowerBindingOrBlockStmt(node *cst.Node) (Stmt, bool) {
	if block, ok := cst.AsBlock(node); ok {
		return lower.lowerBlock(block), true
	}

	if decl, ok := cst.AsVarDecl(node); ok {
		return lower.lowerVarDecl(decl, true), true
	}

	if decl, ok := cst.AsConstDecl(node); ok {
		return lower.lowerConstDecl(decl, true), true
	}

	return nil, false
}

func (lower *lowerer) lowerControlStmt(node *cst.Node) (Stmt, bool) {
	if stmt, ok := cst.AsReturnStmt(node); ok {
		return lower.lowerReturnStmt(stmt), true
	}

	if stmt, ok := cst.AsIfStmt(node); ok {
		return lower.lowerIfStmt(stmt), true
	}

	if stmt, ok := cst.AsForStmt(node); ok {
		return lower.lowerForStmt(stmt), true
	}

	if stmt, ok := cst.AsBreakStmt(node); ok {
		return lower.lowerBreakStmt(stmt), true
	}

	if stmt, ok := cst.AsContinueStmt(node); ok {
		return lower.lowerContinueStmt(stmt), true
	}

	return lower.lowerExtendedControlStmt(node)
}

func (lower *lowerer) lowerExtendedControlStmt(node *cst.Node) (Stmt, bool) {
	kind := node.Kind()

	if kind == cst.NodeForInStmt {
		return lower.lowerForInStmt(node), true
	}

	if kind == cst.NodeWhileLetStmt {
		return lower.lowerWhileLetStmt(node), true
	}

	if kind == cst.NodeDeferStmt {
		return lower.lowerDeferStmt(node), true
	}

	if kind == cst.NodeSwitchStmt {
		return lower.lowerSwitchStmt(node), true
	}

	if kind == cst.NodeMetaVarStmt {
		return lower.lowerMetaVarStmt(node), true
	}

	if kind == cst.NodeStaticIfStmt {
		return lower.lowerStaticIfStmt(node), true
	}

	if kind == cst.NodeStaticForStmt {
		return lower.lowerStaticForStmt(node), true
	}

	if kind == cst.NodeStaticSwitchStmt {
		return lower.lowerStaticSwitchStmt(node), true
	}

	return nil, false
}

func (lower *lowerer) lowerSimpleOrBadStmt(node *cst.Node) Stmt {
	if stmt, ok := cst.AsAssignStmt(node); ok {
		return lower.lowerAssignStmt(stmt)
	}

	if stmt, ok := cst.AsIncDecStmt(node); ok {
		return lower.lowerIncDecStmt(stmt)
	}

	if stmt, ok := cst.AsExprStmt(node); ok {
		return lower.lowerExprStmt(stmt)
	}

	return &BadStmt{Base: newBase(trimmedNodeSpan(node), node)}
}

func (lower *lowerer) lowerReturnStmt(stmt cst.ReturnStmt) *ReturnStmt {
	var value Expr

	if valNode, hasVal := stmt.Value(); hasVal {
		value = lower.lowerExpr(valNode)
	}

	return &ReturnStmt{
		Base:  newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax()),
		Value: value,
	}
}

func (lower *lowerer) lowerIfStmt(stmt cst.IfStmt) *IfStmt {
	var pat *Pattern
	if patNode, hasPat := stmt.Syntax().FirstChildNode(cst.NodePattern); hasPat {
		pat = lower.lowerPattern(patNode)
	}

	var cond Expr

	if condNode, hasCond := stmt.Condition(); hasCond {
		cond = lower.lowerExpr(condNode)
	} else {
		cond = &BadExpr{Base: newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax())}
	}

	var thenBlock *BlockStmt

	if blockNode, hasBlock := stmt.ThenBranch(); hasBlock {
		thenBlock = lower.lowerBlock(blockNode)
	}

	var elseStmt Stmt

	if elseClause, hasElse := stmt.ElseClause(); hasElse {
		elseStmt = lower.lowerElseClause(elseClause)
	}

	return &IfStmt{
		Base:    newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax()),
		Pattern: pat,
		Cond:    cond,
		Then:    thenBlock,
		Else:    elseStmt,
	}
}

func (lower *lowerer) lowerElseClause(clause cst.ElseClause) Stmt {
	if blockNode, hasBlock := clause.Block(); hasBlock {
		return lower.lowerBlock(blockNode)
	}

	if elseIfNode, hasElseIf := clause.ElseIf(); hasElseIf {
		return lower.lowerIfStmt(elseIfNode)
	}

	return &BadStmt{Base: newBase(trimmedNodeSpan(clause.Syntax()), clause.Syntax())}
}

func (lower *lowerer) lowerForStmt(stmt cst.ForStmt) *ForStmt {
	var initStmt Stmt

	if initClause, hasInit := stmt.Init(); hasInit {
		if innerStmt, hasStmt := initClause.Stmt(); hasStmt {
			initStmt = lower.lowerStmt(innerStmt)
		} else {
			initStmt = &BadStmt{Base: newBase(trimmedNodeSpan(initClause.Syntax()), initClause.Syntax())}
		}
	}

	var condExpr Expr

	if condClause, hasCond := stmt.Cond(); hasCond {
		if innerExpr, hasExpr := condClause.Expr(); hasExpr {
			condExpr = lower.lowerExpr(innerExpr)
		} else {
			condExpr = &BadExpr{Base: newBase(trimmedNodeSpan(condClause.Syntax()), condClause.Syntax())}
		}
	}

	var postStmt Stmt

	if postClause, hasPost := stmt.Post(); hasPost {
		postStmt = lower.lowerForPost(postClause)
	}

	var body *BlockStmt

	if bodyNode, hasBody := stmt.Body(); hasBody {
		lower.loopDepth++
		body = lower.lowerBlock(bodyNode)
		lower.loopDepth--
	}

	var label *Ident

	if labelTok, hasLabel := stmt.Syntax().FirstToken(lexer.TokenIdent); hasLabel {
		ident := lower.lowerIdent(labelTok, true)
		label = &ident
	}

	return &ForStmt{
		Base:  newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax()),
		Label: label,
		Init:  initStmt,
		Cond:  condExpr,
		Post:  postStmt,
		Body:  body,
	}
}

func (lower *lowerer) lowerForPost(postClause cst.ForPost) Stmt {
	innerStmt, hasStmt := postClause.Stmt()
	if !hasStmt {
		return &BadStmt{Base: newBase(trimmedNodeSpan(postClause.Syntax()), postClause.Syntax())}
	}

	postStmt := lower.lowerStmt(innerStmt)
	switch postStmt.(type) {
	case *VarDecl, *ConstDecl:
		lower.reportError(
			diagCodeForPostBinding,
			"binding declaration is not allowed in `for` post clause",
			"cannot declare a new binding here",
			"use an assignment or increment/decrement statement instead",
			postStmt.Span(),
		)
	}

	return postStmt
}

func (lower *lowerer) lowerBreakStmt(stmt cst.BreakStmt) *BreakStmt {
	span := trimmedNodeSpan(stmt.Syntax())
	if lower.loopDepth == 0 {
		lower.reportError(
			diagCodeLoopControlOutside,
			"`break` statement outside of a loop",
			"`break` must appear inside a loop or labeled block",
			"move `break` inside a loop or labeled block, or remove it",
			span,
		)
	}

	_, explicitLabel := stmt.Syntax().FirstToken(lexer.TokenColon)

	var label *Ident

	if labelTok, hasLabel := stmt.Syntax().FirstToken(lexer.TokenIdent); hasLabel {
		ident := lower.lowerIdent(labelTok, true)
		label = &ident
	}

	var val Expr

	for _, child := range stmt.Syntax().ChildNodes() {
		if child.Kind().IsExpr() {
			val = lower.lowerExpr(child)

			break
		}
	}

	return &BreakStmt{
		Base:          newBase(span, stmt.Syntax()),
		Label:         label,
		ExplicitLabel: explicitLabel,
		Value:         val,
	}
}

func (lower *lowerer) lowerContinueStmt(stmt cst.ContinueStmt) *ContinueStmt {
	span := trimmedNodeSpan(stmt.Syntax())
	if lower.loopDepth == 0 {
		lower.reportError(
			diagCodeLoopControlOutside,
			"`continue` statement outside of a loop",
			"`continue` must appear inside a `for` loop",
			"move `continue` inside a `for` loop or remove it",
			span,
		)
	}

	var label *Ident

	if labelTok, hasLabel := stmt.Syntax().FirstToken(lexer.TokenIdent); hasLabel {
		ident := lower.lowerIdent(labelTok, true)
		label = &ident
	}

	return &ContinueStmt{
		Base:  newBase(span, stmt.Syntax()),
		Label: label,
	}
}

func (lower *lowerer) lowerAssignStmt(stmt cst.AssignStmt) *AssignStmt {
	var target Expr

	if targetNode, hasTarget := stmt.Target(); hasTarget {
		target = lower.lowerExpr(targetNode)
		lower.validateAssignableTarget(target, "assignment")
	} else {
		target = &BadExpr{Base: newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax())}
	}

	assignOp := AssignInvalid
	opSpan := zeroSpan()

	if opTok, hasOp := stmt.Operator(); hasOp {
		opSpan = opTok.Span()

		if parsedOp, ok := assignOpFromToken(opTok.Kind()); ok {
			assignOp = parsedOp
		}
	}

	var value Expr

	if valNode, hasVal := stmt.Value(); hasVal {
		value = lower.lowerExpr(valNode)
	} else {
		value = &BadExpr{Base: newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax())}
	}

	return &AssignStmt{
		Base:   newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax()),
		Target: target,
		Op:     assignOp,
		OpSpan: opSpan,
		Value:  value,
	}
}

func (lower *lowerer) lowerIncDecStmt(stmt cst.IncDecStmt) *IncDecStmt {
	var target Expr

	if targetNode, hasTarget := stmt.Target(); hasTarget {
		target = lower.lowerExpr(targetNode)
		lower.validateAssignableTarget(target, "increment/decrement")
	} else {
		target = &BadExpr{Base: newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax())}
	}

	incDecOp := IncDecInvalid
	opSpan := zeroSpan()

	if opTok, hasOp := stmt.Operator(); hasOp {
		opSpan = opTok.Span()

		if parsedOp, ok := incDecOpFromToken(opTok.Kind()); ok {
			incDecOp = parsedOp
		}
	}

	return &IncDecStmt{
		Base:   newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax()),
		Target: target,
		Op:     incDecOp,
		OpSpan: opSpan,
	}
}

func (lower *lowerer) validateAssignableTarget(target Expr, context string) {
	if isAssignableTarget(target) {
		return
	}

	lower.reportError(
		diagCodeInvalidAssignTarget,
		fmt.Sprintf("invalid %s target", context),
		"expression is not assignable",
		"assign to a variable identifier or field selector",
		target.Span(),
	)
}

func isAssignableTarget(expr Expr) bool {
	switch expr.(type) {
	case *IdentExpr, *SelectorExpr, *IndexExpr, *DerefExpr, *BadExpr:
		return true
	default:
		return false
	}
}

func (lower *lowerer) lowerExprStmt(stmt cst.ExprStmt) *ExprStmt {
	var expr Expr

	if exprNode, hasExpr := stmt.Expr(); hasExpr {
		expr = lower.lowerExpr(exprNode)
	} else {
		expr = &BadExpr{Base: newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax())}
	}

	return &ExprStmt{
		Base: newBase(trimmedNodeSpan(stmt.Syntax()), stmt.Syntax()),
		Expr: expr,
	}
}

func (lower *lowerer) lowerExpr(node *cst.Node) Expr {
	if node == nil {
		return &BadExpr{Base: newBase(zeroSpan(), nil)}
	}

	if !lower.enterDepth(node) {
		lower.leaveDepth()

		return &BadExpr{Base: newBase(trimmedNodeSpan(node), node)}
	}

	defer lower.leaveDepth()

	if expr, ok := lower.lowerCompoundExpr(node); ok {
		return expr
	}

	return lower.lowerPrimaryExpr(node)
}

func (lower *lowerer) lowerCompoundExpr(node *cst.Node) (Expr, bool) {
	if callExpr, ok := cst.AsCallExpr(node); ok {
		return lower.lowerCallExpr(callExpr), true
	}

	if selExpr, ok := cst.AsSelectorExpr(node); ok {
		return lower.lowerSelectorExpr(selExpr), true
	}

	if binExpr, ok := cst.AsBinaryExpr(node); ok {
		return lower.lowerBinaryExpr(binExpr), true
	}

	if unaryExpr, ok := cst.AsUnaryExpr(node); ok {
		return lower.lowerUnaryExpr(unaryExpr), true
	}

	return lower.lowerExtendedExpr(node)
}

func (lower *lowerer) lowerPrimaryExpr(node *cst.Node) Expr {
	if parenExpr, ok := cst.AsParenExpr(node); ok {
		return lower.lowerParenExpr(parenExpr)
	}

	if identExpr, ok := cst.AsIdentExpr(node); ok {
		return lower.lowerIdentExpr(identExpr)
	}

	if litExpr, ok := cst.AsLiteralExpr(node); ok {
		return lower.lowerLiteralExpr(litExpr, false, trimmedNodeSpan(node))
	}

	return &BadExpr{Base: newBase(trimmedNodeSpan(node), node)}
}

func (lower *lowerer) lowerCallExpr(expr cst.CallExpr) *CallExpr {
	var callee Expr

	if calleeNode, hasCallee := expr.Callee(); hasCallee {
		callee = lower.lowerExpr(calleeNode)
	} else {
		callee = &BadExpr{Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax())}
	}

	typeArgList, hasTypeArgs := expr.TypeArgs()
	typeArgs := lower.lowerTypeArgList(typeArgList, hasTypeArgs)

	var args []*CallArg

	if argList, hasArgs := expr.Args(); hasArgs {
		args = lower.lowerCallArgs(argList)
	}

	return &CallExpr{
		Base:     newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax()),
		Callee:   callee,
		TypeArgs: typeArgs,
		Args:     args,
	}
}

func (lower *lowerer) lowerCallArgs(list cst.ArgList) []*CallArg {
	cstArgs := list.Args()
	if len(cstArgs) == 0 {
		return nil
	}

	args := make([]*CallArg, 0, len(cstArgs))

	for _, cstArg := range cstArgs {
		var label *Ident

		if labelTok, hasLabel := cstArg.Label(); hasLabel {
			ident := lower.lowerIdent(labelTok, true)
			label = &ident
		}

		var value Expr

		if valNode, hasVal := cstArg.Value(); hasVal {
			value = lower.lowerExpr(valNode)
		} else {
			value = &BadExpr{Base: newBase(trimmedNodeSpan(cstArg.Syntax()), cstArg.Syntax())}
		}

		args = append(args, &CallArg{
			Base:  newBase(trimmedNodeSpan(cstArg.Syntax()), cstArg.Syntax()),
			Label: label,
			Value: value,
		})
	}

	return args
}

func (lower *lowerer) lowerSelectorExpr(expr cst.SelectorExpr) *SelectorExpr {
	var baseExpr Expr

	if baseNode, hasBase := expr.Base(); hasBase {
		baseExpr = lower.lowerExpr(baseNode)
	} else {
		baseExpr = &BadExpr{Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax())}
	}

	if memberTok, hasMember := expr.Member(); hasMember {
		return &SelectorExpr{
			Base:     newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax()),
			BaseExpr: baseExpr,
			Member:   lower.lowerIdent(memberTok, true),
		}
	}

	return lower.lowerTupleIndexSelector(expr.Syntax(), baseExpr)
}

func (lower *lowerer) lowerTupleIndexSelector(syntax *cst.Node, baseExpr Expr) *SelectorExpr {
	span := trimmedNodeSpan(syntax)

	if intTok, hasInt := syntax.FirstToken(lexer.TokenInt); hasInt {
		return &SelectorExpr{
			Base:     newBase(span, syntax),
			BaseExpr: baseExpr,
			Member:   Ident{Name: lower.tokenText(intTok), Span: intTok.Span()},
		}
	}

	if floatTok, hasFloat := syntax.FirstToken(lexer.TokenFloat); hasFloat {
		raw := lower.tokenText(floatTok)
		if first, second, ok := strings.Cut(raw, "."); ok && first != "" && second != "" {
			inner := &SelectorExpr{
				Base:     newBase(span, syntax),
				BaseExpr: baseExpr,
				Member:   Ident{Name: first, Span: floatTok.Span()},
			}

			return &SelectorExpr{
				Base:     newBase(span, syntax),
				BaseExpr: inner,
				Member:   Ident{Name: second, Span: floatTok.Span()},
			}
		}
	}

	return &SelectorExpr{
		Base:     newBase(span, syntax),
		BaseExpr: baseExpr,
		Member:   Ident{Name: "", Span: zeroSpan()},
	}
}

func (lower *lowerer) lowerBinaryExpr(expr cst.BinaryExpr) *BinaryExpr {
	var left Expr

	if leftNode, hasLeft := expr.Left(); hasLeft {
		left = lower.lowerExpr(leftNode)
	} else {
		left = &BadExpr{Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax())}
	}

	binOp := BinaryInvalid
	opSpan := zeroSpan()

	if opTok, hasOp := expr.Operator(); hasOp {
		opSpan = opTok.Span()

		if parsedOp, ok := binaryOpFromToken(opTok.Kind()); ok {
			binOp = parsedOp
		}
	}

	var right Expr

	if rightNode, hasRight := expr.Right(); hasRight {
		right = lower.lowerExpr(rightNode)
	} else {
		right = &BadExpr{Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax())}
	}

	return &BinaryExpr{
		Base:   newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax()),
		Left:   left,
		Op:     binOp,
		OpSpan: opSpan,
		Right:  right,
	}
}

func (lower *lowerer) lowerUnaryExpr(expr cst.UnaryExpr) *UnaryExpr {
	unarySpan := trimmedNodeSpan(expr.Syntax())
	unaryOp := UnaryInvalid
	opSpan := zeroSpan()

	if opTok, hasOp := expr.Operator(); hasOp {
		opSpan = opTok.Span()

		if parsedOp, ok := unaryOpFromToken(opTok.Kind()); ok {
			unaryOp = parsedOp
		}
	}

	var operand Expr

	if operandNode, hasOperand := expr.Operand(); hasOperand {
		if unaryOp == UnaryNeg && operandNode.Kind() == cst.NodeLiteralExpr {
			litExpr, _ := cst.AsLiteralExpr(operandNode)
			operand = lower.lowerLiteralExpr(litExpr, true, unarySpan)
		} else {
			operand = lower.lowerExpr(operandNode)
		}
	} else {
		operand = &BadExpr{Base: newBase(unarySpan, expr.Syntax())}
	}

	return &UnaryExpr{
		Base:    newBase(unarySpan, expr.Syntax()),
		Op:      unaryOp,
		OpSpan:  opSpan,
		Operand: operand,
	}
}

func (lower *lowerer) lowerParenExpr(expr cst.ParenExpr) *ParenExpr {
	var inner Expr

	if innerNode, hasInner := expr.Expr(); hasInner {
		inner = lower.lowerExpr(innerNode)
	} else {
		inner = &BadExpr{Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax())}
	}

	return &ParenExpr{
		Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax()),
		Expr: inner,
	}
}

func (lower *lowerer) lowerIdentExpr(expr cst.IdentExpr) Expr {
	tok, hasTok := expr.Token()
	if !hasTok {
		return &BadExpr{Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax())}
	}

	return &IdentExpr{
		Base: newBase(tok.Span(), expr.Syntax()),
		Name: lower.tokenText(tok),
	}
}

func (lower *lowerer) lowerLiteralExpr(expr cst.LiteralExpr, negated bool, fullSpan source.Span) Expr {
	tok, hasTok := expr.Token()
	if !hasTok {
		return &BadExpr{Base: newBase(trimmedNodeSpan(expr.Syntax()), expr.Syntax())}
	}

	kind := tok.Kind()
	if kind == lexer.TokenInt {
		return lower.lowerIntLit(tok, expr.Syntax(), negated, fullSpan)
	}

	if kind == lexer.TokenFloat {
		return lower.lowerFloatLit(tok, expr.Syntax())
	}

	if kind == lexer.TokenByte {
		return lower.lowerByteLit(tok, expr.Syntax())
	}

	if kind == lexer.TokenString {
		return lower.lowerStringLit(tok, expr.Syntax())
	}

	if kind == lexer.TokenKeywordTrue {
		return &BoolLit{
			Base:  newBase(tok.Span(), expr.Syntax()),
			Value: true,
		}
	}

	if kind == lexer.TokenKeywordFalse {
		return &BoolLit{
			Base:  newBase(tok.Span(), expr.Syntax()),
			Value: false,
		}
	}

	return &BadExpr{Base: newBase(tok.Span(), expr.Syntax())}
}

func trimmedNodeSpan(node *cst.Node) source.Span {
	if node == nil {
		return zeroSpan()
	}

	trimmed := node.TrimmedSpan()
	if trimmed.IsValid() {
		return trimmed
	}

	return node.Span()
}
