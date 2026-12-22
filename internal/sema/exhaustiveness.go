package sema

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/source"
)

const diagCodeUnreachablePattern = "W0301"

type mCtorKind uint8

const (
	ctorWild mCtorKind = iota
	ctorEmpty
	ctorBool
	ctorEnum
	ctorStruct
	ctorArray
	ctorSliceExact
	ctorSliceRest
	ctorIntRange
	ctorString
	ctorFloat
	ctorOpaque
)

type intInterval struct {
	signed bool
	kind   IntKind
	loS    int64
	hiS    int64
	loU    uint64
	hiU    uint64
}

type mCtor struct {
	kind        mCtorKind
	arity       int
	boolVal     bool
	enumInfo    *EnumInfo
	variantIdx  int
	variantName string
	structInfo  *StructInfo
	slicePre    int
	sliceSuf    int
	intRange    intInterval
	strVal      string
	floatVal    float64
}

type mPat struct {
	ctor mCtor
	args []mPat
}

func wildPat() mPat {
	return mPat{
		ctor: newBaseCtor(ctorWild, 0),
		args: nil,
	}
}

func opaquePat() mPat {
	return mPat{
		ctor: newBaseCtor(ctorOpaque, 0),
		args: nil,
	}
}

func unwrapDistinctType(typ *Type) *Type {
	for typ != nil && typ.Kind == TypeDistinct && typ.Distinct != nil && typ.Distinct.Underlying != nil {
		typ = typ.Distinct.Underlying
	}

	return typ
}

func newBaseCtor(kind mCtorKind, arity int) mCtor {
	return mCtor{
		kind:        kind,
		arity:       arity,
		boolVal:     false,
		enumInfo:    nil,
		variantIdx:  0,
		variantName: "",
		structInfo:  nil,
		slicePre:    0,
		sliceSuf:    0,
		intRange:    zeroIntInterval(),
		strVal:      "",
		floatVal:    0,
	}
}

func zeroIntInterval() intInterval {
	return intInterval{
		signed: false,
		kind:   IntInvalid,
		loS:    0,
		hiS:    0,
		loU:    0,
		hiU:    0,
	}
}

func wildPats(count int) []mPat {
	if count <= 0 {
		return nil
	}

	res := make([]mPat, count)
	for idx := range count {
		res[idx] = wildPat()
	}

	return res
}

// checkSwitchExhaustiveness runs Luc Maranget's pattern matrix usefulness algorithm (JFP 2007)
// to verify exhaustiveness across arbitrarily nested patterns and warn on unreachable arms.
func (state *analyzer) checkSwitchExhaustiveness(targetType *Type, cases []*ast.SwitchCase, span source.Span) {
	if targetType == nil || targetType.IsInvalid() {
		return
	}

	resolvedTarget := unwrapDistinctType(targetType)
	matrix := make([][]mPat, 0, len(cases))
	colTypes := []*Type{resolvedTarget}

	for _, arm := range cases {
		matrix = state.processSwitchArmExhaustiveness(arm, resolvedTarget, colTypes, matrix)
	}

	witness, missing := findUsefulWitness(matrix, []mPat{wildPat()}, colTypes)
	if !missing {
		return
	}

	witnessStr := "_"
	if len(witness) > 0 {
		witnessStr = formatWitnessPat(witness[0], targetType)
	}

	state.reportError(
		diagCodeNonExhaustiveSwitch,
		fmt.Sprintf("non-exhaustive `switch` on `%s`: missing pattern `%s`", targetType.String(), witnessStr),
		"switch is not exhaustive",
		fmt.Sprintf("add `case %s:` or a `default:` arm", witnessStr),
		span,
	)
}

func (state *analyzer) processSwitchArmExhaustiveness(
	arm *ast.SwitchCase,
	targetType *Type,
	colTypes []*Type,
	matrix [][]mPat,
) [][]mPat {
	if arm.IsDefault {
		if _, useful := findUsefulWitness(matrix, []mPat{wildPat()}, colTypes); !useful {
			state.reportWarning(
				diagCodeUnreachablePattern,
				"unreachable `default:` arm in `switch`",
				"this arm is already covered by previous patterns",
				"remove the redundant `default:` arm",
				arm.Span(),
			)
		} else if arm.Guard == nil {
			matrix = append(matrix, []mPat{wildPat()})
		}

		return matrix
	}

	for _, pat := range arm.Patterns {
		matPat := state.lowerExhaustPattern(pat, targetType)
		if matPat.ctor.kind == ctorEmpty {
			state.reportWarning(
				diagCodeUnreachablePattern,
				"empty range pattern in `switch` can never match",
				"unreachable pattern",
				"ensure range start is less than or equal to range end",
				pat.Span(),
			)

			continue
		}

		_, useful := findUsefulWitness(matrix, []mPat{matPat}, colTypes)
		if !useful {
			state.reportWarning(
				diagCodeUnreachablePattern,
				"unreachable pattern in `switch`",
				"already covered by previous arm(s)",
				"remove or reorder this pattern",
				pat.Span(),
			)

			continue
		}

		if arm.Guard == nil {
			matrix = append(matrix, []mPat{matPat})
		}
	}

	return matrix
}

