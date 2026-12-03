# Inbox Client Protocol v1

Inbox is a **text-driven background watcher** with an explicit, editor-agnostic **Client Interface v1**.

- **Zero-plugin baseline**: Any text editor can create `new.md` / `.inbox/queue/*.md` and edit `.inbox/tasks/<id>/receipt.md` (or via top-level `action/` / `done/` / `projects/` links) directly.
- **Visual clients & external adapters**: VS Code, Obsidian, Web UIs, menu-bar apps, bots, and notification adapters connect through Client Interface v1 instead of scraping `.run/` internals or rewriting editor-specific URLs.

## Transports

Both transports expose the exact same JSON schema and business rules (`internal/api`):

1. **Live Watcher Local IPC (HTTP + SSE)**
   - When `inbox run` starts, it writes `<workspace>/.inbox/state/api.json` (`0600`):
     ```json
     {
       "protocol_version": 1,
       "pid": 12345,
       "transport": "unix",
       "socket": "/path/to/workspace/.inbox/state/api.sock",
       "token": "<hex-bearer-token>",
       "started_at": "2026-11-25T06:00:00Z"
     }
     ```
   - On macOS/Linux, the daemon listens on `.inbox/state/api.sock` (`0600`). On Windows (or when the socket path exceeds Unix limits), it binds `127.0.0.1:0` (`"transport": "tcp"`, `"url": "http://127.0.0.1:<port>"`).
   - All HTTP requests include `Authorization: Bearer <token>`.
   - `.inbox/state/api.json` and `.inbox/state/api.sock` are removed on graceful shutdown.

2. **CLI JSON Subcommands (Offline & Scriptable)**
   - `inbox [--workspace PATH] api <subcommand>` executes the same `api.Service` directly without requiring a running watcher (except `api events`, which streams NDJSON from the live watcher).

## Endpoints & CLI Equivalents

| Operation | HTTP Endpoint | CLI Equivalent | Notes |
|---|---|---|---|
| Workspace info | `GET /v1/workspace` | `inbox api workspace` | Root, language, watcher state, config status, projects, engines |
| List projects | `GET /v1/projects` | `inbox api projects` | Project hubs under `projects/` with active, archived, artifact, and knowledge counts |
| List tasks | `GET /v1/tasks[?status=...]` | `inbox api list [--status ...]` | Sorted by mtime desc, id asc; includes `parent`, `context_tokens`, `context_window`, `usage`, `quota` |
| Task detail | `GET /v1/tasks/{id}` | `inbox api get TASK_ID` | Includes `session_id`, `queued`, and `pending` reply text |
| Read receipt | `GET /v1/tasks/{id}/receipt` | `inbox api receipt TASK_ID` | Includes SHA-256 `version`, parsed frontmatter, and current `answer` |
| Tail progress | `GET /v1/tasks/{id}/progress?tail=200` | `inbox api progress [--tail 200] TASK_ID` | Rejects symlink traversal; returns `lines`, `text`, `truncated` |
| Submit task | `POST /v1/tasks` | `inbox api submit [--parent ID] [--effort LEVEL] ...` | Atomic intake into `.inbox/queue/`; supports subtask `parent`, `effort`, and inline base64 or local file attachments |
| Submit reply | `POST /v1/tasks/{id}/replies` | `inbox api reply TASK_ID [--expected-version ...]` | Optional CAS via `expected_version`; returns `409 Conflict` if receipt changed or already has an unsent reply |
| Perform action | `POST /v1/tasks/{id}/actions` | `inbox api action TASK_ID stop\|later\|now\|close\|restore` | Validated status/control action via durable reply queue |
| Create attachment | `POST /v1/tasks/{id}/attachments` or `POST /v1/attachments` | `inbox api attach [--task ID] --name NAME [--file PATH]` | Stores file in `attachments/` (or `.inbox/queue/.attachments/` for `new`) and returns standard relative Markdown link |
| Resolve link | `POST /v1/links/resolve` | `inbox api resolve-link --href HREF [--source PATH]` | Resolves relative paths, `file:///`, `https://`, `#L10-L20`, `:10:2` into `{kind, target, task_id, line, column, end_line}` |
| Search history | `GET /v1/search?q=...&project=...` | `inbox api search [--project ...] QUERY` | Searches active and archived tasks |
| Real-time events | `GET /v1/events` (SSE) | `inbox api events` (NDJSON) | Emits `workspace.ready`, `task.submitted`, `reply.queued`, `receipt.published`, `config.changed` |

## Link & Presentation Rules

- Core receipts contain only portable Markdown links: **relative paths** inside the workspace and **`file:///` or `https://` URIs** outside it.
- Core never emits editor-specific URI schemes (such as `vscode://`) and never patches editor installations.
- Split panes, focus management, preview tabs, and keyboard shortcuts belong strictly to each client adapter under `clients/`.
