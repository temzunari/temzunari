package project_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/project"
)

func TestTOMLMultilineArraysAndDottedTables(t *testing.T) {
	t.Parallel()

	raw := `
[package]
name = "root"
version = "0.3.0"

[workspace]
members = [
  "crates/core", # primary lib
  "crates/cli",
]
exclude = [
  "crates/experimental",
]

[dependencies]
inline_dep = { path = "../inline" }

[dependencies.nested_dep]
path = "../nested"
license = "BSD-3-Clause"

[dependencies."quoted-dep"]
url = "https://example.com/pkg.tar.gz"
sha256 = "deadbeef"
`

	manifest, err := project.ParseManifest("/tmp/root", raw)
	if err != nil {
		t.Fatalf("ParseManifest failed: %v", err)
	}

	wantMembers := []string{"crates/core", "crates/cli"}
	if !slices.Equal(manifest.WorkspaceMembers, wantMembers) {
		t.Fatalf("WorkspaceMembers = %v, want %v", manifest.WorkspaceMembers, wantMembers)
	}

	wantExclude := []string{"crates/experimental"}
	if !slices.Equal(manifest.WorkspaceExclude, wantExclude) {
		t.Fatalf("WorkspaceExclude = %v, want %v", manifest.WorkspaceExclude, wantExclude)
	}

	verifyParsedManifestDeps(t, manifest)

	_, parseErr := project.ParseTOML("[workspace]\nmembers = [\n  \"a\"\n")
	if !errors.Is(parseErr, project.ErrInvalidTOML) {
		t.Fatalf("expected ErrInvalidTOML for unclosed multiline array, got %v", parseErr)
	}
}

func verifyParsedManifestDeps(t *testing.T, manifest *project.Manifest) {
	t.Helper()

	if dep := manifest.Dependencies["inline_dep"]; dep.Path != "../inline" {
		t.Fatalf("unexpected inline_dep: %+v", dep)
	}

	if dep := manifest.Dependencies["nested_dep"]; dep.Path != "../nested" || dep.License != "BSD-3-Clause" {
		t.Fatalf("unexpected nested_dep: %+v", dep)
	}

	quoted := manifest.Dependencies["quoted-dep"]
	if quoted.URL != "https://example.com/pkg.tar.gz" || quoted.SHA256 != "deadbeef" {
		t.Fatalf("unexpected quoted-dep: %+v", quoted)
	}
}

func TestCacheShortKeyGuardAndAtomicOverwrite(t *testing.T) {
	t.Parallel()

	cache := project.OpenBuildCache(t.TempDir())
	verifyInvalidCacheKeysRejected(t, cache)

	tmpBin := filepath.Join(t.TempDir(), "bin")
	mustWriteFile(t, tmpBin, "ELF-v1")

	key := "abcd1234ef567890"

	cachedPath, err := cache.Store(key, tmpBin)
	if err != nil {
		t.Fatalf("initial Store failed: %v", err)
	}

	mustWriteFile(t, tmpBin, "ELF-v2-atomic")

	cachedPath2, err := cache.Store(key, tmpBin)
	if err != nil || cachedPath2 != cachedPath {
		t.Fatalf("overwrite Store failed: err=%v path=%q", err, cachedPath2)
	}

	entries, readDirErr := os.ReadDir(filepath.Dir(cachedPath))
	if readDirErr != nil {
		t.Fatalf("ReadDir cache bucket: %v", readDirErr)
	}

	if len(entries) != 1 || entries[0].Name() != key {
		t.Fatalf("expected clean atomic cache bucket with 1 file, got %d entries", len(entries))
	}
}

func verifyInvalidCacheKeysRejected(t *testing.T, cache *project.BuildCache) {
	t.Helper()

	for _, badKey := range []string{"", "a", "..", "ab/cd", "ab\\cd"} {
		path, hit := cache.ArtifactPath(badKey)
		if hit || path != "" {
			t.Fatalf("ArtifactPath(%q) = (%q, %v), want (\"\", false)", badKey, path, hit)
		}
	}

	tmpBin := filepath.Join(t.TempDir(), "bin")
	mustWriteFile(t, tmpBin, "ELF")

	_, shortErr := cache.Store("a", tmpBin)
	if !errors.Is(shortErr, project.ErrInvalidCacheKey) {
		t.Fatalf("expected ErrInvalidCacheKey for 1-char key, got %v", shortErr)
	}
}

