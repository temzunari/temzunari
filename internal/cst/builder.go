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
	id         uint64
	kind       NodeKind
	childStart int
}

const (
	minArenaSlabSize    = 64
	maxArenaSlabSize    = 4096
	initialFrameCap     = 32
	initialChildBufCap  = 64
	finalizeStackBufLen = 32
	estBytesPerToken    = 2
	estBytesPerNode     = 6
	slabGrowthFactor    = 2
)

// Builder incrementally constructs an immutable lossless CST backed by contiguous
// token, node, and child-element arena slabs.
// Structural errors are recorded internally (sticky-error pattern) and reported
// by Build so parser code remains concise while preserving strict error checking.
type Builder struct {
	file        *source.File
	frames      []openFrame
	childBuf    []Element
	roots       []*Node
	tokSlab     []Token
	nodeSlab    []Node
	elemSlab    []Element
	tokSlabCap  int
	nodeSlabCap int
	elemSlabCap int
	nextFrameID uint64
	built       bool
	err         error
}

// NewBuilder creates a Builder optionally associated with file.
// A nil file is permitted when callers only inspect tree structure or supply files later.
func NewBuilder(file *source.File) *Builder {
	tokCap := minArenaSlabSize
	nodeCap := minArenaSlabSize
	elemCap := minArenaSlabSize

	if file != nil && file.Size() > 0 {
		size := file.Size()
		tokCap = clampSlabCap(size/estBytesPerToken + minArenaSlabSize)
		nodeCap = clampSlabCap(size/estBytesPerNode + minArenaSlabSize)
		elemCap = clampSlabCap(tokCap + nodeCap)
	}

	return &Builder{
		file:        file,
		frames:      make([]openFrame, 0, initialFrameCap),
		childBuf:    make([]Element, 0, initialChildBufCap),
		roots:       nil,
		tokSlab:     nil,
		nodeSlab:    nil,
		elemSlab:    nil,
		tokSlabCap:  tokCap,
		nodeSlabCap: nodeCap,
		elemSlabCap: elemCap,
		nextFrameID: 0,
		built:       false,
		err:         nil,
	}
}

func clampSlabCap(desired int) int {
	if desired < minArenaSlabSize {
		return minArenaSlabSize
	}

	if desired > maxArenaSlabSize {
		return maxArenaSlabSize
	}

	return desired
}

