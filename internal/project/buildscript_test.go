package project_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/temzunari/temzunari/internal/project"
)

const (
	stepIDLink    = "link"
	stepIDCodegen = "codegen"
	stepIDDefs    = "defs"
)

func TestBuildDAGTopoSortExecutionAndCycleDetection(t *testing.T) {
	t.Parallel()

	dag := project.NewBuildDAG()

	var executed []string

	for _, step := range buildSampleDAGSteps(&executed) {
		mustAddStep(t, dag, step)
	}

	outDir := t.TempDir()

	res, err := dag.Execute(context.Background(), outDir)
	if err != nil {
		t.Fatalf("DAG Execute failed: %v", err)
	}

	wantOrder := []string{stepIDDefs, stepIDCodegen, stepIDLink}
	if !slices.Equal(res.Order, wantOrder) || !slices.Equal(executed, wantOrder) {
		t.Fatalf("execution order = %v (cb=%v), want %v", res.Order, executed, wantOrder)
	}

	if res.Defines["BASE"] != "1" || res.Defines["STAGE"] != "final" {
		t.Fatalf("unexpected merged defines: %+v", res.Defines)
	}

	if len(res.GeneratedFiles) != 1 {
		t.Fatalf("expected 1 generated file, got %v", res.GeneratedFiles)
	}

	verifyDAGErrorCases(t)
}

func buildSampleDAGSteps(executed *[]string) []project.BuildStep {
	return []project.BuildStep{
		{
			ID:             stepIDLink,
			Kind:           stepIDLink,
			DependsOn:      []string{stepIDCodegen, stepIDDefs},
			Inputs:         nil,
			Outputs:        nil,
			Defines:        map[string]string{"STAGE": "final"},
			LinkPaths:      []string{"libfoo.a"},
			GeneratedFiles: nil,
			Run: func(_ context.Context) error {
				*executed = append(*executed, stepIDLink)

				return nil
			},
		},
		{
			ID:             stepIDCodegen,
			Kind:           "generate",
			DependsOn:      []string{stepIDDefs},
			Inputs:         nil,
			Outputs:        []string{"gen/version.txt"},
			Defines:        nil,
			LinkPaths:      nil,
			GeneratedFiles: map[string]string{"gen/version.txt": "v1"},
			Run: func(_ context.Context) error {
				*executed = append(*executed, stepIDCodegen)

				return nil
			},
		},
		{
			ID:             stepIDDefs,
			Kind:           "define",
			DependsOn:      nil,
			Inputs:         nil,
			Outputs:        nil,
			Defines:        map[string]string{"STAGE": "init", "BASE": "1"},
			LinkPaths:      nil,
			GeneratedFiles: nil,
			Run: func(_ context.Context) error {
				*executed = append(*executed, stepIDDefs)

				return nil
			},
		},
	}
}

func mustAddStep(t *testing.T, dag *project.BuildDAG, step project.BuildStep) {
	t.Helper()

	err := dag.AddStep(step)
	if err != nil {
		t.Fatalf("AddStep(%s): %v", step.ID, err)
	}
}

func emptyStep(stepID string, deps ...string) project.BuildStep {
	return project.BuildStep{
		ID:             stepID,
		Kind:           "custom",
		DependsOn:      deps,
		Inputs:         nil,
		Outputs:        nil,
		Defines:        nil,
		LinkPaths:      nil,
		GeneratedFiles: nil,
		Run:            nil,
	}
}

