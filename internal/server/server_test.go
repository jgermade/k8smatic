package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	kubefake "k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"

	"github.com/jgermade/k8smatic/internal/actions"
	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/auth/passkeytest"
	"github.com/jgermade/k8smatic/internal/graph"
	"github.com/jgermade/k8smatic/internal/inspect"
	"github.com/jgermade/k8smatic/internal/stackstore"
	"github.com/jgermade/k8smatic/internal/status"
)

type fakeMailer struct {
	mu   sync.Mutex
	last map[string]string
}

func (m *fakeMailer) Send(_ context.Context, _ auth.SMTP, to, _, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last[to] = body
	return nil
}

var codeRE = regexp.MustCompile(`\b\d{6}\b`)

func (m *fakeMailer) code(t *testing.T, to string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	c := codeRE.FindString(m.last[to])
	if c == "" {
		t.Fatalf("no code mailed to %s", to)
	}
	return c
}

type fakeCluster struct {
	mu sync.Mutex
	as []rest.ImpersonationConfig
	// graph feeds Graph subscriptions; nil makes Graph fail.
	graph chan graph.Update
	// plan answers Diff; nil means no stack file. diffErr fails it.
	plan    *Plan
	diffErr error
	// stackKube backs the in-cluster stack ConfigMap.
	stackKube kubernetes.Interface
}

func (c *fakeCluster) Act(_ context.Context, as rest.ImpersonationConfig, req actions.Request) (actions.Result, error) {
	c.record(as)
	if req.Name == "forbidden" {
		return actions.Result{}, apierrors.NewForbidden(schema.GroupResource{Resource: "deployments"}, req.Name, errors.New("no"))
	}
	return actions.Result{Message: string(req.Action) + " " + req.Name}, nil
}

func (c *fakeCluster) Apply(_ context.Context, as rest.ImpersonationConfig) (ApplyResult, error) {
	c.record(as)
	if c.plan == nil {
		return ApplyResult{}, ErrNoStack
	}
	out := ApplyResult{Outcomes: []apply.Outcome{{ID: "shop/web", Action: apply.Upgraded, Revision: 2}}, Log: "shop/web upgraded (revision 2)\n"}
	return out, c.diffErr
}

func (c *fakeCluster) History(_ context.Context, as rest.ImpersonationConfig, id string) ([]apply.Revision, error) {
	c.record(as)
	if id != "shop/web" {
		return nil, fmt.Errorf("%w: %s", apply.ErrUnknownRelease, id)
	}
	return []apply.Revision{{Number: 1, Status: "superseded", Stack: true}, {Number: 2, Status: "deployed", Stack: true}}, nil
}

func (c *fakeCluster) Rollback(_ context.Context, as rest.ImpersonationConfig, id string, to int) (apply.RollbackResult, error) {
	c.record(as)
	if to == 2 {
		return apply.RollbackResult{ID: id, From: 2}, fmt.Errorf("%w: revision 2 is the current one", apply.ErrRefused)
	}
	return apply.RollbackResult{ID: id, From: 2, To: 1, Revision: 3}, nil
}

func (c *fakeCluster) stackStore() (stackstore.ConfigMap, kubernetes.Interface) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stackKube == nil {
		c.stackKube = kubefake.NewClientset()
	}
	return stackstore.ConfigMap{Namespace: "k8smatic"}, c.stackKube
}

func (c *fakeCluster) StackDoc(ctx context.Context, as rest.ImpersonationConfig) (stackstore.Doc, error) {
	c.record(as)
	cm, kube := c.stackStore()
	return cm.Read(ctx, kube)
}

func (c *fakeCluster) SaveStack(ctx context.Context, as rest.ImpersonationConfig, text, version string) (stackstore.Doc, error) {
	c.record(as)
	cm, kube := c.stackStore()
	return cm.Save(ctx, kube, text, version)
}

func (c *fakeCluster) Diff(_ context.Context, as rest.ImpersonationConfig) (Plan, error) {
	c.record(as)
	switch {
	case c.diffErr != nil:
		return Plan{}, c.diffErr
	case c.plan == nil:
		return Plan{}, ErrNoStack
	}
	return *c.plan, nil
}

