package asm

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type tokenKind uint8

const (
	tokEOF tokenKind = iota
	tokNewline
	tokSemi
	tokIdent
	tokInt
	tokString
	tokReg
	tokDollar
	tokComma
	tokColon
	tokLParen
	tokRParen
	tokLBracket
	tokRBracket
	tokPlus
	tokMinus
	tokStar
	tokSlash
	tokPercent
	tokLShift
	tokRShift
	tokAmp
	tokPipe
	tokCaret
	tokTilde
	tokEqual
	tokAt
	tokBackslash
	tokBang
	tokEqEq
	tokNotEq
	tokLT
	tokLE
	tokGT
	tokGE
	tokAndAnd
	tokOrOr
)

const (
	baseHex     = 16
	baseDec     = 10
	baseOct     = 8
	baseBin     = 2
	maxOctDigit = 3
	maxHexDigit = 2
	intBitSize  = 64
)

type token struct {
	kind tokenKind
	text string
	val  int64
	line int
	col  int
}

func zeroToken() token {
	return token{kind: tokEOF, text: "", val: 0, line: 0, col: 0}
}

type lexer struct {
	filename string
	src      string
	pos      int
	line     int
	col      int
}

func tokenize(filename, src string) ([]token, error) {
	lex := &lexer{
		filename: filename,
		src:      src,
		pos:      0,
		line:     1,
		col:      1,
	}

	var tokens []token

	for lex.pos < len(lex.src) {
		lex.skipHorizontalSpace()

		if lex.pos >= len(lex.src) {
			break
		}

		tok, skipped, err := lex.nextToken()
		if err != nil {
			return nil, err
		}

		if skipped {
			continue
		}

		tokens = append(tokens, tok)
	}

	tokens = append(tokens, token{kind: tokEOF, text: "", val: 0, line: lex.line, col: lex.col})

	return tokens, nil
}

func (lex *lexer) skipHorizontalSpace() {
	for lex.pos < len(lex.src) {
		cur := lex.src[lex.pos]
		if cur != ' ' && cur != '\t' && cur != '\r' {
			return
		}

		lex.advance()
	}
}

func (lex *lexer) advance() byte {
	cur := lex.src[lex.pos]
	lex.pos++

	if cur == '\n' {
		lex.line++
		lex.col = 1
	} else {
		lex.col++
	}

	return cur
}

func (lex *lexer) peekOffset(offset int) byte {
	idx := lex.pos + offset
	if idx >= len(lex.src) {
		return 0
	}

	return lex.src[idx]
}

func (lex *lexer) nextToken() (token, bool, error) {
	cur := lex.src[lex.pos]
	line, col := lex.line, lex.col

	skipped, err := lex.trySkipComment(cur, line)
	if skipped || err != nil {
		return zeroToken(), true, err
	}

	litTok, litOK, litErr := lex.tryScanLiteral(cur, line, col)
	if litOK || litErr != nil {
		return litTok, false, litErr
	}

	wordTok, wordOK, wordErr := lex.tryScanWord(cur, line, col)
	if wordOK || wordErr != nil {
		return wordTok, false, wordErr
	}

	return lex.scanPunct(line, col)
}

func (lex *lexer) trySkipComment(cur byte, line int) (bool, error) {
	if cur == '#' || (cur == '/' && lex.peekOffset(1) == '/') {
		lex.skipLineComment()

		return true, nil
	}

	if cur == '/' && lex.peekOffset(1) == '*' {
		return true, lex.skipBlockComment(line)
	}

	return false, nil
}

func (lex *lexer) tryScanLiteral(cur byte, line, col int) (token, bool, error) {
	if cur == '"' {
		str, err := lex.scanString(line)

		return token{kind: tokString, text: str, val: 0, line: line, col: col}, true, err
	}

	if cur == '\'' {
		val, err := lex.scanChar(line)

		return token{kind: tokInt, text: "", val: val, line: line, col: col}, true, err
	}

	return zeroToken(), false, nil
}