func (state *analyzer) lowerExhaustPattern(pat *ast.Pattern, targetType *Type) mPat {
	targetType = unwrapDistinctType(targetType)
	if pat == nil || targetType == nil || targetType.IsInvalid() {
		return wildPat()
	}

	switch pat.Kind {
	case ast.PatternLiteral:
		return state.lowerLiteralExhaustPat(pat.Literal, targetType)
	case ast.PatternRange:
		return state.lowerRangeExhaustPat(pat, targetType)
	case ast.PatternVariant:
		return state.lowerVariantExhaustPat(pat, targetType)
	case ast.PatternTuple:
		return state.lowerTupleExhaustPat(pat, targetType)
	case ast.PatternSlice:
		return state.lowerSliceExhaustPat(pat, targetType)
	case ast.PatternWildcard, ast.PatternIdent, ast.PatternInvalid:
		return wildPat()
	}

	return wildPat()
}

func (state *analyzer) lowerLiteralExhaustPat(lit ast.Expr, targetType *Type) mPat {
	if boolLit, ok := lit.(*ast.BoolLit); ok {
		ctor := newBaseCtor(ctorBool, 0)
		ctor.boolVal = boolLit.Value

		return mPat{ctor: ctor, args: nil}
	}

	if strLit, ok := lit.(*ast.StringLit); ok {
		ctor := newBaseCtor(ctorString, 0)
		ctor.strVal = string(strLit.Value)

		return mPat{ctor: ctor, args: nil}
	}

	if fltLit, ok := lit.(*ast.FloatLit); ok {
		ctor := newBaseCtor(ctorFloat, 0)
		ctor.floatVal = fltLit.Value

		return mPat{ctor: ctor, args: nil}
	}

	if targetType.IsInt() {
		if iv, ok := state.extractIntLiteralInterval(lit, targetType.IntKind); ok {
			ctor := newBaseCtor(ctorIntRange, 0)
			ctor.intRange = iv

			return mPat{ctor: ctor, args: nil}
		}
	}

	return opaquePat()
}

func (state *analyzer) lowerRangeExhaustPat(pat *ast.Pattern, targetType *Type) mPat {
	targetType = unwrapDistinctType(targetType)
	if !targetType.IsInt() {
		return opaquePat()
	}

	kind := targetType.IntKind
	lowBound, okLo := state.extractIntLiteralInterval(pat.Literal, kind)
	highBound, okHi := state.extractIntLiteralInterval(pat.RangeEnd, kind)

	if !okLo || !okHi {
		return opaquePat()
	}

	interval, nonEmpty := buildIntRangeInterval(lowBound, highBound, pat.RangeExclusive)
	if !nonEmpty {
		return mPat{ctor: newBaseCtor(ctorEmpty, 0), args: nil}
	}

	ctor := newBaseCtor(ctorIntRange, 0)
	ctor.intRange = interval

	return mPat{ctor: ctor, args: nil}
}

func buildIntRangeInterval(lowBound, highBound intInterval, exclusive bool) (intInterval, bool) {
	if lowBound.signed {
		end := highBound.hiS
		if exclusive {
			if end == math.MinInt64 {
				return zeroIntInterval(), false
			}

			end--
		}

		if lowBound.loS > end {
			return zeroIntInterval(), false
		}

		return intInterval{signed: true, kind: lowBound.kind, loS: lowBound.loS, hiS: end, loU: 0, hiU: 0}, true
	}

	end := highBound.hiU
	if exclusive {
		if end == 0 {
			return zeroIntInterval(), false
		}

		end--
	}

	if lowBound.loU > end {
		return zeroIntInterval(), false
	}

	return intInterval{signed: false, kind: lowBound.kind, loS: 0, hiS: 0, loU: lowBound.loU, hiU: end}, true
}

func (state *analyzer) extractIntLiteralInterval(expr ast.Expr, kind IntKind) (intInterval, bool) {
	if expr == nil {
		return zeroIntInterval(), false
	}

	if signedVal, ok := state.extractSignedIntValue(expr); ok && kind.IsSigned() {
		return intInterval{signed: true, kind: kind, loS: signedVal, hiS: signedVal, loU: 0, hiU: 0}, true
	}

	if unsignedVal, ok := extractUnsignedIntValue(expr); ok {
		if kind.IsSigned() {
			if unsignedVal > math.MaxInt64 {
				return zeroIntInterval(), false
			}

			sv := int64(unsignedVal)

			return intInterval{signed: true, kind: kind, loS: sv, hiS: sv, loU: 0, hiU: 0}, true
		}

		return intInterval{signed: false, kind: kind, loS: 0, hiS: 0, loU: unsignedVal, hiU: unsignedVal}, true
	}

	return zeroIntInterval(), false
}

