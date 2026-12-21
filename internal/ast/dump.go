package ast

import (
	"fmt"
	"io"
	"strings"
)

const dumpIndentUnit = "  "

// Dump returns a human-readable indented representation of node for testing and debugging.
func Dump(node Node) (string, error) {
	var buf strings.Builder

	err := WriteDump(&buf, node)
	if err != nil {
		return "", err
	}

	return buf.String(), nil
}

// WriteDump writes a human-readable indented representation of node to writer.
func WriteDump(writer io.Writer, node Node) error {
	if node == nil || isNilNode(node) {
		return nil
	}

	return writeNodeDump(writer, node, 0)
}

func writeNodeDump(writer io.Writer, node Node, depth int) error {
	if node == nil || isNilNode(node) {
		return nil
	}

	handled, err := writeDeclOrFileDump(writer, node, depth)
	if handled {
		return err
	}

	handled, err = writeTypeDump(writer, node, depth)
	if handled {
		return err
	}

	handled, err = writeStmtDump(writer, node, depth)
	if handled {
		return err
	}

	return writeExprDump(writer, node, depth)
}

func writeDumpLine(writer io.Writer, depth int, format string, args ...any) error {
	indent := strings.Repeat(dumpIndentUnit, depth)
	line := indent + fmt.Sprintf(format, args...) + "\n"

	_, err := io.WriteString(writer, line)
	if err != nil {
		return fmt.Errorf("write ast dump: %w", err)
	}

	return nil
}

func formatSpan(node Node) string {
	span := node.Span()

	return fmt.Sprintf("@%d..%d", span.Start, span.End)
}

func visibilityPrefix(isPublic bool) string {
	if isPublic {
		return " public"
	}

	return ""
}

func writeDeclOrFileDump(writer io.Writer, node Node, depth int) (bool, error) {
	handled, err := writeTopLevelDeclDump(writer, node, depth)
	if handled {
		return true, err
	}

	return writeDeclMemberDump(writer, node, depth)
}

func writeTopLevelDeclDump(writer io.Writer, node Node, depth int) (bool, error) {
	switch typed := node.(type) {
	case *File:
		return true, writeFileDump(writer, typed, depth)
	case *ImportDecl:
		return true, writeImportDump(writer, typed, depth)
	case *ImportAsmDecl:
		return true, writeDumpLine(writer, depth, "ImportAsmDecl%s %q as %s", formatSpan(typed), typed.Path, typed.Alias.Name)
	case *FunctionDecl:
		return true, writeFunctionDump(writer, typed, depth)
	case *TypeDecl:
		return true, writeTypeDeclDump(writer, typed, depth)
	case *VarDecl:
		return true, writeBindingDump(writer, "VarDecl", typed, typed.Public, typed.Name, typed.Type, typed.Init, depth)
	case *ConstDecl:
		return true, writeBindingDump(writer, "ConstDecl", typed, typed.Public, typed.Name, typed.Type, typed.Init, depth)
	case *BadDecl:
		return true, writeDumpLine(writer, depth, "BadDecl%s", formatSpan(typed))
	default:
		return false, nil
	}
}

func writeDeclMemberDump(writer io.Writer, node Node, depth int) (bool, error) {
	switch typed := node.(type) {
	case *TypeParam:
		return true, writeDumpLine(writer, depth, "TypeParam%s %s", formatSpan(typed), typed.Name.Name)
	case *Param:
		return true, writeParamDump(writer, typed, depth)
	case *FieldDecl:
		return true, writeFieldDump(writer, typed, depth)
	default:
		return false, nil
	}
}

func writeFileDump(writer io.Writer, file *File, depth int) error {
	err := writeDumpLine(writer, depth, "File%s", formatSpan(file))
	if err != nil {
		return err
	}

	for _, decl := range file.Decls {
		err = writeNodeDump(writer, decl, depth+1)
		if err != nil {
			return err
		}
	}

	return nil
}

func writeImportDump(writer io.Writer, decl *ImportDecl, depth int) error {
	if decl.Alias != nil {
		return writeDumpLine(
			writer,
			depth,
			"ImportDecl%s %s as %s",
			formatSpan(decl),
			decl.Path.String(),
			decl.Alias.Name,
		)
	}

	return writeDumpLine(writer, depth, "ImportDecl%s %s", formatSpan(decl), decl.Path.String())
}

func writeFunctionDump(writer io.Writer, decl *FunctionDecl, depth int) error {
	err := writeDumpLine(
		writer,
		depth,
		"FunctionDecl%s%s %s",
		formatSpan(decl),
		visibilityPrefix(decl.Public),
		decl.Name.Name,
	)
	if err != nil {
		return err
	}

	for _, typeParam := range decl.TypeParams {
		err = writeNodeDump(writer, typeParam, depth+1)
		if err != nil {
			return err
		}
	}

	for _, param := range decl.Params {
		err = writeNodeDump(writer, param, depth+1)
		if err != nil {
			return err
		}
	}

	if decl.ReturnType != nil {
		err = writeLabeledChildDump(writer, "ReturnType", decl.ReturnType, depth+1)
		if err != nil {
			return err
		}
	}

	return writeNodeDump(writer, decl.Body, depth+1)
}

