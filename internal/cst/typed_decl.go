package cst

import (
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

// SourceFile is a typed CST wrapper over a NodeSourceFile root node.
type SourceFile struct {
	syntax *Node
}

// AsSourceFile casts node to SourceFile when its kind is NodeSourceFile.
func AsSourceFile(node *Node) (SourceFile, bool) {
	if node == nil || node.kind != NodeSourceFile {
		return SourceFile{syntax: nil}, false
	}

	return SourceFile{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (file SourceFile) Syntax() *Node { return file.syntax }

// Span returns the full source.Span of the source file node.
func (file SourceFile) Span() source.Span { return file.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the source file node.
func (file SourceFile) TrimmedSpan() source.Span { return file.syntax.TrimmedSpan() }

// Imports returns all top-level import declarations in source order.
func (file SourceFile) Imports() []ImportDecl {
	if file.syntax == nil {
		return nil
	}

	var imports []ImportDecl

	for _, child := range file.syntax.children {
		if decl, ok := AsImportDecl(child.node); ok {
			imports = append(imports, decl)
		}
	}

	return imports
}

// Decls returns all top-level declaration nodes (including imports) in source order.
func (file SourceFile) Decls() []*Node {
	if file.syntax == nil {
		return nil
	}

	var decls []*Node

	for _, child := range file.syntax.children {
		if child.node != nil && child.node.kind.IsDecl() {
			decls = append(decls, child.node)
		}
	}

	return decls
}

// EOFToken returns the trailing EOF token child, if present.
func (file SourceFile) EOFToken() (*Token, bool) {
	return file.syntax.FirstToken(lexer.TokenEOF)
}

// ImportDecl is a typed CST wrapper over a NodeImportDecl node.
type ImportDecl struct {
	syntax *Node
}

// AsImportDecl casts node to ImportDecl when its kind is NodeImportDecl.
func AsImportDecl(node *Node) (ImportDecl, bool) {
	if node == nil || node.kind != NodeImportDecl {
		return ImportDecl{syntax: nil}, false
	}

	return ImportDecl{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (decl ImportDecl) Syntax() *Node { return decl.syntax }

// Span returns the full source.Span of the import declaration.
func (decl ImportDecl) Span() source.Span { return decl.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the import declaration.
func (decl ImportDecl) TrimmedSpan() source.Span { return decl.syntax.TrimmedSpan() }

// ImportToken returns the `import` keyword token.
func (decl ImportDecl) ImportToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordImport)
}

// Path returns the imported module path node.
func (decl ImportDecl) Path() (Path, bool) {
	child, ok := decl.syntax.FirstChildNode(NodePath)
	if !ok {
		return Path{syntax: nil}, false
	}

	return Path{syntax: child}, true
}

// AsToken returns the optional `as` keyword token.
func (decl ImportDecl) AsToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordAs)
}

// Alias returns the optional alias identifier token following `as`.
func (decl ImportDecl) Alias() (*Token, bool) {
	return firstTokenAfterKind(decl.syntax, lexer.TokenKeywordAs, lexer.TokenIdent)
}

// ImportList returns the optional selective import list (`{A, B}`).
func (decl ImportDecl) ImportList() (*Node, bool) {
	return decl.syntax.FirstChildNode(NodeImportList)
}

// SemicolonToken returns the terminating `;` token.
func (decl ImportDecl) SemicolonToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenSemicolon)
}

// Path is a typed CST wrapper over a dot-separated NodePath node.
type Path struct {
	syntax *Node
}

// AsPath casts node to Path when its kind is NodePath.
func AsPath(node *Node) (Path, bool) {
	if node == nil || node.kind != NodePath {
		return Path{syntax: nil}, false
	}

	return Path{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (path Path) Syntax() *Node { return path.syntax }

// Span returns the full source.Span of the path.
func (path Path) Span() source.Span { return path.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the path.
func (path Path) TrimmedSpan() source.Span { return path.syntax.TrimmedSpan() }

// Segments returns all identifier tokens forming the path in source order.
func (path Path) Segments() []*Token {
	if path.syntax == nil {
		return nil
	}

	var segments []*Token

	for _, child := range path.syntax.children {
		if child.token != nil &&
			(child.token.raw.Kind == lexer.TokenIdent || child.token.raw.Kind == lexer.TokenKeywordMacro) {
			segments = append(segments, child.token)
		}
	}

	return segments
}

// FunctionDecl is a typed CST wrapper over a NodeFunctionDecl node.
type FunctionDecl struct {
	syntax *Node
}

// AsFunctionDecl casts node to FunctionDecl when its kind is NodeFunctionDecl.
func AsFunctionDecl(node *Node) (FunctionDecl, bool) {
	if node == nil || node.kind != NodeFunctionDecl {
		return FunctionDecl{syntax: nil}, false
	}

	return FunctionDecl{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (decl FunctionDecl) Syntax() *Node { return decl.syntax }

// Span returns the full source.Span of the function declaration.
func (decl FunctionDecl) Span() source.Span { return decl.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the function declaration.
func (decl FunctionDecl) TrimmedSpan() source.Span { return decl.syntax.TrimmedSpan() }

// PublicToken returns the optional `public` visibility modifier token.
func (decl FunctionDecl) PublicToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordPublic)
}

// FunctionToken returns the `function` keyword token.
func (decl FunctionDecl) FunctionToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordFunction)
}

// Name returns the function name identifier token.
func (decl FunctionDecl) Name() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenIdent)
}

// TypeParams returns the optional generic type parameter list.
func (decl FunctionDecl) TypeParams() (TypeParamList, bool) {
	child, ok := decl.syntax.FirstChildNode(NodeTypeParamList)
	if !ok {
		return TypeParamList{syntax: nil}, false
	}

	return TypeParamList{syntax: child}, true
}

// Params returns the function parameter list.
func (decl FunctionDecl) Params() (ParamList, bool) {
	child, ok := decl.syntax.FirstChildNode(NodeParamList)
	if !ok {
		return ParamList{syntax: nil}, false
	}

	return ParamList{syntax: child}, true
}

// ReturnType returns the optional return type clause.
func (decl FunctionDecl) ReturnType() (ReturnType, bool) {
	child, ok := decl.syntax.FirstChildNode(NodeReturnType)
	if !ok {
		return ReturnType{syntax: nil}, false
	}

	return ReturnType{syntax: child}, true
}

// Body returns the function body block.
func (decl FunctionDecl) Body() (Block, bool) {
	child, ok := decl.syntax.FirstChildNode(NodeBlock)
	if !ok {
		return Block{syntax: nil}, false
	}

	return Block{syntax: child}, true
}

// TypeParamList is a typed CST wrapper over a NodeTypeParamList node.
type TypeParamList struct {
	syntax *Node
}

// AsTypeParamList casts node to TypeParamList when its kind is NodeTypeParamList.
func AsTypeParamList(node *Node) (TypeParamList, bool) {
	if node == nil || node.kind != NodeTypeParamList {
		return TypeParamList{syntax: nil}, false
	}

	return TypeParamList{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (list TypeParamList) Syntax() *Node { return list.syntax }

// Span returns the full source.Span of the type parameter list.
func (list TypeParamList) Span() source.Span { return list.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the type parameter list.
func (list TypeParamList) TrimmedSpan() source.Span { return list.syntax.TrimmedSpan() }

// Params returns all generic type parameters in source order.
func (list TypeParamList) Params() []TypeParam {
	if list.syntax == nil {
		return nil
	}

	var params []TypeParam

	for _, child := range list.syntax.children {
		if param, ok := AsTypeParam(child.node); ok {
			params = append(params, param)
		}
	}

	return params
}

// TypeParam is a typed CST wrapper over a NodeTypeParam node.
type TypeParam struct {
	syntax *Node
}

// AsTypeParam casts node to TypeParam when its kind is NodeTypeParam.
func AsTypeParam(node *Node) (TypeParam, bool) {
	if node == nil || node.kind != NodeTypeParam {
		return TypeParam{syntax: nil}, false
	}

	return TypeParam{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (param TypeParam) Syntax() *Node { return param.syntax }

// Span returns the full source.Span of the type parameter.
func (param TypeParam) Span() source.Span { return param.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the type parameter.
func (param TypeParam) TrimmedSpan() source.Span { return param.syntax.TrimmedSpan() }

// Name returns the type parameter identifier token.
func (param TypeParam) Name() (*Token, bool) {
	return param.syntax.FirstToken(lexer.TokenIdent)
}

// ParamList is a typed CST wrapper over a NodeParamList node.
type ParamList struct {
	syntax *Node
}

// AsParamList casts node to ParamList when its kind is NodeParamList.
func AsParamList(node *Node) (ParamList, bool) {
	if node == nil || node.kind != NodeParamList {
		return ParamList{syntax: nil}, false
	}

	return ParamList{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (list ParamList) Syntax() *Node { return list.syntax }

// Span returns the full source.Span of the parameter list.
func (list ParamList) Span() source.Span { return list.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the parameter list.
func (list ParamList) TrimmedSpan() source.Span { return list.syntax.TrimmedSpan() }

// LParenToken returns the opening `(` token.
func (list ParamList) LParenToken() (*Token, bool) {
	return list.syntax.FirstToken(lexer.TokenLParen)
}

// RParenToken returns the closing `)` token.
func (list ParamList) RParenToken() (*Token, bool) {
	return list.syntax.FirstToken(lexer.TokenRParen)
}

// Params returns all parameters in source order.
func (list ParamList) Params() []Param {
	if list.syntax == nil {
		return nil
	}

	var params []Param

	for _, child := range list.syntax.children {
		if param, ok := AsParam(child.node); ok {
			params = append(params, param)
		}
	}

	return params
}

// Param is a typed CST wrapper over a NodeParam node.
type Param struct {
	syntax *Node
}

// AsParam casts node to Param when its kind is NodeParam.
func AsParam(node *Node) (Param, bool) {
	if node == nil || node.kind != NodeParam {
		return Param{syntax: nil}, false
	}

	return Param{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (param Param) Syntax() *Node { return param.syntax }

// Span returns the full source.Span of the parameter.
func (param Param) Span() source.Span { return param.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the parameter.
func (param Param) TrimmedSpan() source.Span { return param.syntax.TrimmedSpan() }

// Name returns the parameter name identifier token.
func (param Param) Name() (*Token, bool) {
	var lastIdent *Token

	for _, child := range param.syntax.children {
		if child.token == nil {
			continue
		}

		if child.token.raw.Kind == lexer.TokenColon {
			break
		}

		if child.token.raw.Kind == lexer.TokenIdent {
			lastIdent = child.token
		}
	}

	return lastIdent, lastIdent != nil
}

// OmitLabelToken returns the leading `_` token if the parameter omits its external label.
func (param Param) OmitLabelToken() (*Token, bool) {
	var firstIdent *Token

	count := 0

	for _, child := range param.syntax.children {
		if child.token == nil {
			continue
		}

		if child.token.raw.Kind == lexer.TokenColon {
			break
		}

		if child.token.raw.Kind == lexer.TokenIdent {
			if firstIdent == nil {
				firstIdent = child.token
			}

			count++
		}
	}

	const omitLabelIdentCount = 2
	if count >= omitLabelIdentCount {
		return firstIdent, true
	}

	return nil, false
}

// ColonToken returns the `:` separator token.
func (param Param) ColonToken() (*Token, bool) {
	return param.syntax.FirstToken(lexer.TokenColon)
}

// Type returns the parameter's type syntax node.
func (param Param) Type() (*Node, bool) {
	return firstTypeChild(param.syntax)
}

// ReturnType is a typed CST wrapper over a NodeReturnType clause.
type ReturnType struct {
	syntax *Node
}

// AsReturnType casts node to ReturnType when its kind is NodeReturnType.
func AsReturnType(node *Node) (ReturnType, bool) {
	if node == nil || node.kind != NodeReturnType {
		return ReturnType{syntax: nil}, false
	}

	return ReturnType{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (ret ReturnType) Syntax() *Node { return ret.syntax }

// Span returns the full source.Span of the return type clause.
func (ret ReturnType) Span() source.Span { return ret.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the return type clause.
func (ret ReturnType) TrimmedSpan() source.Span { return ret.syntax.TrimmedSpan() }

// ColonToken returns the leading `:` token.
func (ret ReturnType) ColonToken() (*Token, bool) {
	return ret.syntax.FirstToken(lexer.TokenColon)
}

// Type returns the return type syntax node.
func (ret ReturnType) Type() (*Node, bool) {
	return firstTypeChild(ret.syntax)
}

// TypeDecl is a typed CST wrapper over a NodeTypeDecl node.
type TypeDecl struct {
	syntax *Node
}

// AsTypeDecl casts node to TypeDecl when its kind is NodeTypeDecl.
func AsTypeDecl(node *Node) (TypeDecl, bool) {
	if node == nil || node.kind != NodeTypeDecl {
		return TypeDecl{syntax: nil}, false
	}

	return TypeDecl{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (decl TypeDecl) Syntax() *Node { return decl.syntax }

// Span returns the full source.Span of the type declaration.
func (decl TypeDecl) Span() source.Span { return decl.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the type declaration.
func (decl TypeDecl) TrimmedSpan() source.Span { return decl.syntax.TrimmedSpan() }

// PublicToken returns the optional `public` modifier token.
func (decl TypeDecl) PublicToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordPublic)
}

// TypeToken returns the `type` keyword token.
func (decl TypeDecl) TypeToken() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenKeywordType)
}

// Name returns the declared type name identifier token.
func (decl TypeDecl) Name() (*Token, bool) {
	return decl.syntax.FirstToken(lexer.TokenIdent)
}

// TypeParams returns the optional generic type parameter list.
func (decl TypeDecl) TypeParams() (TypeParamList, bool) {
	child, ok := decl.syntax.FirstChildNode(NodeTypeParamList)
	if !ok {
		return TypeParamList{syntax: nil}, false
	}

	return TypeParamList{syntax: child}, true
}

// Body returns the underlying type definition node (such as a NodeStructType).
func (decl TypeDecl) Body() (*Node, bool) {
	return firstTypeChild(decl.syntax)
}

// StructType is a typed CST wrapper over a NodeStructType node.
type StructType struct {
	syntax *Node
}

// AsStructType casts node to StructType when its kind is NodeStructType.
func AsStructType(node *Node) (StructType, bool) {
	if node == nil || node.kind != NodeStructType {
		return StructType{syntax: nil}, false
	}

	return StructType{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (structType StructType) Syntax() *Node { return structType.syntax }

// Span returns the full source.Span of the struct type.
func (structType StructType) Span() source.Span { return structType.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the struct type.
func (structType StructType) TrimmedSpan() source.Span { return structType.syntax.TrimmedSpan() }

// StructToken returns the `struct` keyword token.
func (structType StructType) StructToken() (*Token, bool) {
	return structType.syntax.FirstToken(lexer.TokenKeywordStruct)
}

// Fields returns all field declarations in source order.
func (structType StructType) Fields() []FieldDecl {
	if structType.syntax == nil {
		return nil
	}

	var fields []FieldDecl

	for _, child := range structType.syntax.children {
		if field, ok := AsFieldDecl(child.node); ok {
			fields = append(fields, field)
		}
	}

	return fields
}

// FieldDecl is a typed CST wrapper over a NodeFieldDecl node.
type FieldDecl struct {
	syntax *Node
}

// AsFieldDecl casts node to FieldDecl when its kind is NodeFieldDecl.
func AsFieldDecl(node *Node) (FieldDecl, bool) {
	if node == nil || node.kind != NodeFieldDecl {
		return FieldDecl{syntax: nil}, false
	}

	return FieldDecl{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (field FieldDecl) Syntax() *Node { return field.syntax }

// Span returns the full source.Span of the field declaration.
func (field FieldDecl) Span() source.Span { return field.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the field declaration.
func (field FieldDecl) TrimmedSpan() source.Span { return field.syntax.TrimmedSpan() }

// PublicToken returns the optional `public` visibility modifier token.
func (field FieldDecl) PublicToken() (*Token, bool) {
	return field.syntax.FirstToken(lexer.TokenKeywordPublic)
}

// Name returns the field name identifier token.
func (field FieldDecl) Name() (*Token, bool) {
	return field.syntax.FirstToken(lexer.TokenIdent)
}

// ColonToken returns the `:` separator token.
func (field FieldDecl) ColonToken() (*Token, bool) {
	return field.syntax.FirstToken(lexer.TokenColon)
}

// Type returns the field's type syntax node.
func (field FieldDecl) Type() (*Node, bool) {
	return firstTypeChild(field.syntax)
}

// NamedType is a typed CST wrapper over a NodeNamedType node.
type NamedType struct {
	syntax *Node
}

// AsNamedType casts node to NamedType when its kind is NodeNamedType.
func AsNamedType(node *Node) (NamedType, bool) {
	if node == nil || node.kind != NodeNamedType {
		return NamedType{syntax: nil}, false
	}

	return NamedType{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (named NamedType) Syntax() *Node { return named.syntax }

// Span returns the full source.Span of the named type.
func (named NamedType) Span() source.Span { return named.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the named type.
func (named NamedType) TrimmedSpan() source.Span { return named.syntax.TrimmedSpan() }

// Path returns the type's qualified or simple path.
func (named NamedType) Path() (Path, bool) {
	child, ok := named.syntax.FirstChildNode(NodePath)
	if !ok {
		return Path{syntax: nil}, false
	}

	return Path{syntax: child}, true
}

// TypeArgs returns the optional generic type argument list.
func (named NamedType) TypeArgs() (TypeArgList, bool) {
	child, ok := named.syntax.FirstChildNode(NodeTypeArgList)
	if !ok {
		return TypeArgList{syntax: nil}, false
	}

	return TypeArgList{syntax: child}, true
}

// SliceType is a typed CST wrapper over a NodeSliceType node.
type SliceType struct {
	syntax *Node
}

// AsSliceType casts node to SliceType when its kind is NodeSliceType.
func AsSliceType(node *Node) (SliceType, bool) {
	if node == nil || node.kind != NodeSliceType {
		return SliceType{syntax: nil}, false
	}

	return SliceType{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (slice SliceType) Syntax() *Node { return slice.syntax }

// Span returns the full source.Span of the slice type.
func (slice SliceType) Span() source.Span { return slice.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the slice type.
func (slice SliceType) TrimmedSpan() source.Span { return slice.syntax.TrimmedSpan() }

// ConstToken returns the optional `const` qualifier token (e.g. `[]const Byte`).
func (slice SliceType) ConstToken() (*Token, bool) {
	return slice.syntax.FirstToken(lexer.TokenKeywordConst)
}

// ElementType returns the slice element type syntax node.
func (slice SliceType) ElementType() (*Node, bool) {
	return firstTypeChild(slice.syntax)
}

// TypeArgList is a typed CST wrapper over a NodeTypeArgList node.
type TypeArgList struct {
	syntax *Node
}

// AsTypeArgList casts node to TypeArgList when its kind is NodeTypeArgList.
func AsTypeArgList(node *Node) (TypeArgList, bool) {
	if node == nil || node.kind != NodeTypeArgList {
		return TypeArgList{syntax: nil}, false
	}

	return TypeArgList{syntax: node}, true
}

// Syntax returns the underlying untyped CST Node.
func (list TypeArgList) Syntax() *Node { return list.syntax }

// Span returns the full source.Span of the type argument list.
func (list TypeArgList) Span() source.Span { return list.syntax.Span() }

// TrimmedSpan returns the non-trivia source.Span of the type argument list.
func (list TypeArgList) TrimmedSpan() source.Span { return list.syntax.TrimmedSpan() }

// Types returns all type argument syntax nodes in source order.
func (list TypeArgList) Types() []*Node {
	if list.syntax == nil {
		return nil
	}

	var types []*Node

	for _, child := range list.syntax.children {
		if child.node != nil && child.node.kind.IsType() {
			types = append(types, child.node)
		}
	}

	return types
}

func firstTypeChild(node *Node) (*Node, bool) {
	if node == nil {
		return nil, false
	}

	for _, child := range node.children {
		if child.node != nil && child.node.kind.IsType() {
			return child.node, true
		}
	}

	return nil, false
}

func firstExprChild(node *Node) (*Node, bool) {
	if node == nil {
		return nil, false
	}

	for _, child := range node.children {
		if child.node != nil && child.node.kind.IsExpr() {
			return child.node, true
		}
	}

	return nil, false
}

func firstStmtChild(node *Node) (*Node, bool) {
	if node == nil {
		return nil, false
	}

	for _, child := range node.children {
		if child.node != nil && child.node.kind.IsStmt() {
			return child.node, true
		}
	}

	return nil, false
}

func firstTokenAfterKind(node *Node, anchorKind, targetKind lexer.TokenKind) (*Token, bool) {
	if node == nil {
		return nil, false
	}

	seenAnchor := false

	for _, child := range node.children {
		if child.token == nil {
			continue
		}

		if !seenAnchor {
			if child.token.raw.Kind == anchorKind {
				seenAnchor = true
			}

			continue
		}

		if child.token.raw.Kind == targetKind {
			return child.token, true
		}
	}

	return nil, false
}
