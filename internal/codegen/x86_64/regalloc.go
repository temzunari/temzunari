package x86_64

// regalloc.go implements SSA Linear Scan Register Allocation following
// Christian Wimmer and Michael Franz (CGO 2010),
// "Linear Scan Register Allocation on SSA Form"
// (https://doi.org/10.1145/1772954.1772979).

import (
	"cmp"
	"math"
	"slices"
)

const (
	slotSizeBytes  = 8
	stackAlign16   = 16
	instStep       = 2
	maxPosInfinity = math.MaxInt32
	prologueExtra  = 3
	epilogueExtra  = 2
)

type liveRange struct {
	start int
	end   int
}

type liveInterval struct {
	vreg      VReg
	isFixed   bool
	phys      PhysReg
	ranges    []liveRange
	uses      []int
	assigned  PhysReg
	spilled   bool
	spillSlot int32
}

func (iv *liveInterval) start() int {
	if len(iv.ranges) == 0 {
		return maxPosInfinity
	}

	return iv.ranges[0].start
}

func (iv *liveInterval) end() int {
	if len(iv.ranges) == 0 {
		return -1
	}

	return iv.ranges[len(iv.ranges)-1].end
}

func (iv *liveInterval) addRange(startPos, endPos int) {
	if endPos < startPos {
		return
	}

	iv.ranges = append(iv.ranges, liveRange{start: startPos, end: endPos})
	iv.normalizeRanges()
}

func (iv *liveInterval) normalizeRanges() {
	if len(iv.ranges) <= 1 {
		return
	}

	slices.SortFunc(iv.ranges, func(left, right liveRange) int {
		if left.start != right.start {
			return cmp.Compare(left.start, right.start)
		}

		return cmp.Compare(left.end, right.end)
	})

	merged := iv.ranges[:1]
	for _, rng := range iv.ranges[1:] {
		last := &merged[len(merged)-1]
		if rng.start <= last.end {
			if rng.end > last.end {
				last.end = rng.end
			}

			continue
		}

		merged = append(merged, rng)
	}

	iv.ranges = merged
}

func (iv *liveInterval) covers(pos int) bool {
	for _, rng := range iv.ranges {
		if pos >= rng.start && pos < rng.end {
			return true
		}
	}

	return false
}

func (iv *liveInterval) nextIntersection(other *liveInterval) int {
	idxA, idxB := 0, 0

	for idxA < len(iv.ranges) && idxB < len(other.ranges) {
		rngA := iv.ranges[idxA]
		rngB := other.ranges[idxB]

		if rngA.end <= rngB.start {
			idxA++

			continue
		}

		if rngB.end <= rngA.start {
			idxB++

			continue
		}

		return max(rngA.start, rngB.start)
	}

	return maxPosInfinity
}

func (iv *liveInterval) nextUseAfter(pos int) int {
	best := maxPosInfinity
	for _, usePos := range iv.uses {
		if usePos >= pos && usePos < best {
			best = usePos
		}
	}

	return best
}

// AllocateRegisters runs Wimmer & Franz (2010) SSA Linear Scan register allocation,
// resolves all parallel copies via Windmill, and wraps machFunc with a System V AMD64
// 16-byte-aligned prologue and epilogue.
func AllocateRegisters(machFunc *MachFunc) error {
	if machFunc == nil || len(machFunc.Blocks) == 0 {
		return nil
	}

	if machFunc.NextVReg == 0 && len(machFunc.StackSlots) == 0 {
		return nil
	}

	intervals, fixed := buildLiveIntervals(machFunc)
	spillBytes := runLinearScan(intervals, fixed)

	usedCallee := collectUsedCalleeSaved(intervals)
	machFunc.CalleeSaved = usedCallee

	calleeSaveBytes := clampInt32(len(usedCallee)) * slotSizeBytes

	// Lay out IR StackSlots immediately below callee-saved registers, respecting alignment.
	slotCursor := calleeSaveBytes

	slotOffsets := make([]int32, len(machFunc.StackSlots))

	for idx, slot := range machFunc.StackSlots {
		align := max(clampUint64Int32(slot.Align), 1)
		size := max(clampUint64Int32(slot.Size), 1)
		slotCursor = alignUpInt32(slotCursor+size, align)
		slotOffsets[idx] = -slotCursor
	}

	slotCursor = alignUpInt32(slotCursor, slotSizeBytes)
	machFunc.SlotOffsets = slotOffsets

	for _, iv := range intervals {
		if iv.spilled {
			iv.spillSlot -= slotCursor
		}
	}

	totalLocal := slotCursor + spillBytes
	alignedTotal := alignUpInt32(totalLocal, stackAlign16)
	machFunc.FrameSize = alignedTotal - calleeSaveBytes

	locOf := buildVRegLocationMap(intervals)

	rewriteFunction(machFunc, locOf)
	insertPrologueEpilogue(machFunc)

	return nil
}

