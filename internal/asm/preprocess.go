package asm

import (
	"strconv"
	"strings"
)

const (
	maxMacroDepth     = 64
	maxReptCount      = 65536
	maxExpandedTokens = 1_000_000
	macroPasteTail    = 3
)

type macroParam struct {
	name     string
	defValue []token
}

type macroDef struct {
	name   string
	params []macroParam
	body   [][]token
	line   int
}

type condFrame struct {
	parentActive bool
	anyTaken     bool
	curActive    bool
	seenElse     bool
	line         int
}

type preprocessor struct {
	filename     string
	macros       map[string]macroDef
	consts       map[string]int64
	condStack    []condFrame
	out          []token
	macroCounter int
	depth        int
}

func preprocessTokens(filename string, tokens []token) ([]token, error) {
	if !needsPreprocess(tokens) {
		return tokens, nil
	}

	prep := &preprocessor{
		filename:     filename,
		macros:       make(map[string]macroDef),
		consts:       make(map[string]int64),
		condStack:    nil,
		out:          make([]token, 0, len(tokens)),
		macroCounter: 0,
		depth:        0,
	}

	stmts := splitTokenStatements(tokens)

	err := prep.expandStatements(stmts, false)
	if err != nil {
		return nil, err
	}

	if len(prep.condStack) > 0 {
		top := prep.condStack[len(prep.condStack)-1]

		return nil, asmErr(ErrDirective, filename, top.line, "unterminated .if directive")
	}

	eofLine := 1
	if len(tokens) > 0 {
		eofLine = tokens[len(tokens)-1].line
	}

	prep.out = append(prep.out, token{kind: tokEOF, text: "", val: 0, line: eofLine, col: 1})

	return prep.out, nil
}

func needsPreprocess(tokens []token) bool {
	for idx := range tokens {
		tok := tokens[idx]
		if tok.kind != tokIdent || len(tok.text) == 0 || tok.text[0] != '.' {
			continue
		}

		switch strings.ToLower(tok.text) {
		case ".macro", ".endm", ".rept", ".endr", ".if", dirIfDef, dirIfNDef,
			".elseif", ".else", ".endif", ".exitm":
			return true
		}
	}

	return false
}

func splitTokenStatements(tokens []token) [][]token {
	var (
		stmts [][]token
		cur   []token
	)

	for idx := range tokens {
		tok := tokens[idx]
		if tok.kind == tokEOF {
			break
		}

		if tok.kind == tokNewline || tok.kind == tokSemi {
			if len(cur) > 0 {
				stmts = append(stmts, cur)
				cur = nil
			}

			continue
		}

		cur = append(cur, tok)
	}

	if len(cur) > 0 {
		stmts = append(stmts, cur)
	}

	return stmts
}

func (p *preprocessor) isActive() bool {
	if len(p.condStack) == 0 {
		return true
	}

	return p.condStack[len(p.condStack)-1].curActive
}

func (p *preprocessor) expandStatements(stmts [][]token, inMacro bool) error {
	for idx := 0; idx < len(stmts); idx++ {
		stmt := stmts[idx]
		if len(stmt) == 0 {
			continue
		}

		nextIdx, done, handled, err := p.tryExpandDirective(stmts, idx, inMacro)
		if err != nil {
			return err
		}

		if done {
			return nil
		}

		if handled {
			idx = nextIdx

			continue
		}

		if !p.isActive() {
			continue
		}

		err = p.handleActiveStatement(stmt)
		if err != nil {
			return err
		}
	}

	return nil
}

func (p *preprocessor) tryExpandDirective(stmts [][]token, idx int, inMacro bool) (int, bool, bool, error) {
	head := stmts[idx][0]
	if head.kind != tokIdent || !strings.HasPrefix(head.text, ".") {
		return idx, false, false, nil
	}

	dirName := strings.ToLower(head.text)

	handled, err := p.handleCondDirective(dirName, stmts[idx])
	if handled || err != nil {
		return idx, false, true, err
	}

	if !p.isActive() {
		return idx, false, true, nil
	}

	if dirName == ".exitm" {
		if !inMacro {
			return idx, false, true, asmErr(ErrDirective, p.filename, head.line, ".exitm outside .macro")
		}

		return idx, true, true, nil
	}

	nextIdx, blockHandled, err := p.handleBlockDirective(dirName, stmts, idx)

	return nextIdx, false, blockHandled, err
}