func TestLockfileSchemaVersionValidation(t *testing.T) {
	t.Parallel()

	validDir := t.TempDir()
	mustWriteFile(t, filepath.Join(validDir, project.LockFileName), "schema_version = 1\n")

	lock, err := project.LoadLockfile(validDir)
	if err != nil || lock.SchemaVersion != 1 {
		t.Fatalf("LoadLockfile valid failed: err=%v lock=%+v", err, lock)
	}

	cases := []struct {
		name    string
		content string
	}{
		{name: "missing", content: "[[package]]\nname = \"a\"\n"},
		{name: "unsupported_v99", content: "schema_version = 99\n"},
		{name: "non_integer", content: "schema_version = \"1\"\n"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()

			dir := t.TempDir()
			mustWriteFile(t, filepath.Join(dir, project.LockFileName), testCase.content)

			_, loadErr := project.LoadLockfile(dir)
			if !errors.Is(loadErr, project.ErrUnsupportedLockfileVersion) {
				t.Fatalf("expected ErrUnsupportedLockfileVersion for %s, got %v", testCase.name, loadErr)
			}
		})
	}
}

func TestWorkspaceMembersGlobAndExclude(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "crates", "core", "src"))
	mustMkdirAll(t, filepath.Join(root, "crates", "cli", "src"))
	mustMkdirAll(t, filepath.Join(root, "crates", "skipme", "src"))
	mustMkdirAll(t, filepath.Join(root, "tools", "fmt", "src"))

	rootTOML := `
[workspace]
members = [
  "crates/*",
  "tools/fmt",
]
exclude = [
  "crates/skipme",
]
`
	mustWriteFile(t, filepath.Join(root, "temzunari.toml"), rootTOML)
	mustWriteFile(t, filepath.Join(root, "crates", "core", "temzunari.toml"),
		"[package]\nname = \"core\"\nkind = \"lib\"\n")
	mustWriteFile(t, filepath.Join(root, "crates", "cli", "temzunari.toml"),
		"[package]\nname = \"cli\"\n")
	mustWriteFile(t, filepath.Join(root, "crates", "skipme", "temzunari.toml"),
		"[package]\nname = \"skipme\"\n")
	mustWriteFile(t, filepath.Join(root, "tools", "fmt", "temzunari.toml"),
		"[package]\nname = \"fmt\"\n")

	workspace, err := project.LoadWorkspace(root)
	if err != nil {
		t.Fatalf("LoadWorkspace failed: %v", err)
	}

	gotPaths := make([]string, 0, len(workspace.Members))
	for _, member := range workspace.Members {
		gotPaths = append(gotPaths, member.RelPath)
	}

	wantPaths := []string{"crates/cli", "crates/core", "tools/fmt"}
	if !slices.Equal(gotPaths, wantPaths) {
		t.Fatalf("workspace members = %v, want %v", gotPaths, wantPaths)
	}

	if _, ok := workspace.MemberByName("core"); !ok {
		t.Fatal("expected MemberByName(\"core\") to succeed")
	}

	foundRoot, _, found, findErr := project.FindWorkspaceRoot(filepath.Join(root, "crates", "core", "src"))
	if findErr != nil || !found || foundRoot != root {
		t.Fatalf("FindWorkspaceRoot = (%q, %v, %v), want (%q, true, nil)", foundRoot, found, findErr, root)
	}

	escapeRoot := t.TempDir()
	mustWriteFile(t, filepath.Join(escapeRoot, "temzunari.toml"), "[workspace]\nmembers = [\"../outside\"]\n")

	_, escErr := project.LoadWorkspace(escapeRoot)
	if !errors.Is(escErr, project.ErrWorkspacePathEscape) {
		t.Fatalf("expected ErrWorkspacePathEscape, got %v", escErr)
	}
}

func TestTransitiveDependenciesCycleAndConflictDetection(t *testing.T) {
	t.Parallel()

	verifyTransitiveDiamondResolution(t)
	verifyTransitiveCycleDetection(t)
	verifyTransitiveConflictDetection(t)
}

