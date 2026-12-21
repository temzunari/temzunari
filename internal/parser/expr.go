package parser

import (
	"slices"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
)

const (
	bpLowest    = 0
	bpRange     = 5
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
	if !parser.enterNesting() {
		parser.leaveNesting()
		parser.bumpErrorToken()

		return false
	}

	defer parser.leaveNesting()

	parser.lastExprEndedWithBlock = false
	checkpoint := parser.checkpoint()

	allowTypeArgs, ok := parser.parsePrefixExpr()
	if !ok {
		return false
	}

	parser.parsePostfixLoop(checkpoint, allowTypeArgs)

	for {
		if parser.atContextualIdent("is") && bpCompare >= minBP {
			parser.lastExprEndedWithBlock = false
			parser.builder.StartNodeAt(checkpoint, cst.NodeIsExpr)
			parser.bump() // Consume `is`.
			parser.parsePattern()
			parser.builder.FinishNode()

			continue
		}

		opKind := parser.peekKind()
		leftBP, rightBP, isInfix := infixBindingPower(opKind)

		if !isInfix || leftBP < minBP {
			break
		}

		parser.lastExprEndedWithBlock = false

		nodeKind := cst.NodeBinaryExpr
		if opKind == lexer.TokenDotDot || opKind == lexer.TokenDotDotEqual {
			nodeKind = cst.NodeRangeExpr
		}

		parser.builder.StartNodeAt(checkpoint, nodeKind)
		parser.bump() // Consume infix operator.
		parser.parseExprBP(rightBP)
		parser.builder.FinishNode()
	}

	return true
}

