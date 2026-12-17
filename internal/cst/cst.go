package cst

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	rootChildIndex = -1
	dumpIndentUnit = "  "
)

// Tree owns a finalized immutable CST and its optional associated source.File.
type Tree struct {
	file *source.File
	root *Node
}

// Root returns the root Node of tree, or nil if tree is nil.
func (tree *Tree) Root() *Node {
	if tree == nil {
		return nil
	}

	return tree.root
}

// File returns the optional source.File associated with tree.
func (tree *Tree) File() *source.File {
	if tree == nil {
		return nil
	}

	return tree.file
}

// SourceFile returns the root node wrapped as a typed SourceFile when its kind is NodeSourceFile.
func (tree *Tree) SourceFile() (SourceFile, bool) {
	if tree == nil {
		return SourceFile{syntax: nil}, false
	}

	return AsSourceFile(tree.root)
}

// Text reconstructs the full lossless source text covered by tree using its associated file.
func (tree *Tree) Text() (string, error) {
	if tree == nil || tree.file == nil {
		return "", ErrNoSourceFile
	}

	return tree.root.Text(tree.file)
}

// WriteText writes the lossless source text covered by tree to writer using its associated file.
func (tree *Tree) WriteText(writer io.Writer) error {
	if tree == nil || tree.file == nil {
		return ErrNoSourceFile
	}

	return tree.root.WriteText(writer, tree.file)
}

// Dump returns a human-readable indented representation of tree for testing and debugging.
func (tree *Tree) Dump() (string, error) {
	if tree == nil {
		return "", ErrEmptyTree
	}

	return tree.root.Dump(tree.file)
}

// WriteDump writes a human-readable indented representation of tree to writer.
func (tree *Tree) WriteDump(writer io.Writer) error {
	if tree == nil {
		return ErrEmptyTree
	}

	return tree.root.WriteDump(writer, tree.file)
}

// Node represents an immutable internal (non-terminal) CST node.
type Node struct {
	kind     NodeKind
	span     source.Span
	parent   *Node
	index    int
	children []Element
}

// Kind returns the syntactic NodeKind of node, or NodeInvalid if node is nil.
func (node *Node) Kind() NodeKind {
	if node == nil {
		return NodeInvalid
	}

	return node.kind
}

// Span returns the full source.Span of node (including any contained trivia).
func (node *Node) Span() source.Span {
	if node == nil {
		return zeroSpan()
	}

	return node.span
}

// TrimmedSpan returns the source.Span from the first non-trivia token to the last
// non-trivia token within node, or an invalid zero Span if node contains no non-trivia tokens.
func (node *Node) TrimmedSpan() source.Span {
	firstTok, hasFirst := node.FirstNonTriviaToken()
	if !hasFirst {
		return zeroSpan()
	}

	lastTok, hasLast := node.LastNonTriviaToken()
	if !hasLast {
		return zeroSpan()
	}

	merged, err := firstTok.Span().Merge(lastTok.Span())
	if err != nil {
		return zeroSpan()
	}

	return merged
}

// Parent returns the parent Node of node, or nil if node is nil or the root.
func (node *Node) Parent() *Node {
	if node == nil {
		return nil
	}

	return node.parent
}

// Index returns node's 0-based position in its parent's children, or -1 if node is nil or the root.
func (node *Node) Index() int {
	if node == nil {
		return rootChildIndex
	}

	return node.index
}

// ChildCount returns the number of direct children (both nodes and tokens, including trivia).
func (node *Node) ChildCount() int {
	if node == nil {
		return 0
	}

	return len(node.children)
}

// Child returns the direct child at idx, or (zero Element, false) if out of range.
func (node *Node) Child(idx int) (Element, bool) {
	if node == nil || idx < 0 || idx >= len(node.children) {
		return zeroElement(), false
	}

	return node.children[idx], true
}

// Children returns a defensive copy of node's direct child elements.
func (node *Node) Children() []Element {
	if node == nil || len(node.children) == 0 {
		return nil
	}

	return slices.Clone(node.children)
}

