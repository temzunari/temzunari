package x86_64_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/codegen/x86_64"
)

const fuzzRegAllocFnName = "fuzz_fn"

func FuzzRegAlloc(f *testing.F) {
	f.Add([]byte{4, 1, 2, 3, 4, 5, 6, 7})
	f.Add([]byte{14, 0, 1, 2, 3, 4, 5, 6, 7, 8, 9})
	f.Add([]byte{10, 0x80, 0x81, 0x82, 0x83, 0x84, 0x85})
	f.Add([]byte{16, 1, 3, 5, 7, 9, 11, 13, 15, 0xFF})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) == 0 {
			return
		}

		machFunc := buildFuzzMachFunc(data)

		err := x86_64.AllocateRegistersAndVerify(machFunc)
		if err != nil {
			t.Fatalf("AllocateRegistersAndVerify failed: %v", err)
		}

		mod := &x86_64.MachModule{
			EntrySymbol: fuzzRegAllocFnName,
			Funcs:       []*x86_64.MachFunc{machFunc},
			Rodata:      nil,
			Bss:         nil,
			EmitCET:     false,
		}

		_, _, _, encErr := x86_64.EncodeModule(mod)
		if encErr != nil {
			t.Fatalf("EncodeModule failed after AllocateRegistersAndVerify: %v", encErr)
		}
	})
}

func makeFuzzInst(op x86_64.MachOp, size x86_64.OpSize, dst, src x86_64.Reg) x86_64.MachInst {
	return x86_64.MachInst{
		Op:          op,
		Size:        size,
		Dst:         dst,
		Src:         src,
		Index:       x86_64.NoReg(),
		Scale:       0,
		Imm:         0,
		Disp:        0,
		CC:          0,
		Sym:         "",
		TargetBlock: 0,
		Copies:      nil,
		CallArgs:    nil,
		CallRets:    nil,
	}
}

