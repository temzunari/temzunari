package parser

import (
	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
)

func (parser *parser) parseTopLevelDecl() {
	checkpoint := parser.checkpoint()
	hasAttrs := parser.parseLeadingAttributes()
	kind := parser.peekKind()

	if !hasAttrs && kind == lexer.TokenKeywordImport {
		parser.parseTopLevelImportDecl()

		return
	}

	if kind == lexer.TokenKeywordStatic {
		parser.parseStaticDecl(checkpoint, hasAttrs)

		return
	}

	if kind == lexer.TokenKeywordPublic || kind == lexer.TokenKeywordPackage {
		parser.parsePublicTopLevelDecl(checkpoint, hasAttrs)

		return
	}

	if parser.parseItemDecl(kind, false, checkpoint, hasAttrs) {
		return
	}

	if kind == lexer.TokenKeywordExtern {
		parser.parseExternFunctionDeclAt(false, checkpoint, hasAttrs)

		return
	}

	if !hasAttrs && parser.looksLikeMacroCall() {
		parser.parseMacroCallDecl()

		return
	}

	parser.reportExpected(
		diagCodeUnexpectedTop,
		"top-level declaration",
		"expected `import`, `function`, `type`, `trait`, `implement`, `macro`, `static`, `var`, `const`, or `public`",
	)
	parser.skipIntoErrorNode(isTopLevelSync)
}

func (parser *parser) parseLeadingAttributes() bool {
	hasAttrs := false

	for parser.at(lexer.TokenAt) {
		parser.parseAttribute()

		hasAttrs = true
	}

	return hasAttrs
}

func (parser *parser) parseTopLevelImportDecl() {
	if parser.isImportAsmAhead() {
		parser.parseImportAsmDecl()

		return
	}

	parser.parseImportDecl()
}

func (parser *parser) parsePublicTopLevelDecl(checkpoint cst.Checkpoint, hasAttrs bool) {
	nextKind := parser.peekNthKind(1)

	if nextKind == lexer.TokenKeywordImport {
		parser.parseImportDeclAt(true, checkpoint, hasAttrs)

		return
	}

	if nextKind == lexer.TokenKeywordExtern {
		parser.parseExternFunctionDeclAt(true, checkpoint, hasAttrs)

		return
	}

	if parser.parseItemDecl(nextKind, true, checkpoint, hasAttrs) {
		return
	}

	parser.reportExpected(
		diagCodeUnexpectedTop,
		"declaration after visibility modifier",
		"`public`/`package` may precede `import`, `extern`, `function`, `const function`, "+
			"`type`, `trait`, `macro`, `var`, or `const`",
	)
	parser.skipIntoErrorNode(isTopLevelSync)
}

func (parser *parser) parseItemDecl(
	kind lexer.TokenKind,
	hasPublic bool,
	checkpoint cst.Checkpoint,
	hasAttrs bool,
) bool {
	if kind == lexer.TokenKeywordFunction {
		parser.parseFunctionDeclAt(hasPublic, false, false, checkpoint, hasAttrs)

		return true
	}

	if kind == lexer.TokenKeywordConst && parser.isConstFunctionAhead(hasPublic) {
		parser.parseFunctionDeclAt(hasPublic, true, false, checkpoint, hasAttrs)

		return true
	}

	if kind == lexer.TokenKeywordType {
		parser.parseTypeDeclAt(hasPublic, checkpoint, hasAttrs)

		return true
	}

	if kind == lexer.TokenKeywordTrait {
		parser.parseTraitDeclAt(hasPublic, checkpoint, hasAttrs)

		return true
	}

	if kind == lexer.TokenKeywordImplement && !hasPublic {
		parser.parseImplementDeclAt(checkpoint, hasAttrs)

		return true
	}

	if kind == lexer.TokenKeywordMacro {
		parser.parseMacroDeclAt(hasPublic, checkpoint, hasAttrs)

		return true
	}

	return parser.parseItemBindingDecl(kind, hasPublic, checkpoint, hasAttrs)
}

