package project

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const defaultBuildScriptTimeout = 30 * time.Second

var (
	// ErrSandboxUnavailable indicates a required kernel sandbox mechanism (Landlock or seccomp) is unavailable.
	ErrSandboxUnavailable = errors.New("required kernel sandbox mechanism is unavailable")
	// ErrBuildScriptFailed indicates a compiled `build.tmznr` binary exited with a non-zero status.
	ErrBuildScriptFailed = errors.New("build.tmznr execution failed")
)

// SandboxPolicy defines explicit filesystem, network, and environment capabilities for `build.tmznr` (ADR-12).
type SandboxPolicy struct {
	ReadOnlyPaths  []string
	ReadWritePaths []string
	ExecPaths      []string
	AllowedEnvVars []string
	AllowNetwork   bool
	StrictLandlock bool
	StrictSeccomp  bool
	Timeout        time.Duration
}

// SandboxReport describes which kernel isolation layers were active when executing `build.tmznr`.
type SandboxReport struct {
	NoNewPrivsActive   bool
	LandlockSupported  bool
	LandlockActive     bool
	LandlockABIVersion int
	SeccompActive      bool
	DeniedSyscalls     int
	Diagnostics        []string
}

// SandboxExecResult holds captured streams, exit status, and sandbox telemetry from a sandboxed run.
type SandboxExecResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Report   SandboxReport
}

// DefaultBuildSandboxPolicy constructs the default least-privilege capability policy for `build.tmznr`:
// read-only project root, read-write isolated outDir, execute permission on the compiled build script binary,
// no network access, and strictly allowlisted environment variables.
func DefaultBuildSandboxPolicy(manifest *Manifest, binPath, outDir string) SandboxPolicy {
	readOnly := make([]string, 0, 1+len(manifest.Build.WatchPaths))

	readOnly = append(readOnly, manifest.RootDir)

	for _, watchRel := range manifest.Build.WatchPaths {
		absWatch := watchRel
		if !filepath.IsAbs(absWatch) {
			absWatch = filepath.Join(manifest.RootDir, watchRel)
		}

		readOnly = append(readOnly, absWatch)
	}

	return SandboxPolicy{
		ReadOnlyPaths:  readOnly,
		ReadWritePaths: []string{outDir},
		ExecPaths:      []string{binPath},
		AllowedEnvVars: slices.Clone(manifest.Build.EnvVars),
		AllowNetwork:   false,
		StrictLandlock: false,
		StrictSeccomp:  false,
		Timeout:        defaultBuildScriptTimeout,
	}
}

// BuildFilteredEnv constructs a deterministic environment containing ONLY allowlisted host
// environment variables plus explicit compiler-injected variables (e.g. TEMZUNARI_OUT_DIR).
func BuildFilteredEnv(allowedKeys []string, extra map[string]string) []string {
	merged := make(map[string]string, len(allowedKeys)+len(extra))

	for _, key := range allowedKeys {
		if val, ok := os.LookupEnv(key); ok {
			merged[key] = val
		}
	}

	maps.Copy(merged, extra)

	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	env := make([]string, 0, len(keys))
	for _, key := range keys {
		env = append(env, key+"="+merged[key])
	}

	return env
}
