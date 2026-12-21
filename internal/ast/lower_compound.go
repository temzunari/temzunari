package ast

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	diagCodeInvalidFloatLit = "E0210"
	diagCodeInvalidByteLit  = "E0211"

	floatSuffixWidth = 3
	maxASCIIByte     = 0x7f
	bitSizeFloat32   = 32
	bitSizeFloat64   = 64
)

func (lower *lowerer) lowerFloatLit(tok *cst.Token, syntax *cst.Node) Expr {
	raw := lower.tokenText(tok)
	litSpan := tok.Span()

	var (
		suffix    FloatSuffix
		digitsRaw string
	)

	switch {
	case strings.HasSuffix(raw, "f32"):
		suffix = FloatSuffixF32
		digitsRaw = raw[:len(raw)-floatSuffixWidth]
	case strings.HasSuffix(raw, "f64"):
		suffix = FloatSuffixF64
		digitsRaw = raw[:len(raw)-floatSuffixWidth]
	default:
		lower.reportError(
			diagCodeInvalidFloatLit,
			fmt.Sprintf("floating-point literal `%s` requires an explicit `f32` or `f64` suffix", raw),
			"missing float type suffix",
			"add `f32` or `f64` suffix",
			litSpan,
		)

		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	if !lower.validateFloatUnderscores(raw, digitsRaw, litSpan) {
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	cleaned := strings.ReplaceAll(digitsRaw, "_", "")
	bitSize := bitSizeFloat64

	if suffix == FloatSuffixF32 {
		bitSize = bitSizeFloat32
	}

	val, err := strconv.ParseFloat(cleaned, bitSize)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		lower.reportError(
			diagCodeInvalidFloatLit,
			fmt.Sprintf("invalid floating-point literal `%s`", raw),
			"malformed or out-of-range float literal",
			"",
			litSpan,
		)

		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	return &FloatLit{
		Base:   newBase(litSpan, syntax),
		Raw:    raw,
		Value:  val,
		Suffix: suffix,
	}
}

func (lower *lowerer) validateFloatUnderscores(raw, digitsRaw string, litSpan source.Span) bool {
	if doubleIdx := strings.Index(digitsRaw, "__"); doubleIdx >= 0 {
		badSpan := subSpan(litSpan, doubleIdx, doubleIdx+radixPrefixWidth)
		lower.reportError(
			diagCodeInvalidFloatLit,
			fmt.Sprintf("consecutive underscores in floating-point literal `%s`", raw),
			"use only a single `_` between digits",
			"",
			badSpan,
		)

		return false
	}

	for idx := range len(digitsRaw) {
		if digitsRaw[idx] != '_' {
			continue
		}

		if idx == len(digitsRaw)-1 {
			badSpan := subSpan(litSpan, idx, idx+1)
			lower.reportError(
				diagCodeInvalidFloatLit,
				fmt.Sprintf("trailing underscore before suffix in floating-point literal `%s`", raw),
				"remove `_` immediately before the float suffix",
				"",
				badSpan,
			)

			return false
		}

		if idx == 0 || !isDecimalDigitByte(digitsRaw[idx-1]) || !isDecimalDigitByte(digitsRaw[idx+1]) {
			badSpan := subSpan(litSpan, idx, idx+1)
			lower.reportError(
				diagCodeInvalidFloatLit,
				fmt.Sprintf("invalid underscore placement in floating-point literal `%s`", raw),
				"`_` must separate decimal digits",
				"",
				badSpan,
			)

			return false
		}
	}

	return true
}

func (lower *lowerer) lowerByteLit(tok *cst.Token, syntax *cst.Node) Expr {
	raw := lower.tokenText(tok)
	litSpan := tok.Span()

	if len(raw) < minQuotedStringLen || raw[0] != '\'' || raw[len(raw)-1] != '\'' {
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	inner := raw[1 : len(raw)-1]
	if len(inner) == 0 {
		lower.reportError(
			diagCodeInvalidByteLit,
			"empty byte literal",
			"byte literal must contain a single ASCII character or escape",
			"",
			litSpan,
		)

		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	val, ok := lower.decodeByteLiteralInner(inner, litSpan)
	if !ok {
		return &BadExpr{Base: newBase(litSpan, syntax)}
	}

	return &ByteLit{
		Base:  newBase(litSpan, syntax),
		Raw:   raw,
		Value: val,
	}
}

func (lower *lowerer) decodeByteLiteralInner(inner string, litSpan source.Span) (byte, bool) {
	if inner[0] != '\\' {
		if len(inner) != 1 || inner[0] > maxASCIIByte {
			lower.reportError(
				diagCodeInvalidByteLit,
				"byte literal must represent a single ASCII byte",
				"expected a single ASCII character",
				"",
				litSpan,
			)

			return 0, false
		}

		return inner[0], true
	}

	if len(inner) == singleByteEscapeStep && inner[1] == '\'' {
		return '\'', true
	}

	decoded, nextIdx, ok := lower.decodeEscape(inner, 0, 1, litSpan)
	if !ok {
		return 0, false
	}

	if nextIdx != len(inner) || len(decoded) != 1 {
		lower.reportError(
			diagCodeInvalidByteLit,
			"byte literal must decode to a single byte",
			"expected a single byte escape",
			"",
			litSpan,
		)

		return 0, false
	}

	return decoded[0], true
}

func (lower *lowerer) lowerAttributes(node *cst.Node) []*Attribute {
	if node == nil {
		return nil
	}

	var attrs []*Attribute

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodeAttribute {
			attrs = append(attrs, lower.lowerAttribute(child))
		}
	}

	return attrs
}

func (lower *lowerer) lowerAttribute(node *cst.Node) *Attribute {
	_, isFile := node.FirstToken(lexer.TokenBang)
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	var arg Expr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() {
			arg = lower.lowerExpr(child)

			break
		}
	}

	return &Attribute{
		Base:   newBase(trimmedNodeSpan(node), node),
		IsFile: isFile,
		Name:   lower.lowerIdent(nameTok, hasName),
		Arg:    arg,
	}
}

func (lower *lowerer) lowerWhereClause(node *cst.Node) []*WherePredicate {
	whereNode, ok := node.FirstChildNode(cst.NodeWhereClause)
	if !ok {
		return nil
	}

	var preds []*WherePredicate

	for _, child := range whereNode.ChildNodes() {
		if child.Kind() != cst.NodeWherePredicate {
			continue
		}

		targetTok, hasTarget := child.FirstToken(lexer.TokenIdent)

		var bounds []*TraitBound

		for _, boundNode := range child.ChildNodes() {
			if boundNode.Kind() == cst.NodeTraitBound {
				bounds = append(bounds, lower.lowerTraitBound(boundNode))
			}
		}

		preds = append(preds, &WherePredicate{
			Base:   newBase(trimmedNodeSpan(child), child),
			Target: lower.lowerIdent(targetTok, hasTarget),
			Bounds: bounds,
		})
	}

	return preds
}

func (lower *lowerer) lowerTraitBound(node *cst.Node) *TraitBound {
	var (
		named *NamedType
		fnTyp *FuncType
	)

	for _, child := range node.ChildNodes() {
		if namedNode, ok := cst.AsNamedType(child); ok {
			named = lower.lowerNamedType(namedNode)

			break
		}

		if child.Kind() == cst.NodeFuncType {
			fnTyp = lower.lowerFuncType(child)

			break
		}
	}

	return &TraitBound{
		Base:  newBase(trimmedNodeSpan(node), node),
		Named: named,
		Func:  fnTyp,
	}
}

func (lower *lowerer) lowerTypeArgListWithAssoc(list cst.TypeArgList, present bool) ([]TypeExpr, []*AssocTypeBinding) {
	if !present || list.Syntax() == nil {
		return nil, nil
	}

	var (
		types    []TypeExpr
		bindings []*AssocTypeBinding
	)

	for _, child := range list.Syntax().ChildNodes() {
		if child.Kind() == cst.NodeAssocTypeBinding {
			bindings = append(bindings, lower.lowerAssocTypeBinding(child))

			continue
		}

		if child.Kind().IsType() {
			types = append(types, lower.lowerType(child))
		}
	}

	return types, bindings
}

func (lower *lowerer) lowerAssocTypeBinding(node *cst.Node) *AssocTypeBinding {
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	var typ TypeExpr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsType() {
			typ = lower.lowerType(child)

			break
		}
	}

	if typ == nil {
		typ = &BadType{Base: newBase(trimmedNodeSpan(node), node)}
	}

	return &AssocTypeBinding{
		Base: newBase(trimmedNodeSpan(node), node),
		Name: lower.lowerIdent(nameTok, hasName),
		Type: typ,
	}
}

func (lower *lowerer) lowerEnumType(node *cst.Node) *EnumType {
	var variants []*EnumVariant

	for _, child := range node.ChildNodes() {
		if child.Kind() != cst.NodeEnumVariant {
			continue
		}

		nameTok, hasName := child.FirstToken(lexer.TokenIdent)
		paramListNode, hasParams := child.FirstChildNode(cst.NodeParamList)

		var fields []*Param

		if hasParams {
			paramList, _ := cst.AsParamList(paramListNode)
			fields = lower.lowerParamList(paramList, true)
		}

		variants = append(variants, &EnumVariant{
			Base:   newBase(trimmedNodeSpan(child), child),
			Name:   lower.lowerIdent(nameTok, hasName),
			Fields: fields,
		})
	}

	return &EnumType{
		Base:     newBase(trimmedNodeSpan(node), node),
		Variants: variants,
	}
}

func (lower *lowerer) lowerArrayType(node *cst.Node) *ArrayType {
	var (
		lenExpr Expr
		elem    TypeExpr
	)

	for _, child := range node.ChildNodes() {
		if lenExpr == nil && child.Kind().IsExpr() {
			lenExpr = lower.lowerExpr(child)

			continue
		}

		if elem == nil && child.Kind().IsType() {
			elem = lower.lowerType(child)
		}
	}

	if lenExpr == nil {
		lenExpr = &BadExpr{Base: newBase(trimmedNodeSpan(node), node)}
	}

	if elem == nil {
		elem = &BadType{Base: newBase(trimmedNodeSpan(node), node)}
	}

	return &ArrayType{
		Base: newBase(trimmedNodeSpan(node), node),
		Len:  lenExpr,
		Elem: elem,
	}
}

func (lower *lowerer) lowerPointerType(node *cst.Node) *PointerType {
	_, isConst := node.FirstToken(lexer.TokenKeywordConst)

	var elem TypeExpr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsType() {
			elem = lower.lowerType(child)

			break
		}
	}

	if elem == nil {
		elem = &BadType{Base: newBase(trimmedNodeSpan(node), node)}
	}

	return &PointerType{
		Base:    newBase(trimmedNodeSpan(node), node),
		Const:   isConst,
		IsMulti: false,
		Elem:    elem,
	}
}

