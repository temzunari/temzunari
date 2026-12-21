package lexer

import (
	"fmt"
	"unicode/utf8"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	diagCodeInvalidChar         = "E0001"
	diagCodeUnterminatedString  = "E0002"
	diagCodeUnterminatedComment = "E0003"

	// estimatedBytesPerToken approximates average token width (including trivia)
	// to pre-size the output slice in Tokenize for a single allocation on typical code.
	estimatedBytesPerToken = 2
	radixPrefixWidth       = 2
	twoCharTokenWidth      = 2
	threeCharTokenWidth    = 3
	thirdByteLookahead     = 2
	singleInvalidByteWidth = 1
)

// Lexer scans a source.File into a lossless stream of Tokens (including trivia).
// Every call to Next advances the internal byte cursor monotonically, guaranteeing
// O(N) total time complexity with zero backtracking.
type Lexer struct {
	fileID source.FileID
	src    string
	offset int
	bag    *diag.Bag
}

// New creates a Lexer scanning file and reporting lexical errors into bag.
// A nil bag is permitted when callers do not need diagnostics collected.
func New(file *source.File, bag *diag.Bag) *Lexer {
	if file == nil {
		return &Lexer{
			fileID: source.NoFileID,
			src:    "",
			offset: 0,
			bag:    bag,
		}
	}

	return &Lexer{
		fileID: file.ID(),
		src:    file.Content(),
		offset: 0,
		bag:    bag,
	}
}

// Tokenize scans the entire file in a single O(N) pass and returns all tokens
// (including trivia) terminated by a single TokenEOF.
func Tokenize(file *source.File, bag *diag.Bag) []Token {
	scanner := New(file, bag)

	initialCap := len(scanner.src)/estimatedBytesPerToken + 1
	tokens := make([]Token, 0, initialCap)

	for {
		token := scanner.Next()
		tokens = append(tokens, token)

		if token.Kind == TokenEOF {
			return tokens
		}
	}
}

// Next returns the next Token in the stream, including trivia tokens.
// Once the end of file is reached, subsequent calls continue to return TokenEOF
// at the zero-length span [len(src), len(src)).
func (lexer *Lexer) Next() Token {
	if lexer.offset >= len(lexer.src) {
		return lexer.makeToken(TokenEOF, len(lexer.src), len(lexer.src))
	}

	current := lexer.src[lexer.offset]

	if lexer.isAtShebang() {
		return lexer.scanShebang()
	}

	if trivia, matched := lexer.scanTrivia(current); matched {
		return trivia
	}

	if current == 'r' {
		if rawTok, matched := lexer.tryScanRawString(); matched {
			return rawTok
		}
	}

	if isIdentStart(current) {
		return lexer.scanIdentOrKeyword()
	}

	if isDecimalDigit(current) {
		return lexer.scanInt()
	}

	if current == '"' || current == '\'' {
		return lexer.scanStringOrByteLiteral(current)
	}

	return lexer.scanPunctOrOperator()
}

func (lexer *Lexer) scanStringOrByteLiteral(current byte) Token {
	if current == '\'' {
		return lexer.scanQuoted('\'', TokenByte, lexer.reportUnterminatedByteLit)
	}

	if lexer.peekAt(1) == '"' && lexer.peekAt(thirdByteLookahead) == '"' {
		return lexer.scanMultilineString()
	}

	return lexer.scanQuoted('"', TokenString, lexer.reportUnterminatedString)
}

func (lexer *Lexer) scanTrivia(current byte) (Token, bool) {
	if isHorizontalSpace(current) {
		return lexer.scanWhitespace(), true
	}

	if current == '\n' || current == '\r' {
		return lexer.scanNewline(), true
	}

	if current == '/' && lexer.peekAt(1) == '/' {
		return lexer.scanLineComment(), true
	}

	if current == '/' && lexer.peekAt(1) == '*' {
		return lexer.scanBlockComment(), true
	}

	return Token{Kind: TokenInvalid, Span: source.Span{File: source.NoFileID, Start: 0, End: 0}}, false
}

