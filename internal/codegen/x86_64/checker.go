package x86_64

import (
	"errors"
	"fmt"
	"maps"
	"math"

	"github.com/temzunari/temzunari/internal/ir"
)

// ErrVerifyRegAlloc indicates the symbolic register allocation checker detected
// a dataflow mismatch, clobbered live value, or leftover virtual register.
var ErrVerifyRegAlloc = errors.New("register allocation symbolic check failed")

// symAtom uniquely identifies a symbolic value in abstract interpretation (0 = unknown/uninitialized).
type symAtom uint64

const (
	symUnknown   symAtom = 0
	joinAtomTag  symAtom = 1 << 62
	constAtomTag symAtom = 1 << 63
	constMask32          = uint64(^uint32(0))
)

func joinSymAtom(blockIdx int, reg Reg) symAtom {
	const (
		blockShift = 33
		physBit    = 32
	)

	blkPart := symAtom(max(blockIdx, 0)) << blockShift

	var regPart symAtom
	if reg.IsPhys {
		regPart = (symAtom(1) << physBit) | symAtom(reg.Phys)
	} else {
		regPart = symAtom(reg.Virt)
	}

	return joinAtomTag | blkPart | regPart
}

func constSymAtom(imm int64) symAtom {
	return constAtomTag | symAtom(signedToU32(imm))
}

func isRematConstImm(imm int64) bool {
	return imm >= math.MinInt32 && imm <= math.MaxInt32
}

// CloneMachFunc creates an independent deep copy of machFunc so callers can compare
// pre-allocation and post-allocation MachIR during symbolic verification.
func CloneMachFunc(machFunc *MachFunc) *MachFunc {
	if machFunc == nil {
		return nil
	}

	switchTables := make([][]int, len(machFunc.SwitchTables))
	for idx, tbl := range machFunc.SwitchTables {
		switchTables[idx] = append([]int(nil), tbl...)
	}

	clone := &MachFunc{
		Name:              machFunc.Name,
		Global:            machFunc.Global,
		Naked:             machFunc.Naked,
		OmitFramePointer:  machFunc.OmitFramePointer,
		DisableStackClash: machFunc.DisableStackClash,
		Blocks:            make([]MachBlock, len(machFunc.Blocks)),
		NextVReg:          machFunc.NextVReg,
		VRegBanks:         append([]RegBank(nil), machFunc.VRegBanks...),
		StackSlots:        append([]ir.StackSlot(nil), machFunc.StackSlots...),
		SlotOffsets:       append([]int32(nil), machFunc.SlotOffsets...),
		FrameSize:         machFunc.FrameSize,
		CalleeSaved:       append([]PhysReg(nil), machFunc.CalleeSaved...),
		SwitchTables:      switchTables,
		UseStackProtector: machFunc.UseStackProtector,
		HasCanary:         machFunc.HasCanary,
		CanaryOffset:      machFunc.CanaryOffset,
	}

	for blockIdx, blk := range machFunc.Blocks {
		insts := make([]MachInst, len(blk.Insts))

		for instIdx, inst := range blk.Insts {
			inst.Copies = append([]RegCopy(nil), inst.Copies...)
			inst.CallArgs = append([]PhysReg(nil), inst.CallArgs...)
			inst.CallRets = append([]PhysReg(nil), inst.CallRets...)
			insts[instIdx] = inst
		}

		clone.Blocks[blockIdx] = MachBlock{
			ID:     blk.ID,
			Label:  blk.Label,
			Params: append([]VReg(nil), blk.Params...),
			Insts:  insts,
			Succs:  append([]int(nil), blk.Succs...),
		}
	}

	return clone
}

// AllocateRegistersAndVerify runs register allocation on machFunc and verifies
// the rewritten allocation with a regalloc2-style abstract-interpretation symbolic checker
// before prologue/epilogue insertion.
func AllocateRegistersAndVerify(machFunc *MachFunc) error {
	if machFunc == nil || len(machFunc.Blocks) == 0 || machFunc.Naked {
		return nil
	}

	eliminateDeadVirtualInsts(machFunc)

	pre := CloneMachFunc(machFunc)

	spans, err := allocateAndRewriteFunc(machFunc)
	if err != nil {
		return err
	}

	err = verifyRewrittenAllocation(pre, machFunc, spans)
	if err != nil {
		return err
	}

	insertPrologueEpilogue(machFunc)
	RunPeephole(machFunc)

	return nil
}

