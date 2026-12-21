package parser

import (
	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
)

func (parser *parser) parseCompoundPrefixExpr(kind lexer.TokenKind) (bool, bool) {
	if parser.parseControlOrBlockPrefixExpr(kind) {
		return false, true
	}

	if kind == lexer.TokenDot && parser.peekNthKind(1) == lexer.TokenIdent {
		parser.startNode(cst.NodeLeadingDotExpr)
		parser.bump() // Consume `.`.
		parser.bump() // Consume variant identifier.
		parser.builder.FinishNode()

		return false, true
	}

	if kind == lexer.TokenLBracket {
		parser.parseArrayLitExpr()

		return false, true
	}

	if kind == lexer.TokenKeywordFunction {
		parser.parseFuncLitExpr()

		return false, true
	}

	if kind == lexer.TokenKeywordQuote {
		parser.parseQuoteExpr()

		return false, true
	}

	if kind == lexer.TokenDollar {
		parser.parseMetaVarExpr()

		return true, true
	}

	parser.reportExpected(diagCodeExpectedExpr, "expression", "")

	return false, false
}

func (parser *parser) parseControlOrBlockPrefixExpr(kind lexer.TokenKind) bool {
	if kind == lexer.TokenKeywordSwitch {
		parser.parseSwitchExpr()

		return true
	}

	if kind == lexer.TokenKeywordIf {
		parser.parseIfExpr()

		return true
	}

	if kind == lexer.TokenLBrace {
		parser.parseLabeledBlockExpr(false)

		return true
	}

	if kind == lexer.TokenKeywordFor {
		parser.parseLoopExpr(false)

		return true
	}

	return false
}

func (parser *parser) parseCompoundPostfix(
	checkpoint cst.Checkpoint,
	kind lexer.TokenKind,
) bool {
	if kind == lexer.TokenQuestion {
		parser.builder.StartNodeAt(checkpoint, cst.NodeTryExpr)
		parser.bump() // Consume `?`.
		parser.builder.FinishNode()

		return true
	}

	if kind == lexer.TokenLBracket {
		parser.parseIndexOrSliceExpr(checkpoint)

		return true
	}

	if kind == lexer.TokenBang && parser.peekNthKind(1) == lexer.TokenLParen {
		parser.parseMacroCallExpr(checkpoint)

		return true
	}

	return false
}

func (parser *parser) parseIndexOrSliceExpr(checkpoint cst.Checkpoint) {
	if parser.peekNthKind(1) == lexer.TokenColon {
		parser.builder.StartNodeAt(checkpoint, cst.NodeSliceExpr)
		parser.bump() // Consume `[`.
		parser.bump() // Consume `:`.

		if !parser.at(lexer.TokenRBracket) && !parser.atEOF() {
			parser.parseExpr()
		}

		parser.expect(lexer.TokenRBracket, "close slice expression with `]`")
		parser.builder.FinishNode()

		return
	}

	parser.bump() // Consume `[`.
	parser.parseExpr()

	if parser.eat(lexer.TokenColon) {
		parser.builder.StartNodeAt(checkpoint, cst.NodeSliceExpr)

		if !parser.at(lexer.TokenRBracket) && !parser.atEOF() {
			parser.parseExpr()
		}

		parser.expect(lexer.TokenRBracket, "close slice expression with `]`")
		parser.builder.FinishNode()

		return
	}

	parser.builder.StartNodeAt(checkpoint, cst.NodeIndexExpr)
	parser.expect(lexer.TokenRBracket, "close index expression with `]`")
	parser.builder.FinishNode()
}

