package elf64_test

import (
	"bytes"
	"debug/elf"
	"testing"

	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

func FuzzELF64(f *testing.F) {
	f.Add([]byte{0xc3}, []byte("hello"), []byte{1, 2, 3, 4}, uint64(16), uint8(16), false)
	f.Add([]byte{0xe8, 0, 0, 0, 0, 0xc3}, []byte("ro"), []byte{}, uint64(32), uint8(32), true)
	f.Add([]byte{0x90, 0xc3}, []byte{}, []byte{7}, uint64(0), uint8(0), true)

	f.Fuzz(func(t *testing.T, text, rodata, data []byte, bssSize uint64, alignRaw uint8, segmented bool) {
		const maxPayloadSize = 4096
		if len(text) > maxPayloadSize || len(rodata) > maxPayloadSize || len(data) > maxPayloadSize {
			return
		}

		align := uint64(alignRaw)

		if bssSize > maxPayloadSize {
			bssSize %= maxPayloadSize
		}

		if segmented {
			fuzzSegmentedELF(t, text, rodata, data, bssSize, align)

			return
		}

		fuzzFlatELF(t, text, rodata, data, bssSize, align)
	})
}

func fuzzFlatELF(t *testing.T, text, rodata, data []byte, bssSize, align uint64) {
	t.Helper()

	raw, err := elf64.WriteObject(&elf64.Object{
		Text:        text,
		Rodata:      rodata,
		Data:        data,
		BssSize:     bssSize,
		TextAlign:   align,
		RodataAlign: align,
		DataAlign:   align,
		BssAlign:    align,
		Symbols: []elf64.Symbol{
			{
				Name: testEntryLabel, Section: elf64.SectionText, Offset: 0,
				Size: uint64(len(text)), Global: true, Weak: false, IsFunc: true,
			},
		},
		Relocs:       nil,
		RodataRelocs: nil,
		DataRelocs:   nil,
	})
	if err != nil {
		return
	}

	verifyGeneratedELFObject(t, raw, false)
}

func fuzzSegmentedELF(t *testing.T, text, rodata, data []byte, bssSize, align uint64) {
	t.Helper()

	sections := []elf64.OutputSection{
		{
			Name:  testSegStartSec,
			Kind:  elf64.SectionText,
			Data:  text,
			Size:  uint64(len(text)),
			Align: align,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntryLabel, Offset: 0, Size: uint64(len(text)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name:  ".rodata.str0",
			Kind:  elf64.SectionRodata,
			Data:  rodata,
			Size:  uint64(len(rodata)),
			Align: align,
			Symbols: []elf64.SectionSymbol{
				{Name: ".Lstr0", Offset: 0, Size: uint64(len(rodata)), Global: false, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name:  ".data.g0",
			Kind:  elf64.SectionData,
			Data:  data,
			Size:  uint64(len(data)),
			Align: align,
			Symbols: []elf64.SectionSymbol{
				{Name: "g0", Offset: 0, Size: uint64(len(data)), Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name:  ".bss.b0",
			Kind:  elf64.SectionBss,
			Data:  nil,
			Size:  bssSize,
			Align: align,
			Symbols: []elf64.SectionSymbol{
				{Name: "b0", Offset: 0, Size: bssSize, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
	}

	raw, err := elf64.WriteSegmentedObject(sections)
	if err != nil {
		return
	}

	verifyGeneratedELFObject(t, raw, true)
}

func verifyGeneratedELFObject(t *testing.T, raw []byte, gcSections bool) {
	t.Helper()

	elfFile, err := elf.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("debug/elf rejected generated object: %v", err)
	}

	closeErr := elfFile.Close()
	if closeErr != nil {
		t.Fatalf("close elf.File: %v", closeErr)
	}

	_, linkErr := linker.LinkBytes(linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: "fuzz.o", Bytes: raw}},
		ObjectPaths:     nil,
		OutputPath:      "",
		EntrySymbol:     testEntryLabel,
		GCSections:      gcSections,
		PIE:             false,
		NoRELRO:         false,
		Strip:           linker.StripNone,
		SplitDebugPath:  "",
		ExtraSections:   nil,
		DWARFBuilder:    nil,
		Report:          nil,
	})
	if linkErr != nil {
		t.Fatalf("linker.LinkBytes rejected valid generated object: %v", linkErr)
	}
}
