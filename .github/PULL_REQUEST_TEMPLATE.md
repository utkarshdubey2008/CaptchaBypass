## What this changes

<!-- One paragraph. What was broken or missing, and what the patch does. -->

## Why

<!-- The wire fact, the bug, or the requirement that motivates it. -->

## Checks

- [ ] `gofmt -l .` is empty
- [ ] `go vet ./...` is clean
- [ ] `go test ./...` passes
- [ ] a new family has a fixture test that proves the wire encoding
- [ ] no key, proxy, or `.env` value in the diff
- [ ] `CHANGELOG.md` updated if behaviour changed

## Notes for the reviewer

<!-- Anything subtle: a provider quirk, a rejected alternative, a number. -->
