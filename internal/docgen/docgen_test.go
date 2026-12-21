package docgen_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/docgen"
)

func TestExtractTerminalJSONHTMLAndServe(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "geo.tmznr")
	src := "//! Geometry utilities.\n\n" +
		"/// A 2D vector.\n" +
		"public type Vec2 struct {\n" +
		"    public x: Int32\n" +
		"    public y: Int32\n" +
		"}\n\n" +
		"/// Creates a zero [`Vec2`].\n" +
		"public function zero(): Vec2 {\n" +
		"    return Vec2(x: 0i32, y: 0i32);\n" +
		"}\n"

	writeErr := os.WriteFile(srcPath, []byte(src), 0o600)
	if writeErr != nil {
		t.Fatalf("write geo.tmznr: %v", writeErr)
	}

	docs, err := docgen.ExtractFromFiles([]string{srcPath}, nil)
	if err != nil {
		t.Fatalf("ExtractFromFiles failed: %v", err)
	}

	verifyTerminalAndJSONDocs(t, docs)
	verifyHTMLAndServeDocs(t, dir, docs)
}

func verifyTerminalAndJSONDocs(t *testing.T, docs *docgen.PackageDocs) {
	t.Helper()

	term := docgen.FormatTerminal(docs, "zero")
	if !strings.Contains(term, "public function zero(): geo.Vec2") || !strings.Contains(term, "Creates a zero") {
		t.Fatalf("unexpected terminal doc:\n%s", term)
	}

	var jsonBuf bytes.Buffer

	err := docgen.WriteJSON(&jsonBuf, docs)
	if err != nil {
		t.Fatalf("WriteJSON failed: %v", err)
	}

	if !strings.Contains(jsonBuf.String(), `"schema_version": 1`) {
		t.Fatalf("JSON missing schema_version:\n%s", jsonBuf.String())
	}
}

func verifyHTMLAndServeDocs(t *testing.T, dir string, docs *docgen.PackageDocs) {
	t.Helper()

	htmlDir := filepath.Join(dir, "docs_html")

	genErr := docgen.GenerateHTML(docs, htmlDir)
	if genErr != nil {
		t.Fatalf("GenerateHTML failed: %v", genErr)
	}

	root, openErr := os.OpenRoot(htmlDir)
	if openErr != nil {
		t.Fatalf("open htmlDir: %v", openErr)
	}

	defer func() { _ = root.Close() }()

	htmlBytes, readErr := root.ReadFile("index.html")
	if readErr != nil || !strings.Contains(string(htmlBytes), `href="#sym-Vec2"`) {
		t.Fatalf("generated HTML missing cross-link anchor: err=%v\n%s", readErr, string(htmlBytes))
	}

	url, stop, serveErr := docgen.ServeHTML(context.Background(), docs, "127.0.0.1:0")
	if serveErr != nil {
		t.Fatalf("ServeHTML failed: %v", serveErr)
	}

	defer func() { _ = stop() }()

	req, reqErr := http.NewRequestWithContext(context.Background(), http.MethodGet, url, http.NoBody)
	if reqErr != nil {
		t.Fatalf("build request: %v", reqErr)
	}

	resp, doErr := http.DefaultClient.Do(req)
	if doErr != nil {
		t.Fatalf("GET %s failed: %v", url, doErr)
	}

	defer func() { _ = resp.Body.Close() }()

	body, bodyErr := io.ReadAll(resp.Body)
	if bodyErr != nil || !strings.Contains(string(body), "Temzunari Documentation") {
		t.Fatalf("unexpected served HTML body: err=%v", bodyErr)
	}
}

