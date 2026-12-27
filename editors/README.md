# Temzunari Editor Setup

This directory contains editor integrations for **Temzunari** (`.tmznr`):

- `editors/tree-sitter-temzunari/` — Tree-sitter grammar & queries (`highlights.scm`, `locals.scm`, `indents.scm`, `folds.scm`, `textobjects.scm`).
- `editors/vscode/` — VS Code extension (`temzunari.tmLanguage.json`, `language-configuration.json`, `temzunari-lsp` client).

Build the self-hosted LSP server first:

```sh
./target/temzunari build packages/tmz_lsp_bin -o target/temzunari-lsp --mode=release-safe
```

---

## Neovim

Register the filetype, Tree-sitter parser, and `temzunari-lsp` (Neovim 0.11+ `vim.lsp.config`):

```lua
vim.filetype.add({
  extension = { tmznr = "temzunari" },
})

local parser_config = require("nvim-treesitter.parsers").get_parser_configs()
parser_config.temzunari = {
  install_info = {
    url = "/path/to/temzunari/editors/tree-sitter-temzunari",
    files = { "src/parser.c", "src/scanner.c" },
  },
  filetype = "temzunari",
}

vim.lsp.config("temzunari_lsp", {
  cmd = { "/path/to/temzunari/target/temzunari-lsp" },
  filetypes = { "temzunari" },
  root_markers = { "temzunari.toml", ".git" },
})
vim.lsp.enable("temzunari_lsp")
```

Copy or symlink `editors/tree-sitter-temzunari/queries/*.scm` into `~/.config/nvim/queries/temzunari/`.

---

## Helix

Add to `~/.config/helix/languages.toml`:

```toml
[language-server.temzunari-lsp]
command = "/path/to/temzunari/target/temzunari-lsp"

[[language]]
name = "temzunari"
scope = "source.temzunari"
injection-regex = "temzunari"
file-types = ["tmznr"]
roots = ["temzunari.toml", ".git"]
comment-token = "//"
indent = { tab-width = 4, unit = "    " }
language-servers = ["temzunari-lsp"]
formatter = { command = "/path/to/temzunari/target/temzunari", args = ["fmt", "--stdin"] }

[[grammar]]
name = "temzunari"
source = { path = "/path/to/temzunari/editors/tree-sitter-temzunari" }
```

Copy `editors/tree-sitter-temzunari/queries/*.scm` into `~/.config/helix/runtime/queries/temzunari/`, then run `hx --grammar build`.

---

## Zed

In a local Zed extension (`extension.toml`):

```toml
id = "temzunari"
name = "Temzunari"
version = "0.1.0"
schema_version = 1

[grammars.temzunari]
repository = "file:///path/to/temzunari/editors/tree-sitter-temzunari"
path = "."

[language_servers.temzunari-lsp]
name = "temzunari-lsp"
language = "Temzunari"
```

Include `editors/tree-sitter-temzunari/queries/{highlights,locals,indents,folds,textobjects}.scm` in the extension's `languages/temzunari/` directory.

---

## VS Code

Install or symlink `editors/vscode/` into `~/.vscode/extensions/temzunari`, and configure `temzunari.lsp.path` to point to `target/temzunari-lsp`.
