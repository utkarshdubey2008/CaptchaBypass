# Contributing

## Ground rules

1. **No browser.** A family that needs rendering is out of scope; report
   `challenge_required` instead of simulating one.
2. **No invented credential.** If the exchange did not produce a real token,
   the response must say so.
3. **No secret in the tree.** Keys, proxies and `.env` files stay out of git.
4. **One shape.** Every route answers with `internal/envelope.Envelope`.

## Adding a family

Create `internal/families/<name>/<name>.go` with a type that satisfies
`registry.Solver`:

```go
type Solver struct{}
func (Solver) Name() string    { return "name" }
func (Solver) Modes() []string { return []string{"name", "name_alias"} }
func (Solver) Solve(ctx context.Context, req registry.Request) *envelope.Envelope
```

Register it in `cmd/captchabypass/main.go`. Add the route spelling to the table
in `internal/api/server.go` if it needs a short alias.

## Tests

```bash
make rust     # native engine (required for the Cloudflare families)
make all      # engine + Go binary
make test     # unit tests, no network
make vet
```

A new family needs a fixture test that proves the wire encoding: the protobuf
body, the digest loop, the multipart frame — whatever the provider checks. A
test that only asserts "no error" is not enough.

## Reading first

- [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) — request path, uTLS rules,
  envelope contract, where a new package plugs in.
- [`docs/DEPLOYMENT.md`](docs/DEPLOYMENT.md) — sizing, systemd, docker, TLS.
- [`DISCLAIMER.md`](DISCLAIMER.md) — the terms the project ships under.

## Tree rules

- **Go** for the service, the pure-HTTP families and the OCR family.
- **Rust** for `rust/cfsolve`, the Cloudflare engine. It is vendored from
  upstream and patched in `rust/cfsolve/vendor`; keep those patches intact.
- **No Python.** A family that could only be written in Python does not belong
  in this tree; say so in the issue instead.

## Style

`gofmt` and `go vet` clean. Comments explain why, not what. Errors carry the
stage that failed, so a caller can tell an input fault from an exit fault.