func (lower *lowerer) lowerMultiPointerType(node *cst.Node) *PointerType {
	_, isConst := node.FirstToken(lexer.TokenKeywordConst)

	var elem TypeExpr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsType() {
			elem = lower.lowerType(child)

			break
		}
	}

	if elem == nil {
		elem = &BadType{Base: newBase(trimmedNodeSpan(node), node)}
	}

	return &PointerType{
		Base:    newBase(trimmedNodeSpan(node), node),
		Const:   isConst,
		IsMulti: true,
		Elem:    elem,
	}
}

func (lower *lowerer) lowerDynTraitType(node *cst.Node) *DynTraitType {
	var trait *NamedType

	if namedNode, ok := node.FirstChildNode(cst.NodeNamedType); ok {
		if typed, ok := cst.AsNamedType(namedNode); ok {
			trait = lower.lowerNamedType(typed)
		}
	}

	return &DynTraitType{
		Base:  newBase(trimmedNodeSpan(node), node),
		Trait: trait,
	}
}

func (lower *lowerer) lowerConstArgType(node *cst.Node) *ConstArgType {
	var expr Expr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() {
			expr = lower.lowerExpr(child)

			break
		}
	}

	if expr == nil {
		expr = &BadExpr{Base: newBase(trimmedNodeSpan(node), node)}
	}

	return &ConstArgType{
		Base: newBase(trimmedNodeSpan(node), node),
		Expr: expr,
	}
}

func (lower *lowerer) lowerFuncType(node *cst.Node) *FuncType {
	var (
		params     []*Param
		returnType TypeExpr
	)

	if paramListNode, ok := node.FirstChildNode(cst.NodeParamList); ok {
		paramList, _ := cst.AsParamList(paramListNode)
		params = lower.lowerParamList(paramList, true)
	}

	if retNode, ok := node.FirstChildNode(cst.NodeReturnType); ok {
		retClause, _ := cst.AsReturnType(retNode)
		if retTypeNode, hasType := retClause.Type(); hasType {
			returnType = lower.lowerType(retTypeNode)
		} else {
			returnType = &BadType{Base: newBase(trimmedNodeSpan(retNode), retNode)}
		}
	}

	return &FuncType{
		Base:       newBase(trimmedNodeSpan(node), node),
		Params:     params,
		ReturnType: returnType,
	}
}

func (lower *lowerer) lowerAssocTypeDecl(node *cst.Node) *AssocTypeDecl {
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	var typ TypeExpr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsType() {
			typ = lower.lowerType(child)

			break
		}
	}

	return &AssocTypeDecl{
		Base:       newBase(trimmedNodeSpan(node), node),
		Attributes: lower.lowerAttributes(node),
		Name:       lower.lowerIdent(nameTok, hasName),
		Type:       typ,
	}
}

func (lower *lowerer) lowerTraitDecl(node *cst.Node) *TraitDecl {
	_, isPublic := node.FirstToken(lexer.TokenKeywordPublic)
	_, isPackage := node.FirstToken(lexer.TokenKeywordPackage)
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	var (
		typeParams  []*TypeParam
		superTraits []*TraitBound
		assocTypes  []*AssocTypeDecl
		methods     []*FunctionDecl
	)

	for _, child := range node.ChildNodes() {
		kind := child.Kind()

		if kind == cst.NodeTypeParamList {
			tpList, _ := cst.AsTypeParamList(child)
			typeParams = lower.lowerTypeParamList(tpList, true)

			continue
		}

		if kind == cst.NodeTraitBound {
			superTraits = append(superTraits, lower.lowerTraitBound(child))

			continue
		}

		if kind == cst.NodeAssocTypeDecl {
			assocTypes = append(assocTypes, lower.lowerAssocTypeDecl(child))

			continue
		}

		if kind == cst.NodeFunctionDecl {
			fnDecl, _ := cst.AsFunctionDecl(child)
			methods = append(methods, lower.lowerFunctionDecl(fnDecl))
		}
	}

	return &TraitDecl{
		Base:           newBase(trimmedNodeSpan(node), node),
		Attributes:     lower.lowerAttributes(node),
		Public:         isPublic,
		PackageVisible: isPackage,
		Name:           lower.lowerIdent(nameTok, hasName),
		TypeParams:  typeParams,
		SuperTraits: superTraits,
		Where:       lower.lowerWhereClause(node),
		AssocTypes:  assocTypes,
		Methods:     methods,
	}
}

func (lower *lowerer) lowerImplementDecl(node *cst.Node) *ImplementDecl {
	var (
		typeParams []*TypeParam
		typesSeen  []TypeExpr
		assocTypes []*AssocTypeDecl
		methods    []*FunctionDecl
	)

	for _, child := range node.ChildNodes() {
		switch {
		case child.Kind() == cst.NodeTypeParamList:
			tpList, _ := cst.AsTypeParamList(child)
			typeParams = lower.lowerTypeParamList(tpList, true)
		case child.Kind().IsType():
			typesSeen = append(typesSeen, lower.lowerType(child))
		case child.Kind() == cst.NodeAssocTypeDecl:
			assocTypes = append(assocTypes, lower.lowerAssocTypeDecl(child))
		case child.Kind() == cst.NodeFunctionDecl:
			fnDecl, _ := cst.AsFunctionDecl(child)
			methods = append(methods, lower.lowerFunctionDecl(fnDecl))
		}
	}

	var traitType, targetType TypeExpr

	const twoTypesForTraitImpl = 2

	if len(typesSeen) >= twoTypesForTraitImpl {
		traitType = typesSeen[0]
		targetType = typesSeen[1]
	} else if len(typesSeen) == 1 {
		targetType = typesSeen[0]
	}

	span := trimmedNodeSpan(node)
	if targetType == nil {
		targetType = &BadType{Base: newBase(span, node)}
	}

	return &ImplementDecl{
		Base:       newBase(span, node),
		Attributes: lower.lowerAttributes(node),
		TypeParams: typeParams,
		Trait:      traitType,
		Target:     targetType,
		Where:      lower.lowerWhereClause(node),
		AssocTypes: assocTypes,
		Methods:    methods,
	}
}

