// VS Code extension launching the standalone `temzunari-lsp` binary over stdio.
const vscode = require('vscode');
const { LanguageClient, TransportKind } = require('vscode-languageclient/node');

/** @type {LanguageClient | undefined} */
let client;
/** @type {vscode.FileSystemWatcher[]} */
let fileWatchers = [];
/** @type {Promise<void>} */
let lifecycleQueue = Promise.resolve();

/**
 * Stops the currently running language client and disposes its file watchers.
 *
 * @returns {Promise<void>}
 */
async function stopClient() {
  const activeClient = client;
  client = undefined;

  const watchers = fileWatchers;
  fileWatchers = [];
  for (const watcher of watchers) {
    watcher.dispose();
  }

  if (activeClient) {
    try {
      await activeClient.stop();
    } catch (_) {
      // Ignore shutdown errors when stopping a crashed or exited server.
    }
  }
}

/**
 * Starts a fresh `temzunari-lsp` client instance using current workspace settings.
 *
 * @returns {Promise<void>}
 */
async function startClient() {
  const cfg = vscode.workspace.getConfiguration('temzunari');
  const command = cfg.get('lspPath', 'temzunari-lsp');

  const tmznrWatcher = vscode.workspace.createFileSystemWatcher('**/*.tmznr');
  const manifestWatcher = vscode.workspace.createFileSystemWatcher('**/temzunari.toml');
  fileWatchers = [tmznrWatcher, manifestWatcher];

  const serverOptions = {
    command,
    args: [],
    transport: TransportKind.stdio,
  };

  const clientOptions = {
    documentSelector: [
      { scheme: 'file', language: 'temzunari' },
      { scheme: 'untitled', language: 'temzunari' },
    ],
    synchronize: {
      fileEvents: fileWatchers,
    },
  };

  const languageClient = new LanguageClient(
    'temzunari-lsp',
    'Temzunari Language Server',
    serverOptions,
    clientOptions,
  );
  client = languageClient;

  try {
    await languageClient.start();
  } catch (err) {
    vscode.window.showErrorMessage(
      `Failed to start temzunari-lsp (${command}): ${err instanceof Error ? err.message : String(err)}`,
    );
    if (client === languageClient) {
      await stopClient();
    }
  }
}

/**
 * Serializes start/stop/restart operations to prevent overlapping server processes.
 *
 * @param {() => Promise<void>} task
 * @returns {Promise<void>}
 */
function enqueueLifecycle(task) {
  lifecycleQueue = lifecycleQueue.then(task, task);
  return lifecycleQueue;
}

/**
 * Activates the Temzunari language client.
 * In vscode-languageclient v9, `client.start()` returns a Promise<void> (not a Disposable),
 * so we register a dedicated disposable that stops the client on extension unload.
 *
 * @param {vscode.ExtensionContext} context
 * @returns {Promise<void>}
 */
async function activate(context) {
  context.subscriptions.push(
    vscode.commands.registerCommand('temzunari.restartServer', () =>
      enqueueLifecycle(async () => {
        await stopClient();
        await startClient();
      }),
    ),
    vscode.workspace.onDidChangeConfiguration((event) => {
      if (event.affectsConfiguration('temzunari.lspPath')) {
        void enqueueLifecycle(async () => {
          await stopClient();
          await startClient();
        });
      }
    }),
    {
      dispose: () => enqueueLifecycle(stopClient),
    },
  );

  await enqueueLifecycle(startClient);
}

/**
 * Stops the running language client on extension deactivation.
 *
 * @returns {Promise<void>}
 */
function deactivate() {
  return enqueueLifecycle(stopClient);
}

module.exports = { activate, deactivate };
