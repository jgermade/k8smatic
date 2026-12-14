# k8smatic user guide

k8smatic takes an empty Linux server to a working Kubernetes cluster (k3s) and
manages the Helm releases on it, from the command line or from a web UI built around
a live graph of the cluster.

- [Getting started](getting-started.md): on the server with `setup.sh`, or from
  your computer over SSH.
- [The stack file](stack-file.md): the cluster settings and Helm releases, in one
  YAML file.
- [Command line](cli.md): every command, its flags and exit status.
- [Web UI](web-ui.md): sign-in, users, the graph, comparing with the stack, actions.
- [Security](security.md): what k8smatic can do, as whom, and where it keeps data.
- [Operations](operations.md): updates, backups, uninstalling, troubleshooting.

Examples: [`examples/stack.yaml`](../examples/stack.yaml) (a stack for the command
line, with the cluster section) and
[`examples/in-cluster.yaml`](../examples/in-cluster.yaml) (a stack for the web UI's
Stack page). Editors that read `yaml-language-server` comments validate both against
[`examples/stack.schema.json`](../examples/stack.schema.json).
