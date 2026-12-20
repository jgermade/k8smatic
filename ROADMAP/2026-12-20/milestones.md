# k8smatic — Milestones (2026-12-20)

## M0 — Foundations (done 2026-12-12)

- Go module, `cmd/k8smatic`, jq79 + TS + Vite+ app under `web/` embedded into the binary.
- `jq79/vite` under Vite+ and `tsc --noEmit` (TS 7) confirmed.
- CI (`build.yml`): Go checks, web checks, setup.sh tests, E2E, release binaries.
- `LICENSE` (Apache-2.0).

## M1 — CLI MVP (done 2026-12-12; real-VPS validation pending)

- `k8smatic preflight <host>`: SSH reachability, OS, ports, firewall, DNS, MTU.
  Report-only.
- `k8smatic init <host>` (or `--local`): idempotent k3s install from the release
  binary with a pinned checksum and a k8smatic-owned systemd unit; fixes reported by
  preflight; writes the kubeconfig locally.
- `k8smatic apply -f stack.yaml`: installs and upgrades the declared charts with
  pinned versions using the Helm SDK. Idempotent, with drift repair. Own schema
  (`k8smatic/v1`).
- `k8smatic status`: nodes, releases and their health.

Exit criterion, **still to check on a real VPS**: an empty VPS reaches "k3s + Traefik
+ cert-manager running" with `init` + `apply` only.

## M2 — Web foundation and auth (done 2026-12-12)

- `k8smatic ui` (local mode, localhost only) serving the embedded jq79 app.
- Setup mode: one-time token in the terminal. The web form takes the owner's email and
  SMTP settings, and one OTP confirms both. SMTP settings can be changed later from the
  Settings page.
- Roles: one or more owners (never zero), admins invited by owners.
- Passkeys; email + OTP for invitation and recovery.
- Storage: `0600` local file, or a Kubernetes Secret in-cluster.
- Kubernetes impersonation; app-level audit log of mutations.
- E2E tests against Mailpit.

## M3 — Live read-only graph and in-cluster mode (done 2026-12-13)

- Design system, tokens and `/styleguide/` (loaded by the E2E tests).
- Resource graph from watches (ownerReferences, Service selectors, Ingress/HTTPRoute
  backends), streamed over SSE; elkjs layout, health colors, pan/zoom.
- Grouping by namespace / Helm release, collapsible; replica collapsing.
- Details panel with events, logs and masked Helm values (read-only).
- In-cluster mode: `k8smatic install` / `serve` / `uninstall` behind the cluster's
  own ingress class and cert-manager, or an SSH tunnel without a domain.
- One-line setup: `site/setup.sh` on GitHub Pages; optional pinned helm CLI.
- `init` adopts a k3s it did not install (asks first, or `--take-over-k3s`) and keeps
  its settings, version and bundled Traefik.
- 2026-12-20: `apply` / `diff` skip a stack's Traefik release while the bundled
  Traefik runs (reported as `skipped`, shown in the UI's diff bar). A Traefik release
  the stack already manages is kept.

Exit criterion, **still to check on the author's own cluster**: the cluster is
legible in the graph without manual configuration.

## M4 — Actions (done 2026-12-13)

- `k8smatic diff`, drift repair in apply, `k8smatic rollback` (lasts until the next
  apply).
- Visual diff on the graph (created / changed / deleted), node actions (restart,
  scale, delete pod) with confirmation, apply and rollback from the UI.
- The in-cluster UI keeps its stack in the ConfigMap `k8smatic/k8smatic-stack`,
  edited from the Stack page.

## M5 — 0.1 release

Done:
- User guide (`docs/`), `SECURITY.md`, example stacks, doc-coverage tests
  (2026-12-13).
- In-cluster Helm chart published as an OCI package on GHCR with each release
  (2026-12-14).
- Landing page and visual passes on the app (2026-12-14).
- Pre-releases v0.0.1–v0.0.3 from `release.yml`, including the Pages deploy
  (2026-12-14).

Left, for the owner (tracked in `RECORD/2026-12-20.first-release`):
1. Make the GHCR image and chart package public, if they are not public yet.
2. Real-server check:
   - A fresh VPS: the M1 exit criterion, and setup.sh with and without a domain.
   - The owner's server with an existing k3s: adoption, the bundled Traefik kept, a
     stack Traefik release skipped.
   - The M3 exit criterion on the author's cluster.
3. Fix what the check finds.
4. Run `release.yml` with `bump: minor` and `prerelease: false`, which gives v0.1.0.

```mermaid
gantt
    title k8smatic milestones
    dateFormat YYYY-MM-DD
    section M0
    Foundations                   :done, m0, 2026-12-12, 1d
    section M1
    CLI MVP                       :done, m1, 2026-12-12, 1d
    section M2
    Web foundation and auth       :done, m2, 2026-12-12, 1d
    section M3
    Graph and details panel       :done, m3g, 2026-12-12, 2d
    Adopt k3s, in-cluster mode, setup.sh :done, m3i, 2026-12-13, 1d
    Skip Traefik next to bundled  :done, m3t, 2026-12-20, 1d
    section M4
    Actions and visual diff       :done, m4, 2026-12-13, 1d
    section M5
    Docs, chart, landing, pre-releases :done, m5d, 2026-12-13, 2d
    GHCR packages public (owner)  :active, m5g, 2026-12-21, 1d
    Real-server check (owner)     :active, m5r, 2026-12-21, 5d
    Fixes from the check          :m5f, after m5r, 2d
    Tag v0.1.0                    :m5, after m5f, 1d
```
