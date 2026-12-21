package asm

import "strings"

type syntaxMode uint8

const (
	syntaxATT syntaxMode = iota
	syntaxIntel
)

type stmtKind uint8

const (
	stmtLabel stmtKind = iota
	stmtNumLabel
	stmtDirective
	stmtInst
)

type instPrefix uint8

const (
	prefixNone  instPrefix = 0
	prefixLock  instPrefix = 1 << 0
	prefixRep   instPrefix = 1 << 1
	prefixRepNE instPrefix = 1 << 2
)

type operandKind uint8

const (
	opNone operandKind = iota
	opReg
	opImm
	opMem
	opSym
)

type memOperand struct {
	base     regInfo
	index    regInfo
	scale    uint8
	disp     *exprNode
	sizeHint uint8
	ripRel   bool
	indirect bool
}

type operand struct {
	kind     operandKind
	reg      regInfo
	expr     *exprNode
	mem      memOperand
	indirect bool
}

type directiveStmt struct {
	name   string
	idents []string
	strs   []string
	exprs  []*exprNode
}

type instStmt struct {
	prefixes instPrefix
	mnemonic string
	opSize   uint8
	srcSize  uint8
	operands []operand
}

type statement struct {
	line      int
	kind      stmtKind
	labelName string
	numLabel  int64
	dir       directiveStmt
	inst      instStmt
}

type parser struct {
	filename string
	tokens   []token
	pos      int
	syntax   syntaxMode
}

func parseStatements(filename string, tokens []token) ([]statement, error) {
	par := &parser{
		filename: filename,
		tokens:   tokens,
		pos:      0,
		syntax:   syntaxATT,
	}

	var stmts []statement

	for par.peek().kind != tokEOF {
		if par.isStmtEnd() {
			par.next()

			continue
		}

		stmt, skip, err := par.parseOneStatement()
		if err != nil {
			return nil, err
		}

		if !skip {
			stmts = append(stmts, stmt)
		}
	}

	return stmts, nil
}

func (p *parser) peek() token {
	if p.pos >= len(p.tokens) {
		return token{kind: tokEOF, text: "", val: 0, line: 1, col: 1}
	}

	return p.tokens[p.pos]
}

func (p *parser) peekAt(offset int) token {
	idx := p.pos + offset
	if idx >= len(p.tokens) {
		return token{kind: tokEOF, text: "", val: 0, line: 1, col: 1}
	}

	return p.tokens[idx]
}

func (p *parser) next() token {
	tok := p.peek()

	if p.pos < len(p.tokens) {
		p.pos++
	}

	return tok
}

func (p *parser) isStmtEnd() bool {
	kind := p.peek().kind

	return kind == tokEOF || kind == tokNewline || kind == tokSemi
}

func (p *parser) consumeStmtEnd() error {
	if p.isStmtEnd() {
		if p.peek().kind != tokEOF {
			p.next()
		}

		return nil
	}

	tok := p.peek()

	return asmErr(ErrSyntax, p.filename, tok.line, "unexpected token %q at end of statement", tok.text)
}

func (p *parser) skipRestOfStmt() {
	for !p.isStmtEnd() {
		p.next()
	}

	if p.peek().kind != tokEOF {
		p.next()
	}
}

func (p *parser) parseOneStatement() (statement, bool, error) {
	tok := p.peek()

	// Numeric local label definition: `1:`
	if tok.kind == tokInt && p.peekAt(1).kind == tokColon {
		p.next()
		p.next()

		return statement{
			line: tok.line, kind: stmtNumLabel, labelName: "", numLabel: tok.val,
			dir: emptyDir(), inst: emptyInst(),
		}, false, nil
	}

	// Named label definition: `label:`
	if tok.kind == tokIdent && p.peekAt(1).kind == tokColon {
		p.next()
		p.next()

		return statement{
			line: tok.line, kind: stmtLabel, labelName: tok.text, numLabel: 0,
			dir: emptyDir(), inst: emptyInst(),
		}, false, nil
	}

	// Assignment form: `SYM = expr`
	if tok.kind == tokIdent && p.peekAt(1).kind == tokEqual {
		return p.parseAssignStmt()
	}

	// Directive starting with `.`
	if tok.kind == tokIdent && strings.HasPrefix(tok.text, ".") {
		return p.parseDirective()
	}

	// Instruction
	stmt, err := p.parseInstruction()

	return stmt, false, err
}

