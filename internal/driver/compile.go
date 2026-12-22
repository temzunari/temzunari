package driver

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/temzunari/temzunari/internal/asm"
	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/codegen/aarch64"
	"github.com/temzunari/temzunari/internal/codegen/wasm"
	"github.com/temzunari/temzunari/internal/codegen/x86_64"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/ir"
	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/obj/dwarf5"
	"github.com/temzunari/temzunari/internal/obj/elf64"
	"github.com/temzunari/temzunari/internal/obj/pe"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	emitFilePerm          = 0o600
	binarySearchDivisor   = 2
	extraMetadataSections = 2
	metadataSectionAlign  = 8
)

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
	// EmitLayout emits struct/enum ABI layout (size, align, field offsets, padding) and exits.
	EmitLayout
	// EmitObj emits a relocatable ELF64 `.o` object file without running the static linker.
	EmitObj
	// EmitArchive emits a deterministic SVR4/GNU `.a` static archive containing compiled `.o` objects.
	EmitArchive
)

// ErrInvalidEmitKind indicates an unknown --emit option value.
var ErrInvalidEmitKind = errors.New("invalid emit kind (expected mir, ir, asm, layout, obj, or archive)")

// ErrUnsupportedTarget indicates the selected target backend does not yet support a feature required by the module.
var ErrUnsupportedTarget = errors.New("unsupported feature for target")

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
	case "layout":
		return EmitLayout, nil
	case "obj":
		return EmitObj, nil
	case "archive":
		return EmitArchive, nil
	default:
		return EmitNone, ErrInvalidEmitKind
	}
}

// CompileOptions configures native compilation via CompileFile or CompileSource.
type CompileOptions struct {
	OutputPath     string
	Mode           mir.BuildMode
	Emit           EmitKind
	Target         target.Spec
	NoPIE          bool
	NoCET          bool
	NoRELRO        bool
	NoStackClash   bool
	StackProtector *bool
	ExtraLinkPaths []string
	Stdout         io.Writer
	Stderr         io.Writer
	Color          bool
	ColorMode      diag.ColorMode
	UseColorMode   bool
	DiagFormat     diag.Format
	MaxErrors      int
	DebugLevel     *dwarf5.Level
	Strip          linker.StripMode
	SplitDebugPath string
	EmitSFrame     bool
	RemapPrefixes  []PathRemap
	AllowUnused    bool
	TestMode       bool
	NoRequireMain  bool
	CheckOnly      bool
	LinkReport     *linker.LinkReport
	Timings        *CompileTimings
	Stats          *CompileStats
}

// DefaultCompileOptions returns a CompileOptions populated with standard defaults.
func DefaultCompileOptions(stdout, stderr io.Writer) CompileOptions {
	return CompileOptions{
		OutputPath:     "",
		Mode:           mir.ModeDebug,
		Emit:           EmitNone,
		Target:         target.LinuxAMD64(),
		NoPIE:          false,
		NoCET:          false,
		NoRELRO:        false,
		NoStackClash:   false,
		StackProtector: nil,
		ExtraLinkPaths: nil,
		Stdout:         stdout,
		Stderr:         stderr,
		Color:          false,
		ColorMode:      diag.ColorAuto,
		UseColorMode:   true,
		DiagFormat:     diag.FormatHuman,
		MaxErrors:      0,
		DebugLevel:     nil,
		Strip:          linker.StripNone,
		SplitDebugPath: "",
		EmitSFrame:     false,
		RemapPrefixes:  nil,
		AllowUnused:    false,
		TestMode:       false,
		NoRequireMain:  false,
		CheckOnly:      false,
		LinkReport:     nil,
		Timings:        nil,
		Stats:          nil,
	}
}

// Compiler holds reusable, thread-safe caches for parsed standard library modules
// and content-hashed assembled external `.s` objects across compilations.
type Compiler struct {
	moduleCache *sema.ParsedModuleCache
	asmMu       sync.RWMutex
	asmCache    map[[sha256.Size]byte][]byte
}

// NewCompiler creates a Compiler with initialized standard-library and assembler caches.
func NewCompiler() *Compiler {
	return &Compiler{
		moduleCache: sema.NewParsedModuleCache(),
		asmMu:       sync.RWMutex{},
		asmCache:    make(map[[sha256.Size]byte][]byte),
	}
}

// CompileFile reads the Temzunari entry file at path and compiles it to a native
// statically linked Linux x86-64 executable (or emits MIR/IR/ASM when Emit is set).
func (compiler *Compiler) CompileFile(path string, opts CompileOptions) error {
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

	return compiler.CompileSource(path, content, loader, opts)
}

// CompileSource compiles an in-memory Temzunari entry source through the full backend pipeline.
func (compiler *Compiler) CompileSource(
	displayPath string,
	content string,
	loader sema.ModuleSourceFunc,
	opts CompileOptions,
) error {
	targetSpec := opts.Target
	if targetSpec.PointerSize == 0 {
		targetSpec = target.LinuxAMD64()
	}

	semaProg, fileSet, err := compiler.analyzeFrontend(displayPath, content, loader, targetSpec, opts)
	if err != nil {
		return err
	}

	layouts := layout.NewEngine(layout.TargetFromSpec(targetSpec))

	if opts.Emit == EmitLayout {
		return writeEmitOutput(FormatLayoutDump(semaProg, layouts), opts)
	}

	mirProg, err := buildAndVerifyMIR(displayPath, semaProg, fileSet, layouts, opts)
	if err != nil {
		return err
	}

	if opts.CheckOnly {
		return nil
	}

	if opts.Emit == EmitMIR {
		return writeEmitOutput(mir.Format(mirProg), opts)
	}

	irMod, err := lowerAndVerifyIR(displayPath, mirProg, layouts, opts.Timings, opts.Stats)
	if err != nil {
		return err
	}

	if opts.Emit == EmitIR {
		return writeEmitOutput(ir.Format(irMod), opts)
	}

	return compiler.emitTargetBackend(displayPath, semaProg, layouts, irMod, targetSpec, opts)
}