// ChildNodes returns all direct child nodes of node in source order.
func (node *Node) ChildNodes() []*Node {
	if node == nil || len(node.children) == 0 {
		return nil
	}

	var result []*Node

	for _, child := range node.children {
		if child.node != nil {
			result = append(result, child.node)
		}
	}

	return result
}

// ChildTokens returns all direct child tokens (including trivia) of node in source order.
func (node *Node) ChildTokens() []*Token {
	if node == nil || len(node.children) == 0 {
		return nil
	}

	var result []*Token

	for _, child := range node.children {
		if child.token != nil {
			result = append(result, child.token)
		}
	}

	return result
}

// NonTriviaChildren returns all direct children of node excluding trivia tokens.
func (node *Node) NonTriviaChildren() []Element {
	if node == nil || len(node.children) == 0 {
		return nil
	}

	result := make([]Element, 0, len(node.children))

	for _, child := range node.children {
		if !child.IsTrivia() {
			result = append(result, child)
		}
	}

	return result
}

// FirstChildNode returns the first direct child Node with the given kind.
func (node *Node) FirstChildNode(kind NodeKind) (*Node, bool) {
	if node == nil {
		return nil, false
	}

	for _, child := range node.children {
		if child.node != nil && child.node.kind == kind {
			return child.node, true
		}
	}

	return nil, false
}

// FirstToken returns the first direct child Token with the given TokenKind.
func (node *Node) FirstToken(kind lexer.TokenKind) (*Token, bool) {
	if node == nil {
		return nil, false
	}

	for _, child := range node.children {
		if child.token != nil && child.token.raw.Kind == kind {
			return child.token, true
		}
	}

	return nil, false
}

// NextSibling returns the immediately following sibling Element in node's parent.
func (node *Node) NextSibling() (Element, bool) {
	if node == nil {
		return zeroElement(), false
	}

	return siblingAt(node.parent, node.index+1)
}

// PrevSibling returns the immediately preceding sibling Element in node's parent.
func (node *Node) PrevSibling() (Element, bool) {
	if node == nil {
		return zeroElement(), false
	}

	return siblingAt(node.parent, node.index-1)
}

// NextNonTriviaSibling returns the next sibling Element after node that is not a trivia token.
func (node *Node) NextNonTriviaSibling() (Element, bool) {
	if node == nil {
		return zeroElement(), false
	}

	return nextNonTriviaSibling(node.parent, node.index)
}

// PrevNonTriviaSibling returns the previous sibling Element before node that is not a trivia token.
func (node *Node) PrevNonTriviaSibling() (Element, bool) {
	if node == nil {
		return zeroElement(), false
	}

	return prevNonTriviaSibling(node.parent, node.index)
}

// Ancestors returns all ancestor nodes from node's immediate parent up to the root.
func (node *Node) Ancestors() []*Node {
	if node == nil || node.parent == nil {
		return nil
	}

	var ancestors []*Node

	for current := node.parent; current != nil; current = current.parent {
		ancestors = append(ancestors, current)
	}

	return ancestors
}

// Walk performs a pre-order depth-first traversal starting at node.
// Returning false from visit skips descending into that node's children.
func (node *Node) Walk(visit func(Element) bool) {
	if node == nil || visit == nil {
		return
	}

	walkNode(node, visit)
}

func walkNode(node *Node, visit func(Element) bool) {
	if !visit(nodeElement(node)) {
		return
	}

	for _, child := range node.children {
		if child.node != nil {
			walkNode(child.node, visit)

			continue
		}

		if child.token != nil {
			visit(child)
		}
	}
}

// FirstNonTriviaToken returns the leftmost non-trivia leaf token within node's subtree.
func (node *Node) FirstNonTriviaToken() (*Token, bool) {
	if node == nil {
		return nil, false
	}

	for _, child := range node.children {
		if child.token != nil {
			if !child.token.IsTrivia() {
				return child.token, true
			}

			continue
		}

		if child.node != nil {
			found, ok := child.node.FirstNonTriviaToken()
			if ok {
				return found, true
			}
		}
	}

	return nil, false
}

