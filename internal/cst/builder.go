package cst

import (
	"errors"
	"fmt"

	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

var (
	// ErrAlreadyBuilt indicates a Builder method was called after Build completed.
	ErrAlreadyBuilt = errors.New("cst builder already built")
	// ErrEmptyTree indicates Build was called before any root node was constructed.
	ErrEmptyTree = errors.New("cst builder has no root node")
	// ErrMultipleRoots indicates Build observed more than one top-level root node.
	ErrMultipleRoots = errors.New("cst builder produced multiple root nodes")
	// ErrNoOpenNode indicates Token or FinishNode was called without an open node.
	ErrNoOpenNode = errors.New("cst builder has no open node")
	// ErrUnclosedNode indicates Build was called while one or more nodes remained open.
	ErrUnclosedNode = errors.New("cst builder has unclosed nodes")
	// ErrInvalidCheckpoint indicates StartNodeAt received an expired or out-of-scope checkpoint.
	ErrInvalidCheckpoint = errors.New("cst builder received invalid checkpoint")
	// ErrNoSourceFile indicates a text extraction operation lacked an associated source.File.
	ErrNoSourceFile = errors.New("cst tree has no associated source file")
)

// Checkpoint marks a position inside the currently open Builder node so that
// StartNodeAt can retroactively wrap already-emitted children in a new parent node.
// This supports left-recursive and Pratt expression parsing without backtracking.
type Checkpoint struct {
	frameID    uint64
	childIndex int
}

// IsValid reports whether checkpoint refers to a live position recorded by a Builder.
func (checkpoint Checkpoint) IsValid() bool {
	return checkpoint.frameID > 0 && checkpoint.childIndex >= 0
}

type openFrame struct {
	id       uint64
	kind     NodeKind
	children []Element
}

// Builder incrementally constructs an immutable lossless CST.
// Structural errors are recorded internally (sticky-error pattern) and reported
// by Build so parser code remains concise while preserving strict error checking.
type Builder struct {
	file        *source.File
	frames      []openFrame
	roots       []*Node
	nextFrameID uint64
	built       bool
	err         error
}

// NewBuilder creates a Builder optionally associated with file.
// A nil file is permitted when callers only inspect tree structure or supply files later.
func NewBuilder(file *source.File) *Builder {
	return &Builder{
		file:        file,
		frames:      nil,
		roots:       nil,
		nextFrameID: 0,
		built:       false,
		err:         nil,
	}
}

// StartNode opens a new CST node of the given kind as a child of the current open node.
func (builder *Builder) StartNode(kind NodeKind) {
	if builder.recordIfUnavailable() {
		return
	}

	builder.pushFrame(kind, nil)
}

// Checkpoint records the current child insertion position in the innermost open node.
// Calling Checkpoint when no node is open returns an invalid zero Checkpoint.
func (builder *Builder) Checkpoint() Checkpoint {
	if builder.built || builder.err != nil || len(builder.frames) == 0 {
		return Checkpoint{frameID: 0, childIndex: 0}
	}

	topFrame := &builder.frames[len(builder.frames)-1]

	return Checkpoint{
		frameID:    topFrame.id,
		childIndex: len(topFrame.children),
	}
}

// StartNodeAt opens a new node of kind at checkpoint, moving all children emitted
// since checkpoint into the newly opened node. The same checkpoint may be reused
// after FinishNode to build left-recursive chains (e.g. `a.b(x: 1) + c`).
func (builder *Builder) StartNodeAt(checkpoint Checkpoint, kind NodeKind) {
	if builder.recordIfUnavailable() {
		return
	}

	if len(builder.frames) == 0 {
		builder.recordError(fmt.Errorf("%w: no open node", ErrInvalidCheckpoint))

		return
	}

	topFrame := &builder.frames[len(builder.frames)-1]
	if !checkpoint.IsValid() ||
		checkpoint.frameID != topFrame.id ||
		checkpoint.childIndex > len(topFrame.children) {
		builder.recordError(ErrInvalidCheckpoint)

		return
	}

	movedCount := len(topFrame.children) - checkpoint.childIndex
	moved := make([]Element, movedCount)
	copy(moved, topFrame.children[checkpoint.childIndex:])

	clear(topFrame.children[checkpoint.childIndex:])
	topFrame.children = topFrame.children[:checkpoint.childIndex]

	builder.pushFrame(kind, moved)
}

// Token appends a leaf lexical token (including trivia) to the innermost open node.
func (builder *Builder) Token(raw lexer.Token) {
	if builder.recordIfUnavailable() {
		return
	}

	if len(builder.frames) == 0 {
		builder.recordError(fmt.Errorf("%w: cannot emit token %s", ErrNoOpenNode, raw.Kind))

		return
	}

	leaf := &Token{
		raw:    raw,
		parent: nil,
		index:  rootChildIndex,
	}

	topFrame := &builder.frames[len(builder.frames)-1]
	topFrame.children = append(topFrame.children, tokenElement(leaf))
}

// FinishNode closes the innermost open node and attaches it to its enclosing node.
func (builder *Builder) FinishNode() {
	if builder.recordIfUnavailable() {
		return
	}

	if len(builder.frames) == 0 {
		builder.recordError(fmt.Errorf("%w: extra FinishNode", ErrNoOpenNode))

		return
	}

	lastIndex := len(builder.frames) - 1
	finishedFrame := builder.frames[lastIndex]
	builder.frames[lastIndex] = openFrame{id: 0, kind: NodeInvalid, children: nil}
	builder.frames = builder.frames[:lastIndex]

	finishedNode := &Node{
		kind:     finishedFrame.kind,
		span:     zeroSpan(),
		parent:   nil,
		index:    rootChildIndex,
		children: finishedFrame.children,
	}

	if len(builder.frames) == 0 {
		builder.roots = append(builder.roots, finishedNode)

		return
	}

	parentFrame := &builder.frames[len(builder.frames)-1]
	parentFrame.children = append(parentFrame.children, nodeElement(finishedNode))
}

// Build validates the builder state, wires parent pointers and spans in a single pass,
// and returns the finalized immutable Tree. Build may only be called once per Builder.
func (builder *Builder) Build() (*Tree, error) {
	if builder.built {
		return nil, ErrAlreadyBuilt
	}

	builder.built = true

	if builder.err != nil {
		return nil, builder.err
	}

	if len(builder.frames) > 0 {
		return nil, fmt.Errorf("%w: %d open node(s)", ErrUnclosedNode, len(builder.frames))
	}

	if len(builder.roots) == 0 {
		return nil, ErrEmptyTree
	}

	if len(builder.roots) > 1 {
		return nil, fmt.Errorf("%w: got %d", ErrMultipleRoots, len(builder.roots))
	}

	root := builder.roots[0]

	err := finalizeNode(root, nil, rootChildIndex)
	if err != nil {
		return nil, err
	}

	return &Tree{
		file: builder.file,
		root: root,
	}, nil
}

func (builder *Builder) recordIfUnavailable() bool {
	if builder.built {
		builder.recordError(ErrAlreadyBuilt)

		return true
	}

	return builder.err != nil
}

func (builder *Builder) recordError(err error) {
	if builder.err == nil {
		builder.err = err
	}
}

func (builder *Builder) pushFrame(kind NodeKind, children []Element) {
	builder.nextFrameID++
	builder.frames = append(builder.frames, openFrame{
		id:       builder.nextFrameID,
		kind:     kind,
		children: children,
	})
}

func finalizeNode(node *Node, parent *Node, index int) error {
	node.parent = parent
	node.index = index

	var (
		merged   = zeroSpan()
		hasValid = false
	)

	for childIdx, child := range node.children {
		var childSpan source.Span

		if child.node != nil {
			err := finalizeNode(child.node, node, childIdx)
			if err != nil {
				return err
			}

			childSpan = child.node.span
		} else if child.token != nil {
			child.token.parent = node
			child.token.index = childIdx
			childSpan = child.token.raw.Span
		}

		if !childSpan.IsValid() {
			continue
		}

		if !hasValid {
			merged = childSpan
			hasValid = true

			continue
		}

		nextSpan, err := merged.Merge(childSpan)
		if err != nil {
			return fmt.Errorf("merge child span in %s: %w", node.kind, err)
		}

		merged = nextSpan
	}

	node.span = merged

	return nil
}
