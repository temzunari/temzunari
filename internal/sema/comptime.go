package sema

import (
	"bytes"
	"maps"
	"math"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

type comptimeKind uint8

const (
	ctInvalid comptimeKind = iota
	ctBool
	ctInt
	ctUint
	ctFloat
	ctBytes
	ctEnumVariant
	ctArray
	ctStruct
)

type comptimeVal struct {
	kind       comptimeKind
	intKind    IntKind
	boolVal    bool
	intVal     int64
	uintVal    uint64
	floatVal   float64
	bytesVal   []byte
	enumName   string
	variant    string
	arrayVal   []comptimeVal
	structName string
	fields     map[string]comptimeVal
}

func ctInvalidVal() comptimeVal {
	return comptimeVal{
		kind:       ctInvalid,
		intKind:    IntInvalid,
		boolVal:    false,
		intVal:     0,
		uintVal:    0,
		floatVal:   0,
		bytesVal:   nil,
		enumName:   "",
		variant:    "",
		arrayVal:   nil,
		structName: "",
		fields:     nil,
	}
}

func ctBoolVal(val bool) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctBool
	res.boolVal = val

	return res
}

func ctIntVal(val int64) comptimeVal {
	return ctTypedIntVal(val, Int64)
}

func ctTypedIntVal(val int64, kind IntKind) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctInt
	res.intKind = kind
	res.intVal = val

	return res
}

func ctUintVal(val uint64) comptimeVal {
	return ctTypedUintVal(val, USize)
}

func ctTypedUintVal(val uint64, kind IntKind) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctUint
	res.intKind = kind
	res.uintVal = val

	return res
}

func ctFloatVal(val float64) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctFloat
	res.floatVal = val

	return res
}

func ctBytesVal(val []byte) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctBytes
	res.bytesVal = val

	return res
}

func ctEnumVal(enumName, variant string) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctEnumVariant
	res.enumName = enumName
	res.variant = variant

	return res
}

func (val comptimeVal) asUint64() (uint64, bool) {
	switch val.kind {
	case ctUint:
		return val.uintVal, true
	case ctInt:
		if val.intVal >= 0 {
			return uint64(val.intVal), true
		}

		return 0, false
	case ctInvalid, ctBool, ctFloat, ctBytes, ctEnumVariant, ctArray, ctStruct:
		return 0, false
	}

	return 0, false
}

func (state *analyzer) evaluateModuleConditionals(mod *Module) bool {
	if mod == nil || mod.AST == nil {
		return false
	}

	if state.comptimeConsts[mod.ID] == nil {
		state.comptimeConsts[mod.ID] = make(map[string]comptimeVal)
	}

	if state.comptimeFuncs[mod.ID] == nil {
		state.comptimeFuncs[mod.ID] = make(map[string]*ast.FunctionDecl)
	}

	// First pass: register unconditional const functions and simple const bindings
	// so @when / static if / static switch can reference them regardless of declaration order.
	for _, decl := range mod.AST.Decls {
		state.registerComptimeCandidate(mod, decl)
	}

	expanded, declsChanged := state.expandConditionalDecls(mod, mod.AST.Decls)
	stmtsChanged := false

	for _, decl := range expanded {
		if state.expandStaticStmtsInDecl(mod, decl) {
			stmtsChanged = true
		}
	}

	mod.AST.Decls = expanded

	return declsChanged || stmtsChanged
}

func (state *analyzer) expandStaticStmtsInModule(mod *Module) {
	if mod == nil || mod.AST == nil {
		return
	}

	for _, decl := range mod.AST.Decls {
		_ = state.expandStaticStmtsInDecl(mod, decl)
	}
}

func (state *analyzer) expandStaticStmtsInDecl(mod *Module, decl ast.Decl) bool {
	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		if typed.Body != nil {
			return state.expandStaticStmtsInBlock(mod, typed.Body, nil)
		}
	case *ast.ImplementDecl:
		return state.expandStaticStmtsInMethods(mod, typed.Methods)
	case *ast.TraitDecl:
		return state.expandStaticStmtsInMethods(mod, typed.Methods)
	case *ast.VarDecl:
		return state.expandStaticStmtsInExpr(mod, typed.Init, nil)
	case *ast.ConstDecl:
		return state.expandStaticStmtsInExpr(mod, typed.Init, nil)
	}

	return false
}

func (state *analyzer) expandStaticStmtsInMethods(mod *Module, methods []*ast.FunctionDecl) bool {
	changed := false

	for _, method := range methods {
		if method != nil && method.Body != nil {
			if state.expandStaticStmtsInBlock(mod, method.Body, nil) {
				changed = true
			}
		}
	}

	return changed
}

func (state *analyzer) expandStaticStmtsInBlock(mod *Module, block *ast.BlockStmt, env map[string]comptimeVal) bool {
	if block == nil {
		return false
	}

	nextStmts, changed := state.expandStaticStmtSlice(mod, block.Stmts, env)
	block.Stmts = nextStmts

	return changed
}

func (state *analyzer) expandStaticStmtSlice(
	mod *Module,
	stmts []ast.Stmt,
	env map[string]comptimeVal,
) ([]ast.Stmt, bool) {
	nextStmts := make([]ast.Stmt, 0, len(stmts))
	changed := false

	for _, stmt := range stmts {
		var stmtChanged bool

		nextStmts, stmtChanged = state.expandStaticStmt(mod, stmt, env, nextStmts)
		if stmtChanged {
			changed = true
		}
	}

	return nextStmts, changed
}

