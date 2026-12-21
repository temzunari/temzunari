package asm

import (
	"math"
	"strconv"
)

type exprKind uint8

const (
	exprConst exprKind = iota
	exprSym
	exprDot
	exprNumLabel
	exprUnary
	exprBinary
)

type exprNode struct {
	kind     exprKind
	val      int64
	sym      string
	numLabel int64
	forward  bool
	op       tokenKind
	left     *exprNode
	right    *exprNode
	line     int
}

type symLocation struct {
	secIdx  int
	offset  uint64
	isConst bool
	constV  int64
	defined bool
}

func emptySymLocation() symLocation {
	return symLocation{secIdx: secIdxUndef, offset: 0, isConst: false, constV: 0, defined: false}
}

type evalContext struct {
	filename       string
	secIdx         int
	dot            uint64
	stmtIdx        int
	lookupSym      func(name string) (symLocation, bool)
	lookupNumLabel func(num int64, forward bool, secIdx int, stmtIdx int) (symLocation, bool)
}

type evalResult struct {
	val        int64
	sym        string
	symSecIdx  int
	symOffset  uint64
	symDefined bool
}

func zeroEvalResult() evalResult {
	return evalResult{val: 0, sym: "", symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}
}

func (res evalResult) isConst() bool {
	return res.sym == ""
}

func (p *parser) parseExpr() (*exprNode, error) {
	return p.parseLogicalOr()
}