func buildLiveIntervals(machFunc *MachFunc) ([]*liveInterval, map[PhysReg]*liveInterval) {
	numBlocks := len(machFunc.Blocks)
	blockStart := make([]int, numBlocks)
	blockEnd := make([]int, numBlocks)
	pos := 0

	for blockIdx := range machFunc.Blocks {
		blockStart[blockIdx] = pos
		pos += instStep * (len(machFunc.Blocks[blockIdx].Insts) + 1)
		blockEnd[blockIdx] = pos
	}

	liveIn, liveOut := computeBlockLiveness(machFunc)

	intervals := make([]*liveInterval, machFunc.NextVReg)
	for vreg := range machFunc.NextVReg {
		intervals[vreg] = &liveInterval{
			vreg:      vreg,
			isFixed:   false,
			phys:      NoPhysReg,
			ranges:    nil,
			uses:      nil,
			assigned:  NoPhysReg,
			spilled:   false,
			spillSlot: 0,
		}
	}

	fixed := make(map[PhysReg]*liveInterval)
	for _, phys := range allocatableRegs() {
		fixed[phys] = &liveInterval{
			vreg:      0,
			isFixed:   true,
			phys:      phys,
			ranges:    nil,
			uses:      nil,
			assigned:  phys,
			spilled:   false,
			spillSlot: 0,
		}
	}

	for blockIdx := numBlocks - 1; blockIdx >= 0; blockIdx-- {
		block := &machFunc.Blocks[blockIdx]
		bFrom := blockStart[blockIdx]
		bTo := blockEnd[blockIdx]

		for vreg := range liveOut[blockIdx] {
			intervals[vreg].addRange(bFrom, bTo)
		}

		for instIdx := len(block.Insts) - 1; instIdx >= 0; instIdx-- {
			instPos := bFrom + instStep*(instIdx+1)
			inst := &block.Insts[instIdx]
			recordInstIntervals(inst, instPos, bFrom, intervals, fixed)
		}

		_ = liveIn[blockIdx]
	}

	return intervals, fixed
}

func recordInstIntervals(
	inst *MachInst,
	instPos int,
	blockFrom int,
	intervals []*liveInterval,
	fixed map[PhysReg]*liveInterval,
) {
	defs, uses, clobbers := instRegEffects(inst)

	for _, phys := range clobbers {
		if fixedIv, ok := fixed[phys]; ok {
			fixedIv.addRange(instPos, instPos+1)
		}
	}

	recordDefIntervals(defs, instPos, blockFrom, intervals, fixed)
	recordUseIntervals(uses, instPos, blockFrom, intervals, fixed)
}

func recordDefIntervals(
	defs []Reg,
	instPos int,
	blockFrom int,
	intervals []*liveInterval,
	fixed map[PhysReg]*liveInterval,
) {
	for _, reg := range defs {
		if reg.IsPhys {
			if fixedIv, ok := fixed[reg.Phys]; ok {
				fixedIv.addRange(instPos, instPos+1)
			}

			continue
		}

		interval := intervals[reg.Virt]
		if len(interval.ranges) > 0 && interval.ranges[0].start == blockFrom {
			interval.ranges[0].start = instPos
		} else {
			interval.addRange(instPos, instPos+1)
		}

		interval.uses = append(interval.uses, instPos)
	}
}

func recordUseIntervals(
	uses []Reg,
	instPos int,
	blockFrom int,
	intervals []*liveInterval,
	fixed map[PhysReg]*liveInterval,
) {
	for _, reg := range uses {
		if reg.IsPhys {
			if fixedIv, ok := fixed[reg.Phys]; ok {
				fixedIv.addRange(instPos, instPos+1)
			}

			continue
		}

		interval := intervals[reg.Virt]
		interval.addRange(blockFrom, instPos+1)
		interval.uses = append(interval.uses, instPos)
	}
}