func (parser *parser) parseArrayLitExpr() {
	parser.startNode(cst.NodeArrayLitExpr)
	parser.parseArrayType()

	if parser.expect(lexer.TokenLBrace, "add array literal elements `{ ... }`") {
		sync := isDelimitedItemSync(lexer.TokenRBrace)
		atEnd := func() bool {
			return parser.at(lexer.TokenRBrace) || parser.atEOF() || parser.at(lexer.TokenSemicolon)
		}
		parseElem := func() {
			if !parser.parseExpr() && !isExprTerminator(parser.peekKind()) {
				parser.skipIntoErrorNode(sync)
			}
		}

		parser.parseCommaSeparated(atEnd, sync, parseElem, "separate array elements with `,`")
		parser.expect(lexer.TokenRBrace, "close array literal with `}`")
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseFuncLitExpr() {
	parser.startNode(cst.NodeFuncLitExpr)
	parser.bump() // Consume `function`.

	if parser.at(lexer.TokenLBracket) {
		parser.parseCaptureList()
	}

	parser.parseParamList()

	if parser.at(lexer.TokenColon) {
		parser.parseReturnType()
	}

	parser.parseExpectedBlock("add anonymous function body `{ ... }`")
	parser.builder.FinishNode()
}

func (parser *parser) parseCaptureList() {
	parser.startNode(cst.NodeCaptureList)
	parser.bump() // Consume `[`.

	sync := isDelimitedItemSync(lexer.TokenRBracket)
	atEnd := func() bool {
		return parser.at(lexer.TokenRBracket) || parser.atEOF() || parser.at(lexer.TokenLParen)
	}

	parser.parseCommaSeparated(atEnd, sync, parser.parseCaptureItem, "separate captures with `,`")
	parser.expect(lexer.TokenRBracket, "close capture list with `]`")
	parser.builder.FinishNode()
}

func (parser *parser) parseCaptureItem() {
	parser.startNode(cst.NodeCaptureItem)
	parser.eat(lexer.TokenAmp)
	parser.expect(lexer.TokenIdent, "provide a captured variable name")
	parser.builder.FinishNode()
}

func (parser *parser) parseSwitchExpr() {
	parser.startNode(cst.NodeSwitchExpr)
	parser.bump() // Consume `switch`.

	parser.expect(lexer.TokenLParen, "wrap the `switch` target in parentheses `(...)`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close the `switch` target with `)`")

	if parser.expect(lexer.TokenLBrace, "open `switch` body with `{`") {
		for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
			before := parser.mark()

			if parser.at(lexer.TokenKeywordCase) || parser.at(lexer.TokenKeywordDefault) {
				parser.parseSwitchExprCase()
			} else {
				parser.reportExpected(diagCodeExpectedExpr, "`case` or `default`", "")
				parser.skipIntoErrorNode(isStmtSync)
			}

			if parser.mark() == before {
				parser.skipIntoErrorNode(isStmtSync)
			}
		}

		parser.expect(lexer.TokenRBrace, "close `switch` body with `}`")
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseSwitchExprCase() {
	parser.startNode(cst.NodeSwitchCase)

	if parser.eat(lexer.TokenKeywordCase) {
		parser.parsePatternList()

		if parser.eat(lexer.TokenKeywordIf) {
			parser.parseExpr()
		}
	} else {
		parser.bump() // Consume `default`.
	}

	parser.expect(lexer.TokenColon, "terminate case pattern with `:`")
	parser.parseExpr()
	parser.eat(lexer.TokenComma)
	parser.builder.FinishNode()
}

func (parser *parser) parsePatternList() {
	parser.parsePattern()

	for parser.eat(lexer.TokenComma) {
		parser.parsePattern()
	}
}

func (parser *parser) parsePattern() {
	parser.startNode(cst.NodePattern)

	switch {
	case parser.at(lexer.TokenMinus):
		parser.parseNegativeIntPattern()
	case parser.peekKind().IsLiteral():
		parser.parseLiteralPattern()
	case parser.at(lexer.TokenLBracket):
		parser.parseSlicePattern()
	case parser.at(lexer.TokenLParen):
		parser.parseTuplePattern()
	case parser.at(lexer.TokenDot):
		parser.bump() // Consume `.`.
		parser.parsePath()

		if parser.at(lexer.TokenLParen) {
			parser.parseVariantPatternArgs()
		}
	case parser.at(lexer.TokenIdent):
		parser.parsePath()

		if parser.at(lexer.TokenLParen) {
			parser.parseVariantPatternArgs()
		}
	default:
		parser.reportExpected(diagCodeExpectedExpr, "pattern", "")
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseNegativeIntPattern() {
	parser.bump()
	parser.expect(lexer.TokenInt, "expected integer literal after `-` in pattern")

	if parser.eat(lexer.TokenDotDotEqual) || parser.eat(lexer.TokenDotDot) {
		parser.eat(lexer.TokenMinus)
		parser.expect(lexer.TokenInt, "expected range end literal after range operator")
	}
}

func (parser *parser) parseLiteralPattern() {
	parser.bump()

	if !parser.eat(lexer.TokenDotDotEqual) && !parser.eat(lexer.TokenDotDot) {
		return
	}

	parser.eat(lexer.TokenMinus)

	if parser.peekKind().IsLiteral() {
		parser.bump()
	} else {
		parser.reportExpected(diagCodeExpectedExpr, "range end literal", "")
	}
}

func (parser *parser) parseTuplePattern() {
	parser.startNode(cst.NodeTuplePattern)
	parser.bump() // Consume `(`.

	sync := isDelimitedItemSync(lexer.TokenRParen)
	atEnd := func() bool {
		return parser.at(lexer.TokenRParen) || parser.atEOF() || parser.at(lexer.TokenColon)
	}

	parser.parseCommaSeparated(atEnd, sync, parser.parsePattern, "separate tuple pattern elements with `,`")
	parser.expect(lexer.TokenRParen, "close tuple pattern with `)`")
	parser.builder.FinishNode()
}

func (parser *parser) parseSlicePattern() {
	parser.startNode(cst.NodeSlicePattern)
	parser.bump() // Consume `[`.

	sync := isDelimitedItemSync(lexer.TokenRBracket)
	atEnd := func() bool {
		return parser.at(lexer.TokenRBracket) || parser.atEOF() || parser.at(lexer.TokenColon)
	}
	parseElem := func() {
		if parser.eat(lexer.TokenDotDot) {
			return
		}

		parser.parsePattern()
	}

	parser.parseCommaSeparated(atEnd, sync, parseElem, "separate slice pattern elements with `,`")
	parser.expect(lexer.TokenRBracket, "close slice pattern with `]`")
	parser.builder.FinishNode()
}

func (parser *parser) parseVariantPatternArgs() {
	parser.bump() // Consume `(`.

	sync := isDelimitedItemSync(lexer.TokenRParen)
	atEnd := func() bool {
		return parser.at(lexer.TokenRParen) || parser.atEOF() || parser.at(lexer.TokenColon)
	}
	parseArg := func() {
		if parser.eat(lexer.TokenDotDot) {
			return
		}

		parser.parseVariantPatternArg()
	}

	parser.parseCommaSeparated(atEnd, sync, parseArg, "separate pattern fields with `,`")
	parser.expect(lexer.TokenRParen, "close variant pattern with `)`")
}

func (parser *parser) parseVariantPatternArg() {
	parser.startNode(cst.NodeVariantPatternArg)

	if parser.at(lexer.TokenIdent) && parser.peekNthKind(1) == lexer.TokenColon {
		parser.bump() // Consume field label.
		parser.bump() // Consume `:`.
		parser.parsePattern()
	} else {
		parser.parsePattern()
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseMacroCallExpr(checkpoint cst.Checkpoint) {
	parser.builder.StartNodeAt(checkpoint, cst.NodeMacroCallExpr)
	parser.bump() // Consume `!`.
	parser.parseArgList()

	if parser.at(lexer.TokenPipe) {
		parser.parseMacroArgBinder()
	}

	if parser.at(lexer.TokenLBrace) {
		parser.parseBlock()
		parser.lastExprEndedWithBlock = true
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseMacroArgBinder() {
	parser.startNode(cst.NodeMacroArgBinder)
	parser.bump() // Consume opening `|`.

	sync := isDelimitedItemSync(lexer.TokenPipe)
	atEnd := func() bool {
		return parser.at(lexer.TokenPipe) || parser.atEOF() || parser.at(lexer.TokenLBrace)
	}
	parseItem := func() {
		parser.expect(lexer.TokenIdent, "provide a binder name inside `|...|`")
	}

	parser.parseCommaSeparated(atEnd, sync, parseItem, "separate binder names with `,`")
	parser.expect(lexer.TokenPipe, "close macro binder list with `|`")
	parser.builder.FinishNode()
}

func (parser *parser) parseQuoteExpr() {
	parser.startNode(cst.NodeQuoteExpr)
	parser.bump() // Consume `quote`.

	quoteKind := "stmt"

	if parser.at(lexer.TokenIdent) {
		tok := parser.bump()

		text, err := parser.file.Slice(tok.Span)
		if err == nil {
			quoteKind = text
		}
	}

	if parser.expect(lexer.TokenLBrace, "open `quote` body with `{`") {
		parser.parseQuoteBody(quoteKind)
		parser.expect(lexer.TokenRBrace, "close `quote` body with `}`")
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseQuoteBody(quoteKind string) {
	switch quoteKind {
	case "expr":
		parser.parseExpr()
	case "decl":
		parser.parseQuoteDecls()
	default:
		parser.parseQuoteStmts()
	}
}

func (parser *parser) parseQuoteDecls() {
	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		parser.parseTopLevelDecl()

		if parser.mark() == before {
			parser.skipIntoErrorNode(isTopLevelSync)
		}
	}
}

func (parser *parser) parseQuoteStmts() {
	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		parser.parseStmt()

		if parser.mark() == before {
			parser.skipIntoErrorNode(isStmtSync)
		}
	}
}

func (parser *parser) parseMetaVarExpr() {
	parser.startNode(cst.NodeMetaVarExpr)
	parser.bump() // Consume `$`.
	parser.expect(lexer.TokenIdent, "provide a meta-variable name after `$`")
	parser.builder.FinishNode()
}

func (parser *parser) parseIfExpr() {
	parser.startNode(cst.NodeIfExpr)
	parser.bump() // Consume `if`.

	if parser.atIfLetHeader() {
		parser.parseLetPatternCondition()
	} else {
		parser.expect(lexer.TokenLParen, "wrap the `if` condition in parentheses `(...)`")
		parser.parseExpr()
		parser.expect(lexer.TokenRParen, "close the `if` condition with `)`")
	}

	if parser.at(lexer.TokenLBrace) {
		parser.parseLabeledBlockExpr(false)
	} else {
		parser.parseExpr()
	}

	if parser.eat(lexer.TokenKeywordElse) {
		switch {
		case parser.at(lexer.TokenKeywordIf):
			parser.parseIfExpr()
		case parser.at(lexer.TokenLBrace):
			parser.parseLabeledBlockExpr(false)
		default:
			parser.parseExpr()
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseLabeledBlockExpr(hasLabel bool) {
	parser.startNode(cst.NodeLabeledBlockExpr)

	if hasLabel {
		parser.bump() // Consume label ident.
		parser.bump() // Consume `:`.
	}

	parser.parseBlockMode(true)
	parser.builder.FinishNode()
}

func (parser *parser) parseLoopExpr(hasLabel bool) {
	parser.startNode(cst.NodeLoopExpr)
	checkpoint := parser.checkpoint()

	if hasLabel {
		parser.bump() // Consume label ident.
		parser.bump() // Consume `:`.
	}

	parser.parseForStmt(checkpoint, hasLabel)
	parser.builder.FinishNode()
}

func (parser *parser) parseMatchesExpr() {
	parser.startNode(cst.NodeIsExpr)
	parser.bump() // Consume `matches`.
	parser.bump() // Consume `!`.
	parser.bump() // Consume `(`.
	parser.parseExpr()
	parser.expect(lexer.TokenComma, "separate expression and pattern with `,` in `matches!`")
	parser.parsePattern()

	if parser.eat(lexer.TokenKeywordIf) {
		parser.parseExpr()
	}

	parser.expect(lexer.TokenRParen, "close `matches!` with `)`")
	parser.builder.FinishNode()
}
