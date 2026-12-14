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
- [With and without a model](#with-and-without-a-model)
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

CaptchaBypass is a self-hosted HTTP API for testing CAPTCHA integrations on systems you control. Responses distinguish completed results from challenges that still need input.

## Supported families

The API lists 11 families. Expand a family below for its limits.

| Family | Route | Image model? | Typical result |
|---|---|---|---|
| reCAPTCHA v2 · v3 · invisible · enterprise | `/solve/recaptcha/pass` | only if the widget demands a grid | `token` |
| hCaptcha · enterprise | `/solve/hcaptcha/pass` | only if the widget demands a canvas | `token` / `pass` |
| ALTCHA, both challenge versions | `/solve/altcha/pass` | no | counter `payload` |
| Friendly Captcha | `/solve/friendlycaptcha/pass` | no | `token` |
| MTCaptcha | `/solve/mtcaptcha/pass` | only for its text gate, which is open | staged `ct` + `image_base64` |
| AWS WAF | `/solve/awswaf/pass` | no | `token`, or staged input |
| Cloudflare Turnstile | `/solve/turnstile/pass` | no (native engine) | `token` |
| Cloudflare clearance | `/solve/clearance/pass` | no (native engine) | `cf_clearance` + cookies |
| Image captcha | `/solve/captcha/pass` | tesseract, or the CTC reader | `text` |
| Coloured-shapes arithmetic | `/solve/shapes` | no (embedded SVM) | `answer` |
| Yandex SmartCaptcha | `/solve/yandex/pass` | no | `token`, or an honest failure |

<details>
<summary><b>reCAPTCHA</b> — <code>/solve/recaptcha/pass</code></summary>

- **Spellings:** `recaptcha`, `recaptcha2`, `recaptcha3`, `recaptcha_v2`,
  `recaptcha_v3`, `recaptcha_invisible`, `recaptcha_enterprise`.
- **Send:** `sitekey`, `url`, and for v3 `action` (default `submit`).
  `mode=recaptcha_v3` selects the score flow.
- **Without a model:** the protocol path is two requests — a session on
  `anchor`, then `reload` with a hand-built protobuf body. That is enough for
  every variant that does not show tiles; the returned token verified against
  Google's own `siteverify` during the test sweep.
- **With a model:** when the provider answers the reload with a proof demand
  instead, the family rasterises the widget in headless Chromium, reads the
  tiles with the vision sidecar and answers them. That path costs a browser
  (~1.5 GB transient) and a 20 MB tile model.
- **Note:** `browser=false` disables the interactive fallback, so a proof
  demand comes back as `challenge_required` instead of a Chromium launch.

</details>

<details>
<summary><b>hCaptcha</b> — <code>/solve/hcaptcha/pass</code></summary>

- **Spellings:** `hcaptcha`, `h-captcha`, `hcaptcha_enterprise`.
- **Send:** `sitekey`, `url`, optional `rqdata`.
- **Without a model:** an encrypted challenge is requested and answered
  directly, which returns the pass token — 36 characters, the shape hCaptcha
  issues when it is satisfied. Verified against `api.hcaptcha.com/siteverify`
  during the sweep (`success: true`).
- **With a model:** a canvas prompt (the "pick the animal" pair) needs the CLIP
  pair in the sidecar, around 210 MB, plus Chromium.
- **Also:** `/solve/hcaptcha/info` returns sitekey configuration without
  solving anything.

</details>

<details>
<summary><b>ALTCHA</b> — <code>/solve/altcha/pass</code>, both versions</summary>

- **Send:** `challenge` (the JSON the page received, bare or base64),
  `challenge_url` (the site's own endpoint), or let the page's challenge arrive
  in the body.
- **Version one** publishes a digest of `salt+counter`; the solver scans
  counters until the digest matches.
- **Version two** publishes a parameter block instead — nonce, salt, cost, key
  length, key prefix — and the answer is the counter whose PBKDF2 key starts
  with that prefix. The parameter block is echoed back byte for byte, because
  the site signs its exact form.
- **Tuning:** `workers` (scan threads, capped at 16), `maxnumber` (counter
  ceiling).
- **No shared endpoint.** Every site mints its own challenge, so this family is
  always pointed at `challenge_url` or fed the object.

</details>

<details>
<summary><b>Friendly Captcha</b> — <code>/solve/friendlycaptcha/pass</code></summary>

- **Send:** `sitekey` (or a ready-made `puzzle`), optional `endpoint`.
- **How:** the puzzle is fetched from the widget's own API, then blocks are
  mined in parallel until the difficulty target is met.
- **Cost:** genuinely CPU-bound — 45 blocks at difficulty 158 took ~1.9 s on
  8 vCPU, ~2.5 s in the benchmark run, ~5 s on 4 cores, ~9 s on 2.
- **Tuning:** `workers`, capped by `FC_WORKERS`.

</details>

<details>
<summary><b>MTCaptcha</b> — <code>/solve/mtcaptcha/pass</code> (partial)</summary>

- **Send:** `sitekey`, `url`. Demo pair:
  `MTPublic-KzqLY1cKH` on `https://2captcha.com/demo/mtcaptcha`.
- **What is exact:** the challenge exchange and the fold proof-of-work. The
  fold was reversed from the live widget bundle and checked byte-exact against
  it — wrong alphabet and wrong per-sitekey `tsh` were the two real bugs, not
  the arithmetic. A request with the correct fold answer passes the first gate.
- **What is open:** the 4–7 character image text. The widget will not issue a
  token without it, and there is no protocol shortcut — brute-forcing six
  characters is ~5.7e10 attempts. The family therefore returns
  `challenge_required` with the real `ct`, the `image_base64` and the gate map,
  which is honest about where it stops.
- **Status:** `partial` in the coverage table.

</details>

<details>
<summary><b>AWS WAF</b> — <code>/solve/awswaf/pass</code></summary>

- **Send:** `url`, or `host` plus `region` for the token host.
- **Silent branch:** the interstitial's `gokuProps` state is parsed and the
  challenge program is answered, which mints an `aws-waf-token`.
- **Visual branch:** `mode=visual` returns the three parameters the captcha
  endpoint wants — `key`, `iv`, `context` — as one staged answer and names any
  that the page did not carry. No token is invented; the branch hands off.
- **Live state:** a real page (redfin.com) staged a 622-character input with
  `needs: [signals, checksum, solution_data]`. The visual branch has not been
  found live yet, which is why the table says `partial`.

</details>

<details>
<summary><b>Cloudflare Turnstile</b> — <code>/solve/turnstile/pass</code></summary>

- **Send:** `sitekey`, `url`, optional `cdata` and `action`.
- **How:** the native engine in `rust/cfsolve` deobfuscates the challenge
  program and runs it against a captured Safari profile. Nothing is rendered.
- **Note:** the engine is the same binary that answers clearance, so installing
  one installs both.

</details>

<details>
<summary><b>Cloudflare clearance</b> — <code>/solve/clearance/pass</code></summary>

- **Send:** `url` of the protected page, optional `proxy`.
- **Returns:** `cf_clearance` plus the cookie jar from the same exchange, and
  the user agent it was issued to.
- **Important:** the cookie is bound to that user agent and to the exit IP.
  Replay it with the `user_agent` field from the response, from the same egress.
- **Note:** an origin that answers without a challenge returns
  `not_challenged` rather than a fake cookie.

</details>

<details>
<summary><b>Image captcha</b> — <code>/solve/captcha/pass</code></summary>

- **Send:** `image_base64`, `image_url`, or a raw body; optionally `length`
  and `whitelist` so a reading outside the expected alphabet is rejected.
- **Readers:** tesseract after a five-variant preprocessing sweep, and the CTC
  reader in `cfvision` when it is built. They are compared, not blended: an
  in-alphabet CTC reading at ≥ 50 % confidence wins outright, otherwise exact
  length, longest reading and confidence decide.
- **No model at all?** Then tesseract alone. It is the weakest link in the
  project on distorted text — see [`docs/OCR.md`](docs/OCR.md) for the measured
  numbers and the retry math before you size anything.
- **Engine choice:** `engine=ddddocr` or `engine=tesseract`.

</details>

<details>
<summary><b>Coloured-shapes arithmetic</b> — <code>/solve/shapes</code></summary>

- **Send:** `question` (or `q`), plus the raster.
- **How:** hue gating isolates a colour, morphology settles the blobs, contour
  geometry sorts each into a triangle, circle or square, and the digit inside
  is cropped, normalised to 20×28 and read by a one-vs-one SVM over 618
  features whose support vectors ship as a 116 KiB asset.
- **No image model, no download, no cgo.** The SVM is a linear classifier
  exported from sklearn; nothing is inferred by a neural network.
- **Returns:** `answer`, `operation`, `colour`, `shape`, `detail`, `reads`, and
  a `candidates` neighbour ladder for verifiers that allow re-submission.

</details>

<details>
<summary><b>Yandex SmartCaptcha</b> — <code>/solve/yandex/pass</code></summary>

- **Send:** `sitekey`, `url`.
- **State:** implemented and honest. There is no public test key that answers
  outside Yandex's own widget origin, so the response on an unknown key is
  `failed` with the provider's real status, not a guessed token.
- **PoW:** when the check response carries a `pow` block, it is solved and
  returned in `detail` alongside the challenge.

</details>

The wider checklist — every family this service knows about, including the 29
it does not answer — is [`docs/COVERAGE.md`](docs/COVERAGE.md), or
`captchabypass -coverage`. Two tests keep it honest in both directions.

## With and without a model

**Without the vision sidecar:** Start here for non-image tests. Tesseract is a separate OCR option. Coloured-shapes arithmetic uses a small bundled classifier.

**With the vision sidecar:** The image features use more memory, especially when Chromium is involved. See [OCR notes](docs/OCR.md) for accuracy and [deployment](docs/DEPLOYMENT.md) for sizing.

## How it works

The Go service exposes the HTTP API. Some families use a separate native engine; visual workloads can use an optional vision sidecar. See [architecture](docs/ARCHITECTURE.md) for details.

## Quickstart

Use a **VPS with at least 1 GB of RAM** for regular use. Plan on **2 GB or more** for browser-based image workloads. For a quick demo or API smoke test, try the [Render Free plan](https://render.com/docs/free).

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

### Try Render Free

Render Free is a good option for a demo or a light smoke test. Free services spin down when idle, so the first request can be slow. Use a VPS for regular use or browser-based image workloads. See [deployment](docs/DEPLOYMENT.md) for hosting details.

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
| RAM | 256 MB | 1 GB for regular use, 2 GB for browser workloads |
| Disk | 25 MB | 50 MB |
| Network | outbound TCP 443 + DNS | same, plus a proxy pool if you need one |
| tesseract | only for `/solve/captcha` | `tesseract-ocr` package |
| onnxruntime | only for the grid, canvas and OCR paths | fetched by the sidecar on first use |
| Chromium | only for interactive reCAPTCHA / hCaptcha | `chromium` package, headless |
| Inbound | one port (default 8077) | behind a TLS terminator |
| libc | glibc, for tesseract and the engine | `debian:bookworm-slim` |
| Static Go binary | no cgo, no runtime deps | ships beside the engine |

Approximate memory peaks from previous runs:

| Path | Adds | Peak |
|---|---|---|
| `/solve/captcha` with the CTC reader | 15 MB model, 80–200 MB resident | ~250 MB |
| reCAPTCHA grid | Chromium ~250 MB + 20 MB tile model | ~1.5 GB transient |
| hCaptcha canvas | Chromium ~250 MB + 210 MB CLIP pair | ~900 MB transient |

An idle service uses much less memory than these peaks. Proof-of-work performance also depends on available CPU.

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

This is a self-hosted tool for testing CAPTCHA integrations. It does not provide a hosted service or a scraping framework.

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
