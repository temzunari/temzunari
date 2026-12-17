package mono

import (
	"fmt"
	"maps"
	"strconv"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/sema"
)

type collector struct {
	prog         *sema.Program
	unit         *Unit
	funcInfoByID map[sema.SymbolID]*sema.FuncInfo
	instanceMap  map[string]InstanceID
	usedLinkName map[string]int
	worklist     []InstanceID
}

// Collect traverses prog starting from the entry module's `main` function and produces
// a Unit containing all reachable monomorphized function instances and module globals.
func Collect(prog *sema.Program) (*Unit, error) {
	if prog == nil {
		return nil, ErrNilProgram
	}

	entryMod := prog.EntryModule()
	if entryMod == nil {
		return nil, ErrMissingMain
	}

	mainSym, ok := entryMod.Scope.LookupLocal("main")
	if !ok || mainSym.Kind != sema.SymFunc {
		return nil, ErrMissingMain
	}

	col := &collector{
		prog: prog,
		unit: &Unit{
			Program:          prog,
			Entry:            NoInstanceID,
			Instances:        nil,
			Globals:          nil,
			AsmImports:       nil,
			GlobalCalls:      make(map[*ast.CallExpr]ResolvedCall),
			GlobalFuncValues: make(map[ast.Expr]InstanceID),
		},
		funcInfoByID: make(map[sema.SymbolID]*sema.FuncInfo),
		instanceMap:  make(map[string]InstanceID),
		usedLinkName: make(map[string]int),
		worklist:     nil,
	}

	col.indexModules()

	entryID, err := col.ensureInstance(mainSym, nil, nil)
	if err != nil {
		return nil, err
	}

	col.unit.Entry = entryID

	err = col.collectGlobalInits()
	if err != nil {
		return nil, err
	}

	err = col.drainWorklist()
	if err != nil {
		return nil, err
	}

	return col.unit, nil
}

func (col *collector) indexModules() {
	for _, mod := range col.prog.Modules {
		if mod.ID == sema.BuiltinModuleID {
			continue
		}

		col.unit.Globals = append(col.unit.Globals, mod.Globals...)
		col.unit.AsmImports = append(col.unit.AsmImports, mod.AsmImports...)

		for _, fnInfo := range mod.Funcs {
			col.funcInfoByID[fnInfo.Symbol.ID] = fnInfo
		}
	}
}

func (col *collector) ensureInstance(
	fnSym *sema.Symbol,
	typeArgs []*sema.Type,
	extraBindings map[*sema.Type]*sema.Type,
) (InstanceID, error) {
	if fnSym == nil {
		return NoInstanceID, fmt.Errorf("%w: nil function symbol", ErrInvariant)
	}

	key := buildInstanceKey(fnSym.ID, typeArgs, extraBindings)
	if existing, found := col.instanceMap[key]; found {
		return existing, nil
	}

	fnInfo, hasInfo := col.funcInfoByID[fnSym.ID]
	if !hasInfo {
		return NoInstanceID, fmt.Errorf("%w: missing FuncInfo for `%s`", ErrInvariant, fnSym.Name)
	}

	ownerMod, hasMod := col.prog.ModulesByID[fnSym.Module]
	if !hasMod {
		return NoInstanceID, fmt.Errorf("%w: missing owner module for `%s`", ErrInvariant, fnSym.Name)
	}

	bindings := mergeBindings(extraBindings, fnSym, typeArgs)
	linkName, displayName := col.resolveInstanceNames(ownerMod, fnInfo, typeArgs, bindings)
	paramTypes, returnType := instantiateSignature(col.prog.Types, fnInfo, bindings)
	captureTypes := instantiateCaptureTypes(col.prog.Types, fnInfo, bindings)

	instID := nextInstanceID(len(col.unit.Instances))
	inst := &Instance{
		ID:           instID,
		LinkName:     linkName,
		DisplayName:  displayName,
		Module:       ownerMod,
		FuncInfo:     fnInfo,
		IsExtern:     fnInfo.IsExtern,
		ExternSymbol: fnInfo.ExternSymbol,
		TypeArgs:     append([]*sema.Type(nil), typeArgs...),
		TypeBindings: bindings,
		ParamTypes:   paramTypes,
		CaptureTypes: captureTypes,
		ReturnType:   returnType,
		Calls:        make(map[*ast.CallExpr]ResolvedCall),
		FuncValues:   make(map[ast.Expr]InstanceID),
		ForInNext:    make(map[*ast.ForInStmt]InstanceID),
		TraitOps:     make(map[*ast.BinaryExpr]ResolvedCall),
	}

	col.unit.Instances = append(col.unit.Instances, inst)
	col.instanceMap[key] = instID
	col.worklist = append(col.worklist, instID)

	return instID, nil
}

