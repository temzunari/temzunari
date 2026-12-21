package sema

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

const cachedFileIDBase source.FileID = 1 << 24

type parsedCacheKey struct {
	displayPath string
	contentHash [sha256.Size]byte
}

type cachedParsedModule struct {
	srcFile *source.File
	astFile *ast.File
}

// ParsedModuleCache caches cleanly parsed and lowered AST files (primarily embedded `std.*`
// modules) across compilations using content-addressed SHA-256 keys. It is safe for concurrent use.
type ParsedModuleCache struct {
	mu      sync.RWMutex
	fileSet *source.FileSet
	entries map[parsedCacheKey]cachedParsedModule
}

// NewParsedModuleCache creates an empty, thread-safe ParsedModuleCache.
func NewParsedModuleCache() *ParsedModuleCache {
	return &ParsedModuleCache{
		mu:      sync.RWMutex{},
		fileSet: source.NewFileSetWithBaseID(cachedFileIDBase),
		entries: make(map[parsedCacheKey]cachedParsedModule),
	}
}

func (cache *ParsedModuleCache) loadOrParse(
	targetPath string,
	displayPath string,
	content string,
	fileSet *source.FileSet,
	bag *diag.Bag,
) (*source.File, *ast.File, error) {
	// Only cache standard library modules without macro definitions/calls so AST nodes stay strictly read-only.
	if cache == nil || !strings.HasPrefix(targetPath, stdPrefix) {
		return parseAndLowerModule(targetPath, displayPath, content, fileSet, bag)
	}

	key := parsedCacheKey{
		displayPath: displayPath,
		contentHash: sha256.Sum256([]byte(content)),
	}

	cache.mu.RLock()
	entry, hit := cache.entries[key]
	cache.mu.RUnlock()

	if hit {
		fileSet.AttachFile(entry.srcFile)

		return entry.srcFile, cloneASTFile(entry.astFile), nil
	}

	cache.mu.Lock()
	defer cache.mu.Unlock()

	if existing, found := cache.entries[key]; found {
		fileSet.AttachFile(existing.srcFile)

		return existing.srcFile, cloneASTFile(existing.astFile), nil
	}

	tempBag := diag.NewBag()
	srcFile := cache.fileSet.Add(displayPath, content)

	tree, err := parser.Parse(srcFile, tempBag)
	if err != nil {
		return nil, nil, fmt.Errorf("parse module %q: %w", targetPath, err)
	}

	astFile, err := ast.Lower(tree, tempBag)
	if err != nil {
		return nil, nil, fmt.Errorf("lower module %q: %w", targetPath, err)
	}

	if tempBag.HasErrors() || astFileHasMacros(astFile) {
		return parseAndLowerModule(targetPath, displayPath, content, fileSet, bag)
	}

	cache.entries[key] = cachedParsedModule{
		srcFile: srcFile,
		astFile: astFile,
	}

	fileSet.AttachFile(srcFile)

	return srcFile, cloneASTFile(astFile), nil
}

func cloneASTFile(file *ast.File) *ast.File {
	if file == nil {
		return nil
	}

	return &ast.File{
		Base:   file.Base,
		FileID: file.FileID,
		Decls:  cloneDeclSlice(file.Decls),
	}
}

func parseAndLowerModule(
	targetPath string,
	displayPath string,
	content string,
	fileSet *source.FileSet,
	bag *diag.Bag,
) (*source.File, *ast.File, error) {
	srcFile := fileSet.Add(displayPath, content)

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		return nil, nil, fmt.Errorf("parse module %q: %w", targetPath, err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		return nil, nil, fmt.Errorf("lower module %q: %w", targetPath, err)
	}

	return srcFile, astFile, nil
}

func astFileHasMacros(file *ast.File) bool {
	if file == nil {
		return false
	}

	for _, decl := range file.Decls {
		if _, isMacro := decl.(*ast.MacroDecl); isMacro {
			return true
		}
	}

	return false
}