func (lexer *Lexer) makeToken(kind TokenKind, start, end int) Token {
	return Token{
		Kind: kind,
		Span: source.Span{
			File:  lexer.fileID,
			Start: start,
			End:   end,
		},
	}
}

func (lexer *Lexer) peekAt(delta int) byte {
	target := lexer.offset + delta
	if target >= len(lexer.src) {
		return 0
	}

	return lexer.src[target]
}

func (lexer *Lexer) scanWhitespace() Token {
	start := lexer.offset

	for lexer.offset < len(lexer.src) && isHorizontalSpace(lexer.src[lexer.offset]) {
		lexer.offset++
	}

	return lexer.makeToken(TokenWhitespace, start, lexer.offset)
}

func (lexer *Lexer) scanNewline() Token {
	start := lexer.offset

	if lexer.src[lexer.offset] == '\r' {
		lexer.offset++
		if lexer.offset < len(lexer.src) && lexer.src[lexer.offset] == '\n' {
			lexer.offset++
		}

		return lexer.makeToken(TokenNewline, start, lexer.offset)
	}

	lexer.offset++

	return lexer.makeToken(TokenNewline, start, lexer.offset)
}

func (lexer *Lexer) isAtShebang() bool {
	return lexer.offset == 0 && lexer.src[0] == '#' && lexer.peekAt(1) == '!'
}

func (lexer *Lexer) scanShebang() Token {
	start := lexer.offset
	lexer.offset += twoCharTokenWidth

	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if current == '\n' || current == '\r' {
			break
		}

		lexer.offset++
	}

	return lexer.makeToken(TokenShebang, start, lexer.offset)
}

func (lexer *Lexer) scanLineComment() Token {
	start := lexer.offset
	lexer.offset += 2

	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if current == '\n' || current == '\r' {
			break
		}

		lexer.offset++
	}

	return lexer.makeToken(TokenLineComment, start, lexer.offset)
}

func (lexer *Lexer) scanBlockComment() Token {
	start := lexer.offset
	lexer.offset += twoCharTokenWidth
	depth := 1

	for lexer.offset < len(lexer.src) && depth > 0 {
		current := lexer.src[lexer.offset]
		if current == '/' && lexer.peekAt(1) == '*' {
			depth++
			lexer.offset += twoCharTokenWidth

			continue
		}

		if current == '*' && lexer.peekAt(1) == '/' {
			depth--
			lexer.offset += twoCharTokenWidth

			continue
		}

		lexer.offset++
	}

	if depth > 0 {
		lexer.reportUnterminatedBlockComment(start, lexer.offset)
	}

	return lexer.makeToken(TokenBlockComment, start, lexer.offset)
}

func (lexer *Lexer) reportUnterminatedBlockComment(start, end int) {
	if lexer.bag == nil {
		return
	}

	span := source.Span{
		File:  lexer.fileID,
		Start: start,
		End:   end,
	}

	diagnostic := diag.New(diag.SeverityError, "unterminated block comment").
		WithCode(diagCodeUnterminatedComment).
		WithPrimaryLabel(span, "missing closing `*/`").
		WithHelp("close every nested `/*` with a matching `*/`")

	lexer.bag.Add(diagnostic)
}

func (lexer *Lexer) tryScanRawString() (Token, bool) {
	start := lexer.offset
	pos := start + 1

	for pos < len(lexer.src) && lexer.src[pos] == '#' {
		pos++
	}

	if pos >= len(lexer.src) || lexer.src[pos] != '"' {
		return Token{Kind: TokenInvalid, Span: source.Span{File: source.NoFileID, Start: 0, End: 0}}, false
	}

	hashes := pos - (start + 1)
	lexer.offset = pos + 1

	for lexer.offset < len(lexer.src) {
		if lexer.src[lexer.offset] != '"' {
			lexer.offset++

			continue
		}

		lexer.offset++

		if lexer.consumeClosingHashes(hashes) {
			return lexer.makeToken(TokenString, start, lexer.offset), true
		}
	}

	lexer.reportUnterminatedString(start, lexer.offset)

	return lexer.makeToken(TokenString, start, lexer.offset), true
}

