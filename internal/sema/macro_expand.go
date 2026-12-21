package sema

import (
	"fmt"
	"maps"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

type macroValKind uint8

const (
	mvInvalid macroValKind = iota
	mvExpr
	mvStmt
	mvDecl
	mvIdent
	mvBlock
	mvStmtList
	mvArgList
	mvNamedArg
	mvString
	mvInt
	mvBool
	mvByte
)

type macroNamedArg struct {
	label string
	expr  ast.Expr
	span  source.Span
}

type macroVal struct {
	kind      macroValKind
	expr      ast.Expr
	stmts     []ast.Stmt
	decl      ast.Decl
	ident     ast.Ident
	block     *ast.BlockStmt
	argList   []macroNamedArg
	namedArg  macroNamedArg
	strVal    string
	intVal    int64
	boolVal   bool
	byteVal   byte
	isUserArg bool
}

func astBase(span source.Span) ast.Base {
	return ast.Base{NodeSpan: span, CST: nil}
}

func mvInvalidVal() macroVal {
	return macroVal{
		kind:      mvInvalid,
		expr:      nil,
		stmts:     nil,
		decl:      nil,
		ident:     ast.Ident{Name: "", Span: zeroSpan()},
		block:     nil,
		argList:   nil,
		namedArg:  macroNamedArg{label: "", expr: nil, span: zeroSpan()},
		strVal:    "",
		intVal:    0,
		boolVal:   false,
		byteVal:   0,
		isUserArg: false,
	}
}

func mvExprVal(expr ast.Expr, isUserArg bool) macroVal {
	val := mvInvalidVal()
	val.kind = mvExpr
	val.expr = expr
	val.isUserArg = isUserArg

	return val
}

func mvStmtVal(stmts []ast.Stmt) macroVal {
	val := mvInvalidVal()
	val.kind = mvStmt
	val.stmts = stmts

	return val
}

func mvStmtListVal(stmts []ast.Stmt) macroVal {
	val := mvInvalidVal()
	val.kind = mvStmtList
	val.stmts = stmts

	return val
}

func mvDeclVal(decl ast.Decl) macroVal {
	val := mvInvalidVal()
	val.kind = mvDecl
	val.decl = decl

	return val
}

func mvIdentVal(ident ast.Ident) macroVal {
	val := mvInvalidVal()
	val.kind = mvIdent
	val.ident = ident

	return val
}

func mvBlockVal(block *ast.BlockStmt, isUserArg bool) macroVal {
	val := mvInvalidVal()
	val.kind = mvBlock
	val.block = block
	val.isUserArg = isUserArg

	return val
}

func mvArgListVal(args []macroNamedArg) macroVal {
	val := mvInvalidVal()
	val.kind = mvArgList
	val.argList = args

	return val
}

func mvNamedArgVal(named macroNamedArg) macroVal {
	val := mvInvalidVal()
	val.kind = mvNamedArg
	val.namedArg = named

	return val
}

func (state *analyzer) nextHygieneName(base string) string {
	state.macroHygieneID++

	return fmt.Sprintf("__hyg_%d_%s", state.macroHygieneID, base)
}

func (state *analyzer) expandModuleMacros(mod *Module) {
	if mod == nil || mod.AST == nil {
		return
	}

	state.registerModuleMacros(mod)

	expandedDecls := make([]ast.Decl, 0, len(mod.AST.Decls))

	for _, decl := range mod.AST.Decls {
		if _, isMacro := decl.(*ast.MacroDecl); isMacro {
			continue
		}

		if callDecl, ok := decl.(*ast.MacroCallDecl); ok {
			if callDecl.Call != nil {
				expanded := state.expandMacroAsDecls(mod, callDecl.Call)
				expandedDecls = append(expandedDecls, expanded...)
			}

			continue
		}

		state.expandMacrosInDecl(mod, decl)
		expandedDecls = append(expandedDecls, decl)
	}

	mod.AST.Decls = expandedDecls
}

func (state *analyzer) registerModuleMacros(mod *Module) {
	if state.macros[mod.ID] == nil {
		state.macros[mod.ID] = make(map[string]*ast.MacroDecl)
	}

	for _, decl := range mod.AST.Decls {
		if mDecl, ok := decl.(*ast.MacroDecl); ok && mDecl.Name.IsValid() {
			state.macros[mod.ID][mDecl.Name.Name] = mDecl
		}
	}
}

func (state *analyzer) expandMacrosInDecl(mod *Module, decl ast.Decl) {
	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		if typed.Body != nil {
			state.expandMacrosInBlock(mod, typed.Body)
		}
	case *ast.ImplementDecl:
		state.expandMacrosInMethods(mod, typed.Methods)
	case *ast.TraitDecl:
		state.expandMacrosInMethods(mod, typed.Methods)
	case *ast.VarDecl:
		typed.Init = state.expandMacrosInExpr(mod, typed.Init)
	case *ast.ConstDecl:
		typed.Init = state.expandMacrosInExpr(mod, typed.Init)
	default:
		state.expandMacrosInStaticDecl(mod, decl)
	}
}

func (state *analyzer) expandMacrosInStaticDecl(mod *Module, decl ast.Decl) {
	switch typed := decl.(type) {
	case *ast.StaticIfDecl:
		state.expandMacrosInStaticIf(mod, typed)
	case *ast.StaticSwitchDecl:
		state.expandMacrosInStaticSwitch(mod, typed)
	case *ast.StaticForDecl:
		typed.Iter = state.expandMacrosInExpr(mod, typed.Iter)
		for _, inner := range typed.Body {
			state.expandMacrosInDecl(mod, inner)
		}
	}
}

func (state *analyzer) expandMacrosInMethods(mod *Module, methods []*ast.FunctionDecl) {
	for _, method := range methods {
		if method.Body != nil {
			state.expandMacrosInBlock(mod, method.Body)
		}
	}
}

func (state *analyzer) expandMacrosInStaticIf(mod *Module, decl *ast.StaticIfDecl) {
	decl.Cond = state.expandMacrosInExpr(mod, decl.Cond)

	for _, inner := range decl.Then {
		state.expandMacrosInDecl(mod, inner)
	}

	if decl.ElseIf != nil {
		state.expandMacrosInDecl(mod, decl.ElseIf)
	}

	for _, inner := range decl.Else {
		state.expandMacrosInDecl(mod, inner)
	}
}

