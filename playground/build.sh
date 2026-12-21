#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

if command -v mise >/dev/null 2>&1; then
  GO_CMD=(mise exec -- go)
else
  GO_CMD=(go)
fi

echo "Building temzunari.wasm (GOOS=js GOARCH=wasm)..."
(
  cd "${REPO_ROOT}"
  GOOS=js GOARCH=wasm "${GO_CMD[@]}" build -o "${SCRIPT_DIR}/temzunari.wasm" ./cmd/temzunari-playground
)

GOROOT="$("${GO_CMD[@]}" env GOROOT)"
if [[ -f "${GOROOT}/lib/wasm/wasm_exec.js" ]]; then
  WASM_EXEC="${GOROOT}/lib/wasm/wasm_exec.js"
elif [[ -f "${GOROOT}/misc/wasm/wasm_exec.js" ]]; then
  WASM_EXEC="${GOROOT}/misc/wasm/wasm_exec.js"
else
  echo "error: could not locate wasm_exec.js under GOROOT=${GOROOT}" >&2
  exit 1
fi

cp "${WASM_EXEC}" "${SCRIPT_DIR}/wasm_exec.js"
echo "Playground bundle ready in ${SCRIPT_DIR}/ (temzunari.wasm + wasm_exec.js)"
