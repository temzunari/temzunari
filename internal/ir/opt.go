package ir

import "fmt"

// OptLevel controls which SSA LIR optimization passes are executed.
type OptLevel uint8

const (
	// OptNone disables SSA optimizations (used in Debug mode).
	OptNone OptLevel = iota
	// OptRelease enables the full SSA optimization pipeline (ReleaseSafe / ReleaseFast).
	OptRelease
)

const maxOptFixpointIters = 4

// Optimize runs the configured SSA LIR optimization pipeline over every non-extern function in mod.
func Optimize(mod *Module, level OptLevel) error {
	if mod == nil {
		return ErrNilMIR
	}

	if level == OptNone {
		return nil
	}

	// Module-level pass: function inlining of small non-recursive helpers.
	passInlining(mod)

	for _, fn := range mod.Funcs {
		if fn == nil || fn.IsExtern || len(fn.Blocks) == 0 {
			continue
		}

		optimizeFunc(fn)
	}

	return nil
}

func optimizeFunc(irFunc *Func) {
	passSROA(irFunc)

	for range maxOptFixpointIters {
		changed := false
		if passSCCP(irFunc) {
			changed = true
		}

		if passSimplifyCFG(irFunc) {
			changed = true
		}

		if passGVN(irFunc) {
			changed = true
		}

		if passLICM(irFunc) {
			changed = true
		}

		if passDSE(irFunc) {
			changed = true
		}

		if passDCE(irFunc) {
			changed = true
		}

		if !changed {
			break
		}
	}

	compactReachableBlocks(irFunc)
}

func compactReachableBlocks(irFunc *Func) {
	rpo := computeRPO(irFunc)
	if len(rpo) == len(irFunc.Blocks) {
		return
	}

	remap := make([]BlockID, len(irFunc.Blocks))
	for i := range remap {
		remap[i] = NoBlockID
	}

	newBlocks := make([]Block, len(rpo))

	for newIdx, oldBB := range rpo {
		newID := BlockID(newIdx)
		remap[oldBB] = newID
		blk := irFunc.Blocks[oldBB]
		blk.ID = newID
		newBlocks[newIdx] = blk
	}

	irFunc.Blocks = newBlocks
	irFunc.EntryBlock = remap[irFunc.EntryBlock]

	remapBlockRefs(irFunc, remap)
}

func remapBlockRefs(irFunc *Func, remap []BlockID) {
	for vIdx := range irFunc.Values {
		oldDef := irFunc.Values[vIdx].DefBlock
		if int(oldDef) < len(remap) && remap[oldDef] != NoBlockID {
			irFunc.Values[vIdx].DefBlock = remap[oldDef]
		} else {
			irFunc.Values[vIdx].DefBlock = irFunc.EntryBlock
		}
	}

	for blockIdx := range irFunc.Blocks {
		blk := &irFunc.Blocks[blockIdx]
		if blk.Term == NoInstID {
			continue
		}

		term := &irFunc.Insts[blk.Term]
		if term.Target != NoBlockID && int(term.Target) < len(remap) {
			term.Target = remap[term.Target]
		}

		if term.ElseTarget != NoBlockID && int(term.ElseTarget) < len(remap) {
			term.ElseTarget = remap[term.ElseTarget]
		}
	}
}

// isPureNoTrap reports whether op has no side effects, does not read/write memory,
// and cannot trap at runtime.
func isPureNoTrap(irOp Op) bool {
	pureOps := [...]bool{
		OpConstInt:   true,
		OpConstFloat: true,
		OpDataAddr:   true,
		OpGlobalAddr: true,
		OpFuncAddr:   true,
		OpStackAddr:  true,
		OpCopy:       true,
		OpAdd:        true,
		OpSub:        true,
		OpMul:        true,
		OpAnd:        true,
		OpOr:         true,
		OpXor:        true,
		OpShl:        true,
		OpLShr:       true,
		OpAShr:       true,
		OpBitNot:     true,
		OpFAdd:       true,
		OpFSub:       true,
		OpFMul:       true,
		OpFDiv:       true,
		OpFNeg:       true,
		OpICmp:       true,
		OpFCmp:       true,
		OpZExt:       true,
		OpSExt:       true,
		OpTrunc:      true,
	}

	return int(irOp) < len(pureOps) && pureOps[irOp]
}

func isRemovableIfUnused(op Op) bool {
	return isPureNoTrap(op) || op == OpLoad
}

