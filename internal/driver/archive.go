package driver

import (
	"encoding/binary"
	"fmt"
	"strings"
)

const (
	arMagic          = "!<arch>\n"
	arHeaderSize     = 60
	arHeaderTrailer  = "`\n"
	arNameFieldWidth = 16
	arMtimeField     = "0           " // 12 bytes (deterministic epoch 0)
	arUIDField       = "0     "       // 6 bytes
	arGIDField       = "0     "       // 6 bytes
	arModeField      = "100644  "     // 8 bytes
	arSizeFieldWidth = 10
	arSymtabName     = "/"
	arUint32Bytes    = 4
)

// ArchiveMember represents a single ELF64 `.o` object placed inside a static `.a` archive.
type ArchiveMember struct {
	Name       string
	Bytes      []byte
	GlobalSyms []string
}

type archiveSymEntry struct {
	name      string
	memberIdx int
}

// BuildDeterministicArchive encodes members into a standard SVR4/GNU static archive (`!<arch>\n`)
// with a deterministic `/` symbol table, zero timestamps/UIDs/GIDs, and 2-byte member alignment.
func BuildDeterministicArchive(members []ArchiveMember) []byte {
	syms := collectArchiveSyms(members)
	symtabSize := computeArchiveSymtabSize(syms)
	memberOffsets, totalSize := computeArchiveMemberOffsets(members, symtabSize)

	out := make([]byte, 0, totalSize)
	out = append(out, arMagic...)

	if symtabSize > 0 {
		out = appendArchiveEntry(out, arSymtabName, encodeArchiveSymtab(syms, memberOffsets, symtabSize))
	}

	for _, member := range members {
		name := sanitizeArchiveMemberName(member.Name)
		out = appendArchiveEntry(out, name, member.Bytes)
	}

	return out
}

func collectArchiveSyms(members []ArchiveMember) []archiveSymEntry {
	var syms []archiveSymEntry

	for idx, member := range members {
		for _, symName := range member.GlobalSyms {
			if symName == "" {
				continue
			}

			syms = append(syms, archiveSymEntry{name: symName, memberIdx: idx})
		}
	}

	return syms
}

func computeArchiveSymtabSize(syms []archiveSymEntry) int {
	if len(syms) == 0 {
		return 0
	}

	size := arUint32Bytes + len(syms)*arUint32Bytes
	for _, sym := range syms {
		size += len(sym.name) + 1
	}

	return size
}

func computeArchiveMemberOffsets(members []ArchiveMember, symtabSize int) ([]uint32, int) {
	curOff := len(arMagic)
	if symtabSize > 0 {
		curOff += arHeaderSize + symtabSize
		if curOff%2 != 0 {
			curOff++
		}
	}

	memberOffsets := make([]uint32, len(members))
	for idx, member := range members {
		memberOffsets[idx] = clampArchU32(curOff)
		curOff += arHeaderSize + len(member.Bytes)

		if curOff%2 != 0 {
			curOff++
		}
	}

	return memberOffsets, curOff
}

func encodeArchiveSymtab(syms []archiveSymEntry, memberOffsets []uint32, symtabSize int) []byte {
	symBuf := make([]byte, 0, symtabSize)
	symBuf = binary.BigEndian.AppendUint32(symBuf, clampArchU32(len(syms)))

	for _, sym := range syms {
		symBuf = binary.BigEndian.AppendUint32(symBuf, memberOffsets[sym.memberIdx])
	}

	for _, sym := range syms {
		symBuf = append(symBuf, sym.name...)
		symBuf = append(symBuf, 0)
	}

	return symBuf
}

func appendArchiveEntry(dst []byte, name string, payload []byte) []byte {
	hdr := formatArchiveHeader(name, len(payload))
	dst = append(dst, hdr...)
	dst = append(dst, payload...)

	if len(dst)%2 != 0 {
		dst = append(dst, '\n')
	}

	return dst
}

func formatArchiveHeader(name string, size int) string {
	var hdr strings.Builder

	hdr.Grow(arHeaderSize)
	fmt.Fprintf(&hdr, "%-*s", arNameFieldWidth, name)
	hdr.WriteString(arMtimeField)
	hdr.WriteString(arUIDField)
	hdr.WriteString(arGIDField)
	hdr.WriteString(arModeField)
	fmt.Fprintf(&hdr, "%-*d", arSizeFieldWidth, size)
	hdr.WriteString(arHeaderTrailer)

	return hdr.String()
}

func sanitizeArchiveMemberName(raw string) string {
	base := raw
	if slash := strings.LastIndexByte(base, '/'); slash >= 0 {
		base = base[slash+1:]
	}

	if base == "" {
		base = "module.o"
	}

	const maxBase = arNameFieldWidth - 1
	if len(base) > maxBase {
		base = base[:maxBase]
	}

	return base + "/"
}

func clampArchU32(val int) uint32 {
	if val <= 0 {
		return 0
	}

	const maxU32 = uint64(^uint32(0))
	if uint64(val) > maxU32 {
		return ^uint32(0)
	}

	return uint32(val)
}
