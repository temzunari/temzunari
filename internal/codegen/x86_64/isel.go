package x86_64

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/temzunari/temzunari/internal/ir"
)

type funcSelector struct {
	irMod      *ir.Module
	irFn       *ir.Func
	machFn     *MachFunc
	tlsGlobals map[string]struct{}
	vregOf     []VReg
	blockMap   map[ir.BlockID]int
	constInt   map[ir.ValueID]int64
	scaledIdx  map[ir.ValueID]scaledIndexInfo
	addrFold   map[ir.ValueID]addrFoldInfo
	useCount   []int
	defInst    []ir.InstID
	trapBlks   []trapStub
	nextLabel  int
}

type trapStub struct {
	blockIdx int
	dataID   ir.DataID
}

const (
	runtimeFuncCount = 6
	maxXMMArgRegs    = 8
	stackArgBaseDisp = 16
	float32SignMask  = 0x80000000
	float64SignMask  = -9223372036854775808 // int64(-1 << 63)
)

type pendingStackLoad struct {
	valID  ir.ValueID
	disp   int32
	size   OpSize
	isAddr bool
	isXMM  bool
}

type pendingStackArg struct {
	valID     ir.ValueID
	disp      int32
	size      OpSize
	byValSize uint64
	isXMM     bool
}

type callArgPlan struct {
	gprCopies  []RegCopy
	xmmCopies  []RegCopy
	usedIntArg []PhysReg
	stackArgs  []pendingStackArg
	stackBytes int
}

// SelectModule lowers an entire SSA ir.Module into MachIR (before register allocation).
func SelectModule(irMod *ir.Module) (*MachModule, error) {
	return SelectModuleWithOptions(irMod, CompileOptions{
		EmitAsm:              false,
		StackProtector:       false,
		Freestanding:         false,
		PreserveFramePointer: true,
		EmitSFrame:           false,
		NoCET:                false,
		NoStackClash:         false,
	})
}

// SelectModuleWithOptions lowers an SSA ir.Module into MachIR honoring codegen options.
func SelectModuleWithOptions(irMod *ir.Module, opts CompileOptions) (*MachModule, error) {
	if irMod == nil {
		return nil, ErrNilIR
	}

	machMod := &MachModule{
		EntrySymbol: entrySymbolName,
		EmitCET:     !opts.NoCET,
		Funcs:       make([]*MachFunc, 0, len(irMod.Funcs)+runtimeFuncCount),
		Rodata:      collectModuleRodata(irMod),
		Bss:         collectModuleBss(irMod, opts.Freestanding),
	}

	entryLinkName := irMod.Funcs[irMod.EntryFunc].LinkName

	var initLinkName string
	if irMod.HasInitFunc && int(irMod.InitFunc) < len(irMod.Funcs) {
		initLinkName = irMod.Funcs[irMod.InitFunc].LinkName
	}

	if !opts.Freestanding {
		startStub := buildStartStub(
			entryLinkName,
			irMod.HasInitFunc,
			initLinkName,
			irMod.EntryReturnKind,
			irMod.EntryResultSize,
		)
		machMod.Funcs = append(machMod.Funcs, startStub)
	} else {
		machMod.EntrySymbol = entryLinkName
	}

	tlsGlobals := buildThreadLocalGlobalSet(irMod)

	selectedFuncs, err := selectFuncsParallel(irMod, tlsGlobals)
	if err != nil {
		return nil, err
	}

	for _, machFn := range selectedFuncs {
		if opts.StackProtector {
			machFn.UseStackProtector = true
		}

		if !opts.PreserveFramePointer {
			machFn.OmitFramePointer = true
		}

		if opts.NoStackClash {
			machFn.DisableStackClash = true
		}
	}

	machMod.Funcs = append(machMod.Funcs, selectedFuncs...)
	machMod.Funcs = append(machMod.Funcs, buildRuntimeStubs(&machMod.Rodata, opts.Freestanding)...)

	return machMod, nil
}

func selectFuncsParallel(irMod *ir.Module, tlsGlobals map[string]struct{}) ([]*MachFunc, error) {
	work := collectSelectableFuncs(irMod)
	workers := min(runtime.GOMAXPROCS(0), len(work))

	if workers <= 1 {
		return selectFuncsSequential(irMod, tlsGlobals, work)
	}

	results := make([]*MachFunc, len(work))
	errs := make([]error, len(work))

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

				results[idx], errs[idx] = selectFunc(irMod, tlsGlobals, work[idx])
			}
		}()
	}

	waitGrp.Wait()

	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}

	return results, nil
}

func collectSelectableFuncs(irMod *ir.Module) []*ir.Func {
	work := make([]*ir.Func, 0, len(irMod.Funcs))

	for _, irFn := range irMod.Funcs {
		if irFn != nil && !irFn.IsExtern {
			work = append(work, irFn)
		}
	}

	return work
}

func selectFuncsSequential(irMod *ir.Module, tlsGlobals map[string]struct{}, work []*ir.Func) ([]*MachFunc, error) {
	results := make([]*MachFunc, len(work))

	for idx, irFn := range work {
		machFn, err := selectFunc(irMod, tlsGlobals, irFn)
		if err != nil {
			return nil, err
		}

		results[idx] = machFn
	}

	return results, nil
}

func collectModuleRodata(irMod *ir.Module) []DataBlob {
	rodata := make([]DataBlob, len(irMod.ReadOnlyData))

	for idx, obj := range irMod.ReadOnlyData {
		var relocs []DataReloc
		if len(obj.Relocs) > 0 {
			relocs = make([]DataReloc, len(obj.Relocs))
			for rIdx, rel := range obj.Relocs {
				relocs[rIdx] = DataReloc{
					Offset: rel.Offset,
					Symbol: rel.Symbol,
					Addend: rel.Addend,
				}
			}
		}

		rodata[idx] = DataBlob{
			Symbol: obj.Symbol,
			Bytes:  append([]byte(nil), obj.Bytes...),
			Align:  obj.Align,
			Relocs: relocs,
		}
	}

	return rodata
}

func collectModuleBss(irMod *ir.Module, freestanding bool) []BssBlob {
	const extraRuntimeBssCap = 2

	bss := make([]BssBlob, 0, len(irMod.Globals)+extraRuntimeBssCap)

	if !freestanding {
		bss = append(bss, BssBlob{
			Symbol:        initSPSymbolName,
			Size:          slotSizeBytes,
			Align:         slotSizeBytes,
			Global:        true,
			IsThreadLocal: false,
		})
	}

	for _, global := range irMod.Globals {
		if global.IsExtern {
			continue
		}

		bss = append(bss, BssBlob{
			Symbol:        global.Symbol,
			Size:          max(global.Size, 1),
			Align:         max(global.Align, 1),
			Global:        true,
			IsThreadLocal: global.IsThreadLocal,
		})
	}

	return bss
}

func buildThreadLocalGlobalSet(irMod *ir.Module) map[string]struct{} {
	var set map[string]struct{}

	for _, global := range irMod.Globals {
		if !global.IsThreadLocal {
			continue
		}

		if set == nil {
			set = make(map[string]struct{})
		}

		set[global.Symbol] = struct{}{}
	}

	return set
}

func (sel *funcSelector) isThreadLocalGlobal(sym string) bool {
	if len(sel.tlsGlobals) == 0 {
		return false
	}

	_, ok := sel.tlsGlobals[sym]

	return ok
}

func selectFunc(irMod *ir.Module, tlsGlobals map[string]struct{}, irFn *ir.Func) (*MachFunc, error) {
	machFn := &MachFunc{
		Name:              irFn.LinkName,
		Global:            true,
		Naked:             false,
		OmitFramePointer:  false,
		DisableStackClash: false,
		Blocks:            nil,
		NextVReg:          0,
		VRegBanks:         nil,
		StackSlots:        append([]ir.StackSlot(nil), irFn.StackSlots...),
		SlotOffsets:       nil,
		FrameSize:         0,
		CalleeSaved:       nil,
		SwitchTables:      nil,
		UseStackProtector: false,
		HasCanary:         false,
		CanaryOffset:      0,
	}

	vregOf := allocateFuncVRegs(machFn, irFn)
	rpoOrder := ir.ComputeRPO(irFn)
	blockMap := initMachBlocks(machFn, irFn, vregOf, rpoOrder)

	sel := &funcSelector{
		irMod:      irMod,
		irFn:       irFn,
		machFn:     machFn,
		tlsGlobals: tlsGlobals,
		vregOf:     vregOf,
		blockMap:   blockMap,
		constInt:   nil,
		scaledIdx:  nil,
		addrFold:   nil,
		useCount:   nil,
		defInst:    nil,
		trapBlks:   nil,
		nextLabel:  0,
	}

	sel.initSelectionHints(rpoOrder)
	sel.emitEntryArgCopies()

	for _, irBB := range rpoOrder {
		err := sel.selectBlock(irBB)
		if err != nil {
			return nil, err
		}
	}

	sel.emitTrapStubBlocks()

	return machFn, nil
}

