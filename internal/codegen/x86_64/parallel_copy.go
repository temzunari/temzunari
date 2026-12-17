package x86_64

// parallel_copy.go implements the Windmill algorithm for compiling simultaneous
// register/stack moves into sequential moves using a single scratch register,
// following Rideau, Serpette, and Leroy (JAR 2008),
// "Tilting at Windmills with Coq: Formal Verification of a Compilation Algorithm for Parallel Moves"
// (https://doi.org/10.1007/s10817-007-9096-8) and Boissinot et al. (CGO 2009).

// CopyLoc represents either a physical register or an RBP-relative stack slot.
type CopyLoc struct {
	IsStack bool
	Reg     PhysReg
	Offset  int32
}

// RegLoc creates a physical register CopyLoc.
func RegLoc(reg PhysReg) CopyLoc {
	return CopyLoc{IsStack: false, Reg: reg, Offset: 0}
}

// StackLoc creates an RBP-relative stack slot CopyLoc (`[rbp + offset]`).
func StackLoc(offset int32) CopyLoc {
	return CopyLoc{IsStack: true, Reg: NoPhysReg, Offset: offset}
}

// CopyPair represents one simultaneous assignment `Dst <- Src`.
type CopyPair struct {
	Dst CopyLoc
	Src CopyLoc
}

// ResolveParallelCopies compiles simultaneous assignments into an equivalent
// sequential list of moves without clobbering live sources, using cycleScratch
// for cycle breaking and memScratch for stack-to-stack transfers.
func ResolveParallelCopies(pairs []CopyPair, cycleScratch, memScratch PhysReg) []CopyPair {
	pending := make([]CopyPair, 0, len(pairs))

	for _, pair := range pairs {
		if pair.Dst == pair.Src {
			continue
		}

		pending = append(pending, pair)
	}

	if len(pending) == 0 {
		return nil
	}

	cycleLoc := RegLoc(cycleScratch)
	memLoc := RegLoc(memScratch)
	result := make([]CopyPair, 0, len(pending)+1)

	for len(pending) > 0 {
		// Step 1: Emit any move whose destination is not read by any other pending move (tree/chain leaf).
		readyIdx := findReadyCopy(pending)
		if readyIdx >= 0 {
			pair := pending[readyIdx]
			pending = removeCopyAt(pending, readyIdx)
			result = appendSequentialMove(result, pair, memLoc)

			continue
		}

		// Step 2: All remaining moves form disjoint cycles. Break one cycle via cycleScratch:
		// save pending[0].Src into cycleScratch, and redirect all reads of pending[0].Src in pending to cycleScratch.
		savedSrc := pending[0].Src
		result = append(result, CopyPair{Dst: cycleLoc, Src: savedSrc})

		for idx := range pending {
			if pending[idx].Src == savedSrc {
				pending[idx].Src = cycleLoc
			}
		}
	}

	return result
}

func findReadyCopy(pending []CopyPair) int {
	for idx, candidate := range pending {
		usedAsSrc := false

		for otherIdx, other := range pending {
			if otherIdx == idx {
				continue
			}

			if other.Src == candidate.Dst {
				usedAsSrc = true

				break
			}
		}

		if !usedAsSrc {
			return idx
		}
	}

	return -1
}

func removeCopyAt(pending []CopyPair, idx int) []CopyPair {
	last := len(pending) - 1
	pending[idx] = pending[last]

	return pending[:last]
}

func appendSequentialMove(out []CopyPair, pair CopyPair, scratchLoc CopyLoc) []CopyPair {
	if pair.Dst.IsStack && pair.Src.IsStack {
		out = append(out,
			CopyPair{Dst: scratchLoc, Src: pair.Src},
			CopyPair{Dst: pair.Dst, Src: scratchLoc},
		)

		return out
	}

	return append(out, pair)
}

func emitCopyMoveInsts(moves []CopyPair) []MachInst {
	insts := make([]MachInst, 0, len(moves))

	for _, move := range moves {
		switch {
		case !move.Dst.IsStack && !move.Src.IsStack:
			insts = append(insts, MachInst{
				Op:          MOpMovRR,
				Size:        Size64,
				Dst:         PReg(move.Dst.Reg),
				Src:         PReg(move.Src.Reg),
				Imm:         0,
				Disp:        0,
				CC:          CCO,
				Sym:         "",
				TargetBlock: 0,
				Copies:      nil,
				CallArgs:    nil,
				CallRets:    nil,
			})
		case !move.Dst.IsStack && move.Src.IsStack:
			insts = append(insts, MachInst{
				Op:          MOpMovLoad,
				Size:        Size64,
				Dst:         PReg(move.Dst.Reg),
				Src:         PReg(RBP),
				Imm:         0,
				Disp:        move.Src.Offset,
				CC:          CCO,
				Sym:         "",
				TargetBlock: 0,
				Copies:      nil,
				CallArgs:    nil,
				CallRets:    nil,
			})
		case move.Dst.IsStack && !move.Src.IsStack:
			insts = append(insts, MachInst{
				Op:          MOpMovStore,
				Size:        Size64,
				Dst:         PReg(RBP),
				Src:         PReg(move.Src.Reg),
				Imm:         0,
				Disp:        move.Dst.Offset,
				CC:          CCO,
				Sym:         "",
				TargetBlock: 0,
				Copies:      nil,
				CallArgs:    nil,
				CallRets:    nil,
			})
		}
	}

	return insts
}
