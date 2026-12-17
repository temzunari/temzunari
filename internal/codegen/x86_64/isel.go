package x86_64

import (
	"fmt"
	"math"
	"strconv"

	"github.com/temzunari/temzunari/internal/ir"
)

type funcSelector struct {
	irMod     *ir.Module
	irFn      *ir.Func
	machFn    *MachFunc
	vregOf    []VReg
	blockMap  map[ir.BlockID]int
	trapBlks  []trapStub
	nextLabel int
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
	valID ir.ValueID
	disp  int32
}

type pendingXMMTransfer struct {
	valID ir.ValueID
	xmm   int64
	size  OpSize
}

type callArgPlan struct {
	gprCopies  []RegCopy
	usedIntArg []PhysReg
	xmmCopies  []pendingXMMTransfer
	stackArgs  []ir.ValueID
}

// SelectModule lowers an entire SSA ir.Module into MachIR (before register allocation).
func SelectModule(irMod *ir.Module) (*MachModule, error) {
	if irMod == nil {
		return nil, ErrNilIR
	}

	machMod := &MachModule{
		EntrySymbol: entrySymbolName,
		Funcs:       make([]*MachFunc, 0, len(irMod.Funcs)+runtimeFuncCount),
		Rodata:      collectModuleRodata(irMod),
		Bss:         collectModuleBss(irMod),
	}

	entryLinkName := irMod.Funcs[irMod.EntryFunc].LinkName

	var initLinkName string
	if irMod.HasInitFunc && int(irMod.InitFunc) < len(irMod.Funcs) {
		initLinkName = irMod.Funcs[irMod.InitFunc].LinkName
	}

	machMod.Funcs = append(machMod.Funcs, buildStartStub(entryLinkName, irMod.HasInitFunc, initLinkName))

	for _, irFn := range irMod.Funcs {
		if irFn.IsExtern {
			continue
		}

		machFn, err := selectFunc(irMod, irFn)
		if err != nil {
			return nil, err
		}

		machMod.Funcs = append(machMod.Funcs, machFn)
	}

	machMod.Funcs = append(machMod.Funcs, buildRuntimeStubs()...)

	return machMod, nil
}

func collectModuleRodata(irMod *ir.Module) []DataBlob {
	rodata := make([]DataBlob, len(irMod.ReadOnlyData))
	for idx, obj := range irMod.ReadOnlyData {
		rodata[idx] = DataBlob{
			Symbol: obj.Symbol,
			Bytes:  append([]byte(nil), obj.Bytes...),
			Align:  obj.Align,
		}
	}

	return rodata
}

func collectModuleBss(irMod *ir.Module) []BssBlob {
	bss := make([]BssBlob, 0, len(irMod.Globals)+1)

	for _, global := range irMod.Globals {
		if global.IsExtern {
			continue
		}

		bss = append(bss, BssBlob{
			Symbol: global.Symbol,
			Size:   max(global.Size, 1),
			Align:  max(global.Align, 1),
			Global: true,
		})
	}

	return bss
}

