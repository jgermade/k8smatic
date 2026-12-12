# k8smatic — Milestones (2026-12-12)

## M0 — Foundations

- Go module, `cmd/k8smatic`, Vue app under `web/` embedded into the binary.
- CI: lint, test, build.
- `STACK.md` filled in with real verification commands.

## M1 — CLI MVP

- `k8smatic preflight <host>`: SSH reachability, OS, ports, firewall, DNS, MTU.
  Report-only.
- `k8smatic init <host>`: idempotent k3s install over SSH, fixes reported by preflight,
  writes kubeconfig locally.
- `k8smatic apply -f stack.yaml`: install/upgrade the declared charts with pinned
  versions using the Helm SDK. Idempotent.
- `k8smatic status`: nodes, releases and their health.

Exit criterion: an empty VPS reaches "k3s + Traefik + cert-manager running" with
`init` + `apply` only.

## M2 — Live read-only graph

- Backend builds the resource graph from watches (ownerReferences, Service selectors,
  Ingress/HTTPRoute backends) and streams updates to the browser.
- Vue Flow view with ELK layout, nodes colored by status.
- Grouping by namespace / Helm release, collapsible; replica collapsing ("api ×3").
- Side panel with logs, events and Helm values (read-only).

Exit criterion: the author's own cluster is legible in the graph without manual
configuration.

## M3 — Actions

- `diff`, `upgrade`, `rollback` in the CLI and the UI.
- Visual diff: rendered manifests vs live state shown on the same graph
  (created / changed / deleted).
- Node actions from the side panel (restart, scale, delete pod), with confirmation.

## M4 — 0.1 release

- README, user docs, example stack file.
- License, release binaries, install script.

```mermaid
gantt
    title k8smatic milestones
    dateFormat YYYY-MM-DD
    section M0
    Foundations                   :m0, 2026-12-14, 7d
    section M1
    CLI MVP                       :m1, after m0, 32d
    section M2
    Live read-only graph          :m2, after m1, 30d
    section M3
    Actions and visual diff       :m3, after m2, 20d
    section M4
    0.1 release                   :m4, after m3, 7d
```