func (state *analyzer) extractSignedIntValue(expr ast.Expr) (int64, bool) {
	if unary, ok := expr.(*ast.UnaryExpr); ok && unary.Op == ast.UnaryNeg {
		if val, exists := state.currentMod.Info.NegIntLits[unary]; exists {
			return val, true
		}

		if lit, isLit := unary.Operand.(*ast.IntLit); isLit {
			if lit.Value <= math.MaxInt64 {
				return -int64(lit.Value), true
			}
		}
	}

	return 0, false
}

func extractUnsignedIntValue(expr ast.Expr) (uint64, bool) {
	switch typed := expr.(type) {
	case *ast.IntLit:
		return typed.Value, true
	case *ast.ByteLit:
		return uint64(typed.Value), true
	default:
		return 0, false
	}
}

func (state *analyzer) lowerVariantExhaustPat(pat *ast.Pattern, targetType *Type) mPat {
	if structInfo := state.currentMod.Info.PatternStructs[pat]; structInfo != nil {
		return state.lowerStructFieldsExhaustPat(pat, structInfo)
	}

	variant := state.currentMod.Info.PatternEnums[pat]
	if variant == nil || !targetType.IsEnum() || targetType.Enum == nil {
		return wildPat()
	}

	vIdx := findVariantIndex(targetType.Enum, variant.Name)
	subPats := wildPats(len(variant.Fields))

	for argIdx, arg := range pat.VariantArgs {
		fIdx := resolveParamFieldIndex(variant.Fields, arg, argIdx)
		if fIdx >= 0 && fIdx < len(variant.Fields) {
			subPats[fIdx] = state.lowerExhaustPattern(arg.Pattern, variant.Fields[fIdx].Type)
		}
	}

	ctor := newBaseCtor(ctorEnum, len(variant.Fields))
	ctor.enumInfo = targetType.Enum
	ctor.variantIdx = vIdx
	ctor.variantName = variant.Name

	return mPat{ctor: ctor, args: subPats}
}

func (state *analyzer) lowerStructFieldsExhaustPat(pat *ast.Pattern, structInfo *StructInfo) mPat {
	subPats := wildPats(len(structInfo.Fields))

	for argIdx, arg := range pat.VariantArgs {
		fIdx := resolveNamedFieldIndex(structInfo.Fields, arg, argIdx)
		if fIdx >= 0 && fIdx < len(structInfo.Fields) {
			subPats[fIdx] = state.lowerExhaustPattern(arg.Pattern, structInfo.Fields[fIdx].Type)
		}
	}

	ctor := newBaseCtor(ctorStruct, len(structInfo.Fields))
	ctor.structInfo = structInfo

	return mPat{ctor: ctor, args: subPats}
}

func findVariantIndex(enumInfo *EnumInfo, name string) int {
	for idx, variant := range enumInfo.Variants {
		if variant.Name == name {
			return idx
		}
	}

	return 0
}

func resolveParamFieldIndex(fields []*ParamInfo, arg *ast.VariantPatternArg, fallback int) int {
	if !arg.Label.IsValid() {
		return fallback
	}

	for idx, field := range fields {
		if field.Name == arg.Label.Name {
			return idx
		}
	}

	return -1
}

func resolveNamedFieldIndex(fields []*FieldInfo, arg *ast.VariantPatternArg, fallback int) int {
	if arg.Label.IsValid() {
		for idx, field := range fields {
			if field.Name == arg.Label.Name {
				return idx
			}
		}

		return -1
	}

	return fallback
}

func (state *analyzer) lowerTupleExhaustPat(pat *ast.Pattern, targetType *Type) mPat {
	if !targetType.IsTuple() || targetType.Struct == nil {
		return wildPat()
	}

	fields := targetType.Struct.Fields
	subPats := wildPats(len(fields))

	for idx, elem := range pat.TupleElems {
		if idx < len(fields) {
			subPats[idx] = state.lowerExhaustPattern(elem, fields[idx].Type)
		}
	}

	ctor := newBaseCtor(ctorStruct, len(fields))
	ctor.structInfo = targetType.Struct

	return mPat{ctor: ctor, args: subPats}
}

