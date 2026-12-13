package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/stackstore"
)

const goodStack = "apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: main}\n" +
	"repositories: [{name: r, url: \"https://charts.example.com\"}]\n" +
	"releases: [{name: web, namespace: apps, chart: r/web, version: 1.0.0}]\n"

func TestStackEndpoints(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.setup(c, "o@example.com")

	if code := h.client().do("GET", "/api/stack", nil, nil); code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", code)
	}
	var doc stackstore.Doc
	if code := c.do("GET", "/api/stack", nil, &doc); code != 200 || doc.Exists || !doc.Editable || doc.Text != stackstore.Starter {
		t.Fatalf("empty: %d %+v", code, doc)
	}

	var bad struct {
		Error    string   `json:"error"`
		Problems []string `json:"problems"`
	}
	local := strings.Replace(goodStack, "r/web", "./web", 1)
	if code := c.do("PUT", "/api/stack", map[string]any{"text": local}, &bad); code != http.StatusUnprocessableEntity ||
		len(bad.Problems) != 1 || !strings.Contains(bad.Problems[0], "local charts") {
		t.Fatalf("invalid: %d %+v", code, bad)
	}
	if len(h.audit.find("stack.edit")) != 0 {
		t.Error("an invalid stack was audited as an edit")
	}

	// (The fake clientset assigns no resourceVersion; the API server does.)
	if code := c.do("PUT", "/api/stack", map[string]any{"text": goodStack}, &doc); code != 200 || !doc.Exists || doc.Text != goodStack {
		t.Fatalf("create: %d %+v", code, doc)
	}
	// A second create, from the starter (no version), conflicts.
	if code := c.do("PUT", "/api/stack", map[string]any{"text": goodStack}, nil); code != http.StatusConflict {
		t.Errorf("stale create: %d", code)
	}
	if code := c.do("PUT", "/api/stack", map[string]any{"text": strings.Repeat("#", 300<<10), "version": doc.Version}, nil); code != http.StatusRequestEntityTooLarge && code != http.StatusBadRequest {
		t.Errorf("huge stack: %d", code)
	}
	if code := c.do("PUT", "/api/stack", map[string]any{"text": goodStack, "extra": 1}, nil); code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", code)
	}
	ev := h.audit.find("stack.edit")
	if len(ev) != 2 || ev[0].Target != "k8smatic/k8smatic-stack" || ev[0].Actor != "o@example.com" || !strings.Contains(ev[1].Detail, "failed") {
		t.Errorf("audit: %+v", ev)
	}
}
