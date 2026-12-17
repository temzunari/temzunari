package ast_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

const (
	diagCodeMissingIntSuffix    = "E0201"
	diagCodeUnknownIntSuffix    = "E0202"
	diagCodeMalformedIntLiteral = "E0203"
	diagCodeIntLiteralOverflow  = "E0204"
	diagCodeInvalidEscape       = "E0205"
	diagCodeInvalidAssignTarget = "E0206"
	diagCodeForPostBinding      = "E0207"
	diagCodeLoopControlOutside  = "E0208"
	diagCodeLocalPublicModifier = "E0209"
)

func lowerClean(t *testing.T, name, content string) (*source.File, *ast.File) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add(name, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(file, bag)
	if err != nil {
		t.Fatalf("parser.Parse(%q) error: %v", name, err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("ast.Lower(%q) error: %v", name, err)
	}

	if bag.HasErrors() {
		renderer := diag.NewRendererWithOptions(diag.RenderOptions{Color: false, TabWidth: 0})
		t.Fatalf("unexpected diagnostics for %q:\n%s", name, renderer.FormatAll(fileSet, bag.Diagnostics()))
	}

	return file, astFile
}

func lowerWithDiagnostics(t *testing.T, name, content string) (*source.FileSet, *source.File, *ast.File, *diag.Bag) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add(name, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(file, bag)
	if err != nil {
		t.Fatalf("parser.Parse(%q) error: %v", name, err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("ast.Lower(%q) error: %v", name, err)
	}

	return fileSet, file, astFile, bag
}

func hasDiagCode(bag *diag.Bag, code string) bool {
	for _, item := range bag.Diagnostics() {
		if item.Code == code {
			return true
		}
	}

	return false
}

func countDiagCode(bag *diag.Bag, code string) int {
	count := 0

	for _, item := range bag.Diagnostics() {
		if item.Code == code {
			count++
		}
	}

	return count
}

func mustFunctionDecl(t *testing.T, decl ast.Decl, wantName string) *ast.FunctionDecl {
	t.Helper()

	fnDecl, isFn := decl.(*ast.FunctionDecl)
	if !isFn {
		t.Fatalf("decl = %T, want *ast.FunctionDecl", decl)
	}

	if fnDecl.Name.Name != wantName {
		t.Fatalf("FunctionDecl.Name = %q, want %q", fnDecl.Name.Name, wantName)
	}

	if fnDecl.Body == nil {
		t.Fatalf("FunctionDecl %q has nil Body", wantName)
	}

	return fnDecl
}

func TestLowerHelloWorld(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function main() {
    const out = io.stdout();
    fmt.write(to: out, format: "{}\n", value: "hello world");
}
`
	file, astFile := lowerClean(t, "hello.tmznr", src)

	if astFile.FileID != file.ID() {
		t.Fatalf("FileID = %v, want %v", astFile.FileID, file.ID())
	}

	imports := astFile.Imports()
	if len(imports) != 2 || imports[0].Path.String() != "std.fmt" || imports[1].Path.String() != "std.io" {
		t.Fatalf("unexpected imports: %#v", imports)
	}

	if len(astFile.Decls) != 3 {
		t.Fatalf("len(Decls) = %d, want 3", len(astFile.Decls))
	}

	fnDecl := mustFunctionDecl(t, astFile.Decls[2], "main")
	if fnDecl.Syntax() == nil || fnDecl.Syntax().Kind() != cst.NodeFunctionDecl {
		t.Fatalf("expected CST back-reference to NodeFunctionDecl")
	}

	assertHelloWorldCall(t, fnDecl.Body.Stmts)
}

func assertHelloWorldCall(t *testing.T, stmts []ast.Stmt) {
	t.Helper()

	if len(stmts) != 2 {
		t.Fatalf("len(stmts) = %d, want 2", len(stmts))
	}

	constDecl, isConst := stmts[0].(*ast.ConstDecl)
	if !isConst || constDecl.Name.Name != "out" {
		t.Fatalf("stmt[0] = %#v, want ConstDecl `out`", stmts[0])
	}

	exprStmt, isExprStmt := stmts[1].(*ast.ExprStmt)
	if !isExprStmt {
		t.Fatalf("stmt[1] = %T, want *ast.ExprStmt", stmts[1])
	}

	callExpr, isCall := exprStmt.Expr.(*ast.CallExpr)
	if !isCall || len(callExpr.Args) != 3 {
		t.Fatalf("expected CallExpr with 3 args, got %#v", exprStmt.Expr)
	}

	assertStringLitBytes(t, callExpr.Args[1].Value, []byte("{}\n"))
	assertStringLitBytes(t, callExpr.Args[2].Value, []byte("hello world"))
}

func assertStringLitBytes(t *testing.T, expr ast.Expr, want []byte) {
	t.Helper()

	strLit, isStr := expr.(*ast.StringLit)
	if !isStr {
		t.Fatalf("expr = %T, want *ast.StringLit", expr)
	}

	if !bytes.Equal(strLit.Value, want) {
		t.Fatalf("StringLit.Value = %q, want %q", strLit.Value, want)
	}
}

func TestLowerSumOdd(t *testing.T) {
	t.Parallel()

	src := `import std.fmt;
import std.io;

function sum_odd(limit: Int32): Int32 {
    var sum = 0i32;
    for (var n = 1i32; n <= limit; n++) {
        if (n % 2i32 == 1i32) {
            sum += n;
        }
    }
    return sum;
}
`
	_, astFile := lowerClean(t, "sum_odd.tmznr", src)
	fnDecl := mustFunctionDecl(t, astFile.Decls[2], "sum_odd")

	retType, isNamed := fnDecl.ReturnType.(*ast.NamedType)
	if !isNamed || retType.Path.String() != "Int32" {
		t.Fatalf("ReturnType = %#v, want NamedType Int32", fnDecl.ReturnType)
	}

	assertSumOddLoop(t, fnDecl.Body.Stmts[1])
}

func assertSumOddLoop(t *testing.T, stmt ast.Stmt) {
	t.Helper()

	forStmt, isFor := stmt.(*ast.ForStmt)
	if !isFor {
		t.Fatalf("stmt = %T, want *ast.ForStmt", stmt)
	}

	postInc, isInc := forStmt.Post.(*ast.IncDecStmt)
	if !isInc || postInc.Op != ast.Inc {
		t.Fatalf("for post = %#v, want IncDecStmt ++", forStmt.Post)
	}

	ifStmt, isIf := forStmt.Body.Stmts[0].(*ast.IfStmt)
	if !isIf {
		t.Fatalf("for body[0] = %T, want *ast.IfStmt", forStmt.Body.Stmts[0])
	}

	assignStmt, isAssign := ifStmt.Then.Stmts[0].(*ast.AssignStmt)
	if !isAssign || assignStmt.Op != ast.AssignAdd {
		t.Fatalf("if body[0] = %#v, want AssignStmt +=", ifStmt.Then.Stmts[0])
	}
}

func TestLowerDeclarationsTypesAndControlFlow(t *testing.T) {
	t.Parallel()

	src := `import util.step as s;

public const limit: USize = 64usize;
public var buf: []const Byte = "ok";

public type Pair<T, U> struct {
    public first: T
    second: option.Option<[]U>
}

public function demo<T>(a: T, flag: Bool): Int32 {
    var count: Int32 = 0i32;
    const one: Int32 = 1i32;
    for (count < 10i32) {
        if (!flag && (count == 0i32 || count != 1i32)) {
            count += one;
            continue;
        } else if (flag) {
            count--;
        } else {
            break;
        }
    }
    for (;;) {
        break;
    }
    for {
        break;
    }
    return ~count;
}
`
	_, astFile := lowerClean(t, "full.tmznr", src)

	if len(astFile.Decls) != 5 {
		t.Fatalf("len(Decls) = %d, want 5", len(astFile.Decls))
	}

	imp := astFile.Imports()[0]
	if imp.Alias == nil || imp.Alias.Name != "s" {
		t.Fatalf("import alias = %#v, want `s`", imp.Alias)
	}

	assertPairStructDecl(t, astFile.Decls[3])
}

func assertPairStructDecl(t *testing.T, decl ast.Decl) {
	t.Helper()

	typeDecl, isType := decl.(*ast.TypeDecl)
	if !isType || !typeDecl.Public || len(typeDecl.TypeParams) != 2 {
		t.Fatalf("unexpected TypeDecl: %#v", decl)
	}

	structType, isStruct := typeDecl.Body.(*ast.StructType)
	if !isStruct || len(structType.Fields) != 2 {
		t.Fatalf("unexpected StructType: %#v", typeDecl.Body)
	}

	if !structType.Fields[0].Public || structType.Fields[1].Public {
		t.Fatalf("unexpected field visibility: %#v", structType.Fields)
	}

	assertOptionSliceField(t, structType.Fields[1].Type)
}

func assertOptionSliceField(t *testing.T, fieldType ast.TypeExpr) {
	t.Helper()

	optType, isNamed := fieldType.(*ast.NamedType)
	if !isNamed || optType.Path.String() != "option.Option" || len(optType.TypeArgs) != 1 {
		t.Fatalf("unexpected field[1] type: %#v", fieldType)
	}

	sliceArg, isSlice := optType.TypeArgs[0].(*ast.SliceType)
	if !isSlice || sliceArg.Const {
		t.Fatalf("unexpected slice type arg: %#v", optType.TypeArgs[0])
	}
}

func TestLowerE2ECorpusClean(t *testing.T) {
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

			_, astFile := lowerClean(t, samplePath, string(rawBytes))
			if len(astFile.Decls) == 0 {
				t.Fatalf("%s: expected non-empty declarations", samplePath)
			}
		})
	}
}

func TestLowerErrorsAndNilBag(t *testing.T) {
	t.Parallel()

	_, nilTreeErr := ast.Lower(nil, nil)
	if !errors.Is(nilTreeErr, ast.ErrNilTree) {
		t.Fatalf("Lower(nil, nil) err = %v, want ErrNilTree", nilTreeErr)
	}

	assertLowerNoFileError(t)
	assertLowerBadRootError(t)
	assertLowerNilBagAllowed(t)
}

func assertLowerNoFileError(t *testing.T) {
	t.Helper()

	noFileBuilder := cst.NewBuilder(nil)
	noFileBuilder.StartNode(cst.NodeSourceFile)
	noFileBuilder.FinishNode()

	noFileTree, buildErr := noFileBuilder.Build()
	if buildErr != nil {
		t.Fatalf("build noFileTree: %v", buildErr)
	}

	_, noFileErr := ast.Lower(noFileTree, nil)
	if !errors.Is(noFileErr, ast.ErrNoSourceFile) {
		t.Fatalf("Lower(noFileTree, nil) err = %v, want ErrNoSourceFile", noFileErr)
	}
}

func assertLowerBadRootError(t *testing.T) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add("bad_root.tmznr", "{}")
	badRootBuilder := cst.NewBuilder(file)
	badRootBuilder.StartNode(cst.NodeBlock)
	badRootBuilder.Token(lexer.Token{
		Kind: lexer.TokenLBrace,
		Span: source.Span{File: file.ID(), Start: 0, End: 1},
	})
	badRootBuilder.Token(lexer.Token{
		Kind: lexer.TokenRBrace,
		Span: source.Span{File: file.ID(), Start: 1, End: 2},
	})
	badRootBuilder.FinishNode()

	badRootTree, badBuildErr := badRootBuilder.Build()
	if badBuildErr != nil {
		t.Fatalf("build badRootTree: %v", badBuildErr)
	}

	_, badRootErr := ast.Lower(badRootTree, nil)
	if !errors.Is(badRootErr, ast.ErrInvalidRoot) {
		t.Fatalf("Lower(badRootTree, nil) err = %v, want ErrInvalidRoot", badRootErr)
	}
}

func assertLowerNilBagAllowed(t *testing.T) {
	t.Helper()

	fileSet := source.NewFileSet()
	validFile := fileSet.Add("nil_bag.tmznr", "function f() { var x = 443; }\n")

	tree, parseErr := parser.Parse(validFile, nil)
	if parseErr != nil {
		t.Fatalf("parser.Parse error: %v", parseErr)
	}

	astFile, lowerErr := ast.Lower(tree, nil)
	if lowerErr != nil {
		t.Fatalf("ast.Lower with nil bag error: %v", lowerErr)
	}

	if len(astFile.Decls) != 1 {
		t.Fatalf("len(Decls) = %d, want 1", len(astFile.Decls))
	}
}

func TestOperatorMetadata(t *testing.T) {
	t.Parallel()

	assertBinaryAndUnaryOpMeta(t)
	assertAssignAndIncDecOpMeta(t)
}

func assertBinaryAndUnaryOpMeta(t *testing.T) {
	t.Helper()

	if ast.BinaryInvalid.IsValid() || !ast.BinaryAdd.IsValid() || ast.BinaryAdd.String() != "+" {
		t.Fatalf("unexpected BinaryOp metadata")
	}

	if ast.UnaryInvalid.IsValid() || !ast.UnaryNeg.IsValid() || ast.UnaryNeg.String() != "-" {
		t.Fatalf("unexpected UnaryOp metadata")
	}
}

func assertAssignAndIncDecOpMeta(t *testing.T) {
	t.Helper()

	if ast.AssignInvalid.IsValid() || !ast.AssignAdd.IsValid() || ast.AssignAdd.String() != "+=" {
		t.Fatalf("unexpected AssignOp metadata")
	}

	if binOp, ok := ast.AssignAdd.BinaryOp(); !ok || binOp != ast.BinaryAdd {
		t.Fatalf("AssignAdd.BinaryOp() = (%v, %t), want (+, true)", binOp, ok)
	}

	if _, ok := ast.Assign.BinaryOp(); ok {
		t.Fatalf("plain Assign should not have a compound BinaryOp")
	}

	if ast.IncDecInvalid.IsValid() || !ast.Inc.IsValid() || ast.Dec.String() != "--" {
		t.Fatalf("unexpected IncDecOp metadata")
	}
}

func TestIntSuffixMetadata(t *testing.T) {
	t.Parallel()

	suffixCases := []struct {
		raw      string
		want     ast.IntSuffix
		typeName string
		signed   bool
		bits     int
	}{
		{raw: "i8", want: ast.IntSuffixI8, typeName: "Int8", signed: true, bits: 8},
		{raw: "i16", want: ast.IntSuffixI16, typeName: "Int16", signed: true, bits: 16},
		{raw: "i32", want: ast.IntSuffixI32, typeName: "Int32", signed: true, bits: 32},
		{raw: "i64", want: ast.IntSuffixI64, typeName: "Int64", signed: true, bits: 64},
		{raw: "isize", want: ast.IntSuffixISize, typeName: "ISize", signed: true, bits: 0},
		{raw: "u8", want: ast.IntSuffixU8, typeName: "UInt8", signed: false, bits: 8},
		{raw: "u16", want: ast.IntSuffixU16, typeName: "UInt16", signed: false, bits: 16},
		{raw: "u32", want: ast.IntSuffixU32, typeName: "UInt32", signed: false, bits: 32},
		{raw: "u64", want: ast.IntSuffixU64, typeName: "UInt64", signed: false, bits: 64},
		{raw: "usize", want: ast.IntSuffixUSize, typeName: "USize", signed: false, bits: 0},
	}

	for _, testCase := range suffixCases {
		got, ok := ast.ParseIntSuffix(testCase.raw)
		if !ok || got != testCase.want || !got.IsValid() {
			t.Fatalf("ParseIntSuffix(%q) = (%v, %t), want %v", testCase.raw, got, ok, testCase.want)
		}

		if got.String() != testCase.raw || got.TypeName() != testCase.typeName {
			t.Fatalf("suffix %v string/type mismatch", got)
		}

		if got.IsSigned() != testCase.signed || got.BitWidth() != testCase.bits {
			t.Fatalf("suffix %v sign/width mismatch", got)
		}
	}
}
