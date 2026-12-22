package ir

import (
	"fmt"

	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/sema"
)

const (
	abiEightbyteBytes = 8
	abiFourBytes      = 4
	abiTwoBytes       = 2
	abiOneByte        = 1
	abiBitsPerByte    = 8
)

type abiParamPlan struct {
	cls      valueClass
	irTypes  []Type
	abiInfos []ParamABIInfo
	regAgg   bool
	byVal    bool
	abiInfo  layout.SysVABIInfo
}

func scalarABIInfo() ParamABIInfo {
	return ParamABIInfo{Kind: ParamABIScalar, ByValSize: 0, ByValAlign: 0}
}

func group2ABIInfo() ParamABIInfo {
	return ParamABIInfo{Kind: ParamABIGroup2, ByValSize: 0, ByValAlign: 0}
}

func byValABIInfo(size, align uint64) ParamABIInfo {
	return ParamABIInfo{Kind: ParamABIByVal, ByValSize: size, ByValAlign: align}
}

func eightbyteIRTypes(info layout.SysVABIInfo) []Type {
	out := make([]Type, len(info.Eightbytes))

	for idx, cls := range info.Eightbytes {
		baseOff := uint64(idx) * abiEightbyteBytes
		chunkLen := min(abiEightbyteBytes, info.Size-baseOff)

		if cls == layout.ABISSE {
			if chunkLen <= abiFourBytes {
				out[idx] = TypeF32
			} else {
				out[idx] = TypeF64
			}

			continue
		}

		out[idx] = TypeI64
	}

	return out
}

func planParamABI(typ *sema.Type, layouts *layout.Engine) (abiParamPlan, error) {
	cls, parts, err := classifyType(typ, layouts)
	if err != nil {
		return abiParamPlan{
			cls: classVoid, irTypes: nil, abiInfos: nil, regAgg: false, byVal: false,
			abiInfo: layout.SysVABIInfo{InMemory: false, Size: 0, Align: 1, Eightbytes: nil},
		}, err
	}

	if cls == classVoid {
		return abiParamPlan{
			cls: classVoid, irTypes: nil, abiInfos: nil, regAgg: false, byVal: false,
			abiInfo: layout.SysVABIInfo{InMemory: false, Size: 0, Align: 1, Eightbytes: nil},
		}, nil
	}

	if cls == classScalar {
		return abiParamPlan{
			cls: classScalar, irTypes: parts, abiInfos: []ParamABIInfo{scalarABIInfo()}, regAgg: false, byVal: false,
			abiInfo: layout.SysVABIInfo{InMemory: false, Size: 0, Align: 1, Eightbytes: nil},
		}, nil
	}

	if cls == classSlice {
		return abiParamPlan{
			cls: classSlice, irTypes: parts, abiInfos: []ParamABIInfo{group2ABIInfo(), scalarABIInfo()},
			regAgg: false, byVal: false,
			abiInfo: layout.SysVABIInfo{InMemory: false, Size: 0, Align: 1, Eightbytes: nil},
		}, nil
	}

	return planMemoryAggregateABI(typ, layouts)
}

func planMemoryAggregateABI(typ *sema.Type, layouts *layout.Engine) (abiParamPlan, error) {
	sysv, err := layouts.ClassifySysVAMD64(typ)
	if err != nil {
		return abiParamPlan{
			cls: classVoid, irTypes: nil, abiInfos: nil, regAgg: false, byVal: false, abiInfo: sysv,
		}, fmt.Errorf("classify SysV ABI for %s: %w", typ.String(), err)
	}

	if sysv.Size == 0 {
		return abiParamPlan{
			cls: classVoid, irTypes: nil, abiInfos: nil, regAgg: false, byVal: false, abiInfo: sysv,
		}, nil
	}

	if sysv.InMemory {
		return abiParamPlan{
			cls: classMemory, irTypes: []Type{TypePtr}, abiInfos: []ParamABIInfo{byValABIInfo(sysv.Size, sysv.Align)},
			regAgg: false, byVal: true, abiInfo: sysv,
		}, nil
	}

	ebTypes := eightbyteIRTypes(sysv)
	abiInfos := make([]ParamABIInfo, len(ebTypes))

	for idx := range abiInfos {
		abiInfos[idx] = scalarABIInfo()
	}

	if len(abiInfos) == sliceSlotPair {
		abiInfos[0] = group2ABIInfo()
	}

	return abiParamPlan{
		cls: classMemory, irTypes: ebTypes, abiInfos: abiInfos, regAgg: true, byVal: false, abiInfo: sysv,
	}, nil
}