func buildFuzzMachFunc(data []byte) *x86_64.MachFunc {
	const (
		minGPRCount = 2
		maxGPRCount = 16
		maxXMMCount = 6
		immMod      = 127
	)

	gprCount := minGPRCount + int(data[0]%(maxGPRCount-minGPRCount+1))
	xmmCount := int(data[len(data)-1] % (maxXMMCount + 1))

	var machFunc x86_64.MachFunc

	machFunc.Name = fuzzRegAllocFnName
	machFunc.Global = true

	bb0 := x86_64.MachBlock{ID: 0, Label: ".Lfuzz_0", Params: nil, Insts: nil, Succs: []int{1}}
	bb1 := x86_64.MachBlock{ID: 1, Label: ".Lfuzz_1", Params: nil, Insts: nil, Succs: nil}

	gprVRegs := emitFuzzGPRDefs(&machFunc, &bb0, data, gprCount, immMod)
	xmmVRegs := emitFuzzXMMDefs(&machFunc, &bb0, gprVRegs, xmmCount)

	if data[0]&0x20 != 0 {
		callInst := makeFuzzInst(x86_64.MOpCallSym, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
		callInst.Sym = fuzzRegAllocFnName
		callInst.CallRets = []x86_64.PhysReg{x86_64.RAX}
		bb0.Insts = append(bb0.Insts, callInst)
	}

	acc := emitFuzzAccumulation(&machFunc, &bb0, gprVRegs, xmmVRegs)

	accParam := machFunc.NewVReg()
	bb1.Params = []x86_64.VReg{accParam}

	pcopy := makeFuzzInst(x86_64.MOpParallelCopy, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	pcopy.Copies = []x86_64.RegCopy{{Dst: x86_64.VRegOf(accParam), Src: x86_64.VRegOf(acc)}}

	jmp := makeFuzzInst(x86_64.MOpJmp, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	jmp.TargetBlock = 1

	bb0.Insts = append(bb0.Insts, pcopy, jmp)
	bb1.Insts = append(bb1.Insts,
		makeFuzzInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.VRegOf(accParam)),
		makeFuzzInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg()),
	)

	machFunc.Blocks = []x86_64.MachBlock{bb0, bb1}

	return &machFunc
}

func emitFuzzGPRDefs(
	machFunc *x86_64.MachFunc,
	blk *x86_64.MachBlock,
	data []byte,
	gprCount int,
	immMod byte,
) []x86_64.VReg {
	gprVRegs := make([]x86_64.VReg, gprCount)

	for idx := range gprCount {
		vr := machFunc.NewVReg()
		gprVRegs[idx] = vr
		inst := makeFuzzInst(x86_64.MOpMovRI, x86_64.Size64, x86_64.VRegOf(vr), x86_64.NoReg())
		inst.Imm = int64(data[idx%len(data)]%immMod) + 1
		blk.Insts = append(blk.Insts, inst)
	}

	return gprVRegs
}

func emitFuzzXMMDefs(
	machFunc *x86_64.MachFunc,
	blk *x86_64.MachBlock,
	gprVRegs []x86_64.VReg,
	xmmCount int,
) []x86_64.VReg {
	xmmVRegs := make([]x86_64.VReg, xmmCount)

	for idx := range xmmCount {
		vr := machFunc.NewVRegBank(x86_64.BankXMM)
		xmmVRegs[idx] = vr
		blk.Insts = append(blk.Insts, makeFuzzInst(
			x86_64.MOpVSplatI32, x86_64.Size128, x86_64.VRegOf(vr), x86_64.VRegOf(gprVRegs[idx%len(gprVRegs)]),
		))
	}

	return xmmVRegs
}

func emitFuzzAccumulation(
	machFunc *x86_64.MachFunc,
	blk *x86_64.MachBlock,
	gprVRegs, xmmVRegs []x86_64.VReg,
) x86_64.VReg {
	const sseBinVAddI32 = 8

	acc := machFunc.NewVReg()
	blk.Insts = append(blk.Insts, makeFuzzInst(
		x86_64.MOpMovRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(gprVRegs[0]),
	))

	for idx := 1; idx < len(gprVRegs); idx++ {
		blk.Insts = append(blk.Insts, makeFuzzInst(
			x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(gprVRegs[idx]),
		))
	}

	if len(xmmVRegs) >= 2 {
		sumVec := machFunc.NewVRegBank(x86_64.BankXMM)
		blk.Insts = append(blk.Insts, makeFuzzInst(
			x86_64.MOpMovXMMRR, x86_64.Size128, x86_64.VRegOf(sumVec), x86_64.VRegOf(xmmVRegs[0]),
		))

		sseAdd := makeFuzzInst(
			x86_64.MOpSSEBin, x86_64.Size128, x86_64.VRegOf(sumVec), x86_64.VRegOf(xmmVRegs[len(xmmVRegs)-1]),
		)
		sseAdd.Imm = sseBinVAddI32
		blk.Insts = append(blk.Insts, sseAdd)

		lane := machFunc.NewVReg()
		blk.Insts = append(blk.Insts, makeFuzzInst(
			x86_64.MOpVExtractLane, x86_64.Size32, x86_64.VRegOf(lane), x86_64.VRegOf(sumVec),
		))
		blk.Insts = append(blk.Insts, makeFuzzInst(
			x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(acc), x86_64.VRegOf(lane),
		))
	}

	return acc
}

func FuzzRegAllocCyclicCFG(f *testing.F) {
	f.Add([]byte{6, 3, 1, 5, 9, 2})
	f.Add([]byte{14, 7, 0xFF, 4, 8, 12, 3})
	f.Add([]byte{10, 4, 0x21, 7, 11, 15})

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) < 3 {
			return
		}

		machFunc := buildCyclicFuzzMachFunc(data)

		err := x86_64.AllocateRegistersAndVerify(machFunc)
		if err != nil {
			t.Fatalf("AllocateRegistersAndVerify(cyclic) failed: %v", err)
		}

		mod := &x86_64.MachModule{
			EntrySymbol: fuzzRegAllocFnName,
			Funcs:       []*x86_64.MachFunc{machFunc},
			Rodata:      nil,
			Bss:         nil,
			EmitCET:     false,
		}

		_, _, _, encErr := x86_64.EncodeModule(mod)
		if encErr != nil {
			t.Fatalf("EncodeModule(cyclic) failed: %v", encErr)
		}
	})
}

