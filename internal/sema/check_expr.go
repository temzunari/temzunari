package sema

import (
	"fmt"
	"math"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

func (state *analyzer) checkExpr(expr ast.Expr) *Type {
	if expr == nil {
		return state.types.Invalid()
	}

	typ := state.evalExprType(expr)
	state.currentMod.Info.ExprTypes[expr] = typ

	return typ
}

func (state *analyzer) evalExprType(expr ast.Expr) *Type {
	if typ, ok := state.evalPrimaryExpr(expr); ok {
		return typ
	}

	if typ, ok := state.evalCompoundExpr(expr); ok {
		return typ
	}

	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		return state.checkSelectorExpr(typed)
	case *ast.UnaryExpr:
		return state.checkUnaryExpr(typed)
	case *ast.BinaryExpr:
		return state.checkBinaryExpr(typed)
	case *ast.CallExpr:
		return state.checkCallExpr(typed)
	default:
		return state.types.Invalid()
	}
}

func (state *analyzer) evalPrimaryExpr(expr ast.Expr) (*Type, bool) {
	switch typed := expr.(type) {
	case *ast.BadExpr:
		return state.types.Invalid(), true
	case *ast.IntLit:
		return state.checkIntLit(typed), true
	case *ast.StringLit:
		return state.types.ConstBytes(), true
	case *ast.BoolLit:
		return state.types.Bool(), true
	case *ast.IdentExpr:
		return state.checkIdentExpr(typed), true
	case *ast.ParenExpr:
		return state.checkExpr(typed.Expr), true
	default:
		return nil, false
	}
}

func (state *analyzer) checkIntLit(lit *ast.IntLit) *Type {
	kind := IntKindFromSuffix(lit.Suffix)
	if kind == IntInvalid {
		return state.types.Invalid()
	}

	return state.types.Int(kind)
}

func (state *analyzer) checkIdentExpr(ident *ast.IdentExpr) *Type {
	if originModID, hasOrigin := state.macroOrigins[ident]; hasOrigin {
		if typ, resolved := state.resolveHygienicMacroIdent(ident, originModID); resolved {
			return typ
		}
	}

	sym, ok := state.currentScope.Lookup(ident.Name)
	if !ok {
		if state.checkImplicitClosureCapture(ident) {
			return state.types.Invalid()
		}

		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("undefined identifier `%s`", ident.Name),
			"not found in this scope",
			"",
			ident.Span(),
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.Uses[ident] = sym
	if state.currentMod.UsedImportAliases != nil {
		state.currentMod.UsedImportAliases[ident.Name] = true
	}

	state.checkConstFuncGlobalVarPurity(ident, sym)

	return state.symbolExprType(sym)
}

func (state *analyzer) checkConstFuncGlobalVarPurity(ident *ast.IdentExpr, sym *Symbol) {
	if state.currentFunc == nil || state.currentFunc.Symbol == nil || !state.currentFunc.Symbol.IsConstFunc {
		return
	}

	if sym == nil || !sym.IsGlobal || !sym.Mutable {
		return
	}

	state.reportError(
		diagCodeInvalidConstExpr,
		fmt.Sprintf("mutable global `%s` cannot be accessed inside `const function`", sym.Name),
		"mutable global state is forbidden in `const` context",
		"use an immutable `const` global or pass the value as a parameter",
		ident.Span(),
	)
}

// resolveHygienicMacroIdent implements Flatt's Sets of Scopes hygiene (POPL 2016):
// identifiers introduced by `quote` resolve macro-introduced locals (`__hyg_...`) or
// bindings in the macro's definition module, and are NEVER shadowed by caller locals.
func (state *analyzer) resolveHygienicMacroIdent(ident *ast.IdentExpr, originModID ModuleID) (*Type, bool) {
	if strings.HasPrefix(ident.Name, "__hyg_") {
		if sym, found := state.lookupLocalOnly(ident.Name); found {
			state.currentMod.Info.Uses[ident] = sym

			return state.symbolExprType(sym), true
		}
	}

	if originMod, okMod := state.program.ModulesByID[originModID]; okMod {
		if sym, found := originMod.Scope.Lookup(ident.Name); found {
			state.currentMod.Info.Uses[ident] = sym

			return state.symbolExprType(sym), true
		}
	}

	return nil, false
}

func (state *analyzer) lookupLocalOnly(name string) (*Symbol, bool) {
	for scope := state.currentScope; scope != nil && scope != state.currentMod.Scope; scope = scope.Parent() {
		if sym, ok := scope.LookupLocal(name); ok {
			return sym, true
		}
	}

	return nil, false
}

func (state *analyzer) checkSelectorExpr(sel *ast.SelectorExpr) *Type {
	return state.checkSelectorExprWithExpected(sel, nil)
}

func (state *analyzer) checkModuleSelector(sel *ast.SelectorExpr, targetModID ModuleID) *Type {
	targetMod, ok := state.program.ModulesByID[targetModID]
	if !ok {
		return state.types.Invalid()
	}

	sym, found := targetMod.Scope.LookupLocal(sel.Member.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("module `%s` has no item `%s`", targetMod.Path, sel.Member.Name),
			"undefined item in module",
			"",
			sel.Member.Span,
		)

		return state.types.Invalid()
	}

	if !state.isModuleItemVisible(targetMod, sel.Member.Name, sym) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("item `%s.%s` is private", targetMod.Path, sel.Member.Name),
			"not accessible from this module",
			fmt.Sprintf("mark `%s` with `public` or `package` in module `%s`", sel.Member.Name, targetMod.Path),
			sel.Member.Span,
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.Uses[sel] = sym

	return state.symbolExprType(sym)
}

