package formatter

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

// ErrSyntaxErrors indicates the source file contains syntax errors and cannot be safely formatted.
var ErrSyntaxErrors = errors.New("cannot format source file with syntax errors")

type fmtToken struct {
	kind lexer.TokenKind
	text string
	span source.Span
}

// Format formats a Temzunari source string using the opinionated zero-config Wadler–Lindig
// style. Refuses to format and returns ErrSyntaxErrors if parsing produces any syntax errors.
func Format(filename, content string) (string, error) {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(filename, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		return "", fmt.Errorf("parse %q for formatting: %w", filename, err)
	}

	if bag.HasErrors() || treeHasErrorNodes(tree.Root()) {
		return "", ErrSyntaxErrors
	}

	tokens := collectCSLeaves(tree.Root(), content)
	if len(tokens) == 0 {
		return "", nil
	}

	doc := buildTokenStreamDoc(tokens)

	return Render(doc, DefaultLineWidth), nil
}

func treeHasErrorNodes(node *cst.Node) bool {
	if node == nil {
		return false
	}

	if node.Kind() == cst.NodeError {
		return true
	}

	for _, child := range node.Children() {
		if childNode, ok := child.AsNode(); ok {
			if treeHasErrorNodes(childNode) {
				return true
			}
		}
	}

	return false
}

func collectCSLeaves(node *cst.Node, src string) []fmtToken {
	if node == nil {
		return nil
	}

	var out []fmtToken

	var walk func(cur *cst.Node)

	walk = func(cur *cst.Node) {
		for _, child := range cur.Children() {
			if tok, ok := child.AsToken(); ok {
				if tok.Kind() == lexer.TokenEOF {
					continue
				}

				span := tok.Span()
				text := ""

				if span.Start >= 0 && span.End >= span.Start && span.End <= len(src) {
					text = src[span.Start:span.End]
				}

				out = append(out, fmtToken{kind: tok.Kind(), text: text, span: span})

				continue
			}

			if childNode, ok := child.AsNode(); ok {
				walk(childNode)
			}
		}
	}

	walk(node)

	return out
}

type streamItem struct {
	tok                 fmtToken
	leadingBlank        bool
	leadingComms        []fmtToken
	leadingBlankBeforeC bool
	trailingComm        *fmtToken
	precedingLines      int
	isGenericAngle      bool
}

const blankLineThreshold = 2

func isCommentToken(kind lexer.TokenKind) bool {
	return kind == lexer.TokenShebang || kind == lexer.TokenLineComment || kind == lexer.TokenBlockComment
}

func canAttachTrailingComment(items []streamItem, tok fmtToken, newlines int) bool {
	return newlines == 0 && len(items) > 0 &&
		items[len(items)-1].trailingComm == nil && tok.kind != lexer.TokenShebang
}

func groupTokensWithTrivia(raw []fmtToken) ([]streamItem, []fmtToken) {
	var (
		items        []streamItem
		pendingComms []fmtToken
		blankBeforeC = false
		newlines     = 0
	)

	for _, tok := range raw {
		if tok.kind == lexer.TokenWhitespace {
			continue
		}

		if tok.kind == lexer.TokenNewline {
			newlines++

			continue
		}

		if isCommentToken(tok.kind) {
			if canAttachTrailingComment(items, tok, newlines) {
				copied := tok
				items[len(items)-1].trailingComm = &copied

				continue
			}

			pendingComms, blankBeforeC = appendPendingComment(pendingComms, tok, newlines, len(items), blankBeforeC)
			newlines = 0

			continue
		}

		items = append(items, streamItem{
			tok:                 tok,
			leadingBlank:        newlines >= blankLineThreshold,
			leadingComms:        pendingComms,
			leadingBlankBeforeC: blankBeforeC,
			trailingComm:        nil,
			precedingLines:      newlines,
			isGenericAngle:      false,
		})
		pendingComms = nil
		blankBeforeC = false
		newlines = 0
	}

	return items, pendingComms
}

func appendPendingComment(
	pending []fmtToken,
	tok fmtToken,
	newlines int,
	itemCount int,
	blankBeforeC bool,
) ([]fmtToken, bool) {
	if len(pending) == 0 && newlines >= blankLineThreshold && itemCount > 0 {
		blankBeforeC = true
	} else if newlines >= blankLineThreshold && len(pending) > 0 {
		pending = append(pending, fmtToken{kind: lexer.TokenNewline, text: "\n", span: tok.span})
	}

	return append(pending, tok), blankBeforeC
}

