package sema

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
)

const diagCodeEscapeViolation = "E0325"

// CaptureAtom represents a single capability reference (`s` or reach capability `v*`)
// in a System Capless capture set (Xu et al., OOPSLA 2025).
type CaptureAtom struct {
	Name    string
	IsReach bool
}

// CaptureSet represents a System Capless capture set (`^`, `^{}`, `^{s}`, `^{a, b*}`).
type CaptureSet struct {
	Universal bool
	Explicit  bool
	Atoms     []CaptureAtom
}

// PureCaptureSet returns an explicit empty capture set `^{}`.
func PureCaptureSet() *CaptureSet {
	return &CaptureSet{
		Universal: false,
		Explicit:  true,
		Atoms:     nil,
	}
}

// UniversalCaptureSet returns the root universal capability set `^`.
func UniversalCaptureSet() *CaptureSet {
	return &CaptureSet{
		Universal: true,
		Explicit:  true,
		Atoms:     nil,
	}
}

// SingleCaptureSet returns a capture set containing a single variable or reach capability.
func SingleCaptureSet(name string, isReach bool) *CaptureSet {
	return &CaptureSet{
		Universal: false,
		Explicit:  true,
		Atoms:     []CaptureAtom{{Name: name, IsReach: isReach}},
	}
}

// IsPure reports whether set captures no capabilities.
func (set *CaptureSet) IsPure() bool {
	return set == nil || (!set.Universal && len(set.Atoms) == 0)
}

// String renders set in System Capless surface syntax (`^`, `^{}`, `^{a, b*}`).
func (set *CaptureSet) String() string {
	if set == nil || !set.Explicit {
		return ""
	}

	if set.Universal {
		return "^"
	}

	if len(set.Atoms) == 0 {
		return "^{}"
	}

	parts := make([]string, len(set.Atoms))

	for idx, atom := range set.Atoms {
		if atom.IsReach {
			parts[idx] = atom.Name + "*"
		} else {
			parts[idx] = atom.Name
		}
	}

	return "^{" + strings.Join(parts, ", ") + "}"
}

// Union returns a new CaptureSet containing all capabilities from set and other.
func (set *CaptureSet) Union(other *CaptureSet) *CaptureSet {
	if set == nil || set.IsPure() {
		return cloneCaptureSet(other)
	}

	if other == nil || other.IsPure() {
		return cloneCaptureSet(set)
	}

	if set.Universal || other.Universal {
		return UniversalCaptureSet()
	}

	merged := make([]CaptureAtom, 0, len(set.Atoms)+len(other.Atoms))
	merged = append(merged, set.Atoms...)

	for _, atom := range other.Atoms {
		if !slices.Contains(merged, atom) {
			merged = append(merged, atom)
		}
	}

	return &CaptureSet{
		Universal: false,
		Explicit:  true,
		Atoms:     merged,
	}
}

func cloneCaptureSet(set *CaptureSet) *CaptureSet {
	if set == nil {
		return nil
	}

	return &CaptureSet{
		Universal: set.Universal,
		Explicit:  set.Explicit,
		Atoms:     slices.Clone(set.Atoms),
	}
}

// Subsumes reports whether every capability in sub is permitted by set under reachEnv.
func (set *CaptureSet) Subsumes(sub *CaptureSet, reachEnv map[string]*CaptureSet) bool {
	if sub == nil || sub.IsPure() {
		return true
	}

	if set == nil || !set.Explicit {
		return true
	}

	if set.Universal {
		return true
	}

	if sub.Universal {
		return false
	}

	for _, atom := range sub.Atoms {
		if !set.containsAtom(atom, reachEnv, make(map[string]bool)) {
			return false
		}
	}

	return true
}

func (set *CaptureSet) containsAtom(
	atom CaptureAtom,
	reachEnv map[string]*CaptureSet,
	visited map[string]bool,
) bool {
	if slices.Contains(set.Atoms, atom) {
		return true
	}

	// `v` is subsumed by `v*`.
	if !atom.IsReach && slices.Contains(set.Atoms, CaptureAtom{Name: atom.Name, IsReach: true}) {
		return true
	}

	// Check reach capabilities `r*` in set: if `atom` is reachable from `r`, it is subsumed.
	for _, allowed := range set.Atoms {
		if !allowed.IsReach {
			continue
		}

		if reachSetContains(allowed.Name, atom, reachEnv, visited) {
			return true
		}
	}

	return false
}

