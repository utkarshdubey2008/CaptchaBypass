# Image captchas — engines, pipeline, accuracy

`/solve/captcha` reads classic text captchas. Two engines are wired in and the
caller's alphabet decides which reading wins:

- **`cfvision` / `ddddocr`** — a CTC recogniser over an 8,210-entry charset, run
  by the Rust sidecar through onnxruntime.
- **`tesseract`** — the whole-word sweep plus glyph segmentation described
  below, used as the second opinion and as the fallback when the sidecar is not
  built.

The same sidecar also answers the grid and canvas challenge types; their models
are described in [ARCHITECTURE.md](ARCHITECTURE.md).

## Pipeline

| stage | what happens |
|---|---|
| decode | base64 to PNG/JPEG/GIF/BMP, size and pixel-count caps, first frame of a GIF |
| ctc | Lanczos resize to height 64, aspect preserved, luminance, 0..1, greedy CTC over the 8,210 charset |
| variants | `raw`, `auto` (contrast stretch), `otsu`, `otsu-inv`, `flat` (high-pass + box blur) |
| sweep | every variant at PSM 7, 8, 6 and 13, whitelist by `charset` |
| scoring | TSV confidence per word, length penalty, exact-length bonus when `length` is passed |
| segmentation | connected components, horizontal projection, vertical splits for touching glyphs |
| ranking | an in-alphabet CTC reading at ≥ 50 % wins outright; otherwise exact length first, then longest reading, then confidence |

Each tesseract variant is written to a temp PNG and handed to `tesseract` as a
child process; there is no cgo and no library link. The CTC pass is one
`cfvision` call, ~40 ms warm on two threads, so the neural reading is tried first
and the sweep only runs when it is absent or implausible.

### Preprocessing, exactly

The CTC path is sensitive to the resize kernel and to channel order, because the
model was trained on a fixed pipeline:

1. resize to `height = 64`, `width = round(w * 64 / h)`, **Lanczos**;
2. luminance `L = 0.299R + 0.587G + 0.114B`;
3. divide by 255;
4. feed as NCHW with one channel.

Any deviation (bilinear resize, RGB order, resize before the aspect ratio is
computed) shows up as a confidence collapse and a garbled reading, not a crash.

## Measured accuracy

| input | reading | confidence | wall |
|---|---|---|---|
| clean synthetic, 5 glyphs, Source Code Pro Bold | `K7m2Q` — correct | 92.3 | 0.18 s |
| same text with blur, noise dots and scratch lines | `SFkK2p` — `8` read as `S`, `p` doubled | 35.3 | 3.32 s |

The second row is the tesseract path; under ~40 the reading is a guess, and a
caller that can retry should.

## What improves the odds

- **Pass `length`.** A reading of exactly that length outranks a longer one. The
  dominant failure is merging or splitting a glyph, not misreading it.
- **Pass `whitelist`** (or `charset`). A digits-only captcha restricted to
  `0123456789` removes most letter-for-digit substitutions, and it is also how
  the CTC reading is accepted or rejected.
- **Retry.** At 10 % per attempt, ten fresh attempts reach ~65 %, thirty reach
  ~96 %. Only useful when the site issues a new captcha per attempt, which most
  do.
- **Preprocess upstream.** If the caller already has the image, upscaling to
  ~300 DPI and converting to grayscale before sending usually beats anything the
  service can infer.

## Running it

```bash
apt install -y tesseract-ocr               # tesseract half
make vision                                # cfvision half
export TESSERACT_BIN=/usr/bin/tesseract    # only if it is not on PATH
```

`cfvision` needs `libonnxruntime.so`: set `ORT_DYLIB_PATH`, drop the library next
to the binary, or let the service download the 1.32.0 release tarball into
`CFSOLVE_MODEL_DIR` on first use. The 15 MB `common_old.onnx` model is extracted
from the published ddddocr wheel into the same cache; nothing is vendored.

`/health` reports `ocr_available` and the resolved vision binary.