func verifyDAGErrorCases(t *testing.T) {
	t.Helper()

	cycleDAG := project.NewBuildDAG()
	mustAddStep(t, cycleDAG, emptyStep("a", "b"))
	mustAddStep(t, cycleDAG, emptyStep("b", "a"))

	_, cycleErr := cycleDAG.TopoSort()
	if !errors.Is(cycleErr, project.ErrBuildDAGCycle) {
		t.Fatalf("expected ErrBuildDAGCycle, got %v", cycleErr)
	}

	missingDAG := project.NewBuildDAG()
	mustAddStep(t, missingDAG, emptyStep("a", "ghost"))

	_, missingErr := missingDAG.TopoSort()
	if !errors.Is(missingErr, project.ErrMissingBuildStep) {
		t.Fatalf("expected ErrMissingBuildStep, got %v", missingErr)
	}

	escapeStep := emptyStep("evil")
	escapeStep.GeneratedFiles = map[string]string{"../escape.txt": "bad"}
	escapeDAG := project.NewBuildDAG()
	mustAddStep(t, escapeDAG, escapeStep)

	_, escapeErr := escapeDAG.Execute(context.Background(), t.TempDir())
	if !errors.Is(escapeErr, project.ErrPathTraversal) {
		t.Fatalf("expected ErrPathTraversal for generated file escape, got %v", escapeErr)
	}
}

func TestBuildFilteredEnvIsolation(t *testing.T) {
	t.Setenv("TMZNR_TEST_ALLOWED", "yes")
	t.Setenv("TMZNR_TEST_SECRET", "no")

	env := project.BuildFilteredEnv([]string{"TMZNR_TEST_ALLOWED"}, map[string]string{
		"TEMZUNARI_OUT_DIR": "/tmp/out",
	})

	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "TMZNR_TEST_ALLOWED=yes") {
		t.Fatalf("expected allowed env var, got:\n%s", joined)
	}

	if !strings.Contains(joined, "TEMZUNARI_OUT_DIR=/tmp/out") {
		t.Fatalf("expected injected out dir env var, got:\n%s", joined)
	}

	if strings.Contains(joined, "TMZNR_TEST_SECRET") {
		t.Fatalf("secret env var leaked into sandbox env:\n%s", joined)
	}
}

func TestNativeBuildScriptCompileSandboxAndDAGExecution(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("native x86-64 Linux build.tmznr execution test requires linux/amd64")
	}

	appDir := t.TempDir()
	mustMkdirAll(t, filepath.Join(appDir, "src"))

	manifestTOML := `
[package]
name = "native_build_demo"
version = "0.1.0"

[build]
watch_paths = ["src/main.tmznr"]
env_vars = ["DEMO_FLAG"]
`
	mustWriteFile(t, filepath.Join(appDir, "temzunari.toml"), manifestTOML)
	mustWriteFile(t, filepath.Join(appDir, "src", "main.tmznr"), "function main() {}\n")

	buildScriptSrc := `import builtin;

function emit(msg: []const Byte) {
    const ptr = builtin.slice_ptr<Byte>(slice: msg);
    _ = builtin.syscall3(num: 1usize, a1: 1usize, a2: ptr, a3: len(value: msg));
}

function main(): Int32 {
    emit(msg: "temzunari:define=BUILD_MODE=native_x86_64\n");
    emit(msg: "temzunari:step=s2|define|s1|ORDER=second\n");
    emit(msg: "temzunari:step=s1|define||ORDER=first\n");
    emit(msg: "temzunari:step=s3|generate|s2|info.txt=dag-ok\n");
    emit(msg: "temzunari:watch-path=extra.cfg\n");
    return 0i32;
}
`
	mustWriteFile(t, filepath.Join(appDir, "build.tmznr"), buildScriptSrc)

	manifest, err := project.LoadManifest(appDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	outDir := filepath.Join(t.TempDir(), "out")

	res, err := project.EvaluateBuildScriptWithOptions(manifest, project.BuildScriptOptions{
		CacheDir: t.TempDir(),
		OutDir:   outDir,
		Policy:   nil,
	})
	if err != nil {
		t.Fatalf("EvaluateBuildScriptWithOptions failed: %v\nstderr=%s", err, res.Stderr)
	}

	verifyNativeBuildScriptResult(t, outDir, res)
}

