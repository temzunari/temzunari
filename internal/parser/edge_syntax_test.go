package parser_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

type parserBoundaryCase struct {
	name      string
	src       string
	wantError bool
}

func parserBoundaryCases() []parserBoundaryCase {
	deepExpr := strings.Repeat("(", 24) + "1i32" + strings.Repeat(")", 24)
	extra := parserEdgeRegressionCases()

	base := []parserBoundaryCase{
		{
			name: "nested_generics_double_close",
			src: "function f(x: Vec<Option<Int64>>): Result<Vec<Int32>, Int32> {\n" +
				"    return Result<Vec<Int32>, Int32>.Err(err: 1i32);\n}\n",
			wantError: false,
		},
		{
			name:      "generic_type_alias_and_spaced_assign",
			src:       "type Alias Vec<Int32>;\nfunction f<T>(x: T): T {\n    const y: Vec<Int32> = x;\n    return y;\n}\n",
			wantError: false,
		},
		{
			name:      "generic_adjacent_ge_splits_losslessly",
			src:       "function f<T>(x: T): T {\n    const y: Vec<Int32>=x;\n    return y;\n}\n",
			wantError: false,
		},
		{
			name: "generic_adjacent_shreq_splits_losslessly",
			src: "function f<T>(x: T): T {\n" +
				"    const y: Vec<Option<Int32>>=x;\n" +
				"    const z: Vec<Vec<Option<Int32>>>=x;\n" +
				"    return y;\n}\n",
			wantError: false,
		},
		{
			name:      "deep_paren_and_block_nesting",
			src:       "function main() {\n    const x = " + deepExpr + ";\n}\n",
			wantError: false,
		},
		{
			name: "recovery_broken_decl_preserves_source",
			src: "function broken(a: Int32, {\n    var x = 1i32 + ;\n" +
				"    if (x == ) { return }\n}\nfunction ok(): Int32 { return 42i32; }\n",
			wantError: true,
		},
	}

	all := make([]parserBoundaryCase, 0, len(base)+len(extra))
	all = append(all, base...)
	all = append(all, extra...)

	return all
}

func parserEdgeRegressionCases() []parserBoundaryCase {
	return []parserBoundaryCase{
		{
			name: "generic_call_with_assoc_type_binding_lookahead",
			src: "function main() {\n" +
				"    const a = f<Iter<Item = Int32>>(x: 1i32);\n" +
				"    const b = f<Iter<Item = Vec<Int32>>>(x: 2i32);\n" +
				"    const c = Iter<Item = Int32>.new();\n}\n",
			wantError: false,
		},
		{
			name: "assoc_type_with_attribute_in_trait_and_impl",
			src: "trait Seq {\n" +
				"    @doc(\"elem\")\n" +
				"    type Item;\n" +
				"}\n" +
				"implement Seq for Int32 {\n" +
				"    @doc(\"bound\")\n" +
				"    type Item = Int32;\n" +
				"}\n",
			wantError: false,
		},
		{
			name: "quote_metavar_stmt_with_semicolon",
			src: "macro wrap($body: block, $x: expr) {\n" +
				"    return quote {\n" +
				"        $body;\n" +
				"        $x = 1i32;\n" +
				"        $x++;\n" +
				"        $x.ping();\n" +
				"        const ok = $x is 1i32;\n" +
				"    };\n" +
				"}\n",
			wantError: false,
		},
		{
			name: "static_switch_stmt_and_nested",
			src: "function pick(x: Int32): Int32 {\n" +
				"    static switch (x) {\n" +
				"    case 1i32, 2i32:\n" +
				"        static switch (true) {\n" +
				"        case true:\n" +
				"            return 10i32;\n" +
				"        default:\n" +
				"            return 20i32;\n" +
				"        }\n" +
				"    default:\n" +
				"        return 0i32;\n" +
				"    }\n" +
				"}\n",
			wantError: false,
		},
		{
			name: "static_switch_stmt_broken_recovers_losslessly",
			src: "function bad(x: Int32) {\n" +
				"    static switch (x) {\n        oops;\n" +
				"    case 1i32:\n        return;\n    }\n}\n",
			wantError: true,
		},
	}
}

