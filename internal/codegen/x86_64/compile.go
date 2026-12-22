package x86_64

import (
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/temzunari/temzunari/internal/ir"
)

// CompileOptions configures optional x86-64 code generation outputs and security mitigations.
type CompileOptions struct {
	// EmitAsm formats textual Intel-syntax assembly into CompiledObject.AsmText.
	EmitAsm bool
	// StackProtector enables strong stack canary instrumentation on functions with stack slots.
	StackProtector bool
	// Freestanding omits the Linux `_start` runtime bootstrap stub.
	Freestanding bool
	// PreserveFramePointer keeps `%rbp` frame pointers (enabled by default in debug/release-safe).
	PreserveFramePointer bool
	// EmitSFrame emits a Linux SFrame V3 `.sframe` unwind section alongside `.eh_frame`.
	EmitSFrame bool
	// NoCET disables Intel CET `endbr64` instructions and `.note.gnu.property` generation.
	NoCET bool
	// NoStackClash disables 4 KiB page-by-page Stack Clash probing on large stack frames.
	NoStackClash bool
}

// Compile runs instruction selection, SSA Linear Scan register allocation,
// Windmill parallel copy resolution, textual assembly formatting, and Pure Go
// x86-64 machine encoding on irMod.
func Compile(irMod *ir.Module) (*CompiledObject, error) {
	return CompileWithOptions(irMod, CompileOptions{
		EmitAsm:              true,
		StackProtector:       false,
		Freestanding:         false,
		PreserveFramePointer: true,
		EmitSFrame:           false,
		NoCET:                false,
		NoStackClash:         false,
	})
}

// CompileWithOptions compiles irMod using opts, parallelizing per-function instruction
// selection and register allocation across available CPU cores while preserving
// deterministic output ordering.
func CompileWithOptions(irMod *ir.Module, opts CompileOptions) (*CompiledObject, error) {
	machMod, err := SelectModuleWithOptions(irMod, opts)
	if err != nil {
		return nil, err
	}

	err = allocateModuleRegistersParallel(machMod.Funcs)
	if err != nil {
		return nil, err
	}

	var asmText string
	if opts.EmitAsm {
		asmText = FormatAsm(machMod)
	}

	text, symbols, relocs, err := EncodeModule(machMod)
	if err != nil {
		return nil, err
	}

	ehFrame, ehRelocs := BuildEhFrame(machMod, symbols)
	perFuncEhFrames := BuildPerFuncEhFrame(machMod, symbols)

	var (
		sframe         []byte
		sframeRelocs   []DataReloc
		perFuncSFrames []FuncEhFrame
	)

	if opts.EmitSFrame {
		sframe, sframeRelocs = BuildSFrameV3WithRelocs(machMod, symbols)
		perFuncSFrames = BuildPerFuncSFrameV3(machMod, symbols)
	}

	return &CompiledObject{
		EntrySymbol:     machMod.EntrySymbol,
		EmitCET:         machMod.EmitCET,
		Text:            text,
		TextSymbols:     symbols,
		TextRelocs:      relocs,
		Rodata:          machMod.Rodata,
		Bss:             machMod.Bss,
		EhFrame:         ehFrame,
		EhFrameRelocs:   ehRelocs,
		PerFuncEhFrames: perFuncEhFrames,
		SFrame:          sframe,
		SFrameRelocs:    sframeRelocs,
		PerFuncSFrames:  perFuncSFrames,
		AsmText:         asmText,
	}, nil
}

func allocateModuleRegistersParallel(funcs []*MachFunc) error {
	workers := min(runtime.GOMAXPROCS(0), len(funcs))
	if workers <= 1 {
		for _, machFn := range funcs {
			err := AllocateRegisters(machFn)
			if err != nil {
				return err
			}
		}

		return nil
	}

	errs := make([]error, len(funcs))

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
				if idx >= len(funcs) {
					return
				}

				errs[idx] = AllocateRegisters(funcs[idx])
			}
		}()
	}

	waitGrp.Wait()

	for _, err := range errs {
		if err != nil {
			return err
		}
	}

	return nil
}
