package ast_test

import (
	"bytes"
	"math"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
)

type validIntLitCase struct {
	name       string
	expr       string
	wantNeg    bool
	wantVal    uint64
	wantRadix  int
	wantSuffix ast.IntSuffix
}

func extractSingleExpr(t *testing.T, astFile *ast.File) ast.Expr {
	t.Helper()

	if len(astFile.Decls) != 1 {
		t.Fatalf("len(Decls) = %d, want 1", len(astFile.Decls))
	}

	fnDecl, isFn := astFile.Decls[0].(*ast.FunctionDecl)
	if !isFn || fnDecl.Body == nil || len(fnDecl.Body.Stmts) != 1 {
		t.Fatalf("expected single statement in wrapper function")
	}

	varDecl, isVar := fnDecl.Body.Stmts[0].(*ast.VarDecl)
	if !isVar {
		t.Fatalf("stmt[0] = %T, want *ast.VarDecl", fnDecl.Body.Stmts[0])
	}

	return varDecl.Init
}

func validIntLitCases() []validIntLitCase {
	signed := validSignedIntLitCases()
	unsigned := validUnsignedIntLitCases()

	return append(signed, unsigned...)
}

func validSignedIntLitCases() []validIntLitCase {
	return []validIntLitCase{
		{
			name: "zero_i32", expr: "0i32", wantNeg: false,
			wantVal: 0, wantRadix: 10, wantSuffix: ast.IntSuffixI32,
		},
		{
			name: "i8_max", expr: "127i8", wantNeg: false,
			wantVal: 127, wantRadix: 10, wantSuffix: ast.IntSuffixI8,
		},
		{
			name: "i8_min", expr: "-128i8", wantNeg: true,
			wantVal: 128, wantRadix: 10, wantSuffix: ast.IntSuffixI8,
		},
		{
			name: "i8_min_hex", expr: "-0x80i8", wantNeg: true,
			wantVal: 128, wantRadix: 16, wantSuffix: ast.IntSuffixI8,
		},
		{
			name: "i16_min", expr: "-32768i16", wantNeg: true,
			wantVal: 32768, wantRadix: 10, wantSuffix: ast.IntSuffixI16,
		},
		{
			name: "i32_min", expr: "-2147483648i32", wantNeg: true,
			wantVal: 1 << 31, wantRadix: 10, wantSuffix: ast.IntSuffixI32,
		},
		{
			name: "i64_min", expr: "-9223372036854775808i64", wantNeg: true,
			wantVal: 1 << 63, wantRadix: 10, wantSuffix: ast.IntSuffixI64,
		},
		{
			name: "isize_min", expr: "-9223372036854775808isize", wantNeg: true,
			wantVal: 1 << 63, wantRadix: 10, wantSuffix: ast.IntSuffixISize,
		},
		{
			name: "i64_underscores", expr: "1_000_000_i64", wantNeg: false,
			wantVal: 1000000, wantRadix: 10, wantSuffix: ast.IntSuffixI64,
		},
	}
}

func validUnsignedIntLitCases() []validIntLitCase {
	return []validIntLitCase{
		{
			name: "u8_max", expr: "0xffu8", wantNeg: false,
			wantVal: math.MaxUint8, wantRadix: 16, wantSuffix: ast.IntSuffixU8,
		},
		{
			name: "u8_underscore_before_suffix", expr: "0xff_u8", wantNeg: false,
			wantVal: math.MaxUint8, wantRadix: 16, wantSuffix: ast.IntSuffixU8,
		},
		{
			name: "u16_octal", expr: "0o755u16", wantNeg: false,
			wantVal: 0o755, wantRadix: 8, wantSuffix: ast.IntSuffixU16,
		},
		{
			name: "u8_binary", expr: "0b1010_0101u8", wantNeg: false,
			wantVal: 0b10100101, wantRadix: 2, wantSuffix: ast.IntSuffixU8,
		},
		{
			name: "u32_hex_upper", expr: "0XDEAD_BEEFu32", wantNeg: false,
			wantVal: 0xDEADBEEF, wantRadix: 16, wantSuffix: ast.IntSuffixU32,
		},
		{
			name: "u64_max", expr: "18446744073709551615u64", wantNeg: false,
			wantVal: math.MaxUint64, wantRadix: 10, wantSuffix: ast.IntSuffixU64,
		},
		{
			name: "usize_max", expr: "0xffff_ffff_ffff_ffffusize", wantNeg: false,
			wantVal: math.MaxUint64, wantRadix: 16, wantSuffix: ast.IntSuffixUSize,
		},
	}
}

