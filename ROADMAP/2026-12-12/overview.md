# k8smatic — Plan overview (2026-12-12)

## Vision

A single open-source binary that takes an empty VPS or bare-metal host to a usable
Kubernetes cluster, installs a declared base stack, and manages it from a web UI whose
main view is a **live graph**, not a table.

Primary user: the author's own servers. Published as open source from day one.

## Scope: three layers

| Layer | What it does | What it does *not* do |
|-------|--------------|-----------------------|
| 1. Cluster bootstrap | Install k3s (k0s as a possible alternative) over SSH; automate the painful parts: firewall, DNS, MTU, preflight checks. | Reinvent a Kubernetes distribution. |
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

1. **M0 — Foundations:** repo scaffold, Go module, Vue app skeleton, CI, `STACK.md`.
2. **M1 — CLI MVP:** `init` over SSH, `apply` of a stack YAML, `status`.
3. **M2 — Live read-only graph:** web UI embedded in the binary (local mode), graph
   built from the live cluster via watches.
4. **M3 — Auth and in-cluster mode:** setup mode, owner/admin, email + OTP, passkeys.
5. **M4 — Actions:** diff, upgrade, rollback, visual diff in the graph, node actions.
6. **M5 — 0.1 release:** docs, packaging, install script.

Details per milestone in [milestones.md](./milestones.md).

```mermaid
gantt
    title k8smatic plan
    dateFormat YYYY-MM-DD
    section M0 Foundations
    Scaffold, CI, STACK.md        :m0, 2026-12-14, 7d
    section M1 CLI MVP
    Preflight checks              :m1a, after m0, 7d
    init over SSH (k3s)           :m1b, after m1a, 10d
    apply stack YAML (Helm SDK)   :m1c, after m1b, 10d
    status                        :m1d, after m1c, 5d
    section M2 Read-only graph
    Graph builder + watch API     :m2a, after m1d, 10d
    jq79 SVG graph + ELK          :m2b, after m2a, 10d
    Grouping, collapse, panel     :m2c, after m2b, 10d
    section M3 Auth
    Setup mode + SMTP + OTP       :m3a, after m2c, 7d
    Passkeys, owner/admin         :m3b, after m3a, 7d
    In-cluster deployment         :m3c, after m3b, 5d
    section M4 Actions
    diff / upgrade / rollback     :m4a, after m3c, 10d
    Visual diff in graph          :m4b, after m4a, 10d
    section M5 Release
    Docs, packaging               :m5, after m4b, 7d
```

## Risks

- **Scope creep** — the biggest risk. Mitigation: CLI MVP first, UI read-only before
  actions, no GitOps engine.
- **Network bootstrap variance** (providers' firewalls, MTU, DNS) — keep preflight
  checks explicit and report-only before changing anything.
- **Graph clutter** on real clusters — grouping and collapsing are part of M2, not a
  later polish task.
- **Security of the web UI** — it holds cluster-admin power; auth (M3) ships before
  actions (M4), and local mode binds to localhost only.

## Open questions

- k3s only, or k0s too, in M1?
- Does local mode also require login, or is localhost binding enough?
- Admin permissions: all-or-nothing, or scoped by namespace later?
