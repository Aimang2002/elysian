# Operations build entry points. See docs/guides/development.md.

GO        ?= go
PKG       := github.com/Aimang2002/operations
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS   := -s -w -X $(PKG)/internal/version.Version=$(VERSION)
TESTFLAGS ?= -race -timeout 600s
OPS_HOME  ?= $(CURDIR)/.dev
GO_DIRS   := cmd internal

.PHONY: all build test lint fmt-check vet depcheck web web-check check dev clean

all: build

## build: compile the ops binary into bin/ops
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/ops ./cmd/ops

## test: run all Go tests (unit and Linux integration tests)
test:
	$(GO) test $(TESTFLAGS) ./...

## lint: gofmt and go vet
lint: fmt-check vet

fmt-check:
	@test -z "$(shell gofmt -l $(GO_DIRS))" || { echo "gofmt needed: $(shell gofmt -l $(GO_DIRS))"; exit 1; }

vet:
	$(GO) vet ./...

## depcheck: enforce dependency direction (ADR-0004)
depcheck:
	$(GO) test -count=1 ./internal/archtest/

# --- Web (WP3 hook) -------------------------------------------------------
# WP3 fills these in: pnpm install, type generation from api/openapi.yaml,
# type-check, lint and the production build embedded into the binary.
# Until web/package.json exists they are no-ops so `make check` passes.

## web: build the frontend (WP3)
web:
	@if [ -f web/package.json ]; then echo "web: build not wired yet (WP3)"; exit 1; else echo "web: no frontend yet (WP3), skipping"; fi

web-check:
	@if [ -f web/package.json ]; then echo "web-check: not wired yet (WP3)"; exit 1; else echo "web-check: no frontend yet (WP3), skipping"; fi

## check: everything CI would run
check: lint build depcheck test web-check

## dev: run a development instance with OPS_HOME=.dev (no HTTP listener in WP1)
dev: build
	@mkdir -p $(OPS_HOME)
	OPS_HOME=$(OPS_HOME) ./bin/ops serve

## clean: remove build outputs
clean:
	@echo "clean: build output is bin/ops"