func (p *parser) parseAssignStmt() (statement, bool, error) {
	nameTok := p.next()
	p.next() // consume '='

	expr, err := p.parseExpr()
	if err != nil {
		return statement{}, false, err
	}

	endErr := p.consumeStmtEnd()
	if endErr != nil {
		return statement{}, false, endErr
	}

	return statement{
		line:      nameTok.line,
		kind:      stmtDirective,
		labelName: "",
		numLabel:  0,
		dir: directiveStmt{
			name:   dirEqu,
			idents: []string{nameTok.text},
			strs:   nil,
			exprs:  []*exprNode{expr},
		},
		inst: emptyInst(),
	}, false, nil
}

func (p *parser) parseDirective() (statement, bool, error) {
	tok := p.next()
	name := strings.ToLower(tok.text)

	if handled, err := p.handleSyntaxDirective(name); handled {
		return emptyStmt(), true, err
	}

	if name == ".ident" {
		p.skipRestOfStmt()

		return emptyStmt(), true, nil
	}

	if strings.HasPrefix(name, ".cfi_") {
		return p.parseCFIDirective(name, tok.line)
	}

	if name == dirFile {
		return p.parseFileDirective(tok.line)
	}

	if name == dirLoc {
		return p.parseLocDirective(tok.line)
	}

	dir, err := p.parseDirectiveBody(name, tok.line)
	if err != nil {
		return emptyStmt(), false, err
	}

	endErr := p.consumeStmtEnd()
	if endErr != nil {
		return emptyStmt(), false, endErr
	}

	return statement{
		line: tok.line, kind: stmtDirective, labelName: "", numLabel: 0,
		dir: dir, inst: emptyInst(),
	}, false, nil
}

func (p *parser) handleSyntaxDirective(name string) (bool, error) {
	if name == ".intel_syntax" {
		if p.peek().kind == tokIdent && strings.EqualFold(p.peek().text, "noprefix") {
			p.next()
		}

		p.syntax = syntaxIntel

		return true, p.consumeStmtEnd()
	}

	if name == ".att_syntax" {
		if p.peek().kind == tokIdent && strings.EqualFold(p.peek().text, "prefix") {
			p.next()
		}

		p.syntax = syntaxATT

		return true, p.consumeStmtEnd()
	}

	return false, nil
}

func (p *parser) parseCFIDirective(name string, line int) (statement, bool, error) {
	switch name {
	case ".cfi_startproc", ".cfi_endproc", ".cfi_remember_state", ".cfi_restore_state":
		p.skipRestOfStmt()

		return makeDirStmt(line, directiveStmt{name: name, idents: nil, strs: nil, exprs: nil}), false, nil
	case ".cfi_def_cfa_offset", ".cfi_adjust_cfa_offset":
		return p.parseCFIExprOnly(name, line)
	case ".cfi_def_cfa_register", ".cfi_restore", ".cfi_same_value", ".cfi_undefined":
		return p.parseCFIRegOnly(name, line)
	case ".cfi_def_cfa", ".cfi_offset", ".cfi_rel_offset":
		return p.parseCFIRegAndExpr(name, line)
	default:
		p.skipRestOfStmt()

		return emptyStmt(), true, nil
	}
}

func (p *parser) parseCFIExprOnly(name string, line int) (statement, bool, error) {
	expr, err := p.parseExpr()
	if err != nil {
		return emptyStmt(), false, err
	}

	endErr := p.consumeStmtEnd()
	if endErr != nil {
		return emptyStmt(), false, endErr
	}

	return makeDirStmt(line, directiveStmt{name: name, idents: nil, strs: nil, exprs: []*exprNode{expr}}), false, nil
}

