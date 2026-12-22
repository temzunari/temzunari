package formatter

import (
	"slices"

	"github.com/temzunari/temzunari/internal/lexer"
)

func markGenericAngles(items []streamItem) {
	for idx := 1; idx < len(items); idx++ {
		if items[idx].tok.kind != lexer.TokenLess || items[idx].isGenericAngle {
			continue
		}

		declHeader := isDeclGenericStart(items, idx)
		if !declHeader && items[idx-1].tok.kind != lexer.TokenIdent {
			continue
		}

		closeIdx, angleIndices, ok := scanGenericAngleSpan(items, idx)
		if !ok {
			continue
		}

		if !declHeader && !isTypeOrCallGeneric(items, idx, closeIdx) {
			continue
		}

		for _, angleIdx := range angleIndices {
			items[angleIdx].isGenericAngle = true
		}
	}
}

func isDeclGenericStart(items []streamItem, lessIdx int) bool {
	prevKind := items[lessIdx-1].tok.kind
	if prevKind == lexer.TokenKeywordImplement {
		return true
	}

	if prevKind == lexer.TokenIdent && lessIdx >= 2 {
		return isGenericDeclKeyword(items[lessIdx-2].tok.kind)
	}

	return false
}

func isGenericDeclKeyword(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenKeywordFunction,
		lexer.TokenKeywordStruct,
		lexer.TokenKeywordEnum,
		lexer.TokenKeywordTrait,
		lexer.TokenKeywordType,
	}, kind)
}

const doubleAngleDepth = 2

func scanGenericAngleSpan(items []streamItem, lessIdx int) (int, []int, bool) {
	depth := 1
	angleIndices := []int{lessIdx}

	for pos := lessIdx + 1; pos < len(items); pos++ {
		kind := items[pos].tok.kind

		if kind == lexer.TokenLess {
			depth++

			angleIndices = append(angleIndices, pos)

			continue
		}

		if kind == lexer.TokenGreater {
			depth--

			angleIndices = append(angleIndices, pos)

			if depth == 0 {
				return pos, angleIndices, pos > lessIdx+1
			}

			continue
		}

		if kind == lexer.TokenGreaterGreater {
			if depth < doubleAngleDepth {
				return -1, nil, false
			}

			depth -= doubleAngleDepth

			angleIndices = append(angleIndices, pos)

			if depth == 0 {
				return pos, angleIndices, true
			}

			continue
		}

		if !isGenericArgToken(kind) {
			return -1, nil, false
		}
	}

	return -1, nil, false
}

func isGenericArgToken(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenIdent,
		lexer.TokenInt,
		lexer.TokenKeywordConst,
		lexer.TokenKeywordDyn,
		lexer.TokenKeywordFunction,
		lexer.TokenStar,
		lexer.TokenAmp,
		lexer.TokenLBracket,
		lexer.TokenRBracket,
		lexer.TokenLParen,
		lexer.TokenRParen,
		lexer.TokenComma,
		lexer.TokenColon,
		lexer.TokenDot,
		lexer.TokenQuestion,
		lexer.TokenPlus,
		lexer.TokenCaret,
		lexer.TokenLBrace,
		lexer.TokenRBrace,
	}, kind)
}

func isTypeOrCallGeneric(items []streamItem, lessIdx, closeIdx int) bool {
	afterKind := lexer.TokenEOF
	if closeIdx+1 < len(items) {
		afterKind = items[closeIdx+1].tok.kind
	}

	if !isValidAfterGeneric(afterKind) {
		return false
	}

	if isUpperStart(items[lessIdx-1].tok.text) {
		return true
	}

	if afterKind == lexer.TokenLParen || afterKind == lexer.TokenDot || afterKind == lexer.TokenLBrace {
		return true
	}

	return lessIdx >= 2 && isTypeContextPreceder(items[lessIdx-2].tok.kind)
}

func isValidAfterGeneric(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenEOF,
		lexer.TokenLParen,
		lexer.TokenRParen,
		lexer.TokenLBrace,
		lexer.TokenRBrace,
		lexer.TokenLBracket,
		lexer.TokenRBracket,
		lexer.TokenComma,
		lexer.TokenSemicolon,
		lexer.TokenColon,
		lexer.TokenDot,
		lexer.TokenEqual,
		lexer.TokenGreater,
		lexer.TokenGreaterGreater,
		lexer.TokenKeywordWhere,
		lexer.TokenKeywordAs,
		lexer.TokenStar,
		lexer.TokenQuestion,
	}, kind)
}

func isTypeContextPreceder(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenColon,
		lexer.TokenStar,
		lexer.TokenRBracket,
		lexer.TokenKeywordConst,
		lexer.TokenKeywordDyn,
		lexer.TokenKeywordAs,
		lexer.TokenKeywordImplement,
	}, kind)
}

func isUpperStart(text string) bool {
	return len(text) > 0 && text[0] >= 'A' && text[0] <= 'Z'
}
