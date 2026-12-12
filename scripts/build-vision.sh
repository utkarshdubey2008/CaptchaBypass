#!/usr/bin/env bash
# Build the vision sidecar (rust/vision -> cfvision).
#
#   ./scripts/build-vision.sh              # release build
#   ./scripts/build-vision.sh --debug      # debug build, much faster
#
# Output: rust/vision/target/{release,debug}/cfvision
#
# The sidecar links onnxruntime at runtime, not at build time, so no SDK and no
# cgo are needed here. At run time it looks for libonnxruntime.so through
# ORT_DYLIB_PATH, next to the binary, or in the cache directory it manages
# itself (see internal/vision).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
PROFILE="release"
for arg in "$@"; do
  case "$arg" in
    --debug) PROFILE="debug" ;;
    -h|--help) sed -n '2,12p' "$0"; exit 0 ;;
    *) echo "unknown argument: $arg" >&2; exit 2 ;;
  esac
done

need() { command -v "$1" >/dev/null 2>&1 || { echo "missing build dependency: $1" >&2; exit 1; }; }
need cargo

# Optional thread cap: the release profile is LTO-free, but ONNX and the Rust
# optimiser still want a few cores. Default to 2 so a small VPS survives.
JOBS="${CFSOLVE_JOBS:-2}"

cd "$ROOT/rust/vision"
if [ "$PROFILE" = "release" ]; then
  echo "==> cargo build --release -j $JOBS (cfvision)"
  cargo build --release -j "$JOBS"
else
  echo "==> cargo build -j $JOBS (cfvision, debug)"
  cargo build -j "$JOBS"
fi

OUT="$ROOT/rust/vision/target/$PROFILE/cfvision"
[ -x "$OUT" ] || { echo "build finished without $OUT" >&2; exit 1; }
echo "==> $OUT"