func (col *collector) resolveInstanceNames(
	ownerMod *sema.Module,
	fnInfo *sema.FuncInfo,
	typeArgs []*sema.Type,
	bindings map[*sema.Type]*sema.Type,
) (string, string) {
	if fnInfo.IsExtern {
		return fnInfo.ExternSymbol, fnInfo.ExternSymbol
	}

	linkName, displayName := mangleInstanceName(ownerMod, fnInfo, typeArgs, bindings, col.prog.Types)

	return col.deduplicateLinkName(linkName), displayName
}

func (col *collector) deduplicateLinkName(base string) string {
	count := col.usedLinkName[base]
	col.usedLinkName[base] = count + 1

	if count == 0 {
		return base
	}

	return base + "__" + strconv.Itoa(count)
}

func (col *collector) drainWorklist() error {
	cursor := 0
	for cursor < len(col.worklist) {
		inst := col.unit.Instances[col.worklist[cursor]]
		cursor++

		err := col.collectInstanceCalls(inst)
		if err != nil {
			return err
		}
	}

	return nil
}

func (col *collector) collectGlobalInits() error {
	for _, sym := range col.unit.Globals {
		if sym == nil || sym.IsExtern {
			continue
		}

		ownerMod, ok := col.prog.ModulesByID[sym.Module]
		if !ok || ownerMod == nil {
			continue
		}

		var initExpr ast.Expr

		switch decl := sym.Decl.(type) {
		case *ast.VarDecl:
			initExpr = decl.Init
		case *ast.ConstDecl:
			initExpr = decl.Init
		}

		if initExpr == nil {
			continue
		}

		dummyInst := &Instance{
			ID:           NoInstanceID,
			LinkName:     "",
			DisplayName:  ownerMod.Path + "." + sym.Name,
			Module:       ownerMod,
			FuncInfo:     nil,
			IsExtern:     false,
			ExternSymbol: "",
			TypeArgs:     nil,
			TypeBindings: nil,
			ParamTypes:   nil,
			CaptureTypes: nil,
			ReturnType:   nil,
			Calls:        col.unit.GlobalCalls,
			FuncValues:   col.unit.GlobalFuncValues,
			ForInNext:    make(map[*ast.ForInStmt]InstanceID),
			TraitOps:     make(map[*ast.BinaryExpr]ResolvedCall),
		}

		err := col.collectRefsInNode(dummyInst, initExpr)
		if err != nil {
			return err
		}
	}

	return nil
}

func (col *collector) collectInstanceCalls(inst *Instance) error {
	body := inst.Body()
	if body == nil {
		return nil
	}

	return col.collectRefsInNode(inst, body)
}

func (col *collector) collectRefsInNode(inst *Instance, root ast.Node) error {
	var walkErr error

	ast.Walk(root, func(node ast.Node) bool {
		if walkErr != nil {
			return false
		}

		switch typed := node.(type) {
		case *ast.CallExpr:
			walkErr = col.resolveCall(inst, typed)
		case *ast.FuncLitExpr:
			walkErr = col.resolveFuncLit(inst, typed)
			// Do not walk into closure body here; it will be walked as its own Instance.
			return false
		case *ast.IdentExpr:
			walkErr = col.resolveFuncValueExpr(inst, typed)
		case *ast.SelectorExpr:
			walkErr = col.resolveFuncValueExpr(inst, typed)
		case *ast.ForInStmt:
			walkErr = col.resolveForInNext(inst, typed)
		case *ast.BinaryExpr:
			walkErr = col.resolveTraitOp(inst, typed)
		}

		return walkErr == nil
	})

	return walkErr
}