func (state *analyzer) expandMacrosInStaticSwitch(mod *Module, decl *ast.StaticSwitchDecl) {
	decl.Target = state.expandMacrosInExpr(mod, decl.Target)

	for _, arm := range decl.Cases {
		for _, inner := range arm.Decls {
			state.expandMacrosInDecl(mod, inner)
		}
	}
}

func (state *analyzer) expandMacrosInBlock(mod *Module, block *ast.BlockStmt) {
	if block == nil {
		return
	}

	nextStmts := make([]ast.Stmt, 0, len(block.Stmts))

	for _, stmt := range block.Stmts {
		if exprStmt, ok := stmt.(*ast.ExprStmt); ok {
			if macroCall, isMacro := exprStmt.Expr.(*ast.MacroCallExpr); isMacro {
				expanded := state.expandMacroAsStmts(mod, macroCall)
				nextStmts = append(nextStmts, expanded...)

				continue
			}
		}

		state.expandMacrosInStmt(mod, stmt)
		nextStmts = append(nextStmts, stmt)
	}

	block.Stmts = nextStmts
}

func (state *analyzer) expandMacrosInStmt(mod *Module, stmt ast.Stmt) {
	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		state.expandMacrosInBlock(mod, typed)
	case *ast.VarDecl:
		typed.Init = state.expandMacrosInExpr(mod, typed.Init)
	case *ast.ConstDecl:
		typed.Init = state.expandMacrosInExpr(mod, typed.Init)
	case *ast.ReturnStmt:
		typed.Value = state.expandMacrosInExpr(mod, typed.Value)
	case *ast.AssignStmt:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
		typed.Value = state.expandMacrosInExpr(mod, typed.Value)
	case *ast.IncDecStmt:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
	case *ast.ExprStmt:
		typed.Expr = state.expandMacrosInExpr(mod, typed.Expr)
	default:
		state.expandMacrosInControlStmt(mod, stmt)
	}
}

func (state *analyzer) expandMacrosInControlStmt(mod *Module, stmt ast.Stmt) {
	switch typed := stmt.(type) {
	case *ast.IfStmt:
		typed.Cond = state.expandMacrosInExpr(mod, typed.Cond)
		state.expandMacrosInBlock(mod, typed.Then)
		state.expandMacrosInStmt(mod, typed.Else)
	case *ast.ForStmt:
		state.expandMacrosInStmt(mod, typed.Init)
		typed.Cond = state.expandMacrosInExpr(mod, typed.Cond)
		state.expandMacrosInStmt(mod, typed.Post)
		state.expandMacrosInBlock(mod, typed.Body)
	case *ast.ForInStmt:
		typed.Iter = state.expandMacrosInExpr(mod, typed.Iter)
		state.expandMacrosInBlock(mod, typed.Body)
	case *ast.WhileLetStmt:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
		state.expandMacrosInBlock(mod, typed.Body)
	case *ast.DeferStmt:
		state.expandMacrosInStmt(mod, typed.Body)
	case *ast.BreakStmt:
		typed.Value = state.expandMacrosInExpr(mod, typed.Value)
	case *ast.SwitchStmt:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)

		for _, arm := range typed.Cases {
			arm.Guard = state.expandMacrosInExpr(mod, arm.Guard)
			block := &ast.BlockStmt{Base: arm.Base, Stmts: arm.Stmts}
			state.expandMacrosInBlock(mod, block)
			arm.Stmts = block.Stmts
		}
	default:
		state.expandMacrosInStaticStmt(mod, stmt)
	}
}

func (state *analyzer) expandMacrosInStaticStmt(mod *Module, stmt ast.Stmt) {
	switch typed := stmt.(type) {
	case *ast.StaticIfStmt:
		typed.Cond = state.expandMacrosInExpr(mod, typed.Cond)
		state.expandMacrosInBlock(mod, typed.Then)

		if typed.ElseIf != nil {
			state.expandMacrosInStaticStmt(mod, typed.ElseIf)
		}

		state.expandMacrosInBlock(mod, typed.Else)
	case *ast.StaticForStmt:
		typed.Iter = state.expandMacrosInExpr(mod, typed.Iter)
		state.expandMacrosInBlock(mod, typed.Body)
	case *ast.StaticSwitchStmt:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)

		for _, arm := range typed.Cases {
			arm.Guard = state.expandMacrosInExpr(mod, arm.Guard)
			block := &ast.BlockStmt{Base: arm.Base, Stmts: arm.Stmts}
			state.expandMacrosInBlock(mod, block)
			arm.Stmts = block.Stmts
		}
	}
}

func (state *analyzer) expandMacrosInExpr(mod *Module, expr ast.Expr) ast.Expr {
	if expr == nil {
		return nil
	}

	switch typed := expr.(type) {
	case *ast.MacroCallExpr:
		return state.expandMacroAsExpr(mod, typed)
	case *ast.ParenExpr:
		typed.Expr = state.expandMacrosInExpr(mod, typed.Expr)
	case *ast.UnaryExpr:
		typed.Operand = state.expandMacrosInExpr(mod, typed.Operand)
	case *ast.BinaryExpr:
		typed.Left = state.expandMacrosInExpr(mod, typed.Left)
		typed.Right = state.expandMacrosInExpr(mod, typed.Right)
	case *ast.SelectorExpr:
		typed.BaseExpr = state.expandMacrosInExpr(mod, typed.BaseExpr)
	case *ast.DerefExpr:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
	case *ast.TryExpr:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
	default:
		state.expandMacrosInCompoundExpr(mod, expr)
	}

	return expr
}

