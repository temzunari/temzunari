package mir

import (
	"fmt"
	"math"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/mono"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
)

func (builder *funcBuilder) lowerPlace(expr ast.Expr) (Place, *sema.Type, error) {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		return builder.lowerPlace(typed.Expr)
	case *ast.IdentExpr:
		return builder.lowerIdentPlace(typed)
	case *ast.SelectorExpr:
		return builder.lowerSelectorPlace(typed)
	case *ast.DerefExpr:
		return builder.lowerDerefPlace(typed)
	case *ast.IndexExpr:
		return builder.lowerIndexPlace(typed)
	default:
		return LocalPlace(0), nil, fmt.Errorf("%w: place %T", ErrUnsupportedNode, expr)
	}
}

func (builder *funcBuilder) resolveGlobalPlace(sym *sema.Symbol) (Place, *sema.Type, error) {
	gid, exists := builder.globalBySym[sym.ID]
	if !exists {
		return LocalPlace(0), nil, fmt.Errorf("%w: unknown global symbol `%s`", ErrInvariant, sym.Name)
	}

	return GlobalPlace(gid), builder.resolveType(sym.Type), nil
}

func (builder *funcBuilder) lowerIdentPlace(ident *ast.IdentExpr) (Place, *sema.Type, error) {
	sym, ok := builder.inst.Module.Info.Uses[ident]
	if !ok || sym == nil {
		return LocalPlace(0), nil, fmt.Errorf("%w: unresolved identifier `%s`", ErrInvariant, ident.Name)
	}

	if sym.IsGlobal {
		return builder.resolveGlobalPlace(sym)
	}

	localID, exists := builder.localBySym[sym.ID]
	if !exists {
		return LocalPlace(0), nil, fmt.Errorf("%w: unknown local symbol `%s`", ErrInvariant, sym.Name)
	}

	return LocalPlace(localID), builder.fn.Locals[localID].Type, nil
}

const maxSelectorProjs = 2

func (builder *funcBuilder) selectStructFieldPlace(
	basePlace Place,
	baseType *sema.Type,
	memberName string,
) (Place, *sema.Type, error) {
	projs := make([]Projection, 0, maxSelectorProjs)

	if baseType != nil && baseType.IsPointer() {
		baseType = baseType.PtrElem
		projs = append(projs, derefProj(baseType))
	}

	if baseType == nil || baseType.Kind != sema.TypeStruct || baseType.Struct == nil {
		return LocalPlace(0), nil, fmt.Errorf("%w: selector on non-struct type %v", ErrInvariant, baseType)
	}

	field, ok := baseType.Struct.Field(memberName)
	if !ok {
		return LocalPlace(0), nil, fmt.Errorf("%w: unknown field `%s`", ErrInvariant, memberName)
	}

	fieldType := builder.resolveType(field.Type)
	projs = append(projs, fieldProj(field.Index, fieldType))

	return appendPlaceProj(basePlace, projs...), fieldType, nil
}

func (builder *funcBuilder) lowerSelectorPlace(sel *ast.SelectorExpr) (Place, *sema.Type, error) {
	// Module-qualified global (e.g. `s.default_step`, `raw.bias`).
	if sym, ok := builder.inst.Module.Info.Uses[sel]; ok && sym != nil && sym.IsGlobal {
		return builder.resolveGlobalPlace(sym)
	}

	basePlace, baseType, err := builder.lowerPlace(sel.BaseExpr)
	if err != nil {
		return LocalPlace(0), nil, err
	}

	return builder.selectStructFieldPlace(basePlace, baseType, sel.Member.Name)
}

func (builder *funcBuilder) lowerDerefPlace(deref *ast.DerefExpr) (Place, *sema.Type, error) {
	ptrOp, err := builder.lowerExpr(deref.Target)
	if err != nil {
		return LocalPlace(0), nil, err
	}

	ptrType := ptrOp.Type
	if ptrType == nil || !ptrType.IsPointer() {
		return LocalPlace(0), nil, fmt.Errorf("%w: dereference of non-pointer type %v", ErrInvariant, ptrType)
	}

	basePlace := builder.operandToPlace(ptrOp, deref.Target.Span())
	elemType := builder.resolveType(ptrType.PtrElem)

	return appendPlaceProj(basePlace, derefProj(elemType)), elemType, nil
}

func (builder *funcBuilder) lowerIndexPlace(idxExpr *ast.IndexExpr) (Place, *sema.Type, error) {
	basePlace, baseType, err := builder.lowerPlace(idxExpr.Target)
	if err != nil {
		return LocalPlace(0), nil, err
	}

	idxOp, err := builder.lowerExpr(idxExpr.Index)
	if err != nil {
		return LocalPlace(0), nil, err
	}

	usizeType := builder.unit.Program.Types.Int(sema.USize)
	idxLocal := builder.newTemp(usizeType, idxExpr.Index.Span())
	builder.emitAssign(LocalPlace(idxLocal), useRvalue(idxOp, usizeType), idxExpr.Index.Span())
	idxPlaceOp := PlaceOperand(LocalPlace(idxLocal), usizeType)

	if builder.mode.ChecksEnabled() {
		lenOp := builder.emitSeqLenOp(PlaceOperand(basePlace, baseType), baseType, idxExpr.Span())
		boolType := builder.unit.Program.Types.Bool()
		inBoundsOp := builder.emitBinaryTemp(ast.BinaryLt, idxPlaceOp, lenOp, boolType, idxExpr.Span())
		builder.emitAssert(inBoundsOp, TrapIndexOutOfBounds, "slice index out of bounds", idxExpr.Span())
	}

	var elemType *sema.Type

	switch {
	case baseType.IsSlice():
		elemType = builder.resolveType(baseType.SliceElem)
	case baseType.IsArray():
		elemType = builder.resolveType(baseType.ArrayElem)
		builder.markAddrTaken(basePlace)
	default:
		return LocalPlace(0), nil, fmt.Errorf("%w: index place on non-sequence %v", ErrInvariant, baseType)
	}

	return appendPlaceProj(basePlace, indexProj(idxLocal, elemType)), elemType, nil
}