func (parser *parser) parsePrefixExpr() (bool, bool) {
	kind := parser.peekKind()

	if parser.parseSpecialIdentPrefix(kind) {
		return false, true
	}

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

func (parser *parser) parseSpecialIdentPrefix(kind lexer.TokenKind) bool {
	if kind != lexer.TokenIdent {
		return false
	}

	const secondLookahead = 2

	if parser.peekNthKind(1) == lexer.TokenColon {
		bodyKind := parser.peekNthKind(secondLookahead)

		if bodyKind == lexer.TokenLBrace {
			parser.parseLabeledBlockExpr(true)

			return true
		}

		if bodyKind == lexer.TokenKeywordFor {
			parser.parseLoopExpr(true)

			return true
		}
	}

	if parser.atContextualIdent("matches") &&
		parser.peekNthKind(1) == lexer.TokenBang &&
		parser.peekNthKind(secondLookahead) == lexer.TokenLParen {
		parser.parseMatchesExpr()

		return true
	}

	return false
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
	if parser.looksLikeTupleExpr() {
		parser.parseTupleExpr()

		return
	}

	parser.startNode(cst.NodeParenExpr)
	parser.bump() // Consume `(`.
	parser.parseExpr()
	parser.expect(lexer.TokenRParen, "close the parenthesized expression with `)`")
	parser.builder.FinishNode()
}

func (parser *parser) looksLikeTupleExpr() bool {
	if parser.peekNthKind(1) == lexer.TokenRParen {
		return true
	}

	depth := 0

	for offset := 1; ; offset++ {
		kind := parser.peekNthKind(offset)
		if kind == lexer.TokenEOF {
			return false
		}

		if isOpenDelim(kind) {
			depth++

			continue
		}

		if isCloseDelim(kind) {
			if depth == 0 {
				return false
			}

			depth--

			continue
		}

		if kind == lexer.TokenComma && depth == 0 {
			return true
		}
	}
}

func isOpenDelim(kind lexer.TokenKind) bool {
	return kind == lexer.TokenLParen || kind == lexer.TokenLBracket || kind == lexer.TokenLBrace
}

func isCloseDelim(kind lexer.TokenKind) bool {
	return kind == lexer.TokenRParen || kind == lexer.TokenRBracket || kind == lexer.TokenRBrace
}

func (parser *parser) parseTupleExpr() {
	parser.startNode(cst.NodeTupleExpr)
	parser.bump() // Consume `(`.

	sync := isDelimitedItemSync(lexer.TokenRParen)
	atEnd := func() bool {
		return parser.at(lexer.TokenRParen) || parser.atEOF() || parser.at(lexer.TokenSemicolon)
	}
	parseElem := func() {
		if !parser.parseExpr() {
			parser.skipIntoErrorNode(sync)
		}
	}

	parser.parseCommaSeparated(atEnd, sync, parseElem, "separate tuple elements with `,`")
	parser.expect(lexer.TokenRParen, "close tuple expression with `)`")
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

		if parser.at(lexer.TokenInt) || parser.at(lexer.TokenFloat) {
			parser.bump()
		} else {
			parser.expect(lexer.TokenIdent, "provide a member name after `.`")
		}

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

	if !parser.parseExpr() && !isExprTerminator(parser.peekKind()) {
		parser.skipIntoErrorNode(isDelimitedItemSync(lexer.TokenRParen))
	}

	parser.builder.FinishNode()
}

func infixBindingPower(kind lexer.TokenKind) (int, int, bool) {
	if kind == lexer.TokenDotDot || kind == lexer.TokenDotDotEqual {
		return bpRange, bpRange + 1, true
	}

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
	depth         int
}

func (parser *parser) looksLikeTypeArgsFollow() (lexer.TokenKind, bool) {
	if !parser.at(lexer.TokenLess) {
		return lexer.TokenInvalid, false
	}

	scanner := typeLookahead{
		source:        parser,
		offset:        0,
		pendingAngles: 0,
		depth:         0,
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

func (scanner *typeLookahead) peekNextKind() lexer.TokenKind {
	if scanner.pendingAngles > 1 {
		return lexer.TokenGreater
	}

	if scanner.pendingAngles == 1 {
		return scanner.source.peekNthKind(scanner.offset)
	}

	return scanner.source.peekNthKind(scanner.offset + 1)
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
		if !scanner.scanTypeArg() {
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

func (scanner *typeLookahead) scanTypeArg() bool {
	kind := scanner.peekKind()
	if kind == lexer.TokenIdent && scanner.peekNextKind() == lexer.TokenEqual {
		scanner.consume() // Consume associated type name.
		scanner.consume() // Consume `=`.

		return scanner.scanType()
	}

	if kind == lexer.TokenInt || kind == lexer.TokenByte ||
		kind == lexer.TokenKeywordTrue || kind == lexer.TokenKeywordFalse {
		scanner.consume()

		return true
	}

	if kind == lexer.TokenMinus {
		scanner.consume()

		if scanner.peekKind() == lexer.TokenInt {
			scanner.consume()

			return true
		}

		return false
	}

	return scanner.scanType()
}

func (scanner *typeLookahead) scanType() bool {
	scanner.depth++
	if scanner.depth > maxParseDepth {
		scanner.depth--

		return false
	}

	defer func() {
		scanner.depth--
	}()

	if !scanner.scanBaseType() {
		return false
	}

	if scanner.peekKind() == lexer.TokenCaret {
		scanner.consume()

		if scanner.peekKind() == lexer.TokenLBrace {
			scanner.consume()

			for scanner.peekKind() != lexer.TokenRBrace && scanner.peekKind() != lexer.TokenEOF {
				scanner.consume()
			}

			if scanner.peekKind() != lexer.TokenRBrace {
				return false
			}

			scanner.consume()
		}
	}

	return true
}

func (scanner *typeLookahead) scanBaseType() bool {
	kind := scanner.peekKind()

	if kind == lexer.TokenStar {
		return scanner.scanPointerType()
	}

	if kind == lexer.TokenKeywordDyn {
		scanner.consume()

		return scanner.scanNamedType()
	}

	if kind == lexer.TokenLBracket {
		return scanner.scanSliceOrArrayType()
	}

	if kind == lexer.TokenKeywordFunction {
		return scanner.scanFuncType()
	}

	if kind == lexer.TokenLParen {
		return scanner.scanTupleType()
	}

	if kind == lexer.TokenIdent || kind == lexer.TokenKeywordMacro {
		return scanner.scanNamedType()
	}

	return false
}

func (scanner *typeLookahead) scanPointerType() bool {
	scanner.consume()

	if scanner.peekKind() == lexer.TokenKeywordConst {
		scanner.consume()
	}

	if scanner.peekKind() == lexer.TokenKeywordDyn {
		scanner.consume()
	}

	return scanner.scanType()
}

func (scanner *typeLookahead) scanTupleType() bool {
	scanner.consume() // `(`

	if scanner.peekKind() == lexer.TokenRParen {
		scanner.consume()

		return true
	}

	for {
		if !scanner.scanType() {
			return false
		}

		if scanner.peekKind() == lexer.TokenComma {
			scanner.consume()

			if scanner.peekKind() == lexer.TokenRParen {
				scanner.consume()

				return true
			}

			continue
		}

		if scanner.peekKind() == lexer.TokenRParen {
			scanner.consume()

			return true
		}

		return false
	}
}

func (scanner *typeLookahead) scanSliceOrArrayType() bool {
	scanner.consume() // `[`

	if scanner.peekKind() == lexer.TokenStar {
		scanner.consume() // `*`

		if scanner.peekKind() != lexer.TokenRBracket {
			return false
		}

		scanner.consume() // `]`

		if scanner.peekKind() == lexer.TokenKeywordConst {
			scanner.consume()
		}

		return scanner.scanType()
	}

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
