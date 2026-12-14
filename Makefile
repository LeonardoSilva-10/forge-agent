# Makefile — Forge prototype build automation
#
# Targets:
#   make deps        — clone (pinned commit) & build QuickJS as a static lib
#   make build       — build ./bin/forge (requires cgo + QuickJS)
#   make build-nocgo — build ./bin/forge without cgo (init/version only)
#   make run         — run examples/hello.ts once
#   make dev         — run examples/hello.ts with hot-reload
#   make test        — go test ./... with the current CGO_ENABLED
#   make verify      — gofmt check + go vet + tests with CGO_ENABLED=0
#   make bench       — cold-start micro-benchmark (10 runs)
#   make clean       — remove build artifacts (and the QuickJS checkout)
#
# Requirements:
#   - Go 1.23+
#   - gcc/clang for cgo (Linux: build-essential, macOS: xcode-select --install,
#     Windows: MSYS2/MinGW-w64 and run make from the MSYS2 shell)
#   - make, git
#
# The no-cgo build is fully functional for `forge init` and `forge version`;
# `forge run`/`forge dev` print a clear "built without cgo" error.

GO          := go
BINARY      := bin/forge
QUICKJS_DIR := deps/quickjs
QUICKJS_LIB := $(QUICKJS_DIR)/libquickjs.a
QUICKJS_REPO := https://github.com/bellard/quickjs.git

# bellard/quickjs has no tags, so pin an immutable commit instead of master
# to keep builds reproducible. Update intentionally, then re-run CI.
QUICKJS_REF ?= 84e723f1ace5e3823cef8149dd0f890fe74b77ce

# -fPIC is required to link QuickJS into a PIE Go binary on Linux.
# MinGW accepts it as a no-op.
QUICKJS_CFLAGS ?= -O2 -fPIC -Wall

.PHONY: all deps build build-nocgo run dev test verify bench clean help

all: build

deps: $(QUICKJS_LIB)

$(QUICKJS_LIB):
	@echo "[deps] Fetching QuickJS $(QUICKJS_REF)..."
	@mkdir -p deps
	@if [ ! -d $(QUICKJS_DIR)/.git ]; then \
	  git init -q $(QUICKJS_DIR) && \
	  git -C $(QUICKJS_DIR) remote add origin $(QUICKJS_REPO); \
	fi
	@git -C $(QUICKJS_DIR) fetch -q --depth=1 origin $(QUICKJS_REF) || \
	  git -C $(QUICKJS_DIR) fetch -q origin
	@git -C $(QUICKJS_DIR) checkout -q --detach $(QUICKJS_REF)
	@echo "[deps] Building $(QUICKJS_LIB) (this can take ~30s)..."
	@CFLAGS="$(QUICKJS_CFLAGS)" $(MAKE) -C $(QUICKJS_DIR) libquickjs.a
	@echo "[deps] Done: $(QUICKJS_LIB)"

build: $(QUICKJS_LIB)
	@echo "[build] Compiling forge binary with cgo..."
	@CGO_ENABLED=1 $(GO) build -trimpath -o $(BINARY) ./cmd/forge
	@echo "[build] Done: $(BINARY)"

build-nocgo:
	@echo "[build] Compiling forge binary without cgo (init/version only)..."
	@CGO_ENABLED=0 $(GO) build -trimpath -o $(BINARY) ./cmd/forge
	@echo "[build] Done: $(BINARY)"

run: build
	@./$(BINARY) run examples/hello.ts

dev: build
	@./$(BINARY) dev examples/hello.ts

test:
	@echo "[test] Running Go tests (CGO_ENABLED=$(shell $(GO) env CGO_ENABLED))..."
	@$(GO) test ./...

verify:
	@echo "[verify] gofmt..."
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	@echo "[verify] go vet..."
	@CGO_ENABLED=0 $(GO) vet ./...
	@echo "[verify] go test (no cgo)..."
	@CGO_ENABLED=0 $(GO) test ./...
	@echo "[verify] OK"

bench: build
	@echo "[bench] Cold-start micro-benchmark (10 runs)..."
	@for i in $$(seq 1 10); do \
	  /usr/bin/time -f "%e s" ./$(BINARY) version 2>&1 | tail -1; \
	done

clean:
	@rm -rf bin/
	@rm -rf $(QUICKJS_DIR)
	@echo "[clean] Done"

help:
	@echo "Forge prototype — available targets:"
	@echo "  make deps        — fetch & build QuickJS (pinned $(QUICKJS_REF))"
	@echo "  make build       — compile forge binary (cgo)"
	@echo "  make build-nocgo — compile without cgo (init/version only)"
	@echo "  make run         — run examples/hello.ts once"
	@echo "  make dev         — run with hot-reload"
	@echo "  make test        — run Go tests"
	@echo "  make verify      — gofmt + vet + tests (no cgo)"
	@echo "  make bench       — micro-benchmark cold start"
	@echo "  make clean       — remove build artifacts"
