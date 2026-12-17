package parser

import (
	"slices"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
)

const (
	bpLowest    = 0
	bpLogicalOr = 10
	bpLogicalAn = 20
	bpCompare   = 30
	bpBitOr     = 40
	bpBitXor    = 50
	bpBitAnd    = 60
	bpShift     = 70
	bpAdd       = 80
	bpMul       = 90
	bpPrefix    = 100
)

func (parser *parser) parseExpr() bool {
	return parser.parseExprBP(bpLowest)
}

func (parser *parser) parseExprBP(minBP int) bool {
	parser.lastExprEndedWithBlock = false
	checkpoint := parser.checkpoint()

	allowTypeArgs, ok := parser.parsePrefixExpr()
	if !ok {
		return false
	}

	parser.parsePostfixLoop(checkpoint, allowTypeArgs)

	for {
		leftBP, rightBP, isInfix := infixBindingPower(parser.peekKind())
		if !isInfix || leftBP < minBP {
			break
		}

		parser.lastExprEndedWithBlock = false
		parser.builder.StartNodeAt(checkpoint, cst.NodeBinaryExpr)
		parser.bump() // Consume infix operator.
		parser.parseExprBP(rightBP)
		parser.builder.FinishNode()
	}

	return true
}

func (parser *parser) parsePrefixExpr() (bool, bool) {
	kind := parser.peekKind()

	if kind == lexer.TokenIdent || kind == lexer.TokenKeywordMacro {
		parser.startNode(cst.NodeIdentExpr)
		parser.bump()
		parser.builder.FinishNode()

		return true, true
	}

	if kind.IsLiteral() {
		parser.startNode(cst.NodeLiteralExpr)
		parser.bump()
		parser.builder.FinishNode()

		return false, true
	}

	if kind == lexer.TokenLParen {
		parser.parseParenExpr()

		return false, true
	}

	if isUnaryPrefixOp(kind) {
		parser.parseUnaryExpr()

		return false, true
	}

	return parser.parseCompoundPrefixExpr(kind)
}

func isUnaryPrefixOp(kind lexer.TokenKind) bool {
	unaryOps := [...]lexer.TokenKind{
		lexer.TokenPlus,
		lexer.TokenMinus,
		lexer.TokenBang,
		lexer.TokenTilde,
		lexer.TokenAmp,
	}

	return slices.Contains(unaryOps[:], kind)
}

func (parser *parser) parseParenExpr() {
	parser.startNode(cst.NodeParenExpr)
	parser.bump() // Consume `(`.

	if !parser.at(lexer.TokenRParen) {
		parser.parseExpr()
	} else {
		parser.reportExpected(diagCodeExpectedExpr, "expression inside `()`", "")
	}

	parser.expect(lexer.TokenRParen, "close the parenthesized expression with `)`")
	parser.builder.FinishNode()
}

func (parser *parser) parseUnaryExpr() {
	parser.startNode(cst.NodeUnaryExpr)
	parser.bump() // Consume unary operator.
	parser.parseExprBP(bpPrefix)
	parser.builder.FinishNode()
}

func (parser *parser) parsePostfixLoop(checkpoint cst.Checkpoint, allowTypeArgs bool) {
	canHaveTypeArgs := allowTypeArgs

	for {
		kind := parser.peekKind()

		if handled, nextAllow := parser.parsePrimaryPostfix(checkpoint, kind, canHaveTypeArgs); handled {
			canHaveTypeArgs = nextAllow

			continue
		}

		if parser.parseCompoundPostfix(checkpoint, kind) {
			canHaveTypeArgs = false

			continue
		}

		return
	}
}

func (parser *parser) parsePrimaryPostfix(
	checkpoint cst.Checkpoint,
	kind lexer.TokenKind,
	canHaveTypeArgs bool,
) (bool, bool) {
	if kind == lexer.TokenDot {
		if parser.peekNthKind(1) == lexer.TokenStar {
			parser.builder.StartNodeAt(checkpoint, cst.NodeDerefExpr)
			parser.bump() // Consume `.`.
			parser.bump() // Consume `*`.
			parser.builder.FinishNode()

			return true, false
		}

		parser.builder.StartNodeAt(checkpoint, cst.NodeSelectorExpr)
		parser.bump() // Consume `.`.
		parser.expect(lexer.TokenIdent, "provide a member name after `.`")
		parser.builder.FinishNode()

		return true, true
	}

	if kind == lexer.TokenLParen {
		parser.builder.StartNodeAt(checkpoint, cst.NodeCallExpr)
		parser.parseArgList()
		parser.builder.FinishNode()

		return true, false
	}

	if kind == lexer.TokenLess && canHaveTypeArgs {
		return parser.parseGenericPostfix(checkpoint)
	}

	return false, canHaveTypeArgs
}

