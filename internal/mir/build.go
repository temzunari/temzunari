package mir

import (
	"fmt"
	"slices"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	initGlobalsLinkName = "__tmznr_init_globals"

	orderingTagLess    uint16 = 0
	orderingTagEqual   uint16 = 1
	orderingTagGreater uint16 = 2
)

type loopTargets struct {
	label      string
	isBlock    bool
	breakBB    BlockID
	continueBB BlockID
	deferDepth int
	hasResult  bool
	resLocal   LocalID
	resType    *sema.Type
}

type deferItem struct {
	stmt  ast.Stmt
	isErr bool
}

type funcBuilder struct {
	unit         *mono.Unit
	layouts      *layout.Engine
	mode         BuildMode
	inst         *mono.Instance
	fn           *Func
	instToFuncID map[mono.InstanceID]FuncID
	globalBySym  map[sema.SymbolID]GlobalID
	localBySym   map[sema.SymbolID]LocalID
	curBlock     BlockID
	loops        []loopTargets
	deferScopes  [][]deferItem
}

// Build lowers every reachable monomorphized function in unit into a verified-ready MIR Program.
func Build(unit *mono.Unit, layouts *layout.Engine, mode BuildMode) (*Program, error) {
	if unit == nil || unit.Program == nil {
		return nil, ErrNilUnit
	}

	globals, globalBySym := buildGlobals(unit)
	instToFuncID, entryFunc := indexFuncInstances(unit)

	vtables, err := buildVTables(unit, layouts, instToFuncID)
	if err != nil {
		return nil, err
	}

	prog := &Program{
		Mode:        mode,
		EntryFunc:   entryFunc,
		HasInitFunc: false,
		InitFunc:    0,
		Funcs:       make([]*Func, len(unit.Instances)),
		VTables:     vtables,
		Globals:     globals,
		Types:       unit.Program.Types,
	}

	for idx, inst := range unit.Instances {
		fnID := FuncID(clampUint32(idx))

		built, err := buildFunc(unit, layouts, mode, inst, fnID, instToFuncID, globalBySym)
		if err != nil {
			return nil, err
		}

		prog.Funcs[idx] = built
	}

	if hasNonExternGlobals(unit.Globals) {
		initFuncID := FuncID(clampUint32(len(prog.Funcs)))

		initFn, err := buildGlobalInitFunc(unit, layouts, mode, initFuncID, instToFuncID, globalBySym)
		if err != nil {
			return nil, err
		}

		prog.HasInitFunc = true
		prog.InitFunc = initFn.ID
		prog.Funcs = append(prog.Funcs, initFn)
	}

	err = analyzeEscapes(prog)
	if err != nil {
		return nil, err
	}

	return prog, nil
}

func buildVTables(
	unit *mono.Unit,
	layouts *layout.Engine,
	instToFuncID map[mono.InstanceID]FuncID,
) ([]VTable, error) {
	if len(unit.VTables) == 0 {
		return nil, nil
	}

	vtables := make([]VTable, 0, len(unit.VTables))

	for _, vtable := range unit.VTables {
		if vtable == nil {
			continue
		}

		var size, align uint64

		if layouts != nil && vtable.ConcreteType != nil {
			lay, err := layouts.LayoutOf(vtable.ConcreteType)
			if err != nil {
				return nil, fmt.Errorf("vtable layout for %s: %w", vtable.ConcreteType.String(), err)
			}

			size = lay.Size
			align = lay.Align
		}

		methods := make([]FuncID, len(vtable.Methods))

		for idx, instID := range vtable.Methods {
			fnID, ok := instToFuncID[instID]
			if !ok {
				return nil, fmt.Errorf("%w: vtable `%s` references unknown method instance %d", ErrInvariant, vtable.Symbol, instID)
			}

			methods[idx] = fnID
		}

		vtables = append(vtables, VTable{
			Symbol:  vtable.Symbol,
			Trait:   vtable.Trait,
			Size:    size,
			Align:   align,
			Methods: methods,
		})
	}

	return vtables, nil
}

func buildGlobals(unit *mono.Unit) ([]Global, map[sema.SymbolID]GlobalID) {
	globalBySym := make(map[sema.SymbolID]GlobalID, len(unit.Globals))
	globals := make([]Global, 0, len(unit.Globals))

	for idx, sym := range unit.Globals {
		gid := GlobalID(clampUint32(idx))
		globalBySym[sym.ID] = gid

		linkName := formatGlobalLinkName(unit.Program, sym)
		if sym.IsExtern {
			linkName = sym.ExternSymbol
		}

		globals = append(globals, Global{
			ID:            gid,
			LinkName:      linkName,
			Type:          sym.Type,
			Mutable:       sym.Mutable,
			IsExtern:      sym.IsExtern,
			IsThreadLocal: sym.IsThreadLocal,
			ExternSymbol:  sym.ExternSymbol,
		})
	}

	return globals, globalBySym
}

func indexFuncInstances(unit *mono.Unit) (map[mono.InstanceID]FuncID, FuncID) {
	instToFuncID := make(map[mono.InstanceID]FuncID, len(unit.Instances))
	entryFunc := NoFuncID

	for idx, inst := range unit.Instances {
		fnID := FuncID(clampUint32(idx))
		instToFuncID[inst.ID] = fnID

		if unit.Entry != mono.NoInstanceID && inst.ID == unit.Entry {
			entryFunc = fnID
		}
	}

	return instToFuncID, entryFunc
}

func hasNonExternGlobals(globals []*sema.Symbol) bool {
	for _, sym := range globals {
		if sym != nil && !sym.IsExtern {
			return true
		}
	}

	return false
}

