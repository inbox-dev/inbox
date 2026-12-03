# Repo Agent Rules

## Architecture Boundaries

- **Core watcher (`cmd/inbox/`, `internal/`)**: Pure Go standard library (`go.mod` stays zero external dependencies). Never emit editor-specific URI schemes (such as `vscode://`) or touch editor application bundles.
- **Client Interface v1 (`internal/api/`, `docs/client-protocol.md`)**: All visual clients and external integrations talk to the watcher via Client Interface v1 (`.inbox/state/api.json` local IPC HTTP+SSE or `inbox api` JSON subcommands), keeping plain-text `new.md`/`receipt.md` editing functional with zero plugins.
- **Clients (`clients/`)**: Thin, optional adapters (`clients/sdk/`, `clients/vscode/`, `clients/obsidian/`). Keep client code strictly separated from core Go packages.

## Anti-"Patch-on-Patch" Engineering Rules

These invariants are mechanically enforced by `internal/arch_test.go` (run on every `go test ./...`) and `.golangci.yml` (run in CI):

1. **Rule of Two & Executor Encapsulation**: Never add new `engine == "agy"|"codex"|"grok"|"pi"` branches in `internal/runner/`, `cmd/inbox/`, `internal/settings/`, `internal/workspace/`, or `internal/api/`. Move engine-specific behavior behind `internal/executor/`. Existing legacy branches are locked in a self-tightening ratchet (`TestArchNoNewEngineBranchesInCore`) and may only shrink.
2. **Single Source of Truth**: Never duplicate status whitelists, reply command synonyms, model resolution, session reset logic, or `receipt.md` writes. Reuse `workspace.Is*Status`, `parseReplyCommand`, `cfg.ResolveTaskModel`, `meta.ResetSession`, and the canonical receipt writers (`TestArchSingleTruthStatusAndReceiptWriters`).
3. **Delete-with-Replace (No Zombie Code)**: When replacing a mechanism, delete the replaced functions, unused struct fields/interfaces, and obsolete tests in the same commit. Unexported helpers with 0 production references and unused `executor` interfaces fail `TestArchNoDeadTestOnlyInternalCode`.
4. **Size & Nesting Ratchets**: Keep new non-test Go files `<= 350` lines, new functions `<= 80` lines, and control-flow nesting depth `<= 4`. Legacy oversized files/functions are locked at their current ceilings (`TestArchFileAndFunctionSizeRatchet`, `TestArchBranchNestingRatchet`); extract focused helpers instead of stacking conditions onto existing functions.
5. **No Personal or Vendor Preview Hardcodes in OSS Core**: Never hardcode private/preview model IDs (e.g., `gemini-4-*`, `gpt-6*`) or personal default engines in non-test source (`TestArchNoVendorPreviewModelsInSource`). Users configure models in `settings/config.json`.
6. **API / SDK / Docs Parity**: Any field added to or modified in `internal/api/types.go` must be updated in `clients/sdk/src/types.ts` and `docs/client-protocol.md` in the same commit (`TestArchAPITypesMatchTypeScriptSDK`).
7. **Design Before Large Changes**: Changes altering on-disk layout, adding top-level modules, or modifying > 300 lines of production code must be reviewed as a brief design/trade-off proposal before landing on `main` (never hot-deploy experimental changes onto `main` and revert them hours later).
8. **Leak-Free Subprocess Tests**: Every test helper binary or subprocess that loops or waits on a gate must install a bounded hard self-destruct timeout (`<= 30s`) and register `t.Cleanup` before blocking.

## Verification Before Merge or Push

Run the full local quality gate matching `.github/workflows/check.yml`:

```sh
gofmt -l cmd internal
go vet ./...
GOOS=windows GOARCH=amd64 go vet ./...
GOOS=darwin GOARCH=arm64 go vet ./...
go test -count=1 ./...
go test -race -count=1 ./internal/workspace/... ./internal/executor/... ./internal/runner/...
golangci-lint run ./...
pnpm --dir clients check
sh -n scripts/*.sh install.sh
```

## Local macOS Build & Deploy

- Always update a local macOS Inbox daemon binary (`<workspace>/.inbox/state/bin/inbox`) via `sh scripts/deploy-local.sh --workspace <workspace>` instead of a raw `go build -o .../.inbox/state/bin/inbox` (raw builds produce ad-hoc signatures and invalidate macOS TCC permissions).
- `scripts/deploy-local.sh` enforces clean `main` checkout + `go vet ./...` + `go test -count=1 ./internal` (AST architecture gates) before building with `-trimpath`, signing with the local `Developer ID Application` certificate while preserving `Identifier`, verifying via `codesign --verify --strict`, atomically replacing `.inbox/state/bin/inbox`, hot-reloading `local.inbox`, and printing any `local main` vs `origin/main` commit drift.
- Pass `--allow-dirty` or `--skip-checks` only for explicit local debugging, never for routine releases.