func (state *analyzer) expandMacrosInCompoundExpr(mod *Module, expr ast.Expr) {
	switch typed := expr.(type) {
	case *ast.IndexExpr:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
		typed.Index = state.expandMacrosInExpr(mod, typed.Index)
	case *ast.SliceExpr:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
		typed.Low = state.expandMacrosInExpr(mod, typed.Low)
		typed.High = state.expandMacrosInExpr(mod, typed.High)
	case *ast.CallExpr:
		typed.Callee = state.expandMacrosInExpr(mod, typed.Callee)
		for _, arg := range typed.Args {
			arg.Value = state.expandMacrosInExpr(mod, arg.Value)
		}
	case *ast.ArrayLitExpr:
		for idx, elem := range typed.Elems {
			typed.Elems[idx] = state.expandMacrosInExpr(mod, elem)
		}
	case *ast.FuncLitExpr:
		state.expandMacrosInBlock(mod, typed.Body)
	default:
		state.expandMacrosInControlExpr(mod, expr)
	}
}

func (state *analyzer) expandMacrosInControlExpr(mod *Module, expr ast.Expr) {
	switch typed := expr.(type) {
	case *ast.SwitchExpr:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
		for _, arm := range typed.Cases {
			arm.Guard = state.expandMacrosInExpr(mod, arm.Guard)
			arm.Value = state.expandMacrosInExpr(mod, arm.Value)
		}
	case *ast.IfExpr:
		typed.Cond = state.expandMacrosInExpr(mod, typed.Cond)
		typed.Then = state.expandMacrosInExpr(mod, typed.Then)
		typed.Else = state.expandMacrosInExpr(mod, typed.Else)
	case *ast.LabeledBlockExpr:
		state.expandMacrosInBlock(mod, typed.Body)
		typed.TailExpr = state.expandMacrosInExpr(mod, typed.TailExpr)
	case *ast.IsExpr:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
		typed.Guard = state.expandMacrosInExpr(mod, typed.Guard)
	case *ast.LoopExpr:
		if typed.Loop != nil {
			state.expandMacrosInControlStmt(mod, typed.Loop)
		}
	default:
		state.expandMacrosInValueExpr(mod, expr)
	}
}

func (state *analyzer) expandMacrosInValueExpr(mod *Module, expr ast.Expr) {
	switch typed := expr.(type) {
	case *ast.TupleExpr:
		for idx, elem := range typed.Elems {
			typed.Elems[idx] = state.expandMacrosInExpr(mod, elem)
		}
	case *ast.RangeExpr:
		typed.Start = state.expandMacrosInExpr(mod, typed.Start)
		typed.End = state.expandMacrosInExpr(mod, typed.End)
	case *ast.TypeInstExpr:
		typed.Target = state.expandMacrosInExpr(mod, typed.Target)
	}
}

func (state *analyzer) resolveMacroDecl(mod *Module, call *ast.MacroCallExpr) (*ast.MacroDecl, *Module, bool) {
	switch callee := call.Callee.(type) {
	case *ast.IdentExpr:
		if mDecl, ok := state.macros[mod.ID][callee.Name]; ok {
			return mDecl, mod, true
		}
	case *ast.SelectorExpr:
		mDecl, targetMod, found, reported := state.resolveQualifiedMacroDecl(mod, callee)
		if found || reported {
			return mDecl, targetMod, found
		}
	}

	state.reportError(
		diagCodeUndefinedSymbol,
		"undefined macro invocation",
		"macro not found in this scope",
		"",
		call.Callee.Span(),
	)

	return nil, nil, false
}

func (state *analyzer) resolveQualifiedMacroDecl(
	mod *Module,
	callee *ast.SelectorExpr,
) (*ast.MacroDecl, *Module, bool, bool) {
	baseIdent, ok := callee.BaseExpr.(*ast.IdentExpr)
	if !ok {
		return nil, nil, false, false
	}

	targetMod := state.findImportedModuleByAlias(mod, baseIdent.Name)
	if targetMod == nil {
		return nil, nil, false, false
	}

	if mod.UsedImportAliases != nil {
		mod.UsedImportAliases[baseIdent.Name] = true
	}

	mDecl, exists := state.macros[targetMod.ID][callee.Member.Name]
	if !exists {
		return nil, nil, false, false
	}

	if targetMod.ID != mod.ID && !mDecl.Public {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("macro `%s.%s` is private", targetMod.Path, callee.Member.Name),
			"not marked `public`",
			"",
			callee.Member.Span,
		)

		return nil, nil, false, true
	}

	return mDecl, targetMod, true, true
}

type macroExpansionResult struct {
	val         macroVal
	prelude     []ast.Stmt
	exprBinders []macroExprBinder
}

func emptyMacroExpansionResult() macroExpansionResult {
	return macroExpansionResult{
		val:         mvInvalidVal(),
		prelude:     nil,
		exprBinders: nil,
	}
}

type macroExprBinder struct {
	name string
	expr ast.Expr
	span source.Span
}

type macroCallBindState struct {
	asDecl      bool
	asExpr      bool
	env         map[string]macroVal
	prelude     []ast.Stmt
	exprBinders []macroExprBinder
	argIdx      int
}

const maxMacroExpandDepth = 64

func (state *analyzer) runMacroInvocation(
	callerMod *Module,
	call *ast.MacroCallExpr,
	asDecl bool,
	asExpr bool,
) (macroExpansionResult, bool) {
	if !state.checkMacroDepth(call) {
		return emptyMacroExpansionResult(), false
	}

	mDecl, defMod, resolved := state.resolveMacroDecl(callerMod, call)
	if !resolved {
		return emptyMacroExpansionResult(), false
	}

	state.macroDepth++
	defer func() {
		state.macroDepth--
	}()

	state.expandMacroCallInputs(callerMod, call)

	bindState := &macroCallBindState{
		asDecl:      asDecl,
		asExpr:      asExpr,
		env:         make(map[string]macroVal),
		prelude:     nil,
		exprBinders: nil,
		argIdx:      0,
	}

	if !state.bindMacroParams(mDecl, call, bindState) {
		return emptyMacroExpansionResult(), false
	}

	bindMacroBindersAndBlock(mDecl, call, bindState)

	res, returned, evalOK := state.evalMacroBlock(defMod, mDecl.Body, bindState.env, call.Span())
	if !evalOK || !returned {
		state.reportError(
			diagCodeMacroError,
			fmt.Sprintf("macro `%s!` failed to produce an expansion", mDecl.Name.Name),
			"macro evaluation failed",
			"",
			call.Span(),
		)

		return emptyMacroExpansionResult(), false
	}

	state.expandMacroResultRecursively(callerMod, &res)

	return macroExpansionResult{
		val:         res,
		prelude:     bindState.prelude,
		exprBinders: bindState.exprBinders,
	}, true
}

