<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
  <img src="assets/inbox-logo.svg" alt="Inbox" width="84">
</picture>

# Inbox

[中文](README.md) · [Brand Assets](assets/README.md)

**Maildir for AI Agents — a lightweight, file-driven background watcher with dual-view organization and a clean multi-client interface.**

Write a Markdown request, let the background watcher run Codex, agy, Grok, or pi and hand back an atomic receipt, and continue in the same file. Works with **zero editor plugins**, and exposes **Client Interface v1** (local Unix Socket / HTTP+SSE + `inbox api` JSON) for VS Code, Obsidian, Web UIs, and custom adapters.

Read the design philosophy in [docs/why-files.md](docs/why-files.md).

## Core Principles

1. **Dual-view workspace over a hidden store**: Canonical tasks, queues, and state stay tucked inside `.inbox/`. Top-level folders sort naturally (**`action` → `doing` → `done` → `later` → `projects` → `settings`**, zero `0/1/2/3` prefixes): a focused **Work View** (`new.md`, `action/`, `doing/`, `done/`, `later/` auto-hidden when empty) above a project-grouped **Review View** (`projects/<project>/{INDEX.md, archive/, artifacts/, knowledge/}`).
2. **Zero-friction capture, automatic project governance**: Write freely in `new.md` without picking a project; closed tasks automatically project into `projects/<project>/archive/YYYY-MM/` and `INDEX.md`, and editing `project:` in frontmatter re-files them with zero broken links.
3. **Single static Go binary**: Zero external Go dependencies and zero Node.js runtime requirement for the watcher/CLI on macOS, Linux, and Windows.
4. **Thin pluggable clients**: Optional visual clients in `clients/` (zero-patch VS Code extension `inbox-dev.inbox` with Work + Projects sidebars, global search, and virtual log URIs; Obsidian desktop plugin) talk to the watcher through [Client Protocol v1](docs/client-protocol.md).

## Quick Start

Requires Go 1.26+ (Node.js 22+ only if packaging editor clients), plus at least one AI CLI installed and signed in (`codex`, `agy`, `grok`, or `pi`).

```sh
git clone https://github.com/inbox-dev/inbox.git
cd inbox
go build -o ~/.local/bin/inbox ./cmd/inbox

inbox --workspace ~/inbox init
inbox --workspace ~/inbox run
```

Or install a prebuilt single binary:

```sh
curl -fsSL https://raw.githubusercontent.com/inbox-dev/inbox/main/install.sh | sh
```

## Client Interface v1

While `inbox run` is active, it publishes `.inbox/state/api.json` (Unix socket on macOS/Linux or authenticated loopback HTTP+SSE on Windows). The exact same operations are available offline via `inbox api`:

```sh
inbox api workspace
inbox api projects
inbox api list
inbox api receipt TASK_ID
inbox api reply TASK_ID --expected-version <sha256> "Continue with option A"
inbox api action TASK_ID later
inbox api attach --task TASK_ID --name note.txt --file /path/to/note.txt
inbox api resolve-link --source /path/to/receipt.md --href attachments/note.txt#L1-L20
inbox api events
```

See [docs/client-protocol.md](docs/client-protocol.md) for the full API specification, [docs/plugins.md](docs/plugins.md) for Plugin Contract v1 and the built-in pure-Go **Dreaming** plugin, and [docs/architecture.md](docs/architecture.md) for system design.

## Optional Visual Clients

Built with TypeScript (strict ESM), pnpm workspaces, tsdown, Vitest, and Biome:

- **VS Code / Cursor (`clients/vscode/`, ID `inbox-dev.inbox`)**: Official `DocumentLinkProvider` + `DocumentPasteEditProvider` + live SSE updates, zero app-bundle patches.
- **Obsidian Desktop (`clients/obsidian/`)**: Dedicated task sidebar, draft-preserving reply view, and file preview.
- **SDK (`clients/sdk/`)**: Zero-runtime-dependency TypeScript client & protocol types for building Web UIs, menu-bar apps, or bots.

## Development

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## License

[MIT](LICENSE)