func isIdentASCII(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

func formatGlobalLinkName(prog *sema.Program, sym *sema.Symbol) string {
	modPath := "mod"
	if mod, ok := prog.ModulesByID[sym.Module]; ok && mod != nil {
		modPath = mod.Path
	}

	clean := make([]byte, 0, len(modPath))

	for idx := range len(modPath) {
		ch := modPath[idx]
		if isIdentASCII(ch) {
			clean = append(clean, ch)
		} else {
			clean = append(clean, '_')
		}
	}

	return fmt.Sprintf("tmznr__g__%s__%s_%d", string(clean), sym.Name, sym.ID)
}

func newFuncBuilder(
	unit *mono.Unit,
	layouts *layout.Engine,
	mode BuildMode,
	inst *mono.Instance,
	mirFunc *Func,
	instToFuncID map[mono.InstanceID]FuncID,
	globalBySym map[sema.SymbolID]GlobalID,
) *funcBuilder {
	return &funcBuilder{
		unit:         unit,
		layouts:      layouts,
		mode:         mode,
		inst:         inst,
		fn:           mirFunc,
		instToFuncID: instToFuncID,
		globalBySym:  globalBySym,
		localBySym:   make(map[sema.SymbolID]LocalID),
		curBlock:     NoBlockID,
		loops:        nil,
		deferScopes:  nil,
	}
}

func buildGlobalInitFunc(
	unit *mono.Unit,
	layouts *layout.Engine,
	mode BuildMode,
	fnID FuncID,
	instToFuncID map[mono.InstanceID]FuncID,
	globalBySym map[sema.SymbolID]GlobalID,
) (*Func, error) {
	mirFunc := &Func{
		ID:            fnID,
		InstanceID:    mono.NoInstanceID,
		LinkName:      initGlobalsLinkName,
		DisplayName:   initGlobalsLinkName,
		IsExtern:      false,
		IsVariadic:    false,
		ExternSymbol:  "",
		HasClosureEnv: false,
		ParamCount:    0,
		ParamNames:    nil,
		ReturnType:    unit.Program.Types.Void(),
		ReturnCapture: nil,
		Locals:        nil,
		Blocks:        nil,
		EntryBlock:    0,
	}

	builder := newFuncBuilder(unit, layouts, mode, nil, mirFunc, instToFuncID, globalBySym)

	entryBB := builder.newBlock()
	mirFunc.EntryBlock = entryBB
	builder.curBlock = entryBB

	for _, sym := range unit.Globals {
		err := lowerGlobalInit(builder, unit, sym, globalBySym)
		if err != nil {
			return nil, err
		}
	}

	builder.setTerm(newReturnTerm(false, emptyOperand(), zeroSpan()))

	return mirFunc, nil
}

func lowerGlobalInit(
	builder *funcBuilder,
	unit *mono.Unit,
	sym *sema.Symbol,
	globalBySym map[sema.SymbolID]GlobalID,
) error {
	if sym == nil || sym.IsExtern {
		return nil
	}

	mod := unit.Program.ModulesByID[sym.Module]
	if mod == nil {
		return nil
	}

	gid := globalBySym[sym.ID]

	var initExpr ast.Expr

	switch decl := sym.Decl.(type) {
	case *ast.VarDecl:
		initExpr = decl.Init
	case *ast.ConstDecl:
		initExpr = decl.Init
	}

	if initExpr == nil {
		builder.emitAssign(GlobalPlace(gid), useRvalue(ZeroOperand(sym.Type), sym.Type), sym.Span)

		return nil
	}

	builder.inst = newGlobalInitInstance(mod, unit)

	val, err := builder.lowerExpr(initExpr)
	if err != nil {
		return err
	}

	builder.emitAssign(GlobalPlace(gid), useRvalue(val, sym.Type), initExpr.Span())

	return nil
}

func newGlobalInitInstance(mod *sema.Module, unit *mono.Unit) *mono.Instance {
	return &mono.Instance{
		ID:            mono.NoInstanceID,
		LinkName:      "",
		DisplayName:   "",
		Module:        mod,
		FuncInfo:      nil,
		IsExtern:      false,
		IsVariadic:    false,
		ExternSymbol:  "",
		TypeArgs:      nil,
		TypeBindings:  nil,
		ParamTypes:    nil,
		CaptureTypes:  nil,
		ReturnType:    nil,
		Calls:         unit.GlobalCalls,
		FuncValues:    unit.GlobalFuncValues,
		ForInNext:     unit.GlobalForInNext,
		TraitOps:      unit.GlobalTraitOps,
		TryFromCalls:  unit.GlobalTryFromCalls,
		IndexCalls:    unit.GlobalIndexCalls,
		IndexMutCalls: unit.GlobalIndexMutCalls,
		DynCoercions:  unit.GlobalDynCoercions,
	}
}

func extractInstReturnCapture(inst *mono.Instance) *sema.CaptureSet {
	if inst.FuncInfo == nil || inst.FuncInfo.Symbol == nil ||
		inst.FuncInfo.Symbol.Type == nil || inst.FuncInfo.Symbol.Type.Func == nil {
		return nil
	}

	return inst.FuncInfo.Symbol.Type.Func.ReturnCapture
}

func collectInstParamNames(inst *mono.Instance, paramCount int, hasEnv bool) []string {
	paramNames := make([]string, 0, paramCount)
	if hasEnv {
		paramNames = append(paramNames, "$env")
	}

	if inst.FuncInfo == nil {
		return paramNames
	}

	for _, pSym := range inst.FuncInfo.Params {
		if pSym != nil {
			paramNames = append(paramNames, pSym.Name)
		} else {
			paramNames = append(paramNames, "")
		}
	}

	return paramNames
}

func newMIRFunc(inst *mono.Instance, fnID FuncID, paramCount int, hasEnv bool) *Func {
	return &Func{
		ID:            fnID,
		InstanceID:    inst.ID,
		LinkName:      inst.LinkName,
		DisplayName:   inst.DisplayName,
		IsExtern:      inst.IsExtern,
		IsVariadic:    inst.IsVariadic,
		ExternSymbol:  inst.ExternSymbol,
		HasClosureEnv: hasEnv,
		ParamCount:    paramCount,
		ParamNames:    collectInstParamNames(inst, paramCount, hasEnv),
		ReturnType:    inst.ReturnType,
		ReturnCapture: extractInstReturnCapture(inst),
		Locals:        nil,
		Blocks:        nil,
		EntryBlock:    0,
	}
}

func buildFunc(
	unit *mono.Unit,
	layouts *layout.Engine,
	mode BuildMode,
	inst *mono.Instance,
	fnID FuncID,
	instToFuncID map[mono.InstanceID]FuncID,
	globalBySym map[sema.SymbolID]GlobalID,
) (*Func, error) {
	hasEnv := inst.FuncInfo.IsClosure && len(inst.FuncInfo.Captures) > 0

	paramCount := len(inst.FuncInfo.Params)
	if hasEnv {
		paramCount++
	}

	mirFunc := newMIRFunc(inst, fnID, paramCount, hasEnv)

	builder := newFuncBuilder(unit, layouts, mode, inst, mirFunc, instToFuncID, globalBySym)

	envLocal, closureType := registerFuncParams(builder, unit, mirFunc, inst, hasEnv)

	if inst.IsExtern {
		return mirFunc, nil
	}

	entryBB := builder.newBlock()
	mirFunc.EntryBlock = entryBB
	builder.curBlock = entryBB

	if hasEnv {
		unpackClosureCaptures(builder, inst, envLocal, closureType)
	}

	if body := inst.Body(); body != nil {
		err := builder.lowerBlock(body)
		if err != nil {
			return nil, err
		}
	}

	finalizeFuncBlock(builder, mirFunc, inst.FuncInfo.Symbol.Span)

	return mirFunc, nil
}

func registerFuncParams(
	builder *funcBuilder,
	unit *mono.Unit,
	mirFunc *Func,
	inst *mono.Instance,
	hasEnv bool,
) (LocalID, *sema.Type) {
	var (
		envLocal    LocalID
		closureType *sema.Type
	)

	if hasEnv {
		closureType = inst.ResolveType(unit.Program.Types, inst.FuncInfo.Symbol.Type)
		envPtrType := unit.Program.Types.Pointer(closureType, true)
		envLocal = builder.addLocal("__env", envPtrType, true, false, inst.FuncInfo.Symbol.Span)
		mirFunc.Locals[envLocal].IsEnvParam = true
	}

	for idx, paramSym := range inst.FuncInfo.Params {
		paramType := inst.ParamTypes[idx]
		localID := builder.addLocal(paramSym.Name, paramType, true, false, paramSym.Span)
		builder.localBySym[paramSym.ID] = localID
	}

	return envLocal, closureType
}

func unpackClosureCaptures(
	builder *funcBuilder,
	inst *mono.Instance,
	envLocal LocalID,
	closureType *sema.Type,
) {
	for idx, capSym := range inst.FuncInfo.Captures {
		capType := inst.CaptureTypes[idx]
		capLocal := builder.addLocal(capSym.Name, capType, false, false, capSym.Span)
		builder.localBySym[capSym.ID] = capLocal

		fieldPlace := localPlaceWithProjs(envLocal, derefProj(closureType), fieldProj(idx+1, capType))
		builder.emitAssign(LocalPlace(capLocal), useRvalue(PlaceOperand(fieldPlace, capType), capType), capSym.Span)
	}
}

func finalizeFuncBlock(builder *funcBuilder, mirFunc *Func, span source.Span) {
	if builder.isTerminated(builder.curBlock) {
		return
	}

	if mirFunc.ReturnType != nil && !mirFunc.ReturnType.IsVoid() {
		builder.setTerm(newBaseTerm(TermUnreachable, span))

		return
	}

	builder.setTerm(newReturnTerm(false, emptyOperand(), span))
}

func emptyOperand() Operand {
	return Operand{
		Kind:     OperandPlace,
		Place:    LocalPlace(0),
		IntVal:   0,
		FloatVal: 0,
		BoolVal:  false,
		Bytes:    nil,
		FuncID:   0,
		Type:     nil,
	}
}

func newBaseTerm(kind TermKind, span source.Span) Terminator {
	return Terminator{
		Kind:        kind,
		Target:      NoBlockID,
		TrueTarget:  NoBlockID,
		FalseTarget: NoBlockID,
		Cond:        emptyOperand(),
		Callee:      0,
		CalleeOp:    emptyOperand(),
		IsClosure:   false,
		VTableSlot:  0,
		DynTrait:    nil,
		DynRetType:  nil,
		Builtin:     sema.BuiltinNone,
		TypeArgs:    nil,
		Args:        nil,
		HasDst:      false,
		Dst:         LocalPlace(0),
		HasValue:    false,
		Value:       emptyOperand(),
		Trap:        TrapNone,
		TrapMsg:     "",
		Span:        span,
	}
}

func newReturnTerm(hasVal bool, val Operand, span source.Span) Terminator {
	term := newBaseTerm(TermReturn, span)
	term.HasValue = hasVal
	term.Value = val

	return term
}

func (builder *funcBuilder) newBlock() BlockID {
	blockID := BlockID(clampUint32(len(builder.fn.Blocks)))
	builder.fn.Blocks = append(builder.fn.Blocks, BasicBlock{
		ID:    blockID,
		Stmts: nil,
		Term:  newBaseTerm(TermInvalid, zeroSpan()),
	})

	return blockID
}

func (builder *funcBuilder) addLocal(
	name string,
	typ *sema.Type,
	isParam bool,
	mutable bool,
	span source.Span,
) LocalID {
	localID := LocalID(clampUint32(len(builder.fn.Locals)))
	builder.fn.Locals = append(builder.fn.Locals, Local{
		ID:         localID,
		Name:       name,
		Type:       typ,
		IsParam:    isParam,
		IsEnvParam: false,
		Mutable:    mutable,
		AddrTaken:  false,
		Span:       span,
	})

	return localID
}

func (builder *funcBuilder) newTemp(typ *sema.Type, span source.Span) LocalID {
	return builder.addLocal("", typ, false, true, span)
}

func (builder *funcBuilder) markAddrTaken(place Place) {
	if !place.IsGlobal && int(place.Local) < len(builder.fn.Locals) {
		// Only mark the base local if we are not dereferencing through a pointer first.
		if len(place.Projections) == 0 || place.Projections[0].Kind != ProjDeref {
			builder.fn.Locals[place.Local].AddrTaken = true
		}
	}
}

func (builder *funcBuilder) isTerminated(blockID BlockID) bool {
	return builder.fn.Blocks[blockID].Term.Kind != TermInvalid
}

func (builder *funcBuilder) emitAssign(dst Place, value Rvalue, span source.Span) {
	if builder.isTerminated(builder.curBlock) {
		return
	}

	block := &builder.fn.Blocks[builder.curBlock]
	block.Stmts = append(block.Stmts, Stmt{
		Kind:  StmtAssign,
		Dst:   dst,
		Value: value,
		Span:  span,
	})
}

func (builder *funcBuilder) setTerm(term Terminator) {
	if builder.isTerminated(builder.curBlock) {
		return
	}

	builder.fn.Blocks[builder.curBlock].Term = term
}

func (builder *funcBuilder) emitGoto(target BlockID, span source.Span) {
	term := newBaseTerm(TermGoto, span)
	term.Target = target
	builder.setTerm(term)
}

func (builder *funcBuilder) emitBranch(cond Operand, trueBB, falseBB BlockID, span source.Span) {
	term := newBaseTerm(TermBranch, span)
	term.Cond = cond
	term.TrueTarget = trueBB
	term.FalseTarget = falseBB
	builder.setTerm(term)
}

func (builder *funcBuilder) emitAssert(cond Operand, code TrapCode, msg string, span source.Span) {
	nextBB := builder.newBlock()
	term := newBaseTerm(TermAssert, span)
	term.Target = nextBB
	term.Cond = cond
	term.Trap = code
	term.TrapMsg = msg
	builder.setTerm(term)

	builder.curBlock = nextBB
}

func (builder *funcBuilder) resolveType(typ *sema.Type) *sema.Type {
	return builder.inst.ResolveType(builder.unit.Program.Types, typ)
}

func (builder *funcBuilder) exprType(expr ast.Expr) *sema.Type {
	return builder.resolveType(builder.inst.Module.Info.ExprTypes[expr])
}

func (builder *funcBuilder) pushDeferScope() {
	builder.deferScopes = append(builder.deferScopes, nil)
}

func (builder *funcBuilder) popDeferScope() []deferItem {
	if len(builder.deferScopes) == 0 {
		return nil
	}

	last := len(builder.deferScopes) - 1
	items := builder.deferScopes[last]
	builder.deferScopes = builder.deferScopes[:last]

	return items
}

func (builder *funcBuilder) lowerDeferredStmt(stmt ast.Stmt) error {
	saved := builder.deferScopes
	builder.deferScopes = nil
	err := builder.lowerStmt(stmt)
	builder.deferScopes = saved

	return err
}

func (builder *funcBuilder) emitDeferList(items []deferItem, includeErr bool) error {
	for _, item := range slices.Backward(items) {
		if item.isErr && !includeErr {
			continue
		}

		err := builder.lowerDeferredStmt(item.stmt)
		if err != nil {
			return err
		}
	}

	return nil
}

func (builder *funcBuilder) emitDefersDownTo(targetDepth int) error {
	for depth := len(builder.deferScopes) - 1; depth >= targetDepth; depth-- {
		err := builder.emitDeferList(builder.deferScopes[depth], false)
		if err != nil {
			return err
		}
	}

	return nil
}

func (builder *funcBuilder) hasActiveErrDefers() bool {
	for _, scope := range builder.deferScopes {
		for _, item := range scope {
			if item.isErr {
				return true
			}
		}
	}

	return false
}

func (builder *funcBuilder) emitDeferScopes(includeErr bool) error {
	for _, scope := range slices.Backward(builder.deferScopes) {
		err := builder.emitDeferList(scope, includeErr)
		if err != nil {
			return err
		}
	}

	return nil
}

func (builder *funcBuilder) emitAllDefersOnReturn(hasVal bool, retOp Operand, forceErr bool, span source.Span) error {
	if len(builder.deferScopes) == 0 {
		return nil
	}

	if forceErr {
		return builder.emitDeferScopes(true)
	}

	if !hasVal || !builder.hasActiveErrDefers() || !isFallibleEnumType(builder.fn.ReturnType) {
		return builder.emitDeferScopes(false)
	}

	return builder.emitDynamicErrDefers(retOp, span)
}

func (builder *funcBuilder) emitDynamicErrDefers(retOp Operand, span source.Span) error {
	// Dynamic check: execute errdefer iff returned std Result/Option has its Err/None variant tag.
	errTag, ok := fallibleErrVariantTag(builder.fn.ReturnType)
	if !ok {
		return builder.emitDeferScopes(false)
	}

	u16Type := builder.unit.Program.Types.Int(sema.UInt16)
	boolType := builder.unit.Program.Types.Bool()
	tagLocal := builder.newTemp(u16Type, span)
	builder.emitAssign(LocalPlace(tagLocal), enumTagRvalue(retOp, u16Type), span)

	tagOp := PlaceOperand(LocalPlace(tagLocal), u16Type)
	isErrOp := builder.emitBinaryTemp(ast.BinaryEq, tagOp, IntOperand(uint64(errTag), u16Type), boolType, span)

	for _, scope := range slices.Backward(builder.deferScopes) {
		for _, item := range slices.Backward(scope) {
			err := builder.emitDynamicDeferItem(item, isErrOp)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (builder *funcBuilder) emitDynamicDeferItem(item deferItem, isErrOp Operand) error {
	if !item.isErr {
		return builder.lowerDeferredStmt(item.stmt)
	}

	runBB := builder.newBlock()
	skipBB := builder.newBlock()
	builder.emitBranch(isErrOp, runBB, skipBB, item.stmt.Span())

	builder.curBlock = runBB

	err := builder.lowerDeferredStmt(item.stmt)
	if err != nil {
		return err
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.emitGoto(skipBB, item.stmt.Span())
	}

	builder.curBlock = skipBB

	return nil
}

func unwrapDistinct(typ *sema.Type) *sema.Type {
	for typ != nil && typ.IsDistinct() && typ.Distinct != nil {
		typ = typ.Distinct.Underlying
	}

	return typ
}

func isStdResultType(typ *sema.Type) bool {
	typ = unwrapDistinct(typ)
	if typ == nil || !typ.IsEnum() || typ.Enum == nil {
		return false
	}

	return typ.Enum.Name == "Result" && (typ.Enum.ModulePath == "std.result" || typ.Enum.ModulePath == "")
}

func isStdOptionType(typ *sema.Type) bool {
	typ = unwrapDistinct(typ)
	if typ == nil || !typ.IsEnum() || typ.Enum == nil {
		return false
	}

	return typ.Enum.Name == "Option" && (typ.Enum.ModulePath == "std.option" || typ.Enum.ModulePath == "")
}

func enumVariantByName(typ *sema.Type, name string) (*sema.VariantInfo, bool) {
	typ = unwrapDistinct(typ)
	if typ == nil || !typ.IsEnum() || typ.Enum == nil {
		return nil, false
	}

	return typ.Enum.Variant(name)
}

func fallibleErrVariantTag(typ *sema.Type) (uint16, bool) {
	if isStdResultType(typ) {
		if variant, ok := enumVariantByName(typ, "Err"); ok {
			return variant.Tag, true
		}
	}

	if isStdOptionType(typ) {
		if variant, ok := enumVariantByName(typ, "None"); ok {
			return variant.Tag, true
		}
	}

	return 0, false
}

func isFallibleEnumType(typ *sema.Type) bool {
	_, ok := fallibleErrVariantTag(typ)

	return ok
}

func (builder *funcBuilder) lowerBlock(block *ast.BlockStmt) error {
	if block == nil {
		return nil
	}

	builder.pushDeferScope()

	for _, stmt := range block.Stmts {
		if builder.isTerminated(builder.curBlock) {
			break
		}

		err := builder.lowerStmt(stmt)
		if err != nil {
			builder.popDeferScope()

			return err
		}
	}

	defers := builder.popDeferScope()
	if !builder.isTerminated(builder.curBlock) {
		return builder.emitDeferList(defers, false)
	}

	return nil
}

func (builder *funcBuilder) lowerStmt(stmt ast.Stmt) error {
	if stmt == nil {
		return nil
	}

	if handled, err := builder.lowerControlStmt(stmt); handled {
		return err
	}

	return builder.lowerSimpleStmt(stmt)
}

func (builder *funcBuilder) lowerControlStmt(stmt ast.Stmt) (bool, error) {
	switch typed := stmt.(type) {
	case *ast.BlockStmt:
		return true, builder.lowerBlock(typed)
	case *ast.ReturnStmt:
		return true, builder.lowerReturn(typed)
	case *ast.IfStmt:
		return true, builder.lowerIf(typed)
	case *ast.SwitchStmt:
		return true, builder.lowerSwitchStmt(typed)
	case *ast.BreakStmt:
		return true, builder.lowerBreak(typed)
	case *ast.ContinueStmt:
		return true, builder.lowerContinue(typed)
	default:
		return builder.lowerLoopControlStmt(stmt)
	}
}

func (builder *funcBuilder) lowerLoopControlStmt(stmt ast.Stmt) (bool, error) {
	switch typed := stmt.(type) {
	case *ast.ForStmt:
		return true, builder.lowerFor(typed)
	case *ast.ForInStmt:
		return true, builder.lowerForIn(typed)
	case *ast.WhileLetStmt:
		return true, builder.lowerWhileLet(typed)
	default:
		return false, nil
	}
}

func (builder *funcBuilder) lowerDeferStmt(stmt *ast.DeferStmt) {
	if len(builder.deferScopes) == 0 {
		builder.pushDeferScope()
	}

	last := len(builder.deferScopes) - 1
	builder.deferScopes[last] = append(builder.deferScopes[last], deferItem{
		stmt:  stmt.Body,
		isErr: stmt.IsErr,
	})
}

func (builder *funcBuilder) lowerSimpleStmt(stmt ast.Stmt) error {
	switch typed := stmt.(type) {
	case *ast.VarDecl:
		if typed.BindingPattern != nil {
			return builder.lowerDestructBinding(typed.BindingPattern, typed.Init, true, typed.Span())
		}

		return builder.lowerBinding(typed, typed.Init, true)
	case *ast.ConstDecl:
		if typed.BindingPattern != nil {
			return builder.lowerDestructBinding(typed.BindingPattern, typed.Init, false, typed.Span())
		}

		return builder.lowerBinding(typed, typed.Init, false)
	case *ast.AssignStmt:
		return builder.lowerAssign(typed)
	case *ast.IncDecStmt:
		return builder.lowerIncDec(typed)
	case *ast.ExprStmt:
		return builder.lowerExprStmt(typed)
	case *ast.DeferStmt:
		builder.lowerDeferStmt(typed)

		return nil
	default:
		return fmt.Errorf("%w: statement %T in `%s`", ErrUnsupportedNode, stmt, builder.inst.DisplayName)
	}
}

func (builder *funcBuilder) lowerDestructBinding(
	pat *ast.Pattern,
	initExpr ast.Expr,
	mutable bool,
	span source.Span,
) error {
	val, err := builder.lowerExpr(initExpr)
	if err != nil {
		return err
	}

	if builder.isTerminated(builder.curBlock) {
		return nil
	}

	rhsType := val.Type
	tmpLocal := builder.newTemp(rhsType, span)
	builder.emitAssign(LocalPlace(tmpLocal), useRvalue(val, rhsType), span)

	return builder.lowerDestructAssign(LocalPlace(tmpLocal), rhsType, pat, mutable)
}

func (builder *funcBuilder) lowerDestructAssign(
	place Place,
	typ *sema.Type,
	pat *ast.Pattern,
	mutable bool,
) error {
	if pat == nil || pat.Kind == ast.PatternWildcard {
		return nil
	}

	if pat.Kind == ast.PatternIdent {
		return builder.lowerDestructIdent(place, pat, mutable)
	}

	if pat.Kind == ast.PatternTuple && typ != nil && typ.IsTuple() {
		return builder.lowerDestructTupleElems(place, typ, pat, mutable)
	}

	return fmt.Errorf("%w: unsupported destructuring pattern kind %d", ErrUnsupportedNode, pat.Kind)
}

func (builder *funcBuilder) lowerDestructIdent(place Place, pat *ast.Pattern, mutable bool) error {
	sym, ok := builder.inst.Module.Info.PatternBindings[pat]
	if !ok || sym == nil {
		return fmt.Errorf("%w: missing destructuring binding symbol", ErrInvariant)
	}

	bindType := builder.resolveType(sym.Type)
	localID := builder.addLocal(sym.Name, bindType, false, mutable, sym.Span)
	builder.localBySym[sym.ID] = localID
	builder.emitAssign(LocalPlace(localID), useRvalue(PlaceOperand(place, bindType), bindType), pat.Span())

	return nil
}

func (builder *funcBuilder) lowerDestructTupleElems(
	place Place,
	typ *sema.Type,
	pat *ast.Pattern,
	mutable bool,
) error {
	for idx, elemPat := range pat.TupleElems {
		if idx >= len(typ.Struct.Fields) {
			break
		}

		elemType := builder.resolveType(typ.Struct.Fields[idx].Type)
		elemPlace := appendPlaceProj(place, fieldProj(idx, elemType))

		err := builder.lowerDestructAssign(elemPlace, elemType, elemPat, mutable)
		if err != nil {
			return err
		}
	}

	return nil
}

func (builder *funcBuilder) lowerBinding(decl ast.Node, initExpr ast.Expr, mutable bool) error {
	sym, ok := builder.inst.Module.Info.Defs[decl]
	if !ok || sym == nil {
		return fmt.Errorf("%w: missing symbol for local binding", ErrInvariant)
	}

	localType := builder.resolveType(sym.Type)
	localID := builder.addLocal(sym.Name, localType, false, mutable, sym.Span)
	builder.localBySym[sym.ID] = localID

	if initExpr == nil {
		builder.emitAssign(LocalPlace(localID), useRvalue(ZeroOperand(localType), localType), sym.Span)

		return nil
	}

	val, err := builder.lowerExpr(initExpr)
	if err != nil {
		return err
	}

	if builder.isTerminated(builder.curBlock) {
		return nil
	}

	builder.emitAssign(LocalPlace(localID), useRvalue(val, localType), initExpr.Span())

	return nil
}

func (builder *funcBuilder) lowerReturn(stmt *ast.ReturnStmt) error {
	if stmt.Value == nil {
		err := builder.emitAllDefersOnReturn(false, emptyOperand(), false, stmt.Span())
		if err != nil {
			return err
		}

		builder.setTerm(newReturnTerm(false, emptyOperand(), stmt.Span()))

		return nil
	}

	val, err := builder.lowerExpr(stmt.Value)
	if err != nil {
		return err
	}

	if builder.isTerminated(builder.curBlock) {
		return nil
	}

	retType := builder.fn.ReturnType
	if retType == nil || retType.IsVoid() || retType.IsNever() {
		err = builder.emitAllDefersOnReturn(false, emptyOperand(), false, stmt.Span())
		if err != nil {
			return err
		}

		builder.setTerm(newReturnTerm(false, emptyOperand(), stmt.Span()))

		return nil
	}

	// Preserve return value in a temporary before running defers.
	retTmp := builder.newTemp(retType, stmt.Span())
	builder.emitAssign(LocalPlace(retTmp), useRvalue(val, retType), stmt.Span())
	retOp := PlaceOperand(LocalPlace(retTmp), retType)

	err = builder.emitAllDefersOnReturn(true, retOp, false, stmt.Span())
	if err != nil {
		return err
	}

	builder.setTerm(newReturnTerm(true, retOp, stmt.Span()))

	return nil
}

func (builder *funcBuilder) lowerIf(stmt *ast.IfStmt) error {
	thenBB := builder.newBlock()
	mergeBB := builder.newBlock()

	elseBB := mergeBB
	if stmt.Else != nil {
		elseBB = builder.newBlock()
	}

	if stmt.Pattern != nil {
		err := builder.lowerPatternCondition(stmt.Cond, stmt.Pattern, thenBB, elseBB)
		if err != nil {
			return err
		}
	} else {
		cond, err := builder.lowerExpr(stmt.Cond)
		if err != nil {
			return err
		}

		builder.emitBranch(cond, thenBB, elseBB, stmt.Cond.Span())
	}

	builder.curBlock = thenBB

	err := builder.lowerBlock(stmt.Then)
	if err != nil {
		return err
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.emitGoto(mergeBB, stmt.Then.Span())
	}

	if stmt.Else != nil {
		builder.curBlock = elseBB

		err = builder.lowerStmt(stmt.Else)
		if err != nil {
			return err
		}

		if !builder.isTerminated(builder.curBlock) {
			builder.emitGoto(mergeBB, stmt.Else.Span())
		}
	}

	builder.curBlock = mergeBB

	return nil
}

func (builder *funcBuilder) lowerPatternCondition(
	targetExpr ast.Expr,
	pat *ast.Pattern,
	matchedBB, failBB BlockID,
) error {
	targetOp, err := builder.lowerExpr(targetExpr)
	if err != nil {
		return err
	}

	targetType := builder.exprType(targetExpr)
	targetLocal := builder.newTemp(targetType, targetExpr.Span())
	builder.emitAssign(LocalPlace(targetLocal), useRvalue(targetOp, targetType), targetExpr.Span())

	return builder.lowerPatternMatch(LocalPlace(targetLocal), targetType, pat, matchedBB, failBB)
}

func (builder *funcBuilder) lowerFor(stmt *ast.ForStmt) error {
	if stmt.Init != nil {
		err := builder.lowerStmt(stmt.Init)
		if err != nil {
			return err
		}
	}

	condBB := builder.newBlock()
	bodyBB := builder.newBlock()
	postBB := builder.newBlock()
	exitBB := builder.newBlock()

	builder.emitGoto(condBB, stmt.Span())

	err := builder.lowerForCond(stmt, condBB, bodyBB, exitBB)
	if err != nil {
		return err
	}

	err = builder.lowerForBodyAndPost(stmt, bodyBB, postBB, condBB, exitBB)
	if err != nil {
		return err
	}

	builder.curBlock = exitBB

	return nil
}

func (builder *funcBuilder) lowerForCond(stmt *ast.ForStmt, condBB, bodyBB, exitBB BlockID) error {
	builder.curBlock = condBB
	if stmt.Cond == nil {
		builder.emitGoto(bodyBB, stmt.Span())

		return nil
	}

	cond, err := builder.lowerExpr(stmt.Cond)
	if err != nil {
		return err
	}

	builder.emitBranch(cond, bodyBB, exitBB, stmt.Cond.Span())

	return nil
}

func (builder *funcBuilder) lowerForBodyAndPost(
	stmt *ast.ForStmt,
	bodyBB, postBB, condBB, exitBB BlockID,
) error {
	label := ""
	if stmt.Label != nil {
		label = stmt.Label.Name
	}

	builder.loops = append(builder.loops, loopTargets{
		label:      label,
		isBlock:    false,
		breakBB:    exitBB,
		continueBB: postBB,
		deferDepth: len(builder.deferScopes),
		hasResult:  false,
		resLocal:   0,
		resType:    nil,
	})

	builder.curBlock = bodyBB
	err := builder.lowerBlock(stmt.Body)
	builder.loops = builder.loops[:len(builder.loops)-1]

	if err != nil {
		return err
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.emitGoto(postBB, stmt.Body.Span())
	}

	builder.curBlock = postBB
	if stmt.Post != nil {
		err = builder.lowerStmt(stmt.Post)
		if err != nil {
			return err
		}
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.emitGoto(condBB, stmt.Span())
	}

	return nil
}

func emptyLoopTargets() loopTargets {
	return loopTargets{
		label:      "",
		isBlock:    false,
		breakBB:    NoBlockID,
		continueBB: NoBlockID,
		deferDepth: 0,
		hasResult:  false,
		resLocal:   0,
		resType:    nil,
	}
}

func (builder *funcBuilder) pushLoop(labelIdent *ast.Ident, breakBB, continueBB BlockID) {
	label := ""
	if labelIdent != nil {
		label = labelIdent.Name
	}

	builder.loops = append(builder.loops, loopTargets{
		label:      label,
		isBlock:    false,
		breakBB:    breakBB,
		continueBB: continueBB,
		deferDepth: len(builder.deferScopes),
		hasResult:  false,
		resLocal:   0,
		resType:    nil,
	})
}

func (builder *funcBuilder) pushValueTarget(
	labelIdent *ast.Ident,
	isBlock bool,
	breakBB, continueBB BlockID,
	resLocal LocalID,
	resType *sema.Type,
) {
	label := ""
	if labelIdent != nil {
		label = labelIdent.Name
	}

	builder.loops = append(builder.loops, loopTargets{
		label:      label,
		isBlock:    isBlock,
		breakBB:    breakBB,
		continueBB: continueBB,
		deferDepth: len(builder.deferScopes),
		hasResult:  true,
		resLocal:   resLocal,
		resType:    resType,
	})
}

func (builder *funcBuilder) popLoop() {
	builder.loops = builder.loops[:len(builder.loops)-1]
}

func (builder *funcBuilder) findLoop(label *ast.Ident) (loopTargets, error) {
	if len(builder.loops) == 0 {
		return emptyLoopTargets(), fmt.Errorf("%w: break/continue outside loop", ErrInvariant)
	}

	if label == nil || !label.IsValid() {
		for _, target := range slices.Backward(builder.loops) {
			if !target.isBlock {
				return target, nil
			}
		}

		return emptyLoopTargets(), fmt.Errorf("%w: break/continue outside loop", ErrInvariant)
	}

	for _, target := range slices.Backward(builder.loops) {
		if target.label == label.Name {
			return target, nil
		}
	}

	return emptyLoopTargets(), fmt.Errorf("%w: unknown loop label `%s`", ErrInvariant, label.Name)
}

func (builder *funcBuilder) lowerBreak(stmt *ast.BreakStmt) error {
	valSym := builder.inst.Module.Info.BreakValueSyms[stmt]

	var (
		target loopTargets
		err    error
	)

	if valSym != nil {
		target, err = builder.findLoop(nil)
	} else {
		target, err = builder.findLoop(stmt.Label)
	}

	if err != nil {
		return err
	}

	err = builder.lowerBreakResult(stmt, valSym, target)
	if err != nil {
		return err
	}

	err = builder.emitDefersDownTo(target.deferDepth)
	if err != nil {
		return err
	}

	builder.emitGoto(target.breakBB, stmt.Span())

	return nil
}

func (builder *funcBuilder) lowerBreakResult(stmt *ast.BreakStmt, valSym *sema.Symbol, target loopTargets) error {
	if !target.hasResult || target.resType == nil || target.resType.IsVoid() || target.resType.IsNever() {
		return nil
	}

	if valSym != nil {
		place, typ, err := builder.resolveCapturePlace(valSym)
		if err != nil {
			return err
		}

		builder.emitAssign(LocalPlace(target.resLocal), useRvalue(PlaceOperand(place, typ), target.resType), stmt.Span())

		return nil
	}

	if stmt.Value == nil {
		return nil
	}

	val, err := builder.lowerExpr(stmt.Value)
	if err != nil {
		return err
	}

	if !builder.isTerminated(builder.curBlock) {
		builder.emitAssign(LocalPlace(target.resLocal), useRvalue(val, target.resType), stmt.Value.Span())
	}

	return nil
}

func (builder *funcBuilder) lowerContinue(stmt *ast.ContinueStmt) error {
	target, err := builder.findLoop(stmt.Label)
	if err != nil {
		return err
	}

	err = builder.emitDefersDownTo(target.deferDepth)
	if err != nil {
		return err
	}

	builder.emitGoto(target.continueBB, stmt.Span())

	return nil
}

func (builder *funcBuilder) pinProjectedPlace(place Place, typ *sema.Type, span source.Span) Place {
	if len(place.Projections) == 0 {
		return place
	}

	if !place.IsGlobal && !placeStartsWithIndirect(builder.fn, place) {
		builder.markAddrTaken(place)
	}

	ptrType := builder.unit.Program.Types.Pointer(typ, false)
	ptrLocal := builder.newTemp(ptrType, span)
	builder.emitAssign(LocalPlace(ptrLocal), addrOfRvalue(place, ptrType), span)

	return localPlaceWithProjs(ptrLocal, derefProj(typ))
}

func (builder *funcBuilder) lowerAssign(stmt *ast.AssignStmt) error {
	if builder.inst.Module.Info.DiscardStmts[stmt] {
		_, err := builder.lowerExpr(stmt.Value)

		return err
	}

	dstPlace, dstType, err := builder.lowerPlace(stmt.Target)
	if err != nil {
		return err
	}

	dstPlace = builder.pinProjectedPlace(dstPlace, dstType, stmt.Target.Span())

	rhsVal, err := builder.lowerExpr(stmt.Value)
	if err != nil {
		return err
	}

	if stmt.Op == ast.Assign {
		builder.emitAssign(dstPlace, useRvalue(rhsVal, dstType), stmt.Span())

		return nil
	}

	return builder.lowerCompoundAssign(stmt, dstPlace, dstType, rhsVal)
}

func (builder *funcBuilder) lowerCompoundAssign(
	stmt *ast.AssignStmt,
	dstPlace Place,
	dstType *sema.Type,
	rhsVal Operand,
) error {
	binOp, ok := stmt.Op.BinaryOp()
	if !ok {
		return fmt.Errorf("%w: invalid compound assignment operator %v", ErrInvariant, stmt.Op)
	}

	lhsTmp := builder.newTemp(dstType, stmt.Target.Span())
	builder.emitAssign(LocalPlace(lhsTmp), useRvalue(PlaceOperand(dstPlace, dstType), dstType), stmt.Target.Span())

	lhsOp := PlaceOperand(LocalPlace(lhsTmp), dstType)

	var (
		resOp Operand
		err   error
	)

	if dstType != nil && dstType.IsMultiPointer() && (binOp == ast.BinaryAdd || binOp == ast.BinarySub) {
		resOp, err = builder.lowerMultiPtrBinaryOp(binOp, lhsOp, rhsVal, dstType, stmt.Span())
	} else {
		resOp, err = builder.emitCheckedBinaryOp(binOp, lhsOp, rhsVal, dstType, stmt.Span())
	}

	if err != nil {
		return err
	}

	builder.emitAssign(dstPlace, useRvalue(resOp, dstType), stmt.Span())

	return nil
}

func (builder *funcBuilder) lowerIncDec(stmt *ast.IncDecStmt) error {
	dstPlace, dstType, err := builder.lowerPlace(stmt.Target)
	if err != nil {
		return err
	}

	dstPlace = builder.pinProjectedPlace(dstPlace, dstType, stmt.Target.Span())

	binOp := ast.BinaryAdd
	if stmt.Op == ast.Dec {
		binOp = ast.BinarySub
	}

	lhsTmp := builder.newTemp(dstType, stmt.Target.Span())
	builder.emitAssign(LocalPlace(lhsTmp), useRvalue(PlaceOperand(dstPlace, dstType), dstType), stmt.Target.Span())

	oneOp := IntOperand(1, dstType)
	lhsOp := PlaceOperand(LocalPlace(lhsTmp), dstType)

	resOp, err := builder.emitCheckedBinaryOp(binOp, lhsOp, oneOp, dstType, stmt.Span())
	if err != nil {
		return err
	}

	builder.emitAssign(dstPlace, useRvalue(resOp, dstType), stmt.Span())

	return nil
}

func (builder *funcBuilder) lowerExprStmt(stmt *ast.ExprStmt) error {
	if call, isCall := stmt.Expr.(*ast.CallExpr); isCall {
		return builder.lowerVoidCall(call)
	}

	_, err := builder.lowerExpr(stmt.Expr)

	return err
}

func clampUint32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	const maxU32 = uint64(^uint32(0))
	if uint64(val) > maxU32 {
		return ^uint32(0)
	}

	return uint32(val)
}

func zeroSpan() source.Span {
	return source.Span{File: source.NoFileID, Start: 0, End: 0}
}

func newBaseRvalue(kind RvalueKind, resType *sema.Type) Rvalue {
	return Rvalue{
		Kind:       kind,
		Operand:    emptyOperand(),
		LHS:        emptyOperand(),
		RHS:        emptyOperand(),
		Low:        emptyOperand(),
		High:       emptyOperand(),
		Place:      LocalPlace(0),
		BinOp:      ast.BinaryInvalid,
		UnOp:       ast.UnaryInvalid,
		CastKind:   CastIntWiden,
		VariantTag: 0,
		FuncID:     0,
		DynVTable:  "",
		Checked:    false,
		Operands:   nil,
		ResultType: resType,
	}
}

func useRvalue(operand Operand, typ *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueUse, typ)
	rval.Operand = operand

	return rval
}

func binaryRvalue(binOp ast.BinaryOp, lhs, rhs Operand, resType *sema.Type, checked bool) Rvalue {
	rval := newBaseRvalue(RvalueBinary, resType)
	rval.LHS = lhs
	rval.RHS = rhs
	rval.BinOp = binOp
	rval.Checked = checked

	return rval
}

func unaryRvalue(unOp ast.UnaryOp, operand Operand, resType *sema.Type, checked bool) Rvalue {
	rval := newBaseRvalue(RvalueUnary, resType)
	rval.Operand = operand
	rval.UnOp = unOp
	rval.Checked = checked

	return rval
}

func addrOfRvalue(place Place, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueAddrOf, resType)
	rval.Place = place

	return rval
}

func structRvalue(operands []Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueStruct, resType)
	rval.Operands = operands

	return rval
}

