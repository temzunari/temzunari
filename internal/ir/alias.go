package ir

// alias.go implements Provenance-Based Basic Alias Analysis (BasicAA) and
// AA-powered memory optimizations:
//   - Intra-block Store-to-Load forwarding & redundant load elimination
//   - Dominator-tree Read-Only Data load GVN
//   - AA-aware Load LICM (hoisting non-trapping loop-invariant loads)
//   - AA-aware Dead Store Elimination (precise store barrier invalidation)

import "slices"

type ptrOriginKind uint8

const (
	ptrUnknown ptrOriginKind = iota
	ptrStackSlot
	ptrGlobal
	ptrROData
)

type ptrOrigin struct {
	kind      ptrOriginKind
	slotID    StackSlotID
	dataID    DataID
	globalSym string
	offset    uint64
	hasOffset bool
}

type aliasResult uint8

const (
	aliasNo aliasResult = iota
	aliasMay
	aliasMust
)

type basicAA struct {
	mod         *Module
	irFunc      *Func
	origins     []ptrOrigin
	slotEscaped []bool
}

func newBasicAA(mod *Module, irFunc *Func, rpo []BlockID) *basicAA {
	origins := analyzePointerOrigins(irFunc, rpo)
	escaped := computeEscapedStackSlots(irFunc, rpo, origins)

	return &basicAA{
		mod:         mod,
		irFunc:      irFunc,
		origins:     origins,
		slotEscaped: escaped,
	}
}

func analyzePointerOrigins(irFunc *Func, rpo []BlockID) []ptrOrigin {
	origins := make([]ptrOrigin, len(irFunc.Values))
	constInt := make(map[ValueID]uint64)

	for _, blockID := range rpo {
		for _, instID := range irFunc.Blocks[blockID].Insts {
			inst := &irFunc.Insts[instID]
			recordPtrOriginInst(inst, origins, constInt)
		}
	}

	return origins
}

func recordPtrOriginInst(inst *Inst, origins []ptrOrigin, constInt map[ValueID]uint64) {
	if inst.Result == NoValueID {
		return
	}

	if inst.Op == OpConstInt {
		constInt[inst.Result] = inst.ImmInt

		return
	}

	if inst.Op == OpStackAddr {
		origins[inst.Result] = ptrOrigin{
			kind: ptrStackSlot, slotID: inst.SlotID, dataID: NoDataID, globalSym: "", offset: 0, hasOffset: true,
		}

		return
	}

	if inst.Op == OpGlobalAddr {
		origins[inst.Result] = ptrOrigin{
			kind: ptrGlobal, slotID: 0, dataID: NoDataID, globalSym: inst.RuntimeSym, offset: 0, hasOffset: true,
		}

		return
	}

	if inst.Op == OpDataAddr {
		origins[inst.Result] = ptrOrigin{
			kind: ptrROData, slotID: 0, dataID: inst.DataID, globalSym: "", offset: 0, hasOffset: true,
		}

		return
	}

	if inst.Op == OpCopy || inst.Op == OpBitCast {
		origins[inst.Result] = origins[inst.Args[0]]

		return
	}

	if inst.Op == OpAdd {
		recordPtrAddOrigin(inst, origins, constInt)
	}
}

func recordPtrAddOrigin(inst *Inst, origins []ptrOrigin, constInt map[ValueID]uint64) {
	orig0 := origins[inst.Args[0]]
	orig1 := origins[inst.Args[1]]

	var (
		baseOrig ptrOrigin
		offArg   ValueID
	)

	switch {
	case orig0.kind != ptrUnknown && orig1.kind == ptrUnknown:
		baseOrig = orig0
		offArg = inst.Args[1]
	case orig1.kind != ptrUnknown && orig0.kind == ptrUnknown:
		baseOrig = orig1
		offArg = inst.Args[0]
	default:
		return
	}

	if off, ok := constInt[offArg]; ok && baseOrig.hasOffset {
		if sum, okSum := addU64Safe(baseOrig.offset, off); okSum {
			baseOrig.offset = sum
			origins[inst.Result] = baseOrig

			return
		}
	}

	baseOrig.offset = 0
	baseOrig.hasOffset = false
	origins[inst.Result] = baseOrig
}

