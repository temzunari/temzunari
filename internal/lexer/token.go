// Package lexer tokenizes Temzunari source files into a lossless token stream
// preserving trivia (whitespace, newlines, and comments) and byte spans.
package lexer

import "github.com/temzunari/temzunari/internal/source"

// TokenKind identifies the lexical category of a Token.
type TokenKind uint16

const (
	// TokenInvalid represents an unrecognized character or invalid UTF-8 byte sequence.
	TokenInvalid TokenKind = iota
	// TokenEOF marks the end of a source file with a zero-length span at file.Size().
	TokenEOF

	// TokenWhitespace represents a run of horizontal whitespace (' ', '\t').
	TokenWhitespace
	// TokenNewline represents a single line terminator ("\n", "\r\n", or "\r").
	TokenNewline
	// TokenLineComment represents a single-line comment ("//...") excluding its newline.
	TokenLineComment
	// TokenBlockComment represents a nestable block comment ("/* ... */").
	TokenBlockComment
	// TokenShebang represents a leading "#!..." interpreter directive on line 1.
	TokenShebang

	// TokenIdent represents a non-keyword identifier ([A-Za-z_][A-Za-z0-9_]*).
	TokenIdent
	// TokenInt represents an integer literal with optional radix prefix and suffix.
	TokenInt
	// TokenFloat represents a floating-point literal with decimal point and suffix.
	TokenFloat
	// TokenString represents a double-quoted string literal.
	TokenString
	// TokenByte represents a single-quoted ASCII byte literal.
	TokenByte

	// TokenKeywordAs represents the "as" keyword.
	TokenKeywordAs
	// TokenKeywordBreak represents the "break" keyword.
	TokenKeywordBreak
	// TokenKeywordCase represents the "case" keyword.
	TokenKeywordCase
	// TokenKeywordConst represents the "const" keyword.
	TokenKeywordConst
	// TokenKeywordContinue represents the "continue" keyword.
	TokenKeywordContinue
	// TokenKeywordDefault represents the "default" keyword.
	TokenKeywordDefault
	// TokenKeywordDefer represents the "defer" keyword.
	TokenKeywordDefer
	// TokenKeywordDyn represents the "dyn" keyword.
	TokenKeywordDyn
	// TokenKeywordElse represents the "else" keyword.
	TokenKeywordElse
	// TokenKeywordEnum represents the "enum" keyword.
	TokenKeywordEnum
	// TokenKeywordErrdefer represents the "errdefer" keyword.
	TokenKeywordErrdefer
	// TokenKeywordExtern represents the "extern" keyword.
	TokenKeywordExtern
	// TokenKeywordFalse represents the "false" keyword.
	TokenKeywordFalse
	// TokenKeywordFor represents the "for" keyword.
	TokenKeywordFor
	// TokenKeywordFunction represents the "function" keyword.
	TokenKeywordFunction
	// TokenKeywordIf represents the "if" keyword.
	TokenKeywordIf
	// TokenKeywordImplement represents the "implement" keyword.
	TokenKeywordImplement
	// TokenKeywordImport represents the "import" keyword.
	TokenKeywordImport
	// TokenKeywordIn represents the "in" keyword.
	TokenKeywordIn
	// TokenKeywordMacro represents the "macro" keyword.
	TokenKeywordMacro
	// TokenKeywordPackage represents the "package" keyword.
	TokenKeywordPackage
	// TokenKeywordPublic represents the "public" keyword.
	TokenKeywordPublic
	// TokenKeywordQuote represents the "quote" keyword.
	TokenKeywordQuote
	// TokenKeywordReturn represents the "return" keyword.
	TokenKeywordReturn
	// TokenKeywordStatic represents the "static" keyword.
	TokenKeywordStatic
	// TokenKeywordStruct represents the "struct" keyword.
	TokenKeywordStruct
	// TokenKeywordSwitch represents the "switch" keyword.
	TokenKeywordSwitch
	// TokenKeywordTrait represents the "trait" keyword.
	TokenKeywordTrait
	// TokenKeywordTrue represents the "true" keyword.
	TokenKeywordTrue
	// TokenKeywordType represents the "type" keyword.
	TokenKeywordType
	// TokenKeywordVar represents the "var" keyword.
	TokenKeywordVar
	// TokenKeywordWhere represents the "where" keyword.
	TokenKeywordWhere

	// TokenLParen represents "(".
	TokenLParen
	// TokenRParen represents ")".
	TokenRParen
	// TokenLBrace represents "{".
	TokenLBrace
	// TokenRBrace represents "}".
	TokenRBrace
	// TokenLBracket represents "[".
	TokenLBracket
	// TokenRBracket represents "]".
	TokenRBracket
	// TokenComma represents ",".
	TokenComma
	// TokenSemicolon represents ";".
	TokenSemicolon
	// TokenColon represents ":".
	TokenColon
	// TokenDot represents ".".
	TokenDot
	// TokenDotDot represents "..".
	TokenDotDot
	// TokenDotDotEqual represents "..=".
	TokenDotDotEqual
	// TokenDotDotDot represents "...".
	TokenDotDotDot
	// TokenQuestion represents "?".
	TokenQuestion
	// TokenAt represents "@".
	TokenAt
	// TokenDollar represents "$".
	TokenDollar

	// TokenPlus represents "+".
	TokenPlus
	// TokenPlusPlus represents "++".
	TokenPlusPlus
	// TokenPlusEqual represents "+=".
	TokenPlusEqual
	// TokenMinus represents "-".
	TokenMinus
	// TokenMinusMinus represents "--".
	TokenMinusMinus
	// TokenMinusEqual represents "-=".
	TokenMinusEqual
	// TokenStar represents "*".
	TokenStar
	// TokenStarEqual represents "*=".
	TokenStarEqual
	// TokenSlash represents "/".
	TokenSlash
	// TokenSlashEqual represents "/=".
	TokenSlashEqual
	// TokenPercent represents "%".
	TokenPercent
	// TokenPercentEqual represents "%=".
	TokenPercentEqual
	// TokenEqual represents "=".
	TokenEqual
	// TokenEqualEqual represents "==".
	TokenEqualEqual
	// TokenBang represents "!".
	TokenBang
	// TokenBangEqual represents "!=".
	TokenBangEqual
	// TokenLess represents "<".
	TokenLess
	// TokenLessEqual represents "<=".
	TokenLessEqual
	// TokenLessLess represents "<<".
	TokenLessLess
	// TokenLessLessEqual represents "<<=".
	TokenLessLessEqual
	// TokenGreater represents ">".
	TokenGreater
	// TokenGreaterEqual represents ">=".
	TokenGreaterEqual
	// TokenGreaterGreater represents ">>".
	TokenGreaterGreater
	// TokenGreaterGreaterEqual represents ">>=".
	TokenGreaterGreaterEqual
	// TokenAmp represents "&".
	TokenAmp
	// TokenAmpAmp represents "&&".
	TokenAmpAmp
	// TokenAmpEqual represents "&=".
	TokenAmpEqual
	// TokenPipe represents "|".
	TokenPipe
	// TokenPipePipe represents "||".
	TokenPipePipe
	// TokenPipeEqual represents "|=".
	TokenPipeEqual
	// TokenCaret represents "^".
	TokenCaret
	// TokenCaretEqual represents "^=".
	TokenCaretEqual
	// TokenTilde represents "~".
	TokenTilde

	tokenKindCount
)

