package mir

import (
	"fmt"
	"math/bits"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	wordBits              = 64
	escapeSummaryExtraIt  = 4
	builtinStoreArgCount  = 2
	builtinCmpXchgArgs    = 3
	scratchSetsInitialCap = 16
	paramWordGroups       = 2
)

// EscapeError reports a stack-allocated local reference escaping its defining function,
// carrying source spans for structured E0325 diagnostic rendering.
type EscapeError struct {
	FuncName  string
	LocalName string
	Reason    string
	Span      source.Span
	LocalSpan source.Span
}

// Error implements the error interface.
func (esc *EscapeError) Error() string {
	return fmt.Sprintf(
		"%s: reference to local variable `%s` in `%s` cannot escape (%s)",
		ErrEscape.Error(), esc.LocalName, esc.FuncName, esc.Reason,
	)
}

// Unwrap allows errors.Is(err, mir.ErrEscape) matching.
func (esc *EscapeError) Unwrap() error {
	return ErrEscape
}

// localBitSet tracks stack-local addresses, direct parameter pointers, values loaded
// through parameter pointers, and external (global/heap/rodata) provenance.
type localBitSet struct {
	locals      []uint64
	paramDirect []uint64
	paramDeref  []uint64
	external    bool
}

func newLocalBitSet(localWords, paramWords int) localBitSet {
	return localBitSet{
		locals:      make([]uint64, localWords),
		paramDirect: make([]uint64, paramWords),
		paramDeref:  make([]uint64, paramWords),
		external:    false,
	}
}

func addBit(words []uint64, idx int) bool {
	wordIdx := idx / wordBits
	if wordIdx < 0 || wordIdx >= len(words) {
		return false
	}

	bitMask := uint64(1) << (uint(idx) % wordBits)
	if (words[wordIdx] & bitMask) != 0 {
		return false
	}

	words[wordIdx] |= bitMask

	return true
}

func unionBits(dst, src []uint64) bool {
	changed := false

	for idx, word := range src {
		if idx >= len(dst) {
			break
		}

		merged := dst[idx] | word
		if merged != dst[idx] {
			dst[idx] = merged
			changed = true
		}
	}

	return changed
}

func forEachBit(words []uint64, visit func(int)) {
	for wordIdx, word := range words {
		for rem := word; rem != 0; rem &= rem - 1 {
			bitIdx := bits.TrailingZeros64(rem)
			visit(wordIdx*wordBits + bitIdx)
		}
	}
}

func hasAnyBit(words []uint64) bool {
	for _, word := range words {
		if word != 0 {
			return true
		}
	}

	return false
}

func (set *localBitSet) addLocal(local LocalID) bool {
	return addBit(set.locals, int(local))
}

func (set *localBitSet) addParamDirect(paramIdx int) bool {
	return addBit(set.paramDirect, paramIdx)
}

func (set *localBitSet) addParamDeref(paramIdx int) {
	addBit(set.paramDeref, paramIdx)
}

func (set *localBitSet) unionFrom(other localBitSet) bool {
	changed := false

	if other.external && !set.external {
		set.external = true
		changed = true
	}

	if unionBits(set.locals, other.locals) {
		changed = true
	}

	if unionBits(set.paramDirect, other.paramDirect) {
		changed = true
	}

	if unionBits(set.paramDeref, other.paramDeref) {
		changed = true
	}

	return changed
}

func (set *localBitSet) firstLocal() (LocalID, bool) {
	for wordIdx, word := range set.locals {
		if word == 0 {
			continue
		}

		bitIdx := bits.TrailingZeros64(word)
		localIdx := wordIdx*wordBits + bitIdx

		return LocalID(clampUint32(localIdx)), true
	}

	return 0, false
}

func (set *localBitSet) forEachLocal(visit func(LocalID)) {
	forEachBit(set.locals, func(idx int) {
		visit(LocalID(clampUint32(idx)))
	})
}

func (set *localBitSet) hasExternalOrParam() bool {
	return set.external || hasAnyBit(set.paramDirect) || hasAnyBit(set.paramDeref)
}

// funcEscapeSummary captures interprocedural parameter escape/flow behavior for one MIR function.
type funcEscapeSummary struct {
	paramCount          int
	returnsExternal     bool
	paramDirectToReturn []bool
	paramDerefToReturn  []bool
	paramDirectToGlobal []bool
	paramDerefToGlobal  []bool
	paramDirectToParam  [][]bool
	paramDerefToParam   [][]bool
}

func newFuncEscapeSummary(paramCount int) *funcEscapeSummary {
	directToParam := make([][]bool, paramCount)
	derefToParam := make([][]bool, paramCount)

	for idx := range paramCount {
		directToParam[idx] = make([]bool, paramCount)
		derefToParam[idx] = make([]bool, paramCount)
	}

	return &funcEscapeSummary{
		paramCount:          paramCount,
		returnsExternal:     false,
		paramDirectToReturn: make([]bool, paramCount),
		paramDerefToReturn:  make([]bool, paramCount),
		paramDirectToGlobal: make([]bool, paramCount),
		paramDerefToGlobal:  make([]bool, paramCount),
		paramDirectToParam:  directToParam,
		paramDerefToParam:   derefToParam,
	}
}

