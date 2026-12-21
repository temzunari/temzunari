package linker_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

func buildBenchMainObject(b *testing.B) []byte {
	b.Helper()

	mainCode := []byte{
		0xe8, 0x00, 0x00, 0x00, 0x00,
		0xbf, 0x00, 0x00, 0x00, 0x00,
		0xb8, 0xe7, 0x00, 0x00, 0x00,
		0x0f, 0x05,
	}

	obj, err := elf64.WriteObject(&elf64.Object{
		Text:    mainCode,
		Rodata:  []byte("benchmark payload\n"),
		Data:        nil,
		BssSize:     0,
		TextAlign:   0,
		RodataAlign: 0,
		DataAlign:   0,
		BssAlign:    0,
		Symbols: []elf64.Symbol{
			{
				Name:    testEntrySymbol,
				Section: elf64.SectionText,
				Offset:  0,
				Size:    uint64(len(mainCode)),
				Global:  true,
				Weak:    false,
				IsFunc:  true,
			},
		},
		Relocs: []elf64.Reloc{
			{Offset: 1, Symbol: "bench_helper", Type: elf64.RelocTypePLT32, Addend: -4},
		},
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		b.Fatalf("WriteObject main failed: %v", err)
	}

	return obj
}

func buildBenchHelperObject(b *testing.B) []byte {
	b.Helper()

	helperCode := []byte{
		0x48, 0x8d, 0x05, 0x00, 0x00, 0x00, 0x00,
		0xc3,
	}

	obj, err := elf64.WriteObject(&elf64.Object{
		Text:    helperCode,
		Rodata:  nil,
		Data:        nil,
		BssSize:     64,
		TextAlign:   0,
		RodataAlign: 0,
		DataAlign:   0,
		BssAlign:    0,
		Symbols: []elf64.Symbol{
			{
				Name:    "bench_helper",
				Section: elf64.SectionText,
				Offset:  0,
				Size:    uint64(len(helperCode)),
				Global:  true,
				Weak:    false,
				IsFunc:  true,
			},
			{
				Name:    "bench_state",
				Section: elf64.SectionBss,
				Offset:  0,
				Size:    64,
				Global:  true,
				Weak:    false,
				IsFunc:  false,
			},
		},
		Relocs: []elf64.Reloc{
			{Offset: 3, Symbol: "bench_state", Type: elf64.RelocTypePC32, Addend: -4},
		},
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		b.Fatalf("WriteObject helper failed: %v", err)
	}

	return obj
}

func BenchmarkLinkInMemory(b *testing.B) {
	obj1 := buildBenchMainObject(b)
	obj2 := buildBenchHelperObject(b)
	objs := []linker.NamedObject{
		{Name: testMainObjName, Bytes: obj1},
		{Name: "helper.o", Bytes: obj2},
	}

	b.SetBytes(int64(len(obj1) + len(obj2)))
	b.ReportAllocs()

	for b.Loop() {
		raw, err := linker.LinkBytes(linker.Options{
			InMemoryObjects: objs,
			ObjectPaths:     nil,
			OutputPath:      "",
			EntrySymbol:     testEntrySymbol,
			GCSections:      false,
			PIE:             false,
			NoRELRO:         false,
			Strip:           linker.StripNone,
			SplitDebugPath:  "",
			ExtraSections:   nil,
			DWARFBuilder:    nil,
			Report:          nil,
		})
		if err != nil {
			b.Fatalf("linker.LinkBytes failed: %v", err)
		}

		if len(raw) == 0 {
			b.Fatal("empty linked executable")
		}
	}
}

func BenchmarkLinkSegmentedGC(b *testing.B) {
	segObj := buildBenchSegmentedObject(b)
	objs := []linker.NamedObject{
		{Name: testSegObjName, Bytes: segObj},
	}

	b.SetBytes(int64(len(segObj)))
	b.ReportAllocs()

	for b.Loop() {
		raw, err := linker.LinkBytes(linker.Options{
			InMemoryObjects: objs,
			ObjectPaths:     nil,
			OutputPath:      "",
			EntrySymbol:     testEntrySymbol,
			GCSections:      true,
			PIE:             false,
			NoRELRO:         false,
			Strip:           linker.StripNone,
			SplitDebugPath:  "",
			ExtraSections:   nil,
			DWARFBuilder:    nil,
			Report:          nil,
		})
		if err != nil {
			b.Fatalf("linker.LinkBytes(GC) failed: %v", err)
		}

		if len(raw) == 0 {
			b.Fatal("empty linked executable")
		}
	}
}

func buildBenchSegmentedObject(b *testing.B) []byte {
	b.Helper()

	const deadSectionCount = 32

	sections := make([]elf64.OutputSection, 0, deadSectionCount+2)
	mainCode := []byte{0xe8, 0, 0, 0, 0, 0xc3}
	helperCode := []byte{0x90, 0xc3}

	sections = append(sections,
		elf64.OutputSection{
			Name:  testTextStartSec,
			Kind:  elf64.SectionText,
			Data:  mainCode,
			Size:  uint64(len(mainCode)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: uint64(len(mainCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 1, Symbol: "live_helper", Type: elf64.RelocTypePLT32, Addend: -4},
			},
		},
		elf64.OutputSection{
			Name:  ".text.live_helper",
			Kind:  elf64.SectionText,
			Data:  helperCode,
			Size:  uint64(len(helperCode)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: "live_helper", Offset: 0, Size: uint64(len(helperCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
	)

	deadCode := make([]byte, 64)
	deadCode[len(deadCode)-1] = 0xc3

	for idx := range deadSectionCount {
		symName := "dead_fn_" + string(rune('a'+(idx%26))) + string(rune('0'+(idx/26)))
		sections = append(sections, elf64.OutputSection{
			Name:  ".text." + symName,
			Kind:  elf64.SectionText,
			Data:  deadCode,
			Size:  uint64(len(deadCode)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: symName, Offset: 0, Size: uint64(len(deadCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		})
	}

	raw, err := elf64.WriteSegmentedObject(sections)
	if err != nil {
		b.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	return raw
}