func computeBlockLiveness(machFunc *MachFunc) ([]map[VReg]bool, []map[VReg]bool) {
	numBlocks := len(machFunc.Blocks)
	liveGen, liveKill := computeGenKill(machFunc)
	liveIn := make([]map[VReg]bool, numBlocks)
	liveOut := make([]map[VReg]bool, numBlocks)

	for blockIdx := range numBlocks {
		liveIn[blockIdx] = make(map[VReg]bool)
		liveOut[blockIdx] = make(map[VReg]bool)
	}

	changed := true
	for changed {
		changed = iterateLivenessPass(machFunc, liveGen, liveKill, liveIn, liveOut)
	}

	return liveIn, liveOut
}

func computeGenKill(machFunc *MachFunc) ([]map[VReg]bool, []map[VReg]bool) {
	numBlocks := len(machFunc.Blocks)
	liveGen := make([]map[VReg]bool, numBlocks)
	liveKill := make([]map[VReg]bool, numBlocks)

	for blockIdx := range machFunc.Blocks {
		gen := make(map[VReg]bool)
		kill := make(map[VReg]bool)

		for instIdx := range machFunc.Blocks[blockIdx].Insts {
			defs, uses, _ := instRegEffects(&machFunc.Blocks[blockIdx].Insts[instIdx])
			for _, use := range uses {
				if !use.IsPhys && !kill[use.Virt] {
					gen[use.Virt] = true
				}
			}

			for _, def := range defs {
				if !def.IsPhys {
					kill[def.Virt] = true
				}
			}
		}

		liveGen[blockIdx] = gen
		liveKill[blockIdx] = kill
	}

	return liveGen, liveKill
}

func iterateLivenessPass(
	fn *MachFunc,
	liveGen, liveKill, liveIn, liveOut []map[VReg]bool,
) bool {
	changed := false

	for blockIdx, block := range slices.Backward(fn.Blocks) {
		for _, succ := range block.Succs {
			if unionVRegSet(liveOut[blockIdx], liveIn[succ], nil) {
				changed = true
			}
		}

		if unionVRegSet(liveIn[blockIdx], liveGen[blockIdx], nil) {
			changed = true
		}

		if unionVRegSet(liveIn[blockIdx], liveOut[blockIdx], liveKill[blockIdx]) {
			changed = true
		}
	}

	return changed
}

func unionVRegSet(dst, src, exclude map[VReg]bool) bool {
	changed := false

	for vreg := range src {
		if exclude != nil && exclude[vreg] {
			continue
		}

		if !dst[vreg] {
			dst[vreg] = true
			changed = true
		}
	}

	return changed
}

func instRegEffects(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	handlers := [...]func(*MachInst) ([]Reg, []Reg, []PhysReg){
		MOpMovRR:        effectDefDstUseSrc,
		MOpMovLoad:      effectDefDstUseSrc,
		MOpLeaMem:       effectDefDstUseSrc,
		MOpMovZX:        effectDefDstUseSrc,
		MOpMovSX:        effectDefDstUseSrc,
		MOpMovRI:        effectDefDstOnly,
		MOpLeaRip:       effectDefDstOnly,
		MOpLeaStackSlot: effectDefDstOnly,
		MOpSetCC:        effectDefDstOnly,
		MOpFloatSetCC:   effectDefDstOnly,
		MOpMovXMMToGPR:  effectDefDstOnly,
		MOpPop:          effectDefDstOnly,
		MOpMovStore:     effectUseDstSrc,
		MOpCmpRR:        effectUseDstSrc,
		MOpTestRR:       effectUseDstSrc,
		MOpFloatCmp:     effectUseDstSrc,
		MOpAddRR:        effectDefDstUseDstSrc,
		MOpSubRR:        effectDefDstUseDstSrc,
		MOpIMulRR:       effectDefDstUseDstSrc,
		MOpAndRR:        effectDefDstUseDstSrc,
		MOpOrRR:         effectDefDstUseDstSrc,
		MOpXorRR:        effectDefDstUseDstSrc,
		MOpFloatBin:     effectDefDstUseDstSrc,
		MOpAddRI:        effectDefDstUseDst,
		MOpSubRI:        effectDefDstUseDst,
		MOpNotR:         effectDefDstUseDst,
		MOpShlCL:        effectShiftCL,
		MOpShrCL:        effectShiftCL,
		MOpSarCL:        effectShiftCL,
		MOpCmpRI:        effectUseDstOnly,
		MOpPush:         effectUseSrcOnly,
		MOpMovGPRToXMM:  effectUseSrcOnly,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](inst)
	}

	return specialInstRegEffects(inst)
}