func (state *analyzer) lowerSliceExhaustPat(pat *ast.Pattern, targetType *Type) mPat {
	if targetType.Kind == TypeArray {
		return state.lowerArrayExhaustPat(pat, targetType)
	}

	if !targetType.IsSlice() {
		return wildPat()
	}

	elemType := targetType.SliceElem

	if !pat.HasRest {
		args := make([]mPat, len(pat.SlicePrefix))
		for idx, sub := range pat.SlicePrefix {
			args[idx] = state.lowerExhaustPattern(sub, elemType)
		}

		return mPat{ctor: newBaseCtor(ctorSliceExact, len(args)), args: args}
	}

	args := make([]mPat, 0, len(pat.SlicePrefix)+len(pat.SliceSuffix))
	for _, sub := range pat.SlicePrefix {
		args = append(args, state.lowerExhaustPattern(sub, elemType))
	}

	for _, sub := range pat.SliceSuffix {
		args = append(args, state.lowerExhaustPattern(sub, elemType))
	}

	ctor := newBaseCtor(ctorSliceRest, len(args))
	ctor.slicePre = len(pat.SlicePrefix)
	ctor.sliceSuf = len(pat.SliceSuffix)

	return mPat{ctor: ctor, args: args}
}

func (state *analyzer) lowerArrayExhaustPat(pat *ast.Pattern, targetType *Type) mPat {
	arrLen, ok := safeArrayPatLen(targetType.ArrayLen)
	if !ok || len(pat.SlicePrefix)+len(pat.SliceSuffix) > arrLen {
		return mPat{ctor: newBaseCtor(ctorEmpty, 0), args: nil}
	}

	if !pat.HasRest && len(pat.SlicePrefix) != arrLen {
		return mPat{ctor: newBaseCtor(ctorEmpty, 0), args: nil}
	}

	subPats := wildPats(arrLen)
	for idx, sub := range pat.SlicePrefix {
		subPats[idx] = state.lowerExhaustPattern(sub, targetType.ArrayElem)
	}

	sufStart := arrLen - len(pat.SliceSuffix)

	for idx, sub := range pat.SliceSuffix {
		subPats[sufStart+idx] = state.lowerExhaustPattern(sub, targetType.ArrayElem)
	}

	return mPat{ctor: newBaseCtor(ctorArray, arrLen), args: subPats}
}

// findUsefulWitness implements Maranget's U_rec(P, q) returning a concrete witness when q is useful.
func findUsefulWitness(matrix [][]mPat, query []mPat, colTypes []*Type) ([]mPat, bool) {
	if len(matrix) == 0 {
		return materializeQueryWitness(query, colTypes), true
	}

	if len(query) == 0 {
		return nil, false
	}

	head := query[0]
	headType := colTypes[0]

	if head.ctor.kind == ctorWild {
		return findWildHeadWitness(matrix, query, colTypes, headType)
	}

	if head.ctor.kind == ctorIntRange {
		return findIntRangeQueryWitness(matrix, query, colTypes)
	}

	return findCtorHeadWitness(matrix, query, colTypes, head.ctor, head.args)
}

func findCtorHeadWitness(
	matrix [][]mPat,
	query []mPat,
	colTypes []*Type,
	ctor mCtor,
	subArgs []mPat,
) ([]mPat, bool) {
	specMat := specializeMatrix(matrix, ctor, colTypes[0])
	nextQuery := make([]mPat, 0, len(subArgs)+len(query)-1)
	nextQuery = append(nextQuery, subArgs...)
	nextQuery = append(nextQuery, query[1:]...)

	fieldTypes := ctorArgTypes(ctor, colTypes[0])
	nextTypes := make([]*Type, 0, len(fieldTypes)+len(colTypes)-1)
	nextTypes = append(nextTypes, fieldTypes...)
	nextTypes = append(nextTypes, colTypes[1:]...)

	witness, useful := findUsefulWitness(specMat, nextQuery, nextTypes)
	if !useful {
		return nil, false
	}

	return reconstructCtorWitness(ctor, len(fieldTypes), witness), true
}

func reconstructCtorWitness(ctor mCtor, arity int, witness []mPat) []mPat {
	ctorArgs := slices.Clone(witness[:arity])
	rest := witness[arity:]
	out := make([]mPat, 0, 1+len(rest))
	out = append(out, mPat{ctor: ctor, args: ctorArgs})
	out = append(out, rest...)

	return out
}

func findWildHeadWitness(
	matrix [][]mPat,
	query []mPat,
	colTypes []*Type,
	headType *Type,
) ([]mPat, bool) {
	if headType != nil && headType.IsNever() {
		return nil, false
	}

	if headType != nil && headType.IsInt() {
		return findIntWildWitness(matrix, query, colTypes, headType.IntKind)
	}

	if headType != nil && headType.IsSlice() {
		return findSliceWildWitness(matrix, query, colTypes, headType)
	}

	allCtors, finite := finiteHeadCtors(headType)
	if finite {
		return findFiniteWildWitness(matrix, query, colTypes, allCtors)
	}

	return findDefaultWildWitness(matrix, query, colTypes, wildPat())
}

