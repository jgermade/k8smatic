# STACK.md

Project-specific rules for k8smatic. Generic rules live in [AGENTS.md](./AGENTS.md);
this file wins for anything project-specific.

Decisions and their rationale: `RECORD/2026-12-12.project-vision`.

## Stack

| Area | Choice |
|------|--------|
| Backend / CLI | Go 1.27 (`go.mod`), single static binary. Helm SDK + client-go. |
| Web UI | [jq79](https://github.com/jgermade/jq79) single-file `.html` components, TypeScript, Vite+ (with the `jq79/vite` plugin), npm. Built into `internal/web/dist` and embedded in the Go binary (`go:embed`). |
| Type checking | TypeScript 7 (typescript-go, native): `tsc --noEmit` is the authoritative type check. `vp check` runs format + lint only (its own `tsrs` type check stays off). |
| Graph view | elkjs for layout, SVG rendered by jq79 components, framework-agnostic pan/zoom. |
| Target clusters | k3s only (k0s out of scope for now), bootstrapped over SSH. Installed from the release binary with a checksum pinned in k8smatic and a k8smatic-owned systemd unit (no `get.k3s.io` script). systemd hosts only, cgroup v2 required. |
| Web auth | Email + OTP and passkeys (WebAuthn). |
| Dev mail | [Mailpit](https://mailpit.axllent.org/) run from its binary (no containers). |
| License | Apache-2.0. |

## Layout

```
cmd/k8smatic/        CLI entry point
internal/version/    build metadata (set with -ldflags)
internal/remote/     Runner interface + SSH implementation (known_hosts enforced)
internal/preflight/  read-only host probe (probe.sh) and pure evaluation rules
internal/web/        HTTP handler + embedded UI (dist/ is build output)
internal/k3s/        pinned k3s releases + checksums, config.yaml, systemd unit, kubeconfig
internal/bootstrap/  idempotent init: plan, firewall, install, service, readiness
internal/stack/      (M1) stack file schema, validation, apply (Helm SDK)
internal/graph/      (M3) resource graph from watches
web/                 jq79 + TS frontend (Vite+)
scripts/             maintenance scripts (e.g. k3s-checksums.sh to pin a k3s release)
```

- `internal/web/dist/` holds only `.gitkeep` in git (copied from `web/public/`); the
  build output is ignored. Without a build, Go still compiles and the UI answers 503.
- `go.mod` uses `ignore ./web/node_modules` so `./...` skips Go code shipped in npm
  packages.

## Frontend rules

- Components stay thin. Logic (graph model, API client, layout, diff) lives in plain
  `.ts` modules, because the TS inside `.html` components is transpiled but **not
  type-checked**.
- The UI must run under a strict CSP without `'unsafe-eval'` or `'unsafe-inline'`
  (jq79 `safeEval`; verified in a browser in M0). The policy lives in
  `internal/web.ContentSecurityPolicy` and is enforced by tests.
- `web/package.json` aliases `vite` to `@voidzero-dev/vite-plus-core` (dependency and
  `overrides`), as Vite+ requires, so `jq79/vite` and Vite+ share one Vite. Keep the
  alias version in step with `vite-plus` when upgrading.

## Stack file

Own versioned schema (`apiVersion: k8smatic/v1`) covering cluster settings and
releases in one file. The `releases` section mirrors Helmfile's shape
(`name`, `namespace`, `chart`, `version`, `values`) so conversion stays trivial.

## Cluster bootstrap

- `init` is idempotent: it plans only what differs and can always be re-run.
- k3s binaries are verified against sha256 values compiled into k8smatic
  (`internal/k3s`); add versions with `scripts/k3s-checksums.sh`, never by trusting a
  checksum fetched at install time.
- k3s settings live in `/etc/rancher/k3s/config.yaml`, owned by k8smatic. The bundled
  Traefik is disabled: Traefik comes from the stack file like any other chart.
- Host firewall (ufw/firewalld) changes are always shown and confirmed (`--yes` to
  skip the prompt). Provider firewalls are out of reach and only reported.
- Kubeconfigs go to `<user config dir>/k8smatic/<cluster>/kubeconfig` (mode 0600);
  `~/.kube/config` is never touched.

## Web access and auth

Two modes from the same binary, **both require login** and share the same setup and
auth flow:

- **Local** (`k8smatic ui`): binds to `127.0.0.1` only, uses the local kubeconfig.
  Passkeys work on `http://localhost` (secure context). SMTP in development: Mailpit.
- **In-cluster**: served behind Traefik with cert-manager TLS; passkeys need HTTPS and a
  stable domain (the WebAuthn RP ID).

Roles:

- **owner** — one or more; **there is always at least one**. Manages users (owners and
  admins), SMTP and instance settings; also has every admin permission.
- **admin** — operates the cluster through the UI. Invited by an owner by email.

Role rules (enforced in the backend, covered by tests):

- An admin can never change an owner's role, permissions or credentials.
- The last remaining owner cannot be demoted, removed or delete itself.
- Admin permission model: see "Admin permissions" below.

Setup mode (no owner exists):

1. The binary starts in setup mode and prints a one-time **setup token** to the
   terminal (stdout / pod logs). Only setup endpoints are exposed.
2. In the web, the token unlocks a form for the **owner email** and the **SMTP
   settings**.
3. An OTP is sent to that email through that SMTP. Entering it confirms both at once:
   the email belongs to the owner and the SMTP works.
4. Only then is anything persisted; setup mode ends and the owner registers a passkey.

Login: passkey as the daily method; email + OTP for invitations and recovery.

Security invariants:

- Setup token: single-use, short-lived, compared in constant time, never persisted
  in plain text.
- OTPs: short-lived, stored hashed, attempt-limited.
- Users, credentials and SMTP settings are stored in a Kubernetes Secret in the
  k8smatic namespace (in-cluster) or a `0600` local file (local mode). No external DB.
- No web UI ships, in either mode, without auth in place.

### Admin permissions

- Only owners manage users and instance settings; admins operate the cluster and
  cannot invite or manage any user.
- The backend never acts with its own identity on behalf of users: every cluster
  request uses Kubernetes **impersonation** (`k8smatic:<email>`, groups
  `k8smatic:owners` / `k8smatic:admins`). Permissions are plain RBAC bindings, and the
  Kubernetes audit log shows the real user.
- Initially both groups are bound to full cluster access; namespace scoping later is
  just RoleBindings, with no custom permission engine.
- Every mutating action is recorded in an app-level audit log (who, what, when).
- The identity k8smatic connects with needs the `impersonate` verb: the k3s admin
  kubeconfig has it in local mode; the in-cluster ServiceAccount gets an explicit
  ClusterRole for it.
- A read-only "viewer" role is a possible later addition, not in scope now.

## Local development

- Mail: run Mailpit from its binary (SMTP `localhost:1025`, UI `localhost:8025`).
  End-to-end tests read OTPs through the Mailpit HTTP API.
- Go unit tests use an in-process fake SMTP; they do not require Mailpit.

## Verification commands

```sh
make check        # everything below
make check-go     # gofmt -l cmd internal (must be empty), go vet ./..., go test ./...
make check-web    # cd web && npm ci && npx vp check && npx tsc --noEmit && npx vp test
make build        # vp build into internal/web/dist, then go build -o bin/k8smatic
```

CI (`.github/workflows/ci.yml`) runs `check-go`, `check-web` and `build`.

## Dependencies

Do not add or upgrade dependencies without asking (AGENTS.md). In use: Go
standard library and `golang.org/x/crypto` (ssh, agent, knownhosts); web: jq79,
vite-plus, typescript. Approved direction, added when the code needs them: Helm SDK,
client-go, a WebAuthn library (`go-webauthn/webauthn`), elkjs.

## Boundaries

- Never run bootstrap commands against real hosts from tests; use fakes or local VMs.
  SSH code is tested against an in-process SSH server (`internal/remote`).
- SSH host keys are always verified against known_hosts; unknown or changed keys are
  refused, never accepted automatically.
- Remote scripts are POSIX sh, embedded with `go:embed`, and syntax-checked in tests
  (`sh -n`). Preflight scripts must stay read-only.
- Never log the setup token after first print, OTPs, SMTP passwords or kubeconfigs.
