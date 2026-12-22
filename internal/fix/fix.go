// Package fix implements `temzunari fix`: iterative fixed-point application of
// `MachineApplicable` structured Fix-It diagnostics and source modernizer rules,
// with post-fix re-compilation verification, automatic rollback, `--dry-run`, and Git dirty guard.
package fix

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/temzunari/temzunari/internal/ast"
	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/formatter"
	"github.com/temzunari/temzunari/internal/parser"
	"github.com/temzunari/temzunari/internal/sema"
	"github.com/temzunari/temzunari/internal/source"
	"github.com/temzunari/temzunari/internal/target"
)

const (
	maxFixIterations = 8
	fixedFilePerm    = 0o644
)

// ErrDirtyWorkingTree indicates Git has uncommitted changes and `--allow-dirty` was not passed.
var ErrDirtyWorkingTree = errors.New("working tree has uncommitted git changes (pass --allow-dirty to override)")

// Options configures `temzunari fix`.
type Options struct {
	DryRun     bool
	AllowDirty bool
	Loader     sema.ModuleSourceFunc
	Stdout     io.Writer
}

// FileResult summarizes automated fixes applied (or previewed) for a single `.tmznr` file.
type FileResult struct {
	Path        string
	EditsCount  int
	RolledBack  bool
	UnifiedDiff string
	FinalText   string
}

// CheckGitClean verifies that dir is either not a Git repository or has no dirty tracked files.
func CheckGitClean(dir string) error {
	if !isInsideGitRepo(dir) {
		return nil
	}

	cmd := exec.CommandContext(context.Background(), "git", "status", "--porcelain", "--untracked-files=no")
	cmd.Dir = dir

	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("git status in %q: %w", dir, err)
	}

	if strings.TrimSpace(string(out)) != "" {
		return ErrDirtyWorkingTree
	}

	return nil
}

func isInsideGitRepo(dir string) bool {
	_, ok := gitRepoRoot(dir)

	return ok
}

func gitRepoRoot(dir string) (string, bool) {
	cur, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}

	for {
		_, statErr := os.Stat(filepath.Join(cur, ".git"))
		if statErr == nil {
			return cur, true
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}

		cur = parent
	}
}

// CheckGitCleanPaths verifies git cleanliness once per unique repository covering filePaths.
func CheckGitCleanPaths(filePaths []string) error {
	checked := make(map[string]bool)

	for _, filePath := range filePaths {
		root, ok := gitRepoRoot(filepath.Dir(filePath))
		if !ok || checked[root] {
			continue
		}

		err := CheckGitClean(root)
		if err != nil {
			return err
		}

		checked[root] = true
	}

	return nil
}

func readLocalFile(filePath string) ([]byte, error) {
	dir := filepath.Dir(filePath)
	base := filepath.Base(filePath)

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open dir %q: %w", dir, err)
	}

	defer func() { _ = root.Close() }()

	data, err := root.ReadFile(base)
	if err != nil {
		return nil, fmt.Errorf("read %q: %w", filePath, err)
	}

	return data, nil
}

// ApplyFixes applies automated fixes across multiple files, verifying git cleanliness
// once per repository before modifying any file so earlier edits do not fail later files.
func ApplyFixes(filePaths []string, opts Options) ([]FileResult, error) {
	if !opts.DryRun && !opts.AllowDirty {
		err := CheckGitCleanPaths(filePaths)
		if err != nil {
			return nil, err
		}
	}

	results := make([]FileResult, 0, len(filePaths))

	for _, filePath := range filePaths {
		res, err := FileWithoutGitCheck(filePath, opts)
		if err != nil {
			return results, err
		}

		results = append(results, res)
	}

	return results, nil
}

// File applies all MachineApplicable diagnostics and modernizer rules to filePath
// iteratively to a fixed point, re-verifying after each pass and rolling back on regression.
func File(filePath string, opts Options) (FileResult, error) {
	if !opts.DryRun && !opts.AllowDirty {
		err := CheckGitClean(filepath.Dir(filePath))
		if err != nil {
			return FileResult{}, err
		}
	}

	return FileWithoutGitCheck(filePath, opts)
}

// FileWithoutGitCheck applies automated fixes to filePath assuming the caller has already
// verified any required repository cleanliness precondition (e.g. via CheckGitCleanPaths).
func FileWithoutGitCheck(filePath string, opts Options) (FileResult, error) {
	rawBytes, err := readLocalFile(filePath)
	if err != nil {
		return FileResult{}, err
	}

	original := string(rawBytes)

	result, err := Source(filePath, original, opts.Loader)
	if err != nil {
		return FileResult{}, err
	}

	return commitFixResult(filePath, original, result, opts)
}

func commitFixResult(filePath, original string, result FileResult, opts Options) (FileResult, error) {
	if opts.DryRun {
		if opts.Stdout != nil && result.UnifiedDiff != "" {
			_, writeErr := io.WriteString(opts.Stdout, result.UnifiedDiff)
			if writeErr != nil {
				return FileResult{}, fmt.Errorf("write fix diff for %q: %w", filePath, writeErr)
			}
		}

		return result, nil
	}

	if result.FinalText != original && !result.RolledBack {
		perm := os.FileMode(fixedFilePerm)

		stat, statErr := os.Stat(filePath)
		if statErr == nil {
			perm = stat.Mode().Perm()
		}

		writeErr := os.WriteFile(filePath, []byte(result.FinalText), perm)
		if writeErr != nil {
			return FileResult{}, fmt.Errorf("write fixed %q: %w", filePath, writeErr)
		}
	}

	return result, nil
}

