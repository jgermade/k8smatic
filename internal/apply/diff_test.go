package apply

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/kube"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	dynfake "k8s.io/client-go/dynamic/fake"
)

// diffCluster is a fake cluster with ConfigMaps and Secrets. Server-side
// apply is emulated by overlaying the applied object on the live one.
func diffCluster(t *testing.T, objs ...runtime.Object) Objects {
	t.Helper()
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, meta.RESTScopeNamespace)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "Secret"}, meta.RESTScopeNamespace)
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "configmaps"}: "ConfigMapList",
		{Version: "v1", Resource: "secrets"}:    "SecretList",
	}, objs...)
	orig := dryRunApply
	dryRunApply = func(ctx context.Context, res dynamic.ResourceInterface, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
		live, err := res.Get(ctx, obj.GetName(), metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		merged := live.DeepCopy()
		for k, v := range obj.Object {
			if k != "metadata" {
				merged.Object[k] = v
			}
		}
		merged.SetLabels(obj.GetLabels())
		merged.SetAnnotations(obj.GetAnnotations())
		return merged, nil
	}
	t.Cleanup(func() { dryRunApply = orig })
	return Objects{Dynamic: dyn, Mapper: mapper}
}

func cm(ns, name string, data map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "data": data}}
	u.SetNamespace(ns)
	u.SetName(name)
	u.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "Helm"})
	u.SetAnnotations(map[string]string{"meta.helm.sh/release-name": name, "meta.helm.sh/release-namespace": ns})
	u.SetResourceVersion("7")
	return u
}

func TestDiff(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	writeChart(t, dir, "web", "0.1.0", cmTemplate)
	s := parse(t, dir, header+"releases:\n  - {name: web, namespace: apps, chart: ./web, version: 0.1.0}\n")

	// Not installed: everything is created.
	diffs, err := Diff(context.Background(), h.Helm, diffCluster(t), s, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || !diffs[0].Install || len(diffs[0].Changes) != 1 || diffs[0].Changes[0].Action != Create {
		t.Fatalf("install: %+v", diffs)
	}
	if c := diffs[0].Changes[0]; c.ID() != "core/ConfigMap/apps/web" || !strings.Contains(c.Diff, "+  greeting: hello") {
		t.Errorf("create: %s\n%s", c.ID(), c.Diff)
	}

	// Installed and live state matches: no changes.
	if _, err := Apply(context.Background(), h.Helm, s, Options{}); err != nil {
		t.Fatal(err)
	}
	same := cm("apps", "web", map[string]any{"greeting": "hello"})
	diffs, err = Diff(context.Background(), h.Helm, diffCluster(t, same), s, DiffOptions{})
	if err != nil || len(diffs[0].Changes) != 0 || diffs[0].Install {
		t.Fatalf("in sync: %+v %v", diffs, err)
	}

	// Drift (someone edited it) and a values change both show as updates.
	edited := cm("apps", "web", map[string]any{"greeting": "hacked"})
	diffs, err = Diff(context.Background(), h.Helm, diffCluster(t, edited), s, DiffOptions{})
	if err != nil || len(diffs[0].Changes) != 1 {
		t.Fatalf("drift: %+v %v", diffs, err)
	}
	d := diffs[0].Changes[0].Diff
	if !strings.Contains(d, "-  greeting: hacked") || !strings.Contains(d, "+  greeting: hello") || strings.Contains(d, "resourceVersion") {
		t.Errorf("drift diff:\n%s", d)
	}

	// Removing the template deletes the object it made.
	os.WriteFile(filepath.Join(dir, "web", "templates", "cm.yaml"), []byte(""), 0o644)
	diffs, err = Diff(context.Background(), h.Helm, diffCluster(t, same), s, DiffOptions{})
	if err != nil || len(diffs[0].Changes) != 1 || diffs[0].Changes[0].Action != Delete {
		t.Fatalf("delete: %+v %v", diffs, err)
	}

	var out bytes.Buffer
	if !WriteDiff(&out, diffs) || !strings.Contains(out.String(), "0 to create, 0 to update, 1 to delete") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestDiffHidesSecrets(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	writeChart(t, dir, "db", "0.1.0", "apiVersion: v1\nkind: Secret\nmetadata:\n  name: db\ndata:\n  password: {{ .Values.greeting | b64enc }}\n  user: YWRtaW4=\n")
	s := parse(t, dir, header+"releases:\n  - {name: db, namespace: apps, chart: ./db, version: 0.1.0}\n")

	diffs, err := Diff(context.Background(), h.Helm, diffCluster(t), s, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	created := diffs[0].Changes[0].Diff
	if strings.Contains(created, "aGVsbG8") || strings.Contains(created, "YWRtaW4") || !strings.Contains(created, "password: (hidden)") {
		t.Errorf("create shows a secret:\n%s", created)
	}

	if _, err := Apply(context.Background(), h.Helm, s, Options{}); err != nil {
		t.Fatal(err)
	}
	live := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": "Secret",
		"data": map[string]any{"password": "b2xk", "user": "YWRtaW4="}}}
	live.SetNamespace("apps")
	live.SetName("db")
	live.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "Helm"})
	live.SetAnnotations(map[string]string{"meta.helm.sh/release-name": "db", "meta.helm.sh/release-namespace": "apps"})
	diffs, err = Diff(context.Background(), h.Helm, diffCluster(t, live), s, DiffOptions{})
	if err != nil || len(diffs[0].Changes) != 1 {
		t.Fatalf("update: %+v %v", diffs, err)
	}
	d := diffs[0].Changes[0].Diff
	if strings.Contains(d, "b2xk") || strings.Contains(d, "aGVsbG8") || strings.Contains(d, "YWRtaW4") {
		t.Errorf("update shows a secret:\n%s", d)
	}
	if !strings.Contains(d, "+  password: (hidden, changed)") || strings.Contains(d, "user: (hidden, changed)") {
		t.Errorf("update diff:\n%s", d)
	}
}