// Token represents a single lexical unit (including trivia) anchored to a source Span.
type Token struct {
	Kind TokenKind
	Span source.Span
}

// IsTrivia reports whether token is a whitespace, newline, or comment token.
func (token Token) IsTrivia() bool {
	return token.Kind.IsTrivia()
}

// IsTrivia reports whether kind is a whitespace, newline, or comment token.
func (kind TokenKind) IsTrivia() bool {
	return kind == TokenWhitespace ||
		kind == TokenNewline ||
		kind == TokenLineComment ||
		kind == TokenBlockComment ||
		kind == TokenShebang
}

// IsKeyword reports whether kind is a reserved language keyword.
func (kind TokenKind) IsKeyword() bool {
	return kind >= TokenKeywordAs && kind <= TokenKeywordWhere
}

// IsLiteral reports whether kind represents a literal value token.
func (kind TokenKind) IsLiteral() bool {
	return kind == TokenInt ||
		kind == TokenFloat ||
		kind == TokenString ||
		kind == TokenByte ||
		kind == TokenKeywordTrue ||
		kind == TokenKeywordFalse
}

// String returns a stable human-readable name for kind.
func (kind TokenKind) String() string {
	if kind >= tokenKindCount {
		return "UNKNOWN"
	}

	if kind <= TokenByte {
		return basicTokenName(kind)
	}

	if kind.IsKeyword() {
		return keywordTokenName(kind)
	}

	if kind <= TokenDollar {
		return punctTokenName(kind)
	}

	return operatorTokenName(kind)
}

