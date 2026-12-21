package linker

type secNode struct {
	objIdx int
	secIdx int
}

type gcGlobalDef struct {
	node  secNode
	weak  bool
	isAbs bool
}

// gcUnreachableSections performs mark-and-sweep garbage collection of input sections
// unreachable from entrySym via relocation edges (equivalent to ld/lld `--gc-sections`).
func gcUnreachableSections(objects []*parsedObject, entrySym string) {
	globalDefs := collectGCGlobalDefs(objects)

	entryDef, ok := globalDefs[entrySym]
	if !ok || entryDef.isAbs {
		return
	}

	relocsBySec := indexRelocsBySection(objects)
	live := markReachableSections(objects, globalDefs, relocsBySec, entryDef.node)
	sweepDeadSections(objects, live)
}

func collectGCGlobalDefs(objects []*parsedObject) map[string]gcGlobalDef {
	defs := make(map[string]gcGlobalDef)

	for objIdx, obj := range objects {
		for _, sym := range obj.symbols {
			recordGCGlobalDef(defs, objIdx, obj, sym)
		}
	}

	return defs
}

func recordGCGlobalDef(defs map[string]gcGlobalDef, objIdx int, obj *parsedObject, sym inputSymbol) {
	if !isDefinedGlobalOrWeak(sym) {
		return
	}

	isWeak := sym.bind == elfStbWeak
	if prev, exists := defs[sym.name]; exists && (!prev.weak || isWeak) {
		return
	}

	if sym.isAbs {
		defs[sym.name] = gcGlobalDef{node: secNode{objIdx: objIdx, secIdx: 0}, weak: isWeak, isAbs: true}

		return
	}

	secIdx := int(sym.shndx)
	if secIdx >= len(obj.sections) || obj.sections[secIdx].class == secClassIgnore {
		return
	}

	defs[sym.name] = gcGlobalDef{
		node:  secNode{objIdx: objIdx, secIdx: secIdx},
		weak:  isWeak,
		isAbs: false,
	}
}

func isDefinedGlobalOrWeak(sym inputSymbol) bool {
	if sym.bind != elfStbGlobal && sym.bind != elfStbWeak {
		return false
	}

	return !sym.isUndef() && !sym.isCommon && sym.name != ""
}

func indexRelocsBySection(objects []*parsedObject) [][][]inputReloc {
	index := make([][][]inputReloc, len(objects))

	for objIdx, obj := range objects {
		perSec := make([][]inputReloc, len(obj.sections))
		for _, rel := range obj.relocs {
			if rel.targetSec >= 0 && rel.targetSec < len(perSec) {
				perSec[rel.targetSec] = append(perSec[rel.targetSec], rel)
			}
		}

		index[objIdx] = perSec
	}

	return index
}

func markReachableSections(
	objects []*parsedObject,
	globalDefs map[string]gcGlobalDef,
	relocsBySec [][][]inputReloc,
	entryNode secNode,
) map[secNode]bool {
	live := map[secNode]bool{entryNode: true}
	queue := addImplicitGCRoots(objects, relocsBySec, live, []secNode{entryNode})

	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		obj := objects[cur.objIdx]

		for _, rel := range relocsBySec[cur.objIdx][cur.secIdx] {
			target, hasTarget := resolveGCRelocTarget(cur.objIdx, obj, globalDefs, rel)
			if !hasTarget || live[target] {
				continue
			}

			live[target] = true

			queue = append(queue, target)
		}
	}

	markLivePerFuncEhFrames(objects, globalDefs, relocsBySec, live)

	return live
}

// addImplicitGCRoots preserves `.init_array`, `.fini_array`, and monolithic (multi-reloc)
// `.eh_frame` sections as GC roots. Per-function `.eh_frame.<fn>` sections (1 reloc) are
// kept only when their referenced function section is reachable.
func addImplicitGCRoots(
	objects []*parsedObject,
	relocsBySec [][][]inputReloc,
	live map[secNode]bool,
	queue []secNode,
) []secNode {
	for objIdx, obj := range objects {
		for secIdx := range obj.sections {
			if !isImplicitGCRoot(obj.sections[secIdx].class, len(relocsBySec[objIdx][secIdx])) {
				continue
			}

			node := secNode{objIdx: objIdx, secIdx: secIdx}
			if !live[node] {
				live[node] = true

				queue = append(queue, node)
			}
		}
	}

	return queue
}

func isImplicitGCRoot(cls sectionClass, relocCount int) bool {
	if cls == secClassInitArray || cls == secClassFiniArray {
		return true
	}

	return (cls == secClassEhFrame || cls == secClassSFrame) && relocCount != 1
}

func markLivePerFuncEhFrames(
	objects []*parsedObject,
	globalDefs map[string]gcGlobalDef,
	relocsBySec [][][]inputReloc,
	live map[secNode]bool,
) {
	for objIdx, obj := range objects {
		for secIdx := range obj.sections {
			cls := obj.sections[secIdx].class
			if (cls != secClassEhFrame && cls != secClassSFrame) || len(relocsBySec[objIdx][secIdx]) != 1 {
				continue
			}

			target, hasTarget := resolveGCRelocTarget(objIdx, obj, globalDefs, relocsBySec[objIdx][secIdx][0])
			if hasTarget && live[target] {
				live[secNode{objIdx: objIdx, secIdx: secIdx}] = true
			}
		}
	}
}

func resolveGCRelocTarget(
	objIdx int,
	obj *parsedObject,
	globalDefs map[string]gcGlobalDef,
	rel inputReloc,
) (secNode, bool) {
	if rel.relType == relocNone || int(rel.symIdx) >= len(obj.symbols) {
		return secNode{objIdx: 0, secIdx: 0}, false
	}

	sym := obj.symbols[rel.symIdx]
	if sym.bind == elfStbLocal {
		return resolveLocalGCTarget(objIdx, obj, sym)
	}

	def, ok := globalDefs[sym.name]
	if !ok || def.isAbs {
		return secNode{objIdx: 0, secIdx: 0}, false
	}

	return def.node, true
}

func resolveLocalGCTarget(objIdx int, obj *parsedObject, sym inputSymbol) (secNode, bool) {
	if sym.isUndef() || sym.isAbs || sym.isCommon {
		return secNode{objIdx: 0, secIdx: 0}, false
	}

	secIdx := int(sym.shndx)
	if secIdx >= len(obj.sections) || obj.sections[secIdx].class == secClassIgnore {
		return secNode{objIdx: 0, secIdx: 0}, false
	}

	return secNode{objIdx: objIdx, secIdx: secIdx}, true
}

func sweepDeadSections(objects []*parsedObject, live map[secNode]bool) {
	for objIdx, obj := range objects {
		for secIdx := range obj.sections {
			if obj.sections[secIdx].class == secClassIgnore {
				continue
			}

			if !live[secNode{objIdx: objIdx, secIdx: secIdx}] {
				obj.sections[secIdx].class = secClassIgnore
			}
		}

		kept := obj.relocs[:0]

		for _, rel := range obj.relocs {
			if rel.targetSec >= 0 && rel.targetSec < len(obj.sections) &&
				obj.sections[rel.targetSec].class != secClassIgnore {
				kept = append(kept, rel)
			}
		}

		obj.relocs = kept
	}
}
