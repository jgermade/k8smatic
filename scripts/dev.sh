#!/bin/sh
# Local development (`make up`): Mailpit, the web UI rebuilt on every change,
# and `k8smatic ui` serving it from disk. Ctrl-C stops everything.
#
#   make up                                   # a throwaway k3d cluster (Docker)
#                                             #   with examples/stack.yaml
#   make up STACK=my-stack.yaml               # ...with another stack
#   make up KUBE=~/k3s.yaml                   # your cluster instead (the UI creates
#                                             #   the k8smatic:* ClusterRoleBindings)
#   make up KUBE=~/k3s.yaml STACK=stack.yaml  # ...and a stack to compare and apply
#   make down                                 # delete the k3d cluster
#
# The k3d cluster (k8smatic-dev, k3s without Traefik, so the example stack can
# install its own) outlives Ctrl-C, so the next `make up` starts in seconds.
# K3D_ARGS adds `k3d cluster create` flags, e.g. on a cgroup v1 Docker host:
#   K3D_ARGS='--k3s-arg --kubelet-arg=fail-cgroupv1=false@server:*'
#
# Users and settings live in .tmp/dev/ and survive restarts (delete it to see
# setup again). Front-end changes show after a browser refresh; Go changes need
# a restart of `make up`. Sign-in codes arrive in Mailpit (UI_MAIL_PORT).
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"

ui_port=${UI_PORT:-7979}
smtp_port=${UI_SMTP_PORT:-1025}
mail_port=${UI_MAIL_PORT:-8025}
dev="$root/.tmp/dev"
cluster=k8smatic-dev
k3d="$root/.tmp/bin/k3d"
mkdir -p "$dev"

step() { printf '\n==> %s\n' "$*"; }

if [ "${1:-}" = down ]; then
	if [ -x "$k3d" ] && "$k3d" cluster get "$cluster" >/dev/null 2>&1; then
		"$k3d" cluster delete "$cluster"
	else
		echo "no $cluster cluster"
	fi
	rm -f "$dev/k3d.kubeconfig"
	exit 0
fi

kubeconfig=${KUBE:-}
if [ -z "$kubeconfig" ]; then
	docker info >/dev/null 2>&1 || {
		echo "dev.sh: make up runs a local k3d cluster and needs Docker running" >&2
		echo "        (Docker Desktop, OrbStack, Colima...), or pass KUBE=path/to/kubeconfig" >&2
		exit 1
	}
	sh scripts/k3d.sh .tmp/bin
	if ! "$k3d" cluster get "$cluster" >/dev/null 2>&1; then
		step "Creating the k3d cluster $cluster (once; make down deletes it)"
		# shellcheck disable=SC2086 # K3D_ARGS is a list of flags
		"$k3d" cluster create "$cluster" --no-lb --wait --timeout 300s \
			--kubeconfig-update-default=false \
			--k3s-arg '--disable=traefik@server:*' ${K3D_ARGS:-}
	else
		step "Starting the k3d cluster $cluster"
		"$k3d" cluster start "$cluster" --wait --timeout 300s
	fi
	# Only this file points at the cluster: your ~/.kube/config is left alone.
	(umask 077 && "$k3d" kubeconfig get "$cluster" >"$dev/k3d.kubeconfig")
	kubeconfig="$dev/k3d.kubeconfig"
	STACK=${STACK:-examples/stack.yaml}
	# examples/stack.yaml reads the ACME account email from the environment.
	export ACME_EMAIL="${ACME_EMAIL:-dev@example.com}"
fi

sh scripts/mailpit.sh .tmp/bin
[ -d web/node_modules ] || { echo "dev.sh: run make install first" >&2; exit 1; }
step "Building bin/k8smatic (the first build compiles Helm and Kubernetes: a few minutes; then seconds)"
go build -o bin/k8smatic ./cmd/k8smatic

# Stops what this script started, children first (npx starts processes of its
# own). Ctrl-C reaches them all anyway; this covers the UI exiting on its own.
kill_tree() {
	for c in $(pgrep -P "$1"); do kill_tree "$c"; done
	kill -TERM "$1" 2>/dev/null || true
}
cleanup() {
	trap - EXIT INT TERM
	for c in $(pgrep -P $$); do kill_tree "$c"; done
}
trap cleanup EXIT
trap 'exit 130' INT TERM

.tmp/bin/mailpit --smtp "127.0.0.1:$smtp_port" --listen "127.0.0.1:$mail_port" >"$dev/mailpit.log" 2>&1 &

# Wait for a fresh first build (not a stale one); --watch rebuilds after.
rm -f internal/web/dist/index.html
step "Building the web UI (rebuilt on every change from now on)"
(cd web && exec npx vp build --watch --logLevel warn) &
i=0
until [ -f internal/web/dist/index.html ]; do
	i=$((i + 1))
	[ $i -le 1800 ] || { echo "dev.sh: the web build did not finish in 3 minutes" >&2; exit 1; }
	sleep 0.1
done

set -- --kubeconfig "$kubeconfig" --listen "127.0.0.1:$ui_port"
if [ -n "${STACK:-}" ]; then
	set -- "$@" -f "$STACK"
else
	set -- "$@" --name dev
fi

step "Starting the UI on http://localhost:$ui_port (Ctrl-C stops everything)"
echo "Mail (sign-in codes): http://localhost:$mail_port"
echo "The setup form comes prefilled with this Mailpit: enter any email."
# HOME and XDG_* keep the dev users, audit log and caches out of your own.
HOME="$dev/home" XDG_CONFIG_HOME="$dev/home/.config" XDG_CACHE_HOME="$dev/home/.cache" \
	K8SMATIC_DEV_WEB_DIR="$root/internal/web/dist" K8SMATIC_DEV_SMTP="127.0.0.1:$smtp_port" \
	bin/k8smatic ui "$@" &
wait $!