func (state *analyzer) checkMacroDepth(call *ast.MacroCallExpr) bool {
	if state.macroDepth < maxMacroExpandDepth {
		return true
	}

	state.reportError(
		diagCodeMacroError,
		fmt.Sprintf("macro expansion depth limit (%d) exceeded", maxMacroExpandDepth),
		"recursive macro expansion limit reached",
		"",
		call.Span(),
	)

	return false
}

func (state *analyzer) expandMacroCallInputs(callerMod *Module, call *ast.MacroCallExpr) {
	for _, arg := range call.Args {
		arg.Value = state.expandMacrosInExpr(callerMod, arg.Value)
	}

	if call.Body != nil {
		state.expandMacrosInBlock(callerMod, call.Body)
	}
}

func (state *analyzer) expandMacroResultRecursively(callerMod *Module, res *macroVal) {
	if res == nil {
		return
	}

	switch res.kind {
	case mvExpr:
		if res.expr != nil {
			res.expr = state.expandMacrosInExpr(callerMod, res.expr)
		}
	case mvStmt, mvStmtList:
		state.expandMacroStmtList(callerMod, res)
	case mvBlock:
		if res.block != nil {
			state.expandMacrosInBlock(callerMod, res.block)
		}
	case mvDecl:
		if res.decl != nil {
			state.expandMacrosInDecl(callerMod, res.decl)
		}
	case mvInvalid, mvIdent, mvArgList, mvNamedArg, mvString, mvInt, mvBool, mvByte:
	}
}

func (state *analyzer) expandMacroStmtList(callerMod *Module, res *macroVal) {
	if len(res.stmts) == 0 {
		return
	}

	tmpBlock := &ast.BlockStmt{Base: astBase(zeroSpan()), Stmts: res.stmts}
	state.expandMacrosInBlock(callerMod, tmpBlock)
	res.stmts = tmpBlock.Stmts
}

func bindMacroBindersAndBlock(
	mDecl *ast.MacroDecl,
	call *ast.MacroCallExpr,
	bindState *macroCallBindState,
) {
	for idx, binderParam := range mDecl.Binders {
		if idx < len(call.Binders) {
			bindState.env[binderParam.Name.Name] = mvIdentVal(call.Binders[idx])
		}
	}

	if mDecl.BlockParam != nil && call.Body != nil {
		bindState.env[mDecl.BlockParam.Name.Name] = mvBlockVal(call.Body, true)
	}
}

func (state *analyzer) bindMacroParams(
	mDecl *ast.MacroDecl,
	call *ast.MacroCallExpr,
	bindState *macroCallBindState,
) bool {
	for _, param := range mDecl.Params {
		if param.Variadic {
			state.bindVariadicMacroParam(param, call, bindState)

			continue
		}

		if bindState.argIdx >= len(call.Args) {
			state.reportError(
				diagCodeWrongArgCount,
				fmt.Sprintf("macro `%s!` missing argument `%s`", mDecl.Name.Name, param.Name.Name),
				"missing macro argument",
				"",
				call.Span(),
			)

			return false
		}

		arg := call.Args[bindState.argIdx]
		bindState.argIdx++

		if !state.bindSingleMacroParam(param, arg, bindState) {
			return false
		}
	}

	return true
}

func (state *analyzer) bindVariadicMacroParam(
	param *ast.MacroParam,
	call *ast.MacroCallExpr,
	bindState *macroCallBindState,
) {
	var list []macroNamedArg

	for bindState.argIdx < len(call.Args) {
		arg := call.Args[bindState.argIdx]
		bindState.argIdx++

		label := ""
		if arg.Label != nil {
			label = arg.Label.Name
		}

		valExpr := arg.Value
		if param.Kind.Name == paramNameValue && !bindState.asDecl {
			valExpr = state.wrapMacroValueArg(label, arg, bindState)
		}

		list = append(list, macroNamedArg{label: label, expr: valExpr, span: arg.Span()})
	}

	bindState.env[param.Name.Name] = mvArgListVal(list)
}

func (state *analyzer) bindSingleMacroParam(
	param *ast.MacroParam,
	arg *ast.CallArg,
	bindState *macroCallBindState,
) bool {
	switch param.Kind.Name {
	case "ident":
		identExpr, isIdent := arg.Value.(*ast.IdentExpr)
		if !isIdent {
			state.reportError(
				diagCodeMacroError,
				fmt.Sprintf("macro parameter `$%s` expects an identifier", param.Name.Name),
				"expected identifier",
				"",
				arg.Value.Span(),
			)

			return false
		}

		bindState.env[param.Name.Name] = mvIdentVal(ast.Ident{Name: identExpr.Name, Span: identExpr.Span()})
	case paramNameValue:
		bindState.env[param.Name.Name] = state.bindMacroValueParam(param, arg, bindState)
	default:
		bindState.env[param.Name.Name] = mvExprVal(arg.Value, true)
	}

	return true
}

func (state *analyzer) bindMacroValueParam(
	param *ast.MacroParam,
	arg *ast.CallArg,
	bindState *macroCallBindState,
) macroVal {
	if bindState.asDecl {
		return mvExprVal(arg.Value, true)
	}

	if strLit, isStr := arg.Value.(*ast.StringLit); isStr && param.Name.Name == paramNameFormat {
		val := mvExprVal(arg.Value, true)
		val.strVal = string(strLit.Value)

		return val
	}

	wrapped := state.wrapMacroValueArg(param.Name.Name, arg, bindState)

	return mvExprVal(wrapped, true)
}