func selectFunc(irMod *ir.Module, irFn *ir.Func) (*MachFunc, error) {
	machFn := &MachFunc{
		Name:        irFn.LinkName,
		Global:      true,
		Blocks:      nil,
		NextVReg:    0,
		StackSlots:  append([]ir.StackSlot(nil), irFn.StackSlots...),
		SlotOffsets: nil,
		FrameSize:   0,
		CalleeSaved: nil,
	}

	vregOf := make([]VReg, len(irFn.Values))
	for valIdx := range irFn.Values {
		vregOf[valIdx] = machFn.NewVReg()
	}

	rpoOrder := ir.ComputeRPO(irFn)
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

	sel := &funcSelector{
		irMod:     irMod,
		irFn:      irFn,
		machFn:    machFn,
		vregOf:    vregOf,
		blockMap:  blockMap,
		trapBlks:  nil,
		nextLabel: 0,
	}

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

func isFloatIRType(typ ir.Type) bool {
	return typ == ir.TypeF32 || typ == ir.TypeF64
}

func (sel *funcSelector) emitEntryArgCopies() {
	entryBlock := &sel.irFn.Blocks[sel.irFn.EntryBlock]
	if len(entryBlock.Params) == 0 {
		return
	}

	entryIdx := sel.blockMap[sel.irFn.EntryBlock]
	copies, xmmLoads, stackLoads := sel.classifyEntryArgs(entryBlock.Params)

	if len(copies) > 0 {
		sel.appendInst(entryIdx, makeParallelCopy(copies))
	}

	for _, xmmLoad := range xmmLoads {
		sel.appendInst(entryIdx, makeMovXMMToGPR(xmmLoad.size, VRegOf(sel.vregOf[xmmLoad.valID]), xmmLoad.xmm))
	}

	for _, stackLoad := range stackLoads {
		sel.appendInst(entryIdx, makeMovLoad(Size64, VRegOf(sel.vregOf[stackLoad.valID]), PReg(RBP), stackLoad.disp))
	}
}

func (sel *funcSelector) classifyEntryArgs(
	params []ir.ValueID,
) ([]RegCopy, []pendingXMMTransfer, []pendingStackLoad) {
	intArgRegs := abiArgRegs()

	var (
		gprIdx     int
		xmmIdx     int
		stackIdx   int
		copies     []RegCopy
		xmmLoads   []pendingXMMTransfer
		stackLoads []pendingStackLoad
	)

	for _, valID := range params {
		valType := sel.irFn.Values[valID].Type
		if isFloatIRType(valType) {
			if xmmIdx < maxXMMArgRegs {
				xmmLoads = append(xmmLoads, pendingXMMTransfer{
					valID: valID,
					xmm:   int64(xmmIdx),
					size:  irTypeToOpSize(valType),
				})
				xmmIdx++
			} else {
				disp := clampInt32(stackArgBaseDisp + stackIdx*slotSizeBytes)
				stackLoads = append(stackLoads, pendingStackLoad{valID: valID, disp: disp})
				stackIdx++
			}

			continue
		}

		if gprIdx < len(intArgRegs) {
			copies = append(copies, RegCopy{
				Dst: VRegOf(sel.vregOf[valID]),
				Src: PReg(intArgRegs[gprIdx]),
			})
			gprIdx++
		} else {
			disp := clampInt32(stackArgBaseDisp + stackIdx*slotSizeBytes)
			stackLoads = append(stackLoads, pendingStackLoad{valID: valID, disp: disp})
			stackIdx++
		}
	}

	return copies, xmmLoads, stackLoads
}

func (sel *funcSelector) selectBlock(irBB ir.BlockID) error {
	block := &sel.irFn.Blocks[irBB]
	machBB := sel.blockMap[irBB]

	for _, instID := range block.Insts {
		err := sel.selectInst(machBB, &sel.irFn.Insts[instID])
		if err != nil {
			return err
		}
	}

	if block.Term != ir.NoInstID {
		return sel.selectTerminator(machBB, &sel.irFn.Insts[block.Term])
	}

	return nil
}

func (sel *funcSelector) selectInst(machBB int, inst *ir.Inst) error {
	if sel.selectDataOrMemInst(machBB, inst) {
		return nil
	}

	return sel.selectComputeOrCallInst(machBB, inst)
}

func (sel *funcSelector) selectDataOrMemInst(machBB int, inst *ir.Inst) bool {
	handlers := map[ir.Op]func(int, *ir.Inst){
		ir.OpConstInt:   sel.selectConstInst,
		ir.OpConstFloat: sel.selectConstInst,
		ir.OpDataAddr:   sel.selectDataAddrInst,
		ir.OpGlobalAddr: sel.selectGlobalAddrInst,
		ir.OpFuncAddr:   sel.selectFuncAddrInst,
		ir.OpStackAddr:  sel.selectStackAddrInst,
		ir.OpCopy:       sel.selectCopyInst,
		ir.OpTrunc:      sel.selectCopyInst,
		ir.OpLoad:       sel.selectLoadInst,
		ir.OpStore:      sel.selectStoreInst,
		ir.OpMemCopy:    sel.selectMemCopyInst,
		ir.OpMemZero:    sel.selectMemZeroInst,
		ir.OpZExt:       sel.selectExtendInst,
		ir.OpSExt:       sel.selectExtendInst,
		ir.OpBitNot:     sel.selectBitNotInst,
		ir.OpFNeg:       sel.selectFNegInst,
	}

	if handler, ok := handlers[inst.Op]; ok {
		handler(machBB, inst)

		return true
	}

	return false
}

func (sel *funcSelector) selectConstInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeMovRI(VRegOf(sel.vregOf[inst.Result]), bitsToSigned64(inst.ImmInt)))
}

