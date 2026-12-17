package sema

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

var (
	// ErrNilFileSet indicates AnalyzeFile received a nil *source.FileSet.
	ErrNilFileSet = errors.New("semantic analysis requires a non-nil source.FileSet")
	// ErrNilEntryFile indicates AnalyzeFile received a nil entry *ast.File.
	ErrNilEntryFile = errors.New("semantic analysis requires a non-nil entry ast.File")
)

const (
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
	diagCodeLocalEscape          = "E0325"
	diagCodeNonExhaustiveSwitch  = "E0326"
	diagCodeImplicitCapture      = "E0327"
	diagCodeInvalidLabel         = "E0328"
	diagCodeInvalidTryOp         = "E0329"
	diagCodeInvalidConstExpr     = "E0330"
	diagCodeMacroError           = "E0331"
)

// Options configures semantic analysis behavior.
type Options struct {
	// Loader resolves imported modules. If nil, only embedded `std.*` modules are loaded.
	Loader ModuleSourceFunc
	// EntryModulePath names the entry module. If empty, defaults to "main".
	EntryModulePath string
	// RequireMain enforces that the entry module defines `function main()`.
	RequireMain bool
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
	if fileSet == nil {
		return nil, ErrNilFileSet
	}

	if entryFile == nil {
		return nil, ErrNilEntryFile
	}

	types := NewTypeTable()
	alloc := newSymbolAllocator()
	universe, builtinTraits := newUniverseScope(types, alloc)
	builtinMod := newBuiltinModule(types, universe, alloc)

	loader := newModuleLoader(fileSet, bag, opts.Loader, universe, builtinMod)

	entryMod, err := loader.loadEntry(opts.EntryModulePath, entryFile)
	if err != nil {
		return nil, err
	}

	program := &Program{
		Entry:          entryMod.ID,
		Modules:        loader.ordered,
		ModulesByID:    loader.byID,
		Types:          types,
		BuiltinTraits:  builtinTraits,
		Impls:          nil,
		Instantiations: nil,
	}

	checker := newAnalyzer(program, loader, bag, alloc, opts)
	checker.analyzeProgram()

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
	typeAliasStack map[SymbolID]bool
	globalStates   map[SymbolID]globalCheckState
	typeForwards   map[SymbolID][]genericForward
	instIndex      map[string]InstantiationID
	nextInstID     InstantiationID
	comptimeConsts map[ModuleID]map[string]comptimeVal
	comptimeFuncs  map[ModuleID]map[string]*ast.FunctionDecl
	macros         map[ModuleID]map[string]*ast.MacroDecl
	macroHygieneID uint64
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
		typeAliasStack: make(map[SymbolID]bool),
		globalStates:   make(map[SymbolID]globalCheckState),
		typeForwards:   make(map[SymbolID][]genericForward),
		instIndex:      make(map[string]InstantiationID),
		nextInstID:     1,
		comptimeConsts: make(map[ModuleID]map[string]comptimeVal),
		comptimeFuncs:  make(map[ModuleID]map[string]*ast.FunctionDecl),
		macros:         make(map[ModuleID]map[string]*ast.MacroDecl),
		macroHygieneID: 0,
	}
}

func (state *analyzer) analyzeProgram() {
	for _, mod := range state.program.Modules {
		if mod.ID == BuiltinModuleID || mod.AST == nil {
			continue
		}

		state.analyzeModule(mod)
	}

	if state.opts.RequireMain {
		if entry := state.program.EntryModule(); entry != nil {
			state.checkEntryMain(entry)
		}
	}
}

func (state *analyzer) analyzeModule(mod *Module) {
	state.currentMod = mod
	state.currentFunc = nil
	state.currentScope = mod.Scope
	state.currentImpl = nil
	state.currentTrait = nil
	state.currentSelf = nil
	state.loopDepth = 0
	state.loopLabels = nil

	state.expandModuleMacros(mod)
	state.evaluateModuleConditionals(mod)
	state.collectTopLevelSymbols(mod)
	state.resolveTopLevelSignatures(mod)
	state.checkRecursiveStructs(mod)
	state.checkModuleBodies(mod)
}

func (state *analyzer) addDiag(diagnostic diag.Diagnostic) {
	if state.bag == nil {
		return
	}

	state.bag.Add(diagnostic)
}

func (state *analyzer) reportError(code, message, label, help string, span source.Span) {
	diagnostic := diag.New(diag.SeverityError, message).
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
	case TypeInvalid, TypeVoid, TypeBool, TypeInt, TypeFloat,
		TypeDistinct, TypeFunc, TypeTrait, TypeModule, TypeMeta:
		builder.WriteString(typ.String())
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
