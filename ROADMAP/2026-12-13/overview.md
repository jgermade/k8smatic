# k8smatic — Plan overview (2026-12-13)

## Vision

A single open-source binary that takes an empty VPS or bare-metal host to a usable
Kubernetes cluster, installs a declared base stack, and manages it from a web UI whose
main view is a **live graph**, not a table.

Primary user: the author's own servers. Published as open source from day one.

## Scope: three layers

| Layer | What it does | What it does *not* do |
|-------|--------------|-----------------------|
| 1. Cluster bootstrap | Install k3s (only k3s for now) over SSH; automate the painful parts: firewall, DNS, MTU, preflight checks. | Reinvent a Kubernetes distribution. |
| 2. Base stack | One declarative file listing charts and pinned versions (Traefik, cert-manager, auth…), Helmfile-style. | Replace Helm. |
| 3. Management | List releases, diff before apply, upgrade, rollback — from CLI and web. | Compete with Argo CD/Flux on GitOps. |

The differentiator is layer 1 + the graph UI: "from an empty machine to a usable
cluster with one binary", plus a visual diff of what an upgrade will change.
Management-only tools (Rancher, Portainer, Headlamp) and GitOps tools (Argo CD, Flux)
already exist; k8smatic should interoperate, not duplicate them.

## Proposed architecture

- **Backend: Go.** Helm SDK and client-go are native; the result is a single static
  binary with the web UI embedded (`embed`). Rust/kube-rs was considered, but Helm
  would have to be driven through its CLI.
- **Frontend: jq79 + TypeScript + Vite+**, typescript-go for type checking. Graph
  view: elkjs layout + SVG rendered by jq79 components (Vue Flow dropped: Vue-only).
- **Web auth:** owner/admin roles, setup mode with a terminal token, email + OTP and
  passkeys. Local mode (localhost only) and in-cluster mode. See `STACK.md`.
- **Graph model**, derived with zero user configuration:
  - `ownerReferences` (Deployment → ReplicaSet → Pod, StatefulSet → Pod, …)
  - Service selectors → Pods / workloads
  - Ingress and Gateway API `HTTPRoute` backends → Services
- **Graph UX:**
  - Nodes Ingress → Service → Deployment/StatefulSet → Pods, colored by health.
  - Collapsible grouping by namespace or Helm release; replicas collapse to "api ×3".
  - Clicking a node opens a side panel: logs, events, Helm values, actions.
  - Visual diff: before an upgrade the same graph marks created / changed / deleted
    objects.

## Milestones

1. **M0 — Foundations:** repo scaffold, Go module, web app skeleton, CI, `STACK.md`.
   Done 2026-12-12.
2. **M1 — CLI MVP:** `preflight`, `init` over SSH, `apply` of a stack YAML, `status`.
   Done 2026-12-12, pending a run on a real VPS (see `RECORD/2026-12-12.m1-cli-mvp`).
3. **M2 — Web foundation and auth:** embedded web UI (local mode), setup mode,
   owners/admins, email + OTP, passkeys. Login is required in every mode.
   Done 2026-12-12 (see `RECORD/2026-12-12.m2-web-auth`); in-cluster storage
   (Kubernetes Secret) moves to M3 with in-cluster mode.
4. **M3 — Live read-only graph and in-cluster mode:** design system and `/styleguide/`
   first, then the graph built from the live cluster via watches; deployment behind
   Traefik + cert-manager. Design system, live graph and details panel done
   2026-12-13 (see `RECORD/2026-12-12.m3-graph`). Added 2026-12-13: `init` adopts a
   k3s it did not install, keeping its settings, version and bundled Traefik
   (see `RECORD/2026-12-13.k3s-adoption`). Also added 2026-12-13: one-line setup
   (`setup.sh` on GitHub Pages: install, reinstall, update, uninstall) with a manual
   release workflow (GitHub release + GHCR image), pulled forward from M5 (see
   `RECORD/2026-12-13.in-cluster-setup`).
5. **M4 — Actions:** diff, upgrade, rollback, visual diff in the graph, node actions.
   Done 2026-12-13 (`RECORD/2026-12-13.m4-actions`), ahead of the first release.
   The in-cluster UI keeps its stack in a ConfigMap edited from the Stack page
   (`RECORD/2026-12-13.in-cluster-stack`), so compare / apply / rollback work there too.
6. **M5 — 0.1 release:** docs; packaging and the install script moved to M3.
   User guide done 2026-12-13 (`docs/`, `RECORD/2026-12-13.m5-docs`). What is left is
   the owner's: the first release (`release.yml`, minor, not a pre-release, gives
   v0.1.0), Pages, the public GHCR package, and the real-server check.

Details per milestone in [milestones.md](./milestones.md).

```mermaid
gantt
    title k8smatic plan
    dateFormat YYYY-MM-DD
    section M0 Foundations
    Scaffold, CI, STACK.md        :done, m0, 2026-12-12, 1d
    section M1 CLI MVP
    preflight, init, apply, status :done, m1, 2026-12-12, 1d
    Validate on a real VPS        :active, m1v, 2026-12-14, 3d
    section M2 Web and auth
    UI, setup, OTP, passkeys, E2E :done, m2, 2026-12-12, 1d
    section M3 Graph
    Design system + styleguide    :done, m3s, 2026-12-12, 1d
    Graph builder + watch API     :done, m3a, 2026-12-12, 1d
    jq79 SVG graph + ELK          :done, m3b, 2026-12-12, 1d
    Grouping, collapse, panel     :done, m3c, 2026-12-13, 1d
    Adopt an existing k3s         :done, m3k, 2026-12-13, 1d
    In-cluster deployment, setup.sh, releases :done, m3d, 2026-12-13, 1d
    First release + real server check :active, m3r, 2026-12-14, 3d
    section M4 Actions
    diff / upgrade / rollback     :done, m4a, 2026-12-13, 1d
    Visual diff in graph          :done, m4b, 2026-12-13, 1d
    Node actions, apply in the UI :done, m4c, 2026-12-13, 1d
    In-cluster stack (ConfigMap)  :done, m4d, 2026-12-13, 1d
    section M5 Release
    User guide, examples          :done, m5d, 2026-12-13, 1d
    Tag v0.1.0                    :m5, after m3r, 1d
```

## Risks

- **Untested on real hosts** — M1 was verified against fakes, an in-process SSH
  server and a kubelet-less k3s API server; a real VPS run is still pending (needs the owner's VPS).
- **Scope creep** — the biggest risk. Mitigation: CLI MVP first, UI read-only before
  actions, no GitOps engine.
- **Network bootstrap variance** (providers' firewalls, MTU, DNS) — keep preflight
  checks explicit and report-only before changing anything.
- **First release needs the owner**: Pages must be enabled (source: GitHub Actions),
  the release workflow run, and the GHCR package made public; until then setup.sh has
  nothing to download.
- **Adopting foreign k3s installs** — only `k3s server` units shaped like the
  upstream install script's are understood; anything else is refused, never guessed.
  A real adopted host is still to be tried (the owner's server).
- **Graph clutter** on real clusters — grouping and collapsing are part of M3, not a
  later polish task.
- **Security of the web UI** — it holds cluster-admin power; auth (M2) ships before
  any UI is usable, in every mode, and local mode binds to localhost only.

## Open questions

- SMTP settings can only be set during setup; changing them later means starting
  the UI's data over. A Settings page for owners (verified with a code, like setup)
  is the likely first item after 0.1.
