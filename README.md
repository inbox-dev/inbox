<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
  <img src="assets/inbox-logo.svg" alt="Inbox" width="88">
</picture>

# Inbox

**[Maildir](https://cr.yp.to/proto/maildir.html) for AI Agents — a lightweight, file-driven background watcher for local AI harnesses.**

Write a Markdown request, let a single static Go watcher drive your local harness asynchronously and hand back an atomic receipt, then continue or archive in the same file.

[![CI](https://img.shields.io/github/actions/workflow/status/inbox-dev/inbox/check.yml?branch=main&style=flat-square&label=CI)](https://github.com/inbox-dev/inbox/actions/workflows/check.yml)
[![Release](https://img.shields.io/github/v/release/inbox-dev/inbox?style=flat-square&label=release&color=2563EB)](https://github.com/inbox-dev/inbox/releases)
[![Go 1.26 · Zero Deps](https://img.shields.io/badge/Go-1.26%20%C2%B7%200%20deps-2563EB?style=flat-square)](go.mod)
[![Platforms](https://img.shields.io/badge/platform-macOS%20%7C%20Linux%20%7C%20Windows-111827?style=flat-square)](#30-second-quick-start)
[![License: MIT](https://img.shields.io/badge/license-MIT-111827?style=flat-square)](LICENSE)

[中文](README.zh.md) · [Quick Start](#30-second-quick-start) · [Workspace](#dual-view-workspace) · [Design Notes](docs/design/README.md)

</div>

<!-- 15-second demo GIF slot: record to assets/demo.gif and uncomment below
<p align="center">
  <img src="assets/demo.gif" alt="Inbox 15-second demo: init, submit, receipt, reply, archive" width="760">
</p>
-->

> [!NOTE]
> **Project status (`v0.1` dogfooded open source)**
> Inbox is an actively dogfooded `v0.1` release built for daily personal use. **Works out of the box with pure CLI or any text editor — zero plugins required.**
> Currently supports **`codex`**, **`agy`**, **`grok`**, and **`pi`** harnesses.

---

## 30-Second Quick Start

> Prerequisite: install and sign in to at least one supported harness (`codex`, `agy`, `grok`, or `pi`).

### macOS / Linux (Homebrew)

```sh
brew install inbox-dev/tap/inbox
inbox init
inbox run
```

### macOS / Linux (`install.sh`)

```sh
curl -fsSL https://raw.githubusercontent.com/inbox-dev/inbox/main/install.sh | sh
inbox init
inbox run
```

### Windows (PowerShell)

```powershell
irm https://raw.githubusercontent.com/inbox-dev/inbox/main/install.ps1 | iex
inbox init
inbox run
```

<details>
<summary>Build from source / use a custom workspace path</summary>

Requires Go 1.26+ (zero external Go dependencies):

```sh
git clone https://github.com/inbox-dev/inbox.git && cd inbox
sh install.sh --from-source
```

The default workspace is `~/inbox`. Override it anytime via `INBOX_HOME=/path/to/ws` or `inbox --workspace /path/to/ws <cmd>`.

</details>

---

## Pure CLI Loop in 10 Seconds

`inbox init` auto-detects installed harnesses and creates your workspace in seconds — zero editor plugins required:

```sh
$ inbox doctor                                        # 1. Verify harness & workspace health
$ TASK=$(inbox submit "Summarize this repository")    # 2. Submit a task (or save ~/inbox/new.md)
$ inbox run --once                                    # 3. Process one cycle (use `inbox run` to watch)
$ inbox list                                          # 4. List active tasks
$ inbox show "$TASK"                                  # 5. Read the receipt right in your terminal
$ inbox reply "$TASK" "Turn that into 3 bullets"      # 6. Resume the same session (or save under ## Your reply)
$ inbox close "$TASK" && inbox run --once             # 7. Close & auto-archive under projects/
$ inbox projects && inbox search "repository"         # 8. Browse project hubs or search full history
```

---

## Dual-View Workspace

Canonical task directories and daemon state stay tucked inside `.inbox/`. Top-level folders sort naturally (**`action` → `doing` → `done` → `later`** above **`projects`** and **`settings`**) with zero `0-/1-/2-` numeric prefixes:

```text
~/inbox/
├── new.md                      # Drop a Markdown request and save (no project required)
├── action/                     # [Work View] Needs decision, user action, or fault recovery
├── doing/                      # [Work View] Currently running in background
├── done/                       # [Work View] Completed and ready for review
├── later/                      # [Work View] Deferred items (auto-hidden when empty)
├── projects/                   # [Review View] Project-grouped history, artifacts & knowledge
│   ├── INDEX.md                #   Cross-project overview + 30 most recent archives
│   └── <project>/
│       ├── INDEX.md            #   Active tasks, asset links, and archive timeline
│       ├── archive/YYYY-MM/    #   Monthly archive links to closed receipts
│       ├── artifacts/          #   Durable project deliverables
│       └── knowledge/          #   Consolidated knowledge via built-in Dreaming plugin (optional)
├── settings/                   # config.json, contract.md, schedules/, skills/
└── .inbox/                     # Hidden store (queue/, tasks/<id>/, state/api.json)
```

> **Windows note**: Windows runs in no-symlink mode by default (no Admin or Developer Mode required). Browse tasks via `inbox list`, `inbox show`, `projects/INDEX.md`, or the optional editor clients.

---

## Supported Harnesses

| Harness | CLI | Status | Notes |
|---|---|---|---|
| **Codex** | `codex` | Ready | Session resume, streaming progress, quota snapshots, sandbox control |
| **Antigravity** | `agy` | Ready | Native hook protocol, session resume, transient connection retries |
| **Grok Build** | `grok` | Ready | Streaming JSON parsing, session resume, sandbox profiles |
| **Pi** | `pi` | Ready | JSON mode, session resume, configurable thinking effort |
| **Claude Code** | `claude` | Not planned | Anthropic banned my account, so we've mutually agreed not to support each other |

---

## CLI Command Reference

| Command | Purpose |
|---|---|
| `inbox init` | Auto-detect installed harnesses, initialize workspace, and create the `welcome` task |
| `inbox doctor` | Check harness binary, project paths, and platform diagnostics |
| `inbox run [--once]` | Start the background watcher (`--once` processes the current queue and exits) |
| `inbox submit [TEXT]` | Queue a new task from the CLI (`--id`, `--project`, `--model`) |
| `inbox list [--all] [--json]` | Show active Work View tasks (`--all` includes archived tasks) |
| `inbox show [--path] ID` | Print a task's current receipt (`--path` prints its file path) |
| `inbox reply ID [TEXT]` | Continue a task or send a control action (`stop` / `later` / `now` / `close` / `restore`) |
| `inbox close ID` | Queue a task for closing and project archiving |
| `inbox projects` / `archive` / `search` | Browse project hubs, archived receipts, and full-text history |
| `inbox service plan\|install\|uninstall` | Manage per-user background service (launchd / systemd / Task Scheduler) |
| `inbox api <subcommand>` | Offline Client Interface v1 JSON commands (`workspace`, `list`, `receipt`, `events`, ...) |

---

## Highlights & Optional Clients

- **Single static binary**: Pure Go standard library (`0` external Go deps, `0` Node.js runtime needed), cross-compiled for macOS, Linux, and Windows (`amd64` / `arm64`).
- **Atomic handoffs & safe interrupts**: Harnesses write `.run/next-receipt.md`; the watcher publishes atomically without losing your unsent draft. Replying mid-run interrupts cleanly and resumes the same session.
- **Non-invasive defaults**: `native_config_mode` defaults to `"inherit"` so Inbox never rewrites your global harness settings unless explicitly opted in.
- **Thin visual adapters ([Client Interface v1](docs/client-protocol.md))**: Optional zero-patch **VS Code / Cursor extension** (`inbox-dev.inbox`), **Obsidian desktop plugin**, and zero-dependency **TypeScript SDK** live in [`clients/`](clients/README.md) (prebuilt `.vsix` and Obsidian `.zip` packages are also attached to [GitHub Releases](https://github.com/inbox-dev/inbox/releases)).

---

## Documentation

| Doc | Topic |
|---|---|
| [docs/design/](docs/design/README.md) | Design notes & trade-offs (start with [Why Files?](docs/design/why-files.md)) |
| [docs/architecture.md](docs/architecture.md) | Repository layout, on-disk format, and core invariants |
| [docs/client-protocol.md](docs/client-protocol.md) | Client Interface v1 (Unix Socket / HTTP+SSE / `inbox api`) |
| [docs/plugins.md](docs/plugins.md) | Plugin Contract v1 and built-in pure-Go **Dreaming** plugin |
| [docs/homebrew-tap.md](docs/homebrew-tap.md) | Homebrew tap setup and automated release updates |
| [clients/README.md](clients/README.md) | Building and packaging VS Code, Obsidian, and SDK adapters |

## Development

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## Author & License

Built by [Novice (@Nov1c444)](https://github.com/Nov1c444) · [novice1218.xyz](https://novice1218.xyz) · [Issues](https://github.com/inbox-dev/inbox/issues) · [Discussions](https://github.com/inbox-dev/inbox/discussions) · [Contributing](CONTRIBUTING.md)

Licensed under the [MIT License](LICENSE).