func computeFuncSignatureABI(mirFn *mir.Func, layouts *layout.Engine) ([]Type, []ParamABIInfo, []Type, error) {
	retPlan, err := planParamABI(mirFn.ReturnType, layouts)
	if err != nil {
		return nil, nil, nil, err
	}

	var (
		paramTypes []Type
		paramABI   []ParamABIInfo
		retTypes   []Type
	)

	if retPlan.byVal {
		paramTypes = append(paramTypes, TypePtr)
		paramABI = append(paramABI, scalarABIInfo())
		// Per SysV AMD64 psABI §3.2.3, functions returning via hidden sret also return that pointer in RAX.
		retTypes = []Type{TypePtr}
	} else {
		retTypes = retPlan.irTypes
	}

	for idx := range mirFn.ParamCount {
		pPlan, pErr := planParamABI(mirFn.Locals[idx].Type, layouts)
		if pErr != nil {
			return nil, nil, nil, pErr
		}

		if pPlan.cls != classVoid {
			paramTypes = append(paramTypes, pPlan.irTypes...)
			paramABI = append(paramABI, pPlan.abiInfos...)
		}
	}

	return paramTypes, paramABI, retTypes, nil
}

func (lowerer *funcLowerer) loadEightbytesFromAddr(
	irBB BlockID,
	baseAddr ValueID,
	sysv layout.SysVABIInfo,
) []ValueID {
	ebTypes := eightbyteIRTypes(sysv)
	vals := make([]ValueID, len(ebTypes))

	for idx, irTyp := range ebTypes {
		baseOff := uint64(idx) * abiEightbyteBytes
		chunkLen := min(abiEightbyteBytes, sysv.Size-baseOff)
		vals[idx] = lowerer.loadPackedChunk(irBB, baseAddr, baseOff, chunkLen, irTyp)
	}

	return vals
}

func (lowerer *funcLowerer) loadPackedChunk(
	irBB BlockID,
	baseAddr ValueID,
	baseOff, chunkLen uint64,
	dstType Type,
) ValueID {
	if chunkLen == abiEightbyteBytes {
		return lowerer.emitLoad(irBB, dstType, baseAddr, baseOff)
	}

	if chunkLen == abiFourBytes && dstType == TypeF32 {
		return lowerer.emitLoad(irBB, TypeF32, baseAddr, baseOff)
	}

	if chunkLen == abiFourBytes || chunkLen == abiTwoBytes || chunkLen == abiOneByte {
		raw := lowerer.emitLoad(irBB, loadTypeForWidth(chunkLen), baseAddr, baseOff)
		ext := lowerer.emitZExt(irBB, TypeI64, raw)

		return lowerer.bitcastIfFloat(irBB, ext, dstType)
	}

	acc := lowerer.loadOddWidthChunk(irBB, baseAddr, baseOff, chunkLen)

	return lowerer.bitcastIfFloat(irBB, acc, dstType)
}