func reachSetContains(
	root string,
	target CaptureAtom,
	reachEnv map[string]*CaptureSet,
	visited map[string]bool,
) bool {
	if visited[root] {
		return false
	}

	visited[root] = true

	reached := reachEnv[root]
	if reached == nil || reached.IsPure() {
		return false
	}

	if reached.Universal {
		return true
	}

	for _, atom := range reached.Atoms {
		if atom == target || (!target.IsReach && atom.Name == target.Name) {
			return true
		}

		if reachSetContains(atom.Name, target, reachEnv, visited) {
			return true
		}
	}

	return false
}

// SubstituteCaptureSet replaces parameter capability names in set with argument capture sets.
func SubstituteCaptureSet(set *CaptureSet, paramMap map[string]*CaptureSet) *CaptureSet {
	if set == nil || set.IsPure() {
		return PureCaptureSet()
	}

	if set.Universal {
		return UniversalCaptureSet()
	}

	result := PureCaptureSet()

	for _, atom := range set.Atoms {
		if argCap, ok := paramMap[atom.Name]; ok {
			result = result.Union(argCap)
		} else {
			result = result.Union(SingleCaptureSet(atom.Name, atom.IsReach))
		}
	}

	return result
}

func (state *analyzer) resolveCapturingType(capType *ast.CapturingType, scope *Scope) *Type {
	inner := state.resolveTypeExpr(capType.Inner, scope)
	capSet := state.buildCaptureSet(capType, scope)
	state.currentMod.Info.TypeExprTypes[capType] = inner
	state.currentMod.Info.TypeExprCaptures[capType] = capSet

	return inner
}

func (state *analyzer) buildCaptureSet(capType *ast.CapturingType, scope *Scope) *CaptureSet {
	if capType.Universal {
		return UniversalCaptureSet()
	}

	atoms := make([]CaptureAtom, 0, len(capType.Captures))

	for _, ref := range capType.Captures {
		if !ref.Name.IsValid() {
			continue
		}

		if scope != nil {
			if _, ok := scope.LookupReadOnly(ref.Name.Name); !ok {
				state.reportError(
					diagCodeUndefinedSymbol,
					fmt.Sprintf("undefined capability `%s` in capture set", ref.Name.Name),
					"not found in scope",
					"reference a parameter or local variable name in `^{...}`",
					ref.Name.Span,
				)
			}
		}

		atom := CaptureAtom{Name: ref.Name.Name, IsReach: ref.IsReach}
		if !slices.Contains(atoms, atom) {
			atoms = append(atoms, atom)
		}
	}

	return &CaptureSet{
		Universal: false,
		Explicit:  true,
		Atoms:     atoms,
	}
}

func (state *analyzer) extractTypeExprCapture(expr ast.TypeExpr) *CaptureSet {
	if expr == nil {
		return nil
	}

	return state.currentMod.Info.TypeExprCaptures[expr]
}

// checkFuncCaptureSafety verifies System Capless capture-set discipline for a function body
// whenever explicit capture annotations are present on its signature.
func (state *analyzer) checkFuncCaptureSafety(fnInfo *FuncInfo) {
	fnType := extractFuncTypeForCapture(fnInfo)
	if fnType == nil {
		return
	}

	retCap := fnType.ReturnCapture
	if (retCap == nil || !retCap.Explicit) && len(state.currentMod.Info.TypeExprCaptures) == 0 {
		return
	}

	env := initParamCaptureEnv(fnType.Params)
	state.walkBlockCaptureCheck(fnInfo.Decl.Body, retCap, env)
}

func extractFuncTypeForCapture(fnInfo *FuncInfo) *FuncTypeInfo {
	if fnInfo == nil || fnInfo.Decl == nil || fnInfo.Decl.Body == nil {
		return nil
	}

	if fnInfo.Symbol == nil || fnInfo.Symbol.Type == nil {
		return nil
	}

	return fnInfo.Symbol.Type.Func
}

func initParamCaptureEnv(params []*ParamInfo) map[string]*CaptureSet {
	env := make(map[string]*CaptureSet, len(params))

	for _, param := range params {
		if param.Type != nil && typeCanCarryCapture(param.Type) {
			env[param.Name] = SingleCaptureSet(param.Name, false)
		} else {
			env[param.Name] = PureCaptureSet()
		}
	}

	return env
}

func typeCanCarryCapture(typ *Type) bool {
	if typ == nil || typ.IsInvalid() {
		return false
	}

	switch typ.Kind {
	case TypePointer, TypeSlice, TypeFunc:
		return true
	case TypeArray:
		return typeCanCarryCapture(typ.ArrayElem)
	case TypeDistinct:
		return typ.Distinct != nil && typeCanCarryCapture(typ.Distinct.Underlying)
	case TypeStruct, TypeEnum:
		return true
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat,
		TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return false
	}

	return false
}

