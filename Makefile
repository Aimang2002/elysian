# Elysian build entry points. See docs/guides/development.md.

SHELL     := /bin/bash
GO        ?= go
PKG       := github.com/Aimang2002/elysian
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS   := -s -w -X $(PKG)/internal/version.Version=$(VERSION)
TESTFLAGS ?= -race -timeout 600s
ELYSIAN_HOME  ?= $(CURDIR)/.dev
GO_DIRS   := cmd internal
# govulncheck: from PATH, else where `go install` puts it.
GOVULNCHECK ?= $(or $(shell command -v govulncheck 2>/dev/null),$(shell $(GO) env GOPATH 2>/dev/null)/bin/govulncheck)

.PHONY: demo demo-stop demo-status all build build-go test lint fmt-check vet depcheck vulncheck names web web-gen web-fixtures web-check check dev install fake-docker fake-systemd fake-notify fake-host clean release mcp-gen

all: build

## build: build the frontend and compile the elysian binary into bin/elysian
build: web
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/elysian ./cmd/elysian

## build-go: compile bin/elysian with whatever is in internal/webui/dist
build-go:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o bin/elysian ./cmd/elysian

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

## vulncheck: fail on known vulnerabilities in the code paths of the module and the toolchain (SPEC-0013 A7)
vulncheck:
	@test -x "$(GOVULNCHECK)" || { echo "govulncheck not found: go install golang.org/x/vuln/cmd/govulncheck@latest"; exit 1; }
	$(GOVULNCHECK) ./...

# --- Web ------------------------------------------------------------------
# The frontend lives in web/ (pnpm via corepack, Node 24 from nvm). Its
# production build goes to internal/webui/dist and is embedded into bin/elysian.
WEB_ENV := if [ -s "$$HOME/.nvm/nvm.sh" ]; then . "$$HOME/.nvm/nvm.sh" >/dev/null; fi; cd web &&

## web: install frontend dependencies and build into internal/webui/dist
web:
	$(WEB_ENV) pnpm install --frozen-lockfile && pnpm run build

## web-gen: regenerate web/src/api/schema.d.ts from api/openapi.yaml
web-gen:
	$(WEB_ENV) pnpm run gen

## web-fixtures: regenerate the schema fixture the frontend tests render
web-fixtures:
	ELYSIAN_UPDATE_FIXTURES=1 $(GO) test -count=1 -run TestFrontendSchemaFixture ./internal/api

## web-check: generated types up to date, vue-tsc, eslint + prettier, no px sizes (SPEC-0010), vitest
web-check:
	$(WEB_ENV) pnpm install --frozen-lockfile && pnpm run gen:check && pnpm run typecheck && pnpm run lint && pnpm run check:px && pnpm run test

## names: no old project names outside history and the kept identifiers (SPEC-0011)
names:
	scripts/check-names.sh

## check: everything CI would run
check: lint names build depcheck vulncheck test web-check

## mcp-gen: regenerate internal/mcp/tools.json (the MCP tools) from api/openapi.yaml
mcp-gen:
	$(GO) generate ./internal/mcp

## release: build the release binaries into dist/: elysian-linux-amd64 (the panel and clients)
##          and elysian-darwin-arm64 (clients: `elysian mcp --url`, the CLI), with SHA256SUMS
release: web
	@mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o dist/elysian-linux-amd64 ./cmd/elysian
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o dist/elysian-darwin-arm64 ./cmd/elysian
	cd dist && sha256sum elysian-linux-amd64 elysian-darwin-arm64 > SHA256SUMS

## dev: run a development instance with ELYSIAN_HOME=.dev on 127.0.0.1:7790 (with --dev)
dev: build
	@mkdir -p $(ELYSIAN_HOME)
	ELYSIAN_HOME=$(ELYSIAN_HOME) ./bin/elysian serve --dev

## install: copy bin/elysian into DEST (required, no default; refuses the old manager's directory);
##          keeps DEST/elysian.prev for rollback; starts and stops nothing. Example:
##          make install DEST=$$HOME/Elysian
install:
	@deploy/install.sh bin/elysian "$(DEST)"

## fake-docker: build bin/fake-docker and run a fake Docker daemon for the dev instance
##              on .dev/docker.sock (control: bin/fake-docker ctl <command>; see the development guide)
fake-docker:
	CGO_ENABLED=0 go build -o bin/fake-docker ./cmd/fake-docker
	@mkdir -p $(ELYSIAN_HOME)
	./bin/fake-docker serve -socket $(ELYSIAN_HOME)/docker.sock -control $(ELYSIAN_HOME)/fake-docker.ctl

## fake-systemd: build bin/fake-systemd and run a fake systemd (user and system buses, journalctl,
##               cgroups) for the dev instance in .dev/fake-systemd (control: bin/fake-systemd ctl <command>)
fake-systemd:
	CGO_ENABLED=0 go build -o bin/fake-systemd ./cmd/fake-systemd
	@mkdir -p $(ELYSIAN_HOME)
	./bin/fake-systemd serve -dir $(ELYSIAN_HOME)/fake-systemd

## fake-notify: build bin/fake-notify and run a fake notification receiver (OneBot, Bark, Server酱,
##              webhook) on 127.0.0.1:7791 for the dev instance's channels; messages in .dev/fake-notify
fake-notify:
	CGO_ENABLED=0 go build -o bin/fake-notify ./cmd/fake-notify
	@mkdir -p $(ELYSIAN_HOME)
	./bin/fake-notify -listen 127.0.0.1:7791 -dir $(ELYSIAN_HOME)/fake-notify

## fake-host: build bin/fake-host and animate a host fixture set (SET=owner by default) for the dev
##            instance's host sampler in .dev/fake-host (control: bin/fake-host ctl <command>)
fake-host:
	CGO_ENABLED=0 go build -o bin/fake-host ./cmd/fake-host
	@mkdir -p $(ELYSIAN_HOME)
	./bin/fake-host serve -dir $(ELYSIAN_HOME)/fake-host -set $(or $(SET),owner)

## demo: build and start the demo panel on fake data (fakes + dev instance in .dev, demo units adopted;
##       SPEC-0022). demo-stop stops only what it started; demo-status lists what runs.
demo:
	@scripts/demo.sh up

demo-stop:
	@scripts/demo.sh down

demo-status:
	@scripts/demo.sh status

## clean: remove build outputs
clean:
	@echo "clean: build output is bin/elysian"
