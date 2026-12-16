# Inbox Agent Rules

Go stdlib watcher (`cmd/inbox/`, `internal/`) + optional TypeScript clients (`clients/`).

- Develop in an isolated worktree (never edit `main`).
- Keep `session.json`, `receipt.md`, `chat.md`, and `config.json` backward-compatible; no destructive in-place migrations.
- Subprocess tests that loop/wait must use a `<= 30s` timeout and `t.Cleanup`.
- Run `gofmt -l cmd internal`, `go vet ./...`, `golangci-lint run ./...`, and `go test -count=1 ./...` (`internal/arch_test.go` enforces architecture ratchets); run `pnpm --dir clients check` for client changes.
- Update local macOS daemon and installed VS Code/Obsidian clients via `sh scripts/deploy-local.sh --workspace <workspace>` after `main` matches `origin/main` and CI is green (never raw `go build`). Daily work stays on `main` via `deploy-local.sh`; do not proactively suggest or merge `Release Please` PRs unless the user explicitly asks to cut a release.
- Request design review before changing on-disk layout, adding top-level modules, or rewriting >300 production lines.