func TestDocgenImplMethodsVisibilityAndUniqueAnchors(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	srcPath := filepath.Join(dir, "shapes.tmznr")
	src := "//! Shape abstractions.\n\n" +
		"/// Measureable trait.\n" +
		"public trait Measure {\n" +
		"    /// Returns the perimeter.\n" +
		"    function perimeter(self: *const Self): Int32;\n" +
		"}\n\n" +
		"/// A circle shape.\n" +
		"public type Circle struct {\n" +
		"    public radius: Int32\n" +
		"}\n\n" +
		"/// A square shape.\n" +
		"public type Square struct {\n" +
		"    public side: Int32\n" +
		"}\n\n" +
		"type PrivateHelper struct {\n" +
		"    public value: Int32\n" +
		"}\n\n" +
		"function internal_only(): Int32 { return 0i32; }\n\n" +
		"package function pkg_internal(): Int32 { return 1i32; }\n\n" +
		"implement Circle {\n" +
		"    /// Returns circle size.\n" +
		"    public function size(self: *const Self): Int32 { return self.radius; }\n" +
		"    function secret_size(self: *const Self): Int32 { return self.radius; }\n" +
		"}\n\n" +
		"implement Square {\n" +
		"    /// Returns square size.\n" +
		"    public function size(self: *const Self): Int32 { return self.side; }\n" +
		"}\n\n" +
		"implement Measure for Circle {\n" +
		"    function perimeter(self: *const Self): Int32 { return self.radius * 6i32; }\n" +
		"}\n"

	writeErr := os.WriteFile(srcPath, []byte(src), 0o600)
	if writeErr != nil {
		t.Fatalf("write shapes.tmznr: %v", writeErr)
	}

	docs, err := docgen.ExtractFromFiles([]string{srcPath}, nil)
	if err != nil {
		t.Fatalf("ExtractFromFiles failed: %v", err)
	}

	if len(docs.Modules) != 1 {
		t.Fatalf("expected 1 module, got %d", len(docs.Modules))
	}

	verifyPublicFilteringAndImplAttachment(t, docs.Modules[0])
	verifyUniqueHTMLAnchors(t, docs)
}

func verifyPublicFilteringAndImplAttachment(t *testing.T, mod docgen.ModuleDoc) {
	t.Helper()

	itemMap := make(map[string]docgen.DocItem, len(mod.Items))
	for _, item := range mod.Items {
		itemMap[item.Name] = item
	}

	for _, forbidden := range []string{"PrivateHelper", "internal_only", "pkg_internal"} {
		if _, found := itemMap[forbidden]; found {
			t.Fatalf("non-public symbol %q must be excluded from public docs", forbidden)
		}
	}

	verifyCircleItem(t, itemMap)
	verifyMeasureTraitItem(t, itemMap)
}

func verifyCircleItem(t *testing.T, itemMap map[string]docgen.DocItem) {
	t.Helper()

	circle, hasCircle := itemMap["Circle"]
	if !hasCircle {
		t.Fatal("expected public type Circle in docs")
	}

	if len(circle.Methods) != 1 || circle.Methods[0].Name != "size" {
		t.Fatalf("expected only public inherent method Circle.size, got %+v", circle.Methods)
	}

	if len(circle.TraitImpls) != 1 || circle.TraitImpls[0].TraitName != "Measure" {
		t.Fatalf("expected Measure trait impl attached to Circle, got %+v", circle.TraitImpls)
	}
}

func verifyMeasureTraitItem(t *testing.T, itemMap map[string]docgen.DocItem) {
	t.Helper()

	measure, hasMeasure := itemMap["Measure"]
	if !hasMeasure || len(measure.Methods) != 1 || measure.Methods[0].Name != "perimeter" {
		t.Fatalf("expected Measure trait with perimeter method, got %+v", measure)
	}

	if len(measure.TraitImpls) != 1 || measure.TraitImpls[0].TargetName != "Circle" {
		t.Fatalf("expected Circle implementor attached to Measure trait, got %+v", measure.TraitImpls)
	}
}

