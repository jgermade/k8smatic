# Command line

```
k8smatic <command> [flags]
```

Flags take one or two dashes (`-f` and `--f` are the same) and, for `rollback`, may
come after the release name. `k8smatic <command> -h` prints a command's flags.

Kubeconfig lookup: commands that talk to a cluster use `--kubeconfig` when given.
Otherwise they use the one `k8smatic init` saved for the cluster:
`<config dir>/k8smatic/<cluster>/kubeconfig`, where `<config dir>` is
`~/.config` on Linux and the cluster is the stack's `metadata.name` (or `--name`).
`~/.kube/config` is never read or written unless you pass it.

Exit status: `2` is always a usage error (an unknown flag, a missing argument).

## preflight

```
k8smatic preflight [flags] [user@]host[:port]
```

Checks whether a host is ready for k3s, over SSH. Read-only: nothing on the host
changes. It reports the OS, architecture, init system, cgroups, CPU, memory, disk,
time sync, DNS, MTU, privileges, SELinux, firewall, ports, downloads and any k3s
already there, each as ok, warning or failure with a hint.

| Flag | Meaning |
|---|---|
| `--i <file>` | Private key file (repeatable). Default: the ssh-agent and `~/.ssh/id_*`. |
| `--known-hosts <file>` | known_hosts file. Default `~/.ssh/known_hosts`. Unknown or changed host keys are always refused. |
| `--json` | Print the report as JSON. |

Exit status: 0 ready (warnings allowed), 1 not ready or unreachable.

## init

```
k8smatic init [flags] [user@]host[:port]
k8smatic init -f stack.yaml [flags]
k8smatic init --local [flags]
```

Installs or updates k3s, over SSH or (with `--local`, as root) on this machine.
Idempotent: it runs preflight, shows only what differs and can always be re-run.
Host firewall changes are shown and asked first. A k3s installed another way is
adopted after asking, keeping its settings, version and bundled Traefik.

| Flag | Meaning |
|---|---|
| `--f <file>` | Stack file: read the host, the name and the k3s settings from its `cluster` section. |
| `--local` | Install on this machine instead of over SSH. |
| `--name <name>` | Cluster name (default: derived from the host; `local` with `--local`). |
| `--k3s-version <v>` | k3s version (default: the pinned one, or the installed one for an adopted k3s). |
| `--upstream-dns <a,b>` | DNS servers for CoreDNS when the host uses a local resolver. |
| `--take-over-k3s` | Adopt a k3s that k8smatic did not install without asking. |
| `--yes` | Apply firewall changes without asking. |
| `--helm-cli` | Also install the helm CLI (pinned and checksum-verified) for manual use. k8smatic itself embeds Helm. |
| `--i <file>`, `--known-hosts <file>` | As in `preflight`. |

## diff

```
k8smatic diff [flags]
```