func (state *analyzer) symbolExprType(sym *Symbol) *Type {
	if typ, handled := state.metaOrTraitSymbolExprType(sym); handled {
		return typ
	}

	if sym.IsGlobal && sym.Type == nil {
		if ownerMod, exists := state.program.ModulesByID[sym.Module]; exists {
			state.ensureGlobalChecked(ownerMod, sym)
		}
	}

	return state.typeOrInvalid(sym.Type)
}

func (state *analyzer) metaOrTraitSymbolExprType(sym *Symbol) (*Type, bool) {
	if sym.Kind == SymTrait {
		return state.typeOrInvalid(sym.Type), true
	}

	if sym.Kind == SymTypeParam && sym.Type != nil && sym.Type.IsConstParam() {
		return state.typeOrInvalid(sym.Type.TypeParam.ConstType), true
	}

	if sym.Kind == SymType || sym.Kind == SymTypeParam {
		if sym.Type == nil {
			return state.types.Invalid(), true
		}

		return state.types.MetaType(sym.Type), true
	}

	return nil, false
}

func (state *analyzer) typeOrInvalid(typ *Type) *Type {
	if typ == nil {
		return state.types.Invalid()
	}

	return typ
}

func (state *analyzer) checkStructFieldSelector(sel *ast.SelectorExpr, info *StructInfo) *Type {
	field, found := info.Field(sel.Member.Name)
	if !found {
		state.reportError(
			diagCodeUndefinedSymbol,
			fmt.Sprintf("struct `%s` has no field `%s`", info.Name, sel.Member.Name),
			"unknown field",
			"",
			sel.Member.Span,
		)

		return state.types.Invalid()
	}

	if !state.isVisibleFrom(info.Module, field.Public, field.PackageVisible) {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("field `%s.%s` is private", info.Name, field.Name),
			"field is not marked `public`",
			fmt.Sprintf("mark field `%s` with `public` on struct `%s`", field.Name, info.Name),
			sel.Member.Span,
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.Uses[sel] = field.Symbol

	return field.Type
}

func (state *analyzer) checkUnaryExpr(unary *ast.UnaryExpr) *Type {
	if unary.Op == ast.UnaryAddr {
		return state.checkUnaryAddr(unary)
	}

	if unary.Op == ast.UnaryNeg {
		if intLit, isLit := unary.Operand.(*ast.IntLit); isLit {
			return state.checkNegatedIntLit(unary, intLit)
		}
	}

	operandType := state.checkExpr(unary.Operand)
	operandType = state.rejectNonValueType(operandType, unary.Operand.Span())

	if operandType.IsInvalid() {
		return state.types.Invalid()
	}

	return state.checkUnaryOpType(unary.Op, operandType, unary.Span())
}

func (state *analyzer) checkUnaryOpType(unaryOp ast.UnaryOp, operandType *Type, span source.Span) *Type {
	switch unaryOp {
	case ast.UnaryPlus:
		return state.checkUnaryPlusType(unaryOp, operandType, span)
	case ast.UnaryBitNot:
		return state.checkUnaryBitNotType(unaryOp, operandType, span)
	case ast.UnaryNeg:
		return state.checkUnaryNegType(operandType, span)
	case ast.UnaryNot:
		return state.checkUnaryNotType(operandType, span)
	case ast.UnaryAddr, ast.UnaryInvalid:
		return state.types.Invalid()
	}

	return state.types.Invalid()
}

func (state *analyzer) checkUnaryPlusType(unaryOp ast.UnaryOp, operandType *Type, span source.Span) *Type {
	if !operandType.IsInt() && !operandType.IsFloat() {
		msg := fmt.Sprintf(
			"unary operator `%s` requires a numeric operand, found `%s`",
			unaryOp.String(),
			operandType.String(),
		)
		state.reportError(diagCodeInvalidOperator, msg, "expected a numeric type", "", span)

		return state.types.Invalid()
	}

	return operandType
}

func (state *analyzer) checkUnaryBitNotType(unaryOp ast.UnaryOp, operandType *Type, span source.Span) *Type {
	if !operandType.IsInt() {
		msg := fmt.Sprintf(
			"unary operator `%s` requires an integer operand, found `%s`",
			unaryOp.String(),
			operandType.String(),
		)
		state.reportError(diagCodeInvalidOperator, msg, "expected an integer type", "", span)

		return state.types.Invalid()
	}

	return operandType
}

func (state *analyzer) checkUnaryNegType(operandType *Type, span source.Span) *Type {
	if !operandType.IsSignedInt() && !operandType.IsFloat() {
		msg := fmt.Sprintf("unary `-` requires a signed numeric operand, found `%s`", operandType.String())
		state.reportError(diagCodeInvalidOperator, msg, "cannot negate unsigned or non-numeric type", "", span)

		return state.types.Invalid()
	}

	return operandType
}

func (state *analyzer) checkUnaryNotType(operandType *Type, span source.Span) *Type {
	if !operandType.IsBool() {
		msg := fmt.Sprintf("unary `!` requires a `Bool` operand, found `%s`", operandType.String())
		state.reportError(diagCodeInvalidOperator, msg, "expected `Bool`", "", span)

		return state.types.Invalid()
	}

	return state.types.Bool()
}

func (state *analyzer) checkNegatedIntLit(unary *ast.UnaryExpr, lit *ast.IntLit) *Type {
	litType := state.checkIntLit(lit)
	state.currentMod.Info.ExprTypes[lit] = litType

	if litType.IsInvalid() {
		return state.types.Invalid()
	}

	if !litType.IsSignedInt() {
		state.reportError(
			diagCodeInvalidOperator,
			fmt.Sprintf("unary `-` cannot be applied to unsigned integer literal of type `%s`", litType.String()),
			"cannot negate unsigned integer",
			"use a signed integer suffix such as `i32` or `i64`",
			unary.Span(),
		)

		return state.types.Invalid()
	}

	folded := foldNegatedIntMagnitude(lit.Value, litType.IntKind)
	state.currentMod.Info.NegIntLits[unary] = folded

	return litType
}

func foldNegatedIntMagnitude(magnitude uint64, kind IntKind) int64 {
	if magnitude > kind.MaxSignedMagnitude() || magnitude > math.MaxInt64 {
		return kind.MinSigned()
	}

	return -int64(magnitude)
}

func (state *analyzer) checkBinaryExpr(binary *ast.BinaryExpr) *Type {
	leftType := state.checkExpr(binary.Left)
	rightType := state.checkExpr(binary.Right)

	leftType = state.rejectNonValueType(leftType, binary.Left.Span())
	rightType = state.rejectNonValueType(rightType, binary.Right.Span())

	if leftType.IsInvalid() || rightType.IsInvalid() {
		return state.types.Invalid()
	}

	return state.checkBinaryOpWithNode(binary, binary.Op, leftType, rightType, binary.OpSpan, binary.Span())
}

func (state *analyzer) checkBinaryOp(
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	opSpan source.Span,
	fullSpan source.Span,
) *Type {
	return state.checkBinaryOpWithNode(nil, binOp, leftType, rightType, opSpan, fullSpan)
}

func (state *analyzer) checkBinaryOpWithNode(
	binary *ast.BinaryExpr,
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	opSpan source.Span,
	fullSpan source.Span,
) *Type {
	switch binOp {
	case ast.BinaryOr, ast.BinaryAnd:
		return state.checkLogicalBinary(binOp, leftType, rightType, fullSpan)
	case ast.BinaryEq, ast.BinaryNe:
		return state.checkEqualityBinary(binary, binOp, leftType, rightType, opSpan, fullSpan)
	case ast.BinaryLt, ast.BinaryLe, ast.BinaryGt, ast.BinaryGe:
		return state.checkOrderedBinary(binary, binOp, leftType, rightType, fullSpan)
	case ast.BinaryAdd, ast.BinarySub:
		return state.checkAddSubBinary(binOp, leftType, rightType, fullSpan)
	case ast.BinaryMul, ast.BinaryDiv:
		return state.checkNumericBinary(binOp, leftType, rightType, fullSpan)
	case ast.BinaryRem,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return state.checkIntBinary(binOp, leftType, rightType, fullSpan)
	case ast.BinaryInvalid:
		return state.types.Invalid()
	default:
		return state.types.Invalid()
	}
}

func (state *analyzer) checkAddSubBinary(
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	fullSpan source.Span,
) *Type {
	if leftType.IsMultiPointer() {
		return state.checkMultiPointerArith(binOp, leftType, rightType, fullSpan)
	}

	return state.checkNumericBinary(binOp, leftType, rightType, fullSpan)
}

func (state *analyzer) checkNumericBinary(
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	fullSpan source.Span,
) *Type {
	if leftType.IsFloat() || rightType.IsFloat() {
		return state.checkFloatBinary(binOp, leftType, rightType, fullSpan)
	}

	return state.checkIntBinary(binOp, leftType, rightType, fullSpan)
}

func (state *analyzer) checkLogicalBinary(
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	fullSpan source.Span,
) *Type {
	if !leftType.IsBool() || !rightType.IsBool() {
		msg := fmt.Sprintf(
			"logical operator `%s` requires `Bool` operands, found `%s` and `%s`",
			binOp.String(),
			leftType.String(),
			rightType.String(),
		)
		state.reportError(
			diagCodeInvalidOperator,
			msg,
			"expected `Bool` operands",
			"",
			fullSpan,
		)

		return state.types.Invalid()
	}

	return state.types.Bool()
}

func (state *analyzer) checkEqualityBinary(
	binary *ast.BinaryExpr,
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	opSpan source.Span,
	fullSpan source.Span,
) *Type {
	if leftType.IsSlice() || rightType.IsSlice() {
		if isConstByteSlice(leftType) && isConstByteSlice(rightType) {
			return state.types.Bool()
		}

		state.reportSliceComparisonError(binOp, opSpan, fullSpan)

		return state.types.Invalid()
	}

	if !state.types.Identical(leftType, rightType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("cannot compare `%s` and `%s` with `%s`", leftType.String(), rightType.String(), binOp.String()),
			"mismatched operand types",
			"",
			fullSpan,
		)

		return state.types.Invalid()
	}

	if leftType.IsDynPointer() || rightType.IsDynPointer() {
		state.reportError(
			diagCodeInvalidOperator,
			fmt.Sprintf("trait object pointers `%s` cannot be compared with `%s`", leftType.String(), binOp.String()),
			"direct equality comparison on `*dyn Trait` fat pointers is not supported",
			"cast to a raw address with `builtin.ptr_to_addr` if you need pointer identity comparison",
			fullSpan,
		)

		return state.types.Invalid()
	}

	if state.supportsEqualityOp(binary, binOp, leftType) {
		return state.types.Bool()
	}

	state.reportError(
		diagCodeInvalidOperator,
		fmt.Sprintf("operator `%s` is not supported for type `%s`", binOp.String(), leftType.String()),
		"type does not implement `PartialEq`",
		"",
		fullSpan,
	)

	return state.types.Invalid()
}

