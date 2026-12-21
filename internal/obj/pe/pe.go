// Package pe implements a zero-dependency Pure Go PE32+ (64-bit Portable Executable)
// writer for `x86_64-uefi` (EFI application) and `x86_64-windows` targets.
package pe

import (
	"encoding/binary"
	"errors"
	"math"
)

const (
	dosHeaderSize   = 0x80
	peSignatureSize = 4
	coffHeaderSize  = 20
	optHeaderSize   = 240
	secHeaderSize   = 40

	machineAMD64       uint16 = 0x8664
	optMagicPE32Plus   uint16 = 0x020b
	sectionAlignment   uint32 = 0x1000
	fileAlignment      uint32 = 0x200
	defaultImageBase   uint64 = 0x0000000140000000
	uefiImageBase      uint64 = 0x0000000000400000
	numDataDirectories uint32 = 16

	peOSMajorVersion     uint16 = 6
	peSubsysMajorVersion uint16 = 6
	defaultStackReserve  uint64 = 0x100000
	defaultStackCommit   uint64 = 0x1000
	defaultHeapReserve   uint64 = 0x100000
	defaultHeapCommit    uint64 = 0x1000

	// SubsystemWindowsCUI selects a Windows Console application (subsystem 3).
	SubsystemWindowsCUI uint16 = 3
	// SubsystemEFIApplication selects a UEFI application (subsystem 10).
	SubsystemEFIApplication uint16 = 10

	charExecutableImage uint16 = 0x0002
	charLargeAddrAware  uint16 = 0x0020

	secCntCode     uint32 = 0x00000020
	secCntInitData uint32 = 0x00000040
	secMemExecute  uint32 = 0x20000000
	secMemRead     uint32 = 0x40000000
	secMemWrite    uint32 = 0x80000000
)

// ErrEmptyText indicates a PE image was requested without executable code.
var ErrEmptyText = errors.New("pe: text section must not be empty")

// Image describes a minimal PE32+ executable image.
type Image struct {
	Subsystem   uint16
	EntryOffset uint32 // Offset of entry point within Text
	Text        []byte
	Rdata       []byte
	Data        []byte
}

type secSpec struct {
	name  [8]byte
	data  []byte
	chars uint32
	rva   uint32
	raw   uint32
	rawSz uint32
	virt  uint32
}

type peLayout struct {
	subsys        uint16
	imageBase     uint64
	sizeOfHeaders uint32
	sizeOfImage   uint32
	totalRawSize  uint32
}

// WriteExecutable serializes img into a valid PE32+ binary image.
func WriteExecutable(img Image) ([]byte, error) {
	if len(img.Text) == 0 {
		return nil, ErrEmptyText
	}

	secs := collectSections(img)
	lay := computePELayout(img, secs)
	out := make([]byte, lay.totalRawSize)

	writePEHeaders(out, img, lay, secs)
	writePESections(out, secs)

	return out, nil
}

func collectSections(img Image) []secSpec {
	secs := []secSpec{
		{
			name:  [8]byte{'.', 't', 'e', 'x', 't', 0, 0, 0},
			data:  img.Text,
			chars: secCntCode | secMemExecute | secMemRead,
			rva:   0,
			raw:   0,
			rawSz: 0,
			virt:  0,
		},
	}

	if len(img.Rdata) > 0 {
		secs = append(secs, secSpec{
			name:  [8]byte{'.', 'r', 'd', 'a', 't', 'a', 0, 0},
			data:  img.Rdata,
			chars: secCntInitData | secMemRead,
			rva:   0,
			raw:   0,
			rawSz: 0,
			virt:  0,
		})
	}

	if len(img.Data) > 0 {
		secs = append(secs, secSpec{
			name:  [8]byte{'.', 'd', 'a', 't', 'a', 0, 0, 0},
			data:  img.Data,
			chars: secCntInitData | secMemRead | secMemWrite,
			rva:   0,
			raw:   0,
			rawSz: 0,
			virt:  0,
		})
	}

	return secs
}

func computePELayout(img Image, secs []secSpec) peLayout {
	subsys := img.Subsystem
	if subsys == 0 {
		subsys = SubsystemEFIApplication
	}

	imageBase := defaultImageBase
	if subsys == SubsystemEFIApplication {
		imageBase = uefiImageBase
	}

	headersEnd := lenToU32(dosHeaderSize + peSignatureSize + coffHeaderSize + optHeaderSize + len(secs)*secHeaderSize)
	sizeOfHeaders := alignU32(headersEnd, fileAlignment)

	curRVA := alignU32(sizeOfHeaders, sectionAlignment)
	curRaw := sizeOfHeaders

	for idx := range secs {
		secs[idx].rva = curRVA
		secs[idx].raw = curRaw
		secs[idx].virt = lenToU32(len(secs[idx].data))
		secs[idx].rawSz = alignU32(secs[idx].virt, fileAlignment)
		curRVA = alignU32(curRVA+max(secs[idx].virt, 1), sectionAlignment)
		curRaw += secs[idx].rawSz
	}

	return peLayout{
		subsys:        subsys,
		imageBase:     imageBase,
		sizeOfHeaders: sizeOfHeaders,
		sizeOfImage:   curRVA,
		totalRawSize:  curRaw,
	}
}