func (compiler *Compiler) emitTargetBackend(
	displayPath string,
	semaProg *sema.Program,
	layouts *layout.Engine,
	irMod *ir.Module,
	targetSpec target.Spec,
	opts CompileOptions,
) error {
	if targetSpec.Arch == target.ArchWasm32 {
		return emitWasmTarget(displayPath, irMod, targetSpec, opts)
	}

	if targetSpec.Arch == target.ArchAArch64 {
		return emitAArch64Target(displayPath, irMod, targetSpec, opts)
	}

	return compiler.compileX86_64Target(displayPath, semaProg, layouts, irMod, targetSpec, opts)
}

func (compiler *Compiler) compileX86_64Target(
	displayPath string,
	semaProg *sema.Program,
	layouts *layout.Engine,
	irMod *ir.Module,
	targetSpec target.Spec,
	opts CompileOptions,
) error {
	isPE := targetSpec.OS == target.OSUEFI || targetSpec.OS == target.OSWindows
	x86Opts := buildX86CompileOptions(targetSpec, isPE, opts)

	cgEnd := opts.Timings.startPhase("codegen_x86_64")
	compiled, err := x86_64.CompileWithOptions(irMod, x86Opts)

	cgEnd()

	if err != nil {
		return fmt.Errorf("codegen x86_64 for %q: %w", displayPath, err)
	}

	if opts.Emit == EmitAsm {
		return writeEmitOutput(compiled.AsmText, opts)
	}

	if isPE {
		return emitPETarget(displayPath, compiled, targetSpec, opts)
	}

	return compiler.emitObjectAndLink(displayPath, semaProg, layouts, compiled, opts)
}

func buildX86CompileOptions(targetSpec target.Spec, isPE bool, opts CompileOptions) x86_64.CompileOptions {
	stackProt := opts.Mode != mir.ModeReleaseFast
	if opts.StackProtector != nil {
		stackProt = *opts.StackProtector
	}

	isFreestanding := targetSpec.OS == target.OSFreestanding ||
		isPE || opts.Emit == EmitObj || opts.Emit == EmitArchive

	return x86_64.CompileOptions{
		EmitAsm:              opts.Emit == EmitAsm,
		StackProtector:       stackProt && !isPE && targetSpec.OS != target.OSFreestanding,
		Freestanding:         isFreestanding,
		PreserveFramePointer: opts.Mode != mir.ModeReleaseFast,
		EmitSFrame:           opts.EmitSFrame,
		NoCET:                opts.NoCET,
		NoStackClash:         opts.NoStackClash,
	}
}

func emitWasmTarget(displayPath string, irMod *ir.Module, spec target.Spec, opts CompileOptions) error {
	wasmBytes, err := wasm.Compile(irMod, wasm.Options{WASI: spec.OS == target.OSWasi})
	if err != nil {
		return fmt.Errorf("codegen wasm32 for %q: %w", displayPath, err)
	}

	if opts.Emit == EmitAsm {
		return writeEmitOutput(wasm.FormatInfo(wasmBytes)+"\n", opts)
	}

	writeErr := os.WriteFile(opts.OutputPath, wasmBytes, emitFilePerm)
	if writeErr != nil {
		return fmt.Errorf("write wasm output %q: %w", opts.OutputPath, writeErr)
	}

	return nil
}

func emitAArch64Target(displayPath string, irMod *ir.Module, spec target.Spec, opts CompileOptions) error {
	compiled, err := aarch64.Compile(irMod, spec.OS == target.OSFreestanding || spec.OS == target.OSMacOS)
	if err != nil {
		return fmt.Errorf("codegen aarch64 for %q: %w", displayPath, err)
	}

	var (
		outBytes []byte
		perm     os.FileMode = 0o755
	)

	if spec.OS == target.OSMacOS {
		outBytes = aarch64.WriteMachO(compiled)
		perm = emitFilePerm
	} else {
		outBytes = aarch64.WriteStaticELF(compiled)
	}

	writeErr := os.WriteFile(opts.OutputPath, outBytes, perm)
	if writeErr != nil {
		return fmt.Errorf("write aarch64 output %q: %w", opts.OutputPath, writeErr)
	}

	return nil
}

func emitPETarget(displayPath string, compiled *x86_64.CompiledObject, spec target.Spec, opts CompileOptions) error {
	if len(compiled.Bss) > 0 {
		return fmt.Errorf("%w: PE32+ target %s does not yet support .bss or TLS globals (%d blobs)",
			ErrUnsupportedTarget, spec.Name, len(compiled.Bss))
	}

	subsys := pe.SubsystemEFIApplication
	if spec.OS == target.OSWindows {
		subsys = pe.SubsystemWindowsCUI
	}

	rdata, roOffs, err := layoutPERdata(compiled.Rodata, spec)
	if err != nil {
		return err
	}

	text, entryOff, err := patchPEText(compiled, roOffs, spec)
	if err != nil {
		return err
	}

	peBytes, err := pe.WriteExecutable(pe.Image{
		Subsystem:   subsys,
		EntryOffset: entryOff,
		Text:        text,
		Rdata:       rdata,
		Data:        nil,
	})
	if err != nil {
		return fmt.Errorf("encode PE32+ for %q: %w", displayPath, err)
	}

	writeErr := os.WriteFile(opts.OutputPath, peBytes, emitFilePerm)
	if writeErr != nil {
		return fmt.Errorf("write PE output %q: %w", opts.OutputPath, writeErr)
	}

	return nil
}

