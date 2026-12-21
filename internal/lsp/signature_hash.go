package lsp

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
)

func computePublicSignatureHash(file *ast.File) string {
	if file == nil {
		return ""
	}

	var buf strings.Builder

	for _, decl := range file.Decls {
		writePublicDeclSignature(&buf, decl)
	}

	sum := sha256.Sum256([]byte(buf.String()))

	return hex.EncodeToString(sum[:])
}

func writePublicDeclSignature(buf *strings.Builder, decl ast.Decl) {
	switch typed := decl.(type) {
	case *ast.FunctionDecl:
		writePublicFuncDecl(buf, typed)
	case *ast.TypeDecl:
		writePublicTypeDecl(buf, typed)
	case *ast.TraitDecl:
		writePublicTraitDecl(buf, typed)
	case *ast.ImplementDecl:
		writeImplDeclSignature(buf, typed)
	case *ast.ConstDecl, *ast.VarDecl, *ast.ImportDecl, *ast.MacroDecl:
		writeOtherPublicDeclSignature(buf, decl)
	case *ast.StaticIfDecl, *ast.StaticSwitchDecl, *ast.StaticForDecl:
		writeStaticDeclSignature(buf, decl)
	}
}

func writePublicFuncDecl(buf *strings.Builder, decl *ast.FunctionDecl) {
	if decl.Public || decl.PackageVisible {
		writeFuncSignature(buf, decl)
	}
}

func writePublicTypeDecl(buf *strings.Builder, decl *ast.TypeDecl) {
	if decl.Public || decl.PackageVisible {
		writeTypeDeclSignature(buf, decl)
	}
}

func writePublicTraitDecl(buf *strings.Builder, decl *ast.TraitDecl) {
	if decl.Public || decl.PackageVisible {
		writeTraitDeclSignature(buf, decl)
	}
}

func writeOtherPublicDeclSignature(buf *strings.Builder, decl ast.Decl) {
	switch typed := decl.(type) {
	case *ast.ConstDecl:
		writePublicBinding(buf, "const", typed.Public, typed.PackageVisible, typed.Name.Name, typed.Type, typed.Init)
	case *ast.VarDecl:
		writePublicBinding(buf, "var", typed.Public, typed.PackageVisible, typed.Name.Name, typed.Type, typed.Init)
	case *ast.ImportDecl:
		if typed.Public || typed.PackageVisible {
			writeImportDeclSignature(buf, typed)
		}
	case *ast.MacroDecl:
		if typed.Public || typed.PackageVisible {
			writeMacroDeclSignature(buf, typed)
		}
	}
}

func writePublicBinding(
	buf *strings.Builder,
	kind string,
	isPub bool,
	isPkg bool,
	name string,
	typ ast.TypeExpr,
	init ast.Expr,
) {
	if isPub || isPkg {
		writeBindingDeclSignature(buf, kind, isPub, name, typ, init)
	}
}

func writeStaticDeclSignature(buf *strings.Builder, decl ast.Decl) {
	switch typed := decl.(type) {
	case *ast.StaticIfDecl:
		buf.WriteString("static_if(")
		writeExprSignature(buf, typed.Cond)
		buf.WriteString("){")

		for _, child := range typed.Then {
			writePublicDeclSignature(buf, child)
		}

		if typed.ElseIf != nil {
			writeStaticDeclSignature(buf, typed.ElseIf)
		}

		for _, child := range typed.Else {
			writePublicDeclSignature(buf, child)
		}

		buf.WriteString("}\n")
	case *ast.StaticSwitchDecl:
		buf.WriteString("static_switch(")
		writeExprSignature(buf, typed.Target)
		buf.WriteString("){")

		for _, arm := range typed.Cases {
			for _, child := range arm.Decls {
				writePublicDeclSignature(buf, child)
			}
		}

		buf.WriteString("}\n")
	case *ast.StaticForDecl:
		buf.WriteString("static_for(")
		buf.WriteString(typed.Binding.Name)
		buf.WriteByte(':')
		writeExprSignature(buf, typed.Iter)
		buf.WriteString("){")

		for _, child := range typed.Body {
			writePublicDeclSignature(buf, child)
		}

		buf.WriteString("}\n")
	}
}

func writeVisibilityPrefix(buf *strings.Builder, isPub, isPkg bool) {
	if isPub {
		buf.WriteString("pub ")
	} else if isPkg {
		buf.WriteString("pkg ")
	}
}

