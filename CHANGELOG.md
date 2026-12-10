# Changelog

All notable changes to Inbox are documented in this file.

## v0.1.2

### Highlights
- **One-command upgrades (`inbox update`)**: Checks GitHub Releases, prints release notes directly in your terminal, upgrades automatically via Homebrew (`brew upgrade`) or SHA-256-verified binary replacement, syncs already-installed VS Code / Obsidian plugins, and refreshes any running `inbox service`.
- **Check-only mode**: Run `inbox update --check` (or `--notes`) to preview release notes before upgrading.

### Upgrade Notes
- Existing Homebrew users can upgrade with `brew upgrade inbox-dev/tap/inbox` once; future upgrades can simply run `inbox update`.

## v0.1.1

### Highlights
- **`agy` quota for default models**: Workspaces using `agy` without a pinned `model` now display all available quota groups in receipt session summaries.
- **Editor plugin setup during `inbox init`**: Interactive `inbox init` (and `--client vscode|obsidian|none`) can now install the VS Code / Cursor extension or Obsidian plugin automatically from GitHub Releases.

## v0.1.0

### Highlights
- First public open-source release with signed & notarized macOS binaries, Homebrew tap (`inbox-dev/tap/inbox`), VS Code / Cursor extension, Obsidian plugin (`inbox-dev/inbox-obsidian`), and TypeScript SDK.
