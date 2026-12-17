package asm

import "strings"

const (
	scaleOne          uint8 = 1
	scaleTwo          uint8 = 2
	scaleFour         uint8 = 4
	scaleEight        uint8 = 8
	minSuffixedLen          = 3
	intelLookaheadReg       = 2
)

func (p *parser) parseOperandList(mnemonic string) ([]operand, error) {
	var operands []operand

	isBranch := isBranchMnemonic(mnemonic)

	for {
		var (
			parsed operand
			err    error
		)

		if p.syntax == syntaxIntel {
			parsed, err = p.parseIntelOperand(isBranch)
		} else {
			parsed, err = p.parseATTOperand(isBranch)
		}

		if err != nil {
			return nil, err
		}

		operands = append(operands, parsed)

		if p.peek().kind != tokComma {
			break
		}

		p.next()
	}

	return operands, nil
}

func (p *parser) parseATTOperand(isBranch bool) (operand, error) {
	indirect := false

	if p.peek().kind == tokStar {
		indirect = true

		p.next()
	}

	parsed, handled, err := p.tryParseATTDirectToken(indirect)
	if handled || err != nil {
		return parsed, err
	}

	return p.parseATTExprOrMem(isBranch, indirect)
}

func (p *parser) tryParseATTDirectToken(indirect bool) (operand, bool, error) {
	tok := p.peek()

	if tok.kind == tokReg {
		p.next()

		reg, ok := lookupReg(tok.text)
		if !ok {
			return emptyOperand(), true, asmErr(ErrOperand, p.filename, tok.line, "unknown register %%%s", tok.text)
		}

		return operand{kind: opReg, reg: reg, expr: nil, mem: emptyMem(), indirect: indirect}, true, nil
	}

	if tok.kind == tokDollar {
		p.next()

		expr, err := p.parseExpr()
		if err != nil {
			return emptyOperand(), true, err
		}

		return operand{kind: opImm, reg: noReg(), expr: expr, mem: emptyMem(), indirect: indirect}, true, nil
	}

	if tok.kind == tokLParen && p.isATTMemParenStart() {
		mem, err := p.parseATTMemTail(nil, indirect)
		if err != nil {
			return emptyOperand(), true, err
		}

		return operand{kind: opMem, reg: noReg(), expr: nil, mem: mem, indirect: indirect}, true, nil
	}

	return emptyOperand(), false, nil
}

func (p *parser) parseATTExprOrMem(isBranch, indirect bool) (operand, error) {
	expr, err := p.parseExpr()
	if err != nil {
		return emptyOperand(), err
	}

	if p.peek().kind == tokLParen {
		mem, memErr := p.parseATTMemTail(expr, indirect)
		if memErr != nil {
			return emptyOperand(), memErr
		}

		return operand{kind: opMem, reg: noReg(), expr: nil, mem: mem, indirect: indirect}, nil
	}

	if isBranch && !indirect {
		return operand{kind: opSym, reg: noReg(), expr: expr, mem: emptyMem(), indirect: false}, nil
	}

	mem := memOperand{
		base: noReg(), index: noReg(), scale: scaleOne,
		disp: expr, sizeHint: sizeNone, ripRel: false, indirect: indirect,
	}

	return operand{kind: opMem, reg: noReg(), expr: nil, mem: mem, indirect: indirect}, nil
}

func (p *parser) isATTMemParenStart() bool {
	next := p.peekAt(1).kind

	return next == tokReg || next == tokComma
}

func (p *parser) parseATTMemTail(disp *exprNode, indirect bool) (memOperand, error) {
	line := p.peek().line
	p.next() // consume '('

	mem := memOperand{
		base: noReg(), index: noReg(), scale: scaleOne,
		disp: disp, sizeHint: sizeNone, ripRel: false, indirect: indirect,
	}

	if p.peek().kind == tokReg {
		reg, err := p.parseATTRegToken()
		if err != nil {
			return emptyMem(), err
		}

		if reg.class == regRIP {
			mem.ripRel = true
		} else {
			mem.base = reg
		}
	}

	if p.peek().kind == tokComma {
		err := p.parseATTIndexScale(&mem, line)
		if err != nil {
			return emptyMem(), err
		}
	}

	if p.peek().kind != tokRParen {
		return emptyMem(), asmErr(ErrOperand, p.filename, p.peek().line, "expected ')' in memory operand")
	}

	p.next()

	return mem, nil
}

