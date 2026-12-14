// Package server is the HTTP side of the web UI: the JSON API under /api and
// the embedded single-page app everywhere else.
//
// Cross-site protection does not rely on a CSRF token. The session cookie is
// SameSite=Strict and HttpOnly; every state-changing request must carry an
// Origin header equal to the server's own origin and a JSON body; and the Host
// header must be one the server expects, which also defeats DNS rebinding
// against the localhost listener.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"k8s.io/client-go/rest"

	"github.com/jgermade/k8smatic/internal/actions"
	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/graph"
	"github.com/jgermade/k8smatic/internal/inspect"
	"github.com/jgermade/k8smatic/internal/stackstore"
	"github.com/jgermade/k8smatic/internal/status"
)

// SessionCookie is the name of the session cookie.
const SessionCookie = "k8smatic_session"

const maxBody = 64 << 10

// Cluster is what the API needs from the cluster. Every call names the
// identity to impersonate, so the API server's own audit log and RBAC see the
// web user, not k8smatic's admin credentials.
type Cluster interface {
	Status(ctx context.Context, as rest.ImpersonationConfig) (status.Report, error)
	// Graph subscribes to the live resource graph; the channel closes when
	// ctx is done or the watch fails.
	Graph(ctx context.Context, as rest.ImpersonationConfig) (<-chan graph.Update, error)
	// Events, Logs and Release feed the graph's details panel.
	Events(ctx context.Context, as rest.ImpersonationConfig, refs []inspect.Ref) ([]inspect.Event, error)
	Logs(ctx context.Context, as rest.ImpersonationConfig, namespace, pod, container string, tail int64) (inspect.Logs, error)
	Release(ctx context.Context, as rest.ImpersonationConfig, namespace, name string) (inspect.Release, error)
	// Diff compares the cluster with the stack file (ErrNoStack without one).
	Diff(ctx context.Context, as rest.ImpersonationConfig) (Plan, error)
	// Act runs a node action (restart, scale, delete a Pod).
	Act(ctx context.Context, as rest.ImpersonationConfig, req actions.Request) (actions.Result, error)
	// Apply applies the stack file (ErrNoStack without one, ErrBusy while
	// another apply or rollback runs). It must finish even if ctx ends: a
	// closed tab must not leave a release half upgraded.
	Apply(ctx context.Context, as rest.ImpersonationConfig) (ApplyResult, error)
	// History and Rollback work on a release of the stack file, by
	// namespace/name.
	History(ctx context.Context, as rest.ImpersonationConfig, id string) ([]apply.Revision, error)
	Rollback(ctx context.Context, as rest.ImpersonationConfig, id string, to int) (apply.RollbackResult, error)
	// StackDoc and SaveStack back the Stack page: the stack file (read-only)
	// or the in-cluster ConfigMap (editable).
	StackDoc(ctx context.Context, as rest.ImpersonationConfig) (stackstore.Doc, error)
	SaveStack(ctx context.Context, as rest.ImpersonationConfig, text, version string) (stackstore.Doc, error)
}

// Options configures the server.
type Options struct {
	Auth    *auth.Service
	Cluster Cluster
	// UI serves the single-page app (web.Handler()).
	UI http.Handler
	// Hosts are the accepted Host header values, e.g. "127.0.0.1:7979".
	// Empty accepts any host (tests only).
	Hosts []string
	// Secure marks the cookie Secure; set it when served over HTTPS.
	Secure bool
	Logger *slog.Logger
	// SetupSMTP prefills the setup form's mail server while there is no owner
	// (`make up` points it at Mailpit). Never a password.
	SetupSMTP *SetupSMTP
}

// SetupSMTP is a suggested mail server for the setup form.
type SetupSMTP struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
}

// Server serves the API and the UI.
type Server struct {
	opts Options
	mux  *http.ServeMux
}

// New returns the server's handler.
func New(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	s := &Server{opts: opts, mux: http.NewServeMux()}
	s.routes()
	return s
}