func effectDefDstUseSrc(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{inst.Dst}, []Reg{inst.Src}, nil
}

func effectDefDstOnly(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{inst.Dst}, nil, nil
}

func effectUseDstSrc(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return nil, []Reg{inst.Dst, inst.Src}, nil
}

func effectDefDstUseDstSrc(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{inst.Dst}, []Reg{inst.Dst, inst.Src}, nil
}

func effectDefDstUseDst(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{inst.Dst}, []Reg{inst.Dst}, nil
}

func effectShiftCL(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{inst.Dst}, []Reg{inst.Dst, PReg(RCX)}, nil
}

func effectUseDstOnly(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return nil, []Reg{inst.Dst}, nil
}

func effectUseSrcOnly(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return nil, []Reg{inst.Src}, nil
}

func specialInstRegEffects(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	handlers := [...]func(*MachInst) ([]Reg, []Reg, []PhysReg){
		MOpCallSym:      effectCallSym,
		MOpCallReg:      effectCallReg,
		MOpCwdCdqCqo:    effectCwdCdqCqo,
		MOpIDivR:        effectDivR,
		MOpDivR:         effectDivR,
		MOpMulR:         effectMulR,
		MOpIMul1R:       effectMulR,
		MOpRepMovsb:     effectRepMovsb,
		MOpRepStosb:     effectRepStosb,
		MOpSyscall:      effectSyscall,
		MOpParallelCopy: effectParallelCopy,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](inst)
	}

	return nil, nil, nil
}

func effectCallSym(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	uses := make([]Reg, len(inst.CallArgs))
	for idx, reg := range inst.CallArgs {
		uses[idx] = PReg(reg)
	}

	defs := make([]Reg, len(inst.CallRets))
	for idx, reg := range inst.CallRets {
		defs[idx] = PReg(reg)
	}

	return defs, uses, callerSavedRegs()
}

func effectCallReg(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	uses := make([]Reg, 0, 1+len(inst.CallArgs))
	uses = append(uses, inst.Src)

	for _, reg := range inst.CallArgs {
		uses = append(uses, PReg(reg))
	}

	defs := make([]Reg, len(inst.CallRets))
	for idx, reg := range inst.CallRets {
		defs[idx] = PReg(reg)
	}

	return defs, uses, callerSavedRegs()
}

func effectCwdCdqCqo(_ *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{PReg(RDX)}, []Reg{PReg(RAX)}, []PhysReg{RDX}
}

func effectDivR(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{PReg(RAX), PReg(RDX)}, []Reg{PReg(RAX), PReg(RDX), inst.Src}, []PhysReg{RAX, RDX}
}

func effectMulR(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{PReg(RAX), PReg(RDX)}, []Reg{PReg(RAX), inst.Src}, []PhysReg{RAX, RDX}
}

func effectRepMovsb(_ *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{PReg(RDI), PReg(RSI), PReg(RCX)}, []Reg{PReg(RDI), PReg(RSI), PReg(RCX)}, []PhysReg{RDI, RSI, RCX}
}

func effectRepStosb(_ *MachInst) ([]Reg, []Reg, []PhysReg) {
	return []Reg{PReg(RDI), PReg(RCX)}, []Reg{PReg(RDI), PReg(RAX), PReg(RCX)}, []PhysReg{RDI, RCX}
}

func effectSyscall(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	uses := make([]Reg, 0, 1+len(inst.CallArgs))
	uses = append(uses, PReg(RAX))

	for _, reg := range inst.CallArgs {
		uses = append(uses, PReg(reg))
	}

	return []Reg{PReg(RAX)}, uses, []PhysReg{RAX, RCX, R11}
}

func effectParallelCopy(inst *MachInst) ([]Reg, []Reg, []PhysReg) {
	defs := make([]Reg, 0, len(inst.Copies))
	uses := make([]Reg, 0, len(inst.Copies))

	for _, cp := range inst.Copies {
		defs = append(defs, cp.Dst)
		uses = append(uses, cp.Src)
	}

	return defs, uses, nil
}

