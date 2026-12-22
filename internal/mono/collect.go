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
	vtableMap    map[string]*VTableInfo
	usedLinkName map[string]int
	worklist     []InstanceID
}

func newCollector(prog *sema.Program) *collector {
	return &collector{
		prog: prog,
		unit: &Unit{
			Program:             prog,
			Entry:               NoInstanceID,
			Instances:           nil,
			VTables:             nil,
			Globals:             nil,
			AsmImports:          nil,
			GlobalCalls:         make(map[*ast.CallExpr]ResolvedCall),
			GlobalFuncValues:    make(map[ast.Expr]InstanceID),
			GlobalForInNext:     make(map[*ast.ForInStmt]InstanceID),
			GlobalTraitOps:      make(map[*ast.BinaryExpr]ResolvedCall),
			GlobalTryFromCalls:  make(map[*ast.TryExpr]ResolvedCall),
			GlobalIndexCalls:    make(map[*ast.IndexExpr]ResolvedCall),
			GlobalIndexMutCalls: make(map[*ast.IndexExpr]ResolvedCall),
			GlobalDynCoercions:  make(map[ast.Expr]string),
		},
		funcInfoByID: make(map[sema.SymbolID]*sema.FuncInfo),
		instanceMap:  make(map[string]InstanceID),
		vtableMap:    make(map[string]*VTableInfo),
		usedLinkName: make(map[string]int),
		worklist:     nil,
	}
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

	col := newCollector(prog)
	col.indexModules()

	entryID, err := col.ensureInstance(mainSym, nil, nil)
	if err != nil {
		return nil, err
	}

	col.unit.Entry = entryID

	return col.finishCollection()
}

// CollectLibrary traverses prog without requiring a `main` entry point, collecting all concrete
// (non-generic) functions, inherent/trait methods in the entry module, globals, and exported C
// functions so library crates undergo full monomorphization, MIR lowering, and escape analysis.
func CollectLibrary(prog *sema.Program) (*Unit, error) {
	if prog == nil {
		return nil, ErrNilProgram
	}

	entryMod := prog.EntryModule()
	if entryMod == nil {
		return nil, ErrMissingMain
	}

	col := newCollector(prog)
	col.indexModules()

	err := col.collectConcreteModuleFuncs(entryMod)
	if err != nil {
		return nil, err
	}

	return col.finishCollection()
}

func (col *collector) collectConcreteModuleFuncs(mod *sema.Module) error {
	for _, fnInfo := range mod.Funcs {
		if !isConcreteRootFunc(fnInfo) {
			continue
		}

		_, err := col.ensureInstance(fnInfo.Symbol, nil, nil)
		if err != nil {
			return err
		}
	}

	for _, impl := range mod.Impls {
		if impl == nil || len(impl.TypeParams) > 0 {
			continue
		}

		err := col.collectConcreteImplMethods(impl)
		if err != nil {
			return err
		}
	}

	return nil
}

func (col *collector) collectConcreteImplMethods(impl *sema.ImplInfo) error {
	for _, sym := range impl.MethodList {
		fnInfo := col.funcInfoByID[sym.ID]
		if !isConcreteRootFunc(fnInfo) {
			continue
		}

		_, err := col.ensureInstance(sym, nil, nil)
		if err != nil {
			return err
		}
	}

	return nil
}

func isConcreteRootFunc(fnInfo *sema.FuncInfo) bool {
	if fnInfo == nil || fnInfo.Symbol == nil || fnInfo.Decl == nil || fnInfo.Decl.Body == nil {
		return false
	}

	return len(fnInfo.Decl.TypeParams) == 0
}