func layoutPERdata(blobs []x86_64.DataBlob, spec target.Spec) ([]byte, map[string]uint64, error) {
	var rdata []byte

	offs := make(map[string]uint64, len(blobs))

	for _, blob := range blobs {
		if len(blob.Relocs) > 0 {
			return nil, nil, fmt.Errorf("%w: PE32+ target %s does not yet support .rdata relocations in %s",
				ErrUnsupportedTarget, spec.Name, blob.Symbol)
		}

		align := max(blob.Align, 1)
		if rem := uint64(len(rdata)) % align; rem != 0 {
			rdata = append(rdata, make([]byte, align-rem)...)
		}

		offs[blob.Symbol] = uint64(len(rdata))
		rdata = append(rdata, blob.Bytes...)
	}

	return rdata, offs, nil
}

func patchPEText(
	compiled *x86_64.CompiledObject,
	roOffs map[string]uint64,
	spec target.Spec,
) ([]byte, uint32, error) {
	const peSectionAlign uint64 = 0x1000

	textRVA := peSectionAlign
	textLen := max(uint64(len(compiled.Text)), 1)
	rdataRVA := ((textRVA + textLen + peSectionAlign - 1) / peSectionAlign) * peSectionAlign

	symRVA, entryOff, err := collectPESymbolRVAs(compiled, roOffs, textRVA, rdataRVA, spec)
	if err != nil {
		return nil, 0, err
	}

	text := make([]byte, len(compiled.Text))
	copy(text, compiled.Text)

	err = applyPETextRelocs(text, compiled.TextRelocs, symRVA, textRVA, spec)
	if err != nil {
		return nil, 0, err
	}

	return text, entryOff, nil
}

func collectPESymbolRVAs(
	compiled *x86_64.CompiledObject,
	roOffs map[string]uint64,
	textRVA, rdataRVA uint64,
	spec target.Spec,
) (map[string]uint64, uint32, error) {
	symRVA := make(map[string]uint64, len(compiled.TextSymbols)+len(roOffs))

	var (
		entryOff uint32
		hasEntry bool
	)

	for _, sym := range compiled.TextSymbols {
		symRVA[sym.Name] = textRVA + sym.Offset

		if sym.Name == compiled.EntrySymbol {
			if sym.Offset > math.MaxUint32 {
				return nil, 0, fmt.Errorf("%w: entry symbol %s offset exceeds 32-bit RVA",
					ErrUnsupportedTarget, sym.Name)
			}

			entryOff = uint32(sym.Offset)
			hasEntry = true
		}
	}

	if !hasEntry {
		return nil, 0, fmt.Errorf("%w: entry symbol %q not found in .text for %s",
			ErrUnsupportedTarget, compiled.EntrySymbol, spec.Name)
	}

	for name, off := range roOffs {
		symRVA[name] = rdataRVA + off
	}

	return symRVA, entryOff, nil
}

func applyPETextRelocs(
	text []byte,
	relocs []x86_64.TextReloc,
	symRVA map[string]uint64,
	textRVA uint64,
	spec target.Spec,
) error {
	const peRelocBytes uint64 = 4

	for _, rel := range relocs {
		if rel.Kind != x86_64.RelocPC32 && rel.Kind != x86_64.RelocPLT32 {
			return fmt.Errorf("%w: unsupported relocation kind %d for %s on %s",
				ErrUnsupportedTarget, rel.Kind, rel.Symbol, spec.Name)
		}

		targetRVA, found := symRVA[rel.Symbol]
		if !found {
			return fmt.Errorf("%w: unresolved symbol %q on PE32+ target %s",
				ErrUnsupportedTarget, rel.Symbol, spec.Name)
		}

		if rel.Offset+peRelocBytes > uint64(len(text)) {
			return fmt.Errorf("%w: relocation offset %d out of bounds", ErrUnsupportedTarget, rel.Offset)
		}

		dispBits, ok := computePC32DispBits(targetRVA, textRVA+rel.Offset, rel.Addend)
		if !ok {
			return fmt.Errorf("%w: PC32 displacement out of range for %s", ErrUnsupportedTarget, rel.Symbol)
		}

		binary.LittleEndian.PutUint32(text[rel.Offset:rel.Offset+peRelocBytes], dispBits)
	}

	return nil
}

func computePC32DispBits(targetRVA, placeRVA uint64, addend int64) (uint32, bool) {
	var diff int64

	if targetRVA >= placeRVA {
		delta := targetRVA - placeRVA
		if delta > math.MaxInt64 {
			return 0, false
		}

		diff = int64(delta)
	} else {
		delta := placeRVA - targetRVA
		if delta > math.MaxInt64 {
			return 0, false
		}

		diff = -int64(delta)
	}

	disp := diff + addend
	if disp < math.MinInt32 || disp > math.MaxInt32 {
		return 0, false
	}

	if disp >= 0 {
		return uint32(disp), true
	}

	const u32Range int64 = 1 << 32

	return uint32(disp + u32Range), true
}

