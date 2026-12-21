package ast_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
)

const (
	nodeLabelNamedType = "NamedType"
	nodeLabelParam     = "Param"
	nodeLabelIdentExpr = "IdentExpr"
)

func classifyWalkNode(node ast.Node) string {
	if label, ok := classifyWalkDeclOrType(node); ok {
		return label
	}

	switch node.(type) {
	case *ast.BlockStmt:
		return "BlockStmt"
	case *ast.ReturnStmt:
		return "ReturnStmt"
	case *ast.BinaryExpr:
		return "BinaryExpr"
	case *ast.IdentExpr:
		return nodeLabelIdentExpr
	default:
		return "Other"
	}
}

func classifyWalkDeclOrType(node ast.Node) (string, bool) {
	switch node.(type) {
	case *ast.File:
		return "File", true
	case *ast.ImportDecl:
		return "ImportDecl", true
	case *ast.FunctionDecl:
		return "FunctionDecl", true
	case *ast.Param:
		return nodeLabelParam, true
	case *ast.NamedType:
		return nodeLabelNamedType, true
	default:
		return "", false
	}
}

func TestWalkPreOrderAndPruning(t *testing.T) {
	t.Parallel()

	src := `import std.io;

function add(a: Int32, b: Int32): Int32 {
    return a + b;
}
`
	_, astFile := lowerClean(t, "walk.tmznr", src)

	var visited []string

	ast.Walk(astFile, func(node ast.Node) bool {
		visited = append(visited, classifyWalkNode(node))

		return true
	})

	want := []string{
		"File",
		"ImportDecl",
		"FunctionDecl",
		nodeLabelParam, nodeLabelNamedType,
		nodeLabelParam, nodeLabelNamedType,
		nodeLabelNamedType,
		"BlockStmt",
		"ReturnStmt",
		"BinaryExpr",
		nodeLabelIdentExpr, nodeLabelIdentExpr,
	}

	if strings.Join(visited, ",") != strings.Join(want, ",") {
		t.Fatalf("Walk visited = %v, want %v", visited, want)
	}

	assertWalkPrunesBlock(t, astFile)
	assertWalkIgnoresNil(t, astFile)
}

func assertWalkPrunesBlock(t *testing.T, astFile *ast.File) {
	t.Helper()

	prunedCount := 0

	ast.Walk(astFile, func(node ast.Node) bool {
		if _, isBlock := node.(*ast.BlockStmt); isBlock {
			return false
		}

		if _, isRet := node.(*ast.ReturnStmt); isRet {
			prunedCount++
		}

		return true
	})

	if prunedCount != 0 {
		t.Fatalf("expected ReturnStmt inside pruned BlockStmt not to be visited")
	}
}

func assertWalkIgnoresNil(t *testing.T, astFile *ast.File) {
	t.Helper()

	var nilBlock *ast.BlockStmt

	nilVisits := 0
	countVisit := func(_ ast.Node) bool {
		nilVisits++

		return true
	}

	ast.Walk(nil, countVisit)
	ast.Walk(nilBlock, countVisit)
	ast.Walk(astFile, nil)

	if nilVisits != 0 {
		t.Fatalf("expected 0 visits for nil nodes, got %d", nilVisits)
	}
}

