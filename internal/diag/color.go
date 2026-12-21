package diag

import (
	"errors"
	"io"
	"os"
)

// ColorMode selects whether ANSI color escape sequences are emitted.
type ColorMode uint8

const (
	// ColorAuto enables ANSI color when the output writer is an interactive TTY
	// and neither NO_COLOR nor TERM=dumb disables color.
	ColorAuto ColorMode = iota
	// ColorAlways unconditionally enables ANSI color.
	ColorAlways
	// ColorNever unconditionally disables ANSI color.
	ColorNever
)

// ErrInvalidColorMode indicates an unrecognized --color option value.
var ErrInvalidColorMode = errors.New("invalid color mode (expected auto, always, or never)")

// ParseColorMode parses a CLI --color value.
func ParseColorMode(raw string) (ColorMode, error) {
	switch raw {
	case "", "auto":
		return ColorAuto, nil
	case "always":
		return ColorAlways, nil
	case "never":
		return ColorNever, nil
	default:
		return ColorAuto, ErrInvalidColorMode
	}
}

// ResolveColor determines whether ANSI color output should be enabled for mode and writer.
// Follows the NO_COLOR specification (https://no-color.org/).
func ResolveColor(mode ColorMode, writer io.Writer) bool {
	switch mode {
	case ColorAlways:
		return true
	case ColorNever:
		return false
	case ColorAuto:
		if os.Getenv("NO_COLOR") != "" {
			return false
		}

		if os.Getenv("TERM") == "dumb" {
			return false
		}

		return IsTerminal(writer)
	default:
		return false
	}
}

// IsTerminal reports whether writer is backed by an interactive character device (TTY).
func IsTerminal(writer io.Writer) bool {
	file, ok := writer.(*os.File)
	if !ok || file == nil {
		return false
	}

	info, err := file.Stat()
	if err != nil {
		return false
	}

	return (info.Mode() & os.ModeCharDevice) != 0
}
