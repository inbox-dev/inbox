#!/bin/sh
set -eu

REPO=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
OUT=${1:?Usage: scripts/build.sh OUTPUT_DIRECTORY}
VERSION=${VERSION:-dev}

if command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$@"; }
elif command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$@"; }
else
  echo 'scripts/build.sh: shasum or sha256sum is required.' >&2
  exit 1
fi

mkdir -p "$OUT"
OUT=$(CDPATH= cd -- "$OUT" && pwd)
cd "$REPO"

if [ -n "${INBOX_CODESIGN_IDENTITY:-}" ]; then
  if [ "$(uname -s)" != Darwin ] || ! command -v codesign >/dev/null 2>&1; then
    echo 'scripts/build.sh: INBOX_CODESIGN_IDENTITY requires macOS codesign.' >&2
    exit 1
  fi
fi

# A failed rebuild must leave no manifest advertising old or partial binaries.
rm -f "$OUT/checksums.txt"
set --
for target_os in darwin linux windows; do
  for target_arch in amd64 arm64; do
    target_ext=''
    if [ "$target_os" = windows ]; then target_ext='.exe'; fi
    asset="inbox-$target_os-$target_arch$target_ext"
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
      go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$OUT/$asset" ./cmd/inbox
    if [ "$target_os" = darwin ] && [ -n "${INBOX_CODESIGN_IDENTITY:-}" ]; then
      codesign --force --timestamp --sign "$INBOX_CODESIGN_IDENTITY" \
        --identifier "${INBOX_CODESIGN_IDENTIFIER:-dev.inbox.cli}" \
        --options runtime "$OUT/$asset"
      codesign --verify --strict "$OUT/$asset"
    fi
    set -- "$@" "$asset"
  done
done

cd "$OUT"
manifest=$(mktemp .checksums.XXXXXX)
trap 'rm -f "$manifest"' 0
trap 'exit 1' HUP INT TERM
sha256 "$@" > "$manifest"
chmod 644 "$manifest"
mv -f "$manifest" checksums.txt
