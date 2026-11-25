# Inbox Clients

Optional, thin visual adapters built on **Inbox Client Interface v1** (`docs/client-protocol.md`). The Go watcher owns all task state and execution; installing a client never starts a watcher or modifies editor binaries.

```text
clients/
  sdk/        Zero-dependency Node SDK (live HTTP+SSE over .state/api.json, `inbox api` CLI, offline helpers)
  vscode/     Zero-patch VS Code extension (`inbox-dev.inbox`)
  obsidian/   Obsidian desktop plugin
  build.js    Bundles each client adapter with esbuild
```

## Build and Test

Requires Node.js 22+ and npm. From `clients/`:

```sh
npm test
npm ci
npm run build
npm run package:vscode
npm run package:obsidian
```

## VS Code (`inbox-dev.inbox`)

- Uses official VS Code APIs only (`TreeDataProvider`, `DocumentLinkProvider`, `DocumentPasteEditProvider`, `TextDocumentContentProvider`).
- Subscribes to live watcher SSE events when `.state/api.json` is active and falls back gracefully to workspace file watchers when the daemon is stopped.
- Emits portable relative Markdown links for pasted images, files, and long text (`> 100` chars) — no `vscode://` link rewriting and no app-bundle patches.

## Obsidian Desktop

- Copy `dist/obsidian/{main.js,manifest.json,styles.css}` into `<vault>/.obsidian/plugins/inbox/` and enable **Inbox** in Community plugins.
- Connects to local Inbox workspaces directly without copying tasks into vault notes or relying on symlinks.
