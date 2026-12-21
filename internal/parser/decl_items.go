package parser

import (
	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
)

func (parser *parser) parseAttribute() {
	parser.startNode(cst.NodeAttribute)
	parser.bump() // Consume `@`.
	parser.eat(lexer.TokenBang)
	parser.expect(lexer.TokenIdent, "provide an attribute name after `@`")

	if parser.eat(lexer.TokenLParen) {
		if !parser.at(lexer.TokenRParen) && !parser.atEOF() {
			parser.parseExpr()
		}

		parser.expect(lexer.TokenRParen, "close attribute argument list with `)`")
	}

	parser.builder.FinishNode()
}

func (parser *parser) parsePointerType() {
	parser.startNode(cst.NodePointerType)
	parser.bump() // Consume `*`.
	parser.eat(lexer.TokenKeywordConst)
	parser.parseBaseType()
	parser.builder.FinishNode()
}

func (parser *parser) parseFuncType() {
	parser.startNode(cst.NodeFuncType)
	parser.bump() // Consume `function`.
	parser.parseParamList()

	if parser.at(lexer.TokenColon) {
		parser.parseReturnType()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseEnumType() {
	parser.startNode(cst.NodeEnumType)
	parser.bump() // Consume `enum`.

	if !parser.expect(lexer.TokenLBrace, "add enum body `{ ... }`") {
		parser.builder.FinishNode()

		return
	}

	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		if parser.at(lexer.TokenIdent) {
			parser.parseEnumVariant()
			parser.eat(lexer.TokenComma)
		} else {
			parser.reportExpected(
				diagCodeInvalidField,
				"enum variant declaration",
				"variants have the form `Name` or `Name(field: Type)`",
			)
			parser.skipIntoErrorNode(isFieldSync)
		}

		if parser.mark() == before {
			parser.skipIntoErrorNode(isFieldSync)
		}
	}

	parser.expect(lexer.TokenRBrace, "close the enum body with `}`")
	parser.builder.FinishNode()
}

func (parser *parser) parseEnumVariant() {
	parser.startNode(cst.NodeEnumVariant)
	parser.bump() // Consume variant name.

	if parser.at(lexer.TokenLParen) {
		parser.parseParamList()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseWhereClause() {
	parser.startNode(cst.NodeWhereClause)
	parser.bump() // Consume `where`.

	for !parser.at(lexer.TokenLBrace) && !parser.at(lexer.TokenSemicolon) && !parser.atEOF() {
		before := parser.mark()

		parser.parseWherePredicate()

		if !parser.eat(lexer.TokenComma) {
			break
		}

		if parser.mark() == before {
			break
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseWherePredicate() {
	parser.startNode(cst.NodeWherePredicate)
	parser.expect(lexer.TokenIdent, "provide a type parameter name in `where` clause")

	if parser.expect(lexer.TokenColon, "separate type parameter and trait bounds with `:`") {
		parser.parseTraitBoundList()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseTraitBoundList() {
	parser.parseTraitBound()

	for parser.eat(lexer.TokenPlus) {
		parser.parseTraitBound()
	}
}

func (parser *parser) parseTraitBound() {
	parser.startNode(cst.NodeTraitBound)

	if parser.at(lexer.TokenKeywordFunction) {
		parser.parseFuncType()
	} else {
		parser.parseNamedType()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseAssocTypeBinding() {
	parser.startNode(cst.NodeAssocTypeBinding)
	parser.bump() // Consume associated type name.
	parser.bump() // Consume `=`.
	parser.parseType()
	parser.builder.FinishNode()
}

func (parser *parser) parseTraitDeclAt(hasPublic bool, checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeTraitDecl, checkpoint, hasAttrs)

	if hasPublic {
		parser.bump() // Consume `public`.
	}

	parser.bump() // Consume `trait`.
	parser.expect(lexer.TokenIdent, "provide a trait name after `trait`")

	if parser.at(lexer.TokenLess) {
		parser.parseTypeParamList()
	}

	if parser.eat(lexer.TokenColon) {
		parser.parseTraitBoundList()
	}

	if parser.at(lexer.TokenKeywordWhere) {
		parser.parseWhereClause()
	}

	parser.parseTraitBody()
	parser.builder.FinishNode()
}

func (parser *parser) parseTraitBody() {
	if !parser.expect(lexer.TokenLBrace, "add trait body `{ ... }`") {
		return
	}

	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		parser.parseTraitOrImplItem(true)

		if parser.mark() == before {
			parser.skipIntoErrorNode(isTopLevelSync)
		}
	}

	parser.expect(lexer.TokenRBrace, "close trait body with `}`")
}

func (parser *parser) parseImplementDeclAt(checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeImplementDecl, checkpoint, hasAttrs)
	parser.bump() // Consume `implement`.

	if parser.at(lexer.TokenLess) {
		parser.parseTypeParamList()
	}

	parser.parseType()

	if parser.eat(lexer.TokenKeywordFor) {
		parser.parseType()
	}

	if parser.at(lexer.TokenKeywordWhere) {
		parser.parseWhereClause()
	}

	parser.parseImplementBody()
	parser.builder.FinishNode()
}

func (parser *parser) parseImplementBody() {
	if !parser.expect(lexer.TokenLBrace, "add `implement` body `{ ... }`") {
		return
	}

	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		parser.parseTraitOrImplItem(false)

		if parser.mark() == before {
			parser.skipIntoErrorNode(isTopLevelSync)
		}
	}

	parser.expect(lexer.TokenRBrace, "close `implement` body with `}`")
}

func (parser *parser) parseTraitOrImplItem(allowBodyless bool) {
	checkpoint := parser.checkpoint()
	hasAttrs := false

	for parser.at(lexer.TokenAt) {
		parser.parseAttribute()

		hasAttrs = true
	}

	hasVis := parser.at(lexer.TokenKeywordPublic) || parser.at(lexer.TokenKeywordPackage)
	nextKind := parser.peekKind()

	if hasVis {
		nextKind = parser.peekNthKind(1)
	}

	if nextKind == lexer.TokenKeywordType && !hasVis {
		parser.parseAssocTypeDeclAt(checkpoint, hasAttrs)

		return
	}

	if nextKind == lexer.TokenKeywordFunction {
		parser.parseFunctionDeclAt(hasVis, false, allowBodyless, checkpoint, hasAttrs)

		return
	}

	if nextKind == lexer.TokenKeywordConst && parser.isConstFunctionAhead(hasVis) {
		parser.parseFunctionDeclAt(hasVis, true, allowBodyless, checkpoint, hasAttrs)

		return
	}

	parser.reportExpected(diagCodeUnexpectedTop, "trait or implement item", "expected `type` or `function`")
	parser.skipIntoErrorNode(isTopLevelSync)
}

func (parser *parser) parseAssocTypeDeclAt(checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeAssocTypeDecl, checkpoint, hasAttrs)
	parser.bump() // Consume `type`.
	parser.expect(lexer.TokenIdent, "provide an associated type name")

	if parser.eat(lexer.TokenEqual) {
		parser.parseType()
	}

	parser.expectSemicolon()
	parser.builder.FinishNode()
}

func (parser *parser) parseStaticDecl(checkpoint cst.Checkpoint, hasAttrs bool) {
	nextKind := parser.peekNthKind(1)

	if nextKind == lexer.TokenKeywordIf {
		parser.parseStaticIfDeclAt(checkpoint, hasAttrs)

		return
	}

	if nextKind == lexer.TokenKeywordSwitch {
		parser.parseStaticSwitchDeclAt(checkpoint, hasAttrs)

		return
	}

	if nextKind == lexer.TokenKeywordFor {
		parser.parseStaticForDeclAt(checkpoint, hasAttrs)

		return
	}

	parser.reportExpected(
		diagCodeUnexpectedTop,
		"`if`, `switch`, or `for` after `static`",
		"use `static if (...)`, `static switch (...)`, or `static for (const x in expr)`",
	)
	parser.skipIntoErrorNode(isTopLevelSync)
}

func (parser *parser) parseStaticForDeclAt(checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeStaticForDecl, checkpoint, hasAttrs)
	parser.bump() // Consume `static`.
	parser.bump() // Consume `for`.

	parser.expect(lexer.TokenLParen, "wrap `static for` header in `(...)`")
	parser.expect(lexer.TokenKeywordConst, "use `const <ident> in <expr>` in `static for`")
	parser.expect(lexer.TokenIdent, "provide a loop binding identifier in `static for`")
	parser.expect(lexer.TokenKeywordIn, "expected `in` in `static for`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close `static for` header with `)`")

	parser.parseDeclBlock()
	parser.builder.FinishNode()
}

func (parser *parser) parseStaticIfDeclAt(checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeStaticIfDecl, checkpoint, hasAttrs)
	parser.bump() // Consume `static`.
	parser.bump() // Consume `if`.

	parser.expect(lexer.TokenLParen, "wrap the `static if` condition in `(...)`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close the `static if` condition with `)`")

	parser.parseDeclBlock()

	if parser.eat(lexer.TokenKeywordElse) {
		if parser.at(lexer.TokenKeywordStatic) && parser.peekNthKind(1) == lexer.TokenKeywordIf {
			parser.parseStaticIfDeclAt(parser.checkpoint(), false)
		} else {
			parser.parseDeclBlock()
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseDeclBlock() {
	parser.startNode(cst.NodeBlock)

	if !parser.expect(lexer.TokenLBrace, "open declaration block with `{`") {
		parser.builder.FinishNode()

		return
	}

	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		parser.parseTopLevelDecl()

		if parser.mark() == before {
			parser.skipIntoErrorNode(isTopLevelSync)
		}
	}

	parser.expect(lexer.TokenRBrace, "close declaration block with `}`")
	parser.builder.FinishNode()
}

func (parser *parser) parseStaticSwitchDeclAt(checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeStaticSwitchDecl, checkpoint, hasAttrs)
	parser.bump() // Consume `static`.
	parser.bump() // Consume `switch`.

	parser.expect(lexer.TokenLParen, "wrap the `static switch` target in `(...)`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close the `static switch` target with `)`")

	if parser.expect(lexer.TokenLBrace, "open `static switch` body with `{`") {
		for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
			before := parser.mark()

			if parser.at(lexer.TokenKeywordCase) || parser.at(lexer.TokenKeywordDefault) {
				parser.parseStaticSwitchCase()
			} else {
				parser.reportExpected(diagCodeUnexpectedTop, "`case` or `default`", "")
				parser.skipIntoErrorNode(isTopLevelSync)
			}

			if parser.mark() == before {
				parser.skipIntoErrorNode(isTopLevelSync)
			}
		}

		parser.expect(lexer.TokenRBrace, "close `static switch` body with `}`")
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseStaticSwitchCase() {
	parser.startNode(cst.NodeStaticSwitchCase)

	if parser.eat(lexer.TokenKeywordCase) {
		parser.parsePatternList()
	} else {
		parser.bump() // Consume `default`.
	}

	parser.expect(lexer.TokenColon, "terminate case pattern with `:`")

	for !parser.at(lexer.TokenKeywordCase) &&
		!parser.at(lexer.TokenKeywordDefault) &&
		!parser.at(lexer.TokenRBrace) &&
		!parser.atEOF() {
		before := parser.mark()

		parser.parseTopLevelDecl()

		if parser.mark() == before {
			parser.skipIntoErrorNode(isTopLevelSync)
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseMacroDeclAt(hasPublic bool, checkpoint cst.Checkpoint, hasAttrs bool) {
	parser.startDeclNode(cst.NodeMacroDecl, checkpoint, hasAttrs)

	if hasPublic {
		parser.bump() // Consume `public`.
	}

	parser.bump() // Consume `macro`.
	parser.expect(lexer.TokenIdent, "provide a macro name after `macro`")

	if parser.at(lexer.TokenLess) {
		parser.parseTypeParamList()
	}

	parser.parseMacroParamList()

	if parser.at(lexer.TokenPipe) {
		parser.parseMacroBinderClause()
	}

	if parser.at(lexer.TokenDollar) {
		parser.parseMacroBlockParam()
	}

	if parser.at(lexer.TokenColon) {
		parser.parseReturnType()
	}

	parser.parseExpectedBlock("add a macro body block `{ ... }`")
	parser.builder.FinishNode()
}

func (parser *parser) parseMacroParamList() {
	parser.startNode(cst.NodeParamList)

	if !parser.expect(lexer.TokenLParen, "add macro parameter list `(...)`") {
		parser.builder.FinishNode()

		return
	}

	sync := isDelimitedItemSync(lexer.TokenRParen)
	atEnd := func() bool {
		return parser.at(lexer.TokenRParen) || parser.atEOF() || parser.at(lexer.TokenLBrace)
	}

	parser.parseCommaSeparated(atEnd, sync, parser.parseMacroParam, "separate macro parameters with `,`")
	parser.expect(lexer.TokenRParen, "close macro parameter list with `)`")
	parser.builder.FinishNode()
}

func (parser *parser) parseMacroParam() {
	parser.startNode(cst.NodeMacroParam)
	parser.eat(lexer.TokenDotDotDot)
	parser.expect(lexer.TokenDollar, "prefix macro parameter names with `$`")
	parser.expect(lexer.TokenIdent, "provide a macro parameter name")

	if parser.expect(lexer.TokenColon, "annotate macro parameter kind with `: kind`") {
		parser.expect(lexer.TokenIdent, "provide macro parameter kind (`value`, `ident`, `binder`, `expr`, `stmt`, `block`)")

		if parser.at(lexer.TokenLess) {
			parser.parseTypeArgList()
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseMacroBinderClause() {
	parser.startNode(cst.NodeMacroBinderClause)
	parser.bump() // Consume opening `|`.

	sync := isDelimitedItemSync(lexer.TokenPipe)
	atEnd := func() bool {
		return parser.at(lexer.TokenPipe) || parser.atEOF() || parser.at(lexer.TokenLBrace)
	}

	parser.parseCommaSeparated(atEnd, sync, parser.parseMacroParam, "separate macro binders with `,`")
	parser.expect(lexer.TokenPipe, "close macro binder clause with `|`")
	parser.builder.FinishNode()
}

func (parser *parser) parseMacroBlockParam() {
	parser.startNode(cst.NodeMacroBlockParam)
	parser.parseMacroParam()

	if parser.at(lexer.TokenIdent) {
		tok := parser.peekToken()

		text, err := parser.file.Slice(tok.Span)
		if err == nil && text == "binds" {
			parser.bump() // Consume `binds`.

			if parser.expect(lexer.TokenLParen, "open `binds(...)` with `(`") {
				sync := isDelimitedItemSync(lexer.TokenRParen)
				atEnd := func() bool {
					return parser.at(lexer.TokenRParen) || parser.atEOF() || parser.at(lexer.TokenLBrace)
				}
				parseBinderRef := func() {
					parser.expect(lexer.TokenDollar, "prefix binder name with `$`")
					parser.expect(lexer.TokenIdent, "provide bound binder name")
				}
				parser.parseCommaSeparated(atEnd, sync, parseBinderRef, "separate bound binders with `,`")
				parser.expect(lexer.TokenRParen, "close `binds(...)` with `)`")
			}
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) looksLikeMacroCall() bool {
	if !parser.at(lexer.TokenIdent) {
		return false
	}

	offset := 1
	for parser.peekNthKind(offset) == lexer.TokenDot {
		offset++

		if parser.peekNthKind(offset) != lexer.TokenIdent {
			return false
		}

		offset++
	}

	return parser.peekNthKind(offset) == lexer.TokenBang &&
		parser.peekNthKind(offset+1) == lexer.TokenLParen
}

func (parser *parser) parseMacroCallDecl() {
	parser.startNode(cst.NodeMacroCallDecl)
	parser.parseExpr()

	if !parser.lastExprEndedWithBlock {
		parser.expectSemicolon()
	}

	parser.builder.FinishNode()
}
