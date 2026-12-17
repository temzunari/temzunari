package cst_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/cst"
)

func TestNodeKindString(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		kind cst.NodeKind
		want string
	}{
		{kind: cst.NodeInvalid, want: "INVALID"},
		{kind: cst.NodeError, want: "ERROR"},
		{kind: cst.NodeSourceFile, want: "SOURCE_FILE"},
		{kind: cst.NodeImportDecl, want: "IMPORT_DECL"},
		{kind: cst.NodePath, want: "PATH"},
		{kind: cst.NodeFunctionDecl, want: "FUNCTION_DECL"},
		{kind: cst.NodeTypeParamList, want: "TYPE_PARAM_LIST"},
		{kind: cst.NodeTypeParam, want: "TYPE_PARAM"},
		{kind: cst.NodeParamList, want: "PARAM_LIST"},
		{kind: cst.NodeParam, want: "PARAM"},
		{kind: cst.NodeReturnType, want: "RETURN_TYPE"},
		{kind: cst.NodeTypeDecl, want: "TYPE_DECL"},
		{kind: cst.NodeStructType, want: "STRUCT_TYPE"},
		{kind: cst.NodeFieldDecl, want: "FIELD_DECL"},
		{kind: cst.NodeBlock, want: "BLOCK"},
		{kind: cst.NodeVarDecl, want: "VAR_DECL"},
		{kind: cst.NodeConstDecl, want: "CONST_DECL"},
		{kind: cst.NodeReturnStmt, want: "RETURN_STMT"},
		{kind: cst.NodeIfStmt, want: "IF_STMT"},
		{kind: cst.NodeElseClause, want: "ELSE_CLAUSE"},
		{kind: cst.NodeForStmt, want: "FOR_STMT"},
		{kind: cst.NodeForInit, want: "FOR_INIT"},
		{kind: cst.NodeForCond, want: "FOR_COND"},
		{kind: cst.NodeForPost, want: "FOR_POST"},
		{kind: cst.NodeBreakStmt, want: "BREAK_STMT"},
		{kind: cst.NodeContinueStmt, want: "CONTINUE_STMT"},
		{kind: cst.NodeAssignStmt, want: "ASSIGN_STMT"},
		{kind: cst.NodeIncDecStmt, want: "INC_DEC_STMT"},
		{kind: cst.NodeExprStmt, want: "EXPR_STMT"},
		{kind: cst.NodeCallExpr, want: "CALL_EXPR"},
		{kind: cst.NodeArgList, want: "ARG_LIST"},
		{kind: cst.NodeArg, want: "ARG"},
		{kind: cst.NodeSelectorExpr, want: "SELECTOR_EXPR"},
		{kind: cst.NodeBinaryExpr, want: "BINARY_EXPR"},
		{kind: cst.NodeUnaryExpr, want: "UNARY_EXPR"},
		{kind: cst.NodeParenExpr, want: "PAREN_EXPR"},
		{kind: cst.NodeIdentExpr, want: "IDENT_EXPR"},
		{kind: cst.NodeLiteralExpr, want: "LITERAL_EXPR"},
		{kind: cst.NodeNamedType, want: "NAMED_TYPE"},
		{kind: cst.NodeSliceType, want: "SLICE_TYPE"},
		{kind: cst.NodeTypeArgList, want: "TYPE_ARG_LIST"},
		{kind: cst.NodeKind(999), want: "UNKNOWN"},
	}

	for _, testCase := range testCases {
		got := testCase.kind.String()
		if got != testCase.want {
			t.Errorf("NodeKind(%d).String() = %q, want %q", testCase.kind, got, testCase.want)
		}
	}
}

func TestNodeKindValidityAndDeclPredicates(t *testing.T) {
	t.Parallel()

	if cst.NodeInvalid.IsValid() || cst.NodeKind(999).IsValid() {
		t.Errorf("expected invalid/out-of-range NodeKinds to report IsValid() == false")
	}

	if !cst.NodeSourceFile.IsValid() || !cst.NodeError.IsValid() {
		t.Errorf("expected known NodeKinds to report IsValid() == true")
	}

	declKinds := []cst.NodeKind{
		cst.NodeImportDecl,
		cst.NodeFunctionDecl,
		cst.NodeTypeDecl,
		cst.NodeVarDecl,
		cst.NodeConstDecl,
	}
	for _, kind := range declKinds {
		if !kind.IsDecl() {
			t.Errorf("expected %s.IsDecl() == true", kind)
		}
	}
}

func TestNodeKindStmtPredicates(t *testing.T) {
	t.Parallel()

	stmtKinds := []cst.NodeKind{
		cst.NodeBlock,
		cst.NodeVarDecl,
		cst.NodeConstDecl,
		cst.NodeReturnStmt,
		cst.NodeIfStmt,
		cst.NodeForStmt,
		cst.NodeBreakStmt,
		cst.NodeContinueStmt,
		cst.NodeAssignStmt,
		cst.NodeIncDecStmt,
		cst.NodeExprStmt,
	}
	for _, kind := range stmtKinds {
		if !kind.IsStmt() {
			t.Errorf("expected %s.IsStmt() == true", kind)
		}
	}

	nonStmtClauses := []cst.NodeKind{
		cst.NodeElseClause,
		cst.NodeForInit,
		cst.NodeForCond,
		cst.NodeForPost,
	}
	for _, kind := range nonStmtClauses {
		if kind.IsStmt() {
			t.Errorf("expected clause %s.IsStmt() == false", kind)
		}
	}
}

func TestNodeKindExprAndTypePredicates(t *testing.T) {
	t.Parallel()

	exprKinds := []cst.NodeKind{
		cst.NodeCallExpr,
		cst.NodeSelectorExpr,
		cst.NodeBinaryExpr,
		cst.NodeUnaryExpr,
		cst.NodeParenExpr,
		cst.NodeIdentExpr,
		cst.NodeLiteralExpr,
	}
	for _, kind := range exprKinds {
		if !kind.IsExpr() {
			t.Errorf("expected %s.IsExpr() == true", kind)
		}
	}

	if cst.NodeArgList.IsExpr() || cst.NodeArg.IsExpr() {
		t.Errorf("expected ArgList/Arg not to match IsExpr()")
	}

	typeKinds := []cst.NodeKind{
		cst.NodeNamedType,
		cst.NodeSliceType,
		cst.NodeStructType,
	}
	for _, kind := range typeKinds {
		if !kind.IsType() {
			t.Errorf("expected %s.IsType() == true", kind)
		}
	}

	if cst.NodeTypeArgList.IsType() || cst.NodePath.IsType() {
		t.Errorf("expected TypeArgList/Path not to match IsType()")
	}
}