func (p *parser) parseATTIndexScale(mem *memOperand, line int) error {
	p.next() // consume ','

	if p.peek().kind == tokReg {
		reg, err := p.parseATTRegToken()
		if err != nil {
			return err
		}

		mem.index = reg
	}

	if p.peek().kind != tokComma {
		return nil
	}

	p.next() // consume ','

	scaleExpr, err := p.parseExpr()
	if err != nil {
		return err
	}

	res, err := evalExpr(scaleExpr, evalContext{
		filename: p.filename, section: 0, dot: 0, stmtIdx: 0, lookupSym: nil, lookupNumLabel: nil,
	})
	if err != nil || !res.isConst() {
		return asmErr(ErrOperand, p.filename, line, "memory scale must be a constant 1, 2, 4, or 8")
	}

	scale, ok := validScale(res.val)
	if !ok {
		return asmErr(ErrOperand, p.filename, line, "invalid memory scale %d (must be 1, 2, 4, or 8)", res.val)
	}

	mem.scale = scale

	return nil
}

func (p *parser) parseATTRegToken() (regInfo, error) {
	tok := p.next()

	reg, ok := lookupReg(tok.text)
	if !ok {
		return noReg(), asmErr(ErrOperand, p.filename, tok.line, "unknown register %%%s", tok.text)
	}

	return reg, nil
}

func (p *parser) parseIntelOperand(isBranch bool) (operand, error) {
	parsed, handled, err := p.tryParseIntelMemOrOffset()
	if handled || err != nil {
		return parsed, err
	}

	tok := p.peek()
	if tok.kind == tokIdent && !isExprContinuation(p.peekAt(1).kind) {
		if reg, ok := lookupReg(tok.text); ok {
			p.next()

			return operand{kind: opReg, reg: reg, expr: nil, mem: emptyMem(), indirect: false}, nil
		}
	}

	expr, err := p.parseExpr()
	if err != nil {
		return emptyOperand(), err
	}

	if isBranch {
		return operand{kind: opSym, reg: noReg(), expr: expr, mem: emptyMem(), indirect: false}, nil
	}

	return operand{kind: opImm, reg: noReg(), expr: expr, mem: emptyMem(), indirect: false}, nil
}

func (p *parser) tryParseIntelMemOrOffset() (operand, bool, error) {
	sizeHint := p.parseIntelSizePrefix()
	if sizeHint != sizeNone || p.peek().kind == tokLBracket {
		mem, err := p.parseIntelMem(sizeHint)
		if err != nil {
			return emptyOperand(), true, err
		}

		return operand{kind: opMem, reg: noReg(), expr: nil, mem: mem, indirect: false}, true, nil
	}

	if p.peek().kind == tokIdent && strings.EqualFold(p.peek().text, "offset") {
		p.next()

		expr, err := p.parseExpr()
		if err != nil {
			return emptyOperand(), true, err
		}

		return operand{kind: opImm, reg: noReg(), expr: expr, mem: emptyMem(), indirect: false}, true, nil
	}

	return emptyOperand(), false, nil
}

func isExprContinuation(kind tokenKind) bool {
	continuations := map[tokenKind]bool{
		tokPlus: true, tokMinus: true, tokStar: true, tokSlash: true, tokPercent: true,
		tokLShift: true, tokRShift: true, tokAmp: true, tokPipe: true, tokCaret: true,
	}

	return continuations[kind]
}

func (p *parser) parseIntelSizePrefix() uint8 {
	if p.peek().kind != tokIdent {
		return sizeNone
	}

	sizes := map[string]uint8{
		"byte":    size8,
		"word":    size16,
		"dword":   size32,
		"qword":   size64,
		"xmmword": size128,
		"oword":   size128,
	}

	sizeHint, ok := sizes[strings.ToLower(p.peek().text)]
	if !ok {
		return sizeNone
	}

	next := p.peekAt(1)
	if next.kind == tokIdent && strings.EqualFold(next.text, "ptr") {
		p.next()
		p.next()

		return sizeHint
	}

	if next.kind == tokLBracket {
		p.next()

		return sizeHint
	}

	return sizeNone
}