func allocateFuncVRegs(machFn *MachFunc, irFn *ir.Func) []VReg {
	vregOf := make([]VReg, len(irFn.Values))

	for valIdx := range irFn.Values {
		if isXMMABIType(irFn.Values[valIdx].Type) {
			vregOf[valIdx] = machFn.NewVRegBank(BankXMM)
		} else {
			vregOf[valIdx] = machFn.NewVReg()
		}
	}

	return vregOf
}

func initMachBlocks(machFn *MachFunc, irFn *ir.Func, vregOf []VReg, rpoOrder []ir.BlockID) map[ir.BlockID]int {
	blockMap := make(map[ir.BlockID]int, len(rpoOrder))

	for _, irBB := range rpoOrder {
		idx := len(machFn.Blocks)
		blockMap[irBB] = idx

		params := make([]VReg, len(irFn.Blocks[irBB].Params))
		for paramIdx, valID := range irFn.Blocks[irBB].Params {
			params[paramIdx] = vregOf[valID]
		}

		machFn.Blocks = append(machFn.Blocks, MachBlock{
			ID:     idx,
			Label:  fmt.Sprintf(".L%s_bb%d", irFn.LinkName, irBB),
			Params: params,
			Insts:  nil,
			Succs:  nil,
		})
	}

	return blockMap
}

func isXMMABIType(typ ir.Type) bool {
	return typ == ir.TypeF32 || typ == ir.TypeF64 || typ == ir.TypeV128
}

func makeMovXMMLoad(size OpSize, dst, base Reg, disp int32) MachInst {
	inst := baseMachInst(MOpMovXMMLoad, size)
	inst.Dst = dst
	inst.Src = base
	inst.Disp = disp

	return inst
}

func makeMovXMMStore(size OpSize, base, src Reg, disp int32) MachInst {
	inst := baseMachInst(MOpMovXMMStore, size)
	inst.Dst = base
	inst.Src = src
	inst.Disp = disp

	return inst
}

func (sel *funcSelector) emitEntryArgCopies() {
	entryBlock := &sel.irFn.Blocks[sel.irFn.EntryBlock]
	if len(entryBlock.Params) == 0 {
		return
	}

	entryIdx := sel.blockMap[sel.irFn.EntryBlock]
	copies, stackLoads := sel.classifyEntryArgs(entryBlock.Params)

	if len(copies) > 0 {
		sel.appendInst(entryIdx, makeParallelCopy(copies))
	}

	for _, stackLoad := range stackLoads {
		switch {
		case stackLoad.isAddr:
			sel.appendInst(entryIdx, makeLeaMem(VRegOf(sel.vregOf[stackLoad.valID]), PReg(RBP), stackLoad.disp))
		case stackLoad.isXMM:
			loadInst := makeMovXMMLoad(stackLoad.size, VRegOf(sel.vregOf[stackLoad.valID]), PReg(RBP), stackLoad.disp)
			sel.appendInst(entryIdx, loadInst)
		default:
			sel.appendInst(entryIdx, makeMovLoad(Size64, VRegOf(sel.vregOf[stackLoad.valID]), PReg(RBP), stackLoad.disp))
		}
	}
}

func paramABIAt(infos []ir.ParamABIInfo, idx int) ir.ParamABIInfo {
	if idx >= 0 && idx < len(infos) {
		return infos[idx]
	}

	return ir.ParamABIInfo{Kind: ir.ParamABIScalar, ByValSize: 0, ByValAlign: 0}
}

func alignUpStackSlot(size uint64) int {
	aligned := alignUpInt32(clampInt32(int(min(size, math.MaxInt32))), slotSizeBytes)
	if aligned < slotSizeBytes {
		return slotSizeBytes
	}

	return int(aligned)
}

func (sel *funcSelector) groupNeedsRegs(first, second ir.ValueID) (int, int) {
	needGPR := 0
	needXMM := 0

	for _, valID := range [2]ir.ValueID{first, second} {
		if isXMMABIType(sel.irFn.Values[valID].Type) {
			needXMM++
		} else {
			needGPR++
		}
	}

	return needGPR, needXMM
}

type entryArgState struct {
	intArgRegs [6]PhysReg
	gprIdx     int
	xmmIdx     int
	stackOff   int
	copies     []RegCopy
	stackLoads []pendingStackLoad
}

func xmmRegAt(idx int) PhysReg {
	const maxXMMIdx = 15
	if idx < 0 || idx > maxXMMIdx {
		return XMM0
	}

	return XMM0 + PhysReg(idx)
}

func (st *entryArgState) assignScalarToReg(sel *funcSelector, valID ir.ValueID) {
	valType := sel.irFn.Values[valID].Type
	if isXMMABIType(valType) {
		st.copies = append(st.copies, RegCopy{
			Dst: VRegOf(sel.vregOf[valID]), Src: PReg(xmmRegAt(st.xmmIdx)),
		})
		st.xmmIdx++

		return
	}

	st.copies = append(st.copies, RegCopy{
		Dst: VRegOf(sel.vregOf[valID]), Src: PReg(st.intArgRegs[st.gprIdx]),
	})
	st.gprIdx++
}

func (st *entryArgState) assignScalarToStack(
	valID ir.ValueID,
	valType ir.Type,
	isAddr bool,
	byteSize int,
	alignBytes int,
) {
	if alignBytes > slotSizeBytes {
		st.stackOff = int(alignUpInt32(clampInt32(st.stackOff), clampInt32(alignBytes)))
	}

	disp := clampInt32(stackArgBaseDisp + st.stackOff)
	isXMM := !isAddr && isXMMABIType(valType)
	loadSize := Size64

	if isXMM {
		loadSize = irTypeToOpSize(valType)
	}

	st.stackLoads = append(st.stackLoads, pendingStackLoad{
		valID:  valID,
		disp:   disp,
		size:   loadSize,
		isAddr: isAddr,
		isXMM:  isXMM,
	})
	st.stackOff += byteSize
}

func (st *entryArgState) hasRegFor(valType ir.Type) bool {
	if isXMMABIType(valType) {
		return st.xmmIdx < maxXMMArgRegs
	}

	return st.gprIdx < len(st.intArgRegs)
}

func (sel *funcSelector) classifyEntryArgs(
	params []ir.ValueID,
) ([]RegCopy, []pendingStackLoad) {
	state := entryArgState{
		intArgRegs: abiArgRegsArray(),
		gprIdx:     0,
		xmmIdx:     0,
		stackOff:   0,
		copies:     nil,
		stackLoads: nil,
	}

	for idx := 0; idx < len(params); {
		abi := paramABIAt(sel.irFn.ParamABI, idx)
		if abi.Kind == ir.ParamABIByVal {
			byValAlign := max(slotSizeBytes, clampInt32ToInt(abi.ByValAlign))
			state.assignScalarToStack(params[idx], ir.TypePtr, true, alignUpStackSlot(abi.ByValSize), byValAlign)

			idx++

			continue
		}

		if abi.Kind == ir.ParamABIGroup2 && idx+1 < len(params) {
			sel.assignEntryGroup2(&state, params[idx], params[idx+1])

			idx += 2

			continue
		}

		valType := sel.irFn.Values[params[idx]].Type

		switch {
		case state.hasRegFor(valType):
			state.assignScalarToReg(sel, params[idx])
		case valType == ir.TypeV128:
			state.assignScalarToStack(params[idx], valType, false, stackAlign16, stackAlign16)
		default:
			state.assignScalarToStack(params[idx], valType, false, slotSizeBytes, slotSizeBytes)
		}

		idx++
	}

	return state.copies, state.stackLoads
}

func (sel *funcSelector) assignEntryGroup2(state *entryArgState, first, second ir.ValueID) {
	needGPR, needXMM := sel.groupNeedsRegs(first, second)
	if needGPR <= len(state.intArgRegs)-state.gprIdx && needXMM <= maxXMMArgRegs-state.xmmIdx {
		state.assignScalarToReg(sel, first)
		state.assignScalarToReg(sel, second)

		return
	}

	state.assignScalarToStack(first, sel.irFn.Values[first].Type, false, slotSizeBytes, slotSizeBytes)
	state.assignScalarToStack(second, sel.irFn.Values[second].Type, false, slotSizeBytes, slotSizeBytes)
}

