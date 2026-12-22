package formatter_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/formatter"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/source"
)

func TestWadlerLindigGroupWrapping(t *testing.T) {
	t.Parallel()

	short := formatter.Group(formatter.Concat(
		formatter.Text("foo("),
		formatter.Indent(4, formatter.Concat(
			formatter.SoftLine(),
			formatter.Text("a: 1,"),
			formatter.Line(),
			formatter.Text("b: 2"),
		)),
		formatter.SoftLine(),
		formatter.Text(")"),
	))

	if got := formatter.Render(short, 80); got != "foo(a: 1, b: 2)\n" {
		t.Fatalf("short group render = %q, want %q", got, "foo(a: 1, b: 2)\n")
	}

	if got := formatter.Render(short, 10); got != "foo(\n    a: 1,\n    b: 2\n)\n" {
		t.Fatalf("narrow group render = %q", got)
	}
}

func TestFormatPreservesCommentsAndShebangAndIsIdempotent(t *testing.T) {
	t.Parallel()

	src := "#!/usr/bin/env temzunari run\n" +
		"//! Module doc\n\n" +
		"import std.fmt;\n\n" +
		"/// Adds two integers.\n" +
		"function add(a:Int32,b:Int32):Int32{\n" +
		"const s=a+b; // inline comment\n" +
		"return s;\n" +
		"}\n"

	first, err := formatter.Format("sample.tmznr", src)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	if !strings.HasPrefix(first, "#!/usr/bin/env temzunari run\n") {
		t.Fatalf("shebang not preserved:\n%s", first)
	}

	if !strings.Contains(first, "// inline comment") || !strings.Contains(first, "/// Adds two integers.") {
		t.Fatalf("comments not preserved:\n%s", first)
	}

	second, err := formatter.Format("sample.tmznr", first)
	if err != nil {
		t.Fatalf("second Format failed: %v", err)
	}

	if first != second {
		t.Fatalf("formatter is not idempotent:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

func TestFormatRejectsSyntaxErrors(t *testing.T) {
	t.Parallel()

	_, err := formatter.Format("broken.tmznr", "function main( {\n")
	if !errors.Is(err, formatter.ErrSyntaxErrors) {
		t.Fatalf("expected ErrSyntaxErrors, got %v", err)
	}
}

func TestFormatStdFilesParseCleanAndIdempotent(t *testing.T) {
	t.Parallel()

	stdDir := filepath.Join("..", "..", "std")

	root, openErr := os.OpenRoot(stdDir)
	if openErr != nil {
		t.Fatalf("open std dir: %v", openErr)
	}

	defer func() { _ = root.Close() }()

	matches, err := filepath.Glob(filepath.Join(stdDir, "*.tmznr"))
	if err != nil || len(matches) == 0 {
		t.Fatalf("glob std/*.tmznr failed: err=%v matches=%d", err, len(matches))
	}

	for _, path := range matches {
		verifyFormattedStdFile(t, root, path)
	}
}

func verifyFormattedStdFile(t *testing.T, root *os.Root, path string) {
	t.Helper()

	data, readErr := root.ReadFile(filepath.Base(path))
	if readErr != nil {
		t.Fatalf("read %s: %v", path, readErr)
	}

	first, fmtErr := formatter.Format(path, string(data))
	if fmtErr != nil {
		t.Fatalf("Format(%s) failed: %v", path, fmtErr)
	}

	// Verify formatted output still parses with zero syntax errors.
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(path, first)
	bag := diag.NewBag()

	_, parseErr := parser.Parse(srcFile, bag)
	if parseErr != nil || bag.HasErrors() {
		t.Fatalf("formatted %s failed to parse cleanly: err=%v diags=%+v\n--- formatted ---\n%s",
			path, parseErr, bag.Diagnostics(), first)
	}

	second, fmtErr2 := formatter.Format(path, first)
	if fmtErr2 != nil {
		t.Fatalf("second Format(%s) failed: %v", path, fmtErr2)
	}

	if first != second {
		t.Fatalf("Format(%s) not idempotent:\n%s", path, formatter.UnifiedDiff(path, first, second))
	}
}

const commentSyntaxSample = `function check(ok: Bool, items: Vec<Option<Int64>>): Bool { // open brace comment
    if (!ok) {
        const neg = !ok;
        return !neg;
    } // after if brace
    const cmp = (1 < 2) && (3 > 2);
    const call_res = foo( // open paren comment
        a: 1, // after comma comment
        b: 2 // before rparen comment
        // rparen leading comment
    ); // after rparen comment
    const empty_call = bar(); // after empty paren
    return cmp;
} // after func brace

function empty_block() {} // after empty block
`

func TestFormatPreservesAllCommentPositionsAndSyntax(t *testing.T) {
	t.Parallel()

	first, err := formatter.Format("comments.tmznr", commentSyntaxSample)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	requiredSnippets := []string{
		"// open brace comment", "// after if brace", "// open paren comment",
		"// after comma comment", "// before rparen comment", "// rparen leading comment",
		"// after rparen comment", "// after empty paren", "// after func brace",
		"// after empty block", "if (!ok) {", "const neg = !ok;", "return !neg;",
		"Vec<Option<Int64>>", "1 < 2", "3 > 2",
	}

	for _, want := range requiredSnippets {
		if !strings.Contains(first, want) {
			t.Fatalf("formatted output missing %q:\n%s", want, first)
		}
	}

	if strings.Contains(first, "return!neg") || strings.Contains(first, "=!ok") || strings.Contains(first, "Vec <") {
		t.Fatalf("formatted output corrupted syntax:\n%s", first)
	}

	second, err := formatter.Format("comments.tmznr", first)
	if err != nil {
		t.Fatalf("second Format failed: %v", err)
	}

	if first != second {
		t.Fatalf("Format not idempotent:\n%s", formatter.UnifiedDiff("comments.tmznr", first, second))
	}
}

func TestWadlerLindigUnicodeDisplayWidth(t *testing.T) {
	t.Parallel()

	// Five CJK characters occupy 10 terminal columns (2 each), even though len() is 15 bytes.
	// With width 12, "f(" (2) + "あいうえお" (10) + ")" (1) = 13 > 12 -> must break.
	// With width 13, it fits on one line (whereas len()=18 would erroneously break).
	doc := formatter.Group(formatter.Concat(
		formatter.Text("f("),
		formatter.Indent(2, formatter.Concat(formatter.SoftLine(), formatter.Text("あいうえお"))),
		formatter.SoftLine(),
		formatter.Text(")"),
	))

	if got := formatter.Render(doc, 13); got != "f(あいうえお)\n" {
		t.Fatalf("width=13 render = %q, want single line", got)
	}

	if got := formatter.Render(doc, 12); got != "f(\n  あいうえお\n)\n" {
		t.Fatalf("width=12 render = %q, want wrapped", got)
	}
}

func TestFormatCaplessSliceUnaryAndImportBraces(t *testing.T) {
	t.Parallel()

	src := `import std.io.{stdout,stderr};

function view(buf:[]const Byte):Option<[]const Byte^{buf}>{
const sub:[]const Byte^{buf}=buf[0usize:2usize];
const neg=-1i32;
const paren=(-1i32);
return Option<[]const Byte^{buf}>.Some(value:sub);
}

function neg_ret():Int32{
return -1i32;
}
`

	first, err := formatter.Format("capless.tmznr", src)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	wants := []string{
		"import std.io.{stdout, stderr};",
		"Option<[]const Byte^{buf}>",
		"const sub: []const Byte^{buf} = buf[0usize:2usize];",
		"const neg = -1i32;",
		"const paren = (-1i32);",
		"return -1i32;",
	}

	for _, want := range wants {
		if !strings.Contains(first, want) {
			t.Fatalf("formatted output missing %q:\n%s", want, first)
		}
	}

	second, err := formatter.Format("capless.tmznr", first)
	if err != nil {
		t.Fatalf("second Format failed: %v", err)
	}

	if first != second {
		t.Fatalf("Format not idempotent:\n%s", formatter.UnifiedDiff("capless.tmznr", first, second))
	}
}

func TestFormatPreservesMultilineStringTrailingSpaces(t *testing.T) {
	t.Parallel()

	src := "function main() {\n    const s = \"\"\"line1   \nline2\"\"\";\n}\n"

	got, err := formatter.Format("multi.tmznr", src)
	if err != nil {
		t.Fatalf("Format failed: %v", err)
	}

	if !strings.Contains(got, "\"\"\"line1   \nline2\"\"\"") {
		t.Fatalf("multiline string trailing spaces were stripped:\n%q", got)
	}
}

func TestUnifiedDiffMinimalContextualHunks(t *testing.T) {
	t.Parallel()

	const lineCount = 30

	beforeLines := make([]string, 0, lineCount)
	afterLines := make([]string, 0, lineCount)

	for idx := range lineCount {
		line := strings.Repeat("a", idx+1)
		beforeLines = append(beforeLines, line)
		afterLines = append(afterLines, line)
	}

	afterLines[15] = "CHANGED"

	diff := formatter.UnifiedDiff(
		"big.tmznr",
		strings.Join(beforeLines, "\n")+"\n",
		strings.Join(afterLines, "\n")+"\n",
	)

	if !strings.Contains(diff, "@@ -13,7 +13,7 @@") {
		t.Fatalf("expected minimal contextual hunk header @@ -13,7 +13,7 @@, got:\n%s", diff)
	}

	if strings.Count(diff, "\n") > 12 {
		t.Fatalf("expected compact diff (<= 12 lines), got %d lines:\n%s", strings.Count(diff, "\n"), diff)
	}
}
