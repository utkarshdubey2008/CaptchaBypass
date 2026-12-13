# Changelog

All notable changes to this project are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

- README's family section is now a status table plus one collapsible block per
  family: what to send, what comes back, what it costs, and whether it needs an
  image model. A new "With and without a model" section states both install
  profiles, the measured footprint of each, and which one to start with.

### Added

- Five more fixture images in `scripts/fetch-fixtures.sh`: the grid hint and the
  four Temu drag pieces. The cache now covers eighteen files, all decoded by
  `TestExternalFixturesDecode` on a machine that has run the script.

## [1.0.2] — 2026-12-13

### Added

- ALTCHA second-version challenges. The provider moved from publishing a
  digest of `salt+counter` to publishing a parameter block; the solver derives a
  PBKDF2 key from `nonce||counter` (big-endian, four bytes) and scans counters
  until the derived key carries the published `keyPrefix`. The scan is split
  across workers by stride, allocates nothing per attempt, and the parameter
  block is echoed back byte for byte because the site signs its exact form.
  Measured at ~410 000 counters/s on 8 vCPU at `cost=10`, `keyLength=32`.
  `workers` and `maxnumber` are accepted on the same route; the first version is
  unchanged.
- `docs/API.md` now documents the visual branch (`mode=visual` returns `key`,
  `iv` and `context`) and the ALTCHA fields.
- Family coverage table (`internal/coverage`, `docs/COVERAGE.md`) and a
  `captchabypass -coverage` report. Forty known families, each marked `done`,
  `partial`, `not-started` or `out-of-scope`, with the open branch named in the
  note. Two tests hold it in place from both directions: a family that
  registers without a row fails, and a row that claims work the registry no
  longer answers fails too.
- The AWS WAF visual branch now parses its own material instead of reusing the
  silent branch's view of it. The visual interstitial carries the same
  `gokuProps` state, but the three fields travel as separate request
  parameters, so a request with `mode=visual` fetches the page, returns `key`,
  `iv` and `context` in one staged answer and names any that are missing.
  No token is invented: the branch ends in a puzzle answer and hands off.
- `scripts/fetch-fixtures.sh` pulls thirteen public sample images into
  `testdata/external/`, which is ignored by git. `TestExternalFixturesDecode`
  runs the real decoder over whatever is cached and skips on a clean checkout,
  so real JPEG and paletted PNG dimensions reach the decode path without
  vendoring another vendor's assets.

## [1.0.1] — 2026-12-13

### Added

- Coloured-shapes arithmetic family (`shapes`, `owncaptcha`,
  `coloured_shapes`, `shape_math`) on `/solve/shapes`. Hue gating isolates a
  colour, morphology settles the blobs, contour geometry sorts each one into a
  triangle, circle or square, and the digit inside the shape is cropped,
  normalised to 20×28 and read by a one-vs-one SVM over 618 features whose
  support vectors ship as a 116 KiB embedded asset. The question picks between
  summing the digits and counting the shapes.
- Every step of that pipeline is Go: HSV conversion on OpenCV's 0–180 hue
  scale, erosion and dilation with the ellipse and rect kernels OpenCV uses,
  Moore-neighbour contours, `CHAIN_APPROX_SIMPLE` collapse, moments by Green's
  theorem, closed-ring Douglas-Peucker, area resampling with fractional
  coverage. No cgo, no OpenCV, no Python, no model download.
- `candidates` in the shapes response: the neighbour ladder (±1…±8 for a sum,
  ±1 and ±2 for a count) that a verifier allowing re-submission is retried
  with.

## [1.0.0] — 2026-12-12

First release.

### Added

- Ten families: reCAPTCHA (v2, v3, invisible, enterprise), hCaptcha (including
  enterprise), ALTCHA, Friendly Captcha, Yandex SmartCaptcha, MTCaptcha, AWS WAF
  (challenge and verify branches), Cloudflare Turnstile, Cloudflare clearance and
  image captchas.
- Native Cloudflare engine in `rust/cfsolve`: the challenge program is
  deobfuscated and interpreted against an embedded Safari profile, so Turnstile
  and clearance are answered without a renderer. Built by `make rust`.
- Image captcha family: a CTC reader (`cfvision`, the ddddocr common model),
  five preprocessing variants, four page-segmentation modes and
  connected-component glyph segmentation over tesseract. The neural reading wins
  when it fits the caller's alphabet and length.
- Interactive fallback for reCAPTCHA and hCaptcha: Chromium over CDP, tile-grid
  classification through the ONNX tile model, and CLIP prompt ensembling for the
  hCaptcha canvas. Both fall back to the HTTP paths first and only launch a
  browser when a token is demanded.
- One static Go binary, no cgo. Two helper processes are optional and launched
  on demand: the Cloudflare engine and the vision sidecar. Model files and
  Chromium are fetched the first time a path needs them, never at build time.
- Chrome-fingerprinted TLS through uTLS on every provider request, with a fresh
  ClientHello spec per connection and ALPN pinned to `http/1.1`.
- Cached connection pools per (proxy, user agent); a solve pays one handshake.
- Proxy pool accepting every common vendor spelling, rotating per request, with
  per-request selection through the `proxy` parameter.
- Single JSON envelope across every route. `challenge_required` is a first-class
  outcome and always HTTP 200; no credential is ever reported that the provider
  did not grant.
- Synchronous solve routes in both GET and POST form, short spellings included,
  plus an asynchronous task queue with a poll route pruned hourly.
- API reference and landing page embedded in the binary, served at `/docs` and
  `/`.
- 60 unit tests pinning the wire encoding of every family, the image pipeline,
  the Turnstile staging decision, the proxy parser, the envelope contract, the
  registry and the HTTP surface. None of them touch the network.
- Multi-stage Dockerfile: the engine is compiled in a Rust stage, the service in
  a Go stage, and the runtime is `debian:bookworm-slim` with tesseract and a CA
  bundle, running as an unprivileged user.
- Compose stack, GitLab CI, `render.yaml`, and a `-healthcheck` flag so a
  container runtime needs no shell inside the image.
- `/health` reports the resolved engine path and whether tesseract was found.
- `not_challenged` status on the clearance route: the origin served the page
  directly, so the response says no cookie was needed.
- Engine tooling routes: `/deobfuscate`, `/prepare`, `/first-payload`,
  `/capture/start`, `/capture/stop`, and `/api/artifacts/{path}`. One artifact
  directory, served back over HTTP, with path escapes rejected.
- `capture-proxy` ships beside the engine binary; `CFSOLVE_CAPTURE_BIN`
  overrides the path.
- `scripts/install.sh`: system packages, Go 1.26, Rust, tesseract, then both
  builds.
- `docs/OCR.md`: preprocessing pipeline, measured accuracy, and the retry math.

### Notes

- reCAPTCHA and hCaptcha image grids are still reported as `challenge_required`:
  classifying them needs a vision model, and inventing an answer is worse than
  saying so.
- Yandex SmartCaptcha is implemented and returns an honest failure without a
  live sitekey; no public test key exists outside its own widget origin.

[1.0.1]: https://github.com/utkarshdubey2008/CaptchaBypass/releases/tag/v1.0.1
[1.0.0]: https://github.com/utkarshdubey2008/CaptchaBypass/releases/tag/v1.0.0
[1.0.2]: https://github.com/utkarshdubey2008/CaptchaBypass/releases/tag/v1.0.2
