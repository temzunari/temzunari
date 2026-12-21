package main

import (
	"fmt"
	"io"

	"github.com/temzunari/temzunari/internal/cli"
)

var errUsage = cli.ErrUsage

func run(args []string, stdout, stderr io.Writer) error {
	err := cli.Run(args, stdout, stderr)
	if err != nil {
		return fmt.Errorf("%w", err)
	}

	return nil
}
