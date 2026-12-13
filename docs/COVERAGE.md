# Family coverage

Every challenge family this service knows about, what answers it, and what is
still open. The table below is generated, so it cannot drift from the code.

```console
$ captchabypass -coverage
FAMILY           STATUS       PACKAGE                       NOTE
altcha           done         internal/families/altcha      both versions: digest scan, and the PBKDF2 prefix scan
clearance        done         internal/families/clearance   -
friendlycaptcha  done         internal/families/friendly    -
hcaptcha         done         internal/families/hcaptcha    -
image            done         internal/families/image       glyph reading through the local engine, five preprocessing variants
recaptcha        done         internal/families/recaptcha   -
shapes           done         internal/families/owncaptcha  contour features into a linear classifier, no image model
turnstile        done         internal/families/turnstile   -
yandex           done         internal/families/yandex      -
awswaf           partial      internal/families/awswaf      silent challenge to token is done; the visual branch hands off key/iv/context and needs a reading
mtcaptcha        partial      internal/families/mtcaptcha   wire and fold proof are exact; the 4-7 character text gate is open
alibaba          not-started  -                             slider with a signed trail; no wire yet
atb_captcha      not-started  -                             -
audio            not-started  -                             clip transcription; needs a speech reader
basilisk         not-started  -                             -
binance          not-started  -                             slider over a signed image pair
canvas           not-started  -                             glyph reading on a canvas frame
captchafox       not-started  -                             -
capy             not-started  -                             -
coordinates      not-started  -                             click-a-point over a target image
cutcaptcha       not-started  -                             -
cybersiara       not-started  -                             -
datadome         not-started  -                             -
drag_and_drop    not-started  -                             piece-to-slot placement over a background image
funcaptcha       not-started  -                             -
geetest          not-started  -                             -
geetest_v4       not-started  -                             -
grid             not-started  -                             tile selection over a 3x3 to 5x5 board
hunt             not-started  -                             -
imperva          not-started  -                             -
keycaptcha       not-started  -                             assembled key puzzle
lemin            not-started  -                             -
prosopo          not-started  -                             -
rotate           not-started  -                             angle recovery per image
temu             not-started  -                             -
tencent          not-started  -                             -
text             not-started  -                             question answering; needs a language model
tspd             not-started  -                             -
vk_captcha       not-started  -                             -
yidun            not-started  -                             -

40 families: 9 done, 2 partial, 29 not-started, 0 out-of-scope
```

## How to read a row

| status | meaning |
| --- | --- |
| `done` | A solver here answers the family end to end, including the token exchange. |
| `partial` | Some branch works and another is open. The note names the open branch. |
| `not-started` | The family is known and nothing here answers it. |
| `out-of-scope` | The family needs a reader this project does not ship, and the row is expected to stay open rather than be faked with a made-up token. |

A `done` row is a claim about behaviour, not about intent: the solver was run
against a live instance of that family and returned a token the site accepted.

## Where the table lives

The table is Go source, `internal/coverage/coverage.go`, and it is checked in
both directions by the test suite:

- every family registered in `internal/registry` must have a row marked `done`
  or `partial` that names a package;
- every row marked `done` or `partial` must resolve through the registry, and
  every spelling it lists must be an accepted alias.

That means a new solver without a row fails `go test ./cmd/...`, and a row that
claims work that was removed fails the same test. Adding a family is therefore a
two-file change: the solver package, and one row here.

## Regenerating this page

```console
$ go run ./cmd/captchabypass -coverage
```

Paste the output into the `console` block above, replacing the old one.
