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

Write a task in Markdown and save. Inbox runs your local AI CLI (`codex`, `agy`, `grok`, or `pi`) in the background, writes the result back to the same file, and archives it by project when you're done.

<p align="center">
  <img src="assets/inbox-flow.svg" alt="Inbox flow: new.md to doing/ to action/ or done/ to projects/ via close, with a ## Reply loop back to doing/" width="880">
</p>

## Install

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

Requires at least one supported CLI installed and signed in. Upgrade later with `inbox update`.

## Quick Start

```sh
inbox init
inbox run
```

Open `~/inbox` in any editor: write a request in `new.md` and save. Finished tasks land in `done/`. Follow up under `## Reply` and save, or write `close` to archive.

Or drive it from the terminal:

```sh
TASK=$(inbox submit "Summarize this repository")
inbox list
inbox reply "$TASK" "Turn that into 3 bullets"
inbox close "$TASK"
```

Run `inbox --help` for the rest (`doctor`, `projects`, `search`, `service`, `update`, `api`).

## Workspace

```text
~/inbox/
├── new.md       # Write a request and save
├── action/      # Needs your input or failed
├── doing/       # Running in the background
├── done/        # Finished, ready for review
├── later/       # Deferred (hidden when empty)
├── projects/    # Archived tasks, artifacts, and knowledge
├── settings/    # config.json, contract.md, schedules
└── .inbox/      # Internal task store and daemon state
```

Task files in `action/`, `doing/`, `done/`, `later/`, and `projects/*/archive/` are hardlinks to `.inbox/tasks/<id>/receipt.md`, so any editor or CLI works directly on the same files.

## Harnesses

| Harness | CLI | Status |
|---|---|---|
| **Codex** | `codex` | Ready |
| **Antigravity** | `agy` | Ready |
| **Grok Build** | `grok` | Ready |
| **Pi** | `pi` | Ready |
| **Claude Code** | `claude` | Not planned — Anthropic banned my account, so we've mutually agreed not to support each other |

## Editor Clients

Optional companions for split layout, `.inbox/` log preview, and attachment paste (not required; prebuilt assets are also on [GitHub Releases](https://github.com/inbox-dev/inbox/releases)):

```sh
inbox client install vscode    # VS Code / Cursor
inbox client install obsidian  # Obsidian (or BRAT: inbox-dev/inbox-obsidian)
```

Custom clients can build on [`clients/sdk/`](clients/sdk/).

## License

Built by [Novice (@Nov1c444)](https://github.com/Nov1c444) · [Issues](https://github.com/inbox-dev/inbox/issues) · [Discussions](https://github.com/inbox-dev/inbox/discussions) · [Contributing](CONTRIBUTING.md)

[MIT](LICENSE)
