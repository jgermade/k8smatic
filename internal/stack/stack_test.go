package stack

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const example = `apiVersion: k8smatic/v1
kind: Stack
metadata:
  name: home
cluster:
  host: root@203.0.113.7
  k3sVersion: v1.37.3+k3s1
  upstreamDNS: [1.1.1.1, 9.9.9.9]
  tlsSANs: [k8s.example.com]
repositories:
  - name: traefik
    url: https://traefik.github.io/charts
  - name: jetstack
    url: https://charts.jetstack.io
releases:
  - name: issuers
    namespace: cert-manager
    chart: ./charts/issuers
    version: 0.1.0
    needs: [cert-manager/cert-manager]
    set:
      - name: acme.email
        env: ACME_EMAIL
  - name: traefik
    namespace: traefik
    chart: traefik/traefik
    version: 39.0.0
    values:
      ports:
        websecure: { http3: { enabled: true } }
  - name: cert-manager
    namespace: cert-manager
    chart: jetstack/cert-manager
    version: v1.19.2
    values:
      crds: { enabled: true }
  - name: grafana
    namespace: monitoring
    chart: oci://ghcr.io/grafana/helm-charts/grafana
    version: 10.1.0
    wait: false
    timeout: 10m
    createNamespace: false
`

func TestParseExample(t *testing.T) {
	s, err := Parse([]byte(example))
	if err != nil {
		t.Fatal(err)
	}
	if s.Metadata.Name != "home" || s.Cluster.Host != "root@203.0.113.7" || len(s.Cluster.TLSSANs) != 1 {
		t.Errorf("stack = %+v", s)
	}
	kinds := []ChartKind{LocalChart, RepoChart, RepoChart, OCIChart}
	for i, r := range s.Releases {
		if r.ChartKind() != kinds[i] {
			t.Errorf("%s kind = %v", r.Name, r.ChartKind())
		}
	}
	g := s.Releases[3]
	if g.ShouldWait() || g.ShouldCreateNamespace() || g.TimeoutDuration().Minutes() != 10 {
		t.Errorf("grafana options = %+v", g)
	}
	if r := s.Releases[1]; !r.ShouldWait() || !r.ShouldCreateNamespace() || r.TimeoutDuration() != DefaultTimeout {
		t.Errorf("defaults = %+v", r)
	}
	if url, ok := s.RepositoryURL("jetstack"); !ok || url != "https://charts.jetstack.io" {
		t.Errorf("repo url = %q", url)
	}
}

func TestOrder(t *testing.T) {
	s, _ := Parse([]byte(example))
	got, err := s.Order()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range got {
		ids = append(ids, r.ID())
	}
	// issuers moves after cert-manager; everything else keeps file order.
	want := "traefik/traefik cert-manager/cert-manager cert-manager/issuers monitoring/grafana"
	if strings.Join(ids, " ") != want {
		t.Errorf("order = %v", ids)
	}
}