func (sel *funcSelector) selectDataAddrInst(machBB int, inst *ir.Inst) {
	sym := sel.irMod.ReadOnlyData[inst.DataID].Symbol
	sel.appendInst(machBB, makeLeaRip(VRegOf(sel.vregOf[inst.Result]), sym))
}

func (sel *funcSelector) selectGlobalAddrInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeLeaRip(VRegOf(sel.vregOf[inst.Result]), inst.RuntimeSym))
}

func (sel *funcSelector) selectFuncAddrInst(machBB int, inst *ir.Inst) {
	sym := sel.irMod.Funcs[inst.Callee].LinkName
	sel.appendInst(machBB, makeLeaRip(VRegOf(sel.vregOf[inst.Result]), sym))
}

func (sel *funcSelector) selectStackAddrInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeLeaStackSlot(VRegOf(sel.vregOf[inst.Result]), clampDisp32(uint64(inst.SlotID))))
}

func (sel *funcSelector) selectCopyInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeMovRR64(VRegOf(sel.vregOf[inst.Result]), VRegOf(sel.vregOf[inst.Args[0]])))
}

func (sel *funcSelector) selectLoadInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeMovLoad(
		irTypeToOpSize(inst.Type),
		VRegOf(sel.vregOf[inst.Result]),
		VRegOf(sel.vregOf[inst.Args[0]]),
		clampDisp32(inst.ImmInt),
	))
}

func (sel *funcSelector) selectStoreInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeMovStore(
		irTypeToOpSize(sel.irFn.Values[inst.Args[1]].Type),
		VRegOf(sel.vregOf[inst.Args[0]]),
		VRegOf(sel.vregOf[inst.Args[1]]),
		clampDisp32(inst.ImmInt),
	))
}

func (sel *funcSelector) selectMemCopyInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: PReg(RDI), Src: VRegOf(sel.vregOf[inst.Args[0]])},
		{Dst: PReg(RSI), Src: VRegOf(sel.vregOf[inst.Args[1]])},
	}))
	sel.appendInst(machBB, makeMovRI(PReg(RCX), bitsToSigned64(inst.ImmInt)))
	sel.appendInst(machBB, baseMachInst(MOpRepMovsb, Size64))
}

func (sel *funcSelector) selectMemZeroInst(machBB int, inst *ir.Inst) {
	sel.appendInst(machBB, makeMovRR64(PReg(RDI), VRegOf(sel.vregOf[inst.Args[0]])))
	sel.appendInst(machBB, makeXorRR(RAX, RAX))
	sel.appendInst(machBB, makeMovRI(PReg(RCX), bitsToSigned64(inst.ImmInt)))
	sel.appendInst(machBB, baseMachInst(MOpRepStosb, Size64))
}

func (sel *funcSelector) selectBitNotInst(machBB int, inst *ir.Inst) {
	dst := VRegOf(sel.vregOf[inst.Result])
	sel.appendInst(machBB, makeMovRR64(dst, VRegOf(sel.vregOf[inst.Args[0]])))
	sel.appendInst(machBB, makeOpR(MOpNotR, irTypeToOpSize(inst.Type), dst))
}

func (sel *funcSelector) selectFNegInst(machBB int, inst *ir.Inst) {
	dst := VRegOf(sel.vregOf[inst.Result])
	maskReg := VRegOf(sel.machFn.NewVReg())
	mask := int64(float32SignMask)
	opSize := Size32

	if inst.Type == ir.TypeF64 {
		mask = float64SignMask
		opSize = Size64
	}

	sel.appendInst(machBB, makeMovRR64(dst, VRegOf(sel.vregOf[inst.Args[0]])))
	sel.appendInst(machBB, makeMovRI(maskReg, mask))
	sel.appendInst(machBB, makeOpRR(MOpXorRR, opSize, dst, maskReg))
}

func (sel *funcSelector) selectExtendInst(machBB int, inst *ir.Inst) {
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
}