func arrayRvalue(operands []Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueArray, resType)
	rval.Operands = operands

	return rval
}

func enumRvalue(tag uint16, operands []Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueEnum, resType)
	rval.VariantTag = tag
	rval.Operands = operands

	return rval
}

func enumTagRvalue(op Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueEnumTag, resType)
	rval.Operand = op

	return rval
}

func castRvalue(kind CastKind, op Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueCast, resType)
	rval.Operand = op
	rval.CastKind = kind

	return rval
}

func closureRvalue(fnID FuncID, captures []Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueClosure, resType)
	rval.FuncID = fnID
	rval.Operands = captures

	return rval
}

func makeDynRvalue(dataPtr Operand, vtableSym string, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueMakeDyn, resType)
	rval.Operand = dataPtr
	rval.DynVTable = vtableSym

	return rval
}

func sliceLenRvalue(operand Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueSliceLen, resType)
	rval.Operand = operand

	return rval
}

func sliceIndexRvalue(base, idx Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueSliceIndex, resType)
	rval.LHS = base
	rval.RHS = idx

	return rval
}

func subsliceRvalue(base, low, high Operand, resType *sema.Type) Rvalue {
	rval := newBaseRvalue(RvalueSubslice, resType)
	rval.Operand = base
	rval.Low = low
	rval.High = high

	return rval
}

