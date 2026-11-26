#!/bin/sh
set -eu

usage() {
  cat <<'HELP'
Usage: sh scripts/package-homebrew-bottles.sh --version VERSION --dist DIR

Wrap prebuilt darwin/linux Inbox binaries in Homebrew bottle tarballs so
`brew install inbox-dev/tap/inbox` pours bottles directly without triggering
Homebrew's build-from-source Xcode Command Line Tools check on macOS.
HELP
}

fail() {
  echo "package-homebrew-bottles.sh: $*" >&2
  exit 1
}

REPO=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
version=''
dist=''

while [ "$#" -gt 0 ]; do
  case $1 in
    --version|--dist)
      [ "$#" -ge 2 ] && [ -n "$2" ] || fail "$1 requires a value"
      case $1 in
        --version) version=$2 ;;
        --dist) dist=$2 ;;
      esac
      shift 2
      ;;
    --help|-h) usage; exit 0 ;;
    *) fail "unknown option '$1' (see --help)" ;;
  esac
done

[ -n "$version" ] || fail '--version is required (e.g. 0.1.0)'
[ -n "$dist" ] || fail '--dist is required'
[ -d "$dist" ] || fail "dist directory not found: $dist"
version=${version#v}
dist=$(CDPATH= cd -- "$dist" && pwd)

if command -v shasum >/dev/null 2>&1; then
  sha256() { shasum -a 256 "$@"; }
elif command -v sha256sum >/dev/null 2>&1; then
  sha256() { sha256sum "$@"; }
else
  fail 'shasum or sha256sum is required.'
fi

stage=$(mktemp -d "${TMPDIR:-/tmp}/inbox-bottles.XXXXXX")
trap 'rm -rf "$stage"' 0
trap 'exit 1' HUP INT TERM

package_one() {
  asset=$1
  tag=$2
  built_os=$3

  src="$dist/$asset"
  [ -f "$src" ] || fail "missing binary: $src"

  out="inbox-${version}.${tag}.bottle.tar.gz"
  root="$stage/$tag"
  keg="$root/inbox/$version"
  mkdir -p "$keg/bin"
  cp "$src" "$keg/bin/inbox"
  chmod 755 "$keg/bin/inbox"
  [ -f "$REPO/LICENSE" ] && cp "$REPO/LICENSE" "$keg/LICENSE"
  [ -f "$REPO/README.md" ] && cp "$REPO/README.md" "$keg/README.md"

  cat > "$keg/INSTALL_RECEIPT.json" <<EOF
{
  "homebrew_version": "4.0.0",
  "used_options": [],
  "unused_options": [],
  "built_as_bottle": true,
  "poured_from_bottle": true,
  "installed_as_dependency": false,
  "installed_on_request": true,
  "changed_files": [],
  "source": {
    "spec": "stable",
    "versions": {
      "stable": "${version}",
      "head": null,
      "version_scheme": 0
    }
  },
  "built_on": {
    "os": "${built_os}"
  }
}
EOF

  COPYFILE_DISABLE=1 tar -czf "$dist/$out" -C "$root" "inbox"
  printf '%s\n' "$out"
}

bottles=""
bottles="$bottles $(package_one inbox-darwin-arm64 arm64_monterey Macintosh)"
bottles="$bottles $(package_one inbox-darwin-amd64 monterey Macintosh)"
bottles="$bottles $(package_one inbox-linux-arm64 arm64_linux Linux)"
bottles="$bottles $(package_one inbox-linux-amd64 x86_64_linux Linux)"

if [ -f "$dist/checksums.txt" ]; then
  tmp=$(mktemp "$dist/.checksums.XXXXXX")
  grep -v '\.bottle\.tar\.gz$' "$dist/checksums.txt" > "$tmp" || true
  (cd "$dist" && sha256 $bottles) >> "$tmp"
  chmod 644 "$tmp"
  mv -f "$tmp" "$dist/checksums.txt"
fi
