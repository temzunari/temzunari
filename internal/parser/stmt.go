package parser

import (
	"slices"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
)

func (parser *parser) parseBlock() {
	parser.parseBlockMode(false)
}

func (parser *parser) parseBlockMode(allowTailExpr bool) {
	if !parser.enterNesting() {
		parser.leaveNesting()
		parser.bumpErrorToken()

		return
	}

	defer parser.leaveNesting()

	parser.startNode(cst.NodeBlock)

	if !parser.expect(lexer.TokenLBrace, "open block with `{`") {
		parser.builder.FinishNode()

		return
	}

	for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		before := parser.mark()

		parser.parseStmtMode(allowTailExpr)

		if parser.mark() == before {
			parser.skipIntoErrorNode(isStmtSync)
		}
	}

	parser.expect(lexer.TokenRBrace, "close block with `}`")
	parser.builder.FinishNode()
}

func (parser *parser) parseExpectedBlock(help string) {
	if parser.at(lexer.TokenLBrace) {
		parser.parseBlock()

		return
	}

	parser.reportExpectedToken(lexer.TokenLBrace, help)
}

func (parser *parser) parseStmt() {
	parser.parseStmtMode(false)
}

func (parser *parser) parseStmtMode(allowTailExpr bool) {
	kind := parser.peekKind()

	if parser.parseDeclOrLoopPrefixStmt(kind) {
		return
	}

	if kind == lexer.TokenDollar && parser.looksLikeMetaVarStmt() {
		parser.parseMetaVarStmt()

		return
	}

	if kind == lexer.TokenKeywordStatic {
		parser.parseStaticStmt()

		return
	}

	if parser.parseControlFlowStmt(kind) {
		return
	}

	if kind == lexer.TokenSemicolon {
		parser.reportExpected(diagCodeExpectedStmt, "statement", "remove stray `;`")
		parser.skipIntoErrorNode(isStmtSync)

		return
	}

	parser.parseSimpleStmtMode(true, allowTailExpr)
}

func (parser *parser) parseDeclOrLoopPrefixStmt(kind lexer.TokenKind) bool {
	if kind == lexer.TokenLBrace {
		parser.parseBlock()

		return true
	}

	if kind == lexer.TokenKeywordVar {
		parser.parseBindingDecl(cst.NodeVarDecl, lexer.TokenKeywordVar, true)

		return true
	}

	if kind == lexer.TokenKeywordConst {
		parser.parseBindingDecl(cst.NodeConstDecl, lexer.TokenKeywordConst, true)

		return true
	}

	if parser.isLabeledForAhead() {
		parser.parseLabeledForStmt()

		return true
	}

	if parser.isLabeledWhileLetAhead() {
		parser.parseLabeledWhileLetStmt()

		return true
	}

	if parser.isWhileLetAhead() {
		parser.parseWhileLetStmt(parser.checkpoint(), false)

		return true
	}

	return false
}

func (parser *parser) parseStaticStmt() {
	nextKind := parser.peekNthKind(1)

	if nextKind == lexer.TokenKeywordIf {
		parser.parseStaticIfStmt()

		return
	}

	if nextKind == lexer.TokenKeywordFor {
		parser.parseStaticForStmt()

		return
	}

	if nextKind == lexer.TokenKeywordSwitch {
		parser.parseStaticSwitchStmt()

		return
	}

	parser.reportExpected(
		diagCodeExpectedStmt,
		"`if`, `for`, or `switch` after `static`",
		"use `static if (...) { ... }`, `static for (...) { ... }`, or `static switch (...) { ... }`",
	)
	parser.skipIntoErrorNode(isStmtSync)
}