func (c *fakeCluster) Events(_ context.Context, as rest.ImpersonationConfig, refs []inspect.Ref) ([]inspect.Event, error) {
	c.record(as)
	if refs[0].Name == "forbidden" {
		return nil, apierrors.NewForbidden(schema.GroupResource{Resource: "events"}, "", errors.New("no"))
	}
	return []inspect.Event{{Object: refs[0].Kind + "/" + refs[0].Name, Reason: "BackOff"}}, nil
}

func (c *fakeCluster) Logs(_ context.Context, as rest.ImpersonationConfig, ns, pod, container string, tail int64) (inspect.Logs, error) {
	c.record(as)
	switch pod {
	case "gone":
		return inspect.Logs{}, apierrors.NewNotFound(schema.GroupResource{Resource: "pods"}, pod)
	case "waiting":
		return inspect.Logs{Containers: []string{"web"}, Container: "web"}, apierrors.NewBadRequest("container web is waiting to start")
	}
	return inspect.Logs{Containers: []string{"web"}, Container: "web", Text: fmt.Sprintf("%s/%s tail=%d\n", ns, pod, tail)}, nil
}

func (c *fakeCluster) Release(_ context.Context, as rest.ImpersonationConfig, ns, name string) (inspect.Release, error) {
	c.record(as)
	return inspect.Release{Name: name, Namespace: ns, Values: "replicas: 3\n"}, nil
}

func (c *fakeCluster) record(as rest.ImpersonationConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.as = append(c.as, as)
}

func (c *fakeCluster) Graph(_ context.Context, as rest.ImpersonationConfig) (<-chan graph.Update, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.as = append(c.as, as)
	if c.graph == nil {
		return nil, errors.New("no cluster")
	}
	return c.graph, nil
}

func (c *fakeCluster) Status(_ context.Context, as rest.ImpersonationConfig) (status.Report, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.as = append(c.as, as)
	return status.Report{Server: "https://k3s:6443"}, nil
}

type harness struct {
	t       *testing.T
	srv     *httptest.Server
	base    string // http://localhost:<port>, the passkey origin
	svc     *auth.Service
	mail    *fakeMailer
	cluster *fakeCluster
	audit   *memAudit
	skew    *atomic.Int64 // added to the auth clock, to pass rate limits
}

// later moves the auth clock forward.
func (h *harness) later(d time.Duration) { h.skew.Add(int64(d)) }

type memAudit struct {
	mu     sync.Mutex
	events []auth.Event
}

func (a *memAudit) Record(e auth.Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.events = append(a.events, e)
}