func (parser *parser) parseGenericPostfix(checkpoint cst.Checkpoint) (bool, bool) {
	followKind, ok := parser.looksLikeTypeArgsFollow()
	if !ok {
		return false, true
	}

	if followKind == lexer.TokenLParen {
		parser.builder.StartNodeAt(checkpoint, cst.NodeCallExpr)
		parser.parseTypeArgList()
		parser.parseArgList()
		parser.builder.FinishNode()

		return true, false
	}

	if followKind == lexer.TokenDot {
		parser.builder.StartNodeAt(checkpoint, cst.NodeTypeInstExpr)
		parser.parseTypeArgList()
		parser.builder.FinishNode()

		return true, false
	}

	return false, true
}

func (parser *parser) parseArgList() {
	parser.startNode(cst.NodeArgList)

	if !parser.expect(lexer.TokenLParen, "add argument list `(...)`") {
		parser.builder.FinishNode()

		return
	}

	sync := isDelimitedItemSync(lexer.TokenRParen)
	atEnd := func() bool {
		return parser.at(lexer.TokenRParen) ||
			parser.atEOF() ||
			parser.at(lexer.TokenSemicolon) ||
			parser.at(lexer.TokenRBrace)
	}

	parser.parseCommaSeparated(atEnd, sync, parser.parseArg, "separate arguments with `,`")
	parser.expect(lexer.TokenRParen, "close the argument list with `)`")
	parser.builder.FinishNode()
}

func (parser *parser) parseArg() {
	parser.startNode(cst.NodeArg)

	if parser.at(lexer.TokenIdent) && parser.peekNthKind(1) == lexer.TokenColon {
		parser.bump() // Consume label.
		parser.bump() // Consume `:`.
		parser.parseExpr()
		parser.builder.FinishNode()

		return
	}

	firstTok := parser.peekToken()
	parser.reportErrorAt(
		diagCodeMissingArgLabel,
		"call arguments must be named (`label: expr`)",
		"missing argument label before expression",
		"prefix the argument with `<param_name>:`",
		firstTok,
	)

	if !parser.parseExpr() && !isExprTerminator(parser.peekKind()) {
		parser.skipIntoErrorNode(isDelimitedItemSync(lexer.TokenRParen))
	}

	parser.builder.FinishNode()
}

func infixBindingPower(kind lexer.TokenKind) (int, int, bool) {
	if leftBP, ok := logicalOrCompareBP(kind); ok {
		return leftBP, leftBP + 1, true
	}

	if leftBP, ok := bitwiseBP(kind); ok {
		return leftBP, leftBP + 1, true
	}

	if leftBP, ok := arithBP(kind); ok {
		return leftBP, leftBP + 1, true
	}

	return 0, 0, false
}

func logicalOrCompareBP(kind lexer.TokenKind) (int, bool) {
	if kind == lexer.TokenPipePipe {
		return bpLogicalOr, true
	}

	if kind == lexer.TokenAmpAmp {
		return bpLogicalAn, true
	}

	compareOps := [...]lexer.TokenKind{
		lexer.TokenEqualEqual,
		lexer.TokenBangEqual,
		lexer.TokenLess,
		lexer.TokenLessEqual,
		lexer.TokenGreater,
		lexer.TokenGreaterEqual,
	}

	if slices.Contains(compareOps[:], kind) {
		return bpCompare, true
	}

	return 0, false
}

func bitwiseBP(kind lexer.TokenKind) (int, bool) {
	if kind == lexer.TokenPipe {
		return bpBitOr, true
	}

	if kind == lexer.TokenCaret {
		return bpBitXor, true
	}

	if kind == lexer.TokenAmp {
		return bpBitAnd, true
	}

	if kind == lexer.TokenLessLess || kind == lexer.TokenGreaterGreater {
		return bpShift, true
	}

	return 0, false
}

func arithBP(kind lexer.TokenKind) (int, bool) {
	if kind == lexer.TokenPlus || kind == lexer.TokenMinus {
		return bpAdd, true
	}

	if kind == lexer.TokenStar || kind == lexer.TokenSlash || kind == lexer.TokenPercent {
		return bpMul, true
	}

	return 0, false
}

// typeLookahead performs read-only speculative lookahead over non-trivia tokens
// to disambiguate generic call/instantiation type arguments `callee<T>(...)` / `Type<T>.m`
// from `<` comparisons.
type typeLookahead struct {
	source        *parser
	offset        int
	pendingAngles int
}

