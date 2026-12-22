package x86_64

import (
	"encoding/binary"
	"math"
)

// Linux / GNU Binutils SFrame Version 3 format constants
// (https://sourceware.org/binutils/docs/sframe-spec.html, binutils 2.46 `include/sframe.h`).
const (
	sframeMagic                 uint16 = 0xdee2
	sframeVersion3              uint8  = 3
	sframeFlagFDESorted         uint8  = 0x01
	sframeFlagFramePointer      uint8  = 0x02
	sframeFlagFDEFuncStartPCRel uint8  = 0x04
	sframeABIAmd64Little        uint8  = 3
	sframeFixedFPOffNeg16       byte   = 0xf0 // -16 in two's complement
	sframeFixedFPOffInvalid     byte   = 0x00 // FP not at fixed offset
	sframeFixedRAOffNeg8        byte   = 0xf8 // -8 in two's complement
	sframeFRETypeAddr1          uint8  = 0x00 // 1-byte start address offset
	sframeFRETypeAddr2          uint8  = 0x01 // 2-byte start address offset
	sframeFRETypeAddr4          uint8  = 0x02 // 4-byte start address offset
	sframeFDETypeV3Regular      uint8  = 0x00
	sframeFREBaseRSP            uint8  = 0x01
	sframeFREBaseFP             uint8  = 0x00
	sframeFREOffSize1B          uint8  = 0x00
	sframeFREOffSize2B          uint8  = 0x01
	sframeFREOffSize4B          uint8  = 0x02
	sframeFREOffSizeShift       uint   = 5
	sframeFRECountShift         uint   = 1
	sframeFRECountMask          uint8  = 0x0f
	sframeFREBaseMask           uint8  = 0x01
	sframeFREPrologueCount      uint16 = 3
	sframeFREBaseOff8           uint64 = 8
	sframeFREBaseOff16          uint64 = 16
	sframeFDEIdxV3Size          uint32 = 16 // int64 start_offset + uint32 size + uint32 start_fre_off
	sframeHeaderFixedSize       uint32 = 28
	sframeMinPrologueBytes      uint64 = 8
	sframePushOffsetCET         uint64 = 5
	sframeMovOffsetCET          uint64 = 8
	sframePushOffsetStd         uint64 = 1
	sframeMovOffsetStd          uint64 = 4
)

// BuildSFrameV3 builds a Linux SFrame V3 `.sframe` unwind table covering all compiled
// x86-64 functions in textSyms so stack unwinders and `perf` can unwind without `.eh_frame`.
func BuildSFrameV3(machMod *MachModule, textSyms []TextSymbol) []byte {
	data, _ := BuildSFrameV3WithRelocs(machMod, textSyms)

	return data
}

// BuildSFrameV3WithRelocs builds a Linux SFrame V3 `.sframe` section alongside the
// 64-bit PC-relative relocations (`R_X86_64_PC64`) required for each FDE's
// `sfdi_func_start_offset` field.
func BuildSFrameV3WithRelocs(machMod *MachModule, textSyms []TextSymbol) ([]byte, []DataReloc) {
	if len(textSyms) == 0 {
		return nil, nil
	}

	funcByName := make(map[string]*MachFunc, len(machMod.Funcs))
	for _, machFn := range machMod.Funcs {
		funcByName[machFn.Name] = machFn
	}

	hasFPFuncs, allNonNakedFP := inspectSFrameFPMode(funcByName, textSyms)

	fdes := make([]byte, 0, len(textSyms)*int(sframeFDEIdxV3Size))
	relocs := make([]DataReloc, 0, len(textSyms))

	var (
		fres          []byte
		totalFRECount uint32
	)

	for idx, sym := range textSyms {
		machFn := funcByName[sym.Name]
		freSubsecOff := clampSFrameU32(len(fres))

		var freCount uint16

		fres, freCount = appendSFrameV3FuncAttrAndFREs(fres, machFn, sym.Size, machMod.EmitCET)
		totalFRECount += uint32(freCount)

		relocOff := uint64(sframeHeaderFixedSize) + uint64(idx)*uint64(sframeFDEIdxV3Size)
		relocs = append(relocs, DataReloc{
			Offset: relocOff,
			Symbol: sym.Name,
			Addend: 0,
		})

		fdes = appendSFrameFDEIdxV3(fdes, sym.Size, freSubsecOff)
	}

	flags := sframeFlagFDESorted | sframeFlagFDEFuncStartPCRel
	fixedFPOff := sframeFixedFPOffInvalid

	if hasFPFuncs && allNonNakedFP {
		flags |= sframeFlagFramePointer
		fixedFPOff = sframeFixedFPOffNeg16
	}

	out := assembleSFrameV3(flags, fixedFPOff, clampSFrameU32(len(textSyms)), totalFRECount, fdes, fres)

	return out, relocs
}