// Source runs iterative fixed-point MachineApplicable + modernizer fixes on in-memory source.
func Source(filePath, original string, loader sema.ModuleSourceFunc) (FileResult, error) {
	current := original
	totalApplied := 0
	rolledBack := false

	for range maxFixIterations {
		diags, astFile, srcFile := analyzeForFix(filePath, current, loader)
		edits := collectMachineEdits(diags, srcFile.ID())
		edits = append(edits, collectModernizerEdits(astFile, srcFile)...)

		if len(edits) == 0 {
			break
		}

		candidate, applied := applyNonOverlappingEdits(current, edits)
		if applied == 0 || candidate == current {
			break
		}

		// Re-compile verification: ensure applying edits did not introduce MORE errors.
		beforeErrors := countErrors(diags)
		afterDiags, _, _ := analyzeForFix(filePath, candidate, loader)
		afterErrors := countErrors(afterDiags)

		if afterErrors > beforeErrors {
			rolledBack = true

			break
		}

		current = candidate
		totalApplied += applied
	}

	diffText := formatter.UnifiedDiff(filePath, original, current)

	return FileResult{
		Path:        filePath,
		EditsCount:  totalApplied,
		RolledBack:  rolledBack,
		UnifiedDiff: diffText,
		FinalText:   current,
	}, nil
}

func analyzeForFix(
	filePath, content string,
	loader sema.ModuleSourceFunc,
) ([]diag.Diagnostic, *ast.File, *source.File) {
	fileSet := source.NewFileSet()
	srcFile := fileSet.Add(filePath, content)
	bag := diag.NewBag()

	tree, err := parser.Parse(srcFile, bag)
	if err != nil {
		return bag.Diagnostics(), nil, srcFile
	}

	astFile, err := ast.Lower(tree, bag)
	if err != nil {
		return bag.Diagnostics(), nil, srcFile
	}

	modLoader := loader
	if modLoader == nil {
		modLoader = sema.NewFSLoader(filepath.Dir(filePath))
	}

	_, _ = sema.AnalyzeFile(fileSet, astFile, bag, sema.Options{
		Loader:          modLoader,
		EntryModulePath: "main",
		RequireMain:     false,
		Target:          target.LinuxAMD64(),
		AllowUnused:     false,
		TestMode:        true,
	})

	bag.Deduplicate()
	bag.Sort()

	return bag.Diagnostics(), astFile, srcFile
}

func collectMachineEdits(diags []diag.Diagnostic, fileID source.FileID) []diag.TextEdit {
	var edits []diag.TextEdit

	for _, item := range diags {
		for _, sug := range item.Suggestions {
			if sug.Applicability != diag.ApplicabilityMachineApplicable {
				continue
			}

			for _, edit := range sug.Edits {
				if edit.Span.IsValid() && edit.Span.File == fileID {
					edits = append(edits, edit)
				}
			}
		}
	}

	return edits
}

// collectModernizerEdits runs Go 1.26-style modernizer checks that emit safe MachineApplicable edits
// (e.g., removing redundant double parentheses `((expr))` -> `(expr)`).
func collectModernizerEdits(astFile *ast.File, srcFile *source.File) []diag.TextEdit {
	if astFile == nil || srcFile == nil {
		return nil
	}

	content := srcFile.Content()

	var edits []diag.TextEdit

	ast.Walk(astFile, func(node ast.Node) bool {
		outer, ok := node.(*ast.ParenExpr)
		if !ok {
			return true
		}

		inner, isNested := outer.Expr.(*ast.ParenExpr)
		if !isNested {
			return true
		}

		oSpan := outer.Span()
		iSpan := inner.Span()

		if oSpan.IsValid() && iSpan.IsValid() && iSpan.Start >= 0 && iSpan.End <= len(content) {
			edits = append(edits, diag.TextEdit{
				Span:        oSpan,
				Replacement: content[iSpan.Start:iSpan.End],
			})
		}

		return true
	})

	return edits
}

func applyNonOverlappingEdits(src string, edits []diag.TextEdit) (string, int) {
	sorted := slices.Clone(edits)
	slices.SortFunc(sorted, func(left, right diag.TextEdit) int {
		if order := cmp.Compare(left.Span.Start, right.Span.Start); order != 0 {
			return order
		}

		return cmp.Compare(left.Span.End, right.Span.End)
	})

	var (
		filtered []diag.TextEdit
		lastEnd  = -1
	)

	for _, edit := range sorted {
		if edit.Span.Start < 0 || edit.Span.End > len(src) || edit.Span.Start > edit.Span.End {
			continue
		}

		if edit.Span.Start < lastEnd {
			continue
		}

		filtered = append(filtered, edit)
		lastEnd = edit.Span.End
	}

	if len(filtered) == 0 {
		return src, 0
	}

	var builder strings.Builder

	cursor := 0
	for _, edit := range filtered {
		builder.WriteString(src[cursor:edit.Span.Start])
		builder.WriteString(edit.Replacement)
		cursor = edit.Span.End
	}

	builder.WriteString(src[cursor:])

	return builder.String(), len(filtered)
}

func countErrors(diags []diag.Diagnostic) int {
	total := 0

	for _, item := range diags {
		if item.Severity == diag.SeverityError {
			total++
		}
	}

	return total
}