// CompileFile reads the Temzunari entry file at path and compiles it to a native
// statically linked Linux x86-64 executable (or emits MIR/IR/ASM when Emit is set).
func CompileFile(path string, opts CompileOptions) error {
	return NewCompiler().CompileFile(path, opts)
}

// CompileSource compiles an in-memory Temzunari entry source through the full backend pipeline.
func CompileSource(
	displayPath string,
	content string,
	loader sema.ModuleSourceFunc,
	opts CompileOptions,
) error {
	return NewCompiler().CompileSource(displayPath, content, loader, opts)
}

func buildAndVerifyMIR(
	displayPath string,
	semaProg *sema.Program,
	fileSet *source.FileSet,
	layouts *layout.Engine,
	opts CompileOptions,
) (*mir.Program, error) {
	monoEnd := opts.Timings.startPhase("monomorphize")

	var (
		unit *mono.Unit
		err  error
	)

	if opts.NoRequireMain {
		unit, err = mono.CollectLibrary(semaProg)
	} else {
		unit, err = mono.Collect(semaProg)
	}

	monoEnd()

	if err != nil {
		return nil, fmt.Errorf("monomorphize %q: %w", displayPath, err)
	}

	if opts.Stats != nil {
		opts.Stats.MonoFuncs = len(unit.Instances)
	}

	mirEnd := opts.Timings.startPhase("mir_build_verify")

	mirProg, err := mir.Build(unit, layouts, opts.Mode)
	if err != nil {
		mirEnd()

		if escErr, ok := errors.AsType[*mir.EscapeError](err); ok {
			return nil, renderEscapeDiagnostic(fileSet, escErr, opts)
		}

		return nil, fmt.Errorf("build MIR for %q: %w", displayPath, err)
	}

	err = mir.Verify(mirProg)

	mirEnd()

	if err != nil {
		if escErr, ok := errors.AsType[*mir.EscapeError](err); ok {
			return nil, renderEscapeDiagnostic(fileSet, escErr, opts)
		}

		return nil, fmt.Errorf("verify MIR for %q: %w", displayPath, err)
	}

	return mirProg, nil
}

func renderEscapeDiagnostic(fileSet *source.FileSet, escErr *mir.EscapeError, opts CompileOptions) error {
	const diagCodeLocalEscape = "E0325"

	span := escErr.Span
	if !span.IsValid() {
		span = escErr.LocalSpan
	}

	bag := diag.NewBag()
	diagnostic := diag.New(
		diag.SeverityError,
		fmt.Sprintf("reference to local variable `%s` cannot escape function `%s`", escErr.LocalName, escErr.FuncName),
	).WithCode(diagCodeLocalEscape).WithPrimaryLabel(span, escErr.Reason).WithHelp(
		"return a value by copy or allocate storage from a caller-provided allocator",
	)

	if escErr.LocalSpan.IsValid() && escErr.LocalSpan != span {
		diagnostic = diagnostic.WithSecondaryLabel(escErr.LocalSpan, "local variable declared here")
	}

	bag.Add(diagnostic)

	_, err := finalizeFrontendDiags(fileSet, bag, nil, opts)

	return err
}

func lowerAndVerifyIR(
	displayPath string,
	mirProg *mir.Program,
	layouts *layout.Engine,
	timings *CompileTimings,
	stats *CompileStats,
) (*ir.Module, error) {
	irEnd := timings.startPhase("ir_lower_verify")

	irMod, err := ir.LowerFromMIR(mirProg, layouts)
	if err != nil {
		irEnd()

		return nil, fmt.Errorf("lower SSA IR for %q: %w", displayPath, err)
	}

	err = ir.Verify(irMod)

	irEnd()

	if err != nil {
		return nil, fmt.Errorf("verify SSA IR for %q: %w", displayPath, err)
	}

	beforeInsts := countIRInsts(irMod)

	if mirProg.Mode != mir.ModeDebug {
		optEnd := timings.startPhase("ir_optimize")
		err = ir.OptimizeAndVerify(irMod, ir.OptRelease)

		optEnd()

		if err != nil {
			return nil, fmt.Errorf("optimize SSA IR for %q: %w", displayPath, err)
		}
	}

	afterInsts := countIRInsts(irMod)

	if stats != nil {
		stats.IRInstsBeforeOpt = beforeInsts
		stats.IRInstsAfterOpt = afterInsts
	}

	return irMod, nil
}

func (compiler *Compiler) analyzeFrontend(
	displayPath string,
	content string,
	loader sema.ModuleSourceFunc,
	targetSpec target.Spec,
	opts CompileOptions,
) (*sema.Program, *source.FileSet, error) {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(displayPath, content)
	bag := diag.NewBag()

	astFile, err := parseAndLowerFile(displayPath, srcFile, bag, opts)
	if err != nil {
		return nil, nil, err
	}

	semaEnd := opts.Timings.startPhase("sema")

	semaProg, err := sema.AnalyzeFileWithCache(fileSet, astFile, bag, sema.Options{
		Loader:          loader,
		EntryModulePath: "main",
		RequireMain:     !opts.TestMode && !opts.NoRequireMain,
		Target:          targetSpec,
		AllowUnused:     opts.AllowUnused,
		TestMode:        opts.TestMode,
	}, compiler.moduleCache)

	semaEnd()

	if err != nil {
		return nil, nil, fmt.Errorf("analyze %q: %w", displayPath, err)
	}

	prog, diagErr := finalizeFrontendDiags(fileSet, bag, semaProg, opts)
	if diagErr != nil {
		return nil, nil, diagErr
	}

	return prog, fileSet, nil
}

