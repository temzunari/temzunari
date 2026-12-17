package linker_test

import (
	"path/filepath"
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
		Data:    nil,
		BssSize: 0,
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
		Data:    nil,
		BssSize: 64,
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
		{Name: "main.o", Bytes: obj1},
		{Name: "helper.o", Bytes: obj2},
	}
	outPath := filepath.Join(b.TempDir(), "linked_bench")

	b.SetBytes(int64(len(obj1) + len(obj2)))
	b.ReportAllocs()

	for b.Loop() {
		err := linker.Link(linker.Options{
			InMemoryObjects: objs,
			ObjectPaths:     nil,
			OutputPath:      outPath,
			EntrySymbol:     testEntrySymbol,
		})
		if err != nil {
			b.Fatalf("linker.Link failed: %v", err)
		}
	}
}