func (sel *funcSelector) selectBlock(irBB ir.BlockID) error {
	block := &sel.irFn.Blocks[irBB]
	machBB := sel.blockMap[irBB]

	tailCall, isTail := sel.canEmitTailCall(block)
	fusedCmp, isFused := sel.canFuseICmpBranch(block)

	limit := len(block.Insts)
	if isTail || isFused {
		limit--
	}

	for _, instID := range block.Insts[:limit] {
		err := sel.selectInst(machBB, &sel.irFn.Insts[instID])
		if err != nil {
			return err
		}
	}

	if isTail {
		return sel.selectTailCall(machBB, tailCall)
	}

	if isFused {
		sel.selectFusedICmpBranch(machBB, fusedCmp, &sel.irFn.Insts[block.Term])

		return nil
	}

	if block.Term != ir.NoInstID {
		return sel.selectTerminator(machBB, &sel.irFn.Insts[block.Term])
	}

	return nil
}

func (sel *funcSelector) selectInst(machBB int, inst *ir.Inst) error {
	if handled, err := sel.selectDataOrMemInst(machBB, inst); handled {
		return err
	}

	return sel.selectComputeOrCallInst(machBB, inst)
}

func (sel *funcSelector) selectDataOrMemInst(machBB int, inst *ir.Inst) (bool, error) {
	// Method expressions avoid allocating per-instruction closure objects on the heap.
	handlers := [...]func(*funcSelector, int, *ir.Inst) error{
		ir.OpConstInt:      (*funcSelector).selectConstInst,
		ir.OpConstFloat:    (*funcSelector).selectConstInst,
		ir.OpDataAddr:      (*funcSelector).selectDataAddrInst,
		ir.OpGlobalAddr:    (*funcSelector).selectGlobalAddrInst,
		ir.OpFuncAddr:      (*funcSelector).selectFuncAddrInst,
		ir.OpStackAddr:     (*funcSelector).selectStackAddrInst,
		ir.OpCopy:          (*funcSelector).selectCopyInst,
		ir.OpTrunc:         (*funcSelector).selectCopyInst,
		ir.OpBitCast:       (*funcSelector).selectCopyInst,
		ir.OpLoad:          (*funcSelector).selectLoadInst,
		ir.OpStore:         (*funcSelector).selectStoreInst,
		ir.OpVolatileLoad:  (*funcSelector).selectVolatileOrAtomicLoad,
		ir.OpVolatileStore: (*funcSelector).selectVolatileOrAtomicStore,
		ir.OpAtomicLoad:    (*funcSelector).selectVolatileOrAtomicLoad,
		ir.OpAtomicStore:   (*funcSelector).selectVolatileOrAtomicStore,
		ir.OpAtomicRmwAdd:  (*funcSelector).selectAtomicRmw,
		ir.OpAtomicRmwSub:  (*funcSelector).selectAtomicRmw,
		ir.OpAtomicRmwAnd:  (*funcSelector).selectAtomicRmw,
		ir.OpAtomicRmwOr:   (*funcSelector).selectAtomicRmw,
		ir.OpAtomicRmwXor:  (*funcSelector).selectAtomicRmw,
		ir.OpAtomicXchg:    (*funcSelector).selectAtomicRmw,
		ir.OpAtomicCmpXchg: (*funcSelector).selectAtomicCmpXchg,
		ir.OpAtomicFence:   (*funcSelector).selectAtomicFence,
		ir.OpMemCopy:       (*funcSelector).selectMemCopyInst,
		ir.OpMemZero:       (*funcSelector).selectMemZeroInst,
		ir.OpZExt:          (*funcSelector).selectExtendInst,
		ir.OpSExt:          (*funcSelector).selectExtendInst,
		ir.OpBitNot:        (*funcSelector).selectBitNotInst,
		ir.OpFNeg:          (*funcSelector).selectFNegInst,
		ir.OpSIToFP:        (*funcSelector).selectFloatConvInst,
		ir.OpUIToFP:        (*funcSelector).selectFloatConvInst,
		ir.OpFPToSI:        (*funcSelector).selectFloatConvInst,
		ir.OpFPToUI:        (*funcSelector).selectFloatConvInst,
		ir.OpFPExt:         (*funcSelector).selectFloatConvInst,
		ir.OpFPTrunc:       (*funcSelector).selectFloatConvInst,
		ir.OpVLoad128:      (*funcSelector).selectVLoad128,
		ir.OpVStore128:     (*funcSelector).selectVStore128,
		ir.OpVSplatI32:     (*funcSelector).selectVSplat,
		ir.OpVSplatF64:     (*funcSelector).selectVSplat,
		ir.OpVExtractLane:  (*funcSelector).selectVExtractLane,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return true, handlers[inst.Op](sel, machBB, inst)
	}

	return false, nil
}

func (sel *funcSelector) selectConstInst(machBB int, inst *ir.Inst) error {
	if inst.Op == ir.OpConstFloat {
		tmpGPR := VRegOf(sel.machFn.NewVReg())
		sel.appendInst(machBB, makeMovRI(tmpGPR, bitsToSigned64(inst.ImmInt)))
		sel.appendInst(machBB, makeOpRR(
			MOpMovXMMFromGPR, irTypeToOpSize(inst.Type), VRegOf(sel.vregOf[inst.Result]), tmpGPR,
		))

		return nil
	}

	sel.appendInst(machBB, makeMovRI(VRegOf(sel.vregOf[inst.Result]), bitsToSigned64(inst.ImmInt)))

	return nil
}

func (sel *funcSelector) selectDataAddrInst(machBB int, inst *ir.Inst) error {
	sym := sel.irMod.ReadOnlyData[inst.DataID].Symbol
	sel.appendInst(machBB, makeLeaRip(VRegOf(sel.vregOf[inst.Result]), sym))

	return nil
}

func (sel *funcSelector) selectGlobalAddrInst(machBB int, inst *ir.Inst) error {
	if sel.isThreadLocalGlobal(inst.RuntimeSym) {
		tlsInst := baseMachInst(MOpTLSAddr, Size64)
		tlsInst.Dst = VRegOf(sel.vregOf[inst.Result])
		tlsInst.Sym = inst.RuntimeSym
		sel.appendInst(machBB, tlsInst)

		return nil
	}

	sel.appendInst(machBB, makeLeaRip(VRegOf(sel.vregOf[inst.Result]), inst.RuntimeSym))

	return nil
}

func (sel *funcSelector) selectFuncAddrInst(machBB int, inst *ir.Inst) error {
	sym := sel.irMod.Funcs[inst.Callee].LinkName
	sel.appendInst(machBB, makeLeaRip(VRegOf(sel.vregOf[inst.Result]), sym))

	return nil
}

func (sel *funcSelector) selectStackAddrInst(machBB int, inst *ir.Inst) error {
	slotDisp, err := checkedDisp32(uint64(inst.SlotID))
	if err != nil {
		return err
	}

	sel.appendInst(machBB, makeLeaStackSlot(VRegOf(sel.vregOf[inst.Result]), slotDisp))

	return nil
}

func (sel *funcSelector) selectCopyInst(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	src := VRegOf(sel.vregOf[inst.Args[0]])
	srcType := sel.irFn.Values[inst.Args[0]].Type
	dstXMM := isXMMABIType(inst.Type)
	srcXMM := isXMMABIType(srcType)

	switch {
	case dstXMM && srcXMM:
		copyInst := baseMachInst(MOpMovXMMRR, Size128)
		copyInst.Dst = dst
		copyInst.Src = src
		sel.appendInst(machBB, copyInst)
	case dstXMM && !srcXMM:
		sel.appendInst(machBB, makeOpRR(MOpMovXMMFromGPR, irTypeToOpSize(inst.Type), dst, src))
	case !dstXMM && srcXMM:
		sel.appendInst(machBB, makeOpRR(MOpMovGPRFromXMM, irTypeToOpSize(srcType), dst, src))
	default:
		sel.appendInst(machBB, makeMovRR64(dst, src))
	}

	return nil
}

func (sel *funcSelector) selectLoadInst(machBB int, inst *ir.Inst) error {
	base, index, scale, disp, err := sel.resolveFoldedAddr(inst.Args[0], inst.ImmInt)
	if err != nil {
		return err
	}

	var loadInst MachInst
	if isXMMABIType(inst.Type) {
		loadInst = makeMovXMMLoad(irTypeToOpSize(inst.Type), VRegOf(sel.vregOf[inst.Result]), base, disp)
	} else {
		loadInst = makeMovLoad(irTypeToOpSize(inst.Type), VRegOf(sel.vregOf[inst.Result]), base, disp)
	}

	loadInst.Index = index
	loadInst.Scale = scale
	sel.appendInst(machBB, loadInst)

	return nil
}

