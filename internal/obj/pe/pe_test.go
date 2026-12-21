package pe_test

import (
	"bytes"
	"debug/pe"
	"errors"
	"testing"

	objpe "github.com/temzunari/temzunari/internal/obj/pe"
)

func TestWriteExecutableEmptyTextReturnsError(t *testing.T) {
	t.Parallel()

	_, err := objpe.WriteExecutable(objpe.Image{
		Subsystem:   objpe.SubsystemWindowsCUI,
		EntryOffset: 0,
		Text:        nil,
		Rdata:       nil,
		Data:        nil,
	})
	if !errors.Is(err, objpe.ErrEmptyText) {
		t.Fatalf("WriteExecutable(empty) err = %v, want ErrEmptyText", err)
	}
}

func TestWriteExecutableValidPE32PlusImages(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		subsys        uint16
		wantSubsys    uint16
		wantImageBase uint64
		rdata         []byte
		data          []byte
	}{
		{
			name:          "windows_cui_all_sections",
			subsys:        objpe.SubsystemWindowsCUI,
			wantSubsys:    objpe.SubsystemWindowsCUI,
			wantImageBase: 0x0000000140000000,
			rdata:         []byte("hello\x00"),
			data:          []byte{1, 2, 3, 4},
		},
		{
			name:          "uefi_default_subsys",
			subsys:        0,
			wantSubsys:    objpe.SubsystemEFIApplication,
			wantImageBase: 0x0000000000400000,
			rdata:         nil,
			data:          nil,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			verifyPEImage(t, testCase.subsys, testCase.wantSubsys, testCase.wantImageBase, testCase.rdata, testCase.data)
		})
	}
}

func verifyPEImage(
	t *testing.T,
	subsys, wantSubsys uint16,
	wantImageBase uint64,
	rdata, data []byte,
) {
	t.Helper()

	text := []byte{0x48, 0x31, 0xc0, 0xc3} // xor rax, rax; ret

	raw, err := objpe.WriteExecutable(objpe.Image{
		Subsystem:   subsys,
		EntryOffset: 0,
		Text:        text,
		Rdata:       rdata,
		Data:        data,
	})
	if err != nil {
		t.Fatalf("WriteExecutable failed: %v", err)
	}

	peFile, err := pe.NewFile(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("debug/pe.NewFile failed: %v", err)
	}

	defer func() {
		closeErr := peFile.Close()
		if closeErr != nil {
			t.Errorf("close peFile: %v", closeErr)
		}
	}()

	if peFile.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		t.Fatalf("Machine = %#x, want AMD64", peFile.Machine)
	}

	opt, ok := peFile.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		t.Fatalf("expected OptionalHeader64, got %T", peFile.OptionalHeader)
	}

	if opt.Subsystem != wantSubsys || opt.ImageBase != wantImageBase {
		t.Fatalf("subsys=%d imageBase=%#x, want subsys=%d imageBase=%#x",
			opt.Subsystem, opt.ImageBase, wantSubsys, wantImageBase)
	}

	verifyPETextSection(t, peFile, text)
}

func verifyPETextSection(t *testing.T, peFile *pe.File, wantText []byte) {
	t.Helper()

	textSec := peFile.Section(".text")
	if textSec == nil {
		t.Fatal("missing .text section")
	}

	gotText, err := textSec.Data()
	if err != nil || !bytes.HasPrefix(gotText, wantText) {
		t.Fatalf(".text payload mismatch: err=%v got=%x", err, gotText)
	}
}
