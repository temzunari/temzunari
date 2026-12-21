package ir

// opt_bce.go implements dominator-tree Bounds & Overflow Check Elimination (BCE):
//   - Propagates dominating branch comparison predicates (`a < b`, `a <= b`, `a == b`, etc.)
//     along single-predecessor dominator edges.
//   - Folds redundant dominating `OpICmp` checks (e.g. slice/array bounds assertions inside loops)
//     to constant `1` or `0`, enabling SCCP/SimplifyCFG to delete trap branches.
//   - Demotes `OpCheckedAdd(x, 1)` to wrapping `OpAdd(x, 1)` when dominated by `x < bound`
//     (and `OpCheckedSub(x, 1)` when dominated by `x > bound`) so release-safe induction loops
//     carry zero per-iteration overflow-check overhead.

import "slices"

type cmpFact struct {
	pred CmpPred
	lhs  ValueID
	rhs  ValueID
}

// passBCE runs dominator-tree predicate propagation to eliminate redundant bounds and overflow checks.
func passBCE(irFunc *Func) bool {
	var cache funcAnalysisCache

	return passBCECached(irFunc, &cache)
}

type bceFactIndex struct {
	byVal [][]cmpFact
	count int
}

func newBCEFactIndex(numVals int) *bceFactIndex {
	return &bceFactIndex{
		byVal: make([][]cmpFact, numVals),
		count: 0,
	}
}

func (idx *bceFactIndex) push(fact cmpFact) {
	if int(fact.lhs) < len(idx.byVal) {
		idx.byVal[fact.lhs] = append(idx.byVal[fact.lhs], fact)
	}

	if fact.rhs != fact.lhs && int(fact.rhs) < len(idx.byVal) {
		idx.byVal[fact.rhs] = append(idx.byVal[fact.rhs], fact)
	}

	idx.count++
}

func (idx *bceFactIndex) pop(fact cmpFact) {
	if int(fact.lhs) < len(idx.byVal) && len(idx.byVal[fact.lhs]) > 0 {
		idx.byVal[fact.lhs] = idx.byVal[fact.lhs][:len(idx.byVal[fact.lhs])-1]
	}

	if fact.rhs != fact.lhs && int(fact.rhs) < len(idx.byVal) && len(idx.byVal[fact.rhs]) > 0 {
		idx.byVal[fact.rhs] = idx.byVal[fact.rhs][:len(idx.byVal[fact.rhs])-1]
	}

	idx.count--
}

func passBCECached(irFunc *Func, cache *funcAnalysisCache) bool {
	if len(irFunc.Blocks) == 0 {
		return false
	}

	rpo := cache.getRPO(irFunc)
	dom := cache.getDom(irFunc)
	preds := buildReachablePreds(irFunc, rpo, dom.rpoIdx)
	domChildren := buildDomTreeChildren(irFunc, dom.idoms, dom.rpoIdx)
	constInt, defInst := collectConstAndDefs(irFunc, rpo)

	factIdx := newBCEFactIndex(len(irFunc.Values))
	changed := false

	var visit func(blockID BlockID)

	visit = func(blockID BlockID) {
		extra, hasExtra := edgePredicateForBlock(irFunc, blockID, preds, defInst)
		if hasExtra {
			factIdx.push(extra)
		}

		if bceRewriteBlock(irFunc, &irFunc.Blocks[blockID], factIdx, constInt) {
			changed = true
		}

		for _, child := range domChildren[blockID] {
			visit(child)
		}

		if hasExtra {
			factIdx.pop(extra)
		}
	}

	visit(irFunc.EntryBlock)

	return changed
}

func edgePredicateForBlock(irFunc *Func, blockID BlockID, preds [][]BlockID, defInst []InstID) (cmpFact, bool) {
	if len(preds[blockID]) != 1 {
		return cmpFact{pred: CmpEq, lhs: NoValueID, rhs: NoValueID}, false
	}

	predBB := preds[blockID][0]
	term := &irFunc.Insts[irFunc.Blocks[predBB].Term]

	if term.Op != OpBranch || term.Target == term.ElseTarget {
		return cmpFact{pred: CmpEq, lhs: NoValueID, rhs: NoValueID}, false
	}

	condVal := term.Args[0]
	if int(condVal) >= len(defInst) || defInst[condVal] == NoInstID {
		return cmpFact{pred: CmpEq, lhs: NoValueID, rhs: NoValueID}, false
	}

	cmpInst := &irFunc.Insts[defInst[condVal]]
	if cmpInst.Op != OpICmp {
		return cmpFact{pred: CmpEq, lhs: NoValueID, rhs: NoValueID}, false
	}

	pred := cmpInst.CmpPred
	if term.ElseTarget == blockID {
		pred = invertCmpPred(pred)
	}

	return cmpFact{pred: pred, lhs: cmpInst.Args[0], rhs: cmpInst.Args[1]}, true
}

func bceRewriteBlock(irFunc *Func, blk *Block, factIdx *bceFactIndex, constInt map[ValueID]uint64) bool {
	if factIdx.count == 0 {
		return false
	}

	changed := false

	for _, instID := range blk.Insts {
		inst := &irFunc.Insts[instID]
		if inst.Op == OpICmp {
			if val, ok := evalCmpFromFacts(inst.CmpPred, inst.Args[0], inst.Args[1], factIdx); ok {
				setInstConstInt(inst, val)

				changed = true
			}

			continue
		}

		if tryDemoteCheckedStep(inst, factIdx, constInt) {
			changed = true
		}
	}

	return changed
}

