# Inbox for VS Code

Lightweight native companion for [Inbox](https://github.com/inbox-dev/inbox) — Maildir for local AI coding agents (`codex`, `agy`, `grok`, `pi`).

Inbox uses hard-linked task and archive views, so VS Code's native Explorer works out of the box with zero custom sidebars. This optional extension adds lightweight native enhancements using only official VS Code APIs (no editor patching required):

- **Split layout**: Keep receipts and `new.md` on the left (`ViewColumn.One`) while secondary workspace files open in the right split (`ViewColumn.Two`).
- **Beside-link & live log preview**: Markdown links inside receipts open beside the receipt with line/range reveal, including live read-only previews for `.inbox/tasks/<id>/.run/progress.log` and `chat.md`.
- **External binary artifact open**: Clicking unrenderable binary artifacts (`.xlsx`, `.docx`, `.pptx`, `.zip`, etc.) that fall back to VS Code's plain-text binary placeholder automatically closes the broken tab, opens the file in the OS default app, and offers one-click **Reveal in Finder / File Manager**, **Copy File** (macOS), and **Copy Path** actions — without interfering with installed custom viewer extensions (such as PDF or Office viewers).
- **Native attachment paste**: Pasting images, local files (`text/uri-list`), or long plain text (longer than `inbox.longTextThreshold`, default `100` characters) into `new.md` or a receipt saves the attachment locally (`attachments/` or `.inbox/queue/.attachments/`) and inserts a standard relative Markdown link.
- **Workspace visibility**: Automatically aligns hidden workspace entries (`AGENTS.md`, `attach/`, etc.) so the native Explorer stays clean.

## Configuration

- `inbox.workspaceRoots`: List of Inbox workspace directories. `~/inbox` is discovered automatically if present.
- `inbox.language`: Interface language (`auto`, `en`, `zh`).
- `inbox.longTextThreshold`: Character threshold above which pasted plain text is stored as an attachment (default: `100`).
- `inbox.externalOpenMode`: Behavior when opening unrenderable binary/external-app Inbox artifacts (`open`, `reveal`, `ask`, `off`; default: `open`).
- `inbox.externalOpenExtensions`: File extensions eligible for automatic external opening when no custom viewer handles them.

## License

[MIT](LICENSE)
