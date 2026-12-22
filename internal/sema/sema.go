package sema

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

var (
	// ErrNilFileSet indicates AnalyzeFile received a nil *source.FileSet.
	ErrNilFileSet = errors.New("semantic analysis requires a non-nil source.FileSet")
	// ErrNilEntryFile indicates AnalyzeFile received a nil entry *ast.File.
	ErrNilEntryFile = errors.New("semantic analysis requires a non-nil entry ast.File")
)

const (
	diagCodePositionalArg        = "E0106"
	diagCodeModuleNotFound       = "E0301"
	diagCodeDuplicateDecl        = "E0302"
	diagCodeCyclicImport         = "E0303"
	diagCodeUndefinedSymbol      = "E0304"
	diagCodeInaccessibleItem     = "E0305"
	diagCodePrivateStructCtor    = "E0306"
	diagCodeTypeMismatch         = "E0307"
	diagCodeInvalidOperator      = "E0308"
	diagCodeVoidValueUse         = "E0309"
	diagCodeNotCallable          = "E0310"
	diagCodeWrongArgCount        = "E0311"
	diagCodeImmutableAssign      = "E0312"
	diagCodeInvalidReturn        = "E0313"
	diagCodeNonBoolCondition     = "E0314"
	diagCodeArgLabelMismatch     = "E0315"
	diagCodeSliceComparison      = "E0316"
	diagCodeConflictingTypeInfer = "E0317"
	diagCodeCannotInferTypeParam = "E0318"
	diagCodeConstraintViolation  = "E0319"
	diagCodeMissingReturn        = "E0320"
	diagCodeRecursiveType        = "E0321"
	diagCodeInvalidMain          = "E0322"
	diagCodeLossyConversion      = "E0323"
	diagCodeMissingInitializer   = "E0324"
	diagCodeNonExhaustiveSwitch  = "E0326"
	diagCodeImplicitCapture      = "E0327"
	diagCodeInvalidLabel         = "E0328"
	diagCodeInvalidTryOp         = "E0329"
	diagCodeInvalidConstExpr     = "E0330"
	diagCodeMacroError           = "E0331"
	diagCodeUnusedReturn         = "E0340"
	diagCodeUnknownAttribute     = "E0341"
	diagCodePackedFieldAddr      = "E0342"
	diagCodeNotDynCompatible     = "E0343"
	diagCodeSendSyncViolation    = "E0344"
	diagCodeUnusedVar            = "E0345"
	diagCodeUnusedImport         = "E0346"
	diagCodeDanglingDoc          = "E0347"
	diagCodeBrokenDocLink        = "E0348"

	stdOptionPath = "std.option"
	stdResultPath = "std.result"
	stdRangePath  = "std.range"
)

// Options configures semantic analysis behavior.
type Options struct {
	// Loader resolves imported modules. If nil, only embedded `std.*` modules are loaded.
	Loader ModuleSourceFunc
	// EntryModulePath names the entry module. If empty, defaults to "main".
	EntryModulePath string
	// RequireMain enforces that the entry module defines `function main()`.
	RequireMain bool
	// Target selects the compilation target (defaults to x86_64-linux when zero).
	Target target.Spec
	// AllowUnused disables Go/Zig-style strict unused local variable and import errors.
	AllowUnused bool
	// TestMode retains `@test`, `@bench`, and `@fuzz` functions during analysis and lowering.
	TestMode bool
}

// AnalyzeFile loads dependencies of entryFile, resolves all names and types,
// validates language invariants, and returns a typed Program ready for compilation or execution.
// Source-level errors are appended to bag; returned Go errors indicate API misuse or I/O failure.
func AnalyzeFile(
	fileSet *source.FileSet,
	entryFile *ast.File,
	bag *diag.Bag,
	opts Options,
) (*Program, error) {
	return AnalyzeFileWithCache(fileSet, entryFile, bag, opts, nil)
}

