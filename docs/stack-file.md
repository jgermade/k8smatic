# The stack file

A stack file describes a cluster and the Helm releases on it. `k8smatic init -f`
reads its `cluster` section; `diff`, `apply`, `rollback`, `status` and `ui` read its
releases. In the in-cluster web UI the same document lives in a ConfigMap and is
edited in the Stack page (see [In the cluster](#in-the-cluster)).

```yaml
# yaml-language-server: $schema=./stack.schema.json
apiVersion: k8smatic/v1
kind: Stack
metadata:
  name: home

cluster:
  host: root@203.0.113.7
  k3sVersion: v1.37.3+k3s1

repositories:
  - name: podinfo
    url: https://stefanprodan.github.io/podinfo

releases:
  - name: podinfo
    namespace: apps
    chart: podinfo/podinfo
    version: 6.17.0
    values:
      replicaCount: 2
```

Parsing is strict: an unknown or misspelled field is an error, and every problem is
reported at once. Nothing changes on the cluster until the whole file is valid and
every value is resolved.

## Top level

| Field | Required | Meaning |
|---|---|---|
| `apiVersion` | yes | Always `k8smatic/v1`. |
| `kind` | yes | Always `Stack`. |
| `metadata` | yes | Holds `name`, below. |
| `metadata.name` | yes | The stack's name: a DNS label (lowercase letters, digits, dashes). It is also the cluster's name, which locates the kubeconfig `init` saved. Releases are labelled with it. |
| `cluster` | no | Where `init -f` installs k3s. |
| `repositories` | no | Classic (HTTP) Helm repositories the releases use. |
| `releases` | no | The Helm releases, installed in order. |

## `cluster`

| Field | Required | Meaning |
|---|---|---|
| `host` | yes | `[user@]host[:port]` reached over SSH. |
| `k3sVersion` | no | The k3s version to install, such as `v1.37.3+k3s1`. Only versions whose checksums are built into k8smatic are accepted. Upgrades go at most one minor version per run; downgrades are refused. |
| `upstreamDNS` | no | DNS servers for CoreDNS, for hosts whose resolver is a local stub (systemd-resolved). `preflight` says when this is needed. |
| `tlsSANs` | no | Extra names for the API server certificate, such as a domain you use in kubeconfigs. |

Command-line flags win over the file (`init -f stack.yaml --k3s-version ...`).

## `repositories`

| Field | Required | Meaning |
|---|---|---|
| `name` | yes | A DNS label, used in `chart: <name>/<chart>`. |
| `url` | yes | The repository's `http(s)` URL. |

There is no `helm repo add` step: repositories are used by URL. OCI registries need
no entry here (see `chart`); private registries use the credentials of
`helm registry login`.

## `releases`

| Field | Required | Default | Meaning |
|---|---|---|---|
| `name` | yes | | The release name (Helm's rules, at most 53 characters). |
| `namespace` | yes | | Its namespace (a DNS label). `namespace/name` identifies the release everywhere. |
| `chart` | yes | | `<repository>/<chart>`, `oci://registry/path/chart` (version not in the reference), or a local path starting with `./`, `../` or `/` (relative to the stack file). |
| `version` | yes | | The exact chart version, like `1.2.3` or `v1.19.2`. No ranges, wildcards or `latest`: an apply is reproducible. A local chart must declare exactly this version. |
| `values` | no | | Inline values, as in a values file. |
| `valuesFiles` | no | | Values files (relative to the stack file, `~/` allowed), merged in order before `values`. |
| `set` | no | | Single values by path, from a literal, an environment variable or a file. Applied last. |
| `needs` | no | | Releases (`namespace/name`) that must be installed before this one. |
| `createNamespace` | no | `true` | Create the namespace if it is missing. |
| `wait` | no | `true` | Wait until the release's resources are ready. |
| `timeout` | no | `5m` | How long to wait, as a duration (`90s`, `10m`). |
| `adopt` | no | `false` | Take over a release with this name that exists but was not installed by this stack. |

### `set`

Each entry has a `name` (a dotted path, such as `ingress.tls.secret`) and exactly
one source: `value` (a literal of any type), `env` or `file`.

```yaml
set:
  - name: replicaCount
    value: 3
  - name: auth.password
    env: DB_PASSWORD          # read from the environment of k8smatic
  - name: tls.key
    file: ~/secrets/tls.key   # file contents, trailing newline trimmed
```

There is no templating. Keep secrets out of the stack file: read them from `env` or
`file` so the file can live in version control.

### Order

Releases install in file order. `needs` moves a release after the ones it lists,
and only as far as needed. A missing release in `needs` or a cycle is an error.

### Plain manifests

Plain Kubernetes YAML goes in a small local chart: a directory with a `Chart.yaml`
and the manifests under `templates/`. See
[`examples/charts/issuers`](../examples/charts/issuers).

## How apply uses it

- A release whose chart and computed values are unchanged gets no new revision. If
  its objects drifted (someone ran `kubectl scale` or edited them), apply upgrades it
  again to put them back and reports it as `repaired`. `diff` shows the same
  changes beforehand.
- The stack file is the source of truth. Changes made from the UI (scaling, a
  rollback) last until the next apply; to keep them, change the file.
- apply never uninstalls. Releases of this stack that are no longer in the file are
  reported as orphaned; `apply --prune` uninstalls them.
- A release that exists without this stack's label is refused unless the release
  says `adopt: true`.
- A Traefik release (a chart whose name is `traefik`, e.g. `traefik/traefik`) is
  skipped while the cluster runs the Traefik bundled with k3s (the Helm release
  `kube-system/traefik` that k3s installs), as on an adopted k3s. Apply reports it as
  `skipped` and the stack's ingress resources use the bundled one, so the same stack
  file works on hosts k8smatic installed (bundled Traefik disabled) and on adopted
  ones. To manage Traefik from the stack there, disable the bundled one in k3s first.
  A Traefik release this stack already manages is never skipped.
- YAML 1.1 rules apply: unquoted `yes`, `no`, `on`, `off`, `y` and `n` are booleans.
  Quote such strings (`country: "no"`).

## In the cluster

The in-cluster web UI keeps its stack in the ConfigMap `k8smatic-stack` of the
`k8smatic` namespace, edited from the Stack page. That stack has no `cluster`
section to act on (the cluster is the one the UI runs in) and some fields are not
allowed, because they would read files or variables of the k8smatic pod:

- no local charts: use a repository or `oci://`;
- no `valuesFiles`: write the values inline;
- no `set` entries with `env` or `file`;
- no release named `k8smatic` (the UI's own).

Anyone who can read ConfigMaps in the `k8smatic` namespace can read the stack, so
keep secrets out of it: put them in Kubernetes Secrets and point the charts at them
(most charts take an `existingSecret` value). See
[`examples/in-cluster.yaml`](../examples/in-cluster.yaml).

## Editor support

The JSON Schema in [`examples/stack.schema.json`](../examples/stack.schema.json)
gives completion and checks in editors that support `yaml-language-server`
comments (VS Code with the YAML extension, Neovim, Helix and others). Copy it next to
your stack file and start the file with:

```yaml
# yaml-language-server: $schema=./stack.schema.json
```