func writePEHeaders(out []byte, img Image, lay peLayout, secs []secSpec) {
	// 1. Minimal DOS header with e_lfanew = dosHeaderSize.
	out[0] = 'M'
	out[1] = 'Z'
	binary.LittleEndian.PutUint32(out[0x3c:0x40], dosHeaderSize)

	// 2. PE\0\0 signature.
	peOff := dosHeaderSize
	copy(out[peOff:peOff+4], []byte{'P', 'E', 0, 0})

	// 3. COFF File Header (20 bytes).
	coffOff := peOff + peSignatureSize
	binary.LittleEndian.PutUint16(out[coffOff+0:coffOff+2], machineAMD64)
	binary.LittleEndian.PutUint16(out[coffOff+2:coffOff+4], lenToU16(len(secs)))
	binary.LittleEndian.PutUint16(out[coffOff+16:coffOff+18], optHeaderSize)
	binary.LittleEndian.PutUint16(out[coffOff+18:coffOff+20], charExecutableImage|charLargeAddrAware)

	// 4. PE32+ Optional Header (240 bytes).
	optOff := coffOff + coffHeaderSize
	binary.LittleEndian.PutUint16(out[optOff+0:optOff+2], optMagicPE32Plus)
	binary.LittleEndian.PutUint32(out[optOff+4:optOff+8], secs[0].rawSz)                 // SizeOfCode
	binary.LittleEndian.PutUint32(out[optOff+16:optOff+20], secs[0].rva+img.EntryOffset) // AddressOfEntryPoint
	binary.LittleEndian.PutUint32(out[optOff+20:optOff+24], secs[0].rva)                 // BaseOfCode
	binary.LittleEndian.PutUint64(out[optOff+24:optOff+32], lay.imageBase)
	binary.LittleEndian.PutUint32(out[optOff+32:optOff+36], sectionAlignment)
	binary.LittleEndian.PutUint32(out[optOff+36:optOff+40], fileAlignment)
	binary.LittleEndian.PutUint16(out[optOff+40:optOff+42], peOSMajorVersion)
	binary.LittleEndian.PutUint16(out[optOff+48:optOff+50], peSubsysMajorVersion)
	binary.LittleEndian.PutUint32(out[optOff+56:optOff+60], lay.sizeOfImage)
	binary.LittleEndian.PutUint32(out[optOff+60:optOff+64], lay.sizeOfHeaders)
	binary.LittleEndian.PutUint16(out[optOff+68:optOff+70], lay.subsys)
	binary.LittleEndian.PutUint64(out[optOff+72:optOff+80], defaultStackReserve)
	binary.LittleEndian.PutUint64(out[optOff+80:optOff+88], defaultStackCommit)
	binary.LittleEndian.PutUint64(out[optOff+88:optOff+96], defaultHeapReserve)
	binary.LittleEndian.PutUint64(out[optOff+96:optOff+104], defaultHeapCommit)
	binary.LittleEndian.PutUint32(out[optOff+108:optOff+112], numDataDirectories)
}

func writePESections(out []byte, secs []secSpec) {
	secOff := dosHeaderSize + peSignatureSize + coffHeaderSize + optHeaderSize

	for idx, sec := range secs {
		secHdr := out[secOff+idx*secHeaderSize : secOff+(idx+1)*secHeaderSize]
		copy(secHdr[0:8], sec.name[:])
		binary.LittleEndian.PutUint32(secHdr[8:12], sec.virt)
		binary.LittleEndian.PutUint32(secHdr[12:16], sec.rva)
		binary.LittleEndian.PutUint32(secHdr[16:20], sec.rawSz)
		binary.LittleEndian.PutUint32(secHdr[20:24], sec.raw)
		binary.LittleEndian.PutUint32(secHdr[36:40], sec.chars)
		copy(out[sec.raw:sec.raw+sec.virt], sec.data)
	}
}

func lenToU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func lenToU16(val int) uint16 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxUint16 {
		return math.MaxUint16
	}

	return uint16(val)
}

func alignU32(val, align uint32) uint32 {
	if align <= 1 {
		return val
	}

	rem := val % align
	if rem == 0 {
		return val
	}

	return val + (align - rem)
}
