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
		filename: p.filename, secIdx: secIdxUndef, dot: 0, stmtIdx: 0, lookupSym: nil, lookupNumLabel: nil,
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
	continuations := [...]tokenKind{
		tokPlus, tokMinus, tokStar, tokSlash, tokPercent,
		tokLShift, tokRShift, tokAmp, tokPipe, tokCaret,
	}

	for idx := range continuations {
		if continuations[idx] == kind {
			return true
		}
	}

	return false
}

func (p *parser) parseIntelSizePrefix() uint8 {
	if p.peek().kind != tokIdent {
		return sizeNone
	}

	sizeHint, ok := lookupIntelSizeHint(strings.ToLower(p.peek().text))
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

func lookupIntelSizeHint(name string) (uint8, bool) {
	switch name {
	case "byte":
		return size8, true
	case "word":
		return size16, true
	case "dword":
		return size32, true
	case "qword":
		return size64, true
	case "xmmword", "oword":
		return size128, true
	case "ymmword":
		return size256, true
	default:
		return sizeNone, false
	}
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
	switch raw {
	case "retq":
		return mnemRet, true
	case "cltd":
		return mnemCdq, true
	case "cqto":
		return mnemCqo, true
	case "cltq":
		return mnemCdqe, true
	case "cwtl":
		return mnemCwde, true
	case "cbtw":
		return mnemCbw, true
	case "cwtd":
		return mnemCwd, true
	default:
		return "", false
	}
}

func lookupExtendMnemonic(raw string) (string, uint8, uint8, bool) {
	type extEntry struct {
		raw string
		dst uint8
		src uint8
	}

	entries := [...]extEntry{
		{raw: "movzbw", dst: size16, src: size8}, {raw: "movzbl", dst: size32, src: size8},
		{raw: "movzbq", dst: size64, src: size8}, {raw: "movzwl", dst: size32, src: size16},
		{raw: "movzwq", dst: size64, src: size16}, {raw: "movsbw", dst: size16, src: size8},
		{raw: "movsbl", dst: size32, src: size8}, {raw: "movsbq", dst: size64, src: size8},
		{raw: "movswl", dst: size32, src: size16}, {raw: "movswq", dst: size64, src: size16},
		{raw: "movslq", dst: size64, src: size32},
	}

	for idx := range entries {
		if entries[idx].raw != raw {
			continue
		}

		if strings.HasPrefix(raw, "movz") {
			return mnemMovZX, entries[idx].dst, entries[idx].src, true
		}

		if raw == "movslq" {
			return mnemMovSXD, entries[idx].dst, entries[idx].src, true
		}

		return mnemMovSX, entries[idx].dst, entries[idx].src, true
	}

	return "", sizeNone, sizeNone, false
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

	return isUnsuffixedCore(raw) || isUnsuffixedSIMD(raw)
}

func isUnsuffixedCore(raw string) bool {
	switch raw {
	case "nop", mnemRet, "ud2", "int3", "syscall",
		"hlt", "pause", "cpuid", "rdtsc", mnemEndbr64, mnemEndbr32,
		"lfence", "sfence", "mfence",
		"cld", "std", "clc", "stc", "cmc",
		mnemCbw, mnemCwde, mnemCdqe, mnemCwd, mnemCdq, mnemCqo,
		"movsb", "movsw", "movsl", mnemMovSD, "movsq",
		"stosb", "stosw", "stosl", "stosd", "stosq",
		"scasb", "scasw", "scasl", "scasd", "scasq",
		"cmpsb", "cmpsw", "cmpsl", "cmpsd", "cmpsq",
		mnemMovZX, mnemMovSX, mnemMovSXD, mnemMovAbs:
		return true
	default:
		return false
	}
}

func isUnsuffixedSIMD(raw string) bool {
	switch raw {
	case "movd", mnemMovQ, "movss",
		"movaps", "movups", "movapd", "movupd", "movdqa", "movdqu",
		"addss", "addsd", "subss", "subsd", "mulss", "mulsd", "divss", "divsd",
		"sqrtss", "sqrtsd", "ucomiss", "ucomisd",
		"pxor", "por", "pand", "xorps", "xorpd",
		mnemCvtSI2SS, mnemCvtSI2SD, mnemCvtTTSS2I, mnemCvtTTSD2I, "cvtss2sd", "cvtsd2ss",
		"pminsd", "pmaxsd", "pminud", "pmaxud", "pmulld", "roundss", "roundsd",
		"pcmpestri", "pcmpestrm", "pcmpistri", "pcmpistrm",
		"vzeroupper", "vzeroall",
		"vmovdqu", "vmovdqa", "vmovaps", "vmovups", "vmovapd", "vmovupd",
		"vpaddb", "vpaddw", "vpaddd", "vpaddq", "vpsubb", "vpsubw", "vpsubd", "vpsubq",
		"vpmulld", "vpminsd", "vpmaxsd", "vpand", "vpor", "vpxor",
		"vaddps", "vaddpd", "vsubps", "vsubpd", "vmulps", "vmulpd", "vdivps", "vdivpd",
		"vxorps", "vxorpd", "vaddss", "vaddsd", "vsubss", "vsubsd", "vmulss", "vmulsd", "vdivss", "vdivsd":
		return true
	default:
		return false
	}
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
	switch base {
	case "mov", mnemMovAbs, "lea", "xchg",
		"push", "pop", "bswap",
		"add", "adc", "sub", "sbb",
		"and", "or", "xor", "cmp", "test",
		"inc", "dec", "neg", "not",
		"imul", "mul", "idiv", "div",
		"shl", "sal", "shr", "sar", "rol", "ror",
		mnemBt, mnemBts, mnemBtr, mnemBtc,
		mnemBsf, mnemBsr, mnemLzcnt, mnemTzcnt, mnemPopcnt, mnemCrc32,
		"xadd", "cmpxchg",
		mnemCvtSI2SS, mnemCvtSI2SD, mnemCvtTTSS2I, mnemCvtTTSD2I,
		mnemJmp, mnemCall,
		"bzhi", "pdep", "pext", "rorx", "sarx", "shlx", "shrx", "mulx":
		return true
	default:
		return false
	}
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

	type ccEntry struct {
		name string
		code byte
	}

	entries := [...]ccEntry{
		{name: "o", code: ccO}, {name: "no", code: ccNO},
		{name: "b", code: ccB}, {name: "c", code: ccB}, {name: "nae", code: ccB},
		{name: "ae", code: ccAE}, {name: "nc", code: ccAE}, {name: "nb", code: ccAE},
		{name: "e", code: ccE}, {name: "z", code: ccE},
		{name: "ne", code: ccNE}, {name: "nz", code: ccNE},
		{name: "be", code: ccBE}, {name: "na", code: ccBE},
		{name: "a", code: ccA}, {name: "nbe", code: ccA},
		{name: "s", code: ccS}, {name: "ns", code: ccNS},
		{name: "p", code: ccP}, {name: "pe", code: ccP},
		{name: "np", code: ccNP}, {name: "po", code: ccNP},
		{name: "l", code: ccL}, {name: "nge", code: ccL},
		{name: "ge", code: ccGE}, {name: "nl", code: ccGE},
		{name: "le", code: ccLE}, {name: "ng", code: ccLE},
		{name: "g", code: ccG}, {name: "nle", code: ccG},
	}

	for idx := range entries {
		if entries[idx].name == suffix {
			return entries[idx].code, true
		}
	}

	return 0, false
}