func (builder *funcBuilder) lowerExpr(expr ast.Expr) (Operand, error) {
	if op, handled, err := builder.lowerPrimaryExpr(expr); handled {
		return op, err
	}

	return builder.lowerCompoundExpr(expr)
}

func (builder *funcBuilder) lowerPrimaryExpr(expr ast.Expr) (Operand, bool, error) {
	switch typed := expr.(type) {
	case *ast.ParenExpr:
		res, err := builder.lowerExpr(typed.Expr)

		return res, true, err
	case *ast.BoolLit:
		return BoolOperand(typed.Value, builder.unit.Program.Types.Bool()), true, nil
	case *ast.ByteLit:
		return IntOperand(uint64(typed.Value), builder.unit.Program.Types.Byte()), true, nil
	case *ast.IntLit:
		res, err := builder.lowerIntLit(typed)

		return res, true, err
	case *ast.FloatLit:
		res, err := builder.lowerFloatLit(typed)

		return res, true, err
	case *ast.StringLit:
		return BytesOperand(append([]byte(nil), typed.Value...), builder.unit.Program.Types.ConstBytes()), true, nil
	case *ast.IdentExpr:
		res, err := builder.lowerIdentExpr(typed)

		return res, true, err
	default:
		return emptyOperand(), false, nil
	}
}

func (builder *funcBuilder) lowerIdentExpr(ident *ast.IdentExpr) (Operand, error) {
	if instID, isFnVal := builder.inst.FuncValues[ident]; isFnVal {
		fnID := builder.instToFuncID[instID]

		return FuncAddrOperand(fnID, builder.exprType(ident)), nil
	}

	if variant, isEnum := builder.inst.Module.Info.EnumValues[ident]; isEnum && variant != nil {
		return builder.emitUnitEnumValue(variant, builder.exprType(ident), ident.Span()), nil
	}

	place, typ, err := builder.lowerIdentPlace(ident)
	if err != nil {
		return emptyOperand(), err
	}

	return PlaceOperand(place, typ), nil
}

func (builder *funcBuilder) lowerCompoundExpr(expr ast.Expr) (Operand, error) {
	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		return builder.lowerSelectorExpr(typed)
	case *ast.DerefExpr:
		return builder.lowerDerefExpr(typed)
	case *ast.BinaryExpr:
		return builder.lowerBinaryExpr(typed)
	case *ast.UnaryExpr:
		return builder.lowerUnaryExpr(typed)
	case *ast.CallExpr:
		return builder.lowerValueCall(typed)
	case *ast.IndexExpr:
		return builder.lowerIndexExpr(typed)
	default:
		return builder.lowerExtendedCompoundExpr(expr)
	}
}

func (builder *funcBuilder) lowerExtendedCompoundExpr(expr ast.Expr) (Operand, error) {
	switch typed := expr.(type) {
	case *ast.SliceExpr:
		return builder.lowerSliceExpr(typed)
	case *ast.ArrayLitExpr:
		return builder.lowerArrayLitExpr(typed)
	case *ast.FuncLitExpr:
		return builder.lowerFuncLitExpr(typed)
	case *ast.SwitchExpr:
		return builder.lowerSwitchExpr(typed)
	case *ast.TryExpr:
		return builder.lowerTryExpr(typed)
	default:
		return emptyOperand(), fmt.Errorf("%w: expression %T in `%s`", ErrUnsupportedNode, expr, builder.inst.DisplayName)
	}
}

func (builder *funcBuilder) lowerIntLit(lit *ast.IntLit) (Operand, error) {
	kind := sema.IntKindFromSuffix(lit.Suffix)
	if kind == sema.IntInvalid {
		return emptyOperand(), fmt.Errorf("%w: invalid integer literal suffix", ErrInvariant)
	}

	return IntOperand(lit.Value, builder.unit.Program.Types.Int(kind)), nil
}

func (builder *funcBuilder) lowerFloatLit(lit *ast.FloatLit) (Operand, error) {
	kind := sema.FloatKindFromSuffix(lit.Suffix)
	if kind == sema.FloatInvalid {
		return emptyOperand(), fmt.Errorf("%w: invalid float literal suffix", ErrInvariant)
	}

	return FloatOperand(lit.Value, builder.unit.Program.Types.Float(kind)), nil
}

func (builder *funcBuilder) emitUnitEnumValue(
	variant *sema.VariantInfo,
	enumType *sema.Type,
	span source.Span,
) Operand {
	dst := builder.newTemp(enumType, span)
	builder.emitAssign(LocalPlace(dst), enumRvalue(variant.Tag, nil, enumType), span)

	return PlaceOperand(LocalPlace(dst), enumType)
}