func (p *preprocessor) handleCondDirective(dirName string, stmt []token) (bool, error) {
	line := stmt[0].line

	switch dirName {
	case ".if", dirIfDef, dirIfNDef:
		return true, p.pushCond(dirName, stmt[1:], line)
	case ".elseif":
		return true, p.handleElseIf(stmt[1:], line)
	case ".else":
		return true, p.handleElse(line)
	case ".endif":
		return true, p.handleEndIf(line)
	default:
		return false, nil
	}
}

func (p *preprocessor) pushCond(dirName string, args []token, line int) error {
	parentActive := p.isActive()

	cond := false

	if parentActive {
		var err error

		cond, err = p.evalCond(dirName, args, line)
		if err != nil {
			return err
		}
	}

	p.condStack = append(p.condStack, condFrame{
		parentActive: parentActive,
		anyTaken:     cond,
		curActive:    parentActive && cond,
		seenElse:     false,
		line:         line,
	})

	return nil
}

func (p *preprocessor) handleElseIf(args []token, line int) error {
	if len(p.condStack) == 0 {
		return asmErr(ErrDirective, p.filename, line, ".elseif without matching .if")
	}

	top := &p.condStack[len(p.condStack)-1]
	if top.seenElse {
		return asmErr(ErrDirective, p.filename, line, ".elseif after .else")
	}

	if !top.parentActive || top.anyTaken {
		top.curActive = false

		return nil
	}

	cond, err := p.evalCond(".if", args, line)
	if err != nil {
		return err
	}

	top.curActive = cond
	top.anyTaken = cond

	return nil
}

func (p *preprocessor) handleElse(line int) error {
	if len(p.condStack) == 0 {
		return asmErr(ErrDirective, p.filename, line, ".else without matching .if")
	}

	top := &p.condStack[len(p.condStack)-1]
	if top.seenElse {
		return asmErr(ErrDirective, p.filename, line, "duplicate .else directive")
	}

	top.seenElse = true
	top.curActive = top.parentActive && !top.anyTaken
	top.anyTaken = true

	return nil
}

func (p *preprocessor) handleEndIf(line int) error {
	if len(p.condStack) == 0 {
		return asmErr(ErrDirective, p.filename, line, ".endif without matching .if")
	}

	p.condStack = p.condStack[:len(p.condStack)-1]

	return nil
}

func (p *preprocessor) evalCond(dirName string, args []token, line int) (bool, error) {
	if dirName == dirIfDef || dirName == dirIfNDef {
		if len(args) != opCountOne || args[0].kind != tokIdent {
			return false, asmErr(ErrDirective, p.filename, line, "%s expects a symbol name", dirName)
		}

		_, ok := p.consts[args[0].text]
		if dirName == dirIfNDef {
			return !ok, nil
		}

		return ok, nil
	}

	val, err := p.evalConstTokens(args, line, dirName)
	if err != nil {
		return false, err
	}

	return val != 0, nil
}

func (p *preprocessor) handleBlockDirective(dirName string, stmts [][]token, idx int) (int, bool, error) {
	switch dirName {
	case ".macro":
		nextIdx, err := p.defineMacro(stmts, idx)

		return nextIdx, true, err
	case ".endm":
		return idx, true, asmErr(ErrDirective, p.filename, stmts[idx][0].line, ".endm without matching .macro")
	case ".rept":
		nextIdx, err := p.expandRept(stmts, idx)

		return nextIdx, true, err
	case ".endr":
		return idx, true, asmErr(ErrDirective, p.filename, stmts[idx][0].line, ".endr without matching .rept")
	default:
		return idx, false, nil
	}
}

