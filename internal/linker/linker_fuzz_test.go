package linker_test

import (
	"path/filepath"
	"testing"

	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

func FuzzLinkInMemoryObject(f *testing.F) {
	validObj, err := elf64.WriteObject(&elf64.Object{
		Text:    []byte{0xc3},
		Rodata:  []byte("ok"),
		Data:    nil,
		BssSize: 8,
		Symbols: []elf64.Symbol{
			{Name: testEntrySymbol, Section: elf64.SectionText, Offset: 0, Size: 1, Global: true, Weak: false, IsFunc: true},
		},
		Relocs:       nil,
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		f.Fatalf("seed WriteObject failed: %v", err)
	}

	f.Add([]byte{})
	f.Add([]byte("\x7fELF"))
	f.Add(validObj)

	if len(validObj) > 16 {
		f.Add(validObj[:16])
	}

	f.Fuzz(func(t *testing.T, raw []byte) {
		outPath := filepath.Join(t.TempDir(), "fuzz_out")

		// Malformed ELF inputs are expected to return an error without panicking.
		linkErr := linker.Link(linker.Options{
			InMemoryObjects: []linker.NamedObject{
				{Name: "fuzz.o", Bytes: raw},
			},
			ObjectPaths: nil,
			OutputPath:  outPath,
			EntrySymbol: testEntrySymbol,
		})
		if linkErr != nil {
			return
		}
	})
}
