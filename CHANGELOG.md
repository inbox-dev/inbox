# Changelog

All notable changes to Inbox are documented in this file.

## [0.1.6](https://github.com/inbox-dev/inbox/compare/v0.1.5...v0.1.6) (2026-12-16)


### Features

* **deploy,doctor:** auto-sync local clients in deploy-local.sh and downgrade release lag to info ([#43](https://github.com/inbox-dev/inbox/issues/43)) ([265f1f4](https://github.com/inbox-dev/inbox/commit/265f1f441f386b23f3d97581474083704a65327a))
* **runner:** sort receipt subtasks and artifacts newest-first and fold beyond 6 ([#46](https://github.com/inbox-dev/inbox/issues/46)) ([16acfdb](https://github.com/inbox-dev/inbox/commit/16acfdbfd56929ce8e1426c595a34eb2ac35966a))
* **sounds:** bundle default notification sounds on workspace init ([#47](https://github.com/inbox-dev/inbox/issues/47)) ([2a5a557](https://github.com/inbox-dev/inbox/commit/2a5a557755b77f286f862b71020daa3d2d4a4764))

## [0.1.5](https://github.com/inbox-dev/inbox/compare/v0.1.4...v0.1.5) (2026-12-16)


### Features

* **runner,executor:** bind session-written project artifacts and exclude scratch from receipts ([#42](https://github.com/inbox-dev/inbox/issues/42)) ([5d021a4](https://github.com/inbox-dev/inbox/commit/5d021a468c20a5bc14f0413a65e6ae5c7c174915))
* **runner,workspace:** add keep trigger-ideas memory with pre-start recall ([#39](https://github.com/inbox-dev/inbox/issues/39)) ([2df2926](https://github.com/inbox-dev/inbox/commit/2df292636b155704005fdc1d7eb4ec492aea12a3))
* **vscode,runner,sdk:** keyboard-first hub, task-bound split guard, external binary open, and English-only commands ([#41](https://github.com/inbox-dev/inbox/issues/41)) ([6b83950](https://github.com/inbox-dev/inbox/commit/6b839508aa9cb9bfbbc9f67ab4fb6b74ad0f18d2))

## [0.1.4](https://github.com/inbox-dev/inbox/compare/v0.1.3...v0.1.4) (2026-12-15)


### Features

* **runner,templates:** extract receipts from final replies and minimize harness injection ([#31](https://github.com/inbox-dev/inbox/issues/31)) ([b0e9044](https://github.com/inbox-dev/inbox/commit/b0e9044d0c9b52b39058a3bd36b41e56805199ec))


### Bug Fixes

* **runner,subtask,agy:** auto-archive completed subtasks and raise classifier timeouts ([#37](https://github.com/inbox-dev/inbox/issues/37)) ([e445f0c](https://github.com/inbox-dev/inbox/commit/e445f0c8ea5c3f92c3797d0be9c02c3d55a5a853))

## [0.1.3](https://github.com/inbox-dev/inbox/compare/v0.1.2...v0.1.3) (2026-12-11)


### Features

* **release,cli:** add Release Please automation, client publish chaining, and version drift checks ([#23](https://github.com/inbox-dev/inbox/issues/23)) ([2596310](https://github.com/inbox-dev/inbox/commit/25963106c237d394cb01f0eaef9a705c7e4c4cfe))


### Bug Fixes

* **clients,docs:** modernize Obsidian APIs, refine metadata, and remove stale site link ([#24](https://github.com/inbox-dev/inbox/issues/24)) ([3233754](https://github.com/inbox-dev/inbox/commit/323375428283948617b71383987b0ac6cc09fe60))
* **runner,settings:** add rich L2 project context and receipt frontmatter project visibility/switching ([#22](https://github.com/inbox-dev/inbox/issues/22)) ([c464945](https://github.com/inbox-dev/inbox/commit/c464945ceec34276f54f013b71dcf05f1ec536dc))
* **runner:** always use LLM slug naming for compose and anonymous intake ([#21](https://github.com/inbox-dev/inbox/issues/21)) ([dbf0753](https://github.com/inbox-dev/inbox/commit/dbf075361dc0b0e3b6dd97ef941363f5ea92dea9))
* **runner:** fix CJK/compact L1 project routing, 15s L2 timeout, and late project backfill ([#20](https://github.com/inbox-dev/inbox/issues/20)) ([2a13356](https://github.com/inbox-dev/inbox/commit/2a133564b5d46504da759744f656bf2171304124))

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
