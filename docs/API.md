# API reference

Base URL: `http://127.0.0.1:8077` or your deployment host.

Auth: `X-Api-Key: $CFBYPASS_KEY`. `Authorization: Bearer $KEY`,
`Wuwa-Api-Key` and `?key=` are also accepted. `/healthz`, `/livez`, `/`,
`/docs` are public.

The rendered reference is served by the binary at `/docs`. This file is the
same contract in text, for reading in a checkout. For how the pieces fit
together see [`ARCHITECTURE.md`](ARCHITECTURE.md); for operating it see
[`DEPLOYMENT.md`](DEPLOYMENT.md).

```
GET  /healthz, /livez          liveness, public
GET  /docs, /api/docs          API reference, public
GET  /                         landing page with request forms
GET  /health, /api/status      service state, authenticated
GET  /stats, /api/stats        cgroup and runtime counters
POST /api/task                 queue a solve (?async=1)
GET  /api/task/{id}            poll it
GET  /solve/{family}[/pass]    any family
GET  /solve, /api/solve        any family, selected by type/mode

GET  /deobfuscate              decode a challenge script (code or file)
GET  /prepare, /solve/prepare  build the widget payload map, send nothing
GET  /first-payload            send the widget's first payload only
GET  /capture/start            launch the MITM capture proxy
GET  /capture/stop             stop it and list the recorded sessions
GET  /api/artifacts/{path}     fetch what the tooling routes wrote
```

## Families

| Type | Routes | Returns |
|---|---|---|
| `recaptcha`, `recaptcha_v2`, `recaptcha_v3`, `recaptcha_invisible`, `recaptcha_enterprise` | `/solve/recaptcha/pass` | `token` |
| `hcaptcha`, `hcaptcha_enterprise` | `/solve/hcaptcha/pass` | `token` |
| `altcha` | `/solve/altcha/pass` | `payload`, `token` |
| `altcha` (second version) | same route | `payload` built from `challenge.parameters`, `solution.counter` and `solution.derivedKey` |
| `friendlycaptcha` | `/solve/friendlycaptcha/pass` | `token` |
| `yandex`, `yandex_smartcaptcha` | `/solve/yandex/pass` | `token` or challenge |
| `mtcaptcha` | `/solve/mtcaptcha/pass` | `token` or challenge |
| `awswaf`, `aws_waf`, `awswaf_token` | `/solve/awswaf/pass` | `token` or challenge |
| `awswaf` with `mode=visual` | `/solve/awswaf/pass` | staged `key`, `iv`, `context` from the visual interstitial |
| `turnstile`, `cf_turnstile`, `cloudflare_turnstile` | `/solve/turnstile/pass` | `token` |
| `clearance`, `cf_clearance`, `iuam` | `/solve/clearance/pass` | `cf_clearance` + cookies |
| `image`, `captcha`, `ocr` | `/solve/captcha/pass` | `text` |
| `shapes`, `owncaptcha`, `coloured_shapes`, `shape_math` | `/solve/shapes` | `answer` |

Aliases: `recaptcha2`, `recaptcha3`, `h-captcha`, `frc`, `friendly`,
`smartcaptcha`, `mt_captcha`, `aws`, `waf`, `amazonwaf`, `altcha-pow`.

### Common fields

| Field | Type | Applies to | Meaning |
|---|---|---|---|
| `type` / `mode` | string | every route | family name, see the table above |
| `sitekey` | string | token families | widget key |
| `url` / `pageurl` | string | token families, clearance | page the widget sits on |
| `proxy` | string | token families, clearance | `http://user:pass@host:port` |
| `useragent` | string | token families, clearance | overrides the derived UA |
| `browser` | bool | recaptcha, hcaptcha | `false` skips the interactive fallback |
| `timeout` | number | every route | seconds, capped by the server's own ceiling |
| `challenge` | object/string | altcha | the challenge the page received, bare or base64 |
| `challenge_url` | string | altcha | site endpoint that serves the challenge JSON |
| `workers` | number | altcha, friendlycaptcha | scan or block workers, capped at 16 |
| `maxnumber` | number | altcha | counter ceiling for the search |

The ALTCHA second-version block (`{"parameters":…,"signature":…}`) is read the
same way as the first version, bare or wrapped in `challenge`. The parameter
block is echoed back byte for byte, because the site signs its exact form.

### Image reading

| Field | Type | Meaning |
|---|---|---|
| `image_base64` | string | raster, no data-URL prefix needed |
| `image_url` | string | fetched with the service's egress |
| body | bytes | a raw `application/octet-stream` request is read as the raster |
| `length` | number | expected character count, used to pick between engines |
| `whitelist` | string | allowed characters; a reading outside it is rejected |
| `engine` | string | `ddddocr` (CTC reader, default when built) or `tesseract` |

The response carries `text` and `token` (same value), plus `confidence`,
`strategy` (`ctc`, `word`, `glyph`, `projection`), `engine`, `width` and
`height`. When both engines are present the CTC reading wins if it fits
`whitelist`/`length` with confidence ≥ 50; otherwise every candidate is
compared and the best-scoring one is returned under `candidates`.

### Shape arithmetic reading

| Field | Type | Meaning |
|---|---|---|
| `image_base64` | string | raster, no data-URL prefix needed |
| `image_url` | string | fetched with the service's egress |
| body | bytes | a raw `application/octet-stream` request is read as the raster |
| `question` / `q` | string | the prompt, for example `Sum of numbers in green squares?` |

The question is parsed into an operation (`sum` when the text says *sum*,
otherwise `count`), a colour from `red, yellow, green, blue, purple`, and a
shape from `triangle, circle, square`. The response carries `answer` (and
`token`, same value), `operation`, `colour`, `shape`, `detail`, `reads` — the
digit and box of every shape that matched — and `candidates`, the neighbour
ladder a verifier that allows re-submission is retried with.

```json
{
  "type": "shapes",
  "solved": true,
  "ok": true,
  "status": "completed",
  "answer": 13,
  "operation": "sum",
  "colour": "green",
  "shape": "square",
  "method": "in-process-shapes",
  "elapsed": 0.21
}
```

## Envelope

```json
{
  "type": "recaptcha",
  "solved": true,
  "ok": true,
  "status": "completed",
  "token": "03AFcWeA5…",
  "token_len": 2617,
  "method": "browserless-reload",
  "elapsed": 0.37
}
```

| Status | HTTP | Meaning |
|---|---|---|
| `solved` / `completed` | 200 | a credential was produced |
| `challenge_required` | 200 | the provider wants a stronger proof; `detail` has it |
| `not_challenged` | 200 | clearance probe: the origin served the page directly |
| `failed` | 502 | the exchange did not complete |
| `running` | 202 | async task queued |
| `done` / `failed` | task's own code | async result |

`masked_proxy` echoes the exit used, credentials stripped.