func buildCyclicFuzzMachFunc(data []byte) *x86_64.MachFunc {
	const (
		minGPR = 3
		maxGPR = 12
		maxXMM = 6
		immMod = 63
	)

	gprCount := minGPR + int(data[0]%(maxGPR-minGPR+1))
	xmmCount := 1 + int(data[1]%maxXMM)

	var machFunc x86_64.MachFunc

	machFunc.Name = fuzzRegAllocFnName
	machFunc.Global = true

	bbEntry := x86_64.MachBlock{ID: 0, Label: ".Lcyc_entry", Params: nil, Insts: nil, Succs: []int{1}}
	bbLoop := x86_64.MachBlock{ID: 1, Label: ".Lcyc_loop", Params: nil, Insts: nil, Succs: []int{2, 3}}
	bbBody := x86_64.MachBlock{ID: 2, Label: ".Lcyc_body", Params: nil, Insts: nil, Succs: []int{1}}
	bbExit := x86_64.MachBlock{ID: 3, Label: ".Lcyc_exit", Params: nil, Insts: nil, Succs: nil}

	gprDefs := emitFuzzGPRDefs(&machFunc, &bbEntry, data, gprCount, immMod)
	xmmDefs := emitFuzzXMMDefs(&machFunc, &bbEntry, gprDefs, xmmCount)

	loopAcc := machFunc.NewVReg()
	loopCnt := machFunc.NewVReg()
	loopVec := machFunc.NewVRegBank(x86_64.BankXMM)
	bbLoop.Params = []x86_64.VReg{loopAcc, loopCnt, loopVec}

	entryCopy := makeFuzzInst(x86_64.MOpParallelCopy, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	entryCopy.Copies = []x86_64.RegCopy{
		{Dst: x86_64.VRegOf(loopAcc), Src: x86_64.VRegOf(gprDefs[0])},
		{Dst: x86_64.VRegOf(loopCnt), Src: x86_64.VRegOf(gprDefs[1])},
		{Dst: x86_64.VRegOf(loopVec), Src: x86_64.VRegOf(xmmDefs[0])},
	}
	jmpLoop := makeFuzzInst(x86_64.MOpJmp, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	jmpLoop.TargetBlock = 1
	bbEntry.Insts = append(bbEntry.Insts, entryCopy, jmpLoop)

	cmpInst := makeFuzzInst(x86_64.MOpCmpRR, x86_64.Size64, x86_64.VRegOf(loopCnt), x86_64.VRegOf(gprDefs[2]))
	jccExit := makeFuzzInst(x86_64.MOpJcc, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	jccExit.CC = x86_64.CCGE
	jccExit.TargetBlock = 3
	jmpBody := makeFuzzInst(x86_64.MOpJmp, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	jmpBody.TargetBlock = 2
	bbLoop.Insts = append(bbLoop.Insts, cmpInst, jccExit, jmpBody)

	emitCyclicFuzzBody(&machFunc, &bbBody, data[2], loopAcc, loopCnt, loopVec, gprDefs, xmmDefs)
	emitCyclicFuzzExit(&machFunc, &bbExit, loopAcc, loopVec)

	machFunc.Blocks = []x86_64.MachBlock{bbEntry, bbLoop, bbBody, bbExit}

	return &machFunc
}

func emitCyclicFuzzBody(
	machFunc *x86_64.MachFunc,
	bbBody *x86_64.MachBlock,
	flags byte,
	loopAcc, loopCnt, loopVec x86_64.VReg,
	gprDefs, xmmDefs []x86_64.VReg,
) {
	const sseBinVAddI32 = 8

	nextAcc := machFunc.NewVReg()
	bbBody.Insts = append(bbBody.Insts,
		makeFuzzInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.VRegOf(nextAcc), x86_64.VRegOf(loopAcc)),
		makeFuzzInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(nextAcc), x86_64.VRegOf(gprDefs[len(gprDefs)-1])),
	)

	if flags&1 != 0 {
		// Scalar float op clobbers XMM0/XMM1 while loopVec/xmmDefs are live.
		fTmp := machFunc.NewVReg()
		bbBody.Insts = append(bbBody.Insts,
			makeFuzzInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.VRegOf(fTmp), x86_64.VRegOf(nextAcc)),
			makeFuzzInst(x86_64.MOpFloatBin, x86_64.Size64, x86_64.VRegOf(fTmp), x86_64.VRegOf(nextAcc)),
		)
	}

	if flags&2 != 0 {
		callInst := makeFuzzInst(x86_64.MOpCallSym, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
		callInst.Sym = fuzzRegAllocFnName
		callInst.CallRets = []x86_64.PhysReg{x86_64.RAX}
		bbBody.Insts = append(bbBody.Insts, callInst)
	}

	nextVec := machFunc.NewVRegBank(x86_64.BankXMM)
	lastXMM := xmmDefs[len(xmmDefs)-1]
	sseAdd := makeFuzzInst(x86_64.MOpSSEBin, x86_64.Size128, x86_64.VRegOf(nextVec), x86_64.VRegOf(lastXMM))
	sseAdd.Imm = sseBinVAddI32

	nextCnt := machFunc.NewVReg()
	one := machFunc.NewVReg()
	oneInst := makeFuzzInst(x86_64.MOpMovRI, x86_64.Size64, x86_64.VRegOf(one), x86_64.NoReg())
	oneInst.Imm = 1

	backCopy := makeFuzzInst(x86_64.MOpParallelCopy, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	backCopy.Copies = []x86_64.RegCopy{
		{Dst: x86_64.VRegOf(loopAcc), Src: x86_64.VRegOf(nextAcc)},
		{Dst: x86_64.VRegOf(loopCnt), Src: x86_64.VRegOf(nextCnt)},
		{Dst: x86_64.VRegOf(loopVec), Src: x86_64.VRegOf(nextVec)},
	}
	jmpBack := makeFuzzInst(x86_64.MOpJmp, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg())
	jmpBack.TargetBlock = 1

	bbBody.Insts = append(bbBody.Insts,
		makeFuzzInst(x86_64.MOpMovXMMRR, x86_64.Size128, x86_64.VRegOf(nextVec), x86_64.VRegOf(loopVec)),
		sseAdd,
		oneInst,
		makeFuzzInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.VRegOf(nextCnt), x86_64.VRegOf(loopCnt)),
		makeFuzzInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(nextCnt), x86_64.VRegOf(one)),
		backCopy,
		jmpBack,
	)
}

func emitCyclicFuzzExit(machFunc *x86_64.MachFunc, bbExit *x86_64.MachBlock, loopAcc, loopVec x86_64.VReg) {
	lane := machFunc.NewVReg()
	res := machFunc.NewVReg()

	bbExit.Insts = append(bbExit.Insts,
		makeFuzzInst(x86_64.MOpVExtractLane, x86_64.Size32, x86_64.VRegOf(lane), x86_64.VRegOf(loopVec)),
		makeFuzzInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.VRegOf(res), x86_64.VRegOf(loopAcc)),
		makeFuzzInst(x86_64.MOpAddRR, x86_64.Size64, x86_64.VRegOf(res), x86_64.VRegOf(lane)),
		makeFuzzInst(x86_64.MOpMovRR, x86_64.Size64, x86_64.PReg(x86_64.RAX), x86_64.VRegOf(res)),
		makeFuzzInst(x86_64.MOpRet, x86_64.Size64, x86_64.NoReg(), x86_64.NoReg()),
	)
}