func (lexer *Lexer) consumeClosingHashes(hashes int) bool {
	matchedHashes := 0

	for matchedHashes < hashes && lexer.offset < len(lexer.src) && lexer.src[lexer.offset] == '#' {
		matchedHashes++
		lexer.offset++
	}

	return matchedHashes == hashes
}

func (lexer *Lexer) scanMultilineString() Token {
	start := lexer.offset
	lexer.offset += threeCharTokenWidth

	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if current == '\\' {
			lexer.offset++
			if lexer.offset < len(lexer.src) {
				lexer.offset++
			}

			continue
		}

		if current == '"' && lexer.peekAt(1) == '"' && lexer.peekAt(thirdByteLookahead) == '"' {
			lexer.offset += threeCharTokenWidth

			return lexer.makeToken(TokenString, start, lexer.offset)
		}

		lexer.offset++
	}

	lexer.reportUnterminatedString(start, lexer.offset)

	return lexer.makeToken(TokenString, start, lexer.offset)
}

func (lexer *Lexer) scanIdentOrKeyword() Token {
	start := lexer.offset
	lexer.offset++

	for lexer.offset < len(lexer.src) && isIdentContinue(lexer.src[lexer.offset]) {
		lexer.offset++
	}

	kind := LookupKeyword(lexer.src[start:lexer.offset])

	return lexer.makeToken(kind, start, lexer.offset)
}

func (lexer *Lexer) scanInt() Token {
	start := lexer.offset

	if lexer.src[lexer.offset] == '0' && lexer.offset+1 < len(lexer.src) {
		nextByte := lexer.src[lexer.offset+1]
		if isRadixPrefix(nextByte) {
			lexer.offset += radixPrefixWidth
			lexer.consumeRadixDigits(nextByte)
			lexer.consumeIdentTail()

			return lexer.makeToken(TokenInt, start, lexer.offset)
		}
	}

	lexer.consumeDecimalDigits()

	if lexer.hasFloatFraction() {
		return lexer.scanFloatTail(start)
	}

	if lexer.hasFloatExponent() {
		lexer.consumeFloatExponent()
		lexer.consumeIdentTail()

		return lexer.makeToken(TokenFloat, start, lexer.offset)
	}

	lexer.consumeIdentTail()

	return lexer.makeToken(TokenInt, start, lexer.offset)
}

func (lexer *Lexer) hasFloatFraction() bool {
	if lexer.peekAt(0) != '.' {
		return false
	}

	next := lexer.peekAt(1)
	if isDecimalDigit(next) {
		return true
	}

	return next == '_' && isDecimalDigit(lexer.peekAt(thirdByteLookahead))
}

func (lexer *Lexer) consumeDecimalDigits() {
	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if !isDecimalDigit(current) && current != '_' {
			return
		}

		lexer.offset++
	}
}

func (lexer *Lexer) hasFloatExponent() bool {
	marker := lexer.peekAt(0)
	if marker != 'e' && marker != 'E' {
		return false
	}

	next := lexer.peekAt(1)
	if isDecimalDigit(next) || next == '_' {
		return true
	}

	if next == '+' || next == '-' {
		afterSign := lexer.peekAt(thirdByteLookahead)

		return isDecimalDigit(afterSign) || afterSign == '_'
	}

	return false
}

func (lexer *Lexer) consumeFloatExponent() {
	lexer.offset++ // Consume 'e' or 'E'.
	if sign := lexer.peekAt(0); sign == '+' || sign == '-' {
		lexer.offset++
	}

	lexer.consumeDecimalDigits()
}

func (lexer *Lexer) scanFloatTail(start int) Token {
	lexer.offset++ // Consume '.'
	lexer.consumeDecimalDigits()

	if next := lexer.peekAt(0); next == 'e' || next == 'E' {
		lexer.consumeFloatExponent()
	}

	lexer.consumeIdentTail()

	return lexer.makeToken(TokenFloat, start, lexer.offset)
}

