package sema_test

import (
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

func analyzeSemaCase(t *testing.T, src string) *diag.Bag {
	t.Helper()

	fileSet := source.NewFileSet()
	srcFile := fileSet.Add("sema_case.tmznr", src)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		t.Fatalf("lower failed: %v", err)
	}

	_, err = sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          sema.NewFSLoader("."),
		EntryModulePath: "sema_p0_main",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     true,
		TestMode:        false,
	})
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}

	return bag
}

type semaRejectionCase struct {
	name     string
	src      string
	wantCode string
}

func semaRejectionCases() []semaRejectionCase {
	return []semaRejectionCase{
		{
			name: "dyn_trait_pointer_equality_rejected",
			src: "trait Greet { function hi(self: *const Self): Int32; }\n" +
				"function cmp(a: *const dyn Greet, b: *const dyn Greet): Bool { return a == b; }\n",
			wantCode: "E0308",
		},
		{
			name:     "non_extern_variadic_rejected",
			src:      "function bad(x: Int32, ...): Int32 { return x; }\n",
			wantCode: "E0308",
		},
		{
			name:     "break_outside_loop_rejected",
			src:      "function bad() { break; }\n",
			wantCode: "E0208",
		},
		{
			name:     "continue_outside_loop_rejected",
			src:      "function bad() { continue; }\n",
			wantCode: "E0208",
		},
		{
			name:     "missing_return_rejected",
			src:      "function bad(flag: Bool): Int32 { if (flag) { return 1i32; } }\n",
			wantCode: "E03",
		},
	}
}

func TestSemaP0RejectionsAndBoundaryCases(t *testing.T) {
	t.Parallel()

	for _, testCase := range semaRejectionCases() {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			bag := analyzeSemaCase(t, testCase.src)
			if !bag.HasErrors() {
				t.Fatalf("case %s: expected error %s, got none", testCase.name, testCase.wantCode)
			}

			found := false

			for _, entry := range bag.Diagnostics() {
				if strings.HasPrefix(entry.Code, testCase.wantCode) {
					found = true
				}
			}

			if !found {
				t.Fatalf("case %s: expected diag code prefix %s, got %+v",
					testCase.name, testCase.wantCode, bag.Diagnostics())
			}
		})
	}
}
