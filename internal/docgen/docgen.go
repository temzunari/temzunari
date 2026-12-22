// Package docgen extracts `///` and `//!` Markdown documentation comments and intra-doc
// cross-links from the shared Temzunari frontend, powering both `temzunari doc` (terminal,
// static searchable HTML, local HTTP server, JSON) and `cmd/temzunari-lsp` Hover.
package docgen

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	docSchemaVersion   = 1
	htmlDirPerm        = 0o755
	htmlFilePerm       = 0o644
	httpReadHeaderTime = 5 * time.Second
	docKindMethod      = "method"
	docKindTrait       = "trait"
	docKindItem        = "item"
)

// ImplDoc describes an `implement Trait for Target` (or orphan `implement`) block and its methods.
type ImplDoc struct {
	TraitName  string
	TargetName string
	Methods    []DocItem
}

// DocItem describes one documented public declaration inside a module.
type DocItem struct {
	Name       string
	Kind       string
	Public     bool
	Signature  string
	DocComment string
	Links      []string
	ModulePath string
	Methods    []DocItem
	TraitImpls []ImplDoc
}

// ModuleDoc holds extracted module-level (`//!`) and public item-level (`///`) documentation.
type ModuleDoc struct {
	Path       string
	FilePath   string
	DocComment string
	Items      []DocItem
}

// PackageDocs aggregates extracted documentation for one or more modules.
type PackageDocs struct {
	Modules []ModuleDoc
}

// ExtractModuleDoc extracts structured public documentation from an analyzed sema.Module,
// including inherent and trait `implement` methods attached to their target types and traits.
// Shared directly between `temzunari doc` and `cmd/temzunari-lsp`.
func ExtractModuleDoc(mod *sema.Module) ModuleDoc {
	if mod == nil {
		return ModuleDoc{Path: "", FilePath: "", DocComment: "", Items: nil}
	}

	filePath := ""
	if mod.File != nil {
		filePath = mod.File.Path()
	}

	items, itemsByName := collectPublicTopLevelItems(mod)
	attachTraitMethods(mod, items, itemsByName)
	attachImplBlocks(mod, items, itemsByName)

	sortDocItems(items)

	return ModuleDoc{
		Path:       mod.Path,
		FilePath:   filePath,
		DocComment: mod.DocComment,
		Items:      items,
	}
}

func collectPublicTopLevelItems(mod *sema.Module) ([]DocItem, map[string]int) {
	var items []DocItem

	itemsByName := make(map[string]int)
	if mod.Scope == nil {
		return items, itemsByName
	}

	for _, sym := range mod.Scope.Symbols() {
		if sym == nil || !sym.Public || sym.Kind == sema.SymModule || sym.Kind == SymKindModuleSkip(sym) {
			continue
		}

		itemsByName[sym.Name] = len(items)
		items = append(items, BuildDocItem(mod.Path, sym))
	}

	return items, itemsByName
}

func attachTraitMethods(mod *sema.Module, items []DocItem, itemsByName map[string]int) {
	for _, traitInfo := range mod.Traits {
		if traitInfo == nil || traitInfo.Symbol == nil || !traitInfo.Symbol.Public {
			continue
		}

		idx, ok := itemsByName[traitInfo.Name]
		if !ok {
			continue
		}

		for _, method := range traitInfo.Methods {
			if method == nil {
				continue
			}

			items[idx].Methods = append(items[idx].Methods, buildTraitMethodDocItem(mod, method))
		}
	}
}

func buildTraitMethodDocItem(mod *sema.Module, method *sema.TraitMethodInfo) DocItem {
	sym := method.Symbol
	if sym == nil && mod.Info != nil && method.Decl != nil {
		sym = mod.Info.Defs[method.Decl]
	}

	if sym != nil {
		item := BuildDocItem(mod.Path, sym)
		item.Kind = docKindMethod
		item.Public = true

		return item
	}

	return DocItem{
		Name:       method.Name,
		Kind:       docKindMethod,
		Public:     true,
		Signature:  "function " + method.Name + "()",
		DocComment: "",
		Links:      nil,
		ModulePath: mod.Path,
		Methods:    nil,
		TraitImpls: nil,
	}
}