func newConservativeSummary(paramCount int) *funcEscapeSummary {
	sum := newFuncEscapeSummary(paramCount)
	sum.returnsExternal = true

	for idx := range paramCount {
		sum.paramDirectToReturn[idx] = true
		sum.paramDerefToReturn[idx] = true
	}

	return sum
}

func (sum *funcEscapeSummary) unionFrom(other *funcEscapeSummary) {
	sum.returnsExternal = sum.returnsExternal || other.returnsExternal

	limit := min(sum.paramCount, other.paramCount)
	for idx := range limit {
		sum.paramDirectToReturn[idx] = sum.paramDirectToReturn[idx] || other.paramDirectToReturn[idx]
		sum.paramDerefToReturn[idx] = sum.paramDerefToReturn[idx] || other.paramDerefToReturn[idx]
		sum.paramDirectToGlobal[idx] = sum.paramDirectToGlobal[idx] || other.paramDirectToGlobal[idx]
		sum.paramDerefToGlobal[idx] = sum.paramDerefToGlobal[idx] || other.paramDerefToGlobal[idx]

		for dst := range limit {
			sum.paramDirectToParam[idx][dst] = sum.paramDirectToParam[idx][dst] || other.paramDirectToParam[idx][dst]
			sum.paramDerefToParam[idx][dst] = sum.paramDerefToParam[idx][dst] || other.paramDerefToParam[idx][dst]
		}
	}
}

type vtableSlotKey struct {
	trait *sema.TraitInfo
	slot  uint32
}

type escapeProgramCtx struct {
	prog           *Program
	summaries      []*funcEscapeSummary
	addrTaken      []FuncID
	vtableSlots    map[vtableSlotKey][]FuncID
	vtableSlotsAny map[uint32][]FuncID
	typeRefCache   map[*sema.Type]bool
}

func (ctx *escapeProgramCtx) vtableTargetsFor(trait *sema.TraitInfo, slot uint32) []FuncID {
	if trait != nil {
		return ctx.vtableSlots[vtableSlotKey{trait: trait, slot: slot}]
	}

	return ctx.vtableSlotsAny[slot]
}

func (ctx *escapeProgramCtx) typeMayContainRef(typ *sema.Type) bool {
	typ = unwrapDistinct(typ)
	if typ == nil {
		return false
	}

	if cached, ok := ctx.typeRefCache[typ]; ok {
		return cached
	}

	res := typeMayContainRef(typ, nil)
	ctx.typeRefCache[typ] = res

	return res
}

type escapeAnalyzer struct {
	ctx            *escapeProgramCtx
	fn             *Func
	summary        *funcEscapeSummary
	localWords     int
	paramWords     int
	pts            []localBitSet
	scratch        []uint64
	scratchPos     int
	changed        bool
	summaryChanged bool
}

// analyzeEscapes verifies via interprocedural points-to dataflow that no address or slice
// pointing to a stack-allocated local variable escapes its defining function.
func analyzeEscapes(prog *Program) error {
	ctx := buildEscapeProgramCtx(prog)
	computeProgramEscapeSummaries(ctx)

	return checkProgramEscapes(ctx)
}

func computeProgramEscapeSummaries(ctx *escapeProgramCtx) {
	graph := buildEscapeCallGraph(ctx)
	sccs := computeCallGraphSCCs(graph)

	for _, comp := range sccs {
		solveEscapeSCC(ctx, graph, comp)
	}
}

func checkProgramEscapes(ctx *escapeProgramCtx) error {
	for idx, mirFunc := range ctx.prog.Funcs {
		if mirFunc == nil || mirFunc.IsExtern || len(mirFunc.Blocks) == 0 {
			continue
		}

		analyzer := runFuncPointsTo(ctx, mirFunc, ctx.summaries[idx])

		err := analyzer.checkAllEscapes()
		if err != nil {
			return err
		}
	}

	return nil
}

func buildEscapeProgramCtx(prog *Program) *escapeProgramCtx {
	summaries := make([]*funcEscapeSummary, len(prog.Funcs))

	for idx, mirFunc := range prog.Funcs {
		if mirFunc == nil {
			continue
		}

		if mirFunc.IsExtern {
			summaries[idx] = buildExternEscapeSummary(mirFunc)
		} else {
			summaries[idx] = newFuncEscapeSummary(mirFunc.ParamCount)
		}
	}

	addrTaken, vtableSlots, vtableSlotsAny := collectIndirectCallTargets(prog)

	return &escapeProgramCtx{
		prog:           prog,
		summaries:      summaries,
		addrTaken:      addrTaken,
		vtableSlots:    vtableSlots,
		vtableSlotsAny: vtableSlotsAny,
		typeRefCache:   make(map[*sema.Type]bool),
	}
}

func buildExternEscapeSummary(mirFunc *Func) *funcEscapeSummary {
	retCap := mirFunc.ReturnCapture
	if retCap == nil || !retCap.Explicit || retCap.Universal {
		return newConservativeSummary(mirFunc.ParamCount)
	}

	sum := newFuncEscapeSummary(mirFunc.ParamCount)

	for idx := range mirFunc.ParamCount {
		if idx >= len(mirFunc.ParamNames) {
			continue
		}

		name := mirFunc.ParamNames[idx]
		if name != "" && retCap.Subsumes(sema.SingleCaptureSet(name, false), nil) {
			sum.paramDirectToReturn[idx] = true
			sum.paramDerefToReturn[idx] = true
		}
	}

	return sum
}