func (parser *parser) parseItemBindingDecl(
	kind lexer.TokenKind,
	hasPublic bool,
	checkpoint cst.Checkpoint,
	hasAttrs bool,
) bool {
	if kind == lexer.TokenKeywordVar {
		parser.parseBindingDeclAt(cst.NodeVarDecl, lexer.TokenKeywordVar, hasPublic, true, checkpoint, hasAttrs)

		return true
	}

	if kind == lexer.TokenKeywordConst {
		parser.parseBindingDeclAt(cst.NodeConstDecl, lexer.TokenKeywordConst, hasPublic, true, checkpoint, hasAttrs)

		return true
	}

	return false
}

func (parser *parser) isConstFunctionAhead(hasPublic bool) bool {
	if hasPublic {
		const publicConstFnKeywordOffset = 2

		return parser.peekNthKind(publicConstFnKeywordOffset) == lexer.TokenKeywordFunction
	}

	return parser.peekNthKind(1) == lexer.TokenKeywordFunction
}

func (parser *parser) startDeclNode(kind cst.NodeKind, checkpoint cst.Checkpoint, hasAttrs bool) {
	if hasAttrs {
		parser.builder.StartNodeAt(checkpoint, kind)

		return
	}

	parser.startNode(kind)
}

func (parser *parser) isImportAsmAhead() bool {
	nextTok := parser.peekNthToken(1)
	if nextTok.Kind != lexer.TokenIdent {
		return false
	}

	text, err := parser.file.Slice(nextTok.Span)

	return err == nil && text == "asm"
}

func (parser *parser) atContextualIdent(word string) bool {
	tok := parser.peekToken()
	if tok.Kind != lexer.TokenIdent {
		return false
	}

	text, err := parser.file.Slice(tok.Span)

	return err == nil && text == word
}

func (parser *parser) parseImportAsmDecl() {
	parser.startNode(cst.NodeImportAsmDecl)
	parser.bump() // Consume `import`.
	parser.bump() // Consume contextual `asm`.

	parser.expect(lexer.TokenString, "provide an assembly file path string after `import asm`")

	if parser.expect(lexer.TokenKeywordAs, "provide `as <alias>` for the assembly import") {
		parser.expect(lexer.TokenIdent, "provide an alias identifier after `as`")
	}

	if !parser.expect(lexer.TokenLBrace, "add assembly binding block `{ ... }`") {
		parser.builder.FinishNode()

		return
	}

	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		parser.parseAsmItem()

		if parser.mark() == before {
			parser.skipIntoErrorNode(isTopLevelSync)
		}
	}

	parser.expect(lexer.TokenRBrace, "close the assembly import block with `}`")
	parser.builder.FinishNode()
}

func (parser *parser) parseAsmItem() {
	parser.startNode(cst.NodeAsmItem)

	switch {
	case parser.at(lexer.TokenKeywordFunction):
		parser.bump() // Consume `function`.
		parser.expect(lexer.TokenIdent, "provide a function name")
		parser.parseParamList()

		if parser.at(lexer.TokenColon) {
			parser.parseReturnType()
		}
	case parser.at(lexer.TokenKeywordConst) || parser.at(lexer.TokenKeywordVar):
		parser.bump() // Consume `const` or `var`.
		parser.expect(lexer.TokenIdent, "provide a symbol name")

		if parser.expect(lexer.TokenColon, "annotate external symbol type with `: Type`") {
			parser.parseType()
		}
	default:
		parser.reportExpected(
			diagCodeUnexpectedTop,
			"assembly symbol binding",
			"expected `function`, `const`, or `var` inside `import asm` block",
		)
		parser.skipIntoErrorNode(isTopLevelSync)
		parser.builder.FinishNode()

		return
	}

	if parser.atContextualIdent("from") {
		parser.bump() // Consume contextual `from`.
		parser.expect(lexer.TokenString, "provide external symbol name string after `from`")
	} else {
		parser.reportExpected(
			diagCodeUnexpectedTop,
			"`from \"<symbol>\"`",
			"assembly bindings require `from \"<symbol>\"`",
		)
	}

	parser.expectSemicolon()
	parser.builder.FinishNode()
}

func (parser *parser) parseImportDecl() {
	parser.parseImportDeclAt(false, parser.checkpoint(), false)
}