type docStreamBuilder struct {
	items []streamItem
	pos   int
}

func buildTokenStreamDoc(raw []fmtToken) Doc {
	items, trailingComms := groupTokensWithTrivia(raw)
	markGenericAngles(items)

	builder := docStreamBuilder{items: items, pos: 0}
	parts := builder.buildSequence(lexer.TokenEOF, false)

	if len(trailingComms) > 0 {
		if len(parts) > 0 {
			parts = append(parts, HardLine())
		}

		parts = append(parts, renderCommentList(trailingComms)...)
	}

	return Concat(parts...)
}

func (builder *docStreamBuilder) buildSequence(stopKind lexer.TokenKind, inSwitch bool) []Doc {
	var (
		parts       []Doc
		prevKind    = lexer.TokenInvalid
		prevGeneric = false
		atStart     = true
	)

	for builder.pos < len(builder.items) {
		item := builder.items[builder.pos]
		if stopKind != lexer.TokenEOF && item.tok.kind == stopKind {
			return parts
		}

		parts, atStart = builder.emitLeadingTrivia(parts, item, atStart, prevKind)
		builder.pos++

		var trailingComm *fmtToken

		parts, prevKind, prevGeneric, trailingComm = builder.emitSequenceItem(
			parts, item, prevKind, prevGeneric, atStart, inSwitch,
		)
		atStart = false

		if trailingComm != nil {
			parts = append(parts, Text(" "+trailingComm.text), HardLine())
			atStart = true
		} else if shouldBreakAfterToken(prevKind, item.tok.kind, builder.peekKind(), inSwitch) {
			parts = append(parts, HardLine())
			atStart = true
		}
	}

	return parts
}

func (builder *docStreamBuilder) emitSequenceItem(
	parts []Doc,
	item streamItem,
	prevKind lexer.TokenKind,
	prevGeneric bool,
	atStart bool,
	inSwitch bool,
) ([]Doc, lexer.TokenKind, bool, *fmtToken) {
	if item.tok.kind == lexer.TokenLBrace {
		out, trailing := builder.emitBraceBlock(parts, item, prevKind)

		return out, lexer.TokenRBrace, false, trailing
	}

	if item.tok.kind == lexer.TokenLParen {
		out, trailing := builder.emitParenGroup(parts, item, prevKind, prevGeneric)

		return out, lexer.TokenRParen, false, trailing
	}

	out := appendTokenWithSpacing(parts, item, prevKind, prevGeneric, atStart, inSwitch)

	return out, item.tok.kind, item.isGenericAngle, item.trailingComm
}

func (builder *docStreamBuilder) peekKind() lexer.TokenKind {
	if builder.pos >= len(builder.items) {
		return lexer.TokenEOF
	}

	return builder.items[builder.pos].tok.kind
}

func (builder *docStreamBuilder) emitLeadingTrivia(
	parts []Doc,
	item streamItem,
	atStart bool,
	prevKind lexer.TokenKind,
) ([]Doc, bool) {
	if len(item.leadingComms) > 0 {
		return emitLeadingComments(parts, item, atStart, prevKind), true
	}

	if !item.leadingBlank || len(parts) == 0 {
		return parts, atStart
	}

	if !atStart {
		return append(parts, HardLine(), HardLine()), true
	}

	if prevKind != lexer.TokenInvalid {
		parts = append(parts, HardLine())
	}

	return parts, atStart
}

func emitLeadingComments(parts []Doc, item streamItem, atStart bool, prevKind lexer.TokenKind) []Doc {
	if !atStart && len(parts) > 0 {
		parts = append(parts, HardLine())
	}

	if item.leadingBlankBeforeC && len(parts) > 0 && prevKind != lexer.TokenLBrace {
		parts = append(parts, HardLine())
	}

	parts = append(parts, renderCommentList(item.leadingComms)...)
	parts = append(parts, HardLine())

	if item.leadingBlank {
		parts = append(parts, HardLine())
	}

	return parts
}