func (col *collector) resolveFuncLit(inst *Instance, lit *ast.FuncLitExpr) error {
	closureInfo, ok := inst.Module.Info.Closures[lit]
	if !ok || closureInfo == nil || closureInfo.FuncInfo == nil {
		return fmt.Errorf("%w: missing ClosureInfo in `%s`", ErrInvariant, inst.DisplayName)
	}

	calleeID, err := col.ensureInstance(closureInfo.FuncInfo.Symbol, nil, inst.TypeBindings)
	if err != nil {
		return err
	}

	inst.FuncValues[lit] = calleeID

	return nil
}

func (col *collector) resolveFuncValueExpr(inst *Instance, expr ast.Expr) error {
	sym, ok := inst.Module.Info.Uses[expr]
	if !ok || !col.isMonomorphizableFuncValue(sym) {
		return nil
	}

	calleeID, err := col.ensureInstance(sym, nil, nil)
	if err != nil {
		return err
	}

	inst.FuncValues[expr] = calleeID

	return nil
}

func (col *collector) isMonomorphizableFuncValue(sym *sema.Symbol) bool {
	if sym == nil || sym.Kind != sema.SymFunc {
		return false
	}

	if sym.Type != nil && sym.Type.Func != nil && len(sym.Type.Func.TypeParams) > 0 {
		return false
	}

	if sym.OwnerImpl != nil && len(sym.OwnerImpl.TypeParams) > 0 {
		return false
	}

	_, hasInfo := col.funcInfoByID[sym.ID]

	return hasInfo
}

func (col *collector) resolveForInNext(inst *Instance, stmt *ast.ForInStmt) error {
	nextInfo, ok := inst.Module.Info.ForInIterNext[stmt]
	if !ok || nextInfo == nil {
		return nil
	}

	resolved := ResolvedCall{
		Kind:        nextInfo.Kind,
		Callee:      NoInstanceID,
		Builtin:     nextInfo.Builtin,
		TypeArgs:    nil,
		TargetType:  inst.ResolveType(col.prog.Types, nextInfo.TargetType),
		ReturnType:  inst.ResolveType(col.prog.Types, nextInfo.ReturnType),
		EnumVariant: nil,
		Receiver:    nil,
		AutoAddr:    false,
		AutoDeref:   false,
	}

	var err error

	if nextInfo.Kind == sema.CallFunc {
		resolved.Callee, err = col.resolveFuncCall(inst, nextInfo)
	}

	if nextInfo.Kind == sema.CallTraitMethod {
		err = col.resolveTraitCall(inst, nextInfo, &resolved)
	}

	if err != nil {
		return err
	}

	inst.ForInNext[stmt] = resolved.Callee

	return nil
}

func (col *collector) resolveTraitOp(inst *Instance, binExpr *ast.BinaryExpr) error {
	traitOp, ok := inst.Module.Info.TraitOps[binExpr]
	if !ok || traitOp == nil {
		return nil
	}

	selfType := inst.ResolveType(col.prog.Types, traitOp.SelfType)
	if selfType == nil {
		return fmt.Errorf("%w: unresolved trait op receiver in `%s`", ErrInvariant, inst.DisplayName)
	}

	callInfo := &sema.CallInfo{
		Kind:          sema.CallTraitMethod,
		Target:        nil,
		TargetType:    nil,
		Builtin:       sema.BuiltinNone,
		TypeArgs:      nil,
		ImplTypeArgs:  nil,
		Instantiation: sema.NoInstantiationID,
		ReturnType:    nil,
		Receiver:      nil,
		AutoAddr:      false,
		AutoDeref:     false,
		EnumVariant:   nil,
		Trait:         traitOp.Trait,
		TraitMethod:   traitOp.MethodName,
		TraitSelfType: selfType,
	}

	resolved := ResolvedCall{
		Kind:        sema.CallTraitMethod,
		Callee:      NoInstanceID,
		Builtin:     sema.BuiltinNone,
		TypeArgs:    nil,
		TargetType:  nil,
		ReturnType:  nil,
		EnumVariant: nil,
		Receiver:    nil,
		AutoAddr:    false,
		AutoDeref:   false,
	}

	err := col.resolveTraitCall(inst, callInfo, &resolved)
	if err != nil {
		return err
	}

	inst.TraitOps[binExpr] = resolved

	return nil
}