func (lex *lexer) tryScanWord(cur byte, line, col int) (token, bool, error) {
	if cur == '%' && isIdentStart(lex.peekOffset(1)) {
		lex.advance()
		name := lex.scanIdentText()

		return token{kind: tokReg, text: name, val: 0, line: line, col: col}, true, nil
	}

	if isDigit(cur) {
		tok, err := lex.scanNumber(line, col)

		return tok, true, err
	}

	if isIdentStart(cur) {
		text := lex.scanIdentText()

		return token{kind: tokIdent, text: text, val: 0, line: line, col: col}, true, nil
	}

	return zeroToken(), false, nil
}

func (lex *lexer) skipLineComment() {
	for lex.pos < len(lex.src) && lex.src[lex.pos] != '\n' {
		lex.advance()
	}
}

func (lex *lexer) skipBlockComment(startLine int) error {
	lex.advance()
	lex.advance()

	for lex.pos < len(lex.src) {
		if lex.src[lex.pos] == '*' && lex.peekOffset(1) == '/' {
			lex.advance()
			lex.advance()

			return nil
		}

		lex.advance()
	}

	return asmErr(ErrSyntax, lex.filename, startLine, "unterminated block comment")
}

func (lex *lexer) scanPunct(line, col int) (token, bool, error) {
	cur := lex.advance()

	if tok, ok := lex.tryScanTwoCharPunct(cur, line, col); ok {
		return tok, false, nil
	}

	if kind, ok := lookupSinglePunct(cur); ok {
		return token{kind: kind, text: string(cur), val: 0, line: line, col: col}, false, nil
	}

	return zeroToken(), false, asmErr(ErrSyntax, lex.filename, line, "unexpected character %q", cur)
}

func (lex *lexer) tryScanTwoCharPunct(cur byte, line, col int) (token, bool) {
	if lex.pos >= len(lex.src) {
		return zeroToken(), false
	}

	next := lex.src[lex.pos]

	type pairEntry struct {
		first  byte
		second byte
		kind   tokenKind
		text   string
	}

	pairs := [...]pairEntry{
		{first: '<', second: '<', kind: tokLShift, text: "<<"},
		{first: '>', second: '>', kind: tokRShift, text: ">>"},
		{first: '=', second: '=', kind: tokEqEq, text: "=="},
		{first: '!', second: '=', kind: tokNotEq, text: "!="},
		{first: '<', second: '=', kind: tokLE, text: "<="},
		{first: '>', second: '=', kind: tokGE, text: ">="},
		{first: '&', second: '&', kind: tokAndAnd, text: "&&"},
		{first: '|', second: '|', kind: tokOrOr, text: "||"},
	}

	for idx := range pairs {
		if pairs[idx].first == cur && pairs[idx].second == next {
			lex.advance()

			return token{kind: pairs[idx].kind, text: pairs[idx].text, val: 0, line: line, col: col}, true
		}
	}

	return zeroToken(), false
}

func lookupSinglePunct(cur byte) (tokenKind, bool) {
	type punctEntry struct {
		ch   byte
		kind tokenKind
	}

	entries := [...]punctEntry{
		{ch: '\n', kind: tokNewline}, {ch: ';', kind: tokSemi},
		{ch: '$', kind: tokDollar}, {ch: ',', kind: tokComma},
		{ch: ':', kind: tokColon}, {ch: '(', kind: tokLParen},
		{ch: ')', kind: tokRParen}, {ch: '[', kind: tokLBracket},
		{ch: ']', kind: tokRBracket}, {ch: '+', kind: tokPlus},
		{ch: '-', kind: tokMinus}, {ch: '*', kind: tokStar},
		{ch: '/', kind: tokSlash}, {ch: '%', kind: tokPercent},
		{ch: '&', kind: tokAmp}, {ch: '|', kind: tokPipe},
		{ch: '^', kind: tokCaret}, {ch: '~', kind: tokTilde},
		{ch: '=', kind: tokEqual}, {ch: '@', kind: tokAt},
		{ch: '\\', kind: tokBackslash}, {ch: '!', kind: tokBang},
		{ch: '<', kind: tokLT}, {ch: '>', kind: tokGT},
	}

	for idx := range entries {
		if entries[idx].ch == cur {
			return entries[idx].kind, true
		}
	}

	return tokEOF, false
}

