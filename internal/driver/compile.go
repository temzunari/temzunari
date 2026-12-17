package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/obj/elf64"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

const emitFilePerm = 0o600

// EmitKind selects an intermediate textual dump instead of linking an executable.
type EmitKind uint8

const (
	// EmitNone links a native static executable.
	EmitNone EmitKind = iota
	// EmitMIR emits textual MIR and exits without linking.
	EmitMIR
	// EmitIR emits textual SSA LIR and exits without linking.
	EmitIR
	// EmitAsm emits Intel-syntax x86-64 assembly and exits without linking.
	EmitAsm
)

// ErrInvalidEmitKind indicates an unknown --emit option value.
var ErrInvalidEmitKind = errors.New("invalid emit kind (expected mir, ir, or asm)")

// ParseEmitKind parses a CLI --emit value into an EmitKind.
func ParseEmitKind(raw string) (EmitKind, error) {
	switch raw {
	case "":
		return EmitNone, nil
	case "mir":
		return EmitMIR, nil
	case "ir":
		return EmitIR, nil
	case "asm":
		return EmitAsm, nil
	default:
		return EmitNone, ErrInvalidEmitKind
	}
}

// CompileOptions configures native compilation via CompileFile or CompileSource.
type CompileOptions struct {
	OutputPath string
	Mode       mir.BuildMode
	Emit       EmitKind
	Stdout     io.Writer
	Stderr     io.Writer
	Color      bool
}

// CompileFile reads the Temzunari entry file at path and compiles it to a native
// statically linked Linux x86-64 executable (or emits MIR/IR/ASM when Emit is set).
func CompileFile(path string, opts CompileOptions) error {
	absPath, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("resolve path %q: %w", path, err)
	}

	rootDir := filepath.Dir(absPath)
	fileName := filepath.Base(absPath)

	content, err := readEntryFile(rootDir, fileName, path)
	if err != nil {
		return err
	}

	loader := sema.NewFSLoader(rootDir)

	return CompileSource(path, content, loader, opts)
}

// CompileSource compiles an in-memory Temzunari entry source through the full backend pipeline.
func CompileSource(
	displayPath string,
	content string,
	loader sema.ModuleSourceFunc,
	opts CompileOptions,
) error {
	semaProg, err := analyzeFrontend(displayPath, content, loader, opts.Stderr, opts.Color)
	if err != nil {
		return err
	}

	layouts := layout.NewEngine(layout.TargetLinuxAMD64())

	mirProg, err := buildAndVerifyMIR(displayPath, semaProg, layouts, opts.Mode)
	if err != nil {
		return err
	}

	if opts.Emit == EmitMIR {
		return writeEmitOutput(mir.Format(mirProg), opts)
	}

	irMod, err := lowerAndVerifyIR(displayPath, mirProg, layouts)
	if err != nil {
		return err
	}

	if opts.Emit == EmitIR {
		return writeEmitOutput(ir.Format(irMod), opts)
	}

	compiled, err := x86_64.Compile(irMod)
	if err != nil {
		return fmt.Errorf("codegen x86_64 for %q: %w", displayPath, err)
	}

	if opts.Emit == EmitAsm {
		return writeEmitOutput(compiled.AsmText, opts)
	}

	return emitObjectAndLink(displayPath, semaProg, compiled, opts)
}

func buildAndVerifyMIR(
	displayPath string,
	semaProg *sema.Program,
	layouts *layout.Engine,
	mode mir.BuildMode,
) (*mir.Program, error) {
	unit, err := mono.Collect(semaProg)
	if err != nil {
		return nil, fmt.Errorf("monomorphize %q: %w", displayPath, err)
	}

	mirProg, err := mir.Build(unit, layouts, mode)
	if err != nil {
		return nil, fmt.Errorf("build MIR for %q: %w", displayPath, err)
	}

	err = mir.Verify(mirProg)
	if err != nil {
		return nil, fmt.Errorf("verify MIR for %q: %w", displayPath, err)
	}

	return mirProg, nil
}

func lowerAndVerifyIR(
	displayPath string,
	mirProg *mir.Program,
	layouts *layout.Engine,
) (*ir.Module, error) {
	irMod, err := ir.LowerFromMIR(mirProg, layouts)
	if err != nil {
		return nil, fmt.Errorf("lower SSA IR for %q: %w", displayPath, err)
	}

	err = ir.Verify(irMod)
	if err != nil {
		return nil, fmt.Errorf("verify SSA IR for %q: %w", displayPath, err)
	}

	if mirProg.Mode != mir.ModeDebug {
		err = ir.OptimizeAndVerify(irMod, ir.OptRelease)
		if err != nil {
			return nil, fmt.Errorf("optimize SSA IR for %q: %w", displayPath, err)
		}
	}

	return irMod, nil
}

