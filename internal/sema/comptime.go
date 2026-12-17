package sema

import (
	"math"
	"runtime"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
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
)

type comptimeVal struct {
	kind     comptimeKind
	boolVal  bool
	intVal   int64
	uintVal  uint64
	floatVal float64
	bytesVal []byte
	enumName string
	variant  string
}

func ctInvalidVal() comptimeVal {
	return comptimeVal{
		kind:     ctInvalid,
		boolVal:  false,
		intVal:   0,
		uintVal:  0,
		floatVal: 0,
		bytesVal: nil,
		enumName: "",
		variant:  "",
	}
}

func ctBoolVal(val bool) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctBool
	res.boolVal = val

	return res
}

func ctIntVal(val int64) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctInt
	res.intVal = val

	return res
}

func ctUintVal(val uint64) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctUint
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
	case ctInvalid, ctBool, ctFloat, ctBytes, ctEnumVariant:
		return 0, false
	}

	return 0, false
}

func hostArchVariant() string {
	if runtime.GOARCH == "arm64" {
		return "Arm64"
	}

	return "X86_64"
}

func (state *analyzer) evaluateModuleConditionals(mod *Module) {
	if mod == nil || mod.AST == nil {
		return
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

	expanded := state.expandConditionalDecls(mod, mod.AST.Decls)
	mod.AST.Decls = expanded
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

func (state *analyzer) expandConditionalDecls(mod *Module, decls []ast.Decl) []ast.Decl {
	result := make([]ast.Decl, 0, len(decls))

	for _, decl := range decls {
		if !state.checkDeclAttributes(mod, decl) {
			continue
		}

		switch typed := decl.(type) {
		case *ast.StaticIfDecl:
			branch := state.evalStaticIfDecl(mod, typed)
			result = append(result, state.expandConditionalDecls(mod, branch)...)
		case *ast.StaticSwitchDecl:
			branch := state.evalStaticSwitchDecl(mod, typed)
			result = append(result, state.expandConditionalDecls(mod, branch)...)
		default:
			state.registerComptimeCandidate(mod, decl)
			result = append(result, decl)
		}
	}

	return result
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
		if target.kind != ctEnumVariant || len(pat.Path.Segments) == 0 {
			return false
		}

		variantName := pat.Path.Segments[len(pat.Path.Segments)-1].Name

		return variantName == target.variant
	case ast.PatternLiteral:
		patVal, ok := state.evalComptimeExpr(mod, pat.Literal, nil, 0)
		if !ok {
			return false
		}

		return comptimeValsEqual(target, patVal)
	case ast.PatternInvalid, ast.PatternIdent, ast.PatternRange:
		return false
	}

	return false
}

const maxComptimeCallDepth = 128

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
	if expr == nil || depth > maxComptimeCallDepth {
		return ctInvalidVal(), false
	}

	if val, isLit, litOK := evalComptimeLiteral(expr); isLit {
		return val, litOK
	}

	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.evalComptimeExpr(mod, typed.Expr, env, depth)
	case *ast.IdentExpr:
		return state.evalComptimeIdent(mod, typed.Name, env, depth)
	case *ast.SelectorExpr:
		return state.evalComptimeSelector(mod, typed, env, depth)
	default:
		return state.evalComptimeOpOrCall(mod, expr, env, depth)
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
	default:
		return ctInvalidVal(), false
	}
}