func runLinearScan(intervals []*liveInterval, fixed map[PhysReg]*liveInterval) int32 {
	unhandled := make([]*liveInterval, 0, len(intervals))

	for _, iv := range intervals {
		if len(iv.ranges) > 0 {
			unhandled = append(unhandled, iv)
		}
	}

	slices.SortFunc(unhandled, func(left, right *liveInterval) int {
		if left.start() != right.start() {
			return cmp.Compare(left.start(), right.start())
		}

		return cmp.Compare(left.vreg, right.vreg)
	})

	var (
		active     []*liveInterval
		inactive   []*liveInterval
		spillBytes int32
	)

	allocRegs := allocatableRegs()

	for _, current := range unhandled {
		curPos := current.start()
		active, inactive = advanceIntervals(active, inactive, curPos)

		if tryAllocateFreeReg(current, active, inactive, fixed, allocRegs) {
			active = append(active, current)

			continue
		}

		active, spillBytes = allocateBlockedReg(current, active, inactive, fixed, allocRegs, spillBytes)
	}

	return spillBytes
}

func advanceIntervals(active, inactive []*liveInterval, pos int) ([]*liveInterval, []*liveInterval) {
	nextActive := active[:0]

	for _, interval := range active {
		if interval.end() <= pos {
			continue
		}

		if !interval.covers(pos) {
			inactive = append(inactive, interval)

			continue
		}

		nextActive = append(nextActive, interval)
	}

	nextInactive := inactive[:0]

	for _, interval := range inactive {
		if interval.end() <= pos {
			continue
		}

		if interval.covers(pos) {
			nextActive = append(nextActive, interval)

			continue
		}

		nextInactive = append(nextInactive, interval)
	}

	return nextActive, nextInactive
}

func tryAllocateFreeReg(
	current *liveInterval,
	active []*liveInterval,
	inactive []*liveInterval,
	fixed map[PhysReg]*liveInterval,
	allocRegs []PhysReg,
) bool {
	freeUntil := computeRegFreeUntil(current, active, inactive, fixed, allocRegs)
	bestReg, bestFree := pickBestReg(allocRegs, freeUntil, 0)

	if bestReg == NoPhysReg || bestFree < current.end() {
		return false
	}

	current.assigned = bestReg

	return true
}

func computeRegFreeUntil(
	current *liveInterval,
	active, inactive []*liveInterval,
	fixed map[PhysReg]*liveInterval,
	allocRegs []PhysReg,
) map[PhysReg]int {
	freeUntil := make(map[PhysReg]int, len(allocRegs))
	for _, reg := range allocRegs {
		freeUntil[reg] = maxPosInfinity
	}

	for _, interval := range active {
		freeUntil[interval.assigned] = 0
	}

	for _, interval := range inactive {
		if hit := interval.nextIntersection(current); hit < freeUntil[interval.assigned] {
			freeUntil[interval.assigned] = hit
		}
	}

	for reg, fixedIv := range fixed {
		if hit := fixedIv.nextIntersection(current); hit < freeUntil[reg] {
			freeUntil[reg] = hit
		}
	}

	return freeUntil
}

func pickBestReg(allocRegs []PhysReg, score map[PhysReg]int, initBest int) (PhysReg, int) {
	bestReg := NoPhysReg
	bestScore := initBest

	for _, reg := range allocRegs {
		if score[reg] > bestScore {
			bestScore = score[reg]
			bestReg = reg
		}
	}

	return bestReg, bestScore
}

func allocateBlockedReg(
	current *liveInterval,
	active []*liveInterval,
	inactive []*liveInterval,
	fixed map[PhysReg]*liveInterval,
	allocRegs []PhysReg,
	spillBytes int32,
) ([]*liveInterval, int32) {
	curPos := current.start()
	nextUse := computeRegNextUse(current, curPos, active, inactive, fixed, allocRegs)
	bestReg, farthestUse := pickBestReg(allocRegs, nextUse, -1)

	if bestReg == NoPhysReg || farthestUse == 0 || current.nextUseAfter(curPos) >= farthestUse {
		spillBytes += slotSizeBytes
		current.spilled = true
		current.spillSlot = -spillBytes

		return active, spillBytes
	}

	nextActive, spillBytes := spillActiveReg(active, bestReg, spillBytes)
	current.assigned = bestReg

	return append(nextActive, current), spillBytes
}

