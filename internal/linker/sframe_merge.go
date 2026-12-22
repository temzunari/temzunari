package linker

import (
	"encoding/binary"
	"math"
)

const (
	sframeMagicV3        uint16 = 0xdee2
	sframeVersion3       uint8  = 3
	sframeHeaderSize     uint64 = 28
	sframeFDEIdxV3Size   uint64 = 16
	sframeFlagFP         uint8  = 0x02
	sframeFlagFDESorted  uint8  = 0x01
	sframeFlagFuncPCRel  uint8  = 0x04
	sframeFixedFPNeg16   byte   = 0xf0
	sframeFixedFPInvalid byte   = 0x00
)

type parsedSFrameSec struct {
	obj       *parsedObject
	secIdx    int
	sec       *inputSection
	flags     uint8
	abi       byte
	fixedFP   byte
	fixedRA   byte
	numFDEs   uint32
	numFREs   uint32
	fdeBytes  []byte
	freBytes  []byte
	fdeStart  uint64
}

func emptyParsedSFrameSec() parsedSFrameSec {
	return parsedSFrameSec{
		obj:      nil,
		secIdx:   0,
		sec:      nil,
		flags:    0,
		abi:      0,
		fixedFP:  0,
		fixedRA:  0,
		numFDEs:  0,
		numFREs:  0,
		fdeBytes: nil,
		freBytes: nil,
		fdeStart: 0,
	}
}

func tryParseSFrameV3Section(obj *parsedObject, secIdx int, sec *inputSection) (parsedSFrameSec, bool) {
	data := sec.data
	if uint64(len(data)) < sframeHeaderSize {
		return emptyParsedSFrameSec(), false
	}

	magic := binary.LittleEndian.Uint16(data[0:2])
	ver := data[2]
	auxLen := uint64(data[7])

	if magic != sframeMagicV3 || ver != sframeVersion3 {
		return emptyParsedSFrameSec(), false
	}

	hdrEnd := sframeHeaderSize + auxLen
	if hdrEnd > uint64(len(data)) {
		return emptyParsedSFrameSec(), false
	}

	numFDEs := binary.LittleEndian.Uint32(data[8:12])
	numFREs := binary.LittleEndian.Uint32(data[12:16])
	freLen := uint64(binary.LittleEndian.Uint32(data[16:20]))
	fdeOff := uint64(binary.LittleEndian.Uint32(data[20:24]))
	freOff := uint64(binary.LittleEndian.Uint32(data[24:28]))

	fdeStart := hdrEnd + fdeOff
	fdeBytesLen := uint64(numFDEs) * sframeFDEIdxV3Size
	freStart := hdrEnd + freOff

	if fdeStart+fdeBytesLen > uint64(len(data)) || freStart+freLen > uint64(len(data)) {
		return emptyParsedSFrameSec(), false
	}

	return parsedSFrameSec{
		obj:      obj,
		secIdx:   secIdx,
		sec:      sec,
		flags:    data[3],
		abi:      data[4],
		fixedFP:  data[5],
		fixedRA:  data[6],
		numFDEs:  numFDEs,
		numFREs:  numFREs,
		fdeBytes: data[fdeStart : fdeStart+fdeBytesLen],
		freBytes: data[freStart : freStart+freLen],
		fdeStart: fdeStart,
	}, true
}

// mergeObjectSFrameV3 combines one or more input SFrame V3 sections (such as per-function
// `.sframe.<sym>` fragments or multi-object `.sframe` sections) into a single valid SFrame V3
// section in `lay.rodata`, rebasing FRE offsets and remapping FDE relocations in place.
func mergeObjectSFrameV3(objects []*parsedObject, lay *linkLayout) bool {
	var parsed []parsedSFrameSec

	for _, obj := range objects {
		for secIdx := range obj.sections {
			sec := &obj.sections[secIdx]
			if sec.class != secClassSFrame || len(sec.data) == 0 {
				continue
			}

			item, ok := tryParseSFrameV3Section(obj, secIdx, sec)
			if !ok {
				return false
			}

			parsed = append(parsed, item)
		}
	}

	if len(parsed) == 0 {
		return false
	}

	merged, fdeBaseByPart := assembleMergedSFrameV3(parsed)

	lay.rodata = padToAlign(lay.rodata, lay.sframeAlign)
	lay.sframeOff = uint64(len(lay.rodata))
	lay.rodata = append(lay.rodata, merged...)
	lay.sframeSize = uint64(len(merged))
	lay.hasSFrame = lay.sframeSize > 0

	remapMergedSFrameRelocs(parsed, fdeBaseByPart, lay.sframeOff, lay.sframeSize)

	return true
}

