// Package macho implements a zero-dependency Pure Go Mach-O 64-bit relocatable object
// writer targeting `aarch64-macos` (Apple Silicon arm64).
package macho

import (
	"encoding/binary"
	"math"
)

const (
	mhMagic64      uint32 = 0xFEEDFACF
	cpuTypeARM64   uint32 = 0x0100000C // CPU_TYPE_ARM | CPU_ARCH_ABI64
	cpuSubARM64All uint32 = 0
	mhObject       uint32 = 1

	lcSegment64 uint32 = 0x19
	lcSymtab    uint32 = 0x02

	machHeader64Size = 32
	segmentCmd64Size = 72
	section64Size    = 80
	symtabCmdSize    = 24
	nlist64Size      = 16

	machLoadCmdCount   uint32 = 2
	textSectionCount   uint32 = 1
	textAndConstCount  uint32 = 2
	textSectionAlign   uint32 = 16
	rodataSectionAlign uint32 = 8
	textAlignLog2      uint32 = 2 // 2^2 = 4
	rodataAlignLog2    uint32 = 3 // 2^3 = 8

	vmProtRead  uint32 = 1
	vmProtWrite uint32 = 2
	vmProtExec  uint32 = 4

	secAttrPureInstructions uint32 = 0x80000000
	secAttrSomeInstructions uint32 = 0x00000400

	nSect uint8 = 0x0e
	nExt  uint8 = 0x01
)

// Symbol describes a single symbol defined in a Mach-O 64-bit object.
type Symbol struct {
	Name    string
	Section uint8 // 1-based section index (1 = __text, 2 = __const)
	Offset  uint64
	Global  bool
}

// Object holds raw ARM64 code and read-only data for Mach-O 64-bit emission.
type Object struct {
	Text    []byte
	Rodata  []byte
	Symbols []Symbol
}

type machoLayout struct {
	numSecs    uint32
	segCmdSize uint32
	sizeOfCmds uint32
	textOff    uint32
	rodataOff  uint32
	symOff     uint32
	strOff     uint32
	totalSize  uint32
}

// WriteObject serializes obj into a valid 64-bit Mach-O relocatable object (`MH_OBJECT`).
func WriteObject(obj Object) []byte {
	strtab, symNameOffs := buildMachOStrtab(obj.Symbols)
	lay := computeMachOLayout(obj, len(strtab))
	out := make([]byte, lay.totalSize)

	writeMachOHeaderAndSegment(out, obj, lay)
	writeMachOSymtabCmd(out, lay, len(obj.Symbols), len(strtab))
	writeMachOPayloads(out, obj, lay, symNameOffs, strtab)

	return out
}

func buildMachOStrtab(symbols []Symbol) ([]byte, []uint32) {
	// Leading NUL byte per Mach-O string table convention.
	strtab := []byte{0}
	symNameOffs := make([]uint32, len(symbols))

	for idx, sym := range symbols {
		symNameOffs[idx] = lenToU32(len(strtab))
		// Mach-O C/ABI symbols carry a leading underscore.
		strtab = append(strtab, '_')
		strtab = append(strtab, sym.Name...)
		strtab = append(strtab, 0)
	}

	return strtab, symNameOffs
}

func computeMachOLayout(obj Object, strtabLen int) machoLayout {
	numSecs := textSectionCount
	if len(obj.Rodata) > 0 {
		numSecs = textAndConstCount
	}

	segCmdSize := uint32(segmentCmd64Size) + numSecs*section64Size
	sizeOfCmds := segCmdSize + symtabCmdSize
	headerAndCmds := uint32(machHeader64Size) + sizeOfCmds

	textOff := alignU32(headerAndCmds, textSectionAlign)
	rodataOff := alignU32(textOff+lenToU32(len(obj.Text)), rodataSectionAlign)
	symOff := alignU32(rodataOff+lenToU32(len(obj.Rodata)), rodataSectionAlign)
	strOff := symOff + lenToU32(len(obj.Symbols))*nlist64Size
	totalSize := strOff + lenToU32(strtabLen)

	return machoLayout{
		numSecs:    numSecs,
		segCmdSize: segCmdSize,
		sizeOfCmds: sizeOfCmds,
		textOff:    textOff,
		rodataOff:  rodataOff,
		symOff:     symOff,
		strOff:     strOff,
		totalSize:  totalSize,
	}
}