func (state *analyzer) supportsEqualityOp(binary *ast.BinaryExpr, binOp ast.BinaryOp, leftType *Type) bool {
	if isBuiltinComparable(leftType) || state.isTupleComparable(leftType) {
		return true
	}

	return state.recordPartialEqOp(binary, binOp, leftType)
}

func (state *analyzer) reportSliceComparisonError(
	binOp ast.BinaryOp,
	opSpan source.Span,
	fullSpan source.Span,
) {
	reportSpan := opSpan
	if !reportSpan.IsValid() {
		reportSpan = fullSpan
	}

	state.reportError(
		diagCodeSliceComparison,
		fmt.Sprintf("slices cannot be compared with `%s`", binOp.String()),
		"slice equality operator is not supported",
		"use `std.slices.equal` to compare slice contents",
		reportSpan,
	)
}

func isConstByteSlice(typ *Type) bool {
	return typ != nil && typ.IsSlice() && typ.SliceConst && typ.SliceElem != nil &&
		typ.SliceElem.Kind == TypeInt && typ.SliceElem.IntKind == UInt8
}

func isBuiltinComparable(typ *Type) bool {
	return typ.IsInt() || typ.IsBool() || typ.IsFloat() || isUnitEnum(typ) || (typ.IsPointer() && !typ.IsDynPointer())
}

