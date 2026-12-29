# Changelog

All notable changes to Inbox are documented in this file.

## [0.1.9](https://github.com/inbox-dev/inbox/compare/v0.1.8...v0.1.9) (2026-12-29)


### Features

* **templates,runner:** sync upgraded output-surface contract to managed AGENTS.md on startup ([#87](https://github.com/inbox-dev/inbox/issues/87)) ([ef2314e](https://github.com/inbox-dev/inbox/commit/ef2314ea303280dd8d7e34c8165a1094f1655129))

## [0.1.8](https://github.com/inbox-dev/inbox/compare/v0.1.7...v0.1.8) (2026-12-24)


### Features

* **workspace,runner,dreaming,clients:** split trigger ideas and standing pins with scope isolation ([#75](https://github.com/inbox-dev/inbox/issues/75)) ([8b5471a](https://github.com/inbox-dev/inbox/commit/8b5471a434e069db0b3199380c70ebf49a707ffd))


### Bug Fixes

* **runner,agy,templates,dreaming:** harden L1 routing, classifier isolation, transient retries, and long-context hints ([#74](https://github.com/inbox-dev/inbox/issues/74)) ([cde7568](https://github.com/inbox-dev/inbox/commit/cde7568a2148250a9078b592afa31746f0bdfbfe))
* **runner,i18n:** keep receipt context window line plain numeric ([#78](https://github.com/inbox-dev/inbox/issues/78)) ([d538112](https://github.com/inbox-dev/inbox/commit/d538112e73a9460163ce192917b72ee53f7667a9))
* **runner:** skip home dir and username tokens in L1 project routing ([#73](https://github.com/inbox-dev/inbox/issues/73)) ([9eeb9df](https://github.com/inbox-dev/inbox/commit/9eeb9df9ef56038bad7294d871cd3adb862299b5))
* **runner:** stop scanning project artifacts directory by mtime on receipt extraction ([#80](https://github.com/inbox-dev/inbox/issues/80)) ([61b0d95](https://github.com/inbox-dev/inbox/commit/61b0d95c6d7bb7aec15f4942adafbabbde74aeab))
* **templates,runner,workspace:** render plain Markdown command tables without details wrapper ([#72](https://github.com/inbox-dev/inbox/issues/72)) ([7328f98](https://github.com/inbox-dev/inbox/commit/7328f98770e70fa1419a4a091636f6cff032a9d8))

## [0.1.7](https://github.com/inbox-dev/inbox/compare/v0.1.6...v0.1.7) (2026-12-23)


### Features

* **models:** add daemon model watch alerts and unified replace CLI ([#67](https://github.com/inbox-dev/inbox/issues/67)) ([110e913](https://github.com/inbox-dev/inbox/commit/110e9131a30902f260c9970e39d8e79de3a10231))


### Performance

* **runner,workspace,remote:** cache unchanged tasks and skip quiescent closed ticks ([#70](https://github.com/inbox-dev/inbox/issues/70)) ([446796b](https://github.com/inbox-dev/inbox/commit/446796bed45dc4197a360fa50e59296693868369))

## [0.1.6](https://github.com/inbox-dev/inbox/compare/v0.1.5...v0.1.6) (2026-12-21)


### Features

* **deploy,doctor:** auto-sync local clients in deploy-local.sh and downgrade release lag to info ([#43](https://github.com/inbox-dev/inbox/issues/43)) ([265f1f4](https://github.com/inbox-dev/inbox/commit/265f1f441f386b23f3d97581474083704a65327a))
* **remote,obsidian:** add pure-Markdown remote sync channel and Obsidian Mobile support ([#50](https://github.com/inbox-dev/inbox/issues/50)) ([aa695b5](https://github.com/inbox-dev/inbox/commit/aa695b5c9fad4f4ef91a9fe56db50628d57dee43))
* **remote,obsidian:** mirror HTML/PDF artifacts and add sandboxed HTML preview view ([#59](https://github.com/inbox-dev/inbox/issues/59)) ([4fcb207](https://github.com/inbox-dev/inbox/commit/4fcb2070fe28c3a5207735aae607f6e5f7e816ac))
* **remote,runner,workspace:** add read-only remote preview server and Obsidian-safe HTML command tables ([#62](https://github.com/inbox-dev/inbox/issues/62)) ([b3ec9bd](https://github.com/inbox-dev/inbox/commit/b3ec9bd02e337b5c2936de70a72adceed4974a2a))
* **runner,agy:** support native slash commands and swarm/goal observability ([#52](https://github.com/inbox-dev/inbox/issues/52)) ([9d2cae2](https://github.com/inbox-dev/inbox/commit/9d2cae2e087aa6510957d53bbe6ed5a96db86fd6))
* **runner,dreaming:** show matched ideas in receipts and maintain ideas in Dreaming ([#51](https://github.com/inbox-dev/inbox/issues/51)) ([6f413a5](https://github.com/inbox-dev/inbox/commit/6f413a5477badd9b61a49a1c0e2981f7b46b540c))
* **runner,settings:** allow capability-only native subagent types (image-generator) ([#53](https://github.com/inbox-dev/inbox/issues/53)) ([d518fde](https://github.com/inbox-dev/inbox/commit/d518fdef3f5172964795ec13bbc5983b5cb62446))
* **runner:** sort receipt subtasks and artifacts newest-first and fold beyond 6 ([#46](https://github.com/inbox-dev/inbox/issues/46)) ([16acfdb](https://github.com/inbox-dev/inbox/commit/16acfdbfd56929ce8e1426c595a34eb2ac35966a))
* **sounds:** bundle default notification sounds on workspace init ([#47](https://github.com/inbox-dev/inbox/issues/47)) ([2a5a557](https://github.com/inbox-dev/inbox/commit/2a5a557755b77f286f862b71020daa3d2d4a4764))
* **templates,runner,workspace:** add available-commands and command form sections ([#54](https://github.com/inbox-dev/inbox/issues/54)) ([d8b1f81](https://github.com/inbox-dev/inbox/commit/d8b1f81ce61fb686554aa6dc8b4527cae9d9ff73))
* **templates,runner,workspace:** move command input to frontmatter and guard /model slash parsing ([#55](https://github.com/inbox-dev/inbox/issues/55)) ([ba9963b](https://github.com/inbox-dev/inbox/commit/ba9963b7d8adaa96e175ee0ce9a1452e22164e06))
* **templates,runner,workspace:** render collapsible dual command tables ([#58](https://github.com/inbox-dev/inbox/issues/58)) ([c25db9d](https://github.com/inbox-dev/inbox/commit/c25db9d3802a9914e6e2dc4479cc756e81642ce2))
* **templates,runner,workspace:** render compact grouped command hints ([#56](https://github.com/inbox-dev/inbox/issues/56)) ([0191d0b](https://github.com/inbox-dev/inbox/commit/0191d0b8710c952d5c060d6c13a3f448dfaaf51e))


### Bug Fixes

* **agy:** preserve last agent_response step over concatenated result.response ([#49](https://github.com/inbox-dev/inbox/issues/49)) ([71cad01](https://github.com/inbox-dev/inbox/commit/71cad01742a296dd2eebd02d1df79fc4d2b74901))
* **i18n,workspace:** point task actions to Reply and drop leading slash in command hints ([#57](https://github.com/inbox-dev/inbox/issues/57)) ([43d3074](https://github.com/inbox-dev/inbox/commit/43d30743bfe7f37a74db9d3e0ea54d3392d7da91))
* **remote,obsidian:** enable showUnsupportedFiles and harden mobile HtmlPreviewView ([#60](https://github.com/inbox-dev/inbox/issues/60)) ([c5bf410](https://github.com/inbox-dev/inbox/commit/c5bf4105cd1ea58b17f4c8d452a0bb630bbf8cad))
* **templates,runner,workspace:** remove blank lines inside HTML &lt;details&gt; command blocks ([#64](https://github.com/inbox-dev/inbox/issues/64)) ([3e58db5](https://github.com/inbox-dev/inbox/commit/3e58db5b1caa53e73a6bf51eb93fc68cf60ea2d2))


### Performance

* **remote:** add gzip compression and ETag 304 caching to preview server ([#63](https://github.com/inbox-dev/inbox/issues/63)) ([543711c](https://github.com/inbox-dev/inbox/commit/543711c7f30ec48d5a6259d3ff297ed1b4727902))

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