func (builder *funcBuilder) lowerSpecialSelectorExpr(sel *ast.SelectorExpr) (Operand, bool, error) {
	// Function value reference (e.g. `mod.func_name`).
	if instID, isFnVal := builder.inst.FuncValues[sel]; isFnVal {
		fnID := builder.instToFuncID[instID]

		return FuncAddrOperand(fnID, builder.exprType(sel)), true, nil
	}

	// Unit enum variant (e.g. `Ordering.Less`, `option.Option.None`, `builtin.Arch.X86_64`).
	if variant, isEnum := builder.inst.Module.Info.EnumValues[sel]; isEnum && variant != nil {
		return builder.emitUnitEnumValue(variant, builder.exprType(sel), sel.Span()), true, nil
	}

	// Module-qualified global or builtin.target.
	sym, ok := builder.inst.Module.Info.Uses[sel]
	if !ok || sym == nil {
		return emptyOperand(), false, nil
	}

	if sym.Module == sema.BuiltinModuleID && sym.Name == "target" {
		return builder.emitBuiltinTarget(builder.exprType(sel), sel.Span()), true, nil
	}

	if !sym.IsGlobal {
		return emptyOperand(), false, nil
	}

	globalPlace, typ, err := builder.resolveGlobalPlace(sym)
	if err != nil {
		return emptyOperand(), true, err
	}

	dst := builder.newTemp(typ, sel.Span())
	builder.emitAssign(LocalPlace(dst), useRvalue(PlaceOperand(globalPlace, typ), typ), sel.Span())

	return PlaceOperand(LocalPlace(dst), typ), true, nil
}

func (builder *funcBuilder) lowerSelectorExpr(sel *ast.SelectorExpr) (Operand, error) {
	if specialOp, handled, err := builder.lowerSpecialSelectorExpr(sel); handled {
		return specialOp, err
	}

	baseOp, err := builder.lowerExpr(sel.BaseExpr)
	if err != nil {
		return emptyOperand(), err
	}

	basePlace := builder.operandToPlace(baseOp, sel.BaseExpr.Span())

	fieldPlace, fieldType, err := builder.selectStructFieldPlace(basePlace, baseOp.Type, sel.Member.Name)
	if err != nil {
		return emptyOperand(), err
	}

	dst := builder.newTemp(fieldType, sel.Span())
	builder.emitAssign(LocalPlace(dst), useRvalue(PlaceOperand(fieldPlace, fieldType), fieldType), sel.Span())

	return PlaceOperand(LocalPlace(dst), fieldType), nil
}

func (builder *funcBuilder) emitBuiltinTarget(targetType *sema.Type, span source.Span) Operand {
	archField := targetType.Struct.Fields[0]
	archOp := builder.emitUnitEnumValue(archField.Type.Enum.Variants[0], archField.Type, span)

	dst := builder.newTemp(targetType, span)
	builder.emitAssign(LocalPlace(dst), structRvalue([]Operand{archOp}, targetType), span)

	return PlaceOperand(LocalPlace(dst), targetType)
}

func (builder *funcBuilder) lowerDerefExpr(deref *ast.DerefExpr) (Operand, error) {
	place, elemType, err := builder.lowerDerefPlace(deref)
	if err != nil {
		return emptyOperand(), err
	}

	dst := builder.newTemp(elemType, deref.Span())
	builder.emitAssign(LocalPlace(dst), useRvalue(PlaceOperand(place, elemType), elemType), deref.Span())

	return PlaceOperand(LocalPlace(dst), elemType), nil
}

func (builder *funcBuilder) lowerBinaryExpr(expr *ast.BinaryExpr) (Operand, error) {
	if expr.Op == ast.BinaryAnd || expr.Op == ast.BinaryOr {
		return builder.lowerShortCircuit(expr)
	}

	if traitCall, hasTraitOp := builder.inst.TraitOps[expr]; hasTraitOp {
		return builder.lowerTraitBinaryExpr(expr, traitCall)
	}

	lhs, err := builder.lowerExpr(expr.Left)
	if err != nil {
		return emptyOperand(), err
	}

	rhs, err := builder.lowerExpr(expr.Right)
	if err != nil {
		return emptyOperand(), err
	}

	resType := builder.exprType(expr)

	return builder.emitCheckedBinaryOp(expr.Op, lhs, rhs, resType, expr.Span())
}

const (
	int8MinBits  = 0x80
	int16MinBits = 0x8000
	int32MinBits = 0x80000000
	int64SignBit = 63
)

func (builder *funcBuilder) emitEnumEqOp(
	binOp ast.BinaryOp,
	lhs, rhs Operand,
	resType *sema.Type,
	span source.Span,
) Operand {
	u16Type := builder.unit.Program.Types.Int(sema.UInt16)
	lhsTag := builder.newTemp(u16Type, span)
	rhsTag := builder.newTemp(u16Type, span)
	builder.emitAssign(LocalPlace(lhsTag), enumTagRvalue(lhs, u16Type), span)
	builder.emitAssign(LocalPlace(rhsTag), enumTagRvalue(rhs, u16Type), span)

	lhsTagOp := PlaceOperand(LocalPlace(lhsTag), u16Type)
	rhsTagOp := PlaceOperand(LocalPlace(rhsTag), u16Type)

	return builder.emitBinaryTemp(binOp, lhsTagOp, rhsTagOp, resType, span)
}

func isEnumEqualityOp(binOp ast.BinaryOp, lhsType *sema.Type) bool {
	return (binOp == ast.BinaryEq || binOp == ast.BinaryNe) && lhsType != nil && lhsType.IsEnum()
}

func isIntDivRemOp(binOp ast.BinaryOp, lhsType *sema.Type) bool {
	return (binOp == ast.BinaryDiv || binOp == ast.BinaryRem) && lhsType != nil && lhsType.IsInt()
}

