package asm

import (
	"strconv"

	"github.com/temzunari/temzunari/internal/obj/elf64"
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
	section elf64.SectionKind
	offset  uint64
	isConst bool
	constV  int64
	defined bool
}

func emptySymLocation() symLocation {
	return symLocation{section: elf64.SectionUndef, offset: 0, isConst: false, constV: 0, defined: false}
}

type evalContext struct {
	filename       string
	section        elf64.SectionKind
	dot            uint64
	stmtIdx        int
	lookupSym      func(name string) (symLocation, bool)
	lookupNumLabel func(num int64, forward bool, sec elf64.SectionKind, stmtIdx int) (symLocation, bool)
}

type evalResult struct {
	val        int64
	sym        string
	symSec     elf64.SectionKind
	symOffset  uint64
	symDefined bool
}

func zeroEvalResult() evalResult {
	return evalResult{val: 0, sym: "", symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}
}

func (res evalResult) isConst() bool {
	return res.sym == ""
}

func (p *parser) parseExpr() (*exprNode, error) {
	return p.parseBitOr()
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
	left, err := p.parseShift()
	if err != nil {
		return nil, err
	}

	for p.peek().kind == tokAmp {
		opTok := p.next()

		right, rErr := p.parseShift()
		if rErr != nil {
			return nil, rErr
		}

		left = newBinaryExpr(opTok.kind, left, right, opTok.line)
	}

	return left, nil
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
	if tok.kind == tokPlus || tok.kind == tokMinus || tok.kind == tokTilde {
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
		return evalResult{val: node.val, sym: "", symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}, nil
	case exprDot:
		return evalResult{
			val:        0,
			sym:        ".",
			symSec:     ctx.section,
			symOffset:  ctx.dot,
			symDefined: true,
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
		return evalResult{val: 0, sym: node.sym, symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}
	}

	loc, ok := ctx.lookupSym(node.sym)
	if !ok {
		return evalResult{val: 0, sym: node.sym, symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}
	}

	if loc.isConst {
		return evalResult{val: loc.constV, sym: "", symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}
	}

	if loc.defined {
		return evalResult{val: 0, sym: node.sym, symSec: loc.section, symOffset: loc.offset, symDefined: true}
	}

	return evalResult{val: 0, sym: node.sym, symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}
}

func evalNumLabelExpr(node *exprNode, ctx evalContext) (evalResult, error) {
	if ctx.lookupNumLabel == nil {
		return zeroEvalResult(), asmErr(
			ErrUndefinedSymbol, ctx.filename, node.line, "unresolved numeric label %d", node.numLabel,
		)
	}

	loc, ok := ctx.lookupNumLabel(node.numLabel, node.forward, ctx.section, ctx.stmtIdx)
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
		val: 0, sym: numLabelSymName, symSec: loc.section, symOffset: loc.offset, symDefined: true,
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

	return evalResult{val: val, sym: "", symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}, nil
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

	if !lhs.isConst() && lhs.symDefined && rhs.symDefined && lhs.symSec == rhs.symSec {
		diff := uint64ToInt64(lhs.symOffset-rhs.symOffset) + (lhs.val - rhs.val)

		return evalResult{val: diff, sym: "", symSec: elf64.SectionUndef, symOffset: 0, symDefined: false}, nil
	}

	return zeroEvalResult(), asmErr(
		ErrRelocation, ctx.filename, line, "cannot subtract symbol %q across sections", rhs.sym,
	)
}

func evalConstBinary(opKind tokenKind, lhs, rhs int64, filename string, line int) (int64, error) {
	if opKind == tokSlash || opKind == tokPercent {
		return evalConstDivMod(opKind, lhs, rhs, filename, line)
	}

	ops := map[tokenKind]func(int64, int64) int64{
		tokStar:   func(a, b int64) int64 { return a * b },
		tokLShift: func(a, b int64) int64 { return a << uint(max(b, 0)) },
		tokRShift: func(a, b int64) int64 { return a >> uint(max(b, 0)) },
		tokAmp:    func(a, b int64) int64 { return a & b },
		tokPipe:   func(a, b int64) int64 { return a | b },
		tokCaret:  func(a, b int64) int64 { return a ^ b },
	}

	if fn, ok := ops[opKind]; ok {
		return fn(lhs, rhs), nil
	}

	return 0, asmErr(ErrSyntax, filename, line, "unsupported binary operator in expression")
}

func evalConstDivMod(op tokenKind, lhs, rhs int64, filename string, line int) (int64, error) {
	if rhs == 0 {
		return 0, asmErr(ErrSyntax, filename, line, "division by zero in constant expression")
	}

	if op == tokSlash {
		return lhs / rhs, nil
	}

	return lhs % rhs, nil
}