func (p *parser) parseCFIRegOnly(name string, line int) (statement, bool, error) {
	regName, err := p.parseCFIRegArg(name, line)
	if err != nil {
		return emptyStmt(), false, err
	}

	endErr := p.consumeStmtEnd()
	if endErr != nil {
		return emptyStmt(), false, endErr
	}

	return makeDirStmt(line, directiveStmt{name: name, idents: []string{regName}, strs: nil, exprs: nil}), false, nil
}

func (p *parser) parseCFIRegAndExpr(name string, line int) (statement, bool, error) {
	regName, err := p.parseCFIRegArg(name, line)
	if err != nil {
		return emptyStmt(), false, err
	}

	if p.peek().kind != tokComma {
		return emptyStmt(), false, asmErr(ErrDirective, p.filename, line, "expected ',' in %s", name)
	}

	p.next()

	expr, err := p.parseExpr()
	if err != nil {
		return emptyStmt(), false, err
	}

	endErr := p.consumeStmtEnd()
	if endErr != nil {
		return emptyStmt(), false, endErr
	}

	return makeDirStmt(line, directiveStmt{
		name: name, idents: []string{regName}, strs: nil, exprs: []*exprNode{expr},
	}), false, nil
}

func (p *parser) parseCFIRegArg(name string, line int) (string, error) {
	tok := p.peek()
	if tok.kind == tokReg || tok.kind == tokIdent || tok.kind == tokInt {
		p.next()

		return tok.text, nil
	}

	return "", asmErr(ErrDirective, p.filename, line, "expected register in %s, got %q", name, tok.text)
}

func (p *parser) parseFileDirective(line int) (statement, bool, error) {
	// `.file "filename"` is file-symbol metadata; `.file N "filename"` defines a DWARF file entry.
	if p.peek().kind == tokString {
		p.skipRestOfStmt()

		return emptyStmt(), true, nil
	}

	numExpr, err := p.parseExpr()
	if err != nil {
		return emptyStmt(), false, err
	}

	var strs []string
	for p.peek().kind == tokString {
		strs = append(strs, p.next().text)
	}

	if len(strs) == 0 {
		return emptyStmt(), false, asmErr(ErrDirective, p.filename, line, "expected filename string in .file")
	}

	p.skipRestOfStmt()

	return makeDirStmt(line, directiveStmt{
		name: dirFile, idents: nil, strs: strs, exprs: []*exprNode{numExpr},
	}), false, nil
}

func (p *parser) parseLocDirective(line int) (statement, bool, error) {
	fileExpr, err := p.parseExpr()
	if err != nil {
		return emptyStmt(), false, err
	}

	lineExpr, err := p.parseExpr()
	if err != nil {
		return emptyStmt(), false, err
	}

	exprs := []*exprNode{fileExpr, lineExpr}

	if p.peek().kind == tokInt {
		colExpr, colErr := p.parseExpr()
		if colErr != nil {
			return emptyStmt(), false, colErr
		}

		exprs = append(exprs, colExpr)
	}

	// Ignore optional `.loc` flags (`prologue_end`, `is_stmt 1`, `discriminator N`, etc.).
	p.skipRestOfStmt()

	return makeDirStmt(line, directiveStmt{
		name: dirLoc, idents: nil, strs: nil, exprs: exprs,
	}), false, nil
}

func makeDirStmt(line int, dir directiveStmt) statement {
	return statement{
		line: line, kind: stmtDirective, labelName: "", numLabel: 0,
		dir: dir, inst: emptyInst(),
	}
}

func (p *parser) parseDirectiveBody(name string, line int) (directiveStmt, error) {
	switch name {
	case dirText, dirRodata, dirData, dirBss:
		return directiveStmt{name: name, idents: nil, strs: nil, exprs: nil}, nil
	case dirSection:
		return p.parseSectionDirective(line)
	case ".globl", ".global", ".local", ".weak":
		return p.parseIdentListDirective(name, line)
	case dirType:
		return p.parseTypeDirective(line)
	case ".size", dirEqu, dirSet:
		return p.parseIdentAndExprDirective(name, line)
	case ".byte", ".short", ".word", ".2byte", ".long", ".int", ".4byte", ".quad", ".8byte",
		".align", ".balign", ".p2align", ".zero", ".space", ".skip":
		return p.parseExprListDirective(name, line)
	case ".ascii", ".asciz", ".string":
		return p.parseStringListDirective(name, line)
	default:
		return emptyDir(), asmErr(ErrDirective, p.filename, line, "unsupported directive %q", name)
	}
}

