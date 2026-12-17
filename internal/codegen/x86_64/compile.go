package x86_64

import "github.com/temzunari/temzunari/internal/ir"

// Compile runs instruction selection, SSA Linear Scan register allocation,
// Windmill parallel copy resolution, textual assembly formatting, and Pure Go
// x86-64 machine encoding on irMod.
func Compile(irMod *ir.Module) (*CompiledObject, error) {
	machMod, err := SelectModule(irMod)
	if err != nil {
		return nil, err
	}

	for _, fn := range machMod.Funcs {
		err = AllocateRegisters(fn)
		if err != nil {
			return nil, err
		}
	}

	asmText := FormatAsm(machMod)

	text, symbols, relocs, err := EncodeModule(machMod)
	if err != nil {
		return nil, err
	}

	return &CompiledObject{
		EntrySymbol: machMod.EntrySymbol,
		Text:        text,
		TextSymbols: symbols,
		TextRelocs:  relocs,
		Rodata:      machMod.Rodata,
		Bss:         machMod.Bss,
		AsmText:     asmText,
	}, nil
}