func (sel *funcSelector) selectStoreInst(machBB int, inst *ir.Inst) error {
	base, index, scale, disp, err := sel.resolveFoldedAddr(inst.Args[0], inst.ImmInt)
	if err != nil {
		return err
	}

	valType := sel.irFn.Values[inst.Args[1]].Type

	var storeInst MachInst
	if isXMMABIType(valType) {
		storeInst = makeMovXMMStore(irTypeToOpSize(valType), base, VRegOf(sel.vregOf[inst.Args[1]]), disp)
	} else {
		storeInst = makeMovStore(irTypeToOpSize(valType), base, VRegOf(sel.vregOf[inst.Args[1]]), disp)
	}

	storeInst.Index = index
	storeInst.Scale = scale
	sel.appendInst(machBB, storeInst)

	return nil
}

func (sel *funcSelector) selectMemCopyInst(machBB int, inst *ir.Inst) error {
	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: PReg(RDI), Src: VRegOf(sel.vregOf[inst.Args[0]])},
		{Dst: PReg(RSI), Src: VRegOf(sel.vregOf[inst.Args[1]])},
	}))
	sel.appendInst(machBB, makeMovRI(PReg(RCX), bitsToSigned64(inst.ImmInt)))
	sel.appendInst(machBB, baseMachInst(MOpRepMovsb, Size64))

	return nil
}

func (sel *funcSelector) selectMemZeroInst(machBB int, inst *ir.Inst) error {
	sel.appendInst(machBB, makeMovRR64(PReg(RDI), VRegOf(sel.vregOf[inst.Args[0]])))
	sel.appendInst(machBB, makeXorRR(RAX, RAX))
	sel.appendInst(machBB, makeMovRI(PReg(RCX), bitsToSigned64(inst.ImmInt)))
	sel.appendInst(machBB, baseMachInst(MOpRepStosb, Size64))

	return nil
}

func (sel *funcSelector) selectBitNotInst(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	sel.appendInst(machBB, makeMovRR64(dst, VRegOf(sel.vregOf[inst.Args[0]])))
	sel.appendInst(machBB, makeOpR(MOpNotR, irTypeToOpSize(inst.Type), dst))

	return nil
}

func (sel *funcSelector) selectFNegInst(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	src := VRegOf(sel.vregOf[inst.Args[0]])
	maskGPR := VRegOf(sel.machFn.NewVReg())
	maskXMM := VRegOf(sel.machFn.NewVRegBank(BankXMM))
	mask := int64(float32SignMask)
	opSize := Size32

	if inst.Type == ir.TypeF64 {
		mask = float64SignMask
		opSize = Size64
	}

	sel.appendInst(machBB, makeMovRI(maskGPR, mask))
	sel.appendInst(machBB, makeOpRR(MOpMovXMMFromGPR, opSize, maskXMM, maskGPR))
	sel.appendInst(machBB, makeOpRR(MOpMovXMMRR, Size128, dst, src))

	xorInst := makeOpRR(MOpSSEBin, Size128, dst, maskXMM)
	xorInst.Imm = sseBinPXor
	sel.appendInst(machBB, xorInst)

	return nil
}

func (sel *funcSelector) selectExtendInst(machBB int, inst *ir.Inst) error {
	machOp := MOpMovZX
	if inst.Op == ir.OpSExt {
		machOp = MOpMovSX
	}

	srcType := sel.irFn.Values[inst.Args[0]].Type
	sel.appendInst(machBB, makeOpRR(
		machOp,
		irTypeToOpSize(srcType),
		VRegOf(sel.vregOf[inst.Result]),
		VRegOf(sel.vregOf[inst.Args[0]]),
	))

	return nil
}

func (sel *funcSelector) selectFloatConvInst(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	src := VRegOf(sel.vregOf[inst.Args[0]])
	srcType := sel.irFn.Values[inst.Args[0]].Type

	if (inst.Op == ir.OpSIToFP || inst.Op == ir.OpUIToFP) && (srcType == ir.TypeI8 || srcType == ir.TypeI16) {
		extOp := MOpMovZX
		if inst.Op == ir.OpSIToFP {
			extOp = MOpMovSX
		}

		extTmp := VRegOf(sel.machFn.NewVReg())
		sel.appendInst(machBB, makeOpRR(extOp, irTypeToOpSize(srcType), extTmp, src))
		src = extTmp
		srcType = ir.TypeI32
	}

	convKind := floatConvKindFor(inst.Op, srcType, inst.Type)
	convInst := makeOpRR(MOpFloatConv, irTypeToOpSize(inst.Type), dst, src)
	convInst.Imm = convKind
	sel.appendInst(machBB, convInst)

	return nil
}

func floatConvKindFor(irOp ir.Op, srcType, dstType ir.Type) int64 {
	if irOp == ir.OpFPExt {
		return fconvF32ToF64
	}

	if irOp == ir.OpFPTrunc {
		return fconvF64ToF32
	}

	if irOp == ir.OpSIToFP {
		return intToFloatConvKind(srcType == ir.TypeI64, dstType == ir.TypeF64, true)
	}

	if irOp == ir.OpUIToFP {
		return intToFloatConvKind(srcType == ir.TypeI64, dstType == ir.TypeF64, false)
	}

	return floatToIntConvKind(srcType == ir.TypeF64, dstType == ir.TypeI64, irOp == ir.OpFPToSI)
}

func intToFloatConvKind(src64, dst64, signed bool) int64 {
	if signed {
		if src64 && dst64 {
			return fconvSI64ToF64
		}

		if src64 {
			return fconvSI64ToF32
		}

		if dst64 {
			return fconvSI32ToF64
		}

		return fconvSI32ToF32
	}

	if src64 && dst64 {
		return fconvUI64ToF64
	}

	if src64 {
		return fconvUI64ToF32
	}

	if dst64 {
		return fconvUI32ToF64
	}

	return fconvUI32ToF32
}

func floatToIntConvKind(src64, dst64, signed bool) int64 {
	if signed {
		if src64 && dst64 {
			return fconvF64ToSI64
		}

		if src64 {
			return fconvF64ToSI32
		}

		if dst64 {
			return fconvF32ToSI64
		}

		return fconvF32ToSI32
	}

	if src64 && dst64 {
		return fconvF64ToUI64
	}

	if src64 {
		return fconvF64ToUI32
	}

	if dst64 {
		return fconvF32ToUI64
	}

	return fconvF32ToUI32
}

func (sel *funcSelector) selectComputeOrCallInst(machBB int, inst *ir.Inst) error {
	handlers := [...]func(*funcSelector, int, *ir.Inst) error{
		ir.OpAdd:          (*funcSelector).selectArith,
		ir.OpSub:          (*funcSelector).selectArith,
		ir.OpMul:          (*funcSelector).selectArith,
		ir.OpAnd:          (*funcSelector).selectArith,
		ir.OpOr:           (*funcSelector).selectArith,
		ir.OpXor:          (*funcSelector).selectArith,
		ir.OpSDiv:         (*funcSelector).selectDivRem,
		ir.OpUDiv:         (*funcSelector).selectDivRem,
		ir.OpSRem:         (*funcSelector).selectDivRem,
		ir.OpURem:         (*funcSelector).selectDivRem,
		ir.OpShl:          (*funcSelector).selectShift,
		ir.OpLShr:         (*funcSelector).selectShift,
		ir.OpAShr:         (*funcSelector).selectShift,
		ir.OpFAdd:         (*funcSelector).selectFloatBin,
		ir.OpFSub:         (*funcSelector).selectFloatBin,
		ir.OpFMul:         (*funcSelector).selectFloatBin,
		ir.OpFDiv:         (*funcSelector).selectFloatBin,
		ir.OpVAddI32:      (*funcSelector).selectVBinOp,
		ir.OpVSubI32:      (*funcSelector).selectVBinOp,
		ir.OpVAddF64:      (*funcSelector).selectVBinOp,
		ir.OpVMulF64:      (*funcSelector).selectVBinOp,
		ir.OpCheckedAdd:   (*funcSelector).selectCheckedArith,
		ir.OpCheckedSub:   (*funcSelector).selectCheckedArith,
		ir.OpCheckedMul:   (*funcSelector).selectCheckedArith,
		ir.OpICmp:         (*funcSelector).selectICmp,
		ir.OpFCmp:         (*funcSelector).selectFCmp,
		ir.OpCall:         (*funcSelector).selectDirectCall,
		ir.OpCallRuntime:  (*funcSelector).selectRuntimeCall,
		ir.OpCallIndirect: (*funcSelector).selectIndirectCall,
		ir.OpSyscall:      (*funcSelector).selectSyscall,
	}

	if int(inst.Op) < len(handlers) && handlers[inst.Op] != nil {
		return handlers[inst.Op](sel, machBB, inst)
	}

	return fmt.Errorf("%w: instruction %s", ErrUnsupportedIR, inst.Op.String())
}