func (state *analyzer) wrapMacroValueArg(
	baseName string,
	arg *ast.CallArg,
	bindState *macroCallBindState,
) ast.Expr {
	hygName := state.nextHygieneName(baseName)
	if bindState.asExpr {
		bindState.exprBinders = append(
			bindState.exprBinders,
			macroExprBinder{name: hygName, expr: arg.Value, span: arg.Span()},
		)
	} else {
		bindState.prelude = append(bindState.prelude, makeMacroValueBinding(hygName, arg.Value, arg.Span()))
	}

	return &ast.IdentExpr{Base: astBase(arg.Value.Span()), Name: hygName}
}

func makeMacroValueBinding(name string, initExpr ast.Expr, span source.Span) *ast.ConstDecl {
	return &ast.ConstDecl{
		Base:           astBase(span),
		Attributes:     nil,
		Public:         false,
		PackageVisible: false,
		MetaName:       false,
		Name:           ast.Ident{Name: name, Span: span},
		BindingPattern: nil,
		Type:           nil,
		Init:           initExpr,
	}
}

func (state *analyzer) expandMacroAsDecls(mod *Module, call *ast.MacroCallExpr) []ast.Decl {
	res, ok := state.runMacroInvocation(mod, call, true, false)
	if !ok {
		return nil
	}

	state.macroExpandCount++

	if res.val.kind == mvDecl && res.val.decl != nil {
		return []ast.Decl{res.val.decl}
	}

	return nil
}

func (state *analyzer) expandMacroAsStmts(mod *Module, call *ast.MacroCallExpr) []ast.Stmt {
	res, ok := state.runMacroInvocation(mod, call, false, false)
	if !ok {
		return nil
	}

	state.macroExpandCount++

	var bodyStmts []ast.Stmt

	switch res.val.kind {
	case mvStmt, mvStmtList:
		bodyStmts = res.val.stmts
	case mvBlock:
		if res.val.block != nil {
			bodyStmts = res.val.block.Stmts
		}
	case mvExpr:
		if res.val.expr != nil {
			bodyStmts = []ast.Stmt{&ast.ExprStmt{Base: astBase(call.Span()), Expr: res.val.expr}}
		}
	case mvInvalid, mvDecl, mvIdent, mvArgList, mvNamedArg, mvString, mvInt, mvBool, mvByte:
		bodyStmts = nil
	}

	allStmts := make([]ast.Stmt, 0, len(res.prelude)+len(bodyStmts))
	allStmts = append(allStmts, res.prelude...)
	allStmts = append(allStmts, bodyStmts...)

	return []ast.Stmt{&ast.BlockStmt{
		Base:  astBase(call.Span()),
		Stmts: allStmts,
	}}
}

func (state *analyzer) expandMacroAsExpr(mod *Module, call *ast.MacroCallExpr) ast.Expr {
	res, ok := state.runMacroInvocation(mod, call, false, true)
	if !ok {
		return &ast.BadExpr{Base: astBase(call.Span())}
	}

	state.macroExpandCount++

	if res.val.kind != mvExpr || res.val.expr == nil {
		state.reportError(
			diagCodeMacroError,
			"macro used in expression position did not return an expression",
			"expected `macro.Expr`",
			"",
			call.Span(),
		)

		return &ast.BadExpr{Base: astBase(call.Span())}
	}

	wrapped := res.val.expr
	for _, binder := range slices.Backward(res.exprBinders) {
		wrapped = &ast.SwitchExpr{
			Base:   astBase(call.Span()),
			Target: binder.expr,
			Cases: []*ast.SwitchCase{
				{
					Base:      astBase(binder.span),
					IsDefault: false,
					Patterns: []*ast.Pattern{
						{
							Base:           astBase(binder.span),
							Kind:           ast.PatternIdent,
							Name:           ast.Ident{Name: binder.name, Span: binder.span},
							Path:           ast.Path{Segments: nil, Span: zeroSpan()},
							IsLeadingDot:   false,
							Literal:        nil,
							RangeEnd:       nil,
							RangeExclusive: false,
							VariantArgs:    nil,
							HasRest:        false,
							SlicePrefix:    nil,
							SliceSuffix:    nil,
							TupleElems:     nil,
						},
					},
					Guard: nil,
					Stmts: nil,
					Value: wrapped,
				},
			},
		}
	}

	return wrapped
}

func (state *analyzer) evalMacroBlock(
	defMod *Module,
	block *ast.BlockStmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	state.macroSteps = 0
	val, flow, ok := state.evalMacroBlockFlow(defMod, block, env, callSpan)

	return val, flow == mfReturn, ok
}

func (state *analyzer) evalMacroBinding(
	defMod *Module,
	name string,
	initExpr ast.Expr,
	env map[string]macroVal,
	callSpan source.Span,
) bool {
	val, ok := state.evalMacroExpr(defMod, initExpr, env, callSpan)
	if !ok {
		return false
	}

	env[name] = val

	return true
}

func (state *analyzer) evalMacroExpr(
	defMod *Module,
	expr ast.Expr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	switch typed := expr.(type) {
	case *ast.MetaVarExpr:
		val, ok := env[typed.Name.Name]

		return val, ok
	case *ast.IdentExpr:
		val, ok := env[typed.Name]

		return val, ok
	case *ast.SelectorExpr:
		return state.evalMacroSelector(defMod, typed, env, callSpan)
	case *ast.CallExpr:
		return state.evalMacroCall(defMod, typed, env, callSpan)
	case *ast.QuoteExpr:
		return state.evalQuoteExpr(defMod, typed, env, callSpan)
	default:
		return state.evalMacroExtendedExpr(defMod, expr, env, callSpan)
	}
}

func (state *analyzer) evalMacroSelector(
	defMod *Module,
	sel *ast.SelectorExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	baseVal, ok := state.evalMacroExpr(defMod, sel.BaseExpr, env, callSpan)
	if !ok {
		return mvInvalidVal(), false
	}

	if baseVal.kind == mvNamedArg {
		switch sel.Member.Name {
		case "label":
			val := mvStringVal(baseVal.namedArg.label)
			val.expr = &ast.StringLit{
				Base:  astBase(baseVal.namedArg.span),
				Raw:   fmt.Sprintf("%q", baseVal.namedArg.label),
				Value: []byte(baseVal.namedArg.label),
			}

			return val, true
		case "expr":
			return mvExprVal(baseVal.namedArg.expr, true), true
		}
	}

	return mvInvalidVal(), false
}

