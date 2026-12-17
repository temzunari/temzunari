package parser_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

func parseClean(t *testing.T, name, content string) (*source.File, *cst.Tree) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add(name, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(file, bag)
	if err != nil {
		t.Fatalf("Parse(%q) returned unexpected error: %v", name, err)
	}

	if bag.HasErrors() {
		renderer := diag.NewRendererWithOptions(diag.RenderOptions{Color: false, TabWidth: 0})
		rendered := renderer.FormatAll(fileSet, bag.Diagnostics())
		t.Fatalf("Parse(%q) produced unexpected diagnostics:\n%s", name, rendered)
	}

	assertLosslessTree(t, file, tree)

	return file, tree
}

func assertLosslessTree(t *testing.T, file *source.File, tree *cst.Tree) {
	t.Helper()

	gotText, err := tree.Text()
	if err != nil {
		t.Fatalf("%s: tree.Text() failed: %v", file.Path(), err)
	}

	if gotText != file.Content() {
		t.Fatalf("%s: lossless round-trip mismatch:\ngot:\n%q\nwant:\n%q", file.Path(), gotText, file.Content())
	}

	if tree.Root().Span() != file.FullSpan() {
		t.Fatalf("%s: root span = %+v, want %+v", file.Path(), tree.Root().Span(), file.FullSpan())
	}
}

func assertTokenText(t *testing.T, file *source.File, tok *cst.Token, present bool, want string) {
	t.Helper()

	if !present {
		t.Fatalf("expected token %q to be present", want)
	}

	got := mustTokenText(t, file, tok)
	if got != want {
		t.Fatalf("token text = %q, want %q", got, want)
	}
}

func mustTokenText(t *testing.T, file *source.File, tok *cst.Token) string {
	t.Helper()

	text, err := tok.Text(file)
	if err != nil {
		t.Fatalf("tok.Text() failed: %v", err)
	}

	return text
}

func formatExprSexps(t *testing.T, file *source.File, node *cst.Node) string {
	t.Helper()

	if formatted, ok := formatLeafOrUnaryExpr(t, file, node); ok {
		return formatted
	}

	kind := node.Kind()

	if kind == cst.NodeBinaryExpr {
		binExpr, _ := cst.AsBinaryExpr(node)
		left, _ := binExpr.Left()
		opTok, _ := binExpr.Operator()
		right, _ := binExpr.Right()
		opText := mustTokenText(t, file, opTok)

		return "(" + opText + " " + formatExprSexps(t, file, left) + " " + formatExprSexps(t, file, right) + ")"
	}

	if kind == cst.NodeSelectorExpr {
		selExpr, _ := cst.AsSelectorExpr(node)
		base, _ := selExpr.Base()
		member, _ := selExpr.Member()

		return "(. " + formatExprSexps(t, file, base) + " " + mustTokenText(t, file, member) + ")"
	}

	if kind == cst.NodeCallExpr {
		return formatCallExprSexp(t, file, node)
	}

	t.Fatalf("unexpected expression node kind %s", kind)

	return ""
}

func formatLeafOrUnaryExpr(t *testing.T, file *source.File, node *cst.Node) (string, bool) {
	t.Helper()

	kind := node.Kind()

	if kind == cst.NodeIdentExpr {
		identExpr, _ := cst.AsIdentExpr(node)
		tok, _ := identExpr.Token()

		return mustTokenText(t, file, tok), true
	}

	if kind == cst.NodeLiteralExpr {
		litExpr, _ := cst.AsLiteralExpr(node)
		tok, _ := litExpr.Token()

		return mustTokenText(t, file, tok), true
	}

	if kind == cst.NodeParenExpr {
		parenExpr, _ := cst.AsParenExpr(node)
		inner, _ := parenExpr.Expr()

		return "(paren " + formatExprSexps(t, file, inner) + ")", true
	}

	if kind == cst.NodeUnaryExpr {
		unaryExpr, _ := cst.AsUnaryExpr(node)
		opTok, _ := unaryExpr.Operator()
		operand, _ := unaryExpr.Operand()

		return "(" + mustTokenText(t, file, opTok) + " " + formatExprSexps(t, file, operand) + ")", true
	}

	return "", false
}

