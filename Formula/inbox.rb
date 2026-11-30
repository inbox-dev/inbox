# typed: false
# frozen_string_literal: true

# Template Homebrew formula for inbox-dev/homebrew-tap (Formula/inbox.rb).
# Before publishing to inbox-dev/homebrew-tap, render real SHA-256 digests from a
# release checksums.txt via:
#   sh scripts/render-homebrew-formula.sh --tag v0.1.0 --checksums dist/checksums.txt --output Formula/inbox.rb
# Or let .github/workflows/release.yml update the tap automatically when HOMEBREW_TAP_TOKEN is configured.
class Inbox < Formula
  desc "Maildir for AI Agents — file-driven background watcher for AI harnesses"
  homepage "https://github.com/inbox-dev/inbox"
  version "0.1.0"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/inbox-dev/inbox/releases/download/v0.1.0/inbox-darwin-arm64", using: :nounzip
      sha256 "REPLACE_WITH_SHA256_FROM_CHECKSUMS_TXT_DARWIN_ARM64"
    end
    on_intel do
      url "https://github.com/inbox-dev/inbox/releases/download/v0.1.0/inbox-darwin-amd64", using: :nounzip
      sha256 "REPLACE_WITH_SHA256_FROM_CHECKSUMS_TXT_DARWIN_AMD64"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/inbox-dev/inbox/releases/download/v0.1.0/inbox-linux-arm64", using: :nounzip
      sha256 "REPLACE_WITH_SHA256_FROM_CHECKSUMS_TXT_LINUX_ARM64"
    end
    on_intel do
      url "https://github.com/inbox-dev/inbox/releases/download/v0.1.0/inbox-linux-amd64", using: :nounzip
      sha256 "REPLACE_WITH_SHA256_FROM_CHECKSUMS_TXT_LINUX_AMD64"
    end
  end

  def install
    binary = if OS.mac?
      Hardware::CPU.arm? ? "inbox-darwin-arm64" : "inbox-darwin-amd64"
    else
      Hardware::CPU.arm? ? "inbox-linux-arm64" : "inbox-linux-amd64"
    end
    bin.install binary => "inbox"
  end

  def caveats
    <<~EOS
      Run `inbox init` to detect your installed harness (codex / agy / grok / pi)
      and create your workspace (default: ~/inbox).
      Optional (macOS desktop notifications): brew install terminal-notifier
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/inbox version")
  end
end