func attachImplBlocks(mod *sema.Module, items []DocItem, itemsByName map[string]int) {
	for _, impl := range mod.Impls {
		if impl == nil || impl.Target == nil {
			continue
		}

		targetName := extractImplTargetName(impl.Target)
		if impl.Trait == nil {
			attachInherentImpl(mod, impl, targetName, items, itemsByName)

			continue
		}

		attachTraitImpl(mod, impl, targetName, items, itemsByName)
	}
}

func attachInherentImpl(
	mod *sema.Module,
	impl *sema.ImplInfo,
	targetName string,
	items []DocItem,
	itemsByName map[string]int,
) {
	idx, ok := itemsByName[targetName]
	if !ok {
		return
	}

	for _, mSym := range impl.MethodList {
		if mSym == nil || !mSym.Public {
			continue
		}

		methodItem := BuildDocItem(mod.Path, mSym)
		methodItem.Kind = docKindMethod
		items[idx].Methods = append(items[idx].Methods, methodItem)
	}
}

func attachTraitImpl(
	mod *sema.Module,
	impl *sema.ImplInfo,
	targetName string,
	items []DocItem,
	itemsByName map[string]int,
) {
	if impl.Trait.Symbol != nil && !impl.Trait.Symbol.Public {
		return
	}

	methods := make([]DocItem, 0, len(impl.MethodList))

	for _, mSym := range impl.MethodList {
		if mSym == nil {
			continue
		}

		methodItem := BuildDocItem(mod.Path, mSym)
		methodItem.Kind = docKindMethod
		methodItem.Public = true
		methods = append(methods, methodItem)
	}

	slices.SortFunc(methods, compareDocItems)

	implDoc := ImplDoc{
		TraitName:  formatImplTraitDisplay(impl),
		TargetName: targetName,
		Methods:    methods,
	}

	if targetIdx, ok := itemsByName[targetName]; ok {
		items[targetIdx].TraitImpls = append(items[targetIdx].TraitImpls, implDoc)
	}

	if traitIdx, ok := itemsByName[impl.Trait.Name]; ok && items[traitIdx].Kind == docKindTrait {
		items[traitIdx].TraitImpls = append(items[traitIdx].TraitImpls, implDoc)
	}
}

func formatImplTraitDisplay(impl *sema.ImplInfo) string {
	if impl == nil || impl.Trait == nil {
		return ""
	}

	if len(impl.TraitArgs) == 0 {
		return impl.Trait.Name
	}

	parts := make([]string, 0, len(impl.TraitArgs))
	for _, arg := range impl.TraitArgs {
		parts = append(parts, typeStringOrUnknown(arg))
	}

	return impl.Trait.Name + "<" + strings.Join(parts, ", ") + ">"
}

func extractImplTargetName(typ *sema.Type) string {
	if typ == nil {
		return ""
	}

	switch {
	case typ.Struct != nil:
		return typ.Struct.Name
	case typ.Enum != nil:
		return typ.Enum.Name
	case typ.Distinct != nil:
		return typ.Distinct.Name
	default:
		str := typ.String()
		if _, afterDot, found := strings.CutLast(str, "."); found {
			return afterDot
		}

		return str
	}
}

func sortDocItems(items []DocItem) {
	slices.SortFunc(items, compareDocItems)

	for idx := range items {
		slices.SortFunc(items[idx].Methods, compareDocItems)
		slices.SortFunc(items[idx].TraitImpls, func(left, right ImplDoc) int {
			if cmp := strings.Compare(left.TraitName, right.TraitName); cmp != 0 {
				return cmp
			}

			return strings.Compare(left.TargetName, right.TargetName)
		})
	}
}

func compareDocItems(left, right DocItem) int {
	if cmp := strings.Compare(left.Name, right.Name); cmp != 0 {
		return cmp
	}

	return strings.Compare(left.Kind, right.Kind)
}

