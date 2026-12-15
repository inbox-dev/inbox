# Inbox for VS Code

Lightweight native companion for [Inbox](https://github.com/inbox-dev/inbox) — Maildir for local AI coding agents (`codex`, `agy`, `grok`, `pi`).

Inbox uses hard-linked task and archive views, so VS Code's native Explorer works out of the box with zero custom sidebars. This optional extension adds lightweight native enhancements using only official VS Code APIs (no editor patching required):

- **Task-bound split layout & mis-reply guard**: Keep receipts and `new.md` on the left (`ViewColumn.One`) while artifacts open on the right (`ViewColumn.Two`). Artifacts stay bound to their owning task: switching tasks automatically stashes/closes clean unpinned artifacts from the previous task and restores the next task's artifacts (`inbox.splitSyncMode`: `task-scoped` / `follow-focus` / `warn-only`). Whenever left and right belong to different tasks, the status bar and tab badge (`≠`) highlight the mismatch, typing warns early with one-click draft transfer, and `Cmd+S` asks before sending so you never reply to the wrong task.
- **Keyboard-first workflow** (inside Inbox windows):
  - `Cmd+Ctrl+J` / `Ctrl+Alt+J`: **Inbox Command Hub** — single entry point showing all actions (with direct shortcuts printed inline), current task commands (`close`/`later`/`keep`/`stop`), and pending tasks. Also opens when clicking the Inbox status bar item.
  - `Cmd+Shift+J` / `Ctrl+Shift+J`: Cross-status task switcher (`Enter` = next pending task, `Ctrl+J/K` or `Cmd+J/K` = move in picker).
  - `Cmd+Shift+O` / `Ctrl+Shift+O`: Open current receipt artifact or link in split (`Enter` = #1 artifact).
  - `Cmd+Shift+R` / `Ctrl+Shift+R`: Jump to `## Reply` (from a right-pane artifact, automatically opens that artifact's owning task).
  - `Cmd+Ctrl+L` / `Ctrl+Alt+L`: Toggle focus between left receipt and right artifact pane.
  - `Cmd+Shift+A` / `Ctrl+Shift+A`: Quick task actions (`close`, `later`, `keep`, `stop`, `now`, `restore`) with optional auto-advance to the next pending task.
- **Beside-link & live log preview**: Markdown links inside receipts open beside the receipt with line/range reveal, including live read-only previews for `.inbox/tasks/<id>/.run/progress.log` and `chat.md`.
- **External binary artifact open**: Clicking unrenderable binary artifacts (`.xlsx`, `.docx`, `.pptx`, `.zip`, etc.) that fall back to VS Code's plain-text binary placeholder automatically closes the broken tab, opens the file in the OS default app, and offers one-click **Reveal in Finder / File Manager**, **Copy File** (macOS), and **Copy Path** actions — without interfering with installed custom viewer extensions (such as PDF or Office viewers).
- **Native attachment paste**: Pasting images, local files (`text/uri-list`), or long plain text (longer than `inbox.longTextThreshold`, default `100` characters) into `new.md` or a receipt saves the attachment locally (`attachments/` or `.inbox/queue/.attachments/`) and inserts a standard relative Markdown link.
- **Workspace visibility**: Automatically aligns hidden workspace entries (`AGENTS.md`, `attach/`, etc.) so the native Explorer stays clean.

## Configuration

- `inbox.workspaceRoots`: List of Inbox workspace directories. `~/inbox` is discovered automatically if present.
- `inbox.language`: Interface language (`auto`, `en`, `zh`).
- `inbox.longTextThreshold`: Character threshold above which pasted plain text is stored as an attachment (default: `100`).
- `inbox.splitSyncMode`: Right-pane sync strategy (`task-scoped`, `follow-focus`, `warn-only`; default: `task-scoped`).
- `inbox.autoAdvanceAfterAction`: Automatically switch to the next pending task after `close`, `later`, or `keep` (default: `true`).
- `inbox.externalOpenMode`: Behavior when opening unrenderable binary/external-app Inbox artifacts (`open`, `reveal`, `ask`, `off`; default: `open`).
- `inbox.externalOpenExtensions`: File extensions eligible for automatic external opening when no custom viewer handles them.

## License

[MIT](LICENSE)
