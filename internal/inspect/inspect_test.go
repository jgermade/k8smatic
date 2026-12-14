package inspect

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"helm.sh/helm/v4/pkg/action"
	chart "helm.sh/helm/v4/pkg/chart/v2"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestParseRef(t *testing.T) {
	r, err := ParseRef("core/Pod/shop/web-a")
	if err != nil || r != (Ref{Kind: "Pod", Namespace: "shop", Name: "web-a"}) {
		t.Fatalf("got %+v %v", r, err)
	}
	r, _ = ParseRef("apps/Deployment/shop/web")
	if r.Group != "apps" {
		t.Errorf("group %q", r.Group)
	}
	for _, bad := range []string{"", "Pod/shop/web", "core//shop/web", "core/Pod/shop/", "a/b/c/d/e"} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func event(name, kind, objName, reason string, at time.Time) *corev1.Event {
	return &corev1.Event{
		ObjectMeta:     metav1.ObjectMeta{Name: name, Namespace: "shop"},
		InvolvedObject: corev1.ObjectReference{Kind: kind, Name: objName, APIVersion: "v1"},
		Type:           "Warning", Reason: reason, Message: reason + " happened",
		LastTimestamp: metav1.NewTime(at),
	}
}

func TestEvents(t *testing.T) {
	t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	kube := fake.NewClientset(
		event("e1", "Pod", "web-a", "BackOff", t0),
		event("e2", "Pod", "web-b", "Failed", t0.Add(time.Minute)),
		event("e3", "Pod", "other", "Noise", t0.Add(2*time.Minute)),
		event("e4", "Service", "web-a", "SameNameOtherKind", t0),
	)
	refs := []Ref{{Kind: "Pod", Namespace: "shop", Name: "web-a"}, {Kind: "Pod", Namespace: "shop", Name: "web-b"}}
	got, err := Events(context.Background(), kube, refs, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Reason != "Failed" || got[1].Reason != "BackOff" || got[0].Object != "Pod/web-b" {
		t.Fatalf("got %+v", got)
	}
	if got[0].ID != "shop/e2" {
		t.Errorf("id %q", got[0].ID)
	}
	if got[0].Count != 1 {
		t.Errorf("count %d, want at least 1", got[0].Count)
	}
	if got, _ := Events(context.Background(), kube, refs, 1); len(got) != 1 {
		t.Errorf("limit not applied: %d", len(got))
	}
	if _, err := Events(context.Background(), kube, make([]Ref, MaxRefs+1), 10); err == nil {
		t.Error("too many refs accepted")
	}
}

func TestPodLogs(t *testing.T) {
	kube := fake.NewClientset(&corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "web-a", Namespace: "shop"},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "migrate"}},
			Containers:     []corev1.Container{{Name: "web"}, {Name: "sidecar"}},
		},
	})
	l, err := PodLogs(context.Background(), kube, "shop", "web-a", "", 100)
	if err != nil {
		t.Fatal(err)
	}
	if l.Container != "web" || strings.Join(l.Containers, ",") != "migrate,web,sidecar" || l.Text == "" {
		t.Errorf("got %+v", l)
	}
	if _, err := PodLogs(context.Background(), kube, "shop", "web-a", "nope", 100); !errors.Is(err, ErrNoContainer) {
		t.Errorf("unknown container: %v", err)
	}
	if _, err := PodLogs(context.Background(), kube, "shop", "gone", "", 100); err == nil {
		t.Error("missing pod accepted")
	}
}

func TestReleaseInfoMasksSecrets(t *testing.T) {
	mem := driver.NewMemory()
	mem.SetNamespace("shop")
	rel := &release.Release{
		Name: "web", Namespace: "shop", Version: 3,
		Chart: &chart.Chart{Metadata: &chart.Metadata{Name: "webapp", Version: "1.2.0", AppVersion: "2.0"}},
		Info:  &release.Info{Status: rcommon.StatusDeployed},
		Config: map[string]any{
			"replicas":  3,
			"image":     map[string]any{"tag": "v2"},
			"db":        map[string]any{"host": "db", "password": "hunter2", "existingSecret": ""},
			"auth":      map[string]any{"enabled": true, "users": []any{"a"}},
			"ingress":   map[string]any{"tls": []any{map[string]any{"secretName": "web-tls"}}},
			"apiKey":    "abc",
			"basicAuth": true,
		},
	}
	if err := storage.Init(mem).Create(rel); err != nil {
		t.Fatal(err)
	}
	cfg := action.NewConfiguration()
	cfg.Releases = storage.Init(mem)
	cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}

	got, err := ReleaseInfo(cfg, "web")
	if err != nil {
		t.Fatal(err)
	}
	if got.Chart != "webapp" || got.Version != "1.2.0" || got.Revision != 3 || got.Status != "deployed" {
		t.Errorf("got %+v", got)
	}
	for _, secret := range []string{"hunter2", "abc", "web-tls", "users"} {
		if strings.Contains(got.Values, secret) {
			t.Errorf("values show %q:\n%s", secret, got.Values)
		}
	}
	for _, kept := range []string{"replicas: 3", "tag: v2", "host: db", "basicAuth: true"} {
		if !strings.Contains(got.Values, kept) {
			t.Errorf("values lost %q:\n%s", kept, got.Values)
		}
	}
	want := "apiKey,auth,db.password,ingress.tls[0].secretName"
	if strings.Join(got.Masked, ",") != want {
		t.Errorf("masked %v, want %s", got.Masked, want)
	}
	if _, err := ReleaseInfo(cfg, "nope"); err == nil {
		t.Error("missing release accepted")
	}
}