func renderCommentList(comms []fmtToken) []Doc {
	var parts []Doc

	for idx, comm := range comms {
		if comm.kind == lexer.TokenNewline {
			parts = append(parts, HardLine())

			continue
		}

		if idx > 0 && comms[idx-1].kind != lexer.TokenNewline {
			parts = append(parts, HardLine())
		}

		parts = append(parts, Text(comm.text))
	}

	return parts
}

func (builder *docStreamBuilder) isEmptyBlockAhead(openItem streamItem) bool {
	if openItem.trailingComm != nil || builder.pos >= len(builder.items) {
		return false
	}

	next := builder.items[builder.pos]

	return next.tok.kind == lexer.TokenRBrace && len(next.leadingComms) == 0
}

func (builder *docStreamBuilder) emitBraceBlock(
	parts []Doc,
	openItem streamItem,
	prevKind lexer.TokenKind,
) ([]Doc, *fmtToken) {
	if len(parts) > 0 && needsSpaceBeforeOpenBrace(prevKind) {
		parts = append(parts, Text(" "))
	}

	parts = append(parts, Text("{"))

	if openItem.trailingComm != nil {
		parts = append(parts, Text(" "+openItem.trailingComm.text))
	}

	if builder.isEmptyBlockAhead(openItem) {
		closeItem := builder.items[builder.pos]
		builder.pos++

		return append(parts, Text("}")), closeItem.trailingComm
	}

	inSwitch := isSwitchBlockHeader(builder.items, builder.pos)
	bodyParts := builder.buildSequence(lexer.TokenRBrace, inSwitch)
	bodyParts, closeTrailing := builder.consumeClosingBrace(bodyParts)
	indented := Indent(DefaultIndent, Concat(append([]Doc{HardLine()}, bodyParts...)...))

	return append(parts, indented, HardLine(), Text("}")), closeTrailing
}

func (builder *docStreamBuilder) consumeClosingBrace(bodyParts []Doc) ([]Doc, *fmtToken) {
	if builder.pos >= len(builder.items) || builder.items[builder.pos].tok.kind != lexer.TokenRBrace {
		return bodyParts, nil
	}

	closeItem := builder.items[builder.pos]
	builder.pos++

	if len(closeItem.leadingComms) > 0 {
		bodyParts = append(bodyParts, HardLine())
		bodyParts = append(bodyParts, renderCommentList(closeItem.leadingComms)...)
	}

	return bodyParts, closeItem.trailingComm
}

func isSwitchBlockHeader(items []streamItem, pos int) bool {
	if pos >= len(items) {
		return false
	}

	kind := items[pos].tok.kind

	return kind == lexer.TokenKeywordCase || kind == lexer.TokenKeywordDefault
}

func (builder *docStreamBuilder) emitParenGroup(
	parts []Doc,
	openItem streamItem,
	prevKind lexer.TokenKind,
	prevGeneric bool,
) ([]Doc, *fmtToken) {
	if needsSpaceBeforeOpenParen(prevKind, prevGeneric) {
		parts = append(parts, Text(" "))
	}

	if openItem.trailingComm == nil && builder.pos < len(builder.items) &&
		builder.items[builder.pos].tok.kind == lexer.TokenRParen &&
		len(builder.items[builder.pos].leadingComms) == 0 {
		closeItem := builder.items[builder.pos]
		builder.pos++

		return append(parts, Text("()")), closeItem.trailingComm
	}

	inner, forceBreak, closeTrailing := builder.buildParenInner()
	leadBreak := SoftLine()
	trailBreak := SoftLine()

	var openParts []Doc

	openParts = append(openParts, Text("("))

	if openItem.trailingComm != nil {
		openParts = append(openParts, Text(" "+openItem.trailingComm.text))

		if openItem.trailingComm.kind != lexer.TokenBlockComment {
			leadBreak = HardLine()
			trailBreak = HardLine()
		}
	}

	if forceBreak {
		trailBreak = HardLine()
	}

	openParts = append(openParts,
		Indent(DefaultIndent, Concat(leadBreak, inner)),
		trailBreak,
		Text(")"),
	)

	return append(parts, Group(Concat(openParts...))), closeTrailing
}

