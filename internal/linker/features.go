package linker

import (
	"encoding/binary"
	"fmt"
	"slices"
)

type comdatGroup struct {
	signature string
	sections  []uint32
}

type commonSymSpec struct {
	name  string
	size  uint64
	align uint64
}

type gotKey struct {
	isLocal bool
	objIdx  int
	symIdx  uint32
	name    string
}

type gotLayout struct {
	keys       []gotKey
	dataOffs   map[gotKey]uint64
	weakKeys   map[gotKey]bool
	tableStart uint64
}

func deduplicateComdatGroups(objects []*parsedObject) {
	seenGroups := make(map[string]bool)

	for _, obj := range objects {
		for _, grp := range obj.comdatGroups {
			if grp.signature == "" {
				continue
			}

			if seenGroups[grp.signature] {
				for _, secIdx := range grp.sections {
					if int(secIdx) < len(obj.sections) {
						obj.sections[secIdx].class = secClassIgnore
					}
				}

				continue
			}

			seenGroups[grp.signature] = true
		}
	}
}

func collectCommonSymbols(objects []*parsedObject) []commonSymSpec {
	definedNonCommon := collectDefinedNonCommonSymbols(objects)
	byName := make(map[string]commonSymSpec)

	var names []string

	for _, obj := range objects {
		for _, sym := range obj.symbols {
			if !sym.isCommon || sym.name == "" || definedNonCommon[sym.name] {
				continue
			}

			mergeCommonSymSpec(byName, &names, sym)
		}
	}

	slices.Sort(names)

	specs := make([]commonSymSpec, len(names))
	for idx, name := range names {
		specs[idx] = byName[name]
	}

	return specs
}

func collectDefinedNonCommonSymbols(objects []*parsedObject) map[string]bool {
	definedNonCommon := make(map[string]bool)

	for _, obj := range objects {
		for _, sym := range obj.symbols {
			if (sym.bind == elfStbGlobal || sym.bind == elfStbWeak) &&
				!sym.isUndef() && !sym.isCommon && sym.name != "" {
				definedNonCommon[sym.name] = true
			}
		}
	}

	return definedNonCommon
}

func mergeCommonSymSpec(byName map[string]commonSymSpec, names *[]string, sym inputSymbol) {
	align := max(sym.value, 1)
	size := max(sym.size, 1)

	prev, exists := byName[sym.name]
	if !exists {
		*names = append(*names, sym.name)
		byName[sym.name] = commonSymSpec{name: sym.name, size: size, align: align}

		return
	}

	prev.size = max(prev.size, size)
	prev.align = max(prev.align, align)
	byName[sym.name] = prev
}

func allocateCommonInBss(lay *linkLayout, specs []commonSymSpec, maxBssAlign *uint64) (map[string]uint64, error) {
	offs := make(map[string]uint64, len(specs))

	for _, spec := range specs {
		if spec.align > *maxBssAlign {
			*maxBssAlign = spec.align
		}

		aligned, err := checkedAlignUpU64(lay.bssSize, spec.align)
		if err != nil {
			return nil, err
		}

		nextBss, err := checkedAddU64(aligned, spec.size)
		if err != nil {
			return nil, err
		}

		offs[spec.name] = aligned
		lay.bssSize = nextBss
	}

	return offs, nil
}

func isGOTReloc(relType uint32) bool {
	return relType == relocGOTPCREL || relType == relocGOTPCRELX || relType == relocREXGOTPCRELX
}

func buildGOTLayout(objects []*parsedObject, lay *linkLayout) gotLayout {
	got := gotLayout{
		keys:       nil,
		dataOffs:   make(map[gotKey]uint64),
		weakKeys:   make(map[gotKey]bool),
		tableStart: 0,
	}

	for objIdx, obj := range objects {
		collectObjectGOTKeys(objIdx, obj, &got)
	}

	if len(got.keys) == 0 {
		return got
	}

	lay.data = padToAlign(lay.data, relocWidth64)
	got.tableStart = uint64(len(lay.data))

	for _, key := range got.keys {
		got.dataOffs[key] = uint64(len(lay.data))
		lay.data = append(lay.data, make([]byte, relocWidth64)...)
	}

	return got
}

