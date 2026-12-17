package cst_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

func mustFirstChildNode(t *testing.T, parent *cst.Node, kind cst.NodeKind) *cst.Node {
	t.Helper()

	child, found := parent.FirstChildNode(kind)
	if !found {
		t.Fatalf("expected child node %s in %s", kind, parent.Kind())
	}

	return child
}

func mustFirstToken(t *testing.T, parent *cst.Node, kind lexer.TokenKind) *cst.Token {
	t.Helper()

	tok, found := parent.FirstToken(kind)
	if !found {
		t.Fatalf("expected token %s in %s", kind, parent.Kind())
	}

	return tok
}

func TestLosslessRoundTripE2ESamples(t *testing.T) {
	t.Parallel()

	e2eRoot, err := os.OpenRoot(filepath.Join("..", "..", "e2e"))
	if err != nil {
		t.Fatalf("OpenRoot(e2e) failed: %v", err)
	}

	t.Cleanup(func() {
		closeErr := e2eRoot.Close()
		if closeErr != nil {
			t.Errorf("close e2e root: %v", closeErr)
		}
	})

	samplePaths := []string{
		filepath.Join("hello", "hello.tmznr"),
		filepath.Join("control_flow", "sum_odd.tmznr"),
	}

	for _, samplePath := range samplePaths {
		t.Run(filepath.Base(samplePath), func(t *testing.T) {
			t.Parallel()

			rawBytes, readErr := e2eRoot.ReadFile(samplePath)
			if readErr != nil {
				t.Fatalf("ReadFile(%q) failed: %v", samplePath, readErr)
			}

			fileSet := source.NewFileSet()
			file := fileSet.Add(samplePath, string(rawBytes))
			tokens := lexer.Tokenize(file, nil)

			builder := cst.NewBuilder(file)
			builder.StartNode(cst.NodeSourceFile)

			for _, tok := range tokens {
				builder.Token(tok)
			}

			builder.FinishNode()

			tree, buildErr := builder.Build()
			if buildErr != nil {
				t.Fatalf("Build() failed: %v", buildErr)
			}

			got, textErr := tree.Text()
			if textErr != nil {
				t.Fatalf("Text() failed: %v", textErr)
			}

			if got != file.Content() {
				t.Fatalf("lossless round-trip mismatch:\ngot:\n%s\nwant:\n%s", got, file.Content())
			}

			if tree.Root().Span() != file.FullSpan() {
				t.Fatalf("root span = %+v, want %+v", tree.Root().Span(), file.FullSpan())
			}
		})
	}
}

func buildTriviaVarTree(t *testing.T) (*source.File, *cst.Tree) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add("trivia.tmznr", "  // comment\n  var out = 1i32;  ")
	tokens := lexer.Tokenize(file, nil)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	builder.StartNode(cst.NodeVarDecl)

	for _, tok := range tokens {
		if tok.Kind == lexer.TokenEOF {
			break
		}

		if tok.Kind == lexer.TokenInt {
			builder.StartNode(cst.NodeLiteralExpr)
			builder.Token(tok)
			builder.FinishNode()

			continue
		}

		builder.Token(tok)
	}

	builder.FinishNode()
	builder.Token(tokens[len(tokens)-1]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	return file, tree
}

func TestTrimmedSpanAndDefensiveCopy(t *testing.T) {
	t.Parallel()

	file, tree := buildTriviaVarTree(t)
	declNode := mustFirstChildNode(t, tree.Root(), cst.NodeVarDecl)

	trimmedText, err := file.Slice(declNode.TrimmedSpan())
	if err != nil {
		t.Fatalf("Slice(TrimmedSpan) failed: %v", err)
	}

	if trimmedText != "var out = 1i32;" {
		t.Fatalf("TrimmedSpan text = %q, want %q", trimmedText, "var out = 1i32;")
	}

	litNode := mustFirstChildNode(t, declNode, cst.NodeLiteralExpr)

	ancestors := litNode.Ancestors()
	if len(ancestors) != 2 || ancestors[0] != declNode || ancestors[1] != tree.Root() {
		t.Fatalf("unexpected ancestors: %v", ancestors)
	}

	copied := declNode.Children()
	copied[0] = cst.Element{}

	firstChild, hasFirst := declNode.Child(0)
	if !hasFirst || !firstChild.IsValid() {
		t.Fatalf("mutating Children() copy corrupted internal node children")
	}
}

func TestSiblingNavigation(t *testing.T) {
	t.Parallel()

	_, tree := buildTriviaVarTree(t)
	declNode := mustFirstChildNode(t, tree.Root(), cst.NodeVarDecl)
	identTok := mustFirstToken(t, declNode, lexer.TokenIdent)

	nextRaw, hasNextRaw := identTok.NextSibling()
	if !hasNextRaw || !nextRaw.IsTrivia() {
		t.Fatalf("expected whitespace sibling after ident")
	}

	nextNonTrivia, hasNextNonTrivia := identTok.NextNonTriviaSibling()
	if !hasNextNonTrivia {
		t.Fatalf("expected non-trivia sibling after ident")
	}

	opTok, isOpTok := nextNonTrivia.AsToken()
	if !isOpTok || opTok.Kind() != lexer.TokenEqual {
		t.Fatalf("expected = token, got %v (ok=%v)", opTok.Kind(), isOpTok)
	}

	prevNonTrivia, hasPrev := opTok.PrevNonTriviaSibling()
	if !hasPrev {
		t.Fatalf("expected previous non-trivia sibling before =")
	}

	prevTok, isPrevTok := prevNonTrivia.AsToken()
	if !isPrevTok || prevTok != identTok {
		t.Fatalf("expected prev non-trivia sibling to be ident token")
	}
}