func (state *analyzer) expandStaticStmt(
	mod *Module,
	stmt ast.Stmt,
	env map[string]comptimeVal,
	nextStmts []ast.Stmt,
) ([]ast.Stmt, bool) {
	switch typed := stmt.(type) {
	case *ast.StaticIfStmt:
		branch, evaluated := state.evalStaticIfStmtBranch(mod, typed, env)
		if !evaluated {
			return append(nextStmts, typed), false
		}

		if branch != nil {
			_ = state.expandStaticStmtsInBlock(mod, branch, env)
			nextStmts = append(nextStmts, branch.Stmts...)
		}

		return nextStmts, true
	case *ast.StaticSwitchStmt:
		stmts, evaluated := state.evalStaticSwitchStmtBranch(mod, typed, env)
		if !evaluated {
			return append(nextStmts, typed), false
		}

		for _, sub := range stmts {
			nextStmts, _ = state.expandStaticStmt(mod, sub, env, nextStmts)
		}

		return nextStmts, true
	case *ast.StaticForStmt:
		unrolled, evaluated := state.evalStaticForStmtUnroll(mod, typed, env)
		if !evaluated {
			return append(nextStmts, typed), false
		}

		return append(nextStmts, unrolled...), true
	default:
		nestedChanged := state.expandNestedStaticStmts(mod, stmt, env)

		return append(nextStmts, stmt), nestedChanged
	}
}

func (state *analyzer) expandNestedStaticStmts(mod *Module, stmt ast.Stmt, env map[string]comptimeVal) bool {
	if stmt == nil {
		return false
	}

	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		return state.expandStaticStmtsInBlock(mod, typed, env)
	case *ast.IfStmt:
		condChanged := state.expandStaticStmtsInExpr(mod, typed.Cond, env)
		thenChanged := state.expandStaticStmtsInBlock(mod, typed.Then, env)
		elseChanged := state.expandNestedStaticStmts(mod, typed.Else, env)

		return condChanged || thenChanged || elseChanged
	case *ast.DeferStmt:
		return state.expandNestedStaticStmts(mod, typed.Body, env)
	case *ast.SwitchStmt:
		return state.expandStaticStmtsInSwitchStmt(mod, typed, env)
	default:
		return state.expandNestedLoopOrSimpleStaticStmts(mod, stmt, env)
	}
}

func (state *analyzer) expandNestedLoopOrSimpleStaticStmts(
	mod *Module,
	stmt ast.Stmt,
	env map[string]comptimeVal,
) bool {
	switch typed := stmt.(type) {
	case *ast.ForStmt:
		return state.expandStaticStmtsInForStmt(mod, typed, env)
	case *ast.ForInStmt:
		iterChanged := state.expandStaticStmtsInExpr(mod, typed.Iter, env)
		bodyChanged := state.expandStaticStmtsInBlock(mod, typed.Body, env)

		return iterChanged || bodyChanged
	case *ast.WhileLetStmt:
		targetChanged := state.expandStaticStmtsInExpr(mod, typed.Target, env)
		bodyChanged := state.expandStaticStmtsInBlock(mod, typed.Body, env)

		return targetChanged || bodyChanged
	default:
		return state.expandNestedStaticStmtsInSimple(mod, stmt, env)
	}
}

func (state *analyzer) expandStaticStmtsInForStmt(
	mod *Module,
	stmt *ast.ForStmt,
	env map[string]comptimeVal,
) bool {
	if stmt == nil {
		return false
	}

	initChanged := state.expandNestedStaticStmts(mod, stmt.Init, env)
	condChanged := state.expandStaticStmtsInExpr(mod, stmt.Cond, env)
	postChanged := state.expandNestedStaticStmts(mod, stmt.Post, env)
	bodyChanged := state.expandStaticStmtsInBlock(mod, stmt.Body, env)

	return initChanged || condChanged || postChanged || bodyChanged
}

func (state *analyzer) expandStaticStmtsInSwitchStmt(
	mod *Module,
	stmt *ast.SwitchStmt,
	env map[string]comptimeVal,
) bool {
	changed := state.expandStaticStmtsInExpr(mod, stmt.Target, env)

	for _, arm := range stmt.Cases {
		if arm == nil {
			continue
		}

		if state.expandStaticStmtsInExpr(mod, arm.Guard, env) {
			changed = true
		}

		nextStmts, armChanged := state.expandStaticStmtSlice(mod, arm.Stmts, env)
		arm.Stmts = nextStmts

		if armChanged {
			changed = true
		}
	}

	return changed
}

func (state *analyzer) expandNestedStaticStmtsInSimple(
	mod *Module,
	stmt ast.Stmt,
	env map[string]comptimeVal,
) bool {
	switch typed := stmt.(type) {
	case *ast.VarDecl:
		return state.expandStaticStmtsInExpr(mod, typed.Init, env)
	case *ast.ConstDecl:
		return state.expandStaticStmtsInExpr(mod, typed.Init, env)
	case *ast.ReturnStmt:
		return state.expandStaticStmtsInExpr(mod, typed.Value, env)
	case *ast.AssignStmt:
		targetChanged := state.expandStaticStmtsInExpr(mod, typed.Target, env)
		valChanged := state.expandStaticStmtsInExpr(mod, typed.Value, env)

		return targetChanged || valChanged
	case *ast.ExprStmt:
		return state.expandStaticStmtsInExpr(mod, typed.Expr, env)
	case *ast.BreakStmt:
		return state.expandStaticStmtsInExpr(mod, typed.Value, env)
	default:
		return false
	}
}

func (state *analyzer) expandStaticStmtsInExpr(mod *Module, expr ast.Expr, env map[string]comptimeVal) bool {
	if expr == nil {
		return false
	}

	changed := false

	ast.Walk(expr, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.FuncLitExpr:
			if state.expandStaticStmtsInBlock(mod, typed.Body, env) {
				changed = true
			}

			return false
		case *ast.LabeledBlockExpr:
			if state.expandStaticStmtsInBlock(mod, typed.Body, env) {
				changed = true
			}

			if state.expandStaticStmtsInExpr(mod, typed.TailExpr, env) {
				changed = true
			}

			return false
		case *ast.LoopExpr:
			if state.expandStaticStmtsInForStmt(mod, typed.Loop, env) {
				changed = true
			}

			return false
		}

		return true
	})

	return changed
}

func (state *analyzer) evalStaticIfStmtBranch(
	mod *Module,
	stmt *ast.StaticIfStmt,
	env map[string]comptimeVal,
) (*ast.BlockStmt, bool) {
	val, ok := state.evalComptimeExpr(mod, stmt.Cond, env, 0)
	if !ok || val.kind != ctBool {
		return nil, false
	}

	if val.boolVal {
		return stmt.Then, true
	}

	if stmt.ElseIf != nil {
		return state.evalStaticIfStmtBranch(mod, stmt.ElseIf, env)
	}

	return stmt.Else, true
}

