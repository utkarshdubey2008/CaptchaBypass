#!/usr/bin/env bash
# Build the native Cloudflare engine (rust/cfsolve + our JSON front-end).
#
#   ./scripts/build-rust.sh              # offline first, registry on a cold cache
#   ./scripts/build-rust.sh --offline    # force offline (reproducible)
#   ./scripts/build-rust.sh --online     # force the registry
#   ./scripts/build-rust.sh --track      # re-sync the vendored tree from upstream
#
# Output: rust/cfsolve/target/release/cfbypass
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ENGINE="$ROOT/rust/cfsolve"
UPSTREAM="${CFSOLVE_REPO:-https://github.com/chris124567/cfsolve}"
MODE="auto"   # auto: offline first, then the registry. offline/online force one.
TRACK=0

for arg in "$@"; do
  case "$arg" in
    --offline) MODE="offline" ;;
    --online) MODE="online" ;;
    --track) TRACK=1 ;;
    -h|--help) sed -n '2,12p' "$0"; exit 0 ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing build dependency: $1" >&2; exit 1; }; }
need cargo
need cc
need cmake

if [ "$TRACK" = "1" ]; then
  need rsync
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  echo "==> syncing upstream ${CFSOLVE_COMMIT:-main}"
  git clone --quiet --depth 1 "$UPSTREAM" "$tmp/cfsolve"
  if [ -n "${CFSOLVE_COMMIT:-}" ]; then
    git -C "$tmp/cfsolve" fetch --quiet --depth 1 origin "$CFSOLVE_COMMIT"
    git -C "$tmp/cfsolve" checkout --quiet "$CFSOLVE_COMMIT"
  fi
  rsync -a --delete --exclude target --exclude .git "$tmp/cfsolve/" "$ENGINE/"
  git -C "$tmp/cfsolve" rev-parse --short HEAD > "$ENGINE/UPSTREAM"
fi

mkdir -p "$ENGINE/src/bin"
cp "$ROOT/rust/frontend/cfbypass.rs" "$ENGINE/src/bin/cfbypass.rs"

echo "==> building cfbypass"
cd "$ENGINE"

# The vendored path patches cover the three patched crates; every other crate
# comes from the local cargo registry cache. A machine that has never built
# this tree has no cache, so an offline-only build cannot resolve. Try offline
# first for reproducibility, then fall back to the registry once.
build() { cargo build --release --bin cfbypass "$@"; }

case "$MODE" in
  offline)
    build --offline
    ;;
  online)
    build
    ;;
  auto)
    log="$(mktemp)"
    if build --offline >"$log" 2>&1; then
      cat "$log"
      rm -f "$log"
    else
      rm -f "$log"
      echo "==> no usable offline registry, resolving from crates.io"
      build
    fi
    ;;
esac
echo "==> $ENGINE/target/release/cfbypass"