func (p *parser) parseSectionDirective(line int) (directiveStmt, error) {
	secName, err := p.parseSectionName(line)
	if err != nil {
		return emptyDir(), err
	}

	strs := []string{}
	idents := make([]string, 1, opCountTwo)
	idents[0] = secName

	var exprs []*exprNode

	if p.peek().kind != tokComma {
		return directiveStmt{name: dirSection, idents: idents, strs: strs, exprs: exprs}, nil
	}

	p.next()

	if p.peek().kind == tokString {
		strs = append(strs, p.next().text)
	}

	if p.peek().kind != tokComma {
		return directiveStmt{name: dirSection, idents: idents, strs: strs, exprs: exprs}, nil
	}

	p.next()

	secType, attrErr := p.parseAttrName(line)
	if attrErr != nil {
		return emptyDir(), attrErr
	}

	idents = append(idents, secType)

	if p.peek().kind == tokComma {
		p.next()

		entExpr, entErr := p.parseExpr()
		if entErr != nil {
			return emptyDir(), entErr
		}

		exprs = append(exprs, entExpr)
	}

	return directiveStmt{name: dirSection, idents: idents, strs: strs, exprs: exprs}, nil
}

func (p *parser) parseSectionName(line int) (string, error) {
	tok := p.peek()
	if tok.kind == tokString {
		return p.next().text, nil
	}

	if tok.kind != tokIdent {
		return "", asmErr(ErrDirective, p.filename, line, "expected section name after .section")
	}

	var name strings.Builder

	name.WriteString(p.next().text)

	for p.peek().kind == tokMinus {
		p.next()
		name.WriteByte('-')

		next := p.peek()
		if next.kind != tokIdent && next.kind != tokInt {
			return "", asmErr(ErrDirective, p.filename, next.line, "expected identifier after '-' in section name")
		}

		name.WriteString(p.next().text)
	}

	return name.String(), nil
}

func (p *parser) parseIdentListDirective(name string, line int) (directiveStmt, error) {
	var idents []string

	for {
		tok := p.peek()
		if tok.kind != tokIdent {
			return emptyDir(), asmErr(ErrDirective, p.filename, line, "expected symbol name after %s", name)
		}

		idents = append(idents, p.next().text)

		if p.peek().kind != tokComma {
			break
		}

		p.next()
	}

	return directiveStmt{name: name, idents: idents, strs: nil, exprs: nil}, nil
}

func (p *parser) parseTypeDirective(line int) (directiveStmt, error) {
	symTok := p.peek()
	if symTok.kind != tokIdent {
		return emptyDir(), asmErr(ErrDirective, p.filename, line, "expected symbol name after .type")
	}

	p.next()

	if p.peek().kind != tokComma {
		return emptyDir(), asmErr(ErrDirective, p.filename, line, "expected ',' in .type directive")
	}

	p.next()

	attr, err := p.parseAttrName(line)
	if err != nil {
		return emptyDir(), err
	}

	return directiveStmt{name: dirType, idents: []string{symTok.text, attr}, strs: nil, exprs: nil}, nil
}

func (p *parser) parseAttrName(line int) (string, error) {
	tok := p.peek()
	if tok.kind == tokAt {
		p.next()

		nameTok := p.peek()
		if nameTok.kind != tokIdent {
			return "", asmErr(ErrDirective, p.filename, line, "expected attribute name after '@'")
		}

		p.next()

		return strings.ToLower(nameTok.text), nil
	}

	if tok.kind == tokReg || tok.kind == tokIdent {
		p.next()

		return strings.ToLower(tok.text), nil
	}

	return "", asmErr(ErrDirective, p.filename, line, "expected attribute name, got %q", tok.text)
}

