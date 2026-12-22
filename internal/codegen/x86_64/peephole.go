package x86_64

const maxMachDCEPasses = 8

// eliminateDeadVirtualInsts removes pure virtual-register definitions whose results are never
// read anywhere in machFunc (such as folded OpConstInt or addrFold address computations) while
// preserving any instruction whose CPU flags may be observed by a following instruction.
func eliminateDeadVirtualInsts(machFunc *MachFunc) {
	if machFunc == nil || machFunc.NextVReg == 0 {
		return
	}

	useCount := make([]int, machFunc.NextVReg)

	for range maxMachDCEPasses {
		clear(useCount)
		countMachVRegUses(machFunc, useCount)

		if !sweepDeadVirtualInsts(machFunc, useCount) {
			break
		}
	}
}

func countMachVRegUses(machFunc *MachFunc, useCount []int) {
	for blockIdx := range machFunc.Blocks {
		insts := machFunc.Blocks[blockIdx].Insts
		for instIdx := range insts {
			eff := instRegEffects(&insts[instIdx])
			for _, reg := range eff.usesSlice() {
				if !reg.IsPhys && int(reg.Virt) < len(useCount) {
					useCount[reg.Virt]++
				}
			}
		}
	}
}

func sweepDeadVirtualInsts(machFunc *MachFunc, useCount []int) bool {
	removed := false

	for blockIdx := range machFunc.Blocks {
		insts := machFunc.Blocks[blockIdx].Insts
		kept := insts[:0]

		for instIdx := range insts {
			inst := &insts[instIdx]
			nextReadsFlags := instIdx+1 < len(insts) && instReadsCPUFlags(insts[instIdx+1].Op)

			if canDeleteDeadVirtualInst(inst, useCount, nextReadsFlags) {
				removed = true

				continue
			}

			kept = append(kept, *inst)
		}

		machFunc.Blocks[blockIdx].Insts = kept
	}

	return removed
}

func canDeleteDeadVirtualInst(inst *MachInst, useCount []int, nextReadsFlags bool) bool {
	if !inst.Dst.IsValid() || inst.Dst.IsPhys || int(inst.Dst.Virt) >= len(useCount) {
		return false
	}

	if useCount[inst.Dst.Virt] != 0 {
		return false
	}

	if isFlagFreePureVirtualOp(inst.Op) {
		return true
	}

	if !nextReadsFlags && isFlagWritingPureVirtualOp(inst.Op) {
		return true
	}

	return false
}

func isFlagFreePureVirtualOp(machOp MachOp) bool {
	ops := [...]bool{
		MOpMovRI:         true,
		MOpMovRR:         true,
		MOpMovXMMRR:      true,
		MOpMovXMMFromGPR: true,
		MOpMovGPRFromXMM: true,
		MOpLeaRip:        true,
		MOpLeaStackSlot:  true,
		MOpLeaMem:        true,
		MOpMovZX:         true,
		MOpMovSX:         true,
		MOpNotR:          true,
		MOpBSwap:         true,
	}

	return int(machOp) < len(ops) && ops[machOp]
}

func isFlagWritingPureVirtualOp(machOp MachOp) bool {
	ops := [...]bool{
		MOpAddRR:  true,
		MOpAddRI:  true,
		MOpSubRR:  true,
		MOpSubRI:  true,
		MOpIMulRR: true,
		MOpAndRR:  true,
		MOpAndRI:  true,
		MOpOrRR:   true,
		MOpOrRI:   true,
		MOpXorRR:  true,
		MOpXorRI:  true,
		MOpShlRI:  true,
		MOpShrRI:  true,
		MOpSarRI:  true,
	}

	return int(machOp) < len(ops) && ops[machOp]
}

func instReadsCPUFlags(machOp MachOp) bool {
	return machOp == MOpJcc || machOp == MOpSetCC || machOp == MOpFloatSetCC
}