// BuildPerFuncSFrameV3 emits one standalone 1-FDE SFrame V3 fragment per function symbol
// so the linker's `--gc-sections` pass can discard unwind metadata for unreachable functions
// and merge surviving fragments into a single unified `.sframe` section.
func BuildPerFuncSFrameV3(machMod *MachModule, textSyms []TextSymbol) []FuncEhFrame {
	if len(textSyms) == 0 {
		return nil
	}

	funcByName := make(map[string]*MachFunc, len(machMod.Funcs))
	for _, machFn := range machMod.Funcs {
		funcByName[machFn.Name] = machFn
	}

	frags := make([]FuncEhFrame, 0, len(textSyms))

	for _, sym := range textSyms {
		machFn := funcByName[sym.Name]

		var fres []byte

		fres, freCount := appendSFrameV3FuncAttrAndFREs(fres, machFn, sym.Size, machMod.EmitCET)
		fdes := appendSFrameFDEIdxV3(nil, sym.Size, 0)

		flags := sframeFlagFDESorted | sframeFlagFDEFuncStartPCRel
		fixedFPOff := sframeFixedFPOffInvalid

		if machFn != nil && !machFn.Naked && !machFn.OmitFramePointer {
			flags |= sframeFlagFramePointer
			fixedFPOff = sframeFixedFPOffNeg16
		}

		fragBytes := assembleSFrameV3(flags, fixedFPOff, 1, uint32(freCount), fdes, fres)
		frags = append(frags, FuncEhFrame{
			Symbol: sym.Name,
			Bytes:  fragBytes,
			Reloc: DataReloc{
				Offset: uint64(sframeHeaderFixedSize),
				Symbol: sym.Name,
				Addend: 0,
			},
		})
	}

	return frags
}

func inspectSFrameFPMode(funcByName map[string]*MachFunc, textSyms []TextSymbol) (bool, bool) {
	hasNonNaked := false
	allNonNakedFP := true

	for _, sym := range textSyms {
		machFn := funcByName[sym.Name]
		if machFn == nil || machFn.Naked {
			continue
		}

		hasNonNaked = true

		if machFn.OmitFramePointer {
			allNonNakedFP = false
		}
	}

	return hasNonNaked, allNonNakedFP
}

func appendSFrameV3FuncAttrAndFREs(
	fres []byte,
	machFn *MachFunc,
	symSize uint64,
	emitCET bool,
) ([]byte, uint16) {
	if machFn != nil && !machFn.Naked {
		if machFn.OmitFramePointer {
			return appendSFrameRSPFuncAttrAndFREs(fres, machFn, symSize, emitCET)
		}

		if symSize >= sframeMinPrologueBytes {
			// SFrame V3 sframe_func_desc_attr_v3 (5 bytes): num_fres(2), info(1), info2(1), rep_size(1).
			fres = appendSFrameFDEAttrV3(fres, sframeFREPrologueCount, sframeFRETypeAddr1)
			fres = appendSFrameFPPrologueFREs(fres, emitCET)

			return fres, sframeFREPrologueCount
		}
	}

	// Single entry: CFA = RSP + 8.
	fres = appendSFrameFDEAttrV3(fres, 1, sframeFRETypeAddr1)
	fres = appendSFrameFRE(fres, sframeFRETypeAddr1, 0, sframeFREBaseRSP, sframeFREBaseOff8)

	return fres, 1
}

func appendSFrameRSPFuncAttrAndFREs(
	fres []byte,
	machFn *MachFunc,
	symSize uint64,
	emitCET bool,
) ([]byte, uint16) {
	steps := computeRSPPrologueCFASteps(machFn, emitCET)
	validSteps := steps[:0]
	maxPC := uint64(0)

	for _, step := range steps {
		if step.pcOffset > symSize {
			break
		}

		validSteps = append(validSteps, step)

		if step.pcOffset > maxPC {
			maxPC = step.pcOffset
		}
	}

	addrType := chooseSFrameFREAddrType(maxPC)
	freCount := clampSFrameU16(1 + len(validSteps))

	fres = appendSFrameFDEAttrV3(fres, freCount, addrType)
	fres = appendSFrameFRE(fres, addrType, 0, sframeFREBaseRSP, sframeFREBaseOff8)

	for _, step := range validSteps {
		fres = appendSFrameFRE(fres, addrType, step.pcOffset, sframeFREBaseRSP, step.cfaOffset)
	}

	return fres, freCount
}

func appendSFrameFDEAttrV3(fres []byte, freCount uint16, freAddrType uint8) []byte {
	fres = binary.LittleEndian.AppendUint16(fres, freCount)
	fres = append(fres, freAddrType, sframeFDETypeV3Regular, 0) // info, info2, rep_size

	return fres
}