func (state *analyzer) evalStaticForStmtUnroll(
	mod *Module,
	stmt *ast.StaticForStmt,
	env map[string]comptimeVal,
) ([]ast.Stmt, bool) {
	iterVal, ok := state.evalComptimeExpr(mod, stmt.Iter, env, 0)
	if !ok || (iterVal.kind != ctArray && iterVal.kind != ctBytes) || stmt.Body == nil {
		return nil, false
	}

	var items []comptimeVal
	if iterVal.kind == ctArray {
		items = iterVal.arrayVal
	} else {
		items = make([]comptimeVal, len(iterVal.bytesVal))
		for idx, b := range iterVal.bytesVal {
			items[idx] = ctTypedUintVal(uint64(b), UInt8)
		}
	}

	var out []ast.Stmt

	for _, item := range items {
		litExpr := comptimeValToExpr(item, stmt.Binding.Span)
		if litExpr == nil {
			continue
		}

		clonedBody := cloneBlockStmt(stmt.Body, nil, nil)
		state.copyMacroHygiene(stmt.Body, clonedBody)
		constBind := &ast.ConstDecl{
			Base:           astBase(stmt.Binding.Span),
			Attributes:     nil,
			Public:         false,
			PackageVisible: false,
			MetaName:       false,
			Name:           stmt.Binding,
			BindingPattern: nil,
			Type:           nil,
			Init:           litExpr,
		}
		wrapped := &ast.BlockStmt{
			Base:  clonedBody.Base,
			Stmts: append([]ast.Stmt{constBind}, clonedBody.Stmts...),
		}

		childEnv := make(map[string]comptimeVal, len(env)+1)
		maps.Copy(childEnv, env)

		childEnv[stmt.Binding.Name] = item
		state.expandStaticStmtsInBlock(mod, wrapped, childEnv)
		out = append(out, wrapped)
	}

	return out, true
}

func comptimeValToExpr(val comptimeVal, span source.Span) ast.Expr {
	switch val.kind {
	case ctBool:
		return &ast.BoolLit{Base: astBase(span), Value: val.boolVal}
	case ctInt:
		if val.intVal < 0 {
			return &ast.UnaryExpr{
				Base:   astBase(span),
				Op:     ast.UnaryNeg,
				OpSpan: span,
				Operand: &ast.IntLit{
					Base:   astBase(span),
					Raw:    "",
					Value:  uint64(-val.intVal),
					Radix:  0,
					Suffix: ast.IntSuffixI64,
				},
			}
		}

		return &ast.IntLit{
			Base:   astBase(span),
			Raw:    "",
			Value:  uint64(val.intVal),
			Radix:  0,
			Suffix: ast.IntSuffixI64,
		}
	case ctUint:
		return &ast.IntLit{
			Base:   astBase(span),
			Raw:    "",
			Value:  val.uintVal,
			Radix:  0,
			Suffix: ast.IntSuffixUSize,
		}
	case ctFloat:
		return &ast.FloatLit{Base: astBase(span), Raw: "", Value: val.floatVal, Suffix: ast.FloatSuffixF64}
	case ctBytes:
		return &ast.StringLit{Base: astBase(span), Raw: "", Value: slices.Clone(val.bytesVal)}
	case ctStruct:
		return comptimeStructToExpr(val, span)
	case ctInvalid, ctEnumVariant, ctArray:
		return nil
	}

	return nil
}

func comptimeStructToExpr(val comptimeVal, span source.Span) ast.Expr {
	if val.structName != typeNameFieldInfo {
		return nil
	}

	fieldOrder := []string{fieldNameName, fieldNameTypeName, fieldNameOffset, fieldNameSize, fieldNameIsPublic}
	args := make([]*ast.CallArg, 0, len(fieldOrder))

	for _, fName := range fieldOrder {
		fVal, exists := val.fields[fName]
		if !exists {
			return nil
		}

		fExpr := comptimeValToExpr(fVal, span)
		if fExpr == nil {
			return nil
		}

		args = append(args, &ast.CallArg{
			Base:  astBase(span),
			Label: &ast.Ident{Name: fName, Span: span},
			Value: fExpr,
		})
	}

	callee := &ast.SelectorExpr{
		Base:     astBase(span),
		BaseExpr: &ast.IdentExpr{Base: astBase(span), Name: builtinModulePath},
		Member:   ast.Ident{Name: typeNameFieldInfo, Span: span},
	}

	return &ast.CallExpr{
		Base:     astBase(span),
		Callee:   callee,
		TypeArgs: nil,
		Args:     args,
	}
}

func (state *analyzer) registerComptimeCandidate(mod *Module, decl ast.Decl) {
	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		if typed.IsConst && len(typed.Attributes) == 0 && typed.Name.IsValid() {
			state.comptimeFuncs[mod.ID][typed.Name.Name] = typed
		}
	case *ast.ConstDecl:
		if len(typed.Attributes) == 0 && typed.Name.IsValid() && typed.Init != nil {
			if val, ok := state.evalComptimeExpr(mod, typed.Init, nil, 0); ok {
				state.comptimeConsts[mod.ID][typed.Name.Name] = val
			}
		}
	}
}

func (state *analyzer) expandConditionalDecls(mod *Module, decls []ast.Decl) ([]ast.Decl, bool) {
	result := make([]ast.Decl, 0, len(decls))
	changed := false

	for _, decl := range decls {
		if !state.checkDeclAttributes(mod, decl) {
			changed = true

			continue
		}

		switch typed := decl.(type) {
		case *ast.StaticIfDecl:
			branch := state.evalStaticIfDecl(mod, typed)
			nested, _ := state.expandConditionalDecls(mod, branch)
			result = append(result, nested...)
			changed = true
		case *ast.StaticSwitchDecl:
			branch := state.evalStaticSwitchDecl(mod, typed)
			nested, _ := state.expandConditionalDecls(mod, branch)
			result = append(result, nested...)
			changed = true
		case *ast.StaticForDecl:
			expanded := state.evalStaticForDecl(mod, typed)
			nested, _ := state.expandConditionalDecls(mod, expanded)
			result = append(result, nested...)
			changed = true
		default:
			state.registerComptimeCandidate(mod, decl)
			result = append(result, decl)
		}
	}

	return result, changed
}