func findFiniteWildWitness(
	matrix [][]mPat,
	query []mPat,
	colTypes []*Type,
	allCtors []mCtor,
) ([]mPat, bool) {
	present := collectPresentCtors(matrix)

	missingCtor, hasMissing := findFirstMissingCtor(allCtors, present)
	if hasMissing {
		missingPat := mPat{ctor: missingCtor, args: wildPats(missingCtor.arity)}

		return findDefaultWildWitness(matrix, query, colTypes, missingPat)
	}

	for _, ctor := range allCtors {
		witness, useful := findCtorHeadWitness(matrix, query, colTypes, ctor, wildPats(ctor.arity))
		if useful {
			return witness, true
		}
	}

	return nil, false
}

func findDefaultWildWitness(
	matrix [][]mPat,
	query []mPat,
	colTypes []*Type,
	headWitness mPat,
) ([]mPat, bool) {
	defMat := defaultMatrix(matrix)

	restWitness, useful := findUsefulWitness(defMat, query[1:], colTypes[1:])
	if !useful {
		return nil, false
	}

	out := make([]mPat, 0, 1+len(restWitness))
	out = append(out, headWitness)
	out = append(out, restWitness...)

	return out, true
}

func findIntRangeQueryWitness(matrix [][]mPat, query []mPat, colTypes []*Type) ([]mPat, bool) {
	target := query[0].ctor.intRange
	parts := splitIntervalAgainstMatrix(target, matrix)

	for _, subIv := range parts {
		subCtor := newBaseCtor(ctorIntRange, 0)
		subCtor.intRange = subIv
		specMat := specializeMatrix(matrix, subCtor, colTypes[0])

		restWitness, useful := findUsefulWitness(specMat, query[1:], colTypes[1:])
		if useful {
			out := make([]mPat, 0, 1+len(restWitness))
			out = append(out, mPat{ctor: subCtor, args: nil})
			out = append(out, restWitness...)

			return out, true
		}
	}

	return nil, false
}

func findIntWildWitness(
	matrix [][]mPat,
	query []mPat,
	colTypes []*Type,
	kind IntKind,
) ([]mPat, bool) {
	domain := intKindDomain(kind)
	parts := splitIntervalAgainstMatrix(domain, matrix)

	for _, subIv := range parts {
		subCtor := newBaseCtor(ctorIntRange, 0)
		subCtor.intRange = subIv
		specMat := specializeMatrix(matrix, subCtor, colTypes[0])

		restWitness, useful := findUsefulWitness(specMat, query[1:], colTypes[1:])
		if useful {
			out := make([]mPat, 0, 1+len(restWitness))
			out = append(out, mPat{ctor: subCtor, args: nil})
			out = append(out, restWitness...)

			return out, true
		}
	}

	return nil, false
}

func findSliceWildWitness(
	matrix [][]mPat,
	query []mPat,
	colTypes []*Type,
	headType *Type,
) ([]mPat, bool) {
	maxLen := 0
	hasRest := false

	for _, row := range matrix {
		head := row[0].ctor
		if head.kind == ctorSliceExact && head.arity > maxLen {
			maxLen = head.arity
		}

		if head.kind == ctorSliceRest {
			hasRest = true

			if head.slicePre+head.sliceSuf > maxLen {
				maxLen = head.slicePre + head.sliceSuf
			}
		}
	}

	for length := 0; length <= maxLen; length++ {
		exactCtor := newBaseCtor(ctorSliceExact, length)
		witness, useful := findCtorHeadWitness(matrix, query, colTypes, exactCtor, wildPats(length))

		if useful {
			return witness, true
		}
	}

	if !hasRest {
		restCtor := newBaseCtor(ctorSliceRest, maxLen+1)
		restCtor.slicePre = maxLen + 1

		return findDefaultWildWitness(matrix, query, colTypes, mPat{ctor: restCtor, args: wildPats(maxLen + 1)})
	}

	openLen := maxLen + 1
	openCtor := newBaseCtor(ctorSliceExact, openLen)
	witness, useful := findCtorHeadWitness(matrix, query, colTypes, openCtor, wildPats(openLen))

	if !useful {
		return nil, false
	}

	_ = headType

	return witness, true
}

func safeArrayPatLen(length uint64) (int, bool) {
	if length > math.MaxInt {
		return 0, false
	}

	return int(length), true
}