func collectIndirectCallTargets(prog *Program) ([]FuncID, map[vtableSlotKey][]FuncID, map[uint32][]FuncID) {
	seen := make(map[FuncID]bool)
	vtableSlots := make(map[vtableSlotKey][]FuncID)
	vtableSlotsAny := make(map[uint32][]FuncID)

	for _, vt := range prog.VTables {
		for slotIdx, fnID := range vt.Methods {
			slot := clampUint32(slotIdx)
			key := vtableSlotKey{trait: vt.Trait, slot: slot}
			vtableSlots[key] = append(vtableSlots[key], fnID)
			vtableSlotsAny[slot] = append(vtableSlotsAny[slot], fnID)
			seen[fnID] = true
		}
	}

	for _, mirFunc := range prog.Funcs {
		if mirFunc == nil || mirFunc.IsExtern {
			continue
		}

		collectFuncAddrTargetsInFunc(mirFunc, seen)
	}

	addrTaken := make([]FuncID, 0, len(seen))
	for fnID := range seen {
		addrTaken = append(addrTaken, fnID)
	}

	return addrTaken, vtableSlots, vtableSlotsAny
}

func collectFuncAddrTargetsInFunc(mirFunc *Func, seen map[FuncID]bool) {
	recordOp := func(operand Operand) {
		if operand.Kind == OperandFuncAddr {
			seen[operand.FuncID] = true
		}
	}

	for blockIdx := range mirFunc.Blocks {
		blk := &mirFunc.Blocks[blockIdx]
		for stmtIdx := range blk.Stmts {
			rval := &blk.Stmts[stmtIdx].Value
			recordOp(rval.Operand)
			recordOp(rval.LHS)
			recordOp(rval.RHS)

			for _, item := range rval.Operands {
				recordOp(item)
			}

			if rval.Kind == RvalueClosure {
				seen[rval.FuncID] = true
			}
		}

		recordOp(blk.Term.CalleeOp)
		recordOp(blk.Term.Value)

		for _, arg := range blk.Term.Args {
			recordOp(arg)
		}
	}
}

func runFuncPointsTo(ctx *escapeProgramCtx, mirFunc *Func, summary *funcEscapeSummary) *escapeAnalyzer {
	numLocals := len(mirFunc.Locals)
	localWords := (numLocals + wordBits - 1) / wordBits
	paramWords := (mirFunc.ParamCount + wordBits - 1) / wordBits
	wordsPerSet := localWords + paramWordGroups*paramWords

	analyzer := &escapeAnalyzer{
		ctx:            ctx,
		fn:             mirFunc,
		summary:        summary,
		localWords:     localWords,
		paramWords:     paramWords,
		pts:            make([]localBitSet, numLocals),
		scratch:        make([]uint64, max(wordsPerSet*scratchSetsInitialCap, 1)),
		scratchPos:     0,
		changed:        true,
		summaryChanged: false,
	}

	slab := make([]uint64, numLocals*wordsPerSet)
	slabOff := 0

	for idx, local := range mirFunc.Locals {
		analyzer.pts[idx] = sliceBitSetFromSlab(slab, &slabOff, localWords, paramWords)
		if local.IsParam && idx < mirFunc.ParamCount {
			analyzer.pts[idx].addParamDirect(idx)
		}
	}

	reachable := computeReachableBlocks(mirFunc)

	for analyzer.changed {
		analyzer.changed = false

		for _, blockID := range reachable {
			analyzer.stepBlock(&mirFunc.Blocks[blockID])
		}
	}

	return analyzer
}

func sliceBitSetFromSlab(slab []uint64, offset *int, localWords, paramWords int) localBitSet {
	off := *offset
	locals := slab[off : off+localWords]
	off += localWords
	paramDirect := slab[off : off+paramWords]
	off += paramWords
	paramDeref := slab[off : off+paramWords]
	off += paramWords
	*offset = off

	return localBitSet{
		locals:      locals,
		paramDirect: paramDirect,
		paramDeref:  paramDeref,
		external:    false,
	}
}

func (ea *escapeAnalyzer) resetScratch() {
	clear(ea.scratch[:ea.scratchPos])
	ea.scratchPos = 0
}

func (ea *escapeAnalyzer) emptySet() localBitSet {
	need := ea.localWords + paramWordGroups*ea.paramWords
	if need == 0 {
		return localBitSet{locals: nil, paramDirect: nil, paramDeref: nil, external: false}
	}

	if ea.scratchPos+need > len(ea.scratch) {
		// Fall back to fresh heap allocation only if one single expression exceeds the reusable scratch slab.
		return newLocalBitSet(ea.localWords, ea.paramWords)
	}

	return sliceBitSetFromSlab(ea.scratch, &ea.scratchPos, ea.localWords, ea.paramWords)
}

func computeReachableBlocks(mirFunc *Func) []BlockID {
	visited := make([]bool, len(mirFunc.Blocks))
	order := make([]BlockID, 0, len(mirFunc.Blocks))
	stack := []BlockID{mirFunc.EntryBlock}

	for len(stack) > 0 {
		curr := stack[len(stack)-1]
		stack = stack[:len(stack)-1]

		if int(curr) >= len(mirFunc.Blocks) || visited[curr] {
			continue
		}

		visited[curr] = true

		order = append(order, curr)

		for _, succ := range termSuccessors(&mirFunc.Blocks[curr].Term) {
			if int(succ) < len(mirFunc.Blocks) && !visited[succ] {
				stack = append(stack, succ)
			}
		}
	}

	return order
}