func (col *collector) finishCollection() (*Unit, error) {
	err := col.collectExportedCFuncs()
	if err != nil {
		return nil, err
	}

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

const (
	maxMonoInstances = 262144
	maxMonoTypeDepth = 32
)

func typeNestingDepth(typ *sema.Type, depth int) int {
	if typ == nil || depth > maxMonoTypeDepth {
		return depth
	}

	if elem := containerElemType(typ); elem != nil {
		return typeNestingDepth(elem, depth+1)
	}

	if args := namedTypeArgs(typ); len(args) > 0 {
		return maxArgDepth(args, depth)
	}

	return depth
}

func containerElemType(typ *sema.Type) *sema.Type {
	switch typ.Kind {
	case sema.TypeSlice:
		return typ.SliceElem
	case sema.TypeArray:
		return typ.ArrayElem
	case sema.TypePointer:
		return typ.PtrElem
	case sema.TypeInvalid, sema.TypeVoid, sema.TypeNever, sema.TypeBool, sema.TypeInt,
		sema.TypeFloat, sema.TypeStruct, sema.TypeEnum, sema.TypeDistinct, sema.TypeFunc,
		sema.TypeTypeParam, sema.TypeTrait, sema.TypeDynTrait, sema.TypeConstVal,
		sema.TypeModule, sema.TypeMeta:
		return nil
	default:
		return nil
	}
}

func namedTypeArgs(typ *sema.Type) []*sema.Type {
	switch typ.Kind {
	case sema.TypeStruct:
		return typ.Struct.TypeArgs
	case sema.TypeEnum:
		return typ.Enum.TypeArgs
	case sema.TypeDynTrait:
		return typ.DynTrait.TypeArgs
	case sema.TypeInvalid, sema.TypeVoid, sema.TypeNever, sema.TypeBool, sema.TypeInt,
		sema.TypeFloat, sema.TypeSlice, sema.TypeArray, sema.TypePointer, sema.TypeDistinct,
		sema.TypeFunc, sema.TypeTypeParam, sema.TypeTrait, sema.TypeConstVal,
		sema.TypeModule, sema.TypeMeta:
		return nil
	default:
		return nil
	}
}

func maxArgDepth(args []*sema.Type, depth int) int {
	best := depth
	for _, arg := range args {
		if d := typeNestingDepth(arg, depth+1); d > best {
			best = d
		}
	}

	return best
}

func exceedsTypeDepthLimit(typeArgs []*sema.Type, extraBindings map[*sema.Type]*sema.Type) bool {
	for _, arg := range typeArgs {
		if typeNestingDepth(arg, 0) > maxMonoTypeDepth {
			return true
		}
	}

	for _, bound := range extraBindings {
		if typeNestingDepth(bound, 0) > maxMonoTypeDepth {
			return true
		}
	}

	return false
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

	if exceedsTypeDepthLimit(typeArgs, extraBindings) {
		return NoInstanceID, fmt.Errorf(
			"%w: monomorphization type nesting depth (%d) exceeded for `%s` (possible polymorphic recursion)",
			ErrInvariant, maxMonoTypeDepth, fnSym.Name,
		)
	}

	if len(col.unit.Instances) >= maxMonoInstances {
		return NoInstanceID, fmt.Errorf(
			"%w: monomorphization limit (%d) exceeded while instantiating `%s` (possible polymorphic recursion)",
			ErrInvariant, maxMonoInstances, fnSym.Name,
		)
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
	instID := nextInstanceID(len(col.unit.Instances))
	inst := col.buildInstance(instID, ownerMod, fnInfo, typeArgs, bindings)

	col.unit.Instances = append(col.unit.Instances, inst)
	col.instanceMap[key] = instID
	col.worklist = append(col.worklist, instID)

	return instID, nil
}

func (col *collector) buildInstance(
	instID InstanceID,
	ownerMod *sema.Module,
	fnInfo *sema.FuncInfo,
	typeArgs []*sema.Type,
	bindings map[*sema.Type]*sema.Type,
) *Instance {
	linkName, displayName := col.resolveInstanceNames(ownerMod, fnInfo, typeArgs, bindings)
	paramTypes, returnType := instantiateSignature(col.prog.Types, fnInfo, bindings)
	captureTypes := instantiateCaptureTypes(col.prog.Types, fnInfo, bindings)

	return &Instance{
		ID:           instID,
		LinkName:     linkName,
		DisplayName:  displayName,
		Module:       ownerMod,
		FuncInfo:     fnInfo,
		IsExtern:     fnInfo.IsExtern,
		IsVariadic:   fnInfo.IsVariadic,
		ExternSymbol: fnInfo.ExternSymbol,
		TypeArgs:     append([]*sema.Type(nil), typeArgs...),
		TypeBindings: bindings,
		ParamTypes:   paramTypes,
		CaptureTypes: captureTypes,
		ReturnType:    returnType,
		Calls:         make(map[*ast.CallExpr]ResolvedCall),
		FuncValues:    make(map[ast.Expr]InstanceID),
		ForInNext:     make(map[*ast.ForInStmt]InstanceID),
		TraitOps:      make(map[*ast.BinaryExpr]ResolvedCall),
		TryFromCalls:  make(map[*ast.TryExpr]ResolvedCall),
		IndexCalls:    make(map[*ast.IndexExpr]ResolvedCall),
		IndexMutCalls: make(map[*ast.IndexExpr]ResolvedCall),
		DynCoercions:  make(map[ast.Expr]string),
	}
}

func (col *collector) resolveInstanceNames(
	ownerMod *sema.Module,
	fnInfo *sema.FuncInfo,
	typeArgs []*sema.Type,
	bindings map[*sema.Type]*sema.Type,
) (string, string) {
	if fnInfo.IsExtern || (fnInfo.ExternABI != "" && fnInfo.ExternSymbol != "") {
		return fnInfo.ExternSymbol, fnInfo.ExternSymbol
	}

	linkName, displayName := mangleInstanceName(ownerMod, fnInfo, typeArgs, bindings, col.prog.Types)

	return col.deduplicateLinkName(linkName), displayName
}

func (col *collector) collectExportedCFuncs() error {
	for _, mod := range col.prog.Modules {
		if mod == nil || mod.ID == sema.BuiltinModuleID {
			continue
		}

		for _, fnInfo := range mod.Funcs {
			if !isExportedNonGenericCFunc(fnInfo) {
				continue
			}

			_, err := col.ensureInstance(fnInfo.Symbol, nil, nil)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func isExportedNonGenericCFunc(fnInfo *sema.FuncInfo) bool {
	if fnInfo == nil || fnInfo.IsExtern || fnInfo.ExternABI == "" || fnInfo.Symbol == nil {
		return false
	}

	if fnInfo.Symbol.Type != nil && fnInfo.Symbol.Type.Func != nil && len(fnInfo.Symbol.Type.Func.TypeParams) > 0 {
		return false
	}

	return true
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
			IsVariadic:   false,
			ExternSymbol: "",
			TypeArgs:     nil,
			TypeBindings: nil,
			ParamTypes:   nil,
			CaptureTypes: nil,
			ReturnType:   nil,
			Calls:         col.unit.GlobalCalls,
			FuncValues:    col.unit.GlobalFuncValues,
			ForInNext:     col.unit.GlobalForInNext,
			TraitOps:      col.unit.GlobalTraitOps,
			TryFromCalls:  col.unit.GlobalTryFromCalls,
			IndexCalls:    col.unit.GlobalIndexCalls,
			IndexMutCalls: col.unit.GlobalIndexMutCalls,
			DynCoercions:  col.unit.GlobalDynCoercions,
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

		walkErr = col.maybeResolveDynCoercion(inst, node)
		if walkErr != nil {
			return false
		}

		walkErr = col.collectRefNode(inst, node)
		if walkErr != nil {
			return false
		}

		_, isFuncLit := node.(*ast.FuncLitExpr)

		return !isFuncLit
	})

	return walkErr
}

func (col *collector) collectRefNode(inst *Instance, node ast.Node) error {
	switch typed := node.(type) {
	case *ast.CallExpr:
		return col.resolveCall(inst, typed)
	case *ast.FuncLitExpr:
		return col.resolveFuncLit(inst, typed)
	case *ast.IdentExpr:
		return col.resolveFuncValueExpr(inst, typed)
	case *ast.SelectorExpr:
		return col.resolveFuncValueExpr(inst, typed)
	case *ast.ForInStmt:
		return col.resolveForInNext(inst, typed)
	case *ast.BinaryExpr:
		return col.resolveTraitOp(inst, typed)
	case *ast.TryExpr:
		return col.resolveTryFromCall(inst, typed)
	case *ast.IndexExpr:
		return col.resolveIndexCalls(inst, typed)
	default:
		return nil
	}
}

func (col *collector) maybeResolveDynCoercion(inst *Instance, node ast.Node) error {
	expr, isExpr := node.(ast.Expr)
	if !isExpr {
		return nil
	}

	dstType, hasDyn := inst.Module.Info.DynCoercions[expr]
	if !hasDyn {
		return nil
	}

	return col.resolveDynCoercion(inst, expr, dstType)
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
		Trait:       nil,
		TraitMethod: "",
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

func (col *collector) resolveTryFromCall(inst *Instance, tryExpr *ast.TryExpr) error {
	info, ok := inst.Module.Info.TryFromCalls[tryExpr]
	if !ok || info == nil {
		return nil
	}

	resolved := ResolvedCall{
		Kind:        info.Kind,
		Callee:      NoInstanceID,
		Builtin:     info.Builtin,
		TypeArgs:    resolveTypeSlice(col.prog.Types, info.TypeArgs, inst.TypeBindings),
		TargetType:  inst.ResolveType(col.prog.Types, info.TargetType),
		ReturnType:  inst.ResolveType(col.prog.Types, info.ReturnType),
		EnumVariant: nil,
		Trait:       info.Trait,
		TraitMethod: info.TraitMethod,
		Receiver:    nil,
		AutoAddr:    false,
		AutoDeref:   false,
	}

	err := col.resolveTraitCall(inst, info, &resolved)
	if err != nil {
		return err
	}

	inst.TryFromCalls[tryExpr] = resolved

	return nil
}

func (col *collector) resolveIndexCalls(inst *Instance, idxExpr *ast.IndexExpr) error {
	if info, ok := inst.Module.Info.IndexCalls[idxExpr]; ok && info != nil {
		resolved, err := col.resolveStoredTraitCall(inst, info)
		if err != nil {
			return err
		}

		inst.IndexCalls[idxExpr] = resolved
	}

	if info, ok := inst.Module.Info.IndexMutCalls[idxExpr]; ok && info != nil {
		resolved, err := col.resolveStoredTraitCall(inst, info)
		if err != nil {
			return err
		}

		inst.IndexMutCalls[idxExpr] = resolved
	}

	return nil
}

func (col *collector) resolveStoredTraitCall(inst *Instance, info *sema.CallInfo) (ResolvedCall, error) {
	resolved := ResolvedCall{
		Kind:        info.Kind,
		Callee:      NoInstanceID,
		Builtin:     info.Builtin,
		TypeArgs:    resolveTypeSlice(col.prog.Types, info.TypeArgs, inst.TypeBindings),
		TargetType:  inst.ResolveType(col.prog.Types, info.TargetType),
		ReturnType:  inst.ResolveType(col.prog.Types, info.ReturnType),
		EnumVariant: nil,
		Trait:       info.Trait,
		TraitMethod: info.TraitMethod,
		Receiver:    info.Receiver,
		AutoAddr:    info.AutoAddr,
		AutoDeref:   info.AutoDeref,
	}

	err := col.resolveTraitCall(inst, info, &resolved)
	if err != nil {
		return resolved, err
	}

	return resolved, nil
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
		TraitArgs:     nil,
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
		Trait:       nil,
		TraitMethod: "",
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
		Trait:       info.Trait,
		TraitMethod: info.TraitMethod,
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
	case sema.CallDynMethod:
		// Dispatched dynamically via vtable slot lookup in MIR/IR.
	case sema.CallBuiltin, sema.CallStructCtor, sema.CallEnumCtor,
		sema.CallIntCast, sema.CallFloatCast, sema.CallVoidLit, sema.CallDistinctCast, sema.CallIndirect:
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

	traitArgs := resolveTypeSlice(col.prog.Types, info.TraitArgs, inst.TypeBindings)

	impl, implBindings := col.lookupTraitImplForMethodWithArgs(info.Trait, traitArgs, selfType, info.TraitMethod)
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

func (col *collector) lookupTraitImplForMethodWithArgs(
	traitInfo *sema.TraitInfo,
	traitArgs []*sema.Type,
	selfType *sema.Type,
	methodName string,
) (*sema.ImplInfo, map[*sema.Type]*sema.Type) {
	if impl, bindings := col.prog.LookupTraitImplWithArgs(traitInfo, traitArgs, selfType); impl != nil {
		if impl.Methods[methodName] != nil {
			return impl, bindings
		}
	}

	// Fallback: search supertrait chain when calling a supertrait method through a subtrait bound.
	visited := make(map[*sema.TraitInfo]bool)

	return col.lookupSuperTraitImpl(traitInfo, traitArgs, selfType, methodName, visited)
}

func (col *collector) lookupSuperTraitImpl(
	traitInfo *sema.TraitInfo,
	traitArgs []*sema.Type,
	selfType *sema.Type,
	methodName string,
	visited map[*sema.TraitInfo]bool,
) (*sema.ImplInfo, map[*sema.Type]*sema.Type) {
	if traitInfo == nil || visited[traitInfo] {
		return nil, nil
	}

	visited[traitInfo] = true
	traitBindings := bindTraitTypeParams(traitInfo, traitArgs)

	for _, superBound := range traitInfo.SuperTraits {
		impl, bindings := col.lookupSingleSuperBound(superBound, traitBindings, selfType, methodName, visited)
		if impl != nil {
			return impl, bindings
		}
	}

	return nil, nil
}

func bindTraitTypeParams(traitInfo *sema.TraitInfo, traitArgs []*sema.Type) map[*sema.Type]*sema.Type {
	if len(traitInfo.TypeParams) == 0 || len(traitArgs) == 0 {
		return nil
	}

	bindings := make(map[*sema.Type]*sema.Type, len(traitInfo.TypeParams))

	for idx, tp := range traitInfo.TypeParams {
		if idx < len(traitArgs) && traitArgs[idx] != nil {
			bindings[tp] = traitArgs[idx]
		}
	}

	return bindings
}

func (col *collector) lookupSingleSuperBound(
	superBound *sema.TraitBoundInfo,
	traitBindings map[*sema.Type]*sema.Type,
	selfType *sema.Type,
	methodName string,
	visited map[*sema.TraitInfo]bool,
) (*sema.ImplInfo, map[*sema.Type]*sema.Type) {
	if superBound == nil || superBound.Trait == nil {
		return nil, nil
	}

	superArgs := substituteTypeSlice(col.prog.Types, superBound.TypeArgs, traitBindings)

	impl, bindings := col.prog.LookupTraitImplWithArgs(superBound.Trait, superArgs, selfType)
	if impl != nil && impl.Methods[methodName] != nil {
		return impl, bindings
	}

	return col.lookupSuperTraitImpl(superBound.Trait, superArgs, selfType, methodName, visited)
}

func substituteTypeSlice(types *sema.TypeTable, args []*sema.Type, bindings map[*sema.Type]*sema.Type) []*sema.Type {
	if len(args) == 0 || len(bindings) == 0 {
		return args
	}

	out := make([]*sema.Type, len(args))
	for idx, arg := range args {
		out[idx] = types.Substitute(arg, bindings)
	}

	return out
}

func isPrimitiveTraitSelfType(builtins *sema.BuiltinTraits, selfType *sema.Type) bool {
	return selfType.IsInt() || selfType.IsFloat() || selfType.IsBool() || selfType == builtins.Ordering
}

func resolvePrimitiveTraitBuiltin(
	builtins *sema.BuiltinTraits,
	info *sema.CallInfo,
	selfType *sema.Type,
) (sema.BuiltinID, bool) {
	if builtins == nil || !isPrimitiveTraitSelfType(builtins, selfType) {
		return sema.BuiltinNone, false
	}

	if (info.Trait == builtins.Ord && info.TraitMethod == "compare") ||
		(info.Trait == builtins.PartialOrd && info.TraitMethod == "partial_compare") {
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

	bindRemainingTypeParams(merged, fnParams, typeArgs, len(extra) > 0 && len(typeArgs) < len(fnParams))

	return merged
}

func bindRemainingTypeParams(
	merged map[*sema.Type]*sema.Type,
	fnParams, typeArgs []*sema.Type,
	skipBound bool,
) {
	argIdx := 0

	for _, typeParam := range fnParams {
		if skipBound {
			if _, alreadyBound := merged[typeParam]; alreadyBound {
				continue
			}
		}

		if argIdx < len(typeArgs) {
			merged[typeParam] = typeArgs[argIdx]
			argIdx++
		}
	}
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
