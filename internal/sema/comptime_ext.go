package sema

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
)

type comptimeFlow uint8

const (
	cfNone comptimeFlow = iota
	cfReturn
	cfBreak
	cfContinue
)

func ctArrayVal(elems []comptimeVal) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctArray
	res.arrayVal = elems

	return res
}

func ctStructVal(name string, fields map[string]comptimeVal) comptimeVal {
	res := ctInvalidVal()
	res.kind = ctStruct
	res.structName = name
	res.fields = fields

	return res
}

func applyComptimeIntBitwise(binOp ast.BinaryOp, lhs, rhs int64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryBitAnd:
		return ctIntVal(lhs & rhs), true
	case ast.BinaryBitOr:
		return ctIntVal(lhs | rhs), true
	case ast.BinaryBitXor:
		return ctIntVal(lhs ^ rhs), true
	case ast.BinaryShl:
		if rhs < 0 {
			return ctInvalidVal(), false
		}

		return ctIntVal(lhs << uint64(rhs)), true
	case ast.BinaryShr:
		if rhs < 0 {
			return ctInvalidVal(), false
		}

		return ctIntVal(lhs >> uint64(rhs)), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func applyComptimeFloatOp(binOp ast.BinaryOp, lhs, rhs float64) (comptimeVal, bool) {
	switch binOp {
	case ast.BinaryAdd:
		return ctFloatVal(lhs + rhs), true
	case ast.BinarySub:
		return ctFloatVal(lhs - rhs), true
	case ast.BinaryMul:
		return ctFloatVal(lhs * rhs), true
	case ast.BinaryDiv:
		return ctFloatVal(lhs / rhs), true
	case ast.BinaryLt:
		return ctBoolVal(lhs < rhs), true
	case ast.BinaryLe:
		return ctBoolVal(lhs <= rhs), true
	case ast.BinaryGt:
		return ctBoolVal(lhs > rhs), true
	case ast.BinaryGe:
		return ctBoolVal(lhs >= rhs), true
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr, ast.BinaryRem:
		return ctInvalidVal(), false
	}

	return ctInvalidVal(), false
}

func (state *analyzer) evalComptimeArrayLit(
	mod *Module,
	lit *ast.ArrayLitExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	elems := make([]comptimeVal, len(lit.Elems))

	for idx, elemExpr := range lit.Elems {
		val, ok := state.evalComptimeExpr(mod, elemExpr, env, depth+1)
		if !ok {
			return ctInvalidVal(), false
		}

		elems[idx] = val
	}

	return ctArrayVal(elems), true
}

func (state *analyzer) evalComptimeIndex(
	mod *Module,
	idxExpr *ast.IndexExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	baseVal, okBase := state.evalComptimeExpr(mod, idxExpr.Target, env, depth+1)
	idxVal, okIdx := state.evalComptimeExpr(mod, idxExpr.Index, env, depth+1)

	if !okBase || !okIdx {
		return ctInvalidVal(), false
	}

	uIdx, okU := idxVal.asUint64()
	if !okU {
		return ctInvalidVal(), false
	}

	if baseVal.kind == ctArray && uIdx < uint64(len(baseVal.arrayVal)) {
		return baseVal.arrayVal[uIdx], true
	}

	if baseVal.kind == ctBytes && uIdx < uint64(len(baseVal.bytesVal)) {
		return ctUintVal(uint64(baseVal.bytesVal[uIdx])), true
	}

	return ctInvalidVal(), false
}

func (state *analyzer) evalComptimeSwitchExpr(
	mod *Module,
	switchExpr *ast.SwitchExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool) {
	targetVal, ok := state.evalComptimeExpr(mod, switchExpr.Target, env, depth+1)
	if !ok {
		return ctInvalidVal(), false
	}

	var defaultArm *ast.SwitchCase

	for _, arm := range switchExpr.Cases {
		if arm.IsDefault {
			defaultArm = arm

			continue
		}

		matched, armEnv := state.matchComptimeArmPatterns(mod, targetVal, arm.Patterns, env)
		if !matched {
			continue
		}

		if arm.Guard != nil {
			gVal, gOK := state.evalComptimeExpr(mod, arm.Guard, armEnv, depth+1)
			if !gOK || gVal.kind != ctBool || !gVal.boolVal {
				continue
			}
		}

		return state.evalComptimeExpr(mod, arm.Value, armEnv, depth+1)
	}

	if defaultArm != nil {
		return state.evalComptimeExpr(mod, defaultArm.Value, env, depth+1)
	}

	return ctInvalidVal(), false
}

func (state *analyzer) matchComptimeArmPatterns(
	mod *Module,
	target comptimeVal,
	patterns []*ast.Pattern,
	env map[string]comptimeVal,
) (bool, map[string]comptimeVal) {
	for _, pat := range patterns {
		if pat == nil {
			continue
		}

		if pat.Kind == ast.PatternIdent {
			nextEnv := maps.Clone(env)
			if nextEnv == nil {
				nextEnv = make(map[string]comptimeVal)
			}

			nextEnv[pat.Name.Name] = target

			return true, nextEnv
		}

		if pat.Kind == ast.PatternRange {
			if state.matchComptimeRangePattern(mod, target, pat, env) {
				return true, env
			}

			continue
		}

		if state.matchComptimePattern(mod, target, pat) {
			return true, env
		}
	}

	return false, env
}

func (state *analyzer) matchComptimeRangePattern(
	mod *Module,
	target comptimeVal,
	pat *ast.Pattern,
	env map[string]comptimeVal,
) bool {
	low, okLo := state.evalComptimeExpr(mod, pat.Literal, env, 1)
	high, okHi := state.evalComptimeExpr(mod, pat.RangeEnd, env, 1)

	if !okLo || !okHi || low.kind != target.kind || high.kind != target.kind {
		return false
	}

	switch target.kind {
	case ctInt:
		return inOrderedRange(target.intVal, low.intVal, high.intVal, pat.RangeExclusive)
	case ctUint:
		return inOrderedRange(target.uintVal, low.uintVal, high.uintVal, pat.RangeExclusive)
	case ctFloat:
		return inOrderedRange(target.floatVal, low.floatVal, high.floatVal, pat.RangeExclusive)
	case ctInvalid, ctBool, ctBytes, ctEnumVariant, ctArray, ctStruct:
		return false
	}

	return false
}

func inOrderedRange[T cmp.Ordered](val, low, high T, exclusive bool) bool {
	if exclusive {
		return val >= low && val < high
	}

	return val >= low && val <= high
}

func (state *analyzer) evalComptimeSpecialCall(
	mod *Module,
	call *ast.CallExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	if ident, ok := call.Callee.(*ast.IdentExpr); ok {
		return state.evalComptimeIdentSpecialCall(mod, ident.Name, call, env, depth)
	}

	if sel, ok := call.Callee.(*ast.SelectorExpr); ok {
		return state.evalComptimeSelectorSpecialCall(mod, sel, call)
	}

	return ctInvalidVal(), false, false
}

func (state *analyzer) evalComptimeIdentSpecialCall(
	mod *Module,
	name string,
	call *ast.CallExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	if name == builtinNameLen && len(call.Args) == 1 {
		return state.evalComptimeLenCall(mod, call.Args[0].Value, env, depth)
	}

	return state.tryEvalComptimeStructCtor(mod, name, call, env, depth)
}

func (state *analyzer) evalComptimeLenCall(
	mod *Module,
	argExpr ast.Expr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	argVal, argOK := state.evalComptimeExpr(mod, argExpr, env, depth+1)
	if !argOK {
		return ctInvalidVal(), true, false
	}

	if argVal.kind == ctArray {
		return ctUintVal(uint64(len(argVal.arrayVal))), true, true
	}

	if argVal.kind == ctBytes {
		return ctUintVal(uint64(len(argVal.bytesVal))), true, true
	}

	return ctInvalidVal(), true, false
}

func (state *analyzer) evalComptimeSelectorSpecialCall(
	mod *Module,
	sel *ast.SelectorExpr,
	call *ast.CallExpr,
) (comptimeVal, bool, bool) {
	root, okRoot := sel.BaseExpr.(*ast.IdentExpr)
	if !okRoot || root.Name != builtinModulePath {
		return ctInvalidVal(), false, false
	}

	switch sel.Member.Name {
	case builtinNameSizeOf, builtinNameAlignOf, builtinNameTypeInfo:
		return state.evalComptimeBuiltinTypeQuery(mod, sel.Member.Name, call.TypeArgs)
	default:
		return ctInvalidVal(), false, false
	}
}

func (state *analyzer) tryEvalComptimeStructCtor(
	mod *Module,
	name string,
	call *ast.CallExpr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	if mod == nil || mod.AST == nil {
		return ctInvalidVal(), false, false
	}

	for _, decl := range mod.AST.Decls {
		tDecl, ok := decl.(*ast.TypeDecl)
		if !ok || tDecl.Name.Name != name {
			continue
		}

		if _, isStruct := tDecl.Body.(*ast.StructType); !isStruct {
			return ctInvalidVal(), false, false
		}

		return state.evalComptimeStructFields(mod, name, call.Args, env, depth)
	}

	return ctInvalidVal(), false, false
}

func (state *analyzer) evalComptimeStructFields(
	mod *Module,
	name string,
	args []*ast.CallArg,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, bool, bool) {
	fields := make(map[string]comptimeVal, len(args))

	for _, arg := range args {
		if arg.Label == nil || !arg.Label.IsValid() {
			return ctInvalidVal(), true, false
		}

		val, valOK := state.evalComptimeExpr(mod, arg.Value, env, depth+1)
		if !valOK {
			return ctInvalidVal(), true, false
		}

		fields[arg.Label.Name] = val
	}

	return ctStructVal(name, fields), true, true
}

func (state *analyzer) evalComptimeBuiltinTypeQuery(
	mod *Module,
	opName string,
	typeArgs []ast.TypeExpr,
) (comptimeVal, bool, bool) {
	if len(typeArgs) != 1 || mod == nil || mod.Scope == nil {
		return ctInvalidVal(), true, false
	}

	prevMod := state.currentMod
	prevBag := state.bag
	state.currentMod = mod
	state.bag = nil
	resolved := state.resolveTypeExpr(typeArgs[0], mod.Scope)
	state.bag = prevBag
	state.currentMod = prevMod

	if resolved == nil || resolved.IsInvalid() {
		return ctInvalidVal(), true, false
	}

	switch opName {
	case builtinNameSizeOf:
		return ctUintVal(state.types.SizeOf(resolved)), true, true
	case builtinNameAlignOf:
		return ctUintVal(state.types.AlignOf(resolved)), true, true
	case builtinNameTypeInfo:
		return state.buildComptimeTypeInfo(resolved), true, true
	default:
		return ctInvalidVal(), true, false
	}
}

func (state *analyzer) buildComptimeTypeInfo(typ *Type) comptimeVal {
	fieldCount := uint64(0)

	var fieldVals []comptimeVal

	if typ.Kind == TypeStruct && typ.Struct != nil {
		fieldCount = uint64(len(typ.Struct.Fields))
		fieldVals = state.buildComptimeFieldInfos(typ.Struct)
	} else if typ.Kind == TypeEnum && typ.Enum != nil {
		fieldCount = uint64(len(typ.Enum.Variants))
	}

	kindName := typeInfoKindVariant(typ)

	return ctStructVal("TypeInfo", map[string]comptimeVal{
		fieldNameName:  ctBytesVal([]byte(typ.String())),
		fieldNameSize:  ctUintVal(state.types.SizeOf(typ)),
		fieldNameAlign: ctUintVal(state.types.AlignOf(typ)),
		"field_count":  ctUintVal(fieldCount),
		"is_signed":    ctBoolVal(typ.IsSignedInt()),
		"kind":         ctEnumVal("TypeKind", kindName),
		"fields":       ctArrayVal(fieldVals),
	})
}

func (state *analyzer) buildComptimeFieldInfos(structInfo *StructInfo) []comptimeVal {
	res := make([]comptimeVal, 0, len(structInfo.Fields))
	offset := uint64(0)

	for _, field := range structInfo.Fields {
		fAlign := state.types.AlignOf(field.Type)
		if fAlign > 1 {
			rem := offset % fAlign
			if rem != 0 {
				offset += fAlign - rem
			}
		}

		fSize := state.types.SizeOf(field.Type)
		res = append(res, ctStructVal(typeNameFieldInfo, map[string]comptimeVal{
			fieldNameName:     ctBytesVal([]byte(field.Name)),
			fieldNameTypeName: ctBytesVal([]byte(field.Type.String())),
			fieldNameOffset:   ctUintVal(offset),
			fieldNameSize:     ctUintVal(fSize),
			fieldNameIsPublic: ctBoolVal(field.Public),
		}))
		offset += fSize
	}

	return res
}

func typeInfoKindVariant(typ *Type) string {
	names := map[TypeKind]string{
		TypeVoid:     typeNameVoid,
		TypeNever:    typeNameNever,
		TypeBool:     "Bool",
		TypeInt:      "Int",
		TypeFloat:    "Float",
		TypeSlice:    "Slice",
		TypeArray:    "Array",
		TypePointer:  "Pointer",
		TypeStruct:   "Struct",
		TypeEnum:     "Enum",
		TypeDistinct: "Distinct",
		TypeFunc:     "Func",
		TypeDynTrait: "DynTrait",
	}

	if name, ok := names[typ.Kind]; ok {
		return name
	}

	return typeNameVoid
}

func (state *analyzer) resolveComptimeFuncCallee(mod *Module, callee ast.Expr) (*Module, *ast.FunctionDecl) {
	if ident, ok := callee.(*ast.IdentExpr); ok {
		return mod, state.comptimeFuncs[mod.ID][ident.Name]
	}

	sel, ok := callee.(*ast.SelectorExpr)
	if !ok {
		return nil, nil
	}

	root, okRoot := sel.BaseExpr.(*ast.IdentExpr)
	if !okRoot {
		return nil, nil
	}

	targetMod := state.findImportedModuleByAlias(mod, root.Name)
	if targetMod == nil {
		return nil, nil
	}

	fnDecl := state.comptimeFuncs[targetMod.ID][sel.Member.Name]
	if fnDecl == nil || !fnDecl.Public {
		return nil, nil
	}

	return targetMod, fnDecl
}

func (state *analyzer) evalComptimeBlockWithFlow(
	mod *Module,
	block *ast.BlockStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	if block == nil {
		return ctInvalidVal(), cfNone, true
	}

	for _, stmt := range block.Stmts {
		state.comptimeSteps++
		if state.comptimeSteps > maxComptimeSteps {
			return ctInvalidVal(), cfNone, false
		}

		retVal, sig, ok := state.evalComptimeStmtWithFlow(mod, stmt, env, depth)
		if !ok {
			return ctInvalidVal(), cfNone, false
		}

		if sig != cfNone {
			return retVal, sig, true
		}
	}

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalComptimeStmtWithFlow(
	mod *Module,
	stmt ast.Stmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	switch typed := stmt.(type) {
	case *ast.ConstDecl:
		ok := state.evalComptimeBinding(mod, typed.Name.Name, typed.Init, env, depth)

		return ctInvalidVal(), cfNone, ok
	case *ast.VarDecl:
		ok := state.evalComptimeBinding(mod, typed.Name.Name, typed.Init, env, depth)

		return ctInvalidVal(), cfNone, ok
	case *ast.AssignStmt:
		return state.evalComptimeAssignFlow(mod, typed, env, depth)
	case *ast.IncDecStmt:
		return state.evalComptimeIncDec(typed, env)
	case *ast.ReturnStmt:
		val, returned, ok := state.evalComptimeReturnStmt(mod, typed, env, depth)

		return val, boolToFlow(returned), ok
	case *ast.ExprStmt:
		_, ok := state.evalComptimeExpr(mod, typed.Expr, env, depth)

		return ctInvalidVal(), cfNone, ok
	default:
		return state.evalComptimeControlStmtFlow(mod, stmt, env, depth)
	}
}

func (state *analyzer) evalComptimeControlStmtFlow(
	mod *Module,
	stmt ast.Stmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	switch typed := stmt.(type) {
	case *ast.BreakStmt:
		return ctInvalidVal(), cfBreak, true
	case *ast.ContinueStmt:
		return ctInvalidVal(), cfContinue, true
	case *ast.IfStmt:
		return state.evalComptimeIfFlow(mod, typed, env, depth)
	case *ast.ForStmt:
		return state.evalComptimeForFlow(mod, typed, env, depth)
	case *ast.ForInStmt:
		return state.evalComptimeForInFlow(mod, typed, env, depth)
	case *ast.SwitchStmt:
		return state.evalComptimeSwitchFlow(mod, typed, env, depth)
	case *ast.BlockStmt:
		return state.evalComptimeBlockWithFlow(mod, typed, env, depth)
	default:
		return ctInvalidVal(), cfNone, false
	}
}

func boolToFlow(returned bool) comptimeFlow {
	if returned {
		return cfReturn
	}

	return cfNone
}

func (state *analyzer) evalComptimeAssignFlow(
	mod *Module,
	stmt *ast.AssignStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	if idxExpr, ok := stmt.Target.(*ast.IndexExpr); ok {
		return state.evalComptimeIndexAssignFlow(mod, idxExpr, stmt.Value, env, depth)
	}

	if selExpr, ok := stmt.Target.(*ast.SelectorExpr); ok {
		return state.evalComptimeFieldAssignFlow(mod, selExpr, stmt.Value, env, depth)
	}

	ok := state.evalComptimeAssignStmt(mod, stmt, env, depth)

	return ctInvalidVal(), cfNone, ok
}

func (state *analyzer) evalComptimeIndexAssignFlow(
	mod *Module,
	idxExpr *ast.IndexExpr,
	valueExpr ast.Expr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	arrIdent, okIdent := idxExpr.Target.(*ast.IdentExpr)
	if !okIdent {
		return ctInvalidVal(), cfNone, false
	}

	arrVal, exists := env[arrIdent.Name]
	idxVal, okIdx := state.evalComptimeExpr(mod, idxExpr.Index, env, depth)
	rhsVal, okRHS := state.evalComptimeExpr(mod, valueExpr, env, depth)

	uIdx, okU := idxVal.asUint64()
	if !exists || arrVal.kind != ctArray || !okIdx || !okRHS || !okU || uIdx >= uint64(len(arrVal.arrayVal)) {
		return ctInvalidVal(), cfNone, false
	}

	cloned := slices.Clone(arrVal.arrayVal)
	cloned[uIdx] = rhsVal
	env[arrIdent.Name] = ctArrayVal(cloned)

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalComptimeFieldAssignFlow(
	mod *Module,
	selExpr *ast.SelectorExpr,
	valueExpr ast.Expr,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	sIdent, okIdent := selExpr.BaseExpr.(*ast.IdentExpr)
	if !okIdent {
		return ctInvalidVal(), cfNone, false
	}

	sVal, exists := env[sIdent.Name]
	rhsVal, okRHS := state.evalComptimeExpr(mod, valueExpr, env, depth)

	if !exists || sVal.kind != ctStruct || !okRHS {
		return ctInvalidVal(), cfNone, false
	}

	cloned := maps.Clone(sVal.fields)
	cloned[selExpr.Member.Name] = rhsVal
	env[sIdent.Name] = ctStructVal(sVal.structName, cloned)

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalComptimeIncDec(
	stmt *ast.IncDecStmt,
	env map[string]comptimeVal,
) (comptimeVal, comptimeFlow, bool) {
	ident, ok := stmt.Target.(*ast.IdentExpr)
	if !ok {
		return ctInvalidVal(), cfNone, false
	}

	cur, exists := env[ident.Name]
	if !exists {
		return ctInvalidVal(), cfNone, false
	}

	delta := int64(1)
	if stmt.Op == ast.Dec {
		delta = -1
	}

	switch cur.kind {
	case ctInt:
		env[ident.Name] = ctIntVal(cur.intVal + delta)

		return ctInvalidVal(), cfNone, true
	case ctUint:
		if delta < 0 && cur.uintVal == 0 {
			return ctInvalidVal(), cfNone, false
		}

		if delta < 0 {
			env[ident.Name] = ctUintVal(cur.uintVal - 1)
		} else {
			env[ident.Name] = ctUintVal(cur.uintVal + 1)
		}

		return ctInvalidVal(), cfNone, true
	case ctInvalid, ctBool, ctFloat, ctBytes, ctEnumVariant, ctArray, ctStruct:
		return ctInvalidVal(), cfNone, false
	}

	return ctInvalidVal(), cfNone, false
}

func (state *analyzer) evalComptimeIfFlow(
	mod *Module,
	stmt *ast.IfStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	condVal, condOK := state.evalComptimeExpr(mod, stmt.Cond, env, depth)
	if !condOK || condVal.kind != ctBool {
		return ctInvalidVal(), cfNone, false
	}

	if condVal.boolVal {
		return state.evalComptimeBlockWithFlow(mod, stmt.Then, env, depth)
	}

	if stmt.Else != nil {
		return state.evalComptimeStmtWithFlow(mod, stmt.Else, env, depth)
	}

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalComptimeForFlow(
	mod *Module,
	stmt *ast.ForStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	if stmt.Init != nil {
		_, _, ok := state.evalComptimeStmtWithFlow(mod, stmt.Init, env, depth)
		if !ok {
			return ctInvalidVal(), cfNone, false
		}
	}

	for {
		keepGoing, okCond := state.evalComptimeForCond(mod, stmt.Cond, env, depth)
		if !okCond {
			return ctInvalidVal(), cfNone, false
		}

		if !keepGoing {
			break
		}

		retVal, sig, ok := state.evalComptimeBlockWithFlow(mod, stmt.Body, env, depth)
		if !ok {
			return ctInvalidVal(), cfNone, false
		}

		if sig == cfReturn {
			return retVal, cfReturn, true
		}

		if sig == cfBreak {
			break
		}

		if !state.evalComptimeForPost(mod, stmt.Post, env, depth) {
			return ctInvalidVal(), cfNone, false
		}
	}

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalComptimeForCond(
	mod *Module,
	cond ast.Expr,
	env map[string]comptimeVal,
	depth int,
) (bool, bool) {
	state.comptimeSteps++
	if state.comptimeSteps > maxComptimeSteps {
		return false, false
	}

	if cond == nil {
		return true, true
	}

	condVal, ok := state.evalComptimeExpr(mod, cond, env, depth)
	if !ok || condVal.kind != ctBool {
		return false, false
	}

	return condVal.boolVal, true
}

func (state *analyzer) evalComptimeForPost(
	mod *Module,
	post ast.Stmt,
	env map[string]comptimeVal,
	depth int,
) bool {
	if post == nil {
		return true
	}

	_, _, okPost := state.evalComptimeStmtWithFlow(mod, post, env, depth)

	return okPost
}

func (state *analyzer) evalComptimeForInFlow(
	mod *Module,
	stmt *ast.ForInStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	iterVal, ok := state.evalComptimeExpr(mod, stmt.Iter, env, depth)
	if !ok {
		return ctInvalidVal(), cfNone, false
	}

	var items []comptimeVal

	switch iterVal.kind {
	case ctArray:
		items = iterVal.arrayVal
	case ctBytes:
		items = make([]comptimeVal, len(iterVal.bytesVal))
		for idx, b := range iterVal.bytesVal {
			items[idx] = ctUintVal(uint64(b))
		}
	case ctInvalid, ctBool, ctInt, ctUint, ctFloat, ctEnumVariant, ctStruct:
		return ctInvalidVal(), cfNone, false
	}

	for _, item := range items {
		env[stmt.Binding.Name] = item

		retVal, sig, okBody := state.evalComptimeBlockWithFlow(mod, stmt.Body, env, depth)
		if !okBody {
			return ctInvalidVal(), cfNone, false
		}

		if sig == cfReturn {
			return retVal, cfReturn, true
		}

		if sig == cfBreak {
			break
		}
	}

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalComptimeSwitchFlow(
	mod *Module,
	stmt *ast.SwitchStmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	targetVal, ok := state.evalComptimeExpr(mod, stmt.Target, env, depth)
	if !ok {
		return ctInvalidVal(), cfNone, false
	}

	var defaultArm *ast.SwitchCase

	for _, arm := range stmt.Cases {
		if arm.IsDefault {
			defaultArm = arm

			continue
		}

		matched, armEnv := state.matchComptimeArmPatterns(mod, targetVal, arm.Patterns, env)
		if !matched {
			continue
		}

		if arm.Guard != nil {
			gVal, gOK := state.evalComptimeExpr(mod, arm.Guard, armEnv, depth)
			if !gOK || gVal.kind != ctBool || !gVal.boolVal {
				continue
			}
		}

		return state.evalComptimeStmtsSlice(mod, arm.Stmts, armEnv, depth)
	}

	if defaultArm != nil {
		return state.evalComptimeStmtsSlice(mod, defaultArm.Stmts, env, depth)
	}

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalComptimeStmtsSlice(
	mod *Module,
	stmts []ast.Stmt,
	env map[string]comptimeVal,
	depth int,
) (comptimeVal, comptimeFlow, bool) {
	for _, s := range stmts {
		retVal, sig, ok := state.evalComptimeStmtWithFlow(mod, s, env, depth)
		if !ok {
			return ctInvalidVal(), cfNone, false
		}

		if sig != cfNone {
			return retVal, sig, true
		}
	}

	return ctInvalidVal(), cfNone, true
}

func (state *analyzer) evalStaticForDecl(mod *Module, decl *ast.StaticForDecl) []ast.Decl {
	iterVal, ok := state.evalComptimeExpr(mod, decl.Iter, nil, 0)
	if !ok || iterVal.kind != ctArray {
		state.reportError(
			diagCodeInvalidConstExpr,
			"`static for` iterable must be a compile-time array",
			"cannot evaluate `static for` iterable at compile time",
			"",
			decl.Iter.Span(),
		)

		return nil
	}

	var result []ast.Decl

	for range iterVal.arrayVal {
		for _, bodyDecl := range decl.Body {
			clonedDecl := cloneDeclNode(bodyDecl)
			state.copyMacroHygiene(bodyDecl, clonedDecl)
			result = append(result, clonedDecl)
		}
	}

	return result
}

func (state *analyzer) checkStaticIfStmt(stmt *ast.StaticIfStmt) {
	val, ok := state.evalComptimeExpr(state.currentMod, stmt.Cond, nil, 0)
	if !ok || val.kind != ctBool {
		state.reportError(
			diagCodeInvalidConstExpr,
			"`static if` condition must evaluate to a compile-time `Bool`",
			"not a compile-time boolean expression",
			"",
			stmt.Cond.Span(),
		)

		return
	}

	if val.boolVal {
		state.checkBlock(stmt.Then)

		return
	}

	if stmt.ElseIf != nil {
		state.checkStaticIfStmt(stmt.ElseIf)

		return
	}

	if stmt.Else != nil {
		state.checkBlock(stmt.Else)
	}
}

func (state *analyzer) checkStaticSwitchStmt(stmt *ast.StaticSwitchStmt) {
	stmts, ok := state.evalStaticSwitchStmtBranch(state.currentMod, stmt, nil)
	if !ok {
		state.reportError(
			diagCodeInvalidConstExpr,
			"`static switch` target must be a compile-time constant expression",
			"cannot evaluate at compile time",
			"",
			stmt.Target.Span(),
		)

		return
	}

	for _, sub := range stmts {
		state.checkStmt(sub)
	}
}

func (state *analyzer) checkStaticForStmt(stmt *ast.StaticForStmt) {
	iterVal, ok := state.evalComptimeExpr(state.currentMod, stmt.Iter, nil, 0)
	if !ok || (iterVal.kind != ctArray && iterVal.kind != ctBytes) {
		state.reportError(
			diagCodeInvalidConstExpr,
			"`static for` iterable must be a compile-time constant array or string",
			"cannot evaluate at compile time",
			"",
			stmt.Iter.Span(),
		)

		return
	}

	elemType := state.staticForElemType(iterVal)

	loopScope := NewScope(state.currentScope)
	sym := newBaseSymbol(state.alloc.nextID(), SymConst, stmt.Binding.Name, state.currentMod.ID, stmt.Binding.Span)
	sym.Type = elemType
	sym.Decl = stmt
	_, _ = loopScope.Define(sym)
	state.currentMod.Info.Defs[stmt] = sym

	state.checkBlockStatements(stmt.Body, loopScope)
}

func (state *analyzer) staticForElemType(iterVal comptimeVal) *Type {
	if iterVal.kind == ctBytes {
		return state.types.Byte()
	}

	if len(iterVal.arrayVal) == 0 {
		return state.types.Int(Int64)
	}

	switch iterVal.arrayVal[0].kind {
	case ctUint:
		return state.types.Int(USize)
	case ctBool:
		return state.types.Bool()
	case ctFloat:
		return state.types.Float(Float64)
	case ctBytes:
		return state.types.ConstBytes()
	case ctInvalid, ctInt, ctEnumVariant, ctArray, ctStruct:
		return state.types.Int(Int64)
	}

	return state.types.Int(Int64)
}

func (state *analyzer) checkConstFuncPurity(call *ast.CallExpr, info *CallInfo) {
	if !state.inConstFunc() || info == nil {
		return
	}

	if info.Kind == CallBuiltin && isImpureComptimeBuiltin(info.Builtin) {
		state.reportError(
			diagCodeInvalidConstExpr,
			fmt.Sprintf("impure builtin `%s` cannot be called inside `const function`", info.Builtin.String()),
			"side-effecting call not allowed in `const function`",
			"",
			call.Span(),
		)

		return
	}

	if info.Kind == CallFunc && info.Target != nil {
		state.checkConstFuncCalleePurity(call, info.Target)
	}
}

func (state *analyzer) inConstFunc() bool {
	return state.currentFunc != nil && state.currentFunc.Symbol != nil && state.currentFunc.Symbol.IsConstFunc
}

func (state *analyzer) checkConstFuncCalleePurity(call *ast.CallExpr, target *Symbol) {
	if target.IsExtern {
		state.reportError(
			diagCodeInvalidConstExpr,
			fmt.Sprintf("extern function `%s` cannot be called inside `const function`", target.Name),
			"external call not allowed in `const function`",
			"",
			call.Span(),
		)

		return
	}

	if !target.IsConstFunc {
		state.reportError(
			diagCodeInvalidConstExpr,
			fmt.Sprintf("non-const function `%s` cannot be called inside `const function`", target.Name),
			"non-const call not allowed in `const function`",
			"mark the callee `const function` or remove the call from `const` context",
			call.Span(),
		)
	}
}

func isImpureComptimeBuiltin(builtinID BuiltinID) bool {
	impure := map[BuiltinID]bool{
		BuiltinSyscall0:      true,
		BuiltinSyscall1:      true,
		BuiltinSyscall2:      true,
		BuiltinSyscall3:      true,
		BuiltinSyscall4:      true,
		BuiltinSyscall5:      true,
		BuiltinSyscall6:      true,
		BuiltinTrap:          true,
		BuiltinVolatileLoad:  true,
		BuiltinVolatileStore: true,
		BuiltinAtomicLoad:    true,
		BuiltinAtomicStore:   true,
		BuiltinAtomicRmwAdd:  true,
		BuiltinAtomicRmwSub:  true,
		BuiltinAtomicRmwAnd:  true,
		BuiltinAtomicRmwOr:   true,
		BuiltinAtomicRmwXor:  true,
		BuiltinAtomicXchg:    true,
		BuiltinAtomicCmpXchg: true,
		BuiltinAtomicFence:   true,
	}

	return impure[builtinID]
}
