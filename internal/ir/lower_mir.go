package ir

import (
	"encoding/binary"
	"fmt"
	"math"
	"strconv"

	"github.com/temzunari/temzunari/internal/layout"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/sema"
)

const (
	stdoutFD       = 1
	sliceSlotPair  = 2
	writeArgsWant  = 2
	tagSizeByte    = 1
	tagSizeWord    = 2
	sliceLenOffset = 8
	bit8           = 8
	bit16          = 16
	bit32          = 32
	bit64          = 64
)

type valueClass uint8

const (
	classVoid valueClass = iota
	classScalar
	classSlice
	classMemory
)

type localKind uint8

const (
	localVoid localKind = iota
	localBraunScalar
	localBraunSlice
	localStackSlot
	localParamAddr
)

type localRepr struct {
	kind      localKind
	semaType  *sema.Type
	irTypes   []Type
	braunVars []uint32
	slotID    StackSlotID
	paramAddr ValueID
	isRegAgg  bool
	regAggABI layout.SysVABIInfo
}

type funcLowerer struct {
	mod        *Module
	mirProg    *mir.Program
	mirFn      *mir.Func
	layouts    *layout.Engine
	fn         *Func
	braun      *braunBuilder
	locals     []localRepr
	hasSRet    bool
	retIsRegAg bool
	retABI     layout.SysVABIInfo
	sretVal    ValueID
	blockMap   map[mir.BlockID]BlockID
	nextVarID  uint32
}

func newLocalRepr(kind localKind, semaType *sema.Type) localRepr {
	return localRepr{
		kind:      kind,
		semaType:  semaType,
		irTypes:   nil,
		braunVars: nil,
		slotID:    0,
		paramAddr: NoValueID,
		isRegAgg:  false,
		regAggABI: layout.SysVABIInfo{InMemory: false, Size: 0, Align: 1, Eightbytes: nil},
	}
}

func layoutOf(layouts *layout.Engine, typ *sema.Type) (*layout.TypeLayout, error) {
	tLayout, err := layouts.LayoutOf(typ)
	if err != nil {
		return nil, fmt.Errorf("layout type %s: %w", typ.String(), err)
	}

	return tLayout, nil
}

func alignUp(value, align uint64) (uint64, error) {
	aligned, err := layout.AlignUp(value, align)
	if err != nil {
		return 0, fmt.Errorf("align %d to %d: %w", value, align, err)
	}

	return aligned, nil
}

// LowerFromMIR translates a verified MIR Program into a Data-Oriented SSA IR Module
// using Braun et al. (2013) on-the-fly SSA construction.
func LowerFromMIR(mirProg *mir.Program, layouts *layout.Engine) (*Module, error) {
	if mirProg == nil {
		return nil, ErrNilMIR
	}

	mod := NewModule()
	mod.EntryFunc = FuncID(mirProg.EntryFunc)
	mod.EntryReturnKind, mod.EntryResultSize = classifyEntryReturnKind(mirProg, layouts)
	mod.HasInitFunc = mirProg.HasInitFunc
	mod.InitFunc = FuncID(mirProg.InitFunc)

	err := lowerGlobals(mod, mirProg, layouts)
	if err != nil {
		return nil, err
	}

	err = declareFuncs(mod, mirProg, layouts)
	if err != nil {
		return nil, err
	}

	lowerVTables(mod, mirProg)

	for idx, mirFn := range mirProg.Funcs {
		if mirFn.IsExtern {
			continue
		}

		err = lowerFunc(mod, mirProg, mirFn, mod.Funcs[idx], layouts)
		if err != nil {
			return nil, err
		}
	}

	return mod, nil
}

func classifyEntryReturnKind(mirProg *mir.Program, layouts *layout.Engine) (EntryReturnKind, uint64) {
	if int(mirProg.EntryFunc) >= len(mirProg.Funcs) {
		return EntryRetVoid, 0
	}

	retType := mirProg.Funcs[mirProg.EntryFunc].ReturnType
	if retType == nil || retType.IsVoid() || retType.IsNever() {
		return EntryRetVoid, 0
	}

	if retType.Kind == sema.TypeInt {
		return EntryRetInt, 0
	}

	if retType.Kind == sema.TypeEnum {
		return classifyEntryEnumReturn(retType, layouts)
	}

	return EntryRetVoid, 0
}

func classifyEntryEnumReturn(retType *sema.Type, layouts *layout.Engine) (EntryReturnKind, uint64) {
	if layouts == nil {
		return EntryRetResult, 0
	}

	retPlan, err := planParamABI(retType, layouts)
	if err == nil && retPlan.byVal {
		return EntryRetResultSRet, retPlan.abiInfo.Size
	}

	return EntryRetResult, 0
}