func (s *Server) routes() {
	api := func(pattern string, h http.HandlerFunc) { s.mux.Handle(pattern, h) }
	api("GET /api/state", s.state)
	api("POST /api/setup/token", s.setupToken)
	api("POST /api/setup/start", s.setupStart)
	api("POST /api/setup/confirm", s.setupConfirm)
	api("POST /api/login/code", s.loginCode)
	api("POST /api/login/verify", s.loginVerify)
	api("POST /api/logout", s.logout)
	api("GET /api/me", s.signedIn(s.me))
	api("GET /api/users", s.signedIn(s.listUsers))
	api("POST /api/users", s.signedIn(s.inviteUser))
	api("PATCH /api/users/{id}", s.signedIn(s.setRole))
	api("DELETE /api/users/{id}", s.signedIn(s.removeUser))
	api("GET /api/settings/smtp", s.signedIn(s.getSMTP))
	api("POST /api/settings/smtp", s.signedIn(s.startSMTP))
	api("POST /api/settings/smtp/confirm", s.signedIn(s.confirmSMTP))
	api("POST /api/passkeys/login/begin", s.passkeyLoginBegin)
	api("POST /api/passkeys/login/finish", s.passkeyLoginFinish)
	api("POST /api/passkeys/register/begin", s.signedIn(s.passkeyRegisterBegin))
	api("POST /api/passkeys/register/finish", s.signedIn(s.passkeyRegisterFinish))
	api("DELETE /api/users/{id}/passkeys/{cred}", s.signedIn(s.removePasskey))
	api("GET /api/cluster/status", s.signedIn(s.clusterStatus))
	api("GET /api/graph/events", s.signedIn(s.graphEvents))
	api("GET /api/inspect/events", s.signedIn(s.withCluster(s.inspectEvents)))
	api("GET /api/inspect/logs", s.signedIn(s.withCluster(s.inspectLogs)))
	api("GET /api/inspect/release", s.signedIn(s.withCluster(s.inspectRelease)))
	api("GET /api/diff", s.signedIn(s.withCluster(s.diff)))
	api("POST /api/actions", s.signedIn(s.withCluster(s.act)))
	api("POST /api/apply", s.signedIn(s.withCluster(s.applyStack)))
	api("GET /api/stack", s.signedIn(s.withCluster(s.getStack)))
	api("PUT /api/stack", s.signedIn(s.withCluster(s.putStack)))
	api("GET /api/releases/{namespace}/{name}/history", s.signedIn(s.withCluster(s.releaseHistory)))
	api("POST /api/releases/{namespace}/{name}/rollback", s.signedIn(s.withCluster(s.rollback)))
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "no such API endpoint")
	})
	if s.opts.UI != nil {
		s.mux.Handle("/", s.opts.UI)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Liveness for kubelet probes, which use the pod IP as Host.
	if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, "ok\n")
		return
	}
	if len(s.opts.Hosts) > 0 && !slices.Contains(s.opts.Hosts, r.Host) {
		http.Error(w, "unexpected Host header", http.StatusMisdirectedRequest)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/api/") {
		h := w.Header()
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !s.sameOrigin(r) {
				writeError(w, http.StatusForbidden, "cross-origin request refused")
				return
			}
			if r.ContentLength != 0 || r.Body != http.NoBody {
				if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
					writeError(w, http.StatusUnsupportedMediaType, "send JSON")
					return
				}
			}
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	scheme := "http"
	if r.TLS != nil || s.opts.Secure {
		scheme = "https"
	}
	return origin != "" && origin == scheme+"://"+r.Host
}

// ---- helpers

func (s *Server) signedIn(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(SessionCookie)
		if err != nil {
			writeError(w, http.StatusUnauthorized, "sign in first")
			return
		}
		u, ok := s.opts.Auth.Session(c.Value)
		if !ok {
			s.clearCookie(w)
			writeError(w, http.StatusUnauthorized, "your session has ended, sign in again")
			return
		}
		next(w, r, u)
	}
}

// withCluster answers 503 when no cluster is configured.
func (s *Server) withCluster(next func(http.ResponseWriter, *http.Request, auth.User)) func(http.ResponseWriter, *http.Request, auth.User) {
	return func(w http.ResponseWriter, r *http.Request, u auth.User) {
		if s.opts.Cluster == nil {
			writeError(w, http.StatusServiceUnavailable, "no cluster configured")
			return
		}
		next(w, r, u)
	}
}

func (s *Server) setCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: token, Path: "/",
		MaxAge: int(auth.SessionTTL / time.Second), HttpOnly: true,
		Secure: s.opts.Secure, SameSite: http.SameSiteStrictMode,
	})
}

func (s *Server) clearCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		Secure: s.opts.Secure, SameSite: http.SameSiteStrictMode,
	})
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid request body: trailing data")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// authError maps auth errors to responses. Unknown errors are logged and
// hidden: they may carry server details.
func (s *Server) authError(w http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, auth.ErrSetupDone), errors.Is(err, auth.ErrExists), errors.Is(err, auth.ErrLastOwner):
		code = http.StatusConflict
	case errors.Is(err, auth.ErrSetupRequired):
		code = http.StatusConflict
	case errors.Is(err, auth.ErrBadToken), errors.Is(err, auth.ErrInvalidCode), errors.Is(err, auth.ErrPasskeyRejected):
		code = http.StatusUnauthorized
	case errors.Is(err, auth.ErrTokenLocked), errors.Is(err, auth.ErrForbidden):
		code = http.StatusForbidden
	case errors.Is(err, auth.ErrTooMany):
		code = http.StatusTooManyRequests
	case errors.Is(err, auth.ErrPasskeysOff):
		code = http.StatusServiceUnavailable
	case errors.Is(err, auth.ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, auth.ErrInvalidEmail), errors.Is(err, auth.ErrInvalidRole), errors.Is(err, auth.ErrInvalidSMTP):
		code = http.StatusBadRequest
	case errors.Is(err, auth.ErrMail):
		// Shown in full: only owners (or the setup token holder) trigger
		// emails, and they need the SMTP server's answer to fix settings.
		code = http.StatusBadGateway
	}
	if code == http.StatusInternalServerError {
		s.opts.Logger.Error("request failed", "err", err)
		writeError(w, code, "internal error, see the k8smatic log")
		return
	}
	writeError(w, code, err.Error())
}