func TestLowerValidIntLiterals(t *testing.T) {
	t.Parallel()

	for _, testCase := range validIntLitCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { var x = " + testCase.expr + "; }\n"
			_, astFile := lowerClean(t, testCase.name+".tmznr", src)
			expr := extractSingleExpr(t, astFile)

			if testCase.wantNeg {
				unaryExpr, isUnary := expr.(*ast.UnaryExpr)
				if !isUnary || unaryExpr.Op != ast.UnaryNeg {
					t.Fatalf("expected UnaryNeg, got %#v", expr)
				}

				expr = unaryExpr.Operand
			}

			intLit, isInt := expr.(*ast.IntLit)
			if !isInt {
				t.Fatalf("expected *ast.IntLit, got %T", expr)
			}

			if intLit.Value != testCase.wantVal || intLit.Radix != testCase.wantRadix || intLit.Suffix != testCase.wantSuffix {
				t.Fatalf(
					"IntLit = (val=%d, radix=%d, suffix=%v), want (%d, %d, %v)",
					intLit.Value,
					intLit.Radix,
					intLit.Suffix,
					testCase.wantVal,
					testCase.wantRadix,
					testCase.wantSuffix,
				)
			}
		})
	}
}

func TestLowerInvalidIntLiterals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		expr     string
		wantCode string
	}{
		{name: "missing_suffix_dec", expr: "443", wantCode: diagCodeMissingIntSuffix},
		{name: "missing_suffix_hex", expr: "0xff", wantCode: diagCodeMissingIntSuffix},
		{name: "unknown_suffix", expr: "123bad", wantCode: diagCodeUnknownIntSuffix},
		{name: "unknown_u128", expr: "1u128", wantCode: diagCodeUnknownIntSuffix},
		{name: "hex_non_hex_tail", expr: "0x1gu8", wantCode: diagCodeUnknownIntSuffix},
		{name: "empty_hex", expr: "0x", wantCode: diagCodeMalformedIntLiteral},
		{name: "empty_hex_with_suffix", expr: "0xi32", wantCode: diagCodeMalformedIntLiteral},
		{name: "only_underscore_after_radix", expr: "0b_u8", wantCode: diagCodeMalformedIntLiteral},
		{name: "leading_underscore_after_radix", expr: "0x_ffu8", wantCode: diagCodeMalformedIntLiteral},
		{name: "consecutive_underscores", expr: "1__0i32", wantCode: diagCodeMalformedIntLiteral},
		{name: "trailing_underscore_without_suffix", expr: "10_", wantCode: diagCodeMalformedIntLiteral},
		{name: "invalid_binary_digit", expr: "0b102i32", wantCode: diagCodeMalformedIntLiteral},
		{name: "invalid_octal_digit", expr: "0o89u16", wantCode: diagCodeMalformedIntLiteral},
		{name: "overflow_i8_pos", expr: "128i8", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_i8_plus", expr: "+128i8", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_i8_paren_neg", expr: "-(128i8)", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_i8_neg", expr: "-129i8", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_u8", expr: "256u8", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_i32_pos", expr: "2147483648i32", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_i32_neg", expr: "-2147483649i32", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_i64_pos", expr: "9223372036854775808i64", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_i64_neg", expr: "-9223372036854775809i64", wantCode: diagCodeIntLiteralOverflow},
		{name: "overflow_u64", expr: "18446744073709551616u64", wantCode: diagCodeIntLiteralOverflow},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { var x = " + testCase.expr + "; }\n"
			_, file, _, bag := lowerWithDiagnostics(t, testCase.name+".tmznr", src)

			if !hasDiagCode(bag, testCase.wantCode) {
				t.Fatalf("expected diagnostic %s for %q, got %+v", testCase.wantCode, testCase.expr, bag.Diagnostics())
			}

			if testCase.name == "overflow_i8_neg" {
				span, hasSpan := bag.Diagnostics()[0].PrimarySpan()
				if !hasSpan {
					t.Fatalf("expected primary span on overflow diagnostic")
				}

				slice, err := file.Slice(span)
				if err != nil {
					t.Fatalf("file.Slice error: %v", err)
				}

				if slice != "-129i8" {
					t.Fatalf("overflow primary span text = %q, want %q", slice, "-129i8")
				}
			}
		})
	}
}