func lowerGlobals(mod *Module, mirProg *mir.Program, layouts *layout.Engine) error {
	mod.Globals = make([]GlobalObject, len(mirProg.Globals))

	for idx, global := range mirProg.Globals {
		var (
			size  uint64 = 1
			align uint64 = 1
		)

		if global.Type != nil && !global.Type.IsVoid() {
			tLayout, err := layoutOf(layouts, global.Type)
			if err != nil {
				return fmt.Errorf("layout global %s: %w", global.LinkName, err)
			}

			size = tLayout.Size
			align = tLayout.Align
		}

		mod.Globals[idx] = GlobalObject{
			Symbol:        global.LinkName,
			Size:          size,
			Align:         align,
			IsExtern:      global.IsExtern,
			IsThreadLocal: global.IsThreadLocal,
		}
	}

	return nil
}

func declareFuncs(mod *Module, mirProg *mir.Program, layouts *layout.Engine) error {
	mod.Funcs = make([]*Func, len(mirProg.Funcs))

	for idx, mirFn := range mirProg.Funcs {
		paramTypes, paramABI, retTypes, err := computeFuncSignatureABI(mirFn, layouts)
		if err != nil {
			return err
		}

		mod.Funcs[idx] = &Func{
			ID:          FuncID(idx),
			LinkName:    mirFn.LinkName,
			DisplayName: mirFn.DisplayName,
			IsExtern:    mirFn.IsExtern,
			IsVariadic:  mirFn.IsVariadic,
			ParamTypes:  paramTypes,
			ParamABI:    paramABI,
			ReturnTypes: retTypes,
			EntryBlock:  0,
			Blocks:      nil,
			Insts:       nil,
			Values:      nil,
			StackSlots:  nil,
			useLists:    nil,
			useValid:    false,
		}
	}

	return nil
}

func lowerVTables(mod *Module, mirProg *mir.Program) {
	const (
		ptrBytes      = 8
		vtableHdrSize = 16
	)

	for _, vtable := range mirProg.VTables {
		blob := make([]byte, vtableHdrSize+len(vtable.Methods)*ptrBytes)
		binary.LittleEndian.PutUint64(blob[0:ptrBytes], vtable.Size)
		binary.LittleEndian.PutUint64(blob[ptrBytes:vtableHdrSize], vtable.Align)

		relocs := make([]DataReloc, 0, len(vtable.Methods))

		for idx, fnID := range vtable.Methods {
			if int(fnID) < len(mirProg.Funcs) {
				relocs = append(relocs, DataReloc{
					Offset: vtableHdrSize + uint64(idx)*ptrBytes,
					Symbol: mirProg.Funcs[fnID].LinkName,
					Addend: 0,
				})
			}
		}

		mod.AddRelocData(vtable.Symbol, blob, ptrBytes, relocs)
	}
}

func unwrapDistinct(typ *sema.Type) *sema.Type {
	for typ != nil && typ.Kind == sema.TypeDistinct && typ.Distinct != nil {
		typ = typ.Distinct.Underlying
	}

	return typ
}

func isZeroSizedResultType(typ *sema.Type) bool {
	return typ == nil || typ.IsVoid() || typ.IsNever()
}

func classifyType(typ *sema.Type, layouts *layout.Engine) (valueClass, []Type, error) {
	if isZeroSizedResultType(typ) {
		return classVoid, nil, nil
	}

	base := unwrapDistinct(typ)
	if isZeroSizedResultType(base) {
		return classVoid, nil, nil
	}

	if cls, parts, ok := classifyDirectType(base); ok {
		return cls, parts, nil
	}

	if base.Kind == sema.TypeStruct || base.Kind == sema.TypeEnum || base.Kind == sema.TypeArray {
		return classifyAggregateType(base, layouts)
	}

	return classVoid, nil, fmt.Errorf("%w: type %s", ErrUnsupportedMIR, typ.String())
}

func classifyDirectType(base *sema.Type) (valueClass, []Type, bool) {
	if base.Kind == sema.TypeBool {
		return classScalar, []Type{TypeI8}, true
	}

	if base.Kind == sema.TypeInt {
		return classScalar, []Type{intKindToIRType(base.IntKind)}, true
	}

	if base.Kind == sema.TypeFloat {
		if base.FloatKind == sema.Float32 {
			return classScalar, []Type{TypeF32}, true
		}

		return classScalar, []Type{TypeF64}, true
	}

	if base.Kind == sema.TypePointer {
		if base.IsDynPointer() {
			return classSlice, []Type{TypePtr, TypePtr}, true
		}

		return classScalar, []Type{TypePtr}, true
	}

	if base.Kind == sema.TypeFunc {
		return classifyFuncType(base), []Type{TypePtr}, true
	}

	if base.Kind == sema.TypeSlice {
		return classSlice, []Type{TypePtr, TypeI64}, true
	}

	return classVoid, nil, false
}

