package buildinfo_test

import (
	"encoding/json"
	"testing"

	"github.com/temzunari/temzunari/internal/buildinfo"
)

func TestResolveStructuredSpec(t *testing.T) {
	t.Parallel()

	spec := "0.1.0|commit=0123456789abcdef0123456789abcdef01234567|" +
		"date=2026-12-21T07:00:00Z|stage=stage0-go|origin=go-1.27.4"
	info := buildinfo.Resolve(spec, "ignoredcommit", "1999-01-01T00:00:00Z")

	if info.SchemaVersion != buildinfo.SchemaVersion || info.Version != "0.1.0" {
		t.Fatalf("schema/version = %d/%q, want %d/0.1.0", info.SchemaVersion, info.Version, buildinfo.SchemaVersion)
	}

	if info.Commit != "0123456789ab" || info.BuildDate != "2026-12-21T07:00:00Z" {
		t.Fatalf("commit/date = %q/%q", info.Commit, info.BuildDate)
	}

	if info.BuildStage != "stage0-go" || info.BootstrapOrigin != "go-1.27.4" {
		t.Fatalf("stage/origin = %q/%q, want stage0-go/go-1.27.4", info.BuildStage, info.BootstrapOrigin)
	}
}

func TestResolveFallbacks(t *testing.T) {
	t.Parallel()

	fallback := buildinfo.Resolve("", "fedcba9876543210", "2026-12-21T00:00:00Z")
	if fallback.Version != "0.1.0-dev" || fallback.Commit != "fedcba987654" {
		t.Fatalf("fallback version/commit = %q/%q", fallback.Version, fallback.Commit)
	}

	if fallback.BuildDate != "2026-12-21T00:00:00Z" {
		t.Fatalf("fallback BuildDate = %q, want %q", fallback.BuildDate, "2026-12-21T00:00:00Z")
	}

	empty := buildinfo.Resolve("", "", "")
	if empty.Commit != "unknown" || empty.BuildDate != "unknown" {
		t.Fatalf("empty fallback = %q/%q, want unknown/unknown", empty.Commit, empty.BuildDate)
	}
}

func TestCurrentJSONContract(t *testing.T) {
	t.Parallel()

	raw, err := json.Marshal(buildinfo.Current())
	if err != nil {
		t.Fatalf("json.Marshal(Current()) failed: %v", err)
	}

	var decoded map[string]any

	unmarshalErr := json.Unmarshal(raw, &decoded)
	if unmarshalErr != nil {
		t.Fatalf("json.Unmarshal failed: %v", unmarshalErr)
	}

	for _, key := range []string{
		"schema_version",
		"version",
		"commit",
		"build_date",
		"build_stage",
		"bootstrap_origin",
		"runtime",
		"host",
		"targets",
		"backends",
	} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("missing required JSON key %q in %s", key, string(raw))
		}
	}
}
