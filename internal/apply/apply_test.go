package apply

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/chart/v2/loader"
	"helm.sh/helm/v4/pkg/cli"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/registry"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	repo "helm.sh/helm/v4/pkg/repo/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"

	"github.com/jgermade/k8smatic/internal/stack"
)

// fakeHelm runs the real Helm actions against in-memory release storage and
// a kube client that only prints.
type fakeHelm struct {
	Helm
	mem *driver.Memory
}

func newFakeHelm(t *testing.T) *fakeHelm {
	t.Helper()
	rc, err := registry.NewClient()
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	settings := cli.New()
	settings.RepositoryCache = filepath.Join(cache, "repository")
	settings.RepositoryConfig = filepath.Join(cache, "repositories.yaml")
	settings.ContentCache = filepath.Join(cache, "content")
	f := &fakeHelm{mem: driver.NewMemory()}
	f.Helm = Helm{
		Settings:       settings,
		RegistryClient: rc,
		Config: func(ns string) (*action.Configuration, error) {
			f.mem.SetNamespace(ns)
			cfg := action.NewConfiguration()
			cfg.Releases = storage.Init(f.mem)
			cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
			cfg.Capabilities = common.DefaultCapabilities
			cfg.RegistryClient = rc
			return cfg, nil
		},
	}
	return f
}

// latest returns the latest stored revision of a release.
func (f *fakeHelm) latest(t *testing.T, ns, name string) *release.Release {
	t.Helper()
	cfg, _ := f.Config(ns)
	rel, _, err := history(cfg, name)
	if err != nil {
		t.Fatal(err)
	}
	return rel
}

// writeChart creates a chart with one ConfigMap template.
func writeChart(t *testing.T, dir, name, version, template string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	os.MkdirAll(filepath.Join(path, "templates"), 0o755)
	os.WriteFile(filepath.Join(path, "Chart.yaml"), []byte("apiVersion: v2\nname: "+name+"\nversion: "+version+"\n"), 0o644)
	os.WriteFile(filepath.Join(path, "values.yaml"), []byte("greeting: hello\n"), 0o644)
	os.WriteFile(filepath.Join(path, "templates", "cm.yaml"), []byte(template), 0o644)
	return path
}

const cmTemplate = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}\ndata:\n  greeting: {{ .Values.greeting | quote }}\n"

func parse(t *testing.T, dir, doc string) *stack.Stack {
	t.Helper()
	path := filepath.Join(dir, "stack.yaml")
	if err := os.WriteFile(path, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := stack.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const header = "apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\n"

func actions(outcomes []Outcome) string {
	var parts []string
	for _, o := range outcomes {
		parts = append(parts, o.ID+"="+string(o.Action))
	}
	return strings.Join(parts, " ")
}

func TestApplyLocalChartLifecycle(t *testing.T) {
	dir := t.TempDir()
	writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate)
	h := newFakeHelm(t)
	doc := header + "releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0, values: {greeting: hi}}\n"

	var out bytes.Buffer
	got, err := Apply(context.Background(), h.Helm, parse(t, dir, doc), Options{Out: &out})
	if err != nil {
		t.Fatal(err)
	}
	if actions(got) != "apps/web=installed" || got[0].Revision != 1 {
		t.Fatalf("first apply = %+v", got)
	}
	rel := h.latest(t, "apps", "web")
	if rel.Labels[StackLabel] != "home" || len(rel.Labels[DigestLabel]) != 40 {
		t.Errorf("labels = %v", rel.Labels)
	}
	if !strings.Contains(rel.Manifest, `greeting: "hi"`) {
		t.Errorf("manifest = %s", rel.Manifest)
	}
	if !strings.Contains(out.String(), "apps/web") || !strings.Contains(out.String(), "installed (revision 1)") {
		t.Errorf("output = %s", out.String())
	}

	// Same stack again: nothing changes, no new revision.
	got, err = Apply(context.Background(), h.Helm, parse(t, dir, doc), Options{})
	if err != nil || actions(got) != "apps/web=unchanged" || got[0].Revision != 1 {
		t.Fatalf("second apply = %+v, %v", got, err)
	}

	// New values: upgrade.
	doc2 := strings.Replace(doc, "greeting: hi", "greeting: hola", 1)
	got, err = Apply(context.Background(), h.Helm, parse(t, dir, doc2), Options{})
	if err != nil || actions(got) != "apps/web=upgraded" || got[0].Revision != 2 {
		t.Fatalf("values change = %+v, %v", got, err)
	}

	// A template edit without a version bump is still detected.
	writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate+"  extra: \"1\"\n")
	got, err = Apply(context.Background(), h.Helm, parse(t, dir, doc2), Options{})
	if err != nil || actions(got) != "apps/web=upgraded" || got[0].Revision != 3 {
		t.Fatalf("template change = %+v, %v", got, err)
	}
}