func classifyFuncType(base *sema.Type) valueClass {
	if base.Func != nil && base.Func.IsClosure {
		return classMemory
	}

	return classScalar
}

func classifyAggregateType(base *sema.Type, layouts *layout.Engine) (valueClass, []Type, error) {
	tLayout, err := layoutOf(layouts, base)
	if err != nil {
		return classVoid, nil, err
	}

	if tLayout.Size == 0 {
		return classVoid, nil, nil
	}

	return classMemory, []Type{TypePtr}, nil
}

func intKindToIRType(kind sema.IntKind) Type {
	if kind == sema.ISize || kind == sema.USize {
		return TypeI64
	}

	switch kind.BitWidth() {
	case bit8:
		return TypeI8
	case bit16:
		return TypeI16
	case bit32:
		return TypeI32
	case bit64:
		return TypeI64
	default:
		return TypeI64
	}
}

func tagIRTypeForSize(tagSize uint64) Type {
	switch tagSize {
	case tagSizeByte:
		return TypeI8
	case tagSizeWord:
		return TypeI16
	default:
		return TypeI32
	}
}

func lowerFunc(
	mod *Module,
	mirProg *mir.Program,
	mirFn *mir.Func,
	irFunc *Func,
	layouts *layout.Engine,
) error {
	retPlan, err := planParamABI(mirFn.ReturnType, layouts)
	if err != nil {
		return err
	}

	lowerer := &funcLowerer{
		mod:        mod,
		mirProg:    mirProg,
		mirFn:      mirFn,
		layouts:    layouts,
		fn:         irFunc,
		braun:      newBraunBuilder(irFunc),
		locals:     make([]localRepr, len(mirFn.Locals)),
		hasSRet:    retPlan.byVal,
		retIsRegAg: retPlan.regAgg,
		retABI:     retPlan.abiInfo,
		sretVal:    NoValueID,
		blockMap:   make(map[mir.BlockID]BlockID),
		nextVarID:  0,
	}

	err = lowerer.initLocals()
	if err != nil {
		return err
	}

	order := reachableMIRBlocksRPO(mirFn)
	for _, mirBB := range order {
		lowerer.blockMap[mirBB] = irFunc.NewBlock()
	}

	irFunc.EntryBlock = lowerer.blockMap[mirFn.EntryBlock]

	err = lowerer.bindEntryParams()
	if err != nil {
		return err
	}

	err = lowerer.lowerAllBlocks(order)
	if err != nil {
		return err
	}

	lowerer.braun.finalize()

	return nil
}

func (lowerer *funcLowerer) initLocals() error {
	for idx, local := range lowerer.mirFn.Locals {
		err := lowerer.initLocal(idx, local)
		if err != nil {
			return err
		}
	}

	return nil
}

func (lowerer *funcLowerer) initLocal(idx int, local mir.Local) error {
	cls, parts, err := classifyType(local.Type, lowerer.layouts)
	if err != nil {
		return err
	}

	if cls == classVoid {
		lowerer.locals[idx] = newLocalRepr(localVoid, local.Type)

		return nil
	}

	if cls == classMemory && local.IsParam {
		return lowerer.initMemoryParamLocal(idx, local.Type, parts)
	}

	if cls == classMemory || local.AddrTaken {
		tLayout, layoutErr := layoutOf(lowerer.layouts, local.Type)
		if layoutErr != nil {
			return layoutErr
		}

		repr := newLocalRepr(localStackSlot, local.Type)
		repr.irTypes = parts
		repr.slotID = lowerer.fn.NewStackSlot(tLayout.Size, tLayout.Align)
		lowerer.locals[idx] = repr

		return nil
	}

	vars := make([]uint32, len(parts))

	for slotIdx, irType := range parts {
		varID := lowerer.nextVarID
		lowerer.nextVarID++
		vars[slotIdx] = varID
		lowerer.braun.declareVar(varID, irType)
	}

	kind := localBraunScalar
	if cls == classSlice {
		kind = localBraunSlice
	}

	repr := newLocalRepr(kind, local.Type)
	repr.irTypes = parts
	repr.braunVars = vars
	lowerer.locals[idx] = repr

	return nil
}

func (lowerer *funcLowerer) initMemoryParamLocal(idx int, typ *sema.Type, parts []Type) error {
	pPlan, err := planParamABI(typ, lowerer.layouts)
	if err != nil {
		return err
	}

	if pPlan.regAgg {
		repr := newLocalRepr(localStackSlot, typ)
		repr.irTypes = pPlan.irTypes
		repr.slotID = lowerer.fn.NewStackSlot(pPlan.abiInfo.Size, pPlan.abiInfo.Align)
		repr.isRegAgg = true
		repr.regAggABI = pPlan.abiInfo
		lowerer.locals[idx] = repr

		return nil
	}

	repr := newLocalRepr(localParamAddr, typ)
	repr.irTypes = parts
	lowerer.locals[idx] = repr

	return nil
}