func (p *parser) parseIntelMem(sizeHint uint8) (memOperand, error) {
	line := p.peek().line
	if p.peek().kind != tokLBracket {
		return emptyMem(), asmErr(ErrOperand, p.filename, line, "expected '[' in Intel memory operand")
	}

	p.next()

	mem := memOperand{
		base: noReg(), index: noReg(), scale: scaleOne,
		disp: nil, sizeHint: sizeHint, ripRel: false, indirect: false,
	}

	sign := int64(1)

	for p.peek().kind != tokRBracket && p.peek().kind != tokEOF {
		err := p.parseIntelMemTerm(&mem, sign, line)
		if err != nil {
			return emptyMem(), err
		}

		if p.peek().kind == tokPlus {
			sign = 1

			p.next()

			continue
		}

		if p.peek().kind == tokMinus {
			sign = -1

			p.next()

			continue
		}

		break
	}

	if p.peek().kind != tokRBracket {
		return emptyMem(), asmErr(ErrOperand, p.filename, p.peek().line, "expected ']' in Intel memory operand")
	}

	p.next()

	return mem, nil
}

func (p *parser) parseIntelMemTerm(mem *memOperand, sign int64, line int) error {
	tok := p.peek()
	if tok.kind == tokIdent {
		if reg, ok := lookupReg(tok.text); ok {
			p.next()

			return p.applyIntelMemReg(mem, reg, sign, line)
		}
	}

	if tok.kind == tokInt && p.peekAt(1).kind == tokStar && p.peekAt(intelLookaheadReg).kind == tokIdent {
		if reg, ok := lookupReg(p.peekAt(intelLookaheadReg).text); ok {
			scaleTok := p.next()
			p.next()
			p.next()

			return p.assignIntelScaledIndex(mem, reg, scaleTok.val, sign, line)
		}
	}

	term, err := p.parseMulDiv()
	if err != nil {
		return err
	}

	if sign < 0 {
		term = &exprNode{
			kind: exprUnary, val: 0, sym: "", numLabel: 0, forward: false,
			op: tokMinus, left: term, right: nil, line: term.line,
		}
	}

	if mem.disp == nil {
		mem.disp = term
	} else {
		mem.disp = newBinaryExpr(tokPlus, mem.disp, term, line)
	}

	return nil
}

func (p *parser) applyIntelMemReg(mem *memOperand, reg regInfo, sign int64, line int) error {
	if sign < 0 {
		return asmErr(ErrOperand, p.filename, line, "register in memory operand cannot be negated")
	}

	if reg.class == regRIP {
		mem.ripRel = true

		return nil
	}

	if p.peek().kind == tokStar {
		p.next()

		scaleTok := p.peek()
		if scaleTok.kind != tokInt {
			return asmErr(ErrOperand, p.filename, scaleTok.line, "expected scale constant after '*'")
		}

		p.next()

		return p.assignIntelScaledIndex(mem, reg, scaleTok.val, sign, line)
	}

	if !mem.base.isValid() {
		mem.base = reg

		return nil
	}

	if !mem.index.isValid() {
		mem.index = reg
		mem.scale = scaleOne

		return nil
	}

	return asmErr(ErrOperand, p.filename, line, "too many registers in memory operand")
}

func (p *parser) assignIntelScaledIndex(mem *memOperand, reg regInfo, scaleVal, sign int64, line int) error {
	if sign < 0 {
		return asmErr(ErrOperand, p.filename, line, "scaled index register cannot be negated")
	}

	scale, ok := validScale(scaleVal)
	if !ok {
		return asmErr(ErrOperand, p.filename, line, "invalid scale %d in memory operand", scaleVal)
	}

	if mem.index.isValid() {
		return asmErr(ErrOperand, p.filename, line, "duplicate index register in memory operand")
	}

	mem.index = reg
	mem.scale = scale

	return nil
}

