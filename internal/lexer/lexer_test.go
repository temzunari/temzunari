package lexer_test

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	diagCodeInvalidChar        = "E0001"
	diagCodeUnterminatedString = "E0002"
)

type expectedToken struct {
	kind lexer.TokenKind
	text string
}

func tokenizeSource(
	t *testing.T,
	path string,
	content string,
) (*source.File, []lexer.Token, *diag.Bag) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add(path, content)
	bag := diag.NewBag()
	tokens := lexer.Tokenize(file, bag)

	assertLossless(t, file, tokens)

	return file, tokens, bag
}

func assertEOFTerminator(t *testing.T, file *source.File, tokens []lexer.Token) {
	t.Helper()

	if len(tokens) == 0 {
		t.Fatalf("%s: expected at least TokenEOF, got empty slice", file.Path())
	}

	last := tokens[len(tokens)-1]
	if last.Kind != lexer.TokenEOF {
		t.Fatalf("%s: last token kind = %s, want EOF", file.Path(), last.Kind)
	}

	wantEOFSpan := source.Span{File: file.ID(), Start: file.Size(), End: file.Size()}
	if last.Span != wantEOFSpan {
		t.Fatalf("%s: EOF span = %+v, want %+v", file.Path(), last.Span, wantEOFSpan)
	}
}

func assertLossless(t *testing.T, file *source.File, tokens []lexer.Token) {
	t.Helper()

	assertEOFTerminator(t, file, tokens)

	var rebuilt strings.Builder

	cursor := 0

	for idx, token := range tokens[:len(tokens)-1] {
		if token.Kind == lexer.TokenEOF {
			t.Fatalf("%s: unexpected EOF at index %d before end", file.Path(), idx)
		}

		if token.Span.File != file.ID() || token.Span.Start != cursor || token.Span.End <= token.Span.Start {
			t.Fatalf("%s: token[%d] (%s) invalid span %+v at cursor %d", file.Path(), idx, token.Kind, token.Span, cursor)
		}

		slice, err := file.Slice(token.Span)
		if err != nil {
			t.Fatalf("%s: token[%d] Slice(%+v) error: %v", file.Path(), idx, token.Span, err)
		}

		rebuilt.WriteString(slice)

		cursor = token.Span.End
	}

	if cursor != file.Size() {
		t.Fatalf("%s: tokens ended at %d, want file size %d", file.Path(), cursor, file.Size())
	}

	if rebuilt.String() != file.Content() {
		t.Fatalf("%s: lossless reconstruction mismatch", file.Path())
	}
}

func filterTokens(tokens []lexer.Token, includeTrivia bool) []lexer.Token {
	filtered := make([]lexer.Token, 0, len(tokens))

	for _, token := range tokens {
		if token.Kind == lexer.TokenEOF {
			break
		}

		if !includeTrivia && token.IsTrivia() {
			continue
		}

		filtered = append(filtered, token)
	}

	return filtered
}

func assertTokenList(
	t *testing.T,
	file *source.File,
	tokens []lexer.Token,
	want []expectedToken,
	includeTrivia bool,
) {
	t.Helper()

	filtered := filterTokens(tokens, includeTrivia)
	if len(filtered) != len(want) {
		t.Fatalf("%s: got %d tokens, want %d\ngot: %+v", file.Path(), len(filtered), len(want), filtered)
	}

	for idx, expected := range want {
		gotToken := filtered[idx]

		gotText, err := file.Slice(gotToken.Span)
		if err != nil {
			t.Fatalf("%s: token[%d] Slice error: %v", file.Path(), idx, err)
		}

		if gotToken.Kind != expected.kind || gotText != expected.text {
			t.Errorf(
				"%s: token[%d] = (%s, %q), want (%s, %q)",
				file.Path(),
				idx,
				gotToken.Kind,
				gotText,
				expected.kind,
				expected.text,
			)
		}
	}
}

func assertNonTriviaSequence(
	t *testing.T,
	file *source.File,
	tokens []lexer.Token,
	wantKinds []lexer.TokenKind,
	wantTexts []string,
) {
	t.Helper()

	if len(wantKinds) != len(wantTexts) {
		t.Fatalf("test setup error: wantKinds(%d) != wantTexts(%d)", len(wantKinds), len(wantTexts))
	}

	want := make([]expectedToken, len(wantKinds))
	for idx := range wantKinds {
		want[idx] = expectedToken{kind: wantKinds[idx], text: wantTexts[idx]}
	}

	assertTokenList(t, file, tokens, want, false)
}