func (builder *funcBuilder) emitCheckedBinaryOp(
	binOp ast.BinaryOp,
	lhs, rhs Operand,
	resType *sema.Type,
	span source.Span,
) (Operand, error) {
	// For enum equality (e.g. `Ordering.Equal == Ordering.Equal` where all variants are unit).
	if isEnumEqualityOp(binOp, lhs.Type) {
		return builder.emitEnumEqOp(binOp, lhs, rhs, resType, span), nil
	}

	if builder.mode.ChecksEnabled() && isIntDivRemOp(binOp, lhs.Type) {
		builder.emitDivSafetyChecks(lhs, rhs, span)
	}

	dst := builder.newTemp(resType, span)
	checked := builder.mode.ChecksEnabled() && isCheckedArithOp(binOp) && resType != nil && resType.IsInt()
	builder.emitAssign(LocalPlace(dst), binaryRvalue(binOp, lhs, rhs, resType, checked), span)

	return PlaceOperand(LocalPlace(dst), resType), nil
}

func (builder *funcBuilder) emitDivSafetyChecks(lhs, rhs Operand, span source.Span) {
	boolType := builder.unit.Program.Types.Bool()
	intType := rhs.Type

	nonZeroOp := builder.emitBinaryTemp(ast.BinaryNe, rhs, IntOperand(0, intType), boolType, span)
	builder.emitAssert(nonZeroOp, TrapDivByZero, "division by zero", span)

	if intType.IsSignedInt() {
		minBits := signedMinBits(intType.IntKind)
		negOneBits := ^uint64(0)

		isMinOp := builder.emitBinaryTemp(ast.BinaryEq, lhs, IntOperand(minBits, intType), boolType, span)

		checkNegOneBB := builder.newBlock()
		okBB := builder.newBlock()
		builder.emitBranch(isMinOp, checkNegOneBB, okBB, span)

		builder.curBlock = checkNegOneBB
		notNegOneOp := builder.emitBinaryTemp(ast.BinaryNe, rhs, IntOperand(negOneBits, intType), boolType, span)
		builder.emitAssert(notNegOneOp, TrapIntOverflow, "integer overflow in division", span)
		builder.emitGoto(okBB, span)

		builder.curBlock = okBB
	}
}

func signedMinBits(kind sema.IntKind) uint64 {
	switch kind {
	case sema.Int8:
		return uint64(uint8(int8MinBits))
	case sema.Int16:
		return uint64(uint16(int16MinBits))
	case sema.Int32:
		return uint64(uint32(int32MinBits))
	case sema.IntInvalid, sema.Int64, sema.ISize,
		sema.UInt8, sema.UInt16, sema.UInt32, sema.UInt64, sema.USize:
		return uint64(1) << int64SignBit
	}

	return uint64(1) << int64SignBit
}

func signedMaxBits(kind sema.IntKind) uint64 {
	switch kind {
	case sema.Int8:
		return math.MaxInt8
	case sema.Int16:
		return math.MaxInt16
	case sema.Int32:
		return math.MaxInt32
	case sema.IntInvalid, sema.Int64, sema.ISize,
		sema.UInt8, sema.UInt16, sema.UInt32, sema.UInt64, sema.USize:
		return math.MaxInt64
	}

	return math.MaxInt64
}

func unsignedMaxBits(kind sema.IntKind) uint64 {
	switch kind {
	case sema.UInt8:
		return math.MaxUint8
	case sema.UInt16:
		return math.MaxUint16
	case sema.UInt32:
		return math.MaxUint32
	case sema.IntInvalid, sema.Int8, sema.Int16, sema.Int32, sema.Int64, sema.ISize,
		sema.UInt64, sema.USize:
		return math.MaxUint64
	}

	return math.MaxUint64
}

func (builder *funcBuilder) lowerBuiltinTraitBinaryOp(
	expr *ast.BinaryExpr,
	builtinID sema.BuiltinID,
	lhs, rhs Operand,
) (Operand, bool) {
	boolType := builder.unit.Program.Types.Bool()

	if builtinID == sema.BuiltinPrimEq {
		cmpOp := ast.BinaryEq
		if expr.Op == ast.BinaryNe {
			cmpOp = ast.BinaryNe
		}

		return builder.emitBinaryTemp(cmpOp, lhs, rhs, boolType, expr.Span()), true
	}

	if builtinID == sema.BuiltinPrimCompare {
		return builder.emitBinaryTemp(expr.Op, lhs, rhs, boolType, expr.Span()), true
	}

	return emptyOperand(), false
}

func (builder *funcBuilder) lowerOrderingTraitResult(
	binOp ast.BinaryOp,
	retOp Operand,
	span source.Span,
) (Operand, error) {
	// Ordering trait (`compare`): Ordering.Less=0, Ordering.Equal=1, Ordering.Greater=2.
	boolType := builder.unit.Program.Types.Bool()
	u16Type := builder.unit.Program.Types.Int(sema.UInt16)
	tagLocal := builder.newTemp(u16Type, span)
	builder.emitAssign(LocalPlace(tagLocal), enumTagRvalue(retOp, u16Type), span)
	tagOp := PlaceOperand(LocalPlace(tagLocal), u16Type)

	lessOp := IntOperand(uint64(orderingTagLess), u16Type)
	greaterOp := IntOperand(uint64(orderingTagGreater), u16Type)

	switch binOp {
	case ast.BinaryLt:
		return builder.emitBinaryTemp(ast.BinaryEq, tagOp, lessOp, boolType, span), nil
	case ast.BinaryLe:
		return builder.emitBinaryTemp(ast.BinaryNe, tagOp, greaterOp, boolType, span), nil
	case ast.BinaryGt:
		return builder.emitBinaryTemp(ast.BinaryEq, tagOp, greaterOp, boolType, span), nil
	case ast.BinaryGe:
		return builder.emitBinaryTemp(ast.BinaryNe, tagOp, lessOp, boolType, span), nil
	case ast.BinaryInvalid, ast.BinaryOr, ast.BinaryAnd, ast.BinaryEq, ast.BinaryNe,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr,
		ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv, ast.BinaryRem:
		return emptyOperand(), fmt.Errorf("%w: unexpected trait op %v", ErrInvariant, binOp)
	}

	return emptyOperand(), fmt.Errorf("%w: unexpected trait op %v", ErrInvariant, binOp)
}

