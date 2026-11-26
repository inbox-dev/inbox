#!/bin/sh
set -eu

usage() {
  cat <<'HELP'
Usage: sh install.sh [--version TAG] [--prefix DIR] [--from-source] [--help]

Download a release binary (default version: latest), verify its SHA-256
checksum, and install it in INBOX_PREFIX or ~/.local/bin.
Use --from-source beside a source checkout to build with Go.
Set INBOX_RELEASE_URL to override the release download directory (useful for
mirrors or local HTTP verification against scripts/build.sh output).
On macOS, set INBOX_CODESIGN_IDENTITY (and optional INBOX_CODESIGN_IDENTIFIER)
to sign the installed binary with a stable identity for TCC permissions.
HELP
}

fail() {
  echo "install.sh: $*" >&2
  exit 1
}

version=latest
prefix=${INBOX_PREFIX:-}
from_source=false
while [ "$#" -gt 0 ]; do
  case $1 in
    --version|--prefix)
      [ "$#" -ge 2 ] && [ -n "$2" ] || fail "$1 requires a value"
      case $1 in
        --version) version=$2 ;;
        --prefix) prefix=$2 ;;
      esac
      shift 2
      ;;
    --from-source) from_source=true; shift ;;
    --help|-h) usage; exit 0 ;;
    *) fail "unknown option '$1' (see --help)" ;;
  esac
done
prefix=${prefix:-"$HOME/.local/bin"}

work=$(mktemp -d "${TMPDIR:-/tmp}/inbox-install.XXXXXX")
pending=''
trap 'rm -rf "$work"; if [ -n "$pending" ]; then rm -f "$pending"; fi' 0
trap 'exit 1' HUP INT TERM
binary="$work/inbox"

if "$from_source"; then
  command -v go >/dev/null 2>&1 || fail 'Go is required for --from-source.'
  repo=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
  [ -f "$repo/go.mod" ] && [ -d "$repo/cmd/inbox" ] ||
    fail 'Run --from-source with install.sh in an Inbox source checkout.'
  (cd "$repo" && CGO_ENABLED=0 go build -trimpath -o "$binary" ./cmd/inbox)
else
  case $(uname -s) in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) fail 'Release downloads are supported on macOS and Linux.' ;;
  esac
  case $(uname -m) in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) fail 'Release downloads require an amd64 or arm64 machine.' ;;
  esac
  command -v curl >/dev/null 2>&1 || fail 'curl is required to download a release.'
  if command -v shasum >/dev/null 2>&1; then
    sha256() { shasum -a 256 "$@"; }
  elif command -v sha256sum >/dev/null 2>&1; then
    sha256() { sha256sum "$@"; }
  else
    fail 'shasum or sha256sum is required to verify a release.'
  fi

  asset="inbox-$os-$arch"
  if [ -n "${INBOX_RELEASE_URL:-}" ]; then
    url=${INBOX_RELEASE_URL%/}
  else
    release=https://github.com/inbox-dev/inbox/releases
    if [ "$version" = latest ]; then
      url="$release/latest/download"
    else
      case $version in
        *[!A-Za-z0-9._+-]*)
          version=$(printf '%s' "$version" | od -An -v -tx1 | awk '{ for (i=1; i<=NF; i++) printf "%%%s", $i }')
          ;;
      esac
      url="$release/download/$version"
    fi
  fi
  curl -fsSL "$url/$asset" -o "$binary" || fail "failed to download $url/$asset"
  curl -fsSL "$url/checksums.txt" -o "$work/checksums.txt" || fail "failed to download $url/checksums.txt"
  expected=$(LC_ALL=C awk -v asset="$asset" '
    NF == 2 && ($2 == asset || $2 == "*" asset) {
      if (length($1) != 64 || $1 ~ /[^0-9a-fA-F]/) exit 1
      digest = tolower($1)
      count++
    }
    END { if (count != 1) exit 1; print digest }
  ' "$work/checksums.txt") || fail "missing or invalid SHA-256 entry for $asset."
  actual=$(sha256 "$binary")
  actual=$(printf '%s' "${actual%% *}" | tr 'A-F' 'a-f')
  [ "$actual" = "$expected" ] || fail "SHA-256 mismatch for $asset."
fi

case $prefix in /*) ;; *) prefix="./$prefix" ;; esac
mkdir -p "$prefix"
prefix=$(CDPATH= cd -- "$prefix" && pwd)
[ ! -d "$prefix/inbox" ] || fail "destination is a directory: $prefix/inbox"

if [ "$(uname -s)" = Darwin ] && [ -n "${INBOX_CODESIGN_IDENTITY:-}" ]; then
  command -v codesign >/dev/null 2>&1 || fail 'codesign is required when INBOX_CODESIGN_IDENTITY is set.'
  sign_id=${INBOX_CODESIGN_IDENTIFIER:-}
  if [ -z "$sign_id" ] && [ -f "$prefix/inbox" ]; then
    existing_id=$(codesign -dv "$prefix/inbox" 2>&1 | sed -n 's/^Identifier=//p' | head -n 1)
    case $existing_id in
      ''|a.out) ;;
      *) sign_id=$existing_id ;;
    esac
  fi
  sign_id=${sign_id:-local.inbox}
  codesign --force --sign "$INBOX_CODESIGN_IDENTITY" --identifier "$sign_id" --options runtime "$binary"
  codesign --verify --strict "$binary"
fi

pending=$(mktemp "$prefix/.inbox.XXXXXX")
cp "$binary" "$pending"
chmod 755 "$pending"
mv -f "$pending" "$prefix/inbox"
pending=''

printf 'Installed Inbox to %s\n' "$prefix/inbox"
case :${PATH:-}: in
  *":$prefix:"*) ;;
  *) printf 'Add %s to PATH to run inbox from any directory.\n' "$prefix" ;;
esac
printf "%s\n" "Run 'inbox init' to detect your harness (codex / agy / grok / pi) and set up your workspace."