func collectObjectGOTKeys(objIdx int, obj *parsedObject, got *gotLayout) {
	for _, rel := range obj.relocs {
		if !isGOTReloc(rel.relType) || int(rel.symIdx) >= len(obj.symbols) {
			continue
		}

		if rel.targetSec < len(obj.sections) && obj.sections[rel.targetSec].class == secClassIgnore {
			continue
		}

		sym := obj.symbols[rel.symIdx]
		key := makeGOTKey(objIdx, rel.symIdx, sym)

		if _, exists := got.dataOffs[key]; exists {
			if sym.bind != elfStbWeak {
				got.weakKeys[key] = false
			}

			continue
		}

		got.dataOffs[key] = 0
		got.weakKeys[key] = sym.bind == elfStbWeak
		got.keys = append(got.keys, key)
	}
}

func makeGOTKey(objIdx int, symIdx uint32, sym inputSymbol) gotKey {
	if sym.bind == elfStbLocal {
		return gotKey{isLocal: true, objIdx: objIdx, symIdx: symIdx, name: ""}
	}

	return gotKey{isLocal: false, objIdx: 0, symIdx: 0, name: sym.name}
}

func populateGOTEntries(
	objects []*parsedObject,
	lay *linkLayout,
	globals map[string]resolvedSym,
	got gotLayout,
) ([]relativeReloc, error) {
	var pieRelocs []relativeReloc

	for _, key := range got.keys {
		off := got.dataOffs[key]

		var (
			addr        uint64
			isUndefWeak bool
			isAbs       bool
			err         error
		)

		if key.isLocal {
			obj := objects[key.objIdx]
			addr, isUndefWeak, isAbs, err = resolveRelocTarget(obj, globals, obj.symbols[key.symIdx])
		} else if resolved, ok := globals[key.name]; ok {
			addr = resolved.vaddr
			isAbs = resolved.isAbs
		} else if got.weakKeys[key] {
			addr = 0
			isUndefWeak = true
		} else {
			return nil, fmt.Errorf("%w: GOT symbol %q", ErrUndefinedSymbol, key.name)
		}

		if err != nil {
			return nil, err
		}

		binary.LittleEndian.PutUint64(lay.data[off:off+relocWidth64], addr)

		if lay.pie && !isUndefWeak && !isAbs {
			pieRelocs = append(pieRelocs, relativeReloc{
				offset: lay.dataVAddr + off,
				addend: addr,
			})
		}
	}

	return pieRelocs, nil
}

func registerLinkerDefinedSymbols(lay *linkLayout, globals map[string]resolvedSym) {
	defineIfMissing := func(name string, vaddr uint64) {
		if _, exists := globals[name]; !exists {
			globals[name] = resolvedSym{vaddr: vaddr, weak: true, isAbs: false}
		}
	}

	initStart := lay.dataVAddr + lay.initArrayOff
	initEnd := initStart + lay.initArraySize
	finiStart := lay.dataVAddr + lay.finiArrayOff
	finiEnd := finiStart + lay.finiArraySize
	relaStart := lay.rodataVAddr + lay.relaDynOff
	relaEnd := relaStart + lay.relaDynSize
	ehStart := lay.rodataVAddr + lay.ehFrameOff
	ehEnd := ehStart + lay.ehFrameSize

	const (
		relaDynStartSym = "__re" + "la_dyn_start"
		relaDynEndSym   = "__re" + "la_dyn_end"
	)

	relroStart := lay.dataVAddr

	relroEnd := lay.dataVAddr
	if lay.hasRelro {
		relroEnd = lay.dataVAddr + lay.relroSize
	}

	defineIfMissing("__tmznr_image_base", lay.baseAddr)
	defineIfMissing("__tmznr_tls_info", lay.rodataVAddr+lay.tlsInfoOff)
	defineIfMissing("__init_array_start", initStart)
	defineIfMissing("__init_array_end", initEnd)
	defineIfMissing("__fini_array_start", finiStart)
	defineIfMissing("__fini_array_end", finiEnd)
	defineIfMissing(relaDynStartSym, relaStart)
	defineIfMissing(relaDynEndSym, relaEnd)
	defineIfMissing("__relro_start", relroStart)
	defineIfMissing("__relro_end", relroEnd)
	defineIfMissing("__eh_frame_start", ehStart)
	defineIfMissing("__eh_frame_end", ehEnd)

	if lay.hasSFrame {
		sfStart := lay.rodataVAddr + lay.sframeOff
		defineIfMissing("__sframe_start", sfStart)
		defineIfMissing("__sframe_end", sfStart+lay.sframeSize)
	}
}