func computeEscapedStackSlots(irFunc *Func, rpo []BlockID, origins []ptrOrigin) []bool {
	escaped := make([]bool, len(irFunc.StackSlots))
	if len(escaped) == 0 {
		return escaped
	}

	markEsc := func(vals []ValueID) {
		for _, val := range vals {
			if int(val) < len(origins) && origins[val].kind == ptrStackSlot {
				escaped[origins[val].slotID] = true
			}
		}
	}

	for _, blockID := range rpo {
		blk := &irFunc.Blocks[blockID]
		for _, instID := range blk.Insts {
			inst := &irFunc.Insts[instID]
			markEscapedInst(inst, origins, markEsc)
		}

		if blk.Term != NoInstID {
			term := &irFunc.Insts[blk.Term]
			markEsc(term.Args)
			markEsc(term.TargetArgs)
			markEsc(term.ElseArgs)
		}
	}

	return escaped
}

func markEscapedInst(inst *Inst, origins []ptrOrigin, markEsc func([]ValueID)) {
	if isNonEscapingMemOp(inst.Op) {
		return
	}

	if inst.Op == OpAdd {
		if inst.Result == NoValueID || int(inst.Result) >= len(origins) || origins[inst.Result].kind == ptrUnknown {
			markEsc(inst.Args)
		}

		return
	}

	if inst.Op == OpStore || inst.Op == OpVStore128 {
		markEsc(inst.Args[1:2])

		return
	}

	markEsc(inst.Args)
}

func isNonEscapingMemOp(irOp Op) bool {
	return irOp == OpLoad || irOp == OpVLoad128 || irOp == OpMemZero || irOp == OpMemCopy || irOp == OpCopy
}

type memLoc struct {
	base   ValueID
	offset uint64
	size   uint64
}

func (aa *basicAA) resolveOrigin(loc memLoc) ptrOrigin {
	if int(loc.base) >= len(aa.origins) {
		return ptrOrigin{kind: ptrUnknown, slotID: 0, dataID: NoDataID, globalSym: "", offset: 0, hasOffset: false}
	}

	orig := aa.origins[loc.base]
	if orig.kind == ptrUnknown {
		return orig
	}

	if orig.hasOffset {
		if sum, ok := addU64Safe(orig.offset, loc.offset); ok {
			orig.offset = sum
		} else {
			orig.hasOffset = false
		}
	}

	return orig
}

func (aa *basicAA) alias(locA, locB memLoc) aliasResult {
	if locA.size == 0 || locB.size == 0 {
		return aliasNo
	}

	if locA.base == locB.base {
		return aliasSameBase(locA.offset, locA.size, locB.offset, locB.size)
	}

	origA := aa.resolveOrigin(locA)
	origB := aa.resolveOrigin(locB)

	if origA.kind == ptrROData || origB.kind == ptrROData {
		return aa.aliasWithROData(origA, origB, locA.size, locB.size)
	}

	if origA.kind == origB.kind {
		return aliasSameOriginKind(origA, origB, locA.size, locB.size)
	}

	return aa.aliasCrossOriginKind(origA, origB)
}

func aliasSameOriginKind(origA, origB ptrOrigin, sizeA, sizeB uint64) aliasResult {
	if origA.kind == ptrStackSlot {
		if origA.slotID != origB.slotID {
			return aliasNo
		}

		if origA.hasOffset && origB.hasOffset {
			return aliasSameBase(origA.offset, sizeA, origB.offset, sizeB)
		}

		return aliasMay
	}

	if origA.kind == ptrGlobal {
		if origA.globalSym != origB.globalSym {
			return aliasNo
		}

		if origA.hasOffset && origB.hasOffset {
			return aliasSameBase(origA.offset, sizeA, origB.offset, sizeB)
		}
	}

	return aliasMay
}

