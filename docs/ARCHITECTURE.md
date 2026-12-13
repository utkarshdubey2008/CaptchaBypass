# Architecture

The service is one Go process with one listener. At rest there is no browser
subprocess, no resident model, no queue worker and no database. The grid and canvas paths
launch Chromium on demand and release it when the solve ends. A solve is a bounded
sequence of HTTPS requests, and everything else exists to route, describe, or
meter that sequence.

```
              ┌──────────────────────────────────────────────────────┐
 caller  ──► │ cmd/captchabypass                                    │
              │   config.Load()   registry.Register(11 families)      │
              └───────────────────────┬──────────────────────────────┘
                                      │
              ┌───────────────────────▼──────────────────────────────┐
              │ internal/api                                         │
              │   routing · auth · CORS · logging · task table       │
              │   request flattening (GET query + POST body)         │
              └───────┬──────────────────────────────┬───────────────┘
                      │ registry.Request             │ embedded assets
        ┌─────────────▼──────────────┐        ┌──────▼─────────┐
        │ internal/families/<name>   │        │ /  /docs       │
        │   one wire protocol each   │        └────────────────┘
        └──────┬──────────────┬──────┘
               │              │ child process, JSON on stdout
               │        ┌─────▼──────────────────────────────────┐
               │        │ internal/engine                        │
               │        │   rust/cfsolve  ·  Turnstile, clearance │
               │        │   rust/vision   ·  tiles, CLIP, OCR     │
               │        │   tesseract     ·  image captchas       │
               │        │   Chromium/CDP  ·  widget challenges    │
               │        └────────────────────────────────────────┘
               │
        ┌──────▼─────────────────────┐        ┌──────────────────┐
        │ internal/httpx             │◄───────┤ internal/proxy   │
        │   uTLS Chrome hello        │        │   pool + rotate  │
        │   transport cache          │        └──────────────────┘
        └─────────────┬──────────────┘
                      │
        ┌─────────────▼──────────────┐
        │ internal/envelope          │  one JSON shape for every route
        └────────────────────────────┘
```

## The path of one solve

1. **Route.** `/solve/{family}[/pass]` or `/solve?type=`. A tail of `pass` sets
   the status word the caller gets back; both spellings run the same code.
2. **Flatten.** Query parameters and a JSON or form body are merged into one
   `map[string]string`; the body wins on a collision. `registry.Request` is the
   typed view of that map.
3. **Authorise.** `X-Api-Key`, `Wuwa-Api-Key`, `Api-Key`,
   `Authorization: Bearer`, or `?key=`. With no configured keys the check is a
   no-op — a deliberate local-development default.
4. **Pick an exit.** An inline `proxy` parameter is parsed and used; the literal
   value `pool` (or no parameter) draws the next entry from the server-side pool.
5. **Borrow a client.** `httpx.Borrow(proxy, ua)` returns a cached transport for
   that (exit, user agent) pair with a fresh cookie jar. A cold borrow pays one
   TLS handshake; every later solve on the same pair pays none.
6. **Speak the protocol.** The family package builds exactly the requests the
   provider's own client builds, minus the interaction telemetry a server does
   not require.
7. **Describe.** The family returns an `envelope.Envelope`. `Done(start)` stamps
   `elapsed`; `HTTPStatus()` maps the outcome to a code.
8. **Discard on fault.** A transport error drops the cached transport so the
   next caller does not inherit a half-open connection.

## The native engine

Seven families are HTTP exchanges a Go program can write end to end, and that
number is the floor rather than the whole list: `internal/coverage` carries
every family this service knows about, with the ones answered here marked
`done` and the open work marked with the branch that is missing. `captchabypass
-coverage` prints the same table. Cloudflare
is different: the interstitial ships a program that fingerprints the connection
through dozens of instrumented browser APIs, and the cookie is issued only when
that program has run and agreed with the server.

`rust/cfsolve` handles it. It parses the obfuscated script with an Oxc AST, runs
the deobfuscator, builds the payload field map, then interprets the program
against a profile captured from a real browser. The result is a widget token or
a `cf_clearance` cookie, with no renderer involved.

`internal/engine` is the seam: it locates the binary, materialises the embedded
profile to a temp file, runs one task, and parses the single JSON object the
front end prints on its last stdout line. The binary is found through
`CFSOLVE_BIN`, next to the service binary, in the checkout, at
`/opt/cfbypass/cfbypass`, or on `PATH` — in that order.

