package cst_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

func buildLeftRecursiveChainTree(t *testing.T) (*source.File, *cst.Tree) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add("chain.tmznr", "io.stdout()")
	tokens := lexer.Tokenize(file, nil)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)

	exprCheckpoint := builder.Checkpoint()
	if !exprCheckpoint.IsValid() {
		t.Fatalf("expected valid checkpoint")
	}

	// Emit `io` as IdentExpr.
	builder.StartNode(cst.NodeIdentExpr)
	builder.Token(tokens[0]) // io
	builder.FinishNode()

	// Retroactively wrap `io` in SelectorExpr for `io.stdout`.
	builder.StartNodeAt(exprCheckpoint, cst.NodeSelectorExpr)
	builder.Token(tokens[1]) // .
	builder.Token(tokens[2]) // stdout
	builder.FinishNode()

	// Reuse the same checkpoint to wrap `io.stdout` in CallExpr for `io.stdout()`.
	builder.StartNodeAt(exprCheckpoint, cst.NodeCallExpr)
	builder.StartNode(cst.NodeArgList)
	builder.Token(tokens[3]) // (
	builder.Token(tokens[4]) // )
	builder.FinishNode()
	builder.FinishNode()

	builder.Token(tokens[5]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() unexpected error: %v", err)
	}

	return file, tree
}

func TestBuilderCheckpointLeftRecursiveChain(t *testing.T) {
	t.Parallel()

	file, tree := buildLeftRecursiveChainTree(t)

	gotText, err := tree.Text()
	if err != nil {
		t.Fatalf("Text() unexpected error: %v", err)
	}

	if gotText != file.Content() {
		t.Fatalf("Text() = %q, want %q", gotText, file.Content())
	}

	root := tree.Root()
	if root.Span() != file.FullSpan() {
		t.Fatalf("root.Span() = %+v, want %+v", root.Span(), file.FullSpan())
	}

	callNode := mustFirstChildNode(t, root, cst.NodeCallExpr)

	callExpr, isCall := cst.AsCallExpr(callNode)
	if !isCall {
		t.Fatalf("expected AsCallExpr to succeed")
	}

	calleeNode, hasCallee := callExpr.Callee()
	if !hasCallee || calleeNode.Kind() != cst.NodeSelectorExpr {
		t.Fatalf("expected callee NodeSelectorExpr, got %v (ok=%v)", calleeNode.Kind(), hasCallee)
	}

	if calleeNode.Parent() != callNode || calleeNode.Index() != 0 {
		t.Fatalf("unexpected callee parent/index: parent=%p index=%d", calleeNode.Parent(), calleeNode.Index())
	}
}

func TestBuilderEmptyNodeSpanHandling(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("empty_child.tmznr", "x")
	tokens := lexer.Tokenize(file, nil)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	builder.StartNode(cst.NodeError)
	builder.FinishNode()
	builder.Token(tokens[0]) // x
	builder.Token(tokens[1]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() unexpected error: %v", err)
	}

	errNode := mustFirstChildNode(t, tree.Root(), cst.NodeError)
	if errNode.Span().IsValid() {
		t.Fatalf("expected empty node span to be invalid, got %+v", errNode.Span())
	}

	if tree.Root().Span() != file.FullSpan() {
		t.Fatalf("root span = %+v, want %+v", tree.Root().Span(), file.FullSpan())
	}
}

func structuralErrorCases(sampleTok lexer.Token) []struct {
	name    string
	build   func(builder *cst.Builder)
	wantErr error
} {
	return []struct {
		name    string
		build   func(builder *cst.Builder)
		wantErr error
	}{
		{name: "empty tree", build: func(_ *cst.Builder) {}, wantErr: cst.ErrEmptyTree},
		{name: "token without open node", build: func(b *cst.Builder) { b.Token(sampleTok) }, wantErr: cst.ErrNoOpenNode},
		{
			name: "extra finish node",
			build: func(b *cst.Builder) {
				b.StartNode(cst.NodeSourceFile)
				b.FinishNode()
				b.FinishNode()
			},
			wantErr: cst.ErrNoOpenNode,
		},
		{
			name: "unclosed node",
			build: func(b *cst.Builder) {
				b.StartNode(cst.NodeSourceFile)
				b.StartNode(cst.NodeBlock)
				b.FinishNode()
			},
			wantErr: cst.ErrUnclosedNode,
		},
		{
			name: "multiple roots",
			build: func(b *cst.Builder) {
				b.StartNode(cst.NodeSourceFile)
				b.FinishNode()
				b.StartNode(cst.NodeSourceFile)
				b.FinishNode()
			},
			wantErr: cst.ErrMultipleRoots,
		},
	}
}

