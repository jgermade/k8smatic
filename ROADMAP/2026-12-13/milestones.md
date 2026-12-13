# k8smatic — Milestones (2026-12-13)

## M0 — Foundations (done 2026-12-12)

- Go module, `cmd/k8smatic`, jq79 + TS + Vite+ app under `web/` embedded into the binary.
- Confirm `jq79/vite` works under Vite+ and `tsc --noEmit` (TS 7) runs.
- CI: lint, test, build. `STACK.md` verification commands confirmed.
- `LICENSE` (Apache-2.0).

## M1 — CLI MVP (done 2026-12-12; real-VPS validation pending)

- `k8smatic preflight <host>`: SSH reachability, OS, ports, firewall, DNS, MTU.
  Report-only. **Done 2026-12-12.**
- `k8smatic init <host>`: idempotent k3s install over SSH, fixes reported by preflight,
  writes kubeconfig locally. **Done 2026-12-12** (systemd hosts; not yet run against
  a real VPS).
- `k8smatic apply -f stack.yaml`: install/upgrade the declared charts with pinned
  versions using the Helm SDK. Idempotent. Own schema (`k8smatic/v1`).
  **Done 2026-12-12** (Helm 4 SDK; also `init -f`).
- `k8smatic status`: nodes, releases and their health. **Done 2026-12-12.**

Exit criterion: an empty VPS reaches "k3s + Traefik + cert-manager running" with
`init` + `apply` only.

## M2 — Web foundation and auth (done 2026-12-12)

Everything below is done, verified by Go tests and browser E2E (`make e2e`), except
the Kubernetes Secret store, which moves to M3 with in-cluster mode.

- `k8smatic ui` (local mode, localhost only) serving the embedded jq79 app.
- Setup mode: one-time token printed to the terminal; web form for owner email + SMTP;
  one OTP confirms both; nothing persisted before confirmation.
- Roles: one or more owners (never zero), admins invited by owners. Admins cannot
  change owners. The last owner cannot be demoted or removed.
- Passkey registration and login; email + OTP for invitation and recovery.
- Storage in a `0600` local file (local mode) or Kubernetes Secret (in-cluster).
- Cluster requests via Kubernetes impersonation (groups `k8smatic:owners` /
  `k8smatic:admins`); app-level audit log of mutations.
- E2E tests against Mailpit (binary) reading OTPs through its API.

## M3 — Live read-only graph and in-cluster mode (graph and panel done 2026-12-13)

- Design system: tokens (color, type, spacing), components and graph vocabulary,
  shown on a `/styleguide/` page that the E2E tests load. First, so the graph is
  built on it.
- Kubernetes Secret auth store for in-cluster mode (moved from M2). Done 2026-12-13.

- Backend builds the resource graph from watches (ownerReferences, Service selectors,
  Ingress/HTTPRoute backends) and streams updates to the browser.
- jq79 SVG view with elkjs layout, nodes colored by status, pan/zoom.
- Grouping by namespace / Helm release, collapsible; replica collapsing ("api ×3").
- Side panel with logs, events and Helm values (read-only).
- In-cluster deployment behind Traefik + cert-manager (`k8smatic install`); the
  cluster's own ingress class and cert-manager are reused, so an adopted k3s keeps its
  bundled Traefik. Without a domain, an SSH tunnel. Done 2026-12-13.
- One-line setup: `site/setup.sh` on GitHub Pages (install, reinstall, update,
  uninstall), `init --local`, `uninstall`, optional helm CLI (`init --helm-cli`). Release workflow (manual bump, GitHub
  release with binaries, GHCR image, Pages). Moved from M5. Done 2026-12-13; the first
  release and a real server run need the owner.
- `init` adopts a k3s it did not install (asks first, or `--take-over-k3s`): keeps its
  settings, version and bundled Traefik. Done 2026-12-13.

Exit criterion: the author's own cluster is legible in the graph without manual
configuration.

## M4 — Actions

- `diff`, `upgrade`, `rollback` in the CLI and the UI.
- Visual diff: rendered manifests vs live state on the same graph
  (created / changed / deleted).
- Node actions from the side panel (restart, scale, delete pod), with confirmation.

Done 2026-12-13: `k8smatic diff` and drift repair in apply, `k8smatic rollback`
(temporary until the next apply), the visual diff in the graph, node actions and
apply / rollback from the UI. Scale and rollback are temporary by design: the stack
file is the source of truth. The in-cluster UI keeps its stack in the ConfigMap
`k8smatic/k8smatic-stack`, edited from the Stack page (restricted: no local charts,
values files, env or file entries).

## M5 — 0.1 release

- README, user docs, example stack file.
- (Release binaries and the install script moved to M3.)

User guide done 2026-12-13: `docs/` (getting started, stack file, CLI, web UI,
security, operations), `SECURITY.md`, an in-cluster example stack, and tests that
fail when a CLI flag or a stack field is undocumented. Left: tag v0.1.0 after the
first release and the real-server check.

```mermaid
gantt
    title k8smatic milestones
    dateFormat YYYY-MM-DD
    section M0
    Foundations                   :done, m0, 2026-12-12, 1d
    section M1
    CLI MVP                       :done, m1, 2026-12-12, 1d
    Real VPS validation           :active, m1v, 2026-12-14, 3d
    section M2
    Web foundation and auth       :done, m2, 2026-12-12, 1d
    section M3
    Graph and details panel       :done, m3g, 2026-12-12, 2d
    Adopt an existing k3s         :done, m3k, 2026-12-13, 1d
    In-cluster mode and setup.sh  :done, m3i, 2026-12-13, 1d
    First release, real server    :active, m3r, 2026-12-14, 3d
    section M4
    Actions and visual diff       :done, m4, 2026-12-13, 1d
    section M5
    User guide and examples       :done, m5d, 2026-12-13, 1d
    Tag v0.1.0                    :m5, after m3r, 1d
```