const unknownSymbolKind = sema.SymbolKind(0xff)

// SymKindModuleSkip is a helper placeholder returning a non-matching kind.
func SymKindModuleSkip(_ *sema.Symbol) sema.SymbolKind {
	return unknownSymbolKind
}

// BuildDocItem formats a single sema.Symbol into a DocItem with signature and cross-links.
func BuildDocItem(modPath string, sym *sema.Symbol) DocItem {
	sig := FormatSymbolSignature(sym)
	rawLinks := sema.ParseDocLinks(sym.DocComment, sym.Span)
	links := make([]string, 0, len(rawLinks))

	for _, link := range rawLinks {
		links = append(links, link.Target)
	}

	return DocItem{
		Name:       sym.Name,
		Kind:       symbolKindLabel(sym.Kind),
		Public:     sym.Public,
		Signature:  sig,
		DocComment: sym.DocComment,
		Links:      links,
		ModulePath: modPath,
		Methods:    nil,
		TraitImpls: nil,
	}
}

// FormatSymbolSignature produces a clean, canonical Temzunari signature string for Hover and docs.
func FormatSymbolSignature(sym *sema.Symbol) string {
	if sym == nil {
		return ""
	}

	prefix := ""
	if sym.Public {
		prefix = "public "
	}

	return formatSymbolSignatureWithPrefix(prefix, sym)
}

func formatSymbolSignatureWithPrefix(prefix string, sym *sema.Symbol) string {
	switch sym.Kind {
	case sema.SymFunc, sema.SymBuiltinFunc:
		return formatFuncSymbolSig(prefix, sym)
	case sema.SymType, sema.SymTypeParam:
		return formatTypeSymbolSig(prefix, sym)
	case sema.SymTrait:
		return prefix + "trait " + sym.Name
	case sema.SymConst:
		return prefix + "const " + sym.Name + ": " + typeStringOrUnknown(sym.Type)
	case sema.SymVar:
		return prefix + "var " + sym.Name + ": " + typeStringOrUnknown(sym.Type)
	case sema.SymParam, sema.SymField, sema.SymVariant:
		return sym.Name + ": " + typeStringOrUnknown(sym.Type)
	case sema.SymModule:
		return "module " + sym.Name
	default:
		return sym.Name + ": " + typeStringOrUnknown(sym.Type)
	}
}

func formatFuncSymbolSig(prefix string, sym *sema.Symbol) string {
	if sym.Type != nil && sym.Type.Func != nil {
		return prefix + formatFuncSignature(sym.Name, sym.Type.Func)
	}

	return prefix + "function " + sym.Name + "()"
}

func formatTypeSymbolSig(prefix string, sym *sema.Symbol) string {
	if sym.Type != nil && sym.Type.Struct != nil {
		return prefix + "type " + sym.Name + " struct"
	}

	if sym.Type != nil && sym.Type.Enum != nil {
		return prefix + "type " + sym.Name + " enum"
	}

	return prefix + "type " + sym.Name
}

// RenderSymbolHover builds the Markdown hover content shared by `cmd/temzunari-lsp` and docs.
func RenderSymbolHover(sym *sema.Symbol) string {
	if sym == nil {
		return ""
	}

	var builder strings.Builder

	builder.WriteString("```tmznr\n")
	builder.WriteString(FormatSymbolSignature(sym))
	builder.WriteString("\n```")

	if sym.DocComment != "" {
		builder.WriteString("\n\n")
		builder.WriteString(sym.DocComment)
	}

	return builder.String()
}