// AnalyzeFileWithCache behaves like AnalyzeFile while reusing cleanly parsed
// standard-library ASTs from cache when non-nil.
func AnalyzeFileWithCache(
	fileSet *source.FileSet,
	entryFile *ast.File,
	bag *diag.Bag,
	opts Options,
	cache *ParsedModuleCache,
) (*Program, error) {
	if fileSet == nil {
		return nil, ErrNilFileSet
	}

	if entryFile == nil {
		return nil, ErrNilEntryFile
	}

	targetSpec := opts.Target
	if targetSpec.PointerSize == 0 {
		targetSpec = target.LinuxAMD64()
	}

	types := NewTypeTable()
	types.SetPointerSize(targetSpec.PointerSize)

	alloc := newSymbolAllocator()
	universe, builtinTraits := newUniverseScope(types, alloc)
	builtinMod := newBuiltinModule(types, universe, alloc)

	loader := newModuleLoader(fileSet, bag, opts.Loader, universe, builtinMod, cache)

	entryMod, err := loader.loadEntry(opts.EntryModulePath, entryFile)
	if err != nil {
		return nil, err
	}

	program := &Program{
		Entry:            entryMod.ID,
		Target:           targetSpec,
		Modules:          loader.ordered,
		ModulesByID:      loader.byID,
		Types:            types,
		BuiltinTraits:    builtinTraits,
		Impls:            nil,
		Instantiations:   nil,
		traitImplIndex:   nil,
		indexedTraits:    nil,
		traitMethodIndex: nil,
		inherentIndex:    nil,
		indexedImplCount: 0,
	}

	checker := newAnalyzer(program, loader, bag, alloc, opts)
	checker.analyzeProgram()
	program.syncImplIndex()

	return program, nil
}

type genericForward struct {
	targetFunc *Symbol
	builtin    BuiltinID
	typeArgs   []*Type
}

type globalCheckState uint8

const (
	globalUnchecked globalCheckState = iota
	globalChecking
	globalChecked
)

type closureContext struct {
	lit      *ast.FuncLitExpr
	allowed  map[string]*CaptureInfo
	outerTop *Scope
	fnInfo   *FuncInfo
}

type breakTarget struct {
	label      string
	isBlock    bool
	isValue    bool
	deferDepth int
	expected   *Type
	resultType *Type
	hasBreak   bool
}

type pendingDynCheck struct {
	node  *ast.DynTraitType
	trait *TraitInfo
}

type analyzer struct {
	program        *Program
	loader         *moduleLoader
	types          *TypeTable
	bag            *diag.Bag
	alloc          *symbolAllocator
	opts           Options
	currentMod     *Module
	currentFunc    *FuncInfo
	currentScope   *Scope
	currentImpl    *ImplInfo
	currentTrait   *TraitInfo
	currentSelf    *Type
	closureStack   []*closureContext
	loopDepth      int
	loopLabels     []string
	breakTargets   []*breakTarget
	deferDepth     int
	deferLoopBase  int
	resolvedTypes    map[SymbolID]bool
	resolvedTraits   map[*TraitInfo]bool
	pendingDynChecks []pendingDynCheck
	typeAliasStack   map[SymbolID]bool
	globalStates   map[SymbolID]globalCheckState
	typeForwards   map[SymbolID][]genericForward
	instIndex      map[string]InstantiationID
	nextInstID     InstantiationID
	comptimeConsts map[ModuleID]map[string]comptimeVal
	comptimeFuncs  map[ModuleID]map[string]*ast.FunctionDecl
	comptimeSteps  int
	macros         map[ModuleID]map[string]*ast.MacroDecl
	macroOrigins   map[ast.Node]ModuleID
	macroScopes    map[ast.Node][]uint64
	macroHygieneID   uint64
	macroDepth       int
	macroSteps       int
	macroExpandCount int
	validatedDynExpr map[*ast.DynTraitType]bool
	strictUnused     bool
}

