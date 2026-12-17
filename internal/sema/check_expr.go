package sema

import (
	"fmt"
	"math"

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

	return state.symbolExprType(sym)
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

	if targetMod.ID != state.currentMod.ID && !sym.Public {
		state.reportError(
			diagCodeInaccessibleItem,
			fmt.Sprintf("item `%s.%s` is private", targetMod.Path, sel.Member.Name),
			"not marked `public`",
			fmt.Sprintf("mark `%s` with `public` in module `%s`", sel.Member.Name, targetMod.Path),
			sel.Member.Span,
		)

		return state.types.Invalid()
	}

	state.currentMod.Info.Uses[sel] = sym

	return state.symbolExprType(sym)
}

func (state *analyzer) symbolExprType(sym *Symbol) *Type {
	if sym.Kind == SymTrait {
		if sym.Type == nil {
			return state.types.Invalid()
		}

		return sym.Type
	}

	if sym.Kind == SymType || sym.Kind == SymTypeParam {
		if sym.Type == nil {
			return state.types.Invalid()
		}

		return state.types.MetaType(sym.Type)
	}

	if sym.IsGlobal && sym.Type == nil {
		if ownerMod, exists := state.program.ModulesByID[sym.Module]; exists {
			state.ensureGlobalChecked(ownerMod, sym)
		}
	}

	if sym.Type == nil {
		return state.types.Invalid()
	}

	return sym.Type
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

	if info.Module != state.currentMod.ID && !field.Public {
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
	case ast.BinaryAdd, ast.BinarySub, ast.BinaryMul, ast.BinaryDiv:
		if leftType.IsFloat() || rightType.IsFloat() {
			return state.checkFloatBinary(binOp, leftType, rightType, fullSpan)
		}

		return state.checkIntBinary(binOp, leftType, rightType, fullSpan)
	case ast.BinaryRem,
		ast.BinaryBitOr, ast.BinaryBitXor, ast.BinaryBitAnd, ast.BinaryShl, ast.BinaryShr:
		return state.checkIntBinary(binOp, leftType, rightType, fullSpan)
	case ast.BinaryInvalid:
		return state.types.Invalid()
	default:
		return state.types.Invalid()
	}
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

	if isBuiltinComparable(leftType) {
		return state.types.Bool()
	}

	if state.recordPartialEqOp(binary, binOp, leftType) {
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

func isBuiltinComparable(typ *Type) bool {
	return typ.IsInt() || typ.IsBool() || typ.IsFloat() || isUnitEnum(typ)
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

	if leftType.IsInt() || leftType.IsFloat() {
		return state.types.Bool()
	}

	if state.program.BuiltinTraits != nil && state.typeHasTrait(leftType, state.program.BuiltinTraits.Ord) {
		if binary != nil {
			state.currentMod.Info.TraitOps[binary] = &TraitOpInfo{
				Trait:      state.program.BuiltinTraits.Ord,
				MethodName: "compare",
				SelfType:   leftType,
				Op:         binOp,
			}
		}

		return state.types.Bool()
	}

	msg := fmt.Sprintf(
		"operator `%s` is not supported for type `%s`",
		binOp.String(),
		leftType.String(),
	)
	state.reportError(diagCodeInvalidOperator, msg, "type does not implement `Ord`", "", fullSpan)

	return state.types.Invalid()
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