func (state *analyzer) checkDeclAttributes(mod *Module, decl ast.Decl) bool {
	attrs := declAttributes(decl)
	for _, attr := range attrs {
		if attr.Name.Name != "when" {
			continue
		}

		if attr.Arg == nil {
			state.reportError(
				diagCodeInvalidConstExpr,
				"`@when` attribute requires a compile-time `Bool` condition",
				"missing condition argument",
				"",
				attr.Span(),
			)

			return false
		}

		val, ok := state.evalComptimeExpr(mod, attr.Arg, nil, 0)
		if !ok || val.kind != ctBool {
			state.reportError(
				diagCodeInvalidConstExpr,
				"`@when` condition must evaluate to a compile-time `Bool`",
				"not a compile-time boolean expression",
				"",
				attr.Arg.Span(),
			)

			return false
		}

		if !val.boolVal {
			return false
		}
	}

	return true
}

func declAttributes(decl ast.Decl) []*ast.Attribute {
	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		return typed.Attributes
	case *ast.TypeDecl:
		return typed.Attributes
	case *ast.VarDecl:
		return typed.Attributes
	case *ast.ConstDecl:
		return typed.Attributes
	default:
		return itemDeclAttributes(decl)
	}
}

func itemDeclAttributes(decl ast.Decl) []*ast.Attribute {
	switch typed := decl.(type) {
	case *ast.TraitDecl:
		return typed.Attributes
	case *ast.ImplementDecl:
		return typed.Attributes
	case *ast.StaticIfDecl:
		return typed.Attributes
	case *ast.StaticSwitchDecl:
		return typed.Attributes
	case *ast.StaticForDecl:
		return typed.Attributes
	case *ast.MacroDecl:
		return typed.Attributes
	default:
		return nil
	}
}

func (state *analyzer) evalStaticIfDecl(mod *Module, decl *ast.StaticIfDecl) []ast.Decl {
	val, ok := state.evalComptimeExpr(mod, decl.Cond, nil, 0)
	if !ok || val.kind != ctBool {
		state.reportError(
			diagCodeInvalidConstExpr,
			"`static if` condition must evaluate to a compile-time `Bool`",
			"not a compile-time boolean expression",
			"",
			decl.Cond.Span(),
		)

		return nil
	}

	if val.boolVal {
		return decl.Then
	}

	if decl.ElseIf != nil {
		return state.evalStaticIfDecl(mod, decl.ElseIf)
	}

	return decl.Else
}

func (state *analyzer) evalStaticSwitchStmtBranch(
	mod *Module,
	stmt *ast.StaticSwitchStmt,
	env map[string]comptimeVal,
) ([]ast.Stmt, bool) {
	targetVal, ok := state.evalComptimeExpr(mod, stmt.Target, env, 0)
	if !ok {
		return nil, false
	}

	var defaultStmts []ast.Stmt

	for _, arm := range stmt.Cases {
		if arm.IsDefault {
			defaultStmts = arm.Stmts

			continue
		}

		for _, pat := range arm.Patterns {
			if state.matchComptimePattern(mod, targetVal, pat) {
				return arm.Stmts, true
			}
		}
	}

	return defaultStmts, true
}

func (state *analyzer) evalStaticSwitchDecl(mod *Module, decl *ast.StaticSwitchDecl) []ast.Decl {
	targetVal, ok := state.evalComptimeExpr(mod, decl.Target, nil, 0)
	if !ok {
		state.reportError(
			diagCodeInvalidConstExpr,
			"`static switch` target must be a compile-time constant expression",
			"cannot evaluate at compile time",
			"",
			decl.Target.Span(),
		)

		return nil
	}

	var defaultDecls []ast.Decl

	for _, arm := range decl.Cases {
		if arm.IsDefault {
			defaultDecls = arm.Decls

			continue
		}

		for _, pat := range arm.Patterns {
			if state.matchComptimePattern(mod, targetVal, pat) {
				return arm.Decls
			}
		}
	}

	return defaultDecls
}

func (state *analyzer) matchComptimePattern(mod *Module, target comptimeVal, pat *ast.Pattern) bool {
	if pat == nil {
		return false
	}

	switch pat.Kind {
	case ast.PatternWildcard:
		return true
	case ast.PatternVariant:
		return matchComptimeVariantPattern(target, pat)
	case ast.PatternLiteral:
		patVal, ok := state.evalComptimeExpr(mod, pat.Literal, nil, 0)
		if !ok {
			return false
		}

		return comptimeValsEqual(target, patVal)
	case ast.PatternInvalid, ast.PatternIdent, ast.PatternRange, ast.PatternSlice, ast.PatternTuple:
		return false
	}

	return false
}

func matchComptimeVariantPattern(target comptimeVal, pat *ast.Pattern) bool {
	if target.kind != ctEnumVariant {
		return false
	}

	if pat.IsLeadingDot && pat.Name.IsValid() {
		return pat.Name.Name == target.variant
	}

	if len(pat.Path.Segments) == 0 {
		return false
	}

	return pat.Path.Segments[len(pat.Path.Segments)-1].Name == target.variant
}

const (
	maxComptimeCallDepth = 128
	maxComptimeSteps     = 100_000
)

func (state *analyzer) evalComptimeUint64(mod *Module, expr ast.Expr, span source.Span) (uint64, bool) {
	val, evalOK := state.evalComptimeExpr(mod, expr, nil, 0)
	if !evalOK {
		state.reportError(
			diagCodeInvalidConstExpr,
			"array length must be a compile-time constant expression",
			"cannot evaluate length at compile time",
			"",
			span,
		)

		return 0, false
	}

	uval, uintOK := val.asUint64()
	if !uintOK {
		state.reportError(
			diagCodeInvalidConstExpr,
			"array length must be a non-negative integer constant",
			"expected non-negative integer",
			"",
			span,
		)

		return 0, false
	}

	return uval, true
}