func formatFuncSignature(name string, fnType *sema.FuncTypeInfo) string {
	var builder strings.Builder

	builder.WriteString("function ")
	builder.WriteString(name)

	if len(fnType.TypeParams) > 0 {
		builder.WriteByte('<')

		for idx, tp := range fnType.TypeParams {
			if idx > 0 {
				builder.WriteString(", ")
			}

			builder.WriteString(tp.String())
		}

		builder.WriteByte('>')
	}

	builder.WriteByte('(')

	for idx, param := range fnType.Params {
		if idx > 0 {
			builder.WriteString(", ")
		}

		builder.WriteString(param.Name)
		builder.WriteString(": ")
		builder.WriteString(typeStringOrUnknown(param.Type))
	}

	builder.WriteByte(')')

	if fnType.Return != nil && !fnType.Return.IsVoid() {
		builder.WriteString(": ")
		builder.WriteString(fnType.Return.String())
	}

	return builder.String()
}

func typeStringOrUnknown(typ *sema.Type) string {
	if typ == nil {
		return "<unknown>"
	}

	return typ.String()
}

func symbolKindLabel(kind sema.SymbolKind) string {
	switch kind {
	case sema.SymFunc, sema.SymBuiltinFunc:
		return "function"
	case sema.SymType, sema.SymTypeParam:
		return "type"
	case sema.SymTrait:
		return docKindTrait
	case sema.SymConst:
		return "const"
	case sema.SymVar:
		return "var"
	case sema.SymModule:
		return "module"
	case sema.SymParam, sema.SymField, sema.SymVariant:
		return docKindItem
	default:
		return docKindItem
	}
}

func readDocFile(filePath string) ([]byte, error) {
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open dir %q: %w", dir, err)
	}

	defer func() { _ = root.Close() }()

	raw, err := root.ReadFile(base)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", filePath, err)
	}

	return raw, nil
}

// ExtractFromFiles analyzes the given `.tmznr` files via the shared frontend and extracts public docs.
func ExtractFromFiles(files []string, loader sema.ModuleSourceFunc) (*PackageDocs, error) {
	docs := &PackageDocs{Modules: make([]ModuleDoc, 0, len(files))}

	for _, filePath := range files {
		raw, err := readDocFile(filePath)
		if err != nil {
			return nil, err
		}

		fileSet := source.NewFileSet()
		srcFile := fileSet.Add(filePath, string(raw))
		bag := diag.NewBag()

		tree, err := parser.Parse(srcFile, bag)
		if err != nil {
			return nil, fmt.Errorf("parse %q: %w", filePath, err)
		}

		astFile, err := ast.Lower(tree, bag)
		if err != nil {
			return nil, fmt.Errorf("lower %q: %w", filePath, err)
		}

		modLoader := loader
		if modLoader == nil {
			modLoader = sema.NewFSLoader(filepath.Dir(filePath))
		}

		modName := strings.TrimSuffix(filepath.Base(filePath), ".tmznr")

		prog, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
			Loader:          modLoader,
			EntryModulePath: modName,
			RequireMain:     false,
			Target:          target.LinuxAMD64(),
			AllowUnused:     true,
			TestMode:        true,
		})
		if err != nil {
			return nil, fmt.Errorf("analyze %q: %w", filePath, err)
		}

		if entry := prog.EntryModule(); entry != nil {
			docs.Modules = append(docs.Modules, ExtractModuleDoc(entry))
		}
	}

	return docs, nil
}

// FormatTerminal formats docs (optionally filtered to symbolQuery) for immediate CLI viewing.
func FormatTerminal(docs *PackageDocs, symbolQuery string) string {
	if docs == nil {
		return ""
	}

	var builder strings.Builder

	query := strings.TrimSpace(symbolQuery)

	for _, mod := range docs.Modules {
		formatModuleTerminal(&builder, mod, query)
	}

	return builder.String()
}

func formatModuleTerminal(builder *strings.Builder, mod ModuleDoc, query string) {
	if query == "" {
		fmt.Fprintf(builder, "module %s\n", mod.Path)

		if mod.DocComment != "" {
			builder.WriteString(mod.DocComment)
			builder.WriteString("\n")
		}

		builder.WriteString("\n")
	}

	for _, item := range mod.Items {
		if !matchesTerminalQuery(mod.Path, item, query) {
			continue
		}

		formatItemTerminal(builder, item)
	}
}

