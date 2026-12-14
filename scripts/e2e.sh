#!/bin/sh
# Runs the browser end-to-end tests: a pinned Mailpit and the built k8smatic UI
# in a throwaway home directory, then Playwright (web/e2e).
#
#   make e2e                         # build, then run
#   E2E_KUBECONFIG=~/k.yaml make e2e # against a real cluster (cluster view too)
#   E2E_KUBECONFIG=~/k.yaml E2E_STACK=stack.yaml make e2e
#                                    # ...and compare it with a stack file
#   E2E_WORKLOAD=apps/Deployment/ns/name  (with E2E_STACK) a Deployment of the
#                                    stack to scale, roll back and apply again
#
# Without E2E_KUBECONFIG the UI points at an unreachable API server: every auth
# flow is exercised, and the cluster view shows its error state.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
cd "$root"
bin="$root/bin/k8smatic"
[ -x "$bin" ] || { echo "e2e.sh: $bin missing, run make build" >&2; exit 1; }
sh scripts/mailpit.sh .tmp/bin

work=$(mktemp -d "$root/.tmp/e2e.XXXXXX")
pids=""
cleanup() {
	for p in $pids; do kill "$p" 2>/dev/null || true; done
	# Wait for them to exit, so a run right after this one finds the ports free.
	for p in $pids; do wait "$p" 2>/dev/null || true; done
	rm -rf "$work"
}
trap cleanup EXIT INT TERM

ui_port=${E2E_UI_PORT:-17979}
smtp_port=${E2E_SMTP_PORT:-11025}
mp_port=${E2E_MAILPIT_PORT:-18025}

.tmp/bin/mailpit --smtp "127.0.0.1:$smtp_port" --listen "127.0.0.1:$mp_port" >"$work/mailpit.log" 2>&1 &
pids="$pids $!"

kubeconfig=${E2E_KUBECONFIG:-}
if [ -z "$kubeconfig" ]; then
	kubeconfig="$work/kubeconfig"
	cat >"$kubeconfig" <<KUBE
apiVersion: v1
kind: Config
clusters: [{name: none, cluster: {server: "https://127.0.0.1:1"}}]
users: [{name: none, user: {token: none}}]
contexts: [{name: none, context: {cluster: none, user: none}}]
current-context: none
KUBE
fi

# HOME and XDG_CONFIG_HOME keep users, audit log and caches out of the real ones
# (os.UserConfigDir reads XDG on Linux and HOME on macOS).
ui() {
	HOME="$work/home" XDG_CONFIG_HOME="$work/home/.config" XDG_CACHE_HOME="$work/home/.cache" exec \
		"$bin" ui "$@" --kubeconfig "$kubeconfig" --listen "127.0.0.1:$ui_port" >"$work/ui.out" 2>"$work/ui.log"
}
if [ -n "${E2E_STACK:-}" ]; then
	ui -f "$E2E_STACK" &
else
	ui --name e2e &
fi
pids="$pids $!"

i=0
until grep -q '#setup=' "$work/ui.out" 2>/dev/null; do
	i=$((i + 1))
	if [ $i -gt 100 ]; then
		echo "e2e.sh: k8smatic ui did not start" >&2
		cat "$work/ui.log" >&2
		exit 1
	fi
	sleep 0.1
done
i=0
until curl -fs "http://127.0.0.1:$mp_port/api/v1/info" >/dev/null 2>&1; do
	i=$((i + 1))
	if [ $i -gt 100 ]; then
		echo "e2e.sh: mailpit did not start" >&2
		cat "$work/mailpit.log" >&2
		exit 1
	fi
	sleep 0.1
done

E2E_BASE="http://localhost:$ui_port" \
	E2E_SETUP_TOKEN=$(sed -n 's/.*#setup=\([A-Za-z0-9_-]*\).*/\1/p' "$work/ui.out") \
	E2E_MAILPIT="http://127.0.0.1:$mp_port" \
	E2E_SMTP_PORT="$smtp_port" \
	E2E_CLUSTER=${E2E_KUBECONFIG:+real} \
	E2E_WITH_STACK=${E2E_STACK:+yes} \
	E2E_WORKLOAD=${E2E_WORKLOAD:-} \
	sh -c 'cd web && npx playwright test "$@"' e2e "$@" || {
	status=$?
	echo "--- k8smatic ui log" >&2
	cat "$work/ui.log" >&2
	exit $status
}