// RunPeephole performs sound, flag-preserving post-register-allocation simplifications:
//   - eliminates 64-bit self-moves (`mov r, r`) and XMM self-moves (`movsd/movdqa x, x`),
//   - eliminates redundant back-to-back inverse moves (`mov b, a; mov a, b`),
//   - inverts `jcc next; jmp target` into `j!cc target`,
//   - eliminates unconditional fallthrough jumps (`jmp nextBlock`).
func RunPeephole(machFunc *MachFunc) {
	if machFunc == nil || machFunc.Naked {
		return
	}

	numBlocks := len(machFunc.Blocks)
	for blockIdx := range numBlocks {
		block := &machFunc.Blocks[blockIdx]
		block.Insts = peepholeMoves(block.Insts)
		block.Insts = peepholeBranches(block.Insts, blockIdx, numBlocks)
	}
}

func peepholeMoves(insts []MachInst) []MachInst {
	kept := insts[:0]

	for idx := range insts {
		cur := insts[idx]
		if isNoOpSelfMove(&cur) {
			continue
		}

		if len(kept) > 0 && isRedundantInverseMove(&kept[len(kept)-1], &cur) {
			continue
		}

		kept = append(kept, cur)
	}

	return kept
}

func isNoOpSelfMove(inst *MachInst) bool {
	if inst.Op == MOpMovRR && inst.Size == Size64 && inst.Dst == inst.Src {
		return true
	}

	if inst.Op == MOpMovXMMRR && inst.Dst == inst.Src {
		return true
	}

	return false
}

func isRedundantInverseMove(prev, cur *MachInst) bool {
	if prev.Op == MOpMovRR && cur.Op == MOpMovRR && prev.Size == Size64 && cur.Size == Size64 {
		return prev.Dst == cur.Src && prev.Src == cur.Dst
	}

	if prev.Op == MOpMovXMMRR && cur.Op == MOpMovXMMRR && prev.Size == cur.Size {
		return prev.Dst == cur.Src && prev.Src == cur.Dst
	}

	return false
}

func peepholeBranches(insts []MachInst, blockIdx, numBlocks int) []MachInst {
	nextBlock := blockIdx + 1
	if nextBlock >= numBlocks {
		return insts
	}

	const pairBranchInsts = 2

	// Invert `jcc nextBlock; jmp other` into `j!cc other` (falls through to nextBlock).
	if len(insts) >= pairBranchInsts {
		prev := &insts[len(insts)-pairBranchInsts]
		last := &insts[len(insts)-1]

		if prev.Op == MOpJcc && last.Op == MOpJmp && prev.TargetBlock == nextBlock {
			if inv, ok := invertPeepholeCondCode(prev.CC); ok {
				prev.CC = inv
				prev.TargetBlock = last.TargetBlock
				insts = insts[:len(insts)-1]
			}
		}
	}

	if len(insts) > 0 {
		last := &insts[len(insts)-1]
		if last.Op == MOpJmp && last.TargetBlock == nextBlock {
			insts = insts[:len(insts)-1]
		}
	}

	return insts
}

func invertPeepholeCondCode(cond CondCode) (CondCode, bool) {
	type invEntry struct {
		inv   CondCode
		valid bool
	}

	table := [...]invEntry{
		CCB:  {inv: CCAE, valid: true},
		CCAE: {inv: CCB, valid: true},
		CCE:  {inv: CCNE, valid: true},
		CCNE: {inv: CCE, valid: true},
		CCBE: {inv: CCA, valid: true},
		CCA:  {inv: CCBE, valid: true},
		CCP:  {inv: CCNP, valid: true},
		CCNP: {inv: CCP, valid: true},
		CCL:  {inv: CCGE, valid: true},
		CCGE: {inv: CCL, valid: true},
		CCLE: {inv: CCG, valid: true},
		CCG:  {inv: CCLE, valid: true},
	}

	if int(cond) < len(table) && table[cond].valid {
		return table[cond].inv, true
	}

	return cond, false
}
