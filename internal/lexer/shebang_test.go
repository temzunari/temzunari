package lexer_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

func TestLexerShebangTriviaAndLosslessRoundTrip(t *testing.T) {
	t.Parallel()

	src := "#!/usr/bin/env temzunari run\nfunction main() {}\n"
	fileSet := source.NewFileSet()
	file := fileSet.Add("script.tmznr", src)
	bag := diag.NewBag()

	tokens := lexer.Tokenize(file, bag)

	if bag.HasErrors() {
		t.Fatalf("unexpected lexer diagnostics: %+v", bag.Diagnostics())
	}

	if len(tokens) == 0 || tokens[0].Kind != lexer.TokenShebang {
		t.Fatalf("first token = %+v, want TokenShebang", tokens)
	}

	if !tokens[0].IsTrivia() {
		t.Fatal("TokenShebang must be trivia")
	}

	var reconstructed strings.Builder

	for _, tok := range tokens {
		if tok.Kind == lexer.TokenEOF {
			continue
		}

		reconstructed.WriteString(src[tok.Span.Start:tok.Span.End])
	}

	if reconstructed.String() != src {
		t.Fatalf("lossless round-trip failed:\ngot:  %q\nwant: %q", reconstructed.String(), src)
	}
}
