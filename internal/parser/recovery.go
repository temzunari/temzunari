package parser

import (
	"fmt"
	"slices"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
)

const (
	diagCodeExpectedToken   = "E0101"
	diagCodeUnexpectedTop   = "E0102"
	diagCodeExpectedExpr    = "E0103"
	diagCodeExpectedType    = "E0104"
	diagCodeExpectedStmt    = "E0105"
	diagCodeMissingArgLabel = "E0106"
	diagCodeInvalidField    = "E0107"
	diagCodeInvalidBinding  = "E0108"
)

func (parser *parser) addDiagnostic(diagnostic diag.Diagnostic) {
	if parser.bag == nil {
		return
	}

	parser.bag.Add(diagnostic)
}

func (parser *parser) reportExpectedToken(expected lexer.TokenKind, help string) {
	found := parser.peekToken()
	message := fmt.Sprintf("expected `%s`, found %s", expected, describeToken(found.Kind))
	label := fmt.Sprintf("expected `%s` here", expected)

	diagnostic := diag.New(diag.SeverityError, message).
		WithCode(diagCodeExpectedToken).
		WithPrimaryLabel(found.Span, label)

	if help != "" {
		diagnostic = diagnostic.WithHelp(help)
	}

	parser.addDiagnostic(diagnostic)
}

func (parser *parser) reportExpected(code, what, help string) {
	found := parser.peekToken()
	message := fmt.Sprintf("expected %s, found %s", what, describeToken(found.Kind))
	label := fmt.Sprintf("expected %s here", what)

	diagnostic := diag.New(diag.SeverityError, message).
		WithCode(code).
		WithPrimaryLabel(found.Span, label)

	if help != "" {
		diagnostic = diagnostic.WithHelp(help)
	}

	parser.addDiagnostic(diagnostic)
}

func (parser *parser) reportErrorAt(code, message, label, help string, tok lexer.Token) {
	diagnostic := diag.New(diag.SeverityError, message).
		WithCode(code).
		WithPrimaryLabel(tok.Span, label)

	if help != "" {
		diagnostic = diagnostic.WithHelp(help)
	}

	parser.addDiagnostic(diagnostic)
}

// skipIntoErrorNode wraps at least one unexpected token (unless already at EOF)
// in a NodeError, advancing until stop returns true or EOF is reached.
func (parser *parser) skipIntoErrorNode(stop func(lexer.TokenKind) bool) {
	if parser.atEOF() {
		return
	}

	parser.startNode(cst.NodeError)
	parser.bump()

	for !parser.atEOF() && !stop(parser.peekKind()) {
		parser.bump()
	}

	parser.builder.FinishNode()
}

// skipUntilErrorNode wraps unexpected tokens in a NodeError until stop returns true
// or EOF is reached. Unlike skipIntoErrorNode, it consumes nothing when already at a stop token.
func (parser *parser) skipUntilErrorNode(stop func(lexer.TokenKind) bool) {
	if parser.atEOF() || stop(parser.peekKind()) {
		return
	}

	parser.skipIntoErrorNode(stop)
}

func (parser *parser) parseCommaSeparated(
	atEnd func() bool,
	sync func(lexer.TokenKind) bool,
	parseItem func(),
	sepHelp string,
) {
	for !atEnd() {
		before := parser.mark()

		parseItem()

		if parser.eat(lexer.TokenComma) {
			continue
		}

		if atEnd() {
			break
		}

		if parser.mark() == before {
			parser.skipIntoErrorNode(sync)

			continue
		}

		parser.reportExpectedToken(lexer.TokenComma, sepHelp)
		parser.skipUntilErrorNode(sync)
	}
}

func isTopLevelSync(kind lexer.TokenKind) bool {
	syncKinds := [...]lexer.TokenKind{
		lexer.TokenEOF,
		lexer.TokenRBrace,
		lexer.TokenAt,
		lexer.TokenKeywordImport,
		lexer.TokenKeywordPublic,
		lexer.TokenKeywordExtern,
		lexer.TokenKeywordFunction,
		lexer.TokenKeywordType,
		lexer.TokenKeywordTrait,
		lexer.TokenKeywordImplement,
		lexer.TokenKeywordStatic,
		lexer.TokenKeywordMacro,
		lexer.TokenKeywordVar,
		lexer.TokenKeywordConst,
	}

	return slices.Contains(syncKinds[:], kind)
}

func isStmtSync(kind lexer.TokenKind) bool {
	syncKinds := [...]lexer.TokenKind{
		lexer.TokenEOF,
		lexer.TokenRBrace,
		lexer.TokenSemicolon,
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
		lexer.TokenKeywordFunction,
		lexer.TokenKeywordType,
		lexer.TokenKeywordImport,
		lexer.TokenKeywordPublic,
	}

	return slices.Contains(syncKinds[:], kind)
}

func isFieldSync(kind lexer.TokenKind) bool {
	syncKinds := [...]lexer.TokenKind{
		lexer.TokenEOF,
		lexer.TokenRBrace,
		lexer.TokenKeywordPublic,
		lexer.TokenIdent,
	}

	return slices.Contains(syncKinds[:], kind)
}

func isDelimitedItemSync(closeKind lexer.TokenKind) func(lexer.TokenKind) bool {
	return func(kind lexer.TokenKind) bool {
		return kind == lexer.TokenEOF ||
			kind == lexer.TokenComma ||
			kind == closeKind ||
			kind == lexer.TokenSemicolon ||
			kind == lexer.TokenRBrace
	}
}

func isTypeArgSync(kind lexer.TokenKind) bool {
	syncKinds := [...]lexer.TokenKind{
		lexer.TokenEOF,
		lexer.TokenComma,
		lexer.TokenGreater,
		lexer.TokenGreaterGreater,
		lexer.TokenGreaterEqual,
		lexer.TokenGreaterGreaterEqual,
		lexer.TokenLParen,
		lexer.TokenRParen,
		lexer.TokenSemicolon,
		lexer.TokenRBrace,
	}

	return slices.Contains(syncKinds[:], kind)
}

func isExprTerminator(kind lexer.TokenKind) bool {
	terminators := [...]lexer.TokenKind{
		lexer.TokenEOF,
		lexer.TokenSemicolon,
		lexer.TokenComma,
		lexer.TokenRParen,
		lexer.TokenRBrace,
		lexer.TokenRBracket,
	}

	return slices.Contains(terminators[:], kind)
}

func describeToken(kind lexer.TokenKind) string {
	if kind == lexer.TokenEOF {
		return "end of file"
	}

	if kind == lexer.TokenIdent {
		return "identifier"
	}

	if kind == lexer.TokenInt {
		return "integer literal"
	}

	if kind == lexer.TokenFloat {
		return "float literal"
	}

	if kind == lexer.TokenByte {
		return "byte literal"
	}

	if kind == lexer.TokenString {
		return "string literal"
	}

	if kind == lexer.TokenInvalid {
		return "invalid token"
	}

	return fmt.Sprintf("`%s`", kind)
}