func derefProj(resType *sema.Type) Projection {
	return Projection{
		Kind:       ProjDeref,
		FieldIndex: 0,
		VariantTag: 0,
		IndexLocal: 0,
		ResultType: resType,
	}
}

func fieldProj(fieldIdx int, resType *sema.Type) Projection {
	return Projection{
		Kind:       ProjField,
		FieldIndex: fieldIdx,
		VariantTag: 0,
		IndexLocal: 0,
		ResultType: resType,
	}
}

func indexProj(idxLocal LocalID, resType *sema.Type) Projection {
	return Projection{
		Kind:       ProjIndex,
		FieldIndex: 0,
		VariantTag: 0,
		IndexLocal: idxLocal,
		ResultType: resType,
	}
}

func enumFieldProj(variantTag uint16, fieldIdx int, resType *sema.Type) Projection {
	return Projection{
		Kind:       ProjEnumField,
		FieldIndex: fieldIdx,
		VariantTag: variantTag,
		IndexLocal: 0,
		ResultType: resType,
	}
}

func localPlaceWithProjs(local LocalID, projs ...Projection) Place {
	return Place{
		IsGlobal:    false,
		Global:      NoGlobalID,
		Local:       local,
		Projections: projs,
	}
}

func appendPlaceProj(base Place, projs ...Projection) Place {
	combined := make([]Projection, 0, len(base.Projections)+len(projs))
	combined = append(combined, base.Projections...)
	combined = append(combined, projs...)

	return Place{
		IsGlobal:    base.IsGlobal,
		Global:      base.Global,
		Local:       base.Local,
		Projections: combined,
	}
}

