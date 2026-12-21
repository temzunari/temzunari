package lexer_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

const varKeywordText = "var"

func TestTokenKindStringBasicAndKeywords(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		kind lexer.TokenKind
		want string
	}{
		{kind: lexer.TokenInvalid, want: "INVALID"},
		{kind: lexer.TokenEOF, want: "EOF"},
		{kind: lexer.TokenWhitespace, want: "WHITESPACE"},
		{kind: lexer.TokenNewline, want: "NEWLINE"},
		{kind: lexer.TokenLineComment, want: "LINE_COMMENT"},
		{kind: lexer.TokenBlockComment, want: "BLOCK_COMMENT"},
		{kind: lexer.TokenIdent, want: "IDENT"},
		{kind: lexer.TokenInt, want: "INT"},
		{kind: lexer.TokenFloat, want: "FLOAT"},
		{kind: lexer.TokenString, want: "STRING"},
		{kind: lexer.TokenByte, want: "BYTE"},
		{kind: lexer.TokenKeywordAs, want: "as"},
		{kind: lexer.TokenKeywordBreak, want: "break"},
		{kind: lexer.TokenKeywordCase, want: "case"},
		{kind: lexer.TokenKeywordConst, want: "const"},
		{kind: lexer.TokenKeywordContinue, want: "continue"},
		{kind: lexer.TokenKeywordDefault, want: "default"},
		{kind: lexer.TokenKeywordDefer, want: "defer"},
		{kind: lexer.TokenKeywordDyn, want: "dyn"},
		{kind: lexer.TokenKeywordElse, want: "else"},
		{kind: lexer.TokenKeywordEnum, want: "enum"},
		{kind: lexer.TokenKeywordErrdefer, want: "errdefer"},
		{kind: lexer.TokenKeywordExtern, want: "extern"},
		{kind: lexer.TokenKeywordFalse, want: "false"},
		{kind: lexer.TokenKeywordFor, want: "for"},
		{kind: lexer.TokenKeywordFunction, want: "function"},
		{kind: lexer.TokenKeywordIf, want: "if"},
		{kind: lexer.TokenKeywordImplement, want: "implement"},
		{kind: lexer.TokenKeywordImport, want: "import"},
		{kind: lexer.TokenKeywordIn, want: "in"},
		{kind: lexer.TokenKeywordMacro, want: "macro"},
		{kind: lexer.TokenKeywordPublic, want: "public"},
		{kind: lexer.TokenKeywordQuote, want: "quote"},
		{kind: lexer.TokenKeywordReturn, want: "return"},
		{kind: lexer.TokenKeywordStatic, want: "static"},
		{kind: lexer.TokenKeywordStruct, want: "struct"},
		{kind: lexer.TokenKeywordSwitch, want: "switch"},
		{kind: lexer.TokenKeywordTrait, want: "trait"},
		{kind: lexer.TokenKeywordTrue, want: "true"},
		{kind: lexer.TokenKeywordType, want: "type"},
		{kind: lexer.TokenKeywordVar, want: varKeywordText},
		{kind: lexer.TokenKeywordWhere, want: "where"},
		{kind: lexer.TokenKind(999), want: "UNKNOWN"},
	}

	for _, testCase := range testCases {
		got := testCase.kind.String()
		if got != testCase.want {
			t.Errorf("TokenKind(%d).String() = %q, want %q", testCase.kind, got, testCase.want)
		}
	}
}

func TestTokenKindStringPunctAndOperators(t *testing.T) {
	t.Parallel()

	for _, testCase := range punctAndOperatorStringCases() {
		got := testCase.kind.String()
		if got != testCase.want {
			t.Errorf("TokenKind(%d).String() = %q, want %q", testCase.kind, got, testCase.want)
		}
	}
}

func punctAndOperatorStringCases() []struct {
	kind lexer.TokenKind
	want string
} {
	return []struct {
		kind lexer.TokenKind
		want string
	}{
		{kind: lexer.TokenLParen, want: "("},
		{kind: lexer.TokenRParen, want: ")"},
		{kind: lexer.TokenLBrace, want: "{"},
		{kind: lexer.TokenRBrace, want: "}"},
		{kind: lexer.TokenLBracket, want: "["},
		{kind: lexer.TokenRBracket, want: "]"},
		{kind: lexer.TokenComma, want: ","},
		{kind: lexer.TokenSemicolon, want: ";"},
		{kind: lexer.TokenColon, want: ":"},
		{kind: lexer.TokenDot, want: "."},
		{kind: lexer.TokenDotDot, want: ".."},
		{kind: lexer.TokenDotDotEqual, want: "..="},
		{kind: lexer.TokenDotDotDot, want: "..."},
		{kind: lexer.TokenQuestion, want: "?"},
		{kind: lexer.TokenAt, want: "@"},
		{kind: lexer.TokenDollar, want: "$"},
		{kind: lexer.TokenPlus, want: "+"},
		{kind: lexer.TokenPlusPlus, want: "++"},
		{kind: lexer.TokenPlusEqual, want: "+="},
		{kind: lexer.TokenMinus, want: "-"},
		{kind: lexer.TokenMinusMinus, want: "--"},
		{kind: lexer.TokenMinusEqual, want: "-="},
		{kind: lexer.TokenStar, want: "*"},
		{kind: lexer.TokenStarEqual, want: "*="},
		{kind: lexer.TokenSlash, want: "/"},
		{kind: lexer.TokenSlashEqual, want: "/="},
		{kind: lexer.TokenPercent, want: "%"},
		{kind: lexer.TokenPercentEqual, want: "%="},
		{kind: lexer.TokenEqual, want: "="},
		{kind: lexer.TokenEqualEqual, want: "=="},
		{kind: lexer.TokenBang, want: "!"},
		{kind: lexer.TokenBangEqual, want: "!="},
		{kind: lexer.TokenLess, want: "<"},
		{kind: lexer.TokenLessEqual, want: "<="},
		{kind: lexer.TokenLessLess, want: "<<"},
		{kind: lexer.TokenLessLessEqual, want: "<<="},
		{kind: lexer.TokenGreater, want: ">"},
		{kind: lexer.TokenGreaterEqual, want: ">="},
		{kind: lexer.TokenGreaterGreater, want: ">>"},
		{kind: lexer.TokenGreaterGreaterEqual, want: ">>="},
		{kind: lexer.TokenAmp, want: "&"},
		{kind: lexer.TokenAmpAmp, want: "&&"},
		{kind: lexer.TokenAmpEqual, want: "&="},
		{kind: lexer.TokenPipe, want: "|"},
		{kind: lexer.TokenPipePipe, want: "||"},
		{kind: lexer.TokenPipeEqual, want: "|="},
		{kind: lexer.TokenCaret, want: "^"},
		{kind: lexer.TokenCaretEqual, want: "^="},
		{kind: lexer.TokenTilde, want: "~"},
	}
}

