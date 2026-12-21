package linker_test

import (
	"bytes"
	"errors"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/temzunari/temzunari/internal/executil"
	"github.com/temzunari/temzunari/internal/linker"
	"github.com/temzunari/temzunari/internal/obj/elf64"
)

const (
	testSegObjName   = "seg.o"
	testTextStartSec = ".text._start"
)

func buildSegmentedGCObject(t *testing.T) []byte {
	t.Helper()

	sections := append(buildLiveGCSections(), buildDeadGCSections()...)

	raw, err := elf64.WriteSegmentedObject(sections)
	if err != nil {
		t.Fatalf("WriteSegmentedObject failed: %v", err)
	}

	return raw
}

func buildLiveGCSections() []elf64.OutputSection {
	startCode := []byte{
		0xe8, 0x00, 0x00, 0x00, 0x00,
		0x48, 0x8d, 0x35, 0x00, 0x00, 0x00, 0x00,
		0xbf, 0x01, 0x00, 0x00, 0x00,
		0xba, 0x03, 0x00, 0x00, 0x00,
		0xb8, 0x01, 0x00, 0x00, 0x00,
		0x0f, 0x05,
		0x31, 0xff,
		0xb8, 0xe7, 0x00, 0x00, 0x00,
		0x0f, 0x05,
	}
	liveCode := []byte{0xc3}

	return []elf64.OutputSection{
		{
			Name:  testTextStartSec,
			Kind:  elf64.SectionText,
			Data:  startCode,
			Size:  uint64(len(startCode)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: testEntrySymbol, Offset: 0, Size: uint64(len(startCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 1, Symbol: "live_fn", Type: elf64.RelocTypePLT32, Addend: -4},
				{Offset: 8, Symbol: ".Llive_msg", Type: elf64.RelocTypePC32, Addend: -4},
			},
		},
		{
			Name:  ".text.live_fn",
			Kind:  elf64.SectionText,
			Data:  liveCode,
			Size:  uint64(len(liveCode)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: "live_fn", Offset: 0, Size: uint64(len(liveCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: nil,
		},
		{
			Name:  ".rodata..Llive_msg",
			Kind:  elf64.SectionRodata,
			Data:  []byte("gc\n"),
			Size:  3,
			Align: 8,
			Symbols: []elf64.SectionSymbol{
				{Name: ".Llive_msg", Offset: 0, Size: 3, Global: false, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
	}
}

func buildDeadGCSections() []elf64.OutputSection {
	deadCode := bytes.Repeat([]byte{0x90}, 4096)
	deadCode[len(deadCode)-1] = 0xc3
	deadRodata := bytes.Repeat([]byte{'X'}, 4096)

	return []elf64.OutputSection{
		{
			Name:  ".text.dead_fn",
			Kind:  elf64.SectionText,
			Data:  deadCode,
			Size:  uint64(len(deadCode)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: "dead_fn", Offset: 0, Size: uint64(len(deadCode)), Global: true, Weak: false, IsFunc: true},
			},
			Relocs: []elf64.Reloc{
				{Offset: 0, Symbol: ".Ldead_ro", Type: elf64.RelocTypePC32, Addend: -4},
			},
		},
		{
			Name:  ".rodata..Ldead_ro",
			Kind:  elf64.SectionRodata,
			Data:  deadRodata,
			Size:  uint64(len(deadRodata)),
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: ".Ldead_ro", Offset: 0, Size: uint64(len(deadRodata)), Global: false, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
		{
			Name:  ".bss.dead_bss",
			Kind:  elf64.SectionBss,
			Data:  nil,
			Size:  4096,
			Align: 16,
			Symbols: []elf64.SectionSymbol{
				{Name: "dead_bss", Offset: 0, Size: 4096, Global: true, Weak: false, IsFunc: false},
			},
			Relocs: nil,
		},
	}
}

func TestLinkGCSectionsShrinksAndExecutes(t *testing.T) {
	t.Parallel()

	segObj := buildSegmentedGCObject(t)

	noGCBytes, err := linker.LinkBytes(linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: testSegObjName, Bytes: segObj}},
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
		t.Fatalf("LinkBytes(no GC) failed: %v", err)
	}

	gcBytes, err := linker.LinkBytes(linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: testSegObjName, Bytes: segObj}},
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
		t.Fatalf("LinkBytes(GC) failed: %v", err)
	}

	if len(gcBytes) >= len(noGCBytes) {
		t.Fatalf("expected GC binary (%dB) smaller than non-GC binary (%dB)", len(gcBytes), len(noGCBytes))
	}

	if bytes.Contains(gcBytes, bytes.Repeat([]byte{'X'}, 64)) {
		t.Fatal("expected dead .rodata payload to be stripped by --gc-sections")
	}

	binPath := filepath.Join(t.TempDir(), "gc_prog")

	linkAndRunGCBinary(t, segObj, binPath)
}

func linkAndRunGCBinary(t *testing.T, segObj []byte, binPath string) {
	t.Helper()

	linkErr := linker.LinkContext(t.Context(), linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: testSegObjName, Bytes: segObj}},
		ObjectPaths:     nil,
		OutputPath:      binPath,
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
	if linkErr != nil {
		t.Fatalf("LinkContext(GC) failed: %v", linkErr)
	}

	out, runErr := executil.Output(t.Context(), func() *exec.Cmd {
		// #nosec G204 -- binPath is inside t.TempDir().
		return exec.CommandContext(t.Context(), binPath)
	})
	if runErr != nil {
		t.Fatalf("run GC binary failed: %v", runErr)
	}

	if string(out) != "gc\n" {
		t.Fatalf("stdout = %q, want %q", string(out), "gc\n")
	}
}

func TestLinkWeakSymbolsPrecedence(t *testing.T) {
	t.Parallel()

	weakObj1 := buildWeakEntryObject(t, []byte{0xc3})
	weakObj2 := buildWeakEntryObject(t, []byte{0x90, 0xc3})

	_, weakErr := linker.LinkBytes(linker.Options{
		InMemoryObjects: []linker.NamedObject{
			{Name: "w1.o", Bytes: weakObj1},
			{Name: "w2.o", Bytes: weakObj2},
		},
		ObjectPaths:    nil,
		OutputPath:     "",
		EntrySymbol:    testEntrySymbol,
		GCSections:     false,
		PIE:            false,
		NoRELRO:        false,
		Strip:          linker.StripNone,
		SplitDebugPath: "",
		ExtraSections:  nil,
		DWARFBuilder:   nil,
		Report:         nil,
	})
	if weakErr != nil {
		t.Fatalf("expected weak-vs-weak link to succeed, got: %v", weakErr)
	}
}

func TestLinkRelocationOverflowRejected(t *testing.T) {
	t.Parallel()

	overflowObj, err := elf64.WriteObject(&elf64.Object{
		Text: []byte{0x00, 0x00, 0x00, 0x00, 0xc3}, Rodata: nil, Data: nil, BssSize: 0,
		TextAlign: 16, RodataAlign: 16, DataAlign: 16, BssAlign: 16,
		Symbols: []elf64.Symbol{
			{Name: testEntrySymbol, Section: elf64.SectionText, Offset: 0, Size: 5, Global: true, Weak: false, IsFunc: true},
		},
		Relocs: []elf64.Reloc{
			{Offset: 0, Symbol: testEntrySymbol, Type: elf64.RelocType32, Addend: 1 << 33},
		},
		RodataRelocs: nil, DataRelocs: nil,
	})
	if err != nil {
		t.Fatalf("WriteObject overflow failed: %v", err)
	}

	_, ovfErr := linker.LinkBytes(linker.Options{
		InMemoryObjects: []linker.NamedObject{{Name: "ovf.o", Bytes: overflowObj}},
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
	if !errors.Is(ovfErr, linker.ErrRelocationOverflow) {
		t.Fatalf("err = %v, want ErrRelocationOverflow", ovfErr)
	}
}

func buildWeakEntryObject(t *testing.T, code []byte) []byte {
	t.Helper()

	raw, err := elf64.WriteObject(&elf64.Object{
		Text: code, Rodata: nil, Data: nil, BssSize: 0,
		TextAlign: 16, RodataAlign: 16, DataAlign: 16, BssAlign: 16,
		Symbols: []elf64.Symbol{
			{
				Name: testEntrySymbol, Section: elf64.SectionText, Offset: 0,
				Size: uint64(len(code)), Global: false, Weak: true, IsFunc: true,
			},
		},
		Relocs: nil, RodataRelocs: nil, DataRelocs: nil,
	})
	if err != nil {
		t.Fatalf("WriteObject weak failed: %v", err)
	}

	return raw
}
