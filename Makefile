# APRSGo build orchestration.
#
# The web UI (Nuxt SSG) is embedded into the Go binary via `//go:embed
# all:web/dist`, so the frontend MUST be generated before building/testing the
# Go module. These targets enforce that order.

SHELL := /bin/bash
WEB_DIR := web
WEB_DIST := $(WEB_DIR)/dist
BIN := aprsgo
DIST_DIR := release
APRSUTILS_DIR ?= -
LINUX_ARCH ?= $(shell go env GOARCH)
GOPE_VERSION ?= v1.0.0
GOPE_BASE_URL ?= https://source.gh.ink/gope
GOPE_CACHE_DIR ?= .tools

# Use the same build identity in filenames and in the running server.
ifndef VERSION
VERSION := $(shell bash scripts/build.sh --version)
endif
export VERSION

# Target platforms for cross-compilation (GOOS/GOARCH pairs).
PLATFORMS := \
	darwin/amd64 \
	darwin/arm64 \
	freebsd/386 \
	freebsd/amd64 \
	freebsd/arm \
	freebsd/arm64 \
	linux/386 \
	linux/amd64 \
	linux/loong64 \
	linux/mips \
	linux/mips64 \
	linux/mips64le \
	linux/mipsle \
	linux/riscv64 \
	linux/arm64 \
	linux/arm \
	openbsd/386 \
	openbsd/amd64 \
	openbsd/arm \
	openbsd/arm64 \
	openbsd/riscv64 \
	solaris/amd64 \
	windows/386 \
	windows/amd64 \
	windows/arm64

.PHONY: all platforms package-linux web web-install web-clean build build-fast run test test-race vet fmt tidy clean release release-clean

all: build

## platforms: print the supported GOOS/GOARCH pairs, one per line
platforms:
	@printf '%s\n' $(PLATFORMS)

## web-install: install frontend dependencies (pnpm)
web-install:
	cd $(WEB_DIR) && pnpm install

## web-clean: remove the previously generated UI bundle and Nuxt caches
web-clean:
	rm -rf $(WEB_DIST) $(WEB_DIR)/.nuxt $(WEB_DIR)/.output

## web: clean and (re)generate the static UI bundle into web/dist.
## Always produces a fresh bundle so embedded assets never go stale.
web: web-install web-clean
	cd $(WEB_DIR) && pnpm generate

## build: regenerate the UI from scratch, then build the Go binary.
## This guarantees the embedded web bundle matches the current sources.
build: web
	bash scripts/build.sh -o "$(BIN)"

## build-fast: build without regenerating the UI (uses existing web/dist).
## Use during Go-only iteration; run `make web` first at least once.
build-fast: $(WEB_DIST)
	bash scripts/build.sh -o "$(BIN)"

# Ensure a bundle exists before any Go build/test/vet (does NOT force a rebuild).
$(WEB_DIST):
	cd $(WEB_DIR) && pnpm install && pnpm generate

## run: build and run
run: build
	./$(BIN)

## test: run all Go tests (requires web/dist to exist for the main package)
test: $(WEB_DIST)
	go test ./...

## test-race: run all Go tests with the race detector
test-race: $(WEB_DIST)
	go test -race ./...

## vet: run go vet
vet: $(WEB_DIST)
	go vet ./...

## fmt: gofmt all Go sources
fmt:
	gofmt -w .

## tidy: tidy go modules
tidy:
	go mod tidy

## clean: remove build artifacts and generated UI
clean: web-clean
	rm -f $(BIN)

## package-linux: package a native service binary using the pinned or local library.
## Use a distinct VERSION for each build. Existing archives are preserved.
package-linux: $(WEB_DIST)
	@mkdir -p "$(DIST_DIR)"
	bash scripts/package-linux.sh "$(APRSUTILS_DIR)" "$(LINUX_ARCH)" "$(DIST_DIR)/$(BIN)-$(VERSION)-linux-$(LINUX_ARCH).tar.gz"

## release-clean: remove release artifacts
release-clean:
	rm -rf $(DIST_DIR)

## release: cross-compile the web-embedded binary for all target platforms.
## Regenerates the UI from scratch first; each platform binary embeds the same
## fresh bundle. Include the notices below when distributing a binary.
release: web release-clean
	@mkdir -p $(DIST_DIR)
	@cp LICENSE "$(DIST_DIR)/LICENSE"
	@cp internal/is2/aprsis2/LICENSE "$(DIST_DIR)/LICENSE.aprsis2"
	@set -e; \
host_system=$$(uname -s | tr '[:upper:]' '[:lower:]'); \
host_arch=$$(uname -m); \
case "$$host_arch" in \
	x86_64) host_arch=amd64 ;; \
	aarch64|arm64) host_arch=arm64 ;; \
	i386|i686) host_arch=386 ;; \
esac; \
gope_bin="$(GOPE_CACHE_DIR)/GoPE-$(GOPE_VERSION)-$$host_system-$$host_arch"; \
if [ ! -x "$$gope_bin" ]; then \
	mkdir -p "$(GOPE_CACHE_DIR)"; \
	curl -fsSL "$(GOPE_BASE_URL)/GoPE-$(GOPE_VERSION)-$$host_system-$$host_arch" -o "$$gope_bin"; \
	chmod +x "$$gope_bin"; \
fi; \
for platform in $(PLATFORMS); do \
	os=$${platform%/*}; arch=$${platform#*/}; \
	ext=""; \
	if [ "$$os" = "windows" ]; then ext=".exe"; fi; \
	name="$(BIN)-$(VERSION)-$$os-$$arch"; \
	out="$(DIST_DIR)/$$name$$ext"; \
	echo "==> building $$out"; \
	if [ "$$os" = "windows" ]; then \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch bash scripts/build.sh --release -trimpath -o "$$out"; \
	else \
		raw_out="$$out.raw"; \
		CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch bash scripts/build.sh --release -trimpath -o "$$raw_out"; \
		echo "==> packing $$out"; \
		"$$gope_bin" -i "$$raw_out" -o "$$out" -s "$$os" -a "$$arch" -r replace -q; \
		rm -f "$$raw_out"; \
	fi; \
done; \
echo "==> release artifacts in $(DIST_DIR)/"; \
ls -lh $(DIST_DIR)