func writeFuncSignature(buf *strings.Builder, fnDecl *ast.FunctionDecl) {
	writeVisibilityPrefix(buf, fnDecl.Public, fnDecl.PackageVisible)

	if fnDecl.IsConst {
		buf.WriteString("const ")
	}

	if fnDecl.ExternABI != "" {
		buf.WriteString("extern(")
		buf.WriteString(fnDecl.ExternABI)
		buf.WriteString(") ")
	}

	buf.WriteString("fn ")
	buf.WriteString(fnDecl.Name.Name)
	writeTypeParamsSignature(buf, fnDecl.TypeParams)
	writeParamsSignature(buf, fnDecl.Params, fnDecl.IsVariadic)

	if fnDecl.ReturnType != nil {
		buf.WriteString(":")
		writeTypeExprSignature(buf, fnDecl.ReturnType)
	}

	writeWhereSignature(buf, fnDecl.Where)
	buf.WriteByte('\n')
}

func writeTypeDeclSignature(buf *strings.Builder, decl *ast.TypeDecl) {
	writeVisibilityPrefix(buf, decl.Public, decl.PackageVisible)
	buf.WriteString("type ")
	buf.WriteString(decl.Name.Name)
	writeTypeParamsSignature(buf, decl.TypeParams)
	buf.WriteByte('=')
	writeTypeExprSignature(buf, decl.Body)
	buf.WriteByte('\n')
}

func writeTraitDeclSignature(buf *strings.Builder, decl *ast.TraitDecl) {
	writeVisibilityPrefix(buf, decl.Public, decl.PackageVisible)
	buf.WriteString("trait ")
	buf.WriteString(decl.Name.Name)
	writeTypeParamsSignature(buf, decl.TypeParams)

	if len(decl.SuperTraits) > 0 {
		buf.WriteByte(':')

		for idx, bound := range decl.SuperTraits {
			if idx > 0 {
				buf.WriteByte('+')
			}

			writeTraitBoundSignature(buf, bound)
		}
	}

	writeWhereSignature(buf, decl.Where)
	buf.WriteByte('{')

	for _, assoc := range decl.AssocTypes {
		buf.WriteString("type ")
		buf.WriteString(assoc.Name.Name)

		if assoc.Type != nil {
			buf.WriteByte('=')
			writeTypeExprSignature(buf, assoc.Type)
		}

		buf.WriteByte(';')
	}

	for _, method := range decl.Methods {
		writeFuncSignature(buf, method)
	}

	buf.WriteString("}\n")
}

func writeImplDeclSignature(buf *strings.Builder, decl *ast.ImplementDecl) {
	isTraitImpl := decl.Trait != nil

	buf.WriteString("impl")
	writeTypeParamsSignature(buf, decl.TypeParams)
	buf.WriteByte(' ')

	if isTraitImpl {
		writeTypeExprSignature(buf, decl.Trait)
		buf.WriteString(" for ")
	}

	writeTypeExprSignature(buf, decl.Target)
	writeWhereSignature(buf, decl.Where)
	buf.WriteByte('{')

	for _, assoc := range decl.AssocTypes {
		buf.WriteString("type ")
		buf.WriteString(assoc.Name.Name)
		buf.WriteByte('=')
		writeTypeExprSignature(buf, assoc.Type)
		buf.WriteByte(';')
	}

	for _, method := range decl.Methods {
		if isTraitImpl || method.Public || method.PackageVisible {
			writeFuncSignature(buf, method)
		}
	}

	buf.WriteString("}\n")
}

func writeBindingDeclSignature(
	buf *strings.Builder,
	kind string,
	isPub bool,
	name string,
	typ ast.TypeExpr,
	init ast.Expr,
) {
	writeVisibilityPrefix(buf, isPub, !isPub)
	buf.WriteString(kind)
	buf.WriteByte(' ')
	buf.WriteString(name)

	if typ != nil {
		buf.WriteByte(':')
		writeTypeExprSignature(buf, typ)
	} else if init != nil {
		// Inferred type depends on the initializer expression.
		buf.WriteByte('=')
		writeExprSignature(buf, init)
	}

	buf.WriteByte('\n')
}

func writeImportDeclSignature(buf *strings.Builder, decl *ast.ImportDecl) {
	writeVisibilityPrefix(buf, decl.Public, decl.PackageVisible)
	buf.WriteString("import ")
	buf.WriteString(decl.Path.String())

	if decl.Alias != nil {
		buf.WriteString(" as ")
		buf.WriteString(decl.Alias.Name)
	}

	if len(decl.Items) > 0 {
		buf.WriteByte('{')

		for idx, item := range decl.Items {
			if idx > 0 {
				buf.WriteByte(',')
			}

			buf.WriteString(item.Name.Name)

			if item.Alias != nil {
				buf.WriteString(" as ")
				buf.WriteString(item.Alias.Name)
			}
		}

		buf.WriteByte('}')
	}

	buf.WriteByte('\n')
}