func TestLowerValidStringLiterals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		lit  string
		want []byte
	}{
		{name: "empty", lit: `""`, want: []byte{}},
		{name: "plain_ascii", lit: `"hello world"`, want: []byte("hello world")},
		{name: "utf8_direct", lit: `"café Ω 🚀"`, want: []byte("café Ω 🚀")},
		{name: "simple_escapes", lit: `"a\nb\rc\td\\e\"f\0g"`, want: []byte("a\nb\rc\td\\e\"f\x00g")},
		{name: "hex_escapes", lit: `"\x00\x7f\xff"`, want: []byte{0x00, 0x7f, 0xff}},
		{name: "unicode_escapes", lit: `"\u{41}\u{03A9}\u{1F680}"`, want: []byte("AΩ🚀")},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { var s = " + testCase.lit + "; }\n"
			_, astFile := lowerClean(t, testCase.name+".tmznr", src)
			expr := extractSingleExpr(t, astFile)

			strLit, isStr := expr.(*ast.StringLit)
			if !isStr {
				t.Fatalf("expected *ast.StringLit, got %T", expr)
			}

			if strLit.Raw != testCase.lit {
				t.Fatalf("Raw = %q, want %q", strLit.Raw, testCase.lit)
			}

			if !bytes.Equal(strLit.Value, testCase.want) {
				t.Fatalf("Value = %x, want %x", strLit.Value, testCase.want)
			}
		})
	}
}

func TestLowerInvalidStringEscapes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		lit          string
		wantCount    int
		wantBadSlice string
	}{
		{name: "unknown_escape", lit: `"abc\qdef"`, wantCount: 1, wantBadSlice: `\q`},
		{name: "incomplete_hex_empty", lit: `"\x"`, wantCount: 1, wantBadSlice: `\x`},
		{name: "incomplete_hex_one", lit: `"\x1"`, wantCount: 1, wantBadSlice: `\x1`},
		{name: "non_hex_digits", lit: `"\xZZ"`, wantCount: 1, wantBadSlice: `\xZZ`},
		{name: "unicode_missing_brace", lit: `"\u1234"`, wantCount: 1, wantBadSlice: `\u`},
		{name: "unicode_unclosed", lit: `"\u{1234"`, wantCount: 1, wantBadSlice: `\u{1234`},
		{name: "unicode_empty", lit: `"\u{}"`, wantCount: 1, wantBadSlice: `\u{}`},
		{name: "unicode_too_long", lit: `"\u{1234567}"`, wantCount: 1, wantBadSlice: `\u{1234567}`},
		{name: "unicode_non_hex", lit: `"\u{12G4}"`, wantCount: 1, wantBadSlice: `\u{12G4}`},
		{name: "unicode_surrogate", lit: `"\u{D800}"`, wantCount: 1, wantBadSlice: `\u{D800}`},
		{name: "unicode_out_of_range", lit: `"\u{110000}"`, wantCount: 1, wantBadSlice: `\u{110000}`},
		{name: "multiple_invalid_escapes", lit: `"\q and \x1"`, wantCount: 2, wantBadSlice: `\q`},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { var s = " + testCase.lit + "; }\n"
			_, file, astFile, bag := lowerWithDiagnostics(t, testCase.name+".tmznr", src)

			gotCount := countDiagCode(bag, diagCodeInvalidEscape)
			if gotCount != testCase.wantCount {
				t.Fatalf("E0205 count = %d, want %d: %+v", gotCount, testCase.wantCount, bag.Diagnostics())
			}

			expr := extractSingleExpr(t, astFile)
			if _, isBad := expr.(*ast.BadExpr); !isBad {
				t.Fatalf("expected *ast.BadExpr for invalid string, got %T", expr)
			}

			span, hasSpan := bag.Diagnostics()[0].PrimarySpan()
			if !hasSpan {
				t.Fatalf("expected primary span on E0205 diagnostic")
			}

			slice, err := file.Slice(span)
			if err != nil {
				t.Fatalf("file.Slice error: %v", err)
			}

			if slice != testCase.wantBadSlice {
				t.Fatalf("E0205 primary span text = %q, want %q", slice, testCase.wantBadSlice)
			}
		})
	}
}

