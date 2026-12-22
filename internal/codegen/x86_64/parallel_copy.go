package x86_64

// parallel_copy.go implements the Windmill algorithm for compiling simultaneous
// register/stack moves into sequential moves using a single scratch register,
// following Rideau, Serpette, and Leroy (JAR 2008),
// "Tilting at Windmills with Coq: Formal Verification of a Compilation Algorithm for Parallel Moves"
// (https://doi.org/10.1007/s10817-007-9096-8) and Boissinot et al. (CGO 2009).

// CopyLoc represents either a physical register or an RBP-relative stack slot.
type CopyLoc struct {
	IsStack bool
	IsXMM   bool
	Reg     PhysReg
	Offset  int32
}

// RegLoc creates a physical register CopyLoc (automatically tagging XMM registers).
func RegLoc(reg PhysReg) CopyLoc {
	return CopyLoc{IsStack: false, IsXMM: reg.IsXMM(), Reg: reg, Offset: 0}
}

// StackLoc creates an 8-byte RBP-relative GPR stack slot CopyLoc (`[rbp + offset]`).
func StackLoc(offset int32) CopyLoc {
	return CopyLoc{IsStack: true, IsXMM: false, Reg: NoPhysReg, Offset: offset}
}

// StackXMMLoc creates a 16-byte RBP-relative XMM stack slot CopyLoc (`[rbp + offset]`).
func StackXMMLoc(offset int32) CopyLoc {
	return CopyLoc{IsStack: true, IsXMM: true, Reg: NoPhysReg, Offset: offset}
}

// CopyPair represents one simultaneous assignment `Dst <- Src`.
type CopyPair struct {
	Dst CopyLoc
	Src CopyLoc
}

// ResolveParallelCopiesWithLocs compiles simultaneous assignments into sequential moves
// using explicit cycleLoc (may be a register or stack slot) and register memLoc.
func ResolveParallelCopiesWithLocs(pairs []CopyPair, cycleLoc, memLoc CopyLoc) []CopyPair {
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

	return resolveWindmillLinear(pending, cycleLoc, memLoc)
}

// ResolveParallelCopies compiles simultaneous assignments into an equivalent
// sequential list of moves in O(P) time without clobbering live sources, using
// cycleScratch for cycle breaking and memScratch for stack-to-stack transfers.
func ResolveParallelCopies(pairs []CopyPair, cycleScratch, memScratch PhysReg) []CopyPair {
	return ResolveParallelCopiesWithLocs(pairs, RegLoc(cycleScratch), RegLoc(memScratch))
}

type windmillState struct {
	pending   []CopyPair
	alive     []bool
	remaining int
	srcCount  map[CopyLoc]int
	readersOf map[CopyLoc][]int
	writersOf map[CopyLoc][]int
	ready     []int
	cursor    int
}

func newWindmillState(pending []CopyPair) *windmillState {
	count := len(pending)
	state := &windmillState{
		pending:   pending,
		alive:     make([]bool, count),
		remaining: count,
		srcCount:  make(map[CopyLoc]int, count),
		readersOf: make(map[CopyLoc][]int, count),
		writersOf: make(map[CopyLoc][]int, count),
		ready:     make([]int, 0, count),
		cursor:    0,
	}

	for idx, pair := range pending {
		state.alive[idx] = true
		state.srcCount[pair.Src]++
		state.readersOf[pair.Src] = append(state.readersOf[pair.Src], idx)
		state.writersOf[pair.Dst] = append(state.writersOf[pair.Dst], idx)
	}

	for idx, pair := range pending {
		if state.srcCount[pair.Dst] == 0 {
			state.ready = append(state.ready, idx)
		}
	}

	return state
}

func (state *windmillState) popReady() (int, bool) {
	for len(state.ready) > 0 {
		idx := state.ready[len(state.ready)-1]
		state.ready = state.ready[:len(state.ready)-1]

		if state.alive[idx] && state.srcCount[state.pending[idx].Dst] == 0 {
			return idx, true
		}
	}

	return -1, false
}

func (state *windmillState) releaseSource(src CopyLoc) {
	state.srcCount[src]--
	if state.srcCount[src] != 0 {
		return
	}

	for _, wIdx := range state.writersOf[src] {
		if state.alive[wIdx] {
			state.ready = append(state.ready, wIdx)
		}
	}
}

func (state *windmillState) breakCycle(cycleLoc CopyLoc) CopyPair {
	for state.cursor < len(state.alive) && !state.alive[state.cursor] {
		state.cursor++
	}

	savedSrc := state.pending[state.cursor].Src
	readers := state.readersOf[savedSrc]
	delete(state.readersOf, savedSrc)

	for _, rIdx := range readers {
		if !state.alive[rIdx] || state.pending[rIdx].Src != savedSrc {
			continue
		}

		state.pending[rIdx].Src = cycleLoc
		state.readersOf[cycleLoc] = append(state.readersOf[cycleLoc], rIdx)
		state.srcCount[cycleLoc]++
	}

	state.srcCount[savedSrc] = 0

	for _, wIdx := range state.writersOf[savedSrc] {
		if state.alive[wIdx] {
			state.ready = append(state.ready, wIdx)
		}
	}

	return CopyPair{Dst: cycleLoc, Src: savedSrc}
}

func resolveWindmillLinear(pending []CopyPair, cycleLoc, memLoc CopyLoc) []CopyPair {
	state := newWindmillState(pending)
	result := make([]CopyPair, 0, len(pending)+1)

	for state.remaining > 0 {
		if idx, ok := state.popReady(); ok {
			pair := state.pending[idx]
			state.alive[idx] = false
			state.remaining--
			result = appendSequentialMove(result, pair, memLoc)
			state.releaseSource(pair.Src)

			continue
		}

		result = appendSequentialMove(result, state.breakCycle(cycleLoc), memLoc)
	}

	return result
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
		if move.Dst.IsXMM || move.Src.IsXMM {
			insts = append(insts, emitTypedCopyMove(move, Size128, MOpMovXMMRR, MOpMovXMMLoad, MOpMovXMMStore))

			continue
		}

		insts = append(insts, emitTypedCopyMove(move, Size64, MOpMovRR, MOpMovLoad, MOpMovStore))
	}

	return insts
}

func emitTypedCopyMove(move CopyPair, size OpSize, opRR, opLoad, opStore MachOp) MachInst {
	switch {
	case !move.Dst.IsStack && !move.Src.IsStack:
		inst := baseMachInst(opRR, size)
		inst.Dst = PReg(move.Dst.Reg)
		inst.Src = PReg(move.Src.Reg)

		return inst
	case !move.Dst.IsStack && move.Src.IsStack:
		inst := baseMachInst(opLoad, size)
		inst.Dst = PReg(move.Dst.Reg)
		inst.Src = PReg(RBP)
		inst.Disp = move.Src.Offset

		return inst
	default:
		inst := baseMachInst(opStore, size)
		inst.Dst = PReg(RBP)
		inst.Src = PReg(move.Src.Reg)
		inst.Disp = move.Dst.Offset

		return inst
	}
}