func newAnalyzer(
	program *Program,
	loader *moduleLoader,
	bag *diag.Bag,
	alloc *symbolAllocator,
	opts Options,
) *analyzer {
	return &analyzer{
		program:        program,
		loader:         loader,
		types:          program.Types,
		bag:            bag,
		alloc:          alloc,
		opts:           opts,
		currentMod:     nil,
		currentFunc:    nil,
		currentScope:   nil,
		currentImpl:    nil,
		currentTrait:   nil,
		currentSelf:    nil,
		closureStack:   nil,
		loopDepth:      0,
		loopLabels:     nil,
		breakTargets:   nil,
		deferDepth:     0,
		deferLoopBase:  0,
		resolvedTypes:    make(map[SymbolID]bool),
		resolvedTraits:   make(map[*TraitInfo]bool),
		pendingDynChecks: nil,
		typeAliasStack:   make(map[SymbolID]bool),
		globalStates:   make(map[SymbolID]globalCheckState),
		typeForwards:   make(map[SymbolID][]genericForward),
		instIndex:      make(map[string]InstantiationID),
		nextInstID:     1,
		comptimeConsts: make(map[ModuleID]map[string]comptimeVal),
		comptimeFuncs:  make(map[ModuleID]map[string]*ast.FunctionDecl),
		comptimeSteps:  0,
		macros:         make(map[ModuleID]map[string]*ast.MacroDecl),
		macroOrigins:   make(map[ast.Node]ModuleID),
		macroScopes:    make(map[ast.Node][]uint64),
		macroHygieneID:   0,
		macroDepth:       0,
		macroSteps:       0,
		macroExpandCount: 0,
		validatedDynExpr: make(map[*ast.DynTraitType]bool),
		strictUnused:     !opts.AllowUnused,
	}
}

func (state *analyzer) analyzeProgram() {
	state.installPreludeTypes()
	userMods := state.collectUserModules()
	seenMods := make(map[ModuleID]bool, len(userMods))

	for _, mod := range userMods {
		seenMods[mod.ID] = true
	}

	for idx := 0; idx < len(userMods); idx++ {
		mod := userMods[idx]
		state.resetModuleContext(mod)
		state.expandModuleToFixpoint(mod)
		state.collectTopLevelSymbols(mod)
		userMods = state.appendNewlyLoadedUserMods(userMods, seenMods)
	}

	for _, mod := range userMods {
		state.resetModuleContext(mod)
		state.collectSelectiveImports(mod)
	}

	state.bindPreludeSymbols()
	state.analyzeUserModulePhases(userMods)

	if state.opts.RequireMain {
		if entry := state.program.EntryModule(); entry != nil {
			state.checkEntryMain(entry)
		}
	}
}

func (state *analyzer) appendNewlyLoadedUserMods(userMods []*Module, seen map[ModuleID]bool) []*Module {
	for _, mod := range state.program.Modules {
		if mod.ID == BuiltinModuleID || mod.AST == nil || seen[mod.ID] {
			continue
		}

		seen[mod.ID] = true

		userMods = append(userMods, mod)
	}

	return userMods
}

func (state *analyzer) collectUserModules() []*Module {
	userMods := make([]*Module, 0, len(state.program.Modules))

	for _, mod := range state.program.Modules {
		if mod.ID == BuiltinModuleID || mod.AST == nil {
			continue
		}

		userMods = append(userMods, mod)
	}

	return userMods
}

func (state *analyzer) analyzeUserModulePhases(userMods []*Module) {
	for _, mod := range userMods {
		state.resetModuleContext(mod)
		state.resolveTopLevelSignatures(mod)
		state.expandStaticStmtsInModule(mod)
		state.expandModuleMacros(mod)
	}

	for _, mod := range userMods {
		state.resetModuleContext(mod)
		state.checkTraitSuperCycles(mod)
		state.validateModuleDynTypes(mod)
		state.validateModuleImpls(mod)
		state.checkRecursiveStructs(mod)
	}

	for _, mod := range userMods {
		state.resetModuleContext(mod)
		state.checkModuleBodies(mod)
		state.maybeCheckUnusedImports(mod)
		state.extractAndValidateDocComments(mod)
	}
}

func (state *analyzer) maybeCheckUnusedImports(mod *Module) {
	if !state.strictUnused || strings.HasPrefix(mod.Path, stdModuleRoot+".") || mod.Path == stdModuleRoot {
		return
	}

	state.checkUnusedImports(mod)
}

func (state *analyzer) resetModuleContext(mod *Module) {
	state.currentMod = mod
	state.currentFunc = nil
	state.currentScope = mod.Scope
	state.currentImpl = nil
	state.currentTrait = nil
	state.currentSelf = nil
	state.loopDepth = 0
	state.loopLabels = nil
	state.breakTargets = nil
	state.deferDepth = 0
	state.deferLoopBase = 0
}

