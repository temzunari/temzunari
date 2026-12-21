package project_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/project"
)

func TestManifestTOMLAndMSRVCheck(t *testing.T) {
	t.Parallel()

	raw := `
# Sample Temzunari manifest
[package]
name = "demo"
version = "0.2.0"
license = "Apache-2.0"
minimum_temzunari_version = "99.0.0"

[dependencies]
helper = { path = "../helper" }

[security]
allow_build_scripts = ["trusted_dep"]
`

	manifest, err := project.ParseManifest("/tmp/demo", raw)
	if err != nil {
		t.Fatalf("ParseManifest failed: %v", err)
	}

	if manifest.Package.Name != "demo" || manifest.Package.License != "Apache-2.0" {
		t.Fatalf("unexpected package meta: %+v", manifest.Package)
	}

	if dep, ok := manifest.Dependencies["helper"]; !ok || dep.Path != "../helper" {
		t.Fatalf("unexpected dependencies: %+v", manifest.Dependencies)
	}

	err = project.CheckMinVersion("0.1.0", manifest.Package.MinimumTemzunariVersion, false)
	if !errors.Is(err, project.ErrMinimumVersionMismatch) {
		t.Fatalf("expected ErrMinimumVersionMismatch, got %v", err)
	}

	err = project.CheckMinVersion("0.1.0", manifest.Package.MinimumTemzunariVersion, true)
	if err != nil {
		t.Fatalf("--ignore-min-version should bypass MSRV, got %v", err)
	}
}

func TestDepsLockfileFrozenVendorTreeVerifyAndBuildScriptBoundary(t *testing.T) {
	t.Parallel()

	appDir := setupTestDepWorkspace(t)

	manifest, err := project.LoadManifest(appDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	resolveOpts := project.ResolveOptions{Offline: true, Frozen: false, CacheDir: t.TempDir()}

	deps, lock, err := project.ResolveDependencies(manifest, resolveOpts)
	if err != nil || len(deps) != 1 || len(lock.Packages) != 1 {
		t.Fatalf("ResolveDependencies failed: err=%v deps=%d", err, len(deps))
	}

	verifyBuildScriptBoundary(t, manifest, deps)
	verifyFrozenVendorAndReports(t, appDir, manifest, deps)
}

func setupTestDepWorkspace(t *testing.T) string {
	t.Helper()

	root := t.TempDir()
	depDir := filepath.Join(root, "mylib")
	appDir := filepath.Join(root, "app")

	mustMkdirAll(t, filepath.Join(depDir, "src"))
	mustMkdirAll(t, filepath.Join(appDir, "src"))

	depTOML := "[package]\nname = \"mylib\"\nversion = \"0.1.0\"\nlicense = \"MIT\"\nkind = \"lib\"\n"
	mustWriteFile(t, filepath.Join(depDir, "temzunari.toml"), depTOML)
	mustWriteFile(t, filepath.Join(depDir, "src", "lib.tmznr"), "public function answer(): Int32 { return 42i32; }\n")
	mustWriteFile(t, filepath.Join(depDir, "build.tmznr"), "// untrusted\n")

	appTOML := "[package]\nname = \"app\"\nversion = \"0.1.0\"\n\n[dependencies]\nmylib = { path = \"../mylib\" }\n"
	mustWriteFile(t, filepath.Join(appDir, "temzunari.toml"), appTOML)

	return appDir
}

func verifyBuildScriptBoundary(t *testing.T, manifest *project.Manifest, deps []project.ResolvedDep) {
	t.Helper()

	secErr := project.CheckExternalBuildScriptBoundary(manifest, deps)
	if !errors.Is(secErr, project.ErrBuildScriptDenied) {
		t.Fatalf("expected ErrBuildScriptDenied, got %v", secErr)
	}

	manifest.Security.AllowBuildScripts = []string{"mylib"}

	allowErr := project.CheckExternalBuildScriptBoundary(manifest, deps)
	if allowErr != nil {
		t.Fatalf("allowlisted build.tmznr should be permitted, got %v", allowErr)
	}
}

func verifyFrozenVendorAndReports(t *testing.T, appDir string, manifest *project.Manifest, deps []project.ResolvedDep) {
	t.Helper()

	frozenOpts := project.ResolveOptions{Offline: true, Frozen: true, CacheDir: t.TempDir()}

	_, _, frozenErr := project.ResolveDependencies(manifest, frozenOpts)
	if frozenErr != nil {
		t.Fatalf("frozen resolve failed: %v", frozenErr)
	}

	vendorOpts := project.ResolveOptions{Offline: true, Frozen: true, CacheDir: t.TempDir()}

	_, vendorErr := project.Vendor(manifest, vendorOpts)
	if vendorErr != nil {
		t.Fatalf("Vendor failed: %v", vendorErr)
	}

	_, statErr := os.Stat(filepath.Join(appDir, "vendor", "mylib", "src", "lib.tmznr"))
	if statErr != nil {
		t.Fatalf("vendored file missing: %v", statErr)
	}

	var buf bytes.Buffer

	treeErr := project.WriteTree(&buf, manifest, deps, true)
	if treeErr != nil || !strings.Contains(buf.String(), `"schema_version"`) {
		t.Fatalf("WriteTree(JSON) failed: err=%v out=%s", treeErr, buf.String())
	}

	buf.Reset()

	verErr := project.WriteVerifyReport(&buf, manifest, deps, true)
	if verErr != nil || !strings.Contains(buf.String(), `"verified": true`) {
		t.Fatalf("WriteVerifyReport(JSON) failed: err=%v out=%s", verErr, buf.String())
	}
}

func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()

	err := os.MkdirAll(dir, 0o750)
	if err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

func mustWriteFile(t *testing.T, path, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestBuildCacheHitAndMiss(t *testing.T) {
	t.Parallel()

	cacheDir := t.TempDir()
	cache := project.OpenBuildCache(cacheDir)
	key := project.ComputeArtifactKey("0.1.0", "x86_64-linux", "debug", "", map[string]string{"main.tmznr": "abc"})

	if _, hit := cache.ArtifactPath(key); hit {
		t.Fatal("expected initial cache miss")
	}

	tmpBin := filepath.Join(t.TempDir(), "bin")

	writeErr := os.WriteFile(tmpBin, []byte("ELF"), 0o600)
	if writeErr != nil {
		t.Fatalf("write tmp bin: %v", writeErr)
	}

	_, storeErr := cache.Store(key, tmpBin)
	if storeErr != nil {
		t.Fatalf("cache.Store failed: %v", storeErr)
	}

	cachedPath, hit := cache.ArtifactPath(key)
	if !hit || cachedPath == "" {
		t.Fatal("expected cache hit after Store")
	}

	hits, misses := cache.Stats()
	if hits != 1 || misses != 1 {
		t.Fatalf("cache stats = (%d, %d), want (1, 1)", hits, misses)
	}
}