func evalCmpFromFacts(pred CmpPred, lhs, rhs ValueID, factIdx *bceFactIndex) (uint64, bool) {
	if int(lhs) >= len(factIdx.byVal) {
		return 0, false
	}

	for _, fact := range slices.Backward(factIdx.byVal[lhs]) {
		if factImplies(fact, pred, lhs, rhs) {
			return 1, true
		}

		if factImplies(fact, invertCmpPred(pred), lhs, rhs) {
			return 0, true
		}
	}

	return 0, false
}

func factImplies(fact cmpFact, wantPred CmpPred, wantLHS, wantRHS ValueID) bool {
	if fact.lhs == wantLHS && fact.rhs == wantRHS {
		return predImplies(fact.pred, wantPred)
	}

	if fact.lhs == wantRHS && fact.rhs == wantLHS {
		return predImplies(swapCmpPred(fact.pred), wantPred)
	}

	return false
}

func predImplies(known, want CmpPred) bool {
	if known == want {
		return true
	}

	switch known {
	case CmpEq:
		return want == CmpSLe || want == CmpSGe || want == CmpULe || want == CmpUGe
	case CmpSLt, CmpSGt, CmpULt, CmpUGt:
		return strictPredImplies(known, want)
	case CmpNe, CmpSLe, CmpSGe, CmpULe, CmpUGe:
		return false
	default:
		return false
	}
}

func strictPredImplies(known, want CmpPred) bool {
	if want == CmpNe {
		return true
	}

	return (known == CmpSLt && want == CmpSLe) ||
		(known == CmpSGt && want == CmpSGe) ||
		(known == CmpULt && want == CmpULe) ||
		(known == CmpUGt && want == CmpUGe)
}

func invertCmpPred(pred CmpPred) CmpPred {
	inv := [...]CmpPred{
		CmpEq:  CmpNe,
		CmpNe:  CmpEq,
		CmpSLt: CmpSGe,
		CmpSLe: CmpSGt,
		CmpSGt: CmpSLe,
		CmpSGe: CmpSLt,
		CmpULt: CmpUGe,
		CmpULe: CmpUGt,
		CmpUGt: CmpULe,
		CmpUGe: CmpULt,
	}

	return inv[pred]
}

func swapCmpPred(pred CmpPred) CmpPred {
	swapped := [...]CmpPred{
		CmpEq:  CmpEq,
		CmpNe:  CmpNe,
		CmpSLt: CmpSGt,
		CmpSLe: CmpSGe,
		CmpSGt: CmpSLt,
		CmpSGe: CmpSLe,
		CmpULt: CmpUGt,
		CmpULe: CmpUGe,
		CmpUGt: CmpULt,
		CmpUGe: CmpULe,
	}

	return swapped[pred]
}

func tryDemoteCheckedStep(inst *Inst, factIdx *bceFactIndex, constInt map[ValueID]uint64) bool {
	if inst.Op == OpCheckedAdd {
		xVal, ok := matchStepByOne(inst.Args[0], inst.Args[1], constInt, true)
		if !ok {
			return false
		}

		if hasStrictUpperBound(xVal, inst.Signed, factIdx) {
			inst.Op = OpAdd
			inst.DataID = NoDataID

			return true
		}

		return false
	}

	if inst.Op == OpCheckedSub {
		xVal, ok := matchStepByOne(inst.Args[0], inst.Args[1], constInt, false)
		if !ok {
			return false
		}

		if hasStrictLowerBound(xVal, inst.Signed, factIdx) {
			inst.Op = OpSub
			inst.DataID = NoDataID

			return true
		}
	}

	return false
}

func matchStepByOne(lhs, rhs ValueID, constInt map[ValueID]uint64, commutative bool) (ValueID, bool) {
	if rVal, ok := constInt[rhs]; ok && rVal == 1 {
		return lhs, true
	}

	if commutative {
		if lVal, ok := constInt[lhs]; ok && lVal == 1 {
			return rhs, true
		}
	}

	return NoValueID, false
}

func hasStrictUpperBound(xVal ValueID, signed bool, factIdx *bceFactIndex) bool {
	if int(xVal) >= len(factIdx.byVal) {
		return false
	}

	wantLt := CmpULt
	wantGt := CmpUGt

	if signed {
		wantLt = CmpSLt
		wantGt = CmpSGt
	}

	for _, fact := range factIdx.byVal[xVal] {
		if fact.lhs == xVal && fact.pred == wantLt {
			return true
		}

		if fact.rhs == xVal && fact.pred == wantGt {
			return true
		}
	}

	return false
}

func hasStrictLowerBound(xVal ValueID, signed bool, factIdx *bceFactIndex) bool {
	if int(xVal) >= len(factIdx.byVal) {
		return false
	}

	wantGt := CmpUGt
	wantLt := CmpULt

	if signed {
		wantGt = CmpSGt
		wantLt = CmpSLt
	}

	for _, fact := range factIdx.byVal[xVal] {
		if fact.lhs == xVal && fact.pred == wantGt {
			return true
		}

		if fact.rhs == xVal && fact.pred == wantLt {
			return true
		}
	}

	return false
}