func (p *preprocessor) defineMacro(stmts [][]token, startIdx int) (int, error) {
	header := stmts[startIdx]
	line := header[0].line

	if len(header) < opCountTwo || header[1].kind != tokIdent {
		return startIdx, asmErr(ErrDirective, p.filename, line, ".macro requires a macro name")
	}

	macroName := strings.ToLower(header[1].text)

	params, err := p.parseMacroParams(header[2:], line)
	if err != nil {
		return startIdx, err
	}

	body, endIdx, err := collectBlock(stmts, startIdx, ".macro", ".endm", p.filename, line)
	if err != nil {
		return startIdx, err
	}

	p.macros[macroName] = macroDef{
		name:   macroName,
		params: params,
		body:   body,
		line:   line,
	}

	return endIdx, nil
}

func (p *preprocessor) parseMacroParams(toks []token, line int) ([]macroParam, error) {
	var params []macroParam

	idx := 0
	for idx < len(toks) {
		if toks[idx].kind == tokComma {
			idx++

			continue
		}

		if toks[idx].kind != tokIdent {
			return nil, asmErr(ErrDirective, p.filename, line, "expected macro parameter name, got %q", toks[idx].text)
		}

		paramName := toks[idx].text
		idx++

		var defVal []token

		if idx < len(toks) && toks[idx].kind == tokEqual {
			idx++

			start := idx

			for idx < len(toks) && toks[idx].kind != tokComma {
				idx++
			}

			defVal = toks[start:idx]
		}

		params = append(params, macroParam{name: paramName, defValue: defVal})
	}

	return params, nil
}

func (p *preprocessor) expandRept(stmts [][]token, startIdx int) (int, error) {
	header := stmts[startIdx]
	line := header[0].line

	count, err := p.evalConstTokens(header[1:], line, ".rept")
	if err != nil {
		return startIdx, err
	}

	if count < 0 || count > maxReptCount {
		return startIdx, asmErr(ErrDirective, p.filename, line, ".rept count %d out of range [0..%d]", count, maxReptCount)
	}

	body, endIdx, err := collectBlock(stmts, startIdx, ".rept", ".endr", p.filename, line)
	if err != nil {
		return startIdx, err
	}

	for range count {
		expErr := p.expandStatements(body, false)
		if expErr != nil {
			return endIdx, expErr
		}
	}

	return endIdx, nil
}

func collectBlock(
	stmts [][]token,
	startIdx int,
	openDir, closeDir, filename string,
	startLine int,
) ([][]token, int, error) {
	depth := 1

	var body [][]token

	for idx := startIdx + 1; idx < len(stmts); idx++ {
		stmt := stmts[idx]
		if len(stmt) > 0 && stmt[0].kind == tokIdent {
			switch strings.ToLower(stmt[0].text) {
			case openDir:
				depth++
			case closeDir:
				depth--
				if depth == 0 {
					return body, idx, nil
				}
			}
		}

		body = append(body, stmt)
	}

	return nil, startIdx, asmErr(
		ErrDirective, filename, startLine, "unterminated %s block (missing %s)", openDir, closeDir,
	)
}

func (p *preprocessor) handleActiveStatement(stmt []token) error {
	p.tryTrackConstDef(stmt)

	if def, ok := p.matchMacroCall(stmt); ok {
		return p.invokeMacro(def, stmt[1:], stmt[0].line)
	}

	return p.emitTokens(stmt)
}

func (p *preprocessor) tryTrackConstDef(stmt []token) {
	if len(stmt) >= opCountThree && stmt[0].kind == tokIdent && stmt[1].kind == tokEqual {
		val, err := p.evalConstTokens(stmt[2:], stmt[0].line, "=")
		if err == nil {
			p.consts[stmt[0].text] = val
		}

		return
	}

	if !isEquStmtHeader(stmt) {
		return
	}

	dir := strings.ToLower(stmt[0].text)

	val, err := p.evalConstTokens(stmt[3:], stmt[0].line, dir)
	if err == nil {
		p.consts[stmt[1].text] = val
	}
}

func isEquStmtHeader(stmt []token) bool {
	const minEquTokens = 4
	if len(stmt) < minEquTokens {
		return false
	}

	if stmt[0].kind != tokIdent || stmt[1].kind != tokIdent || stmt[2].kind != tokComma {
		return false
	}

	dir := strings.ToLower(stmt[0].text)

	return dir == dirEqu || dir == dirSet
}