func computeRegNextUse(
	current *liveInterval,
	curPos int,
	active, inactive []*liveInterval,
	fixed map[PhysReg]*liveInterval,
	allocRegs []PhysReg,
) map[PhysReg]int {
	nextUse := make(map[PhysReg]int, len(allocRegs))
	for _, reg := range allocRegs {
		nextUse[reg] = maxPosInfinity
	}

	for _, interval := range active {
		if use := interval.nextUseAfter(curPos); use < nextUse[interval.assigned] {
			nextUse[interval.assigned] = use
		}
	}

	for _, interval := range inactive {
		if interval.nextIntersection(current) < maxPosInfinity {
			if use := interval.nextUseAfter(curPos); use < nextUse[interval.assigned] {
				nextUse[interval.assigned] = use
			}
		}
	}

	for reg, fixedIv := range fixed {
		if fixedIv.nextIntersection(current) < maxPosInfinity {
			nextUse[reg] = 0
		}
	}

	return nextUse
}

func spillActiveReg(active []*liveInterval, victim PhysReg, spillBytes int32) ([]*liveInterval, int32) {
	nextActive := active[:0]

	for _, interval := range active {
		if interval.assigned == victim {
			spillBytes += slotSizeBytes
			interval.assigned = NoPhysReg
			interval.spilled = true
			interval.spillSlot = -spillBytes

			continue
		}

		nextActive = append(nextActive, interval)
	}

	return nextActive, spillBytes
}

func collectUsedCalleeSaved(intervals []*liveInterval) []PhysReg {
	usedSet := make(map[PhysReg]bool)

	for _, iv := range intervals {
		if !iv.spilled && iv.assigned != NoPhysReg && isCalleeSaved(iv.assigned) {
			usedSet[iv.assigned] = true
		}
	}

	order := []PhysReg{RBX, R12, R13, R14, R15}
	result := make([]PhysReg, 0, len(usedSet))

	for _, reg := range order {
		if usedSet[reg] {
			result = append(result, reg)
		}
	}

	return result
}

func buildVRegLocationMap(intervals []*liveInterval) []CopyLoc {
	locs := make([]CopyLoc, len(intervals))

	for idx, interval := range intervals {
		switch {
		case interval.spilled:
			locs[idx] = StackLoc(interval.spillSlot)
		case interval.assigned != NoPhysReg:
			locs[idx] = RegLoc(interval.assigned)
		default:
			locs[idx] = RegLoc(RAX)
		}
	}

	return locs
}

func resolveRegLoc(reg Reg, locOf []CopyLoc) CopyLoc {
	if reg.IsPhys {
		return RegLoc(reg.Phys)
	}

	return locOf[reg.Virt]
}

func rewriteFunction(machFunc *MachFunc, locOf []CopyLoc) {
	for blockIdx := range machFunc.Blocks {
		block := &machFunc.Blocks[blockIdx]
		rewritten := make([]MachInst, 0, len(block.Insts))

		for instIdx := range block.Insts {
			inst := block.Insts[instIdx]
			if inst.Op == MOpParallelCopy {
				pairs := make([]CopyPair, len(inst.Copies))
				for cpIdx, cp := range inst.Copies {
					pairs[cpIdx] = CopyPair{
						Dst: resolveRegLoc(cp.Dst, locOf),
						Src: resolveRegLoc(cp.Src, locOf),
					}
				}

				moves := ResolveParallelCopies(pairs, ScratchRegA, ScratchRegB)
				rewritten = append(rewritten, emitCopyMoveInsts(moves)...)

				continue
			}

			if inst.Op == MOpLeaStackSlot {
				inst.Op = MOpLeaMem
				inst.Src = PReg(RBP)
				inst.Disp = machFunc.SlotOffsets[inst.Disp]
			}

			rewritten = append(rewritten, rewriteSingleInst(inst, locOf)...)
		}

		block.Insts = rewritten
	}
}