func appendSFrameFPPrologueFREs(fres []byte, emitCET bool) []byte {
	pushOff := sframePushOffsetStd
	movOff := sframeMovOffsetStd

	if emitCET {
		pushOff = sframePushOffsetCET
		movOff = sframeMovOffsetCET
	}

	// Entry 0 at func+0: CFA = RSP + 8
	fres = appendSFrameFRE(fres, sframeFRETypeAddr1, 0, sframeFREBaseRSP, sframeFREBaseOff8)
	// Entry 1 after `push rbp`: CFA = RSP + 16
	fres = appendSFrameFRE(fres, sframeFRETypeAddr1, pushOff, sframeFREBaseRSP, sframeFREBaseOff16)
	// Entry 2 after `mov rbp, rsp`: CFA = RBP + 16
	fres = appendSFrameFRE(fres, sframeFRETypeAddr1, movOff, sframeFREBaseFP, sframeFREBaseOff16)

	return fres
}

func appendSFrameFRE(fres []byte, addrType uint8, pcOff uint64, baseReg uint8, cfaOff uint64) []byte {
	switch addrType {
	case sframeFRETypeAddr1:
		fres = append(fres, byte(min(pcOff, math.MaxUint8)))
	case sframeFRETypeAddr2:
		fres = binary.LittleEndian.AppendUint16(fres, uint16(min(pcOff, math.MaxUint16)))
	default:
		fres = binary.LittleEndian.AppendUint32(fres, ehU64ToU32(pcOff))
	}

	offSize := chooseSFrameFREOffSize(cfaOff)
	fres = append(fres, makeSFrameFREInfo(baseReg, offSize))

	switch offSize {
	case sframeFREOffSize1B:
		fres = append(fres, byte(min(cfaOff, math.MaxInt8)))
	case sframeFREOffSize2B:
		fres = binary.LittleEndian.AppendUint16(fres, uint16(min(cfaOff, math.MaxInt16)))
	default:
		fres = binary.LittleEndian.AppendUint32(fres, ehU64ToU32(cfaOff))
	}

	return fres
}

func chooseSFrameFREAddrType(maxPC uint64) uint8 {
	if maxPC <= math.MaxUint8 {
		return sframeFRETypeAddr1
	}

	if maxPC <= math.MaxUint16 {
		return sframeFRETypeAddr2
	}

	return sframeFRETypeAddr4
}

func chooseSFrameFREOffSize(cfaOff uint64) uint8 {
	if cfaOff <= math.MaxInt8 {
		return sframeFREOffSize1B
	}

	if cfaOff <= math.MaxInt16 {
		return sframeFREOffSize2B
	}

	return sframeFREOffSize4B
}

func makeSFrameFREInfo(baseReg, offSize uint8) uint8 {
	const singleOffsetCount uint8 = 1

	return (baseReg & sframeFREBaseMask) |
		((singleOffsetCount & sframeFRECountMask) << sframeFRECountShift) |
		(offSize << sframeFREOffSizeShift)
}

func appendSFrameFDEIdxV3(fdes []byte, size uint64, freSubsecOff uint32) []byte {
	// sframe_func_desc_idx_v3 (16 bytes):
	//   int64  sfdi_func_start_offset (0 here, relocated via R_X86_64_PC64)
	//   uint32 sfdi_func_size
	//   uint32 sfdi_func_start_fre_off
	fdes = binary.LittleEndian.AppendUint64(fdes, 0)
	fdes = binary.LittleEndian.AppendUint32(fdes, ehU64ToU32(size))
	fdes = binary.LittleEndian.AppendUint32(fdes, freSubsecOff)

	return fdes
}

func assembleSFrameV3(
	flags uint8,
	fixedFPOff byte,
	numFDEs, numFREs uint32,
	fdes, fres []byte,
) []byte {
	fdeLen := numFDEs * sframeFDEIdxV3Size
	freLen := clampSFrameU32(len(fres))

	out := make([]byte, 0, sframeHeaderFixedSize+fdeLen+freLen)
	// SFrame preamble (4 bytes): magic(2), version(1), flags(1).
	out = binary.LittleEndian.AppendUint16(out, sframeMagic)
	out = append(out, sframeVersion3, flags)
	// SFrame header body (24 bytes).
	out = append(out, sframeABIAmd64Little)
	out = append(out, fixedFPOff)
	out = append(out, sframeFixedRAOffNeg8)
	out = append(out, 0) // auxhdr_len
	out = binary.LittleEndian.AppendUint32(out, numFDEs)
	out = binary.LittleEndian.AppendUint32(out, numFREs)
	out = binary.LittleEndian.AppendUint32(out, freLen)
	out = binary.LittleEndian.AppendUint32(out, 0)      // fdeoff relative to header end
	out = binary.LittleEndian.AppendUint32(out, fdeLen) // freoff relative to header end
	out = append(out, fdes...)
	out = append(out, fres...)

	return out
}

func clampSFrameU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	if uint64(val) > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}

func clampSFrameU16(val int) uint16 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxUint16 {
		return math.MaxUint16
	}

	return uint16(val)
}