// find returns the recorded events with an action.
func (a *memAudit) find(action string) []auth.Event {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []auth.Event
	for _, e := range a.events {
		if e.Action == action {
			out = append(out, e)
		}
	}
	return out
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	mail := &fakeMailer{last: map[string]string{}}
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(addr)
	local := "localhost:" + port
	audit := &memAudit{}
	skew := &atomic.Int64{}
	now := func() time.Time { return time.Now().Add(time.Duration(skew.Load())) }
	svc, err := auth.New(context.Background(), auth.FileStore{Path: filepath.Join(t.TempDir(), "auth.json")},
		auth.Options{Mailer: mail, BaseURL: "http://" + local, Audit: audit, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, svc: svc, mail: mail, cluster: &fakeCluster{}, srv: srv, base: "http://" + local, audit: audit, skew: skew}
	ui := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ui") })
	srv.Config.Handler = New(Options{Auth: svc, Cluster: h.cluster, UI: ui, Hosts: []string{addr, local}})
	srv.Start()
	t.Cleanup(srv.Close)
	return h
}

// client is a browser: it keeps cookies and sends the page's Origin.
type client struct {
	h      *harness
	http   *http.Client
	origin string
}

func (h *harness) client() *client {
	jar, _ := cookiejar.New(nil)
	return &client{h: h, http: &http.Client{Jar: jar}, origin: h.base}
}

func (c *client) do(method, path string, body any, out any) int {
	c.h.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, c.h.base+path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.origin != "" {
		req.Header.Set("Origin", c.origin)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		c.h.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			c.h.t.Fatalf("%s %s: decoding: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

var smtpCfg = map[string]any{"host": "127.0.0.1", "port": 1025, "from": "k@example.com", "security": "none"}

func (h *harness) setup(c *client, email string) UserView {
	h.t.Helper()
	token, err := h.svc.NewSetupToken()
	if err != nil {
		h.t.Fatal(err)
	}
	var start struct{ SetupID string }
	if code := c.do("POST", "/api/setup/start", map[string]any{"token": token, "email": email, "smtp": smtpCfg}, &start); code != 200 {
		h.t.Fatalf("setup start: %d", code)
	}
	var u UserView
	if code := c.do("POST", "/api/setup/confirm", map[string]any{"setupId": start.SetupID, "code": h.mail.code(h.t, email)}, &u); code != 200 {
		h.t.Fatalf("setup confirm: %d", code)
	}
	return u
}

func TestSetupAndSession(t *testing.T) {
	h := newHarness(t)
	c := h.client()

	var st stateResponse
	c.do("GET", "/api/state", nil, &st)
	if !st.SetupRequired || st.User != nil {
		t.Fatalf("state %+v", st)
	}
	if code := c.do("GET", "/api/me", nil, nil); code != 401 {
		t.Fatalf("me before sign-in: %d", code)
	}
	token, _ := h.svc.NewSetupToken()
	if code := c.do("POST", "/api/setup/token", map[string]string{"token": "bad"}, nil); code != 401 {
		t.Fatalf("bad token: %d", code)
	}
	if code := c.do("POST", "/api/setup/token", map[string]string{"token": token}, nil); code != 204 {
		t.Fatalf("good token: %d", code)
	}
	var e struct{ Error string }
	if code := c.do("POST", "/api/setup/start", map[string]any{"token": token, "email": "o@example.com", "smtp": map[string]any{"host": "h"}}, &e); code != 400 || !strings.Contains(e.Error, "SMTP") {
		t.Fatalf("invalid SMTP: %d %q", code, e.Error)
	}

	owner := h.setup(c, "o@example.com")
	if owner.Role != auth.Owner {
		t.Fatalf("owner %+v", owner)
	}
	c.do("GET", "/api/state", nil, &st)
	if st.SetupRequired || st.User == nil || st.User.Email != "o@example.com" {
		t.Fatalf("state after setup %+v", st)
	}
	if code := c.do("POST", "/api/setup/start", map[string]any{"token": token, "email": "x@example.com", "smtp": smtpCfg}, nil); code != 409 {
		t.Fatalf("second setup: %d", code)
	}

	var me UserView
	if code := c.do("GET", "/api/me", nil, &me); code != 200 || me.ID != owner.ID {
		t.Fatalf("me: %d %+v", code, me)
	}
	if code := c.do("POST", "/api/logout", nil, nil); code != 204 {
		t.Fatalf("logout: %d", code)
	}
	if code := c.do("GET", "/api/me", nil, nil); code != 401 {
		t.Fatalf("me after logout: %d", code)
	}
}

func TestCookieAttributes(t *testing.T) {
	h := newHarness(t)
	c := h.client()
	token, _ := h.svc.NewSetupToken()
	var start struct{ SetupID string }
	c.do("POST", "/api/setup/start", map[string]any{"token": token, "email": "o@example.com", "smtp": smtpCfg}, &start)
	body := `{"setupId":"` + start.SetupID + `","code":"` + h.mail.code(t, "o@example.com") + `"}`
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/setup/confirm", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", h.srv.URL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	sc := resp.Header.Get("Set-Cookie")
	for _, want := range []string{SessionCookie + "=", "HttpOnly", "SameSite=Strict", "Path=/"} {
		if !strings.Contains(sc, want) {
			t.Errorf("Set-Cookie %q lacks %s", sc, want)
		}
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Error("API responses must not be cached")
	}
}

func TestLoginAndUsers(t *testing.T) {
	h := newHarness(t)
	ownerC := h.client()
	h.setup(ownerC, "o@example.com")

	var inv struct {
		User    UserView
		Warning string
	}
	if code := ownerC.do("POST", "/api/users", map[string]string{"email": "a@example.com", "role": "admin"}, &inv); code != 201 || inv.User.Role != auth.Admin {
		t.Fatalf("invite: %d %+v", code, inv)
	}
	if code := ownerC.do("POST", "/api/users", map[string]string{"email": "a@example.com", "role": "admin"}, nil); code != 409 {
		t.Fatalf("duplicate invite: %d", code)
	}
	if code := ownerC.do("POST", "/api/users", map[string]string{"email": "b@example.com", "role": "root"}, nil); code != 400 {
		t.Fatalf("bad role: %d", code)
	}

	// The admin signs in with an emailed code.
	adminC := h.client()
	if code := adminC.do("POST", "/api/login/code", map[string]string{"email": "a@example.com"}, nil); code != 204 {
		t.Fatalf("request code: %d", code)
	}
	if code := adminC.do("POST", "/api/login/verify", map[string]string{"email": "a@example.com", "code": "999999x"}, nil); code != 401 {
		t.Fatalf("wrong code: %d", code)
	}
	var admin UserView
	if code := adminC.do("POST", "/api/login/verify", map[string]string{"email": "a@example.com", "code": h.mail.code(t, "a@example.com")}, &admin); code != 200 {
		t.Fatalf("verify: %d", code)
	}

	var users []UserView
	if code := adminC.do("GET", "/api/users", nil, &users); code != 200 || len(users) != 2 {
		t.Fatalf("list: %d %+v", code, users)
	}
	var ownerID string
	for _, u := range users {
		if u.Role == auth.Owner {
			ownerID = u.ID
		}
	}
	if code := adminC.do("PATCH", "/api/users/"+ownerID, map[string]string{"role": "admin"}, nil); code != 403 {
		t.Fatalf("admin changed an owner: %d", code)
	}
	if code := adminC.do("DELETE", "/api/users/"+ownerID, nil, nil); code != 403 {
		t.Fatalf("admin removed an owner: %d", code)
	}
	if code := ownerC.do("PATCH", "/api/users/"+ownerID, map[string]string{"role": "admin"}, nil); code != 409 {
		t.Fatalf("last owner demoted: %d", code)
	}
	if code := ownerC.do("DELETE", "/api/users/nope", nil, nil); code != 404 {
		t.Fatalf("missing user: %d", code)
	}
	if code := ownerC.do("DELETE", "/api/users/"+admin.ID, nil, nil); code != 204 {
		t.Fatalf("remove admin: %d", code)
	}
	if code := adminC.do("GET", "/api/me", nil, nil); code != 401 {
		t.Fatalf("removed user still signed in: %d", code)
	}
}

func TestClusterImpersonation(t *testing.T) {
	h := newHarness(t)
	ownerC := h.client()
	h.setup(ownerC, "o@example.com")
	ownerC.do("POST", "/api/users", map[string]string{"email": "a@example.com", "role": "admin"}, nil)
	adminC := h.client()
	adminC.do("POST", "/api/login/code", map[string]string{"email": "a@example.com"}, nil)
	adminC.do("POST", "/api/login/verify", map[string]string{"email": "a@example.com", "code": h.mail.code(t, "a@example.com")}, nil)

	var rep status.Report
	if code := ownerC.do("GET", "/api/cluster/status", nil, &rep); code != 200 || rep.Server == "" {
		t.Fatalf("status: %d", code)
	}
	adminC.do("GET", "/api/cluster/status", nil, nil)
	if code := h.client().do("GET", "/api/cluster/status", nil, nil); code != 401 {
		t.Fatalf("anonymous status: %d", code)
	}
	want := []rest.ImpersonationConfig{
		{UserName: "k8smatic:o@example.com", Groups: []string{GroupOwners}},
		{UserName: "k8smatic:a@example.com", Groups: []string{GroupAdmins}},
	}
	if len(h.cluster.as) != 2 {
		t.Fatalf("calls %+v", h.cluster.as)
	}
	for i := range want {
		if h.cluster.as[i].UserName != want[i].UserName || h.cluster.as[i].Groups[0] != want[i].Groups[0] {
			t.Errorf("call %d impersonated %+v, want %+v", i, h.cluster.as[i], want[i])
		}
	}
}

func TestCrossSiteProtection(t *testing.T) {
	h := newHarness(t)
	token, _ := h.svc.NewSetupToken()
	body := map[string]string{"token": token}

	evil := h.client()
	evil.origin = "http://evil.example"
	if code := evil.do("POST", "/api/setup/token", body, nil); code != 403 {
		t.Fatalf("foreign origin: %d", code)
	}
	evil.origin = ""
	if code := evil.do("POST", "/api/setup/token", body, nil); code != 403 {
		t.Fatalf("missing origin: %d", code)
	}

	// A form post (no preflight in browsers) is refused for its content type.
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/setup/token", strings.NewReader("token="+token))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", h.srv.URL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("form post: %d", resp.StatusCode)
	}

	// DNS rebinding: an unexpected Host is refused before anything else.
	req, _ = http.NewRequest("GET", h.srv.URL+"/api/state", nil)
	req.Host = "attacker.example:80"
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Fatalf("foreign Host: %d", resp.StatusCode)
	}

	// Unknown fields and unknown endpoints.
	ok := h.client()
	if code := ok.do("POST", "/api/setup/token", map[string]string{"token": token, "extra": "x"}, nil); code != 400 {
		t.Fatalf("unknown field: %d", code)
	}
	if code := ok.do("GET", "/api/nope", nil, nil); code != 404 {
		t.Fatalf("unknown endpoint: %d", code)
	}
	if code := ok.do("GET", "/", nil, nil); code != 200 {
		t.Fatalf("ui: %d", code)
	}
}

func TestEnsureBindings(t *testing.T) {
	kube := fake.NewClientset(&rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: GroupAdmins},
		RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "view"},
	})
	created, err := EnsureBindings(context.Background(), kube)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) != 1 || created[0] != GroupOwners {
		t.Fatalf("created %v", created)
	}
	b, _ := kube.RbacV1().ClusterRoleBindings().Get(context.Background(), GroupOwners, metav1.GetOptions{})
	if b.RoleRef.Name != "cluster-admin" || b.Subjects[0].Kind != "Group" || b.Subjects[0].Name != GroupOwners {
		t.Fatalf("owners binding %+v", b)
	}
	a, _ := kube.RbacV1().ClusterRoleBindings().Get(context.Background(), GroupAdmins, metav1.GetOptions{})
	if a.RoleRef.Name != "view" {
		t.Fatal("an existing binding was changed")
	}
}