func writeParamDump(writer io.Writer, param *Param, depth int) error {
	err := writeDumpLine(writer, depth, "Param%s %s", formatSpan(param), param.Name.Name)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, param.Type, depth+1)
}

func writeTypeDeclDump(writer io.Writer, decl *TypeDecl, depth int) error {
	err := writeDumpLine(
		writer,
		depth,
		"TypeDecl%s%s %s",
		formatSpan(decl),
		visibilityPrefix(decl.Public),
		decl.Name.Name,
	)
	if err != nil {
		return err
	}

	for _, typeParam := range decl.TypeParams {
		err = writeNodeDump(writer, typeParam, depth+1)
		if err != nil {
			return err
		}
	}

	return writeNodeDump(writer, decl.Body, depth+1)
}

func writeFieldDump(writer io.Writer, field *FieldDecl, depth int) error {
	err := writeDumpLine(
		writer,
		depth,
		"FieldDecl%s%s %s",
		formatSpan(field),
		visibilityPrefix(field.Public),
		field.Name.Name,
	)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, field.Type, depth+1)
}

func writeBindingDump(
	writer io.Writer,
	kindName string,
	node Node,
	isPublic bool,
	name Ident,
	declType TypeExpr,
	initExpr Expr,
	depth int,
) error {
	err := writeDumpLine(
		writer,
		depth,
		"%s%s%s %s",
		kindName,
		formatSpan(node),
		visibilityPrefix(isPublic),
		name.Name,
	)
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, declType, depth+1)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, initExpr, depth+1)
}

func writeTypeDump(writer io.Writer, node Node, depth int) (bool, error) {
	switch typed := node.(type) {
	case *NamedType:
		return true, writeNamedTypeDump(writer, typed, depth)
	case *SliceType:
		return true, writeSliceTypeDump(writer, typed, depth)
	case *StructType:
		return true, writeStructTypeDump(writer, typed, depth)
	case *BadType:
		return true, writeDumpLine(writer, depth, "BadType%s", formatSpan(typed))
	default:
		return false, nil
	}
}

func writeNamedTypeDump(writer io.Writer, named *NamedType, depth int) error {
	err := writeDumpLine(writer, depth, "NamedType%s %s", formatSpan(named), named.Path.String())
	if err != nil {
		return err
	}

	for _, typeArg := range named.TypeArgs {
		err = writeNodeDump(writer, typeArg, depth+1)
		if err != nil {
			return err
		}
	}

	return nil
}

func writeSliceTypeDump(writer io.Writer, sliceType *SliceType, depth int) error {
	constSuffix := ""
	if sliceType.Const {
		constSuffix = " const"
	}

	err := writeDumpLine(writer, depth, "SliceType%s%s", formatSpan(sliceType), constSuffix)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, sliceType.Elem, depth+1)
}

func writeStructTypeDump(writer io.Writer, structType *StructType, depth int) error {
	err := writeDumpLine(writer, depth, "StructType%s", formatSpan(structType))
	if err != nil {
		return err
	}

	for _, field := range structType.Fields {
		err = writeNodeDump(writer, field, depth+1)
		if err != nil {
			return err
		}
	}

	return nil
}

func writeStmtDump(writer io.Writer, node Node, depth int) (bool, error) {
	handled, err := writeControlStmtDump(writer, node, depth)
	if handled {
		return true, err
	}

	return writeSimpleStmtDump(writer, node, depth)
}

func writeControlStmtDump(writer io.Writer, node Node, depth int) (bool, error) {
	switch typed := node.(type) {
	case *BlockStmt:
		return true, writeBlockDump(writer, typed, depth)
	case *ReturnStmt:
		return true, writeReturnDump(writer, typed, depth)
	case *IfStmt:
		return true, writeIfDump(writer, typed, depth)
	case *ForStmt:
		return true, writeForDump(writer, typed, depth)
	case *BreakStmt:
		return true, writeDumpLine(writer, depth, "BreakStmt%s", formatSpan(typed))
	case *ContinueStmt:
		return true, writeDumpLine(writer, depth, "ContinueStmt%s", formatSpan(typed))
	default:
		return writeSwitchOrStaticStmtDump(writer, node, depth)
	}
}