func verifyNativeBuildScriptResult(t *testing.T, outDir string, res project.BuildScriptResult) {
	t.Helper()

	if !res.Executed {
		t.Fatal("expected Executed=true")
	}

	if res.Defines["BUILD_MODE"] != "native_x86_64" || res.Defines["ORDER"] != "second" {
		t.Fatalf("unexpected Defines: %+v", res.Defines)
	}

	if len(res.GeneratedFiles) != 1 {
		t.Fatalf("expected 1 generated file, got %v", res.GeneratedFiles)
	}

	verifyGeneratedOutFile(t, outDir, "info.txt", "dag-ok")
	verifySandboxReport(t, res.Sandbox)
}

func verifyGeneratedOutFile(t *testing.T, outDir, name, want string) {
	t.Helper()

	root, openErr := os.OpenRoot(outDir)
	if openErr != nil {
		t.Fatalf("open outDir: %v", openErr)
	}

	defer func() { _ = root.Close() }()

	genBytes, readErr := root.ReadFile(name)
	if readErr != nil || string(genBytes) != want {
		t.Fatalf("generated %s = (%q, %v), want (%q, nil)", name, string(genBytes), readErr, want)
	}
}

func verifySandboxReport(t *testing.T, report project.SandboxReport) {
	t.Helper()

	if !report.NoNewPrivsActive || !report.SeccompActive {
		t.Fatalf("expected NoNewPrivs and seccomp-bpf active on linux/amd64, got %+v", report)
	}

	abi, supported := project.QueryLandlockABI()
	if supported && (!report.LandlockActive || report.LandlockABIVersion != abi) {
		t.Fatalf("expected Landlock active (ABI %d), got %+v", abi, report)
	}

	if !supported && len(report.Diagnostics) == 0 {
		t.Fatalf("expected Landlock unavailable diagnostic when kernel lacks Landlock, got %+v", report)
	}
}

func TestBuildScriptSeccompBlocksNetworkSyscall(t *testing.T) {
	t.Parallel()

	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("seccomp-bpf enforcement test requires linux/amd64")
	}

	appDir := t.TempDir()
	mustWriteFile(t, filepath.Join(appDir, "temzunari.toml"), "[package]\nname = \"seccomp_probe\"\n")

	// Attempts socket(AF_INET=2, SOCK_STREAM=1, 0) via syscall 41.
	// Seccomp-bpf must deny with -EPERM (-1). Exits 0 only if blocked!
	probeSrc := `import builtin;

function emit(msg: []const Byte) {
    const ptr = builtin.slice_ptr<Byte>(slice: msg);
    _ = builtin.syscall3(num: 1usize, a1: 1usize, a2: ptr, a3: len(value: msg));
}

function main(): Int32 {
    const res = builtin.syscall3(num: 41usize, a1: 2usize, a2: 1usize, a3: 0usize);
    if (res == -1isize) {
        emit(msg: "temzunari:define=SOCKET_BLOCKED=eperm\n");
        return 0i32;
    }
    emit(msg: "temzunari:define=SOCKET_BLOCKED=allowed\n");
    return 2i32;
}
`
	mustWriteFile(t, filepath.Join(appDir, "build.tmznr"), probeSrc)

	manifest, err := project.LoadManifest(appDir)
	if err != nil {
		t.Fatalf("LoadManifest: %v", err)
	}

	res, err := project.EvaluateBuildScriptWithOptions(manifest, project.BuildScriptOptions{
		CacheDir: t.TempDir(),
		OutDir:   t.TempDir(),
		Policy:   nil,
	})
	if err != nil {
		t.Fatalf("expected seccomp-bpf to block socket(2) with -EPERM: err=%v res=%+v", err, res)
	}

	if res.Defines["SOCKET_BLOCKED"] != "eperm" {
		t.Fatalf("expected SOCKET_BLOCKED=eperm, got %+v", res.Defines)
	}
}
