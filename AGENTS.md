# Repo Agent Rules

## Architecture Boundaries

- **Core watcher (`cmd/inbox/`, `internal/`)**: Pure Go standard library (`go.mod` stays zero external dependencies). Never emit editor-specific URI schemes (such as `vscode://`) or touch editor application bundles.
- **Client Interface v1 (`internal/api/`, `docs/client-protocol.md`)**: All visual clients and external integrations talk to the watcher via Client Interface v1 (`.inbox/state/api.json` local IPC HTTP+SSE or `inbox api` JSON subcommands), keeping plain-text `new.md`/`receipt.md` editing functional with zero plugins.
- **Clients (`clients/`)**: Thin, optional adapters (`clients/sdk/`, `clients/vscode/`, `clients/obsidian/`). Keep client code strictly separated from core Go packages.

## Local macOS Build & Deploy

- When updating a local macOS Inbox daemon binary (`<workspace>/.inbox/state/bin/inbox`), use `sh scripts/deploy-local.sh --workspace <workspace>` instead of running a raw `go build -o .../.inbox/state/bin/inbox`.
- Reason: macOS TCC binds file/folder/automation permissions to the binary's code-signing identity. A raw `go build` produces an ad-hoc signature, which invalidates granted permissions on every release.
- `scripts/deploy-local.sh` builds with `-trimpath`, auto-detects the local `Developer ID Application` certificate, preserves the existing binary's `Identifier`, signs with `--options runtime`, verifies via `codesign --verify --strict`, atomically replaces `.inbox/state/bin/inbox`, and hot-reloads `local.inbox`.