// LookupKeyword maps text to its reserved keyword TokenKind, or TokenIdent if not reserved.
func LookupKeyword(text string) TokenKind {
	if text == "" {
		return TokenIdent
	}

	firstByte := text[0]
	if firstByte <= 'c' {
		return lookupKeywordAtoC(text)
	}

	if firstByte <= 'e' {
		return lookupKeywordDtoE(text)
	}

	if firstByte <= 'm' {
		return lookupKeywordFtoM(text)
	}

	if firstByte <= 's' {
		return lookupKeywordPtoS(text)
	}

	return lookupKeywordTtoW(text)
}

func basicTokenName(kind TokenKind) string {
	names := [...]string{
		TokenInvalid:      "INVALID",
		TokenEOF:          "EOF",
		TokenWhitespace:   "WHITESPACE",
		TokenNewline:      "NEWLINE",
		TokenLineComment:  "LINE_COMMENT",
		TokenBlockComment: "BLOCK_COMMENT",
		TokenShebang:      "SHEBANG",
		TokenIdent:        "IDENT",
		TokenInt:          "INT",
		TokenFloat:        "FLOAT",
		TokenString:       "STRING",
		TokenByte:         "BYTE",
	}

	return names[kind]
}

func keywordTokenName(kind TokenKind) string {
	names := [...]string{
		0:                                      "as",
		TokenKeywordBreak - TokenKeywordAs:     "break",
		TokenKeywordCase - TokenKeywordAs:      "case",
		TokenKeywordConst - TokenKeywordAs:     "const",
		TokenKeywordContinue - TokenKeywordAs:  "continue",
		TokenKeywordDefault - TokenKeywordAs:   "default",
		TokenKeywordDefer - TokenKeywordAs:     "defer",
		TokenKeywordDyn - TokenKeywordAs:       "dyn",
		TokenKeywordElse - TokenKeywordAs:      "else",
		TokenKeywordEnum - TokenKeywordAs:      "enum",
		TokenKeywordErrdefer - TokenKeywordAs:  "errdefer",
		TokenKeywordExtern - TokenKeywordAs:    "extern",
		TokenKeywordFalse - TokenKeywordAs:     "false",
		TokenKeywordFor - TokenKeywordAs:       "for",
		TokenKeywordFunction - TokenKeywordAs:  "function",
		TokenKeywordIf - TokenKeywordAs:        "if",
		TokenKeywordImplement - TokenKeywordAs: "implement",
		TokenKeywordImport - TokenKeywordAs:    "import",
		TokenKeywordIn - TokenKeywordAs:        "in",
		TokenKeywordMacro - TokenKeywordAs:     "macro",
		TokenKeywordPackage - TokenKeywordAs:   "package",
		TokenKeywordPublic - TokenKeywordAs:    "public",
		TokenKeywordQuote - TokenKeywordAs:     "quote",
		TokenKeywordReturn - TokenKeywordAs:    "return",
		TokenKeywordStatic - TokenKeywordAs:    "static",
		TokenKeywordStruct - TokenKeywordAs:    "struct",
		TokenKeywordSwitch - TokenKeywordAs:    "switch",
		TokenKeywordTrait - TokenKeywordAs:     "trait",
		TokenKeywordTrue - TokenKeywordAs:      "true",
		TokenKeywordType - TokenKeywordAs:      "type",
		TokenKeywordVar - TokenKeywordAs:       "var",
		TokenKeywordWhere - TokenKeywordAs:     "where",
	}

	return names[kind-TokenKeywordAs]
}

func punctTokenName(kind TokenKind) string {
	names := [...]string{
		0:                             "(",
		TokenRParen - TokenLParen:     ")",
		TokenLBrace - TokenLParen:     "{",
		TokenRBrace - TokenLParen:     "}",
		TokenLBracket - TokenLParen:   "[",
		TokenRBracket - TokenLParen:   "]",
		TokenComma - TokenLParen:      ",",
		TokenSemicolon - TokenLParen:  ";",
		TokenColon - TokenLParen:      ":",
		TokenDot - TokenLParen:         ".",
		TokenDotDot - TokenLParen:      "..",
		TokenDotDotEqual - TokenLParen: "..=",
		TokenDotDotDot - TokenLParen:   "...",
		TokenQuestion - TokenLParen:    "?",
		TokenAt - TokenLParen:          "@",
		TokenDollar - TokenLParen:     "$",
	}

	return names[kind-TokenLParen]
}