func (state *analyzer) evalMacroCall(
	defMod *Module,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	if val, handled, ok := state.evalMacroGenericCall(defMod, call, env, callSpan); handled {
		return val, ok
	}

	sel, ok := call.Callee.(*ast.SelectorExpr)
	if !ok {
		return mvInvalidVal(), false
	}

	if isMacroStmtListEmptyCall(sel) {
		return mvStmtListVal(nil), true
	}

	return state.evalMacroStmtListMethod(defMod, sel, call, env, callSpan)
}

func isMacroStmtListEmptyCall(sel *ast.SelectorExpr) bool {
	inner, okInner := sel.BaseExpr.(*ast.SelectorExpr)
	if !okInner {
		return false
	}

	root, okRoot := inner.BaseExpr.(*ast.IdentExpr)

	return okRoot && root.Name == "macro" && inner.Member.Name == "StmtList" && sel.Member.Name == "empty"
}

func (state *analyzer) evalMacroStmtListMethod(
	defMod *Module,
	sel *ast.SelectorExpr,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	recvIdent, okRecv := sel.BaseExpr.(*ast.IdentExpr)
	if !okRecv {
		return mvInvalidVal(), false
	}

	recvVal, exists := env[recvIdent.Name]
	if !exists || recvVal.kind != mvStmtList {
		return mvInvalidVal(), false
	}

	switch sel.Member.Name {
	case "push":
		return state.evalMacroStmtListPush(defMod, recvIdent.Name, recvVal, call, env, callSpan)
	case "into_block":
		return mvStmtVal(recvVal.stmts), true
	default:
		return mvInvalidVal(), false
	}
}

func (state *analyzer) evalMacroStmtListPush(
	defMod *Module,
	recvName string,
	recvVal macroVal,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	if len(call.Args) != 1 {
		return mvInvalidVal(), false
	}

	argVal, argOK := state.evalMacroExpr(defMod, call.Args[0].Value, env, callSpan)
	if !argOK {
		return mvInvalidVal(), false
	}

	if argVal.kind != mvStmt && argVal.kind != mvStmtList {
		return mvInvalidVal(), false
	}

	recvVal.stmts = append(recvVal.stmts, argVal.stmts...)
	env[recvName] = recvVal

	return mvInvalidVal(), true
}

func (state *analyzer) evalQuoteExpr(
	defMod *Module,
	quote *ast.QuoteExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	hygRenames := make(map[string]string)
	skipOrigins := collectQuoteSkipOrigins(env)

	defModID := NoModuleID
	if defMod != nil {
		defModID = defMod.ID
	}

	switch quote.Kind {
	case ast.QuoteKindExpr:
		cloned := state.expandQuoteExprNode(quote.Expr, env, hygRenames)
		state.stampMacroOrigins(cloned, defModID, skipOrigins)

		return mvExprVal(cloned, false), true
	case ast.QuoteKindDecl:
		if len(quote.Decls) == 0 {
			return mvInvalidVal(), false
		}

		cloned := state.expandQuoteDeclNode(quote.Decls[0], env, hygRenames)
		state.stampMacroOrigins(cloned, defModID, skipOrigins)

		return mvDeclVal(cloned), true
	case ast.QuoteKindStmt:
		stmts := state.expandQuoteStmts(quote.Stmts, env, hygRenames)
		for _, stmt := range stmts {
			state.stampMacroOrigins(stmt, defModID, skipOrigins)
		}

		return mvStmtVal(stmts), true
	default:
		_ = callSpan

		return mvInvalidVal(), false
	}
}

func collectQuoteSkipOrigins(env map[string]macroVal) map[ast.Node]bool {
	skipOrigins := make(map[ast.Node]bool)

	for _, val := range env {
		if !val.isUserArg {
			continue
		}

		if val.expr != nil {
			skipOrigins[val.expr] = true
		}

		if val.block != nil {
			skipOrigins[val.block] = true
		}
	}

	return skipOrigins
}

func (state *analyzer) expandQuoteDeclNode(decl ast.Decl, env map[string]macroVal, renames map[string]string) ast.Decl {
	switch typed := decl.(type) {
	case *ast.ConstDecl:
		return &ast.ConstDecl{
			Base:           typed.Base,
			Attributes:     typed.Attributes,
			Public:         typed.Public,
			PackageVisible: typed.PackageVisible,
			MetaName:       false,
			Name:           resolveQuoteDeclName(typed.Name, typed.MetaName, env),
			BindingPattern: nil,
			Type:           typed.Type,
			Init:           state.expandQuoteExprNode(typed.Init, env, renames),
		}
	case *ast.VarDecl:
		return &ast.VarDecl{
			Base:           typed.Base,
			Attributes:     typed.Attributes,
			Public:         typed.Public,
			PackageVisible: typed.PackageVisible,
			MetaName:       false,
			Name:           resolveQuoteDeclName(typed.Name, typed.MetaName, env),
			BindingPattern: nil,
			Type:           typed.Type,
			Init:           state.expandQuoteExprNode(typed.Init, env, renames),
		}
	case *ast.FunctionDecl:
		cloned := cloneFunctionDecl(typed)
		if cloned.Body != nil {
			cloned.Body = state.expandQuoteBlockStmt(cloned.Body, env, renames)
		}

		return cloned
	default:
		return cloneDeclNode(decl)
	}
}

func resolveQuoteDeclName(name ast.Ident, metaName bool, env map[string]macroVal) ast.Ident {
	if !metaName {
		return name
	}

	if val, ok := env[name.Name]; ok && val.kind == mvIdent {
		return val.ident
	}

	return name
}

func (state *analyzer) expandQuoteStmts(
	stmts []ast.Stmt,
	env map[string]macroVal,
	renames map[string]string,
) []ast.Stmt {
	result := make([]ast.Stmt, 0, len(stmts))

	for _, stmt := range stmts {
		if spliced, ok := spliceQuoteMetaStmt(stmt, env); ok {
			result = append(result, spliced...)

			continue
		}

		result = append(result, state.expandQuoteStmtNode(stmt, env, renames))
	}

	return result
}