func (lex *lexer) scanIdentText() string {
	start := lex.pos

	for lex.pos < len(lex.src) && isIdentPart(lex.src[lex.pos]) {
		lex.advance()
	}

	return lex.src[start:lex.pos]
}

func (lex *lexer) scanNumber(line, col int) (token, error) {
	if base, ok := lex.detectPrefixedRadix(); ok {
		return lex.scanRadixNumber(line, col, base)
	}

	start := lex.pos

	for lex.pos < len(lex.src) && isDigit(lex.src[lex.pos]) {
		lex.advance()
	}

	if lex.isNumericLabelSuffix() {
		lex.advance()
		text := strings.ToLower(lex.src[start:lex.pos])

		return token{kind: tokIdent, text: text, val: 0, line: line, col: col}, nil
	}

	raw := lex.src[start:lex.pos]

	base := baseDec
	if len(raw) > 1 && raw[0] == '0' {
		base = baseOct
	}

	val, err := parseIntLiteral(raw, base)
	if err != nil {
		return zeroToken(), asmErr(ErrSyntax, lex.filename, line, "invalid integer literal %q", raw)
	}

	return token{kind: tokInt, text: raw, val: val, line: line, col: col}, nil
}

func (lex *lexer) detectPrefixedRadix() (int, bool) {
	if lex.src[lex.pos] != '0' || lex.pos+1 >= len(lex.src) {
		return 0, false
	}

	next := lex.src[lex.pos+1]
	if next == 'x' || next == 'X' {
		return baseHex, true
	}

	if (next == 'b' || next == 'B') && isBinDigit(lex.peekOffset(baseBin)) {
		return baseBin, true
	}

	return 0, false
}

func (lex *lexer) isNumericLabelSuffix() bool {
	if lex.pos >= len(lex.src) {
		return false
	}

	dir := lex.src[lex.pos]

	return (dir == 'f' || dir == 'b' || dir == 'F' || dir == 'B') && !isIdentPart(lex.peekOffset(1))
}

func (lex *lexer) scanRadixNumber(line, col, base int) (token, error) {
	start := lex.pos
	lex.advance()
	lex.advance()

	digitStart := lex.pos

	for lex.pos < len(lex.src) {
		cur := lex.src[lex.pos]
		if (base == baseHex && isHexDigit(cur)) || (base == baseBin && isBinDigit(cur)) {
			lex.advance()

			continue
		}

		break
	}

	if lex.pos == digitStart {
		return zeroToken(), asmErr(ErrSyntax, lex.filename, line, "empty integer literal %q", lex.src[start:lex.pos])
	}

	raw := lex.src[start:lex.pos]

	val, err := parseIntLiteral(lex.src[digitStart:lex.pos], base)
	if err != nil {
		return zeroToken(), asmErr(ErrSyntax, lex.filename, line, "invalid integer literal %q", raw)
	}

	return token{kind: tokInt, text: raw, val: val, line: line, col: col}, nil
}

func parseIntLiteral(digits string, base int) (int64, error) {
	uval, err := strconv.ParseUint(digits, base, intBitSize)
	if err != nil {
		return 0, fmt.Errorf("parse integer %q: %w", digits, err)
	}

	return uint64ToInt64(uval), nil
}

func (lex *lexer) scanString(startLine int) (string, error) {
	lex.advance()

	var buf strings.Builder

	for lex.pos < len(lex.src) {
		cur := lex.advance()
		if cur == '"' {
			return buf.String(), nil
		}

		if cur == '\n' {
			return "", asmErr(ErrSyntax, lex.filename, startLine, "unterminated string literal")
		}

		if cur != '\\' {
			buf.WriteByte(cur)

			continue
		}

		escaped, err := lex.scanEscape(startLine)
		if err != nil {
			return "", err
		}

		buf.WriteByte(escaped)
	}

	return "", asmErr(ErrSyntax, lex.filename, startLine, "unterminated string literal")
}