// LastNonTriviaToken returns the rightmost non-trivia leaf token within node's subtree.
func (node *Node) LastNonTriviaToken() (*Token, bool) {
	if node == nil {
		return nil, false
	}

	for _, child := range slices.Backward(node.children) {
		if child.token != nil {
			if !child.token.IsTrivia() {
				return child.token, true
			}

			continue
		}

		if child.node != nil {
			found, ok := child.node.LastNonTriviaToken()
			if ok {
				return found, true
			}
		}
	}

	return nil, false
}

// TokenAtOffset finds the leaf Token covering byte offset within node's subtree.
// It matches half-open spans [Start, End), and also matches zero-length tokens (such as EOF)
// when offset equals Start == End.
func (node *Node) TokenAtOffset(offset int) (*Token, bool) {
	if node == nil || !nodeSpanMayContainOffset(node.span, offset) {
		return nil, false
	}

	for _, child := range node.children {
		if child.token != nil {
			if spanMatchesOffset(child.token.raw.Span, offset) {
				return child.token, true
			}

			continue
		}

		if child.node != nil && nodeSpanMayContainOffset(child.node.span, offset) {
			found, ok := child.node.TokenAtOffset(offset)
			if ok {
				return found, true
			}
		}
	}

	return nil, false
}

// Text reconstructs the lossless source text covered by node's leaf tokens.
func (node *Node) Text(file *source.File) (string, error) {
	if file == nil {
		return "", ErrNoSourceFile
	}

	var buf strings.Builder

	err := node.WriteText(&buf, file)
	if err != nil {
		return "", err
	}

	return buf.String(), nil
}

// WriteText writes the lossless source text of all leaf tokens under node to writer.
func (node *Node) WriteText(writer io.Writer, file *source.File) error {
	if file == nil {
		return ErrNoSourceFile
	}

	if node == nil {
		return nil
	}

	return writeNodeText(writer, file, node)
}

func writeNodeText(writer io.Writer, file *source.File, node *Node) error {
	for _, child := range node.children {
		if child.node != nil {
			err := writeNodeText(writer, file, child.node)
			if err != nil {
				return err
			}

			continue
		}

		if child.token == nil {
			continue
		}

		text, err := file.Slice(child.token.raw.Span)
		if err != nil {
			return fmt.Errorf("slice token %s: %w", child.token.raw.Kind, err)
		}

		_, err = io.WriteString(writer, text)
		if err != nil {
			return fmt.Errorf("write token text: %w", err)
		}
	}

	return nil
}

// Dump returns a human-readable indented tree representation of node.
// When file is non-nil, token slices are included alongside token kinds and byte ranges.
func (node *Node) Dump(file *source.File) (string, error) {
	var buf strings.Builder

	err := node.WriteDump(&buf, file)
	if err != nil {
		return "", err
	}

	return buf.String(), nil
}

// WriteDump writes a human-readable indented tree representation of node to writer.
func (node *Node) WriteDump(writer io.Writer, file *source.File) error {
	if node == nil {
		return nil
	}

	return writeNodeDump(writer, file, node, 0)
}

