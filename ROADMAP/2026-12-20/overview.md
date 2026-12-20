# k8smatic — Plan overview (2026-12-20)

## Vision

A single open-source binary that takes an empty VPS or bare-metal host to a usable
Kubernetes cluster, installs a declared base stack, and manages it from a web UI whose
main view is a **live graph**, not a table.

Primary user: the author's own servers. Published as open source from day one.

## Scope: three layers

| Layer | What it does | What it does *not* do |
|-------|--------------|-----------------------|
| 1. Cluster bootstrap | Install k3s (only k3s for now) over SSH or locally, or adopt the one already there; automate the painful parts: firewall, DNS, MTU, preflight checks. | Reinvent a Kubernetes distribution. |
| 2. Base stack | One declarative file listing charts and pinned versions (Traefik, cert-manager, auth…), Helmfile-style. | Replace Helm. |
| 3. Management | List releases, diff before apply, upgrade, rollback — from CLI and web. | Compete with Argo CD/Flux on GitOps. |

The differentiator is layer 1 + the graph UI: "from an empty machine to a usable
cluster with one binary", plus a visual diff of what an upgrade will change.
Management-only tools (Rancher, Portainer, Headlamp) and GitOps tools (Argo CD, Flux)
already exist; k8smatic should interoperate, not duplicate them.

## Architecture

- **Backend: Go.** Helm SDK (v4) and client-go; one static binary with the web UI
  embedded (`embed`). An optional, pinned helm CLI can be installed on the host
  (`init --helm-cli`); k8smatic itself never needs it.
- **Frontend: jq79 + TypeScript + Vite+**, typescript-go for type checking. Graph
  view: elkjs layout + SVG rendered by jq79 components. Design system and
  `/styleguide/` shared by the app and the landing page.
- **Web auth:** owner/admin roles, setup mode with a terminal token, email + OTP and
  passkeys, login required in every mode. Local mode (localhost only, `0600` file
  store) and in-cluster mode (Kubernetes Secret store). Cluster calls go through
  Kubernetes impersonation (`k8smatic:owners` / `k8smatic:admins`).
- **Graph model**, derived with zero user configuration: `ownerReferences`, Service
  selectors, Ingress and Gateway API `HTTPRoute` backends.
- **Distribution:** GitHub releases with binaries, a GHCR image, the in-cluster Helm
  chart as an OCI package on GHCR, and `setup.sh` on GitHub Pages (install, reinstall,
  update, uninstall), all from the manual `release.yml` workflow.

## Status

1. **M0 — Foundations:** done 2026-12-12.
2. **M1 — CLI MVP** (`preflight`, `init`, `apply`, `status`): done 2026-12-12.
   Not yet run against a real VPS.
3. **M2 — Web foundation and auth:** done 2026-12-12.
4. **M3 — Live graph and in-cluster mode:** done 2026-12-13. This covers the design
   system, the live graph, the details panel, `init` adopting an existing k3s,
   in-cluster mode (`install` / `serve` / `uninstall`), `setup.sh` and the release
   workflows. Added 2026-12-20: `apply` and `diff` skip a stack's Traefik release
   while k3s's bundled Traefik runs, so one stack file works on adopted hosts too
   (`RECORD/2026-12-13.k3s-adoption`). Exit criterion (the author's own cluster is
   legible in the graph) still to be checked on a real cluster.
5. **M4 — Actions** (diff, upgrade, rollback, visual diff, node actions, apply from
   the UI, in-cluster stack in a ConfigMap): done 2026-12-13.
6. **M5 — 0.1 release:**
   - Done 2026-12-13: user guide (`docs/`) and examples.
   - Done 2026-12-14: Helm chart published on GHCR, landing page and visual passes on
     the app.
   - Done 2026-12-14: pre-releases v0.0.1–v0.0.3 from `release.yml`. Its Pages job
     deploys, so Pages is enabled.
   - Left: the real-server check, then v0.1.0. Tracked in
     `RECORD/2026-12-20.first-release`.

Details per milestone in [milestones.md](./milestones.md).

```mermaid
gantt
    title k8smatic plan
    dateFormat YYYY-MM-DD
    section M0 Foundations
    Scaffold, CI, STACK.md        :done, m0, 2026-12-12, 1d
    section M1 CLI MVP
    preflight, init, apply, status :done, m1, 2026-12-12, 1d
    section M2 Web and auth
    UI, setup, OTP, passkeys, E2E :done, m2, 2026-12-12, 1d
    section M3 Graph
    Design system + styleguide    :done, m3s, 2026-12-12, 1d
    Graph, watches, ELK, panel    :done, m3g, 2026-12-12, 2d
    Adopt an existing k3s         :done, m3k, 2026-12-13, 1d
    In-cluster mode, setup.sh, releases :done, m3d, 2026-12-13, 1d
    Skip Traefik next to bundled  :done, m3t, 2026-12-20, 1d
    section M4 Actions
    diff, rollback, visual diff, node actions :done, m4, 2026-12-13, 1d
    section M5 Release
    User guide, examples          :done, m5d, 2026-12-13, 1d
    Chart on GHCR, landing, visual passes :done, m5c, 2026-12-14, 1d
    Pre-releases v0.0.1-v0.0.3    :done, m5p, 2026-12-14, 1d
    Real-server check (owner)     :active, m5r, 2026-12-21, 5d
    Tag v0.1.0                    :m5, after m5r, 1d
```

## Risks

- **Untested on real hosts.** Everything was verified against fakes, an in-process
  SSH server, a kubelet-less k3s API server and k3d. A real VPS (fresh) and a real
  adopted k3s are still pending, and both need the owner's servers.
- **Adopting foreign k3s installs.** Only `k3s server` units shaped like the upstream
  install script's are understood; anything else is refused, never guessed.
- **Bundled Traefik detection.** It reads the Helm release `kube-system/traefik`. On a
  k3s that has just started, before helm-controller has installed it, a stack's
  Traefik would still be installed. This does not apply to adopted hosts, which have
  been running for a while.
- **Scope creep.** Mitigation: no GitOps engine, no k0s, no new features before 0.1.
- **Network bootstrap variance** (providers' firewalls, MTU, DNS). Preflight checks
  stay explicit and report-only before changing anything.
- **Graph clutter** on real clusters. Grouping and collapsing exist; real-cluster
  feedback is pending.
- **Security of the web UI.** It holds cluster-admin power. Auth is required in every
  mode, and local mode binds to localhost only.

## Open questions

- Is the GHCR image and chart package public? This can't be checked from the agent's
  environment. setup.sh needs it to pull the image without credentials.