func TestValidationErrors(t *testing.T) {
	base := func(release string) string {
		return "apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\n" +
			"repositories: [{name: repo, url: 'https://charts.example.com'}]\nreleases:\n" + release
	}
	r := func(extra string) string {
		return base("  - {name: app, namespace: apps, chart: repo/app, version: 1.0.0" + extra + "}\n")
	}
	tests := []struct {
		name, doc, want string
	}{
		{"unknown field", r(", vaules: {a: 1}"), "unknown field"},
		{"wrong apiVersion", strings.Replace(r(""), "k8smatic/v1", "k8smatic/v2", 1), "apiVersion"},
		{"wrong kind", strings.Replace(r(""), "kind: Stack", "kind: Helmfile", 1), "kind"},
		{"bad stack name", strings.Replace(r(""), "name: home", "name: Home", 1), "metadata.name"},
		{"range version", strings.Replace(r(""), "1.0.0", "^1.0.0", 1), "exact version"},
		{"partial version", strings.Replace(r(""), "1.0.0", "1.0", 1), "exact version"},
		{"latest", strings.Replace(r(""), "version: 1.0.0", "version: latest", 1), "exact version"},
		{"unknown repo", strings.Replace(r(""), "repo/app", "other/app", 1), "not defined"},
		{"bad chart", strings.Replace(r(""), "repo/app", "app", 1), "<repository>/<chart>"},
		{"oci tag", strings.Replace(r(""), "repo/app", "oci://ghcr.io/x/app:1.0.0", 1), "OCI reference"},
		{"bad namespace", strings.Replace(r(""), "namespace: apps", "namespace: Apps", 1), "namespace"},
		{"bad timeout", r(", timeout: soon"), "timeout"},
		{"two sources", r(", set: [{name: a, env: A, file: f}]"), "exactly one"},
		{"no source", r(", set: [{name: a}]"), "exactly one"},
		{"bad env", r(", set: [{name: a, env: 'A-B'}]"), "valid variable"},
		{"bad set path", r(", set: [{name: 'a..b', value: x}]"), "dotted path"},
		{"missing need", r(", needs: [apps/db]"), "not a release"},
		{"self need", r(", needs: [apps/app]"), "itself"},
		{"need format", r(", needs: [db]"), "namespace/name"},
		{"duplicate", base("  - {name: a, namespace: n, chart: repo/a, version: 1.0.0}\n  - {name: a, namespace: n, chart: repo/a, version: 1.0.0}\n"), "twice"},
		{"cycle", base("  - {name: a, namespace: ns, chart: repo/a, version: 1.0.0, needs: [ns/b]}\n  - {name: b, namespace: ns, chart: repo/b, version: 1.0.0, needs: [ns/a]}\n"), "cycle"},
		{"bad repo url", strings.Replace(r(""), "https://charts.example.com", "ftp://x", 1), "http(s) URL"},
		{"cluster without host", strings.Replace(r(""), "metadata:", "cluster: {k3sVersion: v1.37.3+k3s1}\nmetadata:", 1), "cluster.host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.doc))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
	// Every problem is reported at once.
	_, err := Parse([]byte(strings.Replace(strings.Replace(r(""), "1.0.0", "1.0", 1), "namespace: apps", "namespace: Apps", 1)))
	if err == nil || !strings.Contains(err.Error(), "exact version") || !strings.Contains(err.Error(), "namespace") {
		t.Errorf("err = %v", err)
	}
}

func TestVersionsAccepted(t *testing.T) {
	for _, v := range []string{"1.2.3", "v1.19.2", "0.1.0-rc.1", "1.0.0+build.5"} {
		doc := "apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: x}\nreleases:\n  - {name: a, namespace: n, chart: ./c, version: '" + v + "'}\n"
		if _, err := Parse([]byte(doc)); err != nil {
			t.Errorf("%s: %v", v, err)
		}
	}
}

func TestLoadResolvesPaths(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stack.yaml")
	os.WriteFile(path, []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: x}\n"), 0o600)
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Path("values/a.yaml"); p != filepath.Join(dir, "values/a.yaml") {
		t.Errorf("relative path = %s", p)
	}
	home, _ := os.UserHomeDir()
	if p, _ := s.Path("~/secrets/x"); p != filepath.Join(home, "secrets/x") {
		t.Errorf("home path = %s", p)
	}
	if p, _ := s.Path("/abs"); p != "/abs" {
		t.Errorf("absolute path = %s", p)
	}
	if _, err := Load(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Error("missing file must fail")
	}
}

func TestValues(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "base.yaml"), []byte("image: {tag: '1.0', pull: Always}\nreplicas: 1\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "prod.yaml"), []byte("replicas: 3\n"), 0o600)
	os.WriteFile(filepath.Join(dir, "secret"), []byte("s3cr3t\n"), 0o600)
	s := &Stack{Dir: dir}
	r := Release{
		Name: "app", Namespace: "apps",
		ValuesFiles: []string{"base.yaml", "prod.yaml"},
		Values:      map[string]any{"image": map[string]any{"tag": "2.0"}},
		Set: []Set{
			{Name: "auth.password", File: "secret"},
			{Name: "auth.user", Env: "APP_USER"},
			{Name: `annotations.example\.com/team`, Value: "core"},
		},
	}
	env := map[string]string{"APP_USER": "admin"}
	got, err := s.Values(r, func(k string) (string, bool) { v, ok := env[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"image":       map[string]any{"tag": "2.0", "pull": "Always"},
		"replicas":    float64(3),
		"auth":        map[string]any{"password": "s3cr3t", "user": "admin"},
		"annotations": map[string]any{"example.com/team": "core"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("values =\n%#v\nwant\n%#v", got, want)
	}
	if r.Values["image"].(map[string]any)["tag"] != "2.0" || len(r.Values) != 1 {
		t.Error("inline values must not be modified")
	}

	if _, err := s.Values(r, func(string) (string, bool) { return "", false }); err == nil || !strings.Contains(err.Error(), "APP_USER") {
		t.Errorf("unset env: err = %v", err)
	}
	bad := Release{Name: "a", Namespace: "n", Values: map[string]any{"a": "x"}, Set: []Set{{Name: "a.b", Value: 1}}}
	if _, err := s.Values(bad, nil); err == nil || !strings.Contains(err.Error(), "not a map") {
		t.Errorf("err = %v", err)
	}
	missing := Release{Name: "a", Namespace: "n", ValuesFiles: []string{"nope.yaml"}}
	if _, err := s.Values(missing, nil); err == nil {
		t.Error("missing values file must fail")
	}
}

func TestValidateInCluster(t *testing.T) {
	ok, err := Parse([]byte(`apiVersion: k8smatic/v1
kind: Stack
metadata: {name: main}
repositories: [{name: bitnami, url: "https://charts.example.com"}]
releases:
  - {name: web, namespace: apps, chart: bitnami/nginx, version: 1.2.3, values: {a: 1}, set: [{name: b, value: 2}]}
  - {name: db, namespace: apps, chart: "oci://registry.example.com/charts/db", version: 1.0.0}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := ok.ValidateInCluster("k8smatic"); err != nil {
		t.Errorf("valid stack refused: %v", err)
	}

	bad, err := Parse([]byte(`apiVersion: k8smatic/v1
kind: Stack
metadata: {name: k8smatic}
releases:
  - name: web
    namespace: apps
    chart: ./charts/web
    version: 1.0.0
    valuesFiles: [/var/run/secrets/kubernetes.io/serviceaccount/token]
    set: [{name: a, env: HOME}, {name: b, file: /etc/passwd}]
`))
	if err != nil {
		t.Fatal(err)
	}
	err = bad.ValidateInCluster("k8smatic")
	if err == nil {
		t.Fatal("accepted")
	}
	for _, want := range []string{"reserved", "local charts", "valuesFiles", "set[0]", "set[1]"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}