func (state *analyzer) isTupleComparable(typ *Type) bool {
	if !typ.IsTuple() {
		return false
	}

	for _, field := range typ.Struct.Fields {
		elem := field.Type
		if isBuiltinComparable(elem) || isConstByteSlice(elem) || state.isTupleComparable(elem) {
			continue
		}

		if state.program.BuiltinTraits != nil && state.typeHasTrait(elem, state.program.BuiltinTraits.PartialEq) {
			continue
		}

		return false
	}

	return true
}

func (state *analyzer) checkMultiPointerArith(
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	fullSpan source.Span,
) *Type {
	if rightType.IsInt() && (rightType.IntKind == USize || rightType.IntKind == ISize) {
		return leftType
	}

	if binOp == ast.BinarySub && rightType.IsMultiPointer() && state.types.Identical(leftType.PtrElem, rightType.PtrElem) {
		return state.types.Int(ISize)
	}

	state.reportError(
		diagCodeInvalidOperator,
		fmt.Sprintf("invalid pointer arithmetic `%s %s %s`", leftType.String(), binOp.String(), rightType.String()),
		"multi-pointer arithmetic requires `USize`/`ISize` offset or matching `[*]T` subtraction",
		"",
		fullSpan,
	)

	return state.types.Invalid()
}

func (state *analyzer) recordPartialEqOp(binary *ast.BinaryExpr, binOp ast.BinaryOp, leftType *Type) bool {
	if state.program.BuiltinTraits == nil || !state.typeHasTrait(leftType, state.program.BuiltinTraits.PartialEq) {
		return false
	}

	if binary != nil {
		state.currentMod.Info.TraitOps[binary] = &TraitOpInfo{
			Trait:      state.program.BuiltinTraits.PartialEq,
			MethodName: "eq",
			SelfType:   leftType,
			Op:         binOp,
		}
	}

	return true
}

