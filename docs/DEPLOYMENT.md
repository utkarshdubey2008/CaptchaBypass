# Deployment

One static binary, outbound HTTPS only. Anything that can run a process can run
this.

## Sizing

| Load | vCPU | RAM | Disk | Notes |
|---|---|---|---|---|
| Smoke test, single caller | 1 | 64 MB | 25 MB | CPU-bound families will be slow |
| Small service, a few solves a second | 2 | 256 MB | 50 MB | Friendly Captcha mines in ~4 s at difficulty 160 |
| Sustained load, CPU-bound families | 4–8 | 512 MB–1 GB | 100 MB | one block worker per core |

Memory is flat: the Go binary is ~14 MB and the engine ~23 MB on disk, the transport cache holds at most 24
entries, and the task map is pruned hourly. There is no per-request allocation
that grows with uptime.

Network: outbound TCP 443, DNS. No inbound except the listen port. No
persistent storage.

Two pieces live outside the Go binary:

| Piece | Needed by | Notes |
|---|---|---|
| `cfbypass` (`rust/cfsolve`) | `/solve/turnstile`, `/solve/clearance` | ~23 MB, no runtime deps; `CFSOLVE_BIN` if not auto-found |
| `cfvision` (`rust/vision`) | grid, canvas and CTC reading | ~4.5 MB, dlopen()s onnxruntime; `CFSOLVE_VISION_BIN` if not auto-found |
| `tesseract-ocr` | `/solve/captcha` | ~5 MB plus language data; `TESSERACT_BIN` if not on `PATH` |
| `libonnxruntime.so` | every model-backed path | 1.32.0 release tarball; resolved through `ORT_DYLIB_PATH`, next to `cfvision`, or downloaded into the model cache |
| Chromium | interactive reCAPTCHA / hCaptcha | `CFSOLVE_CHROME` or `CHROME_BIN`; a headless build with WebGL (SwiftShader is enabled for it) |

`/health` reports `native_engine` (the resolved path) and `ocr_available`, so a
rollout can be checked without running a solve.

Model assets are fetched on first use into `CFSOLVE_MODEL_DIR`
(default `$XDG_CACHE_HOME/captchabypass/models`), so a read-only root filesystem
needs that directory mounted writable. Nothing is fetched at build time.

| Variable | Default | Effect |
|---|---|---|
| `CFSOLVE_BIN` | auto-found | path to `cfbypass` |
| `CFSOLVE_VISION_BIN` | auto-found | path to `cfvision` |
| `CFSOLVE_MODEL_DIR` | cache dir | where models and `libonnxruntime.so` live |
| `CFSOLVE_CHROME` | auto-found | Chromium / Chrome binary for the browser paths |
| `CFSOLVE_HEADLESS` | `1` | `0` runs a windowed browser (needs a display) |
| `CFSOLVE_BROWSER` | `1` | `0` disables the browser fallback entirely |
| `ORT_DYLIB_PATH` | auto | explicit `libonnxruntime.so` |

## Binary

```bash
make all          # cargo build --release (engine + sidecar), then the Go binary
apt install tesseract-ocr   # only if you call /solve/captcha
CFBYPASS_KEY=changeme ADDR=0.0.0.0:8077 ./bin/captchabypass
```

A bare build needs the Rust toolchain (pinned in `rust/cfsolve/rust-toolchain.toml`),
`cmake`, `clang`, `perl` and a C compiler, because BoringSSL is compiled from the
vendored source. The build takes a few minutes cold and seconds warm; the
sidecar builds in about two on the same host and needs no C toolchain.

`make vision` builds only the sidecar, `./scripts/build-vision.sh --debug` is the
fast loop.

### systemd

```ini
[Unit]
Description=CAPTCHABYPASS
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=captchabypass
Group=captchabypass
WorkingDirectory=/opt/captchabypass
EnvironmentFile=/etc/captchabypass/env
ExecStart=/opt/captchabypass/captchabypass
Restart=always
RestartSec=2

# The process needs nothing but the network.
NoNewPrivileges=yes
PrivateTmp=yes
ProtectSystem=strict
ProtectHome=yes
ProtectKernelTunables=yes
ProtectKernelModules=yes
ProtectControlGroups=yes
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
MemoryMax=512M
TasksMax=256

[Install]
WantedBy=multi-user.target
```

`/etc/captchabypass/env`:

```
CFBYPASS_KEY=changeme
ADDR=127.0.0.1:8077
```

Listening on loopback and terminating TLS in front is the default posture.

## Docker

```bash
docker build -t captchabypass .
docker run -d --name captchabypass \
  -p 8077:8077 \
  -e CFBYPASS_KEY=changeme \
  --read-only --tmpfs /tmp \
  captchabypass
```

The image is `debian:bookworm-slim` plus the two binaries, tesseract and a CA
bundle, running as uid 65534 with a nologin shell. The Go binary itself is
static and needs no libc; the base image exists for tesseract and the engine,
and nothing in it is compiled from an interpreter or a package manager, so the
patch surface stays small. The healthcheck runs the binary with `-healthcheck`,
which returns non-zero if `/healthz` does not answer.

