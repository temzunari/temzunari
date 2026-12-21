// Command temzunari provides the Temzunari CLI.
package main

import (
	"log"
	"os"

	"github.com/temzunari/temzunari/internal/cli"
)

func main() {
	err := cli.Run(os.Args[1:], os.Stdout, os.Stderr)
	if err != nil {
		if cli.ShouldPrintError(err) {
			log.SetFlags(0)
			log.Print(err)
		}

		os.Exit(cli.ExitCode(err))
	}
}