func (builder *funcBuilder) lowerTraitBinaryExpr(expr *ast.BinaryExpr, resolved mono.ResolvedCall) (Operand, error) {
	lhs, err := builder.lowerExpr(expr.Left)
	if err != nil {
		return emptyOperand(), err
	}

	rhs, err := builder.lowerExpr(expr.Right)
	if err != nil {
		return emptyOperand(), err
	}

	if resolved.Kind == sema.CallBuiltin {
		if op, handled := builder.lowerBuiltinTraitBinaryOp(expr, resolved.Builtin, lhs, rhs); handled {
			return op, nil
		}
	}

	calleeID, ok := builder.instToFuncID[resolved.Callee]
	if !ok {
		return emptyOperand(), fmt.Errorf("%w: unknown trait op callee", ErrInvariant)
	}

	calleeFn := builder.unit.Instances[resolved.Callee]
	retType := calleeFn.ReturnType
	retLocal := builder.newTemp(retType, expr.Span())

	nextBB := builder.newBlock()
	term := newBaseTerm(TermCall, expr.Span())
	term.Target = nextBB
	term.Callee = calleeID
	term.Args = []Operand{lhs, rhs}
	term.HasDst = true
	term.Dst = LocalPlace(retLocal)
	builder.setTerm(term)
	builder.curBlock = nextBB

	retOp := PlaceOperand(LocalPlace(retLocal), retType)

	// Equality trait (`eq`): return bool or `!bool` for `!=`.
	if expr.Op == ast.BinaryEq {
		return retOp, nil
	}

	if expr.Op == ast.BinaryNe {
		boolType := builder.unit.Program.Types.Bool()
		notLocal := builder.newTemp(boolType, expr.Span())
		builder.emitAssign(LocalPlace(notLocal), unaryRvalue(ast.UnaryNot, retOp, boolType, false), expr.Span())

		return PlaceOperand(LocalPlace(notLocal), boolType), nil
	}

	return builder.lowerOrderingTraitResult(expr.Op, retOp, expr.Span())
}

func isCheckedArithOp(op ast.BinaryOp) bool {
	return op == ast.BinaryAdd || op == ast.BinarySub || op == ast.BinaryMul
}

func (builder *funcBuilder) lowerShortCircuit(expr *ast.BinaryExpr) (Operand, error) {
	boolType := builder.unit.Program.Types.Bool()
	resLocal := builder.newTemp(boolType, expr.Span())

	lhs, err := builder.lowerExpr(expr.Left)
	if err != nil {
		return emptyOperand(), err
	}

	rhsBB := builder.newBlock()
	shortBB := builder.newBlock()
	joinBB := builder.newBlock()

	if expr.Op == ast.BinaryAnd {
		builder.emitBranch(lhs, rhsBB, shortBB, expr.Left.Span())
	} else {
		builder.emitBranch(lhs, shortBB, rhsBB, expr.Left.Span())
	}

	builder.curBlock = shortBB
	shortVal := expr.Op == ast.BinaryOr
	builder.emitAssign(LocalPlace(resLocal), useRvalue(BoolOperand(shortVal, boolType), boolType), expr.Span())
	builder.emitGoto(joinBB, expr.Span())

	builder.curBlock = rhsBB

	rhs, err := builder.lowerExpr(expr.Right)
	if err != nil {
		return emptyOperand(), err
	}

	builder.emitAssign(LocalPlace(resLocal), useRvalue(rhs, boolType), expr.Right.Span())
	builder.emitGoto(joinBB, expr.Right.Span())

	builder.curBlock = joinBB

	return PlaceOperand(LocalPlace(resLocal), boolType), nil
}

func (builder *funcBuilder) lowerUnaryExpr(expr *ast.UnaryExpr) (Operand, error) {
	if negVal, isNegLit := builder.inst.Module.Info.NegIntLits[expr]; isNegLit {
		return IntOperand(signedInt64ToBits(negVal), builder.exprType(expr)), nil
	}

	if expr.Op == ast.UnaryAddr {
		place, _, err := builder.materializePlace(expr.Operand)
		if err != nil {
			return emptyOperand(), err
		}

		builder.markAddrTaken(place)

		resType := builder.exprType(expr)
		dst := builder.newTemp(resType, expr.Span())
		builder.emitAssign(LocalPlace(dst), addrOfRvalue(place, resType), expr.Span())

		return PlaceOperand(LocalPlace(dst), resType), nil
	}

	operand, err := builder.lowerExpr(expr.Operand)
	if err != nil {
		return emptyOperand(), err
	}

	if expr.Op == ast.UnaryPlus {
		return operand, nil
	}

	resType := builder.exprType(expr)
	checked := builder.mode.ChecksEnabled() && expr.Op == ast.UnaryNeg && resType.IsInt()
	dst := builder.newTemp(resType, expr.Span())
	builder.emitAssign(LocalPlace(dst), unaryRvalue(expr.Op, operand, resType, checked), expr.Span())

	return PlaceOperand(LocalPlace(dst), resType), nil
}

func (builder *funcBuilder) lowerIndexExpr(expr *ast.IndexExpr) (Operand, error) {
	baseType := builder.exprType(expr.Target)
	if baseType != nil && baseType.IsArray() {
		return builder.lowerArrayIndexExpr(expr, baseType)
	}

	return builder.lowerSliceIndexExpr(expr)
}