func (lowerer *funcLowerer) loadOddWidthChunk(
	irBB BlockID,
	baseAddr ValueID,
	baseOff, chunkLen uint64,
) ValueID {
	acc := lowerer.emitConstInt(irBB, TypeI64, 0)
	rel := uint64(0)

	for _, width := range [3]uint64{abiFourBytes, abiTwoBytes, abiOneByte} {
		if chunkLen-rel < width {
			continue
		}

		raw := lowerer.emitLoad(irBB, loadTypeForWidth(width), baseAddr, baseOff+rel)
		part := lowerer.emitZExt(irBB, TypeI64, raw)

		if rel > 0 {
			shift := lowerer.emitConstInt(irBB, TypeI64, rel*abiBitsPerByte)
			part = lowerer.emitBinOp(irBB, OpShl, TypeI64, part, shift)
		}

		acc = lowerer.emitBinOp(irBB, OpOr, TypeI64, acc, part)
		rel += width
	}

	return acc
}

func (lowerer *funcLowerer) bitcastIfFloat(irBB BlockID, val ValueID, dstType Type) ValueID {
	if dstType == TypeF64 {
		return lowerer.emitUnaryOp(irBB, OpBitCast, TypeF64, val)
	}

	if dstType == TypeF32 {
		trunc := lowerer.emitTrunc(irBB, TypeI32, val)

		return lowerer.emitUnaryOp(irBB, OpBitCast, TypeF32, trunc)
	}

	return val
}

func (lowerer *funcLowerer) storeEightbytesToAddr(
	irBB BlockID,
	baseAddr ValueID,
	vals []ValueID,
	sysv layout.SysVABIInfo,
) {
	ebTypes := eightbyteIRTypes(sysv)

	for idx, irTyp := range ebTypes {
		baseOff := uint64(idx) * abiEightbyteBytes
		chunkLen := min(abiEightbyteBytes, sysv.Size-baseOff)
		lowerer.storePackedChunk(irBB, baseAddr, baseOff, chunkLen, irTyp, vals[idx])
	}
}

func (lowerer *funcLowerer) storePackedChunk(
	irBB BlockID,
	baseAddr ValueID,
	baseOff, chunkLen uint64,
	srcType Type,
	val ValueID,
) {
	if chunkLen == abiEightbyteBytes {
		lowerer.emitStore(irBB, baseAddr, val, baseOff)

		return
	}

	if chunkLen == abiFourBytes && srcType == TypeF32 {
		lowerer.emitStore(irBB, baseAddr, val, baseOff)

		return
	}

	bitsVal := lowerer.bitcastFloatToI64(irBB, val, srcType)

	if chunkLen == abiFourBytes || chunkLen == abiTwoBytes || chunkLen == abiOneByte {
		narrow := lowerer.emitTrunc(irBB, loadTypeForWidth(chunkLen), bitsVal)
		lowerer.emitStore(irBB, baseAddr, narrow, baseOff)

		return
	}

	rel := uint64(0)

	for _, width := range [3]uint64{abiFourBytes, abiTwoBytes, abiOneByte} {
		if chunkLen-rel < width {
			continue
		}

		shifted := bitsVal

		if rel > 0 {
			shift := lowerer.emitConstInt(irBB, TypeI64, rel*abiBitsPerByte)
			shifted = lowerer.emitBinOp(irBB, OpLShr, TypeI64, bitsVal, shift)
		}

		narrow := lowerer.emitTrunc(irBB, loadTypeForWidth(width), shifted)
		lowerer.emitStore(irBB, baseAddr, narrow, baseOff+rel)
		rel += width
	}
}

func (lowerer *funcLowerer) bitcastFloatToI64(irBB BlockID, val ValueID, srcType Type) ValueID {
	if srcType == TypeF64 {
		return lowerer.emitUnaryOp(irBB, OpBitCast, TypeI64, val)
	}

	if srcType == TypeF32 {
		bits32 := lowerer.emitUnaryOp(irBB, OpBitCast, TypeI32, val)

		return lowerer.emitZExt(irBB, TypeI64, bits32)
	}

	return val
}

func loadTypeForWidth(width uint64) Type {
	if width == abiOneByte {
		return TypeI8
	}

	if width == abiTwoBytes {
		return TypeI16
	}

	return TypeI32
}
