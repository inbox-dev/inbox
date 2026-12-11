<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
    <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
    <img src="assets/inbox-logo.svg" alt="Inbox" width="84">
  </picture>
</p>

<h1 align="center">Inbox</h1>

<p align="center">
  <a href="https://cr.yp.to/proto/maildir.html">Maildir</a> for local AI coding agents.
</p>

<p align="center">
  <a href="https://github.com/inbox-dev/inbox/actions/workflows/check.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/inbox-dev/inbox/check.yml?branch=main&style=flat-square&label=CI"></a>
  <a href="https://github.com/inbox-dev/inbox/releases"><img alt="Release" src="https://img.shields.io/github/v/release/inbox-dev/inbox?style=flat-square&label=release&color=2563EB"></a>
  <a href="LICENSE"><img alt="License: MIT" src="https://img.shields.io/badge/license-MIT-111827?style=flat-square"></a>
</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README.zh.md">简体中文</a>
</p>

Write a task in a Markdown file and save. Inbox runs your local AI CLI (`codex`, `agy`, `grok`, or `pi`) in the background, writes the result back to the same file, and archives it by project when you're done.

Single Go binary, no external dependencies, works with any text editor or plain CLI.

## Installation

```sh
# macOS / Linux (Homebrew)
brew install inbox-dev/tap/inbox

# macOS / Linux (install script)
curl -fsSL https://raw.githubusercontent.com/inbox-dev/inbox/main/install.sh | sh

# Windows (PowerShell)
irm https://raw.githubusercontent.com/inbox-dev/inbox/main/install.ps1 | iex
```

<details>
<summary>Build from source (Go 1.26+)</summary>

```sh
git clone https://github.com/inbox-dev/inbox.git && cd inbox
sh install.sh --from-source
```

</details>

> Prerequisite: install and sign in to at least one supported CLI (`codex`, `agy`, `grok`, or `pi`).

### Upgrading

```sh
inbox update --check   # preview latest version & release notes
inbox update           # upgrade CLI (Homebrew or binary), installed plugins & service
```

## Quick Start

Initialize a workspace (default `~/inbox`, override with `INBOX_HOME`) and start the watcher:

```sh
inbox init
inbox config set unattended true
inbox run
```

Then submit tasks either by editing files or from the terminal:

**With any editor** — write a request in `~/inbox/new.md` and save. Finished tasks appear in `~/inbox/done/`. To follow up, write under `## Reply` and save (while a round is running, a direct reply interrupts and continues; prefix with `next:` to queue a follow-up without interrupting). Write `close` to archive.

**With the CLI** — in another terminal (or pass `--once` to `inbox run` instead of keeping it running; run `--once` again after `inbox close` to complete archiving):

```sh
inbox doctor
TASK=$(inbox submit "Summarize this repository")
inbox list
inbox show "$TASK"
inbox reply "$TASK" "Turn that into 3 bullets"
inbox close "$TASK"
inbox projects && inbox search "repository"
```

## Workspace

```text
~/inbox/
├── new.md              # Drop a Markdown request and save
├── action/             # Waiting on your input or failed
├── doing/              # Running in the background
├── done/               # Finished, ready for review
├── later/              # Deferred (hidden when empty)
├── projects/           # Archived tasks, artifacts, and knowledge by project
├── settings/           # config.json, contract.md, schedules
└── .inbox/             # Internal task store and daemon state
```

Task entries under `action/`, `doing/`, `done/`, `later/`, and `projects/*/archive/` are hardlinks to `.inbox/tasks/<id>/receipt.md` (with automatic symlink fallback across volumes), so native file trees work out of the box in VS Code, Obsidian, Neovim, and Windows without Admin or Developer Mode.

## Supported Harnesses

| Harness | CLI | Status | Notes |
|---|---|---|---|
| **Codex** | `codex` | Ready | Session resume, streaming progress, quota snapshots, sandbox control |
| **Antigravity** | `agy` | Ready | Native hooks, session resume, connection retries |
| **Grok Build** | `grok` | Ready | Streaming JSON, session resume, sandbox profiles |
| **Pi** | `pi` | Ready | JSON mode, session resume, thinking effort |
| **Claude Code** | `claude` | Not planned | Anthropic banned my account, so we've mutually agreed not to support each other |

> Harness adapters are decoupled under `internal/harness/` — PRs to add or maintain other local CLIs are welcome.

## Commands

| Command | Description |
|---|---|
| `inbox init` | Detect installed CLIs, set up workspace, create the `welcome` task |
| `inbox doctor` | Check harness binary, project paths, and environment |
| `inbox run [--once]` | Start the watcher (`--once` processes the current queue and exits) |
| `inbox submit [TEXT]` | Queue a task (`--id`, `--project`, `--model`, `--plugin`) |
| `inbox list [--all] [--json]` | List active tasks (`--all` includes archived) |
| `inbox show [--path] ID` | Print a task's current receipt (`--path` prints its path) |
| `inbox reply ID [TEXT]` | Follow up or send a control action (`stop` / `later` / `now` / `close` / `restore`) |
| `inbox close ID` | Close and archive a task |
| `inbox projects [add\|import\|rm]` | Manage registered repos (import from Codex / VS Code / Cursor or scan a folder) & project hubs |
| `inbox archive` / `search` | Browse monthly archives and full-text history |
| `inbox service plan\|install\|uninstall` | Manage background service (`launchd` / `systemd` / Task Scheduler) |
| `inbox api <subcommand>` | JSON commands for Client Interface v1 (`internal/api/types.go`) |

## Editor Clients

Inbox works out of the box with any editor, and ships optional adapters in [`clients/`](clients/) (prebuilt `inbox-vscode.vsix` and `inbox-obsidian.zip` are attached to every [GitHub Release](https://github.com/inbox-dev/inbox/releases)):

- **VS Code / Cursor extension** (`inbox-dev.inbox`) — lightweight native companion: split layout (receipts left, artifacts right), beside-link & `.inbox/` log preview, and paste attachments. Install from a release with `code --install-extension inbox-vscode.vsix` (or `cursor --install-extension inbox-vscode.vsix`).
- **Obsidian plugin** (`inbox-agents`, release repo [`inbox-dev/inbox-obsidian`](https://github.com/inbox-dev/inbox-obsidian)) — identical lightweight native companion for Obsidian (split layout, beside-link & `.inbox/` log preview, and paste attachments). Install via BRAT (`inbox-dev/inbox-obsidian`) or unzip `inbox-obsidian.zip` into `<vault>/.obsidian/plugins/inbox-agents/`.
- **TypeScript SDK** — build custom clients over [`clients/sdk/`](clients/sdk/)

## Documentation

- [Why Files? — Maildir for AI Agents](docs/design/why-files.md)

## Development

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## License

Built by [Novice (@Nov1c444)](https://github.com/Nov1c444) · [Issues](https://github.com/inbox-dev/inbox/issues) · [Discussions](https://github.com/inbox-dev/inbox/discussions) · [Contributing](CONTRIBUTING.md)

[MIT](LICENSE)
