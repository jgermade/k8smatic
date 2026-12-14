package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/server"
	"github.com/jgermade/k8smatic/internal/stack"
	"github.com/jgermade/k8smatic/internal/stackstore"
	"github.com/jgermade/k8smatic/internal/status"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type uiTestMailer struct {
	mu   sync.Mutex
	body string
}

func (m *uiTestMailer) Send(_ context.Context, _ auth.SMTP, _, _, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.body = body
	return nil
}

func TestUIRefusesNetworkListen(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:7979", ":7979", "192.168.1.2:7979", "localhost:7979"} {
		var stderr bytes.Buffer
		if code := run(context.Background(), []string{"ui", "--name", "c", "--listen", addr}, &bytes.Buffer{}, &stderr); code != 2 {
			t.Errorf("%s: exit %d, want 2", addr, code)
		}
		if !strings.Contains(stderr.String(), "loopback") {
			t.Errorf("%s: %s", addr, stderr.String())
		}
	}
}

func TestUINeedsKubeconfig(t *testing.T) {
	root := t.TempDir()
	orig := configDir
	configDir = func() (string, error) { return root, nil }
	t.Cleanup(func() { configDir = orig })
	var stderr bytes.Buffer
	if code := run(context.Background(), []string{"ui", "--name", "c"}, &bytes.Buffer{}, &stderr); code != 1 || !strings.Contains(stderr.String(), "k8smatic init") {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
}

func TestUISetupEndToEnd(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "vps")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kubeconfig"), []byte("apiVersion: v1\nkind: Config\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mailer := &uiTestMailer{}
	started := make(chan string, 1)
	var boundTo string
	origDir, origCache, origBind, origMail, origStarted := configDir, cacheDir, ensureBindings, uiMailer, uiStarted
	configDir = func() (string, error) { return root, nil }
	cacheDir = func() (string, error) { return t.TempDir(), nil }
	ensureBindings = func(_ context.Context, kubeconfig string) ([]string, error) {
		boundTo = kubeconfig
		return []string{"k8smatic:owners"}, nil
	}
	uiMailer = mailer
	uiStarted = func(addr string) { started <- addr }
	t.Cleanup(func() {
		configDir, cacheDir, ensureBindings, uiMailer, uiStarted = origDir, origCache, origBind, origMail, origStarted
	})

	ctx, cancel := context.WithCancel(context.Background())
	stdout, stderr := &syncBuffer{}, &syncBuffer{}
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"ui", "--name", "vps", "--listen", "127.0.0.1:0"}, stdout, stderr) }()
	var addr string
	select {
	case addr = <-started:
	case code := <-done:
		t.Fatalf("exited early with %d: %s", code, stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatal("ui did not start")
	}
	if boundTo != filepath.Join(dir, "kubeconfig") {
		t.Errorf("bindings ensured with %q", boundTo)
	}
	m := regexp.MustCompile(`/#setup=([A-Za-z0-9_-]+)`).FindStringSubmatch(stdout.String())
	if m == nil {
		t.Fatalf("no setup link in:\n%s", stdout.String())
	}
	if strings.Contains(stderr.String(), m[1]) {
		t.Fatal("setup token written to the log")
	}

	base := "http://" + addr
	post := func(path, body string) *http.Response {
		req, _ := http.NewRequest("POST", base+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", base)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := post("/api/setup/start", `{"token":"`+m[1]+`","email":"o@example.com","smtp":{"host":"127.0.0.1","port":1025,"from":"k@example.com","security":"none"}}`)
	var start struct{ SetupID string }
	json.NewDecoder(resp.Body).Decode(&start)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("setup start: %d", resp.StatusCode)
	}
	mailer.mu.Lock()
	code := regexp.MustCompile(`\d{6}`).FindString(mailer.body)
	mailer.mu.Unlock()
	resp = post("/api/setup/confirm", `{"setupId":"`+start.SetupID+`","code":"`+code+`"}`)
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("setup confirm: %d", resp.StatusCode)
	}

	for _, f := range []string{"auth.json", "audit.jsonl"} {
		fi, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s has mode %v", f, fi.Mode().Perm())
		}
	}

	// The UI answers 503 when not built, and never for a foreign Host.
	req, _ := http.NewRequest("GET", base+"/", nil)
	req.Host = "evil.example"
	r2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	r2.Body.Close()
	if r2.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("foreign Host: %d", r2.StatusCode)
	}

	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %s", code, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("ui did not stop")
	}
}

