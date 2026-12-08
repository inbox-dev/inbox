# Inbox for AI Agents (Obsidian)

Lightweight desktop Obsidian companion for [Inbox](https://github.com/inbox-dev/inbox) — Maildir for local AI coding agents (`codex`, `agy`, `grok`, `pi`).

Inbox uses hard-linked task and archive views, so Obsidian's native file explorer works out of the box with zero custom sidebars or modals. This optional plugin adds the same three native enhancements as the VS Code extension:

- **Split layout**: Keep receipts and `new.md` on the left while secondary workspace files open in the right split.
- **Beside-link & log preview**: Click links inside receipts to open artifacts on the right, including read-only previews for `.inbox/tasks/<id>/.run/progress.log` and `chat.md`.
- **Paste attachments**: Pasting images or long plain text (> 100 chars) in `new.md` or a receipt automatically saves them as Inbox attachments.
- **Workspace visibility & sort order**: Automatically aligns hidden workspace entries (`AGENTS.md`, `attach/`, and `.vscode/settings.json` `files.exclude` overrides) and `explorer.sortOrder` (`filesFirst`) in Obsidian's File Explorer so VS Code and Obsidian show the same tree.

## Installation

Place `main.js`, `manifest.json`, and `styles.css` in `<vault>/.obsidian/plugins/inbox-agents/`, reload Obsidian, and enable **Inbox for AI Agents** in **Settings → Community plugins**.

## License

[MIT](LICENSE)