func (lowerer *funcLowerer) bindEntryParams() error {
	entryBB := lowerer.fn.EntryBlock

	if lowerer.hasSRet {
		lowerer.sretVal = lowerer.fn.NewBlockParam(entryBB, TypePtr)
	}

	for localIdx := range lowerer.mirFn.ParamCount {
		err := lowerer.bindSingleEntryParam(entryBB, &lowerer.locals[localIdx])
		if err != nil {
			return err
		}
	}

	lowerer.braun.sealBlock(entryBB)

	return nil
}

func (lowerer *funcLowerer) bindSingleEntryParam(entryBB BlockID, repr *localRepr) error {
	switch repr.kind {
	case localVoid:
		return nil
	case localParamAddr:
		repr.paramAddr = lowerer.fn.NewBlockParam(entryBB, TypePtr)

		return nil
	case localStackSlot:
		paramVals := make([]ValueID, len(repr.irTypes))
		for slotIdx, irType := range repr.irTypes {
			paramVals[slotIdx] = lowerer.fn.NewBlockParam(entryBB, irType)
		}

		slotAddr := lowerer.emitStackAddr(entryBB, repr.slotID)
		if repr.isRegAgg {
			lowerer.storeEightbytesToAddr(entryBB, slotAddr, paramVals, repr.regAggABI)

			return nil
		}

		return lowerer.storeValueToAddr(entryBB, slotAddr, paramVals, repr.semaType)
	case localBraunScalar, localBraunSlice:
		for slotIdx, irType := range repr.irTypes {
			paramVal := lowerer.fn.NewBlockParam(entryBB, irType)
			lowerer.braun.writeVariable(repr.braunVars[slotIdx], entryBB, paramVal)
		}
	}

	return nil
}

func (lowerer *funcLowerer) lowerAllBlocks(order []mir.BlockID) error {
	predCount := computeMIRPredCounts(lowerer.mirFn, order)
	seenPreds := make(map[mir.BlockID]int, len(order))

	for _, mirBB := range order {
		irBB := lowerer.blockMap[mirBB]
		if seenPreds[mirBB] == predCount[mirBB] {
			lowerer.braun.sealBlock(irBB)
		}

		err := lowerer.lowerMIRBlock(&lowerer.mirFn.Blocks[mirBB], irBB)
		if err != nil {
			return err
		}

		for _, succ := range mirSuccessors(&lowerer.mirFn.Blocks[mirBB]) {
			if _, ok := lowerer.blockMap[succ]; !ok {
				continue
			}

			seenPreds[succ]++
			if seenPreds[succ] == predCount[succ] {
				lowerer.braun.sealBlock(lowerer.blockMap[succ])
			}
		}
	}

	return nil
}

func (lowerer *funcLowerer) lowerMIRBlock(mirBlock *mir.BasicBlock, irBB BlockID) error {
	for _, stmt := range mirBlock.Stmts {
		if stmt.Kind == mir.StmtNop {
			continue
		}

		err := lowerer.lowerAssignStmt(stmt, irBB)
		if err != nil {
			return err
		}
	}

	return lowerer.lowerTerminator(mirBlock.Term, irBB)
}

func (lowerer *funcLowerer) lowerAssignStmt(stmt mir.Stmt, irBB BlockID) error {
	handled, err := lowerer.tryLowerZeroMemoryAssign(stmt, irBB)
	if err != nil || handled {
		return err
	}

	vals, err := lowerer.lowerRvalue(stmt.Value, irBB)
	if err != nil {
		return err
	}

	return lowerer.writePlace(stmt.Dst, vals, irBB)
}

func (lowerer *funcLowerer) tryLowerZeroMemoryAssign(stmt mir.Stmt, irBB BlockID) (bool, error) {
	// Optimize zero-initialization directly onto memory destinations.
	if stmt.Value.Kind != mir.RvalueUse || stmt.Value.Operand.Kind != mir.OperandConstZero {
		return false, nil
	}

	dstType := stmt.Value.ResultType

	cls, _, err := classifyType(dstType, lowerer.layouts)
	if err != nil {
		return false, err
	}

	if cls != classMemory {
		return false, nil
	}

	addr, _, addrErr := lowerer.resolvePlaceAddress(stmt.Dst, irBB)
	if addrErr != nil {
		return false, addrErr
	}

	tLayout, layoutErr := layoutOf(lowerer.layouts, dstType)
	if layoutErr != nil {
		return false, layoutErr
	}

	lowerer.emitMemZero(irBB, addr, tLayout.Size)

	return true, nil
}

