package linker

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"
)

const (
	arMagic       = "!<arch>\n"
	arHeaderSize  = 60
	arEndMagic    = "`\n"
	arSym32Stride = 4
	arSym64Stride = 8
)

type archiveMember struct {
	name   string
	offset uint64
	data   []byte
	loaded bool
}

type parsedArchive struct {
	path    string
	members []*archiveMember
	byOff   map[uint64]*archiveMember
	symMap  map[string][]*archiveMember
}

type archiveRawTables struct {
	symtab32 []byte
	symtab64 []byte
	strtab   []byte
}

func isStaticArchive(raw []byte) bool {
	return len(raw) >= len(arMagic) && string(raw[:len(arMagic)]) == arMagic
}

func parseStaticArchive(path string, raw []byte) (*parsedArchive, error) {
	if !isStaticArchive(raw) {
		return nil, fmt.Errorf("%w: %s invalid archive magic", ErrInvalidObject, path)
	}

	arch := &parsedArchive{
		path:    path,
		members: nil,
		byOff:   make(map[uint64]*archiveMember),
		symMap:  make(map[string][]*archiveMember),
	}

	tables, err := readArchiveMembers(arch, path, raw)
	if err != nil {
		return nil, err
	}

	err = populateArchiveSymtab(arch, tables)
	if err != nil {
		return nil, err
	}

	return arch, nil
}

func readArchiveMembers(arch *parsedArchive, path string, raw []byte) (archiveRawTables, error) {
	var tables archiveRawTables

	pos := uint64(len(arMagic))
	total := uint64(len(raw))

	for pos+arHeaderSize <= total {
		rawName, memberData, nextPos, err := parseArchiveMemberAt(path, raw, pos, total)
		if err != nil {
			return archiveRawTables{}, err
		}

		switch rawName {
		case "/":
			tables.symtab32 = memberData
		case "/SYM64/":
			tables.symtab64 = memberData
		case "//":
			tables.strtab = memberData
		default:
			memberName := resolveArchiveMemberName(rawName, tables.strtab)
			member := &archiveMember{
				name:   fmt.Sprintf("%s(%s)", path, memberName),
				offset: pos,
				data:   memberData,
				loaded: false,
			}
			arch.members = append(arch.members, member)
			arch.byOff[pos] = member
		}

		pos = nextPos
	}

	return tables, nil
}

func parseArchiveMemberAt(path string, raw []byte, pos, total uint64) (string, []byte, uint64, error) {
	hdr := raw[pos : pos+arHeaderSize]
	if string(hdr[58:60]) != arEndMagic {
		return "", nil, 0, fmt.Errorf("%w: %s invalid archive member header at 0x%x", ErrInvalidObject, path, pos)
	}

	rawName := strings.TrimRight(string(hdr[0:16]), " ")
	sizeStr := strings.TrimSpace(string(hdr[48:58]))

	size, err := strconv.ParseUint(sizeStr, 10, 64)
	if err != nil {
		return "", nil, 0, fmt.Errorf("%w: %s invalid member size %q: %w", ErrInvalidObject, path, sizeStr, err)
	}

	dataStart := pos + arHeaderSize
	if dataStart > total || size > total-dataStart {
		return "", nil, 0, fmt.Errorf("%w: %s truncated member at 0x%x", ErrInvalidObject, path, pos)
	}

	memberData := raw[dataStart : dataStart+size]

	nextPos := dataStart + size
	if nextPos%2 != 0 {
		nextPos++
	}

	return rawName, memberData, nextPos, nil
}

func populateArchiveSymtab(arch *parsedArchive, tables archiveRawTables) error {
	switch {
	case len(tables.symtab64) > 0:
		parseArchiveSymtab64(arch, tables.symtab64)

		return nil
	case len(tables.symtab32) > 0:
		parseArchiveSymtab32(arch, tables.symtab32)

		return nil
	default:
		// Fallback: index member symbol tables directly if archive has no `/` index.
		return indexArchiveMembersFallback(arch)
	}
}

func resolveArchiveMemberName(rawName string, strtab []byte) string {
	if strings.HasPrefix(rawName, "/") && len(rawName) > 1 {
		off, err := strconv.ParseUint(strings.TrimSuffix(rawName[1:], "/"), 10, 64)
		if err == nil && off < uint64(len(strtab)) {
			rest := strtab[off:]
			if idx := bytes.IndexAny(rest, "/\n\x00"); idx >= 0 {
				return string(rest[:idx])
			}

			return string(rest)
		}
	}

	return strings.TrimSuffix(rawName, "/")
}

