package cst_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

func tokenStream(t *testing.T, src string) (*source.File, []lexer.Token) {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add("test.tmznr", src)

	return file, lexer.Tokenize(file, nil)
}

func assertTokenText(t *testing.T, file *source.File, tok *cst.Token, present bool, want string) {
	t.Helper()

	if !present {
		t.Fatalf("expected token %q to be present", want)
	}

	got, err := tok.Text(file)
	if err != nil {
		t.Fatalf("tok.Text() failed: %v", err)
	}

	if got != want {
		t.Fatalf("token text = %q, want %q", got, want)
	}
}

func emitTokens(builder *cst.Builder, tokens ...lexer.Token) {
	for _, tok := range tokens {
		builder.Token(tok)
	}
}

func emitSimpleNamedType(builder *cst.Builder, identTok lexer.Token) {
	builder.StartNode(cst.NodeNamedType)
	builder.StartNode(cst.NodePath)
	builder.Token(identTok)
	builder.FinishNode()
	builder.FinishNode()
}

func emitIdentExpr(builder *cst.Builder, identTok lexer.Token) {
	builder.StartNode(cst.NodeIdentExpr)
	builder.Token(identTok)
	builder.FinishNode()
}

func emitLiteralExpr(builder *cst.Builder, litTok lexer.Token) {
	builder.StartNode(cst.NodeLiteralExpr)
	builder.Token(litTok)
	builder.FinishNode()
}

func emitImportDecl(builder *cst.Builder, tokens []lexer.Token) {
	builder.StartNode(cst.NodeImportDecl)
	emitTokens(builder, tokens[0], tokens[1]) // import, " "
	builder.StartNode(cst.NodePath)
	emitTokens(builder, tokens[2], tokens[3], tokens[4]) // std, ., fmt
	builder.FinishNode()
	emitTokens(builder, tokens[5], tokens[6], tokens[7], tokens[8], tokens[9]) // " ", as, " ", f, ;
	builder.FinishNode()
}

func emitFunctionParams(builder *cst.Builder, tokens []lexer.Token) {
	builder.StartNode(cst.NodeParamList)
	builder.Token(tokens[19]) // (
	builder.StartNode(cst.NodeParam)
	emitTokens(builder, tokens[20], tokens[21], tokens[22]) // to, :, " "
	builder.StartNode(cst.NodeNamedType)
	builder.StartNode(cst.NodePath)
	emitTokens(builder, tokens[23], tokens[24], tokens[25]) // io, ., Writer
	builder.FinishNode()
	builder.FinishNode()
	builder.FinishNode()
	emitTokens(builder, tokens[26], tokens[27]) // ",", " "
	builder.StartNode(cst.NodeParam)
	emitTokens(builder, tokens[28], tokens[29], tokens[30]) // format, :, " "
	builder.StartNode(cst.NodeSliceType)
	emitTokens(builder, tokens[31], tokens[32], tokens[33], tokens[34]) // [, ], const, " "
	emitSimpleNamedType(builder, tokens[35])                            // Byte
	builder.FinishNode()
	builder.FinishNode()
	builder.Token(tokens[36]) // )
	builder.FinishNode()
}

