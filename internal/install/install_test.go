package install

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/common/util"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/engine"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/jgermade/k8smatic/internal/stack"
)

func ids(s *stack.Stack) []string {
	var out []string
	for _, r := range s.Releases {
		out = append(out, r.ID())
	}
	return out
}

func TestPlan(t *testing.T) {
	base := Options{Image: Image + ":v1.0.0", TunnelPort: "7988"}

	// No domain: only k8smatic, reached through the tunnel.
	s, rec, err := Plan(base, Found{}, Record{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(s); !slices.Equal(got, []string{"k8smatic/k8smatic"}) {
		t.Errorf("releases = %v", got)
	}
	if v := s.Releases[0].Values; v["baseURL"] != "http://localhost:7988" || v["domain"] != nil || len(rec.Managed) != 0 {
		t.Errorf("values = %v, managed = %v", v, rec.Managed)
	}

	// A domain on a bare cluster: Traefik and cert-manager are added first.
	d := base
	d.Domain, d.ACMEEmail = "k8s.example.com", "me@example.com"
	s, rec, err = Plan(d, Found{}, Record{}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := ids(s); !slices.Equal(got, []string{Traefik, CertManager, "k8smatic/k8smatic"}) {
		t.Errorf("releases = %v", got)
	}
	k := s.Releases[2]
	if k.Values["baseURL"] != "https://k8s.example.com" || k.Values["ingressClass"] != "traefik" || !slices.Equal(k.Needs, []string{Traefik, CertManager}) {
		t.Errorf("k8smatic release = %+v", k)
	}
	if !slices.Equal(rec.Managed, []string{Traefik, CertManager}) {
		t.Errorf("managed = %v", rec.Managed)
	}

	// What the cluster has is reused (an adopted k3s with its Traefik).
	s, rec, err = Plan(d, Found{IngressClass: "traefik", CertManager: true}, Record{}, t.TempDir())
	if err != nil || !slices.Equal(ids(s), []string{"k8smatic/k8smatic"}) || len(rec.Managed) != 0 {
		t.Errorf("reuse: %v %v %v", ids(s), rec.Managed, err)
	}

	// What a previous install added stays managed even though it is found now.
	s, rec, err = Plan(d, Found{IngressClass: "traefik", CertManager: true}, Record{Managed: []string{Traefik, CertManager}}, t.TempDir())
	if err != nil || len(s.Releases) != 3 || len(rec.Managed) != 2 {
		t.Errorf("managed: %v %v %v", ids(s), rec.Managed, err)
	}

	if _, _, err := Plan(Options{TunnelPort: "7988"}, Found{}, Record{}, t.TempDir()); err == nil {
		t.Error("no image accepted")
	}
	noMail := d
	noMail.ACMEEmail = ""
	if _, _, err := Plan(noMail, Found{}, Record{}, t.TempDir()); err == nil {
		t.Error("a domain without an email accepted")
	}
}

func render(t *testing.T, dir string, values map[string]any) map[string]string {
	t.Helper()
	ch, err := loader.Load(filepath.Join(dir, "chart", "k8smatic"))
	if err != nil {
		t.Fatal(err)
	}
	vals, err := util.ToRenderValues(ch, values, common.ReleaseOptions{Name: ReleaseName, Namespace: Namespace}, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := engine.Render(ch, vals)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestChartRenders(t *testing.T) {
	dir := t.TempDir()
	d := Options{Image: Image + ":v1.0.0", Domain: "k8s.example.com", ACMEEmail: "me@example.com", TunnelPort: "7988"}
	s, _, err := Plan(d, Found{IngressClass: "traefik", CertManager: true}, Record{}, dir)
	if err != nil {
		t.Fatal(err)
	}
	out := render(t, dir, s.Releases[0].Values)
	all := ""
	for _, v := range out {
		all += v
	}
	for _, want := range []string{"kind: Deployment", `"https://k8s.example.com"`, "kind: Ingress", "kind: ClusterIssuer",
		`ingressClassName: "traefik"`, "readOnlyRootFilesystem: true", "verbs: [impersonate]", `image: "` + Image + `:v1.0.0"`} {
		if !strings.Contains(all, want) {
			t.Errorf("rendered chart lacks %q", want)
		}
	}
	if strings.Contains(all, "cluster-admin") {
		t.Error("the k8smatic service account must not be cluster-admin")
	}

	dir = t.TempDir()
	s, _, _ = Plan(Options{Image: "x", TunnelPort: "7988"}, Found{}, Record{}, dir)
	all = ""
	for _, v := range render(t, dir, s.Releases[0].Values) {
		all += v
	}
	if strings.Contains(all, "kind: Ingress") || !strings.Contains(all, `"http://localhost:7988"`) {
		t.Error("without a domain there is no ingress and the base URL is the tunnel")
	}
}

// The published chart installs with plain `helm install`: its image is the
// release's own and the base URL follows the domain or the tunnel.
func TestPublishedChartDefaults(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := Plan(Options{Image: "x", TunnelPort: "7988"}, Found{}, Record{}, dir); err != nil {
		t.Fatal(err)
	}
	ch, err := loader.Load(filepath.Join(dir, "chart", "k8smatic"))
	if err != nil {
		t.Fatal(err)
	}
	renderWith := func(values map[string]any) (string, error) {
		vals, err := util.ToRenderValues(ch, values, common.ReleaseOptions{Name: ReleaseName, Namespace: Namespace}, nil)
		if err != nil {
			return "", err
		}
		out, err := engine.Render(ch, vals)
		all := ""
		for _, v := range out {
			all += v
		}
		return all, err
	}

	if _, err := renderWith(map[string]any{}); err == nil {
		t.Error("without an image or an appVersion the chart rendered")
	}
	ch.Metadata.AppVersion = "v1.2.3"
	all, err := renderWith(map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, `image: "`+Image+`:v1.2.3"`) || !strings.Contains(all, `"http://localhost:7988"`) {
		t.Errorf("defaults not applied:\n%s", all)
	}
	all, err = renderWith(map[string]any{"domain": "k8s.example.com", "acmeEmail": "me@example.com", "ingressClass": "traefik"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(all, `"https://k8s.example.com"`) {
		t.Error("with a domain the base URL is https://<domain>")
	}
}

func TestDetectAndRecord(t *testing.T) {
	ctx := context.Background()
	kube := fake.NewClientset(
		&networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "nginx",
			Annotations: map[string]string{"ingressclass.kubernetes.io/is-default-class": "true"}}},
		&networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik"}},
	)
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "cert-manager.io/v1", APIResources: []metav1.APIResource{{Kind: "ClusterIssuer", Name: "clusterissuers"}}},
	}
	f, err := Detect(ctx, kube)
	if err != nil || f.IngressClass != "traefik" || !f.CertManager {
		t.Errorf("found = %+v, %v", f, err)
	}

	if _, ok, err := LoadRecord(ctx, kube); ok || err != nil {
		t.Fatalf("no record: %v %v", ok, err)
	}
	want := Record{Domain: "k8s.example.com", ACMEEmail: "me@example.com", Image: "img", Managed: []string{Traefik}}
	for range 2 { // create, then update
		if err := SaveRecord(ctx, kube, want); err != nil {
			t.Fatal(err)
		}
	}
	got, ok, err := LoadRecord(ctx, kube)
	if !ok || err != nil || got.Domain != want.Domain || !slices.Equal(got.Managed, want.Managed) {
		t.Errorf("record = %+v %v %v", got, ok, err)
	}
}
