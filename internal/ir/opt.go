package ir

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
)

// OptLevel controls which SSA LIR optimization passes are executed.
type OptLevel uint8

const (
	// OptNone disables SSA optimizations (used in Debug mode).
	OptNone OptLevel = iota
	// OptRelease enables the full SSA optimization pipeline (ReleaseSafe / ReleaseFast).
	OptRelease
)

const maxOptFixpointIters = 16

// Optimize runs the configured SSA LIR optimization pipeline over every non-extern function in mod.
func Optimize(mod *Module, level OptLevel) error {
	if mod == nil {
		return ErrNilMIR
	}

	if level == OptNone {
		return nil
	}

	// Pre-inline cleanup shrinks callees (SROA/SCCP/DCE) before measuring inline budgets.
	passDevirtualize(mod)
	optimizeFuncsPreInlineParallel(mod, mod.Funcs)

	if passInlining(mod) {
		optimizeFuncsPreInlineParallel(mod, mod.Funcs)
	}

	// Second devirtualize + inline round unlocks direct calls exposed by SROA/inlining
	// (e.g. `*dyn Writer` constructed in a helper and passed into `write_response`).
	passDevirtualize(mod)

	if passInlining(mod) {
		optimizeFuncsPreInlineParallel(mod, mod.Funcs)
	}

	runPostFixpointParallel(mod, mod.Funcs)
	passDevirtualize(mod)
	passModuleDCE(mod)

	return nil
}

func optimizeFuncsPreInlineParallel(mod *Module, funcs []*Func) {
	runFuncPool(funcs, func(fn *Func) {
		optimizeFuncFixpointOnly(mod, fn)
	})
}

func runPostFixpointParallel(mod *Module, funcs []*Func) {
	runFuncPool(funcs, func(fn *Func) {
		runPostFixpointOptPasses(mod, fn)
		compactReachableBlocks(fn)
	})
}

func runFuncPool(funcs []*Func, workFn func(*Func)) {
	work := make([]*Func, 0, len(funcs))

	for _, fn := range funcs {
		if fn != nil && !fn.IsExtern && len(fn.Blocks) > 0 {
			work = append(work, fn)
		}
	}

	workers := min(runtime.GOMAXPROCS(0), len(work))
	if workers <= 1 {
		for _, fn := range work {
			workFn(fn)
		}

		return
	}

	var (
		nextIdx atomic.Int64
		waitGrp sync.WaitGroup
	)

	waitGrp.Add(workers)

	for range workers {
		go func() {
			defer waitGrp.Done()

			for {
				idx := int(nextIdx.Add(1) - 1)
				if idx >= len(work) {
					return
				}

				workFn(work[idx])
			}
		}()
	}

	waitGrp.Wait()
}

type funcAnalysisCache struct {
	rpo      []BlockID
	dom      domTree
	rpoValid bool
	domValid bool
}

func (cache *funcAnalysisCache) invalidate() {
	cache.rpoValid = false
	cache.domValid = false
}

func (cache *funcAnalysisCache) getRPO(irFunc *Func) []BlockID {
	if !cache.rpoValid {
		cache.rpo = computeRPO(irFunc)
		cache.rpoValid = true
	}

	return cache.rpo
}

func (cache *funcAnalysisCache) getDom(irFunc *Func) *domTree {
	if !cache.domValid {
		cache.dom = computeDomTree(irFunc)
		cache.domValid = true
	}

	return &cache.dom
}

func optimizeFuncFixpointOnly(mod *Module, irFunc *Func) {
	passSROA(irFunc)
	passOptimizeStackSlots(irFunc)

	var cache funcAnalysisCache

	for range maxOptFixpointIters {
		changed := runFuncOptIteration(mod, irFunc, &cache)
		if !changed {
			break
		}
	}

	if passOptimizeStackSlots(irFunc) {
		cache.invalidate()
		runFuncOptIteration(mod, irFunc, &cache)
	}

	compactReachableBlocks(irFunc)
}