func finiteHeadCtors(typ *Type) ([]mCtor, bool) {
	if typ == nil || typ.IsInvalid() {
		return nil, false
	}

	switch typ.Kind {
	case TypeBool:
		return boolHeadCtors(), true
	case TypeEnum:
		return enumHeadCtors(typ.Enum)
	case TypeStruct:
		return structHeadCtors(typ.Struct)
	case TypeArray:
		arrLen, ok := safeArrayPatLen(typ.ArrayLen)
		if !ok {
			return nil, false
		}

		return []mCtor{newBaseCtor(ctorArray, arrLen)}, true
	case TypeInvalid, TypeVoid, TypeNever, TypeInt, TypeFloat, TypeSlice, TypePointer,
		TypeDistinct, TypeFunc, TypeTypeParam, TypeTrait, TypeDynTrait, TypeConstVal, TypeModule, TypeMeta:
		return nil, false
	}

	return nil, false
}

func boolHeadCtors() []mCtor {
	cFalse := newBaseCtor(ctorBool, 0)
	cFalse.boolVal = false
	cTrue := newBaseCtor(ctorBool, 0)
	cTrue.boolVal = true

	return []mCtor{cFalse, cTrue}
}

func enumHeadCtors(enumInfo *EnumInfo) ([]mCtor, bool) {
	if enumInfo == nil {
		return nil, false
	}

	ctors := make([]mCtor, len(enumInfo.Variants))

	for idx, variant := range enumInfo.Variants {
		ctor := newBaseCtor(ctorEnum, len(variant.Fields))
		ctor.enumInfo = enumInfo
		ctor.variantIdx = idx
		ctor.variantName = variant.Name
		ctors[idx] = ctor
	}

	return ctors, true
}

func structHeadCtors(structInfo *StructInfo) ([]mCtor, bool) {
	if structInfo == nil {
		return nil, false
	}

	ctor := newBaseCtor(ctorStruct, len(structInfo.Fields))
	ctor.structInfo = structInfo

	return []mCtor{ctor}, true
}

func collectPresentCtors(matrix [][]mPat) []mCtor {
	var present []mCtor

	for _, row := range matrix {
		if row[0].ctor.kind == ctorWild {
			continue
		}

		if !containsCtor(present, row[0].ctor) {
			present = append(present, row[0].ctor)
		}
	}

	return present
}

func findFirstMissingCtor(allCtors, present []mCtor) (mCtor, bool) {
	for _, ctor := range allCtors {
		if !containsCtor(present, ctor) {
			return ctor, true
		}
	}

	return newBaseCtor(ctorWild, 0), false
}

func containsCtor(list []mCtor, target mCtor) bool {
	for _, item := range list {
		if ctorsEqual(item, target) {
			return true
		}
	}

	return false
}

func ctorsEqual(left, right mCtor) bool {
	if left.kind != right.kind {
		return false
	}

	switch left.kind {
	case ctorBool:
		return left.boolVal == right.boolVal
	case ctorEnum:
		return left.variantIdx == right.variantIdx
	case ctorStruct, ctorArray:
		return true
	case ctorSliceExact:
		return left.arity == right.arity
	case ctorString:
		return left.strVal == right.strVal
	case ctorFloat:
		return left.floatVal == right.floatVal
	case ctorWild, ctorEmpty, ctorSliceRest, ctorIntRange, ctorOpaque:
		return false
	}

	return false
}

func specializeMatrix(matrix [][]mPat, ctor mCtor, colType *Type) [][]mPat {
	var out [][]mPat

	for _, row := range matrix {
		if expanded, ok := specializeRow(row, ctor, colType); ok {
			out = append(out, expanded)
		}
	}

	return out
}

func specializeRow(row []mPat, ctor mCtor, _ *Type) ([]mPat, bool) {
	head := row[0]
	tail := row[1:]

	if head.ctor.kind == ctorWild {
		return prependPats(wildPats(ctor.arity), tail), true
	}

	if ctor.kind == ctorIntRange && head.ctor.kind == ctorIntRange {
		if intervalContains(head.ctor.intRange, ctor.intRange) {
			return tail, true
		}

		return nil, false
	}

	if ctor.kind == ctorSliceExact && head.ctor.kind == ctorSliceRest {
		minLen := head.ctor.slicePre + head.ctor.sliceSuf
		if ctor.arity < minLen {
			return nil, false
		}

		midWilds := ctor.arity - minLen
		expanded := make([]mPat, 0, ctor.arity)
		expanded = append(expanded, head.args[:head.ctor.slicePre]...)
		expanded = append(expanded, wildPats(midWilds)...)
		expanded = append(expanded, head.args[head.ctor.slicePre:]...)

		return prependPats(expanded, tail), true
	}

	if ctorsEqual(head.ctor, ctor) {
		return prependPats(head.args, tail), true
	}

	return nil, false
}