func (builder *funcBuilder) emitBinaryTemp(
	binOp ast.BinaryOp,
	lhs, rhs Operand,
	resType *sema.Type,
	span source.Span,
) Operand {
	dst := builder.newTemp(resType, span)
	builder.emitAssign(LocalPlace(dst), binaryRvalue(binOp, lhs, rhs, resType, false), span)

	return PlaceOperand(LocalPlace(dst), resType)
}

func (builder *funcBuilder) operandToPlace(operand Operand, span source.Span) Place {
	if operand.Kind == OperandPlace {
		return operand.Place
	}

	tmp := builder.newTemp(operand.Type, span)
	builder.emitAssign(LocalPlace(tmp), useRvalue(operand, operand.Type), span)

	return LocalPlace(tmp)
}

func (builder *funcBuilder) canLowerAsPlace(expr ast.Expr) bool {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return builder.canLowerAsPlace(typed.Expr)
	case *ast.IdentExpr:
		return builder.canLowerIdentAsPlace(typed)
	case *ast.SelectorExpr:
		return builder.canLowerSelectorAsPlace(typed)
	case *ast.DerefExpr:
		ptrType := builder.exprType(typed.Target)

		return ptrType != nil && ptrType.IsPointer()
	case *ast.IndexExpr:
		return builder.canLowerIndexAsPlace(typed)
	default:
		return false
	}
}

