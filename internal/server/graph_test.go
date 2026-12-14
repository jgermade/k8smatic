package server

import (
	"bufio"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jgermade/k8smatic/internal/graph"
)

// sse reads server-sent events from a response.
type sse struct{ r *bufio.Reader }

func (s sse) next(t *testing.T) (event, data string) {
	t.Helper()
	for {
		line, err := s.r.ReadString('\n')
		if err != nil {
			t.Fatalf("reading stream: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		switch {
		case line == "" && event != "":
			return event, data
		case strings.HasPrefix(line, "event: "):
			event = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data = strings.TrimPrefix(line, "data: ")
		}
	}
}

func (c *client) stream(t *testing.T, path string) (*http.Response, sse) {
	t.Helper()
	req, _ := http.NewRequest("GET", c.h.base+path, nil)
	resp, err := c.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp, sse{bufio.NewReader(resp.Body)}
}

func TestGraphEvents(t *testing.T) {
	old := GraphHeartbeat
	GraphHeartbeat = 20 * time.Millisecond
	t.Cleanup(func() { GraphHeartbeat = old })

	h := newHarness(t)
	h.cluster.graph = make(chan graph.Update, 1)
	c := h.client()
	h.setup(c, "o@example.com")

	if code := h.client().do("GET", "/api/graph/events", nil, nil); code != 401 {
		t.Fatalf("anonymous stream: %d", code)
	}

	h.cluster.graph <- graph.Update{Graph: &graph.Graph{Nodes: []graph.Node{{ID: "core/Pod/shop/a", Kind: "Pod", Name: "a", Health: "healthy"}}}}
	resp, events := c.stream(t, "/api/graph/events")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream: %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	ev, data := events.next(t)
	if ev != "graph" || !strings.Contains(data, `"name":"a"`) {
		t.Fatalf("got %s %s", ev, data)
	}
	if as := h.cluster.as[len(h.cluster.as)-1]; as.UserName != "k8smatic:o@example.com" {
		t.Errorf("impersonated %+v", as)
	}

	// Signing out ends the stream at the next heartbeat.
	c.do("POST", "/api/logout", nil, nil)
	if ev, _ := events.next(t); ev != "end" {
		t.Fatalf("after logout got %q, want end", ev)
	}
}

func TestGraphEventsReportsAFailedWatch(t *testing.T) {
	h := newHarness(t)
	h.cluster.graph = make(chan graph.Update, 1)
	c := h.client()
	h.setup(c, "o@example.com")
	h.cluster.graph <- graph.Update{Err: errFake}
	_, events := c.stream(t, "/api/graph/events")
	if ev, data := events.next(t); ev != "error" || !strings.Contains(data, "cluster watch failed") {
		t.Fatalf("got %s %s", ev, data)
	}
}

func TestGraphEventsWithoutCluster(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	h.setup(c, "o@example.com")
	if code := c.do("GET", "/api/graph/events", nil, nil); code != http.StatusBadGateway {
		t.Fatalf("got %d", code)
	}
}

var errFake = fakeErr("boom")

type fakeErr string

func (e fakeErr) Error() string { return string(e) }
