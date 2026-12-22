package sema

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/std"
)

const (
	stdPrefix  = "std."
	sourceExt  = ".tmznr"
	mainModStr = "main"
)

// ModuleSourceFunc resolves a dot-separated module path (e.g. "std.io" or "util.step")
// into its display path and source text. Returning found == false with err == nil indicates
// that the module does not exist.
type ModuleSourceFunc func(modulePath string) (displayPath string, content string, found bool, err error)

// NewStdOnlyLoader returns a ModuleSourceFunc that resolves only embedded `std.*` modules.
func NewStdOnlyLoader() ModuleSourceFunc {
	return std.ReadModule
}

// NewFSLoader returns a ModuleSourceFunc that resolves `std.*` from embedded standard library
// sources and local modules relative to rootDir (e.g. `util.step` -> `<rootDir>/util/step.tmznr`).
func NewFSLoader(rootDir string) ModuleSourceFunc {
	return func(modulePath string) (string, string, bool, error) {
		if strings.HasPrefix(modulePath, stdPrefix) {
			return std.ReadModule(modulePath)
		}

		relPath, ok := localModuleRelPath(modulePath)
		if !ok {
			return "", "", false, nil
		}

		root, err := os.OpenRoot(rootDir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return "", "", false, nil
			}

			return "", "", false, fmt.Errorf("open module root %q: %w", rootDir, err)
		}

		data, readErr := root.ReadFile(relPath)
		closeErr := root.Close()

		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				return "", "", false, nil
			}

			return "", "", false, fmt.Errorf("read module %q from %q: %w", modulePath, filepath.Join(rootDir, relPath), readErr)
		}

		if closeErr != nil {
			return "", "", false, fmt.Errorf("close module root %q: %w", rootDir, closeErr)
		}

		return filepath.Join(rootDir, relPath), string(data), true, nil
	}
}

// NewMemoryLoader returns a ModuleSourceFunc backed by an in-memory map of
// modulePath -> source code. Any `std.*` module not explicitly overridden in files
// falls back to the embedded standard library.
func NewMemoryLoader(files map[string]string) ModuleSourceFunc {
	cloned := make(map[string]string, len(files))
	maps.Copy(cloned, files)

	return func(modulePath string) (string, string, bool, error) {
		if content, ok := cloned[modulePath]; ok {
			displayPath := strings.ReplaceAll(modulePath, ".", "/") + sourceExt

			return displayPath, content, true, nil
		}

		if strings.HasPrefix(modulePath, stdPrefix) {
			return std.ReadModule(modulePath)
		}

		return "", "", false, nil
	}
}

func localModuleRelPath(modulePath string) (string, bool) {
	if modulePath == "" {
		return "", false
	}

	segments := strings.Split(modulePath, ".")
	for _, seg := range segments {
		if !isIdentSegment(seg) {
			return "", false
		}
	}

	parts := make([]string, len(segments))
	copy(parts, segments)
	parts[len(parts)-1] += sourceExt

	return filepath.Join(parts...), true
}

func isIdentSegment(segment string) bool {
	if segment == "" || !isASCIIIdentStart(segment[0]) {
		return false
	}

	for idx := 1; idx < len(segment); idx++ {
		if !isASCIIIdentPart(segment[idx]) {
			return false
		}
	}

	return true
}

func isASCIIIdentStart(char byte) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') || char == '_'
}

func isASCIIIdentPart(char byte) bool {
	return isASCIIIdentStart(char) || (char >= '0' && char <= '9')
}

type loadState uint8

const (
	loadUnvisited loadState = iota
	loadVisiting
	loadVisited
)

type moduleLoader struct {
	fileSet    *source.FileSet
	bag        *diag.Bag
	sourceFunc ModuleSourceFunc
	cache      *ParsedModuleCache
	universe   *Scope
	nextModID  ModuleID
	byPath     map[string]*Module
	byID       map[ModuleID]*Module
	states     map[string]loadState
	stack      []string
	ordered    []*Module
}

