package ir

// braun.go implements on-the-fly SSA construction with Basic Block Arguments following
// Braun, Buchwald, Hack, Leißa, Mallon, and Zwinkau (CC 2013),
// "Simple and Efficient Construction of Static Single Assignment Form"
// (https://doi.org/10.1007/978-3-642-37051-9_6).

type predEdge struct {
	from   BlockID
	isElse bool
}

type braunPhi struct {
	valID      ValueID
	block      BlockID
	varID      uint32
	typ        Type
	operands   []ValueID
	replacedBy ValueID
	removed    bool
}

type braunBuilder struct {
	fn             *Func
	varTypes       map[uint32]Type
	currentDef     map[uint32]map[BlockID]ValueID
	sealedBlocks   map[BlockID]bool
	incompletePhis map[BlockID][]*braunPhi
	blockPreds     map[BlockID][]predEdge
	blockPhis      map[BlockID][]*braunPhi
	phiByVal       map[ValueID]*braunPhi
	phiUsers       map[ValueID][]*braunPhi
}

func newBraunBuilder(fn *Func) *braunBuilder {
	return &braunBuilder{
		fn:             fn,
		varTypes:       make(map[uint32]Type),
		currentDef:     make(map[uint32]map[BlockID]ValueID),
		sealedBlocks:   make(map[BlockID]bool),
		incompletePhis: make(map[BlockID][]*braunPhi),
		blockPreds:     make(map[BlockID][]predEdge),
		blockPhis:      make(map[BlockID][]*braunPhi),
		phiByVal:       make(map[ValueID]*braunPhi),
		phiUsers:       make(map[ValueID][]*braunPhi),
	}
}

func (braun *braunBuilder) declareVar(varID uint32, typ Type) {
	braun.varTypes[varID] = typ
	if _, exists := braun.currentDef[varID]; !exists {
		braun.currentDef[varID] = make(map[BlockID]ValueID)
	}
}

func (braun *braunBuilder) addPredEdge(from, target BlockID, isElse bool) {
	braun.blockPreds[target] = append(braun.blockPreds[target], predEdge{
		from:   from,
		isElse: isElse,
	})
}

// writeVariable implements Algorithm 1 (writeVariable) from Braun et al. (2013).
func (braun *braunBuilder) writeVariable(varID uint32, block BlockID, val ValueID) {
	defs, exists := braun.currentDef[varID]
	if !exists {
		defs = make(map[BlockID]ValueID)
		braun.currentDef[varID] = defs
	}

	defs[block] = val
}

// readVariable implements Algorithm 1 (readVariable) from Braun et al. (2013).
func (braun *braunBuilder) readVariable(varID uint32, block BlockID) ValueID {
	if defs, exists := braun.currentDef[varID]; exists {
		if val, found := defs[block]; found {
			return braun.resolveAlias(val)
		}
	}

	return braun.readVariableRecursive(varID, block)
}

// readVariableRecursive implements Algorithm 2 from Braun et al. (2013).
func (braun *braunBuilder) readVariableRecursive(varID uint32, block BlockID) ValueID {
	var val ValueID

	if !braun.sealedBlocks[block] {
		phi := braun.newPhi(varID, block)
		braun.incompletePhis[block] = append(braun.incompletePhis[block], phi)
		val = phi.valID
	} else {
		preds := braun.blockPreds[block]
		switch len(preds) {
		case 0:
			// Uninitialized read at entry/unreachable block: materialize zero constant.
			val = braun.emitZeroAtBlockStart(block, braun.varTypes[varID])
		case 1:
			val = braun.readVariable(varID, preds[0].from)
		default:
			phi := braun.newPhi(varID, block)
			braun.writeVariable(varID, block, phi.valID)
			val = braun.addPhiOperands(varID, phi)
		}
	}

	braun.writeVariable(varID, block, val)

	return braun.resolveAlias(val)
}

func (braun *braunBuilder) newPhi(varID uint32, block BlockID) *braunPhi {
	typ := braun.varTypes[varID]
	valID := ValueID(clampUint32(len(braun.fn.Values)))
	braun.fn.Values = append(braun.fn.Values, Value{
		ID:       valID,
		Type:     typ,
		DefBlock: block,
		DefInst:  NoInstID,
		IsParam:  true,
	})

	phi := &braunPhi{
		valID:      valID,
		block:      block,
		varID:      varID,
		typ:        typ,
		operands:   nil,
		replacedBy: NoValueID,
		removed:    false,
	}
	braun.blockPhis[block] = append(braun.blockPhis[block], phi)
	braun.phiByVal[valID] = phi

	return phi
}

// addPhiOperands implements Algorithm 3 from Braun et al. (2013).
func (braun *braunBuilder) addPhiOperands(varID uint32, phi *braunPhi) ValueID {
	preds := braun.blockPreds[phi.block]
	phi.operands = make([]ValueID, len(preds))

	for idx, pred := range preds {
		opVal := braun.readVariable(varID, pred.from)
		phi.operands[idx] = opVal
		braun.registerPhiUse(opVal, phi)
	}

	return braun.tryRemoveTrivialPhi(phi)
}

func (braun *braunBuilder) registerPhiUse(val ValueID, user *braunPhi) {
	if val == user.valID || val == NoValueID {
		return
	}

	if _, isPhi := braun.phiByVal[val]; !isPhi {
		return
	}

	braun.phiUsers[val] = append(braun.phiUsers[val], user)
}