func isCommutativeOp(op Op) bool {
	return op == OpAdd || op == OpMul || op == OpAnd || op == OpOr || op == OpXor || op == OpFAdd || op == OpFMul
}

func replaceAllUses(irFunc *Func, oldVal, newVal ValueID) {
	if oldVal == newVal || oldVal == NoValueID || newVal == NoValueID {
		return
	}

	for blockIdx := range irFunc.Blocks {
		block := &irFunc.Blocks[blockIdx]
		for _, instID := range block.Insts {
			replaceInstOperands(&irFunc.Insts[instID], oldVal, newVal)
		}

		if block.Term != NoInstID {
			replaceInstOperands(&irFunc.Insts[block.Term], oldVal, newVal)
		}
	}
}

func replaceInstOperands(inst *Inst, oldVal, newVal ValueID) {
	for idx, arg := range inst.Args {
		if arg == oldVal {
			inst.Args[idx] = newVal
		}
	}

	for idx, arg := range inst.TargetArgs {
		if arg == oldVal {
			inst.TargetArgs[idx] = newVal
		}
	}

	for idx, arg := range inst.ElseArgs {
		if arg == oldVal {
			inst.ElseArgs[idx] = newVal
		}
	}
}

func computeUseCounts(irFunc *Func) []int {
	counts := make([]int, len(irFunc.Values))
	rpo := computeRPO(irFunc)

	for _, blockID := range rpo {
		block := &irFunc.Blocks[blockID]
		for _, instID := range block.Insts {
			addInstUseCounts(&irFunc.Insts[instID], counts)
		}

		if block.Term != NoInstID {
			addInstUseCounts(&irFunc.Insts[block.Term], counts)
		}
	}

	return counts
}

type incomingEdgeRef struct {
	term   *Inst
	isElse bool
}

func collectIncomingEdges(irFunc *Func, rpo []BlockID) [][]incomingEdgeRef {
	inRPO := make([]bool, len(irFunc.Blocks))
	for _, blockID := range rpo {
		inRPO[blockID] = true
	}

	incoming := make([][]incomingEdgeRef, len(irFunc.Blocks))

	for _, blockID := range rpo {
		term := &irFunc.Insts[irFunc.Blocks[blockID].Term]
		if term.Op == OpJump {
			if inRPO[term.Target] {
				incoming[term.Target] = append(incoming[term.Target], incomingEdgeRef{term: term, isElse: false})
			}

			continue
		}

		if term.Op == OpBranch {
			if inRPO[term.Target] {
				incoming[term.Target] = append(incoming[term.Target], incomingEdgeRef{term: term, isElse: false})
			}

			if inRPO[term.ElseTarget] {
				incoming[term.ElseTarget] = append(incoming[term.ElseTarget], incomingEdgeRef{term: term, isElse: true})
			}
		}
	}

	return incoming
}

func filterBlockParams(blk *Block, incoming []incomingEdgeRef, keep []int) {
	newParams := make([]ValueID, len(keep))
	for idx, oldIdx := range keep {
		newParams[idx] = blk.Params[oldIdx]
	}

	blk.Params = newParams

	for _, ref := range incoming {
		if ref.isElse {
			ref.term.ElseArgs = filterValueSlice(ref.term.ElseArgs, keep)
		} else {
			ref.term.TargetArgs = filterValueSlice(ref.term.TargetArgs, keep)
		}
	}
}

func addInstUseCounts(inst *Inst, counts []int) {
	for _, list := range [][]ValueID{inst.Args, inst.TargetArgs, inst.ElseArgs} {
		for _, val := range list {
			if int(val) < len(counts) {
				counts[val]++
			}
		}
	}
}

func buildDomTreeChildren(fn *Func, idoms []int, rpoIdx []int) [][]BlockID {
	children := make([][]BlockID, len(fn.Blocks))

	for blockIdx := range fn.Blocks {
		if rpoIdx[blockIdx] < 0 || BlockID(blockIdx) == fn.EntryBlock {
			continue
		}

		parent := idoms[blockIdx]
		if parent >= 0 && parent != blockIdx {
			children[parent] = append(children[parent], BlockID(blockIdx))
		}
	}

	return children
}

// OptimizeAndVerify is a helper that optimizes mod and immediately runs Verify to catch invariant bugs.
func OptimizeAndVerify(mod *Module, level OptLevel) error {
	err := Optimize(mod, level)
	if err != nil {
		return err
	}

	err = Verify(mod)
	if err != nil {
		return fmt.Errorf("post-optimization verification failed: %w", err)
	}

	return nil
}
