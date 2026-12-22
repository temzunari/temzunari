package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/temzunari/temzunari/internal/driver"
	"github.com/temzunari/temzunari/internal/mir"
	"github.com/temzunari/temzunari/internal/project"
	"github.com/temzunari/temzunari/internal/testrunner"
)

const workspaceTargetDirPerm = 0o755

func tryLoadVirtualWorkspace(inputPath string) (*project.Workspace, bool, error) {
	if inputPath != "" && strings.HasSuffix(inputPath, tmznrExt) {
		return nil, false, nil
	}

	dir := inputPath
	if dir == "" {
		dir = "."
	}

	manifest, err := project.LoadManifest(dir)
	if err != nil {
		if errors.Is(err, project.ErrManifestNotFound) {
			return nil, false, nil
		}

		return nil, false, fmt.Errorf("load manifest in %q: %w", dir, err)
	}

	if len(manifest.WorkspaceMembers) == 0 || manifest.Package.Name != "" {
		return nil, false, nil
	}

	workspace, wsErr := project.LoadWorkspace(dir)
	if wsErr != nil {
		return nil, false, fmt.Errorf("load workspace in %q: %w", dir, wsErr)
	}

	return workspace, true, nil
}

func executeWorkspaceCheck(
	compiler *driver.Compiler,
	workspace *project.Workspace,
	parsed buildFlags,
	stdout, stderr io.Writer,
) error {
	for _, member := range workspace.Members {
		memberFlags := parsed
		memberFlags.inputPath = member.Dir

		err := executeSingleCheck(compiler, memberFlags, stdout, stderr)
		if err != nil {
			return fmt.Errorf("workspace member %s: %w", member.RelPath, err)
		}
	}

	return nil
}

func executeWorkspaceBuild(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	workspace *project.Workspace,
	parsed buildFlags,
	stdout, stderr io.Writer,
) error {
	targetDir := filepath.Join(workspace.RootDir, "target")
	if parsed.outputPath == "" && parsed.emitRaw == "" {
		mkErr := os.MkdirAll(targetDir, workspaceTargetDirPerm)
		if mkErr != nil {
			return fmt.Errorf("create workspace target dir %q: %w", targetDir, mkErr)
		}
	}

	for _, member := range workspace.Members {
		memberErr := buildWorkspaceMember(compiler, cache, targetDir, member, parsed, stdout, stderr)
		if memberErr != nil {
			return fmt.Errorf("workspace member %s: %w", member.RelPath, memberErr)
		}
	}

	return nil
}

func buildWorkspaceMember(
	compiler *driver.Compiler,
	cache *project.BuildCache,
	targetDir string,
	member project.WorkspaceMember,
	parsed buildFlags,
	stdout, stderr io.Writer,
) error {
	memberFlags := parsed
	memberFlags.inputPath = member.Dir

	if member.Manifest != nil && member.Manifest.Package.Kind == packageKindLib && parsed.emitRaw == "" {
		return executeSingleCheck(compiler, memberFlags, stdout, stderr)
	}

	if memberFlags.outputPath == "" && memberFlags.emitRaw == "" {
		binName := filepath.Base(member.Dir)
		if member.Manifest != nil && member.Manifest.Package.Name != "" {
			binName = member.Manifest.Package.Name
		}

		memberFlags.outputPath = filepath.Join(targetDir, binName)
	}

	return executeSingleProjectBuild(compiler, cache, memberFlags, stdout, stderr)
}

func executeWorkspaceTest(
	compiler *driver.Compiler,
	workspace *project.Workspace,
	parsed testCmdFlags,
	mode mir.BuildMode,
	outFmt testrunner.OutputFormat,
	timeout time.Duration,
	seed uint64,
	stdout, stderr io.Writer,
) error {
	totalFailed := 0

	for _, member := range workspace.Members {
		memberFlags := parsed
		memberFlags.targetPath = member.Dir

		if !parsed.quiet && outFmt == testrunner.FormatHuman {
			_, headErr := fmt.Fprintf(stdout, "==> workspace test: %s\n", member.RelPath)
			if headErr != nil {
				return fmt.Errorf("write workspace test header: %w", headErr)
			}
		}

		memberErr := executeSingleTestRun(compiler, memberFlags, mode, outFmt, timeout, seed, stdout, stderr)
		if memberErr != nil {
			if errors.Is(memberErr, ErrTestsFailed) {
				totalFailed++

				continue
			}

			return fmt.Errorf("workspace member %s: %w", member.RelPath, memberErr)
		}
	}

	if totalFailed > 0 {
		return fmt.Errorf("%w: %d workspace member(s) failed", ErrTestsFailed, totalFailed)
	}

	return nil
}

func executeWorkspaceBench(
	workspace *project.Workspace,
	parsed benchCmdFlags,
	outFmt testrunner.OutputFormat,
	iters int,
	stdout, stderr io.Writer,
) error {
	for _, member := range workspace.Members {
		memberFlags := parsed
		memberFlags.targetPath = member.Dir

		err := executeSingleBenchmarks(memberFlags, outFmt, iters, stdout, stderr)
		if err != nil {
			return fmt.Errorf("workspace member %s: %w", member.RelPath, err)
		}
	}

	return nil
}

func executeWorkspaceFuzz(
	workspace *project.Workspace,
	parsed fuzzCmdFlags,
	seed uint64,
	iters int,
	timeout time.Duration,
	stdout, stderr io.Writer,
) error {
	for _, member := range workspace.Members {
		memberFlags := parsed
		memberFlags.targetPath = member.Dir

		err := executeSingleFuzzTargets(memberFlags, seed, iters, timeout, stdout, stderr)
		if err != nil {
			return fmt.Errorf("workspace member %s: %w", member.RelPath, err)
		}
	}

	return nil
}