func verifyTransitiveDiamondResolution(t *testing.T) {
	t.Helper()

	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "app", "src"))
	mustMkdirAll(t, filepath.Join(root, "liba", "src"))
	mustMkdirAll(t, filepath.Join(root, "libb", "src"))
	mustMkdirAll(t, filepath.Join(root, "shared", "src"))

	mustWriteFile(t, filepath.Join(root, "shared", "temzunari.toml"), "[package]\nname = \"shared\"\nkind = \"lib\"\n")
	mustWriteFile(t, filepath.Join(root, "shared", "src", "lib.tmznr"), "public const VAL: Int32 = 7i32;\n")

	mustWriteFile(t, filepath.Join(root, "liba", "temzunari.toml"),
		"[package]\nname = \"liba\"\nkind = \"lib\"\n\n[dependencies.shared]\npath = \"../shared\"\n")
	mustWriteFile(t, filepath.Join(root, "liba", "src", "lib.tmznr"), "public const A: Int32 = 1i32;\n")

	mustWriteFile(t, filepath.Join(root, "libb", "temzunari.toml"),
		"[package]\nname = \"libb\"\nkind = \"lib\"\n\n[dependencies.shared]\npath = \"../shared\"\n")
	mustWriteFile(t, filepath.Join(root, "libb", "src", "lib.tmznr"), "public const B: Int32 = 2i32;\n")

	mustWriteFile(t, filepath.Join(root, "app", "temzunari.toml"),
		"[package]\nname = \"app\"\n\n[dependencies]\nliba = { path = \"../liba\" }\nlibb = { path = \"../libb\" }\n")

	manifest, err := project.LoadManifest(filepath.Join(root, "app"))
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	deps, lock, err := project.ResolveDependencies(manifest, project.ResolveOptions{
		Offline: true, Frozen: false, CacheDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("ResolveDependencies diamond failed: %v", err)
	}

	if len(deps) != 3 || len(lock.Packages) != 3 {
		t.Fatalf("expected 3 resolved deps (liba, libb, shared), got deps=%d lock=%d", len(deps), len(lock.Packages))
	}

	var treeBuf bytes.Buffer

	treeErr := project.WriteTree(&treeBuf, manifest, deps, false)
	if treeErr != nil {
		t.Fatalf("WriteTree failed: %v", treeErr)
	}

	if !strings.Contains(treeBuf.String(), "shared") {
		t.Fatalf("expected transitive dep shared in tree:\n%s", treeBuf.String())
	}
}

func verifyTransitiveCycleDetection(t *testing.T) {
	t.Helper()

	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "app"))
	mustMkdirAll(t, filepath.Join(root, "a"))
	mustMkdirAll(t, filepath.Join(root, "b"))

	mustWriteFile(t, filepath.Join(root, "app", "temzunari.toml"),
		"[package]\nname = \"app\"\n[dependencies]\na = { path = \"../a\" }\n")
	mustWriteFile(t, filepath.Join(root, "a", "temzunari.toml"),
		"[package]\nname = \"a\"\n[dependencies]\nb = { path = \"../b\" }\n")
	mustWriteFile(t, filepath.Join(root, "b", "temzunari.toml"),
		"[package]\nname = \"b\"\n[dependencies]\na = { path = \"../a\" }\n")

	manifest, err := project.LoadManifest(filepath.Join(root, "app"))
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	_, _, resErr := project.ResolveDependencies(manifest, project.ResolveOptions{
		Offline: true, Frozen: false, CacheDir: t.TempDir(),
	})
	if !errors.Is(resErr, project.ErrDependencyCycle) {
		t.Fatalf("expected ErrDependencyCycle, got %v", resErr)
	}
}

func verifyTransitiveConflictDetection(t *testing.T) {
	t.Helper()

	root := t.TempDir()
	mustMkdirAll(t, filepath.Join(root, "app"))
	mustMkdirAll(t, filepath.Join(root, "liba"))
	mustMkdirAll(t, filepath.Join(root, "libb"))
	mustMkdirAll(t, filepath.Join(root, "shared_v1"))
	mustMkdirAll(t, filepath.Join(root, "shared_v2"))

	mustWriteFile(t, filepath.Join(root, "shared_v1", "lib.tmznr"), "public const V: Int32 = 1i32;\n")
	mustWriteFile(t, filepath.Join(root, "shared_v2", "lib.tmznr"), "public const V: Int32 = 2i32;\n")

	mustWriteFile(t, filepath.Join(root, "liba", "temzunari.toml"),
		"[package]\nname = \"liba\"\n[dependencies]\nshared = { path = \"../shared_v1\" }\n")
	mustWriteFile(t, filepath.Join(root, "libb", "temzunari.toml"),
		"[package]\nname = \"libb\"\n[dependencies]\nshared = { path = \"../shared_v2\" }\n")
	mustWriteFile(t, filepath.Join(root, "app", "temzunari.toml"),
		"[package]\nname = \"app\"\n[dependencies]\nliba = { path = \"../liba\" }\nlibb = { path = \"../libb\" }\n")

	manifest, err := project.LoadManifest(filepath.Join(root, "app"))
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	_, _, resErr := project.ResolveDependencies(manifest, project.ResolveOptions{
		Offline: true, Frozen: false, CacheDir: t.TempDir(),
	})
	if !errors.Is(resErr, project.ErrDependencyConflict) {
		t.Fatalf("expected ErrDependencyConflict, got %v", resErr)
	}
}

