package formatter_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/formatter"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

func collectCommentsAndCodeTokens(t *testing.T, src string) ([]string, []string) {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("fuzz_fmt.tmznr", src)
	bag := diag.NewBag()

	tokens := lexer.Tokenize(srcFile, bag)

	var (
		comments []string
		codeToks []string
	)

	for _, tok := range tokens {
		kind := tok.Kind
		if kind == lexer.TokenEOF || kind == lexer.TokenWhitespace || kind == lexer.TokenNewline {
			continue
		}

		span := tok.Span
		text := src[span.Start:span.End]

		if kind == lexer.TokenLineComment || kind == lexer.TokenBlockComment || kind == lexer.TokenShebang {
			comments = append(comments, strings.TrimRight(text, " \t"))

			continue
		}

		codeToks = append(codeToks, text)
	}

	return comments, codeToks
}

func FuzzFormatPreserveAndIdempotent(f *testing.F) {
	f.Add(commentSyntaxSample)
	f.Add("function f(a: Int64, b: Int64): Bool {\n    // c1\n    return !(a < b) && (b > 0i64); // c2\n} // c3\n")
	f.Add("function empty() {} // trailing\n")
	f.Add("function g(x: Vec<Option<Int64>>) { foo( /* block */ a: 1i64 // line\n ); }\n")

	f.Fuzz(func(t *testing.T, src string) {
		first, err := formatter.Format("fuzz.tmznr", src)
		if err != nil {
			return
		}

		origComms, origCode := collectCommentsAndCodeTokens(t, src)
		fmtComms, fmtCode := collectCommentsAndCodeTokens(t, first)

		if !slices.Equal(origComms, fmtComms) {
			t.Fatalf("comments altered!\norig: %q\nfmt:  %q\noutput:\n%s", origComms, fmtComms, first)
		}

		if !slices.Equal(origCode, fmtCode) {
			t.Fatalf("code tokens altered!\norig: %q\nfmt:  %q\noutput:\n%s", origCode, fmtCode, first)
		}

		second, err2 := formatter.Format("fuzz.tmznr", first)
		if err2 != nil {
			t.Fatalf("formatted output failed to re-format: %v\noutput:\n%s", err2, first)
		}

		if first != second {
			t.Fatalf("Format not idempotent:\n%s", formatter.UnifiedDiff("fuzz.tmznr", first, second))
		}
	})
}