func (builder *docStreamBuilder) buildParenInner() (Doc, bool, *fmtToken) {
	var (
		parts       []Doc
		prevKind    = lexer.TokenLParen
		prevGeneric = false
		atStart     = true
		forceBreak  = false
	)

	for builder.pos < len(builder.items) {
		item := builder.items[builder.pos]
		if item.tok.kind == lexer.TokenRParen {
			builder.pos++

			if len(item.leadingComms) > 0 {
				if len(parts) > 0 && !atStart {
					parts = append(parts, HardLine())
				}

				parts = append(parts, renderCommentList(item.leadingComms)...)
				forceBreak = true
			}

			return Concat(parts...), forceBreak, item.trailingComm
		}

		if len(item.leadingComms) > 0 {
			if len(parts) > 0 && !atStart {
				parts = append(parts, HardLine())
			}

			parts = append(parts, renderCommentList(item.leadingComms)...)
			parts = append(parts, HardLine())
			atStart = true
			forceBreak = true
		}

		builder.pos++

		var trailingComm *fmtToken

		parts, prevKind, prevGeneric, atStart, trailingComm = builder.emitParenItem(
			parts, item, prevKind, prevGeneric, atStart,
		)

		if trailingComm != nil {
			parts, atStart, forceBreak = appendParenTrailingComment(
				parts, trailingComm, builder.peekKind(), forceBreak,
			)
		}
	}

	return Concat(parts...), forceBreak, nil
}

func appendParenTrailingComment(
	parts []Doc,
	comm *fmtToken,
	nextKind lexer.TokenKind,
	forceBreak bool,
) ([]Doc, bool, bool) {
	parts = append(parts, Text(" "+comm.text))

	if comm.kind == lexer.TokenBlockComment {
		return parts, false, forceBreak
	}

	forceBreak = true

	if nextKind != lexer.TokenRParen && nextKind != lexer.TokenEOF {
		parts = append(parts, HardLine())

		return parts, true, forceBreak
	}

	return parts, false, forceBreak
}

func (builder *docStreamBuilder) emitParenItem(
	parts []Doc,
	item streamItem,
	prevKind lexer.TokenKind,
	prevGeneric bool,
	atStart bool,
) ([]Doc, lexer.TokenKind, bool, bool, *fmtToken) {
	if item.tok.kind == lexer.TokenLParen {
		out, trailing := builder.emitParenGroup(parts, item, prevKind, prevGeneric)

		return out, lexer.TokenRParen, false, false, trailing
	}

	if item.tok.kind == lexer.TokenLBrace {
		out, trailing := builder.emitBraceBlock(parts, item, prevKind)

		return out, lexer.TokenRBrace, false, false, trailing
	}

	if item.tok.kind == lexer.TokenComma {
		parts = append(parts, Text(","))
		if item.trailingComm == nil && builder.peekKind() != lexer.TokenRParen {
			parts = append(parts, Line())
		}

		return parts, lexer.TokenComma, false, true, item.trailingComm
	}

	out := appendTokenWithSpacing(parts, item, prevKind, prevGeneric, atStart, false)

	return out, item.tok.kind, item.isGenericAngle, false, item.trailingComm
}

func appendTokenWithSpacing(
	parts []Doc,
	item streamItem,
	prevKind lexer.TokenKind,
	prevGeneric bool,
	atStart bool,
	inSwitch bool,
) []Doc {
	if !atStart && needsSpaceBetweenItems(prevKind, prevGeneric, item.tok.kind, item.isGenericAngle) {
		parts = append(parts, Text(" "))
	}

	// Preserve single-line break between struct fields or attributes.
	if !atStart && item.precedingLines >= 1 && shouldPreserveNewlineBefore(prevKind, item.tok.kind, inSwitch) {
		parts = append(parts, HardLine())
	}

	return append(parts, Text(item.tok.text))
}

func shouldPreserveNewlineBefore(prevKind, curKind lexer.TokenKind, inSwitch bool) bool {
	if curKind == lexer.TokenAt || (prevKind == lexer.TokenRBrace && !isRBraceFollower(curKind)) {
		return true
	}

	if inSwitch && (curKind == lexer.TokenKeywordCase || curKind == lexer.TokenKeywordDefault) {
		return true
	}

	return isFieldBoundaryTokens(prevKind, curKind)
}

func isFieldBoundaryTokens(prevKind, curKind lexer.TokenKind) bool {
	prevIsFieldEnd := prevKind == lexer.TokenIdent || prevKind == lexer.TokenRBracket
	curIsFieldStart := slices.Contains([]lexer.TokenKind{
		lexer.TokenKeywordPublic, lexer.TokenKeywordPackage, lexer.TokenIdent,
	}, curKind)

	return prevIsFieldEnd && curIsFieldStart
}