func TestApplyChartVersionMismatch(t *testing.T) {
	dir := t.TempDir()
	writeChart(t, filepath.Join(dir, "charts"), "web", "0.2.0", cmTemplate)
	doc := header + "releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0}\n"
	_, err := Apply(context.Background(), newFakeHelm(t).Helm, parse(t, dir, doc), Options{})
	if err == nil || !strings.Contains(err.Error(), `version "0.2.0"`) {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyRepoChart(t *testing.T) {
	// Package two versions of a chart and serve them as a classic repository.
	src, repoDir := t.TempDir(), t.TempDir()
	for _, v := range []string{"1.0.0", "1.1.0"} {
		path := writeChart(t, filepath.Join(src, v), "web", v, cmTemplate)
		pkg := action.NewPackage()
		pkg.Destination = repoDir
		if _, err := pkg.Run(path, nil); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(repoDir)))
	defer srv.Close()
	index, err := repo.IndexDirectory(repoDir, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if err := index.WriteFile(filepath.Join(repoDir, "index.yaml"), 0o644); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	h := newFakeHelm(t)
	doc := header + "repositories: [{name: example, url: '" + srv.URL + "'}]\n" +
		"releases:\n  - {name: web, namespace: apps, chart: example/web, version: 1.0.0}\n"
	got, err := Apply(context.Background(), h.Helm, parse(t, dir, doc), Options{})
	if err != nil || actions(got) != "apps/web=installed" {
		t.Fatalf("apply = %+v, %v", got, err)
	}
	if v := h.latest(t, "apps", "web").Chart.Metadata.Version; v != "1.0.0" {
		t.Errorf("installed version %s, want exactly 1.0.0", v)
	}

	got, err = Apply(context.Background(), h.Helm, parse(t, dir, strings.Replace(doc, "1.0.0", "1.1.0", 1)), Options{})
	if err != nil || actions(got) != "apps/web=upgraded" || h.latest(t, "apps", "web").Chart.Metadata.Version != "1.1.0" {
		t.Fatalf("upgrade = %+v, %v", got, err)
	}

	if _, err := Apply(context.Background(), h.Helm, parse(t, dir, strings.Replace(doc, "1.0.0", "9.9.9", 1)), Options{}); err == nil {
		t.Fatal("a version missing from the repository must fail")
	}
}

func TestApplyOrderAndNeeds(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"db", "api"} {
		writeChart(t, filepath.Join(dir, "charts"), n, "0.1.0", cmTemplate)
	}
	doc := header + "releases:\n" +
		"  - {name: api, namespace: apps, chart: ./charts/api, version: 0.1.0, needs: [data/db]}\n" +
		"  - {name: db, namespace: data, chart: ./charts/db, version: 0.1.0}\n"
	got, err := Apply(context.Background(), newFakeHelm(t).Helm, parse(t, dir, doc), Options{})
	if err != nil || actions(got) != "data/db=installed apps/api=installed" {
		t.Fatalf("apply = %+v, %v", got, err)
	}
}

func TestApplyOwnership(t *testing.T) {
	dir := t.TempDir()
	path := writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate)
	h := newFakeHelm(t)

	// A release installed by hand (no k8smatic labels).
	cfg, _ := h.Config("apps")
	in := action.NewInstall(cfg)
	in.ReleaseName, in.Namespace = "web", "apps"
	ch, _ := loader.Load(path)
	if _, err := in.Run(ch, nil); err != nil {
		t.Fatal(err)
	}

	doc := header + "releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0}\n"
	if _, err := Apply(context.Background(), h.Helm, parse(t, dir, doc), Options{}); err == nil || !strings.Contains(err.Error(), "adopt: true") {
		t.Fatalf("err = %v", err)
	}

	adopt := strings.Replace(doc, "version: 0.1.0}", "version: 0.1.0, adopt: true}", 1)
	got, err := Apply(context.Background(), h.Helm, parse(t, dir, adopt), Options{})
	if err != nil || actions(got) != "apps/web=upgraded" {
		t.Fatalf("adopt = %+v, %v", got, err)
	}
	if h.latest(t, "apps", "web").Labels[StackLabel] != "home" {
		t.Error("adopted release must carry the stack label")
	}

	// Another stack cannot take it without adopt either.
	other := strings.Replace(doc, "name: home", "name: lab", 1)
	if _, err := Apply(context.Background(), h.Helm, parse(t, dir, other), Options{}); err == nil || !strings.Contains(err.Error(), "stack home") {
		t.Fatalf("err = %v", err)
	}
}