func (aa *basicAA) aliasCrossOriginKind(origA, origB ptrOrigin) aliasResult {
	if aa.isStackVsGlobal(origA, origB) || aa.isUnescapedStackVsUnknown(origA, origB) {
		return aliasNo
	}

	return aliasMay
}

func (aa *basicAA) isStackVsGlobal(origA, origB ptrOrigin) bool {
	return (origA.kind == ptrStackSlot && origB.kind == ptrGlobal) ||
		(origA.kind == ptrGlobal && origB.kind == ptrStackSlot)
}

func (aa *basicAA) isUnescapedStackVsUnknown(origA, origB ptrOrigin) bool {
	if origA.kind == ptrStackSlot && !aa.slotEscaped[origA.slotID] && origB.kind == ptrUnknown {
		return true
	}

	return origB.kind == ptrStackSlot && !aa.slotEscaped[origB.slotID] && origA.kind == ptrUnknown
}

func (aa *basicAA) aliasWithROData(origA, origB ptrOrigin, sizeA, sizeB uint64) aliasResult {
	if origA.kind == ptrROData && origB.kind == ptrROData {
		if origA.dataID != origB.dataID {
			return aliasNo
		}

		if origA.hasOffset && origB.hasOffset {
			return aliasSameBase(origA.offset, sizeA, origB.offset, sizeB)
		}

		return aliasMay
	}

	if origA.kind == ptrStackSlot || origB.kind == ptrStackSlot ||
		origA.kind == ptrGlobal || origB.kind == ptrGlobal {
		return aliasNo
	}

	return aliasMay
}

func aliasSameBase(offA, sizeA, offB, sizeB uint64) aliasResult {
	endA, okA := addU64Safe(offA, sizeA)
	endB, okB := addU64Safe(offB, sizeB)

	if !okA || !okB {
		return aliasMay
	}

	if offA == offB && sizeA == sizeB {
		return aliasMust
	}

	if endA <= offB || endB <= offA {
		return aliasNo
	}

	return aliasMay
}

func (aa *basicAA) isNonTrappingLoad(loc memLoc) bool {
	orig := aa.resolveOrigin(loc)
	if orig.kind == ptrStackSlot && orig.hasOffset {
		end, ok := addU64Safe(orig.offset, loc.size)

		return ok && end <= aa.irFunc.StackSlots[orig.slotID].Size
	}

	if orig.kind == ptrROData && orig.hasOffset && aa.mod != nil && int(orig.dataID) < len(aa.mod.ReadOnlyData) {
		end, ok := addU64Safe(orig.offset, loc.size)

		return ok && end <= uint64(len(aa.mod.ReadOnlyData[orig.dataID].Bytes))
	}

	return false
}

func (aa *basicAA) instMayModify(inst *Inst, loc memLoc) bool {
	orig := aa.resolveOrigin(loc)
	if orig.kind == ptrROData {
		return false
	}

	if storeLoc, ok := aa.writeLocOfInst(inst); ok {
		return aa.alias(loc, storeLoc) != aliasNo
	}

	if isCallOrSyscallOp(inst.Op) {
		return orig.kind != ptrStackSlot || aa.slotEscaped[orig.slotID]
	}

	if inst.Op.IsAtomicOrVolatile() {
		return true
	}

	return false
}

func (aa *basicAA) writeLocOfInst(inst *Inst) (memLoc, bool) {
	const v128Size = 16

	if inst.Op == OpStore {
		return memLoc{base: inst.Args[0], offset: inst.ImmInt, size: aa.irFunc.Values[inst.Args[1]].Type.ByteSize()}, true
	}

	if inst.Op == OpVStore128 {
		return memLoc{base: inst.Args[0], offset: inst.ImmInt, size: v128Size}, true
	}

	if inst.Op == OpMemCopy || inst.Op == OpMemZero {
		return memLoc{base: inst.Args[0], offset: 0, size: inst.ImmInt}, true
	}

	return memLoc{base: NoValueID, offset: 0, size: 0}, false
}

