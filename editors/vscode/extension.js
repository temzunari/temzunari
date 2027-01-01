const vscode = require('vscode');
const { LanguageClient, TransportKind } = require('vscode-languageclient/node');

let client;
let fileWatchers = [];
let lifecycleQueue = Promise.resolve();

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
    }
  }
}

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

function enqueueLifecycle(task) {
  lifecycleQueue = lifecycleQueue.then(task, task);
  return lifecycleQueue;
}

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

function deactivate() {
  return enqueueLifecycle(stopClient);
}

module.exports = { activate, deactivate };