func TestParserBoundarySyntaxAndLosslessRecovery(t *testing.T) {
	t.Parallel()

	for _, testCase := range parserBoundaryCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			fileSet := source.NewFileSet()
			srcFile := fileSet.Add(testCase.name+".tmznr", testCase.src)
			bag := diag.NewBag()

			tree, err := parser.Parse(srcFile, bag)
			if err != nil {
				t.Fatalf("Parse failed: %v", err)
			}

			if bag.HasErrors() != testCase.wantError {
				t.Fatalf("HasErrors = %v, want %v (diags=%+v)", bag.HasErrors(), testCase.wantError, bag.Diagnostics())
			}

			rebuilt, textErr := tree.Text()
			if textErr != nil {
				t.Fatalf("tree.Text() failed: %v", textErr)
			}

			if rebuilt != testCase.src {
				t.Fatalf("lossless CST invariant violated:\ngot:  %q\nwant: %q", rebuilt, testCase.src)
			}
		})
	}
}

func TestParserAssocTypeAttrNotOrphaned(t *testing.T) {
	t.Parallel()

	src := "trait Seq {\n    @doc(\"elem\")\n    type Item;\n}\n"
	tree := parseCleanEdge(t, "assoc_attr.tmznr", src)

	traitNode, ok := tree.Root().FirstChildNode(cst.NodeTraitDecl)
	if !ok {
		t.Fatalf("expected NodeTraitDecl")
	}

	if _, orphan := traitNode.FirstChildNode(cst.NodeAttribute); orphan {
		t.Fatalf("attribute was orphaned directly on NodeTraitDecl")
	}

	assocNode, hasAssoc := traitNode.FirstChildNode(cst.NodeAssocTypeDecl)
	if !hasAssoc {
		t.Fatalf("expected NodeAssocTypeDecl inside NodeTraitDecl")
	}

	if _, attached := assocNode.FirstChildNode(cst.NodeAttribute); !attached {
		t.Fatalf("expected NodeAttribute to be attached to NodeAssocTypeDecl")
	}
}

func TestParserGenericCallAssocBindingAndQuoteMetaStmt(t *testing.T) {
	t.Parallel()

	t.Run("generic_call_with_assoc_binding_not_binary_lt", func(t *testing.T) {
		t.Parallel()

		src := "function main() { const a = f<Iter<Item = Int32>>(x: 1i32); }\n"
		tree := parseCleanEdge(t, "assoc_call.tmznr", src)
		callCount := countNodeKind(tree.Root(), cst.NodeCallExpr)
		binaryCount := countNodeKind(tree.Root(), cst.NodeBinaryExpr)

		if callCount != 1 || binaryCount != 0 {
			t.Fatalf("expected 1 NodeCallExpr and 0 NodeBinaryExpr, got call=%d binary=%d", callCount, binaryCount)
		}
	})

	t.Run("quote_metavar_stmt_with_semicolon_is_meta_var_stmt", func(t *testing.T) {
		t.Parallel()

		src := "macro m($body: block, $x: expr) {\n" +
			"    return quote { $body; $x = 1i32; $body static if (true) {} };\n" +
			"}\n"
		tree := parseCleanEdge(t, "quote_meta.tmznr", src)
		metaStmtCount := countNodeKind(tree.Root(), cst.NodeMetaVarStmt)
		assignCount := countNodeKind(tree.Root(), cst.NodeAssignStmt)

		const wantMetaStmts = 2
		if metaStmtCount != wantMetaStmts || assignCount != 1 {
			t.Fatalf("metaStmtCount=%d assignCount=%d, want 2 and 1", metaStmtCount, assignCount)
		}
	})
}

func countNodeKind(root *cst.Node, target cst.NodeKind) int {
	count := 0

	root.Walk(func(elem cst.Element) bool {
		if node, isNode := elem.AsNode(); isNode && node.Kind() == target {
			count++
		}

		return true
	})

	return count
}

func parseCleanEdge(t *testing.T, name, src string) *cst.Tree {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(name, src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}

	if bag.HasErrors() {
		t.Fatalf("unexpected parse errors: %+v", bag.Diagnostics())
	}

	rebuilt, textErr := tree.Text()
	if textErr != nil || rebuilt != src {
		t.Fatalf("lossless CST check failed: err=%v rebuilt=%q want=%q", textErr, rebuilt, src)
	}

	return tree
}