func TestLowerUnterminatedStringDoesNotDuplicateDiagnostic(t *testing.T) {
	t.Parallel()

	src := "function f() {\n    var s = \"unterminated\n}\n"
	_, _, astFile, bag := lowerWithDiagnostics(t, "unterminated.tmznr", src)

	if !hasDiagCode(bag, "E0002") {
		t.Fatalf("expected lexer E0002 diagnostic, got %+v", bag.Diagnostics())
	}

	if hasDiagCode(bag, diagCodeInvalidEscape) {
		t.Fatalf("unexpected duplicate E0205 diagnostic on unterminated string: %+v", bag.Diagnostics())
	}

	fnDecl := mustFunctionDecl(t, astFile.Decls[0], "f")
	varDecl, isVar := fnDecl.Body.Stmts[0].(*ast.VarDecl)

	if !isVar {
		t.Fatalf("expected recovered VarDecl, got %T", fnDecl.Body.Stmts[0])
	}

	if _, isBad := varDecl.Init.(*ast.BadExpr); !isBad {
		t.Fatalf("expected *ast.BadExpr for unterminated string, got %T", varDecl.Init)
	}
}

func TestLowerValidFloatLiterals(t *testing.T) {
	t.Parallel()

	validCases := []struct {
		name       string
		lit        string
		wantVal    float64
		wantSuffix ast.FloatSuffix
	}{
		{name: "exp_no_dot_f64", lit: "1e5f64", wantVal: 1e5, wantSuffix: ast.FloatSuffixF64},
		{name: "exp_neg_no_dot_f32", lit: "1E-3f32", wantVal: float64(float32(1e-3)), wantSuffix: ast.FloatSuffixF32},
		{name: "exp_plus_underscores", lit: "1_000.5_0e+1_0f64", wantVal: 1000.5e10, wantSuffix: ast.FloatSuffixF64},
		{name: "exp_no_dot_underscore", lit: "2_0e3f64", wantVal: 20e3, wantSuffix: ast.FloatSuffixF64},
	}

	for _, testCase := range validCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { var v = " + testCase.lit + "; }\n"
			_, astFile := lowerClean(t, testCase.name+".tmznr", src)
			expr := extractSingleExpr(t, astFile)

			floatLit, ok := expr.(*ast.FloatLit)
			if !ok {
				t.Fatalf("expected *ast.FloatLit, got %T", expr)
			}

			if floatLit.Suffix != testCase.wantSuffix || floatLit.Value != testCase.wantVal {
				t.Fatalf("got (val=%v, suffix=%v), want (val=%v, suffix=%v)",
					floatLit.Value, floatLit.Suffix, testCase.wantVal, testCase.wantSuffix)
			}
		})
	}
}

