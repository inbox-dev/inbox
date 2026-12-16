#!/bin/sh
set -eu

usage() {
  cat <<'HELP'
Usage: sh scripts/deploy-local.sh [OPTIONS]

Build the local Inbox binary, sign it on macOS with a stable identity so TCC
permissions survive upgrades, atomically replace <workspace>/.inbox/state/bin/inbox,
and hot-reload the local LaunchAgent.

Options:
  --workspace DIR         Target workspace (default: $INBOX_WORKSPACE or ~/inbox)
  --tags TAGS             Optional Go build tags (default: $INBOX_BUILD_TAGS or none)
  --sign-identity ID      macOS codesign identity (default: $INBOX_CODESIGN_IDENTITY or auto-detect single Developer ID Application cert)
  --sign-identifier ID    macOS codesign identifier (default: $INBOX_CODESIGN_IDENTIFIER, existing binary Identifier, or local.inbox)
  --no-sign               Skip macOS codesigning
  --no-restart            Do not restart the local.inbox LaunchAgent after replacing the binary
  --no-clients            Skip syncing local VS Code / Obsidian clients with main
  --reload-plist          Update LaunchAgent plist (AbandonProcessGroup + ExitTimeOut) and reload via bootout + bootstrap
  --allow-dirty           Allow deploying from a non-main branch or dirty working tree (debugging only)
  --allow-unpushed        Allow deploying commits not yet pushed to origin/main (emergency/debugging only)
  --skip-checks           Skip pre-deploy go vet, architecture tests, and read-only workspace compat scan (debugging only)
  --help, -h              Show this help
HELP
}

fail() {
  echo "deploy-local.sh: $*" >&2
  exit 1
}

detect_macos_identity() {
  identities=$(security find-identity -v -p codesigning 2>/dev/null | sed -n 's/.*"\(Developer ID Application: [^"]*\)".*/\1/p')
  count=$(printf '%s\n' "$identities" | sed '/^$/d' | wc -l | tr -d ' ')
  if [ "$count" -eq 1 ]; then
    printf '%s\n' "$identities" | sed '/^$/d'
    return 0
  elif [ "$count" -gt 1 ]; then
    fail 'multiple Developer ID Application certificates found; pass --sign-identity or set INBOX_CODESIGN_IDENTITY'
  fi
  return 1
}

detect_existing_identifier() {
  [ -f "$1" ] || return 1
  existing=$(codesign -dv "$1" 2>&1 | sed -n 's/^Identifier=//p' | head -n 1)
  case $existing in
    ''|a.out) return 1 ;;
    *) printf '%s\n' "$existing"; return 0 ;;
  esac
}

workspace=${INBOX_WORKSPACE:-"$HOME/inbox"}
tags=${INBOX_BUILD_TAGS:-}
sign_identity=${INBOX_CODESIGN_IDENTITY:-}
sign_identifier=${INBOX_CODESIGN_IDENTIFIER:-}
do_sign=true
do_restart=true
do_clients=true
do_reload_plist=false
allow_dirty=false
allow_unpushed=false
skip_checks=false

while [ "$#" -gt 0 ]; do
  case $1 in
    --workspace|--tags|--sign-identity|--sign-identifier)
      [ "$#" -ge 2 ] || fail "$1 requires a value"
      case $1 in
        --workspace) workspace=$2 ;;
        --tags) tags=$2 ;;
        --sign-identity) sign_identity=$2 ;;
        --sign-identifier) sign_identifier=$2 ;;
      esac
      shift 2
      ;;
    --no-sign) do_sign=false; shift ;;
    --no-restart) do_restart=false; shift ;;
    --no-clients) do_clients=false; shift ;;
    --reload-plist) do_reload_plist=true; shift ;;
    --allow-dirty) allow_dirty=true; shift ;;
    --allow-unpushed) allow_unpushed=true; shift ;;
    --skip-checks) skip_checks=true; shift ;;
    --help|-h) usage; exit 0 ;;
    *) fail "unknown option '$1' (see --help)" ;;
  esac
done

command -v go >/dev/null 2>&1 || fail 'Go is required.'
repo=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
[ -f "$repo/go.mod" ] && [ -d "$repo/cmd/inbox" ] || fail 'must be run from an Inbox source checkout.'

