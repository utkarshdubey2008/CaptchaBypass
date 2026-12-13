#!/usr/bin/env bash
# One-shot install on a fresh Linux box (Ubuntu 22.04/24.04, Debian 12).
#   sudo ./scripts/install.sh
#
# Installs: Go 1.26+, the Rust toolchain, cmake/clang/perl for BoringSSL,
# tesseract for the image family, then builds the native engine, the vision
# sidecar and the service. Nothing here needs Python.
#
# Chromium is not installed: the grid and canvas paths fetch nothing themselves,
# but they need a headless Chromium on the host. `apt install chromium` or set
# CFSOLVE_CHROME to an existing binary.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
GO_VERSION="${GO_VERSION:-1.26.8}"
GO_ARCH="${GO_ARCH:-amd64}"

if [ "$(id -u)" = "0" ]; then SUDO=""; else SUDO="sudo"; fi

echo "==> system packages"
$SUDO apt-get update -qq
$SUDO apt-get install -y --no-install-recommends \
  build-essential cmake clang perl pkg-config git curl ca-certificates \
  tesseract-ocr

if ! command -v go >/dev/null 2>&1 || \
   [ "$(go env GOVERSION | sed 's/^go//' | cut -d. -f2)" -lt 26 ]; then
  echo "==> go ${GO_VERSION}"
  tmp="$(mktemp -d)"
  curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-${GO_ARCH}.tar.gz" -o "$tmp/go.tgz"
  $SUDO rm -rf /usr/local/go
  $SUDO tar -C /usr/local -xzf "$tmp/go.tgz"
  rm -rf "$tmp"
  export PATH="/usr/local/go/bin:$PATH"
fi

if ! command -v cargo >/dev/null 2>&1; then
  echo "==> rust toolchain"
  curl -fsSL https://sh.rustup.rs | sh -s -- -y --profile minimal
  # shellcheck disable=SC1091
  . "$HOME/.cargo/env"
fi

echo "==> native engine"
"$ROOT/scripts/build-rust.sh"

echo "==> vision sidecar"
"$ROOT/scripts/build-vision.sh"

echo "==> service"
cd "$ROOT"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=1.0.1" \
  -o bin/captchabypass ./cmd/captchabypass

cat <<EOF

Done. Start it with:

  export CFBYPASS_KEY="\$(openssl rand -hex 16)"
  CFSOLVE_BIN="$ROOT/rust/cfsolve/target/release/cfbypass" \
  CFSOLVE_VISION_BIN="$ROOT/rust/vision/target/release/cfvision" \
  ./bin/captchabypass

Then:

  curl -H "X-Api-Key: \$CFBYPASS_KEY" http://127.0.0.1:8077/health
  curl -H "X-Api-Key: \$CFBYPASS_KEY" http://127.0.0.1:8077/docs
EOF