func (lexer *Lexer) consumeRadixDigits(prefix byte) {
	switch prefix {
	case 'x', 'X':
		lexer.consumeHexDigits()
	case 'b', 'B':
		lexer.consumeBinaryDigits()
	case 'o', 'O':
		lexer.consumeOctalDigits()
	}
}

func (lexer *Lexer) consumeHexDigits() {
	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if !isHexDigit(current) && current != '_' {
			return
		}

		lexer.offset++
	}
}

func (lexer *Lexer) consumeBinaryDigits() {
	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if current != '0' && current != '1' && current != '_' {
			return
		}

		lexer.offset++
	}
}

func (lexer *Lexer) consumeOctalDigits() {
	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if (current < '0' || current > '7') && current != '_' {
			return
		}

		lexer.offset++
	}
}

func (lexer *Lexer) consumeIdentTail() {
	for lexer.offset < len(lexer.src) && isIdentContinue(lexer.src[lexer.offset]) {
		lexer.offset++
	}
}

func (lexer *Lexer) scanQuoted(quote byte, kind TokenKind, reportUnterminated func(int, int)) Token {
	start := lexer.offset
	lexer.offset++ // Consume opening quote.

	for lexer.offset < len(lexer.src) {
		current := lexer.src[lexer.offset]
		if current == quote {
			lexer.offset++

			return lexer.makeToken(kind, start, lexer.offset)
		}

		if current == '\n' || current == '\r' {
			reportUnterminated(start, lexer.offset)

			return lexer.makeToken(kind, start, lexer.offset)
		}

		if current == '\\' {
			lexer.offset++
			if lexer.offset < len(lexer.src) && lexer.src[lexer.offset] != '\n' && lexer.src[lexer.offset] != '\r' {
				lexer.offset++
			}

			continue
		}

		lexer.offset++
	}

	reportUnterminated(start, lexer.offset)

	return lexer.makeToken(kind, start, lexer.offset)
}

func (lexer *Lexer) reportUnterminatedString(start, end int) {
	if lexer.bag == nil {
		return
	}

	span := source.Span{
		File:  lexer.fileID,
		Start: start,
		End:   end,
	}

	diagnostic := diag.New(diag.SeverityError, "unterminated string literal").
		WithCode(diagCodeUnterminatedString).
		WithPrimaryLabel(span, "missing closing `\"`").
		WithHelp("add a closing `\"` before the end of the line")

	lexer.bag.Add(diagnostic)
}

func (lexer *Lexer) reportUnterminatedByteLit(start, end int) {
	if lexer.bag == nil {
		return
	}

	span := source.Span{
		File:  lexer.fileID,
		Start: start,
		End:   end,
	}

	diagnostic := diag.New(diag.SeverityError, "unterminated byte literal").
		WithCode(diagCodeUnterminatedString).
		WithPrimaryLabel(span, "missing closing `'`").
		WithHelp("add a closing `'` before the end of the line")

	lexer.bag.Add(diagnostic)
}

func (lexer *Lexer) scanPunctOrOperator() Token {
	if token, matched := lexer.scanDelimiter(); matched {
		return token
	}

	if token, matched := lexer.scanPunct(); matched {
		return token
	}

	if token, matched := lexer.scanArithmeticOp(); matched {
		return token
	}

	if token, matched := lexer.scanCompareOrBitwiseOp(); matched {
		return token
	}

	return lexer.scanInvalid()
}

func (lexer *Lexer) scanDelimiter() (Token, bool) {
	start := lexer.offset

	var kind TokenKind

	switch lexer.src[start] {
	case '(':
		kind = TokenLParen
	case ')':
		kind = TokenRParen
	case '{':
		kind = TokenLBrace
	case '}':
		kind = TokenRBrace
	case '[':
		kind = TokenLBracket
	case ']':
		kind = TokenRBracket
	default:
		return Token{Kind: TokenInvalid, Span: source.Span{File: source.NoFileID, Start: 0, End: 0}}, false
	}

	lexer.offset++

	return lexer.makeToken(kind, start, lexer.offset), true
}