func runPostFixpointOptPasses(mod *Module, irFunc *Func) {
	var cache funcAnalysisCache

	loopChanged := passLoopRotate(irFunc)
	if loopChanged {
		if passSCCP(irFunc) {
			passSimplifyCFG(irFunc)
		}
	}

	if passLoopUnroll(irFunc) {
		loopChanged = true
	}

	if passLoopVectorize(irFunc) {
		loopChanged = true
	}

	if loopChanged {
		cache.invalidate()

		for range maxOptFixpointIters {
			if !runFuncOptIteration(mod, irFunc, &cache) {
				break
			}
		}
	}

	if passTailCallOpt(mod, irFunc) {
		passSimplifyCFG(irFunc)
	}

	if passFormSwitches(irFunc) {
		passDCE(irFunc)
	}
}

func runFuncOptIteration(mod *Module, irFunc *Func, cache *funcAnalysisCache) bool {
	changed := false

	if passSCCP(irFunc) {
		cache.invalidate()

		changed = true
	}

	if passInstCombineCached(irFunc, cache) {
		changed = true
	}

	if passBCECached(irFunc, cache) {
		changed = true
	}

	if passSimplifyCFG(irFunc) {
		cache.invalidate()

		changed = true
	}

	if passGVNCached(irFunc, cache) {
		changed = true
	}

	if passLICMCached(irFunc, cache) {
		changed = true
	}

	if passMemOptCached(mod, irFunc, cache) {
		changed = true
	}

	if passDSECached(irFunc, cache) {
		changed = true
	}

	if passDCECached(irFunc, cache) {
		changed = true
	}

	return changed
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
	irFunc.InvalidateUseLists()

	remapBlockRefs(irFunc, remap)
}

func remapBlockRefs(irFunc *Func, remap []BlockID) {
	for vIdx := range irFunc.Values {
		oldDef := irFunc.Values[vIdx].DefBlock
		if oldDef != NoBlockID && int(oldDef) < len(remap) && remap[oldDef] != NoBlockID {
			irFunc.Values[vIdx].DefBlock = remap[oldDef]
		} else {
			irFunc.Values[vIdx].DefBlock = NoBlockID
		}
	}

	for blockIdx := range irFunc.Blocks {
		blk := &irFunc.Blocks[blockIdx]
		if blk.Term != NoInstID {
			remapTermTargets(&irFunc.Insts[blk.Term], remap)
		}
	}
}