func prependPats(prefix, tail []mPat) []mPat {
	res := make([]mPat, 0, len(prefix)+len(tail))
	res = append(res, prefix...)
	res = append(res, tail...)

	return res
}

func defaultMatrix(matrix [][]mPat) [][]mPat {
	var out [][]mPat

	for _, row := range matrix {
		if row[0].ctor.kind == ctorWild {
			out = append(out, row[1:])
		}
	}

	return out
}

func ctorArgTypes(ctor mCtor, colType *Type) []*Type {
	switch ctor.kind {
	case ctorEnum:
		return enumCtorArgTypes(ctor)
	case ctorStruct:
		return structCtorArgTypes(ctor)
	case ctorArray:
		return repeatType(colType.ArrayElem, ctor.arity)
	case ctorSliceExact, ctorSliceRest:
		return repeatType(colType.SliceElem, ctor.arity)
	case ctorWild, ctorEmpty, ctorBool, ctorIntRange, ctorString, ctorFloat, ctorOpaque:
		return nil
	}

	return nil
}

func enumCtorArgTypes(ctor mCtor) []*Type {
	if ctor.enumInfo == nil || ctor.variantIdx >= len(ctor.enumInfo.Variants) {
		return nil
	}

	fields := ctor.enumInfo.Variants[ctor.variantIdx].Fields
	res := make([]*Type, len(fields))

	for idx, field := range fields {
		res[idx] = field.Type
	}

	return res
}

func structCtorArgTypes(ctor mCtor) []*Type {
	if ctor.structInfo == nil {
		return nil
	}

	res := make([]*Type, len(ctor.structInfo.Fields))

	for idx, field := range ctor.structInfo.Fields {
		res[idx] = field.Type
	}

	return res
}

func repeatType(typ *Type, count int) []*Type {
	if count <= 0 {
		return nil
	}

	res := make([]*Type, count)
	for idx := range count {
		res[idx] = typ
	}

	return res
}

func materializeQueryWitness(query []mPat, _ []*Type) []mPat {
	return slices.Clone(query)
}

func intKindDomain(kind IntKind) intInterval {
	if kind.IsSigned() {
		return intInterval{
			signed: true,
			kind:   kind,
			loS:    kind.MinSigned(),
			hiS:    maxSignedForKind(kind),
			loU:    0,
			hiU:    0,
		}
	}

	hi := uint64(math.MaxUint64)
	if width := kind.BitWidth(); width > 0 && width < bitWidth64 {
		hi = (uint64(1) << uint(width)) - 1
	}

	return intInterval{signed: false, kind: kind, loS: 0, hiS: 0, loU: 0, hiU: hi}
}

func maxSignedForKind(kind IntKind) int64 {
	switch kind {
	case Int8:
		return math.MaxInt8
	case Int16:
		return math.MaxInt16
	case Int32:
		return math.MaxInt32
	case Int64, ISize:
		return math.MaxInt64
	case IntInvalid, UInt8, UInt16, UInt32, UInt64, USize, intKindCount:
		return 0
	}

	return 0
}

func intervalContains(outer, inner intInterval) bool {
	if outer.signed {
		return outer.loS <= inner.loS && inner.hiS <= outer.hiS
	}

	return outer.loU <= inner.loU && inner.hiU <= outer.hiU
}

func splitIntervalAgainstMatrix(target intInterval, matrix [][]mPat) []intInterval {
	if target.signed {
		return splitSignedInterval(target, matrix)
	}

	return splitUnsignedInterval(target, matrix)
}

func splitSignedInterval(target intInterval, matrix [][]mPat) []intInterval {
	cuts := []int64{target.loS}

	for _, row := range matrix {
		if row[0].ctor.kind != ctorIntRange {
			continue
		}

		interval := row[0].ctor.intRange
		if interval.hiS < target.loS || interval.loS > target.hiS {
			continue
		}

		if interval.loS > target.loS {
			cuts = append(cuts, interval.loS)
		}

		if interval.hiS < target.hiS {
			cuts = append(cuts, interval.hiS+1)
		}
	}

	slices.Sort(cuts)
	cuts = slices.Compact(cuts)

	parts := make([]intInterval, 0, len(cuts))

	for idx, start := range cuts {
		end := target.hiS
		if idx+1 < len(cuts) {
			end = cuts[idx+1] - 1
		}

		parts = append(parts, intInterval{
			signed: true,
			kind:   target.kind,
			loS:    start,
			hiS:    end,
			loU:    0,
			hiU:    0,
		})
	}

	return parts
}

