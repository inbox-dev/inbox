# Inbox for AI Agents (Obsidian)

> **Auto-synced distribution mirror** — Source code lives in [`inbox-dev/inbox` (`clients/obsidian/`)](https://github.com/inbox-dev/inbox/tree/main/clients/obsidian). Please file issues, feature requests, and pull requests in [`inbox-dev/inbox`](https://github.com/inbox-dev/inbox/issues).

Lightweight desktop Obsidian companion for [Inbox](https://github.com/inbox-dev/inbox) — Maildir for local AI coding agents (`codex`, `agy`, `grok`, `pi`).

Inbox uses hard-linked task and archive views, so Obsidian's native File Explorer works out of the box with zero custom sidebars or modals. This optional plugin adds lightweight native enhancements aligned with the VS Code extension:

- **Split layout**: Keep receipts and `new.md` on the left while secondary workspace files open in the right split.
- **Beside-link & log preview**: Click links inside receipts to open artifacts on the right, including read-only previews for `.inbox/tasks/<id>/.run/progress.log` and `chat.md`.
- **Paste attachments**: Pasting images or long plain text (> 100 chars) in `new.md` or a receipt automatically saves them as Inbox attachments.
- **Workspace visibility, sort order & semantic icons**: Automatically aligns hidden workspace entries (`AGENTS.md`, `attach/`, and `.vscode/settings.json` `files.exclude` overrides), `explorer.sortOrder` (`filesFirst`), and clean Lucide semantic icons in Obsidian's File Explorer.

## Installation

Install via [BRAT](https://github.com/TfTHacker/obsidian42-brat) (`inbox-dev/inbox-obsidian`), or download `inbox-obsidian.zip` from [Inbox Releases](https://github.com/inbox-dev/inbox/releases), unzip `main.js`, `manifest.json`, and `styles.css` into `<vault>/.obsidian/plugins/inbox-agents/`, reload Obsidian, and enable **Inbox for AI Agents** in **Settings → Community plugins**.

## License

[MIT](LICENSE)
