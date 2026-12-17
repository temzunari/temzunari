// Command temzunari provides the Temzunari CLI.
package main

import (
	"errors"
	"log"
	"os"

	"github.com/temzunari/temzunari/internal/driver"
)

func main() {
	err := run(os.Args[1:], os.Stdout, os.Stderr)
	if err != nil {
		if !errors.Is(err, driver.ErrDiagnostics) {
			log.SetFlags(0)
			log.Print(err)
		}

		os.Exit(1)
	}
}