func isCallOrSyscallOp(irOp Op) bool {
	return irOp == OpCall || irOp == OpCallIndirect || irOp == OpCallRuntime || irOp == OpSyscall
}

func (aa *basicAA) instMayRead(inst *Inst, loc memLoc) bool {
	const v128Size = 16

	if inst.Op == OpLoad {
		loadLoc := memLoc{base: inst.Args[0], offset: inst.ImmInt, size: inst.Type.ByteSize()}

		return aa.alias(loc, loadLoc) != aliasNo
	}

	if inst.Op == OpVLoad128 {
		loadLoc := memLoc{base: inst.Args[0], offset: inst.ImmInt, size: v128Size}

		return aa.alias(loc, loadLoc) != aliasNo
	}

	if inst.Op == OpMemCopy {
		srcLoc := memLoc{base: inst.Args[1], offset: 0, size: inst.ImmInt}

		return aa.alias(loc, srcLoc) != aliasNo
	}

	if inst.Op == OpCall || inst.Op == OpCallIndirect || inst.Op == OpCallRuntime || inst.Op == OpSyscall {
		orig := aa.resolveOrigin(loc)

		return orig.kind != ptrStackSlot || aa.slotEscaped[orig.slotID]
	}

	if inst.Op.IsAtomicOrVolatile() {
		return true
	}

	return false
}

type knownMemValue struct {
	loc memLoc
	typ Type
	val ValueID
}

// passMemOptMod runs AA-powered Store-to-Load forwarding, redundant load elimination,
// and AA-aware Load LICM with module read-only data bounds information.
func passMemOptMod(mod *Module, irFunc *Func) bool {
	var cache funcAnalysisCache

	return passMemOptCached(mod, irFunc, &cache)
}

func passMemOptCached(mod *Module, irFunc *Func, cache *funcAnalysisCache) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	rpo := cache.getRPO(irFunc)
	dom := cache.getDom(irFunc)
	aliasInfo := newBasicAA(mod, irFunc, rpo)

	changed := forwardAndEliminateLoads(irFunc, rpo, aliasInfo)

	if hoistInvariantLoads(irFunc, rpo, dom, aliasInfo) {
		changed = true
	}

	return changed
}

func forwardAndEliminateLoads(irFunc *Func, rpo []BlockID, aliasInfo *basicAA) bool {
	remap := newValueRemap(len(irFunc.Values))
	changed := false

	for _, blockID := range rpo {
		if forwardBlockLoads(irFunc, &irFunc.Blocks[blockID], aliasInfo, remap) {
			changed = true
		}
	}

	if changed {
		applyValueRemap(irFunc, remap)
	}

	return changed
}

func forwardBlockLoads(irFunc *Func, blk *Block, aliasInfo *basicAA, remap []ValueID) bool {
	known := make([]knownMemValue, 0)
	kept := make([]InstID, 0, len(blk.Insts))
	changed := false

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		for argIdx, arg := range inst.Args {
			inst.Args[argIdx] = resolveValueRemap(remap, arg)
		}

		if inst.Op == OpLoad {
			loc := memLoc{base: inst.Args[0], offset: inst.ImmInt, size: inst.Type.ByteSize()}
			if val, found := findKnownMemValue(aliasInfo, known, loc, inst.Type); found {
				recordValueRemap(remap, inst.Result, val)

				changed = true

				continue
			}

			known = append(known, knownMemValue{loc: loc, typ: inst.Type, val: inst.Result})
			kept = append(kept, instID)

			continue
		}

		if inst.Op == OpStore {
			valType := irFunc.Values[inst.Args[1]].Type
			loc := memLoc{base: inst.Args[0], offset: inst.ImmInt, size: valType.ByteSize()}
			known = invalidateAliasingKnown(aliasInfo, known, inst)
			known = append(known, knownMemValue{loc: loc, typ: valType, val: inst.Args[1]})
			kept = append(kept, instID)

			continue
		}

		known = invalidateAliasingKnown(aliasInfo, known, inst)

		kept = append(kept, instID)
	}

	blk.Insts = kept

	return changed
}