func (state *analyzer) evalComptimeExpr(
	mod *Module,
	expr ast.Expr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	if depth == 0 {
		state.comptimeSteps = 0
	}

	state.comptimeSteps++
	if expr == nil || depth > maxComptimeCallDepth || state.comptimeSteps > maxComptimeSteps {
		return ctInvalidVal(), false
	}

	if val, isLit, litOK := evalComptimeLiteral(expr); isLit {
		return val, litOK
	}

	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.evalComptimeExpr(mod, typed.Expr, env, depth+1)
	case *ast.IdentExpr:
		return state.evalComptimeIdent(mod, typed.Name, env, depth+1)
	case *ast.SelectorExpr:
		return state.evalComptimeSelector(mod, typed, env, depth+1)
	default:
		return state.evalComptimeOpOrCall(mod, expr, env, depth+1)
	}
}

func (state *analyzer) evalComptimeOpOrCall(
	mod *Module,
	expr ast.Expr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	switch typed := expr.(type) {
	case *ast.UnaryExpr:
		return state.evalComptimeUnary(mod, typed, env, depth)
	case *ast.BinaryExpr:
		return state.evalComptimeBinary(mod, typed, env, depth)
	case *ast.CallExpr:
		return state.evalComptimeCall(mod, typed, env, depth)
	case *ast.ArrayLitExpr:
		return state.evalComptimeArrayLit(mod, typed, env, depth)
	case *ast.IndexExpr:
		return state.evalComptimeIndex(mod, typed, env, depth)
	case *ast.SwitchExpr:
		return state.evalComptimeSwitchExpr(mod, typed, env, depth)
	default:
		return ctInvalidVal(), false
	}
}

func evalComptimeLiteral(expr ast.Expr) (comptimeVal, bool, bool) {
	switch typed := expr.(type) {
	case *ast.BoolLit:
		return ctBoolVal(typed.Value), true, true
	case *ast.IntLit:
		kind := IntKindFromSuffix(typed.Suffix)

		if typed.Suffix.IsSigned() {
			if typed.Value > math.MaxInt64 {
				return ctInvalidVal(), true, false
			}

			return ctTypedIntVal(int64(typed.Value), kind), true, true
		}

		return ctTypedUintVal(typed.Value, kind), true, true
	case *ast.ByteLit:
		return ctTypedUintVal(uint64(typed.Value), UInt8), true, true
	case *ast.FloatLit:
		return ctFloatVal(typed.Value), true, true
	case *ast.StringLit:
		return ctBytesVal(typed.Value), true, true
	default:
		return ctInvalidVal(), false, false
	}
}

func (state *analyzer) evalComptimeIdent(
	mod *Module,
	name string,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	if env != nil {
		if val, ok := env[name]; ok {
			return val, true
		}
	}

	if consts := state.comptimeConsts[mod.ID]; consts != nil {
		if val, ok := consts[name]; ok {
			return val, true
		}
	}

	return state.evalModuleConstDecl(mod, name, depth)
}

func (state *analyzer) evalModuleConstDecl(mod *Module, name string, depth int) (comptimeVal, bool) {
	if mod.AST == nil {
		return ctInvalidVal(), false
	}

	for _, decl := range mod.AST.Decls {
		cDecl, ok := decl.(*ast.ConstDecl)
		if !ok || cDecl.Name.Name != name || cDecl.Init == nil || len(cDecl.Attributes) != 0 {
			continue
		}

		val, evalOK := state.evalComptimeExpr(mod, cDecl.Init, nil, depth+1)
		if !evalOK {
			continue
		}

		if state.comptimeConsts[mod.ID] == nil {
			state.comptimeConsts[mod.ID] = make(map[string]comptimeVal)
		}

		state.comptimeConsts[mod.ID][name] = val

		return val, true
	}

	return ctInvalidVal(), false
}

func (state *analyzer) evalComptimeSelector(
	mod *Module,
	sel *ast.SelectorExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	if val, ok := state.evalBuiltinTargetSelector(sel); ok {
		return val, true
	}

	if val, ok := state.evalImportedConstSelector(mod, sel); ok {
		return val, true
	}

	baseVal, okBase := state.evalComptimeExpr(mod, sel.BaseExpr, env, depth+1)
	if okBase && baseVal.kind == ctStruct && baseVal.fields != nil {
		if fieldVal, exists := baseVal.fields[sel.Member.Name]; exists {
			return fieldVal, true
		}
	}

	return ctInvalidVal(), false
}

func (state *analyzer) evalBuiltinTargetSelector(sel *ast.SelectorExpr) (comptimeVal, bool) {
	inner, ok := sel.BaseExpr.(*ast.SelectorExpr)
	if !ok {
		return ctInvalidVal(), false
	}

	root, okRoot := inner.BaseExpr.(*ast.IdentExpr)
	if !okRoot || root.Name != builtinModulePath {
		return ctInvalidVal(), false
	}

	if inner.Member.Name == "target" {
		return state.evalBuiltinTargetField(sel.Member.Name)
	}

	if inner.Member.Name == typeNameArch {
		return ctEnumVal(typeNameArch, sel.Member.Name), true
	}

	if inner.Member.Name == "OS" {
		return ctEnumVal("OS", sel.Member.Name), true
	}

	return ctInvalidVal(), false
}

func (state *analyzer) evalBuiltinTargetField(fieldName string) (comptimeVal, bool) {
	spec := state.program.Target
	if spec.PointerSize == 0 {
		spec = target.LinuxAMD64()
	}

	switch fieldName {
	case fieldNameArch:
		return ctEnumVal(typeNameArch, targetArchVariant(spec.Arch)), true
	case "os":
		return ctEnumVal("OS", targetOSVariant(spec.OS)), true
	case "pointer_width":
		return ctUintVal(spec.PointerBits()), true
	default:
		return ctInvalidVal(), false
	}
}