func TestApplyRepairsDrift(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	writeChart(t, dir, "web", "0.1.0", cmTemplate)
	s := parse(t, dir, header+"releases:\n  - {name: web, namespace: apps, chart: ./web, version: 0.1.0}\n")
	if _, err := Apply(context.Background(), h.Helm, s, Options{}); err != nil {
		t.Fatal(err)
	}

	// Live objects match the stack: nothing to do, no new revision.
	same := diffCluster(t, cm("apps", "web", map[string]any{"greeting": "hello"}))
	out, err := Apply(context.Background(), h.Helm, s, Options{Objects: &same})
	if err != nil || actions(out) != "apps/web=unchanged" || h.latest(t, "apps", "web").Version != 1 {
		t.Fatalf("in sync: %s %v", actions(out), err)
	}

	// Someone edited the object: the same stack is applied again.
	edited := diffCluster(t, cm("apps", "web", map[string]any{"greeting": "hacked"}))
	out, err = Apply(context.Background(), h.Helm, s, Options{Objects: &edited})
	if err != nil || actions(out) != "apps/web=repaired" || h.latest(t, "apps", "web").Version != 2 {
		t.Fatalf("drift: %s %v", actions(out), err)
	}

	// Without Objects drift is not checked.
	out, err = Apply(context.Background(), h.Helm, s, Options{})
	if err != nil || actions(out) != "apps/web=unchanged" {
		t.Fatalf("no objects: %s %v", actions(out), err)
	}
}

// unservedKinds is a kube client for a cluster that serves none of the
// chart's kinds yet, as Helm's real client reports it.
type unservedKinds struct{ *kubefake.PrintingKubeClient }

func (unservedKinds) Build(io.Reader, bool) (kube.ResourceList, error) {
	return nil, errors.New(`resource mapping not found for name: "letsencrypt" namespace: "" from "": no matches for kind "ClusterIssuer" in version "cert-manager.io/v1"` + "\nensure CRDs are installed first")
}

// A release whose kinds come from a CRD that a release it needs installs
// (cert-manager, then its issuers) still diffs on a fresh cluster: rendered
// client-side, every object of an unserved kind is a create.
func TestDiffKindNotServedYet(t *testing.T) {
	dir := t.TempDir()
	h := newFakeHelm(t)
	config := h.Config
	h.Config = func(ns string) (*action.Configuration, error) {
		cfg, err := config(ns)
		if err == nil {
			cfg.KubeClient = unservedKinds{&kubefake.PrintingKubeClient{Out: io.Discard}}
		}
		return cfg, err
	}
	issuer := "apiVersion: cert-manager.io/v1\nkind: ClusterIssuer\nmetadata:\n  name: letsencrypt\nspec:\n  acme:\n    email: {{ .Values.email | quote }}\n"
	writeChart(t, dir, "issuers", "0.1.0", issuer)
	s := parse(t, dir, header+"releases:\n  - {name: issuers, namespace: cert-manager, chart: ./issuers, version: 0.1.0, values: {email: a@example.com}}\n")

	diffs, err := Diff(context.Background(), h.Helm, diffCluster(t), s, DiffOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || !diffs[0].Install || len(diffs[0].Changes) != 1 {
		t.Fatalf("diffs: %+v", diffs)
	}
	c := diffs[0].Changes[0]
	if c.Action != Create || c.ID() != "cert-manager.io/ClusterIssuer//letsencrypt" || !strings.Contains(c.Diff, `+    email: a@example.com`) {
		t.Errorf("change %s %s:\n%s", c.Action, c.ID(), c.Diff)
	}
	if len(diffs[0].Desired) != 1 {
		t.Errorf("desired: %d objects", len(diffs[0].Desired))
	}
}