// tryRemoveTrivialPhi implements Algorithm 4 from Braun et al. (2013).
func (braun *braunBuilder) tryRemoveTrivialPhi(phi *braunPhi) ValueID {
	if phi.removed {
		return braun.resolveAlias(phi.valID)
	}

	same, trivial := braun.findUniquePhiOperand(phi)
	if !trivial {
		return phi.valID
	}

	if same == NoValueID {
		same = braun.emitZeroAtBlockStart(phi.block, phi.typ)
	}

	phi.removed = true
	phi.replacedBy = same
	braun.cascadeTrivialPhi(phi, same)

	return same
}

func (braun *braunBuilder) findUniquePhiOperand(phi *braunPhi) (ValueID, bool) {
	same := NoValueID

	for _, rawOp := range phi.operands {
		operand := braun.resolveAlias(rawOp)
		if operand == same || operand == phi.valID {
			continue
		}

		if same != NoValueID {
			return NoValueID, false
		}

		same = operand
	}

	return same, true
}

func (braun *braunBuilder) cascadeTrivialPhi(removed *braunPhi, replacement ValueID) {
	users := braun.phiUsers[removed.valID]
	delete(braun.phiUsers, removed.valID)

	for _, candidate := range users {
		if candidate.removed || candidate == removed {
			continue
		}

		resolvedRepl := braun.resolveAlias(replacement)
		referenced := false

		for idx, rawOp := range candidate.operands {
			if rawOp == removed.valID {
				candidate.operands[idx] = resolvedRepl
				referenced = true
			}
		}

		if referenced {
			braun.registerPhiUse(resolvedRepl, candidate)
			braun.tryRemoveTrivialPhi(candidate)
		}
	}
}

// sealBlock implements Algorithm 5 from Braun et al. (2013).
func (braun *braunBuilder) sealBlock(block BlockID) {
	if braun.sealedBlocks[block] {
		return
	}

	braun.sealedBlocks[block] = true

	for _, phi := range braun.incompletePhis[block] {
		braun.addPhiOperands(phi.varID, phi)
	}

	delete(braun.incompletePhis, block)
}

func (braun *braunBuilder) resolveAlias(val ValueID) ValueID {
	curr := val

	for {
		phi, ok := braun.phiByVal[curr]
		if !ok || !phi.removed || phi.replacedBy == NoValueID || phi.replacedBy == curr {
			return curr
		}

		curr = phi.replacedBy
	}
}

func (braun *braunBuilder) emitZeroAtBlockStart(block BlockID, typ Type) ValueID {
	if typ == TypeVoid {
		return NoValueID
	}

	zeroOp := OpConstInt
	if typ == TypeF32 || typ == TypeF64 {
		zeroOp = OpConstFloat
	}

	valID := braun.fn.NewValue(typ, block, NoInstID)
	instID := InstID(clampUint32(len(braun.fn.Insts)))
	braun.fn.Values[valID].DefInst = instID
	braun.fn.Insts = append(braun.fn.Insts, Inst{
		ID:           instID,
		Op:           zeroOp,
		Type:         typ,
		Result:       valID,
		ExtraResults: nil,
		Args:         nil,
		CallArgABI:   nil,
		ImmInt:       0,
		CmpPred:      CmpEq,
		Signed:       false,
		IsTailCall:   false,
		Target:       NoBlockID,
		TargetArgs:   nil,
		ElseTarget:   NoBlockID,
		ElseArgs:     nil,
		SwitchCases:  nil,
		Callee:       0,
		RuntimeSym:   "",
		DataID:       NoDataID,
		SlotID:       0,
	})

	// Prepend to the block so the constant dominates all uses in the block.
	blk := &braun.fn.Blocks[block]
	blk.Insts = append([]InstID{instID}, blk.Insts...)

	return valID
}

// finalize seals any remaining blocks, rewrites aliased values, and materializes
// surviving phis as explicit Basic Block Arguments + terminator edge arguments.
func (braun *braunBuilder) finalize() {
	for blockIdx := range braun.fn.Blocks {
		braun.sealBlock(BlockID(blockIdx))
	}

	braun.rewriteAliasedOperands()
	braun.attachBlockArgs()
}

func (braun *braunBuilder) rewriteAliasedOperands() {
	for instIdx := range braun.fn.Insts {
		inst := &braun.fn.Insts[instIdx]
		for argIdx, arg := range inst.Args {
			inst.Args[argIdx] = braun.resolveAlias(arg)
		}

		for argIdx, arg := range inst.TargetArgs {
			inst.TargetArgs[argIdx] = braun.resolveAlias(arg)
		}

		for argIdx, arg := range inst.ElseArgs {
			inst.ElseArgs[argIdx] = braun.resolveAlias(arg)
		}
	}
}

func (braun *braunBuilder) attachBlockArgs() {
	for blockIdx := range braun.fn.Blocks {
		blockID := BlockID(blockIdx)
		phis := braun.blockPhis[blockID]
		preds := braun.blockPreds[blockID]

		for _, phi := range phis {
			if phi.removed {
				continue
			}

			braun.fn.Blocks[blockID].Params = append(braun.fn.Blocks[blockID].Params, phi.valID)
			braun.appendPredEdgeArgs(phi, preds)
		}
	}
}

func (braun *braunBuilder) appendPredEdgeArgs(phi *braunPhi, preds []predEdge) {
	for predIdx, edge := range preds {
		termID := braun.fn.Blocks[edge.from].Term
		if termID == NoInstID {
			continue
		}

		opVal := braun.resolveAlias(phi.operands[predIdx])
		term := &braun.fn.Insts[termID]

		if edge.isElse {
			term.ElseArgs = append(term.ElseArgs, opVal)
		} else {
			term.TargetArgs = append(term.TargetArgs, opVal)
		}
	}
}