func validScale(val int64) (uint8, bool) {
	switch val {
	case int64(scaleOne):
		return scaleOne, true
	case int64(scaleTwo):
		return scaleTwo, true
	case int64(scaleFour):
		return scaleFour, true
	case int64(scaleEight):
		return scaleEight, true
	default:
		return 0, false
	}
}

func emptyMem() memOperand {
	return memOperand{
		base: noReg(), index: noReg(), scale: scaleOne,
		disp: nil, sizeHint: sizeNone, ripRel: false, indirect: false,
	}
}

func emptyOperand() operand {
	return operand{kind: opNone, reg: noReg(), expr: nil, mem: emptyMem(), indirect: false}
}

func isBranchMnemonic(mnem string) bool {
	if mnem == mnemJmp || mnem == mnemCall {
		return true
	}

	if strings.HasPrefix(mnem, "j") {
		_, ok := lookupCondCode(mnem[1:])

		return ok
	}

	return false
}

func normalizeMnemonic(raw string, mode syntaxMode) (string, uint8, uint8) {
	if mnem, dst, src, ok := lookupExtendMnemonic(raw); ok {
		return mnem, dst, src
	}

	if alias, ok := lookupMnemonicAlias(raw); ok {
		return alias, sizeNone, sizeNone
	}

	if isUnsuffixedMnemonic(raw) {
		return raw, sizeNone, sizeNone
	}

	if mode == syntaxATT || strings.HasPrefix(raw, "cmov") {
		if base, size, ok := stripSizeSuffix(raw); ok {
			return base, size, sizeNone
		}
	}

	return raw, sizeNone, sizeNone
}

func lookupMnemonicAlias(raw string) (string, bool) {
	aliases := map[string]string{
		"retq": mnemRet,
		"cltd": mnemCdq,
		"cqto": mnemCqo,
		"cltq": mnemCdqe,
		"cwtl": mnemCwde,
		"cbtw": mnemCbw,
		"cwtd": mnemCwd,
	}

	alias, ok := aliases[raw]

	return alias, ok
}

func lookupExtendMnemonic(raw string) (string, uint8, uint8, bool) {
	table := map[string][2]uint8{
		"movzbw": {size16, size8}, "movzbl": {size32, size8}, "movzbq": {size64, size8},
		"movzwl": {size32, size16}, "movzwq": {size64, size16},
		"movsbw": {size16, size8}, "movsbl": {size32, size8}, "movsbq": {size64, size8},
		"movswl": {size32, size16}, "movswq": {size64, size16},
		"movslq": {size64, size32},
	}

	pair, ok := table[raw]
	if !ok {
		return "", sizeNone, sizeNone, false
	}

	if strings.HasPrefix(raw, "movz") {
		return mnemMovZX, pair[0], pair[1], true
	}

	if raw == "movslq" {
		return mnemMovSXD, pair[0], pair[1], true
	}

	return mnemMovSX, pair[0], pair[1], true
}

func isUnsuffixedMnemonic(raw string) bool {
	if isBranchMnemonic(raw) {
		return true
	}

	if strings.HasPrefix(raw, "set") {
		if _, ok := lookupCondCode(raw[3:]); ok {
			return true
		}
	}

	if strings.HasPrefix(raw, "cmov") {
		if _, ok := lookupCondCode(raw[4:]); ok {
			return true
		}
	}

	exact := map[string]bool{
		"nop": true, mnemRet: true, "ud2": true, "int3": true, "syscall": true,
		"hlt": true, "pause": true, "cpuid": true, "rdtsc": true,
		"lfence": true, "sfence": true, "mfence": true,
		"cld": true, "std": true, "clc": true, "stc": true, "cmc": true,
		mnemCbw: true, mnemCwde: true, mnemCdqe: true, mnemCwd: true, mnemCdq: true, mnemCqo: true,
		"movsb": true, "movsw": true, "movsl": true, mnemMovSD: true, "movsq": true,
		"stosb": true, "stosw": true, "stosl": true, "stosd": true, "stosq": true,
		"scasb": true, "scasw": true, "scasl": true, "scasd": true, "scasq": true,
		"cmpsb": true, "cmpsw": true, "cmpsl": true, "cmpsd": true, "cmpsq": true,
		mnemMovZX: true, mnemMovSX: true, mnemMovSXD: true, mnemMovAbs: true,
		"movd": true, mnemMovQ: true, "movss": true,
		"movaps": true, "movups": true, "movapd": true, "movupd": true,
		"movdqa": true, "movdqu": true,
		"addss": true, "addsd": true, "subss": true, "subsd": true,
		"mulss": true, "mulsd": true, "divss": true, "divsd": true,
		"sqrtss": true, "sqrtsd": true, "ucomiss": true, "ucomisd": true,
		"pxor": true, "por": true, "pand": true, "xorps": true, "xorpd": true,
		mnemCvtSI2SS: true, mnemCvtSI2SD: true, mnemCvtTTSS2I: true, mnemCvtTTSD2I: true,
		"cvtss2sd": true, "cvtsd2ss": true,
	}

	return exact[raw]
}