func (builder *funcBuilder) lowerArrayIndexExpr(expr *ast.IndexExpr, baseType *sema.Type) (Operand, error) {
	place, _, err := builder.materializePlace(expr.Target)
	if err != nil {
		return emptyOperand(), err
	}

	builder.markAddrTaken(place)

	idxOp, err := builder.lowerExpr(expr.Index)
	if err != nil {
		return emptyOperand(), err
	}

	usizeType := builder.unit.Program.Types.Int(sema.USize)
	idxLocal := builder.newTemp(usizeType, expr.Index.Span())
	builder.emitAssign(LocalPlace(idxLocal), useRvalue(idxOp, usizeType), expr.Index.Span())
	idxPlaceOp := PlaceOperand(LocalPlace(idxLocal), usizeType)

	if builder.mode.ChecksEnabled() {
		boolType := builder.unit.Program.Types.Bool()
		lenOp := IntOperand(baseType.ArrayLen, usizeType)
		inBoundsOp := builder.emitBinaryTemp(ast.BinaryLt, idxPlaceOp, lenOp, boolType, expr.Span())
		builder.emitAssert(inBoundsOp, TrapIndexOutOfBounds, "array index out of bounds", expr.Span())
	}

	elemType := builder.exprType(expr)
	elemPlace := appendPlaceProj(place, indexProj(idxLocal, elemType))
	dst := builder.newTemp(elemType, expr.Span())
	builder.emitAssign(LocalPlace(dst), useRvalue(PlaceOperand(elemPlace, elemType), elemType), expr.Span())

	return PlaceOperand(LocalPlace(dst), elemType), nil
}

func (builder *funcBuilder) lowerSliceIndexExpr(expr *ast.IndexExpr) (Operand, error) {
	baseOp, err := builder.lowerExpr(expr.Target)
	if err != nil {
		return emptyOperand(), err
	}

	idxOp, err := builder.lowerExpr(expr.Index)
	if err != nil {
		return emptyOperand(), err
	}

	if builder.mode.ChecksEnabled() {
		lenOp := builder.emitSliceLenTemp(baseOp, expr.Span())
		boolType := builder.unit.Program.Types.Bool()
		inBoundsOp := builder.emitBinaryTemp(ast.BinaryLt, idxOp, lenOp, boolType, expr.Span())
		builder.emitAssert(inBoundsOp, TrapIndexOutOfBounds, "slice index out of bounds", expr.Span())
	}

	elemType := builder.exprType(expr)
	dst := builder.newTemp(elemType, expr.Span())
	builder.emitAssign(LocalPlace(dst), sliceIndexRvalue(baseOp, idxOp, elemType), expr.Span())

	return PlaceOperand(LocalPlace(dst), elemType), nil
}

func (builder *funcBuilder) lowerSliceTarget(expr *ast.SliceExpr) (Operand, Operand, error) {
	targetType := builder.exprType(expr.Target)
	if targetType != nil && targetType.IsArray() {
		place, _, err := builder.materializePlace(expr.Target)
		if err != nil {
			return emptyOperand(), emptyOperand(), err
		}

		builder.markAddrTaken(place)

		ptrType := builder.unit.Program.Types.Pointer(targetType, false)
		addrLocal := builder.newTemp(ptrType, expr.Target.Span())
		builder.emitAssign(LocalPlace(addrLocal), addrOfRvalue(place, ptrType), expr.Target.Span())

		baseOp := PlaceOperand(LocalPlace(addrLocal), ptrType)
		lenOp := IntOperand(targetType.ArrayLen, builder.unit.Program.Types.Int(sema.USize))

		return baseOp, lenOp, nil
	}

	baseOp, err := builder.lowerExpr(expr.Target)
	if err != nil {
		return emptyOperand(), emptyOperand(), err
	}

	lenOp := builder.emitSliceLenTemp(baseOp, expr.Span())

	return baseOp, lenOp, nil
}

func (builder *funcBuilder) lowerSliceExpr(expr *ast.SliceExpr) (Operand, error) {
	baseOp, lenOp, err := builder.lowerSliceTarget(expr)
	if err != nil {
		return emptyOperand(), err
	}

	lowOp, highOp, err := builder.lowerSliceBounds(expr, lenOp)
	if err != nil {
		return emptyOperand(), err
	}

	if builder.mode.ChecksEnabled() {
		builder.emitSubsliceBoundsAsserts(lowOp, highOp, lenOp, expr.Span())
	}

	resType := builder.exprType(expr)
	dst := builder.newTemp(resType, expr.Span())
	builder.emitAssign(LocalPlace(dst), subsliceRvalue(baseOp, lowOp, highOp, resType), expr.Span())

	return PlaceOperand(LocalPlace(dst), resType), nil
}

func (builder *funcBuilder) emitSeqLenOp(baseOp Operand, baseType *sema.Type, span source.Span) Operand {
	if baseType != nil && baseType.IsArray() {
		return IntOperand(baseType.ArrayLen, builder.unit.Program.Types.Int(sema.USize))
	}

	return builder.emitSliceLenTemp(baseOp, span)
}

func (builder *funcBuilder) emitSliceLenTemp(baseOp Operand, span source.Span) Operand {
	usizeType := builder.unit.Program.Types.Int(sema.USize)
	lenLocal := builder.newTemp(usizeType, span)
	builder.emitAssign(LocalPlace(lenLocal), sliceLenRvalue(baseOp, usizeType), span)

	return PlaceOperand(LocalPlace(lenLocal), usizeType)
}