func newModuleLoader(
	fileSet *source.FileSet,
	bag *diag.Bag,
	sourceFunc ModuleSourceFunc,
	universe *Scope,
	builtinMod *Module,
	cache *ParsedModuleCache,
) *moduleLoader {
	if sourceFunc == nil {
		sourceFunc = NewStdOnlyLoader()
	}

	loader := &moduleLoader{
		fileSet:    fileSet,
		bag:        bag,
		sourceFunc: sourceFunc,
		cache:      cache,
		universe:   universe,
		nextModID:  BuiltinModuleID + 1,
		byPath:     map[string]*Module{builtinModulePath: builtinMod},
		byID:       map[ModuleID]*Module{BuiltinModuleID: builtinMod},
		states:     map[string]loadState{builtinModulePath: loadVisited},
		stack:      nil,
		ordered:    []*Module{builtinMod},
	}

	return loader
}

func (loader *moduleLoader) loadEntry(entryPath string, entryAST *ast.File) (*Module, error) {
	if entryPath == "" {
		entryPath = mainModStr
	}

	srcFile, _ := loader.fileSet.File(entryAST.FileID)
	entryMod := loader.allocateModule(entryPath, srcFile, entryAST)
	loader.states[entryPath] = loadVisiting
	loader.stack = append(loader.stack, entryPath)

	err := loader.loadImports(entryMod)
	if err != nil {
		return nil, err
	}

	loader.stack = loader.stack[:len(loader.stack)-1]
	loader.states[entryPath] = loadVisited
	loader.ordered = append(loader.ordered, entryMod)

	return entryMod, nil
}

func (loader *moduleLoader) allocateModule(path string, srcFile *source.File, astFile *ast.File) *Module {
	modID := loader.nextModID
	loader.nextModID++

	mod := &Module{
		ID:         modID,
		Path:       path,
		File:       srcFile,
		AST:        astFile,
		Scope:      NewScope(loader.universe),
		Imports:           make(map[string]ModuleID),
		Reexports:         make(map[string]ModuleID),
		ReexportSymbols:   make(map[string]*Symbol),
		UsedImportAliases: make(map[string]bool),
		DocComment:        "",
		AsmImports:        nil,
		Globals:    nil,
		Funcs:      nil,
		TypeDecls:  nil,
		Traits:     nil,
		Impls:      nil,
		Info:       newTypeInfo(),
	}

	loader.byPath[path] = mod
	loader.byID[modID] = mod

	return mod
}

func (loader *moduleLoader) loadImports(mod *Module) error {
	for _, imp := range mod.AST.Imports() {
		if !imp.Path.IsValid() {
			continue
		}

		targetPath := imp.Path.String()

		targetID, err := loader.resolveModuleFrom(mod, targetPath, imp.Path.Span)
		if err != nil {
			return err
		}

		if targetID.IsValid() {
			mod.Imports[targetPath] = targetID
		}
	}

	return nil
}

func (loader *moduleLoader) resolveModuleFrom(
	caller *Module,
	targetPath string,
	importSpan source.Span,
) (ModuleID, error) {
	resolvedPath := loader.qualifyCrateScopedImport(caller, targetPath)

	return loader.resolveModule(resolvedPath, importSpan)
}

const stdModuleRoot = "std"

func isGlobalModulePath(targetPath string) bool {
	return targetPath == "" || targetPath == builtinModulePath ||
		targetPath == stdModuleRoot || strings.HasPrefix(targetPath, stdModuleRoot+".")
}

func isCrateRootEligible(crate string) bool {
	return crate != "" && crate != mainModStr && crate != stdModuleRoot && crate != builtinModulePath
}