func (sel *funcSelector) selectDirectCall(machBB int, inst *ir.Inst) error {
	return sel.selectCall(machBB, sel.irMod.Funcs[inst.Callee].LinkName, false, inst)
}

func (sel *funcSelector) selectRuntimeCall(machBB int, inst *ir.Inst) error {
	if sel.trySelectHardwareIntrinsic(machBB, inst) {
		return nil
	}

	return sel.selectCall(machBB, inst.RuntimeSym, false, inst)
}

func (sel *funcSelector) selectIndirectCall(machBB int, inst *ir.Inst) error {
	return sel.selectCall(machBB, "", true, inst)
}

func (sel *funcSelector) selectArith(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	size := irTypeToOpSize(inst.Type)

	if inst.Op == ir.OpMul && size == Size8 {
		// x86-64 has no 2-operand 8-bit imul; use 1-operand imul on RAX * RCX.
		sel.appendInst(machBB, makeParallelCopy([]RegCopy{
			{Dst: PReg(RAX), Src: lhs},
			{Dst: PReg(RCX), Src: rhs},
		}))
		sel.appendInst(machBB, makeOpSrc(MOpIMul1R, Size8, PReg(RCX)))
		sel.appendInst(machBB, makeMovRR64(dst, PReg(RAX)))

		return nil
	}

	if sel.trySelectArithImm(machBB, inst, size) {
		return nil
	}

	sel.appendInst(machBB, makeMovRR64(dst, lhs))

	type machOpEntry struct {
		op    MachOp
		valid bool
	}

	arithOps := [...]machOpEntry{
		ir.OpAdd: {op: MOpAddRR, valid: true},
		ir.OpSub: {op: MOpSubRR, valid: true},
		ir.OpMul: {op: MOpIMulRR, valid: true},
		ir.OpAnd: {op: MOpAndRR, valid: true},
		ir.OpOr:  {op: MOpOrRR, valid: true},
		ir.OpXor: {op: MOpXorRR, valid: true},
	}

	if int(inst.Op) >= len(arithOps) || !arithOps[inst.Op].valid {
		return fmt.Errorf("%w: unexpected arith op %s", ErrUnsupportedIR, inst.Op.String())
	}

	sel.appendInst(machBB, makeOpRR(arithOps[inst.Op].op, size, dst, rhs))

	return nil
}

func (sel *funcSelector) selectDivRem(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	size := irTypeToOpSize(inst.Type)
	signed := inst.Op == ir.OpSDiv || inst.Op == ir.OpSRem
	wantRem := inst.Op == ir.OpSRem || inst.Op == ir.OpURem

	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: PReg(RAX), Src: lhs},
		{Dst: PReg(RCX), Src: rhs},
	}))

	divSize := size

	if size == Size8 {
		extOp := MOpMovZX
		if signed {
			extOp = MOpMovSX
		}

		sel.appendInst(machBB, makeOpRR(extOp, Size8, PReg(RAX), PReg(RAX)))
		sel.appendInst(machBB, makeOpRR(extOp, Size8, PReg(RCX), PReg(RCX)))

		divSize = Size32
	}

	if signed {
		sel.appendInst(machBB, baseMachInst(MOpCwdCdqCqo, divSize))
		sel.appendInst(machBB, makeOpSrc(MOpIDivR, divSize, PReg(RCX)))
	} else {
		sel.appendInst(machBB, makeXorRR(RDX, RDX))
		sel.appendInst(machBB, makeOpSrc(MOpDivR, divSize, PReg(RCX)))
	}

	resReg := RAX
	if wantRem {
		resReg = RDX
	}

	sel.appendInst(machBB, makeMovRR64(dst, PReg(resReg)))

	return nil
}

func (sel *funcSelector) selectShift(machBB int, inst *ir.Inst) error {
	size := irTypeToOpSize(inst.Type)
	if sel.trySelectShiftImm(machBB, inst, size) {
		return nil
	}

	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])

	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: dst, Src: lhs},
		{Dst: PReg(RCX), Src: rhs},
	}))

	type shiftEntry struct {
		op    MachOp
		valid bool
	}

	shiftOps := [...]shiftEntry{
		ir.OpShl:  {op: MOpShlCL, valid: true},
		ir.OpLShr: {op: MOpShrCL, valid: true},
		ir.OpAShr: {op: MOpSarCL, valid: true},
	}

	if int(inst.Op) >= len(shiftOps) || !shiftOps[inst.Op].valid {
		return fmt.Errorf("%w: shift op %s", ErrUnsupportedIR, inst.Op.String())
	}

	sel.appendInst(machBB, makeOpR(shiftOps[inst.Op].op, size, dst))

	return nil
}

func (sel *funcSelector) selectFloatBin(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	size := irTypeToOpSize(inst.Type)

	sseKind, ok := mapScalarFloatSSEBinKind(inst.Op, size == Size64)
	if !ok {
		return fmt.Errorf("%w: float bin op %s", ErrUnsupportedIR, inst.Op.String())
	}

	sel.appendInst(machBB, makeOpRR(MOpMovXMMRR, Size128, dst, lhs))

	binInst := makeOpRR(MOpSSEBin, size, dst, rhs)
	binInst.Imm = sseKind
	sel.appendInst(machBB, binInst)

	return nil
}

func mapScalarFloatSSEBinKind(irOp ir.Op, is64 bool) (int64, bool) {
	type pair struct {
		f32   int64
		f64   int64
		valid bool
	}

	table := [...]pair{
		ir.OpFAdd: {f32: sseBinAddF32, f64: sseBinAddF64, valid: true},
		ir.OpFSub: {f32: sseBinSubF32, f64: sseBinSubF64, valid: true},
		ir.OpFMul: {f32: sseBinMulF32, f64: sseBinMulF64, valid: true},
		ir.OpFDiv: {f32: sseBinDivF32, f64: sseBinDivF64, valid: true},
	}

	if int(irOp) >= len(table) || !table[irOp].valid {
		return 0, false
	}

	if is64 {
		return table[irOp].f64, true
	}

	return table[irOp].f32, true
}

func (sel *funcSelector) selectCheckedArith(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	size := irTypeToOpSize(inst.Type)

	if inst.Op == ir.OpCheckedMul && (!inst.Signed || size == Size8) {
		sel.selectCheckedMul1Op(machBB, inst, dst, lhs, rhs, size)

		return nil
	}

	if !sel.trySelectCheckedArithImm(machBB, inst, size) {
		sel.appendInst(machBB, makeMovRR64(dst, lhs))

		type checkedEntry struct {
			op    MachOp
			valid bool
		}

		checkedOps := [...]checkedEntry{
			ir.OpCheckedAdd: {op: MOpAddRR, valid: true},
			ir.OpCheckedSub: {op: MOpSubRR, valid: true},
			ir.OpCheckedMul: {op: MOpIMulRR, valid: true},
		}

		if int(inst.Op) >= len(checkedOps) || !checkedOps[inst.Op].valid {
			return fmt.Errorf("%w: unexpected checked arith op %s", ErrUnsupportedIR, inst.Op.String())
		}

		sel.appendInst(machBB, makeOpRR(checkedOps[inst.Op].op, size, dst, rhs))
	}

	trapCC := CCB
	if inst.Signed || inst.Op == ir.OpCheckedMul {
		trapCC = CCO
	}

	trapBlockIdx := sel.allocTrapStub(inst.DataID)
	sel.appendInst(machBB, makeJcc(trapCC, trapBlockIdx))
	sel.addSucc(machBB, trapBlockIdx)

	return nil
}

func (sel *funcSelector) selectCheckedMul1Op(machBB int, inst *ir.Inst, dst, lhs, rhs Reg, size OpSize) {
	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: PReg(RAX), Src: lhs},
		{Dst: PReg(RCX), Src: rhs},
	}))

	mulOp := MOpMulR
	trapCC := CCB

	if inst.Signed {
		mulOp = MOpIMul1R
		trapCC = CCO
	}

	sel.appendInst(machBB, makeOpSrc(mulOp, size, PReg(RCX)))
	trapBlockIdx := sel.allocTrapStub(inst.DataID)
	sel.appendInst(machBB, makeJcc(trapCC, trapBlockIdx))
	sel.addSucc(machBB, trapBlockIdx)
	sel.appendInst(machBB, makeMovRR64(dst, PReg(RAX)))
}

