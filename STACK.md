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
internal/remote/     Runner interface + SSH implementation (known_hosts enforced) + Local (init --local)
internal/preflight/  read-only host probe (probe.sh) and pure evaluation rules
internal/web/        HTTP handler + embedded UI (dist/ is build output)
internal/auth/       users, roles, setup token, email codes, sessions, SMTP, audit log (no HTTP)
internal/server/     JSON API under /api, cross-site checks, impersonation, RBAC bindings
internal/k3s/        pinned k3s releases + checksums, config.yaml, systemd unit, kubeconfig
internal/helmcli/    optional helm CLI for manual use: pinned to the SDK version, tarball checksums
internal/bootstrap/  idempotent init: plan, firewall, install, service, readiness; Uninstall
internal/stack/      stack file schema (k8smatic/v1), strict validation, order, values, JSON Schema
internal/apply/      apply with the Helm 4 SDK: install/upgrade, digest labels, orphans, prune,
                     diff (dry-run render + SSA dry run) and drift repair
internal/status/     cluster report: nodes, releases, object health (kstatus), stack comparison
internal/graph/      resource graph: Build (pure), Watch (informers), Hub (one watch per identity)
internal/inspect/    details panel reads: events, Pod logs, Helm release values (masked)
internal/install/    in-cluster deployment: detect ingress/cert-manager, plan the stack, embedded chart
internal/actions/    node actions from the UI: restart, scale, delete a Pod
internal/stackstore/ where the UI's stack lives: the ui -f file or the in-cluster ConfigMap
web/                 jq79 + TS frontend (Vite+): src/App.html, src/views/*.html, src/lib/*.ts
scripts/             maintenance scripts (e.g. k3s-checksums.sh to pin a k3s release), test-setup.sh
site/                GitHub Pages: setup.sh (the one-line setup wizard) and index.html
Dockerfile           in-cluster image, packaging the release binaries (no build inside)
examples/            example stacks (CLI and in-cluster), the JSON Schema copy and a local chart
docs/                user guide (getting started, stack file, CLI, web UI, security, operations)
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

## Design system

The look is a "technical drawing": cool paper with a dot grid, ink lines, square
corners and registration marks on panels; graphite and pale ink in dark. Color is
reserved for meaning, with one exception: the spectrum (`--spectrum`, cyan to
violet to magenta) leads the primary action (a softer blue-to-violet gradient
that keeps white text at AA), view titles, the active tab and the gear of the mark. The reference is the `/styleguide/` page (`web/styleguide/`,
`web/src/Styleguide.html`), built into the binary as a static page with no API
calls; `make e2e` loads it.

- Tokens live in `web/src/styles/tokens.css` (one `light-dark()` value per token);
  shared element and class styles in `web/src/styles/base.css`. Components use the
  tokens and add only their own rules in `<style>`; no hard-coded colors elsewhere.
- Ink (`--fg`) does the structure and the primary button. One signal indigo
  (`--accent`, `--chrome-accent` on the ink header) for links, focus and selection.
  `--ok`, `--warn`, `--bad`, `--unknown` only for health; `--change` (plus ok/bad)
  only for diffs.
- Monospace is the voice: titles and Kubernetes identifiers or commands (`.id`,
  `code`). Text, labels and buttons are the system sans. Sentence case everywhere:
  nothing is set in capitals except status tags (`.badge`, `.g-tag`). Numbers in
  tables use `.num`.
- One type scale: 12px labels, 14px text, 16px section titles (`h2`), 28px the view
  title (`h1`). Every view opens with a `.view-head`: its `h1`, one `.state` line
  saying how things stand, and its main action in `.actions`.
- State is never shown by color alone: badges add an SVG shape and a word, graph
  nodes a stripe and a kind label, edges a line style.
- **Glyphs are SVG, never Unicode characters.** Icons, checks, carets, health
  shapes and separators come from `web/src/lib/icons.ts` (16x16 paths bound with
  `:d`); separators are `<svg class="sep">`. UI text is plain ASCII (`...`, not an
  ellipsis character). `e2e/styleguide.spec.ts` fails on any non-ASCII text.
- **No native checkboxes or radios.** Use `<label class="choice">` with the input
  first (kept for keyboard, forms and screen readers, but invisible) followed by
  the SVG that draws it (`.frame` + `.mark` as `.tick` or `.pip`); see the
  styleguide's Controls section.
- **Selects are customizable selects** (`appearance: base-select`): the first child
  is `<button><selectedcontent></selectedcontent>` + caret icon, and each option
  holds the check icon and a `<span>` label. Browsers without base-select fall back
  to the native control. Options from `:each` need a static first option
  (`<option value="" hidden></option>`): the HTML parser copies the first option
  into `<selectedcontent>` before jq79 runs, and jq79 would evaluate that copy out
  of the loop's scope.
- Every text/background pair the styles use meets WCAG AA (4.5:1) in light and dark;
  `web/src/styles/tokens.test.ts` checks it. Add new pairs there.
- 14px base text, 4px spacing (`--space-*`) on a 16px paper grid, radii 1-3px,
  hairlines.
- Motion answers the pointer and nothing else (`--m-in` 150ms, `--m-out` 120ms,
  `--m-press` 90ms, `--m-panel` 200ms, `--m-field` 140ms, one `--ease`, no
  overshoot; all zero under reduced motion). Buttons step their fill and lift 1px
  on hover (fine pointers only), sink 1px and scale .985 on press; links and
  `button.link` rest on a faint hairline and draw a 1px line left to right; a graph
  node lifts 2px; fields take the accent border and a 3px soft ring; the select
  picker fades in with a 6px drop; a checkbox tick grows in from 70%. Transform,
  opacity and colours only; never width, height or position, never on scroll. The
  focus ring has no transition.
- Text has four levels: `--fg`, `--fg-muted`, `--fg-subtle` (metadata, `.meta`,
  on sheets only) and `--fg-disabled`. Every button's hit area reaches 44px tall
  through a `::after`, whatever its drawn height.
- The graph has its own surfaces: `--board` (the dotted drawing board,
  `--board-dot`) and `--node` (node cards). In dark the board is lifted off the
  sheet and the nodes sit a step above it, so the drawing reads.
- Depth: sheets of paper on a desk, lit from above. Layered shadows in the ink's
  cool hue (`--sh`), three heights: `--raise-1` controls, `--raise-2` panels and
  the top bar, `--raise-3` what floats (details panel, popovers, the apply
  confirmation); fields and the graph canvas are pressed in (`--press`). In dark,
  raised surfaces are also lighter (`--surface-raised`). Never plain black shadows,
  never a single-layer blur. In dark, shadows are lighter and every raise also
  carries a 1px light ring (`--ring`), since shadows barely read there. The desk (`--bg`) is clearly deeper than the sheets
  (`--surface`), lit by two washes (`--wash-signal` violet from the top left,
  `--wash-warm` cyan); a view's head is a band tinted with `--accent-soft`; the graph
  sits on a dotted, sunken board with releases as indigo-tinted plates; list rows
  that need attention carry a `--bad-soft`/`--warn-soft` wash and a rule. The landing page (`site/index.html`) uses the same
  tokens, copied, since it is a standalone page.
- The mark: a seven-tooth gear holding a seven-spoke helm, a gear in the spectrum
  (`url(#spectrum)`) around an indigo helm (`--mark-gear`, `--mark-helm`; `--chrome-mark-*` on the header). Generated by
  `scripts/logo.py` into `web/public/{logo,favicon}.svg`, `site/favicon.svg` and `web/src/lib/logo.ts`;
  edit the parameters there and keep its colors in step with tokens.css.
  The wordmark is `k8s<span class="matic">matic</span>` in one word, "matic" in the
  helm's indigo (`--mark-helm`, `--chrome-mark-helm` on the header).
- Graph vocabulary (M3): `.g-node` (+ health class, `.selected`), `.g-group.namespace`
  (dashed) and `.g-group.release` (tinted), `.g-edge.owns` (solid) and
  `.g-edge.routes` (dashed).
- No inline `style` attributes (blocked by the CSP); bind classes instead.

## Stack file

Own versioned schema (`apiVersion: k8smatic/v1`, `kind: Stack`) covering cluster
settings (`cluster`, used by `init -f`) and releases (used by `apply`) in one file.
The `releases` section mirrors Helmfile's shape (`name`, `namespace`, `chart`,
`version`, `values`, `set`); `values` (inline) and `valuesFiles` (paths) are separate.
Example: `examples/stack.yaml`. JSON Schema: `internal/stack/schema.json` (copied to
`examples/`; tests keep both in step with the Go structs).

Rules (decided 2026-12-12):

1. Exact chart versions only (no ranges, `latest` or partial versions); local charts
   too, and the loaded chart must report exactly that version.
2. Strict parsing: unknown fields are errors; all problems are reported at once.
3. No secrets in the file and no templating: `set` reads from `env` or `file`
   (trailing newline trimmed). All values are resolved before anything changes.
4. Install order is file order, adjusted by `needs: [namespace/name]`; cycles and
   unknown needs are errors.
5. Plain manifests go in local charts (see `examples/charts/issuers`).
6. apply never deletes: releases of the stack missing from the file are reported as
   orphaned; `--prune` uninstalls them.
7. Per-release defaults: `createNamespace: true`, `wait: true`, `timeout: 5m`.
8. `init -f` and `apply -f` share the file; command-line flags win.

Apply internals:

- Releases carry the labels `k8smatic.dev/stack=<name>` and `k8smatic.dev/digest`
  (sha256 of chart files + computed values, 40 hex). An unchanged digest means no new
  revision, unless the live objects drifted (see below).
- The stack is the source of truth: upgrades of server-side-applied releases force
  conflicts, taking over fields other managers set (`kubectl scale`, a manual edit).
  Client-side releases (e.g. made by the Helm 3 CLI) get Helm's three-way merge.
- Drift: when the digest is unchanged, apply runs the same check as `diff`; if any
  object would change, the release is upgraded again and reported as `repaired`.
- A release that exists without this stack's label is refused unless `adopt: true`.
- A release whose revisions all failed is reinstalled (`Replace`), not upgraded.
- Classic repositories are used by URL (no `helm repo add`); OCI uses the
  `helm registry login` credentials. Charts are cached under the user cache dir.
- `k8smatic diff` (decided 2026-12-13) renders each release as apply would (a Helm
  dry run with `DryRunServer`, so `lookup` works), then compares every object with the
  live one through a server-side apply dry run (field manager `k8smatic`, forced).
  Output: a unified diff per object (create / update / delete, plus orphaned
  releases), `--json` for tools; exit 0 no changes, 1 changes, 2 error. Volatile
  metadata and `status` are ignored. Secret `data`/`stringData` values are never
  printed: they show as `(hidden)` or `(hidden, changed)`.
- `k8smatic rollback <namespace/name>` (decided 2026-12-13) is a temporary emergency
  fix: Helm's rollback restores the old revision's labels, digest included, so the
  next apply returns the release to the stack file (the command warns). Default
  target: the last good (deployed/superseded) revision before the current one;
  `--to N` picks one, `--list` shows the history. Only releases of the stack, and only
  revisions made by it: the next apply would refuse any other.
- Server-side apply semantics: a field another manager added that the chart does not
  set (an extra label, an annotation) is kept by apply, so diff does not report it.
- YAML is parsed as YAML 1.1 (sigs.k8s.io/yaml): unquoted `y`, `n`, `no`, `on`... are
  booleans. Quote such strings.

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
- Files k8smatic writes on the host start with `# Managed by k8smatic`. A k3s without
  that marker in its unit or config is **foreign**: `init` never changes it silently.
  It shows what it found and what it would change, and asks (`--take-over-k3s` skips
  the question). Declining, or having no way to ask, stops before any change.
- **Adopting** a foreign k3s (`internal/k3s/adopt.go`) keeps its config file keys and
  its `k3s server` flags, moved from the unit into `config.yaml` below
  `k3s.AdoptedMarker`. It keeps its version (only if the binary's sha256 is a pinned
  build) and the bundled Traefik. tls-san is merged with k8smatic's. Later runs keep the
  same settings. Only `k3s server` units shaped like the upstream install script's
  are understood; anything else (agents, short flags) is refused, never guessed.
  Values of secret-looking keys (token, password, datastore-endpoint...) are never
  printed.
- Version changes are checked against the installed version: no downgrades, at most
  one minor per run.
- Helm: k8smatic embeds the Helm 4 SDK and never runs a helm binary (owner's
  decision, 2026-12-13). `init --helm-cli` (setup.sh asks) also installs the helm CLI
  for manual use. It is pinned to the SDK version in go.mod (a test enforces it) and
  its tarball sha256 is compiled in. `/var/lib/k8smatic/helm-cli` records that
  k8smatic installed it, so later inits keep it updated and `uninstall --local`
  removes it. A helm installed some other way, found anywhere in the PATH (package
  manager, snap, `/usr/local/bin`), is never touched. Nothing is installed next to it,
  so it is never shadowed, and setup.sh does not offer the CLI.

## Web access and auth

Two modes from the same binary, **both require login** and share the same setup and
auth flow:

- **Local** (`k8smatic ui`): binds to a loopback IP only (refuses anything else, as it
  has no TLS), uses the cluster's kubeconfig, and keeps `auth.json` and `audit.jsonl`
  (both `0600`) next to it in `<UserConfigDir>/k8smatic/<cluster>/`. The URL it prints
  is `http://localhost:<port>`: `localhost` is a secure context and a valid WebAuthn
  RP ID, an IP address is not. SMTP in development: Mailpit.
- **In-cluster** (`k8smatic install` deploys it; the pod runs `k8smatic serve`): users and
  settings in the `k8smatic-auth` Secret of the `k8smatic` namespace, audit log as JSON
  lines on stdout. One replica, `Recreate` (sessions live in memory). With a domain it
  is served at `https://<domain>` behind the cluster's ingress, with a Let's Encrypt
  certificate (cert-manager, HTTP-01): passkeys need HTTPS and a stable domain (the
  RP ID). Without a domain the Service stays ClusterIP and is reached with
  `ssh -L 7988:<ClusterIP>:80`, so the origin is `http://localhost:7988`. Changing the
  domain later means registering passkeys again; email sign-in keeps working.
- The pod's service account can only impersonate (`users`, `groups`) and read/update its
  two Secrets; everything the UI does on the cluster is done as the signed-in user.
  The kubelet probes `/healthz`, which skips the Host check.
- In-cluster setup token: `k8smatic install` generates it, prints the link to whoever
  ran it, and stores only its sha256 and expiry in the `k8smatic-setup` Secret; `serve`
  polls that Secret while no owner exists. Running `install` again gives a new link.
  The token never reaches the pod logs.

Roles:

- **owner** — one or more; **there is always at least one**. Manages users (owners and
  admins), SMTP and instance settings; also has every admin permission.
- **admin** — operates the cluster through the UI. Invited by an owner by email.

Role rules (enforced in the backend, covered by tests):

- An admin can never change an owner's role, permissions or credentials.
- The last remaining owner cannot be demoted, removed or delete itself.
- Admin permission model: see "Admin permissions" below.

Setup mode (no owner exists):

1. The binary starts in setup mode and a one-time **setup token** is shown to whoever
   started it: `k8smatic ui` prints it on the terminal; in-cluster, `k8smatic install`
   prints it (never the pod logs). Only setup endpoints are exposed.
2. In the web, the token unlocks a form for the **owner email** and the **SMTP
   settings**.
3. An OTP is sent to that email through that SMTP. Entering it confirms both at once:
   the email belongs to the owner and the SMTP works.
4. Only then is anything persisted; setup mode ends and the owner registers a passkey.

Login: passkey as the daily method; email + OTP for invitations and recovery.

Passkeys (`go-webauthn/webauthn`):

- The relying party comes from the UI's origin: RP ID = its host name, the only
  accepted origin = the origin itself. Without a stable origin, passkeys are off.
- Discoverable credentials only (resident key required) and user verification
  required, so a passkey alone is a full sign-in; login names no user.
- Ceremonies live in memory for 5 minutes, are single-use and bound to the user who
  started a registration; at most 1000 pending (login begins are unauthenticated).
- A signature counter that goes backwards (cloned authenticator) refuses the login.
- Users manage their own passkeys; owners can also remove anyone's (lost device).
  At most 20 per user.
- Go tests use `internal/auth/passkeytest`, a software ES256 authenticator that
  answers the same JSON a browser's `PublicKeyCredential.toJSON()` produces.

Security invariants:

- Setup token: single-use, short-lived, compared in constant time, never persisted
  in plain text.
- OTPs: short-lived, stored hashed, attempt-limited.
- Users, credentials and SMTP settings are stored in a Kubernetes Secret in the
  k8smatic namespace (in-cluster) or a `0600` local file (local mode). No external DB.
- No web UI ships, in either mode, without auth in place.
- Sessions: random 32-byte token in the `k8smatic_session` cookie (HttpOnly,
  SameSite=Strict, Secure over HTTPS); only its hash is kept, in memory. 12 h maximum,
  2 h idle. A restart signs everyone out; session secrets are never persisted.
- Code emails: one per address per 30 s and five per hour; requesting a code answers
  the same whether or not the address is a user.
- HTTP API: no CSRF token. Every request must carry an expected `Host` (defeats DNS
  rebinding of the localhost listener); every non-GET `/api` request must carry an
  `Origin` equal to the server's own origin and, when it has a body, a JSON content
  type (so plain HTML forms cannot reach it). Request bodies are strict JSON (unknown
  fields refused, 64 KiB maximum). API responses are `no-store`.
- Role checks use the actor's current role from the stored state, never a copy held
  by the session.

### Admin permissions

- Owners change the SMTP settings after setup (`GET/POST /api/settings/smtp`,
  `POST /api/settings/smtp/confirm`, Settings page; decided 2026-12-13). Like setup,
  a code goes to the acting owner through the new server and nothing is saved until
  it is entered. The password is never returned (`hasPassword` only); an empty one
  keeps the stored password only for the same host and username, so it is never sent
  to another server. Settings codes have their own rate-limit budget per address.
  Audit: `settings.smtp_code_sent`, `settings.smtp` (target `host:port`).
- Only owners manage users and instance settings; admins operate the cluster and
  cannot invite or manage any user.
- The backend never acts with its own identity on behalf of users: every cluster
  request uses Kubernetes **impersonation** (`k8smatic:<email>`, groups
  `k8smatic:owners` / `k8smatic:admins`). Permissions are plain RBAC bindings, and the
  Kubernetes audit log shows the real user.
- Initially both groups are bound to full cluster access; namespace scoping later is
  just RoleBindings, with no custom permission engine. `k8smatic ui` creates the
  ClusterRoleBindings `k8smatic:owners` and `k8smatic:admins` (to `cluster-admin`)
  when missing and never modifies existing ones, so narrowing them with kubectl sticks.
- Every mutating action is recorded in an app-level audit log (who, what, when).
- The identity k8smatic connects with needs the `impersonate` verb: the k3s admin
  kubeconfig has it in local mode; the in-cluster ServiceAccount gets an explicit
  ClusterRole for it.
- A read-only "viewer" role is a possible later addition, not in scope now.

## Resource graph

- `internal/graph.Build` turns objects into nodes and edges: `owns` (ownerReferences),
  `routes` (Service selectors to Pods; Ingress, Gateway API routes and Traefik
  IngressRoutes to Services; Gateways to routes) and `mounts` (Pod to PVC). The Helm
  release (`meta.helm.sh/release-*` annotations) is inherited down the owner chain.
  Health comes from kstatus. ReplicaSets scaled to zero are dropped.
- `Watch` uses dynamic informers on `graph.Resources`. **Secrets and ConfigMaps are
  never watched**: the graph holds no secret data. Kinds the identity cannot list
  are skipped and reported in `missing`. managedFields and last-applied annotations
  are stripped from the caches. Snapshots are debounced (300 ms quiet, 2 s max).
- `Hub` runs one watch per impersonated identity, shared by its tabs, stopped a
  minute after the last one closes. Watches always run as the web user
  (impersonation), never as k8smatic's own credentials.
- `GET /api/graph/events` is a server-sent event stream of whole snapshots
  (`graph`), `error` when the watch fails, and `end` when the session ends or the
  role changes (re-checked every 15 s with `auth.Peek`, which does not refresh the
  session: an open graph tab does not keep an idle session alive).
- Web: `src/lib/graph.ts` (pure, unit-tested) folds a Deployment's ReplicaSets away,
  collapses Pods of one owner into a counted node, nests release groups in namespace
  groups, collapses groups, and builds the ELK input (ROOT coordinates).
  `src/lib/layout.ts` runs ELK in a worker. `src/components/ResourceGraph.html` draws
  it (pan, zoom, keyboard-focusable nodes, details panel); `src/views/Graph.html`
  feeds it from the stream. The styleguide draws it from `src/lib/graph.sample.ts`,
  which `e2e/graph.spec.ts` exercises without a cluster.
- Details panel (`src/components/NodeDetails.html`, read-only, impersonated): tabs
  Events (`GET /api/inspect/events?id=...`, the node's objects plus the hidden ones
  behind it, at most 50), Logs (`/api/inspect/logs`, last 500 lines, at most 2000 and
  512 KB, with a Follow checkbox polling every 3 s) and Values (`/api/inspect/release`).
  **Helm values are masked on the server**: scalars under keys that look secret
  (password, secret, token, key, auth, cert, ...) become `(hidden by k8smatic)`,
  with no way to reveal them in the UI; `helm get values` is the tool for that.
  `internal/inspect` holds the logic.
- Reactive statements (`$:`) must not write store values they read (jq79 stops
  after 100 rounds); keep counters and similar state in closures.

### Visual diff (M4, decided 2026-12-13)

- "Compare with stack" calls `GET /api/diff`: the server runs the same `apply.Diff`
  as `k8smatic diff`, impersonating the web user (Helm dry run and SSA dry runs), and
  returns a `server.Plan`: the per-release changes (unified diffs, Secret values
  masked) and a graph built with `graph.Build` from the rendered objects, which
  carries no object contents. The stack comes from the UI's stack source (see
  "Stack source" below); without a stack the answer is 409 and the UI says how to get
  one.
- `web/src/lib/diff.ts` `overlay` lays the plan over the live graph: changed and
  removed objects keep their live node and health, objects to be created come from the
  plan's graph with `unknown` health, and plan edges that touch them are `planned`.
  The plan is a snapshot ("Compare again"); the live graph keeps updating under it.
- Drawing: added = dashed box tinted `--ok`, changed = heavy `--change` frame, removed
  = dashed `--bad` box with the name struck through; each with a tag (glyph from
  `ICON.plus` / `ICON.change` / `ICON.minus` plus the word add / change / remove).
  Groups and collapsed groups show "N changed". The details panel adds a Diff tab
  and hides the live tabs for objects that do not exist yet.
- E2E against a cluster: `E2E_KUBECONFIG=... E2E_STACK=stack.yaml make e2e` also
  compares the cluster with the stack file in the browser; with
  `E2E_WORKLOAD=apps/Deployment/<ns>/<name>` (a Deployment of the stack) it also scales
  it, rolls its release back and applies the stack again.

### Actions from the UI (M4, decided 2026-12-13)

- Node actions (`POST /api/actions`, `internal/actions`): restart (Deployment,
  StatefulSet, DaemonSet: the `kubectl.kubernetes.io/restartedAt` template annotation,
  which the chart does not own, so apply keeps it and diff ignores it), scale
  (Deployment, StatefulSet, ReplicaSet, through the `scale` subresource, 0 to 100) and
  delete a Pod. Only those kinds; anything else is a 400 before reaching the cluster.
  Field manager `k8smatic-ui`.
- Stack actions: `POST /api/apply` (the whole stack, with drift repair, never
  `--prune`), `GET /api/releases/{ns}/{name}/history`,
  `POST /api/releases/{ns}/{name}/rollback` (`{"to": 0}` = last good revision). They
  need a stack (409 otherwise), run one at a time (409 while another
  runs), and run detached from the request with a 30 min limit: a closed tab must not
  cut a Helm upgrade short.
- Everything runs as the signed-in user (impersonation) and is recorded in k8smatic's
  audit log (`cluster.restart|scale|delete`, `stack.apply`, `release.rollback`, with
  the outcome), besides the Kubernetes audit log.
- Temporary changes say so before and after: scaling a Helm-managed object and a
  rollback are undone by the next apply (the stack file is the source of truth). The
  UI confirms every action inline (never `window.confirm` for these, so the warning is
  readable), then compares again when a comparison is open.

### Stack source (decided 2026-12-13)

- `k8smatic ui -f stack.yaml`: the file on that machine, read again on every compare,
  apply and rollback. The Stack page shows it read-only (edit it there). Without `-f`
  there is no stack and the page says how to start with one.
- In-cluster `serve`: the ConfigMap `k8smatic/k8smatic-stack` (key `stack.yaml`,
  label `app.kubernetes.io/managed-by=k8smatic`), edited in the Stack page.
  `GET /api/stack` returns it (a commented starter when it does not exist yet);
  `PUT /api/stack` (`{"text", "version"}`, 256 KB limit) writes it as the signed-in
  user (impersonation, field manager `k8smatic-ui`) and records `stack.edit` in the
  audit log. `version` is the ConfigMap's resourceVersion (`""` creates it): a stale
  version is a 409 and the page offers to reload, so two editors never overwrite each
  other silently. An invalid stack is a 422 with the list of problems and nothing is
  written.
- In-cluster stacks are restricted (`stack.ValidateInCluster`): no local charts, no
  `valuesFiles`, no `set` entries from `env` or `file`, and no release named
  `k8smatic` (the UI's own). Those would read the pod's filesystem or environment,
  which holds the ServiceAccount token and the setup secrets. Charts come from
  repositories or `oci://` registries and values are inline. A ConfigMap is readable
  by anyone with ConfigMap read access in the namespace: the page says to write no
  secrets there.

## In-cluster install and setup.sh

- `k8smatic install` (on the server, with the kubeconfig of `init --local`, cluster name
  `local`) deploys the embedded chart `internal/install/chart/k8smatic` through the
  same apply code as stack files (stack name `k8smatic`). It reuses an ingress class
  (traefik first, then the default one) and cert-manager when the cluster has them;
  otherwise it adds Traefik and/or cert-manager at pinned versions
  (`install.TraefikVersion`, `install.CertManagerVersion`). The `k8smatic-install`
  ConfigMap records the domain, the image and which of those it added. A reinstall
  keeps the domain unless `--domain` or `--no-domain` is given, and keeps managing what
  it added.
- The image is `ghcr.io/jgermade/k8smatic:<binary version>`; development builds must
  pass `--image`. The GHCR package must be public for clusters to pull it without
  credentials.
- `k8smatic uninstall` removes the release, the Traefik and cert-manager it added
  (never ones the cluster had), the `k8smatic:*` bindings and, unless `--keep-data`,
  the namespace. With `--local` it also undoes `init --local`: an adopted k3s gets
  the config and unit saved in `/etc/rancher/k3s/k8smatic-backup` back (never
  removed); a k3s k8smatic installed is removed only with `--remove-k3s`.
- `site/setup.sh` (served at `https://jgermade.github.io/k8smatic/setup.sh`) is a POSIX
  sh wizard run as root on the server: install, reinstall, update, uninstall. It
  verifies the release binary against the release's `checksums.txt` and leaves all
  the work to the binary (`init --local`, `install`, `uninstall`). It asks on
  `/dev/tty`, since stdin is the script when piped from curl. With no terminal it
  refuses to guess: the `K8SMATIC_*` variables documented at its top drive it
  unattended. `scripts/test-setup.sh` tests it under dash with `file://` releases and a
  fake binary.

## Releases and CI

- `.github/workflows/build.yml` runs on `main`, on pull requests and when called by the
  release. It runs `check-go`, `check-web`, `check-setup` and `e2e`, then `make dist`
  (linux amd64/arm64/armv7 plus `checksums.txt`, uploaded as the `dist` artifact).
- `.github/workflows/release.yml` is manual: choose patch, minor or major. It bumps the
  newest `vX.Y.Z` tag (`v0.0.0` when there is none) and calls build.yml with that
  version. Then it creates the tag and GitHub release with the binaries (a pre-release
  by default, until 0.1), pushes the multi-arch image to GHCR (`:<version>`,
  `:latest`) and deploys `site/` to GitHub Pages. Pages must use "GitHub Actions" as its
  source.
- Release asset names are part of setup.sh's contract: `k8smatic-linux-<amd64|arm64|armv7>`
  and `checksums.txt`.

## User documentation

- `docs/` is the user guide; `README.md` stays a short entry point linking to it, and
  `SECURITY.md` says how to report vulnerabilities. STACK.md is for contributors.
- Changes in behaviour a user sees (a flag, a stack field, a UI page or action, a
  security property) update `docs/` in the same change.
- Tests keep two pages honest: `cmd/k8smatic/docs_test.go` requires a section in
  `docs/cli.md` for every command and every flag of its `-h` output;
  `internal/stack/schema_test.go` requires every schema property in
  `docs/stack-file.md`, and checks that both examples parse (the in-cluster one also
  under `ValidateInCluster`).

## Local development

- Toolchain: `make install` runs `scripts/tools.sh` first. Go 1.21+ in PATH is used
  as is (GOTOOLCHAIN=auto fetches the `go.mod` version); otherwise Go is downloaded
  into `.tmp/tools/go` (pinned, sha256 from go.dev). Node.js in the range vite-plus
  supports (`^22.18 || ^24.11 || >=26`, `scripts/versions.sh`) is used as is;
  otherwise `nvm install` (reads `.nvmrc`: 24) when nvm is installed, else a pinned,
  sha256-checked download. `.tmp/tools/node` points at the nvm version or the
  download. The Makefile puts `.tmp/tools/*/bin` first in PATH and sets
  `SHELL := /usr/bin/env sh`: with the default shell, Apple's make 3.81 runs simple
  commands itself and looks them up in its original PATH (confirmed with strace on
  a make 3.81 build). No sudo, nothing
  system-wide. `make require` (before test, up, check, web) only checks, and points
  to `make install`.
- `make install` (`make i`): the toolchain above, then `go mod download`, `npm ci` in
  web/, pinned Mailpit, pinned k3d (`scripts/k3d.sh`, sha256 from the release's
  checksums.txt).
  `make test`: unit tests only (Go and web), quicker than `make check`.
- `make up` (`scripts/dev.sh`): Mailpit (SMTP `127.0.0.1:1025`, UI `:8025`),
  `vp build --watch` into `internal/web/dist`, and `k8smatic ui` on `:7979` serving
  that directory from disk (`K8SMATIC_DEV_WEB_DIR`, read only by `ui`, never by
  `serve`), so a front-end change shows on refresh without rebuilding Go. Without
  `KUBE` it creates (or starts) a k3d cluster `k8smatic-dev` (needs Docker; `--no-lb`,
  Traefik disabled so `examples/stack.yaml` installs its own) and uses
  `examples/stack.yaml` unless `STACK=` names another, with `ACME_EMAIL` defaulting
  to `dev@example.com`. Its kubeconfig goes to `.tmp/dev/k3d.kubeconfig` only (never
  `~/.kube/config`). The cluster outlives Ctrl-C; `make down` deletes it.
  `K3D_ARGS` adds `k3d cluster create` flags (a cgroup v1 Docker host needs
  `--k3s-arg --kubelet-arg=fail-cgroupv1=false@server:*`). `KUBE=` picks your own
  cluster instead; it is never the default kubeconfig, because the UI creates the
  `k8smatic:*` bindings in the cluster. Dev users persist in `.tmp/dev/`.
  Ports: `UI_PORT`, `UI_SMTP_PORT`, `UI_MAIL_PORT`. Go changes need a restart.
  It also sets `K8SMATIC_DEV_SMTP=127.0.0.1:<smtp port>` (read only by `ui`):
  `GET /api/state` then carries `setupSmtp` (host, port, security none; never a
  password) while setup is pending, and the setup form starts with Mailpit filled
  in. Nothing is saved from it: setup still confirms the server with a code.
- jq79 loads components outside the module graph, so `web/watch-sources.js` (plain
  JS: the project has no Node types) adds every `src/` and `styleguide/` file to the
  build watcher; without it, edits to `.html` components would not rebuild.
- `vp dev` is not used: the API checks `Host` and `Origin`, and passkeys need the UI's
  own origin, so the UI is always served by k8smatic itself.

- Mail: run Mailpit from its binary (SMTP `localhost:1025`, UI `localhost:8025`).
  `scripts/mailpit.sh` downloads the pinned version into `.tmp/bin/` and checks its
  sha256 (bump the version and all four sums together).
- Go unit tests use an in-process fake SMTP; they do not require Mailpit.
- Browser E2E (`make e2e`, `web/e2e/`, Playwright, Chromium only): `scripts/e2e.sh`
  starts Mailpit and the built `bin/k8smatic ui` in a throwaway `HOME`, then runs
  the specs, which read codes through the Mailpit API and use Chromium's CDP virtual
  authenticator for passkeys. Without `E2E_KUBECONFIG` the UI points at an
  unreachable API server (auth flows only); with it, the cluster view is checked
  too. `PW_CHROMIUM_PATH` overrides the browser binary (for a preinstalled one).
  The specs run in order against one instance; they also fail on any console
  error, warning or CSP violation.

## Verification commands

```sh
make install      # (make i) dependencies: Go modules, npm ci, Mailpit
make test         # unit tests only: go test ./..., vp test run
make up           # local development (scripts/dev.sh), see "Local development"
make help         # list the targets
make check        # everything below
make check-go     # gofmt -l cmd internal (must be empty), go vet ./..., go test ./...
make check-web    # cd web && npm ci && npx vp check && npx tsc --noEmit && npx vp test
make check-setup  # scripts/test-setup.sh: site/setup.sh under dash, fake releases
make build        # vp build into internal/web/dist, then go build -o bin/k8smatic
make dist         # release binaries for linux amd64/arm64/armv7 + checksums.txt
make e2e          # build, then scripts/e2e.sh (needs a Playwright Chromium)
```

CI (`.github/workflows/build.yml`) runs `check-go`, `check-web`, `check-setup`, `e2e`
and `dist`.
Changes to the web UI or to auth must pass `make e2e`.

## Dependencies

Do not add or upgrade dependencies without asking (AGENTS.md). In use: Go
standard library, `golang.org/x/crypto` (ssh, agent, knownhosts), Helm 4 SDK
(`helm.sh/helm/v4`, which brings client-go and the Kubernetes libraries), and
`sigs.k8s.io/yaml`, `github.com/go-webauthn/webauthn` (passkeys); web: jq79,
vite-plus, typescript, elkjs (pinned exactly; graph layout, run in a Web Worker),
`@playwright/test` (dev, pinned exactly; E2E only). Image base:
`gcr.io/distroless/static-debian12:nonroot`. Charts the installer may add: Traefik and
cert-manager (pinned in `internal/install`).

The Helm SDK makes the binary large: 110 MB unstripped, 78 MB with
`-ldflags "-s -w" -trimpath`, 25 MB gzipped (5 MB before Helm). Release builds strip
symbols. Kubernetes API types register at init, so the linker cannot drop them.

## Boundaries

- Never run bootstrap commands against real hosts from tests; use fakes or local VMs.
- apply is tested with the real Helm actions on in-memory storage and a fake kube
  client (`internal/apply`); charts come from test directories or an `httptest`
  repository. For manual checks without a full node, `k3s server --disable-agent`
  gives a real API server (pods never start, so use `wait: false`).
  SSH code is tested against an in-process SSH server (`internal/remote`).
- SSH host keys are always verified against known_hosts; unknown or changed keys are
  refused, never accepted automatically.
- Remote scripts are POSIX sh, embedded with `go:embed`, and syntax-checked in tests
  (`sh -n`). Preflight scripts must stay read-only.
- Never log the setup token after first print, OTPs, SMTP passwords or kubeconfigs.