func TestBuilderStructuralErrors(t *testing.T) {
	t.Parallel()

	sampleTok := lexer.Token{
		Kind: lexer.TokenIdent,
		Span: source.Span{File: source.FileID(1), Start: 0, End: 1},
	}

	for _, testCase := range structuralErrorCases(sampleTok) {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			builder := cst.NewBuilder(nil)
			testCase.build(builder)

			_, err := builder.Build()
			if !errors.Is(err, testCase.wantErr) {
				t.Fatalf("Build() err = %v, want %v", err, testCase.wantErr)
			}
		})
	}
}

func TestBuilderAlreadyBuiltError(t *testing.T) {
	t.Parallel()

	builder := cst.NewBuilder(nil)
	builder.StartNode(cst.NodeSourceFile)
	builder.FinishNode()

	_, err := builder.Build()
	if err != nil {
		t.Fatalf("first Build() unexpected error: %v", err)
	}

	builder.StartNode(cst.NodeBlock)

	_, err = builder.Build()
	if !errors.Is(err, cst.ErrAlreadyBuilt) {
		t.Fatalf("second Build() err = %v, want %v", err, cst.ErrAlreadyBuilt)
	}
}

func TestBuilderCheckpointErrorsAndCrossFileError(t *testing.T) {
	t.Parallel()

	t.Run("zero checkpoint when no node open", func(t *testing.T) {
		t.Parallel()

		builder := cst.NewBuilder(nil)

		zeroCP := builder.Checkpoint()
		if zeroCP.IsValid() {
			t.Fatalf("expected invalid checkpoint with no open node")
		}

		builder.StartNode(cst.NodeSourceFile)
		builder.StartNodeAt(zeroCP, cst.NodeBlock)
		builder.FinishNode()

		_, err := builder.Build()
		if !errors.Is(err, cst.ErrInvalidCheckpoint) {
			t.Fatalf("Build() err = %v, want %v", err, cst.ErrInvalidCheckpoint)
		}
	})

	t.Run("expired checkpoint from outer frame", func(t *testing.T) {
		t.Parallel()

		builder := cst.NewBuilder(nil)
		builder.StartNode(cst.NodeSourceFile)
		outerCP := builder.Checkpoint()
		builder.StartNode(cst.NodeBlock)
		builder.StartNodeAt(outerCP, cst.NodeExprStmt)
		builder.FinishNode()
		builder.FinishNode()

		_, err := builder.Build()
		if !errors.Is(err, cst.ErrInvalidCheckpoint) {
			t.Fatalf("Build() err = %v, want %v", err, cst.ErrInvalidCheckpoint)
		}
	})

	t.Run("different file spans fail build", func(t *testing.T) {
		t.Parallel()

		builder := cst.NewBuilder(nil)
		builder.StartNode(cst.NodeSourceFile)
		builder.Token(lexer.Token{
			Kind: lexer.TokenIdent,
			Span: source.Span{File: source.FileID(1), Start: 0, End: 1},
		})
		builder.Token(lexer.Token{
			Kind: lexer.TokenIdent,
			Span: source.Span{File: source.FileID(2), Start: 1, End: 2},
		})
		builder.FinishNode()

		_, err := builder.Build()
		if !errors.Is(err, source.ErrDifferentFiles) {
			t.Fatalf("Build() err = %v, want %v", err, source.ErrDifferentFiles)
		}
	})
}

func TestBuilderArenaMultiSlabAndIsolation(t *testing.T) {
	t.Parallel()

	const stmtRepeats = 400

	src := strings.Repeat("a.b(x)+c;\n", stmtRepeats)
	fileSet := source.NewFileSet()
	file := fileSet.Add("arena.tmznr", src)
	tokens := lexer.Tokenize(file, nil)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)

	for _, tok := range tokens {
		if tok.Kind == lexer.TokenEOF {
			builder.Token(tok)

			continue
		}

		cp := builder.Checkpoint()
		builder.StartNode(cst.NodeIdentExpr)
		builder.Token(tok)
		builder.FinishNode()
		builder.StartNodeAt(cp, cst.NodeExprStmt)
		builder.FinishNode()
	}

	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() unexpected error: %v", err)
	}

	rebuilt, err := tree.Text()
	if err != nil {
		t.Fatalf("tree.Text() error: %v", err)
	}

	if rebuilt != src {
		t.Fatalf("lossless CST mismatch across multi-slab arena")
	}

	children := tree.Root().Children()
	if len(children) != len(tokens) {
		t.Fatalf("Root ChildCount = %d, want %d", len(children), len(tokens))
	}

	// Mutating the defensive Children() copy must not affect arena-owned children.
	children[0] = cst.Element{}

	firstChild, ok := tree.Root().Child(0)
	if !ok || !firstChild.IsNode() {
		t.Fatalf("expected arena-owned child 0 to remain intact")
	}
}