func operatorTokenName(kind TokenKind) string {
	names := [...]string{
		0:                                    "+",
		TokenPlusPlus - TokenPlus:            "++",
		TokenPlusEqual - TokenPlus:           "+=",
		TokenMinus - TokenPlus:               "-",
		TokenMinusMinus - TokenPlus:          "--",
		TokenMinusEqual - TokenPlus:          "-=",
		TokenStar - TokenPlus:                "*",
		TokenStarEqual - TokenPlus:           "*=",
		TokenSlash - TokenPlus:               "/",
		TokenSlashEqual - TokenPlus:          "/=",
		TokenPercent - TokenPlus:             "%",
		TokenPercentEqual - TokenPlus:        "%=",
		TokenEqual - TokenPlus:               "=",
		TokenEqualEqual - TokenPlus:          "==",
		TokenBang - TokenPlus:                "!",
		TokenBangEqual - TokenPlus:           "!=",
		TokenLess - TokenPlus:                "<",
		TokenLessEqual - TokenPlus:           "<=",
		TokenLessLess - TokenPlus:            "<<",
		TokenLessLessEqual - TokenPlus:       "<<=",
		TokenGreater - TokenPlus:             ">",
		TokenGreaterEqual - TokenPlus:        ">=",
		TokenGreaterGreater - TokenPlus:      ">>",
		TokenGreaterGreaterEqual - TokenPlus: ">>=",
		TokenAmp - TokenPlus:                 "&",
		TokenAmpAmp - TokenPlus:              "&&",
		TokenAmpEqual - TokenPlus:            "&=",
		TokenPipe - TokenPlus:                "|",
		TokenPipePipe - TokenPlus:            "||",
		TokenPipeEqual - TokenPlus:           "|=",
		TokenCaret - TokenPlus:               "^",
		TokenCaretEqual - TokenPlus:          "^=",
		TokenTilde - TokenPlus:               "~",
	}

	return names[kind-TokenPlus]
}

func lookupKeywordAtoC(text string) TokenKind {
	switch text {
	case "as":
		return TokenKeywordAs
	case "break":
		return TokenKeywordBreak
	case "case":
		return TokenKeywordCase
	case "const":
		return TokenKeywordConst
	case "continue":
		return TokenKeywordContinue
	default:
		return TokenIdent
	}
}

func lookupKeywordDtoE(text string) TokenKind {
	switch text {
	case "default":
		return TokenKeywordDefault
	case "defer":
		return TokenKeywordDefer
	case "dyn":
		return TokenKeywordDyn
	case "else":
		return TokenKeywordElse
	case "enum":
		return TokenKeywordEnum
	case "errdefer":
		return TokenKeywordErrdefer
	case "extern":
		return TokenKeywordExtern
	default:
		return TokenIdent
	}
}

func lookupKeywordFtoM(text string) TokenKind {
	switch text {
	case "false":
		return TokenKeywordFalse
	case "for":
		return TokenKeywordFor
	case "function":
		return TokenKeywordFunction
	case "if":
		return TokenKeywordIf
	case "implement":
		return TokenKeywordImplement
	case "import":
		return TokenKeywordImport
	case "in":
		return TokenKeywordIn
	case "macro":
		return TokenKeywordMacro
	default:
		return TokenIdent
	}
}

func lookupKeywordPtoS(text string) TokenKind {
	switch text {
	case "package":
		return TokenKeywordPackage
	case "public":
		return TokenKeywordPublic
	case "quote":
		return TokenKeywordQuote
	case "return":
		return TokenKeywordReturn
	case "static":
		return TokenKeywordStatic
	case "struct":
		return TokenKeywordStruct
	case "switch":
		return TokenKeywordSwitch
	default:
		return TokenIdent
	}
}

func lookupKeywordTtoW(text string) TokenKind {
	switch text {
	case "trait":
		return TokenKeywordTrait
	case "true":
		return TokenKeywordTrue
	case "type":
		return TokenKeywordType
	case "var":
		return TokenKeywordVar
	case "where":
		return TokenKeywordWhere
	default:
		return TokenIdent
	}
}
