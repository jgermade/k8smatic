# Security

k8smatic holds administrator access to your cluster. This page says what it can
do, as whom, and where it keeps its data, so you can decide how to run it.

## What the UI can do

Everything the UI does on the cluster is done **as the signed-in user**, through
Kubernetes impersonation: user `k8smatic:<email>`, group `k8smatic:owners` or
`k8smatic:admins`. The Kubernetes audit log shows who did what, and permissions are
plain RBAC.

By default both groups are bound to `cluster-admin` (ClusterRoleBindings
`k8smatic:owners` and `k8smatic:admins`). k8smatic creates them when missing and
never changes existing ones, so you can narrow them with `kubectl` (for example,
bind `k8smatic:admins` only to some namespaces) and the change sticks.

In the cluster, the k8smatic pod's own ServiceAccount can only impersonate users and
groups and read and update its two Secrets. On your computer, `k8smatic ui` uses the
cluster's kubeconfig, which must allow impersonation (the k3s admin kubeconfig
does).

k8smatic also keeps its own audit log of every change made through the UI: sign-ins,
user changes, mail server changes, stack edits, applies, rollbacks and node actions, with who, what, when
and the outcome. In the cluster it goes to the pod's output
(`kubectl -n k8smatic logs deploy/k8smatic`); on your computer, to `audit.jsonl`
next to the kubeconfig.

## Sign-in

- No page or API works without signing in, except the setup page while no owner
  exists, and that needs the one-time setup link.
- The setup link is valid once, for 30 minutes. Only its hash is stored. It is
  printed to whoever ran `install` or `ui`, never to the logs.
- Passkeys are the daily method. Email codes (6 digits, 10 minutes, a few attempts)
  are for invitations and recovery; their requests are rate-limited and answer the
  same whether or not the address belongs to a user.
- Sessions: an HttpOnly, SameSite=Strict cookie (Secure over HTTPS), 12 hours at
  most, 2 hours idle. They live in memory only.
- The API refuses cross-site requests: it checks the `Host` and `Origin` of every
  request.
- On your computer the UI listens on a loopback address only and refuses any other.
  In the cluster, use a domain (HTTPS with Let's Encrypt) or the SSH tunnel; never
  expose the plain HTTP Service.

## Where data lives

| | On your computer (`ui`) | In the cluster (`serve`) |
|---|---|---|
| Users, passkeys, SMTP settings | `auth.json` (mode 0600) next to the kubeconfig | Secret `k8smatic/k8smatic-auth` |
| Audit log | `audit.jsonl` (mode 0600) next to the kubeconfig | the pod's output |
| Stack | your stack file | ConfigMap `k8smatic/k8smatic-stack` |
| Kubeconfig | `~/.config/k8smatic/<cluster>/kubeconfig` (0600) | none: the ServiceAccount |

There is no external database and nothing is sent anywhere but your cluster, your
mail server and the chart repositories in your stack.

## Secrets

- Keep secrets out of stack files. On the command line, `set` reads them from
  environment variables or files. In the cluster, the stack is a ConfigMap readable
  by anyone with ConfigMap access in the `k8smatic` namespace: point charts at
  Kubernetes Secrets instead.
- In the cluster, stacks cannot use local charts, values files, `env` or `file`
  entries, since those would read the k8smatic pod's files and environment, where its
  ServiceAccount token lives.
- `diff` and the UI never show Secret values: they appear as `(hidden)` or
  `(hidden, changed)`. Helm values whose keys look secret (password, token, key...)
  are masked in the Values tab.

## Hosts

- `preflight` never changes anything. `init` shows what it would change and asks
  before firewall changes and before adopting a k3s it did not install.
- SSH host keys are always checked against `known_hosts`; unknown or changed keys
  are refused.
- The k3s binaries and the optional helm CLI are checked against SHA-256 sums built
  into k8smatic; `setup.sh` checks the k8smatic binary against the release's
  `checksums.txt`.

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's
[security advisories](https://github.com/jgermade/k8smatic/security/advisories/new),
not in public issues.