func TestDumpSnapshotAndRenderedDiagnostics(t *testing.T) {
	t.Parallel()

	src := `import std.io;

function main() {
    const x = 1i32 + 2i32;
    return;
}
`
	_, astFile := lowerClean(t, "dump.tmznr", src)

	gotDump, err := ast.Dump(astFile)
	if err != nil {
		t.Fatalf("ast.Dump error: %v", err)
	}

	expectedFragments := []string{
		"File@0..",
		"  ImportDecl@",
		"std.io",
		"  FunctionDecl@",
		"main",
		"      ConstDecl@",
		"        BinaryExpr@",
		"          IntLit@",
		"1i32",
		"2i32",
		"      ReturnStmt@",
	}

	for _, fragment := range expectedFragments {
		if !strings.Contains(gotDump, fragment) {
			t.Fatalf("Dump output missing %q:\n%s", fragment, gotDump)
		}
	}

	emptyDump, nilErr := ast.Dump(nil)
	if nilErr != nil || emptyDump != "" {
		t.Fatalf("Dump(nil) = (%q, %v), want (\"\", nil)", emptyDump, nilErr)
	}

	badSrc := "function f() { var x = -129i8; var s = \"\\q\"; break; }\n"
	fileSet, _, _, bag := lowerWithDiagnostics(t, "bad.tmznr", badSrc)
	renderer := diag.NewRendererWithOptions(diag.RenderOptions{Color: false, TabWidth: 0})
	rendered := renderer.FormatAll(fileSet, bag.Diagnostics())

	for _, wantCode := range []string{
		diagCodeIntLiteralOverflow,
		diagCodeInvalidEscape,
		diagCodeLoopControlOutside,
	} {
		if !strings.Contains(rendered, wantCode) {
			t.Fatalf("rendered diagnostics missing %s:\n%s", wantCode, rendered)
		}
	}
}

func TestLowerWalkAndDumpStaticSwitchStmtAndAssocAttr(t *testing.T) {
	t.Parallel()

	src := `trait Seq {
    @doc("item")
    type Item;
}

function choose(x: Int32): Int32 {
    static switch (x) {
    case 1i32, 2i32:
        return 10i32;
    default:
        return 0i32;
    }
}
`
	_, astFile := lowerClean(t, "static_switch.tmznr", src)

	assertTraitAssocAttrLowered(t, astFile)
	assertStaticSwitchWalkAndDump(t, astFile)
}

func assertTraitAssocAttrLowered(t *testing.T, astFile *ast.File) {
	t.Helper()

	const wantDecls = 2
	if len(astFile.Decls) != wantDecls {
		t.Fatalf("len(Decls) = %d, want %d", len(astFile.Decls), wantDecls)
	}

	traitDecl, ok := astFile.Decls[0].(*ast.TraitDecl)
	if !ok {
		t.Fatalf("expected *ast.TraitDecl, got %T", astFile.Decls[0])
	}

	if len(traitDecl.Attributes) != 0 {
		t.Fatalf("expected TraitDecl.Attributes to be empty, got %d", len(traitDecl.Attributes))
	}

	if len(traitDecl.AssocTypes) != 1 || len(traitDecl.AssocTypes[0].Attributes) != 1 {
		t.Fatalf("expected AssocTypeDecl to own 1 attribute, got %+v", traitDecl.AssocTypes)
	}
}

func assertStaticSwitchWalkAndDump(t *testing.T, astFile *ast.File) {
	t.Helper()

	var (
		sawStaticSwitch bool
		sawAttr         bool
		caseCount       int
	)

	ast.Walk(astFile, func(node ast.Node) bool {
		switch node.(type) {
		case *ast.StaticSwitchStmt:
			sawStaticSwitch = true
		case *ast.SwitchCase:
			caseCount++
		case *ast.Attribute:
			sawAttr = true
		}

		return true
	})

	const wantCases = 2
	if !sawStaticSwitch || !sawAttr || caseCount != wantCases {
		t.Fatalf("Walk got staticSwitch=%v attr=%v cases=%d, want true/true/2",
			sawStaticSwitch, sawAttr, caseCount)
	}

	dumped, err := ast.Dump(astFile)
	if err != nil {
		t.Fatalf("ast.Dump error: %v", err)
	}

	for _, fragment := range []string{"StaticSwitchStmt@", "SwitchCase@", "SwitchCase default@"} {
		if !strings.Contains(dumped, fragment) {
			t.Fatalf("Dump output missing %q:\n%s", fragment, dumped)
		}
	}
}
