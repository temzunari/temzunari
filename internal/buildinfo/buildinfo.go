// Package buildinfo provides single-source-of-truth toolchain version and build
// provenance metadata shared across the CLI, project manager, and LSP server.
package buildinfo

import (
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
)

const (
	// SchemaVersion is the JSON output schema version for `temzunari version --json`.
	SchemaVersion = 1

	defaultVersion         = "0.1.0-dev"
	defaultBuildStage      = "stage0-go"
	defaultBootstrapOrigin = "go"
	unknownValue           = "unknown"
	shortCommitHashLen     = 12
)

// version is injected at link time via:
//
//	-ldflags "-X github.com/temzunari/temzunari/internal/buildinfo.version=<spec>"
//
// Accepted forms:
//   - plain semantic version: "0.1.0"
//   - structured metadata:    "0.1.0|commit=<sha>|date=<rfc3339>|stage=<stage>|origin=<origin>"
var version = defaultVersion

// Info describes the running Temzunari toolchain's version and provenance.
type Info struct {
	SchemaVersion   int
	Version         string
	Commit          string
	BuildDate       string
	BuildStage      string
	BootstrapOrigin string
	Runtime         string
	Host            string
	Targets         []string
	Backends        []string
}

// Current returns the resolved version and provenance metadata for this binary.
func Current() Info {
	vcsCommit, vcsTime := readVCSMetadata()

	return Resolve(version, vcsCommit, vcsTime)
}

// ToMap returns the stable snake_case JSON representation shared by Go and self-hosted toolchains.
func (info Info) ToMap() map[string]any {
	return map[string]any{
		"schema_version":   info.SchemaVersion,
		"version":          info.Version,
		"commit":           info.Commit,
		"build_date":       info.BuildDate,
		"build_stage":      info.BuildStage,
		"bootstrap_origin": info.BootstrapOrigin,
		"runtime":          info.Runtime,
		"host":             info.Host,
		"targets":          info.Targets,
		"backends":         info.Backends,
	}
}

// MarshalJSON encodes Info using the canonical snake_case contract.
func (info Info) MarshalJSON() ([]byte, error) {
	encoded, err := json.Marshal(info.ToMap())
	if err != nil {
		return nil, fmt.Errorf("marshal buildinfo: %w", err)
	}

	return encoded, nil
}

// Resolve parses a linker-injected version specification and fills missing fields from VCS metadata.
func Resolve(spec, vcsCommit, vcsTime string) Info {
	parsedVer, meta := parseVersionSpec(spec)

	return Info{
		SchemaVersion:   SchemaVersion,
		Version:         firstNonEmpty(parsedVer, defaultVersion),
		Commit:          firstNonEmpty(normalizeCommit(meta["commit"]), normalizeCommit(vcsCommit), unknownValue),
		BuildDate:       firstNonEmpty(meta["date"], vcsTime, unknownValue),
		BuildStage:      firstNonEmpty(meta["stage"], defaultBuildStage),
		BootstrapOrigin: firstNonEmpty(meta["origin"], defaultBootstrapOrigin),
		Runtime:         runtime.Version(),
		Host:            runtime.GOARCH + "-" + runtime.GOOS,
		Targets:         supportedTargets(),
		Backends:        supportedBackends(),
	}
}

func parseVersionSpec(spec string) (string, map[string]string) {
	parts := strings.Split(strings.TrimSpace(spec), "|")
	meta := make(map[string]string, len(parts))

	if len(parts) == 0 {
		return "", meta
	}

	parsedVer := strings.TrimSpace(parts[0])

	for _, field := range parts[1:] {
		key, val, ok := strings.Cut(field, "=")
		if !ok {
			continue
		}

		meta[strings.TrimSpace(key)] = strings.TrimSpace(val)
	}

	return parsedVer, meta
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}

	return ""
}

func normalizeCommit(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) > shortCommitHashLen {
		return trimmed[:shortCommitHashLen]
	}

	return trimmed
}

func supportedTargets() []string {
	return []string{
		"x86_64-linux",
		"x86_64-freestanding",
		"x86_64-uefi",
		"x86_64-windows",
		"aarch64-linux",
		"aarch64-freestanding",
		"aarch64-macos",
		"wasm32-freestanding",
		"wasm32-wasi",
	}
}

func supportedBackends() []string {
	return []string{
		"pure-go-x86_64",
		"pure-go-aarch64",
		"pure-go-wasm32",
		"elf64",
		"macho",
		"pe",
		"dwarf5",
		"sframe-v3",
	}
}

func readVCSMetadata() (string, string) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", ""
	}

	var (
		vcsCommit string
		vcsTime   string
	)

	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			vcsCommit = setting.Value
		case "vcs.time":
			vcsTime = setting.Value
		}
	}

	return vcsCommit, vcsTime
}