func (parser *parser) looksLikeTypeArgsFollow() (lexer.TokenKind, bool) {
	if !parser.at(lexer.TokenLess) {
		return lexer.TokenInvalid, false
	}

	scanner := typeLookahead{
		source:        parser,
		offset:        0,
		pendingAngles: 0,
	}

	if !scanner.scanTypeArgList() {
		return lexer.TokenInvalid, false
	}

	follow := scanner.peekKind()
	if follow == lexer.TokenLParen || follow == lexer.TokenDot {
		return follow, true
	}

	return lexer.TokenInvalid, false
}

func (scanner *typeLookahead) peekKind() lexer.TokenKind {
	if scanner.pendingAngles > 0 {
		return lexer.TokenGreater
	}

	return scanner.source.peekNthKind(scanner.offset)
}

func (scanner *typeLookahead) consume() {
	if scanner.pendingAngles > 0 {
		scanner.pendingAngles--

		return
	}

	kind := scanner.source.peekNthKind(scanner.offset)
	if kind != lexer.TokenEOF {
		scanner.offset++
	}
}

func (scanner *typeLookahead) consumeRightAngle() bool {
	if scanner.pendingAngles > 0 {
		scanner.pendingAngles--

		return true
	}

	kind := scanner.source.peekNthKind(scanner.offset)
	if kind == lexer.TokenGreater {
		scanner.offset++

		return true
	}

	if kind == lexer.TokenGreaterGreater {
		scanner.offset++
		scanner.pendingAngles = 1

		return true
	}

	return false
}

func (scanner *typeLookahead) scanTypeArgList() bool {
	if scanner.peekKind() != lexer.TokenLess {
		return false
	}

	scanner.consume() // Consume `<`.

	if scanner.peekKind() == lexer.TokenGreater || scanner.peekKind() == lexer.TokenGreaterGreater {
		return false
	}

	for {
		if !scanner.scanType() {
			return false
		}

		if scanner.peekKind() == lexer.TokenComma {
			scanner.consume()

			if scanner.consumeRightAngle() {
				return true
			}

			continue
		}

		return scanner.consumeRightAngle()
	}
}

func (scanner *typeLookahead) scanType() bool {
	kind := scanner.peekKind()

	if kind == lexer.TokenStar {
		scanner.consume()

		if scanner.peekKind() == lexer.TokenKeywordConst {
			scanner.consume()
		}

		return scanner.scanType()
	}

	if kind == lexer.TokenLBracket {
		return scanner.scanSliceOrArrayType()
	}

	if kind == lexer.TokenKeywordFunction {
		return scanner.scanFuncType()
	}

	if kind == lexer.TokenIdent || kind == lexer.TokenKeywordMacro {
		return scanner.scanNamedType()
	}

	return false
}

func (scanner *typeLookahead) scanSliceOrArrayType() bool {
	scanner.consume() // `[`

	if scanner.peekKind() == lexer.TokenRBracket {
		scanner.consume() // `]`

		if scanner.peekKind() == lexer.TokenKeywordConst {
			scanner.consume()
		}

		return scanner.scanType()
	}

	depth := 1
	for depth > 0 {
		tok := scanner.peekKind()
		if tok == lexer.TokenEOF {
			return false
		}

		if tok == lexer.TokenLBracket {
			depth++
		}

		if tok == lexer.TokenRBracket {
			depth--
		}

		scanner.consume()
	}

	return scanner.scanType()
}

func (scanner *typeLookahead) scanFuncType() bool {
	scanner.consume() // `function`

	if scanner.peekKind() != lexer.TokenLParen {
		return false
	}

	depth := 0

	for {
		tok := scanner.peekKind()
		if tok == lexer.TokenEOF {
			return false
		}

		if tok == lexer.TokenLParen {
			depth++
		} else if tok == lexer.TokenRParen {
			depth--

			scanner.consume()

			if depth == 0 {
				break
			}

			continue
		}

		scanner.consume()
	}

	if scanner.peekKind() == lexer.TokenColon {
		scanner.consume()

		return scanner.scanType()
	}

	return true
}

func (scanner *typeLookahead) scanNamedType() bool {
	scanner.consume()

	for scanner.peekKind() == lexer.TokenDot {
		scanner.consume()

		if scanner.peekKind() != lexer.TokenIdent {
			return false
		}

		scanner.consume()
	}

	if scanner.peekKind() == lexer.TokenLess {
		return scanner.scanTypeArgList()
	}

	return true
}