func (state *analyzer) installPreludeTypes() {
	for _, stdPath := range []string{stdOptionPath, stdResultPath, stdRangePath} {
		if _, already := state.loader.byPath[stdPath]; already {
			continue
		}

		modID, err := state.loader.resolveModule(stdPath, zeroSpan())
		if err != nil || !modID.IsValid() {
			continue
		}

		state.program.Modules = state.loader.ordered
		state.program.ModulesByID = state.loader.byID
	}
}

func (state *analyzer) bindPreludeSymbols() {
	preludeBindings := []struct {
		modPath string
		symName string
	}{
		{modPath: stdOptionPath, symName: typeNameOption},
		{modPath: stdResultPath, symName: typeNameResult},
		{modPath: stdRangePath, symName: "Range"},
		{modPath: stdRangePath, symName: "RangeInclusive"},
	}

	for _, binding := range preludeBindings {
		mod, ok := state.program.ModuleByPath(binding.modPath)
		if !ok {
			continue
		}

		sym, found := mod.Scope.LookupLocal(binding.symName)
		if !found {
			continue
		}

		if _, exists := state.loader.universe.LookupLocal(binding.symName); !exists {
			_, _ = state.loader.universe.Define(sym)
		}

		if binding.modPath == stdOptionPath && binding.symName == typeNameOption {
			state.bindPartialOrdReturnType(mod, sym)
		}
	}
}

func (state *analyzer) bindPartialOrdReturnType(optMod *Module, optSym *Symbol) {
	builtins := state.program.BuiltinTraits
	if builtins == nil || builtins.PartialOrd == nil || builtins.Ordering == nil {
		return
	}

	prevMod := state.currentMod
	prevScope := state.currentScope
	state.currentMod = optMod
	state.currentScope = optMod.Scope

	optType := state.ensureTypeSymbolResolved(optSym)

	state.currentMod = prevMod
	state.currentScope = prevScope

	if optType.IsInvalid() {
		return
	}

	optOrdering := state.types.InstantiateEnum(optType, []*Type{builtins.Ordering})
	if method, ok := builtins.PartialOrd.Method("partial_compare"); ok &&
		method.Symbol != nil && method.Symbol.Type != nil && method.Symbol.Type.Func != nil {
		method.Symbol.Type.Func.Return = optOrdering
	}
}

func (state *analyzer) expandModuleToFixpoint(mod *Module) {
	const maxExpandPasses = 8

	recordPreExpansionImportRefs(mod)

	for range maxExpandPasses {
		beforeMacros := state.macroExpandCount
		condBefore := state.evaluateModuleConditionals(mod)
		loadedCond := state.loadNewImportsFromAST(mod)
		state.expandModuleMacros(mod)
		macrosExpanded := state.macroExpandCount - beforeMacros
		condAfter := state.evaluateModuleConditionals(mod)
		loadedAfter := state.loadNewImportsFromAST(mod)

		if macrosExpanded == 0 && !condBefore && !condAfter && !loadedCond && !loadedAfter {
			break
		}
	}
}

func (state *analyzer) loadNewImportsFromAST(mod *Module) bool {
	if mod == nil || mod.AST == nil || state.loader == nil {
		return false
	}

	loadedAny := false

	for _, decl := range mod.AST.Decls {
		imp, ok := decl.(*ast.ImportDecl)
		if !ok || !imp.Path.IsValid() {
			continue
		}

		targetPath := imp.Path.String()
		if _, exists := mod.Imports[targetPath]; exists {
			continue
		}

		targetID, err := state.loader.resolveModule(targetPath, imp.Span())
		if err != nil || !targetID.IsValid() {
			continue
		}

		mod.Imports[targetPath] = targetID
		state.program.Modules = state.loader.ordered
		state.program.ModulesByID = state.loader.byID
		loadedAny = true
	}

	return loadedAny
}

func (state *analyzer) analyzeLoadedModules(mods []*Module) {
	for _, mod := range mods {
		state.resetModuleContext(mod)
		state.expandModuleToFixpoint(mod)
		state.collectTopLevelSymbols(mod)
	}

	for _, mod := range mods {
		state.resetModuleContext(mod)
		state.collectSelectiveImports(mod)
	}

	state.analyzeUserModulePhases(mods)
}