func (lexer *Lexer) scanPunct() (Token, bool) {
	start := lexer.offset

	var kind TokenKind

	switch lexer.src[start] {
	case ',':
		kind = TokenComma
	case ';':
		kind = TokenSemicolon
	case '.':
		return lexer.scanDot(), true
	case '?':
		kind = TokenQuestion
	case '@':
		kind = TokenAt
	case '$':
		kind = TokenDollar
	case '~':
		kind = TokenTilde
	case ':':
		kind = TokenColon
	default:
		return Token{Kind: TokenInvalid, Span: source.Span{File: source.NoFileID, Start: 0, End: 0}}, false
	}

	lexer.offset++

	return lexer.makeToken(kind, start, lexer.offset), true
}

func (lexer *Lexer) scanDot() Token {
	start := lexer.offset

	if lexer.peekAt(1) == '.' {
		if lexer.peekAt(thirdByteLookahead) == '=' {
			lexer.offset += threeCharTokenWidth

			return lexer.makeToken(TokenDotDotEqual, start, lexer.offset)
		}

		if lexer.peekAt(thirdByteLookahead) == '.' {
			lexer.offset += threeCharTokenWidth

			return lexer.makeToken(TokenDotDotDot, start, lexer.offset)
		}

		lexer.offset += twoCharTokenWidth

		return lexer.makeToken(TokenDotDot, start, lexer.offset)
	}

	lexer.offset++

	return lexer.makeToken(TokenDot, start, lexer.offset)
}

func (lexer *Lexer) scanArithmeticOp() (Token, bool) {
	switch lexer.src[lexer.offset] {
	case '+':
		return lexer.scanRepeatOrAssign('+', TokenPlus, TokenPlusPlus, TokenPlusEqual), true
	case '-':
		return lexer.scanRepeatOrAssign('-', TokenMinus, TokenMinusMinus, TokenMinusEqual), true
	case '*':
		return lexer.scanSingleOrAssign(TokenStar, TokenStarEqual), true
	case '/':
		return lexer.scanSingleOrAssign(TokenSlash, TokenSlashEqual), true
	case '%':
		return lexer.scanSingleOrAssign(TokenPercent, TokenPercentEqual), true
	default:
		return Token{Kind: TokenInvalid, Span: source.Span{File: source.NoFileID, Start: 0, End: 0}}, false
	}
}

func (lexer *Lexer) scanCompareOrBitwiseOp() (Token, bool) {
	switch lexer.src[lexer.offset] {
	case '=':
		return lexer.scanSingleOrAssign(TokenEqual, TokenEqualEqual), true
	case '!':
		return lexer.scanSingleOrAssign(TokenBang, TokenBangEqual), true
	case '<':
		return lexer.scanShiftOrCompare(
			'<',
			TokenLess,
			TokenLessEqual,
			TokenLessLess,
			TokenLessLessEqual,
		), true
	case '>':
		return lexer.scanShiftOrCompare(
			'>',
			TokenGreater,
			TokenGreaterEqual,
			TokenGreaterGreater,
			TokenGreaterGreaterEqual,
		), true
	case '&':
		return lexer.scanRepeatOrAssign('&', TokenAmp, TokenAmpAmp, TokenAmpEqual), true
	case '|':
		return lexer.scanRepeatOrAssign('|', TokenPipe, TokenPipePipe, TokenPipeEqual), true
	case '^':
		return lexer.scanSingleOrAssign(TokenCaret, TokenCaretEqual), true
	default:
		return Token{Kind: TokenInvalid, Span: source.Span{File: source.NoFileID, Start: 0, End: 0}}, false
	}
}

func (lexer *Lexer) scanSingleOrAssign(singleKind, assignKind TokenKind) Token {
	start := lexer.offset

	if lexer.peekAt(1) == '=' {
		lexer.offset += twoCharTokenWidth

		return lexer.makeToken(assignKind, start, lexer.offset)
	}

	lexer.offset++

	return lexer.makeToken(singleKind, start, lexer.offset)
}

