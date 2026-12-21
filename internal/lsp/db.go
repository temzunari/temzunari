// Package lsp implements Temzunari's standalone LSP 3.17 language server backed by a
// lightweight Red-Green incremental query layer (CST -> Public Signature Index -> Body Sema
// with Early Cutoff). By architectural invariant, internal/lsp MUST NEVER import internal/driver.
package lsp

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

// DocSnapshot holds the immutable cached incremental analysis state for one open workspace document.
type DocSnapshot struct {
	URI             string
	Path            string
	Version         int
	Content         string
	ContentHash     string
	PublicSigHash   string
	DepSigHash      string
	FileSet         *source.FileSet
	SrcFile         *source.File
	CST             *cst.Tree
	AST             *ast.File
	Program         *sema.Program
	Diagnostics     []diag.Diagnostic
	SemaAnalysesRun int
}

// Database implements a lightweight Salsa/Red-Green incremental cache across open documents.
// When a file's public signature hash (`PublicSigHash`) does not change (e.g., edits inside
// function bodies), dependent modules experience Early Cutoff and skip re-analysis.
type Database struct {
	mu           sync.RWMutex
	rootDir      string
	docs         map[string]*DocSnapshot
	globalSigRev uint64
	sigHashes    map[string]string
	parsedCache  *sema.ParsedModuleCache
}

// NewDatabase creates an empty Red-Green incremental database with a shared std module cache.
func NewDatabase() *Database {
	return &Database{
		mu:           sync.RWMutex{},
		rootDir:      "",
		docs:         make(map[string]*DocSnapshot),
		globalSigRev: 1,
		sigHashes:    make(map[string]string),
		parsedCache:  sema.NewParsedModuleCache(),
	}
}

// SetRootDir configures the workspace root directory for module resolution.
func (db *Database) SetRootDir(dir string) {
	db.mu.Lock()
	db.rootDir = dir
	db.mu.Unlock()
}

// ApplyDocumentChanges applies LSP 3.17 incremental or full content changes to uri and re-analyzes it.
func (db *Database) ApplyDocumentChanges(
	uri string,
	version int,
	changes []TextDocumentContentChangeEvent,
) *DocSnapshot {
	if len(changes) == 0 {
		return db.Snapshot(uri)
	}

	db.mu.Lock()
	defer db.mu.Unlock()

	base := ""
	if prev := db.docs[uri]; prev != nil {
		base = prev.Content
	}

	updated := ApplyContentChanges(base, changes)

	return db.updateDocumentLocked(uri, version, updated)
}

// UpdateDocument parses content, checks PublicSigHash for Early Cutoff, and returns the updated snapshot.
func (db *Database) UpdateDocument(uri string, version int, content string) *DocSnapshot {
	db.mu.Lock()
	defer db.mu.Unlock()

	return db.updateDocumentLocked(uri, version, content)
}

// CloseDocument removes uri from the open document set.
func (db *Database) CloseDocument(uri string) {
	db.mu.Lock()
	delete(db.docs, uri)
	delete(db.sigHashes, uri)

	db.globalSigRev++
	db.mu.Unlock()
}

// Snapshot returns the up-to-date immutable DocSnapshot for uri, re-analyzing ONLY if another
// document's public signature hash changed (Red-Green Early Cutoff).
func (db *Database) Snapshot(uri string) *DocSnapshot {
	db.mu.Lock()
	defer db.mu.Unlock()

	snap, ok := db.docs[uri]
	if !ok {
		return nil
	}

	depSig := db.computeDepSigHashLocked(uri)
	if snap.Program != nil && snap.DepSigHash == depSig {
		return snap
	}

	// Re-parse into a fresh snapshot so concurrent readers of the previous snapshot never race.
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(snap.Path, snap.Content)
	bag := diag.NewBag()

	tree, _ := parser.Parse(srcFile, bag)
	astFile, _ := ast.Lower(tree, bag)

	next := &DocSnapshot{
		URI:             snap.URI,
		Path:            snap.Path,
		Version:         snap.Version,
		Content:         snap.Content,
		ContentHash:     snap.ContentHash,
		PublicSigHash:   snap.PublicSigHash,
		DepSigHash:      "",
		FileSet:         fileSet,
		SrcFile:         srcFile,
		CST:             tree,
		AST:             astFile,
		Program:         nil,
		Diagnostics:     bag.Diagnostics(),
		SemaAnalysesRun: snap.SemaAnalysesRun,
	}

	db.analyzeSnapshotLocked(next, bag)
	db.docs[uri] = next

	return next
}

// AllSnapshots returns all currently open document snapshots.
func (db *Database) AllSnapshots() []*DocSnapshot {
	db.mu.RLock()
	uris := make([]string, 0, len(db.docs))

	for uri := range db.docs {
		uris = append(uris, uri)
	}

	db.mu.RUnlock()

	slices.Sort(uris)

	out := make([]*DocSnapshot, 0, len(uris))

	for _, uri := range uris {
		if snap := db.Snapshot(uri); snap != nil {
			out = append(out, snap)
		}
	}

	return out
}