func findKnownMemValue(aliasInfo *basicAA, known []knownMemValue, loc memLoc, typ Type) (ValueID, bool) {
	for _, entry := range slices.Backward(known) {
		if entry.typ == typ && aliasInfo.alias(entry.loc, loc) == aliasMust {
			return entry.val, true
		}
	}

	return NoValueID, false
}

func invalidateAliasingKnown(aliasInfo *basicAA, known []knownMemValue, inst *Inst) []knownMemValue {
	if len(known) == 0 {
		return known
	}

	out := known[:0]

	for _, entry := range known {
		if !aliasInfo.instMayModify(inst, entry.loc) {
			out = append(out, entry)
		}
	}

	return out
}

func hoistInvariantLoads(irFunc *Func, rpo []BlockID, dom *domTree, aliasInfo *basicAA) bool {
	preds := buildReachablePreds(irFunc, rpo, dom.rpoIdx)
	loopsByHeader := findNaturalLoops(irFunc, rpo, preds, dom)
	headers := sortedLoopHeaders(loopsByHeader, dom.rpoIdx)
	changed := false

	for _, header := range headers {
		loopBlocks := loopsByHeader[header]

		preheader, ok := findLoopPreheader(irFunc, header, loopBlocks, preds, dom)
		if !ok {
			continue
		}

		latches := collectLoopLatches(irFunc, rpo, header, loopBlocks)
		if hoistLoopLoads(irFunc, rpo, loopBlocks, latches, preheader, dom, aliasInfo) {
			changed = true
		}
	}

	return changed
}

func hoistLoopLoads(
	irFunc *Func,
	rpo []BlockID,
	loopBlocks map[BlockID]bool,
	latches []BlockID,
	preheader BlockID,
	dom *domTree,
	aliasInfo *basicAA,
) bool {
	changed := false

	for _, blockID := range rpo {
		if !loopBlocks[blockID] || !blockDominatesAll(blockID, latches, dom) {
			continue
		}

		blk := &irFunc.Blocks[blockID]
		kept := make([]InstID, 0, len(blk.Insts))

		for _, instID := range blk.Insts {
			inst := &irFunc.Insts[instID]
			if canHoistLoopLoad(irFunc, inst, loopBlocks, preheader, dom, aliasInfo) {
				irFunc.Blocks[preheader].Insts = append(irFunc.Blocks[preheader].Insts, instID)
				irFunc.Values[inst.Result].DefBlock = preheader
				changed = true

				continue
			}

			kept = append(kept, instID)
		}

		blk.Insts = kept
	}

	return changed
}

func canHoistLoopLoad(
	irFunc *Func,
	inst *Inst,
	loopBlocks map[BlockID]bool,
	preheader BlockID,
	dom *domTree,
	aliasInfo *basicAA,
) bool {
	if inst.Op != OpLoad || inst.Result == NoValueID {
		return false
	}

	ptrArg := inst.Args[0]
	defBlk := irFunc.Values[ptrArg].DefBlock

	if loopBlocks[defBlk] || !dom.dominates(defBlk, preheader) {
		return false
	}

	loc := memLoc{base: ptrArg, offset: inst.ImmInt, size: inst.Type.ByteSize()}
	if !aliasInfo.isNonTrappingLoad(loc) {
		return false
	}

	for blockID := range loopBlocks {
		for _, loopInstID := range irFunc.Blocks[blockID].Insts {
			if aliasInfo.instMayModify(&irFunc.Insts[loopInstID], loc) {
				return false
			}
		}
	}

	return true
}