func matchesTerminalQuery(modPath string, item DocItem, query string) bool {
	if query == "" || item.Name == query || (modPath+"."+item.Name) == query {
		return true
	}

	for _, method := range item.Methods {
		if item.Name+"."+method.Name == query || modPath+"."+item.Name+"."+method.Name == query {
			return true
		}
	}

	return false
}

func formatItemTerminal(builder *strings.Builder, item DocItem) {
	fmt.Fprintf(builder, "  %s\n", item.Signature)

	if item.DocComment != "" {
		for line := range strings.SplitSeq(item.DocComment, "\n") {
			fmt.Fprintf(builder, "      %s\n", line)
		}
	}

	for _, method := range item.Methods {
		fmt.Fprintf(builder, "    %s\n", method.Signature)

		if method.DocComment != "" {
			for line := range strings.SplitSeq(method.DocComment, "\n") {
				fmt.Fprintf(builder, "        %s\n", line)
			}
		}
	}

	for _, impl := range item.TraitImpls {
		fmt.Fprintf(builder, "    implement %s for %s\n", impl.TraitName, impl.TargetName)

		for _, method := range impl.Methods {
			fmt.Fprintf(builder, "      %s\n", method.Signature)
		}
	}

	builder.WriteString("\n")
}

// WriteJSON writes docs as structured JSON with `schema_version: 1`.
func WriteJSON(writer io.Writer, docs *PackageDocs) error {
	if docs == nil || writer == nil {
		return nil
	}

	mods := make([]map[string]any, 0, len(docs.Modules))

	for _, mod := range docs.Modules {
		items := make([]map[string]any, 0, len(mod.Items))
		for _, item := range mod.Items {
			items = append(items, docItemToJSONMap(item))
		}

		mods = append(mods, map[string]any{
			"path":        mod.Path,
			"file_path":   mod.FilePath,
			"doc_comment": mod.DocComment,
			"items":       items,
		})
	}

	enc := json.NewEncoder(writer)
	enc.SetIndent("", "  ")

	err := enc.Encode(map[string]any{
		"schema_version": docSchemaVersion,
		"modules":        mods,
	})
	if err != nil {
		return fmt.Errorf("encode doc json: %w", err)
	}

	return nil
}

func docItemToJSONMap(item DocItem) map[string]any {
	entry := map[string]any{
		"name":        item.Name,
		"kind":        item.Kind,
		"public":      item.Public,
		"signature":   item.Signature,
		"doc_comment": item.DocComment,
		"links":       item.Links,
	}

	if len(item.Methods) > 0 {
		methods := make([]map[string]any, 0, len(item.Methods))
		for _, method := range item.Methods {
			methods = append(methods, docItemToJSONMap(method))
		}

		entry["methods"] = methods
	}

	if len(item.TraitImpls) > 0 {
		impls := make([]map[string]any, 0, len(item.TraitImpls))

		for _, impl := range item.TraitImpls {
			implMethods := make([]map[string]any, 0, len(impl.Methods))
			for _, method := range impl.Methods {
				implMethods = append(implMethods, docItemToJSONMap(method))
			}

			impls = append(impls, map[string]any{
				"trait":   impl.TraitName,
				"target":  impl.TargetName,
				"methods": implMethods,
			})
		}

		entry["trait_impls"] = impls
	}

	return entry
}

// GenerateHTML writes a self-contained static HTML documentation site with instant client-side search.
func GenerateHTML(docs *PackageDocs, outDir string) error {
	mkErr := os.MkdirAll(outDir, htmlDirPerm)
	if mkErr != nil {
		return fmt.Errorf("create doc html dir %q: %w", outDir, mkErr)
	}

	htmlContent := RenderHTMLPage(docs)
	indexPath := filepath.Join(outDir, "index.html")

	writeErr := os.WriteFile(indexPath, []byte(htmlContent), htmlFilePerm)
	if writeErr != nil {
		return fmt.Errorf("write %q: %w", indexPath, writeErr)
	}

	return nil
}