Shows what `apply` would change, object by object: what it would create, update
(manual edits it would undo included) and delete, plus orphaned releases and the
releases apply would skip (a Traefik release next to k3s's bundled Traefik). Charts are
rendered as apply renders them and each object is compared through a server-side dry
run: nothing changes. Secret values are never shown. On a fresh cluster, a release
whose kinds come from a CRD that a release it `needs` installs (a cert-manager
`ClusterIssuer`, say) is rendered client-side, and its objects show as creates.

| Flag | Meaning |
|---|---|
| `--f <file>` | Stack file (default `stack.yaml`). |
| `--kubeconfig <file>` | Kubeconfig (see above). |
| `--json` | Print the changes as JSON. |

Exit status: 0 no changes, 1 changes, 2 error. Handy in CI:
`k8smatic diff -f stack.yaml || echo "the cluster differs"`.

## apply

```
k8smatic apply [flags]
```

Installs, upgrades or repairs the stack's releases in dependency order. Unchanged
releases are skipped; drifted ones are repaired. Releases removed from the file are
only reported. A Traefik release is skipped while the cluster runs the Traefik
bundled with k3s (see [how apply uses the stack file](stack-file.md#how-apply-uses-it)).

| Flag | Meaning |
|---|---|
| `--f <file>` | Stack file (default `stack.yaml`). |
| `--kubeconfig <file>` | Kubeconfig (see above). |
| `--prune` | Uninstall releases of this stack that are no longer in the file. |

## rollback

```
k8smatic rollback [flags] <namespace/name>
```

Puts a release back to an earlier revision, for when an upgrade went wrong. It is
temporary: the next `apply` returns the release to what the stack file says. To keep
the old version, change the file.

| Flag | Meaning |
|---|---|
| `--f <file>` | Stack file (default `stack.yaml`). |
| `--kubeconfig <file>` | Kubeconfig (see above). |
| `--to <n>` | Revision to go back to (default: the last good one before the current). |
| `--list` | List the release's revisions instead of rolling back. |
| `--json` | With `--list`, print the revisions as JSON. |

## status

```
k8smatic status [flags]
```

Shows the nodes and Helm releases with their health. With a stack file it also
reports missing releases, version differences and orphans.

| Flag | Meaning |
|---|---|
| `--f <file>` | Stack file to compare with (default: `stack.yaml` if it exists). |
| `--kubeconfig <file>` | Kubeconfig (see above). |
| `--name <name>` | Cluster name, to find its kubeconfig without a stack file. |
| `--json` | Print the report as JSON. |

Exit status: 0 all healthy, 1 problems found or cluster unreachable.

## ui

```
k8smatic ui [flags]
```

Serves the web UI on this machine, on a loopback address only. Sign-in is required;
the first run prints a one-time setup link. Users and settings are kept next to the
cluster's kubeconfig, in files only you can read. See [Web UI](web-ui.md).

| Flag | Meaning |
|---|---|
| `--f <file>` | Stack file: its cluster, and the stack to compare and apply (default: `stack.yaml` if it exists). |
| `--kubeconfig <file>` | Kubeconfig (see above). |
| `--name <name>` | Cluster name, without a stack file. |
| `--listen <addr>` | Address to listen on, loopback only (default `127.0.0.1:7979`). |

## install

```
k8smatic install [flags]
```

Deploys the web UI into the cluster, or updates it. Run it on the server after
`init --local` (setup.sh does both). With a domain the UI is served over HTTPS
behind the cluster's ingress with a Let's Encrypt certificate; Traefik and
cert-manager are installed only if the cluster has none. Without a domain it is
reached through an SSH tunnel. Prints a one-time setup link while there is no owner.

By default the certificate comes from Let's Encrypt through a ClusterIssuer of
k8smatic's own (HTTP-01). If the cluster already has a certificate source, name it
with one `--tls-*` flag. Then cert-manager is not installed for k8smatic (except for
`--tls-issuer`, which needs it already there) and no email is needed. Nothing is
detected: without a flag the default is used. A reinstall with the same domain keeps
the source it had; another domain goes back to the default unless a flag is given.

| Flag | Meaning |
|---|---|
| `--domain <name>` | Serve the UI at `https://<name>` (default: the previous install's). |
| `--acme-email <addr>` | Email for the Let's Encrypt account (required with `--domain`, unless a `--tls-*` flag names another source). |
| `--no-domain` | Drop a previous install's domain and use the SSH tunnel. |
| `--tls-secret <name>` | Serve the domain with this existing `kubernetes.io/tls` Secret. It must be in the `k8smatic` namespace (an ingress cannot use another namespace's Secret); create it first with `kubectl create namespace k8smatic` and `kubectl -n k8smatic create secret tls <name> --cert=… --key=…`. Its renewal is up to you. |
| `--tls-issuer <name>` | Get the certificate from this existing cert-manager ClusterIssuer. |
| `--tls-certresolver <name>` | Let Traefik get the certificate with this ACME certificate resolver of its own (a `--certificatesresolvers.<name>.acme.*` argument of Traefik). Needs Traefik as the ingress class, with a `websecure` entry point. |
| `--tls-letsencrypt` | Go back to k8smatic's own Let's Encrypt issuer (the default), dropping a previous `--tls-*` choice. |
| `--image <ref>` | Image (default `ghcr.io/jgermade/k8smatic:<this version>`). |
| `--kubeconfig <file>` | Kubeconfig (see above). |
| `--name <name>` | Cluster name (default `local`, as `init --local` uses). |

## uninstall

```
k8smatic uninstall [flags]
```

Removes the in-cluster UI: its release, the Traefik and cert-manager it installed
(never ones the cluster already had), the web users' RBAC bindings and, unless
`--keep-data`, its namespace with the users and settings.

| Flag | Meaning |
|---|---|
| `--keep-data` | Keep the `k8smatic` namespace with its users, settings and stack. |
| `--local` | Also undo `init --local` on this machine: an adopted k3s gets its original settings back. |
| `--remove-k3s` | With `--local`, remove a k3s that k8smatic installed, with all its data. |
| `--kubeconfig <file>` | Kubeconfig (see above). |
| `--name <name>` | Cluster name (default `local`). |

## serve

```
k8smatic serve --base-url URL [flags]
```

The in-cluster web server, run by the pod `install` deploys. You do not run it
yourself.

| Flag | Meaning |
|---|---|
| `--base-url <url>` | Public URL of the UI: `https://<domain>`, or `http://localhost:7988` through the tunnel. |
| `--listen <addr>` | Address to listen on (default `:8080`). |
| `--namespace <ns>` | Namespace of k8smatic's Secrets and stack (default `k8smatic`). |
| `--cache-dir <dir>` | Helm chart cache (default `/tmp/k8smatic`). |

## version, help

`k8smatic version` prints the version; `k8smatic help` lists the commands.
