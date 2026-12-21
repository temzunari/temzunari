package ast_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/cst"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/lexer"
	"github.com/temzunari/temzunari/internal/source"
)

func TestLowerSyntaxValidations(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		src      string
		wantCode string
	}{
		{
			name:     "assign_to_literal",
			src:      "function f() { 1i32 = 2i32; }\n",
			wantCode: diagCodeInvalidAssignTarget,
		},
		{
			name:     "assign_to_paren_ident",
			src:      "function f() { (x) = 1i32; }\n",
			wantCode: diagCodeInvalidAssignTarget,
		},
		{
			name:     "assign_to_call",
			src:      "function f() { g() = 1i32; }\n",
			wantCode: diagCodeInvalidAssignTarget,
		},
		{
			name:     "inc_on_binary_expr",
			src:      "function f() { (a + b)++; }\n",
			wantCode: diagCodeInvalidAssignTarget,
		},
		{
			name:     "dec_on_call",
			src:      "function f() { g()--; }\n",
			wantCode: diagCodeInvalidAssignTarget,
		},
		{
			name:     "for_post_binding_decl",
			src:      "function f() { for (var i = 0i32; i < 10i32; var j = 1i32) { i++; } }\n",
			wantCode: diagCodeForPostBinding,
		},
		{
			name:     "break_outside_loop",
			src:      "function f() { break; }\n",
			wantCode: diagCodeLoopControlOutside,
		},
		{
			name:     "continue_outside_loop",
			src:      "function f() { if (true) { continue; } }\n",
			wantCode: diagCodeLoopControlOutside,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, _, _, bag := lowerWithDiagnostics(t, testCase.name+".tmznr", testCase.src)
			if !hasDiagCode(bag, testCase.wantCode) {
				t.Fatalf("expected diagnostic %s, got %+v", testCase.wantCode, bag.Diagnostics())
			}
		})
	}
}

func TestLowerValidAssignTargetsAndNestedLoops(t *testing.T) {
	t.Parallel()

	src := `function f() {
    _ = 1i32;
    x = 2i32;
    a.b += 3i32;
    a.b++;
    x--;
    for (var i = 0i32; i < 10i32; i++) {
        for {
            if (i == 5i32) {
                break;
            }
            continue;
        }
        break;
    }
}
`
	lowerClean(t, "valid_targets_and_loops.tmznr", src)
}

func buildSyntheticLocalPublicCST(t *testing.T, src string) *cst.Tree {
	t.Helper()

	fileSet := source.NewFileSet()
	file := fileSet.Add("local_public.tmznr", src)
	tokens := lexer.Tokenize(file, nil)

	builder := cst.NewBuilder(file)
	builder.StartNode(cst.NodeSourceFile)
	builder.StartNode(cst.NodeFunctionDecl)

	for _, tok := range tokens {
		if tok.Kind == lexer.TokenEOF {
			continue
		}

		emitSyntheticLocalPublicToken(builder, tok)
	}

	builder.FinishNode()
	builder.Token(tokens[len(tokens)-1])
	builder.FinishNode()

	tree, buildErr := builder.Build()
	if buildErr != nil {
		t.Fatalf("build synthetic CST: %v", buildErr)
	}

	return tree
}

func emitSyntheticLocalPublicToken(builder *cst.Builder, tok lexer.Token) {
	if tok.Kind == lexer.TokenLBrace {
		builder.StartNode(cst.NodeBlock)
	}

	if tok.Kind == lexer.TokenKeywordPublic {
		builder.StartNode(cst.NodeVarDecl)
	}

	builder.Token(tok)

	if tok.Kind == lexer.TokenSemicolon || tok.Kind == lexer.TokenRBrace {
		builder.FinishNode()
	}
}

func TestLowerLocalPublicModifierDiagnostic(t *testing.T) {
	t.Parallel()

	tree := buildSyntheticLocalPublicCST(t, "function f() { public var x: Int32 = 1i32; }")
	bag := diag.NewBag()

	_, lowerErr := ast.Lower(tree, bag)
	if lowerErr != nil {
		t.Fatalf("ast.Lower error: %v", lowerErr)
	}

	if !hasDiagCode(bag, diagCodeLocalPublicModifier) {
		t.Fatalf("expected E0209 diagnostic for local public var, got %+v", bag.Diagnostics())
	}
}

func TestLowerMalformedCSTRecoveryNoPanicAndNoCascade(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		src  string
	}{
		{name: "malformed_call_arg", src: "function main() { f(to: out, a: ); }"},
		{name: "missing_semicolon", src: "function main() { var a = 1i32\n var b = 2i32; return; }"},
		{name: "invalid_top_level", src: "123i32 + 456i32\npublic import std.io;\nfunction ok() { return; }"},
		{name: "invalid_bindings", src: "const missing_init: Int32;\nvar missing_both;\ntype Broken struct { ; ok: Int32 }"},
		{name: "unclosed_block", src: "function main() { var x = 1i32;"},
		{name: "unclosed_paren", src: "function main() { if (a + b { return; } }"},
		{name: "unclosed_args", src: "function main() { f(a: 1i32, b: ; }"},
		{name: "unclosed_type_params", src: "function f<T, (x: T) {}"},
		{name: "empty_type_params", src: "function f<>() {}"},
		{name: "empty_for_parens", src: "function f() { for () { break; } }"},
		{name: "lexer_invalid_and_unterminated", src: "function f() { @@@ \"unterminated\n return 1i32; }"},
		{name: "stray_closing_delimiters", src: "))) }}} ]]] ;;;"},
		{name: "missing_type_before_equals", src: "function f() { var x: = 1i32; }"},
		{name: "missing_expr_in_parens", src: "function f() { var x = (1i32 + ); }"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			_, _, astFile, bag := lowerWithDiagnostics(t, testCase.name+".tmznr", testCase.src)
			if astFile == nil {
				t.Fatalf("expected non-nil *ast.File on recovery")
			}

			if !bag.HasErrors() {
				t.Fatalf("expected parser/lexer diagnostics for %q", testCase.src)
			}

			for _, item := range bag.Diagnostics() {
				if len(item.Code) >= 3 && item.Code[:3] == "E02" {
					t.Fatalf("unexpected cascading AST diagnostic %s on parser-recovered input %q: %+v",
						item.Code, testCase.src, item)
				}
			}
		})
	}
}