func termSuccessors(term *Terminator) []BlockID {
	switch term.Kind {
	case TermGoto, TermCall, TermCallIndirect, TermCallDyn, TermCallBuiltin, TermAssert:
		return []BlockID{term.Target}
	case TermBranch:
		return []BlockID{term.TrueTarget, term.FalseTarget}
	case TermInvalid, TermReturn, TermUnreachable:
		return nil
	}

	return nil
}

func (ea *escapeAnalyzer) stepBlock(block *BasicBlock) {
	for idx := range block.Stmts {
		stmt := &block.Stmts[idx]
		if stmt.Kind == StmtAssign {
			ea.resetScratch()
			rhsSet := ea.evalRvalue(stmt.Value)
			ea.assignToPlace(stmt.Dst, rhsSet)
		}
	}

	ea.resetScratch()
	ea.stepTerminator(&block.Term)
}

func (ea *escapeAnalyzer) stepTerminator(term *Terminator) {
	if term.Kind == TermReturn && term.HasValue {
		if ea.ctx.typeMayContainRef(ea.fn.ReturnType) {
			retSet := ea.evalOperand(term.Value)
			ea.recordReturnFlow(retSet)
		}

		return
	}

	if term.Kind == TermCallBuiltin {
		ea.stepBuiltinTerm(term)

		return
	}

	if term.Kind != TermCall && term.Kind != TermCallIndirect && term.Kind != TermCallDyn {
		return
	}

	ea.stepCallTerm(term)
}

func isStoreLikeBuiltin(builtin sema.BuiltinID) bool {
	return builtin == sema.BuiltinVolatileStore || builtin == sema.BuiltinAtomicStore ||
		builtin == sema.BuiltinAtomicXchg
}

func isUnsafeCellBuiltin(builtin sema.BuiltinID) bool {
	return builtin == sema.BuiltinUnsafeCellNew ||
		builtin == sema.BuiltinUnsafeCellGet ||
		builtin == sema.BuiltinUnsafeCellIntoInner
}

func isProvenancePreservingBuiltin(builtin sema.BuiltinID) bool {
	if isUnsafeCellBuiltin(builtin) {
		return true
	}

	return builtin == sema.BuiltinSlicePtr || builtin == sema.BuiltinSliceFromRaw ||
		builtin == sema.BuiltinMultiFromSingle || builtin == sema.BuiltinPtrFromAddr ||
		builtin == sema.BuiltinPtrToAddr || builtin == sema.BuiltinIntBitCast ||
		builtin == sema.BuiltinIntTruncate || builtin == sema.BuiltinIntTryFrom
}

func isLoadLikeBuiltin(builtin sema.BuiltinID) bool {
	return builtin == sema.BuiltinVolatileLoad || builtin == sema.BuiltinAtomicLoad ||
		builtin == sema.BuiltinAtomicXchg || builtin == sema.BuiltinAtomicCmpXchg
}

func (ea *escapeAnalyzer) stepBuiltinTerm(term *Terminator) {
	if isStoreLikeBuiltin(term.Builtin) && len(term.Args) >= builtinStoreArgCount {
		ea.flowIndirectStore(ea.evalOperand(term.Args[0]), ea.evalOperand(term.Args[1]))
	} else if term.Builtin == sema.BuiltinAtomicCmpXchg && len(term.Args) >= builtinCmpXchgArgs {
		ea.flowIndirectStore(ea.evalOperand(term.Args[0]), ea.evalOperand(term.Args[2]))
	}

	if term.HasDst {
		ea.assignToPlace(term.Dst, ea.evalBuiltinCallResult(term))
	}
}

func (ea *escapeAnalyzer) evalBuiltinCallResult(term *Terminator) localBitSet {
	res := ea.emptySet()

	if len(term.Args) == 0 {
		res.external = true

		return res
	}

	if isProvenancePreservingBuiltin(term.Builtin) {
		res.unionFrom(ea.evalOperand(term.Args[0]))

		return res
	}

	if isLoadLikeBuiltin(term.Builtin) {
		return ea.derefSet(ea.evalOperand(term.Args[0]))
	}

	res.external = true

	return res
}

func (ea *escapeAnalyzer) stepCallTerm(term *Terminator) {
	summary := ea.resolveCallSummary(term)
	argSets := make([]localBitSet, len(term.Args))

	for idx, arg := range term.Args {
		argSets[idx] = ea.evalOperand(arg)
	}

	ea.applyCallSummaryEffects(summary, argSets)

	if !term.HasDst {
		return
	}

	res := ea.evalCallSummaryResult(term, summary, argSets)
	ea.assignToPlace(term.Dst, res)
}

func (ea *escapeAnalyzer) applyCallSummaryEffects(summary *funcEscapeSummary, argSets []localBitSet) {
	limit := min(summary.paramCount, len(argSets))
	for src := range limit {
		if summary.paramDirectToGlobal[src] {
			ea.recordGlobalFlow(argSets[src])
		}

		var derefSet localBitSet

		needDeref := summary.paramDerefToGlobal[src] || anyBool(summary.paramDerefToParam[src])
		if needDeref {
			derefSet = ea.derefSet(argSets[src])
		}

		if summary.paramDerefToGlobal[src] {
			ea.recordGlobalFlow(derefSet)
		}

		for dst := range limit {
			if summary.paramDirectToParam[src][dst] {
				ea.flowIndirectStore(argSets[dst], argSets[src])
			}

			if summary.paramDerefToParam[src][dst] {
				ea.flowIndirectStore(argSets[dst], derefSet)
			}
		}
	}
}

