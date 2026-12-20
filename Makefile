# Quiet checks: each step prints one line when it passes; full output is in .check/<step>.log.
# make check            the fast set: gofmt, go vet, go test -short (for a package session)
# make check-full       the full set: gofmt, go vet, go test with the end-to-end tests (for an integration)
# Both take PKG=, such as make check PKG=./internal/plan/...
# go vet and go test compile every package already: neither set has a separate build step.
PKG ?= ./...
DIRS = $(patsubst %/...,%,$(filter-out ./...,$(PKG)))
QUIET = ./scripts/quiet.sh
# VERSION is the newest tag reachable from HEAD, with the commits since and the hash when past it
# (v2.6-3-ga1b2c3d, -dirty for a modified tree), or the bare hash without a tag; "dev" outside git, which
# leaves the binary's own "dev (hash)". buildinfo.Short shows v2.6-3-ga1b2c3d as v2.6+3.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
MODULE_PATH := $(shell sed -n 's/^module[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' go.mod)
LDFLAGS = -X main.version=$(VERSION) -X $(MODULE_PATH)/internal/buildinfo.version=$(VERSION)

.PHONY: check check-full fmt vet build-check test test-full build install size module release

check: fmt vet test

check-full: fmt vet test-full

fmt:
	@QUIET_FAIL_ON_OUTPUT=1 $(QUIET) "gofmt" gofmt -l $(if $(DIRS),$(DIRS),.)

vet:
	@$(QUIET) "go vet" go vet $(PKG)

build-check:
	@$(QUIET) "go build" go build $(PKG)

test:
	@$(QUIET) "go test -short" go test -short $(PKG)

test-full:
	@$(QUIET) "go test" go test $(PKG)

build:
	@$(QUIET) "go build" go build ./...
	@mkdir -p bin
	@$(QUIET) "build bin/wavego" go build -ldflags "$(LDFLAGS)" -o bin/wavego ./cmd/wavego

# make size: the binary's size in bytes and the number of modules in `go list -m all`.
size: build
	@echo "bin/wavego: $$(stat -c %s bin/wavego) bytes"
	@echo "modules: $$(go list -m all | wc -l)"

install: build
	install -m 0755 bin/wavego $(HOME)/.local/bin/wavego

# make release VERSION=<tag> [DIST=dist]: the release files in $(DIST): wavego_linux_amd64.tar.gz and
# wavego_linux_arm64.tar.gz (each with wavego, LICENSE and README.md at the top), SHA256SUMS over both and a
# copy of install.sh. The names carry no version, so releases/latest/download/<name> always works.
# VERSION must be given on the command line or in the environment: the git describe default is not used.
DIST ?= dist
RELEASE_ARCHS = amd64 arm64
release:
	@test "$(origin VERSION)" != file && test -n "$(VERSION)" || { echo "usage: make release VERSION=<tag>, such as VERSION=v1.0.0" >&2; exit 2; }
	@mkdir -p "$(DIST)"
	@set -e; for arch in $(RELEASE_ARCHS); do \
		stage="$(DIST)/.stage-$$arch"; rm -rf "$$stage"; mkdir -p "$$stage"; \
		CGO_ENABLED=0 GOOS=linux GOARCH=$$arch go build -trimpath -ldflags "$(LDFLAGS)" -o "$$stage/wavego" ./cmd/wavego; \
		cp LICENSE README.md "$$stage/"; \
		tar -C "$$stage" --owner=0 --group=0 --numeric-owner -czf "$(DIST)/wavego_linux_$$arch.tar.gz" wavego LICENSE README.md; \
		rm -rf "$$stage"; \
		echo "$(DIST)/wavego_linux_$$arch.tar.gz"; \
	done
	@cd "$(DIST)" && sha256sum $(foreach a,$(RELEASE_ARCHS),wavego_linux_$(a).tar.gz) > SHA256SUMS
	@cp install.sh "$(DIST)/install.sh" && chmod 0755 "$(DIST)/install.sh"
	@echo "$(DIST)/SHA256SUMS"
	@echo "$(DIST)/install.sh"

# make module MODULE=example.com/you/wavego: rename the Go module (the module line of go.mod and every import).
module:
	@test -n "$(MODULE)" || { echo "usage: make module MODULE=<path>, such as MODULE=example.com/you/wavego" >&2; exit 2; }
	@./scripts/module.sh "$(MODULE)"
