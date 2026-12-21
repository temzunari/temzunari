package elf64_test

import (
	"strconv"
	"testing"

	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	elfBenchFuncCount  = 64
	elfBenchFuncSize   = 32
	elfBenchRodataSize = 2048
	elfBenchBssSize    = 1024
)

func buildBenchELFObject() *elf64.Object {
	text := make([]byte, elfBenchFuncCount*elfBenchFuncSize)
	for idx := range text {
		text[idx] = 0x90
	}

	rodata := make([]byte, elfBenchRodataSize)
	for idx := range rodata {
		rodata[idx] = byte('a' + (idx % 26))
	}

	symbols, relocs := buildBenchSymbolsAndRelocs(uint64(len(rodata)))

	return &elf64.Object{
		Text:         text,
		Rodata:       rodata,
		Data:         nil,
		BssSize:      elfBenchBssSize,
		TextAlign:    0,
		RodataAlign:  0,
		DataAlign:    0,
		BssAlign:     0,
		Symbols:      symbols,
		Relocs:       relocs,
		RodataRelocs: nil,
		DataRelocs:   nil,
	}
}

func buildBenchSymbolsAndRelocs(rodataLen uint64) ([]elf64.Symbol, []elf64.Reloc) {
	symbols := make([]elf64.Symbol, 0, elfBenchFuncCount+2)
	symbols = append(symbols,
		elf64.Symbol{
			Name: ".Lbench_rodata", Section: elf64.SectionRodata, Offset: 0,
			Size: rodataLen, Global: false, Weak: false, IsFunc: false,
		},
		elf64.Symbol{
			Name: "bench_bss", Section: elf64.SectionBss, Offset: 0,
			Size: elfBenchBssSize, Global: true, Weak: false, IsFunc: false,
		},
	)

	relocs := make([]elf64.Reloc, 0, elfBenchFuncCount)

	for idx := range elfBenchFuncCount {
		offset := uint64(idx * elfBenchFuncSize)
		symbols = append(symbols, elf64.Symbol{
			Name: "fn_" + strconv.Itoa(idx), Section: elf64.SectionText, Offset: offset,
			Size: elfBenchFuncSize, Global: idx == 0, Weak: false, IsFunc: true,
		})

		relocs = append(relocs, elf64.Reloc{
			Offset: offset + 4, Symbol: ".Lbench_rodata", Type: elf64.RelocTypePC32, Addend: -4,
		})
	}

	return symbols, relocs
}

func BenchmarkWriteObject(b *testing.B) {
	obj := buildBenchELFObject()
	payloadBytes := int64(len(obj.Text) + len(obj.Rodata))

	b.SetBytes(payloadBytes)
	b.ReportAllocs()

	totalBytes := 0

	for b.Loop() {
		raw, err := elf64.WriteObject(obj)
		if err != nil {
			b.Fatalf("WriteObject failed: %v", err)
		}

		totalBytes += len(raw)
	}

	if totalBytes == 0 {
		b.Fatal("expected non-zero object bytes")
	}
}
