package apply

import (
	"path"
	"strings"

	rcommon "helm.sh/helm/v4/pkg/release/common"

	"github.com/jgermade/k8smatic/internal/stack"
)

// The Traefik that k3s bundles is installed by its helm-controller (from the
// HelmChart kube-system/traefik) as the Helm release kube-system/traefik.
// k8smatic keeps it when it adopts a k3s, and disables it on the hosts it
// installs.
const (
	bundledTraefikNamespace = "kube-system"
	bundledTraefikName      = "traefik"
)

// Skipped: the release was not applied because the cluster already runs
// that component (k3s's bundled Traefik).
const Skipped Action = "skipped"

// SkipBundledTraefik is why a Traefik release of the stack is not applied.
const SkipBundledTraefik = "the cluster runs the Traefik bundled with k3s (kube-system/traefik); " +
	"the stack uses it. To manage Traefik from the stack, disable the bundled one in k3s first"

// bundledTraefik reports whether the cluster runs k3s's bundled Traefik: a
// Helm release kube-system/traefik that no k8smatic stack manages.
func bundledTraefik(h Helm) (bool, error) {
	cfg, err := h.Config(bundledTraefikNamespace)
	if err != nil {
		return false, err
	}
	rel, _, err := history(cfg, bundledTraefikName)
	if err != nil || rel == nil {
		return false, err
	}
	if rel.Labels[StackLabel] != "" {
		return false, nil
	}
	return rel.Info == nil || rel.Info.Status != rcommon.StatusUninstalled, nil
}

// isTraefik reports whether a release installs the Traefik chart, going by
// the chart reference's last element (traefik/traefik,
// oci://ghcr.io/traefik/helm/traefik, ./charts/traefik).
func isTraefik(r stack.Release) bool {
	ref := strings.TrimRight(r.Chart, "/")
	return strings.EqualFold(path.Base(ref), "traefik")
}

// skips returns, by release ID, the releases Apply and Diff leave alone and
// why. A Traefik release is skipped while the bundled Traefik runs, unless
// this stack already manages it (it was installed before, so keep it).
func skips(h Helm, s *stack.Stack, releases []stack.Release) (map[string]string, error) {
	out := map[string]string{}
	var candidates []stack.Release
	for _, r := range releases {
		if isTraefik(r) {
			candidates = append(candidates, r)
		}
	}
	if len(candidates) == 0 {
		return out, nil
	}
	bundled, err := bundledTraefik(h)
	if err != nil || !bundled {
		return out, err
	}
	for _, r := range candidates {
		if r.ID() == bundledTraefikNamespace+"/"+bundledTraefikName {
			// That is the bundled release itself: helm-controller owns it.
			out[r.ID()] = SkipBundledTraefik
			continue
		}
		cfg, err := h.Config(r.Namespace)
		if err != nil {
			return nil, err
		}
		current, _, err := history(cfg, r.Name)
		if err != nil {
			return nil, err
		}
		if current != nil && current.Labels[StackLabel] == s.Metadata.Name {
			continue
		}
		out[r.ID()] = SkipBundledTraefik
	}
	return out, nil
}
