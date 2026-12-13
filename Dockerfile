# ─────────────────────────────────────────────────────────────────────────────
# CAPTCHABYPASS — Go service + native Cloudflare engine + vision sidecar.
#   build:  docker build -t captchabypass .
#   run:    docker run -p 8077:8077 -e CFBYPASS_KEY=secret captchabypass
#   browser: docker build --build-arg WITH_BROWSER=1 -t captchabypass:browser .
# ─────────────────────────────────────────────────────────────────────────────

# 1. Native engine and vision sidecar. BoringSSL is compiled from source, so the
#    toolchain is complete here: cmake, clang, perl and a C compiler are all
#    required. The vision sidecar links onnxruntime at run time only.
FROM rust:1.98-bookworm AS engine

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
        cmake clang perl pkg-config ca-certificates \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build
COPY rust /build/rust
COPY scripts/build-rust.sh /build/scripts/build-rust.sh
COPY scripts/build-vision.sh /build/scripts/build-vision.sh
RUN chmod +x /build/scripts/build-rust.sh /build/scripts/build-vision.sh \
    && /build/scripts/build-rust.sh \
    && /build/scripts/build-vision.sh

# 2. Go service.
FROM golang:1.26-alpine AS service

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=1.0.1
RUN CGO_ENABLED=0 go build -trimpath \
        -ldflags "-s -w -X main.version=${VERSION}" \
        -o /out/captchabypass ./cmd/captchabypass

# 3. Runtime. tesseract reads classic image captchas; onnxruntime serves the
#    tile grid, the canvas model and the CTC reader; Chromium is opt-in because
#    it is the largest piece.
FROM debian:bookworm-slim

ARG WITH_BROWSER=0

ENV DEBIAN_FRONTEND=noninteractive \
    ADDR=0.0.0.0:8077 \
    PORT=8077 \
    CFSOLVE_BIN=/opt/cfbypass/cfbypass \
    CFSOLVE_VISION_BIN=/opt/cfbypass/cfvision \
    ORT_DYLIB_PATH=/opt/cfbypass/libonnxruntime.so \
    CFSOLVE_MODEL_DIR=/var/cache/captchabypass/models

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates tesseract-ocr curl \
    && rm -rf /var/lib/apt/lists/*

# onnxruntime is fetched as a release tarball rather than built; the sidecar
# dlopen()s it at run time.
RUN set -eux; \
    arch="$(dpkg --print-architecture)"; \
    case "$arch" in \
      amd64) ort=onnxruntime-linux-x64-1.32.0.tgz ;; \
      arm64) ort=onnxruntime-linux-aarch64-1.32.0.tgz ;; \
      *) echo "unsupported arch $arch" >&2; exit 1 ;; \
    esac; \
    mkdir -p /opt/cfbypass; \
    curl -fsSL "https://github.com/microsoft/onnxruntime/releases/download/v1.32.0/$ort" \
      | tar -xz -C /tmp; \
    cp /tmp/onnxruntime-*/lib/libonnxruntime.so* /opt/cfbypass/; \
    rm -rf /tmp/onnxruntime-*

RUN if [ "$WITH_BROWSER" = "1" ]; then \
      apt-get update && apt-get install -y --no-install-recommends chromium fonts-liberation \
      && rm -rf /var/lib/apt/lists/* ; \
    fi

COPY --from=engine /build/rust/cfsolve/target/release/cfbypass /opt/cfbypass/cfbypass
COPY --from=engine /build/rust/vision/target/release/cfvision /opt/cfbypass/cfvision
COPY --from=service /out/captchabypass /captchabypass

RUN mkdir -p /var/cache/captchabypass/models \
    && chown -R 65534:65534 /var/cache/captchabypass \
    && useradd --system --uid 65534 --shell /usr/sbin/nologin cbp 2>/dev/null || true
USER 65534:65534

EXPOSE 8077
ENTRYPOINT ["/captchabypass"]
