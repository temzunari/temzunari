package fix_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/fix"
)

func TestFixMachineApplicableAndModernizer(t *testing.T) {
	t.Parallel()

	src := "function compute(): Int32 { return ((42i32)); }\n" +
		"function main() {\n" +
		"    const unused_val = compute();\n" +
		"    compute();\n" +
		"}\n"

	res, err := fix.Source("sample.tmznr", src, nil)
	if err != nil {
		t.Fatalf("Source failed: %v", err)
	}

	if res.RolledBack || res.EditsCount < 3 {
		t.Fatalf("unexpected fix result: edits=%d rolledBack=%v\nfinal:\n%s",
			res.EditsCount, res.RolledBack, res.FinalText)
	}

	if !strings.Contains(res.FinalText, "const _unused_val = compute();") {
		t.Fatalf("expected unused_val -> _unused_val fix:\n%s", res.FinalText)
	}

	if !strings.Contains(res.FinalText, "_ = compute();") {
		t.Fatalf("expected unused return -> _ = compute() fix:\n%s", res.FinalText)
	}

	if strings.Contains(res.FinalText, "((42i32))") {
		t.Fatalf("expected modernizer to unwrap redundant double parens:\n%s", res.FinalText)
	}
}

func TestApplyFixesMultipleFilesInCleanGitRepo(t *testing.T) {
	t.Parallel()

	repoDir, fileA, fileB := setupGitFixRepo(t)

	results, err := fix.ApplyFixes([]string{fileA, fileB}, fix.Options{
		DryRun:     false,
		AllowDirty: false,
		Loader:     nil,
		Stdout:     nil,
	})
	if err != nil {
		t.Fatalf("ApplyFixes failed on clean git repo: %v", err)
	}

	if len(results) != 2 {
		t.Fatalf("expected 2 results, got %d", len(results))
	}

	for _, filePath := range []string{fileA, fileB} {
		data := mustReadTestFile(t, repoDir, filepath.Base(filePath))

		if strings.Contains(data, "((7i32))") || strings.Contains(data, "((9i32))") {
			t.Fatalf("expected %s to be fixed on disk, got:\n%s", filePath, data)
		}
	}
}

func TestApplyFixesRejectsPreDirtyGitRepoAndSupportsDryRun(t *testing.T) {
	t.Parallel()

	repoDir, fileA, fileB := setupGitFixRepo(t)

	dirtyContent := "function a(): Int32 { return ((7i32)); }\n// dirty\n"

	writeErr := os.WriteFile(fileA, []byte(dirtyContent), 0o600)
	if writeErr != nil {
		t.Fatalf("dirty fileA: %v", writeErr)
	}

	_, err := fix.ApplyFixes([]string{fileA, fileB}, fix.Options{
		DryRun:     false,
		AllowDirty: false,
		Loader:     nil,
		Stdout:     nil,
	})
	if !errors.Is(err, fix.ErrDirtyWorkingTree) {
		t.Fatalf("expected ErrDirtyWorkingTree, got %v", err)
	}

	afterB := mustReadTestFile(t, repoDir, filepath.Base(fileB))

	if !strings.Contains(afterB, "((9i32))") {
		t.Fatalf("fileB should remain untouched when dirty check fails:\n%s", afterB)
	}

	var diffBuf bytes.Buffer

	dryResults, dryErr := fix.ApplyFixes([]string{fileA, fileB}, fix.Options{
		DryRun:     true,
		AllowDirty: false,
		Loader:     nil,
		Stdout:     &diffBuf,
	})
	if dryErr != nil {
		t.Fatalf("DryRun ApplyFixes failed on dirty repo: %v", dryErr)
	}

	if len(dryResults) != 2 || diffBuf.Len() == 0 {
		t.Fatalf("expected dry-run diffs for 2 files, got len=%d diffLen=%d", len(dryResults), diffBuf.Len())
	}
}

func setupGitFixRepo(t *testing.T) (string, string, string) {
	t.Helper()

	repoDir := t.TempDir()
	fileA := filepath.Join(repoDir, "a.tmznr")
	fileB := filepath.Join(repoDir, "b.tmznr")

	mustWriteFixTestFile(t, fileA, "function a(): Int32 { return ((7i32)); }\n")
	mustWriteFixTestFile(t, fileB, "function b(): Int32 { return ((9i32)); }\n")

	runGitTestCmd(t, repoDir, "init")
	runGitTestCmd(t, repoDir, "config", "user.email", "test@temzunari.local")
	runGitTestCmd(t, repoDir, "config", "user.name", "Temzunari Test")
	runGitTestCmd(t, repoDir, "add", "a.tmznr", "b.tmznr")
	runGitTestCmd(t, repoDir, "commit", "-m", "initial")

	return repoDir, fileA, fileB
}

func mustWriteFixTestFile(t *testing.T, path, content string) {
	t.Helper()

	err := os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mustReadTestFile(t *testing.T, dir, base string) string {
	t.Helper()

	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatalf("open root %s: %v", dir, err)
	}

	defer func() { _ = root.Close() }()

	raw, err := root.ReadFile(base)
	if err != nil {
		t.Fatalf("read %s: %v", base, err)
	}

	return string(raw)
}

func runGitTestCmd(t *testing.T, dir string, args ...string) {
	t.Helper()

	gitBin, lookErr := exec.LookPath("git")
	if lookErr != nil {
		t.Fatalf("locate git: %v", lookErr)
	}

	var cmd exec.Cmd

	cmd.Path = gitBin
	cmd.Dir = dir
	cmdArgs := make([]string, 0, 1+len(args))
	cmdArgs = append(cmdArgs, "git")
	cmdArgs = append(cmdArgs, args...)
	cmd.Args = cmdArgs

	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}