func TestPasskeyAPI(t *testing.T) {
	h := newHarness(t)
	ownerC := h.client()
	owner := h.setup(ownerC, "o@example.com")
	a := &passkeytest.Authenticator{Origin: h.base}

	// Register while signed in.
	var begin struct {
		CeremonyID string          `json:"ceremonyId"`
		Options    json.RawMessage `json:"options"`
	}
	if code := ownerC.do("POST", "/api/passkeys/register/begin", nil, &begin); code != 200 {
		t.Fatalf("register begin: %d", code)
	}
	cred, err := a.Create(begin.Options)
	if err != nil {
		t.Fatal(err)
	}
	var pk PasskeyView
	if code := ownerC.do("POST", "/api/passkeys/register/finish", map[string]any{"ceremonyId": begin.CeremonyID, "name": "Laptop", "credential": json.RawMessage(cred)}, &pk); code != 201 || pk.Name != "Laptop" {
		t.Fatalf("register finish: %d %+v", code, pk)
	}
	if code := h.client().do("POST", "/api/passkeys/register/begin", nil, nil); code != 401 {
		t.Fatalf("anonymous registration: %d", code)
	}

	// Sign in with it from a fresh browser.
	c := h.client()
	if code := c.do("POST", "/api/passkeys/login/begin", nil, &begin); code != 200 {
		t.Fatalf("login begin: %d", code)
	}
	assertion, err := a.Get(begin.Options)
	if err != nil {
		t.Fatal(err)
	}
	var u UserView
	if code := c.do("POST", "/api/passkeys/login/finish", map[string]any{"ceremonyId": begin.CeremonyID, "credential": json.RawMessage(assertion)}, &u); code != 200 || u.ID != owner.ID {
		t.Fatalf("login finish: %d %+v", code, u)
	}
	if len(u.Passkeys) != 1 || u.Passkeys[0].LastUsed == nil {
		t.Fatalf("passkeys %+v", u.Passkeys)
	}
	if code := c.do("POST", "/api/passkeys/login/finish", map[string]any{"ceremonyId": begin.CeremonyID, "credential": json.RawMessage(assertion)}, nil); code != 401 {
		t.Fatalf("replay: %d", code)
	}

	// Remove it.
	if code := c.do("DELETE", "/api/users/"+owner.ID+"/passkeys/"+pk.ID, nil, nil); code != 204 {
		t.Fatalf("remove: %d", code)
	}
	if code := c.do("DELETE", "/api/users/"+owner.ID+"/passkeys/!!", nil, nil); code != 404 {
		t.Fatalf("bad id: %d", code)
	}
}

func TestHealthz(t *testing.T) {
	s := New(Options{Hosts: []string{"example.com"}})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "http://10.42.0.7:8080/healthz", nil)
	s.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("%d %q", rec.Code, rec.Body.String())
	}
}