func TestLexerEmptyAndEOFIdempotency(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("empty.tmznr", "")
	bag := diag.NewBag()

	scanner := lexer.New(file, bag)

	for range 3 {
		tok := scanner.Next()
		if tok.Kind != lexer.TokenEOF || tok.Span.Start != 0 || tok.Span.End != 0 || tok.Span.File != file.ID() {
			t.Fatalf("unexpected EOF token: %+v", tok)
		}
	}

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics for empty file: %+v", bag.Diagnostics())
	}

	nilScanner := lexer.New(nil, nil)

	nilEOF := nilScanner.Next()
	if nilEOF.Kind != lexer.TokenEOF || nilEOF.Span.File != source.NoFileID {
		t.Fatalf("unexpected EOF token for nil file: %+v", nilEOF)
	}
}

func TestLexerTriviaPreservation(t *testing.T) {
	t.Parallel()

	src := " \t// hello\n\r\n\r  x // tail"
	file, tokens, bag := tokenizeSource(t, "trivia.tmznr", src)

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", bag.Diagnostics())
	}

	want := []expectedToken{
		{kind: lexer.TokenWhitespace, text: " \t"},
		{kind: lexer.TokenLineComment, text: "// hello"},
		{kind: lexer.TokenNewline, text: "\n"},
		{kind: lexer.TokenNewline, text: "\r\n"},
		{kind: lexer.TokenNewline, text: "\r"},
		{kind: lexer.TokenWhitespace, text: "  "},
		{kind: lexer.TokenIdent, text: "x"},
		{kind: lexer.TokenWhitespace, text: " "},
		{kind: lexer.TokenLineComment, text: "// tail"},
	}

	assertTokenList(t, file, tokens, want, true)
}

func TestLexerOperatorsAndPunctuation(t *testing.T) {
	t.Parallel()

	src := "( ) { } [ ] , ; : . .. ..= ... ? @ $ + ++ += - -- -= * *= / /= % %= " +
		"= == ! != < <= << <<= > >= >> >>= & && &= | || |= ^ ^= ~"
	file, tokens, bag := tokenizeSource(t, "ops.tmznr", src)

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", bag.Diagnostics())
	}

	wantKinds := []lexer.TokenKind{
		lexer.TokenLParen, lexer.TokenRParen, lexer.TokenLBrace, lexer.TokenRBrace,
		lexer.TokenLBracket, lexer.TokenRBracket, lexer.TokenComma, lexer.TokenSemicolon,
		lexer.TokenColon, lexer.TokenDot, lexer.TokenDotDot, lexer.TokenDotDotEqual,
		lexer.TokenDotDotDot, lexer.TokenQuestion, lexer.TokenAt,
		lexer.TokenDollar, lexer.TokenPlus, lexer.TokenPlusPlus, lexer.TokenPlusEqual,
		lexer.TokenMinus, lexer.TokenMinusMinus, lexer.TokenMinusEqual, lexer.TokenStar,
		lexer.TokenStarEqual, lexer.TokenSlash, lexer.TokenSlashEqual, lexer.TokenPercent,
		lexer.TokenPercentEqual, lexer.TokenEqual, lexer.TokenEqualEqual, lexer.TokenBang,
		lexer.TokenBangEqual, lexer.TokenLess, lexer.TokenLessEqual, lexer.TokenLessLess,
		lexer.TokenLessLessEqual, lexer.TokenGreater, lexer.TokenGreaterEqual,
		lexer.TokenGreaterGreater, lexer.TokenGreaterGreaterEqual, lexer.TokenAmp,
		lexer.TokenAmpAmp, lexer.TokenAmpEqual, lexer.TokenPipe, lexer.TokenPipePipe,
		lexer.TokenPipeEqual, lexer.TokenCaret, lexer.TokenCaretEqual, lexer.TokenTilde,
	}

	assertNonTriviaSequence(t, file, tokens, wantKinds, strings.Fields(src))
}

func TestLexerIntegerLiterals(t *testing.T) {
	t.Parallel()

	src := "0i32 42u16 1_000_000i64 12isize 0usize 0x00u8 0xffu8 " +
		"0XDEAD_BEEFu32 0b1010_0101u8 0o755u16 443 123bad"
	file, tokens, bag := tokenizeSource(t, "ints.tmznr", src)

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", bag.Diagnostics())
	}

	fields := strings.Fields(src)
	wantKinds := make([]lexer.TokenKind, len(fields))

	for idx := range wantKinds {
		wantKinds[idx] = lexer.TokenInt
	}

	assertNonTriviaSequence(t, file, tokens, wantKinds, fields)
}