func writeNodeDump(writer io.Writer, file *source.File, node *Node, depth int) error {
	indent := strings.Repeat(dumpIndentUnit, depth)
	header := fmt.Sprintf("%s%s@%d..%d\n", indent, node.kind, node.span.Start, node.span.End)

	_, err := io.WriteString(writer, header)
	if err != nil {
		return fmt.Errorf("write node dump: %w", err)
	}

	for _, child := range node.children {
		if child.node != nil {
			err = writeNodeDump(writer, file, child.node, depth+1)
			if err != nil {
				return err
			}

			continue
		}

		if child.token != nil {
			err = writeTokenDump(writer, file, child.token, depth+1)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func writeTokenDump(writer io.Writer, file *source.File, tok *Token, depth int) error {
	indent := strings.Repeat(dumpIndentUnit, depth)
	span := tok.raw.Span

	var line string

	if file != nil && span.IsValid() {
		text, err := file.Slice(span)
		if err != nil {
			return fmt.Errorf("slice token %s: %w", tok.raw.Kind, err)
		}

		line = fmt.Sprintf("%s%s@%d..%d %q\n", indent, tok.raw.Kind, span.Start, span.End, text)
	} else {
		line = fmt.Sprintf("%s%s@%d..%d\n", indent, tok.raw.Kind, span.Start, span.End)
	}

	_, err := io.WriteString(writer, line)
	if err != nil {
		return fmt.Errorf("write token dump: %w", err)
	}

	return nil
}

// Token represents an immutable leaf token (including trivia) inside a CST.
type Token struct {
	raw    lexer.Token
	parent *Node
	index  int
}

// Raw returns the underlying lexer.Token.
func (token *Token) Raw() lexer.Token {
	if token == nil {
		return lexer.Token{Kind: lexer.TokenInvalid, Span: zeroSpan()}
	}

	return token.raw
}

// Kind returns the lexical TokenKind of token.
func (token *Token) Kind() lexer.TokenKind {
	if token == nil {
		return lexer.TokenInvalid
	}

	return token.raw.Kind
}

// Span returns the source.Span of token.
func (token *Token) Span() source.Span {
	if token == nil {
		return zeroSpan()
	}

	return token.raw.Span
}

// IsTrivia reports whether token is a whitespace, newline, or comment token.
func (token *Token) IsTrivia() bool {
	if token == nil {
		return false
	}

	return token.raw.IsTrivia()
}

// Parent returns the enclosing Node of token, or nil if token is nil or detached.
func (token *Token) Parent() *Node {
	if token == nil {
		return nil
	}

	return token.parent
}

// Index returns token's 0-based position in its parent's children, or -1 if detached.
func (token *Token) Index() int {
	if token == nil {
		return rootChildIndex
	}

	return token.index
}

// NextSibling returns the immediately following sibling Element in token's parent.
func (token *Token) NextSibling() (Element, bool) {
	if token == nil {
		return zeroElement(), false
	}

	return siblingAt(token.parent, token.index+1)
}

// PrevSibling returns the immediately preceding sibling Element in token's parent.
func (token *Token) PrevSibling() (Element, bool) {
	if token == nil {
		return zeroElement(), false
	}

	return siblingAt(token.parent, token.index-1)
}

// NextNonTriviaSibling returns the next sibling Element after token that is not a trivia token.
func (token *Token) NextNonTriviaSibling() (Element, bool) {
	if token == nil {
		return zeroElement(), false
	}

	return nextNonTriviaSibling(token.parent, token.index)
}

// PrevNonTriviaSibling returns the previous sibling Element before token that is not a trivia token.
func (token *Token) PrevNonTriviaSibling() (Element, bool) {
	if token == nil {
		return zeroElement(), false
	}

	return prevNonTriviaSibling(token.parent, token.index)
}

// Text extracts the exact source substring covered by token from file.
func (token *Token) Text(file *source.File) (string, error) {
	if file == nil {
		return "", ErrNoSourceFile
	}

	if token == nil {
		return "", fmt.Errorf("%w: nil token", source.ErrInvalidSpan)
	}

	text, err := file.Slice(token.raw.Span)
	if err != nil {
		return "", fmt.Errorf("slice token %s: %w", token.raw.Kind, err)
	}

	return text, nil
}

// Element represents a direct child of a CST Node: either a nested *Node or a leaf *Token.
// Exactly one of node or token is non-nil for a valid Element.
type Element struct {
	node  *Node
	token *Token
}

func nodeElement(node *Node) Element {
	return Element{node: node, token: nil}
}

func tokenElement(token *Token) Element {
	return Element{node: nil, token: token}
}

func zeroElement() Element {
	return Element{node: nil, token: nil}
}

// IsValid reports whether element holds a non-nil Node or Token.
func (element Element) IsValid() bool {
	return element.node != nil || element.token != nil
}

// IsNode reports whether element holds an internal *Node.
func (element Element) IsNode() bool {
	return element.node != nil
}

// IsToken reports whether element holds a leaf *Token.
func (element Element) IsToken() bool {
	return element.token != nil
}

// IsTrivia reports whether element is a trivia *Token.
func (element Element) IsTrivia() bool {
	return element.token != nil && element.token.IsTrivia()
}

// AsNode returns the underlying *Node and true if element is a node.
func (element Element) AsNode() (*Node, bool) {
	if element.node == nil {
		return nil, false
	}

	return element.node, true
}

// AsToken returns the underlying *Token and true if element is a token.
func (element Element) AsToken() (*Token, bool) {
	if element.token == nil {
		return nil, false
	}

	return element.token, true
}

// Span returns the source.Span of the contained node or token.
func (element Element) Span() source.Span {
	if element.node != nil {
		return element.node.span
	}

	if element.token != nil {
		return element.token.raw.Span
	}

	return zeroSpan()
}

// Parent returns the parent Node of the contained node or token.
func (element Element) Parent() *Node {
	if element.node != nil {
		return element.node.parent
	}

	if element.token != nil {
		return element.token.parent
	}

	return nil
}

// Index returns the 0-based index of element in its parent's children, or -1 if unavailable.
func (element Element) Index() int {
	if element.node != nil {
		return element.node.index
	}

	if element.token != nil {
		return element.token.index
	}

	return rootChildIndex
}

// NextSibling returns the immediately following sibling Element in element's parent.
func (element Element) NextSibling() (Element, bool) {
	if !element.IsValid() {
		return zeroElement(), false
	}

	return siblingAt(element.Parent(), element.Index()+1)
}

// PrevSibling returns the immediately preceding sibling Element in element's parent.
func (element Element) PrevSibling() (Element, bool) {
	if !element.IsValid() {
		return zeroElement(), false
	}

	return siblingAt(element.Parent(), element.Index()-1)
}

// NextNonTriviaSibling returns the next non-trivia sibling Element after element.
func (element Element) NextNonTriviaSibling() (Element, bool) {
	if !element.IsValid() {
		return zeroElement(), false
	}

	return nextNonTriviaSibling(element.Parent(), element.Index())
}

// PrevNonTriviaSibling returns the previous non-trivia sibling Element before element.
func (element Element) PrevNonTriviaSibling() (Element, bool) {
	if !element.IsValid() {
		return zeroElement(), false
	}

	return prevNonTriviaSibling(element.Parent(), element.Index())
}

func siblingAt(parent *Node, idx int) (Element, bool) {
	if parent == nil || idx < 0 || idx >= len(parent.children) {
		return zeroElement(), false
	}

	return parent.children[idx], true
}

func nextNonTriviaSibling(parent *Node, startIndex int) (Element, bool) {
	if parent == nil {
		return zeroElement(), false
	}

	for idx := startIndex + 1; idx < len(parent.children); idx++ {
		if !parent.children[idx].IsTrivia() {
			return parent.children[idx], true
		}
	}

	return zeroElement(), false
}

func prevNonTriviaSibling(parent *Node, startIndex int) (Element, bool) {
	if parent == nil {
		return zeroElement(), false
	}

	for idx := startIndex - 1; idx >= 0; idx-- {
		if !parent.children[idx].IsTrivia() {
			return parent.children[idx], true
		}
	}

	return zeroElement(), false
}

func nodeSpanMayContainOffset(span source.Span, offset int) bool {
	if !span.IsValid() {
		return false
	}

	return offset >= span.Start && offset <= span.End
}

func spanMatchesOffset(span source.Span, offset int) bool {
	if !span.IsValid() {
		return false
	}

	if span.IsEmpty() {
		return offset == span.Start
	}

	return span.Contains(offset)
}

func zeroSpan() source.Span {
	return source.Span{
		File:  source.NoFileID,
		Start: 0,
		End:   0,
	}
}
