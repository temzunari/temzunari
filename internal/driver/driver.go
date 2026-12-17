// Package driver orchestrates the Temzunari compiler pipeline from source to native binary.
package driver

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/temzunari/temzunari/internal/diag"
	"github.com/temzunari/temzunari/internal/source"
)

// ErrDiagnostics indicates frontend syntax or semantic analysis reported errors
// that have already been rendered to Stderr.
var ErrDiagnostics = errors.New("compilation failed due to diagnostics")

func readEntryFile(rootDir, fileName, displayPath string) (string, error) {
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return "", fmt.Errorf("open directory for %q: %w", displayPath, err)
	}

	data, readErr := root.ReadFile(fileName)
	closeErr := root.Close()

	if readErr != nil {
		return "", fmt.Errorf("read %q: %w", displayPath, readErr)
	}

	if closeErr != nil {
		return "", fmt.Errorf("close directory for %q: %w", displayPath, closeErr)
	}

	return string(data), nil
}

func renderDiagnostics(
	stderr io.Writer,
	color bool,
	fileSet *source.FileSet,
	diagnostics []diag.Diagnostic,
) error {
	if stderr == nil || len(diagnostics) == 0 {
		return nil
	}

	renderer := diag.NewRendererWithOptions(diag.RenderOptions{
		Color:    color,
		TabWidth: 0,
	})

	err := renderer.RenderAll(stderr, fileSet, diagnostics)
	if err != nil {
		return fmt.Errorf("render diagnostics: %w", err)
	}

	return nil
}