func writeMacroDeclSignature(buf *strings.Builder, decl *ast.MacroDecl) {
	writeVisibilityPrefix(buf, decl.Public, decl.PackageVisible)
	buf.WriteString("macro ")
	buf.WriteString(decl.Name.Name)
	writeTypeParamsSignature(buf, decl.TypeParams)
	buf.WriteByte('(')

	for idx, param := range decl.Params {
		if idx > 0 {
			buf.WriteByte(',')
		}

		if param.Variadic {
			buf.WriteString("...")
		}

		buf.WriteString(param.Name.Name)
		buf.WriteByte(':')
		buf.WriteString(param.Kind.Name)

		if param.ValueType != nil {
			buf.WriteByte('=')
			writeTypeExprSignature(buf, param.ValueType)
		}
	}

	buf.WriteByte(')')

	if decl.ReturnType != nil {
		buf.WriteByte(':')
		writeTypeExprSignature(buf, decl.ReturnType)
	}

	buf.WriteByte('\n')
}

func writeTypeParamsSignature(buf *strings.Builder, params []*ast.TypeParam) {
	if len(params) == 0 {
		return
	}

	buf.WriteByte('<')

	for idx, param := range params {
		if idx > 0 {
			buf.WriteByte(',')
		}

		if param.IsConst {
			buf.WriteString("const ")
		}

		buf.WriteString(param.Name.Name)

		if param.ConstType != nil {
			buf.WriteByte(':')
			writeTypeExprSignature(buf, param.ConstType)
		}

		if param.Default != nil {
			buf.WriteByte('=')
			writeTypeExprSignature(buf, param.Default)
		}
	}

	buf.WriteByte('>')
}

func writeParamsSignature(buf *strings.Builder, params []*ast.Param, variadic bool) {
	buf.WriteByte('(')

	for idx, param := range params {
		if idx > 0 {
			buf.WriteByte(',')
		}

		if param.OmitLabel {
			buf.WriteString("_ ")
		}

		buf.WriteString(param.Name.Name)
		buf.WriteByte(':')
		writeTypeExprSignature(buf, param.Type)
	}

	if variadic {
		if len(params) > 0 {
			buf.WriteByte(',')
		}

		buf.WriteString("...")
	}

	buf.WriteByte(')')
}

func writeWhereSignature(buf *strings.Builder, preds []*ast.WherePredicate) {
	if len(preds) == 0 {
		return
	}

	buf.WriteString(" where ")

	for idx, pred := range preds {
		if idx > 0 {
			buf.WriteByte(',')
		}

		buf.WriteString(pred.Target.Name)
		buf.WriteByte(':')

		for bIdx, bound := range pred.Bounds {
			if bIdx > 0 {
				buf.WriteByte('+')
			}

			writeTraitBoundSignature(buf, bound)
		}
	}
}

func writeTraitBoundSignature(buf *strings.Builder, bound *ast.TraitBound) {
	if bound == nil {
		return
	}

	if bound.Named != nil {
		writeTypeExprSignature(buf, bound.Named)
	}

	if bound.Func != nil {
		writeTypeExprSignature(buf, bound.Func)
	}
}

func writeTypeExprSignature(buf *strings.Builder, typ ast.TypeExpr) {
	if typ == nil {
		return
	}

	switch typed := typ.(type) {
	case *ast.NamedType:
		writeNamedTypeSignature(buf, typed)
	case *ast.SliceType:
		buf.WriteString("[]")

		if typed.Const {
			buf.WriteString("const ")
		}

		writeTypeExprSignature(buf, typed.Elem)
	case *ast.PointerType:
		writePointerTypeSignature(buf, typed)
	case *ast.ArrayType:
		buf.WriteByte('[')
		writeExprSignature(buf, typed.Len)
		buf.WriteByte(']')
		writeTypeExprSignature(buf, typed.Elem)
	case *ast.StructType:
		writeStructTypeSignature(buf, typed)
	case *ast.EnumType:
		writeEnumTypeSignature(buf, typed)
	default:
		writeCompoundTypeExprSignature(buf, typ)
	}
}

func writeNamedTypeSignature(buf *strings.Builder, named *ast.NamedType) {
	buf.WriteString(named.Path.String())

	if len(named.TypeArgs) == 0 && len(named.AssocBindings) == 0 {
		return
	}

	buf.WriteByte('<')

	for idx, arg := range named.TypeArgs {
		if idx > 0 {
			buf.WriteByte(',')
		}

		writeTypeExprSignature(buf, arg)
	}

	for idx, assoc := range named.AssocBindings {
		if idx > 0 || len(named.TypeArgs) > 0 {
			buf.WriteByte(',')
		}

		buf.WriteString(assoc.Name.Name)
		buf.WriteByte('=')
		writeTypeExprSignature(buf, assoc.Type)
	}

	buf.WriteByte('>')
}