func (p *preprocessor) matchMacroCall(stmt []token) (macroDef, bool) {
	if len(stmt) == 0 || stmt[0].kind != tokIdent {
		return macroDef{name: "", params: nil, body: nil, line: 0}, false
	}

	if len(stmt) > 1 && (stmt[1].kind == tokColon || stmt[1].kind == tokEqual) {
		return macroDef{name: "", params: nil, body: nil, line: 0}, false
	}

	def, ok := p.macros[strings.ToLower(stmt[0].text)]

	return def, ok
}

func (p *preprocessor) invokeMacro(def macroDef, rawArgs []token, callLine int) error {
	if p.depth >= maxMacroDepth {
		return asmErr(
			ErrDirective, p.filename, callLine,
			"macro %q exceeded maximum nesting depth %d", def.name, maxMacroDepth,
		)
	}

	argSlices := splitMacroArgs(rawArgs, len(def.params))
	if len(argSlices) > len(def.params) {
		return asmErr(
			ErrDirective, p.filename, callLine,
			"macro %q expects at most %d arguments, got %d", def.name, len(def.params), len(argSlices),
		)
	}

	bindings := make(map[string][]token, len(def.params))

	for idx, param := range def.params {
		if idx < len(argSlices) && len(argSlices[idx]) > 0 {
			bindings[param.name] = argSlices[idx]
		} else {
			bindings[param.name] = param.defValue
		}
	}

	p.macroCounter++
	counterStr := strconv.Itoa(p.macroCounter)

	expanded := make([][]token, 0, len(def.body))
	for _, bodyStmt := range def.body {
		expanded = append(expanded, substituteMacroStmt(bodyStmt, bindings, counterStr, callLine))
	}

	p.depth++
	err := p.expandStatements(expanded, true)
	p.depth--

	return err
}

func splitMacroArgs(rawArgs []token, paramCount int) [][]token {
	if len(rawArgs) == 0 {
		return nil
	}

	if !hasTopLevelComma(rawArgs) && paramCount > 1 && len(rawArgs) == paramCount {
		args := make([][]token, len(rawArgs))
		for idx := range rawArgs {
			args[idx] = rawArgs[idx : idx+1]
		}

		return args
	}

	return splitByTopLevelComma(rawArgs)
}

func hasTopLevelComma(toks []token) bool {
	depth := 0

	for idx := range toks {
		kind := toks[idx].kind
		depth = updateParenDepth(depth, kind)

		if kind == tokComma && depth == 0 {
			return true
		}
	}

	return false
}

func splitByTopLevelComma(toks []token) [][]token {
	var (
		args [][]token
		cur  []token
	)

	depth := 0

	for idx := range toks {
		tok := toks[idx]
		depth = updateParenDepth(depth, tok.kind)

		if tok.kind == tokComma && depth == 0 {
			args = append(args, cur)
			cur = nil

			continue
		}

		cur = append(cur, tok)
	}

	args = append(args, cur)

	return args
}

func updateParenDepth(depth int, kind tokenKind) int {
	if kind == tokLParen || kind == tokLBracket {
		return depth + 1
	}

	if (kind == tokRParen || kind == tokRBracket) && depth > 0 {
		return depth - 1
	}

	return depth
}

func substituteMacroStmt(stmt []token, bindings map[string][]token, counterStr string, callLine int) []token {
	out := make([]token, 0, len(stmt))
	pasteNext := false

	for idx := 0; idx < len(stmt); idx++ {
		if stmt[idx].kind == tokBackslash && idx+1 < len(stmt) {
			nextOut, nextIdx, nextPaste, handled := trySubstBackslash(
				stmt, idx, out, bindings, counterStr, callLine, pasteNext,
			)
			if handled {
				out = nextOut
				idx = nextIdx
				pasteNext = nextPaste

				continue
			}
		}

		tok := stmt[idx]
		tok.line = callLine

		if pasteNext {
			out = appendMacroSubst(out, []token{tok}, true)
			pasteNext = false
		} else {
			out = append(out, tok)
		}
	}

	return out
}