func TestLexerStringLiterals(t *testing.T) {
	t.Parallel()

	src := `"" "hello world" "{}\n" "a\"b\\c" "café Ω 🚀"`
	file, tokens, bag := tokenizeSource(t, "strings.tmznr", src)

	if bag.HasErrors() {
		t.Fatalf("unexpected diagnostics: %+v", bag.Diagnostics())
	}

	want := []expectedToken{
		{kind: lexer.TokenString, text: `""`},
		{kind: lexer.TokenString, text: `"hello world"`},
		{kind: lexer.TokenString, text: `"{}\n"`},
		{kind: lexer.TokenString, text: `"a\"b\\c"`},
		{kind: lexer.TokenString, text: `"café Ω 🚀"`},
	}

	assertTokenList(t, file, tokens, want, false)
}

type unterminatedStringCase struct {
	name         string
	src          string
	wantTokens   []expectedToken
	wantDiagCode string
}

func unterminatedStringCases() []unterminatedStringCase {
	return []unterminatedStringCase{
		{
			name: "newline terminates unterminated string and resumes next line",
			src:  "var a = \"hello\nvar b = 1i32;",
			wantTokens: []expectedToken{
				{kind: lexer.TokenKeywordVar, text: varKeywordText},
				{kind: lexer.TokenIdent, text: "a"},
				{kind: lexer.TokenEqual, text: "="},
				{kind: lexer.TokenString, text: `"hello`},
				{kind: lexer.TokenKeywordVar, text: varKeywordText},
				{kind: lexer.TokenIdent, text: "b"},
				{kind: lexer.TokenEqual, text: "="},
				{kind: lexer.TokenInt, text: "1i32"},
				{kind: lexer.TokenSemicolon, text: ";"},
			},
			wantDiagCode: diagCodeUnterminatedString,
		},
		{
			name: "trailing backslash before newline does not swallow newline",
			src:  "\"abc\\\nx",
			wantTokens: []expectedToken{
				{kind: lexer.TokenString, text: `"abc\`},
				{kind: lexer.TokenIdent, text: "x"},
			},
			wantDiagCode: diagCodeUnterminatedString,
		},
		{
			name: "unterminated string at EOF",
			src:  `var x = "unclosed`,
			wantTokens: []expectedToken{
				{kind: lexer.TokenKeywordVar, text: varKeywordText},
				{kind: lexer.TokenIdent, text: "x"},
				{kind: lexer.TokenEqual, text: "="},
				{kind: lexer.TokenString, text: `"unclosed`},
			},
			wantDiagCode: diagCodeUnterminatedString,
		},
	}
}

func TestLexerUnterminatedStringRecovery(t *testing.T) {
	t.Parallel()

	for _, testCase := range unterminatedStringCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			file, tokens, bag := tokenizeSource(t, "unterminated.tmznr", testCase.src)
			assertTokenList(t, file, tokens, testCase.wantTokens, false)

			diagnostics := bag.Diagnostics()
			if len(diagnostics) != 1 {
				t.Fatalf("got %d diagnostics, want 1: %+v", len(diagnostics), diagnostics)
			}

			if diagnostics[0].Code != testCase.wantDiagCode {
				t.Errorf("diagnostic code = %q, want %q", diagnostics[0].Code, testCase.wantDiagCode)
			}
		})
	}
}

func TestLexerInvalidCharactersAndUTF8Recovery(t *testing.T) {
	t.Parallel()

	// Contains ASCII invalid '#', multi-byte UTF-8 'Ω', and invalid UTF-8 byte 0xff.
	src := "a # Ω \xff b"
	file, tokens, bag := tokenizeSource(t, "invalid.tmznr", src)

	want := []expectedToken{
		{kind: lexer.TokenIdent, text: "a"},
		{kind: lexer.TokenInvalid, text: "#"},
		{kind: lexer.TokenInvalid, text: "Ω"},
		{kind: lexer.TokenInvalid, text: "\xff"},
		{kind: lexer.TokenIdent, text: "b"},
	}

	assertTokenList(t, file, tokens, want, false)

	diagnostics := bag.Diagnostics()

	const wantDiagCount = 3
	if len(diagnostics) != wantDiagCount {
		t.Fatalf("got %d diagnostics, want %d: %+v", len(diagnostics), wantDiagCount, diagnostics)
	}

	for idx, diagnostic := range diagnostics {
		if diagnostic.Code != diagCodeInvalidChar {
			t.Errorf("diagnostic[%d].Code = %q, want %q", idx, diagnostic.Code, diagCodeInvalidChar)
		}
	}

	// Ensure nil bag works safely even when errors occur.
	nilBagTokens := lexer.Tokenize(file, nil)
	assertLossless(t, file, nilBagTokens)
}