func parseAndLowerFile(
	displayPath string,
	srcFile *source.File,
	bag *diag.Bag,
	opts CompileOptions,
) (*ast.File, error) {
	parseEnd := opts.Timings.startPhase("parse")
	tree, err := parser.Parse(srcFile, bag)

	parseEnd()

	if err != nil {
		return nil, fmt.Errorf("parse %q: %w", displayPath, err)
	}

	lowerEnd := opts.Timings.startPhase("ast_lower")
	astFile, err := ast.Lower(tree, bag)

	lowerEnd()

	if err != nil {
		return nil, fmt.Errorf("lower %q: %w", displayPath, err)
	}

	if opts.Stats != nil {
		opts.Stats.ASTDecls = len(astFile.Decls)
	}

	return astFile, nil
}

func finalizeFrontendDiags(
	fileSet *source.FileSet,
	bag *diag.Bag,
	semaProg *sema.Program,
	opts CompileOptions,
) (*sema.Program, error) {
	if !bag.IsEmpty() {
		bag.Deduplicate()
		bag.Sort()
		bag.TruncateErrors(opts.MaxErrors)

		useColor := opts.Color
		if opts.UseColorMode {
			useColor = diag.ResolveColor(opts.ColorMode, opts.Stderr)
		}

		renderErr := renderDiagnostics(opts.Stderr, opts.DiagFormat, useColor, fileSet, bag.Diagnostics())
		if renderErr != nil {
			return nil, renderErr
		}
	}

	if bag.HasErrors() {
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

func (compiler *Compiler) emitObjectAndLink(
	displayPath string,
	semaProg *sema.Program,
	layouts *layout.Engine,
	compiled *x86_64.CompiledObject,
	opts CompileOptions,
) error {
	linkEnd := opts.Timings.startPhase("elf_and_link")
	defer linkEnd()

	objBytes, err := encodeCompiledELFObject(compiled)
	if err != nil {
		return fmt.Errorf("encode ELF64 object for %q: %w", displayPath, err)
	}

	if opts.Emit == EmitObj {
		return writeBinaryEmitOutput(objBytes, opts.OutputPath)
	}

	asmObjects, err := compiler.assembleExternalAsm(displayPath, semaProg)
	if err != nil {
		return err
	}

	if opts.Emit == EmitArchive {
		return emitStaticArchive(displayPath, objBytes, compiled, asmObjects, opts.OutputPath)
	}

	inMem := make([]linker.NamedObject, 0, 1+len(asmObjects))
	inMem = append(inMem, linker.NamedObject{Name: displayPath, Bytes: objBytes})
	inMem = append(inMem, asmObjects...)

	rootDir := filepath.Dir(displayPath)
	remaps := BuildPathRemapper(opts.Mode, rootDir, opts.RemapPrefixes)
	debugLevel := ResolveDebugLevel(opts.Mode, opts.DebugLevel)
	dwarfBuilder := buildDWARFBuilder(displayPath, semaProg, layouts, compiled, debugLevel, remaps)

	linkErr := linker.Link(linker.Options{
		InMemoryObjects: inMem,
		ObjectPaths:     opts.ExtraLinkPaths,
		OutputPath:      opts.OutputPath,
		EntrySymbol:     compiled.EntrySymbol,
		GCSections:      true,
		PIE:             !opts.NoPIE && opts.Target.OS != target.OSFreestanding,
		NoRELRO:         opts.NoRELRO,
		Strip:           opts.Strip,
		SplitDebugPath:  opts.SplitDebugPath,
		ExtraSections:   nil,
		DWARFBuilder:    dwarfBuilder,
		Report:          opts.LinkReport,
	})
	if linkErr != nil {
		return fmt.Errorf("link %q: %w", displayPath, linkErr)
	}

	if opts.Stats != nil {
		opts.Stats.CaptureMemStats()
	}

	return nil
}

func encodeCompiledELFObject(compiled *x86_64.CompiledObject) ([]byte, error) {
	totalSecs := len(compiled.TextSymbols) + len(compiled.Rodata) + len(compiled.Bss)
	if totalSecs == 0 {
		raw, err := elf64.WriteObject(buildELFObject(compiled))
		if err != nil {
			return nil, fmt.Errorf("write flat ELF64 object: %w", err)
		}

		return raw, nil
	}

	raw, err := elf64.WriteSegmentedObject(buildSegmentedELFObject(compiled))
	if err != nil {
		return nil, fmt.Errorf("write segmented ELF64 object: %w", err)
	}

	return raw, nil
}

func buildSegmentedELFObject(compiled *x86_64.CompiledObject) []elf64.OutputSection {
	capHint := len(compiled.TextSymbols) + len(compiled.Rodata) + len(compiled.Bss) +
		len(compiled.PerFuncEhFrames) + extraMetadataSections
	sections := make([]elf64.OutputSection, 0, capHint)
	sections = appendSegmentedTextSections(sections, compiled)
	sections = appendSegmentedRodataSections(sections, compiled.Rodata)
	sections = appendSegmentedBssSections(sections, compiled.Bss)
	sections = appendSegmentedEhFrameSections(sections, compiled)
	sections = appendSegmentedSFrameSection(sections, compiled)

	if compiled.EmitCET {
		cetBytes := elf64.BuildGNUPropertyCETNote(elf64.GNUPropertyX86Feature1IBT | elf64.GNUPropertyX86Feature1SHSTK)
		sections = append(sections, elf64.OutputSection{
			Name:    ".note.gnu.property",
			Kind:    elf64.SectionNoteProperty,
			Data:    cetBytes,
			Size:    uint64(len(cetBytes)),
			Align:   metadataSectionAlign,
			Symbols: nil,
			Relocs:  nil,
		})
	}

	return sections
}

func writeBinaryEmitOutput(raw []byte, outputPath string) error {
	if outputPath == "" {
		return fmt.Errorf("%w: --emit=obj/archive requires an output path (-o)", ErrUnsupportedTarget)
	}

	err := os.WriteFile(outputPath, raw, emitFilePerm)
	if err != nil {
		return fmt.Errorf("write binary emit output %q: %w", outputPath, err)
	}

	return nil
}

func emitStaticArchive(
	displayPath string,
	objBytes []byte,
	compiled *x86_64.CompiledObject,
	asmObjects []linker.NamedObject,
	outputPath string,
) error {
	globalSyms := make([]string, 0, len(compiled.TextSymbols)+len(compiled.Bss))

	for _, sym := range compiled.TextSymbols {
		if sym.Global {
			globalSyms = append(globalSyms, sym.Name)
		}
	}

	for _, bss := range compiled.Bss {
		if bss.Global {
			globalSyms = append(globalSyms, bss.Symbol)
		}
	}

	members := make([]ArchiveMember, 0, 1+len(asmObjects))
	baseName := strings.TrimSuffix(filepath.Base(displayPath), filepath.Ext(displayPath)) + ".o"
	members = append(members, ArchiveMember{
		Name:       baseName,
		Bytes:      objBytes,
		GlobalSyms: globalSyms,
	})

	for _, asmObj := range asmObjects {
		asmName := strings.TrimSuffix(filepath.Base(asmObj.Name), filepath.Ext(asmObj.Name)) + ".o"
		members = append(members, ArchiveMember{
			Name:       asmName,
			Bytes:      asmObj.Bytes,
			GlobalSyms: nil,
		})
	}

	archiveBytes := BuildDeterministicArchive(members)

	return writeBinaryEmitOutput(archiveBytes, outputPath)
}

func appendSegmentedSFrameSection(
	sections []elf64.OutputSection,
	compiled *x86_64.CompiledObject,
) []elf64.OutputSection {
	if len(compiled.PerFuncSFrames) > 0 {
		for _, frag := range compiled.PerFuncSFrames {
			sections = append(sections, elf64.OutputSection{
				Name:    ".sframe." + frag.Symbol,
				Kind:    elf64.SectionSFrame,
				Data:    frag.Bytes,
				Size:    uint64(len(frag.Bytes)),
				Align:   metadataSectionAlign,
				Symbols: nil,
				Relocs: []elf64.Reloc{
					{
						Offset: frag.Reloc.Offset,
						Symbol: frag.Reloc.Symbol,
						Type:   elf64.RelocTypePC64,
						Addend: frag.Reloc.Addend,
					},
				},
			})
		}

		return sections
	}

	if len(compiled.SFrame) == 0 {
		return sections
	}

	sframeRelocs := make([]elf64.Reloc, len(compiled.SFrameRelocs))
	for idx, rel := range compiled.SFrameRelocs {
		sframeRelocs[idx] = elf64.Reloc{
			Offset: rel.Offset,
			Symbol: rel.Symbol,
			Type:   elf64.RelocTypePC64,
			Addend: rel.Addend,
		}
	}

	return append(sections, elf64.OutputSection{
		Name:    ".sframe",
		Kind:    elf64.SectionSFrame,
		Data:    compiled.SFrame,
		Size:    uint64(len(compiled.SFrame)),
		Align:   metadataSectionAlign,
		Symbols: nil,
		Relocs:  sframeRelocs,
	})
}

func appendSegmentedEhFrameSections(
	sections []elf64.OutputSection,
	compiled *x86_64.CompiledObject,
) []elf64.OutputSection {
	if len(compiled.PerFuncEhFrames) > 0 {
		for _, frag := range compiled.PerFuncEhFrames {
			sections = append(sections, elf64.OutputSection{
				Name:    ".eh_frame." + frag.Symbol,
				Kind:    elf64.SectionEhFrame,
				Data:    frag.Bytes,
				Size:    uint64(len(frag.Bytes)),
				Align:   metadataSectionAlign,
				Symbols: nil,
				Relocs: []elf64.Reloc{
					{
						Offset: frag.Reloc.Offset,
						Symbol: frag.Reloc.Symbol,
						Type:   elf64.RelocTypePC32,
						Addend: frag.Reloc.Addend,
					},
				},
			})
		}

		return sections
	}

	if len(compiled.EhFrame) > 0 {
		ehRelocs := make([]elf64.Reloc, len(compiled.EhFrameRelocs))
		for idx, rel := range compiled.EhFrameRelocs {
			ehRelocs[idx] = elf64.Reloc{
				Offset: rel.Offset,
				Symbol: rel.Symbol,
				Type:   elf64.RelocTypePC32,
				Addend: rel.Addend,
			}
		}

		sections = append(sections, elf64.OutputSection{
			Name:    ".eh_frame",
			Kind:    elf64.SectionEhFrame,
			Data:    compiled.EhFrame,
			Size:    uint64(len(compiled.EhFrame)),
			Align:   metadataSectionAlign,
			Symbols: nil,
			Relocs:  ehRelocs,
		})
	}

	return sections
}

func appendSegmentedTextSections(
	sections []elf64.OutputSection,
	compiled *x86_64.CompiledObject,
) []elf64.OutputSection {
	relocsByFn := partitionTextRelocs(compiled.TextSymbols, compiled.TextRelocs)
	textLen := uint64(len(compiled.Text))

	for idx, sym := range compiled.TextSymbols {
		end := min(sym.Offset+sym.Size, textLen)
		size := end - sym.Offset
		sections = append(sections, elf64.OutputSection{
			Name:  ".text." + sym.Name,
			Kind:  elf64.SectionText,
			Data:  compiled.Text[sym.Offset:end],
			Size:  size,
			Align: 0,
			Symbols: []elf64.SectionSymbol{
				{
					Name:   sym.Name,
					Offset: 0,
					Size:   size,
					Global: sym.Global,
					Weak:   false,
					IsFunc: true,
				},
			},
			Relocs: relocsByFn[idx],
		})
	}

	return sections
}

func appendSegmentedRodataSections(
	sections []elf64.OutputSection,
	blobs []x86_64.DataBlob,
) []elf64.OutputSection {
	for _, blob := range blobs {
		size := uint64(len(blob.Bytes))

		var relocs []elf64.Reloc
		if len(blob.Relocs) > 0 {
			relocs = make([]elf64.Reloc, len(blob.Relocs))
			for rIdx, rel := range blob.Relocs {
				relocs[rIdx] = elf64.Reloc{
					Offset: rel.Offset,
					Symbol: rel.Symbol,
					Type:   elf64.RelocType64,
					Addend: rel.Addend,
				}
			}
		}

		sections = append(sections, elf64.OutputSection{
			Name:  ".rodata." + blob.Symbol,
			Kind:  elf64.SectionRodata,
			Data:  blob.Bytes,
			Size:  size,
			Align: blob.Align,
			Symbols: []elf64.SectionSymbol{
				{
					Name:   blob.Symbol,
					Offset: 0,
					Size:   size,
					Global: false,
					Weak:   false,
					IsFunc: false,
				},
			},
			Relocs: relocs,
		})
	}

	return sections
}

func appendSegmentedBssSections(
	sections []elf64.OutputSection,
	blobs []x86_64.BssBlob,
) []elf64.OutputSection {
	for _, bssBlob := range blobs {
		size := max(bssBlob.Size, 1)
		secKind := elf64.SectionBss
		secName := ".bss." + bssBlob.Symbol

		if bssBlob.IsThreadLocal {
			secKind = elf64.SectionTbss
			secName = ".tbss." + bssBlob.Symbol
		}

		sections = append(sections, elf64.OutputSection{
			Name:  secName,
			Kind:  secKind,
			Data:  nil,
			Size:  size,
			Align: bssBlob.Align,
			Symbols: []elf64.SectionSymbol{
				{
					Name:   bssBlob.Symbol,
					Offset: 0,
					Size:   size,
					Global: bssBlob.Global,
					Weak:   false,
					IsFunc: false,
				},
			},
			Relocs: nil,
		})
	}

	return sections
}

func partitionTextRelocs(textSyms []x86_64.TextSymbol, textRelocs []x86_64.TextReloc) [][]elf64.Reloc {
	perFn := make([][]elf64.Reloc, len(textSyms))

	for _, rel := range textRelocs {
		fnIdx := findOwningTextSymbol(textSyms, rel.Offset)
		if fnIdx < 0 {
			continue
		}

		relType := elf64.RelocTypePC32

		switch rel.Kind {
		case x86_64.RelocPLT32:
			relType = elf64.RelocTypePLT32
		case x86_64.RelocTPOFF32:
			relType = elf64.RelocTypeTPOFF32
		case x86_64.RelocPC32:
		}

		perFn[fnIdx] = append(perFn[fnIdx], elf64.Reloc{
			Offset: rel.Offset - textSyms[fnIdx].Offset,
			Symbol: rel.Symbol,
			Type:   relType,
			Addend: rel.Addend,
		})
	}

	return perFn
}

func findOwningTextSymbol(textSyms []x86_64.TextSymbol, offset uint64) int {
	low := 0
	high := len(textSyms)

	for low < high {
		mid := low + (high-low)/binarySearchDivisor
		sym := textSyms[mid]

		switch {
		case offset < sym.Offset:
			high = mid
		case offset >= sym.Offset+sym.Size:
			low = mid + 1
		default:
			return mid
		}
	}

	return -1
}

func (compiler *Compiler) assembleExternalAsm(
	displayPath string,
	semaProg *sema.Program,
) ([]linker.NamedObject, error) {
	asmPaths := collectExternalAsmPaths(displayPath, semaProg)
	if len(asmPaths) == 0 {
		return nil, nil
	}

	workers := min(runtime.GOMAXPROCS(0), len(asmPaths))
	if workers <= 1 {
		return compiler.assembleExternalAsmSequential(asmPaths)
	}

	return compiler.assembleExternalAsmParallel(asmPaths, workers)
}

func collectExternalAsmPaths(displayPath string, semaProg *sema.Program) []string {
	if semaProg == nil {
		return nil
	}

	var (
		paths []string
		seen  = make(map[string]bool)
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

			paths = append(paths, asmPath)
		}
	}

	return paths
}

func (compiler *Compiler) assembleExternalAsmSequential(asmPaths []string) ([]linker.NamedObject, error) {
	objects := make([]linker.NamedObject, len(asmPaths))

	for idx, asmPath := range asmPaths {
		rawObj, err := compiler.assembleExternalAsmFile(asmPath)
		if err != nil {
			return nil, err
		}

		objects[idx] = linker.NamedObject{Name: asmPath, Bytes: rawObj}
	}

	return objects, nil
}

func (compiler *Compiler) assembleExternalAsmParallel(asmPaths []string, workers int) ([]linker.NamedObject, error) {
	objects := make([]linker.NamedObject, len(asmPaths))
	errs := make([]error, len(asmPaths))

	var (
		nextIdx atomic.Int64
		waitGrp sync.WaitGroup
	)

	waitGrp.Add(workers)

	for range workers {
		go func() {
			defer waitGrp.Done()

			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(asmPaths) {
					return
				}

				rawObj, err := compiler.assembleExternalAsmFile(asmPaths[idx])
				if err != nil {
					errs[idx] = err

					continue
				}

				objects[idx] = linker.NamedObject{Name: asmPaths[idx], Bytes: rawObj}
			}
		}()
	}

	waitGrp.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	return objects, nil
}