func (state *analyzer) isVisibleFrom(ownerModID ModuleID, isPublic, isPackageVisible bool) bool {
	if ownerModID == state.currentMod.ID || isPublic {
		return true
	}

	if !isPackageVisible {
		return false
	}

	ownerMod, ok := state.program.ModulesByID[ownerModID]
	if !ok || ownerMod == nil || state.currentMod == nil {
		return false
	}

	return samePackagePath(ownerMod.Path, state.currentMod.Path)
}

func (state *analyzer) isModuleItemVisible(targetMod *Module, itemName string, sym *Symbol) bool {
	if targetMod == nil || sym == nil {
		return false
	}

	if targetMod.ID == state.currentMod.ID {
		return true
	}

	if sym.Module != targetMod.ID {
		_, reexported := targetMod.ReexportSymbols[itemName]

		return reexported
	}

	return state.isVisibleFrom(targetMod.ID, sym.Public, sym.PackageVisible)
}

func samePackagePath(pathA, pathB string) bool {
	if pathA == pathB {
		return true
	}

	if pathA == builtinModulePath || pathB == builtinModulePath {
		return false
	}

	rootA, hasRootA := packageRoot(pathA)
	rootB, hasRootB := packageRoot(pathB)

	if !hasRootA && !hasRootB {
		return true
	}

	return hasRootA && hasRootB && rootA == rootB
}

func recordPreExpansionImportRefs(mod *Module) {
	if mod == nil || mod.AST == nil || mod.UsedImportAliases == nil {
		return
	}

	for _, decl := range mod.AST.Decls {
		switch decl.(type) {
		case *ast.MacroDecl, *ast.StaticIfDecl, *ast.StaticSwitchDecl:
			ast.Walk(decl, func(node ast.Node) bool {
				switch typed := node.(type) {
				case *ast.IdentExpr:
					mod.UsedImportAliases[typed.Name] = true
				case *ast.NamedType:
					if len(typed.Path.Segments) > 0 {
						mod.UsedImportAliases[typed.Path.Segments[0].Name] = true
					}
				}

				return true
			})
		}
	}
}

func (state *analyzer) spanText(span source.Span) (string, bool) {
	if !span.IsValid() || state.loader == nil || state.loader.fileSet == nil {
		return "", false
	}

	file, ok := state.loader.fileSet.File(span.File)
	if !ok {
		return "", false
	}

	content := file.Content()
	if span.Start < 0 || span.End < span.Start || span.End > len(content) {
		return "", false
	}

	return content[span.Start:span.End], true
}

func (state *analyzer) checkUnusedImports(mod *Module) {
	if mod == nil || mod.AST == nil || mod.Scope == nil {
		return
	}

	for _, decl := range mod.AST.Decls {
		imp, ok := decl.(*ast.ImportDecl)
		if !ok || !isUnusedImportDecl(mod, imp) {
			continue
		}

		diagnostic := diag.New(diag.SeverityError, fmt.Sprintf("unused import `%s`", imp.Path.String())).
			WithCode(diagCodeUnusedImport).
			WithPrimaryLabel(imp.Span(), "imported here but never used").
			WithHelp("remove the unused import or mark it `public import` to re-export").
			WithMachineFix(
				fmt.Sprintf("remove unused import `%s`", imp.Path.String()),
				imp.Span(),
				"",
			)
		state.addDiag(diagnostic)
	}
}

func isUnusedImportDecl(mod *Module, imp *ast.ImportDecl) bool {
	if imp.Public {
		return false
	}

	if len(imp.Items) > 0 {
		return isUnusedSelectiveImport(mod, imp)
	}

	sym, found := mod.Info.Defs[imp]
	if !found || sym == nil || sym.Used {
		return false
	}

	if mod.UsedImportAliases != nil && mod.UsedImportAliases[sym.Name] {
		return false
	}

	pathStr := imp.Path.String()

	return pathStr != stdOptionPath && pathStr != stdResultPath && pathStr != stdRangePath
}

func isUnusedSelectiveImport(mod *Module, imp *ast.ImportDecl) bool {
	for _, item := range imp.Items {
		bindName := item.Name.Name
		if item.Alias != nil && item.Alias.IsValid() {
			bindName = item.Alias.Name
		}

		if mod.UsedImportAliases != nil && mod.UsedImportAliases[bindName] {
			return false
		}
	}

	return true
}

func (state *analyzer) addDiag(diagnostic diag.Diagnostic) {
	if state.bag == nil {
		return
	}

	state.bag.Add(diagnostic)
}