## Compose

```bash
CFBYPASS_KEY=changeme docker compose up --build
```

## Render

`render.yaml` describes a Docker web service with a generated key, a health
check on `/healthz`, and auto-deploy on push. Free and starter instances share a
fraction of a core; a CPU-bound family on one is roughly a fifth of the speed
quoted in the benchmark table. Size the instance to the families you actually
call.

### Deploying it

1. Push the repo to GitHub.
2. Render dashboard -> **New** -> **Blueprint** -> select the repo. Render reads
   `render.yaml` and creates the service.
3. Set `CFBYPASS_POOL` in the dashboard if you use a proxy pool (`sync: false`
   keeps it out of the repo). The key is generated for you; read it from the
   service's Environment tab.
4. First deploy builds the image. Watch the log: the Rust stage prints
   `==> building cfbypass` and takes the bulk of the time.

### Build cost, and the prebuilt-image route

The build compiles the engine from vendored BoringSSL: ~150 minutes cold on
8 vCPU, ~6 minutes warm. Render's builder is smaller and the build has a time
limit, so a from-source deploy can time out on a plan without build cache.

For a development loop, build once and deploy the image:

```bash
docker build -t ghcr.io/<you>/captchabypass:1.0.2 .
docker push ghcr.io/<you>/captchabypass:1.0.2
```

Then point the blueprint at it instead of the Dockerfile:

```yaml
services:
  - type: web
    name: captchabypass
    runtime: image
    image:
      url: ghcr.io/<you>/captchabypass:1.0.2
    healthCheckPath: /healthz
    envVars:
      - key: CFBYPASS_KEY
        generateValue: true
```

A redeploy is then a pull, seconds instead of hours.

### What a small instance handles

| Plan | RAM / CPU | Good for |
|---|---|---|
| Free / Starter | 512 MB / 0.5 | development, the HTTP families, occasional Cloudflare |
| Standard | 2 GB / 1 | steady traffic, Friendly Captcha, the engine under load |
| Pro | 4 GB+ / 2+ | several clients, CPU-bound families in parallel |

The service holds ~64 MB at idle and does not grow with uptime. The engine is a
child process, so its memory is transient: it spikes during a Cloudflare solve
and returns when the process exits.

## TLS in front

Caddy, two lines:

```
captcha.example.com {
    reverse_proxy 127.0.0.1:8077
}
```

nginx:

```nginx
server {
    listen 443 ssl http2;
    server_name captcha.example.com;

    ssl_certificate     /etc/ssl/certs/example.pem;
    ssl_certificate_key /etc/ssl/private/example.key;

    client_max_body_size 1m;

    location / {
        proxy_pass         http://127.0.0.1:8077;
        proxy_http_version 1.1;
        proxy_set_header   Host $host;
        proxy_set_header   X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_read_timeout 120s;
    }
}
```

Allow 120 seconds of read timeout. A solve can legitimately take 40 seconds on a
high-difficulty Friendly Captcha challenge; a 30-second proxy timeout turns a
slow success into a 504.

## Proxy pool

Two ways to supply exits, both accepted at once:

- `CFSOLVE_POOL=pool.txt` — one entry per line, `#` comments allowed.
- `CFBYPASS_POOL=…` — entries inline, comma or newline separated.

Accepted spellings: `host:port`, `host:port:user:pass`,
`user:pass@host:port`, `scheme://user:pass@host:port`, `socks5://…`.

Rotation is round-robin per solve. The pool is in memory; a restart resets the
cursor. Responses echo the exit used under `masked_proxy`, credentials stripped.

There is also per-request selection: `?proxy=pool` draws from the pool,
`?proxy=host:port:user:pass` uses that exit for that request only.

## Health and metrics

| Route | Auth | Purpose |
|---|---|---|
| `/healthz`, `/livez` | public | liveness, `{"ok":true}` |
| `/health`, `/api/status` | required | version, families, pool size, task count, uptime |
| `/stats`, `/api/stats` | required | cgroup CPU and memory, goroutines, GC |

Point the container healthcheck at `/healthz`. Point your uptime monitor at
`/healthz` too; make the authenticated `/health` a separate, less frequent check
so a bad key does not look like an outage.

## Logs

One line per request on stdout:

```
2026-12-12 15:04:01 GET /solve/hcaptcha/pass 200 113ms
```

No request body, no keys, no proxy credentials, no tokens. Ship stdout wherever
you ship the rest of your container logs.

## Scaling

The process is stateless apart from the task table and the transport cache.
Run as many instances as you like behind a load balancer; the only cost is that
each instance keeps its own pool cursor and task table, so a poll must reach the
instance that accepted the task. If that matters, pin a caller to an instance
with sticky sessions, or keep `tasks: 1` per instance.

## Upgrades

Replace the binary, restart, done. There is no migration and no schema. An
in-flight solve is lost on restart; callers see a connection reset and retry.