func splitUnsignedInterval(target intInterval, matrix [][]mPat) []intInterval {
	cuts := []uint64{target.loU}

	for _, row := range matrix {
		if row[0].ctor.kind != ctorIntRange {
			continue
		}

		interval := row[0].ctor.intRange
		if interval.hiU < target.loU || interval.loU > target.hiU {
			continue
		}

		if interval.loU > target.loU {
			cuts = append(cuts, interval.loU)
		}

		if interval.hiU < target.hiU {
			cuts = append(cuts, interval.hiU+1)
		}
	}

	slices.Sort(cuts)
	cuts = slices.Compact(cuts)

	parts := make([]intInterval, 0, len(cuts))

	for idx, start := range cuts {
		end := target.hiU
		if idx+1 < len(cuts) {
			end = cuts[idx+1] - 1
		}

		parts = append(parts, intInterval{
			signed: false,
			kind:   target.kind,
			loS:    0,
			hiS:    0,
			loU:    start,
			hiU:    end,
		})
	}

	return parts
}

func formatWitnessPat(pat mPat, typ *Type) string {
	switch pat.ctor.kind {
	case ctorWild, ctorEmpty, ctorOpaque:
		return "_"
	case ctorBool:
		return strconv.FormatBool(pat.ctor.boolVal)
	case ctorIntRange:
		return formatIntIntervalWitness(pat.ctor.intRange)
	case ctorString:
		return strconv.Quote(pat.ctor.strVal)
	case ctorFloat:
		return strconv.FormatFloat(pat.ctor.floatVal, 'g', -1, 64)
	case ctorEnum:
		return formatEnumWitness(pat)
	case ctorStruct:
		return formatStructWitness(pat)
	case ctorArray, ctorSliceExact, ctorSliceRest:
		return formatSliceWitness(pat, typ)
	}

	return "_"
}

func formatIntIntervalWitness(interval intInterval) string {
	if interval.signed {
		if interval.loS == interval.hiS {
			return strconv.FormatInt(interval.loS, 10)
		}

		return fmt.Sprintf("%d..=%d", interval.loS, interval.hiS)
	}

	if interval.loU == interval.hiU {
		return strconv.FormatUint(interval.loU, 10)
	}

	return fmt.Sprintf("%d..=%d", interval.loU, interval.hiU)
}

func formatEnumWitness(pat mPat) string {
	name := pat.ctor.variantName
	if pat.ctor.enumInfo != nil {
		name = pat.ctor.enumInfo.Name + "." + name
	}

	if len(pat.args) == 0 {
		return name
	}

	parts := make([]string, len(pat.args))

	var fields []*ParamInfo

	if pat.ctor.enumInfo != nil && pat.ctor.variantIdx < len(pat.ctor.enumInfo.Variants) {
		fields = pat.ctor.enumInfo.Variants[pat.ctor.variantIdx].Fields
	}

	for idx, arg := range pat.args {
		var fType *Type
		if idx < len(fields) {
			fType = fields[idx].Type
		}

		parts[idx] = formatWitnessPat(arg, fType)
	}

	return name + "(" + strings.Join(parts, ", ") + ")"
}

func formatStructWitness(pat mPat) string {
	if pat.ctor.structInfo == nil {
		return "_"
	}

	if pat.ctor.structInfo.IsTuple {
		parts := make([]string, len(pat.args))

		for idx, arg := range pat.args {
			var fType *Type
			if idx < len(pat.ctor.structInfo.Fields) {
				fType = pat.ctor.structInfo.Fields[idx].Type
			}

			parts[idx] = formatWitnessPat(arg, fType)
		}

		if len(parts) == 1 {
			return "(" + parts[0] + ",)"
		}

		return "(" + strings.Join(parts, ", ") + ")"
	}

	parts := make([]string, len(pat.args))

	for idx, arg := range pat.args {
		field := pat.ctor.structInfo.Fields[idx]
		parts[idx] = field.Name + ": " + formatWitnessPat(arg, field.Type)
	}

	return pat.ctor.structInfo.Name + "(" + strings.Join(parts, ", ") + ")"
}

func formatSliceWitness(pat mPat, typ *Type) string {
	var elemType *Type
	if typ != nil && typ.IsSlice() {
		elemType = typ.SliceElem
	} else if typ != nil && typ.Kind == TypeArray {
		elemType = typ.ArrayElem
	}

	parts := make([]string, 0, len(pat.args)+1)

	for idx, arg := range pat.args {
		if pat.ctor.kind == ctorSliceRest && idx == pat.ctor.slicePre {
			parts = append(parts, "..")
		}

		parts = append(parts, formatWitnessPat(arg, elemType))
	}

	if pat.ctor.kind == ctorSliceRest && pat.ctor.sliceSuf == 0 {
		parts = append(parts, "..")
	}

	return "[" + strings.Join(parts, ", ") + "]"
}