func (col *collector) resolveCall(inst *Instance, callExpr *ast.CallExpr) error {
	info, ok := inst.Module.Info.Calls[callExpr]
	if !ok || info == nil {
		return fmt.Errorf("%w: missing CallInfo in `%s`", ErrInvariant, inst.DisplayName)
	}

	resolved := ResolvedCall{
		Kind:        info.Kind,
		Callee:      NoInstanceID,
		Builtin:     info.Builtin,
		TypeArgs:    resolveTypeSlice(col.prog.Types, info.TypeArgs, inst.TypeBindings),
		TargetType:  inst.ResolveType(col.prog.Types, info.TargetType),
		ReturnType:  inst.ResolveType(col.prog.Types, info.ReturnType),
		EnumVariant: info.EnumVariant,
		Receiver:    info.Receiver,
		AutoAddr:    info.AutoAddr,
		AutoDeref:   info.AutoDeref,
	}

	switch info.Kind {
	case sema.CallFunc:
		calleeID, err := col.resolveFuncCall(inst, info)
		if err != nil {
			return err
		}

		resolved.Callee = calleeID
	case sema.CallTraitMethod:
		err := col.resolveTraitCall(inst, info, &resolved)
		if err != nil {
			return err
		}
	case sema.CallBuiltin, sema.CallStructCtor, sema.CallEnumCtor,
		sema.CallIntCast, sema.CallDistinctCast, sema.CallIndirect:
		// Resolved metadata already captured above.
	case sema.CallInvalid:
		return fmt.Errorf("%w: invalid call in `%s`", ErrInvariant, inst.DisplayName)
	}

	inst.Calls[callExpr] = resolved

	return nil
}

func (col *collector) resolveFuncCall(inst *Instance, info *sema.CallInfo) (InstanceID, error) {
	concreteArgs := resolveTypeSlice(col.prog.Types, info.TypeArgs, inst.TypeBindings)

	var extraBindings map[*sema.Type]*sema.Type

	if info.Target != nil && info.Target.OwnerImpl != nil && len(info.ImplTypeArgs) > 0 {
		implArgs := resolveTypeSlice(col.prog.Types, info.ImplTypeArgs, inst.TypeBindings)
		extraBindings = buildParamMap(info.Target.OwnerImpl.TypeParams, implArgs)
	}

	return col.ensureInstance(info.Target, concreteArgs, extraBindings)
}

func (col *collector) resolveTraitCall(inst *Instance, info *sema.CallInfo, out *ResolvedCall) error {
	selfType := inst.ResolveType(col.prog.Types, info.TraitSelfType)
	if selfType == nil {
		return fmt.Errorf("%w: unresolved trait receiver in `%s`", ErrInvariant, inst.DisplayName)
	}

	if builtinID, isPrim := resolvePrimitiveTraitBuiltin(col.prog.BuiltinTraits, info, selfType); isPrim {
		out.Kind = sema.CallBuiltin
		out.Builtin = builtinID

		return nil
	}

	impl, implBindings := col.prog.LookupTraitImpl(info.Trait, selfType)
	if impl == nil {
		return fmt.Errorf(
			"%w: no impl of trait `%s` for `%s`",
			ErrInvariant,
			info.Trait.Name,
			selfType.String(),
		)
	}

	methodSym := impl.Methods[info.TraitMethod]
	if methodSym == nil {
		return fmt.Errorf(
			"%w: impl `%s` for `%s` missing method `%s`",
			ErrInvariant,
			info.Trait.Name,
			selfType.String(),
			info.TraitMethod,
		)
	}

	concreteArgs := resolveTypeSlice(col.prog.Types, info.TypeArgs, inst.TypeBindings)

	calleeID, err := col.ensureInstance(methodSym, concreteArgs, implBindings)
	if err != nil {
		return err
	}

	out.Kind = sema.CallFunc
	out.Callee = calleeID

	return nil
}