// symState maps physical locations (registers and spill stack slots) to the symbolic
// value currently held there, alongside the expected symbolic value of each pre-allocation Reg.
type symState struct {
	locs     map[CopyLoc]symAtom
	expected map[Reg]symAtom
}

func newSymState() symState {
	return symState{
		locs:     make(map[CopyLoc]symAtom),
		expected: make(map[Reg]symAtom),
	}
}

func (st symState) clone() symState {
	out := symState{
		locs:     make(map[CopyLoc]symAtom, len(st.locs)),
		expected: make(map[Reg]symAtom, len(st.expected)),
	}

	maps.Copy(out.locs, st.locs)
	maps.Copy(out.expected, st.expected)

	return out
}

func intersectSymStates(blockIdx int, dst *symState, incoming symState) bool {
	promotedLocs := make(map[CopyLoc]symAtom)
	changed := intersectExpectedAtoms(blockIdx, dst, incoming, promotedLocs)

	if intersectLocAtoms(dst, incoming, promotedLocs) {
		changed = true
	}

	return changed
}

func intersectExpectedAtoms(
	blockIdx int,
	dst *symState,
	incoming symState,
	promotedLocs map[CopyLoc]symAtom,
) bool {
	changed := false

	for reg, atomA := range dst.expected {
		atomB, ok := incoming.expected[reg]
		if !ok {
			delete(dst.expected, reg)

			changed = true

			continue
		}

		if atomA == atomB {
			continue
		}

		phiAtom := joinSymAtom(blockIdx, reg)
		dst.expected[reg] = phiAtom

		if atomA != phiAtom {
			changed = true
		}

		collectPromotedJoinLocs(dst.locs, incoming.locs, atomA, atomB, phiAtom, promotedLocs)
	}

	return changed
}

func collectPromotedJoinLocs(
	dstLocs, incLocs map[CopyLoc]symAtom,
	atomA, atomB, phiAtom symAtom,
	promotedLocs map[CopyLoc]symAtom,
) {
	for loc, locA := range dstLocs {
		if locA == atomA && incLocs[loc] == atomB {
			promotedLocs[loc] = phiAtom
		}
	}
}

func intersectLocAtoms(dst *symState, incoming symState, promotedLocs map[CopyLoc]symAtom) bool {
	changed := false

	for loc, atom := range dst.locs {
		if phiAtom, ok := promotedLocs[loc]; ok {
			if atom != phiAtom {
				dst.locs[loc] = phiAtom
				changed = true
			}

			continue
		}

		if incAtom, ok := incoming.locs[loc]; !ok || incAtom != atom {
			delete(dst.locs, loc)

			changed = true
		}
	}

	return changed
}

type regAllocChecker struct {
	pre   *MachFunc
	post  *MachFunc
	spans [][]instRewriteSpan
}

func verifyRewrittenAllocation(pre, post *MachFunc, spans [][]instRewriteSpan) error {
	err := verifyNoUnallocatedRemnants(post)
	if err != nil {
		return err
	}

	if len(pre.Blocks) != len(post.Blocks) {
		return fmt.Errorf("%w: block count mismatch pre=%d post=%d", ErrVerifyRegAlloc, len(pre.Blocks), len(post.Blocks))
	}

	checker := &regAllocChecker{
		pre:   pre,
		post:  post,
		spans: spans,
	}

	return checker.runAbstractInterpretation()
}