func TestLexerHelloExactTokens(t *testing.T) {
	t.Parallel()

	e2eFS := os.DirFS(filepath.Join("..", "..", "e2e"))

	helloBytes, err := fs.ReadFile(e2eFS, "hello/hello.tmznr")
	if err != nil {
		t.Fatalf("read hello.tmznr: %v", err)
	}

	file, tokens, bag := tokenizeSource(t, "e2e/hello/hello.tmznr", string(helloBytes))
	if bag.HasErrors() {
		t.Fatalf("hello.tmznr diagnostics: %+v", bag.Diagnostics())
	}

	wantKinds := []lexer.TokenKind{
		lexer.TokenKeywordImport, lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent, lexer.TokenSemicolon,
		lexer.TokenKeywordImport, lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent, lexer.TokenSemicolon,
		lexer.TokenKeywordFunction, lexer.TokenIdent, lexer.TokenLParen, lexer.TokenRParen, lexer.TokenLBrace,
		lexer.TokenKeywordConst, lexer.TokenIdent, lexer.TokenEqual, lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent,
		lexer.TokenLParen, lexer.TokenRParen, lexer.TokenSemicolon,
		lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent, lexer.TokenLParen,
		lexer.TokenIdent, lexer.TokenColon, lexer.TokenIdent, lexer.TokenComma,
		lexer.TokenIdent, lexer.TokenColon, lexer.TokenString, lexer.TokenComma,
		lexer.TokenIdent, lexer.TokenColon, lexer.TokenString, lexer.TokenRParen, lexer.TokenSemicolon,
		lexer.TokenRBrace,
	}

	wantTexts := strings.Split(
		`import|std|.|fmt|;|import|std|.|io|;|`+
			`function|main|(|)|{|`+
			`const|out|=|io|.|stdout|(|)|;|`+
			`fmt|.|write|(|to|:|out|,|format|:|"{}\n"|,|value|:|"hello world"|)|;|}`,
		"|",
	)

	assertNonTriviaSequence(t, file, tokens, wantKinds, wantTexts)
}

func TestLexerSumOddExactTokens(t *testing.T) {
	t.Parallel()

	e2eFS := os.DirFS(filepath.Join("..", "..", "e2e"))

	sumOddBytes, err := fs.ReadFile(e2eFS, "control_flow/sum_odd.tmznr")
	if err != nil {
		t.Fatalf("read sum_odd.tmznr: %v", err)
	}

	file, tokens, bag := tokenizeSource(t, "e2e/control_flow/sum_odd.tmznr", string(sumOddBytes))
	if bag.HasErrors() {
		t.Fatalf("sum_odd.tmznr diagnostics: %+v", bag.Diagnostics())
	}

	wantKinds := []lexer.TokenKind{
		lexer.TokenKeywordImport, lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent, lexer.TokenSemicolon,
		lexer.TokenKeywordImport, lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent, lexer.TokenSemicolon,
		lexer.TokenKeywordFunction, lexer.TokenIdent, lexer.TokenLParen, lexer.TokenIdent, lexer.TokenColon,
		lexer.TokenIdent, lexer.TokenRParen, lexer.TokenColon, lexer.TokenIdent, lexer.TokenLBrace,
		lexer.TokenKeywordVar, lexer.TokenIdent, lexer.TokenEqual, lexer.TokenInt, lexer.TokenSemicolon,
		lexer.TokenKeywordFor, lexer.TokenLParen, lexer.TokenKeywordVar, lexer.TokenIdent, lexer.TokenEqual, lexer.TokenInt,
		lexer.TokenSemicolon, lexer.TokenIdent, lexer.TokenLessEqual, lexer.TokenIdent, lexer.TokenSemicolon,
		lexer.TokenIdent, lexer.TokenPlusPlus, lexer.TokenRParen, lexer.TokenLBrace,
		lexer.TokenKeywordIf, lexer.TokenLParen, lexer.TokenIdent, lexer.TokenPercent, lexer.TokenInt,
		lexer.TokenEqualEqual, lexer.TokenInt, lexer.TokenRParen, lexer.TokenLBrace,
		lexer.TokenIdent, lexer.TokenPlusEqual, lexer.TokenIdent, lexer.TokenSemicolon,
		lexer.TokenRBrace, lexer.TokenRBrace,
		lexer.TokenKeywordReturn, lexer.TokenIdent, lexer.TokenSemicolon, lexer.TokenRBrace,
		lexer.TokenKeywordFunction, lexer.TokenIdent, lexer.TokenLParen, lexer.TokenRParen, lexer.TokenLBrace,
		lexer.TokenKeywordConst, lexer.TokenIdent, lexer.TokenEqual, lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent,
		lexer.TokenLParen, lexer.TokenRParen, lexer.TokenSemicolon,
		lexer.TokenIdent, lexer.TokenDot, lexer.TokenIdent, lexer.TokenLParen,
		lexer.TokenIdent, lexer.TokenColon, lexer.TokenIdent, lexer.TokenComma,
		lexer.TokenIdent, lexer.TokenColon, lexer.TokenString, lexer.TokenComma,
		lexer.TokenIdent, lexer.TokenColon, lexer.TokenIdent, lexer.TokenLParen,
		lexer.TokenIdent, lexer.TokenColon, lexer.TokenInt, lexer.TokenRParen,
		lexer.TokenRParen, lexer.TokenSemicolon, lexer.TokenRBrace,
	}

	wantTexts := strings.Fields(
		`import std . fmt ; import std . io ; ` +
			`function sum_odd ( limit : Int32 ) : Int32 { ` +
			`var sum = 0i32 ; ` +
			`for ( var n = 1i32 ; n <= limit ; n ++ ) { ` +
			`if ( n % 2i32 == 1i32 ) { sum += n ; } } ` +
			`return sum ; } ` +
			`function main ( ) { ` +
			`const out = io . stdout ( ) ; ` +
			`fmt . write ( to : out , format : "{}\n" , value : sum_odd ( limit : 6i32 ) ) ; }`,
	)

	assertNonTriviaSequence(t, file, tokens, wantKinds, wantTexts)
}