func (lex *lexer) scanChar(startLine int) (int64, error) {
	lex.advance()

	if lex.pos >= len(lex.src) {
		return 0, asmErr(ErrSyntax, lex.filename, startLine, "unterminated character literal")
	}

	cur := lex.advance()

	var val byte

	if cur == '\\' {
		escaped, err := lex.scanEscape(startLine)
		if err != nil {
			return 0, err
		}

		val = escaped
	} else {
		val = cur
	}

	if lex.pos < len(lex.src) && lex.src[lex.pos] == '\'' {
		lex.advance()
	}

	return int64(val), nil
}

func (lex *lexer) scanEscape(line int) (byte, error) {
	if lex.pos >= len(lex.src) {
		return 0, asmErr(ErrSyntax, lex.filename, line, "unterminated escape sequence")
	}

	cur := lex.advance()

	if mapped, ok := lookupSimpleEscape(cur); ok {
		return mapped, nil
	}

	if cur == 'x' || cur == 'X' {
		return lex.scanHexEscape(line)
	}

	if cur >= '0' && cur <= '7' {
		return lex.scanOctalEscape(cur), nil
	}

	return cur, nil
}

func lookupSimpleEscape(cur byte) (byte, bool) {
	type escEntry struct {
		in  byte
		out byte
	}

	entries := [...]escEntry{
		{in: 'n', out: '\n'}, {in: 'r', out: '\r'}, {in: 't', out: '\t'},
		{in: 'b', out: '\b'}, {in: 'f', out: '\f'}, {in: 'a', out: '\a'},
		{in: 'v', out: '\v'}, {in: '\\', out: '\\'}, {in: '"', out: '"'},
		{in: '\'', out: '\''},
	}

	for idx := range entries {
		if entries[idx].in == cur {
			return entries[idx].out, true
		}
	}

	return 0, false
}

func (lex *lexer) scanHexEscape(line int) (byte, error) {
	var acc uint8

	digits := 0

	for digits < maxHexDigit && lex.pos < len(lex.src) && isHexDigit(lex.src[lex.pos]) {
		acc = acc*baseHex + hexVal(lex.advance())
		digits++
	}

	if digits == 0 {
		return 0, asmErr(ErrSyntax, lex.filename, line, "invalid hex escape sequence")
	}

	return acc, nil
}

func (lex *lexer) scanOctalEscape(first byte) byte {
	acc := first - '0'
	digits := 1

	for digits < maxOctDigit && lex.pos < len(lex.src) {
		next := lex.src[lex.pos]
		if next < '0' || next > '7' {
			break
		}

		acc = acc*baseOct + (lex.advance() - '0')
		digits++
	}

	return acc
}

func isDigit(cur byte) bool {
	return cur >= '0' && cur <= '9'
}

func isBinDigit(cur byte) bool {
	return cur == '0' || cur == '1'
}

func isHexDigit(cur byte) bool {
	return isDigit(cur) || (cur >= 'a' && cur <= 'f') || (cur >= 'A' && cur <= 'F')
}

func hexVal(digit byte) uint8 {
	if digit >= '0' && digit <= '9' {
		return digit - '0'
	}

	if digit >= 'a' && digit <= 'f' {
		return digit - 'a' + baseDec
	}

	return digit - 'A' + baseDec
}

func isIdentStart(cur byte) bool {
	return (cur >= 'a' && cur <= 'z') || (cur >= 'A' && cur <= 'Z') || cur == '_' || cur == '.'
}

func isIdentPart(cur byte) bool {
	return isIdentStart(cur) || isDigit(cur) || cur == '$'
}

func uint64ToInt64(bits uint64) int64 {
	if bits <= math.MaxInt64 {
		return int64(bits)
	}

	return math.MinInt64 + int64(bits&math.MaxInt64)
}
