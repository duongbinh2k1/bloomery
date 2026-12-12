SHELL := /bin/bash

GO        ?= go
BIN       := $(CURDIR)/bin
TOOLS_BIN := $(BIN)/tools
VERSION   ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS   := -s -w -X main.version=$(VERSION)

# Dev tools are pinned per tool in tools/<name>/go.mod (one module each, so
# their dependency graphs cannot conflict) and installed into bin/tools.
TOOLS := buf protoc-gen-go protoc-gen-connect-go protoc-gen-go-grpc sqlc golangci-lint
tool_pkg_buf                   := github.com/bufbuild/buf/cmd/buf
tool_pkg_protoc-gen-go         := google.golang.org/protobuf/cmd/protoc-gen-go
tool_pkg_protoc-gen-connect-go := connectrpc.com/connect/cmd/protoc-gen-connect-go
tool_pkg_protoc-gen-go-grpc    := google.golang.org/grpc/cmd/protoc-gen-go-grpc
tool_pkg_sqlc                  := github.com/sqlc-dev/sqlc/cmd/sqlc
tool_pkg_golangci-lint         := github.com/golangci/golangci-lint/v2/cmd/golangci-lint

.PHONY: perf release test-chaos all build test test-integration test-stress lint generate generate-check web site e2e tools clean

all: lint test build

build:
	$(GO) build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN)/bloomery ./cmd/bloomery

test:
	$(GO) test -race ./...

test-integration:
	$(GO) test -race -tags integration ./...

# Chaos: SIGKILL the server at random points of the demo workflow; the
# result must equal an unkilled run (DESIGN §29). Seed via BLOOMERY_CHAOS_SEED.
CHAOS_COUNT ?= 10
test-chaos:
	BLOOMERY_CHAOS_KILLS=10 $(GO) test -tags integration -count=$(CHAOS_COUNT) -timeout 30m -run TestChaosServerKills ./cmd/bloomery/

# Performance evaluation (docs/perf.md): PERF_RUNS concurrent runs, one
# agent task each, against one PostgreSQL.
PERF_RUNS ?= 200
perf:
	BLOOMERY_PERF=1 BLOOMERY_PERF_RUNS=$(PERF_RUNS) BLOOMERY_PERF_OUT=$(CURDIR)/bin/perf.txt \
		$(GO) test -tags integration -count=1 -timeout 30m -run TestPerfConcurrentTasks -v ./cmd/bloomery/
	@cat $(CURDIR)/bin/perf.txt

# Engine crash and concurrency tests, repeated (nightly CI; DESIGN §9.3).
STRESS_COUNT ?= 50
test-stress:
	$(GO) test -race -tags integration -count=$(STRESS_COUNT) -timeout 90m \
		-run 'TestEngineCrashAtEveryStep|TestEngineConcurrentReplicas|TestStartRunIdempotentUnderConcurrency' \
		./internal/engine/ ./internal/runs/
	$(GO) test -race -count=1 -run 'TestReconcileProperties|TestReconcileDecisionInvariants' ./internal/engine/ -rapid.checks=20000

lint: $(TOOLS_BIN)/golangci-lint $(TOOLS_BIN)/buf
	$(TOOLS_BIN)/golangci-lint run ./...
	$(TOOLS_BIN)/buf lint

generate: $(addprefix $(TOOLS_BIN)/,buf protoc-gen-go protoc-gen-connect-go protoc-gen-go-grpc sqlc)
	PATH="$(TOOLS_BIN):$$PATH" $(TOOLS_BIN)/buf generate
	PATH="$(TOOLS_BIN):$$PATH" $(TOOLS_BIN)/buf generate --template buf.gen.plugin.yaml
	$(TOOLS_BIN)/sqlc generate

# Fails if generated code is out of date (used in CI).
generate-check: generate
	@git diff --exit-code -- gen internal/store/db || \
		(echo "generated code is stale: run 'make generate' and commit" && exit 1)

# Builds the UI into internal/webui/dist, which `make build` embeds. Needs
# Node 22+ and pnpm (corepack enable). Without it the binary serves a page
# saying the UI is not built.
web:
	cd web && pnpm install --frozen-lockfile && pnpm test && pnpm build
	@touch internal/webui/dist/.gitkeep

# Documentation site from docs/ (ADR 0034) into site/.vitepress/dist; fails
# on a dead link. Preview: cd site && pnpm preview.
site:
	cd site && pnpm install --frozen-lockfile && pnpm build

e2e: build
	$(BIN)/bloomery demo

# Release archives for every supported platform, with SHA256SUMS, in
# ./dist. Embeds the UI when internal/webui/dist was built (`make web`).
# Windows is not supported: the process sandbox needs Unix process groups.
RELEASE_PLATFORMS := linux/amd64 linux/arm64 darwin/amd64 darwin/arm64
release:
	@test -f internal/webui/dist/index.html || echo "warning: UI not built (make web); the binaries will say so"
	rm -rf $(CURDIR)/dist
	mkdir -p $(CURDIR)/dist
	@set -e; for p in $(RELEASE_PLATFORMS); do \
		os=$${p%/*}; arch=$${p#*/}; name=bloomery_$(VERSION)_$${os}_$${arch}; \
		mkdir -p dist/$$name; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch $(GO) build -trimpath -ldflags '$(LDFLAGS)' -o dist/$$name/bloomery ./cmd/bloomery; \
		cp README.md CHANGELOG.md LICENSE dist/$$name/; \
		tar -C dist -czf dist/$$name.tar.gz $$name; \
		echo "built $$name.tar.gz"; \
	done
	cd dist && shasum -a 256 *.tar.gz > SHA256SUMS

tools: $(addprefix $(TOOLS_BIN)/,$(TOOLS))

# GOTOOLCHAIN=auto: a tool module may need a newer Go patch release than
# the one installed (CI's setup-go pins GOTOOLCHAIN=local).
$(TOOLS_BIN)/%: tools/%/go.mod tools/%/go.sum
	GOTOOLCHAIN=auto GOBIN=$(TOOLS_BIN) $(GO) -C tools/$* install $(tool_pkg_$*)

clean:
	rm -rf $(BIN)