func (sel *funcSelector) selectICmp(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	condCode := sel.emitICmpCompare(machBB, inst)
	sel.appendInst(machBB, makeSetCC(dst, condCode))

	return nil
}

func (sel *funcSelector) selectFCmp(machBB int, inst *ir.Inst) error {
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	dst := VRegOf(sel.vregOf[inst.Result])
	cmpSize := irTypeToOpSize(sel.irFn.Values[inst.Args[0]].Type)

	sel.appendInst(machBB, makeOpRR(MOpSSECmp, cmpSize, lhs, rhs))
	sel.appendInst(machBB, makeFloatSetCC(dst, int64(inst.CmpPred)))

	return nil
}

func (sel *funcSelector) selectSyscall(machBB int, inst *ir.Inst) error {
	if len(inst.Args) < 1 || len(inst.Args) > 7 {
		return fmt.Errorf("%w: syscall expects 1..7 args, got %d", ErrUnsupportedIR, len(inst.Args))
	}

	syscallRegs := []PhysReg{RAX, RDI, RSI, RDX, R10, RegR8, RegR9}
	copies := make([]RegCopy, 0, len(inst.Args))
	callArgs := make([]PhysReg, 0, len(inst.Args)-1)

	for idx, argVal := range inst.Args {
		reg := syscallRegs[idx]

		copies = append(copies, RegCopy{Dst: PReg(reg), Src: VRegOf(sel.vregOf[argVal])})

		if idx > 0 {
			callArgs = append(callArgs, reg)
		}
	}

	sel.appendInst(machBB, makeParallelCopy(copies))
	sel.appendInst(machBB, makeSyscallWithABI(callArgs, []PhysReg{RAX}))

	if inst.Result != ir.NoValueID {
		sel.appendInst(machBB, makeMovRR64(VRegOf(sel.vregOf[inst.Result]), PReg(RAX)))
	}

	return nil
}

func (sel *funcSelector) selectCall(machBB int, sym string, indirect bool, inst *ir.Inst) error {
	callArgs := inst.Args

	var fnPtrVal ir.ValueID

	if indirect {
		if len(callArgs) == 0 {
			return fmt.Errorf("%w: indirect call missing function pointer", ErrUnsupportedIR)
		}

		fnPtrVal = callArgs[0]
		callArgs = callArgs[1:]
	}

	plan := sel.classifyCallArgs(callArgs, inst.CallArgABI)
	if indirect {
		// R11 is caller-saved and never collides with SysV ABI arg regs (RDI..R9) or RAX (%al).
		plan.gprCopies = append(plan.gprCopies, RegCopy{Dst: PReg(R11), Src: VRegOf(sel.vregOf[fnPtrVal])})
	}

	stackSpace := sel.emitCallStackArgs(machBB, plan.stackArgs, plan.stackBytes)

	if len(plan.xmmCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(plan.xmmCopies))
	}

	if len(plan.gprCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(plan.gprCopies))
	}

	sel.emitVariadicVectorCount(machBB, indirect, inst, &plan)

	retVals := collectCallResults(inst)
	usedRetRegs := sel.collectCallRetRegs(retVals)

	sel.emitCallSite(machBB, sym, indirect, plan.usedIntArg, usedRetRegs)

	if stackSpace > 0 {
		sel.appendInst(machBB, makeAddRI(RSP, stackSpace))
	}

	return sel.emitCallResults(machBB, retVals)
}

func (sel *funcSelector) emitVariadicVectorCount(
	machBB int,
	indirect bool,
	inst *ir.Inst,
	plan *callArgPlan,
) {
	if !indirect {
		if inst.Op != ir.OpCall || int(inst.Callee) >= len(sel.irMod.Funcs) {
			return
		}

		if !sel.irMod.Funcs[inst.Callee].IsVariadic {
			return
		}
	}

	// Per SysV AMD64 psABI §3.5.7, AL holds the number of vector registers used for variadic arguments.
	// Indirect calls also set AL conservatively in case the function pointer targets a variadic C function.
	xmmCount := int64(len(plan.xmmCopies))
	sel.appendInst(machBB, makeMovRI(PReg(RAX), xmmCount))
	plan.usedIntArg = append(plan.usedIntArg, RAX)
}

func (sel *funcSelector) assignCallScalarToReg(
	plan *callArgPlan,
	intArgRegs [6]PhysReg,
	gprIdx, xmmIdx *int,
	argVal ir.ValueID,
) {
	argType := sel.irFn.Values[argVal].Type
	if isXMMABIType(argType) {
		xmmReg := xmmRegAt(*xmmIdx)
		plan.xmmCopies = append(plan.xmmCopies, RegCopy{
			Dst: PReg(xmmReg), Src: VRegOf(sel.vregOf[argVal]),
		})
		plan.usedIntArg = append(plan.usedIntArg, xmmReg)
		*xmmIdx++

		return
	}

	plan.gprCopies = append(plan.gprCopies, RegCopy{
		Dst: PReg(intArgRegs[*gprIdx]), Src: VRegOf(sel.vregOf[argVal]),
	})
	plan.usedIntArg = append(plan.usedIntArg, intArgRegs[*gprIdx])
	*gprIdx++
}

func clampInt32ToInt(val uint64) int {
	const maxAlign = 4096

	if val == 0 {
		return slotSizeBytes
	}

	if val > maxAlign {
		return maxAlign
	}

	return int(val)
}

func appendCallStackArg(
	plan *callArgPlan,
	valID ir.ValueID,
	valType ir.Type,
	byValSize uint64,
	byteWidth int,
	alignBytes int,
) {
	if alignBytes > slotSizeBytes {
		plan.stackBytes = int(alignUpInt32(clampInt32(plan.stackBytes), clampInt32(alignBytes)))
	}

	isXMM := byValSize == 0 && isXMMABIType(valType)
	storeSize := Size64

	if isXMM {
		storeSize = irTypeToOpSize(valType)
	}

	plan.stackArgs = append(plan.stackArgs, pendingStackArg{
		valID:     valID,
		disp:      clampInt32(plan.stackBytes),
		size:      storeSize,
		byValSize: byValSize,
		isXMM:     isXMM,
	})
	plan.stackBytes += byteWidth
}

func hasCallRegFor(argType ir.Type, gprIdx, numIntRegs, xmmIdx int) bool {
	if isXMMABIType(argType) {
		return xmmIdx < maxXMMArgRegs
	}

	return gprIdx < numIntRegs
}

func (sel *funcSelector) assignCallGroup2(
	plan *callArgPlan,
	intArgRegs [6]PhysReg,
	gprIdx, xmmIdx *int,
	first, second ir.ValueID,
) {
	needGPR, needXMM := sel.groupNeedsRegs(first, second)
	if needGPR <= len(intArgRegs)-*gprIdx && needXMM <= maxXMMArgRegs-*xmmIdx {
		sel.assignCallScalarToReg(plan, intArgRegs, gprIdx, xmmIdx, first)
		sel.assignCallScalarToReg(plan, intArgRegs, gprIdx, xmmIdx, second)

		return
	}

	appendCallStackArg(plan, first, sel.irFn.Values[first].Type, 0, slotSizeBytes, slotSizeBytes)
	appendCallStackArg(plan, second, sel.irFn.Values[second].Type, 0, slotSizeBytes, slotSizeBytes)
}

func (sel *funcSelector) classifyCallArgs(callArgs []ir.ValueID, argABI []ir.ParamABIInfo) callArgPlan {
	intArgRegs := abiArgRegsArray()

	var plan callArgPlan

	gprIdx := 0
	xmmIdx := 0

	for idx := 0; idx < len(callArgs); {
		abi := paramABIAt(argABI, idx)
		if abi.Kind == ir.ParamABIByVal {
			byValAlign := max(slotSizeBytes, clampInt32ToInt(abi.ByValAlign))
			appendCallStackArg(&plan, callArgs[idx], ir.TypePtr, abi.ByValSize, alignUpStackSlot(abi.ByValSize), byValAlign)

			idx++

			continue
		}

		if abi.Kind == ir.ParamABIGroup2 && idx+1 < len(callArgs) {
			sel.assignCallGroup2(&plan, intArgRegs, &gprIdx, &xmmIdx, callArgs[idx], callArgs[idx+1])

			idx += 2

			continue
		}

		argType := sel.irFn.Values[callArgs[idx]].Type

		switch {
		case hasCallRegFor(argType, gprIdx, len(intArgRegs), xmmIdx):
			sel.assignCallScalarToReg(&plan, intArgRegs, &gprIdx, &xmmIdx, callArgs[idx])
		case argType == ir.TypeV128:
			appendCallStackArg(&plan, callArgs[idx], argType, 0, stackAlign16, stackAlign16)
		default:
			appendCallStackArg(&plan, callArgs[idx], argType, 0, slotSizeBytes, slotSizeBytes)
		}

		idx++
	}

	return plan
}

