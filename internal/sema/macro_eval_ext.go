package sema

import (
	"fmt"
	"math"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

const maxMacroSteps = 100_000

type macroFlow uint8

const (
	mfNone macroFlow = iota
	mfReturn
	mfBreak
	mfContinue
)

func mvIntVal(v int64) macroVal {
	val := mvInvalidVal()
	val.kind = mvInt
	val.intVal = v

	return val
}

func mvBoolVal(v bool) macroVal {
	val := mvInvalidVal()
	val.kind = mvBool
	val.boolVal = v

	return val
}

func mvByteVal(v byte) macroVal {
	val := mvInvalidVal()
	val.kind = mvByte
	val.byteVal = v

	return val
}

func mvStringVal(s string) macroVal {
	val := mvInvalidVal()
	val.kind = mvString
	val.strVal = s

	return val
}

func (state *analyzer) stepMacro(span source.Span) bool {
	state.macroSteps++
	if state.macroSteps > maxMacroSteps {
		state.reportError(
			diagCodeMacroError,
			"macro evaluation exceeded maximum step budget",
			"possible infinite loop in macro",
			"",
			span,
		)

		return false
	}

	return true
}

func (state *analyzer) evalMacroBlockFlow(
	defMod *Module,
	block *ast.BlockStmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, macroFlow, bool) {
	if block == nil {
		return mvInvalidVal(), mfNone, true
	}

	for _, stmt := range block.Stmts {
		if !state.stepMacro(callSpan) {
			return mvInvalidVal(), mfNone, false
		}

		val, flow, ok := state.evalMacroStmtFlow(defMod, stmt, env, callSpan)
		if !ok {
			return mvInvalidVal(), mfNone, false
		}

		if flow != mfNone {
			return val, flow, true
		}
	}

	return mvInvalidVal(), mfNone, true
}

func (state *analyzer) evalMacroStmtFlow(
	defMod *Module,
	stmt ast.Stmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, macroFlow, bool) {
	switch typed := stmt.(type) {
	case *ast.VarDecl:
		ok := state.evalMacroBinding(defMod, typed.Name.Name, typed.Init, env, callSpan)

		return mvInvalidVal(), mfNone, ok
	case *ast.ConstDecl:
		ok := state.evalMacroBinding(defMod, typed.Name.Name, typed.Init, env, callSpan)

		return mvInvalidVal(), mfNone, ok
	case *ast.AssignStmt:
		return state.evalMacroAssignStmt(defMod, typed, env, callSpan)
	case *ast.IncDecStmt:
		return state.evalMacroIncDecStmt(typed, env)
	case *ast.ReturnStmt:
		val, ok := state.evalMacroExpr(defMod, typed.Value, env, callSpan)
		if !ok {
			return mvInvalidVal(), mfNone, false
		}

		return val, mfReturn, true
	case *ast.ExprStmt:
		_, ok := state.evalMacroExpr(defMod, typed.Expr, env, callSpan)

		return mvInvalidVal(), mfNone, ok
	default:
		return state.evalMacroControlStmtFlow(defMod, stmt, env, callSpan)
	}
}

func (state *analyzer) evalMacroControlStmtFlow(
	defMod *Module,
	stmt ast.Stmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, macroFlow, bool) {
	switch typed := stmt.(type) {
	case *ast.BreakStmt:
		return mvInvalidVal(), mfBreak, true
	case *ast.ContinueStmt:
		return mvInvalidVal(), mfContinue, true
	case *ast.IfStmt:
		return state.evalMacroIfStmt(defMod, typed, env, callSpan)
	case *ast.ForStmt:
		return state.evalMacroForStmt(defMod, typed, env, callSpan)
	case *ast.ForInStmt:
		return state.evalMacroForInFlow(defMod, typed, env, callSpan)
	case *ast.BlockStmt:
		return state.evalMacroBlockFlow(defMod, typed, env, callSpan)
	default:
		return mvInvalidVal(), mfNone, false
	}
}

func (state *analyzer) evalMacroAssignStmt(
	defMod *Module,
	stmt *ast.AssignStmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, macroFlow, bool) {
	ident, ok := stmt.Target.(*ast.IdentExpr)
	if !ok {
		return mvInvalidVal(), mfNone, false
	}

	rhs, okRHS := state.evalMacroExpr(defMod, stmt.Value, env, callSpan)
	if !okRHS {
		return mvInvalidVal(), mfNone, false
	}

	if stmt.Op == ast.Assign {
		env[ident.Name] = rhs

		return mvInvalidVal(), mfNone, true
	}

	cur, exists := env[ident.Name]
	binOp, hasBin := stmt.Op.BinaryOp()

	if !exists || !hasBin {
		return mvInvalidVal(), mfNone, false
	}

	next, okOp := applyMacroBinaryOp(binOp, cur, rhs)
	if !okOp {
		return mvInvalidVal(), mfNone, false
	}

	env[ident.Name] = next

	return mvInvalidVal(), mfNone, true
}

func (state *analyzer) evalMacroIncDecStmt(
	stmt *ast.IncDecStmt,
	env map[string]macroVal,
) (macroVal, macroFlow, bool) {
	ident, ok := stmt.Target.(*ast.IdentExpr)
	if !ok {
		return mvInvalidVal(), mfNone, false
	}

	cur, exists := env[ident.Name]
	if !exists || cur.kind != mvInt {
		return mvInvalidVal(), mfNone, false
	}

	if stmt.Op == ast.Dec {
		env[ident.Name] = mvIntVal(cur.intVal - 1)
	} else {
		env[ident.Name] = mvIntVal(cur.intVal + 1)
	}

	return mvInvalidVal(), mfNone, true
}

func (state *analyzer) evalMacroIfStmt(
	defMod *Module,
	stmt *ast.IfStmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, macroFlow, bool) {
	condVal, ok := state.evalMacroExpr(defMod, stmt.Cond, env, callSpan)
	if !ok || condVal.kind != mvBool {
		return mvInvalidVal(), mfNone, false
	}

	if condVal.boolVal {
		return state.evalMacroBlockFlow(defMod, stmt.Then, env, callSpan)
	}

	if stmt.Else != nil {
		return state.evalMacroStmtFlow(defMod, stmt.Else, env, callSpan)
	}

	return mvInvalidVal(), mfNone, true
}

func (state *analyzer) evalMacroForStmt(
	defMod *Module,
	stmt *ast.ForStmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, macroFlow, bool) {
	if stmt.Init != nil {
		if _, _, ok := state.evalMacroStmtFlow(defMod, stmt.Init, env, callSpan); !ok {
			return mvInvalidVal(), mfNone, false
		}
	}

	for {
		keepGoing, okCond := state.evalMacroForCond(defMod, stmt.Cond, env, callSpan)
		if !okCond {
			return mvInvalidVal(), mfNone, false
		}

		if !keepGoing {
			break
		}

		val, flow, ok := state.evalMacroBlockFlow(defMod, stmt.Body, env, callSpan)
		if !ok {
			return mvInvalidVal(), mfNone, false
		}

		if flow == mfReturn {
			return val, mfReturn, true
		}

		if flow == mfBreak {
			break
		}

		if !state.evalMacroForPost(defMod, stmt.Post, env, callSpan) {
			return mvInvalidVal(), mfNone, false
		}
	}

	return mvInvalidVal(), mfNone, true
}

func (state *analyzer) evalMacroForCond(
	defMod *Module,
	cond ast.Expr,
	env map[string]macroVal,
	callSpan source.Span,
) (bool, bool) {
	if !state.stepMacro(callSpan) {
		return false, false
	}

	if cond == nil {
		return true, true
	}

	condVal, ok := state.evalMacroExpr(defMod, cond, env, callSpan)
	if !ok || condVal.kind != mvBool {
		return false, false
	}

	return condVal.boolVal, true
}

func (state *analyzer) evalMacroForPost(
	defMod *Module,
	post ast.Stmt,
	env map[string]macroVal,
	callSpan source.Span,
) bool {
	if post == nil {
		return true
	}

	_, _, okPost := state.evalMacroStmtFlow(defMod, post, env, callSpan)

	return okPost
}

func (state *analyzer) evalMacroForInFlow(
	defMod *Module,
	stmt *ast.ForInStmt,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, macroFlow, bool) {
	iterVal, ok := state.evalMacroExpr(defMod, stmt.Iter, env, callSpan)
	if !ok || iterVal.kind != mvArgList {
		return mvInvalidVal(), mfNone, false
	}

	for _, item := range iterVal.argList {
		if !state.stepMacro(callSpan) {
			return mvInvalidVal(), mfNone, false
		}

		env[stmt.Binding.Name] = mvNamedArgVal(item)

		val, flow, bodyOK := state.evalMacroBlockFlow(defMod, stmt.Body, env, callSpan)
		if !bodyOK {
			return mvInvalidVal(), mfNone, false
		}

		if flow == mfReturn {
			return val, mfReturn, true
		}

		if flow == mfBreak {
			break
		}
	}

	return mvInvalidVal(), mfNone, true
}

func (state *analyzer) evalMacroExtendedExpr(
	defMod *Module,
	expr ast.Expr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	if val, handled, ok := evalMacroLiteralExpr(expr); handled {
		return val, ok
	}

	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.evalMacroExpr(defMod, typed.Expr, env, callSpan)
	case *ast.UnaryExpr:
		return state.evalMacroUnaryExpr(defMod, typed, env, callSpan)
	case *ast.BinaryExpr:
		return state.evalMacroBinaryExpr(defMod, typed, env, callSpan)
	case *ast.IndexExpr:
		return state.evalMacroIndexExpr(defMod, typed, env, callSpan)
	case *ast.SliceExpr:
		return state.evalMacroSliceExpr(defMod, typed, env, callSpan)
	default:
		return mvInvalidVal(), false
	}
}