func parseArchiveSymtab32(arch *parsedArchive, data []byte) {
	if len(data) < arSym32Stride {
		return
	}

	count := int(binary.BigEndian.Uint32(data[0:arSym32Stride]))
	offTableEnd := arSym32Stride + count*arSym32Stride

	if offTableEnd > len(data) {
		return
	}

	strPos := offTableEnd

	for idx := range count {
		entryStart := arSym32Stride + idx*arSym32Stride
		memberOff := uint64(binary.BigEndian.Uint32(data[entryStart : entryStart+arSym32Stride]))
		symName, nextPos := readNullTermString(data, strPos)
		strPos = nextPos

		if member, ok := arch.byOff[memberOff]; ok && symName != "" {
			arch.symMap[symName] = append(arch.symMap[symName], member)
		}
	}
}

func parseArchiveSymtab64(arch *parsedArchive, data []byte) {
	if len(data) < arSym64Stride {
		return
	}

	countU64 := binary.BigEndian.Uint64(data[0:arSym64Stride])

	avail := len(data) - arSym64Stride
	if avail < 0 {
		return
	}

	maxCount := uint64(avail) / arSym64Stride

	if countU64 > maxCount || countU64 > math.MaxInt {
		return
	}

	count := int(countU64)
	offTableEnd := arSym64Stride + count*arSym64Stride

	if offTableEnd > len(data) {
		return
	}

	strPos := offTableEnd

	for idx := range count {
		entryStart := arSym64Stride + idx*arSym64Stride
		memberOff := binary.BigEndian.Uint64(data[entryStart : entryStart+arSym64Stride])
		symName, nextPos := readNullTermString(data, strPos)
		strPos = nextPos

		if member, ok := arch.byOff[memberOff]; ok && symName != "" {
			arch.symMap[symName] = append(arch.symMap[symName], member)
		}
	}
}

func readNullTermString(data []byte, start int) (string, int) {
	if start >= len(data) {
		return "", len(data)
	}

	end := bytes.IndexByte(data[start:], 0)
	if end < 0 {
		return string(data[start:]), len(data)
	}

	return string(data[start : start+end]), start + end + 1
}

func indexArchiveMembersFallback(arch *parsedArchive) error {
	for _, member := range arch.members {
		if len(member.data) < arSym32Stride || !bytes.Equal(member.data[:arSym32Stride], []byte{0x7f, 'E', 'L', 'F'}) {
			continue
		}

		parsed, err := parseELF64Object(member.name, member.data)
		if err != nil {
			return err
		}

		for _, sym := range parsed.symbols {
			if (sym.bind == elfStbGlobal || sym.bind == elfStbWeak) && !sym.isUndef() && sym.name != "" {
				arch.symMap[sym.name] = append(arch.symMap[sym.name], member)
			}
		}
	}

	return nil
}

// resolveArchives pulls archive members on-demand until no undefined symbol can be satisfied.
func resolveArchives(objects []*parsedObject, archives []*parsedArchive) ([]*parsedObject, error) {
	if len(archives) == 0 {
		return objects, nil
	}

	defined := make(map[string]bool)
	undefined := make(map[string]bool)

	for _, obj := range objects {
		recordArchiveObjSymbols(obj, defined, undefined)
	}

	for {
		var (
			changed bool
			err     error
		)

		objects, changed, err = pullArchiveMembersPass(objects, archives, defined, undefined)
		if err != nil {
			return nil, err
		}

		if !changed {
			break
		}
	}

	return objects, nil
}

func recordArchiveObjSymbols(obj *parsedObject, defined, undefined map[string]bool) {
	for _, sym := range obj.symbols {
		if sym.name == "" || (sym.bind != elfStbGlobal && sym.bind != elfStbWeak) {
			continue
		}

		if !sym.isUndef() {
			defined[sym.name] = true

			delete(undefined, sym.name)
		} else if !defined[sym.name] && sym.bind == elfStbGlobal {
			undefined[sym.name] = true
		}
	}
}

func pullArchiveMembersPass(
	objects []*parsedObject,
	archives []*parsedArchive,
	defined, undefined map[string]bool,
) ([]*parsedObject, bool, error) {
	changed := false

	for _, arch := range archives {
		undefNames := slices.Sorted(maps.Keys(undefined))
		for _, symName := range undefNames {
			if !undefined[symName] {
				continue
			}

			member := findUnloadedArchiveMember(arch, symName)
			if member == nil {
				continue
			}

			member.loaded = true

			parsed, err := parseELF64Object(member.name, member.data)
			if err != nil {
				return nil, false, err
			}

			objects = append(objects, parsed)
			recordArchiveObjSymbols(parsed, defined, undefined)

			changed = true
		}
	}

	return objects, changed, nil
}

func findUnloadedArchiveMember(arch *parsedArchive, symName string) *archiveMember {
	for _, member := range arch.symMap[symName] {
		if !member.loaded {
			return member
		}
	}

	return nil
}