const htmlPageHeader = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>Temzunari Documentation</title>
<style>
body {
  font-family: system-ui, -apple-system, sans-serif;
  max-width: 960px; margin: 0 auto; padding: 24px;
  background: #0f172a; color: #e2e8f0; line-height: 1.6;
}
h1, h2, h3, h4, h5, h6 { color: #f8fafc; }
#search {
  width: 100%; padding: 10px 14px; font-size: 16px; border-radius: 8px;
  border: 1px solid #334155; background: #1e293b; color: #f8fafc;
  margin-bottom: 20px; box-sizing: border-box;
}
.module { margin-bottom: 32px; padding-bottom: 16px; border-bottom: 1px solid #334155; }
.item { background: #1e293b; border: 1px solid #334155; border-radius: 8px; padding: 14px 18px; margin-bottom: 12px; }
.method {
  background: #0f172a; border: 1px solid #334155; border-radius: 6px; padding: 10px 14px; margin: 8px 0 0 12px;
}
.impl-block { margin-top: 12px; padding-top: 8px; border-top: 1px dashed #334155; }
.impl-title { font-family: ui-monospace, SFMono-Regular, monospace; color: #94a3b8; font-size: 13px; margin: 4px 0; }
.sig { font-family: ui-monospace, SFMono-Regular, monospace; color: #38bdf8; font-size: 14px; margin: 0 0 8px 0; }
.doc { color: #cbd5e1; margin: 0; }
.doc pre { background: #020617; padding: 10px 12px; border-radius: 6px; overflow-x: auto; }
.doc code {
  font-family: ui-monospace, SFMono-Regular, monospace; background: #020617; padding: 1px 4px; border-radius: 4px;
}
.doc pre code { background: transparent; padding: 0; }
.doc blockquote { border-left: 3px solid #38bdf8; margin: 8px 0; padding-left: 12px; color: #94a3b8; }
a { color: #7dd3fc; }
</style>
</head>
<body>
<h1>Temzunari Documentation</h1>
<input id="search" type="search" placeholder="Search symbols, functions, types..." oninput="filterDocs(this.value)">
<div id="docs">
`

const htmlPageFooter = `</div>
<script>
function filterDocs(q){
  q = (q || "").trim().toLowerCase();
  document.querySelectorAll(".item").forEach(function(el){
    var name = el.getAttribute("data-name") || "";
    var text = el.textContent.toLowerCase();
    el.style.display = (!q || name.indexOf(q) >= 0 || text.indexOf(q) >= 0) ? "" : "none";
  });
}
</script>
</body>
</html>
`

type anchorPlan struct {
	used        map[string]int
	linkTargets map[string]string
	modAnchors  []string
	itemAnchors [][]itemAnchorSet
}

type itemAnchorSet struct {
	self        string
	methods     []string
	implMethods [][]string
}

func buildAnchorPlan(docs *PackageDocs) *anchorPlan {
	plan := &anchorPlan{
		used:        make(map[string]int),
		linkTargets: make(map[string]string),
		modAnchors:  make([]string, len(docs.Modules)),
		itemAnchors: make([][]itemAnchorSet, len(docs.Modules)),
	}

	nameCounts := countTopLevelItemNames(docs)

	for modIdx, mod := range docs.Modules {
		plan.modAnchors[modIdx] = plan.claim("mod-" + sanitizeAnchorSegment(mod.Path))
		plan.itemAnchors[modIdx] = make([]itemAnchorSet, len(mod.Items))

		for itemIdx, item := range mod.Items {
			plan.itemAnchors[modIdx][itemIdx] = plan.assignItemAnchors(mod.Path, item, nameCounts[item.Name])
		}
	}

	return plan
}

func countTopLevelItemNames(docs *PackageDocs) map[string]int {
	counts := make(map[string]int)

	for _, mod := range docs.Modules {
		for _, item := range mod.Items {
			counts[item.Name]++
		}
	}

	return counts
}

func (plan *anchorPlan) assignItemAnchors(modPath string, item DocItem, nameOccurrences int) itemAnchorSet {
	baseSelf := "sym-" + sanitizeAnchorSegment(item.Name)
	if nameOccurrences > 1 {
		baseSelf = "mod-" + sanitizeAnchorSegment(modPath) + "-" +
			sanitizeAnchorSegment(item.Kind) + "-" + sanitizeAnchorSegment(item.Name)
	}

	selfAnchor := plan.claim(baseSelf)
	plan.registerLink(modPath+"."+item.Name, selfAnchor)

	if nameOccurrences == 1 {
		plan.registerLink(item.Name, selfAnchor)
	}

	methodAnchors := make([]string, len(item.Methods))

	for mIdx, method := range item.Methods {
		prefix := sanitizeAnchorSegment(item.Kind) + "-" + sanitizeAnchorSegment(item.Name) +
			"-method-" + sanitizeAnchorSegment(method.Name)
		if nameOccurrences > 1 {
			prefix = "mod-" + sanitizeAnchorSegment(modPath) + "-" + prefix
		}

		anchor := plan.claim(prefix)
		methodAnchors[mIdx] = anchor
		plan.registerLink(modPath+"."+item.Name+"."+method.Name, anchor)
		plan.registerLink(item.Name+"."+method.Name, anchor)
	}

	implAnchors := make([][]string, len(item.TraitImpls))
	for implIdx, impl := range item.TraitImpls {
		implAnchors[implIdx] = make([]string, len(impl.Methods))

		for mIdx, method := range impl.Methods {
			base := sanitizeAnchorSegment(item.Kind) + "-" + sanitizeAnchorSegment(item.Name) +
				"-impl-" + sanitizeAnchorSegment(impl.TraitName) +
				"-for-" + sanitizeAnchorSegment(impl.TargetName) +
				"-method-" + sanitizeAnchorSegment(method.Name)
			if nameOccurrences > 1 {
				base = "mod-" + sanitizeAnchorSegment(modPath) + "-" + base
			}

			anchor := plan.claim(base)
			implAnchors[implIdx][mIdx] = anchor
			plan.registerLink(impl.TargetName+"."+method.Name, anchor)
		}
	}

	return itemAnchorSet{
		self:        selfAnchor,
		methods:     methodAnchors,
		implMethods: implAnchors,
	}
}

func (plan *anchorPlan) claim(base string) string {
	count := plan.used[base]
	plan.used[base] = count + 1

	if count == 0 {
		return base
	}

	candidate := base + "-" + strconv.Itoa(count+1)
	for plan.used[candidate] > 0 {
		count++
		candidate = base + "-" + strconv.Itoa(count+1)
	}

	plan.used[candidate] = 1

	return candidate
}

func (plan *anchorPlan) registerLink(key, anchor string) {
	if _, exists := plan.linkTargets[key]; !exists {
		plan.linkTargets[key] = anchor
	}
}

func (plan *anchorPlan) resolveLink(modPath, target string) string {
	if anchor, ok := plan.linkTargets[modPath+"."+target]; ok {
		return anchor
	}

	if anchor, ok := plan.linkTargets[target]; ok {
		return anchor
	}

	if _, afterDot, found := strings.CutLast(target, "."); found {
		if anchor, ok := plan.linkTargets[afterDot]; ok {
			return anchor
		}
	}

	return defaultIntraDocAnchor(target)
}

func sanitizeAnchorSegment(raw string) string {
	var out strings.Builder

	for idx := range len(raw) {
		ch := raw[idx]
		if isAnchorChar(ch) {
			out.WriteByte(ch)
		} else {
			out.WriteByte('-')
		}
	}

	cleaned := strings.Trim(out.String(), "-")
	if cleaned == "" {
		return docKindItem
	}

	return cleaned
}

func isAnchorChar(ch byte) bool {
	return isWordByte(ch) || ch == '-' || ch == '_'
}

// RenderHTMLPage builds the self-contained HTML+CSS+JS documentation page with
// unique qualified anchors and Markdown-to-HTML rendering.
func RenderHTMLPage(docs *PackageDocs) string {
	var body strings.Builder

	body.WriteString(htmlPageHeader)

	if docs == nil {
		body.WriteString(htmlPageFooter)

		return body.String()
	}

	plan := buildAnchorPlan(docs)

	for modIdx, mod := range docs.Modules {
		resolver := func(target string) string {
			return plan.resolveLink(mod.Path, target)
		}

		fmt.Fprintf(&body, "<section class=\"module\" id=\"%s\">\n<h2>module %s</h2>\n",
			html.EscapeString(plan.modAnchors[modIdx]), html.EscapeString(mod.Path))

		if mod.DocComment != "" {
			fmt.Fprintf(&body, "<div class=\"doc\">\n%s</div>\n", RenderMarkdownHTML(mod.DocComment, resolver))
		}

		for itemIdx, item := range mod.Items {
			renderHTMLItem(&body, mod.Path, item, plan.itemAnchors[modIdx][itemIdx], resolver)
		}

		body.WriteString("</section>\n")
	}

	body.WriteString(htmlPageFooter)

	return body.String()
}

func renderHTMLItem(
	body *strings.Builder,
	modPath string,
	item DocItem,
	anchors itemAnchorSet,
	resolver linkResolver,
) {
	fmt.Fprintf(body, "<article class=\"item\" id=\"%s\" data-name=\"%s\">\n",
		html.EscapeString(anchors.self), html.EscapeString(strings.ToLower(modPath+"."+item.Name)))
	fmt.Fprintf(body, "<pre class=\"sig\">%s</pre>\n", html.EscapeString(item.Signature))

	if item.DocComment != "" {
		fmt.Fprintf(body, "<div class=\"doc\">\n%s</div>\n", RenderMarkdownHTML(item.DocComment, resolver))
	}

	for mIdx, method := range item.Methods {
		renderHTMLMethod(body, anchors.methods[mIdx], method, resolver)
	}

	for implIdx, impl := range item.TraitImpls {
		fmt.Fprintf(body, "<div class=\"impl-block\">\n<p class=\"impl-title\">implement %s for %s</p>\n",
			html.EscapeString(impl.TraitName), html.EscapeString(impl.TargetName))

		for mIdx, method := range impl.Methods {
			renderHTMLMethod(body, anchors.implMethods[implIdx][mIdx], method, resolver)
		}

		body.WriteString("</div>\n")
	}

	body.WriteString("</article>\n")
}

func renderHTMLMethod(body *strings.Builder, anchor string, method DocItem, resolver linkResolver) {
	fmt.Fprintf(body, "<div class=\"method\" id=\"%s\">\n", html.EscapeString(anchor))
	fmt.Fprintf(body, "<pre class=\"sig\">%s</pre>\n", html.EscapeString(method.Signature))

	if method.DocComment != "" {
		fmt.Fprintf(body, "<div class=\"doc\">\n%s</div>\n", RenderMarkdownHTML(method.DocComment, resolver))
	}

	body.WriteString("</div>\n")
}

// ServeHTML starts a local HTTP server serving RenderHTMLPage(docs) on addr (e.g. "127.0.0.1:0")
// and returns the bound URL and a shutdown callback.
func ServeHTML(ctx context.Context, docs *PackageDocs, addr string) (string, func() error, error) {
	if addr == "" {
		addr = "127.0.0.1:0"
	}

	var lc net.ListenConfig

	listener, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		return "", nil, fmt.Errorf("listen %q: %w", addr, err)
	}

	page := RenderHTMLPage(docs)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, page)
	})

	srv := newDocHTTPServer(mux)

	go func() {
		_ = srv.Serve(listener)
	}()

	url := "http://" + listener.Addr().String()
	stop := func() error {
		return srv.Close()
	}

	return url, stop, nil
}

func newDocHTTPServer(handler http.Handler) *http.Server {
	var srv http.Server

	srv.Handler = handler
	srv.ReadHeaderTimeout = httpReadHeaderTime

	return &srv
}