func (p *parser) parseIdentAndExprDirective(name string, line int) (directiveStmt, error) {
	symTok := p.peek()
	if symTok.kind != tokIdent {
		return emptyDir(), asmErr(ErrDirective, p.filename, line, "expected symbol name after %s", name)
	}

	p.next()

	if p.peek().kind != tokComma {
		return emptyDir(), asmErr(ErrDirective, p.filename, line, "expected ',' after symbol in %s", name)
	}

	p.next()

	expr, err := p.parseExpr()
	if err != nil {
		return emptyDir(), err
	}

	return directiveStmt{name: name, idents: []string{symTok.text}, strs: nil, exprs: []*exprNode{expr}}, nil
}

func (p *parser) parseExprListDirective(name string, line int) (directiveStmt, error) {
	var exprs []*exprNode

	for {
		expr, err := p.parseExpr()
		if err != nil {
			return emptyDir(), err
		}

		exprs = append(exprs, expr)

		if p.peek().kind != tokComma {
			break
		}

		p.next()
	}

	if len(exprs) == 0 {
		return emptyDir(), asmErr(ErrDirective, p.filename, line, "expected expression after %s", name)
	}

	return directiveStmt{name: name, idents: nil, strs: nil, exprs: exprs}, nil
}

func (p *parser) parseStringListDirective(name string, line int) (directiveStmt, error) {
	var strs []string

	for {
		tok := p.peek()
		if tok.kind != tokString {
			return emptyDir(), asmErr(ErrDirective, p.filename, line, "expected string literal after %s", name)
		}

		strs = append(strs, p.next().text)

		if p.peek().kind != tokComma {
			break
		}

		p.next()
	}

	return directiveStmt{name: name, idents: nil, strs: strs, exprs: nil}, nil
}

func (p *parser) parseInstruction() (statement, error) {
	startLine := p.peek().line
	prefixes := p.parseInstPrefixes()

	mnemTok := p.peek()
	if mnemTok.kind != tokIdent {
		return statement{}, asmErr(ErrSyntax, p.filename, mnemTok.line, "expected instruction mnemonic, got %q", mnemTok.text)
	}

	p.next()

	mnemonic, opSize, srcSize := normalizeMnemonic(strings.ToLower(mnemTok.text), p.syntax)

	var operands []operand

	if !p.isStmtEnd() {
		var err error

		operands, err = p.parseOperandList(mnemonic)
		if err != nil {
			return statement{}, err
		}
	}

	endErr := p.consumeStmtEnd()
	if endErr != nil {
		return statement{}, endErr
	}

	if p.syntax == syntaxATT && len(operands) > 1 {
		reverseOperands(operands)
	}

	return statement{
		line:      startLine,
		kind:      stmtInst,
		labelName: "",
		numLabel:  0,
		dir:       emptyDir(),
		inst: instStmt{
			prefixes: prefixes,
			mnemonic: mnemonic,
			opSize:   opSize,
			srcSize:  srcSize,
			operands: operands,
		},
	}, nil
}

func (p *parser) parseInstPrefixes() instPrefix {
	prefixes := prefixNone

	for p.peek().kind == tokIdent {
		bit, ok := lookupInstPrefix(strings.ToLower(p.peek().text))
		if !ok {
			return prefixes
		}

		prefixes |= bit

		p.next()
	}

	return prefixes
}

func lookupInstPrefix(name string) (instPrefix, bool) {
	switch name {
	case "lock":
		return prefixLock, true
	case "rep", "repe", "repz":
		return prefixRep, true
	case "repne", "repnz":
		return prefixRepNE, true
	default:
		return prefixNone, false
	}
}

func reverseOperands(ops []operand) {
	for left, right := 0, len(ops)-1; left < right; left, right = left+1, right-1 {
		ops[left], ops[right] = ops[right], ops[left]
	}
}

func emptyStmt() statement {
	return statement{
		line: 0, kind: stmtLabel, labelName: "", numLabel: 0,
		dir: emptyDir(), inst: emptyInst(),
	}
}

func emptyDir() directiveStmt {
	return directiveStmt{name: "", idents: nil, strs: nil, exprs: nil}
}

func emptyInst() instStmt {
	return instStmt{prefixes: prefixNone, mnemonic: "", opSize: sizeNone, srcSize: sizeNone, operands: nil}
}
