// Dedicated Web Worker executing both the Go Wasm compiler and compiled wasm32-wasi
// programs off the main UI thread so long computations or infinite loops never freeze the page.
import './wasm_exec.js';
import { WasiShim } from './wasi_shim.js';

let compilerReady = false;

function decodeBase64(b64) {
  const bin = atob(b64);
  const arr = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) {
    arr[i] = bin.charCodeAt(i);
  }
  return arr;
}

async function initCompiler() {
  const go = new globalThis.Go();
  const resp = await fetch('./temzunari.wasm');
  if (!resp.ok) {
    throw new Error(`HTTP ${resp.status} fetching temzunari.wasm`);
  }
  const result = await WebAssembly.instantiateStreaming(resp, go.importObject);
  go.run(result.instance);
  compilerReady = true;
}

async function handleRun(id, source, mode) {
  if (!compilerReady || typeof globalThis.temzunariCompile !== 'function') {
    self.postMessage({ type: 'error', id, error: 'Compiler is not initialized yet.' });
    return;
  }

  const raw = globalThis.temzunariCompile(source, mode);
  const res = JSON.parse(raw);
  self.postMessage({ type: 'compiled', id, result: res });

  if (!res.ok) {
    return;
  }

  let stdout = '';
  let stderr = '';
  const shim = new WasiShim(
    (chunk) => {
      stdout += chunk;
      self.postMessage({ type: 'stdout', id, chunk });
    },
    (chunk) => {
      stderr += chunk;
      self.postMessage({ type: 'stderr', id, chunk });
    },
  );

  try {
    const runRes = await shim.run(decodeBase64(res.wasm_base64));
    self.postMessage({
      type: 'done',
      id,
      stdout,
      stderr,
      exitCode: runRes.exitCode,
    });
  } catch (err) {
    self.postMessage({
      type: 'runtime-error',
      id,
      error: err instanceof Error ? err.message : String(err),
    });
  }
}

self.addEventListener('message', (event) => {
  const msg = event.data;
  if (!msg || typeof msg.type !== 'string') {
    return;
  }

  if (msg.type === 'init') {
    initCompiler()
      .then(() => {
        self.postMessage({ type: 'ready' });
      })
      .catch((err) => {
        self.postMessage({
          type: 'init-error',
          error: err instanceof Error ? err.message : String(err),
        });
      });
    return;
  }

  if (msg.type === 'run') {
    handleRun(msg.id, msg.source, msg.mode).catch((err) => {
      self.postMessage({
        type: 'error',
        id: msg.id,
        error: err instanceof Error ? err.message : String(err),
      });
    });
  }
});