func TestURLArchiveExtractionTarGzZipAndZipSlipGuard(t *testing.T) {
	t.Parallel()

	tarGzBytes := buildTestTarGz(t, map[string]string{
		"pkg-1.0.0/temzunari.toml": "[package]\nname = \"tarlib\"\nlicense = \"MIT\"\nkind = \"lib\"\n",
		"pkg-1.0.0/src/lib.tmznr":  "public function two(): Int32 { return 2i32; }\n",
	})
	zipBytes := buildTestZip(t, map[string]string{
		"ziplib-1.0.0/temzunari.toml": "[package]\nname = \"ziplib\"\nlicense = \"Apache-2.0\"\nkind = \"lib\"\n",
		"ziplib-1.0.0/src/lib.tmznr":  "public function three(): Int32 { return 3i32; }\n",
	})

	srv := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/tarlib.tar.gz":
			_, _ = writer.Write(tarGzBytes)
		case "/ziplib.zip":
			_, _ = writer.Write(zipBytes)
		default:
			writer.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	appDir := t.TempDir()
	appTOML := "[package]\nname = \"urlapp\"\n\n[dependencies.tarlib]\nurl = \"" + srv.URL + "/tarlib.tar.gz\"\n\n" +
		"[dependencies.ziplib]\nurl = \"" + srv.URL + "/ziplib.zip\"\n"
	mustWriteFile(t, filepath.Join(appDir, "temzunari.toml"), appTOML)

	manifest, err := project.LoadManifest(appDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	deps, _, err := project.ResolveDependencies(manifest, project.ResolveOptions{
		Offline: false, Frozen: false, CacheDir: t.TempDir(),
	})
	if err != nil || len(deps) != 2 {
		t.Fatalf("ResolveDependencies URL archives failed: err=%v deps=%d", err, len(deps))
	}

	verifyExtractedArchiveModules(t, appDir, deps)
	verifyArchiveZipSlipRejected(t)
}

func verifyExtractedArchiveModules(t *testing.T, appDir string, deps []project.ResolvedDep) {
	t.Helper()

	loader := project.NewProjectModuleLoader(appDir, deps)

	_, tarSrc, tarOK, tarErr := loader("tarlib")
	if tarErr != nil || !tarOK || !strings.Contains(tarSrc, "function two") {
		t.Fatalf("load tarlib failed: ok=%v err=%v src=%q", tarOK, tarErr, tarSrc)
	}

	_, zipSrc, zipOK, zipErr := loader("ziplib")
	if zipErr != nil || !zipOK || !strings.Contains(zipSrc, "function three") {
		t.Fatalf("load ziplib failed: ok=%v err=%v src=%q", zipOK, zipErr, zipSrc)
	}
}

func verifyArchiveZipSlipRejected(t *testing.T) {
	t.Helper()

	evilTarGz := buildTestTarGz(t, map[string]string{
		"../escape.txt": "pwned",
	})

	_, tarErr := project.ExtractArchive(evilTarGz, "evil.tar.gz", t.TempDir())
	if !errors.Is(tarErr, project.ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal for tar-slip, got %v", tarErr)
	}

	evilZip := buildTestZip(t, map[string]string{
		"../../escape.txt": "pwned",
	})

	_, zipErr := project.ExtractArchive(evilZip, "evil.zip", t.TempDir())
	if !errors.Is(zipErr, project.ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal for zip-slip, got %v", zipErr)
	}
}

func buildTestTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()

	var buf bytes.Buffer

	gzWriter := gzip.NewWriter(&buf)
	tarWriter := tar.NewWriter(gzWriter)

	for name, content := range files {
		var hdr tar.Header

		hdr.Typeflag = tar.TypeReg
		hdr.Name = name
		hdr.Size = int64(len(content))
		hdr.Mode = 0o644

		hdrErr := tarWriter.WriteHeader(&hdr)
		if hdrErr != nil {
			t.Fatalf("tar WriteHeader %s: %v", name, hdrErr)
		}

		_, writeErr := tarWriter.Write([]byte(content))
		if writeErr != nil {
			t.Fatalf("tar Write %s: %v", name, writeErr)
		}
	}

	closeTarErr := tarWriter.Close()
	if closeTarErr != nil {
		t.Fatalf("tar Close: %v", closeTarErr)
	}

	closeGzErr := gzWriter.Close()
	if closeGzErr != nil {
		t.Fatalf("gzip Close: %v", closeGzErr)
	}

	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()

	var buf bytes.Buffer

	zipWriter := zip.NewWriter(&buf)

	for name, content := range files {
		writer, err := zipWriter.Create(name)
		if err != nil {
			t.Fatalf("zip Create %s: %v", name, err)
		}

		_, writeErr := writer.Write([]byte(content))
		if writeErr != nil {
			t.Fatalf("zip Write %s: %v", name, writeErr)
		}
	}

	closeErr := zipWriter.Close()
	if closeErr != nil {
		t.Fatalf("zip Close: %v", closeErr)
	}

	return buf.Bytes()
}
