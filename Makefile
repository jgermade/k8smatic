# Common tasks. The web UI must be built before the Go binary so that
# go:embed picks it up; Go alone still builds (the UI then answers 503).

# Go and Node.js from `make install` (scripts/tools.sh) come first when present.
export PATH := $(CURDIR)/.tmp/tools/go/bin:$(CURDIR)/.tmp/tools/node/bin:$(PATH)
# Run every recipe through a shell: with the default /bin/sh, make runs simple
# commands itself, and Apple's make 3.81 then looks them up in the PATH it
# started with, ignoring the one above ("make: go: No such file or directory").
# Not `env PATH=$(PATH) ...`: that breaks on PATH entries with spaces.
SHELL := /usr/bin/env sh

VERSION ?= dev
LDFLAGS := -X github.com/jgermade/k8smatic/internal/version.Version=$(VERSION)

.PHONY: all help require install i test up down check check-go check-web check-setup web build dist e2e

all: check build

## help: list the targets
help:
	@sed -n 's/^## //p' $(MAKEFILE_LIST)

## require: check Go (1.21+), Node.js (24.11+, 22.18+ or 26+), curl and tar
require:
	@sh scripts/require.sh

## install (i): Go and Node.js if missing (Node via nvm when present), then Go modules, npm packages, Mailpit, k3d
install:
	@sh scripts/tools.sh
	@sh scripts/require.sh
	go mod download
	cd web && npm ci
	sh scripts/mailpit.sh .tmp/bin
	sh scripts/k3d.sh .tmp/bin
i: install

## test: unit tests only, Go and web (check also lints; e2e runs the browser)
test: require
	go test ./...
	cd web && npx vp test run

## up: local development: a k3d cluster (Docker) with examples/stack.yaml, Mailpit, the UI rebuilt on change (KUBE=, STACK=)
up: require
	sh scripts/dev.sh

## down: delete the k3d cluster of make up (users in .tmp/dev/ stay)
down:
	sh scripts/dev.sh down

## check: every verification command: format, lint, types, tests (see STACK.md)
check: require check-go check-web check-setup

check-go:
	@test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; echo "gofmt: files above need formatting"; exit 1; }
	go vet ./...
	go test ./...

check-web:
	cd web && npm ci && npx vp check && npx tsc --noEmit && npx vp test

check-setup:
	sh scripts/test-setup.sh

## web: build the web UI into internal/web/dist
web: require
	cd web && npm ci && npx vp build

## build: build the web UI and the k8smatic binary into bin/
build: web
	go build -ldflags "$(LDFLAGS)" -o bin/k8smatic ./cmd/k8smatic

## dist: release binaries for linux (amd64, arm64, armv7) and checksums.txt in dist/
DIST_ARCHES := amd64 arm64 armv7
dist: web
	rm -rf dist && mkdir -p dist
	for a in $(DIST_ARCHES); do \
	  goarch=$$a; goarm=; \
	  if [ $$a = armv7 ]; then goarch=arm; goarm=7; fi; \
	  CGO_ENABLED=0 GOOS=linux GOARCH=$$goarch GOARM=$$goarm \
	    go build -trimpath -ldflags "-s -w $(LDFLAGS)" -o dist/k8smatic-linux-$$a ./cmd/k8smatic || exit 1; \
	done
	cd dist && sha256sum k8smatic-linux-* > checksums.txt

## e2e: browser tests against the built binary and a pinned Mailpit (scripts/e2e.sh)
e2e: build
	sh scripts/e2e.sh