The next child process is `cfvision` (`rust/vision`), a small Rust sidecar that
dlopen()s `libonnxruntime.so` and speaks one JSON object each way. It owns three
models and picks the model from the subcommand:

- `tiles` — the 14-class grid classifier, 224×224 letterboxed tiles.
- `clip` — MobileCLIP-S0 image and text towers with prompt ensembling, used for
  the hCaptcha canvas, where the task names a category instead of a tile class.
- `ocr` — the ddddocr CTC reader over an 8,210-entry charset, fed a Lanczos
  resize to height 64.

The image family asks `ocr` first and compares its reading against tesseract,
driven with a generated PNG per candidate. Five preprocessing variants and four
segmentation modes are scored, then glyph segmentation takes over if the
whole-word sweep is weak.

The shapes family is the one path that touches no sidecar at all. Hue bands
isolate a colour, morphology settles the blobs, contour geometry promotes each
one to triangle, circle or square, and the digit inside the shape is cropped,
normalised to 20×28 and read by an SVM whose support vectors ship as a 116 KiB
embedded asset. Everything — masks, kernels, resampling, the classifier — is
Go.

The interactive paths are plain Go: `internal/browser` is a CDP client over a
WebSocket, `internal/families/recaptcha` and `internal/families/hcaptcha` drive
the widget. Chromium is launched on demand, the widget's `<script>` is served by
intercepting the top-level document at the caller's origin, and cross-origin
widget frames are addressed through attached target sessions. Screenshots go to
`cfvision` for the same models, so a rendered widget and a headless HTTP solve
share the classification code.

## Why uTLS

Provider edges score the TLS handshake. Stock `crypto/tls` presents a Go
ClientHello — a different cipher order, a different curve preference, no GREASE,
no ALPN set a browser would send. `internal/httpx` builds a Chrome hello per
connection through uTLS.

Two rules are load-bearing:

- **A fresh spec per connection.** uTLS mutates the `ClientHelloSpec` it is
  handed. Sharing one across connections corrupts every handshake after the
  first, which shows up as `malformed HTTP response` or `tls: handshake
  failure` on the second request.
- **ALPN pinned to `http/1.1`.** The transport frames HTTP/1.1. Advertising
  `h2` makes the peer answer HTTP/2 and the framing breaks. The rest of the
  hello is untouched.

## Why HTTP/1.1 and a buffered writer

Some edges buffer small responses. `internal/httpx` configures its HTTP/1.1
sessions with a 64 KiB write buffer and Nagle disabled, so a second request on a
warm socket returns in well under a millisecond instead of waiting on a delayed
ACK. `internal/api` then writes responses with an explicit `Content-Length`, so
a caller never waits for a connection close to know the body ended.

## The envelope

One type, one JSON shape, every route. `ok` and `solved` are the only fields a
caller must branch on; `status` is the human word. `Extra` is merged at the top
level so a family can surface a provider-specific key (`h-captcha-response`,
`payload`, `counter`) without a struct change, and it cannot overwrite a core
key that is populated.

`challenge_required` is a first-class outcome and always HTTP 200. It means the
exchange worked and the provider asked for a stronger proof than plain HTTP can
give. Reporting it as a failure would be a lie in the other direction.

## Concurrency model

Go routines, no pools of workers except where the work is CPU-bound.

- Each HTTP request runs on its own goroutine, bounded by the server's timeouts.
- Friendly Captcha mines blocks across `FC_WORKERS` goroutines and takes the
  first hit.
- The transport cache is a small map behind a mutex, capped at 24 entries; the
  oldest idle entry is closed when the cap is reached.
- The async task table is a map behind a mutex, pruned every ten minutes by
  `Janitor`.

## Extending

A family is one package that satisfies:

```go
type Solver interface {
    Name() string
    Solve(ctx context.Context, req registry.Request) *envelope.Envelope
}
```

and optionally `Modes() []string` for extra type spellings. Register it in
`cmd/captchabypass/main.go`, add the short route to `passRoutes` in
`internal/api/server.go` if it needs one, and add a fixture test that proves the
encoding the provider checks. Nothing else in the tree needs to know it exists.
