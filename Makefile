# Common tasks. The web UI must be built before the Go binary so that
# go:embed picks it up; Go alone still builds (the UI then answers 503).

VERSION ?= dev
LDFLAGS := -X github.com/jgermade/k8smatic/internal/version.Version=$(VERSION)

.PHONY: all check check-go check-web web build e2e

all: check build

## check: run every verification command (see STACK.md)
check: check-go check-web

check-go:
	@test -z "$$(gofmt -l cmd internal)" || { gofmt -l cmd internal; echo "gofmt: files above need formatting"; exit 1; }
	go vet ./...
	go test ./...

check-web:
	cd web && npm ci && npx vp check && npx tsc --noEmit && npx vp test

## web: build the web UI into internal/web/dist
web:
	cd web && npm ci && npx vp build

## build: build the web UI and the k8smatic binary into bin/
build: web
	go build -ldflags "$(LDFLAGS)" -o bin/k8smatic ./cmd/k8smatic

## e2e: browser tests against the built binary and a pinned Mailpit (scripts/e2e.sh)
e2e: build
	sh scripts/e2e.sh