func writePointerTypeSignature(buf *strings.Builder, ptr *ast.PointerType) {
	if ptr.IsMulti {
		buf.WriteString("[*]")
	} else {
		buf.WriteByte('*')
	}

	if ptr.Const {
		buf.WriteString("const ")
	}

	writeTypeExprSignature(buf, ptr.Elem)
}

func writeStructTypeSignature(buf *strings.Builder, st *ast.StructType) {
	buf.WriteString("struct{")

	for _, field := range st.Fields {
		writeVisibilityPrefix(buf, field.Public, field.PackageVisible)
		buf.WriteString(field.Name.Name)
		buf.WriteByte(':')
		writeTypeExprSignature(buf, field.Type)
		buf.WriteByte(';')
	}

	buf.WriteByte('}')
}

func writeEnumTypeSignature(buf *strings.Builder, en *ast.EnumType) {
	buf.WriteString("enum{")

	for _, variant := range en.Variants {
		buf.WriteString(variant.Name.Name)

		if len(variant.Fields) > 0 {
			writeParamsSignature(buf, variant.Fields, false)
		}

		buf.WriteByte(';')
	}

	buf.WriteByte('}')
}

func writeCompoundTypeExprSignature(buf *strings.Builder, typ ast.TypeExpr) {
	switch typed := typ.(type) {
	case *ast.TupleType:
		buf.WriteByte('(')

		for idx, elem := range typed.Elems {
			if idx > 0 {
				buf.WriteByte(',')
			}

			writeTypeExprSignature(buf, elem)
		}

		buf.WriteByte(')')
	case *ast.CapturingType:
		writeCapturingTypeSignature(buf, typed)
	case *ast.DynTraitType:
		buf.WriteString("dyn ")
		writeTypeExprSignature(buf, typed.Trait)
	case *ast.ConstArgType:
		writeExprSignature(buf, typed.Expr)
	case *ast.FuncType:
		buf.WriteString("fn")
		writeParamsSignature(buf, typed.Params, false)

		if typed.ReturnType != nil {
			buf.WriteByte(':')
			writeTypeExprSignature(buf, typed.ReturnType)
		}
	case *ast.BadType:
		buf.WriteString("<bad>")
	}
}

func writeCapturingTypeSignature(buf *strings.Builder, capType *ast.CapturingType) {
	writeTypeExprSignature(buf, capType.Inner)
	buf.WriteByte('^')

	if !capType.Universal {
		buf.WriteByte('{')

		for idx, ref := range capType.Captures {
			if idx > 0 {
				buf.WriteByte(',')
			}

			buf.WriteString(ref.Name.Name)

			if ref.IsReach {
				buf.WriteByte('*')
			}
		}

		buf.WriteByte('}')
	}
}

func writeExprSignature(buf *strings.Builder, expr ast.Expr) {
	if expr == nil {
		return
	}

	if writeLiteralExprSignature(buf, expr) {
		return
	}

	switch typed := expr.(type) {
	case *ast.SelectorExpr:
		writeExprSignature(buf, typed.BaseExpr)
		buf.WriteByte('.')
		buf.WriteString(typed.Member.Name)
	case *ast.UnaryExpr:
		buf.WriteString(typed.Op.String())
		writeExprSignature(buf, typed.Operand)
	case *ast.BinaryExpr:
		buf.WriteByte('(')
		writeExprSignature(buf, typed.Left)
		buf.WriteString(typed.Op.String())
		writeExprSignature(buf, typed.Right)
		buf.WriteByte(')')
	case *ast.CallExpr:
		writeCallExprSignature(buf, typed)
	default:
		buf.WriteString("<expr>")
	}
}

func writeLiteralExprSignature(buf *strings.Builder, expr ast.Expr) bool {
	switch typed := expr.(type) {
	case *ast.IntLit:
		buf.WriteString(typed.Raw)
	case *ast.FloatLit:
		buf.WriteString(typed.Raw)
	case *ast.BoolLit:
		buf.WriteString(strconv.FormatBool(typed.Value))
	case *ast.StringLit:
		buf.WriteString(typed.Raw)
	case *ast.ByteLit:
		buf.WriteString(typed.Raw)
	case *ast.IdentExpr:
		buf.WriteString(typed.Name)
	default:
		return false
	}

	return true
}

func writeCallExprSignature(buf *strings.Builder, call *ast.CallExpr) {
	writeExprSignature(buf, call.Callee)
	buf.WriteByte('(')

	for idx, arg := range call.Args {
		if idx > 0 {
			buf.WriteByte(',')
		}

		writeExprSignature(buf, arg.Value)
	}

	buf.WriteByte(')')
}