func isUnitEnum(typ *Type) bool {
	if typ == nil || !typ.IsEnum() || typ.Enum == nil {
		return false
	}

	for _, variant := range typ.Enum.Variants {
		if len(variant.Fields) > 0 {
			return false
		}
	}

	return true
}

func (state *analyzer) checkOrderedBinary(
	binary *ast.BinaryExpr,
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	fullSpan source.Span,
) *Type {
	if !state.types.Identical(leftType, rightType) {
		msg := fmt.Sprintf(
			"mismatched types for `%s`: `%s` and `%s`",
			binOp.String(),
			leftType.String(),
			rightType.String(),
		)
		state.reportError(
			diagCodeTypeMismatch,
			msg,
			"both operands must have the exact same type",
			"",
			fullSpan,
		)

		return state.types.Invalid()
	}

	if leftType.IsInt() || leftType.IsFloat() || leftType.IsMultiPointer() {
		return state.types.Bool()
	}

	if state.recordOrderedTraitOp(binary, binOp, leftType) {
		return state.types.Bool()
	}

	msg := fmt.Sprintf(
		"operator `%s` is not supported for type `%s`",
		binOp.String(),
		leftType.String(),
	)
	state.reportError(diagCodeInvalidOperator, msg, "type does not implement `Ord` or `PartialOrd`", "", fullSpan)

	return state.types.Invalid()
}