func (sel *funcSelector) emitCallStackArgs(machBB int, stackArgs []pendingStackArg, totalBytes int) int64 {
	if len(stackArgs) == 0 || totalBytes == 0 {
		return 0
	}

	raw := clampInt32(totalBytes)
	stackSpace := int64(alignUpInt32(raw, stackAlign16))
	sel.appendInst(machBB, makeSubRI(RSP, stackSpace))

	for _, stackArg := range stackArgs {
		if stackArg.byValSize > 0 {
			// Move source pointer into RSI BEFORE overwriting RDI with destination stack address,
			// so a source vreg allocated to RDI is never self-clobbered.
			sel.appendInst(machBB, makeMovRR64(PReg(RSI), VRegOf(sel.vregOf[stackArg.valID])))
			sel.appendInst(machBB, makeLeaMem(PReg(RDI), PReg(RSP), stackArg.disp))
			sel.appendInst(machBB, makeMovRI(PReg(RCX), bitsToSigned64(stackArg.byValSize)))
			sel.appendInst(machBB, baseMachInst(MOpRepMovsb, Size64))

			continue
		}

		if stackArg.isXMM {
			sel.appendInst(machBB, makeMovXMMStore(stackArg.size, PReg(RSP), VRegOf(sel.vregOf[stackArg.valID]), stackArg.disp))

			continue
		}

		sel.appendInst(machBB, makeMovStore(Size64, PReg(RSP), VRegOf(sel.vregOf[stackArg.valID]), stackArg.disp))
	}

	return stackSpace
}

func (sel *funcSelector) collectCallRetRegs(retVals []ir.ValueID) []PhysReg {
	const maxXMMRetRegs = 2

	retRegs := abiRetRegsArray()

	var usedRetRegs []PhysReg

	intRetIdx := 0
	xmmRetIdx := 0

	for _, retVal := range retVals {
		retType := sel.irFn.Values[retVal].Type
		if isXMMABIType(retType) {
			if xmmRetIdx < maxXMMRetRegs {
				usedRetRegs = append(usedRetRegs, XMM0+PhysReg(xmmRetIdx))
				xmmRetIdx++
			}

			continue
		}

		if intRetIdx < len(retRegs) {
			usedRetRegs = append(usedRetRegs, retRegs[intRetIdx])
			intRetIdx++
		}
	}

	return usedRetRegs
}

func (sel *funcSelector) emitCallSite(machBB int, sym string, indirect bool, args, rets []PhysReg) {
	if indirect {
		sel.appendInst(machBB, makeCallRegWithABI(PReg(R11), args, rets))

		return
	}

	sel.appendInst(machBB, makeCallSymWithABI(sym, args, rets))
}

func (sel *funcSelector) emitCallResults(machBB int, retVals []ir.ValueID) error {
	const maxXMMRetRegs = 2

	retRegs := abiRetRegsArray()

	var retCopies []RegCopy

	intRetIdx := 0
	xmmRetIdx := 0

	for _, retVal := range retVals {
		retType := sel.irFn.Values[retVal].Type
		if isXMMABIType(retType) {
			if xmmRetIdx >= maxXMMRetRegs {
				return fmt.Errorf("%w: call returns more than 2 XMM registers", ErrUnsupportedIR)
			}

			retCopies = append(retCopies, RegCopy{
				Dst: VRegOf(sel.vregOf[retVal]), Src: PReg(XMM0 + PhysReg(xmmRetIdx)),
			})
			xmmRetIdx++

			continue
		}

		if intRetIdx >= len(retRegs) {
			return fmt.Errorf("%w: call returns more than 2 integer registers", ErrUnsupportedIR)
		}

		retCopies = append(retCopies, RegCopy{Dst: VRegOf(sel.vregOf[retVal]), Src: PReg(retRegs[intRetIdx])})
		intRetIdx++
	}

	if len(retCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(retCopies))
	}

	return nil
}

func makeParallelCopy(copies []RegCopy) MachInst {
	inst := baseMachInst(MOpParallelCopy, Size64)
	inst.Copies = copies

	return inst
}

func (sel *funcSelector) selectTerminator(machBB int, term *ir.Inst) error {
	handlers := [...]func(*funcSelector, int, *ir.Inst) error{
		ir.OpJump:        (*funcSelector).selectJump,
		ir.OpBranch:      (*funcSelector).selectBranch,
		ir.OpSwitch:      (*funcSelector).selectSwitch,
		ir.OpReturn:      (*funcSelector).selectReturn,
		ir.OpTrap:        (*funcSelector).selectTrap,
		ir.OpUnreachable: (*funcSelector).selectUnreachable,
	}

	if int(term.Op) < len(handlers) && handlers[term.Op] != nil {
		return handlers[term.Op](sel, machBB, term)
	}

	return fmt.Errorf("%w: unknown terminator %s", ErrUnsupportedIR, term.Op.String())
}

func (sel *funcSelector) selectJump(machBB int, term *ir.Inst) error {
	targetIdx := sel.blockMap[term.Target]
	sel.emitEdgeCopies(machBB, term.Target, term.TargetArgs)
	sel.appendInst(machBB, makeJmp(targetIdx))
	sel.addSucc(machBB, targetIdx)

	return nil
}

func (sel *funcSelector) selectTrap(machBB int, term *ir.Inst) error {
	sel.emitTrapCall(machBB, term.DataID)

	return nil
}

func (sel *funcSelector) selectUnreachable(machBB int, _ *ir.Inst) error {
	sel.appendInst(machBB, makeUD2())

	return nil
}

func (sel *funcSelector) selectBranch(machBB int, term *ir.Inst) error {
	condReg := VRegOf(sel.vregOf[term.Args[0]])
	sel.appendInst(machBB, makeOpRR(MOpTestRR, Size8, condReg, condReg))

	trueTarget := sel.resolveEdgeTarget(term.Target, term.TargetArgs)
	falseTarget := sel.resolveEdgeTarget(term.ElseTarget, term.ElseArgs)

	sel.appendInst(machBB, makeJcc(CCNE, trueTarget))
	sel.appendInst(machBB, makeJmp(falseTarget))
	sel.addSucc(machBB, trueTarget)
	sel.addSucc(machBB, falseTarget)

	return nil
}

func (sel *funcSelector) resolveEdgeTarget(irTarget ir.BlockID, edgeArgs []ir.ValueID) int {
	targetIdx := sel.blockMap[irTarget]
	if len(edgeArgs) == 0 {
		return targetIdx
	}

	trampIdx := sel.newAuxBlock("edge")
	sel.emitEdgeCopies(trampIdx, irTarget, edgeArgs)
	sel.appendInst(trampIdx, makeJmp(targetIdx))
	sel.addSucc(trampIdx, targetIdx)

	return trampIdx
}

func (sel *funcSelector) emitEdgeCopies(machBB int, irTarget ir.BlockID, edgeArgs []ir.ValueID) {
	if len(edgeArgs) == 0 {
		return
	}

	targetParams := sel.irFn.Blocks[irTarget].Params
	copies := make([]RegCopy, len(edgeArgs))

	for idx, argVal := range edgeArgs {
		copies[idx] = RegCopy{
			Dst: VRegOf(sel.vregOf[targetParams[idx]]),
			Src: VRegOf(sel.vregOf[argVal]),
		}
	}

	sel.appendInst(machBB, makeParallelCopy(copies))
}

func (sel *funcSelector) selectReturn(machBB int, term *ir.Inst) error {
	gprCopies, xmmCopies, err := sel.planReturnCopies(term.Args)
	if err != nil {
		return err
	}

	if len(xmmCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(xmmCopies))
	}

	if len(gprCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(gprCopies))
	}

	sel.appendInst(machBB, makeRet())

	return nil
}

func (sel *funcSelector) planReturnCopies(args []ir.ValueID) ([]RegCopy, []RegCopy, error) {
	const maxXMMRetRegs = 2

	retRegs := abiRetRegsArray()

	var (
		gprCopies []RegCopy
		xmmCopies []RegCopy
	)

	intIdx := 0
	xmmIdx := 0

	for _, valID := range args {
		valType := sel.irFn.Values[valID].Type
		if isXMMABIType(valType) {
			if xmmIdx >= maxXMMRetRegs {
				return nil, nil, fmt.Errorf("%w: return has more than 2 XMM registers", ErrUnsupportedIR)
			}

			xmmCopies = append(xmmCopies, RegCopy{Dst: PReg(xmmRegAt(xmmIdx)), Src: VRegOf(sel.vregOf[valID])})
			xmmIdx++

			continue
		}

		if intIdx >= len(retRegs) {
			return nil, nil, fmt.Errorf("%w: return has more than 2 integer registers", ErrUnsupportedIR)
		}

		gprCopies = append(gprCopies, RegCopy{Dst: PReg(retRegs[intIdx]), Src: VRegOf(sel.vregOf[valID])})
		intIdx++
	}

	return gprCopies, xmmCopies, nil
}