func spliceQuoteMetaStmt(stmt ast.Stmt, env map[string]macroVal) ([]ast.Stmt, bool) {
	name, ok := extractQuoteMetaStmtName(stmt)
	if !ok {
		return nil, false
	}

	val, exists := env[name]
	if !exists {
		return nil, false
	}

	return macroValToSplicedStmts(val)
}

func extractQuoteMetaStmtName(stmt ast.Stmt) (string, bool) {
	if metaStmt, ok := stmt.(*ast.MetaVarStmt); ok {
		return metaStmt.Name.Name, true
	}

	if exprStmt, ok := stmt.(*ast.ExprStmt); ok {
		if mvExpr, isMV := exprStmt.Expr.(*ast.MetaVarExpr); isMV {
			return mvExpr.Name.Name, true
		}
	}

	return "", false
}

func macroValToSplicedStmts(val macroVal) ([]ast.Stmt, bool) {
	if val.kind == mvBlock && val.block != nil {
		return []ast.Stmt{val.block}, true
	}

	if val.kind == mvStmt || val.kind == mvStmtList {
		return val.stmts, true
	}

	return nil, false
}

func (state *analyzer) expandQuoteStmtNode(stmt ast.Stmt, env map[string]macroVal, renames map[string]string) ast.Stmt {
	if stmt == nil {
		return nil
	}

	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		return state.expandQuoteBlockStmt(typed, env, renames)
	case *ast.VarDecl:
		return &ast.VarDecl{
			Base:           typed.Base,
			Attributes:     slices.Clone(typed.Attributes),
			Public:         typed.Public,
			PackageVisible: typed.PackageVisible,
			MetaName:       false,
			Name:           state.resolveQuoteLocalName(typed.Name, typed.MetaName, env, renames),
			BindingPattern: clonePattern(typed.BindingPattern, env, renames),
			Type:           cloneTypeExpr(typed.Type),
			Init:           state.expandQuoteExprNode(typed.Init, env, renames),
		}
	case *ast.ConstDecl:
		return &ast.ConstDecl{
			Base:           typed.Base,
			Attributes:     slices.Clone(typed.Attributes),
			Public:         typed.Public,
			PackageVisible: typed.PackageVisible,
			MetaName:       false,
			Name:           state.resolveQuoteLocalName(typed.Name, typed.MetaName, env, renames),
			BindingPattern: clonePattern(typed.BindingPattern, env, renames),
			Type:           cloneTypeExpr(typed.Type),
			Init:           state.expandQuoteExprNode(typed.Init, env, renames),
		}
	case *ast.ForStmt:
		return state.expandQuoteForStmt(typed, env, renames)
	case *ast.IfStmt:
		return &ast.IfStmt{
			Base:    typed.Base,
			Pattern: clonePattern(typed.Pattern, env, renames),
			Cond:    state.expandQuoteExprNode(typed.Cond, env, renames),
			Then:    state.expandQuoteBlockStmt(typed.Then, env, renames),
			Else:    state.expandQuoteStmtNode(typed.Else, env, renames),
		}
	default:
		return state.expandQuoteSimpleStmt(stmt, env, renames)
	}
}

func (state *analyzer) resolveQuoteLocalName(
	name ast.Ident,
	metaName bool,
	env map[string]macroVal,
	renames map[string]string,
) ast.Ident {
	if metaName {
		if val, ok := env[name.Name]; ok && val.kind == mvIdent {
			return val.ident
		}

		return name
	}

	hyg := state.nextHygieneName(name.Name)
	renames[name.Name] = hyg

	return ast.Ident{Name: hyg, Span: name.Span}
}

func (state *analyzer) expandQuoteBlockStmt(
	block *ast.BlockStmt,
	env map[string]macroVal,
	renames map[string]string,
) *ast.BlockStmt {
	if block == nil {
		return nil
	}

	scoped := copyRenameMap(renames)

	return &ast.BlockStmt{
		Base:  block.Base,
		Stmts: state.expandQuoteStmts(block.Stmts, env, scoped),
	}
}

func (state *analyzer) expandQuoteForStmt(
	stmt *ast.ForStmt,
	env map[string]macroVal,
	renames map[string]string,
) *ast.ForStmt {
	scoped := copyRenameMap(renames)

	return &ast.ForStmt{
		Base:  stmt.Base,
		Label: stmt.Label,
		Init:  state.expandQuoteStmtNode(stmt.Init, env, scoped),
		Cond:  state.expandQuoteExprNode(stmt.Cond, env, scoped),
		Post:  state.expandQuoteStmtNode(stmt.Post, env, scoped),
		Body:  state.expandQuoteBlockStmt(stmt.Body, env, scoped),
	}
}

func (state *analyzer) expandQuoteSimpleStmt(
	stmt ast.Stmt,
	env map[string]macroVal,
	renames map[string]string,
) ast.Stmt {
	switch typed := stmt.(type) {
	case *ast.ReturnStmt:
		return &ast.ReturnStmt{
			Base:  typed.Base,
			Value: state.expandQuoteExprNode(typed.Value, env, renames),
		}
	case *ast.AssignStmt:
		return &ast.AssignStmt{
			Base:   typed.Base,
			Target: state.expandQuoteExprNode(typed.Target, env, renames),
			Op:     typed.Op,
			OpSpan: typed.OpSpan,
			Value:  state.expandQuoteExprNode(typed.Value, env, renames),
		}
	case *ast.IncDecStmt:
		return &ast.IncDecStmt{
			Base:   typed.Base,
			Target: state.expandQuoteExprNode(typed.Target, env, renames),
			Op:     typed.Op,
			OpSpan: typed.OpSpan,
		}
	case *ast.ExprStmt:
		return &ast.ExprStmt{
			Base: typed.Base,
			Expr: state.expandQuoteExprNode(typed.Expr, env, renames),
		}
	default:
		return cloneStmtFull(stmt, env, renames)
	}
}