func (state *analyzer) recordOrderedTraitOp(binary *ast.BinaryExpr, binOp ast.BinaryOp, leftType *Type) bool {
	if state.program.BuiltinTraits == nil {
		return false
	}

	if state.typeHasTrait(leftType, state.program.BuiltinTraits.Ord) {
		if binary != nil {
			state.currentMod.Info.TraitOps[binary] = &TraitOpInfo{
				Trait:      state.program.BuiltinTraits.Ord,
				MethodName: "compare",
				SelfType:   leftType,
				Op:         binOp,
			}
		}

		return true
	}

	if state.typeHasTrait(leftType, state.program.BuiltinTraits.PartialOrd) {
		if binary != nil {
			state.currentMod.Info.TraitOps[binary] = &TraitOpInfo{
				Trait:      state.program.BuiltinTraits.PartialOrd,
				MethodName: "partial_compare",
				SelfType:   leftType,
				Op:         binOp,
			}
		}

		return true
	}

	return false
}

func (state *analyzer) checkFloatBinary(
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	fullSpan source.Span,
) *Type {
	if !leftType.IsFloat() || !rightType.IsFloat() || !state.types.Identical(leftType, rightType) {
		state.reportError(
			diagCodeTypeMismatch,
			fmt.Sprintf("mismatched float types for `%s`: `%s` and `%s`", binOp.String(), leftType.String(), rightType.String()),
			"both operands must have the exact same floating-point type",
			"",
			fullSpan,
		)

		return state.types.Invalid()
	}

	return leftType
}

func (state *analyzer) checkIntBinary(
	binOp ast.BinaryOp,
	leftType *Type,
	rightType *Type,
	fullSpan source.Span,
) *Type {
	if !leftType.IsInt() || !rightType.IsInt() {
		msg := fmt.Sprintf(
			"operator `%s` requires integer operands, found `%s` and `%s`",
			binOp.String(),
			leftType.String(),
			rightType.String(),
		)
		state.reportError(diagCodeInvalidOperator, msg, "expected integer operands", "", fullSpan)

		return state.types.Invalid()
	}

	if !state.types.Identical(leftType, rightType) {
		msg := fmt.Sprintf(
			"mismatched integer types for `%s`: `%s` and `%s`",
			binOp.String(),
			leftType.String(),
			rightType.String(),
		)
		state.reportError(
			diagCodeTypeMismatch,
			msg,
			"both operands must have the exact same integer type",
			"convert one operand explicitly, e.g. `UInt32(value: x)`",
			fullSpan,
		)

		return state.types.Invalid()
	}

	return leftType
}