func resolvePrimitiveTraitBuiltin(
	builtins *sema.BuiltinTraits,
	info *sema.CallInfo,
	selfType *sema.Type,
) (sema.BuiltinID, bool) {
	if builtins == nil || (!selfType.IsInt() && !selfType.IsFloat() && !selfType.IsBool()) {
		return sema.BuiltinNone, false
	}

	if info.Trait == builtins.Ord && info.TraitMethod == "compare" {
		return sema.BuiltinPrimCompare, true
	}

	if info.Trait == builtins.PartialEq && info.TraitMethod == "eq" {
		return sema.BuiltinPrimEq, true
	}

	return sema.BuiltinNone, false
}

func mergeBindings(
	extra map[*sema.Type]*sema.Type,
	fnSym *sema.Symbol,
	typeArgs []*sema.Type,
) map[*sema.Type]*sema.Type {
	var fnParams []*sema.Type
	if fnSym != nil && fnSym.Type != nil && fnSym.Type.Func != nil {
		fnParams = fnSym.Type.Func.TypeParams
	}

	if len(extra) == 0 && len(fnParams) == 0 {
		return nil
	}

	merged := make(map[*sema.Type]*sema.Type, len(extra)+len(fnParams))
	maps.Copy(merged, extra)

	for idx, typeParam := range fnParams {
		if idx < len(typeArgs) {
			merged[typeParam] = typeArgs[idx]
		}
	}

	return merged
}

func buildParamMap(params, args []*sema.Type) map[*sema.Type]*sema.Type {
	if len(params) == 0 {
		return nil
	}

	bindings := make(map[*sema.Type]*sema.Type, len(params))

	for idx, param := range params {
		if idx < len(args) {
			bindings[param] = args[idx]
		}
	}

	return bindings
}

func resolveTypeSlice(
	types *sema.TypeTable,
	items []*sema.Type,
	bindings map[*sema.Type]*sema.Type,
) []*sema.Type {
	if len(items) == 0 {
		return nil
	}

	resolved := make([]*sema.Type, len(items))

	for idx, item := range items {
		if len(bindings) == 0 {
			resolved[idx] = item
		} else {
			resolved[idx] = types.Substitute(item, bindings)
		}
	}

	return resolved
}

func nextInstanceID(count int) InstanceID {
	if count <= 0 {
		return 0
	}

	const maxU32 = uint64(^uint32(0))
	if uint64(count) > maxU32 {
		return InstanceID(^uint32(0))
	}

	return InstanceID(count)
}

func instantiateSignature(
	types *sema.TypeTable,
	fnInfo *sema.FuncInfo,
	bindings map[*sema.Type]*sema.Type,
) ([]*sema.Type, *sema.Type) {
	paramTypes := make([]*sema.Type, len(fnInfo.Params))

	for idx, param := range fnInfo.Params {
		if len(bindings) == 0 {
			paramTypes[idx] = param.Type
		} else {
			paramTypes[idx] = types.Substitute(param.Type, bindings)
		}
	}

	retType := types.Void()

	if fnInfo.Symbol != nil && fnInfo.Symbol.Type != nil && fnInfo.Symbol.Type.Func != nil {
		rawRet := fnInfo.Symbol.Type.Func.Return
		if rawRet != nil {
			if len(bindings) == 0 {
				retType = rawRet
			} else {
				retType = types.Substitute(rawRet, bindings)
			}
		}
	}

	return paramTypes, retType
}

func instantiateCaptureTypes(
	types *sema.TypeTable,
	fnInfo *sema.FuncInfo,
	bindings map[*sema.Type]*sema.Type,
) []*sema.Type {
	if len(fnInfo.Captures) == 0 {
		return nil
	}

	capTypes := make([]*sema.Type, len(fnInfo.Captures))

	for idx, capSym := range fnInfo.Captures {
		if len(bindings) == 0 {
			capTypes[idx] = capSym.Type
		} else {
			capTypes[idx] = types.Substitute(capSym.Type, bindings)
		}
	}

	return capTypes
}