func (state *analyzer) walkBlockCaptureCheck(
	block *ast.BlockStmt,
	retCap *CaptureSet,
	env map[string]*CaptureSet,
) {
	if block == nil {
		return
	}

	localEnv := maps.Clone(env)

	for _, stmt := range block.Stmts {
		state.walkStmtCaptureCheck(stmt, retCap, localEnv)
	}
}

func (state *analyzer) walkStmtCaptureCheck(
	stmt ast.Stmt,
	retCap *CaptureSet,
	env map[string]*CaptureSet,
) {
	switch typed := stmt.(type) {
	case *ast.VarDecl:
		state.recordLocalCapture(typed.Name, typed.Type, typed.Init, env)
	case *ast.ConstDecl:
		state.recordLocalCapture(typed.Name, typed.Type, typed.Init, env)
	case *ast.AssignStmt:
		state.checkAssignCapture(typed, env)
	case *ast.ReturnStmt:
		state.checkReturnCapture(typed, retCap, env)
	case *ast.BlockStmt:
		state.walkBlockCaptureCheck(typed, retCap, env)
	default:
		state.walkControlStmtCaptureCheck(stmt, retCap, env)
	}
}

func (state *analyzer) recordLocalCapture(
	name ast.Ident,
	typeExpr ast.TypeExpr,
	initExpr ast.Expr,
	env map[string]*CaptureSet,
) {
	if !name.IsValid() {
		return
	}

	initCap := state.evalExprCapture(initExpr, env)
	state.checkLocalCaptureAnnotation(typeExpr, initCap, initExpr, env)
	env[name.Name] = initCap
}

func (state *analyzer) walkControlStmtCaptureCheck(
	stmt ast.Stmt,
	retCap *CaptureSet,
	env map[string]*CaptureSet,
) {
	switch typed := stmt.(type) {
	case *ast.IfStmt:
		state.walkBlockCaptureCheck(typed.Then, retCap, env)

		if typed.Else != nil {
			state.walkStmtCaptureCheck(typed.Else, retCap, env)
		}
	case *ast.ForStmt:
		state.walkBlockCaptureCheck(typed.Body, retCap, env)
	case *ast.ForInStmt:
		state.walkBlockCaptureCheck(typed.Body, retCap, env)
	case *ast.WhileLetStmt:
		state.walkBlockCaptureCheck(typed.Body, retCap, env)
	case *ast.SwitchStmt:
		for _, arm := range typed.Cases {
			for _, armStmt := range arm.Stmts {
				state.walkStmtCaptureCheck(armStmt, retCap, env)
			}
		}
	}
}

func (state *analyzer) checkAssignCapture(stmt *ast.AssignStmt, env map[string]*CaptureSet) {
	rhsCap := state.evalExprCapture(stmt.Value, env)
	if ident, ok := stmt.Target.(*ast.IdentExpr); ok {
		env[ident.Name] = env[ident.Name].Union(rhsCap)
	}
}

func (state *analyzer) checkReturnCapture(
	stmt *ast.ReturnStmt,
	retCap *CaptureSet,
	env map[string]*CaptureSet,
) {
	if stmt.Value == nil || retCap == nil || !retCap.Explicit {
		return
	}

	actualCap := state.evalExprCapture(stmt.Value, env)
	if !retCap.Subsumes(actualCap, env) {
		state.reportError(
			diagCodeEscapeViolation,
			fmt.Sprintf(
				"returned value captures `%s`, which is not permitted by return capture set `%s`",
				actualCap.String(),
				retCap.String(),
			),
			"capture set escape violation",
			fmt.Sprintf("add captured capability to return type (e.g. `%s`) or avoid escaping it", actualCap.String()),
			stmt.Value.Span(),
		)
	}
}

func (state *analyzer) evalExprCapture(expr ast.Expr, env map[string]*CaptureSet) *CaptureSet {
	if expr == nil {
		return PureCaptureSet()
	}

	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return state.evalExprCapture(typed.Expr, env)
	case *ast.IdentExpr:
		return state.evalIdentCapture(typed, env)
	case *ast.UnaryExpr:
		return state.evalUnaryCapture(typed, env)
	case *ast.SelectorExpr:
		return state.evalExprCapture(typed.BaseExpr, env)
	case *ast.SliceExpr:
		return state.evalExprCapture(typed.Target, env)
	case *ast.IndexExpr:
		return state.evalExprCapture(typed.Target, env)
	case *ast.DerefExpr:
		return state.evalExprCapture(typed.Target, env)
	default:
		return state.evalCompoundExprCapture(expr, env)
	}
}