func writeSwitchOrStaticStmtDump(writer io.Writer, node Node, depth int) (bool, error) {
	switch typed := node.(type) {
	case *SwitchStmt:
		return true, writeSwitchDump(writer, "SwitchStmt", typed, typed.Target, typed.Cases, depth)
	case *StaticSwitchStmt:
		return true, writeSwitchDump(writer, "StaticSwitchStmt", typed, typed.Target, typed.Cases, depth)
	case *StaticIfStmt:
		return true, writeStaticIfDump(writer, typed, depth)
	case *StaticForStmt:
		return true, writeStaticForDump(writer, typed, depth)
	case *SwitchCase:
		return true, writeSwitchCaseDump(writer, typed, depth)
	default:
		return false, nil
	}
}

func writeSimpleStmtDump(writer io.Writer, node Node, depth int) (bool, error) {
	switch typed := node.(type) {
	case *AssignStmt:
		return true, writeAssignDump(writer, typed, depth)
	case *IncDecStmt:
		return true, writeIncDecDump(writer, typed, depth)
	case *ExprStmt:
		return true, writeExprStmtDump(writer, typed, depth)
	case *BadStmt:
		return true, writeDumpLine(writer, depth, "BadStmt%s", formatSpan(typed))
	default:
		return false, nil
	}
}

func writeBlockDump(writer io.Writer, block *BlockStmt, depth int) error {
	err := writeDumpLine(writer, depth, "BlockStmt%s", formatSpan(block))
	if err != nil {
		return err
	}

	for _, stmt := range block.Stmts {
		err = writeNodeDump(writer, stmt, depth+1)
		if err != nil {
			return err
		}
	}

	return nil
}

func writeReturnDump(writer io.Writer, stmt *ReturnStmt, depth int) error {
	err := writeDumpLine(writer, depth, "ReturnStmt%s", formatSpan(stmt))
	if err != nil {
		return err
	}

	return writeNodeDump(writer, stmt.Value, depth+1)
}

func writeIfDump(writer io.Writer, stmt *IfStmt, depth int) error {
	err := writeDumpLine(writer, depth, "IfStmt%s", formatSpan(stmt))
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, stmt.Cond, depth+1)
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, stmt.Then, depth+1)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, stmt.Else, depth+1)
}

func writeForDump(writer io.Writer, stmt *ForStmt, depth int) error {
	err := writeDumpLine(writer, depth, "ForStmt%s", formatSpan(stmt))
	if err != nil {
		return err
	}

	if stmt.Init != nil {
		err = writeLabeledChildDump(writer, "Init", stmt.Init, depth+1)
		if err != nil {
			return err
		}
	}

	if stmt.Cond != nil {
		err = writeLabeledChildDump(writer, "Cond", stmt.Cond, depth+1)
		if err != nil {
			return err
		}
	}

	if stmt.Post != nil {
		err = writeLabeledChildDump(writer, "Post", stmt.Post, depth+1)
		if err != nil {
			return err
		}
	}

	return writeNodeDump(writer, stmt.Body, depth+1)
}

func writeSwitchDump(
	writer io.Writer,
	kindName string,
	node Node,
	target Expr,
	cases []*SwitchCase,
	depth int,
) error {
	err := writeDumpLine(writer, depth, "%s%s", kindName, formatSpan(node))
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, target, depth+1)
	if err != nil {
		return err
	}

	for _, arm := range cases {
		err = writeNodeDump(writer, arm, depth+1)
		if err != nil {
			return err
		}
	}

	return nil
}

func writeSwitchCaseDump(writer io.Writer, arm *SwitchCase, depth int) error {
	header := "SwitchCase"
	if arm.IsDefault {
		header = "SwitchCase default"
	}

	err := writeDumpLine(writer, depth, "%s%s", header, formatSpan(arm))
	if err != nil {
		return err
	}

	for _, stmt := range arm.Stmts {
		err = writeNodeDump(writer, stmt, depth+1)
		if err != nil {
			return err
		}
	}

	return writeNodeDump(writer, arm.Value, depth+1)
}

func writeStaticIfDump(writer io.Writer, stmt *StaticIfStmt, depth int) error {
	err := writeDumpLine(writer, depth, "StaticIfStmt%s", formatSpan(stmt))
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, stmt.Cond, depth+1)
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, stmt.Then, depth+1)
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, stmt.ElseIf, depth+1)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, stmt.Else, depth+1)
}

func writeStaticForDump(writer io.Writer, stmt *StaticForStmt, depth int) error {
	err := writeDumpLine(writer, depth, "StaticForStmt%s %s", formatSpan(stmt), stmt.Binding.Name)
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, stmt.Iter, depth+1)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, stmt.Body, depth+1)
}

func writeLabeledChildDump(writer io.Writer, label string, child Node, depth int) error {
	err := writeDumpLine(writer, depth, "%s", label)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, child, depth+1)
}

