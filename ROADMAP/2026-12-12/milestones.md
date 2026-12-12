# k8smatic — Milestones (2026-12-12)

## M0 — Foundations

- Go module, `cmd/k8smatic`, jq79 + TS + Vite+ app under `web/` embedded into the binary.
- Confirm `jq79/vite` works under Vite+ and `tsc --noEmit` (TS 7) runs.
- CI: lint, test, build. `STACK.md` verification commands confirmed.
- `LICENSE` (Apache-2.0).

## M1 — CLI MVP

- `k8smatic preflight <host>`: SSH reachability, OS, ports, firewall, DNS, MTU.
  Report-only.
- `k8smatic init <host>`: idempotent k3s install over SSH, fixes reported by preflight,
  writes kubeconfig locally.
- `k8smatic apply -f stack.yaml`: install/upgrade the declared charts with pinned
  versions using the Helm SDK. Idempotent. Own schema (`k8smatic/v1`).
- `k8smatic status`: nodes, releases and their health.

Exit criterion: an empty VPS reaches "k3s + Traefik + cert-manager running" with
`init` + `apply` only.

## M2 — Live read-only graph (local mode)

- Backend builds the resource graph from watches (ownerReferences, Service selectors,
  Ingress/HTTPRoute backends) and streams updates to the browser.
- jq79 SVG view with elkjs layout, nodes colored by status, pan/zoom.
- Grouping by namespace / Helm release, collapsible; replica collapsing ("api ×3").
- Side panel with logs, events and Helm values (read-only).
- `k8smatic ui` binds to localhost only.

Exit criterion: the author's own cluster is legible in the graph without manual
configuration.

## M3 — Auth and in-cluster mode

- Setup mode: one-time token printed to the terminal; web form for owner email + SMTP;
  one OTP confirms both; nothing persisted before confirmation.
- Owner/admin roles; owner invites admins by email.
- Passkey registration and login; email + OTP for invitation and recovery.
- Storage in a Kubernetes Secret (in-cluster) or `0600` file (local).
- In-cluster deployment behind Traefik + cert-manager, part of the base stack.
- E2E tests against Mailpit (binary) reading OTPs through its API.

## M4 — Actions

- `diff`, `upgrade`, `rollback` in the CLI and the UI.
- Visual diff: rendered manifests vs live state on the same graph
  (created / changed / deleted).
- Node actions from the side panel (restart, scale, delete pod), with confirmation.

## M5 — 0.1 release

- README, user docs, example stack file.
- Release binaries, install script.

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
    Auth and in-cluster mode      :m3, after m2, 19d
    section M4
    Actions and visual diff       :m4, after m3, 20d
    section M5
    0.1 release                   :m5, after m4, 7d
```
