# Temzunari Browser-Standalone Wasm Playground

Compiles the Pure Go Temzunari compiler itself to WebAssembly (`GOOS=js GOARCH=wasm`) and executes compiled `wasm32-wasi` programs directly inside a dedicated **Web Worker** (`worker.js`) with a lightweight WASI Preview 1 shim (`wasi_shim.js`) — zero backend server required, and infinite loops can be terminated without freezing the browser UI.

## Architecture

- `index.html` & `app.js`: Main UI thread managing the editor, tabs (Output / MIR / SSA IR / Wasm Info), and Web Worker lifecycle (including **Stop** to terminate runaway executions).
- `worker.js`: Module Web Worker hosting both `temzunari.wasm` (the Pure Go compiler) and `WasiShim` execution off the main thread.
- `wasi_shim.js`: WASI `wasi_snapshot_preview1` browser shim with strict `EBADF` (`8`) validation for invalid file descriptors and streaming UTF-8 decoding (`TextDecoder(..., { stream: true })`) across split `iovs`.

## Build Static Bundle

Run the bundled build script from the repository root:

```bash
./playground/build.sh
```

Or build manually:

```bash
GOOS=js GOARCH=wasm mise exec -- go build -o playground/temzunari.wasm ./cmd/temzunari-playground
cp "$(mise exec -- go env GOROOT)/lib/wasm/wasm_exec.js" playground/wasm_exec.js
```

Serve `playground/` with any static file host (GitHub Pages, Cloudflare Pages, or `python3 -m http.server -d playground`).
