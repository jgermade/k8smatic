package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/jgermade/k8smatic/internal/apply"
)

func obj(kind, ns, name string, fields map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "v1", "kind": kind}}
	for k, v := range fields {
		u.Object[k] = v
	}
	u.SetNamespace(ns)
	u.SetName(name)
	u.SetAnnotations(map[string]string{"meta.helm.sh/release-name": "web", "meta.helm.sh/release-namespace": ns})
	u.SetLabels(map[string]string{"app.kubernetes.io/managed-by": "Helm"})
	return u
}

func TestNewPlan(t *testing.T) {
	diffs := []apply.ReleaseDiff{{
		ID:      "shop/web",
		Install: true,
		Changes: []apply.ObjectChange{{Action: apply.Create, Version: "v1", Kind: "Secret", Namespace: "shop", Name: "db", Diff: "+  password: (hidden)\n"}},
		Desired: []*unstructured.Unstructured{
			obj("Secret", "shop", "db", map[string]any{"stringData": map[string]any{"password": "s3cret-value"}}),
			obj("ConfigMap", "shop", "web", map[string]any{"data": map[string]any{"k": "v"}}),
		},
	}}
	p := NewPlan("demo", diffs)
	if p.Stack != "demo" || len(p.Graph.Nodes) != 2 || p.At.IsZero() {
		t.Fatalf("plan: %+v", p)
	}
	for _, n := range p.Graph.Nodes {
		if n.Release != "shop/web" {
			t.Errorf("node %s release %q", n.ID, n.Release)
		}
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "s3cret-value") || strings.Contains(string(b), "desired") {
		t.Errorf("plan JSON carries object contents: %s", b)
	}
	if empty := NewPlan("demo", nil); empty.Releases == nil {
		t.Error("nil releases")
	}
}

func TestDiffEndpoint(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.setup(c, "o@example.com")

	if code := h.client().do("GET", "/api/diff", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", code)
	}
	if code := c.do("GET", "/api/diff", nil, nil); code != http.StatusConflict {
		t.Errorf("no stack: %d", code)
	}
	plan := NewPlan("demo", []apply.ReleaseDiff{{ID: "shop/web", Changes: []apply.ObjectChange{}}})
	h.cluster.plan = &plan
	var got Plan
	if code := c.do("GET", "/api/diff", nil, &got); code != 200 || got.Stack != "demo" || got.Releases[0].ID != "shop/web" {
		t.Errorf("diff: %d %+v", code, got)
	}
	h.cluster.diffErr = errors.New("rendering: boom")
	if code := c.do("GET", "/api/diff", nil, nil); code != http.StatusBadGateway {
		t.Errorf("failed diff: %d", code)
	}
	for _, as := range h.cluster.as {
		if as.UserName != "k8smatic:o@example.com" {
			t.Errorf("impersonated %+v", as)
		}
	}
}
