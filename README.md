# k8smatic

From an empty VPS or bare-metal host to a usable Kubernetes cluster with one binary,
managed through a web UI built around a live resource graph.

- Installs k3s on a server over SSH, or adopts the one already there.
- Installs and upgrades Helm releases from one stack file, repairs drift, shows the
  diff object by object and rolls back.
- A web UI, on your computer or in the cluster, with passkey sign-in: a live graph
  of the cluster, the comparison with the stack drawn on it, logs, events, and
  actions done as the signed-in user.

Status: approaching 0.1, not yet validated on a real VPS. Current plan:
[`ROADMAP/2026-12-20/`](ROADMAP/2026-12-20/).

**Documentation: [`docs/`](docs/README.md)**: [getting started](docs/getting-started.md),
[stack file](docs/stack-file.md), [command line](docs/cli.md), [web UI](docs/web-ui.md),
[security](docs/security.md), [operations](docs/operations.md).

## Setup on a server

Run this on the server itself (once releases are published):

```sh
curl -fsSL https://jgermade.github.io/k8smatic/setup.sh | sudo sh
```

The wizard installs, reinstalls, updates or uninstalls k8smatic. It installs k3s, or
adopts the one already there (keeping its settings, version and Traefik). Then it
deploys the web UI, at `https://<domain>` with a Let's Encrypt certificate or through
an SSH tunnel. Read [`site/setup.sh`](site/setup.sh) first; its header lists the
variables for unattended runs.

## Usage

```sh
k8smatic preflight root@203.0.113.7      # read-only readiness report
k8smatic init -f stack.yaml              # install or update k3s (idempotent)
k8smatic diff -f stack.yaml              # what apply would change, object by object
k8smatic apply -f stack.yaml             # install, upgrade or repair the stack's releases
k8smatic rollback -f stack.yaml apps/web # back to the previous revision, until the next apply
k8smatic status -f stack.yaml            # nodes, releases and their health
k8smatic ui -f stack.yaml                # web UI on http://localhost:7979 (sign-in required):
                                         # live graph, compare with the stack, apply, roll back,
                                         # restart, scale, delete Pods

# on the server itself
k8smatic init --local                    # install or adopt k3s here
k8smatic install --domain k8s.example.com --acme-email me@example.com   # in-cluster UI
                                         # (its stack is edited in the UI's Stack page)
k8smatic uninstall --local               # remove it (an adopted k3s gets its settings back)
```

Examples: [`examples/stack.yaml`](examples/stack.yaml) for the command line and
[`examples/in-cluster.yaml`](examples/in-cluster.yaml) for the UI's Stack page; the
format is described in [`docs/stack-file.md`](docs/stack-file.md).

## Development

Requirements: make, curl, tar, and Docker for `make up` (Docker Desktop, OrbStack,
Colima...). `make install` gets the rest when it is missing:
Go (1.21+; it downloads the version in `go.mod` by itself) and Node.js (24.11+;
22.18+ and 26+ work too, 25 does not). Node comes from nvm if you have it (`.nvmrc`),
otherwise both are downloaded into `.tmp/tools/`, checksum-verified, without sudo.

```sh
make install   # (make i) Go and Node.js if missing, Go modules, npm packages, Mailpit, k3d
make up        # local development: http://localhost:7979, mail at http://localhost:8025
make up STACK=my-stack.yaml                # ...with another stack
make up KUBE=~/k3s.yaml STACK=stack.yaml   # ...against your own cluster instead
make down      # delete the k3d cluster of make up
make test      # unit tests (Go + web)
make check     # format, lint, type check and tests: run before committing
make build     # bin/k8smatic with the web UI embedded
make e2e       # browser tests (needs a Playwright Chromium)
make help      # every target
```

`make up` runs a throwaway k3d cluster in Docker (`k8smatic-dev`, k3s without its
bundled Traefik) with [`examples/stack.yaml`](examples/stack.yaml), ready to compare
and apply. The cluster outlives Ctrl-C, so the next `make up` starts in seconds;
`make down` deletes it. Its kubeconfig is `.tmp/dev/k3d.kubeconfig`: your
`~/.kube/config` is left alone. `make up` rebuilds the web UI on every change (refresh the browser); restart it after
Go changes. Its users live in `.tmp/dev/` (delete it to see setup again). The first
run prints a setup link; its form comes prefilled with the local Mailpit, so it needs
only an email (read the code at `http://localhost:8025`).

Licensed under [Apache-2.0](LICENSE). Security reports: see [`SECURITY.md`](SECURITY.md).

- [`AGENTS.md`](AGENTS.md) — generic rules for agents (`CLAUDE.md` symlinks to it).
- [`STACK.md`](STACK.md) — project-specific rules.
- [`ROADMAP/`](ROADMAP/) — project plan by date, with Mermaid Gantt diagrams.
- [`RECORD/`](RECORD/) — project memory (`.WIP` append-only, `.completed` read-only).

All code and documentation in this repository are written in English.
