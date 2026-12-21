// Minimal VS Code extension launching the standalone `temzunari-lsp` binary over stdio.
const vscode = require('vscode');
const { LanguageClient, TransportKind } = require('vscode-languageclient/node');

let client;

/**
 * Activates the Temzunari language client.
 * In vscode-languageclient v9, `client.start()` returns a Promise<void> (not a Disposable),
 * so we register a dedicated disposable that stops the client on extension unload.
 *
 * @param {vscode.ExtensionContext} context
 * @returns {Promise<void>}
 */
async function activate(context) {
  const cfg = vscode.workspace.getConfiguration('temzunari');
  const command = cfg.get('lspPath', 'temzunari-lsp');

  const serverOptions = {
    command,
    args: [],
    transport: TransportKind.stdio,
  };

  const clientOptions = {
    documentSelector: [{ scheme: 'file', language: 'temzunari' }],
  };

  const languageClient = new LanguageClient(
    'temzunari-lsp',
    'Temzunari Language Server',
    serverOptions,
    clientOptions,
  );
  client = languageClient;

  context.subscriptions.push({
    dispose: () => {
      if (client === languageClient) {
        client = undefined;
      }
      return languageClient.stop();
    },
  });

  try {
    await languageClient.start();
  } catch (err) {
    vscode.window.showErrorMessage(
      `Failed to start temzunari-lsp (${command}): ${err instanceof Error ? err.message : String(err)}`,
    );
    if (client === languageClient) {
      client = undefined;
    }
  }
}

/**
 * Stops the running language client on extension deactivation.
 *
 * @returns {Promise<void> | undefined}
 */
function deactivate() {
  if (!client) {
    return undefined;
  }
  const activeClient = client;
  client = undefined;
  return activeClient.stop();
}

module.exports = { activate, deactivate };