func (parser *parser) parseStaticIfStmt() {
	parser.startNode(cst.NodeStaticIfStmt)
	parser.bump() // Consume `static`.
	parser.bump() // Consume `if`.
	parser.expect(lexer.TokenLParen, "wrap `static if` condition in `(...)`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close `static if` condition with `)`")
	parser.parseExpectedBlock("add `{ ... }` body for `static if`")

	if parser.eat(lexer.TokenKeywordElse) {
		if parser.at(lexer.TokenKeywordStatic) && parser.peekNthKind(1) == lexer.TokenKeywordIf {
			parser.parseStaticIfStmt()
		} else {
			parser.parseExpectedBlock("add `{ ... }` body after `else`")
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseStaticForStmt() {
	parser.startNode(cst.NodeStaticForStmt)
	parser.bump() // Consume `static`.
	parser.bump() // Consume `for`.
	parser.expect(lexer.TokenLParen, "wrap `static for` header in `(...)`")
	parser.expect(lexer.TokenKeywordConst, "use `const <ident> in <expr>` in `static for`")
	parser.expect(lexer.TokenIdent, "provide a loop binding identifier in `static for`")
	parser.expect(lexer.TokenKeywordIn, "expected `in` in `static for`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close `static for` header with `)`")
	parser.parseExpectedBlock("add `{ ... }` body for `static for`")
	parser.builder.FinishNode()
}

func (parser *parser) parseStaticSwitchStmt() {
	parser.startNode(cst.NodeStaticSwitchStmt)
	parser.bump() // Consume `static`.
	parser.bump() // Consume `switch`.
	parser.expect(lexer.TokenLParen, "wrap `static switch` target in `(...)`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close `static switch` target with `)`")

	if parser.expect(lexer.TokenLBrace, "add `{ ... }` body for `static switch`") {
		for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
			before := parser.mark()

			if parser.at(lexer.TokenKeywordCase) || parser.at(lexer.TokenKeywordDefault) {
				parser.parseSwitchStmtCase()
			} else {
				parser.reportExpected(diagCodeExpectedStmt, "`case` or `default`", "add `case <pattern>:` or `default:`")
				parser.skipIntoErrorNode(isStmtSync)
			}

			if parser.mark() == before {
				parser.skipIntoErrorNode(isStmtSync)
			}
		}

		parser.expect(lexer.TokenRBrace, "close `static switch` body with `}`")
	}

	parser.builder.FinishNode()
}

func (parser *parser) isLabeledForAhead() bool {
	const labeledForKeywordOffset = 2

	return parser.at(lexer.TokenIdent) &&
		parser.peekNthKind(1) == lexer.TokenColon &&
		parser.peekNthKind(labeledForKeywordOffset) == lexer.TokenKeywordFor
}

func (parser *parser) parseControlFlowStmt(kind lexer.TokenKind) bool {
	if kind == lexer.TokenKeywordReturn {
		parser.parseReturnStmt()

		return true
	}

	if kind == lexer.TokenKeywordIf {
		parser.parseIfStmt()

		return true
	}

	if kind == lexer.TokenKeywordFor {
		parser.parseForStmt(parser.checkpoint(), false)

		return true
	}

	if kind == lexer.TokenKeywordSwitch {
		parser.parseSwitchStmt()

		return true
	}

	if kind == lexer.TokenKeywordDefer || kind == lexer.TokenKeywordErrdefer {
		parser.parseDeferStmt()

		return true
	}

	if kind == lexer.TokenKeywordBreak {
		parser.parseBreakStmt()

		return true
	}

	if kind == lexer.TokenKeywordContinue {
		parser.parseContinueStmt()

		return true
	}

	return false
}

func (parser *parser) parseBindingDecl(
	nodeKind cst.NodeKind,
	keyword lexer.TokenKind,
	requireSemicolon bool,
) {
	parser.parseBindingDeclAt(nodeKind, keyword, false, requireSemicolon, parser.checkpoint(), false)
}

func (parser *parser) parseBindingDeclAt(
	nodeKind cst.NodeKind,
	keyword lexer.TokenKind,
	hasPublic bool,
	requireSemicolon bool,
	checkpoint cst.Checkpoint,
	hasAttrs bool,
) {
	parser.startDeclNode(nodeKind, checkpoint, hasAttrs)

	if hasPublic {
		parser.bump() // Consume `public`.
	}

	keywordTok := parser.bump() // Consume `var` or `const`.

	if parser.at(lexer.TokenLParen) {
		parser.parseTuplePattern()
	} else {
		parser.eat(lexer.TokenDollar)
		parser.expect(lexer.TokenIdent, "provide a binding name")
	}

	hasType := false
	if parser.eat(lexer.TokenColon) {
		hasType = parser.parseType()
	}

	hasInit := false
	if parser.eat(lexer.TokenEqual) {
		hasInit = true

		parser.parseExpr()
	}

	parser.validateBindingDecl(keyword, keywordTok, hasType, hasInit)

	if requireSemicolon {
		parser.expectSemicolon()
	}

	parser.builder.FinishNode()
}

func (parser *parser) validateBindingDecl(
	keyword lexer.TokenKind,
	keywordTok lexer.Token,
	hasType bool,
	hasInit bool,
) {
	if keyword == lexer.TokenKeywordConst && !hasInit {
		parser.reportErrorAt(
			diagCodeInvalidBinding,
			"`const` declaration requires an initializer",
			"missing `= <expr>` initializer",
			"initialize the constant with `= <expr>`",
			keywordTok,
		)

		return
	}

	if keyword == lexer.TokenKeywordVar && !hasType && !hasInit {
		parser.reportErrorAt(
			diagCodeInvalidBinding,
			"`var` declaration requires a type annotation or an initializer",
			"missing `: <Type>` or `= <expr>`",
			"add a type annotation `: <Type>` or an initializer `= <expr>`",
			keywordTok,
		)
	}
}

func (parser *parser) parseReturnStmt() {
	parser.startNode(cst.NodeReturnStmt)
	parser.bump() // Consume `return`.

	if !parser.at(lexer.TokenSemicolon) && !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
		parser.parseExpr()
	}

	parser.expectSemicolon()
	parser.builder.FinishNode()
}

func (parser *parser) isLabeledWhileLetAhead() bool {
	const labeledWhileOffset = 2

	return parser.at(lexer.TokenIdent) &&
		parser.peekNthKind(1) == lexer.TokenColon &&
		parser.peekNthContextualIdent(labeledWhileOffset, "while")
}

func (parser *parser) isWhileLetAhead() bool {
	if !parser.atContextualIdent("while") {
		return false
	}

	if parser.peekNthContextualIdent(1, "let") {
		return true
	}

	const parenLetOffset = 2

	return parser.peekNthKind(1) == lexer.TokenLParen &&
		parser.peekNthContextualIdent(parenLetOffset, "let")
}

func (parser *parser) peekNthContextualIdent(offset int, want string) bool {
	tok := parser.peekNthToken(offset)
	if tok.Kind != lexer.TokenIdent {
		return false
	}

	text, err := parser.file.Slice(tok.Span)

	return err == nil && text == want
}

func (parser *parser) parseLabeledWhileLetStmt() {
	checkpoint := parser.checkpoint()
	parser.bump() // Consume label identifier.
	parser.bump() // Consume `:`.
	parser.parseWhileLetStmt(checkpoint, true)
}

func (parser *parser) parseWhileLetStmt(checkpoint cst.Checkpoint, hasLabel bool) {
	parser.startDeclNode(cst.NodeWhileLetStmt, checkpoint, hasLabel)
	parser.bump() // Consume `while`.
	parser.parseLetPatternCondition()
	parser.parseExpectedBlock("add `{ ... }` body for `while let`")
	parser.builder.FinishNode()
}

func (parser *parser) parseLetPatternCondition() {
	hasParen := parser.eat(lexer.TokenLParen)
	parser.bump() // Consume `let`.
	parser.parsePattern()
	parser.expect(lexer.TokenEqual, "use `=` between pattern and target expression in `let` condition")
	parser.parseExpr()

	if hasParen {
		parser.expect(lexer.TokenRParen, "close `let` condition with `)`")
	}
}

func (parser *parser) parseIfStmt() {
	parser.startNode(cst.NodeIfStmt)
	parser.bump() // Consume `if`.

	if parser.atIfLetHeader() {
		parser.parseLetPatternCondition()
	} else {
		parser.expect(lexer.TokenLParen, "wrap the `if` condition in parentheses `(...)`")
		parser.parseExpr()
		parser.expect(lexer.TokenRParen, "close the `if` condition with `)`")
	}

	parser.parseExpectedBlock("add a `{ ... }` block for the `if` branch")

	if parser.at(lexer.TokenKeywordElse) {
		parser.parseElseClause()
	}

	parser.builder.FinishNode()
}

func (parser *parser) atIfLetHeader() bool {
	if parser.atContextualIdent("let") {
		return true
	}

	return parser.at(lexer.TokenLParen) && parser.peekNthContextualIdent(1, "let")
}

func (parser *parser) parseElseClause() {
	parser.startNode(cst.NodeElseClause)
	parser.bump() // Consume `else`.

	if parser.at(lexer.TokenKeywordIf) {
		parser.parseIfStmt()
	} else {
		parser.parseExpectedBlock("add a `{ ... }` block or `if (...)` after `else`")
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseLabeledForStmt() {
	checkpoint := parser.checkpoint()
	parser.bump() // Consume label identifier.
	parser.bump() // Consume `:`.
	parser.parseForStmt(checkpoint, true)
}

func (parser *parser) isForInAhead() bool {
	if !parser.at(lexer.TokenKeywordFor) || parser.peekNthKind(1) != lexer.TokenLParen {
		return false
	}

	const (
		forInBindKindOffset = 2
		forInIdentOffset    = 3
		forInKeywordOffset  = 4
	)

	bindKind := parser.peekNthKind(forInBindKindOffset)
	if bindKind != lexer.TokenKeywordConst && bindKind != lexer.TokenKeywordVar {
		return false
	}

	return parser.peekNthKind(forInIdentOffset) == lexer.TokenIdent &&
		parser.peekNthKind(forInKeywordOffset) == lexer.TokenKeywordIn
}

func (parser *parser) parseForStmt(checkpoint cst.Checkpoint, hasLabel bool) {
	if parser.isForInAhead() {
		parser.parseForInStmt(checkpoint, hasLabel)

		return
	}

	parser.startDeclNode(cst.NodeForStmt, checkpoint, hasLabel)
	parser.bump() // Consume `for`.

	if parser.at(lexer.TokenLParen) {
		parser.parseForHeader()
	}

	parser.parseExpectedBlock("add a `{ ... }` loop body")
	parser.builder.FinishNode()
}

func (parser *parser) parseForInStmt(checkpoint cst.Checkpoint, hasLabel bool) {
	parser.startDeclNode(cst.NodeForInStmt, checkpoint, hasLabel)
	parser.bump() // Consume `for`.
	parser.bump() // Consume `(`.
	parser.bump() // Consume `const` or `var`.
	parser.bump() // Consume binding ident.
	parser.bump() // Consume `in`.
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close the `for` header with `)`")
	parser.parseExpectedBlock("add a `{ ... }` loop body")
	parser.builder.FinishNode()
}

func (parser *parser) parseForHeader() {
	parser.bump() // Consume `(`.

	if parser.at(lexer.TokenRParen) {
		parser.reportExpected(diagCodeExpectedExpr, "loop condition or clauses", "use `for { ... }` for an infinite loop")
		parser.bump() // Consume `)`.

		return
	}

	if parser.eat(lexer.TokenSemicolon) {
		parser.parseForCondAndPost()
		parser.expect(lexer.TokenRParen, "close the `for` header with `)`")

		return
	}

	if parser.at(lexer.TokenKeywordVar) || parser.at(lexer.TokenKeywordConst) {
		parser.startNode(cst.NodeForInit)

		if parser.at(lexer.TokenKeywordVar) {
			parser.parseBindingDecl(cst.NodeVarDecl, lexer.TokenKeywordVar, false)
		} else {
			parser.parseBindingDecl(cst.NodeConstDecl, lexer.TokenKeywordConst, false)
		}

		parser.builder.FinishNode()

		if parser.expect(lexer.TokenSemicolon, "separate `for` clauses with `;`") {
			parser.parseForCondAndPost()
		}

		parser.expect(lexer.TokenRParen, "close the `for` header with `)`")

		return
	}

	parser.parseForFirstClause()
	parser.expect(lexer.TokenRParen, "close the `for` header with `)`")
}

func (parser *parser) parseForFirstClause() {
	checkpoint := parser.checkpoint()

	if !parser.parseExpr() {
		parser.skipUntilErrorNode(func(kind lexer.TokenKind) bool {
			return kind == lexer.TokenSemicolon || kind == lexer.TokenRParen || kind == lexer.TokenLBrace
		})

		if parser.eat(lexer.TokenSemicolon) {
			parser.parseForCondAndPost()
		}

		return
	}

	if isAssignOp(parser.peekKind()) {
		parser.builder.StartNodeAt(checkpoint, cst.NodeAssignStmt)
		parser.bump()
		parser.parseExpr()
		parser.builder.FinishNode()

		parser.wrapForInitAndContinue(checkpoint)

		return
	}

	if parser.at(lexer.TokenPlusPlus) || parser.at(lexer.TokenMinusMinus) {
		parser.builder.StartNodeAt(checkpoint, cst.NodeIncDecStmt)
		parser.bump()
		parser.builder.FinishNode()

		parser.wrapForInitAndContinue(checkpoint)

		return
	}

	if parser.at(lexer.TokenSemicolon) {
		parser.builder.StartNodeAt(checkpoint, cst.NodeExprStmt)
		parser.builder.FinishNode()

		parser.wrapForInitAndContinue(checkpoint)

		return
	}

	parser.builder.StartNodeAt(checkpoint, cst.NodeForCond)
	parser.builder.FinishNode()
}

func (parser *parser) wrapForInitAndContinue(checkpoint cst.Checkpoint) {
	parser.builder.StartNodeAt(checkpoint, cst.NodeForInit)
	parser.builder.FinishNode()

	if parser.expect(lexer.TokenSemicolon, "separate `for` clauses with `;`") {
		parser.parseForCondAndPost()
	}
}

func (parser *parser) parseForCondAndPost() {
	if !parser.at(lexer.TokenSemicolon) && !parser.at(lexer.TokenRParen) && !parser.atEOF() {
		parser.startNode(cst.NodeForCond)
		parser.parseExpr()
		parser.builder.FinishNode()
	}

	if !parser.expect(lexer.TokenSemicolon, "separate `for` clauses with `;`") {
		return
	}

	if !parser.at(lexer.TokenRParen) && !parser.atEOF() {
		parser.startNode(cst.NodeForPost)

		switch {
		case parser.at(lexer.TokenKeywordVar):
			parser.parseBindingDecl(cst.NodeVarDecl, lexer.TokenKeywordVar, false)
		case parser.at(lexer.TokenKeywordConst):
			parser.parseBindingDecl(cst.NodeConstDecl, lexer.TokenKeywordConst, false)
		default:
			parser.parseSimpleStmt(false)
		}

		parser.builder.FinishNode()
	}
}

func (parser *parser) parseDeferStmt() {
	parser.startNode(cst.NodeDeferStmt)
	parser.bump() // Consume `defer` or `errdefer`.
	parser.parseStmt()
	parser.builder.FinishNode()
}

func (parser *parser) parseSwitchStmt() {
	parser.startNode(cst.NodeSwitchStmt)
	parser.bump() // Consume `switch`.

	parser.expect(lexer.TokenLParen, "wrap the `switch` target in parentheses `(...)`")
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close the `switch` target with `)`")

	if parser.expect(lexer.TokenLBrace, "open `switch` body with `{`") {
		for !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
			before := parser.mark()

			if parser.at(lexer.TokenKeywordCase) || parser.at(lexer.TokenKeywordDefault) {
				parser.parseSwitchStmtCase()
			} else {
				parser.reportExpected(diagCodeExpectedStmt, "`case` or `default`", "")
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

func (parser *parser) parseSwitchStmtCase() {
	parser.startNode(cst.NodeSwitchCase)

	if parser.eat(lexer.TokenKeywordCase) {
		parser.parsePatternList()

		if parser.eat(lexer.TokenKeywordIf) {
			parser.parseExpr()
		}
	} else {
		parser.bump() // Consume `default`.
	}

	parser.expect(lexer.TokenColon, "terminate case header with `:`")

	for !parser.at(lexer.TokenKeywordCase) &&
		!parser.at(lexer.TokenKeywordDefault) &&
		!parser.at(lexer.TokenRBrace) &&
		!parser.atEOF() {
		before := parser.mark()

		parser.parseStmt()

		if parser.mark() == before {
			parser.skipIntoErrorNode(isStmtSync)
		}
	}

	parser.builder.FinishNode()
}

func (parser *parser) parseBreakStmt() {
	parser.startNode(cst.NodeBreakStmt)
	parser.bump() // Consume `break`.

	switch {
	case parser.eat(lexer.TokenColon):
		parser.expect(lexer.TokenIdent, "provide a label name after `:` in `break`")

		if !parser.at(lexer.TokenSemicolon) && !parser.at(lexer.TokenRBrace) && !parser.atEOF() {
			parser.parseExpr()
		}
	case parser.at(lexer.TokenIdent) && parser.peekNthKind(1) == lexer.TokenSemicolon:
		parser.bump() // Legacy `break label;` or single-ident value break (disambiguated in sema).
	case !parser.at(lexer.TokenSemicolon) && !parser.at(lexer.TokenRBrace) && !parser.atEOF():
		parser.parseExpr()
	}

	parser.expectSemicolon()
	parser.builder.FinishNode()
}

func (parser *parser) parseContinueStmt() {
	parser.startNode(cst.NodeContinueStmt)
	parser.bump() // Consume `continue`.
	parser.eat(lexer.TokenColon)
	parser.eat(lexer.TokenIdent)
	parser.expectSemicolon()
	parser.builder.FinishNode()
}

func (parser *parser) looksLikeMetaVarStmt() bool {
	if !parser.at(lexer.TokenDollar) || parser.peekNthKind(1) != lexer.TokenIdent {
		return false
	}

	const metaVarAfterOffset = 2

	nextKind := parser.peekNthKind(metaVarAfterOffset)
	if nextKind == lexer.TokenIdent {
		return !parser.peekNthContextualIdent(metaVarAfterOffset, "is")
	}

	return isMetaVarStmtFollow(nextKind)
}

func isMetaVarStmtFollow(kind lexer.TokenKind) bool {
	followKinds := [...]lexer.TokenKind{
		lexer.TokenSemicolon,
		lexer.TokenRBrace,
		lexer.TokenLBrace,
		lexer.TokenEOF,
		lexer.TokenKeywordVar,
		lexer.TokenKeywordConst,
		lexer.TokenKeywordReturn,
		lexer.TokenKeywordIf,
		lexer.TokenKeywordFor,
		lexer.TokenKeywordSwitch,
		lexer.TokenKeywordCase,
		lexer.TokenKeywordDefault,
		lexer.TokenKeywordStatic,
		lexer.TokenKeywordDefer,
		lexer.TokenKeywordErrdefer,
		lexer.TokenKeywordBreak,
		lexer.TokenKeywordContinue,
		lexer.TokenDollar,
	}

	return slices.Contains(followKinds[:], kind)
}

func (parser *parser) parseMetaVarStmt() {
	parser.startNode(cst.NodeMetaVarStmt)
	parser.bump() // Consume `$`.
	parser.bump() // Consume ident.
	parser.eat(lexer.TokenSemicolon)
	parser.builder.FinishNode()
}

func (parser *parser) parseSimpleStmt(requireSemicolon bool) {
	parser.parseSimpleStmtMode(requireSemicolon, false)
}

func (parser *parser) parseSimpleStmtMode(requireSemicolon bool, allowTailExpr bool) {
	checkpoint := parser.checkpoint()

	if !parser.parseExpr() {
		parser.skipIntoErrorNode(isStmtSync)

		return
	}

	if isAssignOp(parser.peekKind()) {
		parser.builder.StartNodeAt(checkpoint, cst.NodeAssignStmt)
		parser.bump() // Consume assignment operator.
		parser.parseExpr()

		if requireSemicolon {
			parser.expectSemicolon()
		}

		parser.builder.FinishNode()

		return
	}

	if parser.at(lexer.TokenPlusPlus) || parser.at(lexer.TokenMinusMinus) {
		parser.builder.StartNodeAt(checkpoint, cst.NodeIncDecStmt)
		parser.bump() // Consume `++` or `--`.

		if requireSemicolon {
			parser.expectSemicolon()
		}

		parser.builder.FinishNode()

		return
	}

	parser.builder.StartNodeAt(checkpoint, cst.NodeExprStmt)
	parser.maybeExpectSimpleStmtSemi(requireSemicolon, allowTailExpr)
	parser.builder.FinishNode()
}

func (parser *parser) maybeExpectSimpleStmtSemi(requireSemicolon bool, allowTailExpr bool) {
	if !requireSemicolon || parser.lastExprEndedWithBlock {
		return
	}

	if allowTailExpr && parser.at(lexer.TokenRBrace) {
		return
	}

	parser.expectSemicolon()
}

func (parser *parser) expectSemicolon() {
	parser.expect(lexer.TokenSemicolon, "terminate the statement with `;`")
}

func isAssignOp(kind lexer.TokenKind) bool {
	assignOps := [...]lexer.TokenKind{
		lexer.TokenEqual,
		lexer.TokenPlusEqual,
		lexer.TokenMinusEqual,
		lexer.TokenStarEqual,
		lexer.TokenSlashEqual,
		lexer.TokenPercentEqual,
		lexer.TokenLessLessEqual,
		lexer.TokenGreaterGreaterEqual,
		lexer.TokenAmpEqual,
		lexer.TokenPipeEqual,
		lexer.TokenCaretEqual,
	}

	return slices.Contains(assignOps[:], kind)
}