func TestUIClusterDiffNeedsAStack(t *testing.T) {
	stubClients(t)
	c := &uiCluster{}
	if _, err := c.Diff(context.Background(), rest.ImpersonationConfig{}); !errors.Is(err, server.ErrNoStack) {
		t.Errorf("err = %v, want ErrNoStack", err)
	}
}

// stubClients makes uiCluster's clients empty, for tests that do not reach
// the cluster.
func stubClients(t *testing.T) {
	orig := newClientsAs
	newClientsAs = func(string, string, rest.ImpersonationConfig) (status.Clients, error) { return status.Clients{}, nil }
	t.Cleanup(func() { newClientsAs = orig })
}

func TestUIClusterApplyIsExclusive(t *testing.T) {
	stubClients(t)
	c := &uiCluster{}
	if _, err := c.Apply(context.Background(), rest.ImpersonationConfig{}); !errors.Is(err, server.ErrNoStack) {
		t.Errorf("no stack: %v", err)
	}
	if _, err := c.Rollback(context.Background(), rest.ImpersonationConfig{}, "a/b", 0); !errors.Is(err, server.ErrNoStack) {
		t.Errorf("no stack: %v", err)
	}
	c.stacks = fixedStack{&stack.Stack{}}
	c.busy.Lock()
	if _, err := c.Apply(context.Background(), rest.ImpersonationConfig{}); !errors.Is(err, server.ErrBusy) {
		t.Errorf("busy: %v", err)
	}
	c.busy.Unlock()

	// The work outlives the request's context.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := c.exclusive(ctx, func(ctx context.Context) error { return ctx.Err() })
	if err != nil {
		t.Errorf("detached context: %v", err)
	}
}

func TestUIClusterStackSources(t *testing.T) {
	stubClients(t)
	ctx := context.Background()
	as := rest.ImpersonationConfig{}

	// ui --name: nothing to show or save.
	c := &uiCluster{}
	if d, err := c.StackDoc(ctx, as); err != nil || d.Source != stackstore.SourceNone {
		t.Errorf("none: %+v %v", d, err)
	}

	// ui -f: the file, read on every use, read-only.
	path := filepath.Join(t.TempDir(), "stack.yaml")
	os.WriteFile(path, []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: one}\n"), 0o644)
	c = &uiCluster{stacks: fileStack{stackstore.File{Path: path}}}
	if d, err := c.StackDoc(ctx, as); err != nil || d.Editable || !strings.Contains(d.Text, "name: one") {
		t.Errorf("file: %+v %v", d, err)
	}
	os.WriteFile(path, []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: two}\n"), 0o644)
	if s, err := c.loadStack(ctx, status.Clients{}); err != nil || s.Metadata.Name != "two" {
		t.Errorf("file not re-read: %v %v", s, err)
	}
	if _, err := c.SaveStack(ctx, as, "x", ""); !errors.Is(err, stackstore.ErrReadOnly) {
		t.Errorf("file save: %v", err)
	}
	if c.getenv() == nil {
		t.Error("no getenv")
	}

	// In the cluster, env entries never read the pod's environment.
	t.Setenv("K8SMATIC_TEST_SECRET", "x")
	c = &uiCluster{stacks: clusterStack{stackstore.ConfigMap{Namespace: "k8smatic"}}}
	if _, ok := c.getenv()("K8SMATIC_TEST_SECRET"); ok {
		t.Error("the in-cluster stack can read the pod's environment")
	}
}
