package sema_test

import (
	"testing"

	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/target"
)

func TestDocCommentsAndIntraDocLinks(t *testing.T) {
	t.Parallel()

	src := "//! Module overview referencing [`Point`] and [`Point.x`].\n" +
		"\n" +
		"/// A 2D coordinate.\n" +
		"/// See [`origin`] for the default value.\n" +
		"public type Point struct {\n" +
		"    public x: Int32\n" +
		"    public y: Int32\n" +
		"}\n\n" +
		"/// Returns the origin [`Point`].\n" +
		"public function origin(): Point {\n" +
		"    return Point(x: 0i32, y: 0i32);\n" +
		"}\n\n" +
		"@test\n" +
		"function test_origin() {\n" +
		"    const p = origin();\n" +
		"    _ = p.x;\n" +
		"}\n\n" +
		"@expect_trap(\"boom\")\n" +
		"function test_trap() {}\n\n" +
		"@bench\n" +
		"function bench_origin() {}\n\n" +
		"@fuzz\n" +
		"function fuzz_origin(data: []const Byte) {\n" +
		"    _ = data;\n" +
		"}\n"

	prog := analyzeClean(t, "docs.tmznr", src, sema.Options{
		Loader:          nil,
		EntryModulePath: "docs",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        true,
	})

	mod := prog.EntryModule()
	if mod.DocComment == "" {
		t.Fatal("expected module DocComment to be extracted")
	}

	sym, ok := mod.Scope.LookupReadOnly("origin")
	if !ok || sym.DocComment == "" {
		t.Fatalf("expected `origin` DocComment to be extracted, got %q", sym.DocComment)
	}

	verifyTestAttrFlags(t, mod.Funcs)
}

func verifyTestAttrFlags(t *testing.T, funcs []*sema.FuncInfo) {
	t.Helper()

	byName := make(map[string]*sema.FuncInfo, len(funcs))
	for _, fnInfo := range funcs {
		byName[fnInfo.Symbol.Name] = fnInfo
	}

	checkFlag(t, byName["test_origin"], func(info *sema.FuncInfo) bool { return info.IsTest }, "test_origin")
	checkFlag(t, byName["test_trap"], func(info *sema.FuncInfo) bool {
		return info.IsTest && info.ExpectTrap && info.ExpectTrapMsg == "boom"
	}, "test_trap")
	checkFlag(t, byName["bench_origin"], func(info *sema.FuncInfo) bool { return info.IsBench }, "bench_origin")
	checkFlag(t, byName["fuzz_origin"], func(info *sema.FuncInfo) bool { return info.IsFuzz }, "fuzz_origin")
}

func checkFlag(t *testing.T, info *sema.FuncInfo, pred func(*sema.FuncInfo) bool, name string) {
	t.Helper()

	if info == nil || !pred(info) {
		t.Fatalf("unexpected attribute flags for %s: %+v", name, info)
	}
}

func TestDanglingDocCommentAndBrokenLinkErrors(t *testing.T) {
	t.Parallel()

	cases := []diagTestCase{
		{
			name:     "dangling_doc_blank_line",
			src:      "/// stray doc comment\n\nfunction main() {}\n",
			wantCode: "E0347",
		},
		{
			name:     "dangling_doc_eof",
			src:      "function main() {}\n/// trailing doc\n",
			wantCode: "E0347",
		},
		{
			name:     "broken_doc_link",
			src:      "/// See [`DoesNotExist`].\nfunction main() {}\n",
			wantCode: "E0348",
		},
	}

	runDiagCases(t, cases)
}