func rewriteSingleInst(inst MachInst, locOf []CopyLoc) []MachInst {
	if inst.Op == MOpMovRR {
		dstLoc := resolveRegLoc(inst.Dst, locOf)
		srcLoc := resolveRegLoc(inst.Src, locOf)
		moves := ResolveParallelCopies([]CopyPair{{Dst: dstLoc, Src: srcLoc}}, ScratchRegA, ScratchRegB)

		return emitCopyMoveInsts(moves)
	}

	dstIsUse, dstIsDef := dstUseDefFlags(inst.Op)
	srcIsUse := srcUseFlag(inst.Op)

	pre, post := rewriteDstOperand(&inst, locOf, dstIsUse, dstIsDef)
	pre = append(pre, rewriteSrcOperand(&inst, locOf, srcIsUse)...)

	out := make([]MachInst, 0, len(pre)+1+len(post))
	out = append(out, pre...)
	out = append(out, inst)
	out = append(out, post...)

	return out
}

func rewriteDstOperand(inst *MachInst, locOf []CopyLoc, isUse, isDef bool) ([]MachInst, []MachInst) {
	if !inst.Dst.IsValid() || inst.Dst.IsPhys {
		return nil, nil
	}

	dstLoc := locOf[inst.Dst.Virt]
	if !dstLoc.IsStack {
		inst.Dst = PReg(dstLoc.Reg)

		return nil, nil
	}

	var (
		pre  []MachInst
		post []MachInst
	)

	if isUse {
		pre = append(pre, loadStackInst(ScratchRegA, dstLoc.Offset))
	}

	inst.Dst = PReg(ScratchRegA)

	if isDef {
		post = append(post, storeStackInst(dstLoc.Offset, ScratchRegA))
	}

	return pre, post
}

func rewriteSrcOperand(inst *MachInst, locOf []CopyLoc, isUse bool) []MachInst {
	if !inst.Src.IsValid() || inst.Src.IsPhys {
		return nil
	}

	srcLoc := locOf[inst.Src.Virt]
	if !srcLoc.IsStack {
		inst.Src = PReg(srcLoc.Reg)

		return nil
	}

	inst.Src = PReg(ScratchRegB)

	if isUse {
		return []MachInst{loadStackInst(ScratchRegB, srcLoc.Offset)}
	}

	return nil
}

type dstAccess struct {
	isUse bool
	isDef bool
}

func dstUseDefFlags(machOp MachOp) (bool, bool) {
	table := [...]dstAccess{
		MOpMovRR:        {isUse: false, isDef: true},
		MOpMovRI:        {isUse: false, isDef: true},
		MOpMovLoad:      {isUse: false, isDef: true},
		MOpLeaRip:       {isUse: false, isDef: true},
		MOpLeaMem:       {isUse: false, isDef: true},
		MOpLeaStackSlot: {isUse: false, isDef: true},
		MOpSetCC:        {isUse: false, isDef: true},
		MOpFloatSetCC:   {isUse: false, isDef: true},
		MOpMovXMMToGPR:  {isUse: false, isDef: true},
		MOpMovZX:        {isUse: false, isDef: true},
		MOpMovSX:        {isUse: false, isDef: true},
		MOpPop:          {isUse: false, isDef: true},
		MOpAddRR:        {isUse: true, isDef: true},
		MOpAddRI:        {isUse: true, isDef: true},
		MOpSubRR:        {isUse: true, isDef: true},
		MOpSubRI:        {isUse: true, isDef: true},
		MOpIMulRR:       {isUse: true, isDef: true},
		MOpAndRR:        {isUse: true, isDef: true},
		MOpOrRR:         {isUse: true, isDef: true},
		MOpXorRR:        {isUse: true, isDef: true},
		MOpNotR:         {isUse: true, isDef: true},
		MOpShlCL:        {isUse: true, isDef: true},
		MOpShrCL:        {isUse: true, isDef: true},
		MOpSarCL:        {isUse: true, isDef: true},
		MOpFloatBin:     {isUse: true, isDef: true},
		MOpMovStore:     {isUse: true, isDef: false},
		MOpCmpRR:        {isUse: true, isDef: false},
		MOpCmpRI:        {isUse: true, isDef: false},
		MOpTestRR:       {isUse: true, isDef: false},
		MOpFloatCmp:     {isUse: true, isDef: false},
	}

	if int(machOp) >= len(table) {
		return false, false
	}

	access := table[machOp]

	return access.isUse, access.isDef
}

