package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jgermade/k8smatic/internal/helmcli"
	"github.com/jgermade/k8smatic/internal/k3s"
	"github.com/jgermade/k8smatic/internal/preflight"
	"github.com/jgermade/k8smatic/internal/remote"
)

// UninstallOptions configures Uninstall.
type UninstallOptions struct {
	// RemoveK3s removes a k3s that k8smatic installed, with its data. An
	// adopted k3s is never removed: it is restored to its original settings.
	RemoveK3s bool
	Out       io.Writer
}

// K3sOwnership says how k8smatic relates to the k3s on a host.
type K3sOwnership string

const (
	K3sNone      K3sOwnership = "none"      // no k3s
	K3sInstalled K3sOwnership = "installed" // installed by k8smatic
	K3sAdopted   K3sOwnership = "adopted"   // adopted; a backup exists
	K3sForeign   K3sOwnership = "foreign"   // not managed by k8smatic
)

// Ownership inspects the host's k3s.
func Ownership(ctx context.Context, r remote.Runner) (K3sOwnership, error) {
	h, err := hostFor(ctx, r)
	if err != nil {
		return "", err
	}
	return ownership(ctx, h)
}

func ownership(ctx context.Context, h host) (K3sOwnership, error) {
	st, err := readState(ctx, h)
	if err != nil {
		return "", err
	}
	switch {
	case st.binarySHA == "" && st.unit == "" && !st.active:
		return K3sNone, nil
	case st.foreign():
		return K3sForeign, nil
	}
	out, err := h.run(ctx, "test -e "+k3s.BackupDir+"/adopted && echo yes || true")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "yes" || strings.Contains(st.config, k3s.AdoptedMarker) {
		return K3sAdopted, nil
	}
	return K3sInstalled, nil
}

// hostFor finds out whether commands need sudo.
func hostFor(ctx context.Context, r remote.Runner) (host, error) {
	facts, err := preflight.Probe(ctx, r)
	if err != nil {
		return host{}, err
	}
	if facts["sudo"] != "root" && facts["sudo"] != "yes" {
		return host{}, errors.New("k8smatic needs root or passwordless sudo on the host")
	}
	return host{r: r, sudo: facts["sudo"] == "yes"}, nil
}

// Uninstall undoes what init did to the host's k3s: an adopted k3s gets its
// original config and unit back; one k8smatic installed is removed only
// with RemoveK3s. It returns the descriptions of what it did.
func Uninstall(ctx context.Context, r remote.Runner, opts UninstallOptions) ([]string, error) {
	out := opts.Out
	if out == nil {
		out = io.Discard
	}
	h, err := hostFor(ctx, r)
	if err != nil {
		return nil, err
	}
	own, err := ownership(ctx, h)
	if err != nil {
		return nil, err
	}
	type action struct{ desc, script string }
	var actions []action
	switch {
	case own == K3sAdopted:
		actions = append(actions, action{"restore the original k3s config and unit from " + k3s.BackupDir, restoreScript})
	case own == K3sInstalled && opts.RemoveK3s:
		actions = append(actions, action{"remove k3s and its data", removeScript})
	}
	if marker, _, err := helmState(ctx, h); err != nil {
		return nil, err
	} else if marker != "" {
		actions = append(actions, action{"remove the helm CLI k8smatic installed",
			"rm -f " + helmcli.BinaryPath + " " + helmcli.MarkerPath})
	}
	var done []string
	for _, a := range actions {
		fmt.Fprintf(out, "→ %s\n", a.desc)
		if _, err := h.run(ctx, a.script); err != nil {
			return done, fmt.Errorf("%s: %w", a.desc, err)
		}
		done = append(done, a.desc)
	}
	return done, nil
}

// restoreScript puts back what backupScript saved. A config that did not
// exist before adoption is removed.
var restoreScript = `set -e
d=` + k3s.BackupDir + `
test -e "$d/adopted"
if [ -e "$d/config.yaml" ]; then cp -p "$d/config.yaml" ` + k3s.ConfigPath + `; else rm -f ` + k3s.ConfigPath + `; fi
if [ -e "$d/k3s.service" ]; then cp -p "$d/k3s.service" ` + k3s.UnitPath + `; fi
systemctl daemon-reload
systemctl restart k3s
rm -rf "$d"`

// removeScript stops k3s and removes what it left, modeled on the
// k3s-killall.sh and k3s-uninstall.sh scripts of the upstream installer.
var removeScript = `systemctl disable --now k3s >/dev/null 2>&1 || true
for pid in $(pgrep -f 'containerd-shim' 2>/dev/null); do kill -9 "$pid" 2>/dev/null || true; done
for m in $(awk '$2 ~ "^/(run/k3s|var/lib/kubelet|var/lib/rancher/k3s|run/netns/cni-)" {print $2}' /proc/self/mounts | sort -r); do
  umount -f "$m" 2>/dev/null || true
done
for link in cni0 flannel.1 flannel-v6.1 kube-ipvs0 flannel-wg flannel-wg-v6; do
  ip link delete "$link" 2>/dev/null || true
done
if command -v iptables-save >/dev/null 2>&1; then
  iptables-save | grep -v KUBE- | grep -v CNI- | grep -iv flannel | iptables-restore || true
fi
if command -v ip6tables-save >/dev/null 2>&1; then
  ip6tables-save | grep -v KUBE- | grep -v CNI- | grep -iv flannel | ip6tables-restore || true
fi
rm -f ` + k3s.UnitPath + `
systemctl daemon-reload
rm -rf /etc/rancher/k3s /var/lib/rancher/k3s /var/lib/kubelet /run/k3s /run/flannel /var/lib/cni /etc/cni/net.d/*flannel*
rm -f ` + k3s.BinaryPath + `
true`
