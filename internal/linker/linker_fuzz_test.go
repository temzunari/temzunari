package linker_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

func FuzzLinkInMemoryObject(f *testing.F) {
	addLinkerFuzzSeeds(f)

	f.Fuzz(func(_ *testing.T, raw []byte, gcSections bool) {
		// Malformed ELF inputs are expected to return an error without panicking.
		_, linkErr := linker.LinkBytes(linker.Options{
			InMemoryObjects: []linker.NamedObject{
				{Name: "fuzz.o", Bytes: raw},
			},
			ObjectPaths:    nil,
			OutputPath:     "",
			EntrySymbol:    testEntrySymbol,
			GCSections:     gcSections,
			PIE:            false,
			NoRELRO:        false,
			Strip:          linker.StripNone,
			SplitDebugPath: "",
			ExtraSections:  nil,
			DWARFBuilder:   nil,
			Report:         nil,
		})
		if linkErr != nil {
			return
		}
	})
}

func addLinkerFuzzSeeds(f *testing.F) {
	f.Helper()

	validObj := buildFuzzValidFlatSeed(f)
	relocObj := buildFuzzSegmentedSeed(f)

	f.Add([]byte{}, false)
	f.Add([]byte("\x7fELF"), false)
	f.Add(validObj, false)
	f.Add(validObj, true)
	f.Add(relocObj, false)
	f.Add(relocObj, true)

	if len(validObj) > 16 {
		f.Add(validObj[:16], false)
	}
}

func buildFuzzValidFlatSeed(f *testing.F) []byte {
	f.Helper()

	validObj, err := elf64.WriteObject(&elf64.Object{
		Text:        []byte{0xc3},
		Rodata:      []byte("ok"),
		Data:        []byte{1, 2, 3, 4},
		BssSize:     8,
		TextAlign:   16,
		RodataAlign: 16,
		DataAlign:   16,
		BssAlign:    16,
		Symbols: []elf64.Symbol{
			{Name: testEntrySymbol, Section: elf64.SectionText, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			{Name: "weak_sym", Section: elf64.SectionData, Offset: 0, Size: 4, Global: false, Weak: true, IsFunc: false},
		},
		Relocs:       nil,
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		f.Fatalf("seed WriteObject failed: %v", err)
	}

	return validObj
}

func buildFuzzSegmentedSeed(f *testing.F) []byte {
	f.Helper()

	relocObj, err := elf64.WriteSegmentedObject([]elf64.OutputSection{
		{
			Name:  testTextStartSec,
			Kind:  elf64.SectionText,
			Data:  []byte{0xe8, 0, 0, 0, 0, 0xc3},
			Size:  6,
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: 6, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 1, Symbol: "callee", Type: elf64.RelocTypePLT32, Addend: -4},
			},
		},
		{
			Name:  ".text.callee",
			Kind:  elf64.SectionText,
			Data:  []byte{0xc3},
			Size:  1,
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: "callee", Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name:  ".text.dead",
			Kind:  elf64.SectionText,
			Data:  []byte{0x90, 0x90, 0xc3},
			Size:  3,
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: "dead", Offset: 0, Size: 3, Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
	})
	if err != nil {
		f.Fatalf("seed WriteSegmentedObject failed: %v", err)
	}

	return relocObj
}