func isRBraceFollower(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenKeywordElse,
		lexer.TokenComma,
		lexer.TokenSemicolon,
		lexer.TokenRParen,
	}, kind)
}

func shouldBreakAfterToken(curKind, prevKind, nextKind lexer.TokenKind, inSwitch bool) bool {
	if curKind == lexer.TokenSemicolon {
		return !slices.Contains([]lexer.TokenKind{lexer.TokenRBrace, lexer.TokenEOF, lexer.TokenRParen}, nextKind)
	}

	if curKind == lexer.TokenRBrace {
		return !isRBraceFollower(nextKind) && nextKind != lexer.TokenRBrace && nextKind != lexer.TokenEOF
	}

	return inSwitch && curKind == lexer.TokenColon && prevKind != lexer.TokenInvalid &&
		nextKind != lexer.TokenLBrace && nextKind != lexer.TokenRBrace
}

func needsSpaceBeforeOpenBrace(prevKind lexer.TokenKind) bool {
	return !slices.Contains([]lexer.TokenKind{
		lexer.TokenInvalid, lexer.TokenLParen, lexer.TokenLBracket, lexer.TokenLBrace, lexer.TokenDot,
	}, prevKind)
}

func needsSpaceBeforeOpenParen(prevKind lexer.TokenKind, prevGeneric bool) bool {
	if prevGeneric {
		return false
	}

	if slices.Contains([]lexer.TokenKind{
		lexer.TokenKeywordIf, lexer.TokenKeywordFor, lexer.TokenKeywordSwitch,
		lexer.TokenKeywordReturn, lexer.TokenKeywordCase, lexer.TokenComma,
		lexer.TokenColon, lexer.TokenEqual,
	}, prevKind) {
		return true
	}

	return isBinaryOpToken(prevKind)
}

func isGenericAngleToken(kind lexer.TokenKind) bool {
	return kind == lexer.TokenLess || kind == lexer.TokenGreater || kind == lexer.TokenGreaterGreater
}

func isGenericCloseToken(kind lexer.TokenKind) bool {
	return kind == lexer.TokenGreater || kind == lexer.TokenGreaterGreater
}

func needsSpaceBetweenItems(
	prev lexer.TokenKind,
	prevGeneric bool,
	cur lexer.TokenKind,
	curGeneric bool,
) bool {
	if curGeneric && isGenericAngleToken(cur) {
		return false
	}

	if prevGeneric && prev == lexer.TokenLess {
		return false
	}

	if prevGeneric && isGenericCloseToken(prev) {
		return !isTightBefore(cur) && cur != lexer.TokenLParen && cur != lexer.TokenLBracket
	}

	return needsSpaceBetween(prev, cur)
}

func needsSpaceBetween(prev, cur lexer.TokenKind) bool {
	if prev == lexer.TokenIdent && cur == lexer.TokenBang {
		return false
	}

	if cur == lexer.TokenDot {
		return !slices.Contains([]lexer.TokenKind{
			lexer.TokenIdent, lexer.TokenRParen, lexer.TokenRBracket,
			lexer.TokenLParen, lexer.TokenLBracket, lexer.TokenGreater, lexer.TokenGreaterGreater,
		}, prev)
	}

	if isTightBefore(cur) || isTightAfter(prev) {
		return false
	}

	if slices.Contains([]lexer.TokenKind{lexer.TokenColon, lexer.TokenComma, lexer.TokenSemicolon}, prev) {
		return true
	}

	if isIndexOrSliceAttach(prev, cur) {
		return false
	}

	if isBinaryOpToken(prev) || isBinaryOpToken(cur) {
		return !isUnaryContext(prev, cur)
	}

	return true
}

func isIndexOrSliceAttach(prev, cur lexer.TokenKind) bool {
	if cur == lexer.TokenLBracket &&
		slices.Contains([]lexer.TokenKind{lexer.TokenIdent, lexer.TokenRParen, lexer.TokenRBracket}, prev) {
		return true
	}

	return prev == lexer.TokenRBracket && slices.Contains([]lexer.TokenKind{
		lexer.TokenIdent, lexer.TokenKeywordConst, lexer.TokenStar, lexer.TokenLBracket,
	}, cur)
}

