package ast

import (
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	radixBinary  = 2
	radixOctal   = 8
	radixDecimal = 10
	radixHex     = 16

	radixPrefixWidth      = 2
	minQuotedStringLen    = 2
	minMultilineStringLen = 6
	multilineDelimiterLen = 3
	crlfLen               = 2
	hexEscapeDigits       = 2
	hexNibbleShift       = 4
	maxUnicodeEscapeHex  = 6
	singleByteEscapeStep = 2
	hexEscapeTotalLen    = 4
	unicodePrefixLen     = 3
	minHexAlphaValue     = 10
)

func (lower *lowerer) lowerIntLit(
	tok *cst.Token,
	syntax *cst.Node,
	negated bool,
	overflowSpan source.Span,
) Expr {
	raw := lower.tokenText(tok)
	litSpan := tok.Span()
	radix, digitStart := detectIntRadix(raw)
	digitEnd := scanRadixDigits(raw, digitStart, radix)
	digitsRaw := raw[digitStart:digitEnd]
	suffixRaw := raw[digitEnd:]

	if !lower.validateIntParts(raw, digitsRaw, suffixRaw, radix, digitStart, digitEnd, litSpan) {
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	suffix, ok := lower.resolveIntSuffix(suffixRaw, litSpan, digitEnd)
	if !ok {
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	value, overflow := parseIntMagnitude(digitsRaw, radix, suffix, negated)
	if overflow {
		reportSpan := litSpan
		displayLit := raw

		if negated && suffix.IsSigned() && overflowSpan.IsValid() {
			reportSpan = overflowSpan
			displayLit = "-" + raw
		}

		lower.reportError(
			diagCodeIntLiteralOverflow,
			fmt.Sprintf("integer literal `%s` overflows `%s`", displayLit, suffix.TypeName()),
			fmt.Sprintf("value out of range for `%s`", suffix.TypeName()),
			fmt.Sprintf("use a value within the range of `%s` or a wider integer type suffix", suffix.TypeName()),
			reportSpan,
		)

		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	return &IntLit{
		Base:   newBase(litSpan, syntax),
		Raw:    raw,
		Value:  value,
		Radix:  radix,
		Suffix: suffix,
	}
}

func detectIntRadix(raw string) (int, int) {
	if len(raw) < radixPrefixWidth || raw[0] != '0' {
		return radixDecimal, 0
	}

	switch raw[1] {
	case 'x', 'X':
		return radixHex, radixPrefixWidth
	case 'b', 'B':
		return radixBinary, radixPrefixWidth
	case 'o', 'O':
		return radixOctal, radixPrefixWidth
	default:
		return radixDecimal, 0
	}
}

func scanRadixDigits(raw string, start, radix int) int {
	idx := start
	for idx < len(raw) {
		char := raw[idx]
		if char != '_' && !isDigitForRadix(char, radix) {
			break
		}

		idx++
	}

	return idx
}

func (lower *lowerer) validateIntParts(
	raw string,
	digitsRaw string,
	suffixRaw string,
	radix int,
	digitStart int,
	digitEnd int,
	litSpan source.Span,
) bool {
	if len(suffixRaw) > 0 && isDecimalDigitByte(suffixRaw[0]) {
		badSpan := subSpan(litSpan, digitEnd, digitEnd+1)
		lower.reportError(
			diagCodeMalformedIntLiteral,
			fmt.Sprintf("invalid digit %q in base-%d integer literal `%s`", suffixRaw[0], radix, raw),
			fmt.Sprintf("not a valid base-%d digit", radix),
			"",
			badSpan,
		)

		return false
	}

	if !hasAnyDigit(digitsRaw) {
		lower.reportError(
			diagCodeMalformedIntLiteral,
			fmt.Sprintf("integer literal `%s` has no digits", raw),
			"expected at least one digit after radix prefix",
			"",
			litSpan,
		)

		return false
	}

	return lower.validateIntUnderscores(raw, digitsRaw, suffixRaw, digitStart, litSpan)
}

func (lower *lowerer) validateIntUnderscores(
	raw string,
	digitsRaw string,
	suffixRaw string,
	digitStart int,
	litSpan source.Span,
) bool {
	if digitStart > 0 && digitsRaw[0] == '_' {
		badSpan := subSpan(litSpan, digitStart, digitStart+1)
		lower.reportError(
			diagCodeMalformedIntLiteral,
			fmt.Sprintf("invalid underscore after radix prefix in integer literal `%s`", raw),
			"remove `_` immediately after the radix prefix",
			"",
			badSpan,
		)

		return false
	}

	if doubleIdx := strings.Index(digitsRaw, "__"); doubleIdx >= 0 {
		badSpan := subSpan(litSpan, digitStart+doubleIdx, digitStart+doubleIdx+radixPrefixWidth)
		lower.reportError(
			diagCodeMalformedIntLiteral,
			fmt.Sprintf("consecutive underscores in integer literal `%s`", raw),
			"use only a single `_` as a digit separator",
			"",
			badSpan,
		)

		return false
	}

	if suffixRaw == "" && digitsRaw[len(digitsRaw)-1] == '_' {
		endOffset := digitStart + len(digitsRaw)
		badSpan := subSpan(litSpan, endOffset-1, endOffset)
		lower.reportError(
			diagCodeMalformedIntLiteral,
			fmt.Sprintf("trailing underscore in integer literal `%s`", raw),
			"remove trailing `_` or add a type suffix",
			"",
			badSpan,
		)

		return false
	}

	return true
}

func (lower *lowerer) resolveIntSuffix(
	suffixRaw string,
	litSpan source.Span,
	suffixOffset int,
) (IntSuffix, bool) {
	if suffixRaw == "" {
		lower.reportError(
			diagCodeMissingIntSuffix,
			"integer literal requires an explicit type suffix",
			"missing integer type suffix",
			"add a type suffix such as `i32`, `u8`, or `usize`",
			litSpan,
		)

		return IntSuffixInvalid, false
	}

	suffix, ok := ParseIntSuffix(suffixRaw)
	if !ok {
		suffixSpan := subSpan(litSpan, suffixOffset, suffixOffset+len(suffixRaw))
		lower.reportError(
			diagCodeUnknownIntSuffix,
			fmt.Sprintf("unknown integer literal suffix `%s`", suffixRaw),
			"invalid integer type suffix",
			"valid suffixes are `i8`, `i16`, `i32`, `i64`, `isize`, `u8`, `u16`, `u32`, `u64`, and `usize`",
			suffixSpan,
		)

		return IntSuffixInvalid, false
	}

	return suffix, true
}

func parseIntMagnitude(digitsRaw string, radix int, suffix IntSuffix, negated bool) (uint64, bool) {
	maxVal := maxMagnitudeForSuffix(suffix, negated)
	base := radixToUint64(radix)

	var value uint64

	for idx := range len(digitsRaw) {
		char := digitsRaw[idx]
		if char == '_' {
			continue
		}

		digit := uint64(digitValue(char))
		if value > (maxVal-digit)/base {
			return 0, true
		}

		value = value*base + digit
	}

	return value, false
}

func radixToUint64(radix int) uint64 {
	switch radix {
	case radixBinary:
		return radixBinary
	case radixOctal:
		return radixOctal
	case radixHex:
		return radixHex
	default:
		return radixDecimal
	}
}

func maxMagnitudeForSuffix(suffix IntSuffix, negated bool) uint64 {
	posMaxTable := [...]uint64{
		IntSuffixInvalid: 0,
		IntSuffixI8:      math.MaxInt8,
		IntSuffixI16:     math.MaxInt16,
		IntSuffixI32:     math.MaxInt32,
		IntSuffixI64:     math.MaxInt64,
		IntSuffixISize:   math.MaxInt64,
		IntSuffixU8:      math.MaxUint8,
		IntSuffixU16:     math.MaxUint16,
		IntSuffixU32:     math.MaxUint32,
		IntSuffixU64:     math.MaxUint64,
		IntSuffixUSize:   math.MaxUint64,
	}

	idx := int(suffix)
	if idx < 0 || idx >= len(posMaxTable) {
		return 0
	}

	limit := posMaxTable[idx]
	if negated && suffix.IsSigned() {
		return limit + 1
	}

	return limit
}

func (lower *lowerer) lowerStringLit(tok *cst.Token, syntax *cst.Node) Expr {
	raw := lower.tokenText(tok)
	litSpan := tok.Span()

	if len(raw) >= 1 && raw[0] == 'r' {
		return lower.lowerRawStringLit(raw, litSpan, syntax)
	}

	if isMultilineString(raw) {
		return lower.lowerMultilineStringLit(raw, litSpan, syntax)
	}

	if len(raw) < minQuotedStringLen || raw[0] != '"' || raw[len(raw)-1] != '"' {
		// Unterminated string literals are already diagnosed by the lexer (E0002).
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	inner := raw[1 : len(raw)-1]

	return lower.decodeEscapedStringLit(raw, inner, 1, litSpan, syntax)
}

func isMultilineString(raw string) bool {
	return len(raw) >= minMultilineStringLen &&
		strings.HasPrefix(raw, `"""`) &&
		strings.HasSuffix(raw, `"""`)
}

func (lower *lowerer) lowerRawStringLit(raw string, litSpan source.Span, syntax *cst.Node) Expr {
	hashes := 0
	for 1+hashes < len(raw) && raw[1+hashes] == '#' {
		hashes++
	}

	openQuote := 1 + hashes
	closeStart := len(raw) - 1 - hashes

	if openQuote >= closeStart || raw[openQuote] != '"' || raw[closeStart] != '"' {
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	for idx := closeStart + 1; idx < len(raw); idx++ {
		if raw[idx] != '#' {
			return &BadExpr{Base: newBase(litSpan, syntax)}
		}
	}

	inner := raw[openQuote+1 : closeStart]

	return &StringLit{
		Base:  newBase(litSpan, syntax),
		Raw:   raw,
		Value: []byte(inner),
	}
}

func (lower *lowerer) lowerMultilineStringLit(raw string, litSpan source.Span, syntax *cst.Node) Expr {
	innerOffset := multilineDelimiterLen
	inner := raw[multilineDelimiterLen : len(raw)-multilineDelimiterLen]

	if len(inner) >= crlfLen && inner[0] == '\r' && inner[1] == '\n' {
		inner = inner[crlfLen:]
		innerOffset += crlfLen
	} else if len(inner) >= 1 && inner[0] == '\n' {
		inner = inner[1:]
		innerOffset++
	}

	return lower.decodeEscapedStringLit(raw, inner, innerOffset, litSpan, syntax)
}

func (lower *lowerer) decodeEscapedStringLit(
	raw string,
	inner string,
	innerOffset int,
	litSpan source.Span,
	syntax *cst.Node,
) Expr {
	decoded := make([]byte, 0, len(inner))
	hasErr := false
	idx := 0

	for idx < len(inner) {
		if inner[idx] != '\\' {
			decoded = append(decoded, inner[idx])
			idx++

			continue
		}

		nextDecoded, nextIdx, ok := lower.decodeEscape(inner, idx, innerOffset, litSpan)
		if !ok {
			hasErr = true
		} else {
			decoded = append(decoded, nextDecoded...)
		}

		idx = nextIdx
	}

	if hasErr {
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	return &StringLit{
		Base:  newBase(litSpan, syntax),
		Raw:   raw,
		Value: decoded,
	}
}

func (lower *lowerer) decodeEscape(
	inner string,
	escIdx int,
	innerOffset int,
	litSpan source.Span,
) ([]byte, int, bool) {
	if escIdx+1 >= len(inner) {
		badSpan := subSpan(litSpan, innerOffset+escIdx, innerOffset+len(inner))
		lower.reportError(
			diagCodeInvalidEscape,
			"incomplete escape sequence in string literal",
			"expected escape character after `\\`",
			"",
			badSpan,
		)

		return nil, len(inner), false
	}

	escChar := inner[escIdx+1]
	if simpleByte, ok := simpleEscapeByte(escChar); ok {
		return []byte{simpleByte}, escIdx + singleByteEscapeStep, true
	}

	if escChar == 'x' {
		return lower.decodeHexEscape(inner, escIdx, innerOffset, litSpan)
	}

	if escChar == 'u' {
		return lower.decodeUnicodeEscape(inner, escIdx, innerOffset, litSpan)
	}

	badRune, width := utf8.DecodeRuneInString(inner[escIdx+1:])
	badSpan := subSpan(litSpan, innerOffset+escIdx, innerOffset+escIdx+1+width)
	lower.reportError(
		diagCodeInvalidEscape,
		fmt.Sprintf("unknown escape sequence `\\%c` in string literal", badRune),
		"invalid escape sequence",
		"supported escapes are `\\n`, `\\r`, `\\t`, `\\\\`, `\\\"`, `\\0`, `\\xHH`, and `\\u{...}`",
		badSpan,
	)

	return nil, escIdx + 1 + width, false
}

func simpleEscapeByte(escChar byte) (byte, bool) {
	switch escChar {
	case 'n':
		return '\n', true
	case 'r':
		return '\r', true
	case 't':
		return '\t', true
	case '\\':
		return '\\', true
	case '"':
		return '"', true
	case '0':
		return 0, true
	default:
		return 0, false
	}
}

func (lower *lowerer) decodeHexEscape(
	inner string,
	escIdx int,
	innerOffset int,
	litSpan source.Span,
) ([]byte, int, bool) {
	digitsStart := escIdx + singleByteEscapeStep
	digitsEnd := min(digitsStart+hexEscapeDigits, len(inner))

	if digitsEnd-digitsStart < hexEscapeDigits {
		badSpan := subSpan(litSpan, innerOffset+escIdx, innerOffset+digitsEnd)
		lower.reportError(
			diagCodeInvalidEscape,
			"incomplete hexadecimal escape sequence in string literal",
			"expected 2 hexadecimal digits after `\\x`",
			"write `\\xHH` using two hex digits `0-9`, `a-f`, or `A-F`",
			badSpan,
		)

		return nil, digitsEnd, false
	}

	highByte := inner[digitsStart]
	lowByte := inner[digitsStart+1]

	if !isHexDigitByte(highByte) || !isHexDigitByte(lowByte) {
		badSpan := subSpan(litSpan, innerOffset+escIdx, innerOffset+escIdx+hexEscapeTotalLen)
		lower.reportError(
			diagCodeInvalidEscape,
			fmt.Sprintf("invalid hexadecimal escape sequence `%s`", inner[escIdx:escIdx+hexEscapeTotalLen]),
			"expected hexadecimal digits `0-9`, `a-f`, or `A-F`",
			"",
			badSpan,
		)

		return nil, escIdx + hexEscapeTotalLen, false
	}

	value := (digitValue(highByte) << hexNibbleShift) | digitValue(lowByte)

	return []byte{value}, escIdx + hexEscapeTotalLen, true
}

func (lower *lowerer) decodeUnicodeEscape(
	inner string,
	escIdx int,
	innerOffset int,
	litSpan source.Span,
) ([]byte, int, bool) {
	braceStart := escIdx + singleByteEscapeStep
	if braceStart >= len(inner) || inner[braceStart] != '{' {
		badSpan := subSpan(litSpan, innerOffset+escIdx, innerOffset+braceStart)
		lower.reportError(
			diagCodeInvalidEscape,
			"malformed Unicode escape sequence in string literal",
			"expected `{` after `\\u`",
			"write Unicode escapes as `\\u{HHHH}`",
			badSpan,
		)

		return nil, braceStart, false
	}

	closeRel := strings.IndexByte(inner[braceStart+1:], '}')
	if closeRel < 0 {
		badSpan := subSpan(litSpan, innerOffset+escIdx, innerOffset+len(inner))
		lower.reportError(
			diagCodeInvalidEscape,
			"unterminated Unicode escape sequence in string literal",
			"missing closing `}`",
			"close the Unicode escape with `}`",
			badSpan,
		)

		return nil, len(inner), false
	}

	hexPart := inner[braceStart+1 : braceStart+1+closeRel]
	nextIdx := escIdx + unicodePrefixLen + closeRel + 1
	fullSpan := subSpan(litSpan, innerOffset+escIdx, innerOffset+nextIdx)

	decodedRune, ok := lower.parseUnicodeScalar(hexPart, fullSpan)
	if !ok {
		return nil, nextIdx, false
	}

	return utf8.AppendRune(nil, decodedRune), nextIdx, true
}

func (lower *lowerer) parseUnicodeScalar(hexPart string, fullSpan source.Span) (rune, bool) {
	if len(hexPart) == 0 || len(hexPart) > maxUnicodeEscapeHex {
		lower.reportError(
			diagCodeInvalidEscape,
			fmt.Sprintf("invalid Unicode escape `\\u{%s}`", hexPart),
			"expected 1 to 6 hexadecimal digits",
			"",
			fullSpan,
		)

		return 0, false
	}

	var codePoint uint32

	for idx := range len(hexPart) {
		char := hexPart[idx]
		if !isHexDigitByte(char) {
			lower.reportError(
				diagCodeInvalidEscape,
				fmt.Sprintf("invalid hexadecimal digit %q in Unicode escape `\\u{%s}`", char, hexPart),
				"expected hexadecimal digits `0-9`, `a-f`, or `A-F`",
				"",
				fullSpan,
			)

			return 0, false
		}

		codePoint = (codePoint << hexNibbleShift) | uint32(digitValue(char))
	}

	decoded := rune(codePoint)
	if !utf8.ValidRune(decoded) {
		lower.reportError(
			diagCodeInvalidEscape,
			fmt.Sprintf("invalid Unicode scalar value `\\u{%s}`", hexPart),
			"must be a valid Unicode scalar value (not a surrogate and <= 0x10FFFF)",
			"",
			fullSpan,
		)

		return 0, false
	}

	return decoded, true
}

func subSpan(parent source.Span, relStart, relEnd int) source.Span {
	if !parent.IsValid() {
		return zeroSpan()
	}

	start := parent.Start + relStart
	end := parent.Start + relEnd

	if start > parent.End {
		start = parent.End
	}

	if end > parent.End {
		end = parent.End
	}

	if end < start {
		end = start
	}

	return source.Span{
		File:  parent.File,
		Start: start,
		End:   end,
	}
}

func hasAnyDigit(digitsRaw string) bool {
	for idx := range len(digitsRaw) {
		if digitsRaw[idx] != '_' {
			return true
		}
	}

	return false
}

func isDecimalDigitByte(char byte) bool {
	return char >= '0' && char <= '9'
}

func isHexDigitByte(char byte) bool {
	return isDecimalDigitByte(char) ||
		(char >= 'a' && char <= 'f') ||
		(char >= 'A' && char <= 'F')
}

func isDigitForRadix(char byte, radix int) bool {
	switch radix {
	case radixBinary:
		return char == '0' || char == '1'
	case radixOctal:
		return char >= '0' && char <= '7'
	case radixHex:
		return isHexDigitByte(char)
	default:
		return isDecimalDigitByte(char)
	}
}

func digitValue(char byte) byte {
	if char >= '0' && char <= '9' {
		return char - '0'
	}

	if char >= 'a' && char <= 'f' {
		return char - 'a' + minHexAlphaValue
	}

	return char - 'A' + minHexAlphaValue
}
