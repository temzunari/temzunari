package ir

import "fmt"

// Verify validates SSA form, type consistency, block-argument arity/types,
// and dominance across every function in mod.
func Verify(mod *Module) error {
	if mod == nil {
		return fmt.Errorf("%w: nil module", ErrVerify)
	}

	if len(mod.Funcs) == 0 {
		return fmt.Errorf("%w: module contains no functions", ErrVerify)
	}

	if int(mod.EntryFunc) >= len(mod.Funcs) {
		return fmt.Errorf("%w: invalid entry function id %d", ErrVerify, mod.EntryFunc)
	}

	for _, fn := range mod.Funcs {
		err := verifyFunc(mod, fn)
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyFunc(mod *Module, irFunc *Func) error {
	if irFunc == nil {
		return fmt.Errorf("%w: nil function", ErrVerify)
	}

	if irFunc.IsExtern {
		return nil
	}

	if len(irFunc.Blocks) == 0 {
		return fmt.Errorf("%w: function `%s` has no blocks", ErrVerify, irFunc.LinkName)
	}

	if int(irFunc.EntryBlock) >= len(irFunc.Blocks) {
		return fmt.Errorf("%w: function `%s` has invalid entry block", ErrVerify, irFunc.LinkName)
	}

	if len(irFunc.Blocks[irFunc.EntryBlock].Params) != len(irFunc.ParamTypes) {
		return fmt.Errorf(
			"%w: function `%s` entry params (%d) != signature params (%d)",
			ErrVerify,
			irFunc.LinkName,
			len(irFunc.Blocks[irFunc.EntryBlock].Params),
			len(irFunc.ParamTypes),
		)
	}

	err := verifyDefUniqueness(irFunc)
	if err != nil {
		return err
	}

	idoms, rpoIdx := computeDominators(irFunc)

	for blockIdx := range irFunc.Blocks {
		blockID := BlockID(blockIdx)
		if rpoIdx[blockID] < 0 {
			continue
		}

		err = verifyBlock(mod, irFunc, blockID, idoms, rpoIdx)
		if err != nil {
			return err
		}
	}

	return nil
}

func verifyDefUniqueness(irFunc *Func) error {
	defCount := make([]int, len(irFunc.Values))

	for blockIdx := range irFunc.Blocks {
		err := countBlockDefs(irFunc, &irFunc.Blocks[blockIdx], defCount)
		if err != nil {
			return err
		}
	}

	for valIdx, count := range defCount {
		if count > 1 {
			return fmt.Errorf("%w: function `%s` SSA value v%d defined %d times", ErrVerify, irFunc.LinkName, valIdx, count)
		}
	}

	return nil
}

func countBlockDefs(irFunc *Func, block *Block, defCount []int) error {
	for _, param := range block.Params {
		if int(param) >= len(irFunc.Values) {
			return fmt.Errorf("%w: function `%s` block param v%d out of range", ErrVerify, irFunc.LinkName, param)
		}

		defCount[param]++
	}

	for _, instID := range block.Insts {
		err := countInstDefs(irFunc, instID, defCount)
		if err != nil {
			return err
		}
	}

	if block.Term == NoInstID {
		return fmt.Errorf("%w: function `%s` bb%d missing terminator", ErrVerify, irFunc.LinkName, block.ID)
	}

	if int(block.Term) >= len(irFunc.Insts) || !irFunc.Insts[block.Term].Op.IsTerminator() {
		return fmt.Errorf("%w: function `%s` bb%d invalid terminator", ErrVerify, irFunc.LinkName, block.ID)
	}

	return nil
}

func countInstDefs(irFunc *Func, instID InstID, defCount []int) error {
	if int(instID) >= len(irFunc.Insts) {
		return fmt.Errorf("%w: function `%s` invalid inst id %d", ErrVerify, irFunc.LinkName, instID)
	}

	inst := &irFunc.Insts[instID]
	if inst.Op.IsTerminator() {
		return fmt.Errorf("%w: function `%s` terminator %s inside block body", ErrVerify, irFunc.LinkName, inst.Op.String())
	}

	if inst.Result != NoValueID {
		if int(inst.Result) >= len(irFunc.Values) {
			return fmt.Errorf("%w: function `%s` result v%d out of range", ErrVerify, irFunc.LinkName, inst.Result)
		}

		defCount[inst.Result]++
	}

	for _, extra := range inst.ExtraResults {
		if int(extra) >= len(irFunc.Values) {
			return fmt.Errorf("%w: function `%s` extra result v%d out of range", ErrVerify, irFunc.LinkName, extra)
		}

		defCount[extra]++
	}

	return nil
}

func verifyBlock(mod *Module, irFunc *Func, blockID BlockID, idoms []int, rpoIdx []int) error {
	block := &irFunc.Blocks[blockID]
	instPos := make(map[InstID]int, len(block.Insts)+1)

	for pos, instID := range block.Insts {
		instPos[instID] = pos
	}

	instPos[block.Term] = len(block.Insts)

	for pos, instID := range block.Insts {
		err := verifyInst(mod, irFunc, blockID, &irFunc.Insts[instID], pos, instPos, idoms, rpoIdx)
		if err != nil {
			return err
		}
	}

	term := &irFunc.Insts[block.Term]

	err := verifyInst(mod, irFunc, blockID, term, len(block.Insts), instPos, idoms, rpoIdx)
	if err != nil {
		return err
	}

	return verifyTerminatorEdges(irFunc, blockID, term)
}

func verifyInst(
	mod *Module,
	irFunc *Func,
	blockID BlockID,
	inst *Inst,
	pos int,
	instPos map[InstID]int,
	idoms []int,
	rpoIdx []int,
) error {
	err := verifyInstUses(irFunc, blockID, inst, pos, instPos, idoms, rpoIdx)
	if err != nil {
		return err
	}

	return verifyInstRefs(mod, irFunc, inst)
}

func verifyInstUses(
	irFunc *Func,
	blockID BlockID,
	inst *Inst,
	pos int,
	instPos map[InstID]int,
	idoms []int,
	rpoIdx []int,
) error {
	for _, list := range [][]ValueID{inst.Args, inst.TargetArgs, inst.ElseArgs} {
		for _, arg := range list {
			err := verifyUseDominated(irFunc, blockID, pos, arg, instPos, idoms, rpoIdx)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func verifyInstRefs(mod *Module, irFunc *Func, inst *Inst) error {
	if inst.Op == OpDataAddr || inst.Op == OpTrap {
		if int(inst.DataID) >= len(mod.ReadOnlyData) {
			return fmt.Errorf("%w: function `%s` references invalid data id %d", ErrVerify, irFunc.LinkName, inst.DataID)
		}
	}

	if inst.Op == OpCall {
		if int(inst.Callee) >= len(mod.Funcs) {
			return fmt.Errorf("%w: function `%s` calls invalid func id %d", ErrVerify, irFunc.LinkName, inst.Callee)
		}

		callee := mod.Funcs[inst.Callee]
		if len(inst.Args) != len(callee.ParamTypes) {
			return fmt.Errorf(
				"%w: function `%s` calls `%s` with %d args, want %d",
				ErrVerify, irFunc.LinkName, callee.LinkName, len(inst.Args), len(callee.ParamTypes),
			)
		}
	}

	return nil
}

func verifyUseDominated(
	irFunc *Func,
	useBlock BlockID,
	usePos int,
	valID ValueID,
	instPos map[InstID]int,
	idoms []int,
	rpoIdx []int,
) error {
	if int(valID) >= len(irFunc.Values) {
		return fmt.Errorf("%w: function `%s` uses invalid v%d", ErrVerify, irFunc.LinkName, valID)
	}

	val := irFunc.Values[valID]
	if rpoIdx[val.DefBlock] < 0 {
		return fmt.Errorf(
			"%w: function `%s` bb%d uses v%d defined in unreachable bb%d",
			ErrVerify,
			irFunc.LinkName,
			useBlock,
			valID,
			val.DefBlock,
		)
	}

	if val.DefBlock == useBlock {
		if val.IsParam {
			return nil
		}

		defPos, ok := instPos[val.DefInst]
		if !ok || defPos >= usePos {
			return fmt.Errorf(
				"%w: function `%s` bb%d uses v%d before its definition",
				ErrVerify,
				irFunc.LinkName,
				useBlock,
				valID,
			)
		}

		return nil
	}

	if !dominates(val.DefBlock, useBlock, idoms) {
		return fmt.Errorf(
			"%w: function `%s` definition of v%d in bb%d does not dominate use in bb%d",
			ErrVerify,
			irFunc.LinkName,
			valID,
			val.DefBlock,
			useBlock,
		)
	}

	return nil
}

func verifyTerminatorEdges(irFunc *Func, blockID BlockID, term *Inst) error {
	if term.Op == OpJump {
		return verifyEdgeArgs(irFunc, blockID, term.Target, term.TargetArgs)
	}

	if term.Op == OpBranch {
		err := verifyEdgeArgs(irFunc, blockID, term.Target, term.TargetArgs)
		if err != nil {
			return err
		}

		return verifyEdgeArgs(irFunc, blockID, term.ElseTarget, term.ElseArgs)
	}

	if term.Op == OpReturn && len(term.Args) != len(irFunc.ReturnTypes) {
		return fmt.Errorf(
			"%w: function `%s` bb%d returns %d values, want %d",
			ErrVerify,
			irFunc.LinkName,
			blockID,
			len(term.Args),
			len(irFunc.ReturnTypes),
		)
	}

	return nil
}

func verifyEdgeArgs(irFunc *Func, fromBB, target BlockID, args []ValueID) error {
	if int(target) >= len(irFunc.Blocks) {
		return fmt.Errorf("%w: function `%s` bb%d targets out-of-range bb%d", ErrVerify, irFunc.LinkName, fromBB, target)
	}

	params := irFunc.Blocks[target].Params
	if len(args) != len(params) {
		return fmt.Errorf(
			"%w: function `%s` edge bb%d -> bb%d passes %d args, want %d",
			ErrVerify,
			irFunc.LinkName,
			fromBB,
			target,
			len(args),
			len(params),
		)
	}

	for idx, arg := range args {
		if irFunc.Values[arg].Type != irFunc.Values[params[idx]].Type {
			return fmt.Errorf(
				"%w: function `%s` edge bb%d -> bb%d arg %d type %s != param type %s",
				ErrVerify,
				irFunc.LinkName,
				fromBB,
				target,
				idx,
				irFunc.Values[arg].Type.String(),
				irFunc.Values[params[idx]].Type.String(),
			)
		}
	}

	return nil
}

// computeDominators computes immediate dominators via Cooper, Harvey, and Kennedy (2001).
func computeDominators(irFunc *Func) ([]int, []int) {
	numBlocks := len(irFunc.Blocks)
	rpoIdx := initIntSlice(numBlocks, -1)
	rpoOrder := computeRPO(irFunc)

	for pos, blockID := range rpoOrder {
		rpoIdx[blockID] = pos
	}

	preds := buildReachablePreds(irFunc, rpoOrder, rpoIdx)
	idoms := initIntSlice(numBlocks, -1)
	idoms[irFunc.EntryBlock] = int(irFunc.EntryBlock)

	changed := true
	for changed {
		changed = iterateDominators(irFunc.EntryBlock, rpoOrder, preds, idoms, rpoIdx)
	}

	return idoms, rpoIdx
}

func initIntSlice(size, val int) []int {
	out := make([]int, size)
	for idx := range out {
		out[idx] = val
	}

	return out
}

func buildReachablePreds(fn *Func, rpoOrder []BlockID, rpoIdx []int) [][]BlockID {
	preds := make([][]BlockID, len(fn.Blocks))

	for _, blockID := range rpoOrder {
		for _, succ := range fn.Successors(blockID) {
			if int(succ) < len(fn.Blocks) && rpoIdx[succ] >= 0 {
				preds[succ] = append(preds[succ], blockID)
			}
		}
	}

	return preds
}

func iterateDominators(entry BlockID, rpoOrder []BlockID, preds [][]BlockID, idoms, rpoIdx []int) bool {
	changed := false

	for _, blockID := range rpoOrder {
		if blockID == entry {
			continue
		}

		newIdom := computeBlockIdom(preds[blockID], idoms, rpoIdx)
		if newIdom != -1 && idoms[blockID] != newIdom {
			idoms[blockID] = newIdom
			changed = true
		}
	}

	return changed
}

func computeBlockIdom(preds []BlockID, idoms, rpoIdx []int) int {
	newIdom := -1

	for _, pred := range preds {
		if idoms[pred] == -1 {
			continue
		}

		if newIdom == -1 {
			newIdom = int(pred)
		} else {
			newIdom = intersectDom(newIdom, int(pred), idoms, rpoIdx)
		}
	}

	return newIdom
}

func intersectDom(fingerA, fingerB int, idoms, rpoIdx []int) int {
	for fingerA != fingerB {
		for rpoIdx[fingerA] > rpoIdx[fingerB] {
			fingerA = idoms[fingerA]
		}

		for rpoIdx[fingerB] > rpoIdx[fingerA] {
			fingerB = idoms[fingerB]
		}
	}

	return fingerA
}

func dominates(dom, node BlockID, idoms []int) bool {
	curr := int(node)
	target := int(dom)

	for curr != -1 {
		if curr == target {
			return true
		}

		next := idoms[curr]
		if next == curr {
			return false
		}

		curr = next
	}

	return false
}

// ComputeRPO returns reachable blocks of fn in reverse post-order.
func ComputeRPO(fn *Func) []BlockID {
	return computeRPO(fn)
}

func computeRPO(irFunc *Func) []BlockID {
	visited := make([]bool, len(irFunc.Blocks))
	post := make([]BlockID, 0, len(irFunc.Blocks))

	var dfs func(blockID BlockID)

	dfs = func(blockID BlockID) {
		if int(blockID) >= len(irFunc.Blocks) || visited[blockID] {
			return
		}

		visited[blockID] = true

		for _, succ := range irFunc.Successors(blockID) {
			dfs(succ)
		}

		post = append(post, blockID)
	}

	dfs(irFunc.EntryBlock)

	rpo := make([]BlockID, len(post))
	for idx := range post {
		rpo[idx] = post[len(post)-1-idx]
	}

	return rpo
}