func (ea *escapeAnalyzer) evalCallSummaryResult(
	term *Terminator,
	summary *funcEscapeSummary,
	argSets []localBitSet,
) localBitSet {
	res := ea.emptySet()
	res.external = summary.returnsExternal

	dstType := ea.placeType(term.Dst)
	if !ea.ctx.typeMayContainRef(dstType) {
		return res
	}

	limit := min(summary.paramCount, len(argSets))
	for idx := range limit {
		if summary.paramDirectToReturn[idx] {
			res.unionFrom(argSets[idx])
		}

		if summary.paramDerefToReturn[idx] {
			res.unionFrom(ea.derefSet(argSets[idx]))
		}
	}

	if term.Kind == TermCallIndirect || term.Kind == TermCallDyn {
		calleeSet := ea.evalOperand(term.CalleeOp)
		if term.IsClosure {
			res.unionFrom(calleeSet)
		} else if term.Kind == TermCallDyn {
			res.unionFrom(ea.derefSet(calleeSet))
		}
	}

	return res
}

func (ea *escapeAnalyzer) resolveCallSummary(term *Terminator) *funcEscapeSummary {
	if term.Kind == TermCall {
		if int(term.Callee) < len(ea.ctx.summaries) && ea.ctx.summaries[term.Callee] != nil {
			return ea.ctx.summaries[term.Callee]
		}

		return newConservativeSummary(len(term.Args))
	}

	if term.Kind == TermCallIndirect && term.CalleeOp.Kind == OperandFuncAddr {
		fnID := term.CalleeOp.FuncID
		if int(fnID) < len(ea.ctx.summaries) && ea.ctx.summaries[fnID] != nil {
			return ea.ctx.summaries[fnID]
		}
	}

	if term.Kind == TermCallDyn {
		return ea.mergeVTableSlotSummary(term.DynTrait, term.VTableSlot, len(term.Args))
	}

	return ea.mergeIndirectSummary(len(term.Args), term.IsClosure)
}

func (ea *escapeAnalyzer) mergeVTableSlotSummary(trait *sema.TraitInfo, slot uint32, argCount int) *funcEscapeSummary {
	merged := newFuncEscapeSummary(argCount)

	for _, fnID := range ea.ctx.vtableTargetsFor(trait, slot) {
		if int(fnID) < len(ea.ctx.summaries) && ea.ctx.summaries[fnID] != nil {
			// VTable methods take `self` as param 0, while TermCallDyn passes `self` in CalleeOp
			// and explicit arguments in term.Args; shift by 1 when merging non-self params.
			mergeShiftedSummary(merged, ea.ctx.summaries[fnID], 1)
		}
	}

	return merged
}

func mergeShiftedSummary(dst, src *funcEscapeSummary, shift int) {
	dst.returnsExternal = dst.returnsExternal || src.returnsExternal

	for idx := range dst.paramCount {
		srcIdx := idx + shift
		if srcIdx >= src.paramCount {
			break
		}

		dst.paramDirectToReturn[idx] = dst.paramDirectToReturn[idx] || src.paramDirectToReturn[srcIdx]
		dst.paramDerefToReturn[idx] = dst.paramDerefToReturn[idx] || src.paramDerefToReturn[srcIdx]
		dst.paramDirectToGlobal[idx] = dst.paramDirectToGlobal[idx] || src.paramDirectToGlobal[srcIdx]
		dst.paramDerefToGlobal[idx] = dst.paramDerefToGlobal[idx] || src.paramDerefToGlobal[srcIdx]

		mergeShiftedParamMatrixRow(dst, src, idx, srcIdx, shift)
	}
}

func mergeShiftedParamMatrixRow(dst, src *funcEscapeSummary, dstRow, srcRow, shift int) {
	for dstCol := range dst.paramCount {
		srcCol := dstCol + shift
		if srcCol >= src.paramCount {
			break
		}

		if src.paramDirectToParam[srcRow][srcCol] {
			dst.paramDirectToParam[dstRow][dstCol] = true
		}

		if src.paramDerefToParam[srcRow][srcCol] {
			dst.paramDerefToParam[dstRow][dstCol] = true
		}
	}
}

func (ea *escapeAnalyzer) mergeIndirectSummary(argCount int, isClosure bool) *funcEscapeSummary {
	merged := newFuncEscapeSummary(argCount)
	shift := 0

	if isClosure {
		shift = 1
	}

	for _, fnID := range ea.ctx.addrTaken {
		if int(fnID) >= len(ea.ctx.prog.Funcs) || ea.ctx.prog.Funcs[fnID] == nil {
			continue
		}

		cand := ea.ctx.prog.Funcs[fnID]
		if cand.ParamCount != argCount+shift || ea.ctx.summaries[fnID] == nil {
			continue
		}

		if shift == 0 {
			merged.unionFrom(ea.ctx.summaries[fnID])
		} else {
			mergeShiftedSummary(merged, ea.ctx.summaries[fnID], shift)
		}
	}

	return merged
}

