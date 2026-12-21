// Command temzunari-lsp runs the standalone Temzunari LSP 3.17 language server over stdio.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/temzunari/temzunari/internal/buildinfo"
	"github.com/temzunari/temzunari/internal/lsp"
)

func runCLI(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-V" || args[0] == "version") {
		info := buildinfo.Current()

		_, err := fmt.Fprintf(stdout, "temzunari-lsp %s (%s)\n", info.Version, info.Commit)
		if err != nil {
			return fmt.Errorf("write version: %w", err)
		}

		return nil
	}

	return runServer(ctx, stdin, stdout)
}

func runServer(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	server := lsp.NewServer(stdin, stdout)

	err := server.Run(ctx)
	if err != nil {
		return fmt.Errorf("temzunari-lsp: %w", err)
	}

	return nil
}

func main() {
	err := runCLI(context.Background(), os.Args[1:], os.Stdin, os.Stdout)
	if err != nil {
		log.SetFlags(0)
		log.Fatal(err)
	}
}