func (sel *funcSelector) selectComputeOrCallInst(machBB int, inst *ir.Inst) error {
	handlers := map[ir.Op]func(int, *ir.Inst) error{
		ir.OpAdd:          sel.selectArith,
		ir.OpSub:          sel.selectArith,
		ir.OpMul:          sel.selectArith,
		ir.OpAnd:          sel.selectArith,
		ir.OpOr:           sel.selectArith,
		ir.OpXor:          sel.selectArith,
		ir.OpSDiv:         sel.selectDivRem,
		ir.OpUDiv:         sel.selectDivRem,
		ir.OpSRem:         sel.selectDivRem,
		ir.OpURem:         sel.selectDivRem,
		ir.OpShl:          sel.selectShift,
		ir.OpLShr:         sel.selectShift,
		ir.OpAShr:         sel.selectShift,
		ir.OpFAdd:         sel.selectFloatBin,
		ir.OpFSub:         sel.selectFloatBin,
		ir.OpFMul:         sel.selectFloatBin,
		ir.OpFDiv:         sel.selectFloatBin,
		ir.OpCheckedAdd:   sel.selectCheckedArith,
		ir.OpCheckedSub:   sel.selectCheckedArith,
		ir.OpCheckedMul:   sel.selectCheckedArith,
		ir.OpICmp:         sel.selectICmp,
		ir.OpFCmp:         sel.selectFCmp,
		ir.OpCall:         sel.selectDirectCall,
		ir.OpCallRuntime:  sel.selectRuntimeCall,
		ir.OpCallIndirect: sel.selectIndirectCall,
		ir.OpSyscall:      sel.selectSyscall,
	}

	if handler, ok := handlers[inst.Op]; ok {
		return handler(machBB, inst)
	}

	return fmt.Errorf("%w: instruction %s", ErrUnsupportedIR, inst.Op.String())
}

func (sel *funcSelector) selectDirectCall(machBB int, inst *ir.Inst) error {
	return sel.selectCall(machBB, sel.irMod.Funcs[inst.Callee].LinkName, false, inst)
}

func (sel *funcSelector) selectRuntimeCall(machBB int, inst *ir.Inst) error {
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

	sel.appendInst(machBB, makeMovRR64(dst, lhs))

	arithOps := map[ir.Op]MachOp{
		ir.OpAdd: MOpAddRR,
		ir.OpSub: MOpSubRR,
		ir.OpMul: MOpIMulRR,
		ir.OpAnd: MOpAndRR,
		ir.OpOr:  MOpOrRR,
		ir.OpXor: MOpXorRR,
	}

	machOp, ok := arithOps[inst.Op]
	if !ok {
		return fmt.Errorf("%w: unexpected arith op %s", ErrUnsupportedIR, inst.Op.String())
	}

	sel.appendInst(machBB, makeOpRR(machOp, size, dst, rhs))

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
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	size := irTypeToOpSize(inst.Type)

	sel.appendInst(machBB, makeParallelCopy([]RegCopy{
		{Dst: dst, Src: lhs},
		{Dst: PReg(RCX), Src: rhs},
	}))

	shiftOps := map[ir.Op]MachOp{
		ir.OpShl:  MOpShlCL,
		ir.OpLShr: MOpShrCL,
		ir.OpAShr: MOpSarCL,
	}

	machOp, ok := shiftOps[inst.Op]
	if !ok {
		return fmt.Errorf("%w: shift op %s", ErrUnsupportedIR, inst.Op.String())
	}

	sel.appendInst(machBB, makeOpR(machOp, size, dst))

	return nil
}

func (sel *funcSelector) selectFloatBin(machBB int, inst *ir.Inst) error {
	dst := VRegOf(sel.vregOf[inst.Result])
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	size := irTypeToOpSize(inst.Type)

	floatBinOps := map[ir.Op]int64{
		ir.OpFAdd: floatBinAdd,
		ir.OpFSub: floatBinSub,
		ir.OpFMul: floatBinMul,
		ir.OpFDiv: floatBinDiv,
	}

	opCode, ok := floatBinOps[inst.Op]
	if !ok {
		return fmt.Errorf("%w: float bin op %s", ErrUnsupportedIR, inst.Op.String())
	}

	sel.appendInst(machBB, makeMovRR64(dst, lhs))
	sel.appendInst(machBB, makeFloatBin(size, dst, rhs, opCode))

	return nil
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

	sel.appendInst(machBB, makeMovRR64(dst, lhs))

	checkedOps := map[ir.Op]MachOp{
		ir.OpCheckedAdd: MOpAddRR,
		ir.OpCheckedSub: MOpSubRR,
		ir.OpCheckedMul: MOpIMulRR,
	}

	machOp, ok := checkedOps[inst.Op]
	if !ok {
		return fmt.Errorf("%w: unexpected checked arith op %s", ErrUnsupportedIR, inst.Op.String())
	}

	sel.appendInst(machBB, makeOpRR(machOp, size, dst, rhs))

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
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	dst := VRegOf(sel.vregOf[inst.Result])
	cmpSize := irTypeToOpSize(sel.irFn.Values[inst.Args[0]].Type)

	sel.appendInst(machBB, makeOpRR(MOpCmpRR, cmpSize, lhs, rhs))
	sel.appendInst(machBB, makeSetCC(dst, cmpPredToCC(inst.CmpPred)))

	return nil
}

