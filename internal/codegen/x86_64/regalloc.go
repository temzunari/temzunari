package x86_64

// regalloc.go implements SSA Linear Scan Register Allocation following
// Christian Wimmer and Michael Franz (CGO 2010),
// "Linear Scan Register Allocation on SSA Form"
// (https://doi.org/10.1145/1772954.1772979).

import (
	"cmp"
	"fmt"
	"math"
	"math/bits"
	"slices"

	"github.com/temzunari/temzunari/internal/ir"
)

const (
	slotSizeBytes    = 8
	xmmSlotSizeBytes = 16
	stackAlign16     = 16
	stackProbePage   = 4096
	instStep         = 2
	maxPosInfinity   = math.MaxInt32
	prologueExtra    = 3
	epilogueExtra    = 2
	bitsPerWord      = 64
	numGPRRegs       = 16
)

type liveRange struct {
	start int
	end   int
}

type liveInterval struct {
	vreg        VReg
	bank        RegBank
	isFixed     bool
	phys        PhysReg
	ranges      []liveRange
	needsSort   bool
	uses        []int
	assigned    PhysReg
	spilled     bool
	spillSlot   int32
	canRemat    bool
	remat       bool
	rematImm    int64
	hintReg     PhysReg
	hintVReg    VReg
	hasHintVReg bool
}