func (lower *lowerer) lowerStaticIfDecl(node *cst.Node) *StaticIfDecl {
	var (
		cond      Expr
		blocks    []*cst.Node
		elseIf    *StaticIfDecl
		thenDecls []Decl
		elseDecls []Decl
	)

	for _, child := range node.ChildNodes() {
		switch {
		case cond == nil && child.Kind().IsExpr():
			cond = lower.lowerExpr(child)
		case child.Kind() == cst.NodeBlock:
			blocks = append(blocks, child)
		case child.Kind() == cst.NodeStaticIfDecl:
			elseIf = lower.lowerStaticIfDecl(child)
		}
	}

	if len(blocks) >= 1 {
		thenDecls = lower.lowerDeclBlockChildren(blocks[0])
	}

	const twoBlocksWithElse = 2
	if len(blocks) >= twoBlocksWithElse {
		elseDecls = lower.lowerDeclBlockChildren(blocks[1])
	}

	span := trimmedNodeSpan(node)
	if cond == nil {
		cond = &BadExpr{Base: newBase(span, node)}
	}

	return &StaticIfDecl{
		Base:       newBase(span, node),
		Attributes: lower.lowerAttributes(node),
		Cond:       cond,
		Then:       thenDecls,
		ElseIf:     elseIf,
		Else:       elseDecls,
	}
}

func (lower *lowerer) lowerDeclBlockChildren(block *cst.Node) []Decl {
	children := block.ChildNodes()
	decls := make([]Decl, 0, len(children))

	for _, child := range children {
		decls = append(decls, lower.lowerTopLevelDecl(child))
	}

	return decls
}

func (lower *lowerer) lowerStaticSwitchDecl(node *cst.Node) *StaticSwitchDecl {
	var (
		target Expr
		cases  []*StaticSwitchCase
	)

	for _, child := range node.ChildNodes() {
		if target == nil && child.Kind().IsExpr() {
			target = lower.lowerExpr(child)

			continue
		}

		if child.Kind() == cst.NodeStaticSwitchCase {
			cases = append(cases, lower.lowerStaticSwitchCase(child))
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &StaticSwitchDecl{
		Base:       newBase(span, node),
		Attributes: lower.lowerAttributes(node),
		Target:     target,
		Cases:      cases,
	}
}

func (lower *lowerer) lowerStaticSwitchCase(node *cst.Node) *StaticSwitchCase {
	_, isDefault := node.FirstToken(lexer.TokenKeywordDefault)

	var (
		patterns []*Pattern
		decls    []Decl
	)

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodePattern {
			patterns = append(patterns, lower.lowerPattern(child))

			continue
		}

		if child.Kind().IsDecl() {
			decls = append(decls, lower.lowerTopLevelDecl(child))
		}
	}

	return &StaticSwitchCase{
		Base:      newBase(trimmedNodeSpan(node), node),
		IsDefault: isDefault,
		Patterns:  patterns,
		Decls:     decls,
	}
}

func (lower *lowerer) lowerStaticForDecl(node *cst.Node) *StaticForDecl {
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	var (
		iterExpr Expr
		body     []Decl
	)

	for _, child := range node.ChildNodes() {
		if iterExpr == nil && child.Kind().IsExpr() {
			iterExpr = lower.lowerExpr(child)

			continue
		}

		if child.Kind() == cst.NodeBlock {
			body = lower.lowerDeclBlockChildren(child)
		}
	}

	span := trimmedNodeSpan(node)
	if iterExpr == nil {
		iterExpr = &BadExpr{Base: newBase(span, node)}
	}

	return &StaticForDecl{
		Base:       newBase(span, node),
		Attributes: lower.lowerAttributes(node),
		Binding:    lower.lowerIdent(nameTok, hasName),
		Iter:       iterExpr,
		Body:       body,
	}
}

func (lower *lowerer) lowerStaticIfStmt(node *cst.Node) *StaticIfStmt {
	var (
		cond      Expr
		thenBlock *BlockStmt
		elseIf    *StaticIfStmt
		elseBlock *BlockStmt
	)

	for _, child := range node.ChildNodes() {
		if cond == nil && child.Kind().IsExpr() {
			cond = lower.lowerExpr(child)

			continue
		}

		if child.Kind() == cst.NodeStaticIfStmt {
			elseIf = lower.lowerStaticIfStmt(child)

			continue
		}

		if child.Kind() == cst.NodeBlock {
			blockNode, _ := cst.AsBlock(child)
			if thenBlock == nil {
				thenBlock = lower.lowerBlock(blockNode)
			} else {
				elseBlock = lower.lowerBlock(blockNode)
			}
		}
	}

	span := trimmedNodeSpan(node)
	if cond == nil {
		cond = &BadExpr{Base: newBase(span, node)}
	}

	return &StaticIfStmt{
		Base:   newBase(span, node),
		Cond:   cond,
		Then:   thenBlock,
		ElseIf: elseIf,
		Else:   elseBlock,
	}
}

func (lower *lowerer) lowerStaticSwitchStmt(node *cst.Node) *StaticSwitchStmt {
	var (
		target Expr
		cases  []*SwitchCase
	)

	for _, child := range node.ChildNodes() {
		if target == nil && child.Kind().IsExpr() {
			target = lower.lowerExpr(child)

			continue
		}

		if child.Kind() == cst.NodeSwitchCase {
			cases = append(cases, lower.lowerSwitchCase(child, false))
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &StaticSwitchStmt{
		Base:   newBase(span, node),
		Target: target,
		Cases:  cases,
	}
}

func (lower *lowerer) lowerStaticForStmt(node *cst.Node) *StaticForStmt {
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	var (
		iterExpr Expr
		body     *BlockStmt
	)

	for _, child := range node.ChildNodes() {
		if iterExpr == nil && child.Kind().IsExpr() {
			iterExpr = lower.lowerExpr(child)

			continue
		}

		if child.Kind() == cst.NodeBlock {
			blockNode, _ := cst.AsBlock(child)
			body = lower.lowerBlock(blockNode)
		}
	}

	span := trimmedNodeSpan(node)
	if iterExpr == nil {
		iterExpr = &BadExpr{Base: newBase(span, node)}
	}

	return &StaticForStmt{
		Base:    newBase(span, node),
		Binding: lower.lowerIdent(nameTok, hasName),
		Iter:    iterExpr,
		Body:    body,
	}
}

func (lower *lowerer) lowerMacroDecl(node *cst.Node) *MacroDecl {
	_, isPublic := node.FirstToken(lexer.TokenKeywordPublic)
	_, isPackage := node.FirstToken(lexer.TokenKeywordPackage)
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	decl := &MacroDecl{
		Base:           newBase(trimmedNodeSpan(node), node),
		Attributes:     lower.lowerAttributes(node),
		Public:         isPublic,
		PackageVisible: isPackage,
		Name:           lower.lowerIdent(nameTok, hasName),
		TypeParams:   nil,
		Params:       nil,
		Binders:      nil,
		BlockParam:   nil,
		BoundBinders: nil,
		ReturnType:   nil,
		Body:         nil,
	}

	for _, child := range node.ChildNodes() {
		lower.applyMacroDeclChild(child, decl)
	}

	return decl
}

func (lower *lowerer) applyMacroDeclChild(child *cst.Node, decl *MacroDecl) {
	kind := child.Kind()

	if kind == cst.NodeTypeParamList {
		tpList, _ := cst.AsTypeParamList(child)
		decl.TypeParams = lower.lowerTypeParamList(tpList, true)

		return
	}

	if kind == cst.NodeParamList {
		decl.Params = append(decl.Params, lower.lowerMacroParams(child)...)

		return
	}

	if kind == cst.NodeMacroBinderClause {
		decl.Binders = append(decl.Binders, lower.lowerMacroParams(child)...)

		return
	}

	if kind == cst.NodeMacroBlockParam {
		decl.BlockParam, decl.BoundBinders = lower.lowerMacroBlockParam(child)

		return
	}

	if kind == cst.NodeReturnType {
		decl.ReturnType = lower.lowerOptionalReturnType(child)

		return
	}

	if kind == cst.NodeBlock {
		decl.Body = lower.lowerIsolatedBlock(child)
	}
}

func (lower *lowerer) lowerMacroParams(node *cst.Node) []*MacroParam {
	var params []*MacroParam

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodeMacroParam {
			params = append(params, lower.lowerMacroParam(child))
		}
	}

	return params
}

func (lower *lowerer) lowerOptionalReturnType(node *cst.Node) TypeExpr {
	retClause, _ := cst.AsReturnType(node)
	if retTypeNode, hasType := retClause.Type(); hasType {
		return lower.lowerType(retTypeNode)
	}

	return nil
}

func (lower *lowerer) lowerIsolatedBlock(node *cst.Node) *BlockStmt {
	blockNode, _ := cst.AsBlock(node)
	savedDepth := lower.loopDepth
	lower.loopDepth = 0
	body := lower.lowerBlock(blockNode)
	lower.loopDepth = savedDepth

	return body
}

func (lower *lowerer) lowerMacroParam(node *cst.Node) *MacroParam {
	_, variadic := node.FirstToken(lexer.TokenDotDotDot)

	var (
		idents    []*cst.Token
		valueType TypeExpr
	)

	for _, child := range node.NonTriviaChildren() {
		if tok, ok := child.AsToken(); ok && tok.Kind() == lexer.TokenIdent {
			idents = append(idents, tok)
		}

		if sub, ok := child.AsNode(); ok && sub.Kind() == cst.NodeTypeArgList {
			tpList, _ := cst.AsTypeArgList(sub)
			types := lower.lowerTypeArgList(tpList, true)

			if len(types) > 0 {
				valueType = types[0]
			}
		}
	}

	var name, kind Ident
	if len(idents) >= 1 {
		name = lower.lowerIdent(idents[0], true)
	}

	const twoIdentsForNameAndKind = 2
	if len(idents) >= twoIdentsForNameAndKind {
		kind = lower.lowerIdent(idents[1], true)
	}

	return &MacroParam{
		Base:      newBase(trimmedNodeSpan(node), node),
		Variadic:  variadic,
		Name:      name,
		Kind:      kind,
		ValueType: valueType,
	}
}

func (lower *lowerer) lowerMacroBlockParam(node *cst.Node) (*MacroParam, []Ident) {
	var (
		blockParam   *MacroParam
		boundBinders []Ident
	)

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodeMacroParam {
			blockParam = lower.lowerMacroParam(child)

			break
		}
	}

	seenDollar := false

	for _, child := range node.NonTriviaChildren() {
		tok, ok := child.AsToken()
		if !ok {
			continue
		}

		if tok.Kind() == lexer.TokenDollar {
			seenDollar = true

			continue
		}

		if seenDollar && tok.Kind() == lexer.TokenIdent {
			boundBinders = append(boundBinders, lower.lowerIdent(tok, true))
			seenDollar = false
		}
	}

	return blockParam, boundBinders
}

func (lower *lowerer) lowerMacroCallDecl(node *cst.Node) *MacroCallDecl {
	var call *MacroCallExpr

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodeMacroCallExpr {
			call = lower.lowerMacroCallExpr(child)

			break
		}
	}

	return &MacroCallDecl{
		Base: newBase(trimmedNodeSpan(node), node),
		Call: call,
	}
}