if command -v git >/dev/null 2>&1 && git -C "$repo" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  if ! "$allow_dirty"; then
    branch=$(git -C "$repo" symbolic-ref --short HEAD 2>/dev/null || printf '%s' 'DETACHED')
    if [ "$branch" != "main" ]; then
      fail "refusing to deploy from branch '$branch' (merge to main first, or pass --allow-dirty for local debugging)"
    fi
    if [ -n "$(git -C "$repo" status --porcelain)" ]; then
      fail 'refusing to deploy from a dirty working tree (commit cleanly first, or pass --allow-dirty for local debugging)'
    fi
  fi
  if ! "$allow_dirty" && ! "$allow_unpushed" && git -C "$repo" rev-parse --verify origin/main >/dev/null 2>&1; then
    counts=$(git -C "$repo" rev-list --left-right --count origin/main...HEAD 2>/dev/null || true)
    behind=$(printf '%s\n' "$counts" | awk '{print $1}')
    ahead=$(printf '%s\n' "$counts" | awk '{print $2}')
    if [ "${ahead:-0}" -gt 0 ] || [ "${behind:-0}" -gt 0 ]; then
      fail "refusing to deploy HEAD drifted from origin/main (ahead=${ahead:-0}, behind=${behind:-0}); push to origin/main and wait for CI green first, or pass --allow-unpushed for emergency debugging"
    fi
  fi
fi

if ! "$skip_checks"; then
  echo "Running pre-deploy checks (go vet + architecture tests)..."
  (cd "$repo" && go vet ./... && go test -count=1 ./internal)
fi

state_dir="$workspace/.inbox/state"
bin_dir="$state_dir/bin"
target="$bin_dir/inbox"
mkdir -p "$bin_dir"
pending=$(mktemp "$bin_dir/.inbox.XXXXXX")
trap 'if [ -n "${pending:-}" ]; then rm -f "$pending"; fi' 0
trap 'exit 1' HUP INT TERM