func srcUseFlag(machOp MachOp) bool {
	table := [...]bool{
		MOpMovRR:       true,
		MOpMovLoad:     true,
		MOpMovStore:    true,
		MOpLeaMem:      true,
		MOpAddRR:       true,
		MOpSubRR:       true,
		MOpIMulRR:      true,
		MOpMulR:        true,
		MOpIMul1R:      true,
		MOpIDivR:       true,
		MOpDivR:        true,
		MOpAndRR:       true,
		MOpOrRR:        true,
		MOpXorRR:       true,
		MOpCmpRR:       true,
		MOpTestRR:      true,
		MOpFloatBin:    true,
		MOpFloatCmp:    true,
		MOpMovGPRToXMM: true,
		MOpMovZX:       true,
		MOpMovSX:       true,
		MOpPush:        true,
		MOpCallReg:     true,
	}

	if int(machOp) >= len(table) {
		return false
	}

	return table[machOp]
}

func loadStackInst(dst PhysReg, offset int32) MachInst {
	return MachInst{
		Op:          MOpMovLoad,
		Size:        Size64,
		Dst:         PReg(dst),
		Src:         PReg(RBP),
		Imm:         0,
		Disp:        offset,
		CC:          CCO,
		Sym:         "",
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func storeStackInst(offset int32, src PhysReg) MachInst {
	return MachInst{
		Op:          MOpMovStore,
		Size:        Size64,
		Dst:         PReg(RBP),
		Src:         PReg(src),
		Imm:         0,
		Disp:        offset,
		CC:          CCO,
		Sym:         "",
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func insertPrologueEpilogue(machFunc *MachFunc) {
	if len(machFunc.Blocks) == 0 {
		return
	}

	machFunc.Blocks[0].Insts = append(buildPrologueInsts(machFunc), machFunc.Blocks[0].Insts...)

	for blockIdx := range machFunc.Blocks {
		block := &machFunc.Blocks[blockIdx]
		block.Insts = expandBlockEpilogues(machFunc, block.Insts)
	}
}

func buildPrologueInsts(machFunc *MachFunc) []MachInst {
	prologue := make([]MachInst, 0, prologueExtra+len(machFunc.CalleeSaved))
	prologue = append(prologue, makePushInst(RBP), makeMovRRInst(RBP, RSP))

	for _, reg := range machFunc.CalleeSaved {
		prologue = append(prologue, makePushInst(reg))
	}

	if machFunc.FrameSize > 0 {
		prologue = append(prologue, makeSubRI(RSP, int64(machFunc.FrameSize)))
	}

	return prologue
}

func expandBlockEpilogues(machFunc *MachFunc, insts []MachInst) []MachInst {
	expanded := make([]MachInst, 0, len(insts)+len(machFunc.CalleeSaved)+epilogueExtra)

	for _, inst := range insts {
		if inst.Op != MOpRet {
			expanded = append(expanded, inst)

			continue
		}

		if machFunc.FrameSize > 0 {
			expanded = append(expanded, makeAddRI(RSP, int64(machFunc.FrameSize)))
		}

		for _, reg := range slices.Backward(machFunc.CalleeSaved) {
			expanded = append(expanded, makePopInst(reg))
		}

		expanded = append(expanded, makePopInst(RBP), inst)
	}

	return expanded
}

func clampInt32(val int) int32 {
	if val <= 0 {
		return 0
	}

	if val > math.MaxInt32 {
		return math.MaxInt32
	}

	return int32(val)
}

func clampUint64Int32(val uint64) int32 {
	if val > math.MaxInt32 {
		return math.MaxInt32
	}

	return int32(val)
}

func makePushInst(reg PhysReg) MachInst {
	return MachInst{
		Op:          MOpPush,
		Size:        Size64,
		Dst:         NoReg(),
		Src:         PReg(reg),
		Imm:         0,
		Disp:        0,
		CC:          CCO,
		Sym:         "",
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func makePopInst(reg PhysReg) MachInst {
	return MachInst{
		Op:          MOpPop,
		Size:        Size64,
		Dst:         PReg(reg),
		Src:         NoReg(),
		Imm:         0,
		Disp:        0,
		CC:          CCO,
		Sym:         "",
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func makeMovRRInst(dst, src PhysReg) MachInst {
	return MachInst{
		Op:          MOpMovRR,
		Size:        Size64,
		Dst:         PReg(dst),
		Src:         PReg(src),
		Imm:         0,
		Disp:        0,
		CC:          CCO,
		Sym:         "",
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func alignUpInt32(value, align int32) int32 {
	if align <= 1 {
		return value
	}

	rem := value % align
	if rem == 0 {
		return value
	}

	return value + (align - rem)
}