type forInState struct {
	label      *Ident
	mutable    bool
	binding    Ident
	iter       Expr
	body       *BlockStmt
	seenFor    bool
	seenBindKw bool
}

func (lower *lowerer) lowerForInStmt(node *cst.Node) *ForInStmt {
	var state forInState

	for _, child := range node.NonTriviaChildren() {
		if tok, ok := child.AsToken(); ok {
			lower.applyForInToken(tok, &state)

			continue
		}

		if sub, ok := child.AsNode(); ok {
			lower.applyForInNode(sub, &state)
		}
	}

	span := trimmedNodeSpan(node)
	if state.iter == nil {
		state.iter = &BadExpr{Base: newBase(span, node)}
	}

	return &ForInStmt{
		Base:    newBase(span, node),
		Label:   state.label,
		Mutable: state.mutable,
		Binding: state.binding,
		Iter:    state.iter,
		Body:    state.body,
	}
}

func (lower *lowerer) applyForInToken(tok *cst.Token, state *forInState) {
	kind := tok.Kind()

	if kind == lexer.TokenKeywordFor {
		state.seenFor = true

		return
	}

	if kind == lexer.TokenKeywordVar && state.seenFor {
		state.mutable = true
		state.seenBindKw = true

		return
	}

	if kind == lexer.TokenKeywordConst && state.seenFor {
		state.mutable = false
		state.seenBindKw = true

		return
	}

	if kind == lexer.TokenIdent {
		lower.applyForInIdent(tok, state)
	}
}

func (lower *lowerer) applyForInIdent(tok *cst.Token, state *forInState) {
	if !state.seenFor && state.label == nil {
		ident := lower.lowerIdent(tok, true)
		state.label = &ident

		return
	}

	if state.seenBindKw && !state.binding.IsValid() {
		state.binding = lower.lowerIdent(tok, true)
	}
}

func (lower *lowerer) applyForInNode(sub *cst.Node, state *forInState) {
	if sub.Kind().IsExpr() && state.iter == nil {
		state.iter = lower.lowerExpr(sub)

		return
	}

	if sub.Kind() == cst.NodeBlock {
		blockNode, _ := cst.AsBlock(sub)
		lower.loopDepth++
		state.body = lower.lowerBlock(blockNode)
		lower.loopDepth--
	}
}

func (lower *lowerer) lowerDeferStmt(node *cst.Node) *DeferStmt {
	_, isErr := node.FirstToken(lexer.TokenKeywordErrdefer)

	var body Stmt

	for _, child := range node.ChildNodes() {
		if child.Kind().IsStmt() {
			body = lower.lowerStmt(child)

			break
		}
	}

	span := trimmedNodeSpan(node)
	if body == nil {
		body = &BadStmt{Base: newBase(span, node)}
	}

	return &DeferStmt{
		Base:  newBase(span, node),
		IsErr: isErr,
		Body:  body,
	}
}