compute_build_version() {
  if ! command -v git >/dev/null 2>&1 || ! git -C "$repo" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    printf '%s\n' '0.0.0-dev'
    return 0
  fi
  sha=$(git -C "$repo" rev-parse --short HEAD 2>/dev/null || printf '%s' 'unknown')
  dirty_suffix=''
  if [ -n "$(git -C "$repo" status --porcelain 2>/dev/null)" ]; then
    dirty_suffix='.dirty'
  fi
  latest_tag=$(git -C "$repo" describe --tags --abbrev=0 --match 'v[0-9]*' HEAD 2>/dev/null || true)
  if [ -n "$latest_tag" ]; then
    base=${latest_tag#v}
    ahead=$(git -C "$repo" rev-list --count "${latest_tag}..HEAD" 2>/dev/null || printf '0')
    if [ "${ahead:-0}" -gt 0 ]; then
      printf '%s-dev.%s+%s%s\n' "$base" "$ahead" "$sha" "$dirty_suffix"
    else
      printf '%s-dev+%s%s\n' "$base" "$sha" "$dirty_suffix"
    fi
  else
    printf '0.0.0-dev+%s%s\n' "$sha" "$dirty_suffix"
  fi
}

build_version=$(compute_build_version)
echo "Building inbox version=${build_version} (tags=${tags:-none})..."
if [ -n "$tags" ]; then
  (cd "$repo" && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$build_version" -tags "$tags" -o "$pending" ./cmd/inbox)
else
  (cd "$repo" && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$build_version" -o "$pending" ./cmd/inbox)
fi

if [ "$(uname -s)" = Darwin ] && "$do_sign"; then
  command -v codesign >/dev/null 2>&1 || fail 'codesign not found.'
  if [ -z "$sign_identity" ]; then
    sign_identity=$(detect_macos_identity) || fail 'no Developer ID Application certificate found; pass --sign-identity or --no-sign.'
  fi
  if [ -z "$sign_identifier" ]; then
    sign_identifier=$(detect_existing_identifier "$target" || printf '%s\n' 'local.inbox')
  fi
  echo "Signing with identity: $sign_identity (identifier: $sign_identifier)..."
  codesign --force --sign "$sign_identity" --identifier "$sign_identifier" --options runtime "$pending"
  codesign --verify --strict "$pending"
fi

chmod 755 "$pending"
if ! "$skip_checks" && [ -f "$workspace/settings/config.json" ]; then
  echo "Running read-only workspace compatibility scan against $workspace..."
  "$pending" --workspace "$workspace" doctor --compat
fi

if [ -f "$target" ]; then
  cp -p "$target" "$bin_dir/inbox.prev"
fi
mv -f "$pending" "$target"
pending=''

echo "Installed: $target"
if [ "$(uname -s)" = Darwin ] && "$do_sign"; then
  codesign -dv "$target" 2>&1 | grep -E '^(Identifier|Authority|TeamIdentifier)=' || true
  codesign -dr - "$target" 2>&1 | grep -E '^#? ?designated' || true
fi

launchagent_pid() {
  launchctl print "gui/$1/local.inbox" 2>/dev/null | sed -n 's/^[[:space:]]*pid = \([0-9][0-9]*\)$/\1/p' | head -n 1
}

ensure_plist_seamless_keys() {
  plist=$1
  [ -f "$plist" ] || fail "LaunchAgent plist not found: $plist"
  /usr/libexec/PlistBuddy -c 'Set :AbandonProcessGroup true' "$plist" 2>/dev/null || \
    /usr/libexec/PlistBuddy -c 'Add :AbandonProcessGroup bool true' "$plist"
  /usr/libexec/PlistBuddy -c 'Set :ExitTimeOut 15' "$plist" 2>/dev/null || \
    /usr/libexec/PlistBuddy -c 'Add :ExitTimeOut integer 15' "$plist"
  plutil -lint "$plist" >/dev/null
}

if [ "$(uname -s)" = Darwin ] && { "$do_restart" || "$do_reload_plist"; }; then
  uid=$(id -u)
  plist="$HOME/Library/LaunchAgents/local.inbox.plist"
  if "$do_reload_plist"; then
    echo "Updating LaunchAgent plist with AbandonProcessGroup=true and ExitTimeOut=15..."
    ensure_plist_seamless_keys "$plist"
    printf 'reload\n' > "$state_dir/reload-handoff"
    old_pid=$(launchagent_pid "$uid" || true)
    launchctl bootout "gui/$uid/local.inbox" >/dev/null 2>&1 || true
    if [ -n "$old_pid" ]; then
      i=0
      while [ "$i" -lt 40 ] && kill -0 "$old_pid" 2>/dev/null; do
        sleep 0.1
        i=$((i + 1))
      done
    fi
    launchctl bootstrap "gui/$uid" "$plist"
    new_pid=$(launchagent_pid "$uid" || true)
    echo "Reloaded LaunchAgent gui/$uid/local.inbox from updated plist (pid=${new_pid:-starting})."
  elif launchctl print "gui/$uid/local.inbox" >/dev/null 2>&1; then
    if [ -f "$plist" ] && ! grep -q '<key>AbandonProcessGroup</key>' "$plist"; then
      echo "Note: $plist does not yet have AbandonProcessGroup=true; run once with --reload-plist when idle to enable full macOS launchd handoff." >&2
    fi
    old_pid=$(launchagent_pid "$uid" || true)
    if [ -n "$old_pid" ]; then
      echo "Hot-reloading LaunchAgent gui/$uid/local.inbox (sending SIGTERM to pid=$old_pid)..."
      printf 'reload\n' > "$state_dir/reload-handoff"
      kill -TERM "$old_pid" 2>/dev/null || true
      new_pid=''
      i=0
      while [ "$i" -lt 40 ]; do
        cand=$(launchagent_pid "$uid" || true)
        if [ -n "$cand" ] && [ "$cand" != "$old_pid" ]; then
          new_pid=$cand
          break
        fi
        sleep 0.2
        i=$((i + 1))
      done
      if [ -n "$new_pid" ]; then
        echo "Hot-reloaded gui/$uid/local.inbox (old pid=$old_pid -> new pid=$new_pid)."
      else
        echo "Waiting for KeepAlive respawn timed out; starting gui/$uid/local.inbox via launchctl kickstart..."
        launchctl kickstart "gui/$uid/local.inbox"
      fi
    else
      echo "Starting LaunchAgent gui/$uid/local.inbox..."
      launchctl kickstart "gui/$uid/local.inbox"
    fi
  else
    echo "LaunchAgent gui/$uid/local.inbox is not loaded; skipping restart."
  fi
fi

if command -v git >/dev/null 2>&1 && git -C "$repo" rev-parse --verify origin/main >/dev/null 2>&1; then
  counts=$(git -C "$repo" rev-list --left-right --count origin/main...HEAD 2>/dev/null || true)
  if [ -n "$counts" ]; then
    behind=$(printf '%s\n' "$counts" | awk '{print $1}')
    ahead=$(printf '%s\n' "$counts" | awk '{print $2}')
    if [ "${ahead:-0}" -gt 0 ] || [ "${behind:-0}" -gt 0 ]; then
      echo "Note: deployed HEAD vs origin/main: ahead=${ahead:-0}, behind=${behind:-0} (remember to sync origin/main when ready)."
    else
      echo "Git sync: deployed HEAD matches origin/main."
    fi
  fi
fi

sync_local_clients() {
  [ -d "$repo/clients" ] || return 0
  has_vscode=false
  if command -v code >/dev/null 2>&1; then
    for _ext in "$HOME"/.vscode/extensions/inbox-dev.inbox-*; do
      if [ -d "$_ext" ]; then
        has_vscode=true
        break
      fi
    done
  fi
  obsidian_plugin_dir="$workspace/.obsidian/plugins/inbox-agents"
  has_obsidian=false
  if [ -d "$obsidian_plugin_dir" ]; then
    has_obsidian=true
  fi
  if ! "$has_vscode" && ! "$has_obsidian"; then
    return 0
  fi

  clients_tree=''
  if ! "$allow_dirty" && command -v git >/dev/null 2>&1; then
    clients_tree=$(git -C "$repo" rev-parse HEAD:clients 2>/dev/null || true)
  fi
  stamp_file="$state_dir/clients-tree.sha"
  last_tree=''
  if [ -f "$stamp_file" ]; then
    last_tree=$(tr -d '[:space:]' < "$stamp_file" 2>/dev/null || true)
  fi

  needs_sync=false
  if [ -z "$clients_tree" ] || [ "$clients_tree" != "$last_tree" ]; then
    needs_sync=true
  fi
  if "$has_vscode" && ! "$needs_sync"; then
    repo_vs_ver=$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "$repo/clients/vscode/package.json" | head -n 1)
    if [ -n "$repo_vs_ver" ] && [ ! -d "$HOME/.vscode/extensions/inbox-dev.inbox-$repo_vs_ver" ]; then
      needs_sync=true
    fi
  fi
  if "$has_obsidian" && ! "$needs_sync"; then
    repo_ob_ver=$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "$repo/clients/obsidian/manifest.json" | head -n 1)
    inst_ob_ver=$(sed -n 's/^[[:space:]]*"version":[[:space:]]*"\([^"]*\)".*/\1/p' "$obsidian_plugin_dir/manifest.json" 2>/dev/null | head -n 1)
    if [ -n "$repo_ob_ver" ] && [ "$repo_ob_ver" != "$inst_ob_ver" ]; then
      needs_sync=true
    fi
  fi

  if ! "$needs_sync"; then
    return 0
  fi
  if ! command -v pnpm >/dev/null 2>&1; then
    echo "Warning: pnpm not found; skipping local client sync." >&2
    return 0
  fi

  echo "Syncing local clients from main..."
  if [ ! -d "$repo/clients/node_modules" ]; then
    pnpm --dir "$repo/clients" install --frozen-lockfile
  fi
  pnpm --dir "$repo/clients" build

  if "$has_vscode"; then
    vsix_dir=$(mktemp -d "${TMPDIR:-/tmp}/inbox-vscode.XXXXXX")
    vsix_tmp="$vsix_dir/inbox.vsix"
    if (cd "$repo/clients/vscode" && pnpm exec vsce package --no-dependencies -o "$vsix_tmp") && code --install-extension "$vsix_tmp" --force; then
      echo "Synced local VS Code extension."
    else
      rm -rf "$vsix_dir"
      fail 'failed to package/install local VS Code extension (pass --no-clients to skip)'
    fi
    rm -rf "$vsix_dir"
  fi

  if "$has_obsidian"; then
    for asset in main.js manifest.json styles.css; do
      if [ -f "$repo/clients/dist/obsidian/$asset" ]; then
        cp "$repo/clients/dist/obsidian/$asset" "$obsidian_plugin_dir/$asset"
      fi
    done
    echo "Synced local Obsidian plugin ($obsidian_plugin_dir)."
  fi

  if [ -n "$clients_tree" ]; then
    printf '%s\n' "$clients_tree" > "$stamp_file"
  fi
}

if "$do_clients"; then
  sync_local_clients
fi

if [ -f "$workspace/settings/config.json" ]; then
  "$target" --workspace "$workspace" doctor --repo "$repo" | grep -E '^(alignment:|  \[(ok|warn|info)\])' || true
fi
