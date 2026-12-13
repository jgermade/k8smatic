package server

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/actions"
	"github.com/jgermade/k8smatic/internal/apply"
)

func TestActionEndpoint(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.setup(c, "o@example.com")

	restart := map[string]any{"action": "restart", "group": "apps", "kind": "Deployment", "namespace": "shop", "name": "web"}
	if code := h.client().do("POST", "/api/actions", restart, nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", code)
	}
	var res actions.Result
	if code := c.do("POST", "/api/actions", restart, &res); code != 200 || res.Message != "restart web" {
		t.Fatalf("restart: %d %+v", code, res)
	}
	// Refused before reaching the cluster.
	n := h.cluster.as
	bad := map[string]any{"action": "scale", "group": "apps", "kind": "Deployment", "namespace": "shop", "name": "web", "replicas": 1000}
	if code := c.do("POST", "/api/actions", bad, nil); code != http.StatusBadRequest || len(h.cluster.as) != len(n) {
		t.Errorf("invalid: %d", code)
	}
	forbidden := map[string]any{"action": "delete", "kind": "Pod", "namespace": "shop", "name": "forbidden"}
	if code := c.do("POST", "/api/actions", forbidden, nil); code != http.StatusForbidden {
		t.Errorf("forbidden: %d", code)
	}

	scale := map[string]any{"action": "scale", "group": "apps", "kind": "Deployment", "namespace": "shop", "name": "web", "replicas": 3}
	c.do("POST", "/api/actions", scale, nil)
	ev := h.audit.find("cluster.scale")
	if len(ev) != 1 || ev[0].Actor != "o@example.com" || ev[0].Target != "Deployment shop/web" || ev[0].Detail != "replicas=3" {
		t.Errorf("audit: %+v", ev)
	}
	if ev := h.audit.find("cluster.delete"); len(ev) != 1 || !strings.Contains(ev[0].Detail, "failed") {
		t.Errorf("failed action audit: %+v", ev)
	}
	for _, as := range h.cluster.as {
		if as.UserName != "k8smatic:o@example.com" {
			t.Errorf("impersonated %+v", as)
		}
	}
}

func TestApplyAndRollbackEndpoints(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.setup(c, "o@example.com")

	if code := c.do("POST", "/api/apply", map[string]any{}, nil); code != http.StatusConflict {
		t.Errorf("apply without a stack: %d", code)
	}
	plan := NewPlan("demo", nil)
	h.cluster.plan = &plan
	var res ApplyResult
	if code := c.do("POST", "/api/apply", map[string]any{}, &res); code != 200 || res.Outcomes[0].Action != apply.Upgraded || res.Log == "" {
		t.Fatalf("apply: %d %+v", code, res)
	}
	h.cluster.diffErr = errors.New("timed out waiting")
	var failed struct {
		Error  string      `json:"error"`
		Result ApplyResult `json:"result"`
	}
	if code := c.do("POST", "/api/apply", map[string]any{}, &failed); code != http.StatusBadGateway ||
		!strings.Contains(failed.Error, "timed out") || len(failed.Result.Outcomes) != 1 {
		t.Errorf("failed apply: %d %+v", code, failed)
	}
	if ev := h.audit.find("stack.apply"); len(ev) != 3 || !strings.Contains(ev[2].Detail, "failed") {
		t.Errorf("apply audit: %+v", ev)
	}

	var revs []apply.Revision
	if code := c.do("GET", "/api/releases/shop/web/history", nil, &revs); code != 200 || len(revs) != 2 {
		t.Errorf("history: %d %+v", code, revs)
	}
	if code := c.do("GET", "/api/releases/shop/other/history", nil, nil); code != http.StatusNotFound {
		t.Errorf("unknown release: %d", code)
	}
	var rb apply.RollbackResult
	if code := c.do("POST", "/api/releases/shop/web/rollback", map[string]any{"to": 0}, &rb); code != 200 || rb.Revision != 3 {
		t.Errorf("rollback: %d %+v", code, rb)
	}
	if code := c.do("POST", "/api/releases/shop/web/rollback", map[string]any{"to": 2}, nil); code != http.StatusConflict {
		t.Errorf("refused rollback: %d", code)
	}
	if code := c.do("POST", "/api/releases/shop/web/rollback", map[string]any{"to": -1}, nil); code != http.StatusBadRequest {
		t.Errorf("negative revision: %d", code)
	}
	if ev := h.audit.find("release.rollback"); len(ev) != 2 || ev[0].Target != "shop/web" || ev[0].Detail != "to=1" {
		t.Errorf("rollback audit: %+v", ev)
	}
}