func (lower *lowerer) lowerSwitchStmt(node *cst.Node) *SwitchStmt {
	var (
		target Expr
		cases  []*SwitchCase
	)

	for _, child := range node.ChildNodes() {
		if target == nil && child.Kind().IsExpr() {
			target = lower.lowerExpr(child)

			continue
		}

		if child.Kind() == cst.NodeSwitchCase {
			cases = append(cases, lower.lowerSwitchCase(child, false))
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &SwitchStmt{
		Base:   newBase(span, node),
		Target: target,
		Cases:  cases,
	}
}

func (lower *lowerer) lowerSwitchExpr(node *cst.Node) *SwitchExpr {
	var (
		target Expr
		cases  []*SwitchCase
	)

	for _, child := range node.ChildNodes() {
		if target == nil && child.Kind().IsExpr() {
			target = lower.lowerExpr(child)

			continue
		}

		if child.Kind() == cst.NodeSwitchCase {
			cases = append(cases, lower.lowerSwitchCase(child, true))
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &SwitchExpr{
		Base:   newBase(span, node),
		Target: target,
		Cases:  cases,
	}
}

type switchCaseState struct {
	patterns  []*Pattern
	guard     Expr
	stmts     []Stmt
	valueExpr Expr
	seenColon bool
}

func (lower *lowerer) lowerSwitchCase(node *cst.Node, isExpr bool) *SwitchCase {
	_, isDefault := node.FirstToken(lexer.TokenKeywordDefault)

	var state switchCaseState

	for _, child := range node.NonTriviaChildren() {
		if tok, ok := child.AsToken(); ok {
			if tok.Kind() == lexer.TokenColon {
				state.seenColon = true
			}

			continue
		}

		sub, ok := child.AsNode()
		if !ok {
			continue
		}

		if !state.seenColon {
			lower.applySwitchCaseHeaderNode(sub, &state)

			continue
		}

		lower.applySwitchCaseBodyNode(sub, isExpr, &state)
	}

	return &SwitchCase{
		Base:      newBase(trimmedNodeSpan(node), node),
		IsDefault: isDefault,
		Patterns:  state.patterns,
		Guard:     state.guard,
		Stmts:     state.stmts,
		Value:     state.valueExpr,
	}
}

func (lower *lowerer) applySwitchCaseHeaderNode(sub *cst.Node, state *switchCaseState) {
	if sub.Kind() == cst.NodePattern {
		state.patterns = append(state.patterns, lower.lowerPattern(sub))

		return
	}

	if sub.Kind().IsExpr() {
		state.guard = lower.lowerExpr(sub)
	}
}

func (lower *lowerer) applySwitchCaseBodyNode(sub *cst.Node, isExpr bool, state *switchCaseState) {
	if isExpr {
		if sub.Kind().IsExpr() && state.valueExpr == nil {
			state.valueExpr = lower.lowerExpr(sub)
		}

		return
	}

	if sub.Kind().IsStmt() {
		state.stmts = append(state.stmts, lower.lowerStmt(sub))
	}
}

func (lower *lowerer) lowerPattern(node *cst.Node) *Pattern {
	span := trimmedNodeSpan(node)

	if sliceNode, ok := node.FirstChildNode(cst.NodeSlicePattern); ok {
		return lower.lowerSlicePattern(node, sliceNode, span)
	}

	if tupleNode, ok := node.FirstChildNode(cst.NodeTuplePattern); ok {
		return lower.lowerTuplePattern(node, tupleNode, span)
	}

	if pathNode, ok := node.FirstChildNode(cst.NodePath); ok {
		return lower.lowerPathPattern(node, pathNode, span)
	}

	return lower.lowerLiteralOrRangePattern(node, span)
}

func (lower *lowerer) lowerTuplePattern(parent *cst.Node, tupleNode *cst.Node, span source.Span) *Pattern {
	var elems []*Pattern

	for _, child := range tupleNode.ChildNodes() {
		if child.Kind() == cst.NodePattern {
			elems = append(elems, lower.lowerPattern(child))
		}
	}

	return &Pattern{
		Base:           newBase(span, parent),
		Kind:           PatternTuple,
		IsLeadingDot:   false,
		Name:           Ident{Name: "", Span: zeroSpan()},
		Path:           Path{Segments: nil, Span: zeroSpan()},
		Literal:        nil,
		RangeEnd:       nil,
		RangeExclusive: false,
		HasRest:        false,
		VariantArgs:    nil,
		SlicePrefix:    nil,
		SliceSuffix:    nil,
		TupleElems:     elems,
	}
}

func (lower *lowerer) lowerSlicePattern(parent *cst.Node, sliceNode *cst.Node, span source.Span) *Pattern {
	var (
		prefix  []*Pattern
		suffix  []*Pattern
		hasRest bool
	)

	for _, child := range sliceNode.NonTriviaChildren() {
		if tok, ok := child.AsToken(); ok {
			if tok.Kind() == lexer.TokenDotDot {
				hasRest = true
			}

			continue
		}

		if sub, ok := child.AsNode(); ok && sub.Kind() == cst.NodePattern {
			pat := lower.lowerPattern(sub)
			if !hasRest {
				prefix = append(prefix, pat)
			} else {
				suffix = append(suffix, pat)
			}
		}
	}

	return &Pattern{
		Base:           newBase(span, parent),
		Kind:           PatternSlice,
		Name:           Ident{Name: "", Span: zeroSpan()},
		Path:           Path{Segments: nil, Span: zeroSpan()},
		IsLeadingDot:   false,
		Literal:        nil,
		RangeEnd:       nil,
		RangeExclusive: false,
		HasRest:        hasRest,
		VariantArgs:    nil,
		SlicePrefix:    prefix,
		SliceSuffix:    suffix,
		TupleElems:     nil,
	}
}

func (lower *lowerer) lowerPathPattern(node *cst.Node, pathNode *cst.Node, span source.Span) *Pattern {
	typedPath, _ := cst.AsPath(pathNode)
	path := lower.lowerPath(typedPath, true)
	_, isLeadingDot := node.FirstToken(lexer.TokenDot)
	_, hasRest := node.FirstToken(lexer.TokenDotDot)
	variantArgs := lower.lowerVariantPatternArgs(node)
	_, hasParen := node.FirstToken(lexer.TokenLParen)

	if !isLeadingDot && len(path.Segments) == 1 && len(variantArgs) == 0 && !hasParen {
		seg := path.Segments[0]
		kind := PatternIdent

		if seg.Name == "_" {
			kind = PatternWildcard
		}

		return &Pattern{
			Base:           newBase(span, node),
			Kind:           kind,
			IsLeadingDot:   false,
			Name:           seg,
			Path:           Path{Segments: nil, Span: zeroSpan()},
			Literal:        nil,
			RangeEnd:       nil,
			RangeExclusive: false,
			HasRest:        false,
			VariantArgs:    nil,
			SlicePrefix:    nil,
			SliceSuffix:    nil,
			TupleElems:     nil,
		}
	}

	return &Pattern{
		Base:           newBase(span, node),
		Kind:           PatternVariant,
		IsLeadingDot:   isLeadingDot,
		Name:           Ident{Name: "", Span: zeroSpan()},
		Path:           path,
		Literal:        nil,
		RangeEnd:       nil,
		RangeExclusive: false,
		HasRest:        hasRest,
		VariantArgs:    variantArgs,
		SlicePrefix:    nil,
		SliceSuffix:    nil,
		TupleElems:     nil,
	}
}

func (lower *lowerer) lowerVariantPatternArgs(node *cst.Node) []*VariantPatternArg {
	var variantArgs []*VariantPatternArg

	for _, child := range node.ChildNodes() {
		if child.Kind() != cst.NodeVariantPatternArg {
			continue
		}

		labelTok, hasLabel := child.FirstToken(lexer.TokenIdent)

		var subPat *Pattern
		if subNode, ok := child.FirstChildNode(cst.NodePattern); ok {
			subPat = lower.lowerPattern(subNode)
		}

		variantArgs = append(variantArgs, &VariantPatternArg{
			Base:    newBase(trimmedNodeSpan(child), child),
			Label:   lower.lowerIdent(labelTok, hasLabel),
			Pattern: subPat,
		})
	}

	return variantArgs
}

func (lower *lowerer) lowerLiteralOrRangePattern(node *cst.Node, span source.Span) *Pattern {
	var (
		startExpr Expr
		endExpr   Expr
		isRange   bool
		exclusive bool
		negNext   bool
	)

	for _, child := range node.NonTriviaChildren() {
		tok, ok := child.AsToken()
		if !ok {
			continue
		}

		switch {
		case tok.Kind() == lexer.TokenDotDotEqual:
			isRange, exclusive, negNext = true, false, false
		case tok.Kind() == lexer.TokenDotDot:
			isRange, exclusive, negNext = true, true, false
		case tok.Kind() == lexer.TokenMinus:
			negNext = true
		case tok.Kind().IsLiteral():
			litExpr := lower.lowerPatternLiteralToken(tok, node, negNext, span)
			negNext = false

			if !isRange {
				startExpr = litExpr
			} else {
				endExpr = litExpr
			}
		}
	}

	kind := PatternLiteral
	if isRange {
		kind = PatternRange
	}

	return &Pattern{
		Base:           newBase(span, node),
		Kind:           kind,
		Name:           Ident{Name: "", Span: zeroSpan()},
		Path:           Path{Segments: nil, Span: zeroSpan()},
		IsLeadingDot:   false,
		Literal:        startExpr,
		RangeEnd:       endExpr,
		RangeExclusive: exclusive,
		HasRest:        false,
		VariantArgs:    nil,
		SlicePrefix:    nil,
		SliceSuffix:    nil,
		TupleElems:     nil,
	}
}

func (lower *lowerer) lowerPatternLiteralToken(
	tok *cst.Token,
	syntax *cst.Node,
	negated bool,
	fullSpan source.Span,
) Expr {
	kind := tok.Kind()

	if kind == lexer.TokenInt {
		expr := lower.lowerIntLit(tok, syntax, negated, fullSpan)
		if negated {
			return &UnaryExpr{
				Base:    newBase(fullSpan, syntax),
				Op:      UnaryNeg,
				OpSpan:  tok.Span(),
				Operand: expr,
			}
		}

		return expr
	}

	if kind == lexer.TokenFloat {
		return lower.lowerFloatLit(tok, syntax)
	}

	if kind == lexer.TokenByte {
		return lower.lowerByteLit(tok, syntax)
	}

	if kind == lexer.TokenString {
		return lower.lowerStringLit(tok, syntax)
	}

	if kind == lexer.TokenKeywordTrue {
		return &BoolLit{Base: newBase(tok.Span(), syntax), Value: true}
	}

	if kind == lexer.TokenKeywordFalse {
		return &BoolLit{Base: newBase(tok.Span(), syntax), Value: false}
	}

	return &BadExpr{Base: newBase(tok.Span(), syntax)}
}

func (lower *lowerer) lowerMetaVarStmt(node *cst.Node) *MetaVarStmt {
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	return &MetaVarStmt{
		Base: newBase(trimmedNodeSpan(node), node),
		Name: lower.lowerIdent(nameTok, hasName),
	}
}

func (lower *lowerer) lowerExtendedExpr(node *cst.Node) (Expr, bool) {
	if expr, ok := lower.lowerPostfixExpr(node); ok {
		return expr, true
	}

	return lower.lowerStructuredExpr(node)
}

func (lower *lowerer) lowerPostfixExpr(node *cst.Node) (Expr, bool) {
	kind := node.Kind()

	if kind == cst.NodeDerefExpr {
		return lower.lowerDerefExpr(node), true
	}

	if kind == cst.NodeTryExpr {
		return lower.lowerTryExpr(node), true
	}

	if kind == cst.NodeIndexExpr {
		return lower.lowerIndexExpr(node), true
	}

	if kind == cst.NodeSliceExpr {
		return lower.lowerSliceExpr(node), true
	}

	if kind == cst.NodeTypeInstExpr {
		return lower.lowerTypeInstExpr(node), true
	}

	return nil, false
}

func (lower *lowerer) lowerStructuredExpr(node *cst.Node) (Expr, bool) {
	if expr, ok := lower.lowerAggregateOrFlowExpr(node); ok {
		return expr, true
	}

	return lower.lowerMacroOrShorthandExpr(node)
}

func (lower *lowerer) lowerAggregateOrFlowExpr(node *cst.Node) (Expr, bool) {
	if expr, ok := lower.lowerControlFlowExpr(node); ok {
		return expr, true
	}

	kind := node.Kind()
	if kind == cst.NodeArrayLitExpr {
		return lower.lowerArrayLitExpr(node), true
	}

	if kind == cst.NodeFuncLitExpr {
		return lower.lowerFuncLitExpr(node), true
	}

	if kind == cst.NodeTupleExpr {
		return lower.lowerTupleExpr(node), true
	}

	if kind == cst.NodeRangeExpr {
		return lower.lowerRangeExpr(node), true
	}

	return nil, false
}

func (lower *lowerer) lowerControlFlowExpr(node *cst.Node) (Expr, bool) {
	kind := node.Kind()
	if kind == cst.NodeSwitchExpr {
		return lower.lowerSwitchExpr(node), true
	}

	if kind == cst.NodeIfExpr {
		return lower.lowerIfExpr(node), true
	}

	if kind == cst.NodeLabeledBlockExpr {
		return lower.lowerLabeledBlockExpr(node), true
	}

	if kind == cst.NodeIsExpr {
		return lower.lowerIsExpr(node), true
	}

	if kind == cst.NodeLoopExpr {
		return lower.lowerLoopExpr(node), true
	}

	return nil, false
}

func (lower *lowerer) lowerWhileLetStmt(node *cst.Node) *WhileLetStmt {
	var (
		pat    *Pattern
		target Expr
		body   *BlockStmt
	)

	label := lower.extractLeadingLabel(node)

	for _, child := range node.ChildNodes() {
		kind := child.Kind()
		if kind == cst.NodePattern {
			pat = lower.lowerPattern(child)

			continue
		}

		if kind == cst.NodeBlock {
			body = lower.lowerLoopBlockNode(child)

			continue
		}

		if target == nil && kind.IsExpr() {
			target = lower.lowerExpr(child)
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &WhileLetStmt{
		Base:    newBase(span, node),
		Label:   label,
		Pattern: pat,
		Target:  target,
		Body:    body,
	}
}

func (lower *lowerer) extractLeadingLabel(node *cst.Node) *Ident {
	if !hasToken(node, lexer.TokenColon) {
		return nil
	}

	labelTok, ok := node.FirstToken(lexer.TokenIdent)
	if !ok {
		return nil
	}

	ident := lower.lowerIdent(labelTok, true)

	return &ident
}

func (lower *lowerer) lowerLoopBlockNode(child *cst.Node) *BlockStmt {
	block, ok := cst.AsBlock(child)
	if !ok {
		return nil
	}

	lower.loopDepth++
	body := lower.lowerBlock(block)
	lower.loopDepth--

	return body
}

func (lower *lowerer) lowerIfExpr(node *cst.Node) *IfExpr {
	var (
		pat   *Pattern
		exprs []Expr
	)

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodePattern && pat == nil {
			pat = lower.lowerPattern(child)

			continue
		}

		if child.Kind().IsExpr() {
			exprs = append(exprs, lower.lowerExpr(child))
		}
	}

	span := trimmedNodeSpan(node)
	cond := exprAtOrBad(exprs, 0, span, node)
	thenExpr := exprAtOrBad(exprs, 1, span, node)

	const elseExprIndex = 2

	var elseExpr Expr
	if len(exprs) > elseExprIndex {
		elseExpr = exprs[elseExprIndex]
	}

	return &IfExpr{
		Base:    newBase(span, node),
		Pattern: pat,
		Cond:    cond,
		Then:    thenExpr,
		Else:    elseExpr,
	}
}

func exprAtOrBad(exprs []Expr, idx int, span source.Span, syntax *cst.Node) Expr {
	if idx < len(exprs) {
		return exprs[idx]
	}

	return &BadExpr{Base: newBase(span, syntax)}
}

func (lower *lowerer) lowerLabeledBlockExpr(node *cst.Node) *LabeledBlockExpr {
	label := lower.extractLeadingLabel(node)
	body := lower.lowerLabeledBlockBody(node, label != nil)
	tailExpr := extractBlockTailExpr(body)

	return &LabeledBlockExpr{
		Base:     newBase(trimmedNodeSpan(node), node),
		Label:    label,
		Body:     body,
		TailExpr: tailExpr,
	}
}

func (lower *lowerer) lowerLabeledBlockBody(node *cst.Node, hasLabel bool) *BlockStmt {
	blockNode, ok := node.FirstChildNode(cst.NodeBlock)
	if !ok {
		return nil
	}

	if hasLabel {
		return lower.lowerLoopBlockNode(blockNode)
	}

	block, isBlk := cst.AsBlock(blockNode)
	if !isBlk {
		return nil
	}

	return lower.lowerBlock(block)
}

func extractBlockTailExpr(body *BlockStmt) Expr {
	if body == nil || len(body.Stmts) == 0 {
		return nil
	}

	last := body.Stmts[len(body.Stmts)-1]
	exprStmt, isExpr := last.(*ExprStmt)

	if !isExpr || exprStmt.Syntax() == nil || hasToken(exprStmt.Syntax(), lexer.TokenSemicolon) {
		return nil
	}

	body.Stmts = body.Stmts[:len(body.Stmts)-1]

	return exprStmt.Expr
}

func (lower *lowerer) lowerIsExpr(node *cst.Node) *IsExpr {
	var (
		target Expr
		pat    *Pattern
		guard  Expr
	)

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodePattern && pat == nil {
			pat = lower.lowerPattern(child)

			continue
		}

		if !child.Kind().IsExpr() {
			continue
		}

		if target == nil {
			target = lower.lowerExpr(child)
		} else if guard == nil {
			guard = lower.lowerExpr(child)
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &IsExpr{
		Base:    newBase(span, node),
		Target:  target,
		Pattern: pat,
		Guard:   guard,
	}
}

func (lower *lowerer) lowerLoopExpr(node *cst.Node) *LoopExpr {
	var loop *ForStmt

	if forNode, ok := node.FirstChildNode(cst.NodeForStmt); ok {
		if typedFor, isFor := cst.AsForStmt(forNode); isFor {
			loop = lower.lowerForStmt(typedFor)
		}
	}

	return &LoopExpr{
		Base: newBase(trimmedNodeSpan(node), node),
		Loop: loop,
	}
}

func (lower *lowerer) lowerMacroOrShorthandExpr(node *cst.Node) (Expr, bool) {
	kind := node.Kind()
	if kind == cst.NodeMacroCallExpr {
		return lower.lowerMacroCallExpr(node), true
	}

	if kind == cst.NodeQuoteExpr {
		return lower.lowerQuoteExpr(node), true
	}

	if kind == cst.NodeLeadingDotExpr {
		return lower.lowerLeadingDotExpr(node), true
	}

	if kind == cst.NodeMetaVarExpr {
		return lower.lowerMetaVarExpr(node), true
	}

	return nil, false
}

func (lower *lowerer) lowerTupleType(node *cst.Node) TypeExpr {
	var elems []TypeExpr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsType() {
			elems = append(elems, lower.lowerType(child))
		}
	}

	_, hasComma := node.FirstToken(lexer.TokenComma)
	if len(elems) == 1 && !hasComma {
		return elems[0]
	}

	return &TupleType{
		Base:  newBase(trimmedNodeSpan(node), node),
		Elems: elems,
	}
}

func (lower *lowerer) lowerCapturingType(node *cst.Node) *CapturingType {
	var (
		inner     TypeExpr
		universal = true
		captures  []CaptureRef
	)

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodeCaptureSet {
			universal = false
			captures = lower.lowerCaptureSet(child)

			continue
		}

		if inner == nil && child.Kind().IsType() {
			inner = lower.lowerType(child)
		}
	}

	span := trimmedNodeSpan(node)
	if inner == nil {
		inner = &BadType{Base: newBase(span, node)}
	}

	return &CapturingType{
		Base:      newBase(span, node),
		Inner:     inner,
		Universal: universal,
		Captures:  captures,
	}
}

func (lower *lowerer) lowerCaptureSet(node *cst.Node) []CaptureRef {
	var refs []CaptureRef

	children := node.NonTriviaChildren()
	for idx := 0; idx < len(children); idx++ {
		tok, ok := children[idx].AsToken()
		if !ok || tok.Kind() != lexer.TokenIdent {
			continue
		}

		isReach := false

		if idx+1 < len(children) {
			if nextTok, okNext := children[idx+1].AsToken(); okNext && nextTok.Kind() == lexer.TokenStar {
				isReach = true
				idx++
			}
		}

		refs = append(refs, CaptureRef{
			Name:    lower.lowerIdent(tok, true),
			IsReach: isReach,
		})
	}

	return refs
}

func (lower *lowerer) lowerTupleExpr(node *cst.Node) *TupleExpr {
	var elems []Expr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() {
			elems = append(elems, lower.lowerExpr(child))
		}
	}

	return &TupleExpr{
		Base:  newBase(trimmedNodeSpan(node), node),
		Elems: elems,
	}
}

func (lower *lowerer) lowerRangeExpr(node *cst.Node) *RangeExpr {
	var exprs []Expr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() {
			exprs = append(exprs, lower.lowerExpr(child))
		}
	}

	span := trimmedNodeSpan(node)

	var start, end Expr
	if len(exprs) >= 1 {
		start = exprs[0]
	} else {
		start = &BadExpr{Base: newBase(span, node)}
	}

	const rangePairCount = 2
	if len(exprs) >= rangePairCount {
		end = exprs[1]
	} else {
		end = &BadExpr{Base: newBase(span, node)}
	}

	_, inclusive := node.FirstToken(lexer.TokenDotDotEqual)

	return &RangeExpr{
		Base:      newBase(span, node),
		Start:     start,
		End:       end,
		Inclusive: inclusive,
	}
}

func (lower *lowerer) lowerLeadingDotExpr(node *cst.Node) *LeadingDotExpr {
	memberTok, hasMember := node.FirstToken(lexer.TokenIdent)

	return &LeadingDotExpr{
		Base:   newBase(trimmedNodeSpan(node), node),
		Member: lower.lowerIdent(memberTok, hasMember),
	}
}

func (lower *lowerer) lowerDerefExpr(node *cst.Node) *DerefExpr {
	var target Expr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() {
			target = lower.lowerExpr(child)

			break
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &DerefExpr{
		Base:   newBase(span, node),
		Target: target,
	}
}

func (lower *lowerer) lowerTryExpr(node *cst.Node) *TryExpr {
	var target Expr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() {
			target = lower.lowerExpr(child)

			break
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &TryExpr{
		Base:   newBase(span, node),
		Target: target,
	}
}

func (lower *lowerer) lowerIndexExpr(node *cst.Node) *IndexExpr {
	var exprs []Expr

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() {
			exprs = append(exprs, lower.lowerExpr(child))
		}
	}

	var target, index Expr
	if len(exprs) >= 1 {
		target = exprs[0]
	}

	const twoExprsForIndex = 2
	if len(exprs) >= twoExprsForIndex {
		index = exprs[1]
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	if index == nil {
		index = &BadExpr{Base: newBase(span, node)}
	}

	return &IndexExpr{
		Base:   newBase(span, node),
		Target: target,
		Index:  index,
	}
}

func (lower *lowerer) lowerSliceExpr(node *cst.Node) *SliceExpr {
	var (
		target      Expr
		low         Expr
		high        Expr
		seenBracket bool
		seenColon   bool
	)

	for _, child := range node.NonTriviaChildren() {
		if tok, ok := child.AsToken(); ok {
			updateSliceDelimiters(tok.Kind(), &seenBracket, &seenColon)

			continue
		}

		sub, ok := child.AsNode()
		if !ok || !sub.Kind().IsExpr() {
			continue
		}

		assignSlicePart(lower.lowerExpr(sub), seenBracket, seenColon, &target, &low, &high)
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &SliceExpr{
		Base:   newBase(span, node),
		Target: target,
		Low:    low,
		High:   high,
	}
}

func updateSliceDelimiters(kind lexer.TokenKind, seenBracket, seenColon *bool) {
	if kind == lexer.TokenLBracket {
		*seenBracket = true

		return
	}

	if kind == lexer.TokenColon {
		*seenColon = true
	}
}

func assignSlicePart(expr Expr, seenBracket, seenColon bool, target, low, high *Expr) {
	switch {
	case !seenBracket:
		*target = expr
	case !seenColon:
		*low = expr
	default:
		*high = expr
	}
}

func (lower *lowerer) lowerTypeInstExpr(node *cst.Node) *TypeInstExpr {
	var (
		target   Expr
		typeArgs []TypeExpr
	)

	for _, child := range node.ChildNodes() {
		if child.Kind().IsExpr() && target == nil {
			target = lower.lowerExpr(child)
		} else if child.Kind() == cst.NodeTypeArgList {
			tpList, _ := cst.AsTypeArgList(child)
			typeArgs = lower.lowerTypeArgList(tpList, true)
		}
	}

	span := trimmedNodeSpan(node)
	if target == nil {
		target = &BadExpr{Base: newBase(span, node)}
	}

	return &TypeInstExpr{
		Base:     newBase(span, node),
		Target:   target,
		TypeArgs: typeArgs,
	}
}

func (lower *lowerer) lowerArrayLitExpr(node *cst.Node) *ArrayLitExpr {
	var (
		arrType *ArrayType
		elems   []Expr
	)

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodeArrayType && arrType == nil {
			arrType = lower.lowerArrayType(child)

			continue
		}

		if child.Kind().IsExpr() {
			elems = append(elems, lower.lowerExpr(child))
		}
	}

	span := trimmedNodeSpan(node)
	if arrType == nil {
		arrType = &ArrayType{
			Base: newBase(span, node),
			Len:  &BadExpr{Base: newBase(span, node)},
			Elem: &BadType{Base: newBase(span, node)},
		}
	}

	return &ArrayLitExpr{
		Base:  newBase(span, node),
		Type:  arrType,
		Elems: elems,
	}
}

func (lower *lowerer) lowerFuncLitExpr(node *cst.Node) *FuncLitExpr {
	var (
		captures   []*CaptureItem
		params     []*Param
		returnType TypeExpr
		body       *BlockStmt
	)

	for _, child := range node.ChildNodes() {
		kind := child.Kind()

		if kind == cst.NodeCaptureList {
			captures = append(captures, lower.lowerCaptureList(child)...)

			continue
		}

		if kind == cst.NodeParamList {
			paramList, _ := cst.AsParamList(child)
			params = lower.lowerParamList(paramList, true)

			continue
		}

		if kind == cst.NodeReturnType {
			returnType = lower.lowerOptionalReturnType(child)

			continue
		}

		if kind == cst.NodeBlock {
			body = lower.lowerIsolatedBlock(child)
		}
	}

	return &FuncLitExpr{
		Base:       newBase(trimmedNodeSpan(node), node),
		Captures:   captures,
		Params:     params,
		ReturnType: returnType,
		Body:       body,
	}
}

func (lower *lowerer) lowerCaptureList(node *cst.Node) []*CaptureItem {
	var captures []*CaptureItem

	for _, capNode := range node.ChildNodes() {
		if capNode.Kind() != cst.NodeCaptureItem {
			continue
		}

		_, byPtr := capNode.FirstToken(lexer.TokenAmp)
		nameTok, hasName := capNode.FirstToken(lexer.TokenIdent)
		captures = append(captures, &CaptureItem{
			Base:      newBase(trimmedNodeSpan(capNode), capNode),
			ByPointer: byPtr,
			Name:      lower.lowerIdent(nameTok, hasName),
		})
	}

	return captures
}

func (lower *lowerer) lowerMacroCallExpr(node *cst.Node) *MacroCallExpr {
	var (
		callee  Expr
		args    []*CallArg
		binders []Ident
		body    *BlockStmt
	)

	for _, child := range node.ChildNodes() {
		switch {
		case child.Kind().IsExpr() && callee == nil:
			callee = lower.lowerExpr(child)
		case child.Kind() == cst.NodeArgList:
			argList, _ := cst.AsArgList(child)
			args = lower.lowerCallArgs(argList)
		case child.Kind() == cst.NodeMacroArgBinder:
			for _, tok := range child.ChildTokens() {
				if tok.Kind() == lexer.TokenIdent {
					binders = append(binders, lower.lowerIdent(tok, true))
				}
			}
		case child.Kind() == cst.NodeBlock:
			blockNode, _ := cst.AsBlock(child)
			body = lower.lowerBlock(blockNode)
		}
	}

	span := trimmedNodeSpan(node)
	if callee == nil {
		callee = &BadExpr{Base: newBase(span, node)}
	}

	return &MacroCallExpr{
		Base:    newBase(span, node),
		Callee:  callee,
		Args:    args,
		Binders: binders,
		Body:    body,
	}
}

func (lower *lowerer) lowerQuoteExpr(node *cst.Node) *QuoteExpr {
	kind := lower.lowerQuoteKind(node)

	var (
		expr  Expr
		stmts []Stmt
		decls []Decl
	)

	for _, child := range node.ChildNodes() {
		switch kind {
		case QuoteKindExpr:
			if child.Kind().IsExpr() && expr == nil {
				expr = lower.lowerExpr(child)
			}
		case QuoteKindDecl:
			if child.Kind().IsDecl() {
				decls = append(decls, lower.lowerTopLevelDecl(child))
			}
		case QuoteKindStmt:
			if child.Kind().IsStmt() {
				stmts = append(stmts, lower.lowerStmt(child))
			}
		}
	}

	return &QuoteExpr{
		Base:  newBase(trimmedNodeSpan(node), node),
		Kind:  kind,
		Expr:  expr,
		Stmts: stmts,
		Decls: decls,
	}
}

func (lower *lowerer) lowerQuoteKind(node *cst.Node) QuoteKind {
	kindTok, ok := node.FirstToken(lexer.TokenIdent)
	if !ok {
		return QuoteKindStmt
	}

	switch lower.tokenText(kindTok) {
	case "expr":
		return QuoteKindExpr
	case "decl":
		return QuoteKindDecl
	default:
		return QuoteKindStmt
	}
}

func (lower *lowerer) lowerMetaVarExpr(node *cst.Node) *MetaVarExpr {
	nameTok, hasName := node.FirstToken(lexer.TokenIdent)

	return &MetaVarExpr{
		Base: newBase(trimmedNodeSpan(node), node),
		Name: lower.lowerIdent(nameTok, hasName),
	}
}

func (lower *lowerer) lowerImportAsmDecl(node *cst.Node) *ImportAsmDecl {
	var (
		asmPath string
		alias   Ident
		seenAs  bool
	)

	for _, tok := range node.ChildTokens() {
		kind := tok.Kind()

		switch {
		case kind == lexer.TokenString:
			if lit, ok := lower.lowerStringLit(tok, node).(*StringLit); ok {
				asmPath = string(lit.Value)
			}
		case kind == lexer.TokenKeywordAs:
			seenAs = true
		case kind == lexer.TokenIdent && seenAs && !alias.IsValid():
			alias = lower.lowerIdent(tok, true)
		}
	}

	var items []*AsmItem

	for _, child := range node.ChildNodes() {
		if child.Kind() == cst.NodeAsmItem {
			items = append(items, lower.lowerAsmItem(child))
		}
	}

	return &ImportAsmDecl{
		Base:  newBase(trimmedNodeSpan(node), node),
		Path:  asmPath,
		Alias: alias,
		Items: items,
	}
}

func (lower *lowerer) lowerAsmItem(node *cst.Node) *AsmItem {
	kind, name, symbol := lower.lowerAsmItemTokens(node)
	params, returnType, valueType := lower.lowerAsmItemChildren(node)

	return &AsmItem{
		Base:       newBase(trimmedNodeSpan(node), node),
		Kind:       kind,
		Name:       name,
		Params:     params,
		ReturnType: returnType,
		Type:       valueType,
		Symbol:     symbol,
	}
}

func (lower *lowerer) lowerAsmItemTokens(node *cst.Node) (AsmItemKind, Ident, string) {
	var (
		kind   AsmItemKind
		name   Ident
		symbol string
	)

	for _, tok := range node.ChildTokens() {
		tokKind := tok.Kind()

		switch {
		case tokKind == lexer.TokenKeywordFunction:
			kind = AsmItemFunc
		case tokKind == lexer.TokenKeywordConst:
			kind = AsmItemConst
		case tokKind == lexer.TokenKeywordVar:
			kind = AsmItemVar
		case tokKind == lexer.TokenIdent && !name.IsValid():
			name = lower.lowerIdent(tok, true)
		case tokKind == lexer.TokenString:
			if lit, ok := lower.lowerStringLit(tok, node).(*StringLit); ok {
				symbol = string(lit.Value)
			}
		}
	}

	return kind, name, symbol
}

func (lower *lowerer) lowerAsmItemChildren(node *cst.Node) ([]*Param, TypeExpr, TypeExpr) {
	var (
		params     []*Param
		returnType TypeExpr
		valueType  TypeExpr
	)

	for _, child := range node.ChildNodes() {
		childKind := child.Kind()

		switch {
		case childKind == cst.NodeParamList:
			if pl, ok := cst.AsParamList(child); ok {
				params = lower.lowerParamList(pl, true)
			}
		case childKind == cst.NodeReturnType:
			if rc, ok := cst.AsReturnType(child); ok {
				if rt, hasRT := rc.Type(); hasRT {
					returnType = lower.lowerType(rt)
				}
			}
		case childKind.IsType() && valueType == nil:
			valueType = lower.lowerType(child)
		}
	}

	return params, returnType, valueType
}