func (state *analyzer) expandQuoteExprNode(expr ast.Expr, env map[string]macroVal, renames map[string]string) ast.Expr {
	if blockExpr, ok := expr.(*ast.LabeledBlockExpr); ok {
		var body *ast.BlockStmt
		if blockExpr.Body != nil {
			body = &ast.BlockStmt{
				Base:  blockExpr.Body.Base,
				Stmts: state.expandQuoteStmts(blockExpr.Body.Stmts, env, renames),
			}
		}

		return &ast.LabeledBlockExpr{
			Base:     blockExpr.Base,
			Label:    blockExpr.Label,
			Body:     body,
			TailExpr: state.expandQuoteExprNode(blockExpr.TailExpr, env, renames),
		}
	}

	return cloneExpr(expr, env, renames)
}

func cloneExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) ast.Expr {
	if expr == nil {
		return nil
	}

	if cloned, ok := cloneLeafOrLiteralExpr(expr, env, renames); ok {
		return cloned
	}

	if cloned, ok := cloneOpOrAccessExpr(expr, env, renames); ok {
		return cloned
	}

	if cloned, ok := cloneExtendedExpr(expr, env, renames); ok {
		return cloned
	}

	return cloneCallOrSwitchExpr(expr, env, renames)
}

func cloneLeafOrLiteralExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) (ast.Expr, bool) {
	if cloned, ok := cloneMetaOrIdentExpr(expr, env, renames); ok {
		return cloned, true
	}

	return cloneLiteralExpr(expr)
}

func cloneMetaOrIdentExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) (ast.Expr, bool) {
	switch typed := expr.(type) {
	case *ast.MetaVarExpr:
		return cloneMetaVarExpr(typed, env), true
	case *ast.IdentExpr:
		name := typed.Name
		if renames != nil {
			if renamed, ok := renames[name]; ok {
				name = renamed
			}
		}

		return &ast.IdentExpr{Base: typed.Base, Name: name}, true
	default:
		return nil, false
	}
}

func cloneMetaVarExpr(typed *ast.MetaVarExpr, env map[string]macroVal) ast.Expr {
	if env == nil {
		return typed
	}

	val, ok := env[typed.Name.Name]
	if !ok {
		return typed
	}

	if val.kind == mvExpr && val.expr != nil {
		return cloneExpr(val.expr, nil, nil)
	}

	if val.kind == mvIdent && val.ident.IsValid() {
		return &ast.IdentExpr{Base: typed.Base, Name: val.ident.Name}
	}

	if val.kind != mvString {
		return typed
	}

	if val.expr != nil {
		return cloneExpr(val.expr, nil, nil)
	}

	return &ast.StringLit{
		Base:  typed.Base,
		Raw:   fmt.Sprintf("%q", val.strVal),
		Value: []byte(val.strVal),
	}
}

func cloneLiteralExpr(expr ast.Expr) (ast.Expr, bool) {
	switch typed := expr.(type) {
	case *ast.IntLit:
		cp := *typed

		return &cp, true
	case *ast.FloatLit:
		cp := *typed

		return &cp, true
	case *ast.ByteLit:
		cp := *typed

		return &cp, true
	case *ast.StringLit:
		cp := *typed
		cp.Value = slices.Clone(typed.Value)

		return &cp, true
	case *ast.BoolLit:
		cp := *typed

		return &cp, true
	default:
		return nil, false
	}
}

func cloneOpOrAccessExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) (ast.Expr, bool) {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return &ast.ParenExpr{Base: typed.Base, Expr: cloneExpr(typed.Expr, env, renames)}, true
	case *ast.UnaryExpr:
		return &ast.UnaryExpr{
			Base:    typed.Base,
			Op:      typed.Op,
			OpSpan:  typed.OpSpan,
			Operand: cloneExpr(typed.Operand, env, renames),
		}, true
	case *ast.BinaryExpr:
		return &ast.BinaryExpr{
			Base:   typed.Base,
			Left:   cloneExpr(typed.Left, env, renames),
			Op:     typed.Op,
			OpSpan: typed.OpSpan,
			Right:  cloneExpr(typed.Right, env, renames),
		}, true
	case *ast.SelectorExpr:
		return &ast.SelectorExpr{
			Base:     typed.Base,
			BaseExpr: cloneExpr(typed.BaseExpr, env, renames),
			Member:   typed.Member,
		}, true
	case *ast.DerefExpr:
		return &ast.DerefExpr{Base: typed.Base, Target: cloneExpr(typed.Target, env, renames)}, true
	case *ast.TryExpr:
		return &ast.TryExpr{Base: typed.Base, Target: cloneExpr(typed.Target, env, renames)}, true
	case *ast.IndexExpr:
		return &ast.IndexExpr{
			Base:   typed.Base,
			Target: cloneExpr(typed.Target, env, renames),
			Index:  cloneExpr(typed.Index, env, renames),
		}, true
	case *ast.SliceExpr:
		return &ast.SliceExpr{
			Base:   typed.Base,
			Target: cloneExpr(typed.Target, env, renames),
			Low:    cloneExpr(typed.Low, env, renames),
			High:   cloneExpr(typed.High, env, renames),
		}, true
	default:
		return nil, false
	}
}

func cloneCallOrSwitchExpr(expr ast.Expr, env map[string]macroVal, renames map[string]string) ast.Expr {
	switch typed := expr.(type) {
	case *ast.CallExpr:
		args := make([]*ast.CallArg, len(typed.Args))
		for idx, arg := range typed.Args {
			args[idx] = cloneCallArgNode(arg, env, renames)
		}

		typeArgs := make([]ast.TypeExpr, len(typed.TypeArgs))
		for idx, typeArg := range typed.TypeArgs {
			typeArgs[idx] = cloneTypeExpr(typeArg)
		}

		return &ast.CallExpr{
			Base:     typed.Base,
			Callee:   cloneExpr(typed.Callee, env, renames),
			TypeArgs: typeArgs,
			Args:     args,
		}
	case *ast.SwitchExpr:
		return &ast.SwitchExpr{
			Base:   typed.Base,
			Target: cloneExpr(typed.Target, env, renames),
			Cases:  cloneSwitchCases(typed.Cases, env, renames),
		}
	default:
		return cloneControlOrCompositeExpr(expr, env, renames)
	}
}

func copyRenameMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src))
	maps.Copy(dst, src)

	return dst
}
