# Web UI

The same UI runs in two places:

- **On your computer**: `k8smatic ui -f stack.yaml` serves it at
  `http://localhost:7979`, on a loopback address only. It uses the cluster's
  kubeconfig and the stack file next to you.
- **In the cluster**: `k8smatic install` (or `setup.sh`) deploys it, at
  `https://<domain>` or through an SSH tunnel at `http://localhost:7988`. Its stack
  is edited in the Stack page.

Both require signing in. There is no anonymous or read-only access.

## Signing in

- **Passkey**: the daily way. Click "Sign in with a passkey" and unlock with your
  device (fingerprint, face, PIN) or a security key. Passkeys belong to the UI's
  address: one registered at `https://k8s.example.com` does not work at another
  domain or at `localhost`.
- **Email code**: enter your address and the 6-digit code k8smatic sends. Codes last
  10 minutes. Use it on a new device or after losing a passkey, then add a passkey
  from the Account page.

Sessions last up to 12 hours, or 2 hours without activity. Restarting k8smatic
signs everyone out.

## Users and roles

- **Owners** manage users and the mail server, and can do everything admins do. There is
  always at least one: the last owner cannot be demoted or removed.
- **Admins** operate the cluster through the UI. They cannot invite or change users.

An owner invites people from the **Users** page with their email and role; they sign
in with an emailed code and register a passkey. Owners can change roles, remove
users and remove anyone's passkeys (a lost device). Everyone manages their own
passkeys in the **Account** page (up to 20).

Both roles have full access to the cluster by default (see
[Security](security.md#what-the-ui-can-do)).

## The graph

The **Graph** page draws the cluster's resources and how they relate, and keeps
updating while it is open:

- **Nodes** are Kubernetes objects: workloads, Pods, Services, Ingresses, config,
  storage. Their colour and glyph show health: healthy, progressing, unhealthy or
  unknown. Similar objects (the Pods of one ReplicaSet) are drawn as one node with a
  count.
- **Edges** say how they relate: an owner and what it owns (a Deployment and its
  ReplicaSets and Pods), routing (Ingress to Service to Pods), and storage (a Pod
  and the PersistentVolumeClaims it mounts).
- **Groups** box the objects of each namespace and Helm release. Collapse a group
  to a single node with its button; collapsed groups show a summary of their health.
- Drag to pan, use the zoom buttons or the wheel to zoom.

Click a node to open its **details panel**:

| Tab | Shows |
|---|---|
| Details | Namespace, release, the objects a merged node stands for, and what is wrong when it is not healthy. |
| Events | The object's recent Kubernetes events. |
| Logs | The Pod's logs, per container, with follow. |
| Values | The Helm release's values. Secret-looking values are masked. |
| Actions | What you can do to it (below). |
| Diff | When comparing with the stack: what applying would change in it. |

## Comparing with the stack

**Compare with stack** renders the stack as `k8smatic apply` would and lays the
result over the graph, without changing anything:

- objects to be **added** appear dashed, tagged "add";
- objects to be **changed** get a heavy frame, tagged "change" (manual edits apply
  would undo included);
- objects to be **removed** appear dashed and struck through, tagged "remove".

The bar above the graph summarizes the changes per release; the Diff tab of each
node shows its unified diff (Secret values always hidden). The comparison is a
snapshot: **Compare again** refreshes it. **Apply** applies the whole stack after
asking, then compares again.

## Actions

From a node's Actions tab, each after an inline confirmation:

- **Restart** a Deployment, StatefulSet or DaemonSet (a rolling restart).
- **Scale** a Deployment, StatefulSet or ReplicaSet (0 to 100 replicas). If a Helm
  release owns it, the change lasts until the next apply: the stack file is the
  source of truth. The confirmation says so.
- **Delete a Pod**, so its controller replaces it.
- **Roll back** a release to an earlier revision, from its history. Also temporary:
  the next apply returns it to the stack.

Only one stack operation (apply or rollback) runs at a time, and it keeps going if
you close the tab. Every action is done as you and recorded in the audit log.

## The Stack page

- **In the cluster**: an editor for the stack, kept in the ConfigMap
  `k8smatic/k8smatic-stack`. A new install starts with a commented example; **Create**
  saves it. Invalid stacks are not saved: the page lists every problem. If someone
  else saved in the meantime, the page says so and offers to reload, so nobody's
  changes are overwritten. Some fields are not allowed there; see
  [The stack file](stack-file.md#in-the-cluster).
- **On your computer**: the stack file, read-only. Edit it in your editor: Compare
  and Apply read it again each time.

## Settings

Owners change the mail server (SMTP host, port, security, username, password and
From address) in the **Settings** page. As in setup, k8smatic sends a code to you
through the new server and saves the change only once you enter it, so a mistake
never replaces a working server. The password is never shown: leave it empty to
keep the stored one, which is only reused with the same host and username (it is
never sent to another server).

## Status

The **Status** page lists the cluster's nodes and Helm releases with their health,
and, with a stack, what is missing or differs from it (like `k8smatic status`).