func (p *parser) parseLogicalOr() (*exprNode, error) {
	left, err := p.parseLogicalAnd()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokOrOr {
		opTok := p.next()

		right, rErr := p.parseLogicalAnd()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseLogicalAnd() (*exprNode, error) {
	left, err := p.parseBitOr()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokAndAnd {
		opTok := p.next()

		right, rErr := p.parseBitOr()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseBitOr() (*exprNode, error) {
	left, err := p.parseBitXor()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokPipe {
		opTok := p.next()

		right, rErr := p.parseBitXor()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseBitXor() (*exprNode, error) {
	left, err := p.parseBitAnd()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokCaret {
		opTok := p.next()

		right, rErr := p.parseBitAnd()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseBitAnd() (*exprNode, error) {
	left, err := p.parseEquality()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokAmp {
		opTok := p.next()

		right, rErr := p.parseEquality()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseEquality() (*exprNode, error) {
	left, err := p.parseRelational()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokEqEq || p.peek().kind == tokNotEq {
		opTok := p.next()

		right, rErr := p.parseRelational()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseRelational() (*exprNode, error) {
	left, err := p.parseShift()
	if err != nil {
		return nil, err
	}

	for isRelationalOp(p.peek().kind) {
		opTok := p.next()

		right, rErr := p.parseShift()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func isRelationalOp(kind tokenKind) bool {
	return kind == tokLT || kind == tokLE || kind == tokGT || kind == tokGE
}

func (p *parser) parseShift() (*exprNode, error) {
	left, err := p.parseAddSub()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokLShift || p.peek().kind == tokRShift {
		opTok := p.next()

		right, rErr := p.parseAddSub()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseAddSub() (*exprNode, error) {
	left, err := p.parseMulDiv()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokPlus || p.peek().kind == tokMinus {
		opTok := p.next()

		right, rErr := p.parseMulDiv()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseMulDiv() (*exprNode, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokStar || p.peek().kind == tokSlash || p.peek().kind == tokPercent {
		opTok := p.next()

		right, rErr := p.parseUnary()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
}

func (p *parser) parseUnary() (*exprNode, error) {
	tok := p.peek()
	if tok.kind == tokPlus || tok.kind == tokMinus || tok.kind == tokTilde || tok.kind == tokBang {
		p.next()

		sub, err := p.parseUnary()
		if err != nil {
			return nil, err
		}

		return &exprNode{
			kind:     exprUnary,
			val:      0,
			sym:      "",
			numLabel: 0,
			forward:  false,
			op:       tok.kind,
			left:     sub,
			right:    nil,
			line:     tok.line,
		}, nil
	}

	return p.parsePrimary()
}

func (p *parser) parsePrimary() (*exprNode, error) {
	tok := p.peek()

	if tok.kind == tokInt {
		p.next()

		return newConstExpr(tok.val, tok.line), nil
	}

	if tok.kind == tokIdent {
		p.next()

		return parseIdentExpr(tok), nil
	}

	if tok.kind == tokLParen {
		p.next()

		inner, err := p.parseExpr()
		if err != nil {
			return nil, err
		}

		if p.peek().kind != tokRParen {
			return nil, asmErr(ErrSyntax, p.filename, p.peek().line, "expected ')' in expression")
		}

		p.next()

		return inner, nil
	}

	return nil, asmErr(ErrSyntax, p.filename, tok.line, "expected expression, got %q", tok.text)
}

func parseIdentExpr(tok token) *exprNode {
	if tok.text == "." {
		return &exprNode{
			kind: exprDot, val: 0, sym: "", numLabel: 0, forward: false,
			op: tokEOF, left: nil, right: nil, line: tok.line,
		}
	}

	if num, forward, ok := parseNumericLabelRef(tok.text); ok {
		return &exprNode{
			kind: exprNumLabel, val: 0, sym: "", numLabel: num, forward: forward,
			op: tokEOF, left: nil, right: nil, line: tok.line,
		}
	}

	return &exprNode{
		kind: exprSym, val: 0, sym: tok.text, numLabel: 0, forward: false,
		op: tokEOF, left: nil, right: nil, line: tok.line,
	}
}

func parseNumericLabelRef(text string) (int64, bool, bool) {
	if len(text) < opCountTwo {
		return 0, false, false
	}

	last := text[len(text)-1]
	if last != 'f' && last != 'b' {
		return 0, false, false
	}

	digits := text[:len(text)-1]
	for idx := range len(digits) {
		if !isDigit(digits[idx]) {
			return 0, false, false
		}
	}

	num, err := strconv.ParseInt(digits, baseDec, intBitSize)
	if err != nil {
		return 0, false, false
	}

	return num, last == 'f', true
}

func newConstExpr(val int64, line int) *exprNode {
	return &exprNode{
		kind: exprConst, val: val, sym: "", numLabel: 0, forward: false,
		op: tokEOF, left: nil, right: nil, line: line,
	}
}

func newBinaryExpr(op tokenKind, left, right *exprNode, line int) *exprNode {
	return &exprNode{
		kind: exprBinary, val: 0, sym: "", numLabel: 0, forward: false,
		op: op, left: left, right: right, line: line,
	}
}

func evalExpr(node *exprNode, ctx evalContext) (evalResult, error) {
	if node == nil {
		return zeroEvalResult(), nil
	}

	switch node.kind {
	case exprConst:
		return evalResult{val: node.val, sym: "", symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}, nil
	case exprDot:
		return evalResult{
			val:        0,
			sym:        ".",
			symSecIdx:  ctx.secIdx,
			symOffset:  ctx.dot,
			symDefined: ctx.secIdx >= 0,
		}, nil
	case exprSym:
		return evalSymExpr(node, ctx), nil
	case exprNumLabel:
		return evalNumLabelExpr(node, ctx)
	case exprUnary:
		return evalUnaryExpr(node, ctx)
	case exprBinary:
		return evalBinaryExpr(node, ctx)
	default:
		return zeroEvalResult(), asmErr(ErrSyntax, ctx.filename, node.line, "unsupported expression kind")
	}
}

func evalSymExpr(node *exprNode, ctx evalContext) evalResult {
	if ctx.lookupSym == nil {
		return evalResult{val: 0, sym: node.sym, symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}
	}

	loc, ok := ctx.lookupSym(node.sym)
	if !ok {
		return evalResult{val: 0, sym: node.sym, symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}
	}

	if loc.isConst {
		return evalResult{val: loc.constV, sym: "", symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}
	}

	if loc.defined {
		return evalResult{val: 0, sym: node.sym, symSecIdx: loc.secIdx, symOffset: loc.offset, symDefined: true}
	}

	return evalResult{val: 0, sym: node.sym, symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}
}

func evalNumLabelExpr(node *exprNode, ctx evalContext) (evalResult, error) {
	if ctx.lookupNumLabel == nil {
		return zeroEvalResult(), asmErr(
			ErrUndefinedSymbol, ctx.filename, node.line, "unresolved numeric label %d", node.numLabel,
		)
	}

	loc, ok := ctx.lookupNumLabel(node.numLabel, node.forward, ctx.secIdx, ctx.stmtIdx)
	if !ok {
		dir := "b"
		if node.forward {
			dir = "f"
		}

		return zeroEvalResult(), asmErr(
			ErrUndefinedSymbol, ctx.filename, node.line, "undefined local numeric label %d%s", node.numLabel, dir,
		)
	}

	return evalResult{
		val: 0, sym: numLabelSymName, symSecIdx: loc.secIdx, symOffset: loc.offset, symDefined: true,
	}, nil
}

func evalUnaryExpr(node *exprNode, ctx evalContext) (evalResult, error) {
	sub, err := evalExpr(node.left, ctx)
	if err != nil {
		return zeroEvalResult(), err
	}

	if !sub.isConst() {
		return zeroEvalResult(), asmErr(
			ErrRelocation, ctx.filename, node.line, "unary operator on non-constant symbol %q", sub.sym,
		)
	}

	if node.op == tokPlus {
		return sub, nil
	}

	if node.op == tokMinus {
		sub.val = -sub.val

		return sub, nil
	}

	if node.op == tokTilde {
		sub.val = ^sub.val

		return sub, nil
	}

	if node.op == tokBang {
		sub.val = boolToInt64(sub.val == 0)

		return sub, nil
	}

	return zeroEvalResult(), asmErr(ErrSyntax, ctx.filename, node.line, "unexpected unary operator")
}

func evalBinaryExpr(node *exprNode, ctx evalContext) (evalResult, error) {
	lhs, err := evalExpr(node.left, ctx)
	if err != nil {
		return zeroEvalResult(), err
	}

	rhs, err := evalExpr(node.right, ctx)
	if err != nil {
		return zeroEvalResult(), err
	}

	if node.op == tokPlus {
		return evalAdd(lhs, rhs, ctx, node.line)
	}

	if node.op == tokMinus {
		return evalSub(lhs, rhs, ctx, node.line)
	}

	if !lhs.isConst() || !rhs.isConst() {
		return zeroEvalResult(), asmErr(ErrRelocation, ctx.filename, node.line, "non-additive operation on symbol expression")
	}

	val, err := evalConstBinary(node.op, lhs.val, rhs.val, ctx.filename, node.line)
	if err != nil {
		return zeroEvalResult(), err
	}

	return evalResult{val: val, sym: "", symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}, nil
}

func evalAdd(lhs, rhs evalResult, ctx evalContext, line int) (evalResult, error) {
	if lhs.isConst() && rhs.isConst() {
		lhs.val += rhs.val

		return lhs, nil
	}

	if !lhs.isConst() && rhs.isConst() {
		lhs.val += rhs.val

		return lhs, nil
	}

	if lhs.isConst() && !rhs.isConst() {
		rhs.val += lhs.val

		return rhs, nil
	}

	return zeroEvalResult(), asmErr(
		ErrRelocation, ctx.filename, line, "cannot add two symbols %q and %q", lhs.sym, rhs.sym,
	)
}

func evalSub(lhs, rhs evalResult, ctx evalContext, line int) (evalResult, error) {
	if rhs.isConst() {
		lhs.val -= rhs.val

		return lhs, nil
	}

	if !lhs.isConst() && lhs.symDefined && rhs.symDefined && lhs.symSecIdx == rhs.symSecIdx {
		diff := uint64ToInt64(lhs.symOffset-rhs.symOffset) + (lhs.val - rhs.val)

		return evalResult{val: diff, sym: "", symSecIdx: secIdxUndef, symOffset: 0, symDefined: false}, nil
	}

	return zeroEvalResult(), asmErr(
		ErrRelocation, ctx.filename, line, "cannot subtract symbol %q across sections", rhs.sym,
	)
}

func evalConstBinary(opKind tokenKind, lhs, rhs int64, filename string, line int) (int64, error) {
	if opKind == tokSlash || opKind == tokPercent {
		return evalConstDivMod(opKind, lhs, rhs, filename, line)
	}

	if val, ok := evalConstArithBit(opKind, lhs, rhs); ok {
		return val, nil
	}

	if val, ok := evalConstCompare(opKind, lhs, rhs); ok {
		return val, nil
	}

	return 0, asmErr(ErrSyntax, filename, line, "unsupported binary operator in expression")
}

func evalConstArithBit(opKind tokenKind, lhs, rhs int64) (int64, bool) {
	if opKind == tokStar {
		return lhs * rhs, true
	}

	if opKind == tokLShift {
		return lhs << clampShiftAmount(rhs), true
	}

	if opKind == tokRShift {
		return lhs >> clampShiftAmount(rhs), true
	}

	if opKind == tokAmp {
		return lhs & rhs, true
	}

	if opKind == tokPipe {
		return lhs | rhs, true
	}

	if opKind == tokCaret {
		return lhs ^ rhs, true
	}

	return 0, false
}

func clampShiftAmount(rhs int64) uint64 {
	const maxInt64Shift = 64

	if rhs <= 0 {
		return 0
	}

	if rhs >= maxInt64Shift {
		return maxInt64Shift
	}

	return uint64(rhs)
}

func evalConstCompare(opKind tokenKind, lhs, rhs int64) (int64, bool) {
	if val, ok := evalConstRel(opKind, lhs, rhs); ok {
		return val, true
	}

	if opKind == tokAndAnd {
		return boolToInt64(lhs != 0 && rhs != 0), true
	}

	if opKind == tokOrOr {
		return boolToInt64(lhs != 0 || rhs != 0), true
	}

	return 0, false
}

func evalConstRel(opKind tokenKind, lhs, rhs int64) (int64, bool) {
	if opKind == tokEqEq {
		return boolToInt64(lhs == rhs), true
	}

	if opKind == tokNotEq {
		return boolToInt64(lhs != rhs), true
	}

	if opKind == tokLT {
		return boolToInt64(lhs < rhs), true
	}

	if opKind == tokLE {
		return boolToInt64(lhs <= rhs), true
	}

	if opKind == tokGT {
		return boolToInt64(lhs > rhs), true
	}

	if opKind == tokGE {
		return boolToInt64(lhs >= rhs), true
	}

	return 0, false
}

func boolToInt64(cond bool) int64 {
	if cond {
		return 1
	}

	return 0
}

func evalConstDivMod(opKind tokenKind, lhs, rhs int64, filename string, line int) (int64, error) {
	if rhs == 0 {
		return 0, asmErr(ErrSyntax, filename, line, "division by zero in constant expression")
	}

	if lhs == math.MinInt64 && rhs == -1 {
		return 0, asmErr(ErrSyntax, filename, line, "signed 64-bit integer overflow in constant expression")
	}

	if opKind == tokSlash {
		return lhs / rhs, nil
	}

	return lhs % rhs, nil
}