func analyzeFrontend(
	displayPath string,
	content string,
	loader sema.ModuleSourceFunc,
	stderr io.Writer,
	color bool,
) (*sema.Program, error) {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(displayPath, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", displayPath, err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		return nil, fmt.Errorf("lower %q: %w", displayPath, err)
	}

	semaProg, err := sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          loader,
		EntryModulePath: "main",
		RequireMain:     true,
	})
	if err != nil {
		return nil, fmt.Errorf("analyze %q: %w", displayPath, err)
	}

	if bag.HasErrors() {
		bag.Sort()

		renderErr := renderDiagnostics(stderr, color, fileSet, bag.Diagnostics())
		if renderErr != nil {
			return nil, renderErr
		}

		return nil, ErrDiagnostics
	}

	return semaProg, nil
}

func writeEmitOutput(text string, opts CompileOptions) error {
	if opts.OutputPath != "" {
		err := os.WriteFile(opts.OutputPath, []byte(text), emitFilePerm)
		if err != nil {
			return fmt.Errorf("write emit output %q: %w", opts.OutputPath, err)
		}

		return nil
	}

	if opts.Stdout == nil {
		return nil
	}

	_, err := io.WriteString(opts.Stdout, text)
	if err != nil {
		return fmt.Errorf("write emit output to stdout: %w", err)
	}

	return nil
}

func emitObjectAndLink(
	displayPath string,
	semaProg *sema.Program,
	compiled *x86_64.CompiledObject,
	opts CompileOptions,
) error {
	objBytes, err := elf64.WriteObject(buildELFObject(compiled))
	if err != nil {
		return fmt.Errorf("encode ELF64 object for %q: %w", displayPath, err)
	}

	tempDir, objectPaths, err := prepareExternalAsmObjects(displayPath, semaProg)
	if err != nil {
		return err
	}

	linkErr := linker.Link(linker.Options{
		InMemoryObjects: []linker.NamedObject{
			{Name: displayPath, Bytes: objBytes},
		},
		ObjectPaths: objectPaths,
		OutputPath:  opts.OutputPath,
		EntrySymbol: compiled.EntrySymbol,
	})

	if tempDir != "" {
		removeErr := os.RemoveAll(tempDir)

		if linkErr != nil {
			return fmt.Errorf("link %q: %w", displayPath, linkErr)
		}

		if removeErr != nil {
			return fmt.Errorf("cleanup temp dir %q: %w", tempDir, removeErr)
		}

		return nil
	}

	if linkErr != nil {
		return fmt.Errorf("link %q: %w", displayPath, linkErr)
	}

	return nil
}

func prepareExternalAsmObjects(displayPath string, semaProg *sema.Program) (string, []string, error) {
	if !hasExternalAsm(semaProg) {
		return "", nil, nil
	}

	tempDir, err := os.MkdirTemp("", "temzunari-asm-*")
	if err != nil {
		return "", nil, fmt.Errorf("create temp dir for asm objects: %w", err)
	}

	asmObjs, asmErr := assembleExternalAsm(displayPath, semaProg, tempDir)
	if asmErr != nil {
		_ = os.RemoveAll(tempDir)

		return "", nil, asmErr
	}

	return tempDir, asmObjs, nil
}

func hasExternalAsm(semaProg *sema.Program) bool {
	if semaProg == nil {
		return false
	}

	for _, mod := range semaProg.Modules {
		if mod != nil && len(mod.AsmImports) > 0 {
			return true
		}
	}

	return false
}

func assembleExternalAsm(displayPath string, semaProg *sema.Program, tempDir string) ([]string, error) {
	if semaProg == nil {
		return nil, nil
	}

	var (
		objPaths []string
		seen     = make(map[string]bool)
		idx      int
	)

	entryDir := filepath.Dir(displayPath)

	for _, mod := range semaProg.Modules {
		if mod == nil || len(mod.AsmImports) == 0 {
			continue
		}

		baseDir := resolveModuleBaseDir(mod, entryDir)

		for _, asmImp := range mod.AsmImports {
			asmPath := resolveAsmPath(baseDir, asmImp.SourcePath)
			if seen[asmPath] {
				continue
			}

			seen[asmPath] = true

			outObj, err := runAssembler(asmPath, tempDir, idx)
			if err != nil {
				return nil, err
			}

			objPaths = append(objPaths, outObj)
			idx++
		}
	}

	return objPaths, nil
}