func targetArchVariant(arch target.Arch) string {
	switch arch {
	case target.ArchX86_64:
		return "X86_64"
	case target.ArchAArch64:
		return "Arm64"
	case target.ArchWasm32:
		return "Wasm32"
	default:
		return "X86_64"
	}
}

func targetOSVariant(osKind target.OS) string {
	switch osKind {
	case target.OSLinux:
		return "Linux"
	case target.OSFreestanding:
		return "Freestanding"
	case target.OSWasi:
		return "Wasi"
	case target.OSUEFI:
		return "UEFI"
	case target.OSMacOS:
		return "MacOS"
	case target.OSWindows:
		return "Windows"
	default:
		return "Linux"
	}
}

func (state *analyzer) evalImportedConstSelector(mod *Module, sel *ast.SelectorExpr) (comptimeVal, bool) {
	baseIdent, ok := sel.BaseExpr.(*ast.IdentExpr)
	if !ok {
		return ctInvalidVal(), false
	}

	targetMod := state.findImportedModuleByAlias(mod, baseIdent.Name)
	if targetMod == nil {
		return ctInvalidVal(), false
	}

	consts := state.comptimeConsts[targetMod.ID]
	if consts == nil {
		return ctInvalidVal(), false
	}

	val, exists := consts[sel.Member.Name]
	if !exists {
		return ctInvalidVal(), false
	}

	return val, true
}

func (state *analyzer) findImportedModuleByAlias(mod *Module, alias string) *Module {
	if mod == nil || mod.AST == nil {
		return nil
	}

	for _, imp := range mod.AST.Imports() {
		if !imp.Path.IsValid() {
			continue
		}

		bindName := imp.Path.Segments[len(imp.Path.Segments)-1].Name
		if imp.Alias != nil && imp.Alias.IsValid() {
			bindName = imp.Alias.Name
		}

		if bindName == alias {
			if targetID, ok := mod.Imports[imp.Path.String()]; ok {
				return state.program.ModulesByID[targetID]
			}
		}
	}

	return nil
}