// StartNode opens a new CST node of the given kind as a child of the current open node.
func (builder *Builder) StartNode(kind NodeKind) {
	if builder.recordIfUnavailable() {
		return
	}

	builder.pushFrame(kind, len(builder.childBuf))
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
		childIndex: len(builder.childBuf) - topFrame.childStart,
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
	topChildCount := len(builder.childBuf) - topFrame.childStart

	if !checkpoint.IsValid() ||
		checkpoint.frameID != topFrame.id ||
		checkpoint.childIndex > topChildCount {
		builder.recordError(ErrInvalidCheckpoint)

		return
	}

	absStart := topFrame.childStart + checkpoint.childIndex
	builder.pushFrame(kind, absStart)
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

	leaf := builder.allocToken(raw)
	builder.childBuf = append(builder.childBuf, tokenElement(leaf))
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
	builder.frames[lastIndex] = openFrame{id: 0, kind: NodeInvalid, childStart: 0}
	builder.frames = builder.frames[:lastIndex]

	children := builder.allocChildren(builder.childBuf[finishedFrame.childStart:])
	clear(builder.childBuf[finishedFrame.childStart:])
	builder.childBuf = builder.childBuf[:finishedFrame.childStart]

	finishedNode := builder.allocNode(finishedFrame.kind, children)

	if len(builder.frames) == 0 {
		builder.roots = append(builder.roots, finishedNode)

		return
	}

	builder.childBuf = append(builder.childBuf, nodeElement(finishedNode))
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

func (builder *Builder) allocToken(raw lexer.Token) *Token {
	if len(builder.tokSlab) == 0 {
		builder.tokSlab = make([]Token, builder.tokSlabCap)
		builder.tokSlabCap = clampSlabCap(builder.tokSlabCap * slabGrowthFactor)
	}

	tok := &builder.tokSlab[0]
	builder.tokSlab = builder.tokSlab[1:]
	*tok = Token{
		raw:    raw,
		parent: nil,
		index:  rootChildIndex,
	}

	return tok
}

func (builder *Builder) allocNode(kind NodeKind, children []Element) *Node {
	if len(builder.nodeSlab) == 0 {
		builder.nodeSlab = make([]Node, builder.nodeSlabCap)
		builder.nodeSlabCap = clampSlabCap(builder.nodeSlabCap * slabGrowthFactor)
	}

	node := &builder.nodeSlab[0]
	builder.nodeSlab = builder.nodeSlab[1:]
	*node = Node{
		kind:        kind,
		span:        zeroSpan(),
		trimmedSpan: zeroSpan(),
		parent:      nil,
		index:       rootChildIndex,
		children:    children,
	}

	return node
}

func (builder *Builder) allocChildren(src []Element) []Element {
	count := len(src)
	if count == 0 {
		return nil
	}

	if count > len(builder.elemSlab) {
		if count > builder.elemSlabCap {
			dst := make([]Element, count)
			copy(dst, src)

			return dst
		}

		builder.elemSlab = make([]Element, builder.elemSlabCap)
		builder.elemSlabCap = clampSlabCap(builder.elemSlabCap * slabGrowthFactor)
	}

	dst := builder.elemSlab[:count:count]
	builder.elemSlab = builder.elemSlab[count:]

	copy(dst, src)

	return dst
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

func (builder *Builder) pushFrame(kind NodeKind, childStart int) {
	builder.nextFrameID++
	builder.frames = append(builder.frames, openFrame{
		id:         builder.nextFrameID,
		kind:       kind,
		childStart: childStart,
	})
}

type finalizeFrame struct {
	node       *Node
	parent     *Node
	index      int
	childIdx   int
	merged     source.Span
	hasValid   bool
	trimmed    source.Span
	hasTrimmed bool
}

func newFinalizeFrame(node, parent *Node, index int) finalizeFrame {
	return finalizeFrame{
		node:       node,
		parent:     parent,
		index:      index,
		childIdx:   0,
		merged:     zeroSpan(),
		hasValid:   false,
		trimmed:    zeroSpan(),
		hasTrimmed: false,
	}
}

func finalizeNode(root *Node, rootParent *Node, rootIndex int) error {
	var stackBuf [finalizeStackBufLen]finalizeFrame

	stack := append(stackBuf[:0], newFinalizeFrame(root, rootParent, rootIndex))

	for len(stack) > 0 {
		top := &stack[len(stack)-1]
		if top.childIdx == 0 {
			top.node.parent = top.parent
			top.node.index = top.index
		}

		if top.childIdx < len(top.node.children) {
			nextFrame, hasChildNode, err := stepFinalizeChild(top)
			if err != nil {
				return err
			}

			if hasChildNode {
				stack = append(stack, nextFrame)
			}

			continue
		}

		top.node.span = top.merged
		top.node.trimmedSpan = top.trimmed
		finishedSpan := top.merged
		finishedTrimmed := top.trimmed
		stack = stack[:len(stack)-1]

		if len(stack) > 0 {
			parentTop := &stack[len(stack)-1]

			err := mergeChildSpan(&parentTop.merged, &parentTop.hasValid, finishedSpan, parentTop.node.kind)
			if err != nil {
				return err
			}

			err = mergeChildSpan(&parentTop.trimmed, &parentTop.hasTrimmed, finishedTrimmed, parentTop.node.kind)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func stepFinalizeChild(top *finalizeFrame) (finalizeFrame, bool, error) {
	idx := top.childIdx
	child := top.node.children[idx]
	top.childIdx++

	if child.node != nil {
		return newFinalizeFrame(child.node, top.node, idx), true, nil
	}

	if child.token != nil {
		child.token.parent = top.node
		child.token.index = idx

		err := mergeChildSpan(&top.merged, &top.hasValid, child.token.raw.Span, top.node.kind)
		if err != nil {
			return finalizeFrame{}, false, err
		}

		if !child.token.IsTrivia() {
			err = mergeChildSpan(&top.trimmed, &top.hasTrimmed, child.token.raw.Span, top.node.kind)
			if err != nil {
				return finalizeFrame{}, false, err
			}
		}
	}

	return newFinalizeFrame(nil, nil, 0), false, nil
}

func mergeChildSpan(merged *source.Span, hasValid *bool, childSpan source.Span, kind NodeKind) error {
	if !childSpan.IsValid() {
		return nil
	}

	if !*hasValid {
		*merged = childSpan
		*hasValid = true

		return nil
	}

	nextSpan, err := merged.Merge(childSpan)
	if err != nil {
		return fmt.Errorf("merge child span in %s: %w", kind, err)
	}

	*merged = nextSpan

	return nil
}