func resolveModuleBaseDir(mod *sema.Module, fallback string) string {
	if mod.File == nil || mod.File.Path() == "" {
		return fallback
	}

	abs, err := filepath.Abs(mod.File.Path())
	if err != nil {
		return fallback
	}

	return filepath.Dir(abs)
}

func resolveAsmPath(baseDir, sourcePath string) string {
	if filepath.IsAbs(sourcePath) {
		return sourcePath
	}

	return filepath.Join(baseDir, sourcePath)
}

func runAssembler(asmPath, tempDir string, idx int) (string, error) {
	asBin, err := exec.LookPath("as")
	if err != nil {
		return "", fmt.Errorf("locate GNU assembler `as` for %q: %w", asmPath, err)
	}

	outObj := filepath.Join(tempDir, fmt.Sprintf("asm_%d.o", idx))

	// #nosec G204 -- asBin is resolved via LookPath("as") and asmPath is from source `import asm`.
	cmd := exec.CommandContext(context.Background(), asBin, "-o", outObj, asmPath)

	output, runErr := cmd.CombinedOutput()
	if runErr != nil {
		return "", fmt.Errorf("assemble %q: %w\n%s", asmPath, runErr, strings.TrimSpace(string(output)))
	}

	return outObj, nil
}

func buildELFObject(compiled *x86_64.CompiledObject) *elf64.Object {
	symbols := make([]elf64.Symbol, 0, len(compiled.Rodata)+len(compiled.Bss)+len(compiled.TextSymbols))
	rodataBuf, symbols := appendRodataSymbols(compiled.Rodata, symbols)
	bssSize, symbols := appendBssSymbols(compiled.Bss, symbols)
	symbols = appendTextSymbols(compiled.TextSymbols, symbols)
	relocs := convertELFRelocs(compiled.TextRelocs)

	return &elf64.Object{
		Text:    compiled.Text,
		Rodata:  rodataBuf,
		BssSize: bssSize,
		Symbols: symbols,
		Relocs:  relocs,
	}
}

func appendRodataSymbols(blobs []x86_64.DataBlob, symbols []elf64.Symbol) ([]byte, []elf64.Symbol) {
	var rodataBuf []byte

	for _, blob := range blobs {
		align := blob.Align
		if align > 1 {
			for uint64(len(rodataBuf))%align != 0 {
				rodataBuf = append(rodataBuf, 0)
			}
		}

		offset := uint64(len(rodataBuf))
		rodataBuf = append(rodataBuf, blob.Bytes...)
		symbols = append(symbols, elf64.Symbol{
			Name:    blob.Symbol,
			Section: elf64.SectionRodata,
			Offset:  offset,
			Size:    uint64(len(blob.Bytes)),
			Global:  false,
			IsFunc:  false,
		})
	}

	return rodataBuf, symbols
}

func appendBssSymbols(blobs []x86_64.BssBlob, symbols []elf64.Symbol) (uint64, []elf64.Symbol) {
	var bssSize uint64

	for _, bssBlob := range blobs {
		align := bssBlob.Align
		if align > 1 {
			rem := bssSize % align
			if rem != 0 {
				bssSize += align - rem
			}
		}

		offset := bssSize
		size := max(bssBlob.Size, 1)
		bssSize += size
		symbols = append(symbols, elf64.Symbol{
			Name:    bssBlob.Symbol,
			Section: elf64.SectionBss,
			Offset:  offset,
			Size:    size,
			Global:  bssBlob.Global,
			IsFunc:  false,
		})
	}

	return bssSize, symbols
}

func appendTextSymbols(textSyms []x86_64.TextSymbol, symbols []elf64.Symbol) []elf64.Symbol {
	for _, sym := range textSyms {
		symbols = append(symbols, elf64.Symbol{
			Name:    sym.Name,
			Section: elf64.SectionText,
			Offset:  sym.Offset,
			Size:    sym.Size,
			Global:  sym.Global,
			IsFunc:  true,
		})
	}

	return symbols
}

func convertELFRelocs(textRelocs []x86_64.TextReloc) []elf64.Reloc {
	relocs := make([]elf64.Reloc, len(textRelocs))

	for idx, rel := range textRelocs {
		relType := elf64.RelocTypePC32
		if rel.Kind == x86_64.RelocPLT32 {
			relType = elf64.RelocTypePLT32
		}

		relocs[idx] = elf64.Reloc{
			Offset: rel.Offset,
			Symbol: rel.Symbol,
			Type:   relType,
			Addend: rel.Addend,
		}
	}

	return relocs
}