func verifyNoUnallocatedRemnants(post *MachFunc) error {
	for blockIdx := range post.Blocks {
		blk := &post.Blocks[blockIdx]
		for instIdx := range blk.Insts {
			err := verifyInstHasOnlyPhysRegs(post.Name, blockIdx, instIdx, &blk.Insts[instIdx])
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func verifyInstHasOnlyPhysRegs(fnName string, blockIdx, instIdx int, inst *MachInst) error {
	if inst.Op == MOpParallelCopy || inst.Op == MOpLeaStackSlot {
		return fmt.Errorf(
			"%w: function `%s` bb%d inst %d still contains pseudo-op %d",
			ErrVerifyRegAlloc, fnName, blockIdx, instIdx, inst.Op,
		)
	}

	if hasVirtualOperand(inst) {
		return fmt.Errorf(
			"%w: function `%s` bb%d inst %d retains virtual register (dst=%s src=%s idx=%s)",
			ErrVerifyRegAlloc, fnName, blockIdx, instIdx,
			inst.Dst.String(), inst.Src.String(), inst.Index.String(),
		)
	}

	return nil
}

func hasVirtualOperand(inst *MachInst) bool {
	if inst.Dst.IsValid() && !inst.Dst.IsPhys {
		return true
	}

	if inst.Src.IsValid() && !inst.Src.IsPhys {
		return true
	}

	return inst.Scale != 0 && inst.Index.IsValid() && !inst.Index.IsPhys
}

func (chk *regAllocChecker) runAbstractInterpretation() error {
	numBlocks := len(chk.pre.Blocks)
	inStates := make([]symState, numBlocks)
	visited := make([]bool, numBlocks)

	inStates[0] = buildEntrySymState(chk.pre)
	visited[0] = true

	queue := []int{0}
	for len(queue) > 0 {
		blockIdx := queue[0]
		queue = queue[1:]

		outState, err := chk.interpretBlock(blockIdx, inStates[blockIdx].clone(), false)
		if err != nil {
			return err
		}

		queue = chk.propagateSuccStates(blockIdx, outState, inStates, visited, queue)
	}

	return chk.verifyConvergedBlocks(inStates, visited)
}

func buildEntrySymState(pre *MachFunc) symState {
	entryState := newSymState()

	const entryBaseAtom symAtom = 1

	nextAtom := entryBaseAtom

	for _, reg := range abiArgRegsArray() {
		entryState.locs[RegLoc(reg)] = nextAtom
		entryState.expected[PReg(reg)] = nextAtom
		nextAtom++
	}

	for xmmIdx := range maxXMMArgRegs {
		reg := XMM0 + PhysReg(xmmIdx)
		entryState.locs[RegLoc(reg)] = nextAtom
		entryState.expected[PReg(reg)] = nextAtom
		nextAtom++
	}

	for _, frameReg := range [2]PhysReg{RBP, RSP} {
		entryState.locs[RegLoc(frameReg)] = nextAtom
		entryState.expected[PReg(frameReg)] = nextAtom
		nextAtom++
	}

	// Seed incoming stack argument slots (`[rbp + disp]`, disp >= 16) referenced in the entry block.
	seedEntryStackArgs(&entryState, pre, nextAtom)

	return entryState
}

func seedEntryStackArgs(entryState *symState, pre *MachFunc, nextAtom symAtom) {
	if pre == nil || len(pre.Blocks) == 0 {
		return
	}

	for idx := range pre.Blocks[0].Insts {
		slot, ok := entryStackArgSlot(&pre.Blocks[0].Insts[idx])
		if !ok {
			continue
		}

		if _, exists := entryState.locs[slot]; !exists {
			entryState.locs[slot] = nextAtom
			nextAtom++
		}
	}
}

func entryStackArgSlot(inst *MachInst) (CopyLoc, bool) {
	if !inst.Src.IsPhys || inst.Src.Phys != RBP || inst.Disp < stackArgBaseDisp {
		return CopyLoc{IsStack: false, IsXMM: false, Reg: NoPhysReg, Offset: 0}, false
	}

	if inst.Op == MOpMovLoad {
		return StackLoc(inst.Disp), true
	}

	if inst.Op == MOpMovXMMLoad {
		return StackXMMLoc(inst.Disp), true
	}

	return CopyLoc{IsStack: false, IsXMM: false, Reg: NoPhysReg, Offset: 0}, false
}

func (chk *regAllocChecker) propagateSuccStates(
	blockIdx int,
	outState symState,
	inStates []symState,
	visited []bool,
	queue []int,
) []int {
	for _, succ := range chk.pre.Blocks[blockIdx].Succs {
		if succ < 0 || succ >= len(inStates) {
			continue
		}

		if !visited[succ] {
			inStates[succ] = outState.clone()
			visited[succ] = true

			queue = append(queue, succ)

			continue
		}

		if intersectSymStates(succ, &inStates[succ], outState) {
			queue = append(queue, succ)
		}
	}

	return queue
}

func (chk *regAllocChecker) verifyConvergedBlocks(inStates []symState, visited []bool) error {
	for blockIdx := range inStates {
		if !visited[blockIdx] {
			continue
		}

		_, err := chk.interpretBlock(blockIdx, inStates[blockIdx].clone(), true)
		if err != nil {
			return err
		}
	}

	return nil
}

func instDefAtom(blockIdx, instIdx, defSlot int) symAtom {
	const (
		blockShift = 32
		instShift  = 8
		baseOffset = 1024
	)

	blkPart := symAtom(max(blockIdx, 0)) << blockShift
	instPart := symAtom(max(instIdx, 0)) << instShift
	slotPart := symAtom(max(defSlot, 0))

	return symAtom(baseOffset) + blkPart + instPart + slotPart
}

func (chk *regAllocChecker) interpretBlock(blockIdx int, state symState, checkUses bool) (symState, error) {
	preBlk := &chk.pre.Blocks[blockIdx]
	postBlk := &chk.post.Blocks[blockIdx]
	blkSpans := chk.spans[blockIdx]

	for instIdx := range preBlk.Insts {
		preInst := &preBlk.Insts[instIdx]
		span := blkSpans[instIdx]
		postSlice := postBlk.Insts[span.start:span.end]

		err := chk.stepPreInst(blockIdx, instIdx, preInst, postSlice, &state, checkUses)
		if err != nil {
			return state, err
		}
	}

	return state, nil
}

func (chk *regAllocChecker) stepPreInst(
	blockIdx, instIdx int,
	preInst *MachInst,
	postSlice []MachInst,
	state *symState,
	checkUses bool,
) error {
	if preInst.Op == MOpParallelCopy {
		return chk.stepParallelCopy(blockIdx, instIdx, preInst, postSlice, state, checkUses)
	}

	if preInst.Op == MOpMovRR || preInst.Op == MOpMovXMMRR {
		return chk.stepMovRR(blockIdx, instIdx, preInst, postSlice, state, checkUses)
	}

	return chk.stepRegularInst(blockIdx, instIdx, preInst, postSlice, state, checkUses)
}

func (chk *regAllocChecker) stepParallelCopy(
	blockIdx, instIdx int,
	preInst *MachInst,
	postSlice []MachInst,
	state *symState,
	checkUses bool,
) error {
	srcAtoms := make([]symAtom, len(preInst.Copies))
	for idx, copyItem := range preInst.Copies {
		srcAtoms[idx] = state.expected[copyItem.Src]
	}

	for _, moveInst := range postSlice {
		applyDataMove(&moveInst, state)
	}

	for idx, copyItem := range preInst.Copies {
		atom := srcAtoms[idx]
		if checkUses && atom == symUnknown {
			return fmt.Errorf(
				"%w: function `%s` bb%d inst %d parallel_copy src %s has unknown symbolic value",
				ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx, copyItem.Src.String(),
			)
		}

		if atom == symUnknown {
			atom = instDefAtom(blockIdx, instIdx, idx)
		}

		state.expected[copyItem.Dst] = atom

		if checkUses && copyItem.Dst.IsPhys {
			got := state.locs[RegLoc(copyItem.Dst.Phys)]
			if got != srcAtoms[idx] {
				return fmt.Errorf(
					"%w: function `%s` bb%d inst %d parallel_copy dst %s got sym %d, want %d",
					ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx, copyItem.Dst.String(), got, srcAtoms[idx],
				)
			}
		}
	}

	return nil
}

func (chk *regAllocChecker) stepMovRR(
	blockIdx, instIdx int,
	preInst *MachInst,
	postSlice []MachInst,
	state *symState,
	checkUses bool,
) error {
	srcAtom := state.expected[preInst.Src]

	for _, moveInst := range postSlice {
		applyDataMove(&moveInst, state)
	}

	if checkUses && srcAtom == symUnknown {
		return fmt.Errorf(
			"%w: function `%s` bb%d inst %d mov src %s has unknown symbolic value",
			ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx, preInst.Src.String(),
		)
	}

	state.expected[preInst.Dst] = srcAtom

	if checkUses && preInst.Dst.IsPhys {
		if state.locs[RegLoc(preInst.Dst.Phys)] != srcAtom {
			return fmt.Errorf(
				"%w: function `%s` bb%d inst %d mov dst %s mismatch",
				ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx, preInst.Dst.String(),
			)
		}
	}

	return nil
}

func (chk *regAllocChecker) stepRegularInst(
	blockIdx, instIdx int,
	preInst *MachInst,
	postSlice []MachInst,
	state *symState,
	checkUses bool,
) error {
	if len(postSlice) == 0 {
		applyElidedRematConst(preInst, state)

		return nil
	}

	coreIdx := findCoreInstIndex(preInst, postSlice)
	coreInst := &postSlice[coreIdx]

	// Handle 3-spill SIB MOpMovStore split into `lea r11, [base + idx*scale + disp]` + `mov [r11], src`.
	if preInst.Op == MOpMovStore && preInst.Scale != 0 && coreInst.Scale == 0 {
		return chk.stepSplitSIBStore(blockIdx, instIdx, preInst, postSlice, coreIdx, state, checkUses)
	}

	applyDataMoveRange(postSlice[:coreIdx], state)

	if checkUses {
		err := chk.verifyCoreUses(blockIdx, instIdx, preInst, coreInst, state)
		if err != nil {
			return err
		}
	}

	applyCoreEffects(blockIdx, instIdx, preInst, coreInst, state)
	applyDataMoveRange(postSlice[coreIdx+1:], state)

	return nil
}

func applyElidedRematConst(preInst *MachInst, state *symState) {
	if preInst.Op == MOpMovRI && preInst.Dst.IsValid() && isRematConstImm(preInst.Imm) {
		state.expected[preInst.Dst] = constSymAtom(preInst.Imm)
	}
}

func applyDataMoveRange(insts []MachInst, state *symState) {
	for idx := range insts {
		applyDataMove(&insts[idx], state)
	}
}

func (chk *regAllocChecker) stepSplitSIBStore(
	blockIdx, instIdx int,
	preInst *MachInst,
	postSlice []MachInst,
	coreIdx int,
	state *symState,
	checkUses bool,
) error {
	leaIdx := findSplitSIBLeaIdx(postSlice[:coreIdx], state)
	if leaIdx < 0 {
		return fmt.Errorf(
			"%w: function `%s` bb%d inst %d split SIB store missing MOpLeaMem",
			ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx,
		)
	}

	leaInst := &postSlice[leaIdx]
	if checkUses {
		err := chk.verifySplitSIBLeaUses(blockIdx, instIdx, preInst, leaInst, state)
		if err != nil {
			return err
		}
	}

	// lea computes effective address into leaInst.Dst (ScratchRegA).
	if leaInst.Dst.IsPhys {
		state.locs[RegLoc(leaInst.Dst.Phys)] = instDefAtom(blockIdx, instIdx, 0)
	}

	applyDataMoveRange(postSlice[leaIdx+1:coreIdx], state)

	if checkUses {
		return chk.checkOperandMatch(blockIdx, instIdx, "src", preInst.Src, postSlice[coreIdx].Src, state)
	}

	return nil
}

func findSplitSIBLeaIdx(prefix []MachInst, state *symState) int {
	for idx := range prefix {
		if prefix[idx].Op == MOpLeaMem {
			return idx
		}

		applyDataMove(&prefix[idx], state)
	}

	return -1
}

func (chk *regAllocChecker) verifySplitSIBLeaUses(
	blockIdx, instIdx int,
	preInst, leaInst *MachInst,
	state *symState,
) error {
	err := chk.checkOperandMatch(blockIdx, instIdx, "base", preInst.Dst, leaInst.Src, state)
	if err != nil {
		return err
	}

	return chk.checkOperandMatch(blockIdx, instIdx, "index", preInst.Index, leaInst.Index, state)
}

func applyCoreEffects(blockIdx, instIdx int, preInst, coreInst *MachInst, state *symState) {
	eff := instRegEffects(preInst)
	for _, clobber := range eff.clobbers[:eff.numClobbers] {
		delete(state.locs, RegLoc(clobber))
		delete(state.expected, PReg(clobber))
	}

	_, dstIsDef := dstUseDefFlags(preInst.Op)
	if dstIsDef && preInst.Dst.IsValid() {
		atom := coreDstAtom(blockIdx, instIdx, preInst)
		state.expected[preInst.Dst] = atom

		if coreInst.Dst.IsValid() && coreInst.Dst.IsPhys {
			state.locs[RegLoc(coreInst.Dst.Phys)] = atom
		}
	}

	applyExtraCoreDefs(blockIdx, instIdx, preInst, dstIsDef, eff.defsSlice(), state)
}

func coreDstAtom(blockIdx, instIdx int, preInst *MachInst) symAtom {
	if preInst.Op == MOpMovRI && isRematConstImm(preInst.Imm) {
		return constSymAtom(preInst.Imm)
	}

	return instDefAtom(blockIdx, instIdx, 0)
}

func applyExtraCoreDefs(blockIdx, instIdx int, preInst *MachInst, dstIsDef bool, defs []Reg, state *symState) {
	for defIdx, defReg := range defs {
		if dstIsDef && defReg == preInst.Dst {
			continue
		}

		atom := instDefAtom(blockIdx, instIdx, defIdx+1)
		state.expected[defReg] = atom

		if defReg.IsPhys {
			state.locs[RegLoc(defReg.Phys)] = atom
		}
	}
}

func findCoreInstIndex(preInst *MachInst, postSlice []MachInst) int {
	wantOp := preInst.Op
	if wantOp == MOpLeaStackSlot {
		wantOp = MOpLeaMem
	}

	for idx := range postSlice {
		if postSlice[idx].Op != wantOp || isPrefixSetupBeforeCore(wantOp, postSlice, idx) {
			continue
		}

		return idx
	}

	return 0
}

func isPrefixSetupBeforeCore(wantOp MachOp, postSlice []MachInst, idx int) bool {
	if idx+1 >= len(postSlice) || postSlice[idx+1].Op != wantOp {
		return false
	}

	if (wantOp == MOpMovLoad || wantOp == MOpMovXMMLoad) && isSpillReload(&postSlice[idx]) {
		return true
	}

	return wantOp == MOpMovRI && isScratchGPR(postSlice[idx].Dst)
}

func isScratchGPR(reg Reg) bool {
	return reg.IsPhys && (reg.Phys == ScratchRegA || reg.Phys == ScratchRegB)
}

func isScratchXMM(reg Reg) bool {
	return reg.IsPhys && (reg.Phys == ScratchXMM0 || reg.Phys == ScratchXMM1)
}

func isSpillReload(inst *MachInst) bool {
	if !inst.Src.IsPhys || inst.Src.Phys != RBP {
		return false
	}

	return (inst.Op == MOpMovLoad && isScratchGPR(inst.Dst)) ||
		(inst.Op == MOpMovXMMLoad && isScratchXMM(inst.Dst))
}

func applyDataMove(inst *MachInst, state *symState) {
	if inst.Op == MOpMovRR || inst.Op == MOpMovXMMRR {
		applyRegMove(inst, state)

		return
	}

	if inst.Op == MOpMovRI && inst.Dst.IsPhys && isRematConstImm(inst.Imm) {
		state.locs[RegLoc(inst.Dst.Phys)] = constSymAtom(inst.Imm)

		return
	}

	if inst.Op == MOpMovLoad || inst.Op == MOpMovXMMLoad {
		applyStackLoad(inst, state)

		return
	}

	if inst.Op == MOpMovStore || inst.Op == MOpMovXMMStore {
		applyStackStore(inst, state)
	}
}

func applyRegMove(inst *MachInst, state *symState) {
	if inst.Dst.IsPhys && inst.Src.IsPhys {
		state.locs[RegLoc(inst.Dst.Phys)] = state.locs[RegLoc(inst.Src.Phys)]
	}
}

func applyStackLoad(inst *MachInst, state *symState) {
	if inst.Dst.IsPhys && inst.Src.IsPhys && inst.Src.Phys == RBP {
		slot := StackLoc(inst.Disp)
		if inst.Op == MOpMovXMMLoad {
			slot = StackXMMLoc(inst.Disp)
		}

		state.locs[RegLoc(inst.Dst.Phys)] = state.locs[slot]
	}
}

func applyStackStore(inst *MachInst, state *symState) {
	if inst.Dst.IsPhys && inst.Dst.Phys == RBP && inst.Src.IsPhys {
		slot := StackLoc(inst.Disp)
		if inst.Op == MOpMovXMMStore {
			slot = StackXMMLoc(inst.Disp)
		}

		state.locs[slot] = state.locs[RegLoc(inst.Src.Phys)]
	}
}

func (chk *regAllocChecker) verifyCoreUses(
	blockIdx, instIdx int,
	preInst, coreInst *MachInst,
	state *symState,
) error {
	dstIsUse, _ := dstUseDefFlags(preInst.Op)
	if dstIsUse && preInst.Dst.IsValid() {
		err := chk.checkOperandMatch(blockIdx, instIdx, "dst", preInst.Dst, coreInst.Dst, state)
		if err != nil {
			return err
		}
	}

	if srcUseFlag(preInst.Op) && preInst.Src.IsValid() {
		err := chk.checkOperandMatch(blockIdx, instIdx, "src", preInst.Src, coreInst.Src, state)
		if err != nil {
			return err
		}
	}

	if preInst.Scale != 0 && preInst.Index.IsValid() {
		err := chk.checkOperandMatch(blockIdx, instIdx, "index", preInst.Index, coreInst.Index, state)
		if err != nil {
			return err
		}
	}

	return chk.verifyImplicitUses(blockIdx, instIdx, preInst, state)
}

func (chk *regAllocChecker) verifyImplicitUses(
	blockIdx, instIdx int,
	preInst *MachInst,
	state *symState,
) error {
	eff := instRegEffects(preInst)
	for _, useReg := range eff.usesSlice() {
		if !useReg.IsPhys || useReg == preInst.Dst || useReg == preInst.Src ||
			(preInst.Scale != 0 && useReg == preInst.Index) {
			continue
		}

		err := chk.checkOperandMatch(blockIdx, instIdx, "implicit", useReg, useReg, state)
		if err != nil {
			return err
		}
	}

	return nil
}

func (chk *regAllocChecker) checkOperandMatch(
	blockIdx, instIdx int,
	role string,
	preReg, coreReg Reg,
	state *symState,
) error {
	want := state.expected[preReg]
	if want == symUnknown {
		return fmt.Errorf(
			"%w: function `%s` bb%d inst %d %s %s has unknown symbolic value",
			ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx, role, preReg.String(),
		)
	}

	if !coreReg.IsPhys {
		return fmt.Errorf(
			"%w: function `%s` bb%d inst %d %s %s not lowered to phys reg",
			ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx, role, preReg.String(),
		)
	}

	got := state.locs[RegLoc(coreReg.Phys)]
	if got != want {
		return fmt.Errorf(
			"%w: function `%s` bb%d inst %d %s %s (in %s) holds sym %d, want %d",
			ErrVerifyRegAlloc, chk.pre.Name, blockIdx, instIdx, role, preReg.String(), coreReg.String(), got, want,
		)
	}

	return nil
}