func remapTermTargets(term *Inst, remap []BlockID) {
	if term.Target != NoBlockID && int(term.Target) < len(remap) {
		term.Target = remap[term.Target]
	}

	if term.ElseTarget != NoBlockID && int(term.ElseTarget) < len(remap) {
		term.ElseTarget = remap[term.ElseTarget]
	}

	for idx := range term.SwitchCases {
		target := term.SwitchCases[idx].Target
		if target != NoBlockID && int(target) < len(remap) {
			term.SwitchCases[idx].Target = remap[target]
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
		OpBitCast:    true,
		OpSIToFP:     true,
		OpUIToFP:     true,
		OpFPToSI:     true,
		OpFPToUI:     true,
		OpFPExt:        true,
		OpFPTrunc:      true,
		OpVAddI32:      true,
		OpVSubI32:      true,
		OpVAddF64:      true,
		OpVMulF64:      true,
		OpVSplatI32:    true,
		OpVSplatF64:    true,
		OpVExtractLane: true,
	}

	return int(irOp) < len(pureOps) && pureOps[irOp]
}

func isRemovableIfUnused(op Op) bool {
	return isPureNoTrap(op) || op == OpLoad || op == OpVLoad128
}

func isCommutativeOp(op Op) bool {
	return op == OpAdd || op == OpMul || op == OpAnd || op == OpOr || op == OpXor ||
		op == OpFAdd || op == OpFMul || op == OpVAddI32 || op == OpVAddF64 || op == OpVMulF64
}

func newValueRemap(numValues int) []ValueID {
	remap := make([]ValueID, numValues)
	for idx := range remap {
		remap[idx] = ValueID(clampUint32(idx))
	}

	return remap
}

func resolveValueRemap(remap []ValueID, val ValueID) ValueID {
	if val == NoValueID || int(val) >= len(remap) {
		return val
	}

	curr := val
	for int(curr) < len(remap) && remap[curr] != curr {
		curr = remap[curr]
	}

	// Path compression for O(alpha(N)) amortized lookup.
	walk := val
	for walk != curr {
		next := remap[walk]
		remap[walk] = curr
		walk = next
	}

	return curr
}

func recordValueRemap(remap []ValueID, oldVal, newVal ValueID) {
	if oldVal == NoValueID || newVal == NoValueID || int(oldVal) >= len(remap) {
		return
	}

	target := resolveValueRemap(remap, newVal)
	if target != oldVal {
		remap[oldVal] = target
	}
}

func applyValueRemap(irFunc *Func, remap []ValueID) {
	for blockIdx := range irFunc.Blocks {
		block := &irFunc.Blocks[blockIdx]
		for _, instID := range block.Insts {
			remapInstOperands(&irFunc.Insts[instID], remap)
		}

		if block.Term != NoInstID {
			remapInstOperands(&irFunc.Insts[block.Term], remap)
		}
	}
}

func remapInstOperands(inst *Inst, remap []ValueID) {
	for idx, arg := range inst.Args {
		inst.Args[idx] = resolveValueRemap(remap, arg)
	}

	for idx, arg := range inst.TargetArgs {
		inst.TargetArgs[idx] = resolveValueRemap(remap, arg)
	}

	for idx, arg := range inst.ElseArgs {
		inst.ElseArgs[idx] = resolveValueRemap(remap, arg)
	}
}

func replaceAllUses(irFunc *Func, oldVal, newVal ValueID) {
	irFunc.ReplaceAllUses(oldVal, newVal)
}

// passModuleDCE removes unreachable non-extern internal functions and unreferenced read-only data
// objects (such as dead trait vtables after devirtualization), compacting mod.Funcs and
// mod.ReadOnlyData and remapping all FuncID and DataID references across the module.
func passModuleDCE(mod *Module) {
	if len(mod.Funcs) == 0 {
		return
	}

	liveFuncs, liveData := collectLiveModuleReachability(mod)
	liveFuncCount := countLiveFuncs(mod.Funcs, liveFuncs)

	if liveFuncCount < len(mod.Funcs) {
		remap := compactModuleFuncs(mod, liveFuncs, liveFuncCount)
		remapModuleFuncRefs(mod, remap)
	}

	liveDataCount := countLiveFlags(liveData)
	if liveDataCount < len(mod.ReadOnlyData) {
		dataRemap := compactModuleReadOnlyData(mod, liveData, liveDataCount)
		remapModuleDataRefs(mod, dataRemap)
	}
}

func countLiveFuncs(funcs []*Func, live []bool) int {
	count := 0

	for idx, irFunc := range funcs {
		if irFunc != nil && live[idx] {
			count++
		}
	}

	return count
}

func countLiveFlags(flags []bool) int {
	count := 0

	for _, isLive := range flags {
		if isLive {
			count++
		}
	}

	return count
}

func compactModuleReadOnlyData(mod *Module, liveData []bool, liveCount int) []DataID {
	remap := make([]DataID, len(mod.ReadOnlyData))
	compacted := make([]DataObject, 0, liveCount)
	dedup := make(map[string]DataID, liveCount)

	for oldIdx, obj := range mod.ReadOnlyData {
		if !liveData[oldIdx] {
			remap[oldIdx] = NoDataID

			continue
		}

		newID := DataID(clampUint32(len(compacted)))
		remap[oldIdx] = newID
		obj.ID = newID
		compacted = append(compacted, obj)

		if len(obj.Relocs) == 0 {
			dedup[string(obj.Bytes)] = newID
		}
	}

	mod.ReadOnlyData = compacted
	mod.rodataDedup = dedup

	return remap
}

func remapModuleDataRefs(mod *Module, remap []DataID) {
	for _, irFunc := range mod.Funcs {
		if irFunc == nil || irFunc.IsExtern {
			continue
		}

		for blockIdx := range irFunc.Blocks {
			block := &irFunc.Blocks[blockIdx]
			for _, instID := range block.Insts {
				remapInstDataID(&irFunc.Insts[instID], remap)
			}

			if block.Term != NoInstID {
				remapInstDataID(&irFunc.Insts[block.Term], remap)
			}
		}
	}
}

func remapInstDataID(inst *Inst, remap []DataID) {
	if !instUsesDataID(inst.Op) || inst.DataID == NoDataID || int(inst.DataID) >= len(remap) {
		return
	}

	if newID := remap[inst.DataID]; newID != NoDataID {
		inst.DataID = newID
	}
}

func instUsesDataID(op Op) bool {
	return op == OpDataAddr || op == OpTrap ||
		op == OpCheckedAdd || op == OpCheckedSub || op == OpCheckedMul
}

func compactModuleFuncs(mod *Module, live []bool, liveCount int) []FuncID {
	remap := make([]FuncID, len(mod.Funcs))
	compacted := make([]*Func, 0, liveCount)

	for oldIdx, irFunc := range mod.Funcs {
		if irFunc == nil || !live[oldIdx] {
			continue
		}

		newID := FuncID(clampUint32(len(compacted)))
		remap[oldIdx] = newID
		irFunc.ID = newID
		compacted = append(compacted, irFunc)
	}

	mod.Funcs = compacted

	if mod.EntryFunc != NoFuncID {
		mod.EntryFunc = remap[mod.EntryFunc]
	}

	if mod.HasInitFunc {
		mod.InitFunc = remap[mod.InitFunc]
	}

	return remap
}

func remapModuleFuncRefs(mod *Module, remap []FuncID) {
	for _, irFunc := range mod.Funcs {
		if irFunc == nil || irFunc.IsExtern {
			continue
		}

		for instIdx := range irFunc.Insts {
			inst := &irFunc.Insts[instIdx]
			if (inst.Op == OpCall || inst.Op == OpFuncAddr) && int(inst.Callee) < len(remap) {
				inst.Callee = remap[inst.Callee]
			}
		}
	}
}

type moduleReachState struct {
	mod       *Module
	live      []bool
	liveData  []bool
	funcBySym map[string]FuncID
	dataBySym map[string]DataID
	queue     []FuncID
}

func (st *moduleReachState) markFunc(funcID FuncID) {
	if int(funcID) >= len(st.mod.Funcs) || st.mod.Funcs[funcID] == nil || st.live[funcID] {
		return
	}

	st.live[funcID] = true

	st.queue = append(st.queue, funcID)
}

func (st *moduleReachState) markDataRelocs(dataID DataID) {
	if int(dataID) >= len(st.mod.ReadOnlyData) || st.liveData[dataID] {
		return
	}

	st.liveData[dataID] = true

	for _, reloc := range st.mod.ReadOnlyData[dataID].Relocs {
		if targetID, ok := st.funcBySym[reloc.Symbol]; ok {
			st.markFunc(targetID)
		}

		if targetData, ok := st.dataBySym[reloc.Symbol]; ok {
			st.markDataRelocs(targetData)
		}
	}
}

func (st *moduleReachState) scanInst(inst *Inst) {
	if inst.Op == OpCall || inst.Op == OpFuncAddr {
		st.markFunc(inst.Callee)
	}

	if instUsesDataID(inst.Op) && inst.DataID != NoDataID {
		st.markDataRelocs(inst.DataID)
	}
}

func (st *moduleReachState) scanFunc(irFunc *Func) {
	if irFunc == nil || irFunc.IsExtern {
		return
	}

	for _, blockID := range computeRPO(irFunc) {
		block := &irFunc.Blocks[blockID]
		for _, instID := range block.Insts {
			st.scanInst(&irFunc.Insts[instID])
		}

		if block.Term != NoInstID {
			st.scanInst(&irFunc.Insts[block.Term])
		}
	}
}

func collectLiveModuleReachability(mod *Module) ([]bool, []bool) {
	state := &moduleReachState{
		mod:       mod,
		live:      make([]bool, len(mod.Funcs)),
		liveData:  make([]bool, len(mod.ReadOnlyData)),
		funcBySym: make(map[string]FuncID, len(mod.Funcs)),
		dataBySym: make(map[string]DataID, len(mod.ReadOnlyData)),
		queue:     make([]FuncID, 0, len(mod.Funcs)),
	}

	for idx, obj := range mod.ReadOnlyData {
		state.dataBySym[obj.Symbol] = DataID(clampUint32(idx))
	}

	if mod.EntryFunc != NoFuncID {
		state.markFunc(mod.EntryFunc)
	} else {
		for idx := range mod.Funcs {
			state.markFunc(FuncID(clampUint32(idx)))
		}
	}

	if mod.HasInitFunc {
		state.markFunc(mod.InitFunc)
	}

	// Keep extern declarations and any non-mangled exported C/ABI functions (e.g. `extern "C"` exports).
	for idx, irFunc := range mod.Funcs {
		if irFunc == nil {
			continue
		}

		funcID := FuncID(clampUint32(idx))
		state.funcBySym[irFunc.LinkName] = funcID

		if irFunc.IsExtern || !isInternalMangledName(irFunc.LinkName) {
			state.markFunc(funcID)
		}
	}

	for len(state.queue) > 0 {
		currID := state.queue[len(state.queue)-1]
		state.queue = state.queue[:len(state.queue)-1]
		state.scanFunc(mod.Funcs[currID])
	}

	return state.live, state.liveData
}

func isInternalMangledName(linkName string) bool {
	return len(linkName) > 7 && linkName[:7] == "tmznr__"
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

// OptimizeAndVerifyPerPass optimizes mod while running Verify after every single pass
// to pinpoint any pass that violates SSA, typing, metadata, or dominance invariants.
func OptimizeAndVerifyPerPass(mod *Module, level OptLevel) error {
	if mod == nil {
		return ErrNilMIR
	}

	if level == OptNone {
		return Verify(mod)
	}

	passDevirtualize(mod)

	err := Verify(mod)
	if err != nil {
		return fmt.Errorf("post-devirtualize verification failed: %w", err)
	}

	passInlining(mod)

	err = Verify(mod)
	if err != nil {
		return fmt.Errorf("post-inlining verification failed: %w", err)
	}

	err = verifyAllFuncsPerPass(mod)
	if err != nil {
		return err
	}

	passDevirtualize(mod)
	passModuleDCE(mod)

	err = Verify(mod)
	if err != nil {
		return fmt.Errorf("post-optimize module verification failed: %w", err)
	}

	return nil
}

func verifyAllFuncsPerPass(mod *Module) error {
	for _, fn := range mod.Funcs {
		if fn == nil || fn.IsExtern || len(fn.Blocks) == 0 {
			continue
		}

		err := optimizeFuncVerifyPerPass(mod, fn)
		if err != nil {
			return err
		}
	}

	return nil
}

func optimizeFuncVerifyPerPass(mod *Module, irFunc *Func) error {
	passSROA(irFunc)

	err := verifyFunc(mod, irFunc)
	if err != nil {
		return fmt.Errorf("post-sroa verification failed on `%s`: %w", irFunc.LinkName, err)
	}

	type namedPass struct {
		name string
		run  func(*Func) bool
	}

	passes := []namedPass{
		{name: "sccp", run: passSCCP},
		{name: "instcombine", run: passInstCombine},
		{name: "bce", run: passBCE},
		{name: "simplifycfg", run: passSimplifyCFG},
		{name: "gvn", run: passGVN},
		{name: "licm", run: passLICM},
		{name: "memopt", run: func(fn *Func) bool { return passMemOptMod(mod, fn) }},
		{name: "dse", run: passDSE},
		{name: "dce", run: passDCE},
	}

	for range maxOptFixpointIters {
		changed := false

		for _, pass := range passes {
			if pass.run(irFunc) {
				changed = true
			}

			err = verifyFunc(mod, irFunc)
			if err != nil {
				return fmt.Errorf("post-%s verification failed on `%s`: %w", pass.name, irFunc.LinkName, err)
			}
		}

		if !changed {
			break
		}
	}

	err = verifyPostFixpointPasses(mod, irFunc)
	if err != nil {
		return err
	}

	compactReachableBlocks(irFunc)

	err = verifyFunc(mod, irFunc)
	if err != nil {
		return fmt.Errorf("post-compact verification failed on `%s`: %w", irFunc.LinkName, err)
	}

	return nil
}

func verifyPostFixpointPasses(mod *Module, irFunc *Func) error {
	type namedPass struct {
		name string
		run  func(*Func) bool
	}

	postPasses := []namedPass{
		{name: "looprotate", run: passLoopRotate},
		{name: "sccp_post_rotate", run: passSCCP},
		{name: "simplifycfg_post_rotate", run: passSimplifyCFG},
		{name: "loopunroll", run: passLoopUnroll},
		{name: "loopvectorize", run: passLoopVectorize},
		{name: "simplifycfg_post", run: passSimplifyCFG},
		{name: "tco", run: func(fn *Func) bool { return passTailCallOpt(mod, fn) }},
		{name: "formswitches", run: passFormSwitches},
		{name: "dce_post", run: passDCE},
	}

	for _, pass := range postPasses {
		pass.run(irFunc)

		err := verifyFunc(mod, irFunc)
		if err != nil {
			return fmt.Errorf("post-%s verification failed on `%s`: %w", pass.name, irFunc.LinkName, err)
		}
	}

	return nil
}
