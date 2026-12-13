<div align="center">

# CAPTCHABYPASS

**Protocol-first challenge exchange — plain HTTPS, one JSON envelope, a renderer
only when a provider demands one.**

Eleven families. Most are answered over the wire; the ones that return a proof
demand are answered in Chromium over CDP, with the tiles and the canvas read by
a small ONNX sidecar.

[![Go](https://img.shields.io/badge/go-1.26-00ADD8?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)
[![Platform](https://img.shields.io/badge/platform-linux%20%7C%20macOS%20%7C%20windows-lightgrey.svg)](docs/DEPLOYMENT.md)
[![Image](https://img.shields.io/badge/image-multi--stage-informational.svg)](Dockerfile)
[![Tests](https://img.shields.io/badge/tests-102%20passing-brightgreen.svg)](internal)
[![Engine](https://img.shields.io/badge/engine-rust%20%2B%20onnxruntime-orange.svg)](rust/cfsolve)

</div>

> [!IMPORTANT]
> **Educational and authorized testing use only.**
> Point this at systems you own or have written permission to test. Read
> [`DISCLAIMER.md`](DISCLAIMER.md) before you run it, and `SECURITY.md` before
> you deploy it.

---

## Contents

- [What it does](#what-it-does)
- [Supported families](#supported-families)
- [How it works](#how-it-works)
- [Quickstart](#quickstart)
- [API](#api)
- [Response envelope](#response-envelope)
- [Proxies](#proxies)
- [Configuration](#configuration)
- [Minimum system requirements](#minimum-system-requirements)
- [Performance](#performance)
- [What this is not](#what-this-is-not)
- [Project layout](#project-layout)
- [Development](#development)
- [Roadmap](#roadmap)
- [License](#license)

---

## What it does

Most challenge widgets are a client-side handshake with a token at the end. The
widget collects a little state, asks the provider for a challenge, solves it,
and posts the result back for a credential. Everything up to that last step is
written in JavaScript that a machine can read — so it can be spoken directly,
with no renderer involved.

This service speaks those protocols. For each family it sends what the
provider's own client sends, drops the interaction telemetry the server does not
require, and returns the credential in a single JSON object.

It follows one rule without exception: **if the exchange did not produce a real
token, the response says so.** A provider that demands a proof the wire path
cannot answer gets `challenge_required` and the challenge object; the interactive
path then renders the widget and answers it, and only if that also fails does the
caller see the refusal. No invented credentials.

## Supported families

| Family | Status | Typical result |
|---|---|---|
| reCAPTCHA v2 · v3 · invisible · enterprise | ✅ live | `token` |
| hCaptcha · hCaptcha enterprise | ✅ live | `token` / `pass` |
| ALTCHA | ✅ live | counter `payload`, both challenge versions |
| Friendly Captcha | ✅ live | `token` |
| MTCaptcha | ✅ live | `token`, or staged `ct` handle |
| AWS WAF (challenge + verify branches) | ✅ live | token, or staged input |
| Cloudflare Turnstile | ✅ live | `token` |
| Cloudflare clearance | ✅ live | `cf_clearance` + cookie jar |
| Image captcha | ✅ live | `text` |
| Coloured-shapes arithmetic | ✅ live | `answer` (sum, or count) |
| Yandex SmartCaptcha | ⚠️ implemented, no public test key | `failed` on an unknown key |

That is every family the API answers. Turnstile and clearance are
executed by the native engine in `rust/cfsolve`, which deobfuscates the
provider's challenge program and runs it against a captured Safari profile.
Image captchas are read by a CTC model (`cfvision`) and by tesseract after a
five-variant preprocessing sweep; the two readings are compared against the
caller's alphabet and length. reCAPTCHA and hCaptcha grids and canvases are
classified by the same sidecar when a widget refuses the protocol path.

Coloured-shapes captchas never leave the process: hue gating isolates each
colour, contour geometry sorts every blob into a triangle, circle or square,
the digit inside the shape is cropped and normalised, and a one-vs-one SVM over
618 features reads it. The question decides whether the reading is summed or
counted.

## How it works

- **uTLS Chrome fingerprint.** Every provider request presents Chrome's
  ClientHello — cipher order, curves, extensions, GREASE. Stock `crypto/tls`
  presents a Go handshake, which edges score.
- **Connection reuse.** One cached transport per (exit, user agent), fresh
  cookie jar per solve. A warm solve pays no second TLS handshake.
- **Protocol first, renderer when it is demanded.** Each Go family is a set of
  requests. The reCAPTCHA one is two: `anchor` then `reload` with a hand-built
  protobuf body. If the provider answers with a proof demand instead of a token,
  the family rasterises the widget in Chromium over CDP, reads the tiles or the
  canvas with `cfvision`, and answers the challenge.
- **Native engine where a program must run.** Cloudflare's challenge is a
  JavaScript VM the provider rebuilds constantly. `rust/cfsolve` deobfuscates it
  and interprets it against a profile captured from a real browser, so nothing
  is rendered and nothing is guessed.
- **Honest contract.** `ok`, `solved`, `status` — and nothing reported as solved
  that was not.

More detail, including the uTLS gotchas: [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).

## Quickstart

Requires Go 1.26 for the service. The Cloudflare families need the native
engine, which builds with Rust and a C toolchain; the image family needs
tesseract, or `cfvision` with onnxruntime. The grid and canvas paths need a
Chromium build. Nothing here links cgo into the Go binary.

```bash
git clone https://github.com/utkarshdubey2008/CaptchaBypass.git
cd CaptchaBypass

sudo ./scripts/install.sh   # Go, Rust, cmake/clang, tesseract, then every build
# or, with the toolchains already present:
make all                # engine + vision sidecar + ./bin/captchabypass
apt install tesseract-ocr   # only for the tesseract half of the image family
CFBYPASS_KEY=secret CFSOLVE_BIN=rust/cfsolve/target/release/cfbypass ./bin/captchabypass
```

Then:

```bash
curl -s -G localhost:8077/solve/hcaptcha/pass \
  --data-urlencode "sitekey=10000000-ffff-ffff-ffff-000000000001" \
  --data-urlencode "url=https://accounts.hcaptcha.com/demo" \
  -H "X-Api-Key: secret"
```

```json
{
  "ok": true,
  "solved": true,
  "status": "completed",
  "type": "hcaptcha",
  "token": "10000000-aaaa-bbbb-cccc-000000000001",
  "token_len": 36,
  "method": "hcaptcha-direct",
  "elapsed": 0.11
}
```

Docker instead:

```bash
docker build -t captchabypass .
docker run --rm -p 8077:8077 -e CFBYPASS_KEY=secret captchabypass
```

The API reference is served by the binary at `/docs`; the request forms at `/`.

### Deploy on Render (development option)

`render.yaml` is a working blueprint: Docker runtime, a generated
`CFBYPASS_KEY`, health check on `/healthz`, auto-deploy on push.

```text
Render dashboard -> New -> Blueprint -> select the repo -> Apply
```

Two things to know before you use it as a dev box:

- **The first build is slow.** The image compiles the Rust engine from vendored
  BoringSSL. That is ~150 minutes on 8 vCPU and mostly CPU time, not network, so
  a small builder can hit the build timeout. For a fast loop, build the image
  once on your machine, push it to GHCR or Docker Hub, and point the blueprint at
  that image instead of the Dockerfile.
- **Plan sizing.** 512 MB / 0.5 CPU runs the HTTP families and the engine; give
  it 1 GB if you call Friendly Captcha or Cloudflare often. Render instances are
  CPU-fractional, so a CPU-bound family runs several times slower than the
  benchmark table.

The image carries the HTTP families. The grid and canvas paths add Chromium and
the vision models when those routes are called; both are fetched on first use,
never at build time.

## API

Every solve route accepts `GET` and `POST` with the same parameters.
Authentication is `X-Api-Key: $CFBYPASS_KEY`; `Authorization: Bearer`,
`Wuwa-Api-Key`, `Api-Key` and `?key=` are also accepted.

| Route | Family |
|---|---|
| `/solve/recaptcha/pass` | reCAPTCHA, all variants (`mode=recaptcha_v3`, `action=…`) |
| `/solve/hcaptcha/pass` | hCaptcha |
| `/solve/hcaptcha/info` | sitekey configuration |
| `/solve/altcha/pass` | ALTCHA proof-of-work |
| `/solve/friendlycaptcha/pass` | Friendly Captcha proof-of-work |
| `/solve/mtcaptcha/pass` | MTCaptcha |
| `/solve/awswaf/pass` | AWS WAF |
| `/solve/turnstile/pass` | Cloudflare Turnstile |
| `/solve/clearance/pass` | Cloudflare clearance |
| `/solve/captcha/pass` | image captcha (CTC reader, tesseract) |
| `/solve/shapes`, `/owncaptcha` | coloured-shapes arithmetic captcha |
| `/solve/yandex/pass` | Yandex SmartCaptcha |
| `/solve`, `/api/solve` | any family, selected by `type` or `mode` |
| `/api/task`, `/api/task/{id}` | asynchronous queue and poll |
| `/health`, `/stats` | introspection, authenticated |
| `/healthz`, `/livez` | liveness, public |
| `/docs` | the API reference |

Which families are answered here, and which are still open:
[`docs/COVERAGE.md`](docs/COVERAGE.md), or `captchabypass -coverage`.

Common parameters: `sitekey`, `url` (or `host`), `proxy`, `action`, `timeout`.
Short spellings (`/altcha/pass`, `/frc/pass`, `/waf/pass`, `/h-captcha/pass`, …)
work as aliases, so a client written against an older API keeps working.

Full request and response detail: [`docs/API.md`](docs/API.md) or `/docs`.

## Response envelope

One shape for every family. `ok` is the only field a caller must branch on.

```json
{
  "type": "recaptcha",
  "solved": true,
  "ok": true,
  "status": "completed",
  "token": "03AFcWeA5…",
  "token_len": 2553,
  "method": "browserless-reload",
  "elapsed": 0.26
}
```

A staged answer is not a failure, and still returns HTTP 200:

```json
{
  "type": "mtcaptcha",
  "ok": false,
  "status": "challenge_required",
  "challenge_required": true,
  "error": "a challenge was issued instead of a token",
  "detail": { "code": 1200, "code_name": "ok", "ct": "c1(6.…)" }
}
```

| Status | HTTP | Meaning |
|---|---|---|
| `solved` / `completed` | 200 | a real credential was produced |
| `challenge_required` | 200 | the provider wants a stronger proof; `detail` carries it |
| `failed` | 502 | the exchange did not complete; `error` names the stage |
| `running` | 202 | async task accepted |
| `done` / `failed` | — | the task's own final state |
| `not_challenged` | 200 | clearance probe: the origin served the page directly |

A bad request returns 400, a missing or wrong key returns 401, an unknown family
returns 404. `masked_proxy` echoes the exit used, with credentials stripped.

## Proxies

`proxy` is accepted on every route, in the query string or the JSON body. Every
common vendor spelling is normalised:

```bash
curl -s -G localhost:8077/solve/mtcaptcha/pass \
  --data-urlencode "sitekey=$SITEKEY" \
  --data-urlencode "url=$TARGET" \
  --data-urlencode "proxy=198.51.100.24:8080:user:pass"
```

| Form | Example |
|---|---|
| `host:port` | `1.2.3.4:8080` |
| `host:port:user:pass` | `1.2.3.4:8080:user:pass` |
| `user:pass@host:port` | `user:pass@1.2.3.4:8080` |
| full URL | `http://user:pass@1.2.3.4:8080` |
| SOCKS5, with or without auth | `socks5://1.2.3.4:1080` |
| pool selection | `proxy=pool` |

A password containing `@` or `:` survives parsing. Server-side pools rotate
round-robin per solve; the cursor is per process.

## Configuration

| Variable | Default | Meaning |
|---|---|---|
| `CFBYPASS_KEY` | — | single shared secret |
| `CFBYPASS_KEYS` | — | comma-separated list, several clients |
| `ADDR` | `0.0.0.0:8077` | listen address |
| `CFSOLVE_POOL` | `pool.txt` | proxy pool file |
| `CFBYPASS_POOL` | — | inline pool entries, same formats |
| `FC_WORKERS` | CPU count, capped at 8 | Friendly Captcha block workers |
| `CFBYPASS_UA` | Chrome 139 | user agent presented to providers |
| `CFBYPASS_DOCS` | embedded | serve the reference from a file instead |
| `CFSOLVE_BIN` | auto-located | path to the native engine binary |
| `CFSOLVE_PROFILE` | embedded | browser profile JSON to replay instead |
| `TESSERACT_BIN` | `tesseract` on PATH | OCR binary for the image family |
| `CFSOLVE_VISION_BIN` | auto-found | vision sidecar |
| `ORT_DYLIB_PATH` | auto | onnxruntime shared library |
| `CFSOLVE_CHROME` | auto-found | Chromium for the interactive paths |

With no key set the service is open to anyone who can reach the port. That is a
local-development default, not a deployment. Copy [`.env.example`](.env.example)
and set a key before the listener faces the internet.

## Minimum system requirements

**Build**

| Item | Minimum |
|---|---|
| Go | 1.26 |
| RAM | 2 GB (toolchain + linker) |
| Disk | 500 MB (module cache, build cache) |
| C toolchain | required for the engine (cmake, clang, perl, cc) |
| Rust | 1.98.0 (pinned in `rust/cfsolve/rust-toolchain.toml`) |
| OS / arch | anything Go targets: linux, macOS, windows, amd64, arm64 |

**Runtime**

| Item | Minimum | Recommended |
|---|---|---|
| CPU | 1 vCPU | 2 vCPU general, 4–8 for CPU-bound families |
| RAM | 64 MB | 256 MB |
| Disk | 25 MB | 50 MB |
| Network | outbound TCP 443 + DNS | same, plus a proxy pool if you need one |
| tesseract | only for `/solve/captcha` | `tesseract-ocr` package |
| onnxruntime | only for the grid, canvas and OCR paths | fetched by the sidecar on first use |
| Chromium | only for interactive reCAPTCHA / hCaptcha | `chromium` package, headless |
| Inbound | one port (default 8077) | behind a TLS terminator |
| libc | glibc, for tesseract and the engine | `debian:bookworm-slim` |
| Static Go binary | no cgo, no runtime deps | ships beside the engine |

Memory does not grow with uptime. The Go binary is ~14 MB, the engine another
~23 MB and the vision sidecar ~4.5 MB on disk, the transport cache holds at most
24 entries, and the task map is pruned hourly. A 512 MB container is generous;
128 MB is enough for a smoke test once tesseract is installed.

The model-backed paths are the only ones with real footprint, and they are
loaded on demand, one process at a time:

| Path | Adds | Peak |
|---|---|---|
| `/solve/captcha` with the CTC reader | 15 MB model, 80–200 MB resident | ~250 MB |
| reCAPTCHA grid | Chromium ~250 MB + 20 MB tile model | ~1.5 GB transient |
| hCaptcha canvas | Chromium ~250 MB + 210 MB CLIP pair | ~900 MB transient |

Nothing is downloaded at build time; Chromium and the models are fetched the
first time a request needs them, so an idle service stays at ~64 MB.

CPU is the only dimension that matters for throughput. Every family is
network-bound except three:

- **Friendly Captcha** mines blocks in parallel. Throughput scales with cores
  and inversely with the site's difficulty; a 160-difficulty puzzle takes ~2.5 s
  on 8 cores, ~5 s on 4, ~9 s on 2.
- **ALTCHA**, first version, is a single-thread digest loop, fast in absolute
  terms (tens of milliseconds at the usual difficulty) and unaffected by core
  count.
- **ALTCHA**, second version, derives a PBKDF2 key per counter and compares it
  against a published prefix, so the work is `counters × cost` hashes. The scan
  is split across cores; measured here at **≈410 000 counters/s on 8 vCPU**
  (`cost=10`, `keyLength=32`, `BenchmarkMineV2`), so the half-million counters a
  typical block asks for land in ~1.2 s. Raise `workers` only if the host has
  the cores; above 16 there is no further gain.

The remaining families are a couple of round trips and cost almost no CPU.

## Performance

Measured on the machine below, one request per family, no retries, direct egress
(no proxy), warm service.

**Benchmark host**

| | |
|---|---|
| CPU | 8 vCPU, AMD EPYC-Rome, 1 thread per core |
| RAM | 15 GiB |
| OS | Ubuntu, kernel `7.0.0-48-generic`, x86_64 |
| Runtime | Go 1.26, static build, `FC_WORKERS=4` |
| Network | single-tenant KVM VPS, datacenter egress, no proxy |
| Method | `curl` wall clock around the request; `elapsed` read from the envelope |

| Family | Wall | Service `elapsed` | Outcome |
|---|---|---|---|
| reCAPTCHA v2 checkbox | 0.29 s | 0.26 s | token, 2 553 chars |
| reCAPTCHA v3 | 0.23 s | 0.19 s | token, 2 084 chars, flow `q` |
| hCaptcha direct | 0.13 s | 0.11 s | `pass` |
| ALTCHA, first version | 0.04 s | 0.03 s | counter 21 956 |
| ALTCHA, second version | 0.04 s | <0.01 s | PBKDF2 counter 10, live parameter block |
| Friendly Captcha | 2.58 s | 2.47 s | solved, 45 blocks, difficulty 158 |
| MTCaptcha | 0.12 s | 0.10 s | `challenge_required`, real `ct` |
| AWS WAF, challenge branch | 0.10 s | 0.08 s | `challenge_required`, 618-char input |
| AWS WAF, verify branch | 0.49 s | 0.43 s | `challenge_required`, 618-char input |
| Cloudflare Turnstile | 6.81 s | 6.79 s | token, 752 chars |
| Cloudflare clearance | 11.75 s | 11.60 s | `cf_clearance` + 2 cookies |
| Image captcha | 3.21 s | 3.18 s | `K7m2Q`, 89.7 confidence |
| Yandex SmartCaptcha | 0.21 s | 0.19 s | `failed`: `check returned no JSON (status 403)` |

Two rows deserve a note rather than a number:

- **Yandex** has no public test key that answers outside its own widget origin.
  The row records a real refusal instead of a guess.
- **ALTCHA** has no central challenge service — sites mint their own. The row is
  a 1 000 000-maxnumber challenge mined through the production path.

What moves these numbers: exit reputation, the site's difficulty setting, TLS
handshake cost on a cold transport, and available CPU. What does not: the
response encoding, the envelope, or the number of families installed.

Reproduce:

```bash
for f in hcaptcha mtcaptcha awswaf; do
  /usr/bin/time -f "$f %e s" curl -s -o /dev/null -G localhost:8077/solve/$f/pass \
    --data-urlencode "$PARAMS" -H "X-Api-Key: $KEY"
done
```

The authoritative table, with what each outcome means, is in `/docs#latency`.

## What this is not

- **Not a hosted solver farm.** There is no account, no queue in the cloud and
  no third-party API in the path. Everything runs in your process tree.
- **Not a general scraping framework.** It answers challenges. What you do with
  the credential is your application.

The renderer is a fallback, not the strategy: protocol paths run first, and
Chromium is launched only when a provider answers with a proof demand. The NLP
pipelines behind the grid, canvas and OCR readers — models, preprocessing,
thresholds — are written up in [`docs/OCR.md`](docs/OCR.md) and
[`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md).
- **Not a scraping framework.** It answers challenges. What you do with the
  credential is your application.
- **Not a hosted service.** There is no account, no dashboard, no billing. It is
  a binary you run.

## Project layout

```
cmd/captchabypass/        entry point, family registration, healthcheck
rust/cfsolve/             native Cloudflare engine (vendored, MIT)
rust/frontend/cfbypass.rs JSON front end copied in at build time
scripts/build-rust.sh     engine build, --track re-syncs upstream
scripts/fetch-fixtures.sh sample images into testdata/external, on demand
internal/api/             routes, middleware, auth, async task table, assets
internal/engine/          the seam: locate the binary, run it, parse the JSON
internal/envelope/        the one JSON shape every route returns
internal/registry/        type and route-spelling lookup
internal/proxy/           pool parsing, rotation, redaction
internal/httpx/           uTLS Chrome hello, transport cache, SOCKS5
internal/families/        one package per family, tests beside them
internal/browser/         CDP client, page handles, target sessions
internal/vision/          sidecar calls, model and runtime downloads
internal/coverage/        family coverage table, checked against the registry
rust/cfsolve/             Cloudflare engine (vendored, pinned)
rust/vision/              ONNX sidecar: tiles, CLIP, CTC OCR
docs/                     API, architecture, deployment, OCR, coverage
```

| Package | Lines | Responsibility |
|---|---|---|
| `internal/families/*` | ~5 000 | wire protocols, engine, vision, browser |
| `internal/engine` | ~250 | engine discovery, profile, one JSON result |
| `internal/api` | ~1 000 | HTTP surface, docs, tasks |
| `internal/httpx` | ~400 | TLS fingerprint, connection reuse |
| `internal/proxy` | ~250 | every vendor spelling |
| `internal/{envelope,registry,config}` | ~500 | contract, lookup, settings |
| `internal/browser` | ~900 | CDP transport, widget frames, input |
| `internal/vision` | ~400 | sidecar protocol, asset downloads |

## Development

```bash
make rust      # cargo build --release, writes rust/cfsolve/target/release/cfbypass
make vision    # cargo build --release, writes rust/vision/target/release/cfvision
make all       # rust + vision + Go
make test      # unit tests, no network
make vet       # go vet ./...
make fmt       # gofmt -w cmd internal
make docker    # docker build -t captchabypass:1.0.2 .
make smoke     # hit a running instance
```

The test suite covers the encodings each family depends on: the reCAPTCHA
protobuf fields and `encodeCO` form, the ALTCHA digest loop, the Yandex
leading-zero-bit test, the AWS WAF interstitial parse and host shapes, the
Friendly Captcha threshold curve and answer layout, MTCaptcha scalar readers,
the image pipeline (threshold split, speckle removal, connected-component
segmentation, variant sweep), the Turnstile staging decision, proxy
normalisation for every spelling, envelope state mapping, registry alias
resolution, and the API's auth and routing rules. Nothing in the suite touches
the network.

A family change needs a fixture test that proves the wire encoding, not just
"no error was returned". See [`CONTRIBUTING.md`](CONTRIBUTING.md).

## Roadmap

- [x] Eleven families: seven pure-HTTP, two native-engine, one OCR, one
  in-process vision, plus the interactive grid/canvas fallback for reCAPTCHA
  and hCaptcha
- [x] uTLS Chrome fingerprint, cached transports
- [x] Proxy pool, every vendor spelling, inline selection
- [x] Async task table with poll route
- [x] Embedded API reference and landing page
- [x] Docker image, compose stack, CI on both forges
- [ ] Cloudflare: keep the engine pinned to the current challenge build
- [ ] Yandex: a live sitekey to pin the `rdata` envelope against
- [ ] AWS WAF: `/voucher` schema for the captcha branch
- [ ] Prometheus exposition on `/metrics`
- [ ] Per-key quotas and usage counters

## Contributing

Issues and pull requests are welcome — see
[`CONTRIBUTING.md`](CONTRIBUTING.md), [`SECURITY.md`](SECURITY.md) and
[`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md).

Before opening a family request: if it needs a rendering browser, it will be
declined. Say so up front and save us both the round trip.

## Disclaimer

**For education, security research, and authorized testing only.** You are
responsible for having permission to test the systems you point this at, for
following each provider's terms, and for the law where you live. The software
comes with no warranty and no liability. The long version is in
[`DISCLAIMER.md`](DISCLAIMER.md).

## License

MIT — see [`LICENSE`](LICENSE). Copyright © 2026 utkarshdubey2008.
