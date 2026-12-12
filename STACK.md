# STACK.md

Project-specific rules for k8smatic. Generic rules live in [AGENTS.md](./AGENTS.md).

> Status: placeholder until M0 scaffolding lands. Stack choices below are the
> current direction (see `RECORD/2026-12-12.project-vision`), not yet code.

## Stack

- Backend / CLI: Go (Helm SDK, client-go), single binary.
- Web UI: Vue + Vue Flow + elkjs, built and embedded into the Go binary.
- Target clusters: k3s (bootstrapped over SSH).

## Verification commands

TBD in M0 (expected: `go vet ./...`, `go test ./...`, web lint/test/build).

## Boundaries

- Never run bootstrap commands against real hosts from tests; use fakes or local VMs.
- The web UI must bind to localhost by default.