// LoadDiskFileIfNeeded opens a file from disk if not already open in the workspace.
func (db *Database) LoadDiskFileIfNeeded(path string) *DocSnapshot {
	uri := PathToURI(path)
	if snap := db.Snapshot(uri); snap != nil {
		return snap
	}

	root, openErr := os.OpenRoot(filepath.Dir(path))
	if openErr != nil {
		return nil
	}

	data, readErr := root.ReadFile(filepath.Base(path))
	closeErr := root.Close()

	if readErr != nil || closeErr != nil {
		return nil
	}

	return db.UpdateDocument(uri, 0, string(data))
}

func (db *Database) updateDocumentLocked(uri string, version int, content string) *DocSnapshot {
	path := URIToPath(uri)
	contentHash := sha256Hex(content)

	prev := db.docs[uri]
	if prev != nil && prev.ContentHash == contentHash {
		updated := *prev
		updated.Version = version
		db.docs[uri] = &updated

		return &updated
	}

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(path, content)
	parseBag := diag.NewBag()

	tree, _ := parser.Parse(srcFile, parseBag)
	astFile, _ := ast.Lower(tree, parseBag)

	pubSigHash := computePublicSignatureHash(astFile)
	oldSigHash := db.sigHashes[uri]

	if pubSigHash != oldSigHash {
		db.sigHashes[uri] = pubSigHash
		db.globalSigRev++
	}

	prevRuns := 0
	if prev != nil {
		prevRuns = prev.SemaAnalysesRun
	}

	snap := &DocSnapshot{
		URI:             uri,
		Path:            path,
		Version:         version,
		Content:         content,
		ContentHash:     contentHash,
		PublicSigHash:   pubSigHash,
		DepSigHash:      "",
		FileSet:         fileSet,
		SrcFile:         srcFile,
		CST:             tree,
		AST:             astFile,
		Program:         nil,
		Diagnostics:     parseBag.Diagnostics(),
		SemaAnalysesRun: prevRuns,
	}

	db.analyzeSnapshotLocked(snap, parseBag)
	db.docs[uri] = snap

	return snap
}

func (db *Database) analyzeSnapshotLocked(snap *DocSnapshot, bag *diag.Bag) {
	if snap.AST == nil {
		snap.Diagnostics = bag.Diagnostics()

		return
	}

	loader := db.makeOverlayLoaderLocked(filepath.Dir(snap.Path))
	modName := strings.TrimSuffix(filepath.Base(snap.Path), ".tmznr")

	prog, _ := sema.AnalyzeFileWithCache(snap.FileSet, snap.AST, bag, sema.Options{
		Loader:          loader,
		EntryModulePath: modName,
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        true,
	}, db.parsedCache)

	bag.Deduplicate()
	bag.Sort()

	snap.Program = prog
	snap.Diagnostics = bag.Diagnostics()
	snap.DepSigHash = db.computeDepSigHashLocked(snap.URI)
	snap.SemaAnalysesRun++
}

func (db *Database) computeDepSigHashLocked(excludeURI string) string {
	keys := make([]string, 0, len(db.sigHashes))

	for uri := range db.sigHashes {
		if uri != excludeURI {
			keys = append(keys, uri)
		}
	}

	slices.Sort(keys)

	hasher := sha256.New()
	for _, uri := range keys {
		hasher.Write([]byte(uri + "=" + db.sigHashes[uri] + "\x00"))
	}

	return hex.EncodeToString(hasher.Sum(nil))
}

func (db *Database) makeOverlayLoaderLocked(entryDir string) sema.ModuleSourceFunc {
	overlayByPath := make(map[string]string, len(db.docs))
	for _, doc := range db.docs {
		overlayByPath[filepath.Clean(doc.Path)] = doc.Content
	}

	fsLoader := sema.NewFSLoader(entryDir)
	rootLoader := sema.NewFSLoader(db.rootDir)

	return func(modPath string) (string, string, bool, error) {
		rel := filepath.Join(strings.Split(modPath, ".")...) + ".tmznr"
		bases := []string{entryDir, db.rootDir, filepath.Join(db.rootDir, "src")}

		for _, base := range bases {
			if base == "" {
				continue
			}

			cand := filepath.Clean(filepath.Join(base, rel))
			if text, ok := overlayByPath[cand]; ok {
				return cand, text, true, nil
			}
		}

		foundPath, src, ok, fsErr := fsLoader(modPath)
		if ok || fsErr != nil {
			return foundPath, src, ok, fsErr
		}

		if db.rootDir != "" {
			return rootLoader(modPath)
		}

		return "", "", false, nil
	}
}

// URIToPath converts a `file://` URI to a local filesystem path.
func URIToPath(uri string) string {
	if !strings.HasPrefix(uri, "file://") {
		return uri
	}

	parsed, err := url.Parse(uri)
	if err != nil {
		return strings.TrimPrefix(uri, "file://")
	}

	return filepath.FromSlash(parsed.Path)
}

// PathToURI converts a local filesystem path to a `file://` URI.
func PathToURI(path string) string {
	if strings.HasPrefix(path, "file://") {
		return path
	}

	abs, err := filepath.Abs(path)
	if err == nil {
		path = abs
	}

	var parsed url.URL

	parsed.Scheme = "file"
	parsed.Path = filepath.ToSlash(path)

	return parsed.String()
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))

	return hex.EncodeToString(sum[:])
}
