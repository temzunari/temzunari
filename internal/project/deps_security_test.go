package project_test

import (
	"errors"
	"testing"

	"github.com/temzunari/temzunari/internal/project"
)

func TestResolveDependenciesRejectsUnsafeDepNames(t *testing.T) {
	t.Parallel()

	badNames := []string{
		"../escape",
		"sub/dir",
		`sub\dir`,
		"-leading-dash",
		".hidden",
		"..",
		"a..b",
	}

	for _, name := range badNames {
		root := t.TempDir()

		manifest, err := project.ParseManifest(root, "[package]\nname = \"app\"\n")
		if err != nil {
			t.Fatalf("ParseManifest: %v", err)
		}

		manifest.Dependencies[name] = project.DependencySpec{
			Name:    name,
			Path:    root,
			URL:     "",
			Git:     "",
			Rev:     "",
			SHA256:  "",
			License: "",
		}

		_, _, resErr := project.ResolveDependencies(manifest, project.ResolveOptions{
			Offline:  true,
			Frozen:   false,
			CacheDir: t.TempDir(),
		})
		if !errors.Is(resErr, project.ErrInvalidDepName) {
			t.Fatalf("ResolveDependencies(%q) error = %v, want ErrInvalidDepName", name, resErr)
		}
	}
}

func TestResolveDependenciesRejectsUnsafeURLScheme(t *testing.T) {
	t.Parallel()

	root := t.TempDir()

	manifest, err := project.ParseManifest(root, `
[package]
name = "app"

[dependencies.badscheme]
url = "gopher://127.0.0.1/payload"
`)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}

	_, _, resErr := project.ResolveDependencies(manifest, project.ResolveOptions{
		Offline:  false,
		Frozen:   false,
		CacheDir: t.TempDir(),
	})
	if !errors.Is(resErr, project.ErrUnsafeURLScheme) {
		t.Fatalf("ResolveDependencies(gopher://) error = %v, want ErrUnsafeURLScheme", resErr)
	}
}