func (lowerer *funcLowerer) resolvePlaceAddress(place mir.Place, irBB BlockID) (ValueID, *sema.Type, error) {
	addr, currType, projs, err := lowerer.resolvePlaceBaseAddress(place, irBB)
	if err != nil {
		return NoValueID, nil, err
	}

	if addr == NoValueID && len(projs) == 0 {
		return NoValueID, currType, nil
	}

	for _, proj := range projs {
		addr, currType, err = lowerer.applyProjection(irBB, addr, currType, proj)
		if err != nil {
			return NoValueID, nil, err
		}
	}

	return addr, currType, nil
}

func (lowerer *funcLowerer) resolvePlaceBaseAddress(
	place mir.Place,
	irBB BlockID,
) (ValueID, *sema.Type, []mir.Projection, error) {
	if place.IsGlobal {
		global := lowerer.mirProg.Globals[place.Global]

		return lowerer.emitGlobalAddr(irBB, global.LinkName), global.Type, place.Projections, nil
	}

	repr := lowerer.locals[place.Local]

	switch repr.kind {
	case localStackSlot:
		return lowerer.emitStackAddr(irBB, repr.slotID), repr.semaType, place.Projections, nil
	case localParamAddr:
		return repr.paramAddr, repr.semaType, place.Projections, nil
	case localBraunScalar:
		return lowerer.resolveBraunScalarBase(place, repr, irBB)
	case localBraunSlice:
		return lowerer.resolveBraunSliceBase(place, repr, irBB)
	case localVoid:
		return NoValueID, repr.semaType, nil, nil
	}

	return NoValueID, repr.semaType, nil, nil
}

func (lowerer *funcLowerer) resolveBraunScalarBase(
	place mir.Place,
	repr localRepr,
	irBB BlockID,
) (ValueID, *sema.Type, []mir.Projection, error) {
	if len(place.Projections) == 0 || place.Projections[0].Kind != mir.ProjDeref {
		return NoValueID, nil, nil, fmt.Errorf("%w: address taken on non-stack local _%d", ErrInvariant, place.Local)
	}

	addr := lowerer.braun.readVariable(repr.braunVars[0], irBB)

	return addr, place.Projections[0].ResultType, place.Projections[1:], nil
}

func (lowerer *funcLowerer) resolveBraunSliceBase(
	place mir.Place,
	repr localRepr,
	irBB BlockID,
) (ValueID, *sema.Type, []mir.Projection, error) {
	if len(place.Projections) == 0 || place.Projections[0].Kind != mir.ProjIndex {
		return NoValueID, nil, nil, fmt.Errorf("%w: address taken on non-stack slice local _%d", ErrInvariant, place.Local)
	}

	slicePtr := lowerer.braun.readVariable(repr.braunVars[0], irBB)
	idxVal := lowerer.readLocalScalar(place.Projections[0].IndexLocal, irBB)

	elemAddr, err := lowerer.offsetByIndex(irBB, slicePtr, idxVal, repr.semaType.SliceElem)
	if err != nil {
		return NoValueID, nil, nil, err
	}

	return elemAddr, place.Projections[0].ResultType, place.Projections[1:], nil
}

func (lowerer *funcLowerer) applyProjection(
	irBB BlockID,
	addr ValueID,
	currType *sema.Type,
	proj mir.Projection,
) (ValueID, *sema.Type, error) {
	baseType := unwrapDistinct(currType)

	switch proj.Kind {
	case mir.ProjDeref:
		loadedPtr := lowerer.emitLoad(irBB, TypePtr, addr, 0)

		return loadedPtr, proj.ResultType, nil
	case mir.ProjField:
		return lowerer.applyFieldProjection(irBB, addr, baseType, proj)
	case mir.ProjEnumField:
		return lowerer.applyEnumFieldProjection(irBB, addr, baseType, proj)
	case mir.ProjIndex:
		return lowerer.applyIndexProjection(irBB, addr, baseType, proj)
	default:
		return NoValueID, nil, fmt.Errorf("%w: unknown projection kind %d", ErrUnsupportedMIR, proj.Kind)
	}
}

func (lowerer *funcLowerer) applyFieldProjection(
	irBB BlockID,
	addr ValueID,
	baseType *sema.Type,
	proj mir.Projection,
) (ValueID, *sema.Type, error) {
	tLayout, err := layoutOf(lowerer.layouts, baseType)
	if err != nil {
		return NoValueID, nil, err
	}

	fLayout, ok := tLayout.FieldByDeclIndex(proj.FieldIndex)
	if !ok {
		return NoValueID, nil, fmt.Errorf(
			"%w: field index %d not found on %s",
			ErrInvariant,
			proj.FieldIndex,
			baseType.String(),
		)
	}

	return lowerer.offsetByConst(irBB, addr, fLayout.Offset), proj.ResultType, nil
}