func evalMacroLiteralExpr(expr ast.Expr) (macroVal, bool, bool) {
	switch typed := expr.(type) {
	case *ast.IntLit:
		if typed.Value > math.MaxInt64 {
			return mvInvalidVal(), true, false
		}

		return mvIntVal(int64(typed.Value)), true, true
	case *ast.BoolLit:
		return mvBoolVal(typed.Value), true, true
	case *ast.ByteLit:
		return mvByteVal(typed.Value), true, true
	case *ast.StringLit:
		return mvStringVal(string(typed.Value)), true, true
	default:
		return mvInvalidVal(), false, false
	}
}

func (state *analyzer) evalMacroUnaryExpr(
	defMod *Module,
	unary *ast.UnaryExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	val, ok := state.evalMacroExpr(defMod, unary.Operand, env, callSpan)
	if !ok {
		return mvInvalidVal(), false
	}

	switch unary.Op {
	case ast.UnaryNot:
		if val.kind == mvBool {
			return mvBoolVal(!val.boolVal), true
		}
	case ast.UnaryNeg:
		if val.kind == mvInt {
			return mvIntVal(-val.intVal), true
		}
	case ast.UnaryInvalid, ast.UnaryPlus, ast.UnaryBitNot, ast.UnaryAddr:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func (state *analyzer) evalMacroBinaryExpr(
	defMod *Module,
	bin *ast.BinaryExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	left, okL := state.evalMacroExpr(defMod, bin.Left, env, callSpan)
	if !okL {
		return mvInvalidVal(), false
	}

	if bin.Op == ast.BinaryAnd && left.kind == mvBool && !left.boolVal {
		return mvBoolVal(false), true
	}

	if bin.Op == ast.BinaryOr && left.kind == mvBool && left.boolVal {
		return mvBoolVal(true), true
	}

	right, okR := state.evalMacroExpr(defMod, bin.Right, env, callSpan)
	if !okR {
		return mvInvalidVal(), false
	}

	return applyMacroBinaryOp(bin.Op, left, right)
}

func applyMacroBinaryOp(binOp ast.BinaryOp, left, right macroVal) (macroVal, bool) {
	if left.kind != right.kind {
		return mvInvalidVal(), false
	}

	switch left.kind {
	case mvBool:
		return applyMacroBoolBinaryOp(binOp, left.boolVal, right.boolVal)
	case mvInt:
		return applyMacroIntBinaryOp(binOp, left.intVal, right.intVal)
	case mvByte:
		return applyMacroByteBinaryOp(binOp, left.byteVal, right.byteVal)
	case mvString:
		return applyMacroStringBinaryOp(binOp, left.strVal, right.strVal)
	case mvInvalid, mvExpr, mvStmt, mvDecl, mvIdent, mvBlock, mvStmtList, mvArgList, mvNamedArg:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func applyMacroBoolBinaryOp(op ast.BinaryOp, left, right bool) (macroVal, bool) {
	switch op {
	case ast.BinaryAnd:
		return mvBoolVal(left && right), true
	case ast.BinaryOr:
		return mvBoolVal(left || right), true
	case ast.BinaryEq:
		return mvBoolVal(left == right), true
	case ast.BinaryNe:
		return mvBoolVal(left != right), true
	case ast.BinaryInvalid, ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func applyMacroIntBinaryOp(op ast.BinaryOp, left, right int64) (macroVal, bool) {
	switch op {
	case ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return applyMacroIntArithOp(op, left, right)
	case ast.BinaryEq, ast.BinaryNe, ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe:
		return applyMacroIntCmpOp(op, left, right)
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func applyMacroIntArithOp(op ast.BinaryOp, left, right int64) (macroVal, bool) {
	switch op {
	case ast.BinaryAdd:
		return mvIntVal(left + right), true
	case ast.BinarySub:
		return mvIntVal(left - right), true
	case ast.BinaryMul:
		return mvIntVal(left * right), true
	case ast.BinaryDiv:
		if right == 0 {
			return mvInvalidVal(), false
		}

		return mvIntVal(left / right), true
	case ast.BinaryRem:
		if right == 0 {
			return mvInvalidVal(), false
		}

		return mvIntVal(left % right), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func applyMacroIntCmpOp(op ast.BinaryOp, left, right int64) (macroVal, bool) {
	switch op {
	case ast.BinaryEq:
		return mvBoolVal(left == right), true
	case ast.BinaryNe:
		return mvBoolVal(left != right), true
	case ast.BinaryLt:
		return mvBoolVal(left < right), true
	case ast.BinaryLe:
		return mvBoolVal(left <= right), true
	case ast.BinaryGt:
		return mvBoolVal(left > right), true
	case ast.BinaryGe:
		return mvBoolVal(left >= right), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func applyMacroByteBinaryOp(op ast.BinaryOp, left, right byte) (macroVal, bool) {
	switch op {
	case ast.BinaryEq:
		return mvBoolVal(left == right), true
	case ast.BinaryNe:
		return mvBoolVal(left != right), true
	case ast.BinaryLt:
		return mvBoolVal(left < right), true
	case ast.BinaryLe:
		return mvBoolVal(left <= right), true
	case ast.BinaryGt:
		return mvBoolVal(left > right), true
	case ast.BinaryGe:
		return mvBoolVal(left >= right), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func applyMacroStringBinaryOp(op ast.BinaryOp, left, right string) (macroVal, bool) {
	switch op {
	case ast.BinaryAdd:
		return mvStringVal(left + right), true
	case ast.BinaryEq:
		return mvBoolVal(left == right), true
	case ast.BinaryNe:
		return mvBoolVal(left != right), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr,
		ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return mvInvalidVal(), false
	}

	return mvInvalidVal(), false
}

func (state *analyzer) evalMacroIndexExpr(
	defMod *Module,
	idx *ast.IndexExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	base, okB := state.evalMacroExpr(defMod, idx.Target, env, callSpan)
	index, okI := state.evalMacroExpr(defMod, idx.Index, env, callSpan)

	if !okB || !okI || index.kind != mvInt || index.intVal < 0 {
		return mvInvalidVal(), false
	}

	if base.kind == mvString && int(index.intVal) < len(base.strVal) {
		return mvByteVal(base.strVal[index.intVal]), true
	}

	if base.kind == mvArgList && int(index.intVal) < len(base.argList) {
		return mvNamedArgVal(base.argList[index.intVal]), true
	}

	return mvInvalidVal(), false
}

func (state *analyzer) evalMacroSliceExpr(
	defMod *Module,
	sliceExpr *ast.SliceExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool) {
	base, okB := state.evalMacroExpr(defMod, sliceExpr.Target, env, callSpan)
	if !okB || base.kind != mvString {
		return mvInvalidVal(), false
	}

	low, okLow := state.evalMacroSliceBound(defMod, sliceExpr.Low, env, callSpan, 0)
	high, okHigh := state.evalMacroSliceBound(defMod, sliceExpr.High, env, callSpan, len(base.strVal))

	if !okLow || !okHigh || low < 0 || high < low || high > len(base.strVal) {
		return mvInvalidVal(), false
	}

	return mvStringVal(base.strVal[low:high]), true
}

func (state *analyzer) evalMacroSliceBound(
	defMod *Module,
	boundExpr ast.Expr,
	env map[string]macroVal,
	callSpan source.Span,
	defaultVal int,
) (int, bool) {
	if boundExpr == nil {
		return defaultVal, true
	}

	val, ok := state.evalMacroExpr(defMod, boundExpr, env, callSpan)
	if !ok || val.kind != mvInt {
		return 0, false
	}

	return int(val.intVal), true
}

func (state *analyzer) evalMacroGenericCall(
	defMod *Module,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	if ident, ok := call.Callee.(*ast.IdentExpr); ok && ident.Name == builtinNameLen && len(call.Args) == 1 {
		return state.evalMacroLenCall(defMod, call.Args[0].Value, env, callSpan)
	}

	sel, ok := call.Callee.(*ast.SelectorExpr)
	if !ok {
		return mvInvalidVal(), false, false
	}

	root, okRoot := sel.BaseExpr.(*ast.IdentExpr)
	if !okRoot || root.Name != "macro" {
		return mvInvalidVal(), false, false
	}

	return state.evalMacroModuleCall(defMod, sel.Member.Name, call, env, callSpan)
}

func (state *analyzer) evalMacroModuleCall(
	defMod *Module,
	methodName string,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	switch methodName {
	case "as_string":
		return state.evalMacroAsString(defMod, call, env, callSpan)
	case "string_lit":
		return state.evalMacroStringLit(defMod, call, env, callSpan)
	case "error":
		return state.evalMacroError(defMod, call, env, callSpan)
	case "byte_to_str":
		return state.evalMacroByteToStr(defMod, call, env, callSpan)
	case "fresh_ident":
		return state.evalMacroFreshIdent(defMod, call, env, callSpan)
	default:
		return mvInvalidVal(), false, false
	}
}

func (state *analyzer) evalMacroLenCall(
	defMod *Module,
	argExpr ast.Expr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	argVal, okArg := state.evalMacroExpr(defMod, argExpr, env, callSpan)
	if !okArg {
		return mvInvalidVal(), true, false
	}

	switch argVal.kind {
	case mvString:
		return mvIntVal(int64(len(argVal.strVal))), true, true
	case mvArgList:
		return mvIntVal(int64(len(argVal.argList))), true, true
	case mvInvalid, mvExpr, mvStmt, mvDecl, mvIdent, mvBlock, mvStmtList, mvNamedArg, mvInt, mvBool, mvByte:
		return mvInvalidVal(), true, false
	}

	return mvInvalidVal(), true, false
}

func (state *analyzer) evalMacroAsString(
	defMod *Module,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	if len(call.Args) != 1 {
		return mvInvalidVal(), true, false
	}

	argVal, ok := state.evalMacroExpr(defMod, call.Args[0].Value, env, callSpan)
	if !ok {
		return mvInvalidVal(), true, false
	}

	if argVal.kind == mvString {
		return argVal, true, true
	}

	if argVal.kind == mvExpr {
		if strLit, isLit := argVal.expr.(*ast.StringLit); isLit {
			return mvStringVal(string(strLit.Value)), true, true
		}

		state.reportError(
			diagCodeMacroError,
			"expected a string literal argument in macro invocation",
			"must be a compile-time string literal",
			"",
			argVal.expr.Span(),
		)

		return mvInvalidVal(), true, false
	}

	return mvInvalidVal(), true, false
}

func (state *analyzer) evalMacroStringLit(
	defMod *Module,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	if len(call.Args) != 1 {
		return mvInvalidVal(), true, false
	}

	argVal, ok := state.evalMacroExpr(defMod, call.Args[0].Value, env, callSpan)
	if !ok || argVal.kind != mvString {
		return mvInvalidVal(), true, false
	}

	lit := &ast.StringLit{
		Base:  astBase(callSpan),
		Raw:   fmt.Sprintf("%q", argVal.strVal),
		Value: []byte(argVal.strVal),
	}

	return mvExprVal(lit, false), true, true
}

func (state *analyzer) evalMacroError(
	defMod *Module,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	msg := "macro error"

	if len(call.Args) >= 1 {
		if argVal, ok := state.evalMacroExpr(defMod, call.Args[0].Value, env, callSpan); ok && argVal.kind == mvString {
			msg = argVal.strVal
		}
	}

	state.reportError(diagCodeMacroError, msg, "macro expansion failed here", "", callSpan)

	return mvInvalidVal(), true, false
}

func (state *analyzer) evalMacroByteToStr(
	defMod *Module,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	if len(call.Args) != 1 {
		return mvInvalidVal(), true, false
	}

	v, ok := state.evalMacroExpr(defMod, call.Args[0].Value, env, callSpan)
	if !ok || v.kind != mvByte {
		return mvInvalidVal(), true, false
	}

	return mvStringVal(string([]byte{v.byteVal})), true, true
}

func (state *analyzer) evalMacroFreshIdent(
	defMod *Module,
	call *ast.CallExpr,
	env map[string]macroVal,
	callSpan source.Span,
) (macroVal, bool, bool) {
	prefix := "tmp"

	if len(call.Args) == 1 {
		v, ok := state.evalMacroExpr(defMod, call.Args[0].Value, env, callSpan)
		if !ok || v.kind != mvString {
			return mvInvalidVal(), true, false
		}

		prefix = v.strVal
	}

	return mvIdentVal(ast.Ident{Name: state.nextHygieneName(prefix), Span: callSpan}), true, true
}

func (state *analyzer) stampMacroOrigins(node ast.Node, defModID ModuleID, skip map[ast.Node]bool) {
	if node == nil || !defModID.IsValid() {
		return
	}

	state.macroHygieneID++
	scopeMark := state.macroHygieneID

	ast.Walk(node, func(cur ast.Node) bool {
		if skip[cur] {
			return false
		}

		if ident, ok := cur.(*ast.IdentExpr); ok {
			if _, exists := state.macroOrigins[ident]; !exists {
				state.macroOrigins[ident] = defModID
			}

			state.macroScopes[ident] = append(state.macroScopes[ident], scopeMark)
		}

		return true
	})
}

func (state *analyzer) copyMacroHygiene(src, dst ast.Node) {
	if src == nil || dst == nil || len(state.macroOrigins) == 0 {
		return
	}

	srcIdents := collectIdentExprs(src)
	if len(srcIdents) == 0 {
		return
	}

	dstIdents := collectIdentExprs(dst)
	limit := min(len(srcIdents), len(dstIdents))

	for idx := range limit {
		orig := srcIdents[idx]
		copied := dstIdents[idx]

		if modID, hasOrigin := state.macroOrigins[orig]; hasOrigin {
			state.macroOrigins[copied] = modID
		}

		if scopes, hasScopes := state.macroScopes[orig]; hasScopes {
			state.macroScopes[copied] = slices.Clone(scopes)
		}
	}
}

func collectIdentExprs(node ast.Node) []*ast.IdentExpr {
	var idents []*ast.IdentExpr

	ast.Walk(node, func(cur ast.Node) bool {
		if ident, ok := cur.(*ast.IdentExpr); ok {
			idents = append(idents, ident)
		}

		return true
	})

	return idents
}