func (sel *funcSelector) allocTrapStub(dataID ir.DataID) int {
	blockIdx := sel.newAuxBlock("trap")
	sel.trapBlks = append(sel.trapBlks, trapStub{blockIdx: blockIdx, dataID: dataID})

	return blockIdx
}

func (sel *funcSelector) emitTrapStubBlocks() {
	for _, stub := range sel.trapBlks {
		sel.emitTrapCall(stub.blockIdx, stub.dataID)
	}
}

func (sel *funcSelector) emitTrapCall(machBB int, dataID ir.DataID) {
	data := sel.irMod.ReadOnlyData[dataID]
	sel.appendInst(machBB, makeLeaRip(PReg(RDI), data.Symbol))
	sel.appendInst(machBB, makeMovRI(PReg(RSI), int64(len(data.Bytes))))
	sel.appendInst(machBB, makeCallSymWithABI(ir.RuntimeTrap, []PhysReg{RDI, RSI}, nil))
	sel.appendInst(machBB, makeUD2())
}

func (sel *funcSelector) newAuxBlock(prefix string) int {
	idx := len(sel.machFn.Blocks)
	labelID := sel.nextLabel
	sel.nextLabel++

	sel.machFn.Blocks = append(sel.machFn.Blocks, MachBlock{
		ID:     idx,
		Label:  fmt.Sprintf(".L%s_%s_%s", sel.irFn.LinkName, prefix, strconv.Itoa(labelID)),
		Params: nil,
		Insts:  nil,
		Succs:  nil,
	})

	return idx
}

func (sel *funcSelector) appendInst(blockIdx int, inst MachInst) {
	sel.machFn.Blocks[blockIdx].Insts = append(sel.machFn.Blocks[blockIdx].Insts, inst)
}

func (sel *funcSelector) addSucc(blockIdx, targetIdx int) {
	sel.machFn.Blocks[blockIdx].Succs = append(sel.machFn.Blocks[blockIdx].Succs, targetIdx)
}

func collectCallResults(inst *ir.Inst) []ir.ValueID {
	if inst.Result == ir.NoValueID {
		return nil
	}

	res := make([]ir.ValueID, 0, 1+len(inst.ExtraResults))
	res = append(res, inst.Result)
	res = append(res, inst.ExtraResults...)

	return res
}

func irTypeToOpSize(typ ir.Type) OpSize {
	switch typ {
	case ir.TypeI8:
		return Size8
	case ir.TypeI16:
		return Size16
	case ir.TypeI32, ir.TypeF32:
		return Size32
	case ir.TypeI64, ir.TypeF64, ir.TypePtr, ir.TypeVoid:
		return Size64
	case ir.TypeV128:
		return Size128
	default:
		return Size64
	}
}

func cmpPredToCC(pred ir.CmpPred) CondCode {
	type ccEntry struct {
		cc    CondCode
		valid bool
	}

	table := [...]ccEntry{
		ir.CmpEq:  {cc: CCE, valid: true},
		ir.CmpNe:  {cc: CCNE, valid: true},
		ir.CmpSLt: {cc: CCL, valid: true},
		ir.CmpSLe: {cc: CCLE, valid: true},
		ir.CmpSGt: {cc: CCG, valid: true},
		ir.CmpSGe: {cc: CCGE, valid: true},
		ir.CmpULt: {cc: CCB, valid: true},
		ir.CmpULe: {cc: CCBE, valid: true},
		ir.CmpUGt: {cc: CCA, valid: true},
		ir.CmpUGe: {cc: CCAE, valid: true},
	}

	if int(pred) < len(table) && table[pred].valid {
		return table[pred].cc
	}

	return CCE
}

func baseMachInst(machOp MachOp, size OpSize) MachInst {
	return MachInst{
		Op:          machOp,
		Size:        size,
		Dst:         NoReg(),
		Src:         NoReg(),
		Index:       NoReg(),
		Scale:       0,
		Imm:         0,
		Disp:        0,
		CC:          CCO,
		Sym:         "",
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func makeOpRR(machOp MachOp, size OpSize, dst, src Reg) MachInst {
	inst := baseMachInst(machOp, size)
	inst.Dst = dst
	inst.Src = src

	return inst
}

func makeOpR(machOp MachOp, size OpSize, dst Reg) MachInst {
	inst := baseMachInst(machOp, size)
	inst.Dst = dst

	return inst
}

func makeOpSrc(machOp MachOp, size OpSize, src Reg) MachInst {
	inst := baseMachInst(machOp, size)
	inst.Src = src

	return inst
}

func makeMovLoad(size OpSize, dst, base Reg, disp int32) MachInst {
	inst := baseMachInst(MOpMovLoad, size)
	inst.Dst = dst
	inst.Src = base
	inst.Disp = disp

	return inst
}

func makeMovStore(size OpSize, base, src Reg, disp int32) MachInst {
	inst := baseMachInst(MOpMovStore, size)
	inst.Dst = base
	inst.Src = src
	inst.Disp = disp

	return inst
}

func makeLeaMem(dst, base Reg, disp int32) MachInst {
	inst := baseMachInst(MOpLeaMem, Size64)
	inst.Dst = dst
	inst.Src = base
	inst.Disp = disp

	return inst
}

func makeLeaStackSlot(dst Reg, slotDisp int32) MachInst {
	inst := baseMachInst(MOpLeaStackSlot, Size64)
	inst.Dst = dst
	inst.Disp = slotDisp

	return inst
}

func makeSetCC(dst Reg, cond CondCode) MachInst {
	inst := baseMachInst(MOpSetCC, Size8)
	inst.Dst = dst
	inst.CC = cond

	return inst
}

func makeFloatSetCC(dst Reg, pred int64) MachInst {
	inst := baseMachInst(MOpFloatSetCC, Size8)
	inst.Dst = dst
	inst.Imm = pred

	return inst
}

func makeCallSymWithABI(sym string, args, rets []PhysReg) MachInst {
	inst := baseMachInst(MOpCallSym, Size64)
	inst.Sym = sym
	inst.CallArgs = args
	inst.CallRets = rets

	return inst
}

func makeCallRegWithABI(src Reg, args, rets []PhysReg) MachInst {
	inst := baseMachInst(MOpCallReg, Size64)
	inst.Src = src
	inst.CallArgs = args
	inst.CallRets = rets

	return inst
}

func makeSyscallWithABI(args, rets []PhysReg) MachInst {
	inst := baseMachInst(MOpSyscall, Size64)
	inst.CallArgs = args
	inst.CallRets = rets

	return inst
}

func makeMovRR64(dst, src Reg) MachInst {
	return makeOpRR(MOpMovRR, Size64, dst, src)
}

func bitsToSigned64(raw uint64) int64 {
	if raw <= math.MaxInt64 {
		return int64(raw)
	}

	inv := ^raw
	if inv > math.MaxInt64 {
		return 0
	}

	return -int64(inv) - 1
}

func checkedDisp32(raw uint64) (int32, error) {
	if raw > math.MaxInt32 {
		return 0, fmt.Errorf("%w: displacement %d overflows signed 32-bit range", ErrUnsupportedIR, raw)
	}

	return int32(raw), nil
}

func makeMovRI(dst Reg, imm int64) MachInst {
	size := Size64
	if imm >= 0 && imm <= math.MaxUint32 {
		size = Size32
	}

	inst := baseMachInst(MOpMovRI, size)
	inst.Dst = dst
	inst.Imm = imm

	return inst
}

func makeLeaRip(dst Reg, sym string) MachInst {
	inst := baseMachInst(MOpLeaRip, Size64)
	inst.Dst = dst
	inst.Sym = sym

	return inst
}

func makeJmp(target int) MachInst {
	inst := baseMachInst(MOpJmp, Size64)
	inst.TargetBlock = target

	return inst
}

func makeJcc(cond CondCode, target int) MachInst {
	inst := baseMachInst(MOpJcc, Size64)
	inst.CC = cond
	inst.TargetBlock = target

	return inst
}

func makeRet() MachInst {
	return baseMachInst(MOpRet, Size64)
}

func makeUD2() MachInst {
	return baseMachInst(MOpUD2, Size64)
}