func (parser *parser) parseImportDeclAt(hasPublic bool, checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeImportDecl, checkpoint, hasAttrs)

	if hasPublic {
		parser.bump() // Consume `public`.
	}

	parser.bump() // Consume `import`.

	parser.parsePath()

	if parser.at(lexer.TokenDot) && parser.peekNthKind(1) == lexer.TokenLBrace {
		parser.bump() // Consume `.`.
		parser.parseImportList()
	} else if parser.eat(lexer.TokenKeywordAs) {
		parser.expect(lexer.TokenIdent, "provide an alias identifier after `as`")
	}

	parser.expectSemicolon()
	parser.builder.FinishNode()
}

func (parser *parser) parseImportList() {
	parser.startNode(cst.NodeImportList)
	parser.bump() // Consume `{`.

	sync := isDelimitedItemSync(lexer.TokenRBrace)
	atEnd := func() bool {
		return parser.at(lexer.TokenRBrace) || parser.atEOF() || parser.at(lexer.TokenSemicolon)
	}
	parseItem := func() {
		parser.startNode(cst.NodeImportItem)

		if parser.eatIdentOrMacro() {
			if parser.eat(lexer.TokenKeywordAs) {
				parser.expect(lexer.TokenIdent, "provide an alias identifier after `as`")
			}
		} else {
			parser.reportExpectedToken(lexer.TokenIdent, "expected an imported item name")
			parser.skipIntoErrorNode(sync)
		}

		parser.builder.FinishNode()
	}

	parser.parseCommaSeparated(atEnd, sync, parseItem, "separate imported items with `,`")
	parser.expect(lexer.TokenRBrace, "close selective import list with `}`")
	parser.builder.FinishNode()
}

func (parser *parser) parseExternFunctionDeclAt(hasPublic bool, checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeFunctionDecl, checkpoint, hasAttrs)

	if hasPublic {
		parser.bump() // Consume `public`.
	}

	parser.bump() // Consume `extern`.
	parser.expect(lexer.TokenString, "provide an ABI string such as \"C\" after `extern`")
	parser.expect(lexer.TokenKeywordFunction, "expected `function` after `extern \"...\"`")
	parser.expect(lexer.TokenIdent, "provide a function name after `function`")

	if parser.at(lexer.TokenLess) {
		parser.parseTypeParamList()
	}

	parser.parseParamList()

	if parser.at(lexer.TokenColon) {
		parser.parseReturnType()
	}

	if parser.at(lexer.TokenKeywordWhere) {
		parser.parseWhereClause()
	}

	if parser.eat(lexer.TokenSemicolon) {
		parser.builder.FinishNode()

		return
	}

	parser.parseExpectedBlock("add a function body block `{ ... }` or terminate extern declaration with `;`")
	parser.builder.FinishNode()
}