func (lowerer *funcLowerer) applyEnumFieldProjection(
	irBB BlockID,
	addr ValueID,
	baseType *sema.Type,
	proj mir.Projection,
) (ValueID, *sema.Type, error) {
	tLayout, err := layoutOf(lowerer.layouts, baseType)
	if err != nil {
		return NoValueID, nil, err
	}

	if int(proj.VariantTag) >= len(tLayout.Variants) {
		return NoValueID, nil, fmt.Errorf("%w: variant tag %d out of range", ErrInvariant, proj.VariantTag)
	}

	vLayout := tLayout.Variants[proj.VariantTag]

	fLayout, ok := findVariantField(vLayout, proj.FieldIndex)
	if !ok {
		return NoValueID, nil, fmt.Errorf("%w: variant field %d not found", ErrInvariant, proj.FieldIndex)
	}

	return lowerer.offsetByConst(irBB, addr, tLayout.PayloadOffset+fLayout.Offset), proj.ResultType, nil
}

func (lowerer *funcLowerer) applyIndexProjection(
	irBB BlockID,
	addr ValueID,
	baseType *sema.Type,
	proj mir.Projection,
) (ValueID, *sema.Type, error) {
	idxVal := lowerer.readLocalScalar(proj.IndexLocal, irBB)

	if baseType.IsSlice() {
		slicePtr := lowerer.emitLoad(irBB, TypePtr, addr, 0)
		elemAddr, err := lowerer.offsetByIndex(irBB, slicePtr, idxVal, baseType.SliceElem)

		return elemAddr, proj.ResultType, err
	}

	if baseType.IsArray() {
		elemAddr, err := lowerer.offsetByIndex(irBB, addr, idxVal, baseType.ArrayElem)

		return elemAddr, proj.ResultType, err
	}

	return NoValueID, nil, fmt.Errorf("%w: index projection on non-sequence %s", ErrInvariant, baseType.String())
}

func findVariantField(vLayout layout.VariantLayout, declIdx int) (layout.FieldLayout, bool) {
	for _, field := range vLayout.Fields {
		if field.DeclIndex == declIdx {
			return field, true
		}
	}

	var zero layout.FieldLayout

	return zero, false
}

func (lowerer *funcLowerer) offsetByConst(irBB BlockID, addr ValueID, offset uint64) ValueID {
	if offset == 0 {
		return addr
	}

	offVal := lowerer.emitConstInt(irBB, TypeI64, offset)

	return lowerer.emitBinOp(irBB, OpAdd, TypePtr, addr, offVal)
}

func (lowerer *funcLowerer) offsetByIndex(irBB BlockID, basePtr, idxVal ValueID, elemType *sema.Type) (ValueID, error) {
	elemLayout, err := layoutOf(lowerer.layouts, elemType)
	if err != nil {
		return NoValueID, err
	}

	stride, err := alignUp(elemLayout.Size, elemLayout.Align)
	if err != nil {
		return NoValueID, err
	}

	if stride == 0 {
		return basePtr, nil
	}

	byteOffset := idxVal

	if stride > 1 {
		strideVal := lowerer.emitConstInt(irBB, TypeI64, stride)
		byteOffset = lowerer.emitBinOp(irBB, OpMul, TypeI64, idxVal, strideVal)
	}

	return lowerer.emitBinOp(irBB, OpAdd, TypePtr, basePtr, byteOffset), nil
}

func (lowerer *funcLowerer) readLocalScalar(local mir.LocalID, irBB BlockID) ValueID {
	repr := lowerer.locals[local]
	if repr.kind == localStackSlot {
		addr := lowerer.emitStackAddr(irBB, repr.slotID)

		return lowerer.emitLoad(irBB, repr.irTypes[0], addr, 0)
	}

	return lowerer.braun.readVariable(repr.braunVars[0], irBB)
}

func (lowerer *funcLowerer) loadValueFromAddr(irBB BlockID, addr ValueID, typ *sema.Type) ([]ValueID, error) {
	cls, parts, err := classifyType(typ, lowerer.layouts)
	if err != nil {
		return nil, err
	}

	switch cls {
	case classVoid:
		return nil, nil
	case classScalar:
		return []ValueID{lowerer.emitLoad(irBB, parts[0], addr, 0)}, nil
	case classSlice:
		ptrVal := lowerer.emitLoad(irBB, parts[0], addr, 0)
		lenVal := lowerer.emitLoad(irBB, parts[1], addr, sliceLenOffset)

		return []ValueID{ptrVal, lenVal}, nil
	case classMemory:
		return []ValueID{addr}, nil
	default:
		return nil, fmt.Errorf("%w: unexpected value class", ErrInvariant)
	}
}