func evalComptimeLiteral(expr ast.Expr) (comptimeVal, bool, bool) {
	switch typed := expr.(type) {
	case *ast.BoolLit:
		return ctBoolVal(typed.Value), true, true
	case *ast.IntLit:
		if typed.Suffix.IsSigned() {
			if typed.Value > math.MaxInt64 {
				return ctInvalidVal(), true, false
			}

			return ctIntVal(int64(typed.Value)), true, true
		}

		return ctUintVal(typed.Value), true, true
	case *ast.ByteLit:
		return ctUintVal(uint64(typed.Value)), true, true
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
	if val, ok := evalBuiltinTargetSelector(sel); ok {
		return val, true
	}

	if val, ok := state.evalImportedConstSelector(mod, sel); ok {
		return val, true
	}

	_ = env
	_ = depth

	return ctInvalidVal(), false
}

func evalBuiltinTargetSelector(sel *ast.SelectorExpr) (comptimeVal, bool) {
	inner, ok := sel.BaseExpr.(*ast.SelectorExpr)
	if !ok {
		return ctInvalidVal(), false
	}

	root, okRoot := inner.BaseExpr.(*ast.IdentExpr)
	if !okRoot || root.Name != builtinModulePath {
		return ctInvalidVal(), false
	}

	if inner.Member.Name == "target" && sel.Member.Name == fieldNameArch {
		return ctEnumVal(typeNameArch, hostArchVariant()), true
	}

	if inner.Member.Name == typeNameArch {
		return ctEnumVal(typeNameArch, sel.Member.Name), true
	}

	return ctInvalidVal(), false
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
		if val.kind == ctInt {
			return ctIntVal(-val.intVal), true
		}

		if val.kind == ctFloat {
			return ctFloatVal(-val.floatVal), true
		}
	case ast.UnaryPlus:
		return val, true
	case ast.UnaryInvalid, ast.UnaryBitNot, ast.UnaryAddr:
		return ctInvalidVal(), false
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
		return applyComptimeUintOp(binOp, left.uintVal, right.uintVal)
	}

	if left.kind == ctInt && right.kind == ctInt {
		return applyComptimeIntOp(binOp, left.intVal, right.intVal)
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
	case ctInvalid, ctBytes:
		return false
	}

	return false
}