func (ea *escapeAnalyzer) recordReturnFlow(retSet localBitSet) {
	if retSet.external && !ea.summary.returnsExternal {
		ea.summary.returnsExternal = true
		ea.summaryChanged = true
	}

	forEachBit(retSet.paramDirect, func(paramIdx int) {
		if paramIdx < ea.summary.paramCount && !ea.summary.paramDirectToReturn[paramIdx] {
			ea.summary.paramDirectToReturn[paramIdx] = true
			ea.summaryChanged = true
		}
	})

	forEachBit(retSet.paramDeref, func(paramIdx int) {
		if paramIdx < ea.summary.paramCount && !ea.summary.paramDerefToReturn[paramIdx] {
			ea.summary.paramDerefToReturn[paramIdx] = true
			ea.summaryChanged = true
		}
	})
}

func (ea *escapeAnalyzer) recordGlobalFlow(valSet localBitSet) {
	forEachBit(valSet.paramDirect, func(paramIdx int) {
		if paramIdx < ea.summary.paramCount && !ea.summary.paramDirectToGlobal[paramIdx] {
			ea.summary.paramDirectToGlobal[paramIdx] = true
			ea.summaryChanged = true
		}
	})

	forEachBit(valSet.paramDeref, func(paramIdx int) {
		if paramIdx < ea.summary.paramCount && !ea.summary.paramDerefToGlobal[paramIdx] {
			ea.summary.paramDerefToGlobal[paramIdx] = true
			ea.summaryChanged = true
		}
	})
}

func (ea *escapeAnalyzer) recordParamStoreFlow(targets, rhs localBitSet) {
	if targets.external {
		ea.recordGlobalFlow(rhs)
	}

	recordForDst := func(dstParam int) {
		if dstParam >= ea.summary.paramCount {
			return
		}

		forEachBit(rhs.paramDirect, func(srcParam int) {
			if srcParam < ea.summary.paramCount && !ea.summary.paramDirectToParam[srcParam][dstParam] {
				ea.summary.paramDirectToParam[srcParam][dstParam] = true
				ea.summaryChanged = true
			}
		})

		forEachBit(rhs.paramDeref, func(srcParam int) {
			if srcParam < ea.summary.paramCount && !ea.summary.paramDerefToParam[srcParam][dstParam] {
				ea.summary.paramDerefToParam[srcParam][dstParam] = true
				ea.summaryChanged = true
			}
		})
	}

	forEachBit(targets.paramDirect, recordForDst)
	forEachBit(targets.paramDeref, recordForDst)
}

func (ea *escapeAnalyzer) flowIndirectStore(targets, rhs localBitSet) {
	targets.forEachLocal(func(target LocalID) {
		if ea.pts[target].unionFrom(rhs) {
			ea.changed = true
		}
	})

	ea.recordParamStoreFlow(targets, rhs)
}

func (ea *escapeAnalyzer) assignToPlace(place Place, rhs localBitSet) {
	if dstType := ea.placeType(place); dstType != nil && !ea.ctx.typeMayContainRef(dstType) && !place.IsGlobal {
		if len(place.Projections) > 0 {
			return
		}
	}

	if place.IsGlobal {
		ea.recordGlobalFlow(rhs)

		return
	}

	indirect, targets := ea.indirectWriteTargets(place)
	if !indirect {
		if ea.pts[place.Local].unionFrom(rhs) {
			ea.changed = true
		}

		return
	}

	ea.flowIndirectStore(targets, rhs)
}

func (ea *escapeAnalyzer) evalRvalue(rval Rvalue) localBitSet {
	switch rval.Kind {
	case RvalueUse, RvalueCast, RvalueMakeDyn, RvalueSubslice:
		return ea.evalOperand(rval.Operand)
	case RvalueAddrOf:
		return ea.evalAddrOfPlace(rval.Place)
	case RvalueSliceIndex:
		return ea.derefSet(ea.evalOperand(rval.LHS))
	case RvalueStruct, RvalueArray, RvalueEnum, RvalueClosure:
		return ea.evalOperandList(rval.Operands)
	case RvalueBinary:
		if isProvenancePreservingBinOp(rval.BinOp) {
			res := ea.evalOperand(rval.LHS)
			res.unionFrom(ea.evalOperand(rval.RHS))

			return res
		}

		return ea.emptySet()
	case RvalueUnary, RvalueSliceLen, RvalueEnumTag:
		return ea.emptySet()
	}

	return ea.emptySet()
}

func isProvenancePreservingBinOp(binOp ast.BinaryOp) bool {
	return binOp == ast.BinaryAdd || binOp == ast.BinarySub ||
		binOp == ast.BinaryBitAnd || binOp == ast.BinaryBitOr || binOp == ast.BinaryBitXor
}

func (ea *escapeAnalyzer) evalOperandList(ops []Operand) localBitSet {
	res := ea.emptySet()

	for _, operand := range ops {
		res.unionFrom(ea.evalOperand(operand))
	}

	return res
}

func (ea *escapeAnalyzer) evalOperand(operand Operand) localBitSet {
	if operand.Kind != OperandPlace {
		return ea.emptySet()
	}

	return ea.evalPlaceValue(operand.Place)
}

func isIndirectIndexProj(proj Projection, currType *sema.Type) bool {
	if proj.Kind == ProjDeref {
		return true
	}

	return proj.Kind == ProjIndex && currType != nil && (currType.IsSlice() || currType.IsMultiPointer())
}