func formatCallExprSexp(t *testing.T, file *source.File, node *cst.Node) string {
	t.Helper()

	callExpr, _ := cst.AsCallExpr(node)
	callee, _ := callExpr.Callee()

	var buf strings.Builder

	buf.WriteString("(call ")
	buf.WriteString(formatExprSexps(t, file, callee))
	appendTypeArgsSexp(t, file, &buf, callExpr)
	appendCallArgsSexp(t, file, &buf, callExpr)
	buf.WriteString(")")

	return buf.String()
}

func appendTypeArgsSexp(t *testing.T, file *source.File, buf *strings.Builder, callExpr cst.CallExpr) {
	t.Helper()

	typeArgs, hasTypeArgs := callExpr.TypeArgs()
	if !hasTypeArgs {
		return
	}

	buf.WriteString(" <")

	for idx, typeNode := range typeArgs.Types() {
		if idx > 0 {
			buf.WriteString(", ")
		}

		typeText, err := typeNode.Text(file)
		if err != nil {
			t.Fatalf("type arg text: %v", err)
		}

		buf.WriteString(typeText)
	}

	buf.WriteString(">")
}

func appendCallArgsSexp(t *testing.T, file *source.File, buf *strings.Builder, callExpr cst.CallExpr) {
	t.Helper()

	argList, hasArgs := callExpr.Args()
	if !hasArgs {
		return
	}

	for _, arg := range argList.Args() {
		buf.WriteString(" ")

		if labelTok, hasLabel := arg.Label(); hasLabel {
			buf.WriteString(mustTokenText(t, file, labelTok))
			buf.WriteString(":")
		}

		if valNode, hasVal := arg.Value(); hasVal {
			buf.WriteString(formatExprSexps(t, file, valNode))
		}
	}
}

func TestParseHelloWorld(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: "hello world");
}
`
	file, tree := parseClean(t, "hello.tmznr", src)

	srcFile, ok := tree.SourceFile()
	if !ok {
		t.Fatalf("expected SourceFile root")
	}

	if len(srcFile.Imports()) != 2 || len(srcFile.Decls()) != 3 {
		t.Fatalf("imports=%d decls=%d, want 2 and 3", len(srcFile.Imports()), len(srcFile.Decls()))
	}

	assertHelloMainBody(t, file, srcFile.Decls()[2])
}

func assertHelloMainBody(t *testing.T, file *source.File, declNode *cst.Node) {
	t.Helper()

	fnDecl, isFn := cst.AsFunctionDecl(declNode)
	if !isFn {
		t.Fatalf("expected FunctionDecl, got %s", declNode.Kind())
	}

	nameTok, hasName := fnDecl.Name()
	assertTokenText(t, file, nameTok, hasName, "main")

	body, hasBody := fnDecl.Body()
	if !hasBody || len(body.Statements()) != 2 {
		t.Fatalf("expected function body with 2 statements")
	}

	stmts := body.Statements()

	constDecl, isConst := cst.AsConstDecl(stmts[0])
	if !isConst {
		t.Fatalf("stmt[0] kind = %s, want CONST_DECL", stmts[0].Kind())
	}

	varNameTok, hasVarName := constDecl.Name()
	assertTokenText(t, file, varNameTok, hasVarName, "out")

	exprStmt, isExprStmt := cst.AsExprStmt(stmts[1])
	if !isExprStmt {
		t.Fatalf("stmt[1] kind = %s, want EXPR_STMT", stmts[1].Kind())
	}

	callNode, hasExpr := exprStmt.Expr()
	if !hasExpr {
		t.Fatalf("expected expression in expr stmt")
	}

	gotSexp := formatExprSexps(t, file, callNode)
	wantSexp := `(call (. fmt write) to:out format:"{}\n" value:"hello world")`

	if gotSexp != wantSexp {
		t.Fatalf("call sexp = %s, want %s", gotSexp, wantSexp)
	}
}

func TestParseDeclarationsAndTypes(t *testing.T) {
	t.Parallel()

	src := `import std.fmt as f;