func assembleMergedSFrameV3(parts []parsedSFrameSec) ([]byte, []uint64) {
	totalFDEs, totalFREs, totalFREL, allFP := sumSFrameParts(parts)
	fdes, fres, fdeBaseByPart := concatSFrameFDEsAndFREs(parts, totalFDEs, totalFREL)

	flags := sframeFlagFDESorted | sframeFlagFuncPCRel
	fixedFP := sframeFixedFPInvalid

	if allFP {
		flags |= sframeFlagFP
		fixedFP = sframeFixedFPNeg16
	}

	out := encodeSFrameV3Header(flags, parts[0].abi, fixedFP, parts[0].fixedRA, totalFDEs, totalFREs, fdes, fres)

	return out, fdeBaseByPart
}

func sumSFrameParts(parts []parsedSFrameSec) (uint64, uint64, int, bool) {
	var (
		totalFDEs uint64
		totalFREs uint64
		totalFREL int
	)

	allFP := true

	for _, part := range parts {
		totalFDEs += uint64(part.numFDEs)
		totalFREs += uint64(part.numFREs)
		totalFREL += len(part.freBytes)

		if part.flags&sframeFlagFP == 0 || part.fixedFP != sframeFixedFPNeg16 {
			allFP = false
		}
	}

	return totalFDEs, totalFREs, totalFREL, allFP
}

func concatSFrameFDEsAndFREs(parts []parsedSFrameSec, totalFDEs uint64, totalFREL int) ([]byte, []byte, []uint64) {
	fdes := make([]byte, 0, totalFDEs*sframeFDEIdxV3Size)
	fres := make([]byte, 0, totalFREL)
	fdeBaseByPart := make([]uint64, len(parts))

	var curFDEIdx uint64

	for idx, part := range parts {
		fdeBaseByPart[idx] = curFDEIdx
		freBase := clampU32FromInt(len(fres))

		for fdeIdx := range uint64(part.numFDEs) {
			off := fdeIdx * sframeFDEIdxV3Size
			startOff := binary.LittleEndian.Uint64(part.fdeBytes[off : off+8])
			funcSize := binary.LittleEndian.Uint32(part.fdeBytes[off+8 : off+12])
			origFREOff := binary.LittleEndian.Uint32(part.fdeBytes[off+12 : off+16])

			fdes = binary.LittleEndian.AppendUint64(fdes, startOff)
			fdes = binary.LittleEndian.AppendUint32(fdes, funcSize)
			fdes = binary.LittleEndian.AppendUint32(fdes, origFREOff+freBase)
		}

		fres = append(fres, part.freBytes...)
		curFDEIdx += uint64(part.numFDEs)
	}

	return fdes, fres, fdeBaseByPart
}

func encodeSFrameV3Header(
	flags uint8,
	abi, fixedFP, fixedRA byte,
	totalFDEs, totalFREs uint64,
	fdes, fres []byte,
) []byte {
	fdeLen := clampU32FromU64(uint64(len(fdes)))
	freLen := clampU32FromInt(len(fres))

	out := make([]byte, 0, int(sframeHeaderSize)+len(fdes)+len(fres))
	out = binary.LittleEndian.AppendUint16(out, sframeMagicV3)
	out = append(out, sframeVersion3, flags, abi, fixedFP, fixedRA, 0)
	out = binary.LittleEndian.AppendUint32(out, clampU32FromU64(totalFDEs))
	out = binary.LittleEndian.AppendUint32(out, clampU32FromU64(totalFREs))
	out = binary.LittleEndian.AppendUint32(out, freLen)
	out = binary.LittleEndian.AppendUint32(out, 0)
	out = binary.LittleEndian.AppendUint32(out, fdeLen)
	out = append(out, fdes...)
	out = append(out, fres...)

	return out
}

func remapMergedSFrameRelocs(
	parts []parsedSFrameSec,
	fdeBaseByPart []uint64,
	mergedOff, mergedSize uint64,
) {
	for idx, part := range parts {
		part.sec.outOff = mergedOff
		part.sec.size = mergedSize

		newFDEBaseOff := sframeHeaderSize + fdeBaseByPart[idx]*sframeFDEIdxV3Size

		for relIdx := range part.obj.relocs {
			rel := &part.obj.relocs[relIdx]
			if rel.targetSec != part.secIdx {
				continue
			}

			if rel.offset >= part.fdeStart {
				rel.offset = newFDEBaseOff + (rel.offset - part.fdeStart)
			}
		}
	}
}

func clampU32FromInt(val int) uint32 {
	if val <= 0 {
		return 0
	}

	return clampU32FromU64(uint64(val))
}

func clampU32FromU64(val uint64) uint32 {
	if val > math.MaxUint32 {
		return math.MaxUint32
	}

	return uint32(val)
}