func (ea *escapeAnalyzer) evalPlaceValue(place Place) localBitSet {
	if place.IsGlobal {
		res := ea.emptySet()
		res.external = true

		return res
	}

	if len(place.Projections) > 0 {
		finalType := ea.placeType(place)
		if finalType != nil && !ea.ctx.typeMayContainRef(finalType) {
			return ea.emptySet()
		}
	}

	curr := ea.emptySet()
	curr.unionFrom(ea.pts[place.Local])
	currType := unwrapDistinct(ea.fn.Locals[place.Local].Type)

	for _, proj := range place.Projections {
		if isIndirectIndexProj(proj, currType) {
			curr = ea.derefSet(curr)
		}

		currType = unwrapDistinct(proj.ResultType)
	}

	return curr
}

func (ea *escapeAnalyzer) evalAddrOfPlace(place Place) localBitSet {
	res := ea.emptySet()
	if place.IsGlobal {
		res.external = true

		return res
	}

	currType := unwrapDistinct(ea.fn.Locals[place.Local].Type)
	curr := ea.emptySet()
	curr.addLocal(place.Local)

	hasDeref := false

	for _, proj := range place.Projections {
		if isIndirectIndexProj(proj, currType) {
			if !hasDeref {
				curr = ea.emptySet()
				curr.unionFrom(ea.pts[place.Local])

				hasDeref = true
			} else {
				curr = ea.derefSet(curr)
			}
		}

		currType = unwrapDistinct(proj.ResultType)
	}

	return curr
}

func (ea *escapeAnalyzer) indirectWriteTargets(place Place) (bool, localBitSet) {
	currType := unwrapDistinct(ea.fn.Locals[place.Local].Type)
	targets := ea.emptySet()
	indirect := false

	for _, proj := range place.Projections {
		if isIndirectIndexProj(proj, currType) {
			if !indirect {
				targets.unionFrom(ea.pts[place.Local])

				indirect = true
			} else {
				targets = ea.derefSet(targets)
			}
		}

		currType = unwrapDistinct(proj.ResultType)
	}

	return indirect, targets
}

func (ea *escapeAnalyzer) derefSet(ptrs localBitSet) localBitSet {
	res := ea.emptySet()
	if ptrs.external {
		res.external = true
	}

	ptrs.forEachLocal(func(target LocalID) {
		res.unionFrom(ea.pts[target])
	})

	forEachBit(ptrs.paramDirect, func(paramIdx int) {
		res.addParamDeref(paramIdx)
	})

	forEachBit(ptrs.paramDeref, func(paramIdx int) {
		res.addParamDeref(paramIdx)
	})

	return res
}

func (ea *escapeAnalyzer) checkAllEscapes() error {
	reachable := computeReachableBlocks(ea.fn)

	for _, blockID := range reachable {
		err := ea.checkBlockEscapes(&ea.fn.Blocks[blockID])
		if err != nil {
			return err
		}
	}

	return nil
}

func (ea *escapeAnalyzer) checkBlockEscapes(block *BasicBlock) error {
	for idx := range block.Stmts {
		stmt := &block.Stmts[idx]
		if stmt.Kind != StmtAssign {
			continue
		}

		err := ea.checkStoreEscape(stmt.Dst, ea.evalRvalue(stmt.Value), stmt.Span)
		if err != nil {
			return err
		}
	}

	return ea.checkTermEscape(&block.Term)
}

func (ea *escapeAnalyzer) checkTermEscape(term *Terminator) error {
	if term.Kind == TermReturn && term.HasValue {
		if !ea.ctx.typeMayContainRef(ea.fn.ReturnType) {
			return nil
		}

		retSet := ea.evalOperand(term.Value)
		if localID, escaped := retSet.firstLocal(); escaped {
			return ea.escapeError(localID, "returned from function", term.Span)
		}

		return nil
	}

	if term.Kind == TermCallBuiltin {
		return ea.checkBuiltinTermEscape(term)
	}

	if term.Kind == TermCall || term.Kind == TermCallIndirect || term.Kind == TermCallDyn {
		return ea.checkCallTermEscape(term)
	}

	return nil
}

func (ea *escapeAnalyzer) checkBuiltinTermEscape(term *Terminator) error {
	if isStoreLikeBuiltin(term.Builtin) && len(term.Args) >= builtinStoreArgCount {
		err := ea.checkIndirectWriteEscape(ea.evalOperand(term.Args[0]), ea.evalOperand(term.Args[1]), term.Span)
		if err != nil {
			return err
		}
	} else if term.Builtin == sema.BuiltinAtomicCmpXchg && len(term.Args) >= builtinCmpXchgArgs {
		err := ea.checkIndirectWriteEscape(ea.evalOperand(term.Args[0]), ea.evalOperand(term.Args[2]), term.Span)
		if err != nil {
			return err
		}
	}

	if term.HasDst {
		return ea.checkStoreEscape(term.Dst, ea.evalBuiltinCallResult(term), term.Span)
	}

	return nil
}

func (ea *escapeAnalyzer) checkCallTermEscape(term *Terminator) error {
	summary := ea.resolveCallSummary(term)
	argSets := make([]localBitSet, len(term.Args))

	for idx, arg := range term.Args {
		argSets[idx] = ea.evalOperand(arg)
	}

	err := ea.checkCallArgSummaryEscapes(summary, argSets, term.Span)
	if err != nil {
		return err
	}

	if !term.HasDst {
		return nil
	}

	return ea.checkStoreEscape(term.Dst, ea.evalCallSummaryResult(term, summary, argSets), term.Span)
}