func (lowerer *funcLowerer) storeValueToAddr(irBB BlockID, dstAddr ValueID, vals []ValueID, typ *sema.Type) error {
	cls, _, err := classifyType(typ, lowerer.layouts)
	if err != nil {
		return err
	}

	switch cls {
	case classVoid:
		return nil
	case classScalar:
		if len(vals) != 1 {
			return fmt.Errorf("%w: store scalar expects 1 value, got %d", ErrInvariant, len(vals))
		}

		lowerer.emitStore(irBB, dstAddr, vals[0], 0)

		return nil
	case classSlice:
		if len(vals) != sliceSlotPair {
			return fmt.Errorf("%w: store slice expects 2 values, got %d", ErrInvariant, len(vals))
		}

		lowerer.emitStore(irBB, dstAddr, vals[0], 0)
		lowerer.emitStore(irBB, dstAddr, vals[1], sliceLenOffset)

		return nil
	case classMemory:
		return lowerer.storeMemoryToAddr(irBB, dstAddr, vals, typ)
	default:
		return fmt.Errorf("%w: unexpected value class", ErrInvariant)
	}
}

func (lowerer *funcLowerer) storeMemoryToAddr(irBB BlockID, dstAddr ValueID, vals []ValueID, typ *sema.Type) error {
	if len(vals) != 1 {
		return fmt.Errorf("%w: store memory expects 1 ptr, got %d", ErrInvariant, len(vals))
	}

	if dstAddr == vals[0] {
		return nil
	}

	tLayout, layoutErr := layoutOf(lowerer.layouts, typ)
	if layoutErr != nil {
		return layoutErr
	}

	if tLayout.Size > 0 {
		lowerer.emitMemCopy(irBB, dstAddr, vals[0], tLayout.Size)
	}

	return nil
}

func (lowerer *funcLowerer) writePlace(place mir.Place, vals []ValueID, irBB BlockID) error {
	if !place.IsGlobal && len(place.Projections) == 0 {
		repr := lowerer.locals[place.Local]
		switch repr.kind {
		case localVoid:
			return nil
		case localBraunScalar, localBraunSlice:
			return lowerer.writeVarSlice(repr.braunVars, vals, irBB, place.Local)
		case localStackSlot:
			addr := lowerer.emitStackAddr(irBB, repr.slotID)

			return lowerer.storeValueToAddr(irBB, addr, vals, repr.semaType)
		case localParamAddr:
			return lowerer.storeValueToAddr(irBB, repr.paramAddr, vals, repr.semaType)
		}
	}

	addr, targetType, err := lowerer.resolvePlaceAddress(place, irBB)
	if err != nil {
		return err
	}

	if addr == NoValueID {
		return nil
	}

	return lowerer.storeValueToAddr(irBB, addr, vals, targetType)
}

func (lowerer *funcLowerer) writeVarSlice(targetVars []uint32, vals []ValueID, irBB BlockID, local mir.LocalID) error {
	if len(vals) != len(targetVars) {
		return fmt.Errorf(
			"%w: place _%d value count mismatch (got %d, want %d)",
			ErrInvariant, local, len(vals), len(targetVars),
		)
	}

	for idx, varID := range targetVars {
		lowerer.braun.writeVariable(varID, irBB, vals[idx])
	}

	return nil
}

func (lowerer *funcLowerer) readPlace(place mir.Place, irBB BlockID) ([]ValueID, error) {
	if !place.IsGlobal && len(place.Projections) == 0 {
		repr := lowerer.locals[place.Local]
		switch repr.kind {
		case localVoid:
			return nil, nil
		case localBraunScalar, localBraunSlice:
			vals := make([]ValueID, len(repr.braunVars))
			for idx, varID := range repr.braunVars {
				vals[idx] = lowerer.braun.readVariable(varID, irBB)
			}

			return vals, nil
		case localStackSlot:
			addr := lowerer.emitStackAddr(irBB, repr.slotID)

			return lowerer.loadValueFromAddr(irBB, addr, repr.semaType)
		case localParamAddr:
			return []ValueID{repr.paramAddr}, nil
		}
	}

	addr, targetType, err := lowerer.resolvePlaceAddress(place, irBB)
	if err != nil {
		return nil, err
	}

	if addr == NoValueID {
		return nil, nil
	}

	return lowerer.loadValueFromAddr(irBB, addr, targetType)
}