func verifyUniqueHTMLAnchors(t *testing.T, docs *docgen.PackageDocs) {
	t.Helper()

	page := docgen.RenderHTMLPage(docs)
	for _, wantAnchor := range []string{
		`id="type-Circle-method-size"`,
		`id="type-Square-method-size"`,
		`id="trait-Measure-method-perimeter"`,
	} {
		if !strings.Contains(page, wantAnchor) {
			t.Fatalf("expected qualified anchor %s in HTML:\n%s", wantAnchor, page)
		}
	}

	idRe := regexp.MustCompile(`\bid="([^"]+)"`)
	matches := idRe.FindAllStringSubmatch(page, -1)
	seen := make(map[string]bool, len(matches))

	for _, match := range matches {
		idVal := match[1]
		if seen[idVal] {
			t.Fatalf("duplicate HTML id %q detected in generated documentation", idVal)
		}

		seen[idVal] = true
	}
}

func TestRenderMarkdownHTMLAndSanitization(t *testing.T) {
	t.Parallel()

	markdownSrc := "# Overview\n\n" +
		"Uses **bold**, *italic*, `inline_code`, and snake_case_ident with [`Vec2`].\n\n" +
		"- First item with [Docs](https://example.com/docs)\n" +
		"- Second item with [Unsafe](javascript:alert(1))\n\n" +
		"1. Ordered one\n" +
		"2. Ordered two\n\n" +
		"```tmznr\n" +
		"const x = a < b && c > d;\n" +
		"```\n\n" +
		"Raw <script>alert(1)</script> must be escaped.\n"

	rendered := docgen.RenderMarkdownHTML(markdownSrc, func(target string) string {
		if target == "Vec2" {
			return "sym-Vec2"
		}

		return ""
	})

	required := []string{
		"<h1>Overview</h1>",
		"<strong>bold</strong>",
		"<em>italic</em>",
		"<code>inline_code</code>",
		"snake_case_ident",
		`<a href="#sym-Vec2"><code>Vec2</code></a>`,
		"<ul>",
		`<a href="https://example.com/docs">Docs</a>`,
		"<ol>",
		`<pre><code class="language-tmznr">const x = a &lt; b &amp;&amp; c &gt; d;</code></pre>`,
		"&lt;script&gt;alert(1)&lt;/script&gt;",
	}

	for _, snippet := range required {
		if !strings.Contains(rendered, snippet) {
			t.Fatalf("rendered HTML missing %q:\n%s", snippet, rendered)
		}
	}

	if strings.Contains(rendered, "javascript:") || strings.Contains(rendered, "<script>") {
		t.Fatalf("rendered HTML leaked unsafe markup:\n%s", rendered)
	}
}

func TestCrossModuleAnchorDisambiguation(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	pathA := filepath.Join(dir, "alpha.tmznr")
	pathB := filepath.Join(dir, "beta.tmznr")
	src := "/// Shared widget.\npublic type Widget struct { public id: Int32 }\n"

	writeErrA := os.WriteFile(pathA, []byte(src), 0o600)
	if writeErrA != nil {
		t.Fatalf("write alpha.tmznr: %v", writeErrA)
	}

	writeErrB := os.WriteFile(pathB, []byte(src), 0o600)
	if writeErrB != nil {
		t.Fatalf("write beta.tmznr: %v", writeErrB)
	}

	docs, err := docgen.ExtractFromFiles([]string{pathA, pathB}, nil)
	if err != nil {
		t.Fatalf("ExtractFromFiles failed: %v", err)
	}

	page := docgen.RenderHTMLPage(docs)
	if !strings.Contains(page, `id="mod-alpha-type-Widget"`) ||
		!strings.Contains(page, `id="mod-beta-type-Widget"`) {
		t.Fatalf("expected module-qualified anchors for colliding Widget types:\n%s", page)
	}

	idRe := regexp.MustCompile(`\bid="([^"]+)"`)
	matches := idRe.FindAllStringSubmatch(page, -1)
	seen := make(map[string]bool, len(matches))

	for _, match := range matches {
		idVal := match[1]
		if seen[idVal] {
			t.Fatalf("duplicate HTML id %q across modules", idVal)
		}

		seen[idVal] = true
	}
}
