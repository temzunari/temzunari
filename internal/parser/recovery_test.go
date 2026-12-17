package parser_test

import (
	"errors"
	"testing"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

func parseWithDiagnostics(t *testing.T, name, content string) (*source.File, *cst.Tree, *diag.Bag) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add(name, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(file, bag)
	if err != nil {
		t.Fatalf("Parse(%q) returned unexpected structural error: %v", name, err)
	}

	assertLosslessTree(t, file, tree)

	return file, tree, bag
}

func hasDiagnosticCode(bag *diag.Bag, code string) bool {
	for _, item := range bag.Diagnostics() {
		if item.Code == code {
			return true
		}
	}

	return false
}

func TestParseNilFileError(t *testing.T) {
	t.Parallel()

	_, parseErr := parser.Parse(nil, nil)
	if !errors.Is(parseErr, parser.ErrNilFile) {
		t.Fatalf("Parse(nil, nil) err = %v, want ErrNilFile", parseErr)
	}

	_, parseTokensErr := parser.ParseTokens(nil, nil, nil)
	if !errors.Is(parseTokensErr, parser.ErrNilFile) {
		t.Fatalf("ParseTokens(nil, nil, nil) err = %v, want ErrNilFile", parseTokensErr)
	}
}

func TestParseEmptyAndTriviaOnlyFiles(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		content string
	}{
		{name: "empty", content: ""},
		{name: "whitespace_only", content: "   \t\n\r\n  "},
		{name: "comments_only", content: "// line 1\n// line 2\n"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, tree := parseClean(t, testCase.name+".tmznr", testCase.content)

			srcFile, ok := tree.SourceFile()
			if !ok {
				t.Fatalf("expected SourceFile root")
			}

			if len(srcFile.Decls()) != 0 {
				t.Fatalf("len(Decls()) = %d, want 0", len(srcFile.Decls()))
			}
		})
	}
}

func TestRecoverPositionalArgument(t *testing.T) {
	t.Parallel()

	src := `function main() {
    f(to: out, (-x));
}
`
	file, tree, bag := parseWithDiagnostics(t, "positional_arg.tmznr", src)

	if !hasDiagnosticCode(bag, "E0106") {
		t.Fatalf("expected E0106 diagnostic for positional argument, got %+v", bag.Diagnostics())
	}

	srcFile, _ := tree.SourceFile()
	fnDecl, _ := cst.AsFunctionDecl(srcFile.Decls()[0])
	body, _ := fnDecl.Body()
	exprStmt, _ := cst.AsExprStmt(body.Statements()[0])
	callNode, _ := exprStmt.Expr()
	callExpr, _ := cst.AsCallExpr(callNode)
	argList, _ := callExpr.Args()
	args := argList.Args()

	if len(args) != 2 {
		t.Fatalf("len(Args()) = %d, want 2", len(args))
	}

	labelTok, hasLabel := args[0].Label()
	assertTokenText(t, file, labelTok, hasLabel, "to")

	if _, hasPosLabel := args[1].Label(); hasPosLabel {
		t.Fatalf("expected recovered positional arg to have no label")
	}

	valNode, hasVal := args[1].Value()
	if !hasVal || valNode.Kind() != cst.NodeParenExpr {
		t.Fatalf("expected ParenExpr in recovered positional arg")
	}
}

func TestRecoverMissingSemicolonAndContinue(t *testing.T) {
	t.Parallel()

	src := `function main() {
    var a = 1i32
    var b = 2i32;
    return;
}
`
	_, tree, bag := parseWithDiagnostics(t, "missing_semi.tmznr", src)

	if !hasDiagnosticCode(bag, "E0101") {
		t.Fatalf("expected E0101 diagnostic, got %+v", bag.Diagnostics())
	}

	srcFile, _ := tree.SourceFile()
	fnDecl, _ := cst.AsFunctionDecl(srcFile.Decls()[0])
	body, _ := fnDecl.Body()

	if len(body.Statements()) != 3 {
		t.Fatalf("len(Statements()) = %d, want 3 recovered statements", len(body.Statements()))
	}
}

func TestRecoverInvalidTopLevelAndPublic(t *testing.T) {
	t.Parallel()

	src := `123 + 456
public import std.io;
function ok() {
    return;
}
`
	file, tree, bag := parseWithDiagnostics(t, "top_level_recovery.tmznr", src)

	if bag.ErrorCount() < 2 {
		t.Fatalf("expected at least 2 diagnostics, got %d", bag.ErrorCount())
	}

	if !hasDiagnosticCode(bag, "E0102") {
		t.Fatalf("expected E0102 diagnostic, got %+v", bag.Diagnostics())
	}

	srcFile, _ := tree.SourceFile()
	decls := srcFile.Decls()

	if len(decls) != 2 {
		t.Fatalf("len(Decls()) = %d, want 2 (import + function)", len(decls))
	}

	fnDecl, isFn := cst.AsFunctionDecl(decls[1])
	if !isFn {
		t.Fatalf("expected recovered FunctionDecl")
	}

	nameTok, hasName := fnDecl.Name()
	assertTokenText(t, file, nameTok, hasName, "ok")
}

func TestRecoverInvalidBindingsAndStructFields(t *testing.T) {
	t.Parallel()

	src := `const missing_init: Int32;
var missing_both;
type Broken struct {
    ;
    ok: Int32
}
`
	file, tree, bag := parseWithDiagnostics(t, "invalid_bindings.tmznr", src)

	if !hasDiagnosticCode(bag, "E0108") {
		t.Fatalf("expected E0108 for invalid const/var declarations")
	}

	if !hasDiagnosticCode(bag, "E0107") {
		t.Fatalf("expected E0107 for invalid struct field token")
	}

	srcFile, _ := tree.SourceFile()
	typeDecl, _ := cst.AsTypeDecl(srcFile.Decls()[2])
	bodyNode, _ := typeDecl.Body()
	structType, _ := cst.AsStructType(bodyNode)

	if len(structType.Fields()) != 1 {
		t.Fatalf("len(Fields()) = %d, want 1 recovered field", len(structType.Fields()))
	}

	fieldName, hasFieldName := structType.Fields()[0].Name()
	assertTokenText(t, file, fieldName, hasFieldName, "ok")
}

func TestRecoverMalformedInputsAlwaysTerminateLosslessly(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "unclosed_block", src: "function main() { var x = 1i32;"},
		{name: "unclosed_paren", src: "function main() { if (a + b { return; } }"},
		{name: "unclosed_args", src: "function main() { f(a: 1i32, b: ; }"},
		{name: "unclosed_type_params", src: "function f<T, (x: T) {}"},
		{name: "empty_type_params", src: "function f<>() {}"},
		{name: "empty_for_parens", src: "function f() { for () { break; } }"},
		{name: "lexer_invalid_and_unterminated_string", src: "function f() { @@@ \"unterminated\n return 1i32; }"},
		{name: "stray_closing_delimiters", src: "))) }}} ]]] ;;;"},
		{name: "missing_type_before_equals", src: "function f() { var x: = 1i32; }"},
		{name: "missing_expr_in_parens", src: "function f() { var x = (); }"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, _, bag := parseWithDiagnostics(t, testCase.name+".tmznr", testCase.src)
			if !bag.HasErrors() {
				t.Fatalf("expected at least one error diagnostic for %q", testCase.src)
			}
		})
	}
}
