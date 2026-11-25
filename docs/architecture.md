# Inbox Architecture

Inbox is a lightweight, text-driven background watcher paired with a versioned Client Interface (`v1`).

## Repository Layout

```text
cmd/inbox/            Single-binary Go entrypoint (watcher + CLI + `inbox api`)
internal/
  workspace/          Portable on-disk Markdown format, frontmatter, reply queue, search, views
  runner/             Task state machine, scheduling, interruption, atomic receipt handoff, EventSink
  api/                Client Interface v1 service, local Unix/TCP HTTP+SSE server, Go client
  executor/           Pluggable CLI executors (codex, agy, grok, pi)
  channel/            Inbound channel & notifier interfaces
  plugin/             Workspace capability plugin interface (`internal/plugins/knowledge`)
  settings/           Workspace configuration validation and feedback
  lock/, service/     Single-instance lock and launchd/systemd/Task Scheduler integration
clients/
  sdk/                Zero-dependency Node SDK for Client Interface v1 (+ offline fallback)
  vscode/             Zero-patch VS Code extension (`inbox-dev.inbox`)
  obsidian/           Obsidian desktop adapter
docs/
  architecture.md     System overview and invariants
  client-protocol.md  Client Interface v1 specification
```

## On-Disk Format (Zero-Plugin Baseline)

```text
new.md                      # Drop a plain Markdown request and save
needs-you/                  # Optional derived status symlinks (Unix)
errors/
running/
later/
done/
artifacts -> library/artifacts
inbox/                      # Atomic intake queue for API / CLI / adapters
tasks/<id>/
  request.md                # Immutable original request
  receipt.md                # Current status (frontmatter), conclusion, artifacts, reply section
  replies.md                # Append-only reply history
  attachments/              # Task attachments referenced via relative Markdown links
  scratch/                  # Temporary artifacts (cleaned after retention window)
  .run/                     # Watcher-private runtime state (session.json, reply-inbox, progress.log)
library/
  artifacts/                # Long-term deliverables
  knowledge/                # Optional Knowledge plugin pages
  goals/
settings/
  config.json               # Workspace settings (defaults to native_config_mode: "inherit")
  contract.md               # Agent handoff contract
  policy.md                 # Optional personal preferences
  schedules/                # Recurring Markdown schedules
.state/
  watcher.lock              # Kernel-backed single-watcher lock
  api.json                  # Live Client Interface v1 endpoint discovery file
  api.sock                  # Unix domain socket (macOS/Linux)
  config-status.json        # Watcher validation feedback
```

## Core Invariants

1. **Stable task identity**: A task directory (`tasks/<id>/`) never moves when its status changes. `receipt.md` frontmatter is the source of truth.
2. **Editor-agnostic Markdown**: Receipts only contain standard relative paths and `file:///` or `https://` URIs. Visual clients interpret links natively via Client Interface v1 (`POST /v1/links/resolve`).
3. **Atomic handoff & safe concurrency**: Agents write `.run/next-receipt.md`; the watcher atomically publishes it to `receipt.md` while preserving user replies. Clients submit replies through `POST /v1/tasks/{id}/replies` with `expected_version` CAS or `inbox api reply`, avoiding file-overwrite conflicts.
4. **No unsolicited global side effects**: `native_config_mode` defaults to `"inherit"` so Inbox does not rewrite global agent CLI configurations unless explicitly set to `"managed"`. Unattended execution is opt-in.
5. **Single static Go binary**: `go.mod` has zero external dependencies (`CGO_ENABLED=0` cross-compilable across macOS, Linux, Windows). Visual clients under `clients/` are strictly optional thin adapters.
