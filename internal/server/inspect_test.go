package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/inspect"
)

func TestInspectEndpoints(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.setup(c, "o@example.com")

	// Anonymous requests are refused before reaching the cluster.
	if code := h.client().do("GET", "/api/inspect/logs?namespace=shop&pod=web", nil, nil); code != 401 {
		t.Fatalf("anonymous: %d", code)
	}

	var events []inspect.Event
	q := url.Values{"id": {"core/Pod/shop/web-a", "core/Pod/shop/web-b"}}
	if code := c.do("GET", "/api/inspect/events?"+q.Encode(), nil, &events); code != 200 || len(events) != 1 || events[0].Object != "Pod/web-a" {
		t.Fatalf("events: %d %+v", code, events)
	}
	for _, bad := range []string{"", "?id=Pod/web", "?id=" + strings.Repeat("&id=core/Pod/a/b", 51)} {
		if code := c.do("GET", "/api/inspect/events"+bad, nil, nil); code != http.StatusBadRequest {
			t.Errorf("events %q: %d", bad, code)
		}
	}
	if code := c.do("GET", "/api/inspect/events?id=core/Pod/shop/forbidden", nil, nil); code != http.StatusForbidden {
		t.Errorf("forbidden events: %d", code)
	}

	var logs inspect.Logs
	if code := c.do("GET", "/api/inspect/logs?namespace=shop&pod=web-a&tail=50", nil, &logs); code != 200 || logs.Text != "shop/web-a tail=50\n" {
		t.Fatalf("logs: %d %+v", code, logs)
	}
	if code := c.do("GET", "/api/inspect/logs?namespace=shop&pod=web-a", nil, &logs); code != 200 || !strings.Contains(logs.Text, "tail=500") {
		t.Errorf("default tail: %+v", logs)
	}
	for _, bad := range []string{"?namespace=shop", "?pod=web", "?namespace=shop&pod=web&tail=-1", "?namespace=shop&pod=web&tail=x"} {
		if code := c.do("GET", "/api/inspect/logs"+bad, nil, nil); code != http.StatusBadRequest {
			t.Errorf("logs %q: %d", bad, code)
		}
	}
	if code := c.do("GET", "/api/inspect/logs?namespace=shop&pod=gone", nil, nil); code != http.StatusNotFound {
		t.Errorf("missing pod: %d", code)
	}
	logs = inspect.Logs{}
	if code := c.do("GET", "/api/inspect/logs?namespace=shop&pod=waiting", nil, &logs); code != 200 || !strings.Contains(logs.Unavailable, "waiting to start") || len(logs.Containers) != 1 {
		t.Errorf("waiting container: %d %+v", code, logs)
	}

	var rel inspect.Release
	if code := c.do("GET", "/api/inspect/release?namespace=shop&name=web", nil, &rel); code != 200 || rel.Values != "replicas: 3\n" {
		t.Fatalf("release: %d %+v", code, rel)
	}
	if code := c.do("GET", "/api/inspect/release?namespace=shop", nil, nil); code != http.StatusBadRequest {
		t.Errorf("release without name: %d", code)
	}

	// Every read impersonated the user.
	for _, as := range h.cluster.as {
		if as.UserName != "k8smatic:o@example.com" {
			t.Errorf("impersonated %+v", as)
		}
	}
}
