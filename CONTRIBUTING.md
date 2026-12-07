# Contributing to Inbox

Thanks for your interest in contributing to Inbox! Whether you are reporting a bug, proposing an idea, adding a harness adapter, or tightening documentation, pull requests and issues are welcome.

## Design Boundaries

Before opening a large PR, please review [`internal/arch_test.go`](internal/arch_test.go) and keep these core invariants in mind:

1. **Zero external Go dependencies**: `cmd/inbox/` and `internal/` use the Go standard library only (`go.mod` stays dependency-free).
2. **Plain-text first**: Every core workflow must work via pure CLI or any text editor without requiring plugins. Core never emits editor-specific URI schemes (such as `vscode://`) or modifies editor app bundles.
3. **Thin clients over Client Interface v1**: Visual adapters under `clients/` (`sdk`, `vscode`, `obsidian`) talk to the watcher via `internal/api/types.go` / `clients/sdk/src/types.ts` and stay strictly decoupled from core Go packages.

## Local Development

### Prerequisites

- **Go 1.26+** (for the core watcher & CLI)
- **Node.js 22+** and **pnpm 10+** (only if touching `clients/`)

### Running Checks

```sh
# Core Go checks (matches CI)
gofmt -l cmd internal
go vet ./...
GOOS=windows GOARCH=amd64 go vet ./...
GOOS=darwin GOARCH=arm64 go vet ./...
go test ./...
go build ./cmd/inbox

# Optional clients checks
pnpm --dir clients install --frozen-lockfile
pnpm --dir clients check
```

## Pull Request Workflow

1. Check [Issues](https://github.com/inbox-dev/inbox/issues) or [Discussions](https://github.com/inbox-dev/inbox/discussions) before starting major features so we can align on scope early.
2. Fork the repository and create a focused branch from `main`.
3. Follow Conventional Commit style for PR titles (e.g. `feat(cli): ...`, `fix(api): ...`, `docs(readme): ...`). Pull requests are merged with **Squash Merge** so `main` stays linear and automated release notes stay clean.
4. Reference related issues with `Closes #<id>` when applicable.

## Adding a New Harness

Harnesses live under `internal/executor/` and implement non-interactive execution plus session resume. If you want to propose or contribute a new harness, open a [New Harness Request](https://github.com/inbox-dev/inbox/issues/new?template=harness_request.yml) first with the CLI's headless and resume flags.
