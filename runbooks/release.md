# Release Runbook

Inbox uses **Release Please** with independent component versions so public releases (GitHub Releases, Homebrew tap, `install.sh`, `inbox update`, VS Code/Open VSX, and Obsidian) stay aligned with `main`.

## Components

| Component | Path | Tag Format | Version Files |
|---|---|---|---|
| Go CLI | `.` | `v0.1.x` | `.release-please-manifest.json`, `CHANGELOG.md` |
| VS Code / Cursor extension | `clients/vscode` | `vscode-v1.0.x` | `clients/vscode/package.json`, `clients/vscode/CHANGELOG.md` |
| Obsidian plugin | `clients/obsidian` | `obsidian-v1.0.x` | `clients/obsidian/package.json`, `clients/obsidian/manifest.json`, `clients/obsidian/CHANGELOG.md` (and `versions.json` synced on build) |

## Normal Release Flow

1. Merge PRs to `main` using Conventional Commits (`feat:`, `fix:`, `perf:`, `feat!:`).
2. When ready to cut a release, manually trigger `.github/workflows/release-please.yml` (`Actions → Release Please → Run workflow`, or `gh workflow run release-please.yml`) to open or update the single Release PR (`chore: release main`). Ordinary pushes to `main` do not open Release PRs.
3. Merge the Release PR once its required checks (`go-check`, `clients-check`, `shell-check`) are green.
4. Merging the Release PR updates `.release-please-manifest.json` on `main`, which automatically triggers `release-please.yml` and:
   - creates the git tag and GitHub Release;
   - builds, signs, and notarizes all 6 platform binaries and 4 Homebrew bottles (`.github/workflows/release.yml`);
   - updates `inbox-dev/homebrew-tap` (`Formula/inbox.rb`);
   - invokes `.github/workflows/publish-clients.yml` directly via `workflow_call` to sync `inbox-dev/inbox-obsidian` and (when `VSCE_PAT` / `OVSX_PAT` are configured) Visual Studio Marketplace and Open VSX.

## Required Repository Configuration

Because `main` is protected by `Protect main` (requiring `go-check`, `clients-check`, and `shell-check` on PRs):

- **Recommended (`RELEASE_PLEASE_TOKEN`)**: Add a fine-grained PAT (repository permissions: `Contents: Read and write`, `Pull requests: Read and write`) as repository secret `RELEASE_PLEASE_TOKEN`. PRs created with a PAT automatically trigger `Quality Check` CI and tag pushes automatically trigger `release.yml`.
- **Fallback (`GITHUB_TOKEN`)**: If `RELEASE_PLEASE_TOKEN` is unset, enable **Settings → Actions → General → Allow GitHub Actions to create and approve pull requests**. Note that GitHub does not automatically run `pull_request` workflows on PRs created by `GITHUB_TOKEN` (close and reopen the Release PR once to trigger CI before merging).

## Local Dogfooding vs. Published Releases

- `scripts/deploy-local.sh` injects `main.version` from `git describe` (e.g. `0.1.2-dev.4+c464945`) and runs `inbox doctor --repo` at the end, printing a `[warn] release drift` line whenever `main` is ahead of the latest `v*` tag.
- Keep `deploy-local.sh` for immediate local dogfooding, and merge the Release PR whenever you want public downloads (`brew upgrade`, `install.sh`, `inbox update`) to catch up.