type rematInfo struct {
	isRemat bool
	imm     int64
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

// addRange records [startPos, endPos) in descending-order storage during reverse block
// traversal so prepending earlier ranges is O(1) amortized instead of O(B^2) slices.Insert(0).
// Call finalizeRanges once all ranges have been added to restore ascending order.
func (iv *liveInterval) addRange(startPos, endPos int) {
	if endPos < startPos {
		return
	}

	if len(iv.ranges) == 0 {
		iv.ranges = append(iv.ranges, liveRange{start: startPos, end: endPos})

		return
	}

	if !iv.needsSort && iv.tryAddRangeDesc(startPos, endPos) {
		return
	}

	iv.ranges = append(iv.ranges, liveRange{start: startPos, end: endPos})
	iv.needsSort = true
}

func (iv *liveInterval) tryAddRangeDesc(startPos, endPos int) bool {
	count := len(iv.ranges)
	last := &iv.ranges[count-1]

	if endPos < last.start {
		iv.ranges = append(iv.ranges, liveRange{start: startPos, end: endPos})

		return true
	}

	if startPos > last.end || (count > 1 && endPos >= iv.ranges[count-2].start) {
		return false
	}

	if startPos < last.start {
		last.start = startPos
	}

	if endPos > last.end {
		last.end = endPos
	}

	return true
}

func (iv *liveInterval) shrinkBlockStart(blockFrom, instPos int) {
	if !iv.needsSort {
		if n := len(iv.ranges); n > 0 && iv.ranges[n-1].start == blockFrom {
			iv.ranges[n-1].start = instPos

			return
		}

		iv.addRange(instPos, instPos+1)

		return
	}

	for idx := len(iv.ranges) - 1; idx >= 0; idx-- {
		if iv.ranges[idx].start == blockFrom {
			iv.ranges[idx].start = instPos

			return
		}
	}

	iv.addRange(instPos, instPos+1)
}

func (iv *liveInterval) finalizeRanges() {
	if len(iv.ranges) <= 1 {
		iv.needsSort = false

		return
	}

	if iv.needsSort {
		iv.normalizeRanges()
		iv.needsSort = false

		return
	}

	slices.Reverse(iv.ranges)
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
	low, high := 0, len(iv.ranges)
	for low < high {
		mid := int(uint(low+high) >> 1)
		if iv.ranges[mid].end <= pos {
			low = mid + 1
		} else {
			high = mid
		}
	}

	return low < len(iv.ranges) && pos >= iv.ranges[low].start && pos < iv.ranges[low].end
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
	idx, _ := slices.BinarySearch(iv.uses, pos)
	if idx < len(iv.uses) {
		return iv.uses[idx]
	}

	return maxPosInfinity
}

// AllocateRegisters runs Wimmer & Franz (2010) SSA Linear Scan register allocation,
// resolves all parallel copies via Windmill, and wraps machFunc with a System V AMD64
// 16-byte-aligned prologue and epilogue.
func AllocateRegisters(machFunc *MachFunc) error {
	if machFunc == nil || len(machFunc.Blocks) == 0 || machFunc.Naked {
		return nil
	}

	eliminateDeadVirtualInsts(machFunc)

	_, err := allocateAndRewriteFunc(machFunc)
	if err != nil {
		return err
	}

	insertPrologueEpilogue(machFunc)
	RunPeephole(machFunc)

	return nil
}

func allocateAndRewriteFunc(machFunc *MachFunc) ([][]instRewriteSpan, error) {
	intervals, fixed := buildLiveIntervals(machFunc)
	collectHintsAndRemat(machFunc, intervals)
	spillBytes := runLinearScan(intervals, fixed)

	usedCallee := collectUsedCalleeSaved(intervals)
	machFunc.CalleeSaved = usedCallee

	needsCopyScratch := funcNeedsParallelCopyScratch(machFunc)

	copyScratchOff, err := layoutStackFrame(machFunc, intervals, usedCallee, spillBytes, needsCopyScratch)
	if err != nil {
		return nil, err
	}

	locOf := buildVRegLocationMap(intervals)
	rematOf := buildVRegRematMap(intervals)

	return rewriteFunctionWithSpans(machFunc, locOf, rematOf, copyScratchOff), nil
}

func layoutStackFrame(
	machFunc *MachFunc,
	intervals []*liveInterval,
	usedCallee []PhysReg,
	spillBytes int32,
	needsCopyScratch bool,
) (int32, error) {
	if machFunc.OmitFramePointer {
		return layoutRSPStackFrame(machFunc, intervals, usedCallee, spillBytes, needsCopyScratch)
	}

	calleeSaveBytes, err := checkedMulInt32(int64(len(usedCallee)), slotSizeBytes)
	if err != nil {
		return 0, err
	}

	alignedTotal, copyScratchOff, err := placeFrameLocalsAndSpills(
		machFunc, intervals, calleeSaveBytes, spillBytes, needsCopyScratch,
	)
	if err != nil {
		return 0, err
	}

	machFunc.FrameSize = alignedTotal - calleeSaveBytes

	return copyScratchOff, nil
}

func layoutRSPStackFrame(
	machFunc *MachFunc,
	intervals []*liveInterval,
	usedCallee []PhysReg,
	spillBytes int32,
	needsCopyScratch bool,
) (int32, error) {
	// Pure leaf functions with no stack slots, spills, callee-saved regs, or calls need no frame.
	if isFramelessLeaf(machFunc, usedCallee, spillBytes, needsCopyScratch) {
		machFunc.SlotOffsets = nil
		machFunc.FrameSize = 0

		return 0, nil
	}

	calleeSaveBytes, err := checkedMulInt32(int64(len(usedCallee)), slotSizeBytes)
	if err != nil {
		return 0, err
	}

	// Anchor frame offsets at CFA (entry RSP + 8, always 16-byte aligned):
	// [CFA - 8] holds return address; [CFA - 8 - 8*K] holds callee-saved regs.
	slotStart, err := checkedAddInt32(slotSizeBytes, calleeSaveBytes)
	if err != nil {
		return 0, err
	}

	alignedFromCFA, copyScratchOff, err := placeFrameLocalsAndSpills(
		machFunc, intervals, slotStart, spillBytes, needsCopyScratch,
	)
	if err != nil {
		return 0, err
	}

	// alignedFromCFA = 8 (retaddr) + calleeSaveBytes + FrameSize, keeping RSP 16B-aligned.
	machFunc.FrameSize = alignedFromCFA - slotSizeBytes - calleeSaveBytes

	return copyScratchOff, nil
}

func isFramelessLeaf(machFunc *MachFunc, usedCallee []PhysReg, spillBytes int32, needsCopyScratch bool) bool {
	return len(usedCallee) == 0 && len(machFunc.StackSlots) == 0 && spillBytes == 0 &&
		!machFunc.UseStackProtector && !needsCopyScratch && !funcHasCall(machFunc)
}

func funcNeedsParallelCopyScratch(machFunc *MachFunc) bool {
	for blkIdx := range machFunc.Blocks {
		for instIdx := range machFunc.Blocks[blkIdx].Insts {
			inst := &machFunc.Blocks[blkIdx].Insts[instIdx]
			if inst.Op != MOpParallelCopy {
				continue
			}

			for _, cp := range inst.Copies {
				if isScratchPhysOperand(cp.Dst) || isScratchPhysOperand(cp.Src) {
					return true
				}
			}
		}
	}

	return false
}

func isScratchPhysOperand(reg Reg) bool {
	return reg.IsPhys && (reg.Phys == ScratchRegA || reg.Phys == ScratchRegB)
}

const parallelCopyScratchSlots = 3

func placeFrameLocalsAndSpills(
	machFunc *MachFunc,
	intervals []*liveInterval,
	slotStart, spillBytes int32,
	needsCopyScratch bool,
) (int32, int32, error) {
	slotStart, err := reserveCanarySlot(machFunc, slotStart)
	if err != nil {
		return 0, 0, err
	}

	slotCursor, err := placeUserSlotsAndSpills(machFunc, intervals, slotStart)
	if err != nil {
		return 0, 0, err
	}

	totalLocal, err := checkedAddInt32(slotCursor, spillBytes)
	if err != nil {
		return 0, 0, err
	}

	totalLocal, copyScratchOff, err := reserveParallelCopyScratch(totalLocal, needsCopyScratch)
	if err != nil {
		return 0, 0, err
	}

	aligned, err := checkedAlignUpInt32(totalLocal, stackAlign16)
	if err != nil {
		return 0, 0, err
	}

	return aligned, copyScratchOff, nil
}

func reserveCanarySlot(machFunc *MachFunc, slotStart int32) (int32, error) {
	if !machFunc.UseStackProtector || len(machFunc.StackSlots) == 0 {
		return slotStart, nil
	}

	nextCur, err := checkedAddInt32(slotStart, slotSizeBytes)
	if err != nil {
		return 0, err
	}

	machFunc.HasCanary = true
	machFunc.CanaryOffset = -nextCur

	return nextCur, nil
}

func placeUserSlotsAndSpills(machFunc *MachFunc, intervals []*liveInterval, slotStart int32) (int32, error) {
	slotCursor, slotOffsets, err := layoutStackSlots(machFunc.StackSlots, slotStart)
	if err != nil {
		return 0, err
	}

	if hasSpilledXMM(intervals) {
		slotCursor, err = checkedAlignUpInt32(slotCursor, stackAlign16)
		if err != nil {
			return 0, err
		}
	}

	machFunc.SlotOffsets = slotOffsets

	err = shiftSpillSlots(intervals, slotCursor)
	if err != nil {
		return 0, err
	}

	return slotCursor, nil
}

func reserveParallelCopyScratch(totalLocal int32, needsCopyScratch bool) (int32, int32, error) {
	if !needsCopyScratch {
		return totalLocal, 0, nil
	}

	nextLocal, err := checkedAddInt32(totalLocal, parallelCopyScratchSlots*slotSizeBytes)
	if err != nil {
		return 0, 0, err
	}

	return nextLocal, -nextLocal, nil
}

func hasSpilledXMM(intervals []*liveInterval) bool {
	for _, iv := range intervals {
		if iv.spilled && !iv.remat && iv.bank == BankXMM {
			return true
		}
	}

	return false
}

func funcHasCall(machFunc *MachFunc) bool {
	for blkIdx := range machFunc.Blocks {
		for instIdx := range machFunc.Blocks[blkIdx].Insts {
			op := machFunc.Blocks[blkIdx].Insts[instIdx].Op
			if op == MOpCallSym || op == MOpCallReg {
				return true
			}
		}
	}

	return false
}

func layoutStackSlots(slots []ir.StackSlot, initCursor int32) (int32, []int32, error) {
	slotCursor := initCursor
	slotOffsets := make([]int32, len(slots))

	for idx, slot := range slots {
		nextCursor, err := placeStackSlot(slotCursor, slot)
		if err != nil {
			return 0, nil, err
		}

		slotCursor = nextCursor
		slotOffsets[idx] = -slotCursor
	}

	slotCursor, err := checkedAlignUpInt32(slotCursor, slotSizeBytes)
	if err != nil {
		return 0, nil, err
	}

	return slotCursor, slotOffsets, nil
}

func placeStackSlot(cursor int32, slot ir.StackSlot) (int32, error) {
	align, err := checkedAlignInt32(slot.Align)
	if err != nil {
		return 0, err
	}

	size, err := checkedSizeInt32(slot.Size)
	if err != nil {
		return 0, err
	}

	allocSize := size
	if align > stackAlign16 {
		allocSize, err = checkedAddInt32(size, align-1)
		if err != nil {
			return 0, err
		}

		align = stackAlign16
	}

	nextCursor, err := checkedAddInt32(cursor, allocSize)
	if err != nil {
		return 0, err
	}

	return checkedAlignUpInt32(nextCursor, align)
}

func shiftSpillSlots(intervals []*liveInterval, slotCursor int32) error {
	for _, interval := range intervals {
		if !interval.spilled || interval.remat {
			continue
		}

		if int64(interval.spillSlot)-int64(slotCursor) < math.MinInt32 {
			return fmt.Errorf("%w: spill slot offset underflows int32", ErrRegAlloc)
		}

		interval.spillSlot -= slotCursor
	}

	return nil
}

func checkedAddInt32(lhs, rhs int32) (int32, error) {
	sum := int64(lhs) + int64(rhs)
	if sum < 0 || sum > math.MaxInt32 {
		return 0, fmt.Errorf("%w: stack frame size overflow", ErrRegAlloc)
	}

	return int32(sum), nil
}

func checkedMulInt32(lhs, rhs int64) (int32, error) {
	prod := lhs * rhs
	if prod < 0 || prod > math.MaxInt32 {
		return 0, fmt.Errorf("%w: stack frame size overflow", ErrRegAlloc)
	}

	return int32(prod), nil
}

func checkedAlignInt32(val uint64) (int32, error) {
	if val <= 1 {
		return 1, nil
	}

	if val > math.MaxInt32 || (val&(val-1)) != 0 {
		return 0, fmt.Errorf("%w: invalid stack slot alignment %d", ErrRegAlloc, val)
	}

	return int32(val), nil
}

func checkedSizeInt32(val uint64) (int32, error) {
	if val <= 1 {
		return 1, nil
	}

	if val > math.MaxInt32 {
		return 0, fmt.Errorf("%w: stack slot size %d exceeds 2 GiB", ErrRegAlloc, val)
	}

	return int32(val), nil
}

func checkedAlignUpInt32(val, align int32) (int32, error) {
	if align <= 1 {
		return val, nil
	}

	rem := int64(val) % int64(align)
	if rem == 0 {
		return val, nil
	}

	aligned := int64(val) + (int64(align) - rem)
	if aligned < 0 || aligned > math.MaxInt32 {
		return 0, fmt.Errorf("%w: aligned stack frame overflows int32", ErrRegAlloc)
	}

	return clampInt32(int(aligned)), nil
}

func buildLiveIntervals(machFunc *MachFunc) ([]*liveInterval, [numPhysRegs]*liveInterval) {
	blockStart, blockEnd := computeBlockPositions(machFunc)
	_, liveOut, wordsPerBlock := computeBlockLiveness(machFunc)
	intervals, fixed := initIntervals(machFunc)

	for blockIdx := len(machFunc.Blocks) - 1; blockIdx >= 0; blockIdx-- {
		base := blockIdx * wordsPerBlock
		recordBlockIntervals(
			&machFunc.Blocks[blockIdx],
			blockIdx == 0,
			blockStart[blockIdx],
			blockEnd[blockIdx],
			liveOut[base:base+wordsPerBlock],
			intervals,
			&fixed,
		)
	}

	for _, interval := range intervals {
		interval.finalizeRanges()

		if len(interval.uses) > 1 {
			slices.Sort(interval.uses)
		}
	}

	for _, fixedIv := range fixed {
		if fixedIv != nil {
			fixedIv.finalizeRanges()
		}
	}

	return intervals, fixed
}

func computeBlockPositions(machFunc *MachFunc) ([]int, []int) {
	numBlocks := len(machFunc.Blocks)
	blockStart := make([]int, numBlocks)
	blockEnd := make([]int, numBlocks)
	pos := 0

	for blockIdx := range machFunc.Blocks {
		blockStart[blockIdx] = pos
		pos += instStep * (len(machFunc.Blocks[blockIdx].Insts) + 1)
		blockEnd[blockIdx] = pos
	}

	return blockStart, blockEnd
}

func initIntervals(machFunc *MachFunc) ([]*liveInterval, [numPhysRegs]*liveInterval) {
	intervals := make([]*liveInterval, machFunc.NextVReg)
	for vreg := range machFunc.NextVReg {
		intervals[vreg] = &liveInterval{
			vreg: vreg, bank: machFunc.BankOf(vreg), isFixed: false, phys: NoPhysReg,
			ranges: nil, needsSort: false, uses: nil, assigned: NoPhysReg, spilled: false, spillSlot: 0,
			canRemat: false, remat: false, rematImm: 0,
			hintReg: NoPhysReg, hintVReg: 0, hasHintVReg: false,
		}
	}

	var fixed [numPhysRegs]*liveInterval

	for _, phys := range allocatableRegsArray() {
		fixed[phys] = &liveInterval{
			vreg: 0, bank: BankGPR, isFixed: true, phys: phys,
			ranges: nil, needsSort: false, uses: nil, assigned: phys, spilled: false, spillSlot: 0,
			canRemat: false, remat: false, rematImm: 0,
			hintReg: NoPhysReg, hintVReg: 0, hasHintVReg: false,
		}
	}

	for _, phys := range allocatableXMMRegsArray() {
		fixed[phys] = &liveInterval{
			vreg: 0, bank: BankXMM, isFixed: true, phys: phys,
			ranges: nil, needsSort: false, uses: nil, assigned: phys, spilled: false, spillSlot: 0,
			canRemat: false, remat: false, rematImm: 0,
			hintReg: NoPhysReg, hintVReg: 0, hasHintVReg: false,
		}
	}

	return intervals, fixed
}

func recordBlockIntervals(
	block *MachBlock,
	isEntry bool,
	bFrom, bTo int,
	blockLiveOut []uint64,
	intervals []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
) {
	for wordIdx, word := range blockLiveOut {
		for word != 0 {
			vregIdx := wordIdx*bitsPerWord + bits.TrailingZeros64(word)
			if vregIdx >= 0 && vregIdx < len(intervals) {
				intervals[vregIdx].addRange(bFrom, bTo)
			}

			word &= word - 1
		}
	}

	var (
		physLastUse [numPhysRegs]int
		hasPhysUse  [numPhysRegs]bool
	)

	for instIdx := len(block.Insts) - 1; instIdx >= 0; instIdx-- {
		instPos := bFrom + instStep*(instIdx+1)
		recordInstIntervals(&block.Insts[instIdx], instPos, bFrom, intervals, fixed, &physLastUse, &hasPhysUse)
	}

	if isEntry {
		addEntryPhysRanges(bFrom, &physLastUse, &hasPhysUse, fixed)
	}
}

func addEntryPhysRanges(
	bFrom int,
	physLastUse *[numPhysRegs]int,
	hasPhysUse *[numPhysRegs]bool,
	fixed *[numPhysRegs]*liveInterval,
) {
	for phys := range numPhysRegs {
		if hasPhysUse[phys] && fixed[phys] != nil && physLastUse[phys] > bFrom {
			fixed[phys].addRange(bFrom, physLastUse[phys])
		}
	}
}

func isEarlyClobberOp(machOp MachOp) bool {
	ops := [...]bool{
		MOpAtomicRmwBit:  true,
		MOpAtomicCmpXchg: true,
		MOpDivR:          true,
		MOpIDivR:         true,
		MOpFloatBin:      true,
		MOpFloatCmp:      true,
	}

	return int(machOp) < len(ops) && ops[machOp]
}

func recordInstIntervals(
	inst *MachInst,
	instPos int,
	blockFrom int,
	intervals []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	physLastUse *[numPhysRegs]int,
	hasPhysUse *[numPhysRegs]bool,
) {
	eff := instRegEffects(inst)

	recordDefIntervals(eff.defsSlice(), instPos, blockFrom, intervals, fixed, physLastUse, hasPhysUse)

	for _, phys := range eff.clobbers[:eff.numClobbers] {
		if int(phys) < numPhysRegs && fixed[phys] != nil {
			endPos := instPos + 1
			if hasPhysUse[phys] && physLastUse[phys] > endPos {
				endPos = physLastUse[phys]
			}

			fixed[phys].addRange(instPos, endPos)

			hasPhysUse[phys] = false
		}
	}

	useEnd := instPos
	if isEarlyClobberOp(inst.Op) {
		useEnd = instPos + 1
	}

	recordUseIntervals(eff.usesSlice(), instPos, useEnd, blockFrom, intervals, fixed, physLastUse, hasPhysUse)
}

func recordDefIntervals(
	defs []Reg,
	instPos int,
	blockFrom int,
	intervals []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	physLastUse *[numPhysRegs]int,
	hasPhysUse *[numPhysRegs]bool,
) {
	for _, reg := range defs {
		if reg.IsPhys {
			if int(reg.Phys) < numPhysRegs && fixed[reg.Phys] != nil {
				endPos := instPos + 1
				if hasPhysUse[reg.Phys] && physLastUse[reg.Phys] > endPos {
					endPos = physLastUse[reg.Phys]
				}

				fixed[reg.Phys].addRange(instPos, endPos)

				hasPhysUse[reg.Phys] = false
			}

			continue
		}

		interval := intervals[reg.Virt]
		interval.shrinkBlockStart(blockFrom, instPos)
		interval.uses = append(interval.uses, instPos)
	}
}

func recordUseIntervals(
	uses []Reg,
	instPos int,
	useEnd int,
	blockFrom int,
	intervals []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	physLastUse *[numPhysRegs]int,
	hasPhysUse *[numPhysRegs]bool,
) {
	for _, reg := range uses {
		if reg.IsPhys {
			if int(reg.Phys) < numPhysRegs && fixed[reg.Phys] != nil {
				fixed[reg.Phys].addRange(instPos-1, useEnd)

				if !hasPhysUse[reg.Phys] || useEnd > physLastUse[reg.Phys] {
					physLastUse[reg.Phys] = useEnd
					hasPhysUse[reg.Phys] = true
				}
			}

			continue
		}

		interval := intervals[reg.Virt]
		interval.addRange(blockFrom, useEnd)
		interval.uses = append(interval.uses, instPos)
	}
}

func collectHintsAndRemat(machFunc *MachFunc, intervals []*liveInterval) {
	defCount := make([]int, len(intervals))

	for blockIdx := range machFunc.Blocks {
		blk := &machFunc.Blocks[blockIdx]
		for _, param := range blk.Params {
			defCount[param] += 2
		}

		for instIdx := range blk.Insts {
			recordHintsAndDefsForInst(&blk.Insts[instIdx], intervals, defCount)
		}
	}

	for idx, iv := range intervals {
		if defCount[idx] != 1 {
			iv.canRemat = false
		}
	}
}

func recordHintsAndDefsForInst(inst *MachInst, intervals []*liveInterval, defCount []int) {
	eff := instRegEffects(inst)
	for _, def := range eff.defsSlice() {
		if !def.IsPhys {
			defCount[def.Virt]++
		}
	}

	if inst.Op == MOpMovRI {
		recordRematCandidate(inst, intervals)

		return
	}

	if inst.Op == MOpMovRR || inst.Op == MOpMovXMMRR {
		recordCopyHint(inst.Dst, inst.Src, intervals)

		return
	}

	if inst.Op == MOpParallelCopy {
		for _, copyItem := range inst.Copies {
			recordCopyHint(copyItem.Dst, copyItem.Src, intervals)
		}
	}
}

func recordRematCandidate(inst *MachInst, intervals []*liveInterval) {
	if inst.Dst.IsPhys || !inst.Dst.IsValid() {
		return
	}

	interval := intervals[inst.Dst.Virt]
	if interval.bank == BankGPR && inst.Imm >= math.MinInt32 && inst.Imm <= math.MaxInt32 {
		interval.canRemat = true
		interval.rematImm = inst.Imm
	}
}

func recordCopyHint(dst, src Reg, intervals []*liveInterval) {
	if !dst.IsValid() || !src.IsValid() {
		return
	}

	if dst.IsPhys != src.IsPhys {
		recordPhysVRegHint(dst, src, intervals)

		return
	}

	if dst.IsPhys || dst.Virt == src.Virt {
		return
	}

	dstIv := intervals[dst.Virt]
	srcIv := intervals[src.Virt]

	if dstIv.bank != srcIv.bank {
		return
	}

	if !dstIv.hasHintVReg {
		dstIv.hintVReg = src.Virt
		dstIv.hasHintVReg = true
	}

	if !srcIv.hasHintVReg {
		srcIv.hintVReg = dst.Virt
		srcIv.hasHintVReg = true
	}
}

func recordPhysVRegHint(dst, src Reg, intervals []*liveInterval) {
	if !dst.IsPhys {
		assignPhysHint(intervals[dst.Virt], src.Phys)

		return
	}

	assignPhysHint(intervals[src.Virt], dst.Phys)
}

func assignPhysHint(interval *liveInterval, phys PhysReg) {
	if interval.hintReg == NoPhysReg && isAllocatableInBank(phys, interval.bank) {
		interval.hintReg = phys
	}
}

func isAllocatableInBank(reg PhysReg, bank RegBank) bool {
	if bank == BankXMM {
		return reg >= XMM0 && reg <= XMM13
	}

	return reg < numGPRRegs && reg != RSP && reg != RBP && reg != ScratchRegA && reg != ScratchRegB
}

func computeBlockLiveness(machFunc *MachFunc) ([]uint64, []uint64, int) {
	numBlocks := len(machFunc.Blocks)
	words := (int(machFunc.NextVReg) + bitsPerWord - 1) / bitsPerWord

	if words == 0 {
		return nil, nil, 0
	}

	liveGen, liveKill := computeGenKill(machFunc, words)
	liveIn := make([]uint64, numBlocks*words)
	liveOut := make([]uint64, numBlocks*words)

	changed := true
	for changed {
		changed = iterateLivenessPass(machFunc, words, liveGen, liveKill, liveIn, liveOut)
	}

	return liveIn, liveOut, words
}

func computeGenKill(machFunc *MachFunc, words int) ([]uint64, []uint64) {
	numBlocks := len(machFunc.Blocks)
	liveGen := make([]uint64, numBlocks*words)
	liveKill := make([]uint64, numBlocks*words)

	for blockIdx := range machFunc.Blocks {
		base := blockIdx * words
		gen := liveGen[base : base+words]
		kill := liveKill[base : base+words]

		for instIdx := range machFunc.Blocks[blockIdx].Insts {
			eff := instRegEffects(&machFunc.Blocks[blockIdx].Insts[instIdx])
			for _, use := range eff.usesSlice() {
				if !use.IsPhys {
					wordIdx := int(use.Virt) / bitsPerWord
					mask := uint64(1) << (uint(use.Virt) % bitsPerWord)

					if (kill[wordIdx] & mask) == 0 {
						gen[wordIdx] |= mask
					}
				}
			}

			for _, def := range eff.defsSlice() {
				if !def.IsPhys {
					wordIdx := int(def.Virt) / bitsPerWord
					kill[wordIdx] |= uint64(1) << (uint(def.Virt) % bitsPerWord)
				}
			}
		}
	}

	return liveGen, liveKill
}

func iterateLivenessPass(
	machFunc *MachFunc,
	words int,
	liveGen, liveKill, liveIn, liveOut []uint64,
) bool {
	changed := false

	for blockIdx, block := range slices.Backward(machFunc.Blocks) {
		base := blockIdx * words
		blkOut := liveOut[base : base+words]
		blkIn := liveIn[base : base+words]
		blkGen := liveGen[base : base+words]
		blkKill := liveKill[base : base+words]

		for _, succ := range block.Succs {
			succBase := succ * words
			if unionBitset(blkOut, liveIn[succBase:succBase+words], nil) {
				changed = true
			}
		}

		if unionBitset(blkIn, blkGen, nil) {
			changed = true
		}

		if unionBitset(blkIn, blkOut, blkKill) {
			changed = true
		}
	}

	return changed
}

func unionBitset(dst, src, exclude []uint64) bool {
	changed := false

	if exclude == nil {
		for idx, word := range src {
			next := dst[idx] | word
			if next != dst[idx] {
				dst[idx] = next
				changed = true
			}
		}

		return changed
	}

	for idx, word := range src {
		next := dst[idx] | (word &^ exclude[idx])
		if next != dst[idx] {
			dst[idx] = next
			changed = true
		}
	}

	return changed
}

const (
	maxEffectDefs = 8
	maxEffectUses = 16
)

// regEffects holds per-instruction register defs, uses, and clobbers in stack-allocated
// fixed arrays to eliminate 3 heap slice allocations per instruction during liveness/regalloc.
type regEffects struct {
	defs        [maxEffectDefs]Reg
	uses        [maxEffectUses]Reg
	clobbers    [numPhysRegs]PhysReg
	numDefs     int
	numUses     int
	numClobbers int
	extraDefs   []Reg
	extraUses   []Reg
}

func (eff *regEffects) addDef(reg Reg) {
	if eff.numDefs < len(eff.defs) {
		eff.defs[eff.numDefs] = reg
		eff.numDefs++

		return
	}

	eff.extraDefs = append(eff.extraDefs, reg)
}

func (eff *regEffects) addUse(reg Reg) {
	if eff.numUses < len(eff.uses) {
		eff.uses[eff.numUses] = reg
		eff.numUses++

		return
	}

	eff.extraUses = append(eff.extraUses, reg)
}

func (eff *regEffects) addClobber(reg PhysReg) {
	if eff.numClobbers < len(eff.clobbers) {
		eff.clobbers[eff.numClobbers] = reg
		eff.numClobbers++
	}
}

func (eff *regEffects) addCallerSavedClobbers() {
	regs := callerSavedRegsArray()
	copy(eff.clobbers[:], regs[:])
	eff.numClobbers = len(regs)
}

func (eff *regEffects) defsSlice() []Reg {
	if len(eff.extraDefs) == 0 {
		return eff.defs[:eff.numDefs]
	}

	out := make([]Reg, 0, eff.numDefs+len(eff.extraDefs))
	out = append(out, eff.defs[:eff.numDefs]...)

	return append(out, eff.extraDefs...)
}

func (eff *regEffects) usesSlice() []Reg {
	if len(eff.extraUses) == 0 {
		return eff.uses[:eff.numUses]
	}

	out := make([]Reg, 0, eff.numUses+len(eff.extraUses))
	out = append(out, eff.uses[:eff.numUses]...)

	return append(out, eff.extraUses...)
}

func instRegEffects(inst *MachInst) regEffects {
	var eff regEffects

	if !dispatchCommonRegEffects(inst, &eff) && !dispatchAluRegEffects(inst, &eff) {
		specialInstRegEffects(inst, &eff)
	}

	if inst.Scale != 0 && inst.Index.IsValid() {
		eff.addUse(inst.Index)
	}

	return eff
}

func dispatchCommonRegEffects(inst *MachInst, eff *regEffects) bool {
	handlers := [...]func(*MachInst, *regEffects){
		MOpMovRR:         effectDefDstUseSrc,
		MOpMovXMMRR:      effectDefDstUseSrc,
		MOpMovXMMFromGPR: effectDefDstUseSrc,
		MOpMovGPRFromXMM: effectDefDstUseSrc,
		MOpMovLoad:       effectDefDstUseSrc,
		MOpMovXMMLoad:    effectDefDstUseSrc,
		MOpLeaMem:        effectDefDstUseSrc,
		MOpMovZX:         effectDefDstUseSrc,
		MOpMovSX:         effectDefDstUseSrc,
		MOpFloatConv:     effectDefDstUseSrc,
		MOpSqrtF:         effectDefDstUseSrc,
		MOpLZCnt:         effectDefDstUseSrc,
		MOpTZCnt:         effectDefDstUseSrc,
		MOpPopCnt:        effectDefDstUseSrc,
		MOpVSplatI32:     effectDefDstUseSrc,
		MOpVSplatF64:     effectDefDstUseSrc,
		MOpVExtractLane:  effectDefDstUseSrc,
		MOpMovRI:         effectDefDstOnly,
		MOpLeaRip:        effectDefDstOnly,
		MOpTLSAddr:       effectDefDstOnly,
		MOpLeaStackSlot:  effectDefDstOnly,
		MOpSetCC:         effectDefDstOnly,
		MOpFloatSetCC:    effectDefDstOnly,
		MOpMovXMMToGPR:   effectDefDstOnly,
		MOpPop:           effectDefDstOnly,
		MOpMovStore:      effectUseDstSrc,
		MOpMovXMMStore:   effectUseDstSrc,
		MOpCmpRR:         effectUseDstSrc,
		MOpTestRR:        effectUseDstSrc,
		MOpFloatCmp:      effectUseDstSrcClobberXMM01,
		MOpSSECmp:        effectUseDstSrc,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		handlers[inst.Op](inst, eff)

		return true
	}

	return false
}

func dispatchAluRegEffects(inst *MachInst, eff *regEffects) bool {
	handlers := [...]func(*MachInst, *regEffects){
		MOpAddRR:       effectDefDstUseDstSrc,
		MOpSubRR:       effectDefDstUseDstSrc,
		MOpIMulRR:      effectDefDstUseDstSrc,
		MOpAndRR:       effectDefDstUseDstSrc,
		MOpOrRR:        effectDefDstUseDstSrc,
		MOpXorRR:       effectDefDstUseDstSrc,
		MOpFloatBin:    effectDefDstUseDstSrcClobberXMM01,
		MOpSSEBin:      effectDefDstUseDstSrc,
		MOpAtomicXchg:  effectDefDstUseDstSrc,
		MOpAtomicXAdd:  effectDefDstUseDstSrc,
		MOpAddRI:       effectDefDstUseDst,
		MOpSubRI:       effectDefDstUseDst,
		MOpAndRI:       effectDefDstUseDst,
		MOpOrRI:        effectDefDstUseDst,
		MOpXorRI:       effectDefDstUseDst,
		MOpNotR:        effectDefDstUseDst,
		MOpBSwap:       effectDefDstUseDst,
		MOpShlRI:       effectDefDstUseDst,
		MOpShrRI:       effectDefDstUseDst,
		MOpSarRI:       effectDefDstUseDst,
		MOpShlCL:       effectShiftCL,
		MOpShrCL:       effectShiftCL,
		MOpSarCL:       effectShiftCL,
		MOpCmpRI:       effectUseDstOnly,
		MOpPush:        effectUseSrcOnly,
		MOpMovGPRToXMM: effectMovGPRToXMM,
		MOpSwitchTable: effectUseSrcOnly,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		handlers[inst.Op](inst, eff)

		return true
	}

	return false
}

func effectDefDstUseSrc(inst *MachInst, eff *regEffects) {
	eff.addDef(inst.Dst)
	eff.addUse(inst.Src)
}

func effectDefDstOnly(inst *MachInst, eff *regEffects) {
	eff.addDef(inst.Dst)
}

func effectUseDstSrc(inst *MachInst, eff *regEffects) {
	eff.addUse(inst.Dst)
	eff.addUse(inst.Src)
}

func effectDefDstUseDstSrc(inst *MachInst, eff *regEffects) {
	eff.addDef(inst.Dst)
	eff.addUse(inst.Dst)
	eff.addUse(inst.Src)
}

func effectDefDstUseDst(inst *MachInst, eff *regEffects) {
	eff.addDef(inst.Dst)
	eff.addUse(inst.Dst)
}

func effectShiftCL(inst *MachInst, eff *regEffects) {
	eff.addDef(inst.Dst)
	eff.addUse(inst.Dst)
	eff.addUse(PReg(RCX))
}

func effectUseDstOnly(inst *MachInst, eff *regEffects) {
	eff.addUse(inst.Dst)
}

func effectUseSrcOnly(inst *MachInst, eff *regEffects) {
	eff.addUse(inst.Src)
}

func effectUseDstSrcClobberXMM01(inst *MachInst, eff *regEffects) {
	eff.addUse(inst.Dst)
	eff.addUse(inst.Src)
	eff.addClobber(XMM0)
	eff.addClobber(XMM1)
}

func effectDefDstUseDstSrcClobberXMM01(inst *MachInst, eff *regEffects) {
	eff.addDef(inst.Dst)
	eff.addUse(inst.Dst)
	eff.addUse(inst.Src)
	eff.addClobber(XMM0)
	eff.addClobber(XMM1)
}

func effectMovGPRToXMM(inst *MachInst, eff *regEffects) {
	const numXMMRegs = 16

	eff.addUse(inst.Src)

	if inst.Imm >= 0 && inst.Imm < numXMMRegs {
		eff.addClobber(XMM0 + PhysReg(inst.Imm))
	}
}

func specialInstRegEffects(inst *MachInst, eff *regEffects) {
	handlers := [...]func(*MachInst, *regEffects){
		MOpCallSym:       effectCallSym,
		MOpTailCallSym:   effectCallSym,
		MOpCallReg:       effectCallReg,
		MOpCwdCdqCqo:     effectCwdCdqCqo,
		MOpIDivR:         effectDivR,
		MOpDivR:          effectDivR,
		MOpMulR:          effectMulR,
		MOpIMul1R:        effectMulR,
		MOpRepMovsb:      effectRepMovsb,
		MOpRepStosb:      effectRepStosb,
		MOpSyscall:       effectSyscall,
		MOpAtomicCmpXchg: effectAtomicCmpXchg,
		MOpAtomicRmwBit:  effectAtomicRmwBit,
		MOpParallelCopy:  effectParallelCopy,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		handlers[inst.Op](inst, eff)
	}
}

func effectCallSym(inst *MachInst, eff *regEffects) {
	for _, reg := range inst.CallArgs {
		eff.addUse(PReg(reg))
	}

	for _, reg := range inst.CallRets {
		eff.addDef(PReg(reg))
	}

	eff.addCallerSavedClobbers()
}

func effectCallReg(inst *MachInst, eff *regEffects) {
	eff.addUse(inst.Src)

	for _, reg := range inst.CallArgs {
		eff.addUse(PReg(reg))
	}

	for _, reg := range inst.CallRets {
		eff.addDef(PReg(reg))
	}

	eff.addCallerSavedClobbers()
}

func effectCwdCdqCqo(_ *MachInst, eff *regEffects) {
	eff.addDef(PReg(RDX))
	eff.addUse(PReg(RAX))
	eff.addClobber(RDX)
}

func effectDivR(inst *MachInst, eff *regEffects) {
	eff.addDef(PReg(RAX))
	eff.addDef(PReg(RDX))
	eff.addUse(PReg(RAX))
	eff.addUse(PReg(RDX))
	eff.addUse(inst.Src)
	eff.addClobber(RAX)
	eff.addClobber(RDX)
}

func effectMulR(inst *MachInst, eff *regEffects) {
	eff.addDef(PReg(RAX))
	eff.addDef(PReg(RDX))
	eff.addUse(PReg(RAX))
	eff.addUse(inst.Src)
	eff.addClobber(RAX)
	eff.addClobber(RDX)
}

func effectRepMovsb(_ *MachInst, eff *regEffects) {
	eff.addDef(PReg(RDI))
	eff.addDef(PReg(RSI))
	eff.addDef(PReg(RCX))
	eff.addUse(PReg(RDI))
	eff.addUse(PReg(RSI))
	eff.addUse(PReg(RCX))
	eff.addClobber(RDI)
	eff.addClobber(RSI)
	eff.addClobber(RCX)
}

func effectRepStosb(_ *MachInst, eff *regEffects) {
	eff.addDef(PReg(RDI))
	eff.addDef(PReg(RCX))
	eff.addUse(PReg(RDI))
	eff.addUse(PReg(RAX))
	eff.addUse(PReg(RCX))
	eff.addClobber(RDI)
	eff.addClobber(RCX)
}

func effectSyscall(inst *MachInst, eff *regEffects) {
	eff.addDef(PReg(RAX))
	eff.addUse(PReg(RAX))

	for _, reg := range inst.CallArgs {
		eff.addUse(PReg(reg))
	}

	eff.addClobber(RAX)
	eff.addClobber(RCX)
	eff.addClobber(R11)
}

func effectAtomicCmpXchg(inst *MachInst, eff *regEffects) {
	eff.addDef(PReg(RAX))
	eff.addUse(PReg(RAX))
	eff.addUse(inst.Dst)
	eff.addUse(inst.Src)
	eff.addClobber(RAX)
}

func effectAtomicRmwBit(inst *MachInst, eff *regEffects) {
	eff.addDef(PReg(RAX))
	eff.addUse(inst.Dst)
	eff.addUse(inst.Src)
	eff.addClobber(RAX)
	eff.addClobber(R11)
}

func effectParallelCopy(inst *MachInst, eff *regEffects) {
	for _, cp := range inst.Copies {
		eff.addDef(cp.Dst)
		eff.addUse(cp.Src)
	}
}

func runLinearScan(intervals []*liveInterval, fixed [numPhysRegs]*liveInterval) int32 {
	var (
		gprWork    []*liveInterval
		xmmWork    []*liveInterval
		spillBytes int32
	)

	for _, interval := range intervals {
		if len(interval.ranges) == 0 {
			continue
		}

		if interval.bank == BankXMM {
			xmmWork = append(xmmWork, interval)
		} else {
			gprWork = append(gprWork, interval)
		}
	}

	spillBytes = runBankLinearScan(gprWork, intervals, &fixed, allocatableRegs(), slotSizeBytes, spillBytes)
	spillBytes = runBankLinearScan(xmmWork, intervals, &fixed, allocatableXMMRegs(), xmmSlotSizeBytes, spillBytes)

	return spillBytes
}

func runBankLinearScan(
	unhandled []*liveInterval,
	allIntervals []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	allocRegs []PhysReg,
	slotWidth int32,
	spillBytes int32,
) int32 {
	if len(unhandled) == 0 {
		return spillBytes
	}

	slices.SortFunc(unhandled, func(left, right *liveInterval) int {
		if left.start() != right.start() {
			return cmp.Compare(left.start(), right.start())
		}

		return cmp.Compare(left.vreg, right.vreg)
	})

	var (
		active   []*liveInterval
		inactive []*liveInterval
	)

	for _, current := range unhandled {
		curPos := current.start()
		active, inactive = advanceIntervals(active, inactive, curPos)

		if tryAllocateFreeReg(current, allIntervals, active, inactive, fixed, allocRegs) {
			active = append(active, current)

			continue
		}

		active, inactive, spillBytes = allocateBlockedReg(
			current, active, inactive, fixed, allocRegs, slotWidth, spillBytes,
		)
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

func preferredRegForInterval(current *liveInterval, allIntervals []*liveInterval) PhysReg {
	if current.hintReg != NoPhysReg {
		return current.hintReg
	}

	if current.hasHintVReg && int(current.hintVReg) < len(allIntervals) {
		srcIv := allIntervals[current.hintVReg]
		if !srcIv.spilled && srcIv.assigned != NoPhysReg && isAllocatableInBank(srcIv.assigned, current.bank) {
			return srcIv.assigned
		}
	}

	return NoPhysReg
}

func tryAllocateFreeReg(
	current *liveInterval,
	allIntervals []*liveInterval,
	active []*liveInterval,
	inactive []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	allocRegs []PhysReg,
) bool {
	freeUntil := computeRegFreeUntil(current, active, inactive, fixed, allocRegs)

	if pref := preferredRegForInterval(current, allIntervals); pref != NoPhysReg && freeUntil[pref] >= current.end() {
		current.assigned = pref

		return true
	}

	bestReg, bestFree := pickBestReg(allocRegs, &freeUntil, 0)

	if bestReg == NoPhysReg || bestFree < current.end() {
		return false
	}

	current.assigned = bestReg

	return true
}

func computeRegFreeUntil(
	current *liveInterval,
	active, inactive []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	allocRegs []PhysReg,
) [numPhysRegs]int {
	var freeUntil [numPhysRegs]int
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

	for _, reg := range allocRegs {
		fixedIv := fixed[reg]
		if fixedIv != nil {
			if hit := fixedIv.nextIntersection(current); hit < freeUntil[reg] {
				freeUntil[reg] = hit
			}
		}
	}

	return freeUntil
}

func pickBestReg(allocRegs []PhysReg, score *[numPhysRegs]int, initBest int) (PhysReg, int) {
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

func assignSpillSlot(interval *liveInterval, slotWidth, spillBytes int32) int32 {
	interval.assigned = NoPhysReg
	interval.spilled = true

	if interval.canRemat {
		interval.remat = true
		interval.spillSlot = 0

		return spillBytes
	}

	if slotWidth > slotSizeBytes {
		spillBytes = alignUpInt32(spillBytes, slotWidth)
	}

	spillBytes += slotWidth
	interval.spillSlot = -spillBytes

	return spillBytes
}

func allocateBlockedReg(
	current *liveInterval,
	active []*liveInterval,
	inactive []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	allocRegs []PhysReg,
	slotWidth int32,
	spillBytes int32,
) ([]*liveInterval, []*liveInterval, int32) {
	curPos := current.start()
	nextUse := computeRegNextUse(current, curPos, active, inactive, fixed, allocRegs)
	bestReg, farthestUse := pickBestReg(allocRegs, &nextUse, -1)

	if current.canRemat || bestReg == NoPhysReg || farthestUse == 0 || current.nextUseAfter(curPos) >= farthestUse {
		spillBytes = assignSpillSlot(current, slotWidth, spillBytes)

		return active, inactive, spillBytes
	}

	nextActive, spillBytes := spillActiveReg(active, bestReg, slotWidth, spillBytes)
	nextInactive, spillBytes := spillInactiveReg(inactive, current, bestReg, slotWidth, spillBytes)
	current.assigned = bestReg

	return append(nextActive, current), nextInactive, spillBytes
}

func computeRegNextUse(
	current *liveInterval,
	curPos int,
	active, inactive []*liveInterval,
	fixed *[numPhysRegs]*liveInterval,
	allocRegs []PhysReg,
) [numPhysRegs]int {
	var nextUse [numPhysRegs]int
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

	for _, reg := range allocRegs {
		fixedIv := fixed[reg]
		if fixedIv != nil && fixedIv.nextIntersection(current) < maxPosInfinity {
			nextUse[reg] = 0
		}
	}

	return nextUse
}

func spillActiveReg(active []*liveInterval, victim PhysReg, slotWidth, spillBytes int32) ([]*liveInterval, int32) {
	nextActive := active[:0]

	for _, interval := range active {
		if interval.assigned == victim {
			spillBytes = assignSpillSlot(interval, slotWidth, spillBytes)

			continue
		}

		nextActive = append(nextActive, interval)
	}

	return nextActive, spillBytes
}

func spillInactiveReg(
	inactive []*liveInterval,
	current *liveInterval,
	victim PhysReg,
	slotWidth, spillBytes int32,
) ([]*liveInterval, int32) {
	nextInactive := inactive[:0]

	for _, interval := range inactive {
		if interval.assigned == victim && interval.nextIntersection(current) < maxPosInfinity {
			spillBytes = assignSpillSlot(interval, slotWidth, spillBytes)

			continue
		}

		nextInactive = append(nextInactive, interval)
	}

	return nextInactive, spillBytes
}

func collectUsedCalleeSaved(intervals []*liveInterval) []PhysReg {
	var usedSet [numGPRRegs]bool

	for _, iv := range intervals {
		if !iv.spilled && iv.assigned != NoPhysReg && int(iv.assigned) < numGPRRegs && isCalleeSaved(iv.assigned) {
			usedSet[iv.assigned] = true
		}
	}

	order := [...]PhysReg{RBX, R12, R13, R14, R15}
	result := make([]PhysReg, 0, len(order))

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
		case interval.spilled && interval.bank == BankXMM:
			locs[idx] = StackXMMLoc(interval.spillSlot)
		case interval.spilled:
			locs[idx] = StackLoc(interval.spillSlot)
		case interval.assigned != NoPhysReg:
			locs[idx] = RegLoc(interval.assigned)
		case interval.bank == BankXMM:
			locs[idx] = RegLoc(XMM0)
		default:
			locs[idx] = RegLoc(RAX)
		}
	}

	return locs
}

func buildVRegRematMap(intervals []*liveInterval) []rematInfo {
	remat := make([]rematInfo, len(intervals))
	for idx, interval := range intervals {
		if interval.remat {
			remat[idx] = rematInfo{isRemat: true, imm: interval.rematImm}
		}
	}

	return remat
}

func resolveRegLoc(reg Reg, locOf []CopyLoc) CopyLoc {
	if reg.IsPhys {
		return RegLoc(reg.Phys)
	}

	return locOf[reg.Virt]
}

func isRematReg(reg Reg, rematOf []rematInfo) (int64, bool) {
	if reg.IsPhys || !reg.IsValid() || int(reg.Virt) >= len(rematOf) {
		return 0, false
	}

	info := rematOf[reg.Virt]

	return info.imm, info.isRemat
}

type instRewriteSpan struct {
	start int
	end   int
}

func rewriteFunctionWithSpans(
	machFunc *MachFunc,
	locOf []CopyLoc,
	rematOf []rematInfo,
	copyScratchOff int32,
) [][]instRewriteSpan {
	spans := make([][]instRewriteSpan, len(machFunc.Blocks))

	for blockIdx := range machFunc.Blocks {
		block := &machFunc.Blocks[blockIdx]
		rewritten := make([]MachInst, 0, len(block.Insts))
		blockSpans := make([]instRewriteSpan, len(block.Insts))

		for instIdx := range block.Insts {
			start := len(rewritten)
			inst := block.Insts[instIdx]
			rewritten = append(rewritten, rewriteBlockInst(machFunc, inst, locOf, rematOf, copyScratchOff)...)
			blockSpans[instIdx] = instRewriteSpan{start: start, end: len(rewritten)}
		}

		block.Insts = rewritten
		spans[blockIdx] = blockSpans
	}

	return spans
}

func rewriteBlockInst(
	machFunc *MachFunc,
	inst MachInst,
	locOf []CopyLoc,
	rematOf []rematInfo,
	copyScratchOff int32,
) []MachInst {
	if inst.Op == MOpMovRI {
		if _, remat := isRematReg(inst.Dst, rematOf); remat {
			return nil
		}
	}

	if inst.Op == MOpParallelCopy {
		return rewriteParallelCopyInst(inst.Copies, locOf, rematOf, copyScratchOff)
	}

	if inst.Op == MOpLeaStackSlot {
		return rewriteLeaStackSlot(machFunc, inst, locOf, rematOf)
	}

	return rewriteSingleInst(inst, locOf, rematOf)
}

func rewriteParallelCopyInst(
	copies []RegCopy,
	locOf []CopyLoc,
	rematOf []rematInfo,
	copyScratchOff int32,
) []MachInst {
	var (
		gprPairs   []CopyPair
		xmmPairs   []CopyPair
		rematMoves []MachInst
	)

	for _, copyItem := range copies {
		dstLoc := resolveRegLoc(copyItem.Dst, locOf)

		if imm, remat := isRematReg(copyItem.Src, rematOf); remat {
			rematMoves = append(rematMoves, emitRematIntoLoc(dstLoc, imm)...)

			continue
		}

		pair := CopyPair{Dst: dstLoc, Src: resolveRegLoc(copyItem.Src, locOf)}
		if pair.Dst.IsXMM || pair.Src.IsXMM {
			xmmPairs = append(xmmPairs, pair)
		} else {
			gprPairs = append(gprPairs, pair)
		}
	}

	var out []MachInst

	if len(gprPairs) > 0 {
		moves := resolveSafeGPRParallelCopies(gprPairs, copyScratchOff)
		out = append(out, emitCopyMoveInsts(moves)...)
	}

	if len(xmmPairs) > 0 {
		moves := ResolveParallelCopies(xmmPairs, ScratchXMM0, ScratchXMM1)
		out = append(out, emitCopyMoveInsts(moves)...)
	}

	out = append(out, rematMoves...)

	return out
}

func emitRematIntoLoc(dstLoc CopyLoc, imm int64) []MachInst {
	if !dstLoc.IsStack {
		return []MachInst{makeMovRI(PReg(dstLoc.Reg), imm)}
	}

	return []MachInst{
		makeMovRI(PReg(ScratchRegA), imm),
		storeStackInst(dstLoc.Offset, ScratchRegA),
	}
}

func rewriteLeaStackSlot(machFunc *MachFunc, inst MachInst, locOf []CopyLoc, rematOf []rematInfo) []MachInst {
	slotIdx := int(inst.Disp)
	slotAlign := uint64(1)

	if slotIdx >= 0 && slotIdx < len(machFunc.StackSlots) {
		slotAlign = machFunc.StackSlots[slotIdx].Align
	}

	inst.Op = MOpLeaMem
	inst.Src = PReg(RBP)
	inst.Disp = machFunc.SlotOffsets[slotIdx]

	if slotAlign <= stackAlign16 {
		return rewriteSingleInst(inst, locOf, rematOf)
	}

	pre, post := rewriteDstOperand(&inst, locOf, rematOf, false, true)
	dstReg := inst.Dst.Phys

	align64 := int64(slotAlign & math.MaxInt32)
	addInst := makeAddRI(dstReg, align64-1)
	andInst := makeAndRI(dstReg, -align64)

	out := make([]MachInst, 0, len(pre)+3+len(post))
	out = append(out, pre...)
	out = append(out, inst, addInst, andInst)
	out = append(out, post...)

	return out
}

func makeAndRI(dst PhysReg, imm int64) MachInst {
	return makeOpRI(MOpAndRI, Size64, PReg(dst), imm)
}

func makeStackProbeInst(frameSize int32) MachInst {
	inst := baseMachInst(MOpStackProbe, Size64)
	inst.Imm = int64(frameSize)

	return inst
}

func makeCanarySetInst(base PhysReg, offset int32) MachInst {
	inst := baseMachInst(MOpCanarySet, Size64)
	inst.Dst = PReg(base)
	inst.Disp = offset

	return inst
}

func makeCanaryCheckInst(base PhysReg, offset int32) MachInst {
	inst := baseMachInst(MOpCanaryCheck, Size64)
	inst.Src = PReg(base)
	inst.Disp = offset
	inst.Sym = stackChkFailSymbolName

	return inst
}

func pairsReferencePhys(pairs []CopyPair, reg PhysReg) bool {
	for _, pair := range pairs {
		if (!pair.Dst.IsStack && pair.Dst.Reg == reg) || (!pair.Src.IsStack && pair.Src.Reg == reg) {
			return true
		}
	}

	return false
}

func resolveSafeGPRParallelCopies(pairs []CopyPair, copyScratchOff int32) []CopyPair {
	usesR10 := pairsReferencePhys(pairs, ScratchRegB)
	usesR11 := pairsReferencePhys(pairs, ScratchRegA)

	if !usesR10 && !usesR11 {
		return ResolveParallelCopies(pairs, ScratchRegA, ScratchRegB)
	}

	cycleSlot := StackLoc(copyScratchOff)
	if !usesR11 {
		return ResolveParallelCopiesWithLocs(pairs, cycleSlot, RegLoc(ScratchRegA))
	}

	if !usesR10 {
		return ResolveParallelCopiesWithLocs(pairs, cycleSlot, RegLoc(ScratchRegB))
	}

	return resolveBothScratchBusyCopies(pairs, copyScratchOff)
}

func resolveBothScratchBusyCopies(pairs []CopyPair, copyScratchOff int32) []CopyPair {
	cycleSlot := StackLoc(copyScratchOff)
	saveSlot := StackLoc(copyScratchOff + slotSizeBytes)
	postSlot := StackLoc(copyScratchOff + 2*slotSizeBytes)
	r11Loc := RegLoc(ScratchRegA)

	rewritten, hasR11Dst := redirectR11InPairs(pairs, r11Loc, saveSlot, postSlot)
	moves := make([]CopyPair, 0, len(pairs)+parallelCopyScratchSlots)
	moves = append(moves, CopyPair{Dst: saveSlot, Src: r11Loc})
	moves = append(moves, ResolveParallelCopiesWithLocs(rewritten, cycleSlot, r11Loc)...)

	if hasR11Dst {
		moves = append(moves, CopyPair{Dst: r11Loc, Src: postSlot})
	} else {
		moves = append(moves, CopyPair{Dst: r11Loc, Src: saveSlot})
	}

	return moves
}

func redirectR11InPairs(pairs []CopyPair, r11Loc, saveSlot, postSlot CopyLoc) ([]CopyPair, bool) {
	rewritten := make([]CopyPair, len(pairs))
	hasR11Dst := false

	for idx, pair := range pairs {
		next := pair
		if next.Src == r11Loc {
			next.Src = saveSlot
		}

		if next.Dst == r11Loc {
			next.Dst = postSlot
			hasR11Dst = true
		}

		rewritten[idx] = next
	}

	return rewritten, hasR11Dst
}

func rewriteSingleInst(inst MachInst, locOf []CopyLoc, rematOf []rematInfo) []MachInst {
	if inst.Op == MOpMovRR || inst.Op == MOpMovXMMRR {
		return rewriteMoveInst(inst, locOf, rematOf)
	}

	if isThreeSpillSIBStore(&inst, locOf, rematOf) {
		return rewriteThreeSpillSIBStore(inst, locOf, rematOf)
	}

	dstIsUse, dstIsDef := dstUseDefFlags(inst.Op)
	srcIsUse := srcUseFlag(inst.Op)
	dstNeedsScratch := dstIsUse && needsGPRScratch(inst.Dst, locOf, rematOf)

	pre, post := rewriteDstOperand(&inst, locOf, rematOf, dstIsUse, dstIsDef)
	pre = append(pre, rewriteSrcOperand(&inst, locOf, rematOf, srcIsUse)...)
	pre = append(pre, rewriteOptionalIndex(&inst, locOf, rematOf, dstNeedsScratch)...)

	out := make([]MachInst, 0, len(pre)+1+len(post))
	out = append(out, pre...)
	out = append(out, inst)
	out = append(out, post...)

	return out
}

func isThreeSpillSIBStore(inst *MachInst, locOf []CopyLoc, rematOf []rematInfo) bool {
	if inst.Op != MOpMovStore || inst.Scale == 0 || !inst.Index.IsValid() {
		return false
	}

	return needsGPRScratch(inst.Dst, locOf, rematOf) &&
		needsGPRScratch(inst.Src, locOf, rematOf) &&
		needsGPRScratch(inst.Index, locOf, rematOf)
}

func rewriteOptionalIndex(
	inst *MachInst,
	locOf []CopyLoc,
	rematOf []rematInfo,
	dstNeedsScratch bool,
) []MachInst {
	if inst.Scale == 0 || !inst.Index.IsValid() {
		return nil
	}

	indexScratch := ScratchRegA
	if dstNeedsScratch {
		indexScratch = ScratchRegB
	}

	return rewriteIndexOperand(inst, locOf, rematOf, indexScratch)
}

func needsGPRScratch(reg Reg, locOf []CopyLoc, rematOf []rematInfo) bool {
	if !reg.IsValid() || reg.IsPhys {
		return false
	}

	if _, remat := isRematReg(reg, rematOf); remat {
		return true
	}

	loc := locOf[reg.Virt]

	return loc.IsStack && !loc.IsXMM
}

func rewriteIndexOperand(inst *MachInst, locOf []CopyLoc, rematOf []rematInfo, scratch PhysReg) []MachInst {
	if !inst.Index.IsValid() || inst.Index.IsPhys {
		return nil
	}

	if imm, remat := isRematReg(inst.Index, rematOf); remat {
		inst.Index = PReg(scratch)

		return []MachInst{makeMovRI(PReg(scratch), imm)}
	}

	idxLoc := locOf[inst.Index.Virt]
	if !idxLoc.IsStack {
		inst.Index = PReg(idxLoc.Reg)

		return nil
	}

	inst.Index = PReg(scratch)

	return []MachInst{loadStackLocInst(scratch, idxLoc)}
}

// rewriteThreeSpillSIBStore splits `mov [spilledBase + spilledIdx*scale + disp], spilledVal`
// into `lea r11, [base + idx*scale + disp]` followed by `mov [r11], val` so 2 GPR scratches suffice.
func rewriteThreeSpillSIBStore(inst MachInst, locOf []CopyLoc, rematOf []rematInfo) []MachInst {
	const splitStoreInstCount = 5

	out := make([]MachInst, 0, splitStoreInstCount)
	out = append(out, materializeRegToScratch(inst.Dst, ScratchRegA, locOf, rematOf))
	out = append(out, materializeRegToScratch(inst.Index, ScratchRegB, locOf, rematOf))

	leaInst := makeLeaMem(PReg(ScratchRegA), PReg(ScratchRegA), inst.Disp)
	leaInst.Index = PReg(ScratchRegB)
	leaInst.Scale = inst.Scale
	out = append(out, leaInst)

	out = append(out, materializeRegToScratch(inst.Src, ScratchRegB, locOf, rematOf))
	out = append(out, makeMovStore(inst.Size, PReg(ScratchRegA), PReg(ScratchRegB), 0))

	return out
}

func materializeRegToScratch(reg Reg, scratch PhysReg, locOf []CopyLoc, rematOf []rematInfo) MachInst {
	if imm, remat := isRematReg(reg, rematOf); remat {
		return makeMovRI(PReg(scratch), imm)
	}

	return loadStackLocInst(scratch, locOf[reg.Virt])
}

func rewriteMoveInst(inst MachInst, locOf []CopyLoc, rematOf []rematInfo) []MachInst {
	dstLoc := resolveRegLoc(inst.Dst, locOf)

	if imm, remat := isRematReg(inst.Src, rematOf); remat {
		return emitRematIntoLoc(dstLoc, imm)
	}

	srcLoc := resolveRegLoc(inst.Src, locOf)
	if inst.Op == MOpMovXMMRR || dstLoc.IsXMM || srcLoc.IsXMM {
		moves := ResolveParallelCopies([]CopyPair{{Dst: dstLoc, Src: srcLoc}}, ScratchXMM0, ScratchXMM1)

		return emitCopyMoveInsts(moves)
	}

	moves := ResolveParallelCopies([]CopyPair{{Dst: dstLoc, Src: srcLoc}}, ScratchRegA, ScratchRegB)

	return emitCopyMoveInsts(moves)
}

func rewriteDstOperand(
	inst *MachInst,
	locOf []CopyLoc,
	rematOf []rematInfo,
	isUse, isDef bool,
) ([]MachInst, []MachInst) {
	if !inst.Dst.IsValid() || inst.Dst.IsPhys {
		return nil, nil
	}

	if imm, remat := isRematReg(inst.Dst, rematOf); remat {
		inst.Dst = PReg(ScratchRegA)

		if isUse {
			return []MachInst{makeMovRI(PReg(ScratchRegA), imm)}, nil
		}

		return nil, nil
	}

	dstLoc := locOf[inst.Dst.Virt]
	if !dstLoc.IsStack {
		inst.Dst = PReg(dstLoc.Reg)

		return nil, nil
	}

	scratch := ScratchRegA
	if dstLoc.IsXMM {
		scratch = ScratchXMM0
	}

	var (
		pre  []MachInst
		post []MachInst
	)

	if isUse {
		pre = append(pre, loadStackLocInst(scratch, dstLoc))
	}

	inst.Dst = PReg(scratch)

	if isDef {
		post = append(post, storeStackLocInst(dstLoc, scratch))
	}

	return pre, post
}

func rewriteSrcOperand(inst *MachInst, locOf []CopyLoc, rematOf []rematInfo, isUse bool) []MachInst {
	if !inst.Src.IsValid() || inst.Src.IsPhys {
		return nil
	}

	if imm, remat := isRematReg(inst.Src, rematOf); remat {
		inst.Src = PReg(ScratchRegB)

		if isUse {
			return []MachInst{makeMovRI(PReg(ScratchRegB), imm)}
		}

		return nil
	}

	srcLoc := locOf[inst.Src.Virt]
	if !srcLoc.IsStack {
		inst.Src = PReg(srcLoc.Reg)

		return nil
	}

	scratch := ScratchRegB
	if srcLoc.IsXMM {
		scratch = ScratchXMM1
	}

	inst.Src = PReg(scratch)

	if isUse {
		return []MachInst{loadStackLocInst(scratch, srcLoc)}
	}

	return nil
}

func loadStackLocInst(dst PhysReg, loc CopyLoc) MachInst {
	if loc.IsXMM {
		return makeMovXMMLoad(Size128, PReg(dst), PReg(RBP), loc.Offset)
	}

	return loadStackInst(dst, loc.Offset)
}

func storeStackLocInst(loc CopyLoc, src PhysReg) MachInst {
	if loc.IsXMM {
		return makeMovXMMStore(Size128, PReg(RBP), PReg(src), loc.Offset)
	}

	return storeStackInst(loc.Offset, src)
}

type dstAccess struct {
	isUse bool
	isDef bool
}

func dstUseDefFlags(machOp MachOp) (bool, bool) {
	if access, ok := dstDefOnlyFlags(machOp); ok {
		return access.isUse, access.isDef
	}

	table := [...]dstAccess{
		MOpAddRR:         {isUse: true, isDef: true},
		MOpAddRI:         {isUse: true, isDef: true},
		MOpSubRR:         {isUse: true, isDef: true},
		MOpSubRI:         {isUse: true, isDef: true},
		MOpIMulRR:        {isUse: true, isDef: true},
		MOpAndRR:         {isUse: true, isDef: true},
		MOpAndRI:         {isUse: true, isDef: true},
		MOpOrRR:          {isUse: true, isDef: true},
		MOpOrRI:          {isUse: true, isDef: true},
		MOpXorRR:         {isUse: true, isDef: true},
		MOpXorRI:         {isUse: true, isDef: true},
		MOpNotR:          {isUse: true, isDef: true},
		MOpBSwap:         {isUse: true, isDef: true},
		MOpShlCL:         {isUse: true, isDef: true},
		MOpShrCL:         {isUse: true, isDef: true},
		MOpSarCL:         {isUse: true, isDef: true},
		MOpShlRI:         {isUse: true, isDef: true},
		MOpShrRI:         {isUse: true, isDef: true},
		MOpSarRI:         {isUse: true, isDef: true},
		MOpFloatBin:      {isUse: true, isDef: true},
		MOpSSEBin:        {isUse: true, isDef: true},
		MOpAtomicXchg:    {isUse: true, isDef: true},
		MOpAtomicXAdd:    {isUse: true, isDef: true},
		MOpAtomicCmpXchg: {isUse: true, isDef: false},
		MOpAtomicRmwBit:  {isUse: true, isDef: false},
		MOpMovStore:      {isUse: true, isDef: false},
		MOpMovXMMStore:   {isUse: true, isDef: false},
		MOpCmpRR:         {isUse: true, isDef: false},
		MOpCmpRI:         {isUse: true, isDef: false},
		MOpTestRR:        {isUse: true, isDef: false},
		MOpFloatCmp:      {isUse: true, isDef: false},
		MOpSSECmp:        {isUse: true, isDef: false},
	}

	if int(machOp) >= len(table) {
		return false, false
	}

	access := table[machOp]

	return access.isUse, access.isDef
}

func dstDefOnlyFlags(machOp MachOp) (dstAccess, bool) {
	defOnly := [...]bool{
		MOpMovRR:         true,
		MOpMovXMMRR:      true,
		MOpMovXMMFromGPR: true,
		MOpMovGPRFromXMM: true,
		MOpMovRI:         true,
		MOpMovLoad:       true,
		MOpMovXMMLoad:    true,
		MOpLeaRip:        true,
		MOpTLSAddr:       true,
		MOpLeaMem:        true,
		MOpLeaStackSlot:  true,
		MOpSetCC:         true,
		MOpFloatSetCC:    true,
		MOpMovXMMToGPR:   true,
		MOpMovZX:         true,
		MOpMovSX:         true,
		MOpFloatConv:     true,
		MOpSqrtF:         true,
		MOpLZCnt:         true,
		MOpTZCnt:         true,
		MOpPopCnt:        true,
		MOpVSplatI32:     true,
		MOpVSplatF64:     true,
		MOpVExtractLane:  true,
		MOpPop:           true,
	}

	if int(machOp) < len(defOnly) && defOnly[machOp] {
		return dstAccess{isUse: false, isDef: true}, true
	}

	return dstAccess{isUse: false, isDef: false}, false
}

func srcUseFlag(machOp MachOp) bool {
	table := [...]bool{
		MOpMovRR:         true,
		MOpMovXMMRR:      true,
		MOpMovXMMFromGPR: true,
		MOpMovGPRFromXMM: true,
		MOpMovLoad:       true,
		MOpMovXMMLoad:    true,
		MOpMovStore:      true,
		MOpMovXMMStore:   true,
		MOpLeaMem:        true,
		MOpAddRR:         true,
		MOpSubRR:         true,
		MOpIMulRR:        true,
		MOpMulR:          true,
		MOpIMul1R:        true,
		MOpIDivR:         true,
		MOpDivR:          true,
		MOpAndRR:         true,
		MOpOrRR:          true,
		MOpXorRR:         true,
		MOpCmpRR:         true,
		MOpTestRR:        true,
		MOpFloatBin:      true,
		MOpSSEBin:        true,
		MOpAtomicXchg:    true,
		MOpAtomicXAdd:    true,
		MOpAtomicCmpXchg: true,
		MOpAtomicRmwBit:  true,
		MOpFloatCmp:      true,
		MOpSSECmp:        true,
		MOpFloatConv:     true,
		MOpSqrtF:         true,
		MOpLZCnt:         true,
		MOpTZCnt:         true,
		MOpPopCnt:        true,
		MOpVSplatI32:     true,
		MOpVSplatF64:     true,
		MOpVExtractLane:  true,
		MOpMovGPRToXMM:   true,
		MOpMovZX:         true,
		MOpMovSX:         true,
		MOpPush:          true,
		MOpCallReg:       true,
		MOpSwitchTable:   true,
	}

	if int(machOp) >= len(table) {
		return false
	}

	return table[machOp]
}

func loadStackInst(dst PhysReg, offset int32) MachInst {
	return makeMovLoad(Size64, PReg(dst), PReg(RBP), offset)
}

func storeStackInst(offset int32, src PhysReg) MachInst {
	return makeMovStore(Size64, PReg(RBP), PReg(src), offset)
}

func insertPrologueEpilogue(machFunc *MachFunc) {
	if len(machFunc.Blocks) == 0 {
		return
	}

	if machFunc.OmitFramePointer {
		rewriteFrameRefsToRSP(machFunc)
	}

	prologue := buildPrologueInsts(machFunc)
	if len(prologue) > 0 {
		machFunc.Blocks[0].Insts = append(prologue, machFunc.Blocks[0].Insts...)
	}

	for blockIdx := range machFunc.Blocks {
		block := &machFunc.Blocks[blockIdx]
		block.Insts = expandBlockEpilogues(machFunc, block.Insts)
	}
}

// rewriteFrameRefsToRSP rewrites canonical RBP-based stack slot, spill, and incoming stack argument
// accesses to RSP-relative offsets when frame pointer omission is active.
func rewriteFrameRefsToRSP(machFunc *MachFunc) {
	anchorOff := clampInt32(len(machFunc.CalleeSaved))*slotSizeBytes + machFunc.FrameSize + slotSizeBytes

	if machFunc.HasCanary {
		machFunc.CanaryOffset += anchorOff
	}

	for blockIdx := range machFunc.Blocks {
		insts := machFunc.Blocks[blockIdx].Insts
		rspDelta := int32(0)

		for instIdx := range insts {
			inst := &insts[instIdx]
			if inst.Op == MOpSubRI && inst.Dst.IsPhys && inst.Dst.Phys == RSP {
				rspDelta += clampInt32(int(inst.Imm))

				continue
			}

			if inst.Op == MOpAddRI && inst.Dst.IsPhys && inst.Dst.Phys == RSP {
				rspDelta -= clampInt32(int(inst.Imm))

				continue
			}

			rewriteInstRBPToRSP(inst, anchorOff, rspDelta)
		}
	}
}

func rewriteInstRBPToRSP(inst *MachInst, anchorOff, rspDelta int32) {
	if inst.Op == MOpMovLoad || inst.Op == MOpMovXMMLoad || inst.Op == MOpLeaMem {
		if inst.Src.IsPhys && inst.Src.Phys == RBP {
			inst.Src = PReg(RSP)
			inst.Disp = translateRBPDispToRSP(inst.Disp, anchorOff, rspDelta)
		}

		return
	}

	if inst.Op == MOpMovStore || inst.Op == MOpMovXMMStore {
		if inst.Dst.IsPhys && inst.Dst.Phys == RBP {
			inst.Dst = PReg(RSP)
			inst.Disp = translateRBPDispToRSP(inst.Disp, anchorOff, rspDelta)
		}
	}
}

func translateRBPDispToRSP(disp, anchorOff, rspDelta int32) int32 {
	if disp >= stackArgBaseDisp {
		return anchorOff + (disp - stackArgBaseDisp) + rspDelta
	}

	return anchorOff + disp + rspDelta
}

func buildPrologueInsts(machFunc *MachFunc) []MachInst {
	prologue := make([]MachInst, 0, prologueExtra+len(machFunc.CalleeSaved))
	if !machFunc.OmitFramePointer {
		prologue = append(prologue, makePushInst(RBP), makeMovRRInst(RBP, RSP))
	}

	for _, reg := range machFunc.CalleeSaved {
		prologue = append(prologue, makePushInst(reg))
	}

	if machFunc.FrameSize >= stackProbePage && !machFunc.DisableStackClash {
		prologue = append(prologue, makeStackProbeInst(machFunc.FrameSize))
	} else if machFunc.FrameSize > 0 {
		prologue = append(prologue, makeSubRI(RSP, int64(machFunc.FrameSize)))
	}

	if machFunc.HasCanary {
		base := RBP
		if machFunc.OmitFramePointer {
			base = RSP
		}

		prologue = append(prologue, makeCanarySetInst(base, machFunc.CanaryOffset))
	}

	return prologue
}

func expandBlockEpilogues(machFunc *MachFunc, insts []MachInst) []MachInst {
	expanded := make([]MachInst, 0, len(insts)+len(machFunc.CalleeSaved)+epilogueExtra)

	for _, inst := range insts {
		if inst.Op != MOpRet && inst.Op != MOpTailCallSym {
			expanded = append(expanded, inst)

			continue
		}

		if machFunc.HasCanary {
			base := RBP
			if machFunc.OmitFramePointer {
				base = RSP
			}

			expanded = append(expanded, makeCanaryCheckInst(base, machFunc.CanaryOffset))
		}

		if machFunc.FrameSize > 0 {
			expanded = append(expanded, makeAddRI(RSP, int64(machFunc.FrameSize)))
		}

		for _, reg := range slices.Backward(machFunc.CalleeSaved) {
			expanded = append(expanded, makePopInst(reg))
		}

		if !machFunc.OmitFramePointer {
			expanded = append(expanded, makePopInst(RBP))
		}

		expanded = append(expanded, inst)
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

func makePushInst(reg PhysReg) MachInst {
	return makeOpSrc(MOpPush, Size64, PReg(reg))
}

func makePopInst(reg PhysReg) MachInst {
	return makeOpR(MOpPop, Size64, PReg(reg))
}

func makeMovRRInst(dst, src PhysReg) MachInst {
	return makeMovRR64(PReg(dst), PReg(src))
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
