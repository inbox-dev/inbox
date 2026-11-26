# Inbox Plugin Contract v1

Inbox keeps its core watcher minimal and separates extensions by layer:

- **Harnesses (`internal/executor/`)**: CLI agent adapters (`codex`, `agy`, `grok`, `pi`).
- **Channels (`internal/channel/`)**: Inbound/outbound transport integrations.
- **Clients (`clients/`)**: Visual adapters speaking [Client Protocol v1](client-protocol.md).
- **Plugins (`internal/plugin/`)**: Workspace capability extensions that operate on task semantics, knowledge, schedules, and deterministic local tools.

## What a Plugin Can Contribute

A plugin never mutates watcher-private `.run/` internals. Under **Plugin Contract v1**, a plugin contributes at most four bounded primitives:

1. **Manifest & Config**: Declares `id`, `version`, `reads`/`writes` path scope, and optional `enabled`/`maintenance` settings in `settings/config.json`.
2. **Prompt Hook**: Appends concise instructions at task dispatch time while enabled; disabling immediately removes the fragment without mutating base contracts.
3. **Actions**: Submits ordinary tasks through the core intake queue (for example `recall` or `update`).
4. **Deterministic Tools & Schedules**: Runs local zero-token CLI commands via `inbox plugin <id> <tool> [args...]` and installs optional Markdown schedule templates when maintenance is enabled.

## Official Bundled Plugin Policy

To prevent maintenance sprawl, official bundled plugins in `internal/plugins/` must satisfy four criteria:

1. **Universal value**: Useful across workflows with zero company- or user-specific hardcoding.
2. **Zero external runtime**: Implemented in pure Go standard library (shipped inside the single static `inbox` binary, no Python/Node runtime requirement).
3. **Fully opt-in & reversible**: Can be disabled cleanly without leaving stray prompts or deleting user data.
4. **Small official surface**: Only a tiny number of flagship plugins belong in core.

### Built-in Flagship Plugin: Dreaming (`dreaming`)

**Dreaming** (`internal/plugins/dreaming/`, legacy alias `knowledge`) consolidates completed tasks into `projects/<project>/knowledge/` and audits `projects/<project>/artifacts/`:

```sh
inbox plugin enable dreaming
inbox plugin maintenance on dreaming

# Deterministic local tools (zero LLM tokens, pure Go)
inbox plugin dreaming status
inbox plugin dreaming collect --require-clean --out /path/to/batch.json
inbox plugin dreaming audit-artifacts --out-json audit.json --out-md checklist.md
inbox plugin dreaming archive-artifacts --groups A,D --dry-run
inbox plugin dreaming validate
inbox plugin dreaming commit --batch-json /path/to/batch.json --message "Dreaming consolidation"
inbox plugin dreaming prompts consolidate-topic

# Task-submitting shortcuts
inbox plugin recall "Why did we choose Unix sockets?"
inbox plugin update
```

Existing workspaces using `"plugins": { "knowledge": { ... } }` continue to work automatically via the registered `knowledge` alias.

## Workspace-Local External Plugins

For personal or team-specific workflows that do not belong in the official repository, place a declarative plugin directory at `<workspace>/plugins/<id>/plugin.json`:

```json
{
  "id": "release-notes",
  "version": "1.0.0",
  "name": "Release Notes",
  "description": "Summarize weekly release changes.",
  "reads": ["tasks"],
  "writes": ["projects/*/artifacts"],
  "prompt_file": "prompt.md",
  "schedules": ["weekly.md"],
  "tools": {
    "check": "scripts/check.sh"
  },
  "actions": {
    "draft": {
      "title": "Draft release notes",
      "body": "Summarize completed work for {{query}}."
    }
  }
}
```

- All relative paths in `plugin.json` are strictly confined to `<workspace>/plugins/<id>/`.
- External tools receive `INBOX_WORKSPACE` and `INBOX_PLUGIN_DIR` and should interact with workspace state through `inbox api`.
- Pure Markdown/prompt plugins require zero code at all.
