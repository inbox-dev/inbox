# Inbox for VS Code

Work with local [Inbox](https://github.com/inbox-dev/inbox) workspaces directly in VS Code using only official VS Code extension APIs (no editor patching required).

## Features

- **Task sidebar (`inbox.tasks` & `inbox.projects`)**: Discovers configured workspaces (`inbox.workspaceRoots`) and `~/inbox`, mirroring the workspace directories (`action`, `doing`, `done`, `later`, and `projects`).
- **Side-by-side artifact links**: Markdown links inside Inbox workspaces open beside the receipt in column two (`ViewColumn.Two`) with `preserveFocus: true` and line/range reveal.
- **Native attachment paste**: Pasting images, local files (`text/uri-list`), or long plain text (longer than `inbox.longTextThreshold`, default `100` characters) into a task receipt or `new.md` saves the attachment locally (`attachments/` or `.inbox/queue/.attachments/`) and inserts a standard relative Markdown link. Short text falls through to normal paste.
- **Atomic reply queueing**: Saving a receipt with text under `## Your reply` (or `## 你的答复`) atomically queues the reply to `.run/reply-inbox/`.
- **Live progress viewer**: Opens read-only virtual documents (`inbox-progress:`) that automatically refresh as `.run/progress.log` grows.

## Configuration

- `inbox.workspaceRoots`: List of Inbox workspace directories. `~/inbox` is discovered automatically if present.
- `inbox.language`: Interface language (`auto`, `en`, `zh`).
- `inbox.longTextThreshold`: Character threshold above which pasted plain text is stored as an attachment (default: `100`).