func (compiler *Compiler) assembleExternalAsmFile(asmPath string) ([]byte, error) {
	src, err := readEntryFile(filepath.Dir(asmPath), filepath.Base(asmPath), asmPath)
	if err != nil {
		return nil, err
	}

	key := sha256.Sum256([]byte(src))

	compiler.asmMu.RLock()
	cached, hit := compiler.asmCache[key]
	compiler.asmMu.RUnlock()

	if hit {
		return cached, nil
	}

	rawObj, err := asm.AssembleELF64(asmPath, src)
	if err != nil {
		return nil, fmt.Errorf("assemble %q: %w", asmPath, err)
	}

	compiler.asmMu.Lock()
	compiler.asmCache[key] = rawObj
	compiler.asmMu.Unlock()

	return rawObj, nil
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

func buildELFObject(compiled *x86_64.CompiledObject) *elf64.Object {
	symbols := make([]elf64.Symbol, 0, len(compiled.Rodata)+len(compiled.Bss)+len(compiled.TextSymbols))
	rodataBuf, rodataAlign, rodataRelocs, symbols := appendRodataSymbols(compiled.Rodata, symbols)
	bssSize, bssAlign, symbols := appendBssSymbols(compiled.Bss, symbols)
	symbols = appendTextSymbols(compiled.TextSymbols, symbols)
	relocs := convertELFRelocs(compiled.TextRelocs)

	return &elf64.Object{
		Text:         compiled.Text,
		Rodata:       rodataBuf,
		Data:         nil,
		BssSize:      bssSize,
		TextAlign:    0,
		RodataAlign:  rodataAlign,
		DataAlign:    0,
		BssAlign:     bssAlign,
		Symbols:      symbols,
		Relocs:       relocs,
		RodataRelocs: rodataRelocs,
		DataRelocs:   nil,
	}
}

func appendRodataSymbols(
	blobs []x86_64.DataBlob,
	symbols []elf64.Symbol,
) ([]byte, uint64, []elf64.Reloc, []elf64.Symbol) {
	var (
		rodataBuf    []byte
		maxAlign     uint64
		rodataRelocs []elf64.Reloc
	)

	for _, blob := range blobs {
		align := blob.Align
		if align > maxAlign {
			maxAlign = align
		}

		if align > 1 {
			for uint64(len(rodataBuf))%align != 0 {
				rodataBuf = append(rodataBuf, 0)
			}
		}

		offset := uint64(len(rodataBuf))
		rodataBuf = append(rodataBuf, blob.Bytes...)

		for _, rel := range blob.Relocs {
			rodataRelocs = append(rodataRelocs, elf64.Reloc{
				Offset: offset + rel.Offset,
				Symbol: rel.Symbol,
				Type:   elf64.RelocType64,
				Addend: rel.Addend,
			})
		}

		symbols = append(symbols, elf64.Symbol{
			Name:    blob.Symbol,
			Section: elf64.SectionRodata,
			Offset:  offset,
			Size:    uint64(len(blob.Bytes)),
			Global:  false,
			Weak:    false,
			IsFunc:  false,
		})
	}

	return rodataBuf, maxAlign, rodataRelocs, symbols
}

func appendBssSymbols(blobs []x86_64.BssBlob, symbols []elf64.Symbol) (uint64, uint64, []elf64.Symbol) {
	var (
		bssSize  uint64
		maxAlign uint64
	)

	for _, bssBlob := range blobs {
		align := bssBlob.Align
		if align > maxAlign {
			maxAlign = align
		}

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
			Weak:    false,
			IsFunc:  false,
		})
	}

	return bssSize, maxAlign, symbols
}

func appendTextSymbols(textSyms []x86_64.TextSymbol, symbols []elf64.Symbol) []elf64.Symbol {
	for _, sym := range textSyms {
		symbols = append(symbols, elf64.Symbol{
			Name:    sym.Name,
			Section: elf64.SectionText,
			Offset:  sym.Offset,
			Size:    sym.Size,
			Global:  sym.Global,
			Weak:    false,
			IsFunc:  true,
		})
	}

	return symbols
}

func convertELFRelocs(textRelocs []x86_64.TextReloc) []elf64.Reloc {
	relocs := make([]elf64.Reloc, len(textRelocs))

	for idx, rel := range textRelocs {
		relType := elf64.RelocTypePC32

		switch rel.Kind {
		case x86_64.RelocPLT32:
			relType = elf64.RelocTypePLT32
		case x86_64.RelocTPOFF32:
			relType = elf64.RelocTypeTPOFF32
		case x86_64.RelocPC32:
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
