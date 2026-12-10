# Homebrew Tap Setup (`brew install inbox-dev/tap/inbox`)

Inbox ships prebuilt single binaries for macOS and Linux (`arm64` + `amd64`) via GitHub Releases, plus an automated Homebrew formula generator ([`scripts/render-homebrew-formula.sh`](../scripts/render-homebrew-formula.sh)) that pushes `Formula/inbox.rb` to `inbox-dev/homebrew-tap` on every stable tag.

## 1-Minute First-Time Setup

Run these steps **after** `inbox-dev/inbox` is public and tag `v0.1.0` has completed its GitHub Release workflow:

1. **Create the public tap repository** `inbox-dev/homebrew-tap` on GitHub:
   ```sh
   gh repo create inbox-dev/homebrew-tap --public --description "Homebrew tap for Inbox"
   ```

2. **Populate `Formula/inbox.rb` from the published `v0.1.0` release checksums**:
   ```sh
   curl -fsSL https://github.com/inbox-dev/inbox/releases/download/v0.1.0/checksums.txt -o /tmp/inbox-checksums.txt
   git clone https://github.com/inbox-dev/homebrew-tap.git /tmp/homebrew-tap
   sh scripts/render-homebrew-formula.sh \
     --tag v0.1.0 \
     --checksums /tmp/inbox-checksums.txt \
     --output /tmp/homebrew-tap/Formula/inbox.rb
   cd /tmp/homebrew-tap
   git add Formula/inbox.rb
   git commit -m "inbox v0.1.0"
   git push -u origin main
   ```

3. **Enable automatic updates on future tags (optional, recommended)**:
   - Create a fine-grained GitHub Personal Access Token scoped **only** to `inbox-dev/homebrew-tap` with `Contents: Read and write`.
   - Add it to `inbox-dev/inbox` → **Settings → Secrets and variables → Actions** as secret `HOMEBREW_TAP_TOKEN`.
   - From the next `v*` tag onward, [`.github/workflows/release.yml`](../.github/workflows/release.yml) automatically renders and pushes `Formula/inbox.rb`.

4. **Verify installation**:
   ```sh
   brew install inbox-dev/tap/inbox
   inbox version
   ```