func (builder *funcBuilder) canLowerIdentAsPlace(ident *ast.IdentExpr) bool {
	sym, ok := builder.inst.Module.Info.Uses[ident]
	if !ok || sym == nil {
		return false
	}

	if sym.IsGlobal {
		_, exists := builder.globalBySym[sym.ID]

		return exists
	}

	_, exists := builder.localBySym[sym.ID]

	return exists
}

func (builder *funcBuilder) canLowerSelectorAsPlace(sel *ast.SelectorExpr) bool {
	if sym, ok := builder.inst.Module.Info.Uses[sel]; ok && sym != nil && sym.IsGlobal {
		_, exists := builder.globalBySym[sym.ID]

		return exists
	}

	if !builder.canLowerAsPlace(sel.BaseExpr) {
		return false
	}

	baseType := builder.exprType(sel.BaseExpr)
	if baseType != nil && baseType.IsPointer() {
		baseType = builder.resolveType(baseType.PtrElem)
	}

	if baseType == nil || baseType.Kind != sema.TypeStruct || baseType.Struct == nil {
		return false
	}

	_, hasField := baseType.Struct.Field(sel.Member.Name)

	return hasField
}

func (builder *funcBuilder) canLowerIndexAsPlace(idxExpr *ast.IndexExpr) bool {
	if _, ok := builder.inst.IndexMutCalls[idxExpr]; ok {
		return true
	}

	if _, ok := builder.inst.IndexCalls[idxExpr]; ok {
		return true
	}

	targetType := builder.exprType(idxExpr.Target)
	if targetType != nil && targetType.IsMultiPointer() {
		return true
	}

	return builder.canLowerAsPlace(idxExpr.Target) &&
		targetType != nil && (targetType.IsSlice() || targetType.IsArray())
}

func (builder *funcBuilder) materializePlace(expr ast.Expr) (Place, *sema.Type, error) {
	if builder.canLowerAsPlace(expr) {
		return builder.lowerPlace(expr)
	}

	val, exprErr := builder.lowerExpr(expr)
	if exprErr != nil {
		return LocalPlace(0), nil, exprErr
	}

	tmp := builder.newTemp(val.Type, expr.Span())
	builder.emitAssign(LocalPlace(tmp), useRvalue(val, val.Type), expr.Span())

	return LocalPlace(tmp), val.Type, nil
}
