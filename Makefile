BINARY  := captchabypass
VERSION := 1.0.1
COMMIT  := $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -s -w -X main.version=$(VERSION)
ENGINE  := rust/cfsolve/target/release/cfbypass
VISION  := rust/vision/target/release/cfvision

.PHONY: all rust vision build run test vet fmt clean docker smoke

# The Go binary is useless without the native engine, so `all` builds every
# part: the TLS/HTTP2 engine, the vision sidecar, then the server.
all: rust vision build

rust:
	./scripts/build-rust.sh

vision:
	./scripts/build-vision.sh

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/$(BINARY)

run: all
	CFSOLVE_BIN=$(ENGINE) CFSOLVE_VISION_BIN=$(VISION) go run ./cmd/$(BINARY)

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w cmd internal

clean:
	rm -rf bin
	cargo clean --manifest-path rust/cfsolve/Cargo.toml
	cargo clean --manifest-path rust/vision/Cargo.toml

docker:
	docker build -t $(BINARY):$(VERSION) .

smoke:
	./scripts/smoke.sh
