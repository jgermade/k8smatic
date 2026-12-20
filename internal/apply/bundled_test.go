package apply

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/chart/v2/loader"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"

	"github.com/jgermade/k8smatic/internal/stack"
)

// seedBundledTraefik stores the release k3s's helm-controller makes for its
// bundled Traefik: kube-system/traefik, without k8smatic labels.
func seedBundledTraefik(t *testing.T, h *fakeHelm, dir string, status rcommon.Status) {
	t.Helper()
	path := writeChart(t, filepath.Join(dir, "bundled"), "traefik", "39.0.0", cmTemplate)
	ch, err := loader.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg, _ := h.Config("kube-system")
	rel := &release.Release{
		Name: "traefik", Namespace: "kube-system", Version: 1, Chart: ch,
		Info: &release.Info{Status: status},
	}
	if err := cfg.Releases.Create(rel); err != nil {
		t.Fatal(err)
	}
}

// traefikStack declares a Traefik release (a local chart named traefik, so
// the test needs no network) and another release.
func traefikStack(t *testing.T, dir string) *stack.Stack {
	t.Helper()
	writeChart(t, filepath.Join(dir, "charts"), "traefik", "43.2.0", cmTemplate)
	writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate)
	return parse(t, dir, header+"releases:\n"+
		"  - {name: traefik, namespace: traefik, chart: ./charts/traefik, version: 43.2.0}\n"+
		"  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0, needs: [traefik/traefik]}\n")
}

func TestIsTraefik(t *testing.T) {
	for chart, want := range map[string]bool{
		"traefik/traefik":                    true,
		"oci://ghcr.io/traefik/helm/traefik": true,
		"./charts/traefik/":                  true,
		"mirror/Traefik":                     true,
		"traefik/traefik-crds":               false,
		"jetstack/cert-manager":              false,
		"./charts/traefik-config":            false,
	} {
		if got := isTraefik(stack.Release{Chart: chart}); got != want {
			t.Errorf("isTraefik(%q) = %v, want %v", chart, got, want)
		}
	}
}

func TestApplySkipsTraefikWhenBundled(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	seedBundledTraefik(t, h, dir, rcommon.StatusDeployed)
	s := traefikStack(t, dir)

	var out bytes.Buffer
	got, err := Apply(context.Background(), h.Helm, s, Options{Out: &out})
	if err != nil || actions(got) != "traefik/traefik=skipped apps/web=installed" {
		t.Fatalf("apply = %+v, %v", got, err)
	}
	if got[0].Reason != SkipBundledTraefik {
		t.Errorf("reason = %q", got[0].Reason)
	}
	if !strings.Contains(out.String(), "skipped: the cluster runs the Traefik bundled with k3s") {
		t.Errorf("output:\n%s", out.String())
	}
	if h.latest(t, "traefik", "traefik") != nil {
		t.Error("a second Traefik was installed next to the bundled one")
	}
	if rel := h.latest(t, "kube-system", "traefik"); rel == nil || rel.Version != 1 {
		t.Error("the bundled Traefik must be left alone")
	}

	// Skipping is not an orphan, and a second run says the same.
	got, err = Apply(context.Background(), h.Helm, s, Options{Prune: true})
	if err != nil || actions(got) != "traefik/traefik=skipped apps/web=unchanged" {
		t.Fatalf("second apply = %+v, %v", got, err)
	}
}

func TestApplyInstallsTraefikWithoutBundled(t *testing.T) {
	for name, seed := range map[string]func(*testing.T, *fakeHelm, string){
		"no bundled release": func(*testing.T, *fakeHelm, string) {},
		"bundled uninstalled": func(t *testing.T, h *fakeHelm, dir string) {
			seedBundledTraefik(t, h, dir, rcommon.StatusUninstalled)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			h := newFakeHelm(t)
			seed(t, h, dir)
			got, err := Apply(context.Background(), h.Helm, traefikStack(t, dir), Options{})
			if err != nil || actions(got) != "traefik/traefik=installed apps/web=installed" {
				t.Fatalf("apply = %+v, %v", got, err)
			}
		})
	}
}

func TestApplyKeepsTraefikTheStackAlreadyManages(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	s := traefikStack(t, dir)
	if _, err := Apply(context.Background(), h.Helm, s, Options{}); err != nil {
		t.Fatal(err)
	}
	// The bundled one appears later (k3s re-enabled it): the stack's own
	// Traefik keeps being managed rather than turning into a silent leftover.
	seedBundledTraefik(t, h, dir, rcommon.StatusDeployed)
	got, err := Apply(context.Background(), h.Helm, s, Options{})
	if err != nil || actions(got) != "traefik/traefik=unchanged apps/web=unchanged" {
		t.Fatalf("apply = %+v, %v", got, err)
	}
}

func TestApplySkipsTheBundledReleaseItself(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	seedBundledTraefik(t, h, dir, rcommon.StatusDeployed)
	writeChart(t, filepath.Join(dir, "charts"), "traefik", "43.2.0", cmTemplate)
	s := parse(t, dir, header+"releases:\n"+
		"  - {name: traefik, namespace: kube-system, chart: ./charts/traefik, version: 43.2.0, adopt: true}\n")
	got, err := Apply(context.Background(), h.Helm, s, Options{})
	if err != nil || actions(got) != "kube-system/traefik=skipped" {
		t.Fatalf("apply = %+v, %v", got, err)
	}
	if rel := h.latest(t, "kube-system", "traefik"); rel.Version != 1 || rel.Labels[StackLabel] != "" {
		t.Error("helm-controller's release must not be taken over")
	}
}

func TestDiffSkipsTraefikWhenBundled(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	seedBundledTraefik(t, h, dir, rcommon.StatusDeployed)
	diffs, err := Diff(context.Background(), h.Helm, diffCluster(t), traefikStack(t, dir), DiffOptions{})
	if err != nil || len(diffs) != 2 {
		t.Fatalf("diff = %+v, %v", diffs, err)
	}
	if d := diffs[0]; d.ID != "traefik/traefik" || d.Skipped != SkipBundledTraefik || d.Install || len(d.Changes) != 0 {
		t.Errorf("traefik: %+v", d)
	}
	if d := diffs[1]; d.ID != "apps/web" || !d.Install || d.Skipped != "" {
		t.Errorf("web: %+v", d)
	}

	var out bytes.Buffer
	WriteDiff(&out, diffs)
	if !strings.Contains(out.String(), "traefik/traefik") || !strings.Contains(out.String(), "skipped: the cluster runs the Traefik bundled with k3s") {
		t.Errorf("output:\n%s", out.String())
	}

	// Only the skipped release left: nothing to change.
	diffs = diffs[:1]
	if WriteDiff(&bytes.Buffer{}, diffs) {
		t.Error("a skipped release is not a change")
	}
}