func (lowerer *funcLowerer) lowerOperand(operand mir.Operand, irBB BlockID) ([]ValueID, error) {
	switch operand.Kind {
	case mir.OperandPlace:
		return lowerer.readPlace(operand.Place, irBB)
	case mir.OperandConstInt:
		irType := intKindToIRType(unwrapDistinct(operand.Type).IntKind)
		val := lowerer.emitConstInt(irBB, irType, operand.IntVal)

		return []ValueID{val}, nil
	case mir.OperandConstFloat:
		base := unwrapDistinct(operand.Type)
		if base.FloatKind == sema.Float32 {
			bits := uint64(math.Float32bits(float32(operand.FloatVal)))

			return []ValueID{lowerer.emitConstFloat(irBB, TypeF32, bits)}, nil
		}

		bits := math.Float64bits(operand.FloatVal)

		return []ValueID{lowerer.emitConstFloat(irBB, TypeF64, bits)}, nil
	case mir.OperandConstBool:
		var raw uint64
		if operand.BoolVal {
			raw = 1
		}

		return []ValueID{lowerer.emitConstInt(irBB, TypeI8, raw)}, nil
	case mir.OperandConstBytes:
		dataID := lowerer.mod.InternReadOnlyData(operand.Bytes)
		ptrVal := lowerer.emitDataAddr(irBB, dataID)
		lenVal := lowerer.emitConstInt(irBB, TypeI64, uint64(len(operand.Bytes)))

		return []ValueID{ptrVal, lenVal}, nil
	case mir.OperandFuncAddr:
		return []ValueID{lowerer.emitFuncAddr(irBB, FuncID(operand.FuncID))}, nil
	case mir.OperandConstZero:
		return lowerer.lowerZeroOperand(operand.Type, irBB)
	}

	return nil, fmt.Errorf("%w: operand kind %d", ErrUnsupportedMIR, operand.Kind)
}

func (lowerer *funcLowerer) lowerZeroOperand(typ *sema.Type, irBB BlockID) ([]ValueID, error) {
	cls, parts, err := classifyType(typ, lowerer.layouts)
	if err != nil {
		return nil, err
	}

	switch cls {
	case classVoid:
		return nil, nil
	case classScalar:
		if parts[0] == TypeF32 || parts[0] == TypeF64 {
			return []ValueID{lowerer.emitConstFloat(irBB, parts[0], 0)}, nil
		}

		return []ValueID{lowerer.emitConstInt(irBB, parts[0], 0)}, nil
	case classSlice:
		return []ValueID{
			lowerer.emitConstInt(irBB, parts[0], 0),
			lowerer.emitConstInt(irBB, parts[1], 0),
		}, nil
	case classMemory:
		tLayout, layoutErr := layoutOf(lowerer.layouts, typ)
		if layoutErr != nil {
			return nil, layoutErr
		}

		slotID := lowerer.fn.NewStackSlot(tLayout.Size, tLayout.Align)
		addr := lowerer.emitStackAddr(irBB, slotID)
		lowerer.emitMemZero(irBB, addr, tLayout.Size)

		return []ValueID{addr}, nil
	}

	return nil, nil
}

func reachableMIRBlocksRPO(mirFn *mir.Func) []mir.BlockID {
	visited := make([]bool, len(mirFn.Blocks))
	postOrder := make([]mir.BlockID, 0, len(mirFn.Blocks))

	var dfs func(blockID mir.BlockID)

	dfs = func(blockID mir.BlockID) {
		if int(blockID) >= len(mirFn.Blocks) || visited[blockID] {
			return
		}

		visited[blockID] = true

		for _, succ := range mirSuccessors(&mirFn.Blocks[blockID]) {
			dfs(succ)
		}

		postOrder = append(postOrder, blockID)
	}

	dfs(mirFn.EntryBlock)

	rpo := make([]mir.BlockID, len(postOrder))
	for idx := range postOrder {
		rpo[idx] = postOrder[len(postOrder)-1-idx]
	}

	return rpo
}

func computeMIRPredCounts(mirFn *mir.Func, order []mir.BlockID) map[mir.BlockID]int {
	inOrder := make(map[mir.BlockID]bool, len(order))
	for _, bb := range order {
		inOrder[bb] = true
	}

	counts := make(map[mir.BlockID]int, len(order))

	for _, bb := range order {
		for _, succ := range mirSuccessors(&mirFn.Blocks[bb]) {
			if inOrder[succ] {
				counts[succ]++
			}
		}
	}

	return counts
}

func mirSuccessors(block *mir.BasicBlock) []mir.BlockID {
	switch block.Term.Kind {
	case mir.TermGoto, mir.TermCall, mir.TermCallIndirect, mir.TermCallDyn, mir.TermCallBuiltin, mir.TermAssert:
		return []mir.BlockID{block.Term.Target}
	case mir.TermBranch:
		return []mir.BlockID{block.Term.TrueTarget, block.Term.FalseTarget}
	case mir.TermReturn, mir.TermUnreachable, mir.TermInvalid:
		return nil
	}

	return nil
}

func formatRodataSymbol(id DataID) string {
	return ".Lrodata_" + strconv.FormatUint(uint64(id), 10)
}