func stripSizeSuffix(raw string) (string, uint8, bool) {
	if len(raw) < minSuffixedLen {
		return "", sizeNone, false
	}

	last := raw[len(raw)-1]
	base := raw[:len(raw)-1]

	var opSize uint8

	switch last {
	case 'b':
		opSize = size8
	case 'w':
		opSize = size16
	case 'l':
		opSize = size32
	case 'q':
		opSize = size64
	default:
		return "", sizeNone, false
	}

	if isSuffixedBase(base) {
		return base, opSize, true
	}

	if strings.HasPrefix(base, "cmov") {
		if _, ok := lookupCondCode(base[4:]); ok {
			return base, opSize, true
		}
	}

	return "", sizeNone, false
}

func isSuffixedBase(base string) bool {
	allowed := map[string]bool{
		"mov": true, mnemMovAbs: true, "lea": true, "xchg": true,
		"push": true, "pop": true, "bswap": true,
		"add": true, "adc": true, "sub": true, "sbb": true,
		"and": true, "or": true, "xor": true, "cmp": true, "test": true,
		"inc": true, "dec": true, "neg": true, "not": true,
		"imul": true, "mul": true, "idiv": true, "div": true,
		"shl": true, "sal": true, "shr": true, "sar": true, "rol": true, "ror": true,
		mnemBt: true, mnemBts: true, mnemBtr: true, mnemBtc: true,
		mnemBsf: true, mnemBsr: true, mnemLzcnt: true, mnemTzcnt: true, mnemPopcnt: true,
		"xadd": true, "cmpxchg": true,
		mnemCvtSI2SS: true, mnemCvtSI2SD: true, mnemCvtTTSS2I: true, mnemCvtTTSD2I: true,
		mnemJmp: true, mnemCall: true,
	}

	return allowed[base]
}

func lookupCondCode(suffix string) (byte, bool) {
	const (
		ccO  byte = 0x0
		ccNO byte = 0x1
		ccB  byte = 0x2
		ccAE byte = 0x3
		ccE  byte = 0x4
		ccNE byte = 0x5
		ccBE byte = 0x6
		ccA  byte = 0x7
		ccS  byte = 0x8
		ccNS byte = 0x9
		ccP  byte = 0xA
		ccNP byte = 0xB
		ccL  byte = 0xC
		ccGE byte = 0xD
		ccLE byte = 0xE
		ccG  byte = 0xF
	)

	table := map[string]byte{
		"o": ccO, "no": ccNO,
		"b": ccB, "c": ccB, "nae": ccB,
		"ae": ccAE, "nc": ccAE, "nb": ccAE,
		"e": ccE, "z": ccE,
		"ne": ccNE, "nz": ccNE,
		"be": ccBE, "na": ccBE,
		"a": ccA, "nbe": ccA,
		"s": ccS, "ns": ccNS,
		"p": ccP, "pe": ccP,
		"np": ccNP, "po": ccNP,
		"l": ccL, "nge": ccL,
		"ge": ccGE, "nl": ccGE,
		"le": ccLE, "ng": ccLE,
		"g": ccG, "nle": ccG,
	}

	code, ok := table[suffix]

	return code, ok
}
