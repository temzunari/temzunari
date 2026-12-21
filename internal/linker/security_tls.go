package linker

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
)

const (
	elfTypeDyn         = 3
	elfPtPhdr          = 6
	elfPtTLS           = 7
	elfPtGNURelro      = 0x6474e552
	elfPtGNUProperty   = 0x6474e553
	elfPtGNUSFrame     = 0x6474e554
	elfShtNote         = 7
	elfShfTLS          = 0x400
	relocRelative      = 8
	relocTPOFF32       = 23
	ntGNUPropertyType0 = 5
	gnuPropX86Feat1And = 0xc0000002
	cetNoteSize        = 32
	relaDynEntrySize   = 24
	elfNoteHeaderSize  = 12
	elfNoteAlignMask   = 7
	gnuPropHeaderSize  = 8
	gnuNoteNameSize    = 4
	gnuPropDescSize    = 16
	gnuPropDataSize    = 4
)

type relativeReloc struct {
	offset uint64 // virtual address (link-time) of 8-byte slot to patch
	addend uint64 // link-time target virtual address
}

// parseGNUPropertyCET extracts GNU_PROPERTY_X86_FEATURE_1_AND bits from a `.note.gnu.property` section.
func parseGNUPropertyCET(data []byte) (uint32, bool) {
	pos := 0
	for pos+elfNoteHeaderSize <= len(data) {
		nameSz := int(binary.LittleEndian.Uint32(data[pos : pos+4]))
		descSz := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		noteType := binary.LittleEndian.Uint32(data[pos+8 : pos+elfNoteHeaderSize])
		pos += elfNoteHeaderSize

		if nameSz < 0 || descSz < 0 || pos+nameSz > len(data) {
			break
		}

		name := data[pos : pos+nameSz]
		descStart := (pos + nameSz + elfNoteAlignMask) &^ elfNoteAlignMask

		if descStart+descSz > len(data) {
			break
		}

		desc := data[descStart : descStart+descSz]
		pos = (descStart + descSz + elfNoteAlignMask) &^ elfNoteAlignMask

		if noteType != ntGNUPropertyType0 || !bytes.Equal(name, []byte{'G', 'N', 'U', 0}) {
			continue
		}

		if feat, found := parseGNUPropertyDesc(desc); found {
			return feat, true
		}
	}

	return 0, false
}

func parseGNUPropertyDesc(desc []byte) (uint32, bool) {
	dpos := 0
	for dpos+gnuPropHeaderSize <= len(desc) {
		prType := binary.LittleEndian.Uint32(desc[dpos : dpos+4])
		prDataSz := int(binary.LittleEndian.Uint32(desc[dpos+4 : dpos+gnuPropHeaderSize]))
		dpos += gnuPropHeaderSize

		if prDataSz < 0 || dpos+prDataSz > len(desc) {
			break
		}

		if prType == gnuPropX86Feat1And && prDataSz >= gnuPropDataSize {
			return binary.LittleEndian.Uint32(desc[dpos : dpos+gnuPropDataSize]), true
		}

		dpos += (prDataSz + elfNoteAlignMask) &^ elfNoteAlignMask
	}

	return 0, false
}

// combineObjectCETProperties AND-combines GNU_PROPERTY_X86_FEATURE_1_AND across all input objects.
// If any object lacks CET property notes, the resulting feature bitmask is 0 (per Linux x86-64 ABI).
func combineObjectCETProperties(objects []*parsedObject) uint32 {
	if len(objects) == 0 {
		return 0
	}

	combined := ^uint32(0)

	for _, obj := range objects {
		if !obj.hasCETProp {
			return 0
		}

		combined &= obj.cetFeatureBits
	}

	return combined
}

func buildCETNotePayload(featureBits uint32) []byte {
	buf := make([]byte, cetNoteSize)
	binary.LittleEndian.PutUint32(buf[0:4], gnuNoteNameSize)
	binary.LittleEndian.PutUint32(buf[4:8], gnuPropDescSize)
	binary.LittleEndian.PutUint32(buf[8:12], ntGNUPropertyType0)
	copy(buf[12:16], []byte{'G', 'N', 'U', 0})
	binary.LittleEndian.PutUint32(buf[16:20], gnuPropX86Feat1And)
	binary.LittleEndian.PutUint32(buf[20:24], gnuPropDataSize)
	binary.LittleEndian.PutUint32(buf[24:28], featureBits)

	return buf
}

// promoteRelocatableRodataToRelro marks any `.rodata` section containing 64-bit absolute relocations
// (such as trait vtables) as `secClassRelro` so it is placed in the RELRO region and safely
// self-relocated in Static-PIE mode.
func promoteRelocatableRodataToRelro(objects []*parsedObject) {
	for _, obj := range objects {
		for _, rel := range obj.relocs {
			if rel.relType != reloc64 {
				continue
			}

			if rel.targetSec >= 0 && rel.targetSec < len(obj.sections) &&
				obj.sections[rel.targetSec].class == secClassRodata {
				obj.sections[rel.targetSec].class = secClassRelro
			}
		}
	}
}

func countPIE64Relocations(objects []*parsedObject, got gotLayout) int {
	count := len(got.keys)

	for _, obj := range objects {
		for _, rel := range obj.relocs {
			if rel.relType != reloc64 {
				continue
			}

			if rel.targetSec >= 0 && rel.targetSec < len(obj.sections) &&
				obj.sections[rel.targetSec].class != secClassIgnore {
				count++
			}
		}
	}

	return count
}

func writeRelaDynEntries(lay *linkLayout, entries []relativeReloc) error {
	if uint64(len(entries))*relaDynEntrySize > lay.relaDynSize {
		return fmt.Errorf("%w: .rela.dyn overflow", ErrInvalidObject)
	}

	for idx, ent := range entries {
		off := lay.relaDynOff + uint64(idx)*relaDynEntrySize
		binary.LittleEndian.PutUint64(lay.rodata[off:off+8], ent.offset)
		binary.LittleEndian.PutUint64(lay.rodata[off+8:off+16], relocRelative)
		binary.LittleEndian.PutUint64(lay.rodata[off+16:off+24], ent.addend)
	}

	return nil
}

func computeVariant2TPOffset(symTLSOff, tlsMemSz, tlsAlign uint64) (int64, error) {
	alignedSz, err := checkedAlignUpU64(tlsMemSz, max(tlsAlign, 1))
	if err != nil {
		return 0, err
	}

	if symTLSOff > alignedSz {
		return 0, fmt.Errorf(
			"%w: TLS symbol offset 0x%x exceeds TLS block size 0x%x",
			ErrRelocationOverflow, symTLSOff, alignedSz,
		)
	}

	delta := alignedSz - symTLSOff
	if delta > math.MaxInt32 {
		return 0, fmt.Errorf("%w: TLS TPOFF32 overflow (-0x%x)", ErrRelocationOverflow, delta)
	}

	return -int64(delta), nil
}
