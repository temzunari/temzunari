// Command temzunari provides the unified Temzunari compiler & toolchain CLI.
package main

import (
	"io"
	"log"
	"os"

	"github.com/temzunari/temzunari/internal/cli"
)

func run(args []string, stdout, stderr io.Writer) int {
	err := cli.Run(args, stdout, stderr)
	if err != nil {
		if cli.ShouldPrintError(err) {
			log.New(stderr, "", 0).Print(err)
		}

		return cli.ExitCode(err)
	}

	return 0
}

func main() {
	if code := run(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}
