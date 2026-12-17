// Package parser implements Temzunari's recursive-descent and Pratt parser,
// producing a lossless concrete syntax tree (CST) with error recovery.
package parser

import (
	"errors"
	"fmt"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

// ErrNilFile indicates Parse or ParseTokens received a nil source.File.
var ErrNilFile = errors.New("parser requires a non-nil source file")

// Parse tokenizes file and parses it into a lossless CST, collecting lexical
// and syntax diagnostics into bag. A nil bag is permitted when diagnostics are not needed.
func Parse(file *source.File, bag *diag.Bag) (*cst.Tree, error) {
	if file == nil {
		return nil, ErrNilFile
	}

	tokens := lexer.Tokenize(file, bag)

	return ParseTokens(file, tokens, bag)
}

// ParseTokens parses a lossless token stream produced for file into a CST,
// collecting syntax diagnostics into bag. Syntax errors are recovered inside the CST
// rather than returned as Go errors; returned errors indicate structural failures.
func ParseTokens(file *source.File, tokens []lexer.Token, bag *diag.Bag) (*cst.Tree, error) {
	if file == nil {
		return nil, ErrNilFile
	}

	state := &parser{
		file:                   file,
		tokens:                 tokens,
		pos:                    0,
		pending:                nil,
		builder:                cst.NewBuilder(file),
		bag:                    bag,
		lastExprEndedWithBlock: false,
	}

	state.parseSourceFile()

	tree, err := state.builder.Build()
	if err != nil {
		return nil, fmt.Errorf("build cst: %w", err)
	}

	return tree, nil
}

type cursorMark struct {
	pos        int
	hasPending bool
}

type parser struct {
	file                   *source.File
	tokens                 []lexer.Token
	pos                    int
	pending                *lexer.Token
	builder                *cst.Builder
	bag                    *diag.Bag
	lastExprEndedWithBlock bool
}

func (parser *parser) parseSourceFile() {
	parser.builder.StartNode(cst.NodeSourceFile)

	for !parser.atEOF() {
		before := parser.mark()

		parser.parseTopLevelDecl()

		if parser.mark() == before {
			parser.skipIntoErrorNode(isTopLevelSync)
		}
	}

	parser.emitTrailingAndEOF()
	parser.builder.FinishNode()
}

func (parser *parser) emitTrailingAndEOF() {
	if parser.pending != nil {
		parser.builder.Token(*parser.pending)
		parser.pending = nil
	}

	for parser.pos < len(parser.tokens) {
		tok := parser.tokens[parser.pos]
		parser.pos++
		parser.builder.Token(tok)
	}
}

func (parser *parser) mark() cursorMark {
	return cursorMark{
		pos:        parser.pos,
		hasPending: parser.pending != nil,
	}
}

func (parser *parser) eofToken() lexer.Token {
	if len(parser.tokens) > 0 {
		last := parser.tokens[len(parser.tokens)-1]
		if last.Kind == lexer.TokenEOF {
			return last
		}
	}

	size := parser.file.Size()

	return lexer.Token{
		Kind: lexer.TokenEOF,
		Span: source.Span{
			File:  parser.file.ID(),
			Start: size,
			End:   size,
		},
	}
}

func (parser *parser) peekToken() lexer.Token {
	return parser.peekNthToken(0)
}

func (parser *parser) peekKind() lexer.TokenKind {
	return parser.peekNthToken(0).Kind
}

func (parser *parser) peekNthKind(offset int) lexer.TokenKind {
	return parser.peekNthToken(offset).Kind
}

func (parser *parser) peekNthToken(offset int) lexer.Token {
	if offset < 0 {
		return parser.eofToken()
	}

	remaining := offset
	if parser.pending != nil {
		if remaining == 0 {
			return *parser.pending
		}

		remaining--
	}

	for idx := parser.pos; idx < len(parser.tokens); idx++ {
		tok := parser.tokens[idx]
		if tok.IsTrivia() {
			continue
		}

		if tok.Kind == lexer.TokenEOF {
			return tok
		}

		if remaining == 0 {
			return tok
		}

		remaining--
	}

	return parser.eofToken()
}

func (parser *parser) at(kind lexer.TokenKind) bool {
	return parser.peekKind() == kind
}

func (parser *parser) atEOF() bool {
	return parser.peekKind() == lexer.TokenEOF
}

func (parser *parser) skipTrivia() {
	if parser.pending != nil {
		return
	}

	for parser.pos < len(parser.tokens) && parser.tokens[parser.pos].IsTrivia() {
		tok := parser.tokens[parser.pos]
		parser.pos++
		parser.builder.Token(tok)
	}
}

func (parser *parser) bump() lexer.Token {
	parser.skipTrivia()

	if parser.pending != nil {
		tok := *parser.pending
		parser.pending = nil
		parser.builder.Token(tok)

		return tok
	}

	if parser.pos >= len(parser.tokens) {
		return parser.eofToken()
	}

	tok := parser.tokens[parser.pos]
	if tok.Kind == lexer.TokenEOF {
		return tok
	}

	parser.pos++
	parser.builder.Token(tok)

	return tok
}

func (parser *parser) eat(kind lexer.TokenKind) bool {
	if !parser.at(kind) {
		return false
	}

	parser.bump()

	return true
}

func (parser *parser) expect(kind lexer.TokenKind, help string) bool {
	if parser.eat(kind) {
		return true
	}

	parser.reportExpectedToken(kind, help)

	return false
}

// consumeRightAngle consumes a closing `>` for generic type lists, splitting a
// `>>` token into two lossless `>` spans when nested generic lists close together.
func (parser *parser) consumeRightAngle() bool {
	if parser.eat(lexer.TokenGreater) {
		return true
	}

	if !parser.at(lexer.TokenGreaterGreater) {
		return false
	}

	parser.skipTrivia()

	raw := parser.tokens[parser.pos]
	parser.pos++

	splitPoint := raw.Span.Start + 1
	first := lexer.Token{
		Kind: lexer.TokenGreater,
		Span: source.Span{
			File:  raw.Span.File,
			Start: raw.Span.Start,
			End:   splitPoint,
		},
	}
	second := lexer.Token{
		Kind: lexer.TokenGreater,
		Span: source.Span{
			File:  raw.Span.File,
			Start: splitPoint,
			End:   raw.Span.End,
		},
	}

	parser.builder.Token(first)
	parser.pending = &second

	return true
}

func (parser *parser) expectRightAngle(help string) {
	if parser.consumeRightAngle() {
		return
	}

	parser.reportExpectedToken(lexer.TokenGreater, help)
}

func (parser *parser) startNode(kind cst.NodeKind) {
	parser.skipTrivia()
	parser.builder.StartNode(kind)
}

func (parser *parser) checkpoint() cst.Checkpoint {
	parser.skipTrivia()

	return parser.builder.Checkpoint()
}
