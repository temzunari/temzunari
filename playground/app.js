const SAMPLES = {
  add: `/// Computes the answer in wasm32-wasi.
function add(a: Int32, b: Int32): Int32 {
    return a + b;
}

function main(): Int32 {
    return add(a: 20i32, b: 22i32);
}
`,
  fib: `/// Iterative Fibonacci in Temzunari.
function fib(n: Int64): Int64 {
    var a = 0i64;
    var b = 1i64;
    var i = 0i64;
    for (i < n) {
        const next = a + b;
        a = b;
        b = next;
        i++;
    }
    return a;
}

function main(): Int32 {
    return Int32.truncate(value: fib(n: 10i64));
}
`,
};

const editor = document.getElementById('editor');
const sampleSel = document.getElementById('sample');
const modeSel = document.getElementById('mode');
const runBtn = document.getElementById('run');
const stopBtn = document.getElementById('stop');
const statusEl = document.getElementById('status');
const tabOut = document.getElementById('tab-output');
const tabMir = document.getElementById('tab-mir');
const tabIr = document.getElementById('tab-ir');
const tabWasm = document.getElementById('tab-wasm');

editor.value = SAMPLES.add;

sampleSel.addEventListener('change', () => {
  editor.value = SAMPLES[sampleSel.value] || SAMPLES.add;
});

document.querySelectorAll('.tab-btn').forEach((btn) => {
  btn.addEventListener('click', () => {
    document.querySelectorAll('.tab-btn').forEach((b) => b.classList.remove('active'));
    document.querySelectorAll('.tab-pane').forEach((p) => p.classList.remove('active'));
    btn.classList.add('active');
    document.getElementById(btn.dataset.target).classList.add('active');
  });
});

let worker = null;
let activeRunId = 0;
let isRunning = false;

function setRunningState(running) {
  isRunning = running;
  runBtn.disabled = running;
  if (stopBtn) {
    stopBtn.disabled = !running;
  }
}

function spawnWorker() {
  if (worker) {
    worker.terminate();
    worker = null;
  }

  runBtn.disabled = true;
  if (stopBtn) {
    stopBtn.disabled = true;
  }
  statusEl.textContent = 'Loading temzunari.wasm in Web Worker...';

  worker = new Worker('./worker.js', { type: 'module' });
  worker.addEventListener('message', (event) => {
    const msg = event.data;
    if (!msg) {
      return;
    }

    if (msg.type === 'ready') {
      statusEl.textContent = 'Compiler ready (Web Worker -> wasm32-wasi, 100% in-browser)';
      setRunningState(false);
      return;
    }

    if (msg.type === 'init-error') {
      statusEl.textContent = `Load temzunari.wasm failed (run ./playground/build.sh): ${msg.error}`;
      return;
    }

    if (msg.id !== activeRunId) {
      return;
    }

    if (msg.type === 'compiled') {
      const res = msg.result;
      tabMir.textContent = res.mir || '(no MIR)';
      tabIr.textContent = res.ir || '(no SSA IR)';
      tabWasm.textContent = res.wasm_info || '(no Wasm output)';

      if (!res.ok) {
        tabOut.textContent = `${res.diagnostics || ''}\n${res.error || 'Compilation failed'}`.trim();
        setRunningState(false);
      } else {
        tabOut.textContent = '';
      }
      return;
    }

    if (msg.type === 'stdout' || msg.type === 'stderr') {
      tabOut.textContent += msg.chunk;
      return;
    }

    if (msg.type === 'done') {
      const combined = `${msg.stdout || ''}${msg.stderr || ''}`;
      tabOut.textContent = `${combined}\n[process exited with code ${msg.exitCode}]`.trim();
      setRunningState(false);
      return;
    }

    if (msg.type === 'runtime-error' || msg.type === 'error') {
      tabOut.textContent = `Runtime error: ${msg.error}`;
      setRunningState(false);
    }
  });

  worker.addEventListener('error', (err) => {
    statusEl.textContent = `Worker error: ${err.message || err}`;
    setRunningState(false);
  });

  worker.postMessage({ type: 'init' });
}

runBtn.addEventListener('click', () => {
  if (!worker || isRunning) {
    return;
  }
  activeRunId += 1;
  setRunningState(true);
  tabOut.textContent = 'Compiling and running in Web Worker...';
  worker.postMessage({
    type: 'run',
    id: activeRunId,
    source: editor.value,
    mode: modeSel.value,
  });
});

if (stopBtn) {
  stopBtn.addEventListener('click', () => {
    if (!isRunning) {
      return;
    }
    activeRunId += 1;
    tabOut.textContent = '[execution terminated by user]';
    spawnWorker();
  });
}

spawnWorker();