func TestTokenKindTriviaPredicates(t *testing.T) {
	t.Parallel()

	triviaKinds := []lexer.TokenKind{
		lexer.TokenWhitespace,
		lexer.TokenNewline,
		lexer.TokenLineComment,
		lexer.TokenBlockComment,
	}

	for _, kind := range triviaKinds {
		tok := lexer.Token{
			Kind: kind,
			Span: source.Span{File: source.FileID(1), Start: 0, End: 1},
		}

		if !kind.IsTrivia() || !tok.IsTrivia() {
			t.Errorf("expected %s to be trivia", kind)
		}

		if kind.IsKeyword() || kind.IsLiteral() {
			t.Errorf("expected %s not to be keyword or literal", kind)
		}
	}
}

func TestTokenKindKeywordAndLiteralPredicates(t *testing.T) {
	t.Parallel()

	if lexer.TokenIdent.IsTrivia() || lexer.TokenIdent.IsKeyword() || lexer.TokenIdent.IsLiteral() {
		t.Errorf("TokenIdent should not match trivia, keyword, or literal")
	}

	if !lexer.TokenKeywordFunction.IsKeyword() || lexer.TokenKeywordFunction.IsLiteral() {
		t.Errorf("TokenKeywordFunction predicate mismatch")
	}

	literalKinds := []lexer.TokenKind{
		lexer.TokenInt,
		lexer.TokenFloat,
		lexer.TokenString,
		lexer.TokenByte,
		lexer.TokenKeywordTrue,
		lexer.TokenKeywordFalse,
	}

	for _, kind := range literalKinds {
		if !kind.IsLiteral() {
			t.Errorf("expected %s to be literal", kind)
		}
	}
}

func TestLookupKeyword(t *testing.T) {
	t.Parallel()

	reserved := []lexer.TokenKind{
		lexer.TokenKeywordAs,
		lexer.TokenKeywordBreak,
		lexer.TokenKeywordCase,
		lexer.TokenKeywordConst,
		lexer.TokenKeywordContinue,
		lexer.TokenKeywordDefault,
		lexer.TokenKeywordDefer,
		lexer.TokenKeywordDyn,
		lexer.TokenKeywordElse,
		lexer.TokenKeywordEnum,
		lexer.TokenKeywordErrdefer,
		lexer.TokenKeywordExtern,
		lexer.TokenKeywordFalse,
		lexer.TokenKeywordFor,
		lexer.TokenKeywordFunction,
		lexer.TokenKeywordIf,
		lexer.TokenKeywordImplement,
		lexer.TokenKeywordImport,
		lexer.TokenKeywordIn,
		lexer.TokenKeywordMacro,
		lexer.TokenKeywordPublic,
		lexer.TokenKeywordQuote,
		lexer.TokenKeywordReturn,
		lexer.TokenKeywordStatic,
		lexer.TokenKeywordStruct,
		lexer.TokenKeywordSwitch,
		lexer.TokenKeywordTrait,
		lexer.TokenKeywordTrue,
		lexer.TokenKeywordType,
		lexer.TokenKeywordVar,
		lexer.TokenKeywordWhere,
	}

	for _, kind := range reserved {
		got := lexer.LookupKeyword(kind.String())
		if got != kind {
			t.Errorf("LookupKeyword(%q) = %s, want %s", kind.String(), got, kind)
		}
	}
}

func TestLookupKeywordNonReserved(t *testing.T) {
	t.Parallel()

	nonReserved := []string{
		"",
		"asm",
		"from",
		"binds",
		"value",
		"binder",
		"block",
		"Function",
		"iff",
		"_return",
	}

	for _, text := range nonReserved {
		got := lexer.LookupKeyword(text)
		if got != lexer.TokenIdent {
			t.Errorf("LookupKeyword(%q) = %s, want IDENT", text, got)
		}
	}
}
