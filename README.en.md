<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/inbox-logo-dark.svg">
  <source media="(prefers-color-scheme: light)" srcset="assets/inbox-logo.svg">
  <img src="assets/inbox-logo.svg" alt="Inbox" width="84">
</picture>

# Inbox

[中文](README.md) · [Brand Assets](assets/README.md) · [Why Files?](docs/why-files.md)

**Maildir for AI Agents — a lightweight, file-driven background watcher for local AI CLIs.**

<!-- 15-second demo GIF slot: record to assets/demo.gif and uncomment below
<p align="center">
  <img src="assets/demo.gif" alt="Inbox 15-second demo: init, submit, receipt, reply, archive" width="760">
</p>
-->

> **Project status (`v0.1` dogfooded open source)**
> Inbox is an actively dogfooded `v0.1` release built for daily personal use. **Works out of the box with pure CLI or any text editor — zero plugins required.**
> Currently supports **`codex`**, **`agy`**, **`grok`**, and **`pi`** (**Claude Code support is planned next**).

## 30-Second Quick Start

Prerequisite: install and sign in to at least one supported AI CLI (`codex`, `agy`, `grok`, or `pi`).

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

Requires Go 1.26+:

```sh
git clone https://github.com/inbox-dev/inbox.git && cd inbox
sh install.sh --from-source
```

The default workspace is `~/inbox`. Override it anytime via `INBOX_HOME=/path/to/ws` or `inbox --workspace /path/to/ws <cmd>`.

</details>

## Pure CLI & Plain-File Workflow

`inbox init` automatically detects your installed AI CLI; hit Enter through the prompts to initialize `~/inbox` with an interactive `welcome` task:

1. **Check environment**: `inbox doctor`
2. **Start watcher**: `inbox run` (or `inbox run --once` for a single pass; `inbox service install` for a background service)
3. **Submit a task**: run `inbox submit "Summarize this repository"` or write and save `~/inbox/new.md`
4. **Inspect, reply, and close**:
   ```sh
   inbox list                      # active tasks
   inbox show <TASK_ID>            # read the latest receipt in your terminal
   inbox reply <TASK_ID> "Continue with option A"
   inbox close <TASK_ID>           # close and archive by project
   ```
   Or open any receipt in your favorite editor (on macOS/Linux via `action/`, `doing/`, `done/`; on Windows without symlinks or admin privileges via `inbox list`, `inbox show`, or `projects/INDEX.md`), write under `## Your reply`, and save.
5. **Browse history**: `inbox projects` · `inbox archive` · `inbox search <keywords>`

## Core Principles

1. **Dual-view workspace over a hidden store**: Canonical tasks, queues, and state stay inside `.inbox/`. Top-level folders sort naturally (**`action` → `doing` → `done` → `later`** when non-empty) above a project-grouped **Review View** (`projects/<project>/{INDEX.md, archive/, artifacts/, knowledge/}`).
2. **Zero-friction capture, automatic project governance**: Submit requests without choosing a project up front; closed tasks automatically project into `projects/<project>/archive/YYYY-MM/` and refresh `INDEX.md`.
3. **Single static Go binary**: Zero external Go dependencies and zero Node.js runtime requirement on macOS, Linux, and Windows (`amd64` / `arm64`).
4. **Thin pluggable clients**: Works completely standalone; optionally connect VS Code, Obsidian, Web UIs, or custom tools over [Client Interface v1](docs/client-protocol.md) (local Unix Socket or Bearer-authenticated `127.0.0.1` HTTP+SSE + `inbox api` JSON).

## Docs & Clients

- Design philosophy: [docs/why-files.md](docs/why-files.md)
- System architecture: [docs/architecture.md](docs/architecture.md)
- Client Interface v1: [docs/client-protocol.md](docs/client-protocol.md)
- Plugins & built-in Dreaming: [docs/plugins.md](docs/plugins.md)
- Homebrew Tap setup: [docs/homebrew-tap.md](docs/homebrew-tap.md)
- Optional visual clients (VS Code / Obsidian / TS SDK): [clients/README.md](clients/README.md)

## Development

```sh
go test ./...
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## License

[MIT](LICENSE)