func (state *analyzer) evalComptimeUnary(
	mod *Module,
	unary *ast.UnaryExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	val, ok := state.evalComptimeExpr(mod, unary.Operand, env, depth+1)
	if !ok {
		return ctInvalidVal(), false
	}

	switch unary.Op {
	case ast.UnaryNot:
		if val.kind == ctBool {
			return ctBoolVal(!val.boolVal), true
		}
	case ast.UnaryNeg:
		return applyComptimeNeg(val)
	case ast.UnaryBitNot:
		return applyComptimeBitNot(val)
	case ast.UnaryPlus:
		return val, true
	case ast.UnaryInvalid, ast.UnaryAddr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeNeg(val comptimeVal) (comptimeVal, bool) {
	if val.kind == ctInt {
		kind := effectiveSignedKind(val.intKind)
		if val.intVal == kind.MinSigned() {
			return ctInvalidVal(), false
		}

		return ctTypedIntVal(-val.intVal, kind), true
	}

	if val.kind == ctFloat {
		return ctFloatVal(-val.floatVal), true
	}

	return ctInvalidVal(), false
}

func applyComptimeBitNot(val comptimeVal) (comptimeVal, bool) {
	if val.kind == ctInt {
		return ctIntVal(^val.intVal), true
	}

	if val.kind == ctUint {
		return ctUintVal(^val.uintVal), true
	}

	return ctInvalidVal(), false
}

func (state *analyzer) evalComptimeBinary(
	mod *Module,
	bin *ast.BinaryExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	left, okL := state.evalComptimeExpr(mod, bin.Left, env, depth+1)
	if !okL {
		return ctInvalidVal(), false
	}

	if bin.Op == ast.BinaryAnd && left.kind == ctBool && !left.boolVal {
		return ctBoolVal(false), true
	}

	if bin.Op == ast.BinaryOr && left.kind == ctBool && left.boolVal {
		return ctBoolVal(true), true
	}

	right, okR := state.evalComptimeExpr(mod, bin.Right, env, depth+1)
	if !okR {
		return ctInvalidVal(), false
	}

	return applyComptimeBinaryOp(bin.Op, left, right)
}

func applyComptimeBinaryOp(binOp ast.BinaryOp, left, right comptimeVal) (comptimeVal, bool) {
	if res, handled, ok := applyComptimeLogicOrEqOp(binOp, left, right); handled {
		return res, ok
	}

	if left.kind == ctUint && right.kind == ctUint {
		return applyComptimeUintOp(binOp, left.uintVal, right.uintVal, effectiveUnsignedKind(left.intKind, right.intKind))
	}

	if left.kind == ctInt && right.kind == ctInt {
		return applyComptimeIntOp(binOp, left.intVal, right.intVal, effectiveSignedKindPair(left.intKind, right.intKind))
	}

	if left.kind == ctFloat && right.kind == ctFloat {
		return applyComptimeFloatOp(binOp, left.floatVal, right.floatVal)
	}

	return ctInvalidVal(), false
}

func applyComptimeLogicOrEqOp(binOp ast.BinaryOp, left, right comptimeVal) (comptimeVal, bool, bool) {
	switch binOp {
	case ast.BinaryAnd, ast.BinaryOr:
		return applyComptimeBoolLogic(binOp, left, right)
	case ast.BinaryEq:
		return ctBoolVal(comptimeValsEqual(left, right)), true, true
	case ast.BinaryNe:
		return ctBoolVal(!comptimeValsEqual(left, right)), true, true
	case ast.BinaryInvalid, ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return ctInvalidVal(), false, false
	}

	return ctInvalidVal(), false, false
}

func applyComptimeBoolLogic(binOp ast.BinaryOp, left, right comptimeVal) (comptimeVal, bool, bool) {
	if left.kind != ctBool || right.kind != ctBool {
		return ctInvalidVal(), true, false
	}

	if binOp == ast.BinaryAnd {
		return ctBoolVal(left.boolVal && right.boolVal), true, true
	}

	return ctBoolVal(left.boolVal || right.boolVal), true, true
}

func comptimeValsEqual(left, right comptimeVal) bool {
	if left.kind != right.kind {
		return false
	}

	switch left.kind {
	case ctBool:
		return left.boolVal == right.boolVal
	case ctInt:
		return left.intVal == right.intVal
	case ctUint:
		return left.uintVal == right.uintVal
	case ctFloat:
		return left.floatVal == right.floatVal
	case ctEnumVariant:
		return left.enumName == right.enumName && left.variant == right.variant
	case ctBytes:
		return bytes.Equal(left.bytesVal, right.bytesVal)
	case ctInvalid, ctArray, ctStruct:
		return false
	}

	return false
}

func effectiveSignedKind(kind IntKind) IntKind {
	if kind.IsSigned() {
		return kind
	}

	return Int64
}

func effectiveSignedKindPair(left, right IntKind) IntKind {
	if left.IsSigned() {
		return left
	}

	if right.IsSigned() {
		return right
	}

	return Int64
}

func effectiveUnsignedKind(left, right IntKind) IntKind {
	if left != IntInvalid && !left.IsSigned() {
		return left
	}

	if right != IntInvalid && !right.IsSigned() {
		return right
	}

	return USize
}

func unsignedKindMax(kind IntKind) uint64 {
	if width := kind.BitWidth(); width > 0 && width < bitWidth64 {
		return (uint64(1) << uint(width)) - 1
	}

	return math.MaxUint64
}

func applyComptimeUintOp(binOp ast.BinaryOp, lhs, rhs uint64, kind IntKind) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return applyComptimeUintArith(binOp, lhs, rhs, kind)
	case ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe:
		return applyComptimeUintCompare(binOp, lhs, rhs)
	case ast.BinaryBitAnd, ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryShl, ast.BinaryShr:
		return applyComptimeUintBitwise(binOp, lhs, rhs, kind)
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeUintArith(binOp ast.BinaryOp, lhs, rhs uint64, kind IntKind) (comptimeVal, bool) {
	maxVal := unsignedKindMax(kind)

	switch binOp {
	case ast.BinaryAdd:
		return checkedUintAdd(lhs, rhs, maxVal, kind)
	case ast.BinarySub:
		return checkedUintSub(lhs, rhs, kind)
	case ast.BinaryMul:
		return checkedUintMul(lhs, rhs, maxVal, kind)
	case ast.BinaryDiv:
		return checkedUintDiv(lhs, rhs, kind)
	case ast.BinaryRem:
		return checkedUintRem(lhs, rhs, kind)
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func checkedUintAdd(lhs, rhs, maxVal uint64, kind IntKind) (comptimeVal, bool) {
	if rhs > maxVal-lhs {
		return ctInvalidVal(), false
	}

	return ctTypedUintVal(lhs+rhs, kind), true
}

func checkedUintSub(lhs, rhs uint64, kind IntKind) (comptimeVal, bool) {
	if rhs > lhs {
		return ctInvalidVal(), false
	}

	return ctTypedUintVal(lhs-rhs, kind), true
}

func checkedUintMul(lhs, rhs, maxVal uint64, kind IntKind) (comptimeVal, bool) {
	if lhs != 0 && rhs > maxVal/lhs {
		return ctInvalidVal(), false
	}

	return ctTypedUintVal(lhs*rhs, kind), true
}

func checkedUintDiv(lhs, rhs uint64, kind IntKind) (comptimeVal, bool) {
	if rhs == 0 {
		return ctInvalidVal(), false
	}

	return ctTypedUintVal(lhs/rhs, kind), true
}

func checkedUintRem(lhs, rhs uint64, kind IntKind) (comptimeVal, bool) {
	if rhs == 0 {
		return ctInvalidVal(), false
	}

	return ctTypedUintVal(lhs%rhs, kind), true
}

func applyComptimeUintCompare(binOp ast.BinaryOp, lhs, rhs uint64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryLt:
		return ctBoolVal(lhs < rhs), true
	case ast.BinaryLe:
		return ctBoolVal(lhs <= rhs), true
	case ast.BinaryGt:
		return ctBoolVal(lhs > rhs), true
	case ast.BinaryGe:
		return ctBoolVal(lhs >= rhs), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeUintBitwise(binOp ast.BinaryOp, lhs, rhs uint64, kind IntKind) (comptimeVal, bool) {
	width := uint64(bitWidth64)
	if bitW := kind.BitWidth(); bitW > 0 {
		width = uint64(bitW)
	}

	switch binOp {
	case ast.BinaryBitAnd:
		return ctTypedUintVal(lhs&rhs, kind), true
	case ast.BinaryBitOr:
		return ctTypedUintVal(lhs|rhs, kind), true
	case ast.BinaryBitXor:
		return ctTypedUintVal(lhs^rhs, kind), true
	case ast.BinaryShl:
		if rhs >= width {
			return ctInvalidVal(), false
		}

		return ctTypedUintVal((lhs<<rhs)&unsignedKindMax(kind), kind), true
	case ast.BinaryShr:
		if rhs >= width {
			return ctInvalidVal(), false
		}

		return ctTypedUintVal(lhs>>rhs, kind), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeIntOp(binOp ast.BinaryOp, lhs, rhs int64, kind IntKind) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return applyComptimeIntArith(binOp, lhs, rhs, kind)
	case ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe:
		return applyComptimeIntCompare(binOp, lhs, rhs)
	case ast.BinaryBitAnd, ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryShl, ast.BinaryShr:
		return applyComptimeIntBitwise(binOp, lhs, rhs)
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeIntArith(binOp ast.BinaryOp, lhs, rhs int64, kind IntKind) (comptimeVal, bool) {
	minVal := kind.MinSigned()
	maxVal := maxSignedForKind(kind)

	switch binOp {
	case ast.BinaryAdd:
		return checkedSignedAdd(lhs, rhs, minVal, maxVal, kind)
	case ast.BinarySub:
		return checkedSignedSub(lhs, rhs, minVal, maxVal, kind)
	case ast.BinaryMul:
		return checkedSignedMulVal(lhs, rhs, minVal, maxVal, kind)
	case ast.BinaryDiv:
		return checkedSignedDiv(lhs, rhs, minVal, kind)
	case ast.BinaryRem:
		return checkedSignedRem(lhs, rhs, minVal, kind)
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func checkedSignedAdd(lhs, rhs, minVal, maxVal int64, kind IntKind) (comptimeVal, bool) {
	if (rhs > 0 && lhs > maxVal-rhs) || (rhs < 0 && lhs < minVal-rhs) {
		return ctInvalidVal(), false
	}

	return ctTypedIntVal(lhs+rhs, kind), true
}

func checkedSignedSub(lhs, rhs, minVal, maxVal int64, kind IntKind) (comptimeVal, bool) {
	if (rhs < 0 && lhs > maxVal+rhs) || (rhs > 0 && lhs < minVal+rhs) {
		return ctInvalidVal(), false
	}

	return ctTypedIntVal(lhs-rhs, kind), true
}

func checkedSignedDiv(lhs, rhs, minVal int64, kind IntKind) (comptimeVal, bool) {
	if rhs == 0 || (lhs == minVal && rhs == -1) {
		return ctInvalidVal(), false
	}

	return ctTypedIntVal(lhs/rhs, kind), true
}

func checkedSignedRem(lhs, rhs, minVal int64, kind IntKind) (comptimeVal, bool) {
	if rhs == 0 || (lhs == minVal && rhs == -1) {
		return ctInvalidVal(), false
	}

	return ctTypedIntVal(lhs%rhs, kind), true
}

func checkedSignedMulVal(lhs, rhs, minVal, maxVal int64, kind IntKind) (comptimeVal, bool) {
	if lhs == 0 || rhs == 0 {
		return ctTypedIntVal(0, kind), true
	}

	if sameSignMulOverflows(lhs, rhs, maxVal) || diffSignMulOverflows(lhs, rhs, minVal) {
		return ctInvalidVal(), false
	}

	return ctTypedIntVal(lhs*rhs, kind), true
}

func sameSignMulOverflows(lhs, rhs, maxVal int64) bool {
	if lhs > 0 && rhs > 0 {
		return lhs > maxVal/rhs
	}

	if lhs < 0 && rhs < 0 {
		return lhs < maxVal/rhs
	}

	return false
}

func diffSignMulOverflows(lhs, rhs, minVal int64) bool {
	if lhs > 0 && rhs < 0 {
		return rhs < minVal/lhs
	}

	if lhs < 0 && rhs > 0 {
		return lhs < minVal/rhs
	}

	return false
}

func applyComptimeIntCompare(binOp ast.BinaryOp, lhs, rhs int64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryLt:
		return ctBoolVal(lhs < rhs), true
	case ast.BinaryLe:
		return ctBoolVal(lhs <= rhs), true
	case ast.BinaryGt:
		return ctBoolVal(lhs > rhs), true
	case ast.BinaryGe:
		return ctBoolVal(lhs >= rhs), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func (state *analyzer) evalComptimeCall(
	mod *Module,
	call *ast.CallExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	if val, handled, ok := state.evalComptimeSpecialCall(mod, call, env, depth); handled {
		return val, ok
	}

	targetMod, fnDecl := state.resolveComptimeFuncCallee(mod, call.Callee)
	if fnDecl == nil || fnDecl.Body == nil || len(call.Args) != len(fnDecl.Params) {
		return ctInvalidVal(), false
	}

	fnEnv, argsOK := state.bindComptimeCallArgs(mod, call, fnDecl.Params, env, depth)
	if !argsOK {
		return ctInvalidVal(), false
	}

	retVal, sig, blockOK := state.evalComptimeBlockWithFlow(targetMod, fnDecl.Body, fnEnv, depth+1)
	if !blockOK || sig != cfReturn {
		return ctInvalidVal(), false
	}

	return retVal, true
}

func (state *analyzer) bindComptimeCallArgs(
	mod *Module,
	call *ast.CallExpr,
	params []*ast.Param,
	env map[string]comptimeVal,
	depth int,
) (map[string]comptimeVal, bool) {
	fnEnv := make(map[string]comptimeVal, len(params))

	for idx, param := range params {
		if call.Args[idx].Label != nil && call.Args[idx].Label.IsValid() &&
			call.Args[idx].Label.Name != param.Name.Name {
			return nil, false
		}

		argVal, argOK := state.evalComptimeExpr(mod, call.Args[idx].Value, env, depth+1)
		if !argOK {
			return nil, false
		}

		fnEnv[param.Name.Name] = argVal
	}

	return fnEnv, true
}

func (state *analyzer) evalComptimeBinding(
	mod *Module,
	name string,
	initExpr ast.Expr,
	env map[string]comptimeVal,
	depth int,
) bool {
	val, ok := state.evalComptimeExpr(mod, initExpr, env, depth)
	if !ok {
		return false
	}

	env[name] = val

	return true
}

func (state *analyzer) evalComptimeAssignStmt(
	mod *Module,
	stmt *ast.AssignStmt,
	env map[string]comptimeVal,
	depth int,
) bool {
	ident, isIdent := stmt.Target.(*ast.IdentExpr)
	if !isIdent {
		return false
	}

	rhs, rhsOK := state.evalComptimeExpr(mod, stmt.Value, env, depth)
	if !rhsOK {
		return false
	}

	if stmt.Op == ast.Assign {
		env[ident.Name] = rhs

		return true
	}

	binOp, hasBin := stmt.Op.BinaryOp()
	cur, exists := env[ident.Name]

	if !hasBin || !exists {
		return false
	}

	next, opOK := applyComptimeBinaryOp(binOp, cur, rhs)
	if !opOK {
		return false
	}

	env[ident.Name] = next

	return true
}

func (state *analyzer) evalComptimeReturnStmt(
	mod *Module,
	stmt *ast.ReturnStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	if stmt.Value == nil {
		return ctInvalidVal(), true, true
	}

	val, ok := state.evalComptimeExpr(mod, stmt.Value, env, depth)
	if !ok {
		return ctInvalidVal(), false, false
	}

	return val, true, true
}