func buildReturnTree(t *testing.T) (*source.File, *cst.Tree) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add("walk.tmznr", "return 42i32;")
	tokens := lexer.Tokenize(file, nil)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	builder.StartNode(cst.NodeReturnStmt)
	builder.Token(tokens[0]) // return
	builder.Token(tokens[1]) // " "
	builder.StartNode(cst.NodeLiteralExpr)
	builder.Token(tokens[2]) // 42i32
	builder.FinishNode()
	builder.Token(tokens[3]) // ;
	builder.FinishNode()
	builder.Token(tokens[4]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	return file, tree
}

func TestWalkAndDump(t *testing.T) {
	t.Parallel()

	_, tree := buildReturnTree(t)

	var visitedLiterals int

	tree.Root().Walk(func(elem cst.Element) bool {
		if node, isNode := elem.AsNode(); isNode && node.Kind() == cst.NodeLiteralExpr {
			return false
		}

		if tok, isTok := elem.AsToken(); isTok && tok.Kind() == lexer.TokenInt {
			visitedLiterals++
		}

		return true
	})

	if visitedLiterals != 0 {
		t.Fatalf("expected NodeLiteralExpr subtree to be skipped, saw %d int tokens", visitedLiterals)
	}

	dump, err := tree.Dump()
	if err != nil {
		t.Fatalf("Dump() failed: %v", err)
	}

	expectedSubstrings := []string{
		"SOURCE_FILE@0..13",
		"  RETURN_STMT@0..13",
		`    return@0..6 "return"`,
		"    LITERAL_EXPR@7..12",
		`      INT@7..12 "42i32"`,
	}

	for _, substr := range expectedSubstrings {
		if !strings.Contains(dump, substr) {
			t.Errorf("Dump() missing %q:\n%s", substr, dump)
		}
	}
}

func TestTokenAtOffset(t *testing.T) {
	t.Parallel()

	file, tree := buildReturnTree(t)

	offsetCases := []struct {
		offset int
		want   lexer.TokenKind
		found  bool
	}{
		{offset: 0, want: lexer.TokenKeywordReturn, found: true},
		{offset: 6, want: lexer.TokenWhitespace, found: true},
		{offset: 8, want: lexer.TokenInt, found: true},
		{offset: 12, want: lexer.TokenSemicolon, found: true},
		{offset: len(file.Content()), want: lexer.TokenEOF, found: true},
		{offset: len(file.Content()) + 1, want: lexer.TokenInvalid, found: false},
	}

	for _, testCase := range offsetCases {
		tok, found := tree.Root().TokenAtOffset(testCase.offset)
		if found != testCase.found {
			t.Errorf("TokenAtOffset(%d) found = %v, want %v", testCase.offset, found, testCase.found)

			continue
		}

		if found && tok.Kind() != testCase.want {
			t.Errorf("TokenAtOffset(%d) kind = %s, want %s", testCase.offset, tok.Kind(), testCase.want)
		}
	}
}

func TestNilTreeAndNodeSafety(t *testing.T) {
	t.Parallel()

	var (
		nilTree *cst.Tree
		nilNode *cst.Node
	)

	if nilTree.Root() != nil || nilTree.File() != nil {
		t.Fatalf("expected nil tree accessors to return nil")
	}

	if nilNode.Kind() != cst.NodeInvalid || nilNode.ChildCount() != 0 || nilNode.Index() != -1 {
		t.Fatalf("unexpected nilNode defaults")
	}
}

func TestNilTokenAndElementSafety(t *testing.T) {
	t.Parallel()

	var (
		nilToken *cst.Token
		zeroElem cst.Element
	)

	if nilToken.Kind() != lexer.TokenInvalid || nilToken.IsTrivia() || nilToken.Index() != -1 {
		t.Fatalf("unexpected nilToken defaults")
	}

	if zeroElem.IsValid() || zeroElem.IsNode() || zeroElem.IsToken() || zeroElem.Index() != -1 {
		t.Fatalf("unexpected zeroElem defaults")
	}
}

func TestNoSourceFileAndNilTreeErrors(t *testing.T) {
	t.Parallel()

	var nilTree *cst.Tree

	_, textErr := nilTree.Text()
	if !errors.Is(textErr, cst.ErrNoSourceFile) {
		t.Fatalf("nilTree.Text() err = %v, want %v", textErr, cst.ErrNoSourceFile)
	}

	_, dumpErr := nilTree.Dump()
	if !errors.Is(dumpErr, cst.ErrEmptyTree) {
		t.Fatalf("nilTree.Dump() err = %v, want %v", dumpErr, cst.ErrEmptyTree)
	}

	builder := cst.NewBuilder(nil)
	builder.StartNode(cst.NodeSourceFile)
	builder.FinishNode()

	filelessTree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	_, filelessTextErr := filelessTree.Text()
	if !errors.Is(filelessTextErr, cst.ErrNoSourceFile) {
		t.Fatalf("filelessTree.Text() err = %v, want %v", filelessTextErr, cst.ErrNoSourceFile)
	}

	dump, err := filelessTree.Dump()
	if err != nil || !strings.Contains(dump, "SOURCE_FILE@0..0") {
		t.Fatalf("filelessTree.Dump() = (%q, %v), want SOURCE_FILE@0..0", dump, err)
	}
}