func (sel *funcSelector) selectFCmp(machBB int, inst *ir.Inst) error {
	lhs := VRegOf(sel.vregOf[inst.Args[0]])
	rhs := VRegOf(sel.vregOf[inst.Args[1]])
	dst := VRegOf(sel.vregOf[inst.Result])
	cmpSize := irTypeToOpSize(sel.irFn.Values[inst.Args[0]].Type)

	sel.appendInst(machBB, makeOpRR(MOpFloatCmp, cmpSize, lhs, rhs))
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

	plan := sel.classifyCallArgs(callArgs)
	if indirect {
		// RAX is never in abiArgRegs (RDI..R9), so it never collides with register arguments.
		plan.gprCopies = append(plan.gprCopies, RegCopy{Dst: PReg(RAX), Src: VRegOf(sel.vregOf[fnPtrVal])})
	}

	stackSpace := sel.emitCallStackArgs(machBB, plan.stackArgs)

	for _, xmmCopy := range plan.xmmCopies {
		sel.appendInst(machBB, makeMovGPRToXMM(xmmCopy.size, VRegOf(sel.vregOf[xmmCopy.valID]), xmmCopy.xmm))
	}

	if len(plan.gprCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(plan.gprCopies))
	}

	retVals := collectCallResults(inst)
	usedRetRegs := sel.collectCallRetRegs(retVals)

	sel.emitCallSite(machBB, sym, indirect, plan.usedIntArg, usedRetRegs)

	if stackSpace > 0 {
		sel.appendInst(machBB, makeAddRI(RSP, stackSpace))
	}

	return sel.emitCallResults(machBB, retVals)
}

func (sel *funcSelector) classifyCallArgs(callArgs []ir.ValueID) callArgPlan {
	intArgRegs := abiArgRegs()

	var plan callArgPlan

	gprIdx := 0
	xmmIdx := 0

	for _, argVal := range callArgs {
		argType := sel.irFn.Values[argVal].Type
		if isFloatIRType(argType) {
			if xmmIdx < maxXMMArgRegs {
				plan.xmmCopies = append(plan.xmmCopies, pendingXMMTransfer{
					valID: argVal,
					xmm:   int64(xmmIdx),
					size:  irTypeToOpSize(argType),
				})
				xmmIdx++
			} else {
				plan.stackArgs = append(plan.stackArgs, argVal)
			}

			continue
		}

		if gprIdx < len(intArgRegs) {
			plan.gprCopies = append(plan.gprCopies, RegCopy{
				Dst: PReg(intArgRegs[gprIdx]),
				Src: VRegOf(sel.vregOf[argVal]),
			})
			plan.usedIntArg = append(plan.usedIntArg, intArgRegs[gprIdx])
			gprIdx++
		} else {
			plan.stackArgs = append(plan.stackArgs, argVal)
		}
	}

	return plan
}

func (sel *funcSelector) emitCallStackArgs(machBB int, stackArgs []ir.ValueID) int64 {
	if len(stackArgs) == 0 {
		return 0
	}

	raw := clampInt32(len(stackArgs) * slotSizeBytes)
	stackSpace := int64(alignUpInt32(raw, stackAlign16))
	sel.appendInst(machBB, makeSubRI(RSP, stackSpace))

	for idx, stackArg := range stackArgs {
		disp := clampInt32(idx * slotSizeBytes)
		sel.appendInst(machBB, makeMovStore(Size64, PReg(RSP), VRegOf(sel.vregOf[stackArg]), disp))
	}

	return stackSpace
}

func (sel *funcSelector) collectCallRetRegs(retVals []ir.ValueID) []PhysReg {
	retRegs := abiRetRegs()

	var usedRetRegs []PhysReg

	for idx, retVal := range retVals {
		if !isFloatIRType(sel.irFn.Values[retVal].Type) && idx < len(retRegs) {
			usedRetRegs = append(usedRetRegs, retRegs[idx])
		}
	}

	return usedRetRegs
}

