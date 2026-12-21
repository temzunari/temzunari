// Lightweight WASI preview1 browser shim for executing compiled Temzunari wasm32-wasi modules.
const WASI_ESUCCESS = 0;
const WASI_EBADF = 8;

export class WasiShim {
  constructor(onStdout, onStderr) {
    this.memory = null;
    this.onStdout = onStdout || (() => {});
    this.onStderr = onStderr || (() => {});
    this.exitCode = 0;
    this.stdoutDecoder = new TextDecoder('utf-8');
    this.stderrDecoder = new TextDecoder('utf-8');
  }

  flushDecoders() {
    const tailOut = this.stdoutDecoder.decode();
    if (tailOut.length > 0) {
      this.onStdout(tailOut);
    }
    const tailErr = this.stderrDecoder.decode();
    if (tailErr.length > 0) {
      this.onStderr(tailErr);
    }
  }

  imports() {
    return {
      wasi_snapshot_preview1: {
        fd_write: (fd, iovsPtr, iovsLen, nwrittenPtr) => {
          if (fd !== 1 && fd !== 2) {
            return WASI_EBADF;
          }
          if (!this.memory) {
            return WASI_EBADF;
          }
          const view = new DataView(this.memory.buffer);
          const bytes = new Uint8Array(this.memory.buffer);
          const decoder = fd === 1 ? this.stdoutDecoder : this.stderrDecoder;
          const emit = fd === 1 ? this.onStdout : this.onStderr;
          let total = 0;
          for (let i = 0; i < iovsLen; i++) {
            const ptr = view.getUint32(iovsPtr + i * 8, true);
            const len = view.getUint32(iovsPtr + i * 8 + 4, true);
            const chunk = decoder.decode(bytes.subarray(ptr, ptr + len), { stream: true });
            if (chunk.length > 0) {
              emit(chunk);
            }
            total += len;
          }
          view.setUint32(nwrittenPtr, total, true);
          return WASI_ESUCCESS;
        },
        proc_exit: (code) => {
          this.exitCode = code;
          throw { __wasiExit: true, code };
        },
        clock_time_get: (_id, _prec, outPtr) => {
          if (!this.memory) {
            return WASI_EBADF;
          }
          const view = new DataView(this.memory.buffer);
          view.setBigUint64(outPtr, BigInt(Date.now()) * 1000000n, true);
          return WASI_ESUCCESS;
        },
        random_get: (bufPtr, bufLen) => {
          if (!this.memory) {
            return WASI_EBADF;
          }
          crypto.getRandomValues(new Uint8Array(this.memory.buffer, bufPtr, bufLen));
          return WASI_ESUCCESS;
        },
        args_sizes_get: (argcPtr, argvBufSizePtr) => {
          if (!this.memory) {
            return WASI_EBADF;
          }
          const view = new DataView(this.memory.buffer);
          view.setUint32(argcPtr, 0, true);
          view.setUint32(argvBufSizePtr, 0, true);
          return WASI_ESUCCESS;
        },
        args_get: () => WASI_ESUCCESS,
        environ_sizes_get: (countPtr, bufSizePtr) => {
          if (!this.memory) {
            return WASI_EBADF;
          }
          const view = new DataView(this.memory.buffer);
          view.setUint32(countPtr, 0, true);
          view.setUint32(bufSizePtr, 0, true);
          return WASI_ESUCCESS;
        },
        environ_get: () => WASI_ESUCCESS,
      },
    };
  }

  async run(wasmBytes) {
    const { instance } = await WebAssembly.instantiate(wasmBytes, this.imports());
    this.memory = instance.exports.memory || null;
    try {
      if (typeof instance.exports._start === 'function') {
        const ret = instance.exports._start();
        return { exitCode: typeof ret === 'number' ? ret : this.exitCode };
      }
      if (typeof instance.exports.main === 'function') {
        const ret = instance.exports.main();
        return { exitCode: typeof ret === 'number' ? ret : 0 };
      }
      return { exitCode: 0 };
    } catch (err) {
      if (err && err.__wasiExit) {
        return { exitCode: err.code };
      }
      throw err;
    } finally {
      this.flushDecoders();
    }
  }
}