func TestApplyOrphansAndPrune(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"web", "old"} {
		writeChart(t, filepath.Join(dir, "charts"), n, "0.1.0", cmTemplate)
	}
	h := newFakeHelm(t)
	both := header + "releases:\n" +
		"  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0}\n" +
		"  - {name: old, namespace: legacy, chart: ./charts/old, version: 0.1.0}\n"
	if _, err := Apply(context.Background(), h.Helm, parse(t, dir, both), Options{}); err != nil {
		t.Fatal(err)
	}

	one := header + "releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0}\n"
	var out bytes.Buffer
	got, err := Apply(context.Background(), h.Helm, parse(t, dir, one), Options{Out: &out})
	if err != nil || actions(got) != "apps/web=unchanged legacy/old=orphaned" {
		t.Fatalf("orphan = %+v, %v", got, err)
	}
	if !strings.Contains(out.String(), "--prune") {
		t.Errorf("output = %s", out.String())
	}
	if h.latest(t, "legacy", "old") == nil {
		t.Fatal("an orphan must not be removed without --prune")
	}

	got, err = Apply(context.Background(), h.Helm, parse(t, dir, one), Options{Prune: true})
	if err != nil || actions(got) != "apps/web=unchanged legacy/old=uninstalled" {
		t.Fatalf("prune = %+v, %v", got, err)
	}
	if h.latest(t, "legacy", "old") != nil {
		t.Error("pruned release still present")
	}

	// Releases of other stacks are never orphans of this one.
	other := strings.Replace(one, "name: home", "name: lab", 1)
	other = strings.Replace(other, "name: web, namespace: apps", "name: web2, namespace: apps", 1)
	writeChart(t, filepath.Join(dir, "charts"), "web2", "0.1.0", cmTemplate)
	other = strings.Replace(other, "./charts/web,", "./charts/web2,", 1)
	got, err = Apply(context.Background(), h.Helm, parse(t, dir, other), Options{Prune: true})
	if err != nil || actions(got) != "apps/web2=installed" {
		t.Fatalf("other stack = %+v, %v", got, err)
	}
}

func TestApplyAfterFailedInstall(t *testing.T) {
	dir := t.TempDir()
	path := writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate)
	h := newFakeHelm(t)
	cfg, _ := h.Config("apps")
	ch, _ := loader.Load(path)
	failed := &release.Release{
		Name: "web", Namespace: "apps", Version: 1, Chart: ch,
		Info:   &release.Info{Status: rcommon.StatusFailed},
		Labels: map[string]string{StackLabel: "home"},
	}
	if err := cfg.Releases.Create(failed); err != nil {
		t.Fatal(err)
	}
	doc := header + "releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0}\n"
	got, err := Apply(context.Background(), h.Helm, parse(t, dir, doc), Options{})
	if err != nil || actions(got) != "apps/web=installed" {
		t.Fatalf("apply = %+v, %v", got, err)
	}
	if rel := h.latest(t, "apps", "web"); rel.Info.Status != rcommon.StatusDeployed {
		t.Errorf("status = %s", rel.Info.Status)
	}
}

func TestApplyMissingEnv(t *testing.T) {
	dir := t.TempDir()
	writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate)
	writeChart(t, filepath.Join(dir, "charts"), "first", "0.1.0", cmTemplate)
	// The release with the missing variable comes second: the first one must
	// not be installed either.
	doc := header + "releases:\n  - {name: first, namespace: apps, chart: ./charts/first, version: 0.1.0}\n" +
		"  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0, set: [{name: greeting, env: K8SMATIC_TEST_UNSET}]}\n"
	h := newFakeHelm(t)
	_, err := Apply(context.Background(), h.Helm, parse(t, dir, doc), Options{Getenv: func(string) (string, bool) { return "", false }})
	if err == nil || err.Error() != "apps/web: set greeting: environment variable K8SMATIC_TEST_UNSET is not set" {
		t.Fatalf("err = %v", err)
	}
	if h.latest(t, "apps", "web") != nil || h.latest(t, "apps", "first") != nil {
		t.Error("nothing may be installed when values cannot be resolved")
	}
}

func TestDigest(t *testing.T) {
	dir := t.TempDir()
	ch, _ := loader.Load(writeChart(t, dir, "web", "0.1.0", cmTemplate))
	a, _ := Digest(ch, map[string]any{"a": 1, "b": map[string]any{"c": true}})
	b, _ := Digest(ch, map[string]any{"b": map[string]any{"c": true}, "a": 1})
	c, _ := Digest(ch, map[string]any{"a": 2, "b": map[string]any{"c": true}})
	if a != b {
		t.Error("digest must not depend on map order")
	}
	if a == c {
		t.Error("digest must change with values")
	}
	if len(a) != 40 {
		t.Errorf("digest length = %d", len(a))
	}
}