func (loader *moduleLoader) qualifyCrateScopedImport(caller *Module, targetPath string) string {
	if caller == nil || isGlobalModulePath(targetPath) {
		return targetPath
	}

	callerCrate, ok := packageRoot(caller.Path)
	if !ok || !isCrateRootEligible(callerCrate) {
		return targetPath
	}

	if targetPath == callerCrate || strings.HasPrefix(targetPath, callerCrate+".") {
		return targetPath
	}

	scoped := callerCrate + "." + targetPath
	if loader.states[scoped] != loadUnvisited {
		return scoped
	}

	_, _, found, err := loader.sourceFunc(scoped)
	if err == nil && found {
		return scoped
	}

	return targetPath
}

func (loader *moduleLoader) resolveModule(targetPath string, importSpan source.Span) (ModuleID, error) {
	state := loader.states[targetPath]
	if state == loadVisited {
		return loader.byPath[targetPath].ID, nil
	}

	if state == loadVisiting {
		if loader.isSamePackageCycle(targetPath) {
			return loader.byPath[targetPath].ID, nil
		}

		loader.reportCyclicImport(targetPath, importSpan)

		return NoModuleID, nil
	}

	displayPath, content, found, err := loader.sourceFunc(targetPath)
	if err != nil {
		return NoModuleID, fmt.Errorf("load module %q: %w", targetPath, err)
	}

	if !found {
		loader.reportModuleNotFound(targetPath, importSpan)

		return NoModuleID, nil
	}

	srcFile, astFile, err := loader.cache.loadOrParse(targetPath, displayPath, content, loader.fileSet, loader.bag)
	if err != nil {
		return NoModuleID, err
	}

	targetMod := loader.allocateModule(targetPath, srcFile, astFile)
	loader.states[targetPath] = loadVisiting
	loader.stack = append(loader.stack, targetPath)

	err = loader.loadImports(targetMod)
	if err != nil {
		return NoModuleID, err
	}

	loader.stack = loader.stack[:len(loader.stack)-1]
	loader.states[targetPath] = loadVisited
	loader.ordered = append(loader.ordered, targetMod)

	return targetMod.ID, nil
}

func (loader *moduleLoader) reportModuleNotFound(targetPath string, span source.Span) {
	if loader.bag == nil {
		return
	}

	diagnostic := diag.New(diag.SeverityError, fmt.Sprintf("module `%s` not found", targetPath)).
		WithCode(diagCodeModuleNotFound).
		WithPrimaryLabel(span, "cannot resolve module path")
	loader.bag.Add(diagnostic)
}

func (loader *moduleLoader) isSamePackageCycle(targetPath string) bool {
	targetPkg, hasTargetPkg := packageRoot(targetPath)
	if !hasTargetPkg || targetPkg == stdModuleRoot || targetPkg == builtinModulePath {
		return false
	}

	cycleStart := -1

	for idx, entry := range loader.stack {
		if entry == targetPath {
			cycleStart = idx

			break
		}
	}

	if cycleStart < 0 {
		return false
	}

	for _, entry := range loader.stack[cycleStart:] {
		pkg, ok := packageRoot(entry)
		if !ok || pkg != targetPkg {
			return false
		}
	}

	return true
}

func packageRoot(modPath string) (string, bool) {
	dot := strings.IndexByte(modPath, '.')
	if dot <= 0 {
		return "", false
	}

	return modPath[:dot], true
}

func (loader *moduleLoader) reportCyclicImport(targetPath string, span source.Span) {
	if loader.bag == nil {
		return
	}

	cycleStart := 0

	for idx, entry := range loader.stack {
		if entry == targetPath {
			cycleStart = idx

			break
		}
	}

	cycleChain := append([]string{}, loader.stack[cycleStart:]...)
	cycleChain = append(cycleChain, targetPath)

	diagnostic := diag.New(diag.SeverityError, fmt.Sprintf("cyclic import detected for module `%s`", targetPath)).
		WithCode(diagCodeCyclicImport).
		WithPrimaryLabel(span, "import cycle occurs here").
		WithNote("import cycle: " + strings.Join(cycleChain, " -> "))
	loader.bag.Add(diagnostic)
}
