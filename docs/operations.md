# Operations

## Updating

- **With setup.sh**: run it again on the server and choose "update". It downloads
  the newest release, updates k3s settings if needed (`init --local`) and the web UI
  (`install`), keeping the domain, the users and the stack.
- **By hand**: replace the `k8smatic` binary, then run `k8smatic init` (with the same
  arguments as before) and, for the in-cluster UI, `k8smatic install` on the server.
- **k3s**: change `cluster.k3sVersion` in the stack file (or pass `--k3s-version`) and
  run `k8smatic init` again. It goes up at most one minor version per run and never
  down.
- **Charts**: change a release's `version` or values, look at `k8smatic diff`, then
  `k8smatic apply` (or Compare and Apply in the UI).

## Changing the domain

Run `k8smatic install --domain new.example.com --acme-email you@example.com` (or
`--no-domain` for the SSH tunnel). Passkeys belong to the old address and stop
working: everyone signs in once with an emailed code and registers a new passkey.

## Backups

What to keep, besides your own applications' data:

- **The stack**: your stack file (keep it in version control), or in the cluster:

  ```sh
  kubectl -n k8smatic get configmap k8smatic-stack -o jsonpath='{.data.stack\.yaml}' > stack.yaml
  ```

- **Users and settings**: the Secret `k8smatic/k8smatic-auth` (in the cluster) or
  `auth.json` next to the kubeconfig (on your computer). Treat it as a secret: it
  holds the SMTP password. Without it, a fresh install starts with the setup link.
- **The cluster**: k3s keeps its state in `/var/lib/rancher/k3s/server`. See the k3s
  documentation for etcd snapshots and restores.

## Uninstalling

- **With setup.sh**: choose "uninstall". It asks whether to keep the users and
  settings and whether to remove k3s.
- **By hand, on the server**:

  ```sh
  k8smatic uninstall                     # the web UI, with its users and stack
  k8smatic uninstall --keep-data         # the web UI, keeping users and stack
  k8smatic uninstall --local             # also undo init --local
  k8smatic uninstall --local --remove-k3s   # and remove a k3s k8smatic installed
  ```

  An adopted k3s is never removed: `--local` gives it back its original settings,
  saved in `/etc/rancher/k3s/k8smatic-backup`. Traefik and cert-manager are removed
  only if `install` added them.
- Releases from your stack are not touched by `uninstall`. Remove them from the stack
  file and run `k8smatic apply --prune` first if you want them gone.

## Troubleshooting

**The setup link expired or was lost.** While no owner exists, run
`k8smatic install` again on the server (in-cluster) or restart `k8smatic ui` for a
new link.

**Nobody can sign in (lost passkeys, mail broken).** An owner who can still sign in
fixes it from the Users page (remove the lost passkeys, invite again) or the
Settings page (the mail server). If no owner
can, start the UI's data over: save the stack (see Backups), run
`k8smatic uninstall` (it deletes the users, the settings and the stack) and
`k8smatic install` for a new setup link, then paste the stack back in the Stack page.

**The mail server changed.** An owner updates it in the Settings page (see
[Web UI](web-ui.md#settings)). Passkeys keep working while mail is broken, so an
owner with a passkey can always fix it.

**The certificate is not issued.** The domain must resolve to the server and port 80
must be reachable from the internet (Let's Encrypt's HTTP-01 challenge); `install`
warns when the domain does not resolve to this machine. Check
`kubectl -n k8smatic describe certificate` and the cert-manager logs. With
`--tls-certresolver`, Traefik obtains the certificate: check Traefik's logs. If the
cluster already gets certificates another way, `install --tls-*` uses that source
instead of Let's Encrypt (see [`install`](cli.md#install)).

**`apply` refuses a release "not created by this stack".** A release with that name
exists already (installed by hand or by another stack). Add `adopt: true` to it in
the stack file to take it over.

**A change made in the UI went away.** Scaling a Helm-managed object and rollbacks
last until the next apply, because the stack is the source of truth. Put the change
in the stack instead.

**`init` refuses to touch k3s.** It found a k3s installed another way. It shows what
it found and asks before adopting it; `--take-over-k3s` answers yes. Only k3s
installs shaped like the official install script's can be adopted.

**The UI says "cluster watch failed" or "cluster request failed".** The kubeconfig
does not reach the API server, or your user lacks permissions. Check with
`k8smatic status`, and that the `k8smatic:*` bindings still exist if you narrowed
them.

**The UI says another operation is running.** Only one apply or rollback runs at a
time, and it continues after the tab closes. Wait for it to finish (up to 30
minutes) and try again.