func (builder *funcBuilder) lowerSliceBounds(expr *ast.SliceExpr, lenOp Operand) (Operand, Operand, error) {
	usizeType := builder.unit.Program.Types.Int(sema.USize)

	lowOp := IntOperand(0, usizeType)

	if expr.Low != nil {
		var err error

		lowOp, err = builder.lowerExpr(expr.Low)
		if err != nil {
			return emptyOperand(), emptyOperand(), err
		}
	}

	highOp := lenOp

	if expr.High != nil {
		var err error

		highOp, err = builder.lowerExpr(expr.High)
		if err != nil {
			return emptyOperand(), emptyOperand(), err
		}
	}

	return lowOp, highOp, nil
}

func (builder *funcBuilder) emitSubsliceBoundsAsserts(lowOp, highOp, lenOp Operand, span source.Span) {
	boolType := builder.unit.Program.Types.Bool()

	lowLeHigh := builder.newTemp(boolType, span)
	builder.emitAssign(LocalPlace(lowLeHigh), binaryRvalue(ast.BinaryLe, lowOp, highOp, boolType, false), span)
	builder.emitAssert(
		PlaceOperand(LocalPlace(lowLeHigh), boolType),
		TrapIndexOutOfBounds,
		"slice low bound exceeds high bound",
		span,
	)

	highLeLen := builder.newTemp(boolType, span)
	builder.emitAssign(LocalPlace(highLeLen), binaryRvalue(ast.BinaryLe, highOp, lenOp, boolType, false), span)
	builder.emitAssert(
		PlaceOperand(LocalPlace(highLeLen), boolType),
		TrapIndexOutOfBounds,
		"slice high bound exceeds length",
		span,
	)
}

func (builder *funcBuilder) lowerArrayLitExpr(expr *ast.ArrayLitExpr) (Operand, error) {
	arrType := builder.exprType(expr)
	elems := make([]Operand, len(expr.Elems))

	for idx, elemExpr := range expr.Elems {
		op, err := builder.lowerExpr(elemExpr)
		if err != nil {
			return emptyOperand(), err
		}

		elems[idx] = op
	}

	dst := builder.newTemp(arrType, expr.Span())
	builder.emitAssign(LocalPlace(dst), arrayRvalue(elems, arrType), expr.Span())

	return PlaceOperand(LocalPlace(dst), arrType), nil
}

func (builder *funcBuilder) lowerVoidCall(call *ast.CallExpr) error {
	_, err := builder.lowerCall(call, false)

	return err
}

func (builder *funcBuilder) lowerValueCall(call *ast.CallExpr) (Operand, error) {
	return builder.lowerCall(call, true)
}

func (builder *funcBuilder) lowerCall(call *ast.CallExpr, wantValue bool) (Operand, error) {
	resolved, ok := builder.inst.Calls[call]
	if !ok {
		return emptyOperand(), fmt.Errorf("%w: missing monomorphized call info", ErrInvariant)
	}

	switch resolved.Kind {
	case sema.CallStructCtor:
		return builder.lowerStructCtor(call, resolved)
	case sema.CallEnumCtor:
		return builder.lowerEnumCtor(call, resolved)
	case sema.CallIntCast, sema.CallDistinctCast:
		kind := CastIntWiden
		if resolved.Kind == sema.CallDistinctCast {
			kind = CastDistinct
		}

		return builder.lowerCastCall(call, resolved, kind)
	case sema.CallFunc:
		return builder.lowerFuncCall(call, resolved, wantValue)
	case sema.CallIndirect:
		return builder.lowerIndirectCall(call, resolved, wantValue)
	case sema.CallBuiltin:
		return builder.lowerBuiltinCall(call, resolved, wantValue)
	case sema.CallTraitMethod, sema.CallInvalid:
		return emptyOperand(), fmt.Errorf("%w: invalid or unresolved call kind %d", ErrInvariant, resolved.Kind)
	}

	return emptyOperand(), fmt.Errorf("%w: unknown call kind %d", ErrInvariant, resolved.Kind)
}

func (builder *funcBuilder) lowerStructCtor(call *ast.CallExpr, resolved mono.ResolvedCall) (Operand, error) {
	args, err := builder.lowerCallArgs(call.Args)
	if err != nil {
		return emptyOperand(), err
	}

	structType := resolved.TargetType
	if structType == nil {
		structType = builder.exprType(call)
	}

	dst := builder.newTemp(structType, call.Span())
	builder.emitAssign(LocalPlace(dst), structRvalue(args, structType), call.Span())

	return PlaceOperand(LocalPlace(dst), structType), nil
}

func (builder *funcBuilder) lowerEnumCtor(call *ast.CallExpr, resolved mono.ResolvedCall) (Operand, error) {
	args, err := builder.lowerCallArgs(call.Args)
	if err != nil {
		return emptyOperand(), err
	}

	enumType := resolved.TargetType
	if enumType == nil {
		enumType = builder.exprType(call)
	}

	var tag uint16
	if resolved.EnumVariant != nil {
		tag = resolved.EnumVariant.Tag
	}

	dst := builder.newTemp(enumType, call.Span())
	builder.emitAssign(LocalPlace(dst), enumRvalue(tag, args, enumType), call.Span())

	return PlaceOperand(LocalPlace(dst), enumType), nil
}

func (builder *funcBuilder) lowerCastCall(
	call *ast.CallExpr,
	resolved mono.ResolvedCall,
	kind CastKind,
) (Operand, error) {
	if len(call.Args) != 1 {
		return emptyOperand(), fmt.Errorf("%w: cast expects 1 argument", ErrInvariant)
	}

	srcOp, err := builder.lowerExpr(call.Args[0].Value)
	if err != nil {
		return emptyOperand(), err
	}

	dstType := resolved.ReturnType
	if dstType == nil {
		dstType = builder.exprType(call)
	}

	dst := builder.newTemp(dstType, call.Span())
	builder.emitAssign(LocalPlace(dst), castRvalue(kind, srcOp, dstType), call.Span())

	return PlaceOperand(LocalPlace(dst), dstType), nil
}