func writeMachOHeaderAndSegment(out []byte, obj Object, lay machoLayout) {
	// 1. mach_header_64 (32 bytes).
	binary.LittleEndian.PutUint32(out[0:4], mhMagic64)
	binary.LittleEndian.PutUint32(out[4:8], cpuTypeARM64)
	binary.LittleEndian.PutUint32(out[8:12], cpuSubARM64All)
	binary.LittleEndian.PutUint32(out[12:16], mhObject)
	binary.LittleEndian.PutUint32(out[16:20], machLoadCmdCount) // LC_SEGMENT_64 + LC_SYMTAB
	binary.LittleEndian.PutUint32(out[20:24], lay.sizeOfCmds)

	// 2. LC_SEGMENT_64.
	segOff := machHeader64Size
	fileSz := (lay.rodataOff + lenToU32(len(obj.Rodata))) - lay.textOff
	fullProt := vmProtRead | vmProtWrite | vmProtExec

	binary.LittleEndian.PutUint32(out[segOff+0:segOff+4], lcSegment64)
	binary.LittleEndian.PutUint32(out[segOff+4:segOff+8], lay.segCmdSize)
	binary.LittleEndian.PutUint64(out[segOff+32:segOff+40], uint64(fileSz)) // vmsize
	binary.LittleEndian.PutUint64(out[segOff+40:segOff+48], uint64(lay.textOff))
	binary.LittleEndian.PutUint64(out[segOff+48:segOff+56], uint64(fileSz))
	binary.LittleEndian.PutUint32(out[segOff+56:segOff+60], fullProt)
	binary.LittleEndian.PutUint32(out[segOff+60:segOff+64], fullProt)
	binary.LittleEndian.PutUint32(out[segOff+64:segOff+68], lay.numSecs)

	// Section 1: __TEXT,__text.
	textSec := out[segOff+segmentCmd64Size : segOff+segmentCmd64Size+section64Size]
	copy(textSec[0:16], "__text")
	copy(textSec[16:32], "__TEXT")
	binary.LittleEndian.PutUint64(textSec[32:40], 0) // addr
	binary.LittleEndian.PutUint64(textSec[40:48], uint64(len(obj.Text)))
	binary.LittleEndian.PutUint32(textSec[48:52], lay.textOff)
	binary.LittleEndian.PutUint32(textSec[52:56], textAlignLog2)
	binary.LittleEndian.PutUint32(textSec[64:68], secAttrPureInstructions|secAttrSomeInstructions)

	if lay.numSecs == textAndConstCount {
		constSec := out[segOff+segmentCmd64Size+section64Size : segOff+segmentCmd64Size+2*section64Size]
		copy(constSec[0:16], "__const")
		copy(constSec[16:32], "__TEXT")
		binary.LittleEndian.PutUint64(constSec[32:40], uint64(lay.rodataOff-lay.textOff))
		binary.LittleEndian.PutUint64(constSec[40:48], uint64(len(obj.Rodata)))
		binary.LittleEndian.PutUint32(constSec[48:52], lay.rodataOff)
		binary.LittleEndian.PutUint32(constSec[52:56], rodataAlignLog2)
	}
}

func writeMachOSymtabCmd(out []byte, lay machoLayout, symCount, strtabLen int) {
	symCmdOff := machHeader64Size + int(lay.segCmdSize)
	binary.LittleEndian.PutUint32(out[symCmdOff+0:symCmdOff+4], lcSymtab)
	binary.LittleEndian.PutUint32(out[symCmdOff+4:symCmdOff+8], symtabCmdSize)
	binary.LittleEndian.PutUint32(out[symCmdOff+8:symCmdOff+12], lay.symOff)
	binary.LittleEndian.PutUint32(out[symCmdOff+12:symCmdOff+16], lenToU32(symCount))
	binary.LittleEndian.PutUint32(out[symCmdOff+16:symCmdOff+20], lay.strOff)
	binary.LittleEndian.PutUint32(out[symCmdOff+20:symCmdOff+24], lenToU32(strtabLen))
}

func writeMachOPayloads(out []byte, obj Object, lay machoLayout, symNameOffs []uint32, strtab []byte) {
	copy(out[lay.textOff:], obj.Text)

	if len(obj.Rodata) > 0 {
		copy(out[lay.rodataOff:], obj.Rodata)
	}

	for idx, sym := range obj.Symbols {
		off := int(lay.symOff) + idx*nlist64Size
		binary.LittleEndian.PutUint32(out[off+0:off+4], symNameOffs[idx])

		nType := nSect
		if sym.Global {
			nType |= nExt
		}

		out[off+4] = nType
		out[off+5] = max(sym.Section, 1)
		binary.LittleEndian.PutUint64(out[off+8:off+16], sym.Offset)
	}

	copy(out[lay.strOff:], strtab)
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