func isTightBefore(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenComma, lexer.TokenSemicolon, lexer.TokenColon,
		lexer.TokenRParen, lexer.TokenRBracket, lexer.TokenDot,
		lexer.TokenQuestion, lexer.TokenPlusPlus, lexer.TokenMinusMinus,
	}, kind)
}

func isTightAfter(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenLParen, lexer.TokenLBracket, lexer.TokenDot,
		lexer.TokenAt, lexer.TokenDollar, lexer.TokenBang, lexer.TokenTilde,
	}, kind)
}

func isUnaryContext(prev, cur lexer.TokenKind) bool {
	if isPrefixUnaryOp(cur) && isUnaryPrefixPreceder(prev) {
		return true
	}

	if prev == lexer.TokenStar && isPointerElemStart(cur) {
		return true
	}

	return prev == lexer.TokenAmp && cur == lexer.TokenKeywordConst
}

func isPrefixUnaryOp(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenMinus, lexer.TokenPlus, lexer.TokenAmp, lexer.TokenStar,
	}, kind)
}

func isUnaryPrefixPreceder(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenLParen, lexer.TokenLBracket, lexer.TokenComma, lexer.TokenColon,
		lexer.TokenEqual, lexer.TokenKeywordReturn, lexer.TokenSemicolon, lexer.TokenBang,
	}, kind)
}

func isPointerElemStart(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenIdent, lexer.TokenKeywordConst, lexer.TokenKeywordDyn, lexer.TokenStar, lexer.TokenLBracket,
	}, kind)
}

func isBinaryOpToken(kind lexer.TokenKind) bool {
	return slices.Contains([]lexer.TokenKind{
		lexer.TokenPlus, lexer.TokenMinus, lexer.TokenStar, lexer.TokenSlash,
		lexer.TokenPercent, lexer.TokenEqual, lexer.TokenEqualEqual, lexer.TokenBangEqual,
		lexer.TokenLess, lexer.TokenLessEqual, lexer.TokenGreater, lexer.TokenGreaterEqual,
		lexer.TokenLessLess, lexer.TokenGreaterGreater, lexer.TokenAmp, lexer.TokenAmpAmp,
		lexer.TokenPipe, lexer.TokenPipePipe, lexer.TokenCaret,
		lexer.TokenPlusEqual, lexer.TokenMinusEqual, lexer.TokenStarEqual,
		lexer.TokenSlashEqual, lexer.TokenPercentEqual, lexer.TokenAmpEqual,
		lexer.TokenPipeEqual, lexer.TokenCaretEqual, lexer.TokenLessLessEqual,
		lexer.TokenGreaterGreaterEqual,
	}, kind)
}

// UnifiedDiff produces a minimal unified diff string comparing before and after for path.
func UnifiedDiff(path, before, after string) string {
	if before == after {
		return ""
	}

	oldLines := splitLinesKeepEmpty(before)
	newLines := splitLinesKeepEmpty(after)
	prefix := commonDiffPrefix(oldLines, newLines)
	oldEnd, newEnd := commonDiffSuffix(oldLines, newLines, prefix)

	var builder strings.Builder

	fmt.Fprintf(&builder, "--- a/%s\n+++ b/%s\n", path, path)
	fmt.Fprintf(&builder, "@@ -1,%d +1,%d @@\n", len(oldLines), len(newLines))

	writePrefixedLines(&builder, " ", oldLines[:prefix])
	writePrefixedLines(&builder, "-", oldLines[prefix:oldEnd])
	writePrefixedLines(&builder, "+", newLines[prefix:newEnd])
	writePrefixedLines(&builder, " ", oldLines[oldEnd:])

	return builder.String()
}

func commonDiffPrefix(oldLines, newLines []string) int {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}

	return prefix
}

func commonDiffSuffix(oldLines, newLines []string, prefix int) (int, int) {
	oldEnd := len(oldLines)
	newEnd := len(newLines)

	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	return oldEnd, newEnd
}

func writePrefixedLines(builder *strings.Builder, prefix string, lines []string) {
	for _, line := range lines {
		builder.WriteString(prefix)
		builder.WriteString(line)
		builder.WriteByte('\n')
	}
}

func splitLinesKeepEmpty(text string) []string {
	if text == "" {
		return nil
	}

	trimmed := strings.TrimSuffix(text, "\n")

	return strings.Split(trimmed, "\n")
}