func (ea *escapeAnalyzer) checkCallArgSummaryEscapes(
	summary *funcEscapeSummary,
	argSets []localBitSet,
	span source.Span,
) error {
	limit := min(summary.paramCount, len(argSets))
	for src := range limit {
		err := ea.checkSingleCallArgSummaryEscape(summary, argSets, src, limit, span)
		if err != nil {
			return err
		}
	}

	return nil
}

func (ea *escapeAnalyzer) checkSingleCallArgSummaryEscape(
	summary *funcEscapeSummary,
	argSets []localBitSet,
	src, limit int,
	span source.Span,
) error {
	if summary.paramDirectToGlobal[src] {
		if localID, escaped := argSets[src].firstLocal(); escaped {
			return ea.escapeError(localID, "passed to function that stores argument into global", span)
		}
	}

	var derefSet localBitSet
	if summary.paramDerefToGlobal[src] || anyBool(summary.paramDerefToParam[src]) {
		derefSet = ea.derefSet(argSets[src])
	}

	if summary.paramDerefToGlobal[src] {
		if localID, escaped := derefSet.firstLocal(); escaped {
			return ea.escapeError(localID, "passed to function that stores pointee into global", span)
		}
	}

	return ea.checkCallArgParamStoreEscapes(summary, argSets, derefSet, src, limit, span)
}

func (ea *escapeAnalyzer) checkCallArgParamStoreEscapes(
	summary *funcEscapeSummary,
	argSets []localBitSet,
	derefSet localBitSet,
	src, limit int,
	span source.Span,
) error {
	for dst := range limit {
		if summary.paramDirectToParam[src][dst] {
			err := ea.checkIndirectWriteEscape(argSets[dst], argSets[src], span)
			if err != nil {
				return err
			}
		}

		if summary.paramDerefToParam[src][dst] {
			err := ea.checkIndirectWriteEscape(argSets[dst], derefSet, span)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

func (ea *escapeAnalyzer) checkIndirectWriteEscape(targets, rhs localBitSet, span source.Span) error {
	localID, hasLocal := rhs.firstLocal()
	if !hasLocal {
		return nil
	}

	if targets.hasExternalOrParam() {
		return ea.escapeError(localID, "stored through external pointer or slice", span)
	}

	return nil
}

func (ea *escapeAnalyzer) checkStoreEscape(dst Place, rhs localBitSet, span source.Span) error {
	if dstType := ea.placeType(dst); dstType != nil && !ea.ctx.typeMayContainRef(dstType) && len(dst.Projections) > 0 {
		return nil
	}

	localID, hasLocal := rhs.firstLocal()
	if !hasLocal {
		return nil
	}

	if dst.IsGlobal {
		return ea.escapeError(localID, "stored into global variable", span)
	}

	indirect, targets := ea.indirectWriteTargets(dst)
	if indirect && targets.hasExternalOrParam() {
		return ea.escapeError(localID, "stored through external pointer or slice", span)
	}

	return nil
}

func (ea *escapeAnalyzer) escapeError(localID LocalID, reason string, span source.Span) error {
	local := ea.fn.Locals[localID]
	name := local.Name

	if name == "" {
		name = fmt.Sprintf("_%d", localID)
	}

	return &EscapeError{
		FuncName:  ea.fn.DisplayName,
		LocalName: name,
		Reason:    reason,
		Span:      span,
		LocalSpan: local.Span,
	}
}

func (ea *escapeAnalyzer) placeType(place Place) *sema.Type {
	if len(place.Projections) > 0 {
		return place.Projections[len(place.Projections)-1].ResultType
	}

	if place.IsGlobal {
		return nil
	}

	return ea.fn.Locals[place.Local].Type
}

func anyBool(flags []bool) bool {
	for _, flag := range flags {
		if flag {
			return true
		}
	}

	return false
}

func typeMayContainRef(typ *sema.Type, visited map[*sema.Type]bool) bool {
	typ = unwrapDistinct(typ)
	if typ == nil {
		return false
	}

	if typ.IsPointer() || typ.IsSlice() || typ.Kind == sema.TypeFunc {
		return true
	}

	if typ.IsArray() {
		return typeMayContainRef(typ.ArrayElem, visited)
	}

	if typ.Kind != sema.TypeStruct && !typ.IsEnum() {
		return false
	}

	if visited == nil {
		visited = make(map[*sema.Type]bool)
	}

	if visited[typ] {
		return false
	}

	visited[typ] = true

	return aggregateMayContainRef(typ, visited)
}

func aggregateMayContainRef(typ *sema.Type, visited map[*sema.Type]bool) bool {
	if typ.Kind == sema.TypeStruct && typ.Struct != nil {
		for _, field := range typ.Struct.Fields {
			if typeMayContainRef(field.Type, visited) {
				return true
			}
		}

		return false
	}

	if typ.IsEnum() && typ.Enum != nil {
		for _, variant := range typ.Enum.Variants {
			for _, field := range variant.Fields {
				if typeMayContainRef(field.Type, visited) {
					return true
				}
			}
		}
	}

	return false
}