func (parser *parser) parsePath() {
	parser.startNode(cst.NodePath)

	if !parser.eatIdentOrMacro() {
		parser.reportExpectedToken(lexer.TokenIdent, "expected an identifier segment")
		parser.builder.FinishNode()

		return
	}

	for parser.at(lexer.TokenDot) && parser.peekNthKind(1) != lexer.TokenLBrace {
		parser.bump() // Consume `.`.

		if !parser.eatIdentOrMacro() {
			parser.reportExpectedToken(lexer.TokenIdent, "expected an identifier after `.`")

			break
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) eatIdentOrMacro() bool {
	if parser.at(lexer.TokenIdent) || parser.at(lexer.TokenKeywordMacro) {
		parser.bump()

		return true
	}

	return false
}

func (parser *parser) parseFunctionDeclAt(
	hasPublic bool,
	isConst bool,
	allowBodyless bool,
	checkpoint cst.Checkpoint,
	hasAttrs bool,
) {
	parser.startDeclNode(cst.NodeFunctionDecl, checkpoint, hasAttrs)

	if hasPublic {
		parser.bump() // Consume `public`.
	}

	if isConst {
		parser.bump() // Consume `const`.
	}

	parser.bump() // Consume `function`.
	parser.expect(lexer.TokenIdent, "provide a function name after `function`")

	if parser.at(lexer.TokenLess) {
		parser.parseTypeParamList()
	}

	parser.parseParamList()

	if parser.at(lexer.TokenColon) {
		parser.parseReturnType()
	}

	if parser.at(lexer.TokenKeywordWhere) {
		parser.parseWhereClause()
	}

	if allowBodyless && parser.eat(lexer.TokenSemicolon) {
		parser.builder.FinishNode()

		return
	}

	parser.parseExpectedBlock("add a function body block `{ ... }`")
	parser.builder.FinishNode()
}

func (parser *parser) parseTypeParamList() {
	parser.startNode(cst.NodeTypeParamList)
	parser.bump() // Consume `<`.

	if parser.atRightAngle() {
		parser.reportExpected(diagCodeExpectedType, "type parameter", "remove empty `<>` or add a type parameter")
		parser.consumeRightAngle()
		parser.builder.FinishNode()

		return
	}

	atEnd := func() bool {
		return parser.atRightAngle() || parser.atEOF() || parser.at(lexer.TokenLParen) || parser.at(lexer.TokenLBrace)
	}
	parseItem := func() {
		if parser.at(lexer.TokenIdent) || parser.at(lexer.TokenKeywordConst) {
			parser.parseTypeParam()

			return
		}

		parser.reportExpected(
			diagCodeExpectedType,
			"type parameter",
			"type parameters must be identifiers or `const NAME: Type`",
		)
		parser.skipIntoErrorNode(isTypeArgSync)
	}

	parser.parseCommaSeparated(atEnd, isTypeArgSync, parseItem, "separate type parameters with `,`")
	parser.expectRightAngle("close the type parameter list with `>`")
	parser.builder.FinishNode()
}

func (parser *parser) parseTypeParam() {
	parser.startNode(cst.NodeTypeParam)

	if parser.eat(lexer.TokenKeywordConst) {
		parser.expect(lexer.TokenIdent, "provide a const generic parameter name after `const`")

		if parser.expect(lexer.TokenColon, "annotate const generic parameter type with `: Type`") {
			parser.parseType()
		}

		parser.builder.FinishNode()

		return
	}

	parser.bump() // Consume identifier.

	if parser.eat(lexer.TokenEqual) {
		parser.parseType()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseParamList() {
	parser.startNode(cst.NodeParamList)

	if !parser.expect(lexer.TokenLParen, "add parameter list `(...)`") {
		parser.builder.FinishNode()

		return
	}

	sync := isDelimitedItemSync(lexer.TokenRParen)
	atEnd := func() bool {
		return parser.at(lexer.TokenRParen) || parser.atEOF() || parser.at(lexer.TokenLBrace)
	}
	parseItem := func() {
		if parser.at(lexer.TokenDotDotDot) {
			parser.bump() // Consume variadic `...`.

			return
		}

		if parser.at(lexer.TokenIdent) {
			parser.parseParam()

			return
		}

		parser.reportExpected(diagCodeExpectedToken, "parameter", "parameters have the form `name: Type`")
		parser.skipIntoErrorNode(sync)
	}

	parser.parseCommaSeparated(atEnd, sync, parseItem, "separate parameters with `,`")
	parser.expect(lexer.TokenRParen, "close the parameter list with `)`")
	parser.builder.FinishNode()
}

func (parser *parser) parseParam() {
	parser.startNode(cst.NodeParam)

	if parser.atContextualIdent("_") && parser.peekNthKind(1) == lexer.TokenIdent {
		parser.bump() // Consume `_` omitted external label.
	}

	parser.bump() // Consume parameter name.

	if parser.expect(lexer.TokenColon, "annotate the parameter type with `: Type`") {
		parser.parseType()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseReturnType() {
	parser.startNode(cst.NodeReturnType)
	parser.bump() // Consume `:`.
	parser.parseType()
	parser.builder.FinishNode()
}

func (parser *parser) parseTypeDeclAt(hasPublic bool, checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeTypeDecl, checkpoint, hasAttrs)

	if hasPublic {
		parser.bump() // Consume `public`.
	}

	parser.bump() // Consume `type`.
	parser.expect(lexer.TokenIdent, "provide a type name after `type`")

	if parser.at(lexer.TokenLess) {
		parser.parseTypeParamList()
	}

	parser.parseType()
	parser.eat(lexer.TokenSemicolon)
	parser.builder.FinishNode()
}

func (parser *parser) parseType() bool {
	if !parser.enterNesting() {
		parser.leaveNesting()
		parser.bumpErrorToken()

		return false
	}

	defer parser.leaveNesting()

	checkpoint := parser.checkpoint()

	if !parser.parseBaseType() {
		return false
	}

	if parser.at(lexer.TokenCaret) {
		parser.parseCapturingTypeSuffix(checkpoint)
	}

	return true
}

func (parser *parser) parseBaseType() bool {
	kind := parser.peekKind()

	if parser.parseCompositeType(kind) {
		return true
	}

	if kind == lexer.TokenIdent || kind == lexer.TokenKeywordMacro {
		parser.parseNamedType()

		return true
	}

	parser.reportExpected(
		diagCodeExpectedType,
		"type",
		"expected a type name, slice type `[]T`, array type `[N]T`, pointer type `*T`, `function(...)`, `struct`, or `enum`",
	)

	return false
}

func (parser *parser) parseCapturingTypeSuffix(checkpoint cst.Checkpoint) {
	parser.builder.StartNodeAt(checkpoint, cst.NodeCapturingType)
	parser.bump() // Consume `^`.

	if parser.at(lexer.TokenLBrace) {
		parser.parseCaptureSet()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseCaptureSet() {
	parser.startNode(cst.NodeCaptureSet)
	parser.bump() // Consume `{`.

	sync := isDelimitedItemSync(lexer.TokenRBrace)
	atEnd := func() bool {
		return parser.at(lexer.TokenRBrace) || parser.atEOF() || parser.at(lexer.TokenSemicolon)
	}
	parseCap := func() {
		if parser.expect(lexer.TokenIdent, "provide a captured variable name in capture set") {
			parser.eat(lexer.TokenStar) // Optional reach capability `v*`.
		} else {
			parser.skipIntoErrorNode(sync)
		}
	}

	parser.parseCommaSeparated(atEnd, sync, parseCap, "separate capture set items with `,`")
	parser.expect(lexer.TokenRBrace, "close capture set with `}`")
	parser.builder.FinishNode()
}

func (parser *parser) parseCompositeType(kind lexer.TokenKind) bool {
	if kind == lexer.TokenKeywordStruct {
		parser.parseStructType()

		return true
	}

	if kind == lexer.TokenKeywordEnum {
		parser.parseEnumType()

		return true
	}

	if kind == lexer.TokenKeywordFunction {
		parser.parseFuncType()

		return true
	}

	return parser.parseRefOrContainerType(kind)
}

func (parser *parser) parseRefOrContainerType(kind lexer.TokenKind) bool {
	if kind == lexer.TokenStar {
		parser.parsePointerType()

		return true
	}

	if kind == lexer.TokenLBracket {
		parser.parseSliceOrArrayType()

		return true
	}

	if kind == lexer.TokenKeywordDyn {
		parser.parseDynTraitType()

		return true
	}

	if kind == lexer.TokenLParen {
		parser.parseTupleType()

		return true
	}

	return false
}

func (parser *parser) parseNamedType() {
	parser.startNode(cst.NodeNamedType)
	parser.parsePath()

	if parser.at(lexer.TokenLess) {
		parser.parseTypeArgList()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseDynTraitType() {
	parser.startNode(cst.NodeDynTraitType)
	parser.bump() // Consume `dyn`.
	parser.parseNamedType()
	parser.builder.FinishNode()
}

func (parser *parser) parseTupleType() {
	parser.startNode(cst.NodeTupleType)
	parser.bump() // Consume `(`.

	sync := isDelimitedItemSync(lexer.TokenRParen)
	atEnd := func() bool {
		return parser.at(lexer.TokenRParen) ||
			parser.atEOF() ||
			parser.at(lexer.TokenLBrace) ||
			parser.at(lexer.TokenSemicolon)
	}
	parseElem := func() {
		if !parser.parseType() {
			parser.skipIntoErrorNode(sync)
		}
	}

	parser.parseCommaSeparated(atEnd, sync, parseElem, "separate tuple element types with `,`")
	parser.expect(lexer.TokenRParen, "close tuple type with `)`")
	parser.builder.FinishNode()
}

func (parser *parser) parseSliceOrArrayType() {
	const multiPointerCloseOffset = 2

	if parser.peekNthKind(1) == lexer.TokenStar &&
		parser.peekNthKind(multiPointerCloseOffset) == lexer.TokenRBracket {
		parser.parseMultiPointerType()

		return
	}

	if parser.peekNthKind(1) == lexer.TokenRBracket {
		parser.parseSliceType()

		return
	}

	parser.parseArrayType()
}

func (parser *parser) parseMultiPointerType() {
	parser.startNode(cst.NodeMultiPointerType)
	parser.bump() // Consume `[`.
	parser.bump() // Consume `*`.
	parser.bump() // Consume `]`.
	parser.eat(lexer.TokenKeywordConst)
	parser.parseBaseType()
	parser.builder.FinishNode()
}

func (parser *parser) parseSliceType() {
	parser.startNode(cst.NodeSliceType)
	parser.bump() // Consume `[`.
	parser.expect(lexer.TokenRBracket, "close slice brackets `[]`")
	parser.eat(lexer.TokenKeywordConst)
	parser.parseBaseType()
	parser.builder.FinishNode()
}

func (parser *parser) parseArrayType() {
	parser.startNode(cst.NodeArrayType)
	parser.bump() // Consume `[`.
	parser.parseExpr()
	parser.expect(lexer.TokenRBracket, "close array length brackets `]`")
	parser.parseBaseType()
	parser.builder.FinishNode()
}

func (parser *parser) parseStructType() {
	parser.startNode(cst.NodeStructType)
	parser.bump() // Consume `struct`.

	if !parser.expect(lexer.TokenLBrace, "add struct body `{ ... }`") {
		parser.builder.FinishNode()

		return
	}

	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		if parser.at(lexer.TokenKeywordPublic) || parser.at(lexer.TokenKeywordPackage) || parser.at(lexer.TokenIdent) {
			parser.parseFieldDecl()
		} else {
			parser.reportExpected(
				diagCodeInvalidField,
				"struct field declaration",
				"fields have the form `[public|package] name: Type`",
			)
			parser.skipIntoErrorNode(isFieldSync)
		}

		if parser.mark() == before {
			parser.skipIntoErrorNode(isFieldSync)
		}
	}

	parser.expect(lexer.TokenRBrace, "close the struct body with `}`")
	parser.builder.FinishNode()
}

func (parser *parser) parseFieldDecl() {
	parser.startNode(cst.NodeFieldDecl)

	if !parser.eat(lexer.TokenKeywordPublic) {
		parser.eat(lexer.TokenKeywordPackage)
	}

	if parser.expect(lexer.TokenIdent, "provide a field name") {
		if parser.expect(lexer.TokenColon, "annotate the field type with `: Type`") {
			parser.parseType()
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseTypeArgList() {
	parser.startNode(cst.NodeTypeArgList)
	parser.bump() // Consume `<`.

	if parser.atRightAngle() {
		parser.reportExpected(diagCodeExpectedType, "type argument", "remove empty `<>` or provide a type argument")
		parser.consumeRightAngle()
		parser.builder.FinishNode()

		return
	}

	atEnd := func() bool {
		return parser.atRightAngle() || parser.atEOF() || parser.at(lexer.TokenRBrace) || parser.at(lexer.TokenSemicolon)
	}
	parseItem := func() {
		if parser.at(lexer.TokenIdent) && parser.peekNthKind(1) == lexer.TokenEqual {
			parser.parseAssocTypeBinding()

			return
		}

		if parser.isConstGenericArgStart() {
			parser.parseConstArgType()

			return
		}

		if !parser.parseType() {
			parser.skipIntoErrorNode(isTypeArgSync)
		}
	}

	parser.parseCommaSeparated(atEnd, isTypeArgSync, parseItem, "separate type arguments with `,`")
	parser.expectRightAngle("close the type argument list with `>`")
	parser.builder.FinishNode()
}

func (parser *parser) isConstGenericArgStart() bool {
	kind := parser.peekKind()

	return kind == lexer.TokenInt ||
		kind == lexer.TokenByte ||
		kind == lexer.TokenKeywordTrue ||
		kind == lexer.TokenKeywordFalse ||
		kind == lexer.TokenMinus
}

func (parser *parser) parseConstArgType() {
	parser.startNode(cst.NodeConstArgType)
	parser.parseExprBP(bpPrefix)
	parser.builder.FinishNode()
}

func (parser *parser) atRightAngle() bool {
	kind := parser.peekKind()

	return kind == lexer.TokenGreater ||
		kind == lexer.TokenGreaterGreater ||
		kind == lexer.TokenGreaterEqual ||
		kind == lexer.TokenGreaterGreaterEqual
}
