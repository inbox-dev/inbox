# Inbox Architecture

Inbox is a lightweight, text-driven background watcher paired with a versioned Client Interface (`v1`) and a bounded Plugin Contract (`v1`).

## Repository Layout

```text
cmd/inbox/                  Single-binary Go CLI entrypoint, split by subcommand
  main.go                   CLI router, run, status, service
  cmd_init.go               Workspace initialization
  cmd_config.go             Config get/set/show/check/edit
  cmd_doctor.go             Environment, workspace health, and version alignment checks
  doctor_compat.go          Pure read-only full-workspace compatibility scan (`doctor --compat`)
  e2e_test.go               Compiled-binary black-box end-to-end test suite
  cmd_task.go               submit / reply / close / show / list / projects / archive / search
  cmd_subtask.go, cmd_subtask_wait.go Explicit subtask orchestration (spawn / wait / list)
  cmd_plugin.go             Plugin lifecycle, actions, and deterministic tool dispatch
  api.go                    Offline `inbox api` Client Interface v1 subcommands
internal/
  arch_test.go              AST architecture & ratchet guardrails (zero external deps)
  workspace/                Portable on-disk Markdown format, frontmatter, status model, reply queue, subtasks index, search, views
  runner/                   Focused orchestration modules:
    daemon.go               Watcher main loop, single-instance lock, hot reload, graceful drain
    intake.go               new.md / .inbox/queue/ intake, compose template sync, task creation
    lifecycle.go            Per-task state machine, subtask cascading stop/close
    reply_commands.go       Reply command parser, round-objective rendering, non-interrupting `next:` reply queue & continuation
    model_sync.go           Runtime engine/model/effort reconciliation
    dispatch.go, dispatch_io.go Harness spawning, durable stream IO & session lifecycle
    prompt.go               Task prompt assembly & contract injection
    harness_protocol.go     Static AGENTS.md sync and SessionStart / Stop / PreToolUse hooks
    stream.go, stream_tail.go JSONL stream draining, tail offset persistence, secret redaction
    process_recovery.go     Hot-reload live executor adoption
    handoff.go, handoff_exit.go Atomic .run/next-receipt.md acceptance & exit transitions
    receipt.go              Canonical receipt writer, session block & queued-round archival
    codex_metrics.go        Codex rollout quota & context-window metrics reader
    chat_log.go             Newest-first conversation log formatting
    stale_views.go          Orphaned view-file reply recovery
    progress_log.go         Progress log writing & executor progress event dispatch
    attachments.go          Safe relative attachment copying & cleanup
    retention.go            Scratch & closed-task stream retention sweeps
    schedules.go, cron.go   Markdown schedule matching & dispatch
    classification.go       Automatic project classification
    peer.go, agy.go         Bounded peer messaging & agy lifecycle resilience
  api/                      Client Interface v1 split by resource (tasks, replies, attachments, links, server, client, events)
  capabilities/             Native Skills/MCP sync split by responsibility (sync, registry, backup, codex, json_engines, publication)
  executor/                 Pluggable CLI harnesses (codex, agy, grok, pi — commands, capabilities, classifiers, progress & quota parsers)
  channel/                  Inbound channel & notifier interfaces
  plugin/                   Plugin Contract v1 (CapabilityPlugin, ToolPlugin, AliasProvider, workspace plugin.json loader)
  plugins/
    registry.go             Bundled + workspace plugin registry
    dreaming/               Official bundled Dreaming plugin in pure Go (collector, validator, auditor, commit, embedded prompts)
  settings/                 Workspace configuration validation and feedback
  lock/, service/           Kernel single-instance lock and launchd/systemd/Task Scheduler integration
clients/                    Modern pnpm + TypeScript (strict ESM) + tsdown + Vitest + Biome workspace
  sdk/                      Zero-runtime-dependency TypeScript SDK & shared Client Interface v1 types
  vscode/                   Zero-patch VS Code extension (`inbox-dev.inbox`)
  obsidian/                 Obsidian desktop adapter (split into helpers, views, modal, main)
docs/
  design/                   Design notes & trade-offs (`README.md`, `why-files.md`, ...)
  architecture.md           System overview and invariants
  client-protocol.md        Client Interface v1 specification
  plugins.md                Plugin Contract v1 & Dreaming guide
  homebrew-tap.md           Homebrew tap setup and release automation guide
```

## On-Disk Format (Dual-View Workspace, Zero-Plugin Baseline)

```text
new.md                      # Drop a plain Markdown request and save (no project required)
action/                     # [A] Work View: needs-you, your-todo, and faulted tasks (error-*)
doing/                      # [D] Work View: running tasks (sorts before done/)
done/                       # [D] Work View: finished tasks awaiting acceptance (review)
later/                      # [L] Work View: deferred tasks (auto-hidden when empty)
projects/                   # [P] Review / Governance View (vertical project hubs)
  INDEX.md                  #     Cross-project overview + recent 30 archived tasks
  <project>/
    INDEX.md                #     Active tasks, asset links, and archive timeline
    archive/YYYY-MM/        #     Human-readable symlinks to closed task receipts
    artifacts/              #     Long-term project deliverables
    knowledge/              #     Dreaming consolidated project knowledge
settings/                   # [S] Workspace settings, contract, skills, schedules
  config.json               #     Workspace settings (defaults to native_config_mode: "inherit")
  contract.md               #     Agent handoff contract
  policy.md                 #     Optional personal preferences
  schedules/                #     Recurring Markdown schedules
plugins/<id>/               # Optional workspace-local external plugins (plugin.json)
.inbox/                     # Hidden internal store (never clutters workspace root)
  queue/                    #     Atomic intake queue for API / CLI / adapters
  tasks/<id>/               #     Canonical immutable task directories
    request.md              #       Original request
    receipt.md              #       Current status (frontmatter), conclusion, artifacts, reply section
    replies.md              #       Append-only reply history
    attachments/            #       Task attachments referenced via relative Markdown links
    scratch/                #       Temporary artifacts (cleaned after retention window)
    .run/                   #       Watcher-private runtime state (session.json, reply-inbox, progress.log)
  state/
    watcher.lock            #     Kernel-backed single-watcher lock
    api.json                #     Live Client Interface v1 endpoint discovery file
    api.sock                #     Unix domain socket (macOS/Linux)
    config-status.json      #     Watcher validation feedback
    dreaming-state.json     #     Dreaming incremental digest ledger (when enabled)
```

## Core Invariants

1. **Stable task identity**: A canonical task directory (`.inbox/tasks/<id>/`) never moves when its status or project changes. `receipt.md` frontmatter is the source of truth; both the Work View and `projects/` Review View are pure derived projections.
2. **Editor-agnostic Markdown**: Receipts only contain standard relative paths and `file:///` or `https://` URIs. Visual clients interpret links natively via Client Interface v1 (`POST /v1/links/resolve`).
3. **Atomic handoff & safe concurrency**: Agents write `.run/next-receipt.md`; the watcher atomically publishes it to `receipt.md` while preserving user replies. Clients submit replies through `POST /v1/tasks/{id}/replies` with `expected_version` CAS or `inbox api reply`, avoiding file-overwrite conflicts.
4. **No unsolicited global side effects**: `native_config_mode` defaults to `"inherit"` so Inbox does not rewrite global agent CLI configurations unless explicitly set to `"managed"`. Unattended execution is opt-in.
5. **Single static Go binary**: `go.mod` has zero external dependencies (`CGO_ENABLED=0` cross-compilable across macOS, Linux, Windows). Visual clients under `clients/` are strictly optional thin TypeScript adapters.