func TestLexerAllE2ECorpus(t *testing.T) {
	t.Parallel()

	e2eFS := os.DirFS(filepath.Join("..", "..", "e2e"))
	fileCount := 0

	walkErr := fs.WalkDir(e2eFS, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if entry.IsDir() || filepath.Ext(path) != ".tmznr" {
			return nil
		}

		fileCount++

		rawContent, readErr := fs.ReadFile(e2eFS, path)
		if readErr != nil {
			t.Errorf("read %s: %v", path, readErr)

			return nil
		}

		_, tokens, bag := tokenizeSource(t, path, string(rawContent))

		if bag.HasErrors() {
			t.Errorf("%s: unexpected diagnostics: %+v", path, bag.Diagnostics())
		}

		for idx, token := range tokens {
			if token.Kind == lexer.TokenInvalid {
				t.Errorf("%s: unexpected TokenInvalid at index %d (%+v)", path, idx, token.Span)
			}
		}

		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk e2e directory: %v", walkErr)
	}

	const minExpectedFiles = 19
	if fileCount < minExpectedFiles {
		t.Fatalf("tokenized %d .tmznr files, expected at least %d", fileCount, minExpectedFiles)
	}
}

func TestTokenizeExponentFloatsWithoutDecimalPoint(t *testing.T) {
	t.Parallel()

	src := "1e5f64 1E-3f32 2e10 0e0f64 1e+5f64 1_0e2_0f64 1e_5f64 1e-_3f64 1e 1e-x 0x1e5u32"
	file, tokens, bag := tokenizeSource(t, "exp_floats.tmznr", src)

	if bag.HasErrors() {
		t.Fatalf("unexpected lexer diagnostics: %+v", bag.Diagnostics())
	}

	wantKinds := []lexer.TokenKind{
		lexer.TokenFloat,
		lexer.TokenFloat,
		lexer.TokenFloat,
		lexer.TokenFloat,
		lexer.TokenFloat,
		lexer.TokenFloat,
		lexer.TokenFloat,
		lexer.TokenFloat,
		lexer.TokenInt,
		lexer.TokenInt,
		lexer.TokenMinus,
		lexer.TokenIdent,
		lexer.TokenInt,
	}
	wantTexts := []string{
		"1e5f64",
		"1E-3f32",
		"2e10",
		"0e0f64",
		"1e+5f64",
		"1_0e2_0f64",
		"1e_5f64",
		"1e-_3f64",
		"1e",
		"1e",
		"-",
		"x",
		"0x1e5u32",
	}

	assertNonTriviaSequence(t, file, tokens, wantKinds, wantTexts)
}