func TestLowerMalformedFloatLiterals(t *testing.T) {
	t.Parallel()

	invalidCases := []struct {
		name         string
		lit          string
		wantBadSlice string
	}{
		{name: "consecutive_underscores", lit: "1__2.3f64", wantBadSlice: "__"},
		{name: "underscore_before_dot", lit: "1_.2f64", wantBadSlice: "_"},
		{name: "underscore_after_dot", lit: "1._2f64", wantBadSlice: "_"},
		{name: "underscore_before_exp", lit: "1.2_e3f64", wantBadSlice: "_"},
		{name: "underscore_after_exp", lit: "1.2e_3f64", wantBadSlice: "_"},
		{name: "underscore_after_exp_plus", lit: "1.2e+_3f64", wantBadSlice: "_"},
		{name: "underscore_after_exp_minus", lit: "1.2e-_3f64", wantBadSlice: "_"},
		{name: "underscore_no_dot_before_exp", lit: "1_e5f64", wantBadSlice: "_"},
		{name: "underscore_no_dot_after_exp", lit: "1e_5f64", wantBadSlice: "_"},
		{name: "trailing_underscore_dot", lit: "1.2_f64", wantBadSlice: "_"},
		{name: "trailing_underscore_exp", lit: "1e5_f64", wantBadSlice: "_"},
		{name: "missing_suffix_exp_no_dot", lit: "2e10", wantBadSlice: "2e10"},
	}

	for _, testCase := range invalidCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { var v = " + testCase.lit + "; }\n"
			_, file, astFile, bag := lowerWithDiagnostics(t, testCase.name+".tmznr", src)

			if !hasDiagCode(bag, "E0210") {
				t.Fatalf("expected E0210 diagnostic for %q, got %+v", testCase.lit, bag.Diagnostics())
			}

			expr := extractSingleExpr(t, astFile)
			if _, isBad := expr.(*ast.BadExpr); !isBad {
				t.Fatalf("expected *ast.BadExpr for %q, got %T", testCase.lit, expr)
			}

			span, hasSpan := bag.Diagnostics()[0].PrimarySpan()
			if !hasSpan {
				t.Fatalf("expected primary span on E0210 diagnostic")
			}

			slice, err := file.Slice(span)
			if err != nil {
				t.Fatalf("file.Slice error: %v", err)
			}

			if slice != testCase.wantBadSlice {
				t.Fatalf("E0210 span text = %q, want %q", slice, testCase.wantBadSlice)
			}
		})
	}
}

func TestLowerMultilineStringEscapeDiagnosticSpans(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		lit          string
		wantBadSlice string
	}{
		{name: "no_leading_newline_unknown", lit: "\"\"\"abc\\qdef\"\"\"", wantBadSlice: `\q`},
		{name: "lf_leading_unknown", lit: "\"\"\"\nabc\\qdef\"\"\"", wantBadSlice: `\q`},
		{name: "crlf_leading_bad_hex", lit: "\"\"\"\r\nabc\\xZZdef\"\"\"", wantBadSlice: `\xZZ`},
		{name: "crlf_leading_bad_unicode", lit: "\"\"\"\r\nhello \\u{110000} world\"\"\"", wantBadSlice: `\u{110000}`},
		{name: "lf_leading_incomplete_hex", lit: "\"\"\"\n\\x1\"\"\"", wantBadSlice: `\x1`},
		{name: "no_leading_newline_unclosed_unicode", lit: "\"\"\"hi \\u{1234\"\"\"", wantBadSlice: `\u{1234`},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { var s = " + testCase.lit + "; }\n"
			_, file, astFile, bag := lowerWithDiagnostics(t, testCase.name+".tmznr", src)

			if countDiagCode(bag, diagCodeInvalidEscape) != 1 {
				t.Fatalf("expected 1 E0205 diagnostic, got %+v", bag.Diagnostics())
			}

			expr := extractSingleExpr(t, astFile)
			if _, isBad := expr.(*ast.BadExpr); !isBad {
				t.Fatalf("expected *ast.BadExpr, got %T", expr)
			}

			span, hasSpan := bag.Diagnostics()[0].PrimarySpan()
			if !hasSpan {
				t.Fatalf("expected primary span on E0205 diagnostic")
			}

			slice, err := file.Slice(span)
			if err != nil {
				t.Fatalf("file.Slice error: %v", err)
			}

			if slice != testCase.wantBadSlice {
				t.Fatalf("E0205 primary span text = %q, want %q", slice, testCase.wantBadSlice)
			}
		})
	}
}
