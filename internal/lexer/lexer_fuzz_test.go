package lexer_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

func FuzzTokenize(f *testing.F) {
	seeds := []string{
		"",
		"function main() { return; }\n",
		"const x = 0xff_u64 + 3.14f64;\n",
		"// comment\n/* nested /* block */ comment */\n",
		`"escaped \"string\" \n\t\x41"`,
		"'a' '\\n' ''",
		"@when(os == \"linux\") static if (true) { x >> y; }\n",
		"###\x00\xff\xfe",
	}

	for _, seed := range seeds {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, input string) {
		fileSet := source.NewFileSet()
		file := fileSet.Add("fuzz.tmznr", input)
		bag := diag.NewBag()

		tokens := lexer.Tokenize(file, bag)
		if len(tokens) == 0 {
			t.Fatal("Tokenize returned empty slice")
		}

		last := tokens[len(tokens)-1]
		if last.Kind != lexer.TokenEOF {
			t.Fatalf("last token kind = %s, want EOF", last.Kind)
		}

		var rebuilt strings.Builder

		rebuilt.Grow(len(input))

		cursor := 0

		for idx, tok := range tokens[:len(tokens)-1] {
			if tok.Span.Start != cursor || tok.Span.End <= tok.Span.Start {
				t.Fatalf("token[%d] invalid span %+v at cursor %d", idx, tok.Span, cursor)
			}

			slice, err := file.Slice(tok.Span)
			if err != nil {
				t.Fatalf("token[%d] Slice error: %v", idx, err)
			}

			rebuilt.WriteString(slice)

			cursor = tok.Span.End
		}

		if cursor != len(input) || rebuilt.String() != input {
			t.Fatalf("lossless invariant violated: len(input)=%d cursor=%d", len(input), cursor)
		}
	})
}
