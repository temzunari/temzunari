package formatter

import (
	"slices"

	"github.com/temzunari/temzunari/internal/lexer"
)

func annotateStreamItems(items []streamItem) {
	markCaplessConstructs(items)
	markImportBraces(items)
	markSliceColons(items)
	markUnaryOperators(items)
}

func markCaplessConstructs(items []streamItem) {
	for idx := range items {
		if items[idx].tok.kind != lexer.TokenCaret {
			continue
		}

		if idx+1 < len(items) && items[idx+1].tok.kind == lexer.TokenLBrace {
			items[idx].isCaplessCaret = true
			markMatchingInlineBrace(items, idx+1)

			continue
		}

		if isBareCaplessCaret(items, idx) {
			items[idx].isCaplessCaret = true
		}
	}
}

func isBareCaplessCaret(items []streamItem, idx int) bool {
	if idx == 0 {
		return false
	}

	prevKind := items[idx-1].tok.kind
	if !slices.Contains([]lexer.TokenKind{
		lexer.TokenIdent, lexer.TokenGreater, lexer.TokenGreaterGreater,
		lexer.TokenRBracket, lexer.TokenRParen,
	}, prevKind) {
		return false
	}

	nextKind := lexer.TokenEOF
	if idx+1 < len(items) {
		nextKind = items[idx+1].tok.kind
	}

	return slices.Contains([]lexer.TokenKind{
		lexer.TokenComma, lexer.TokenRParen, lexer.TokenGreater, lexer.TokenGreaterGreater,
		lexer.TokenEqual, lexer.TokenLBrace, lexer.TokenSemicolon, lexer.TokenRBracket,
		lexer.TokenEOF,
	}, nextKind)
}

func markImportBraces(items []streamItem) {
	for idx := 1; idx < len(items); idx++ {
		if items[idx].tok.kind == lexer.TokenLBrace && items[idx-1].tok.kind == lexer.TokenDot {
			markMatchingInlineBrace(items, idx)
		}
	}
}

func markMatchingInlineBrace(items []streamItem, openIdx int) {
	if openIdx >= len(items) || items[openIdx].tok.kind != lexer.TokenLBrace {
		return
	}

	depth := 1

	for pos := openIdx + 1; pos < len(items); pos++ {
		kind := items[pos].tok.kind
		if kind == lexer.TokenLBrace {
			depth++

			continue
		}

		if kind == lexer.TokenRBrace {
			depth--
			if depth == 0 {
				items[openIdx].isInlineBrace = true
				items[pos].isInlineBrace = true

				return
			}
		}
	}
}

func markSliceColons(items []streamItem) {
	bracketDepth := 0

	for idx := range items {
		kind := items[idx].tok.kind

		switch {
		case kind == lexer.TokenLBracket:
			bracketDepth++
		case kind == lexer.TokenRBracket && bracketDepth > 0:
			bracketDepth--
		case kind == lexer.TokenColon && bracketDepth > 0:
			items[idx].isSliceColon = true
		}
	}
}

func markUnaryOperators(items []streamItem) {
	for idx := range items {
		kind := items[idx].tok.kind
		if !isPrefixUnaryOp(kind) {
			continue
		}

		if idx == 0 {
			items[idx].isUnaryOp = true

			continue
		}

		prev := items[idx-1]
		if prev.isUnaryOp || isUnaryOpPreceder(prev) {
			items[idx].isUnaryOp = true
		}
	}
}

func isUnaryOpPreceder(prev streamItem) bool {
	if prev.isGenericAngle && prev.tok.kind == lexer.TokenLess {
		return true
	}

	if isBinaryOpToken(prev.tok.kind) && !prev.isCaplessCaret {
		return true
	}

	return slices.Contains([]lexer.TokenKind{
		lexer.TokenLParen, lexer.TokenLBracket, lexer.TokenLBrace,
		lexer.TokenComma, lexer.TokenColon, lexer.TokenSemicolon,
		lexer.TokenBang, lexer.TokenTilde, lexer.TokenRBracket,
		lexer.TokenKeywordReturn, lexer.TokenKeywordAs, lexer.TokenKeywordCase,
		lexer.TokenKeywordConst, lexer.TokenKeywordDyn,
	}, prev.tok.kind)
}