func writeAssignDump(writer io.Writer, stmt *AssignStmt, depth int) error {
	err := writeDumpLine(writer, depth, "AssignStmt%s %s", formatSpan(stmt), stmt.Op)
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, stmt.Target, depth+1)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, stmt.Value, depth+1)
}

func writeIncDecDump(writer io.Writer, stmt *IncDecStmt, depth int) error {
	err := writeDumpLine(writer, depth, "IncDecStmt%s %s", formatSpan(stmt), stmt.Op)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, stmt.Target, depth+1)
}

func writeExprStmtDump(writer io.Writer, stmt *ExprStmt, depth int) error {
	err := writeDumpLine(writer, depth, "ExprStmt%s", formatSpan(stmt))
	if err != nil {
		return err
	}

	return writeNodeDump(writer, stmt.Expr, depth+1)
}

func writeExprDump(writer io.Writer, node Node, depth int) error {
	handled, err := writeCompoundExprDump(writer, node, depth)
	if handled {
		return err
	}

	return writeLeafExprDump(writer, node, depth)
}

func writeCompoundExprDump(writer io.Writer, node Node, depth int) (bool, error) {
	switch typed := node.(type) {
	case *CallExpr:
		return true, writeCallDump(writer, typed, depth)
	case *CallArg:
		return true, writeCallArgDump(writer, typed, depth)
	case *SelectorExpr:
		return true, writeSelectorDump(writer, typed, depth)
	case *BinaryExpr:
		return true, writeBinaryDump(writer, typed, depth)
	case *UnaryExpr:
		return true, writeUnaryDump(writer, typed, depth)
	case *ParenExpr:
		return true, writeParenDump(writer, typed, depth)
	default:
		return false, nil
	}
}

func writeLeafExprDump(writer io.Writer, node Node, depth int) error {
	switch typed := node.(type) {
	case *IdentExpr:
		return writeDumpLine(writer, depth, "IdentExpr%s %s", formatSpan(typed), typed.Name)
	case *LeadingDotExpr:
		return writeDumpLine(writer, depth, "LeadingDotExpr%s .%s", formatSpan(typed), typed.Member.Name)
	case *IntLit:
		return writeDumpLine(writer, depth, "IntLit%s %d%s", formatSpan(typed), typed.Value, typed.Suffix)
	case *StringLit:
		return writeDumpLine(writer, depth, "StringLit%s %q", formatSpan(typed), string(typed.Value))
	case *BoolLit:
		return writeDumpLine(writer, depth, "BoolLit%s %t", formatSpan(typed), typed.Value)
	case *BadExpr:
		return writeDumpLine(writer, depth, "BadExpr%s", formatSpan(typed))
	default:
		return nil
	}
}

func writeCallDump(writer io.Writer, expr *CallExpr, depth int) error {
	err := writeDumpLine(writer, depth, "CallExpr%s", formatSpan(expr))
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, expr.Callee, depth+1)
	if err != nil {
		return err
	}

	for _, typeArg := range expr.TypeArgs {
		err = writeNodeDump(writer, typeArg, depth+1)
		if err != nil {
			return err
		}
	}

	for _, arg := range expr.Args {
		err = writeNodeDump(writer, arg, depth+1)
		if err != nil {
			return err
		}
	}

	return nil
}

func writeCallArgDump(writer io.Writer, arg *CallArg, depth int) error {
	var err error
	if arg.Label != nil {
		err = writeDumpLine(writer, depth, "CallArg%s %s:", formatSpan(arg), arg.Label.Name)
	} else {
		err = writeDumpLine(writer, depth, "CallArg%s", formatSpan(arg))
	}

	if err != nil {
		return err
	}

	return writeNodeDump(writer, arg.Value, depth+1)
}

func writeSelectorDump(writer io.Writer, expr *SelectorExpr, depth int) error {
	err := writeDumpLine(writer, depth, "SelectorExpr%s .%s", formatSpan(expr), expr.Member.Name)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, expr.BaseExpr, depth+1)
}

func writeBinaryDump(writer io.Writer, expr *BinaryExpr, depth int) error {
	err := writeDumpLine(writer, depth, "BinaryExpr%s %s", formatSpan(expr), expr.Op)
	if err != nil {
		return err
	}

	err = writeNodeDump(writer, expr.Left, depth+1)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, expr.Right, depth+1)
}

func writeUnaryDump(writer io.Writer, expr *UnaryExpr, depth int) error {
	err := writeDumpLine(writer, depth, "UnaryExpr%s %s", formatSpan(expr), expr.Op)
	if err != nil {
		return err
	}

	return writeNodeDump(writer, expr.Operand, depth+1)
}

func writeParenDump(writer io.Writer, expr *ParenExpr, depth int) error {
	err := writeDumpLine(writer, depth, "ParenExpr%s", formatSpan(expr))
	if err != nil {
		return err
	}

	return writeNodeDump(writer, expr.Expr, depth+1)
}
