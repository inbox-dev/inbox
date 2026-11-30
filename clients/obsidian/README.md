# Inbox for AI Agents (Obsidian)

Desktop Obsidian plugin for [Inbox](https://github.com/inbox-dev/inbox) — Maildir for local AI coding agents (`codex`, `agy`, `grok`, `pi`).

> Source code lives in [`inbox-dev/inbox/clients/obsidian`](https://github.com/inbox-dev/inbox/tree/main/clients/obsidian). This repository (`inbox-dev/inbox-obsidian`) publishes Obsidian-compatible release artifacts (`main.js`, `manifest.json`, `styles.css`).

## Features

- **Task sidebar**: Browse local Inbox workspaces (`~/inbox` plus custom `workspaceRoots`) grouped by status (`action`, `doing`, `done`, `later`, `closed`).
- **New task modal**: Submit Markdown requests with attachments directly from Obsidian without copying tasks into your vault.
- **Receipt reader & atomic reply**: Inspect receipts, preview linked artifacts side by side, and queue replies or actions (`later` / `close` / `stop` / `restore`) safely to `.run/reply-inbox/`.
- **Zero symlinks required**: Reads canonical task files directly on macOS, Linux, and Windows.

## Installation

### Community Plugins (once approved)

Search for **Inbox for AI Agents** in **Settings → Community plugins → Browse**.

### Via BRAT (Beta / Early Access)

1. Install [BRAT](https://github.com/TfTHacker/obsidian42-brat) from Community plugins.
2. Open **Settings → BRAT → Add Beta plugin** and enter `inbox-dev/inbox-obsidian`.
3. Enable **Inbox for AI Agents** in **Settings → Community plugins**.

### Manual Installation

1. Download `main.js`, `manifest.json`, and `styles.css` from the latest [GitHub Release](https://github.com/inbox-dev/inbox-obsidian/releases/latest).
2. Place them in `<vault>/.obsidian/plugins/inbox-agents/`.
3. Reload Obsidian and enable **Inbox for AI Agents** in **Settings → Community plugins**.

## Configuration

Open **Settings → Inbox for AI Agents** to add extra Inbox workspace roots (`~/inbox` is discovered automatically).

## License

[MIT](LICENSE)