func (sel *funcSelector) emitCallSite(machBB int, sym string, indirect bool, args, rets []PhysReg) {
	if indirect {
		sel.appendInst(machBB, makeCallRegWithABI(PReg(RAX), args, rets))

		return
	}

	sel.appendInst(machBB, makeCallSymWithABI(sym, args, rets))
}

func (sel *funcSelector) emitCallResults(machBB int, retVals []ir.ValueID) error {
	retRegs := abiRetRegs()

	var retCopies []RegCopy

	intRetIdx := 0
	xmmRetIdx := 0

	for _, retVal := range retVals {
		retType := sel.irFn.Values[retVal].Type
		if isFloatIRType(retType) {
			sel.appendInst(machBB, makeMovXMMToGPR(
				irTypeToOpSize(retType),
				VRegOf(sel.vregOf[retVal]),
				int64(xmmRetIdx),
			))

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
	handlers := map[ir.Op]func(int, *ir.Inst) error{
		ir.OpJump:        sel.selectJump,
		ir.OpBranch:      sel.selectBranch,
		ir.OpReturn:      sel.selectReturn,
		ir.OpTrap:        sel.selectTrap,
		ir.OpUnreachable: sel.selectUnreachable,
	}

	if handler, ok := handlers[term.Op]; ok {
		return handler(machBB, term)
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
	retRegs := abiRetRegs()

	var gprCopies []RegCopy

	intIdx := 0
	xmmIdx := 0

	for _, valID := range term.Args {
		valType := sel.irFn.Values[valID].Type
		if isFloatIRType(valType) {
			sel.appendInst(machBB, makeMovGPRToXMM(irTypeToOpSize(valType), VRegOf(sel.vregOf[valID]), int64(xmmIdx)))

			xmmIdx++

			continue
		}

		if intIdx >= len(retRegs) {
			return fmt.Errorf("%w: return has more than 2 integer registers", ErrUnsupportedIR)
		}

		gprCopies = append(gprCopies, RegCopy{Dst: PReg(retRegs[intIdx]), Src: VRegOf(sel.vregOf[valID])})
		intIdx++
	}

	if len(gprCopies) > 0 {
		sel.appendInst(machBB, makeParallelCopy(gprCopies))
	}

	sel.appendInst(machBB, makeRet())

	return nil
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
	default:
		return Size64
	}
}

func cmpPredToCC(pred ir.CmpPred) CondCode {
	table := map[ir.CmpPred]CondCode{
		ir.CmpEq:  CCE,
		ir.CmpNe:  CCNE,
		ir.CmpSLt: CCL,
		ir.CmpSLe: CCLE,
		ir.CmpSGt: CCG,
		ir.CmpSGe: CCGE,
		ir.CmpULt: CCB,
		ir.CmpULe: CCBE,
		ir.CmpUGt: CCA,
		ir.CmpUGe: CCAE,
	}

	if cond, ok := table[pred]; ok {
		return cond
	}

	return CCE
}

func baseMachInst(machOp MachOp, size OpSize) MachInst {
	return MachInst{
		Op:          machOp,
		Size:        size,
		Dst:         NoReg(),
		Src:         NoReg(),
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

func makeLeaStackSlot(dst Reg, slotDisp int32) MachInst {
	inst := baseMachInst(MOpLeaStackSlot, Size64)
	inst.Dst = dst
	inst.Disp = slotDisp

	return inst
}

func makeMovGPRToXMM(size OpSize, src Reg, xmm int64) MachInst {
	inst := baseMachInst(MOpMovGPRToXMM, size)
	inst.Src = src
	inst.Imm = xmm

	return inst
}

func makeMovXMMToGPR(size OpSize, dst Reg, xmm int64) MachInst {
	inst := baseMachInst(MOpMovXMMToGPR, size)
	inst.Dst = dst
	inst.Imm = xmm

	return inst
}

func makeSetCC(dst Reg, cond CondCode) MachInst {
	inst := baseMachInst(MOpSetCC, Size8)
	inst.Dst = dst
	inst.CC = cond

	return inst
}

func makeFloatBin(size OpSize, dst, src Reg, opCode int64) MachInst {
	inst := baseMachInst(MOpFloatBin, size)
	inst.Dst = dst
	inst.Src = src
	inst.Imm = opCode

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

func clampDisp32(raw uint64) int32 {
	if raw > math.MaxInt32 {
		return math.MaxInt32
	}

	return int32(raw)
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
