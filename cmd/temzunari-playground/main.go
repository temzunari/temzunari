//go:build js && wasm

// Command temzunari-playground compiles the Pure Go Temzunari compiler to WebAssembly
// (`GOOS=js GOARCH=wasm`) so the browser Playground can compile and execute `.tmznr` code
// completely client-side with zero backend server.
package main

import (
	"syscall/js"

	"github.com/temzunari/temzunari/internal/playground"
)

func main() {
	js.Global().Set("temzunariCompile", js.FuncOf(func(_ js.Value, args []js.Value) any {
		src := ""
		mode := "debug"

		if len(args) >= 1 {
			src = args[0].String()
		}

		if len(args) >= 2 {
			mode = args[1].String()
		}

		return playground.CompileToJSON(src, mode)
	}))

	// Keep Go Wasm runtime alive for browser callbacks.
	select {}
}