func (lexer *Lexer) scanRepeatOrAssign(
	repeatByte byte,
	singleKind TokenKind,
	repeatKind TokenKind,
	assignKind TokenKind,
) Token {
	start := lexer.offset
	nextByte := lexer.peekAt(1)

	if nextByte == repeatByte {
		lexer.offset += twoCharTokenWidth

		return lexer.makeToken(repeatKind, start, lexer.offset)
	}

	if nextByte == '=' {
		lexer.offset += twoCharTokenWidth

		return lexer.makeToken(assignKind, start, lexer.offset)
	}

	lexer.offset++

	return lexer.makeToken(singleKind, start, lexer.offset)
}

func (lexer *Lexer) scanShiftOrCompare(
	shiftByte byte,
	singleKind TokenKind,
	equalKind TokenKind,
	shiftKind TokenKind,
	shiftAssignKind TokenKind,
) Token {
	start := lexer.offset
	nextByte := lexer.peekAt(1)

	if nextByte == shiftByte {
		if lexer.peekAt(thirdByteLookahead) == '=' {
			lexer.offset += threeCharTokenWidth

			return lexer.makeToken(shiftAssignKind, start, lexer.offset)
		}

		lexer.offset += twoCharTokenWidth

		return lexer.makeToken(shiftKind, start, lexer.offset)
	}

	if nextByte == '=' {
		lexer.offset += twoCharTokenWidth

		return lexer.makeToken(equalKind, start, lexer.offset)
	}

	lexer.offset++

	return lexer.makeToken(singleKind, start, lexer.offset)
}

func (lexer *Lexer) scanInvalid() Token {
	start := lexer.offset
	decodedRune, width := utf8.DecodeRuneInString(lexer.src[start:])

	if decodedRune == utf8.RuneError && width == singleInvalidByteWidth {
		lexer.offset++
		lexer.reportInvalidByte(start, lexer.offset, lexer.src[start])

		return lexer.makeToken(TokenInvalid, start, lexer.offset)
	}

	lexer.offset += width
	lexer.reportInvalidChar(start, lexer.offset, decodedRune)

	return lexer.makeToken(TokenInvalid, start, lexer.offset)
}

func (lexer *Lexer) reportInvalidChar(start, end int, invalidRune rune) {
	if lexer.bag == nil {
		return
	}

	span := source.Span{
		File:  lexer.fileID,
		Start: start,
		End:   end,
	}

	message := fmt.Sprintf("unexpected character %q", invalidRune)
	diagnostic := diag.New(diag.SeverityError, message).
		WithCode(diagCodeInvalidChar).
		WithPrimaryLabel(span, "not a valid token start")

	lexer.bag.Add(diagnostic)
}

func (lexer *Lexer) reportInvalidByte(start, end int, invalidByte byte) {
	if lexer.bag == nil {
		return
	}

	span := source.Span{
		File:  lexer.fileID,
		Start: start,
		End:   end,
	}

	message := fmt.Sprintf("invalid UTF-8 byte 0x%02x", invalidByte)
	diagnostic := diag.New(diag.SeverityError, message).
		WithCode(diagCodeInvalidChar).
		WithPrimaryLabel(span, "invalid UTF-8 encoding")

	lexer.bag.Add(diagnostic)
}

func isHorizontalSpace(char byte) bool {
	return char == ' ' || char == '\t'
}

func isIdentStart(char byte) bool {
	return (char >= 'a' && char <= 'z') ||
		(char >= 'A' && char <= 'Z') ||
		char == '_'
}

func isIdentContinue(char byte) bool {
	return isIdentStart(char) || isDecimalDigit(char)
}

func isDecimalDigit(char byte) bool {
	return char >= '0' && char <= '9'
}

func isHexDigit(char byte) bool {
	return isDecimalDigit(char) ||
		(char >= 'a' && char <= 'f') ||
		(char >= 'A' && char <= 'F')
}

func isRadixPrefix(char byte) bool {
	return char == 'x' || char == 'X' ||
		char == 'b' || char == 'B' ||
		char == 'o' || char == 'O'
}
