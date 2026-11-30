# Inbox Clients

Optional, thin visual adapters written in **strict TypeScript (ESM)** on top of **Inbox Client Interface v1** (`docs/client-protocol.md`). The Go watcher owns all task state and execution; installing a client never starts a watcher or modifies editor binaries.

```text
clients/
  sdk/src/           Zero-runtime-dependency TypeScript SDK & shared Client Interface v1 types
  vscode/src/        Zero-patch VS Code extension (`inbox-dev.inbox`)
  obsidian/src/      Obsidian desktop adapter (helpers, views, modal, main)
  scripts/           TypeScript packaging helpers (Node 22+/24 native TS execution)
  tsdown.config.ts   Rolldown/Oxc bundler config (ESM+CJS+d.ts for SDK, CJS bundles for VS Code & Obsidian)
  vitest.config.ts   Vitest test runner configuration
  biome.json         Biome formatter & linter configuration
```

## Build, Lint, and Test

Requires Node.js 22+ and `pnpm` 10+. From `clients/`:

```sh
pnpm install
pnpm check             # Biome lint + TypeScript typecheck + Vitest + tsdown build
pnpm test              # Vitest unit tests
pnpm package:vscode    # Build and package vscode/inbox-*.vsix
pnpm package:obsidian  # Build and package dist/inbox-obsidian.zip
```

## VS Code (`inbox-dev.inbox`)

- Uses official VS Code APIs only (`TreeDataProvider`, `DocumentLinkProvider`, `DocumentPasteEditProvider`, `TextDocumentContentProvider`).
- Subscribes to live watcher SSE events when `.inbox/state/api.json` is active and falls back gracefully to workspace file watchers when the daemon is stopped.
- Emits portable relative Markdown links for pasted images, files, and long text (`> 100` chars) — no `vscode://` link rewriting and no app-bundle patches.

## Obsidian Desktop (`inbox-agents`)

- Release mirror repository for Obsidian Community Plugins & BRAT: [`inbox-dev/inbox-obsidian`](https://github.com/inbox-dev/inbox-obsidian).
- Or install manually: copy `dist/obsidian/{main.js,manifest.json,styles.css}` into `<vault>/.obsidian/plugins/inbox-agents/` and enable **Inbox for AI Agents** in Community plugins.
- Connects to local Inbox workspaces directly without copying tasks into vault notes or relying on symlinks.