func trySubstBackslash(
	stmt []token,
	idx int,
	out []token,
	bindings map[string][]token,
	counterStr string,
	callLine int,
	pasteNext bool,
) ([]token, int, bool, bool) {
	tok := stmt[idx]
	next := stmt[idx+1]

	if next.kind == tokLParen && idx+2 < len(stmt) && stmt[idx+2].kind == tokRParen {
		return out, idx + opCountTwo, true, true
	}

	if next.kind == tokAt {
		adj := isAdjacentToken(stmt, idx)
		counterTok := token{kind: tokIdent, text: counterStr, val: 0, line: callLine, col: tok.col}

		return appendMacroSubst(out, []token{counterTok}, adj || pasteNext), idx + 1, false, true
	}

	if next.kind == tokIdent {
		if val, ok := bindings[next.text]; ok {
			adj := isAdjacentToken(stmt, idx)

			return appendMacroSubst(out, val, adj || pasteNext), idx + 1, false, true
		}
	}

	return out, idx, pasteNext, false
}

func isAdjacentToken(stmt []token, bsIdx int) bool {
	if bsIdx == 0 {
		return false
	}

	prev := stmt[bsIdx-1]
	cur := stmt[bsIdx]

	return prev.line == cur.line && prev.col+len(prev.text) == cur.col
}

func appendMacroSubst(out, repl []token, paste bool) []token {
	if len(repl) == 0 {
		return out
	}

	if paste && len(out) > 0 {
		last := out[len(out)-1]
		first := repl[0]

		if canPasteTokens(last, first) {
			out[len(out)-1] = token{
				kind: tokIdent,
				text: last.text + first.text,
				val:  0,
				line: last.line,
				col:  last.col,
			}

			return append(out, repl[1:]...)
		}
	}

	return append(out, repl...)
}

func canPasteTokens(left, right token) bool {
	leftOK := left.kind == tokIdent || left.kind == tokInt
	rightOK := right.kind == tokIdent || right.kind == tokInt

	return leftOK && rightOK && left.text != "" && right.text != ""
}

func (p *preprocessor) evalConstTokens(toks []token, line int, ctxName string) (int64, error) {
	if len(toks) == 0 {
		return 0, asmErr(ErrDirective, p.filename, line, "%s requires a constant expression", ctxName)
	}

	withEOF := make([]token, len(toks)+1)
	copy(withEOF, toks)
	withEOF[len(toks)] = token{kind: tokEOF, text: "", val: 0, line: line, col: 1}

	par := &parser{
		filename: p.filename,
		tokens:   withEOF,
		pos:      0,
		syntax:   syntaxATT,
	}

	expr, err := par.parseExpr()
	if err != nil {
		return 0, err
	}

	if par.peek().kind != tokEOF {
		return 0, asmErr(ErrDirective, p.filename, line, "unexpected token %q in %s expression", par.peek().text, ctxName)
	}

	ctx := evalContext{
		filename: p.filename,
		secIdx:   secIdxUndef,
		dot:      0,
		stmtIdx:  0,
		lookupSym: func(name string) (symLocation, bool) {
			if val, ok := p.consts[name]; ok {
				return symLocation{secIdx: secIdxUndef, offset: 0, isConst: true, constV: val, defined: false}, true
			}

			return emptySymLocation(), false
		},
		lookupNumLabel: nil,
	}

	res, err := evalExpr(expr, ctx)
	if err != nil {
		return 0, err
	}

	if !res.isConst() {
		return 0, asmErr(ErrDirective, p.filename, line, "%s expression must be a known constant", ctxName)
	}

	return res.val, nil
}

func (p *preprocessor) emitTokens(stmt []token) error {
	if len(p.out)+len(stmt)+1 > maxExpandedTokens {
		return asmErr(
			ErrDirective, p.filename, stmt[0].line,
			"macro/repeat expansion exceeded %d token limit", maxExpandedTokens,
		)
	}

	p.out = append(p.out, stmt...)
	p.out = append(p.out, token{kind: tokNewline, text: "\n", val: 0, line: stmt[len(stmt)-1].line, col: 1})

	return nil
}