func (state *analyzer) evalCompoundExprCapture(expr ast.Expr, env map[string]*CaptureSet) *CaptureSet {
	switch typed := expr.(type) {
	case *ast.CallExpr:
		return state.evalCallCapture(typed, env)
	case *ast.TupleExpr:
		return state.evalExprSliceCapture(typed.Elems, env)
	case *ast.ArrayLitExpr:
		return state.evalExprSliceCapture(typed.Elems, env)
	case *ast.IfExpr:
		return state.evalExprCapture(typed.Then, env).Union(state.evalExprCapture(typed.Else, env))
	case *ast.SwitchExpr:
		return state.evalSwitchExprCapture(typed, env)
	case *ast.LabeledBlockExpr:
		return state.evalExprCapture(typed.TailExpr, env)
	default:
		return PureCaptureSet()
	}
}

func (state *analyzer) evalIdentCapture(ident *ast.IdentExpr, env map[string]*CaptureSet) *CaptureSet {
	if sym := state.currentMod.Info.Uses[ident]; sym != nil && sym.IsGlobal {
		return PureCaptureSet()
	}

	if capSet, ok := env[ident.Name]; ok {
		return capSet
	}

	return PureCaptureSet()
}

func (state *analyzer) evalUnaryCapture(unary *ast.UnaryExpr, env map[string]*CaptureSet) *CaptureSet {
	if unary.Op == ast.UnaryAddr {
		if ident, ok := unary.Operand.(*ast.IdentExpr); ok {
			if sym := state.currentMod.Info.Uses[ident]; sym != nil && sym.IsGlobal {
				return PureCaptureSet()
			}

			return SingleCaptureSet(ident.Name, false).Union(env[ident.Name])
		}

		return state.evalExprCapture(unary.Operand, env)
	}

	return state.evalExprCapture(unary.Operand, env)
}

func (state *analyzer) evalCallCapture(call *ast.CallExpr, env map[string]*CaptureSet) *CaptureSet {
	info := state.currentMod.Info.Calls[call]
	if info == nil {
		return PureCaptureSet()
	}

	if info.Target != nil && info.Target.Type != nil && info.Target.Type.Func != nil {
		fnType := info.Target.Type.Func
		if fnType.ReturnCapture != nil && fnType.ReturnCapture.Explicit {
			return state.substCallCapture(call, info, fnType, env)
		}
	}

	res := PureCaptureSet()
	if info.Receiver != nil {
		res = res.Union(state.evalExprCapture(info.Receiver, env))
	}

	for _, arg := range call.Args {
		res = res.Union(state.evalExprCapture(arg.Value, env))
	}

	return res
}

func (state *analyzer) substCallCapture(
	call *ast.CallExpr,
	info *CallInfo,
	fnType *FuncTypeInfo,
	env map[string]*CaptureSet,
) *CaptureSet {
	paramMap := make(map[string]*CaptureSet, len(fnType.Params))
	offset := 0

	if info.Receiver != nil && len(fnType.Params) > 0 {
		paramMap[fnType.Params[0].Name] = state.evalExprCapture(info.Receiver, env)
		offset = 1
	}

	for idx, arg := range call.Args {
		pIdx := idx + offset
		if pIdx < len(fnType.Params) {
			paramMap[fnType.Params[pIdx].Name] = state.evalExprCapture(arg.Value, env)
		}
	}

	return SubstituteCaptureSet(fnType.ReturnCapture, paramMap)
}

func (state *analyzer) evalExprSliceCapture(exprs []ast.Expr, env map[string]*CaptureSet) *CaptureSet {
	res := PureCaptureSet()
	for _, elem := range exprs {
		res = res.Union(state.evalExprCapture(elem, env))
	}

	return res
}

func (state *analyzer) evalSwitchExprCapture(expr *ast.SwitchExpr, env map[string]*CaptureSet) *CaptureSet {
	res := PureCaptureSet()
	for _, arm := range expr.Cases {
		res = res.Union(state.evalExprCapture(arm.Value, env))
	}

	return res
}

func (state *analyzer) checkLocalCaptureAnnotation(
	typeExpr ast.TypeExpr,
	actualCap *CaptureSet,
	initExpr ast.Expr,
	env map[string]*CaptureSet,
) {
	annotCap := state.extractTypeExprCapture(typeExpr)
	if annotCap == nil || !annotCap.Explicit || initExpr == nil {
		return
	}

	if !annotCap.Subsumes(actualCap, env) {
		state.reportError(
			diagCodeEscapeViolation,
			fmt.Sprintf(
				"initializer captures `%s`, which is not permitted by annotated capture set `%s`",
				actualCap.String(),
				annotCap.String(),
			),
			"capture set mismatch",
			fmt.Sprintf("expand the capture annotation to include `%s`", actualCap.String()),
			initExpr.Span(),
		)
	}
}