public const max_size: USize = 64usize;
var buffer: []Byte;
public var greeting: []const Byte = "hi";

public type Pair<T, U> struct {
    public first: T
    second: option.Option<Box<U>>
}

public function write<T>(to: io.Writer, format: []const Byte, value: T): Int32 {
    return 0i32;
}
`
	file, tree := parseClean(t, "decls.tmznr", src)
	srcFile, _ := tree.SourceFile()

	decls := srcFile.Decls()
	if len(decls) != 6 {
		t.Fatalf("len(Decls()) = %d, want 6", len(decls))
	}

	impDecl, _ := cst.AsImportDecl(decls[0])
	aliasTok, hasAlias := impDecl.Alias()
	assertTokenText(t, file, aliasTok, hasAlias, "f")

	constDecl, isConst := cst.AsConstDecl(decls[1])
	if !isConst {
		t.Fatalf("expected ConstDecl, got %s", decls[1].Kind())
	}

	if _, hasPub := constDecl.PublicToken(); !hasPub {
		t.Fatalf("expected public on ConstDecl")
	}

	varDeclNoInit, isVar := cst.AsVarDecl(decls[2])
	if !isVar {
		t.Fatalf("expected VarDecl, got %s", decls[2].Kind())
	}

	if _, hasVal := varDeclNoInit.Value(); hasVal {
		t.Fatalf("expected var buffer to have no initializer")
	}

	assertParsedPairStruct(t, file, decls[4])
	assertParsedGenericWriteFn(t, file, decls[5])
}

func assertParsedPairStruct(t *testing.T, file *source.File, declNode *cst.Node) {
	t.Helper()

	typeDecl, isTypeDecl := cst.AsTypeDecl(declNode)
	if !isTypeDecl {
		t.Fatalf("expected TypeDecl, got %s", declNode.Kind())
	}

	nameTok, hasName := typeDecl.Name()
	assertTokenText(t, file, nameTok, hasName, "Pair")

	typeParams, hasTP := typeDecl.TypeParams()
	if !hasTP || len(typeParams.Params()) != 2 {
		t.Fatalf("expected 2 type params on Pair")
	}

	bodyNode, hasBody := typeDecl.Body()
	if !hasBody {
		t.Fatalf("expected TypeDecl body")
	}

	structType, isStruct := cst.AsStructType(bodyNode)
	if !isStruct {
		t.Fatalf("expected StructType, got %s", bodyNode.Kind())
	}

	fields := structType.Fields()
	if len(fields) != 2 {
		t.Fatalf("len(Fields()) = %d, want 2", len(fields))
	}

	secondTypeNode, hasSecondType := fields[1].Type()
	if !hasSecondType {
		t.Fatalf("expected type for second field")
	}

	gotTypeText, err := secondTypeNode.Text(file)
	if err != nil {
		t.Fatalf("second field type text: %v", err)
	}

	if gotTypeText != "option.Option<Box<U>>" {
		t.Fatalf("nested generic type text = %q, want %q", gotTypeText, "option.Option<Box<U>>")
	}
}

func assertParsedGenericWriteFn(t *testing.T, file *source.File, declNode *cst.Node) {
	t.Helper()

	fnDecl, isFn := cst.AsFunctionDecl(declNode)
	if !isFn {
		t.Fatalf("expected FunctionDecl, got %s", declNode.Kind())
	}

	fnName, hasName := fnDecl.Name()
	assertTokenText(t, file, fnName, hasName, "write")

	paramList, hasParams := fnDecl.Params()
	if !hasParams || len(paramList.Params()) != 3 {
		t.Fatalf("expected 3 parameters")
	}

	formatTypeNode, hasFormatType := paramList.Params()[1].Type()
	if !hasFormatType {
		t.Fatalf("expected format parameter type")
	}

	sliceType, isSlice := cst.AsSliceType(formatTypeNode)
	if !isSlice {
		t.Fatalf("expected SliceType, got %s", formatTypeNode.Kind())
	}

	if _, hasConst := sliceType.ConstToken(); !hasConst {
		t.Fatalf("expected const qualifier on []const Byte")
	}

	retClause, hasRet := fnDecl.ReturnType()
	if !hasRet {
		t.Fatalf("expected ReturnType")
	}

	retTypeNode, hasRetType := retClause.Type()
	if !hasRetType || retTypeNode.Kind() != cst.NodeNamedType {
		t.Fatalf("expected NamedType return type")
	}
}

func TestParseControlFlowAndStatements(t *testing.T) {
	t.Parallel()

	src := `function demo(limit: Int32): Int32 {
    var sum = 0i32;
    for (var n = 1i32; n <= limit; n++) {
        if (n % 2i32 == 1i32) {
            sum += n;
        } else if (n == 4i32) {
            continue;
        } else {
            break;
        }
    }
    for (sum > 0i32) {
        sum--;
    }
    for (;;) {
        break;
    }
    for {
        return sum;
    }
}
`
	file, tree := parseClean(t, "control_flow.tmznr", src)
	srcFile, _ := tree.SourceFile()
	fnDecl, _ := cst.AsFunctionDecl(srcFile.Decls()[0])
	body, _ := fnDecl.Body()
	stmts := body.Statements()

	if len(stmts) != 5 {
		t.Fatalf("len(Statements()) = %d, want 5", len(stmts))
	}

	assertThreeClauseFor(t, file, stmts[1])
	assertSingleCondFor(t, stmts[2])
	assertEmptyClausesFor(t, stmts[3])
	assertInfiniteFor(t, stmts[4])
}

func assertThreeClauseFor(t *testing.T, file *source.File, node *cst.Node) {
	t.Helper()

	forStmt, isFor := cst.AsForStmt(node)
	if !isFor {
		t.Fatalf("expected ForStmt, got %s", node.Kind())
	}

	assertThreeClauseForHeader(t, forStmt)

	forBody, _ := forStmt.Body()
	assertChainedIfElseBody(t, file, forBody.Statements()[0])
}

func assertThreeClauseForHeader(t *testing.T, forStmt cst.ForStmt) {
	t.Helper()

	initClause, hasInit := forStmt.Init()
	if !hasInit {
		t.Fatalf("expected ForInit")
	}

	initStmt, hasInitStmt := initClause.Stmt()
	if !hasInitStmt || initStmt.Kind() != cst.NodeVarDecl {
		t.Fatalf("expected VarDecl in ForInit")
	}

	varInit, _ := cst.AsVarDecl(initStmt)
	if _, hasSemi := varInit.SemicolonToken(); hasSemi {
		t.Fatalf("ForInit VarDecl should not own the separating semicolon")
	}

	if _, hasCond := forStmt.Cond(); !hasCond {
		t.Fatalf("expected ForCond")
	}

	postClause, hasPost := forStmt.Post()
	if !hasPost {
		t.Fatalf("expected ForPost")
	}

	postStmt, hasPostStmt := postClause.Stmt()
	if !hasPostStmt || postStmt.Kind() != cst.NodeIncDecStmt {
		t.Fatalf("expected IncDecStmt in ForPost")
	}
}

func assertChainedIfElseBody(t *testing.T, file *source.File, stmtNode *cst.Node) {
	t.Helper()

	ifStmt, isIf := cst.AsIfStmt(stmtNode)
	if !isIf {
		t.Fatalf("expected IfStmt inside for body")
	}

	elseClause, hasElse := ifStmt.ElseClause()
	if !hasElse {
		t.Fatalf("expected ElseClause")
	}

	elseIf, hasElseIf := elseClause.ElseIf()
	if !hasElseIf {
		t.Fatalf("expected else-if chain")
	}

	finalElse, hasFinalElse := elseIf.ElseClause()
	if !hasFinalElse {
		t.Fatalf("expected final else clause")
	}

	finalBlock, hasFinalBlock := finalElse.Block()
	if !hasFinalBlock || len(finalBlock.Statements()) != 1 {
		t.Fatalf("expected 1 statement in final else block")
	}

	breakStmt, isBreak := cst.AsBreakStmt(finalBlock.Statements()[0])
	if !isBreak {
		t.Fatalf("expected BreakStmt")
	}

	breakTok, hasBreakTok := breakStmt.BreakToken()
	assertTokenText(t, file, breakTok, hasBreakTok, "break")
}

func assertSingleCondFor(t *testing.T, node *cst.Node) {
	t.Helper()

	forStmt, isFor := cst.AsForStmt(node)
	if !isFor {
		t.Fatalf("expected ForStmt")
	}

	if _, hasInit := forStmt.Init(); hasInit {
		t.Fatalf("single-condition for should not have Init")
	}

	if _, hasCond := forStmt.Cond(); !hasCond {
		t.Fatalf("single-condition for should have Cond")
	}

	if _, hasPost := forStmt.Post(); hasPost {
		t.Fatalf("single-condition for should not have Post")
	}
}

func assertEmptyClausesFor(t *testing.T, node *cst.Node) {
	t.Helper()

	forStmt, isFor := cst.AsForStmt(node)
	if !isFor {
		t.Fatalf("expected ForStmt")
	}

	if _, hasInit := forStmt.Init(); hasInit {
		t.Fatalf("`for (;;)` should not have Init")
	}

	if _, hasCond := forStmt.Cond(); hasCond {
		t.Fatalf("`for (;;)` should not have Cond")
	}

	if _, hasPost := forStmt.Post(); hasPost {
		t.Fatalf("`for (;;)` should not have Post")
	}
}

func assertInfiniteFor(t *testing.T, node *cst.Node) {
	t.Helper()

	forStmt, isFor := cst.AsForStmt(node)
	if !isFor {
		t.Fatalf("expected ForStmt")
	}

	if _, hasCond := forStmt.Cond(); hasCond {
		t.Fatalf("`for { ... }` should not have Cond")
	}
}

type exprSexpCase struct {
	name string
	expr string
	want string
}

func exprPrecedenceCases() []exprSexpCase {
	return []exprSexpCase{
		{
			name: "arithmetic_precedence",
			expr: "1i32 + 2i32 * 3i32 - 4i32 / 2i32",
			want: "(- (+ 1i32 (* 2i32 3i32)) (/ 4i32 2i32))",
		},
		{
			name: "bitwise_higher_than_comparison",
			expr: "x & 1i32 == 0i32 || a | b ^ c & d << 2i32 != 0i32",
			want: "(|| (== (& x 1i32) 0i32) (!= (| a (^ b (& c (<< d 2i32)))) 0i32))",
		},
		{
			name: "logical_and_higher_than_or",
			expr: "a || b && c || d",
			want: "(|| (|| a (&& b c)) d)",
		},
		{
			name: "unary_and_postfix",
			expr: "-a.b(x: !flag, y: ~mask)",
			want: "(- (call (. a b) x:(! flag) y:(~ mask)))",
		},
		{
			name: "generic_call_with_nested_type_args",
			expr: "std.make<Option<Box<Int32>>>(value: 1i32)",
			want: "(call (. std make) <Option<Box<Int32>>> value:1i32)",
		},
		{
			name: "comparison_not_confused_with_generic_call",
			expr: "a < b && c > (d)",
			want: "(&& (< a b) (> c (paren d)))",
		},
		{
			name: "chained_selector_and_calls",
			expr: "a.b(x: 1i32).c<[]const Byte>(y: \"ok\")",
			want: `(call (. (call (. a b) x:1i32) c) <[]const Byte> y:"ok")`,
		},
	}
}

func TestParseExpressionPrecedenceAndCalls(t *testing.T) {
	t.Parallel()

	for _, testCase := range exprPrecedenceCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			src := "function f() { _ = " + testCase.expr + "; }"
			file, tree := parseClean(t, testCase.name+".tmznr", src)
			srcFile, _ := tree.SourceFile()
			fnDecl, _ := cst.AsFunctionDecl(srcFile.Decls()[0])
			body, _ := fnDecl.Body()

			assignStmt, isAssign := cst.AsAssignStmt(body.Statements()[0])
			if !isAssign {
				t.Fatalf("expected AssignStmt")
			}

			valNode, hasVal := assignStmt.Value()
			if !hasVal {
				t.Fatalf("expected RHS value")
			}

			got := formatExprSexps(t, file, valNode)
			if got != testCase.want {
				t.Fatalf("sexp = %s, want %s", got, testCase.want)
			}
		})
	}
}

func TestParseAllAssignOperators(t *testing.T) {
	t.Parallel()

	src := `function ops(x: Int32) {
    x = 1i32;
    x += 2i32;
    x -= 3i32;
    x *= 4i32;
    x /= 5i32;
    x %= 6i32;
    x <<= 1i32;
    x >>= 1i32;
    x &= 7i32;
    x |= 8i32;
    x ^= 9i32;
}
`
	file, tree := parseClean(t, "assign_ops.tmznr", src)
	srcFile, _ := tree.SourceFile()
	fnDecl, _ := cst.AsFunctionDecl(srcFile.Decls()[0])
	body, _ := fnDecl.Body()
	stmts := body.Statements()

	wantOps := []string{"=", "+=", "-=", "*=", "/=", "%=", "<<=", ">>=", "&=", "|=", "^="}
	if len(stmts) != len(wantOps) {
		t.Fatalf("len(Statements()) = %d, want %d", len(stmts), len(wantOps))
	}

	for idx, wantOp := range wantOps {
		assignStmt, isAssign := cst.AsAssignStmt(stmts[idx])
		if !isAssign {
			t.Fatalf("stmt[%d] kind = %s, want ASSIGN_STMT", idx, stmts[idx].Kind())
		}

		opTok, hasOp := assignStmt.Operator()
		assertTokenText(t, file, opTok, hasOp, wantOp)
	}
}

func TestParseE2ESamplesLosslessClean(t *testing.T) {
	t.Parallel()

	e2eRoot, err := os.OpenRoot(filepath.Join("..", "..", "e2e"))
	if err != nil {
		t.Fatalf("OpenRoot(e2e) failed: %v", err)
	}

	t.Cleanup(func() {
		closeErr := e2eRoot.Close()
		if closeErr != nil {
			t.Errorf("close e2e root: %v", closeErr)
		}
	})

	samples := []string{
		filepath.Join("hello", "hello.tmznr"),
		filepath.Join("control_flow", "sum_odd.tmznr"),
		filepath.Join("modules", "visibility", "main.tmznr"),
		filepath.Join("modules", "visibility", "counter.tmznr"),
		filepath.Join("modules", "visibility", "util", "step.tmznr"),
	}

	for _, samplePath := range samples {
		t.Run(samplePath, func(t *testing.T) {
			t.Parallel()

			rawBytes, readErr := e2eRoot.ReadFile(samplePath)
			if readErr != nil {
				t.Fatalf("ReadFile(%q) failed: %v", samplePath, readErr)
			}

			_, tree := parseClean(t, samplePath, string(rawBytes))

			if _, ok := tree.SourceFile(); !ok {
				t.Fatalf("%s: expected SourceFile root", samplePath)
			}
		})
	}
}

func TestParseTokensEntryPoint(t *testing.T) {
	t.Parallel()

	fileSet := source.NewFileSet()
	file := fileSet.Add("tokens.tmznr", "function main() { return; }\n")
	tokens := lexer.Tokenize(file, nil)

	tree, err := parser.ParseTokens(file, tokens, nil)
	if err != nil {
		t.Fatalf("ParseTokens() error: %v", err)
	}

	assertLosslessTree(t, file, tree)
}
