# Getting started

There are two ways to use k8smatic. Both end with the same cluster and the same web
UI; pick the one that matches where you want to work.

| | On the server (`setup.sh`) | From your computer (SSH) |
|---|---|---|
| Runs on | the server, as root | your computer |
| k3s | installed or adopted locally | installed over SSH |
| Web UI | in the cluster, at `https://<domain>` or through an SSH tunnel | on your computer, `http://localhost:7979` |
| Stack | edited in the UI's Stack page | a file next to you, under version control |

Requirements: a Linux server (x86_64, aarch64 or armv7l) with systemd and cgroup v2
(Ubuntu 22.04+, Debian 11+ and similar), 1 GiB of RAM at least (2 GiB recommended),
and ports 6443 (Kubernetes API, for the SSH path), 80 and 443 (for a domain)
reachable. A domain is optional: without one the UI is reached through an SSH
tunnel.

## On the server with setup.sh

1. Point your domain's DNS at the server (optional).
2. On the server, read the script, then run it:

   ```sh
   curl -fsSL https://jgermade.github.io/k8smatic/setup.sh -o setup.sh
   less setup.sh
   sudo sh setup.sh
   ```

   It downloads the k8smatic binary of the newest release, checks it against the
   release's `checksums.txt`, and asks what to do: install, reinstall, update or
   uninstall. Installing runs `k8smatic init --local` (k3s) and then
   `k8smatic install` (the web UI). A k3s that is already there is adopted after
   asking: its settings, version and bundled Traefik are kept.
3. At the end it prints a **setup link**, valid for 30 minutes. Open it and continue
   with [First sign-in](#first-sign-in).

Without a domain, the installer prints the SSH tunnel to open from your computer:

```sh
ssh -N -L 7988:<cluster IP>:80 <user>@<server>
```

and the UI is at `http://localhost:7988`.

For unattended runs, set the `K8SMATIC_*` variables listed at the top of
`setup.sh` (for example `K8SMATIC_ACTION=install K8SMATIC_DOMAIN=k8s.example.com
K8SMATIC_ACME_EMAIL=you@example.com`).

The certificate comes from Let's Encrypt unless the cluster already has a source:
set `K8SMATIC_TLS_SECRET`, `K8SMATIC_TLS_ISSUER` or `K8SMATIC_TLS_CERTRESOLVER`
(see [`install`](cli.md#install)'s `--tls-*` flags), and no Let's Encrypt email is
asked.

## From your computer over SSH

Install the `k8smatic` binary from the
[releases page](https://github.com/jgermade/k8smatic/releases) on your computer
(Linux). You need SSH access to the server as root or a user with sudo, with its
host key already in `~/.ssh/known_hosts` (connect once with `ssh` first).

1. Check the server; nothing is changed:

   ```sh
   k8smatic preflight root@203.0.113.7
   ```

2. Write a stack file. Start from [`examples/stack.yaml`](../examples/stack.yaml);
   its `cluster` section says where k3s goes:

   ```yaml
   apiVersion: k8smatic/v1
   kind: Stack
   metadata:
     name: home
   cluster:
     host: root@203.0.113.7
   ```

3. Install k3s. It shows the plan (and any firewall change) and asks first:

   ```sh
   k8smatic init -f stack.yaml
   ```

   The kubeconfig is saved under your config directory
   (`~/.config/k8smatic/home/kubeconfig`), never in `~/.kube/config`.

4. Add releases to the stack file, see what would change, then apply:

   ```sh
   k8smatic diff -f stack.yaml
   k8smatic apply -f stack.yaml
   k8smatic status -f stack.yaml
   ```

5. Open the web UI on your computer:

   ```sh
   k8smatic ui -f stack.yaml
   ```

   The first run prints a setup link on the terminal: open it and continue below.

To manage a cluster you did not install with k8smatic, skip `init` and pass its
kubeconfig: `k8smatic apply --kubeconfig ~/.kube/config -f stack.yaml`.

## With Helm

Each release also publishes the in-cluster web UI as a Helm chart on GHCR, for
clusters you manage with Helm or GitOps. It runs the image of the same release:

```sh
helm install k8smatic oci://ghcr.io/jgermade/charts/k8smatic \
  --version 0.1.0 --namespace k8smatic --create-namespace \
  --set domain=k8s.example.com --set acmeEmail=you@example.com --set ingressClass=traefik
```

| Value | Meaning |
|---|---|
| `domain` | Serve the UI at `https://<domain>` behind an ingress, by default with a Let's Encrypt certificate from a ClusterIssuer of the chart (needs cert-manager). Empty: reach it through an SSH tunnel at `http://localhost:7988`. |
| `acmeEmail` | Let's Encrypt account email; required with `domain` unless a `tls.*` value is set. |
| `ingressClass` | Ingress class for the domain; required with `domain` (`traefik` on k3s). |
| `tls.secretName` | Use this existing `kubernetes.io/tls` Secret of the release namespace instead of the chart's Let's Encrypt issuer. |
| `tls.issuer` | Use this existing cert-manager ClusterIssuer instead of the chart's. |
| `tls.certResolver` | Let Traefik get the certificate with this ACME resolver of its own; no cert-manager needed. |
| `ingress.annotations` | Extra ingress annotations; they win over the ones the chart sets. |
| `image` | Override the image (default `ghcr.io/jgermade/k8smatic:<chart appVersion>`). |
| `baseURL` | Override the public URL (default from `domain`, or the tunnel). |

Set at most one `tls.*` value. Without cert-manager, use `tls.secretName` or
`tls.certResolver` (for example `--set tls.certResolver=letsencrypt` with no
`acmeEmail`). The chart installs only k8smatic: unlike `k8smatic install`, it does
not add Traefik or cert-manager when they are missing. The first owner's setup link
still comes from `k8smatic install` (run it once against the same cluster).

## First sign-in

The setup link opens a form for the **owner's email** and the **mail server**
(SMTP) k8smatic uses to send sign-in codes and invitations. k8smatic sends a code to
that address; entering it proves both the address and the mail settings, and only
then is anything saved. Then register a **passkey** (your device's fingerprint,
face or PIN unlock, or a security key): it is the daily way to sign in.

From then on:

- Sign in with the passkey, or with a code sent by email (for a new device or a lost
  passkey).
- Invite other people from the Users page. See [Web UI](web-ui.md#users-and-roles).

The setup link works once. If it expired, run `k8smatic install` again on the server
(in-cluster) or restart `k8smatic ui` (on your computer) for a new one; that works
only while no owner exists.

## Next steps

- [The stack file](stack-file.md) for every field.
- [Web UI](web-ui.md) for what the graph shows and the actions it offers.
- [Operations](operations.md) for updates and backups.