func buildDeclsSampleTree(t *testing.T) (*source.File, *cst.Tree) {
	t.Helper()

	src := "import std.fmt as f; public function write<T>(to: io.Writer, format: []const Byte): Int32 {}"
	file, tokens := tokenStream(t, src)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	emitImportDecl(builder, tokens)
	builder.Token(tokens[10]) // " "

	builder.StartNode(cst.NodeFunctionDecl)
	emitTokens(builder, tokens[11], tokens[12], tokens[13], tokens[14], tokens[15])
	builder.StartNode(cst.NodeTypeParamList)
	builder.Token(tokens[16]) // <
	builder.StartNode(cst.NodeTypeParam)
	builder.Token(tokens[17]) // T
	builder.FinishNode()
	builder.Token(tokens[18]) // >
	builder.FinishNode()
	emitFunctionParams(builder, tokens)
	builder.StartNode(cst.NodeReturnType)
	emitTokens(builder, tokens[37], tokens[38]) // :, " "
	emitSimpleNamedType(builder, tokens[39])    // Int32
	builder.FinishNode()
	builder.Token(tokens[40]) // " "
	builder.StartNode(cst.NodeBlock)
	emitTokens(builder, tokens[41], tokens[42]) // {, }
	builder.FinishNode()
	builder.FinishNode()

	builder.Token(tokens[43]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	return file, tree
}

func TestTypedImportAndSourceFile(t *testing.T) {
	t.Parallel()

	file, tree := buildDeclsSampleTree(t)

	srcFile, isSrcFile := tree.SourceFile()
	if !isSrcFile {
		t.Fatalf("expected SourceFile")
	}

	imports := srcFile.Imports()
	if len(imports) != 1 {
		t.Fatalf("len(Imports()) = %d, want 1", len(imports))
	}

	impPath, hasPath := imports[0].Path()
	if !hasPath || len(impPath.Segments()) != 2 {
		t.Fatalf("expected 2-segment import path")
	}

	aliasTok, hasAlias := imports[0].Alias()
	assertTokenText(t, file, aliasTok, hasAlias, "f")

	if len(srcFile.Decls()) != 2 {
		t.Fatalf("len(Decls()) = %d, want 2", len(srcFile.Decls()))
	}
}

func TestTypedFunctionDeclAndTypes(t *testing.T) {
	t.Parallel()

	file, tree := buildDeclsSampleTree(t)
	fnNode := mustFirstChildNode(t, tree.Root(), cst.NodeFunctionDecl)

	fnDecl, isFn := cst.AsFunctionDecl(fnNode)
	if !isFn {
		t.Fatalf("expected FunctionDecl")
	}

	if _, hasPub := fnDecl.PublicToken(); !hasPub {
		t.Fatalf("expected public token")
	}

	fnNameTok, hasFnName := fnDecl.Name()
	assertTokenText(t, file, fnNameTok, hasFnName, "write")

	typeParams, hasTP := fnDecl.TypeParams()
	if !hasTP || len(typeParams.Params()) != 1 {
		t.Fatalf("expected 1 type param")
	}

	tpNameTok, hasTPName := typeParams.Params()[0].Name()
	assertTokenText(t, file, tpNameTok, hasTPName, "T")

	assertFunctionParamsAndReturn(t, fnDecl)
}

func assertFunctionParamsAndReturn(t *testing.T, fnDecl cst.FunctionDecl) {
	t.Helper()

	paramList, hasParams := fnDecl.Params()
	if !hasParams || len(paramList.Params()) != 2 {
		t.Fatalf("expected 2 params")
	}

	secondParamType, hasType := paramList.Params()[1].Type()
	if !hasType {
		t.Fatalf("expected second param type")
	}

	sliceType, isSlice := cst.AsSliceType(secondParamType)
	if !isSlice {
		t.Fatalf("expected SliceType")
	}

	if _, hasConst := sliceType.ConstToken(); !hasConst {
		t.Fatalf("expected const qualifier on SliceType")
	}

	retClause, hasRet := fnDecl.ReturnType()
	if !hasRet {
		t.Fatalf("expected ReturnType")
	}

	retTypeNode, hasRetType := retClause.Type()
	if !hasRetType || retTypeNode.Kind() != cst.NodeNamedType {
		t.Fatalf("expected NamedType in ReturnType")
	}

	if _, hasBody := fnDecl.Body(); !hasBody {
		t.Fatalf("expected function Body block")
	}
}

func buildStructDeclTree(t *testing.T) (*source.File, *cst.Tree) {
	t.Helper()

	src := "public type Writer struct { public fd: Int32 }"
	file, tokens := tokenStream(t, src)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	builder.StartNode(cst.NodeTypeDecl)
	builder.Token(tokens[0]) // public
	builder.Token(tokens[1]) // " "
	builder.Token(tokens[2]) // type
	builder.Token(tokens[3]) // " "
	builder.Token(tokens[4]) // Writer
	builder.Token(tokens[5]) // " "
	builder.StartNode(cst.NodeStructType)
	builder.Token(tokens[6]) // struct
	builder.Token(tokens[7]) // " "
	builder.Token(tokens[8]) // {
	builder.Token(tokens[9]) // " "
	builder.StartNode(cst.NodeFieldDecl)
	builder.Token(tokens[10]) // public
	builder.Token(tokens[11]) // " "
	builder.Token(tokens[12]) // fd
	builder.Token(tokens[13]) // :
	builder.Token(tokens[14]) // " "
	emitSimpleNamedType(builder, tokens[15])
	builder.FinishNode()
	builder.Token(tokens[16]) // " "
	builder.Token(tokens[17]) // }
	builder.FinishNode()
	builder.FinishNode()
	builder.Token(tokens[18]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	return file, tree
}

func TestTypedStructDecl(t *testing.T) {
	t.Parallel()

	file, tree := buildStructDeclTree(t)
	typeNode := mustFirstChildNode(t, tree.Root(), cst.NodeTypeDecl)

	typeDecl, isTypeDecl := cst.AsTypeDecl(typeNode)
	if !isTypeDecl {
		t.Fatalf("expected AsTypeDecl")
	}

	typeNameTok, hasTypeName := typeDecl.Name()
	assertTokenText(t, file, typeNameTok, hasTypeName, "Writer")

	bodyNode, hasBody := typeDecl.Body()
	if !hasBody {
		t.Fatalf("expected TypeDecl.Body()")
	}

	structType, isStruct := cst.AsStructType(bodyNode)
	if !isStruct || len(structType.Fields()) != 1 {
		t.Fatalf("expected StructType with 1 field")
	}

	field := structType.Fields()[0]
	if _, hasPub := field.PublicToken(); !hasPub {
		t.Fatalf("expected public field")
	}

	fieldNameTok, hasFieldName := field.Name()
	assertTokenText(t, file, fieldNameTok, hasFieldName, "fd")
}

func buildControlFlowTree(t *testing.T) (*source.File, *cst.Tree) {
	t.Helper()

	src := "for (var n = 1i32; n <= limit; n++) { if (true) { sum += n; } else { break; } }"
	file, tokens := tokenStream(t, src)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	builder.StartNode(cst.NodeForStmt)
	builder.Token(tokens[0]) // for
	builder.Token(tokens[1]) // " "
	builder.Token(tokens[2]) // (

	emitForClauses(builder, tokens)

	builder.Token(tokens[21]) // )
	builder.Token(tokens[22]) // " "

	emitForBodyWithIfElse(builder, tokens)

	builder.FinishNode()
	builder.Token(tokens[52]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	return file, tree
}

func emitForClauses(builder *cst.Builder, tokens []lexer.Token) {
	builder.StartNode(cst.NodeForInit)
	builder.StartNode(cst.NodeVarDecl)
	builder.Token(tokens[3]) // var
	builder.Token(tokens[4]) // " "
	builder.Token(tokens[5]) // n
	builder.Token(tokens[6]) // " "
	builder.Token(tokens[7]) // =
	builder.Token(tokens[8]) // " "
	emitLiteralExpr(builder, tokens[9])
	builder.FinishNode()
	builder.FinishNode()

	builder.Token(tokens[10]) // ;
	builder.Token(tokens[11]) // " "

	builder.StartNode(cst.NodeForCond)
	builder.StartNode(cst.NodeBinaryExpr)
	emitIdentExpr(builder, tokens[12]) // n
	builder.Token(tokens[13])          // " "
	builder.Token(tokens[14])          // <=
	builder.Token(tokens[15])          // " "
	emitIdentExpr(builder, tokens[16]) // limit
	builder.FinishNode()
	builder.FinishNode()

	builder.Token(tokens[17]) // ;
	builder.Token(tokens[18]) // " "

	builder.StartNode(cst.NodeForPost)
	builder.StartNode(cst.NodeIncDecStmt)
	emitIdentExpr(builder, tokens[19]) // n
	builder.Token(tokens[20])          // ++
	builder.FinishNode()
	builder.FinishNode()
}

func emitForBodyWithIfElse(builder *cst.Builder, tokens []lexer.Token) {
	builder.StartNode(cst.NodeBlock)
	emitTokens(builder, tokens[23], tokens[24]) // {, " "
	builder.StartNode(cst.NodeIfStmt)
	emitTokens(builder, tokens[25], tokens[26], tokens[27]) // if, " ", (
	emitLiteralExpr(builder, tokens[28])                    // true
	emitTokens(builder, tokens[29], tokens[30])             // ), " "

	builder.StartNode(cst.NodeBlock)
	emitTokens(builder, tokens[31], tokens[32]) // {, " "
	builder.StartNode(cst.NodeAssignStmt)
	emitIdentExpr(builder, tokens[33])                      // sum
	emitTokens(builder, tokens[34], tokens[35], tokens[36]) // " ", +=, " "
	emitIdentExpr(builder, tokens[37])                      // n
	builder.Token(tokens[38])                               // ;
	builder.FinishNode()
	emitTokens(builder, tokens[39], tokens[40]) // " ", }
	builder.FinishNode()

	builder.Token(tokens[41]) // " "
	builder.StartNode(cst.NodeElseClause)
	emitTokens(builder, tokens[42], tokens[43]) // else, " "
	builder.StartNode(cst.NodeBlock)
	emitTokens(builder, tokens[44], tokens[45]) // {, " "
	builder.StartNode(cst.NodeBreakStmt)
	emitTokens(builder, tokens[46], tokens[47]) // break, ;
	builder.FinishNode()
	emitTokens(builder, tokens[48], tokens[49]) // " ", }
	builder.FinishNode()
	builder.FinishNode()

	builder.FinishNode()
	emitTokens(builder, tokens[50], tokens[51]) // " ", }
	builder.FinishNode()
}

func TestTypedForClausesAndIncDec(t *testing.T) {
	t.Parallel()

	file, tree := buildControlFlowTree(t)

	gotText, err := tree.Text()
	if err != nil || gotText != file.Content() {
		t.Fatalf("Text() = (%q, %v), want %q", gotText, err, file.Content())
	}

	forNode := mustFirstChildNode(t, tree.Root(), cst.NodeForStmt)

	forStmt, isFor := cst.AsForStmt(forNode)
	if !isFor {
		t.Fatalf("expected AsForStmt")
	}

	initClause, hasInit := forStmt.Init()
	if !hasInit {
		t.Fatalf("expected ForInit")
	}

	initStmt, hasInitStmt := initClause.Stmt()
	if !hasInitStmt || initStmt.Kind() != cst.NodeVarDecl {
		t.Fatalf("expected VarDecl in ForInit")
	}

	assertForCondAndPost(t, file, forStmt)
}

func assertForCondAndPost(t *testing.T, file *source.File, forStmt cst.ForStmt) {
	t.Helper()

	condClause, hasCond := forStmt.Cond()
	if !hasCond {
		t.Fatalf("expected ForCond")
	}

	condExpr, hasCondExpr := condClause.Expr()
	if !hasCondExpr {
		t.Fatalf("expected BinaryExpr in ForCond")
	}

	binExpr, isBin := cst.AsBinaryExpr(condExpr)
	if !isBin {
		t.Fatalf("expected AsBinaryExpr")
	}

	binOpTok, hasBinOp := binExpr.Operator()
	assertTokenText(t, file, binOpTok, hasBinOp, "<=")

	postClause, hasPost := forStmt.Post()
	if !hasPost {
		t.Fatalf("expected ForPost")
	}

	postStmt, hasPostStmt := postClause.Stmt()
	if !hasPostStmt {
		t.Fatalf("expected IncDecStmt in ForPost")
	}

	incDec, isIncDec := cst.AsIncDecStmt(postStmt)
	if !isIncDec {
		t.Fatalf("expected AsIncDecStmt")
	}

	incOpTok, hasIncOp := incDec.Operator()
	assertTokenText(t, file, incOpTok, hasIncOp, "++")
}

func TestTypedIfElseAndAssignStmt(t *testing.T) {
	t.Parallel()

	file, tree := buildControlFlowTree(t)
	forNode := mustFirstChildNode(t, tree.Root(), cst.NodeForStmt)
	forStmt, _ := cst.AsForStmt(forNode)

	body, hasBody := forStmt.Body()
	if !hasBody || len(body.Statements()) != 1 {
		t.Fatalf("expected loop body with 1 statement")
	}

	ifStmt, isIf := cst.AsIfStmt(body.Statements()[0])
	if !isIf {
		t.Fatalf("expected IfStmt")
	}

	thenBlock, hasThen := ifStmt.ThenBranch()
	if !hasThen || len(thenBlock.Statements()) != 1 {
		t.Fatalf("expected then block with 1 statement")
	}

	assignStmt, isAssign := cst.AsAssignStmt(thenBlock.Statements()[0])
	if !isAssign {
		t.Fatalf("expected AssignStmt")
	}

	assignOpTok, hasAssignOp := assignStmt.Operator()
	assertTokenText(t, file, assignOpTok, hasAssignOp, "+=")

	assertElseBreakBlock(t, ifStmt)
}

func assertElseBreakBlock(t *testing.T, ifStmt cst.IfStmt) {
	t.Helper()

	elseClause, hasElse := ifStmt.ElseClause()
	if !hasElse {
		t.Fatalf("expected ElseClause")
	}

	elseBlock, hasElseBlock := elseClause.Block()
	if !hasElseBlock || len(elseBlock.Statements()) != 1 {
		t.Fatalf("expected else block with 1 statement")
	}

	if _, isBreak := cst.AsBreakStmt(elseBlock.Statements()[0]); !isBreak {
		t.Fatalf("expected BreakStmt in else block")
	}
}

func buildCallArgsTree(t *testing.T) (*source.File, *cst.Tree) {
	t.Helper()

	src := "f<Int32>(to: out, (-x))"
	file, tokens := tokenStream(t, src)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	builder.StartNode(cst.NodeCallExpr)
	emitIdentExpr(builder, tokens[0]) // f
	builder.StartNode(cst.NodeTypeArgList)
	builder.Token(tokens[1]) // <
	emitSimpleNamedType(builder, tokens[2])
	builder.Token(tokens[3]) // >
	builder.FinishNode()
	builder.StartNode(cst.NodeArgList)
	builder.Token(tokens[4]) // (
	builder.StartNode(cst.NodeArg)
	emitTokens(builder, tokens[5], tokens[6], tokens[7]) // to, :, " "
	emitIdentExpr(builder, tokens[8])                    // out
	builder.FinishNode()
	emitTokens(builder, tokens[9], tokens[10]) // ",", " "
	builder.StartNode(cst.NodeArg)
	builder.StartNode(cst.NodeParenExpr)
	builder.Token(tokens[11]) // (
	builder.StartNode(cst.NodeUnaryExpr)
	builder.Token(tokens[12])          // -
	emitIdentExpr(builder, tokens[13]) // x
	builder.FinishNode()
	builder.Token(tokens[14]) // )
	builder.FinishNode()
	builder.FinishNode()
	builder.Token(tokens[15]) // )
	builder.FinishNode()
	builder.FinishNode()
	builder.Token(tokens[16]) // EOF
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	return file, tree
}

func TestTypedCallArgsNamedAndRecoveredPositional(t *testing.T) {
	t.Parallel()

	file, tree := buildCallArgsTree(t)
	callNode := mustFirstChildNode(t, tree.Root(), cst.NodeCallExpr)

	callExpr, isCall := cst.AsCallExpr(callNode)
	if !isCall {
		t.Fatalf("expected AsCallExpr")
	}

	typeArgs, hasTypeArgs := callExpr.TypeArgs()
	if !hasTypeArgs || len(typeArgs.Types()) != 1 {
		t.Fatalf("expected 1 type arg")
	}

	argList, hasArgs := callExpr.Args()
	if !hasArgs || len(argList.Args()) != 2 {
		t.Fatalf("expected 2 args")
	}

	// First arg is named (`to: out`).
	labelTok, hasLabel := argList.Args()[0].Label()
	assertTokenText(t, file, labelTok, hasLabel, "to")

	// Second arg is recovered positional (`(-x)`), so Label() must be false.
	assertRecoveredPositionalUnaryArg(t, file, argList.Args()[1])
}

func assertRecoveredPositionalUnaryArg(t *testing.T, file *source.File, posArg cst.Arg) {
	t.Helper()

	if _, hasPosLabel := posArg.Label(); hasPosLabel {
		t.Fatalf("expected recovered positional arg to have no label")
	}

	valNode, hasVal := posArg.Value()
	if !hasVal {
		t.Fatalf("expected second arg Value()")
	}

	parenExpr, isParen := cst.AsParenExpr(valNode)
	if !isParen {
		t.Fatalf("expected ParenExpr")
	}

	innerNode, hasInner := parenExpr.Expr()
	if !hasInner {
		t.Fatalf("expected inner UnaryExpr")
	}

	unaryExpr, isUnary := cst.AsUnaryExpr(innerNode)
	if !isUnary {
		t.Fatalf("expected AsUnaryExpr")
	}

	unaryOpTok, hasUnaryOp := unaryExpr.Operator()
	assertTokenText(t, file, unaryOpTok, hasUnaryOp, "-")
}

func TestTypedWrappersWrongKindAndPartialRecovery(t *testing.T) {
	t.Parallel()

	if _, isSrc := cst.AsSourceFile(nil); isSrc {
		t.Fatalf("AsSourceFile(nil) should be false")
	}

	builder := cst.NewBuilder(nil)
	builder.StartNode(cst.NodeAssignStmt)
	builder.Token(lexer.Token{
		Kind: lexer.TokenEqual,
		Span: source.Span{File: source.FileID(1), Start: 0, End: 1},
	})
	builder.FinishNode()

	tree, err := builder.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}

	if _, isIf := cst.AsIfStmt(tree.Root()); isIf {
		t.Fatalf("AsIfStmt on NodeAssignStmt should be false")
	}

	assignStmt, isAssign := cst.AsAssignStmt(tree.Root())
	if !isAssign {
		t.Fatalf("AsAssignStmt should succeed")
	}

	if _, hasTarget := assignStmt.Target(); hasTarget {
		t.Fatalf("expected missing target to report false")
	}

	if _, hasValue := assignStmt.Value(); hasValue {
		t.Fatalf("expected missing value to report false")
	}

	if _, hasOp := assignStmt.Operator(); !hasOp {
		t.Fatalf("expected operator `=` to be present")
	}
}