func (state *analyzer) reportError(code, message, label, help string, span source.Span) {
	state.reportErrorWithSecondary(code, message, label, help, span, zeroSpan(), "")
}

func (state *analyzer) reportErrorWithSecondary(
	code, message, label, help string,
	span, secSpan source.Span,
	secLabel string,
) {
	diagnostic := diag.New(diag.SeverityError, message).
		WithCode(code).
		WithPrimaryLabel(span, label)

	if secSpan.IsValid() && secLabel != "" {
		diagnostic = diagnostic.WithSecondaryLabel(secSpan, secLabel)
	}

	if help != "" {
		diagnostic = diagnostic.WithHelp(help)
	}

	state.addDiag(diagnostic)
}

func (state *analyzer) currentFuncReturnSpan() source.Span {
	if state.currentFunc == nil {
		return zeroSpan()
	}

	if state.currentFunc.Decl != nil {
		if state.currentFunc.Decl.ReturnType != nil {
			return state.currentFunc.Decl.ReturnType.Span()
		}

		return state.currentFunc.Decl.Name.Span
	}

	if state.currentFunc.ClosureLit != nil {
		if state.currentFunc.ClosureLit.ReturnType != nil {
			return state.currentFunc.ClosureLit.ReturnType.Span()
		}

		return state.currentFunc.ClosureLit.Span()
	}

	if state.currentFunc.Symbol != nil {
		return state.currentFunc.Symbol.Span
	}

	return zeroSpan()
}

func (state *analyzer) baseBindingDeclSpan(expr ast.Expr) source.Span {
	if expr == nil || state.currentMod == nil {
		return zeroSpan()
	}

	if sym := state.currentMod.Info.Uses[expr]; sym != nil && sym.Span.IsValid() {
		return sym.Span
	}

	return state.baseBindingDeclSpan(unwrapPlaceParentExpr(expr))
}

func unwrapPlaceParentExpr(expr ast.Expr) ast.Expr {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return typed.Expr
	case *ast.SelectorExpr:
		return typed.BaseExpr
	case *ast.IndexExpr:
		return typed.Target
	case *ast.DerefExpr:
		return typed.Target
	default:
		return nil
	}
}

func (state *analyzer) reportWarning(code, message, label, help string, span source.Span) {
	diagnostic := diag.New(diag.SeverityWarning, message).
		WithCode(code).
		WithPrimaryLabel(span, label)

	if help != "" {
		diagnostic = diagnostic.WithHelp(help)
	}

	state.addDiag(diagnostic)
}

func (state *analyzer) reportDuplicate(name string, newSpan, prevSpan source.Span) {
	diagnostic := diag.New(diag.SeverityError, fmt.Sprintf("duplicate declaration `%s`", name)).
		WithCode(diagCodeDuplicateDecl).
		WithPrimaryLabel(newSpan, "redeclared here")

	if prevSpan.IsValid() {
		diagnostic = diagnostic.WithSecondaryLabel(prevSpan, "previous declaration here")
	}

	state.addDiag(diagnostic)
}

func (state *analyzer) recordInstantiation(
	fnSym *Symbol,
	typeArgs []*Type,
	callSpan source.Span,
) InstantiationID {
	key := makeInstantiationKey(fnSym.ID, typeArgs)
	if existing, ok := state.instIndex[key]; ok {
		return existing
	}

	nextID := state.nextInstID
	state.nextInstID++

	copiedArgs := slices.Clone(typeArgs)
	inst := &Instantiation{
		ID:       nextID,
		Func:     fnSym,
		TypeArgs: copiedArgs,
		CallSpan: callSpan,
	}

	state.program.Instantiations = append(state.program.Instantiations, inst)
	state.instIndex[key] = nextID

	return nextID
}

func makeInstantiationKey(symID SymbolID, typeArgs []*Type) string {
	var builder strings.Builder

	fmt.Fprintf(&builder, "%d:", symID)

	for idx, arg := range typeArgs {
		if idx > 0 {
			builder.WriteByte(',')
		}

		writeTypeKey(&builder, arg)
	}

	return builder.String()
}

func writeTypeKey(builder *strings.Builder, typ *Type) {
	if typ == nil {
		builder.WriteString("<nil>")

		return
	}

	if writeCompositeTypeKey(builder, typ) {
		return
	}

	builder.WriteString(typ.String())
}

