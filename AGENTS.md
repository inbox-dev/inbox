# Repo Agent Rules

## Architecture Boundaries

- **Core watcher (`cmd/inbox/`, `internal/`)**: Pure Go standard library (`go.mod` stays zero external dependencies). Never emit editor-specific URI schemes (such as `vscode://`) or touch editor application bundles.
- **Client Interface v1 (`internal/api/`, `docs/client-protocol.md`)**: All visual clients and external integrations talk to the watcher via Client Interface v1 (`.inbox/state/api.json` local IPC HTTP+SSE or `inbox api` JSON subcommands), keeping plain-text `new.md`/`receipt.md` editing functional with zero plugins.
- **Clients (`clients/`)**: Thin, optional adapters (`clients/sdk/`, `clients/vscode/`, `clients/obsidian/`). Keep client code strictly separated from core Go packages.

## Anti-"Patch-on-Patch" Engineering Rules

These invariants are mechanically enforced by `internal/arch_test.go` (run on every `go test ./...`) and `.golangci.yml` (run in CI and `.githooks/pre-push`):

1. **Rule of Two & Executor Encapsulation**: Never add new `engine == "agy"|"codex"|"grok"|"pi"` branches in `internal/runner/`, `cmd/inbox/`, `internal/settings/`, `internal/workspace/`, or `internal/api/`. Move engine-specific behavior behind `internal/executor/`. Existing legacy branches are locked in a self-tightening ratchet (`TestArchNoNewEngineBranchesInCore`) and may only shrink.
2. **Single Source of Truth**: Never duplicate status whitelists, reply command synonyms, model resolution, session reset logic, or `receipt.md` writes. Reuse `workspace.Is*Status`, `parseReplyCommand`, `cfg.ResolveTaskModel`, `meta.ResetSession`, and the canonical receipt writers (`TestArchSingleTruthStatusAndReceiptWriters`).
3. **Delete-with-Replace (No Zombie Code)**: When replacing a mechanism, delete the replaced functions, unused struct fields/interfaces, and obsolete tests in the same commit. Unexported helpers with 0 production references and unused `executor` interfaces fail `TestArchNoDeadTestOnlyInternalCode`.
4. **Size & Nesting Ratchets**: Keep new non-test Go files `<= 350` lines, new functions `<= 80` lines, and control-flow nesting depth `<= 4`. Legacy oversized files/functions are locked at their current ceilings (`TestArchFileAndFunctionSizeRatchet`, `TestArchBranchNestingRatchet`); extract focused helpers instead of stacking conditions onto existing functions.
5. **No Personal or Vendor Preview Hardcodes in OSS Core**: Never hardcode private/preview model IDs (e.g., `gemini-4-*`, `gpt-6*`) or personal default engines in non-test source (`TestArchNoVendorPreviewModelsInSource`). Users configure models in `settings/config.json`.
6. **API / SDK / Docs Parity**: Any field added to or modified in `internal/api/types.go` must be updated in `clients/sdk/src/types.ts` and `docs/client-protocol.md` in the same commit (`TestArchAPITypesMatchTypeScriptSDK`).
7. **Design Before Large Changes**: Changes altering on-disk layout, UI/interaction paradigms, adding top-level modules, or modifying > 300 lines of production code must be reviewed as a brief design/trade-off proposal before landing on `main` (never hot-deploy experimental changes onto `main` and revert them hours later).
8. **Leak-Free Subprocess Tests**: Every test helper binary or subprocess that loops or waits on a gate must install a bounded hard self-destruct timeout (`<= 30s`) and register `t.Cleanup` before blocking.
9. **Backward-Compatible Storage**: Changes reading `session.json`, `receipt.md`, `chat.md`, or `config.json` must remain backward-compatible with existing historical tasks and never perform destructive in-place migrations so rolling back to `inbox.prev` stays safe.

## Unified Development, Test & Release Lifecycle

Keep the running local daemon, local `main`, and GitHub `origin/main` permanently identical:

1. **Develop in an isolated worktree**: Never edit directly on `main`.
2. **Enable local pre-push hook once per clone**: `git config core.hooksPath .githooks`.
3. **Run the 3-layer verification gate**:
   - **Layer 1 (static + architecture ratchets, also enforced by `.githooks/pre-push`)**:
     ```sh
     gofmt -l cmd internal
     go vet ./...
     GOOS=windows GOARCH=amd64 go vet ./...
     GOOS=darwin GOARCH=arm64 go vet ./...
     golangci-lint run ./...
     pnpm --dir clients check
     sh -n scripts/*.sh install.sh .githooks/pre-push
     ```
   - **Layer 2 (unit + race + black-box E2E + read-only real-workspace compatibility scan)**:
     ```sh
     go test -count=1 ./...
     go test -race -count=1 ./internal/workspace/... ./internal/executor/... ./internal/settings/... ./internal/api/... ./internal/runner/...
     go run ./cmd/inbox --workspace <workspace> doctor --compat --repo .
     ```
   - **Layer 3 (live CLI contract smoke test — required whenever modifying `internal/executor/` or telemetry/quota parsers, skipped in CI)**:
     ```sh
     go test -v -tags=live ./internal/executor/...
     ```
4. **Ship strictly in one order**:
   - Fast-forward/merge into `main` → `git push origin main` → wait for GitHub Actions `Quality Check` to turn green → deploy locally via `sh scripts/deploy-local.sh --workspace <workspace>`.
   - Routine bug fixes and clearly scoped approved changes may complete the full `merge -> push -> CI green -> deploy-local.sh` pipeline once all checks pass; UI/structural changes still require design confirmation before merging to `main`.

## Local macOS Build & Deploy

- Always update a local macOS Inbox daemon binary (`<workspace>/.inbox/state/bin/inbox`) via `sh scripts/deploy-local.sh --workspace <workspace>` instead of a raw `go build -o .../.inbox/state/bin/inbox` (raw builds produce ad-hoc signatures and invalidate macOS TCC permissions).
- `scripts/deploy-local.sh` enforces:
  1. Clean `main` checkout **matching `origin/main`** (`ahead=0, behind=0`).
  2. Pre-deploy `go vet ./...` and `go test -count=1 ./internal` (AST architecture gates).
  3. Build with `-trimpath`, sign with the local `Developer ID Application` certificate preserving `Identifier`, verify via `codesign --verify --strict`.
  4. Pure read-only `doctor --compat` pre-flight check of the candidate binary against `<workspace>` before replacing the live daemon.
  5. Single-slot previous binary backup (`inbox.prev`, ~14 MB fixed cap), atomic swap, seamless `local.inbox` hot-reload, and post-deploy alignment report (binary vs `main` vs `origin/main` vs VS Code extension).
- Pass `--allow-dirty`, `--allow-unpushed`, or `--skip-checks` only for explicit emergency/local debugging, never for routine releases.
