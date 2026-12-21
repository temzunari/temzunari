// Command temzunari-lsp runs the standalone Temzunari LSP 3.17 language server over stdio.
package main

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"

	"github.com/temzunari/temzunari/internal/lsp"
)

func runServer(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
	server := lsp.NewServer(stdin, stdout)

	err := server.Run(ctx)
	if err != nil {
		return fmt.Errorf("temzunari-lsp: %w", err)
	}

	return nil
}

func main() {
	err := runServer(context.Background(), os.Stdin, os.Stdout)
	if err != nil {
		log.SetFlags(0)
		log.Fatal(err)
	}
}