func (builder *funcBuilder) lowerReceiverOperand(resolved mono.ResolvedCall, span source.Span) (Operand, error) {
	if resolved.AutoAddr {
		place, baseType, err := builder.materializePlace(resolved.Receiver)
		if err != nil {
			return emptyOperand(), err
		}

		builder.markAddrTaken(place)

		ptrType := builder.unit.Program.Types.Pointer(baseType, false)
		addrLocal := builder.newTemp(ptrType, span)
		builder.emitAssign(LocalPlace(addrLocal), addrOfRvalue(place, ptrType), span)

		return PlaceOperand(LocalPlace(addrLocal), ptrType), nil
	}

	recvOp, err := builder.lowerExpr(resolved.Receiver)
	if err != nil {
		return emptyOperand(), err
	}

	if resolved.AutoDeref && recvOp.Type != nil && recvOp.Type.IsPointer() {
		basePlace := builder.operandToPlace(recvOp, resolved.Receiver.Span())
		elemType := builder.resolveType(recvOp.Type.PtrElem)
		derefPlace := appendPlaceProj(basePlace, derefProj(elemType))
		dst := builder.newTemp(elemType, span)
		builder.emitAssign(LocalPlace(dst), useRvalue(PlaceOperand(derefPlace, elemType), elemType), span)

		return PlaceOperand(LocalPlace(dst), elemType), nil
	}

	return recvOp, nil
}

func (builder *funcBuilder) lowerFuncCall(
	call *ast.CallExpr,
	resolved mono.ResolvedCall,
	wantValue bool,
) (Operand, error) {
	calleeID, ok := builder.instToFuncID[resolved.Callee]
	if !ok {
		return emptyOperand(), fmt.Errorf("%w: unknown callee instance %d", ErrInvariant, resolved.Callee)
	}

	var args []Operand

	if resolved.Receiver != nil {
		recvOp, err := builder.lowerReceiverOperand(resolved, call.Span())
		if err != nil {
			return emptyOperand(), err
		}

		args = append(args, recvOp)
	}

	callArgs, err := builder.lowerCallArgs(call.Args)
	if err != nil {
		return emptyOperand(), err
	}

	args = append(args, callArgs...)

	retType := resolved.ReturnType
	hasDst := wantValue && retType != nil && !retType.IsVoid()

	var dstPlace Place
	if hasDst {
		dstPlace = LocalPlace(builder.newTemp(retType, call.Span()))
	}

	nextBB := builder.newBlock()
	term := newBaseTerm(TermCall, call.Span())
	term.Target = nextBB
	term.Callee = calleeID
	term.Args = args
	term.HasDst = hasDst
	term.Dst = dstPlace
	builder.setTerm(term)

	builder.curBlock = nextBB

	if !hasDst {
		return emptyOperand(), nil
	}

	return PlaceOperand(dstPlace, retType), nil
}

func isClosureType(typ *sema.Type) bool {
	return typ != nil && typ.Kind == sema.TypeFunc && typ.Func != nil && typ.Func.IsClosure
}

func (builder *funcBuilder) prepareIndirectCallee(calleeExpr ast.Expr) (Operand, bool, error) {
	calleeOp, err := builder.lowerExpr(calleeExpr)
	if err != nil {
		return emptyOperand(), false, err
	}

	isClosure := isClosureType(calleeOp.Type)
	if isClosure {
		// Ensure closure value is addressable so we can pass `&closure` as hidden env param 0.
		closurePlace := builder.operandToPlace(calleeOp, calleeExpr.Span())
		builder.markAddrTaken(closurePlace)
		calleeOp = PlaceOperand(closurePlace, calleeOp.Type)
	}

	return calleeOp, isClosure, nil
}

func (builder *funcBuilder) lowerIndirectCall(
	call *ast.CallExpr,
	resolved mono.ResolvedCall,
	wantValue bool,
) (Operand, error) {
	calleeOp, isClosure, err := builder.prepareIndirectCallee(call.Callee)
	if err != nil {
		return emptyOperand(), err
	}

	args, err := builder.lowerCallArgs(call.Args)
	if err != nil {
		return emptyOperand(), err
	}

	retType := resolved.ReturnType
	if retType == nil {
		retType = builder.exprType(call)
	}

	hasDst := wantValue && retType != nil && !retType.IsVoid()

	var dstPlace Place
	if hasDst {
		dstPlace = LocalPlace(builder.newTemp(retType, call.Span()))
	}

	nextBB := builder.newBlock()
	term := newBaseTerm(TermCallIndirect, call.Span())
	term.Target = nextBB
	term.CalleeOp = calleeOp
	term.IsClosure = isClosure
	term.Args = args
	term.HasDst = hasDst
	term.Dst = dstPlace
	builder.setTerm(term)

	builder.curBlock = nextBB

	if !hasDst {
		return emptyOperand(), nil
	}

	return PlaceOperand(dstPlace, retType), nil
}

func (builder *funcBuilder) lowerCallArgs(callArgs []*ast.CallArg) ([]Operand, error) {
	args := make([]Operand, len(callArgs))

	for idx, arg := range callArgs {
		op, err := builder.lowerExpr(arg.Value)
		if err != nil {
			return nil, err
		}

		args[idx] = op
	}

	return args, nil
}

func signedInt64ToBits(val int64) uint64 {
	if val >= 0 {
		return uint64(val)
	}

	neg := -(val + 1)
	if neg < 0 {
		return 0
	}

	return ^uint64(neg)
}