func writeCompositeTypeKey(builder *strings.Builder, typ *Type) bool {
	switch typ.Kind {
	case TypeTypeParam:
		writeTypeParamKey(builder, typ)
	case TypeSlice:
		writeSliceTypeKey(builder, typ)
	case TypeArray:
		fmt.Fprintf(builder, "[%d]", typ.ArrayLen)
		writeTypeKey(builder, typ.ArrayElem)
	case TypePointer:
		writePointerTypeKey(builder, typ)
	case TypeStruct:
		writeStructTypeKey(builder, typ)
	case TypeEnum:
		writeEnumTypeKey(builder, typ)
	case TypeDistinct:
		writeDistinctTypeKey(builder, typ)
	case TypeFunc:
		writeFuncTypeKey(builder, typ)
	case TypeInvalid, TypeVoid, TypeNever, TypeBool, TypeInt, TypeFloat,
		TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return false
	}

	return true
}

func writeDistinctTypeKey(builder *strings.Builder, typ *Type) {
	if typ.Distinct == nil {
		builder.WriteString(typ.String())

		return
	}

	if typ.Distinct.Origin != nil {
		fmt.Fprintf(builder, "D(%d:%s:%s)", typ.Distinct.Origin.ID, typ.Distinct.ModulePath, typ.Distinct.Name)

		return
	}

	fmt.Fprintf(builder, "D(%d:%s:%s)", typ.Distinct.Module, typ.Distinct.ModulePath, typ.Distinct.Name)
}

func writeFuncTypeKey(builder *strings.Builder, typ *Type) {
	if typ.Func == nil {
		builder.WriteString(typ.String())

		return
	}

	builder.WriteString("F(")

	for idx, param := range typ.Func.Params {
		if idx > 0 {
			builder.WriteByte(',')
		}

		writeTypeKey(builder, param.Type)
	}

	builder.WriteString(")->")
	writeTypeKey(builder, typ.Func.Return)

	if typ.Func.IsClosure {
		builder.WriteString("[cap:")

		for idx, capInfo := range typ.Func.Captures {
			if idx > 0 {
				builder.WriteByte(',')
			}

			if capInfo.ByPointer {
				builder.WriteByte('&')
			}

			if capInfo.Symbol != nil {
				fmt.Fprintf(builder, "%d:", capInfo.Symbol.ID)
			}

			writeTypeKey(builder, capInfo.Type)
		}

		builder.WriteByte(']')
	}
}

func writeTypeParamKey(builder *strings.Builder, typ *Type) {
	if typ.TypeParam == nil {
		builder.WriteString(typ.String())

		return
	}

	fmt.Fprintf(builder, "TP(%d:%d:%s)", typ.TypeParam.Owner, typ.TypeParam.Index, typ.TypeParam.Name)
}

func writeSliceTypeKey(builder *strings.Builder, typ *Type) {
	if typ.SliceConst {
		builder.WriteString("[]const ")
	} else {
		builder.WriteString("[]")
	}

	writeTypeKey(builder, typ.SliceElem)
}

func writePointerTypeKey(builder *strings.Builder, typ *Type) {
	if typ.PtrConst {
		builder.WriteString("*const ")
	} else {
		builder.WriteString("*")
	}

	writeTypeKey(builder, typ.PtrElem)
}

func writeStructTypeKey(builder *strings.Builder, typ *Type) {
	if typ.Struct == nil || typ.Struct.Origin == nil {
		builder.WriteString(typ.String())

		return
	}

	fmt.Fprintf(builder, "S(%d", typ.Struct.Origin.ID)

	for _, arg := range typ.Struct.TypeArgs {
		builder.WriteByte(',')
		writeTypeKey(builder, arg)
	}

	builder.WriteByte(')')
}

func writeEnumTypeKey(builder *strings.Builder, typ *Type) {
	if typ.Enum == nil || typ.Enum.Origin == nil {
		builder.WriteString(typ.String())

		return
	}

	fmt.Fprintf(builder, "E(%d", typ.Enum.Origin.ID)

	for _, arg := range typ.Enum.TypeArgs {
		builder.WriteByte(',')
		writeTypeKey(builder, arg)
	}

	builder.WriteByte(')')
}