func applyComptimeUintOp(binOp ast.BinaryOp, lhs, rhs uint64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return applyComptimeUintArith(binOp, lhs, rhs)
	case ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe:
		return applyComptimeUintCompare(binOp, lhs, rhs)
	case ast.BinaryBitAnd, ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryShl, ast.BinaryShr:
		return applyComptimeUintBitwise(binOp, lhs, rhs)
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeUintArith(binOp ast.BinaryOp, lhs, rhs uint64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryAdd:
		return ctUintVal(lhs + rhs), true
	case ast.BinarySub:
		if rhs > lhs {
			return ctInvalidVal(), false
		}

		return ctUintVal(lhs - rhs), true
	case ast.BinaryMul:
		return ctUintVal(lhs * rhs), true
	case ast.BinaryDiv:
		if rhs == 0 {
			return ctInvalidVal(), false
		}

		return ctUintVal(lhs / rhs), true
	case ast.BinaryRem:
		if rhs == 0 {
			return ctInvalidVal(), false
		}

		return ctUintVal(lhs % rhs), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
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

func applyComptimeUintBitwise(binOp ast.BinaryOp, lhs, rhs uint64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryBitAnd:
		return ctUintVal(lhs & rhs), true
	case ast.BinaryBitOr:
		return ctUintVal(lhs | rhs), true
	case ast.BinaryBitXor:
		return ctUintVal(lhs ^ rhs), true
	case ast.BinaryShl:
		return ctUintVal(lhs << rhs), true
	case ast.BinaryShr:
		return ctUintVal(lhs >> rhs), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeIntOp(binOp ast.BinaryOp, lhs, rhs int64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return applyComptimeIntArith(binOp, lhs, rhs)
	case ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe:
		return applyComptimeIntCompare(binOp, lhs, rhs)
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeIntArith(binOp ast.BinaryOp, lhs, rhs int64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryAdd:
		return ctIntVal(lhs + rhs), true
	case ast.BinarySub:
		return ctIntVal(lhs - rhs), true
	case ast.BinaryMul:
		return ctIntVal(lhs * rhs), true
	case ast.BinaryDiv:
		if rhs == 0 {
			return ctInvalidVal(), false
		}

		return ctIntVal(lhs / rhs), true
	case ast.BinaryRem:
		if rhs == 0 {
			return ctInvalidVal(), false
		}

		return ctIntVal(lhs % rhs), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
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
	calleeIdent, isIdent := call.Callee.(*ast.IdentExpr)
	if !isIdent {
		return ctInvalidVal(), false
	}

	fnDecl, found := state.comptimeFuncs[mod.ID][calleeIdent.Name]
	if !found || fnDecl == nil || fnDecl.Body == nil || len(call.Args) != len(fnDecl.Params) {
		return ctInvalidVal(), false
	}

	fnEnv := make(map[string]comptimeVal, len(fnDecl.Params))

	for idx, param := range fnDecl.Params {
		argVal, argOK := state.evalComptimeExpr(mod, call.Args[idx].Value, env, depth+1)
		if !argOK {
			return ctInvalidVal(), false
		}

		fnEnv[param.Name.Name] = argVal
	}

	retVal, returned, blockOK := state.evalComptimeBlock(mod, fnDecl.Body, fnEnv, depth+1)
	if !blockOK || !returned {
		return ctInvalidVal(), false
	}

	return retVal, true
}

func (state *analyzer) evalComptimeBlock(
	mod *Module,
	block *ast.BlockStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	if block == nil {
		return ctInvalidVal(), false, true
	}

	for _, stmt := range block.Stmts {
		retVal, returned, ok := state.evalComptimeStmt(mod, stmt, env, depth)
		if !ok {
			return ctInvalidVal(), false, false
		}

		if returned {
			return retVal, true, true
		}
	}

	return ctInvalidVal(), false, true
}

func (state *analyzer) evalComptimeStmt(
	mod *Module,
	stmt ast.Stmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	switch typed := stmt.(type) {
	case *ast.ConstDecl:
		return state.evalComptimeBinding(mod, typed.Name.Name, typed.Init, env, depth)
	case *ast.VarDecl:
		return state.evalComptimeBinding(mod, typed.Name.Name, typed.Init, env, depth)
	case *ast.AssignStmt:
		return state.evalComptimeAssignStmt(mod, typed, env, depth)
	case *ast.ReturnStmt:
		return state.evalComptimeReturnStmt(mod, typed, env, depth)
	case *ast.IfStmt:
		return state.evalComptimeIfStmt(mod, typed, env, depth)
	case *ast.BlockStmt:
		return state.evalComptimeBlock(mod, typed, env, depth)
	default:
		return ctInvalidVal(), false, false
	}
}

func (state *analyzer) evalComptimeBinding(
	mod *Module,
	name string,
	initExpr ast.Expr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	val, ok := state.evalComptimeExpr(mod, initExpr, env, depth)
	if !ok {
		return ctInvalidVal(), false, false
	}

	env[name] = val

	return ctInvalidVal(), false, true
}

func (state *analyzer) evalComptimeAssignStmt(
	mod *Module,
	stmt *ast.AssignStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	ident, isIdent := stmt.Target.(*ast.IdentExpr)
	if !isIdent {
		return ctInvalidVal(), false, false
	}

	rhs, rhsOK := state.evalComptimeExpr(mod, stmt.Value, env, depth)
	if !rhsOK {
		return ctInvalidVal(), false, false
	}

	if stmt.Op == ast.Assign {
		env[ident.Name] = rhs

		return ctInvalidVal(), false, true
	}

	binOp, hasBin := stmt.Op.BinaryOp()
	cur, exists := env[ident.Name]

	if !hasBin || !exists {
		return ctInvalidVal(), false, false
	}

	next, opOK := applyComptimeBinaryOp(binOp, cur, rhs)
	if !opOK {
		return ctInvalidVal(), false, false
	}

	env[ident.Name] = next

	return ctInvalidVal(), false, true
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

func (state *analyzer) evalComptimeIfStmt(
	mod *Module,
	stmt *ast.IfStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	cond, ok := state.evalComptimeExpr(mod, stmt.Cond, env, depth)
	if !ok || cond.kind != ctBool {
		return ctInvalidVal(), false, false
	}

	if cond.boolVal {
		return state.evalComptimeBlock(mod, stmt.Then, env, depth)
	}

	if stmt.Else != nil {
		return state.evalComptimeStmt(mod, stmt.Else, env, depth)
	}

	return ctInvalidVal(), false, true
}
