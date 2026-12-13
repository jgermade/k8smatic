package auth

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

type sentMail struct {
	To, Subject, Body string
	SMTP              SMTP
}

type fakeMailer struct {
	mu   sync.Mutex
	sent []sentMail
	err  error
}

func (m *fakeMailer) Send(_ context.Context, cfg SMTP, to, subject, body string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.sent = append(m.sent, sentMail{to, subject, body, cfg})
	return nil
}

var codeRE = regexp.MustCompile(`\b\d{6}\b`)

func (m *fakeMailer) lastCode(t *testing.T, to string) string {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.sent) - 1; i >= 0; i-- {
		if m.sent[i].To == to {
			if c := codeRE.FindString(m.sent[i].Body); c != "" {
				return c
			}
		}
	}
	t.Fatalf("no code sent to %s", to)
	return ""
}

type memAudit struct {
	mu     sync.Mutex
	events []Event
}

func (a *memAudit) Record(e Event) { a.mu.Lock(); a.events = append(a.events, e); a.mu.Unlock() }

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }

type env struct {
	svc   *Service
	mail  *fakeMailer
	audit *memAudit
	clock *clock
	path  string
}

var testSMTP = SMTP{Host: "127.0.0.1", Port: 1025, From: "k8smatic <k@example.com>", Security: "none"}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{mail: &fakeMailer{}, audit: &memAudit{}, clock: &clock{time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}}
	e.path = filepath.Join(t.TempDir(), "auth.json")
	e.svc = e.open(t)
	return e
}

func (e *env) open(t *testing.T) *Service {
	t.Helper()
	svc, err := New(context.Background(), FileStore{Path: e.path}, Options{Mailer: e.mail, Audit: e.audit, Now: e.clock.now})
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

// setup completes setup mode and returns the owner's session.
func (e *env) setup(t *testing.T, email string) (string, User) {
	t.Helper()
	ctx := context.Background()
	token, err := e.svc.NewSetupToken()
	if err != nil {
		t.Fatal(err)
	}
	id, err := e.svc.StartSetup(ctx, token, email, testSMTP)
	if err != nil {
		t.Fatal(err)
	}
	sess, u, err := e.svc.ConfirmSetup(ctx, id, e.mail.lastCode(t, strings.ToLower(email)))
	if err != nil {
		t.Fatal(err)
	}
	return sess, u
}

// login signs a user in with an emailed code.
func (e *env) login(t *testing.T, email string) (string, User) {
	t.Helper()
	e.clock.add(time.Minute) // past the per-address interval
	if err := e.svc.RequestCode(context.Background(), email); err != nil {
		t.Fatal(err)
	}
	sess, u, err := e.svc.VerifyCode(context.Background(), email, e.mail.lastCode(t, email))
	if err != nil {
		t.Fatal(err)
	}
	return sess, u
}

func TestSetupFlow(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if !e.svc.SetupRequired() {
		t.Fatal("expected setup mode")
	}
	token, err := e.svc.NewSetupToken()
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.CheckSetupToken("wrong"); !errors.Is(err, ErrBadToken) {
		t.Fatalf("got %v", err)
	}
	if err := e.svc.CheckSetupToken(token); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.StartSetup(ctx, token, "Owner <o@example.com>", testSMTP); !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("display names must be refused, got %v", err)
	}
	id, err := e.svc.StartSetup(ctx, token, "O@Example.com", testSMTP)
	if err != nil {
		t.Fatal(err)
	}
	// Nothing is stored before the code is confirmed.
	if _, err := os.Stat(e.path); !os.IsNotExist(err) {
		t.Fatalf("state written before confirmation: %v", err)
	}
	if _, _, err := e.svc.ConfirmSetup(ctx, id, "000000x"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("got %v", err)
	}
	sess, owner, err := e.svc.ConfirmSetup(ctx, id, e.mail.lastCode(t, "o@example.com"))
	if err != nil {
		t.Fatal(err)
	}
	if owner.Email != "o@example.com" || owner.Role != Owner {
		t.Fatalf("unexpected owner %+v", owner)
	}
	if u, ok := e.svc.Session(sess); !ok || u.ID != owner.ID {
		t.Fatal("session not valid")
	}
	if e.svc.SetupRequired() {
		t.Fatal("still in setup mode")
	}
	if err := e.svc.CheckSetupToken(token); !errors.Is(err, ErrSetupDone) {
		t.Fatalf("token still works: %v", err)
	}
	if _, err := e.svc.NewSetupToken(); !errors.Is(err, ErrSetupDone) {
		t.Fatalf("got %v", err)
	}

	// Persisted with mode 0600, SMTP included, and reloaded.
	fi, err := os.Stat(e.path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	again := e.open(t)
	if again.SetupRequired() || len(again.Users()) != 1 || again.state.SMTP == nil || again.state.SMTP.Host != testSMTP.Host {
		t.Fatalf("reloaded state is wrong: %+v", again.state)
	}
	if string(again.state.Key) != string(e.svc.state.Key) {
		t.Error("key not persisted")
	}
}

func TestSetupTokenRules(t *testing.T) {
	e := newEnv(t)
	token, _ := e.svc.NewSetupToken()
	e.clock.add(SetupTokenTTL + time.Second)
	if err := e.svc.CheckSetupToken(token); !errors.Is(err, ErrBadToken) {
		t.Fatalf("expired token accepted: %v", err)
	}
	token, _ = e.svc.NewSetupToken()
	for range maxTokenFailures {
		_ = e.svc.CheckSetupToken("nope")
	}
	if err := e.svc.CheckSetupToken(token); !errors.Is(err, ErrTokenLocked) {
		t.Fatalf("expected lock, got %v", err)
	}
}

func TestSetupMailFailure(t *testing.T) {
	e := newEnv(t)
	e.mail.err = errors.New("connection refused")
	token, _ := e.svc.NewSetupToken()
	if _, err := e.svc.StartSetup(context.Background(), token, "o@example.com", testSMTP); err == nil {
		t.Fatal("expected an error")
	}
	if _, err := e.svc.StartSetup(context.Background(), token, "o@example.com", SMTP{Host: "h"}); err == nil {
		t.Fatal("invalid SMTP accepted")
	}
}

func TestSetupCodeAttempts(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	token, _ := e.svc.NewSetupToken()
	id, err := e.svc.StartSetup(ctx, token, "o@example.com", testSMTP)
	if err != nil {
		t.Fatal(err)
	}
	code := e.mail.lastCode(t, "o@example.com")
	for range maxCodeAttempts {
		_, _, _ = e.svc.ConfirmSetup(ctx, id, "abcdef")
	}
	if _, _, err := e.svc.ConfirmSetup(ctx, id, code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("code accepted after too many attempts: %v", err)
	}
}

func TestLoginWithCode(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.setup(t, "o@example.com")
	sent := len(e.mail.sent)

	// Unknown users get the same answer and no email.
	e.clock.add(time.Minute)
	if err := e.svc.RequestCode(ctx, "nobody@example.com"); err != nil {
		t.Fatal(err)
	}
	if len(e.mail.sent) != sent {
		t.Fatal("email sent to an unknown address")
	}
	if _, _, err := e.svc.VerifyCode(ctx, "nobody@example.com", "123456"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("got %v", err)
	}

	sess, u := e.login(t, "o@example.com")
	if u.Role != Owner {
		t.Fatal("wrong user")
	}
	if _, ok := e.svc.Session(sess); !ok {
		t.Fatal("session not valid")
	}
	// A code works once.
	code := e.mail.lastCode(t, "o@example.com")
	if _, _, err := e.svc.VerifyCode(ctx, "o@example.com", code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("code reused: %v", err)
	}
	// Expired codes fail.
	e.clock.add(time.Minute)
	_ = e.svc.RequestCode(ctx, "o@example.com")
	code = e.mail.lastCode(t, "o@example.com")
	e.clock.add(CodeTTL + time.Second)
	if _, _, err := e.svc.VerifyCode(ctx, "o@example.com", code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("expired code accepted: %v", err)
	}
	// Logout ends the session.
	e.svc.Logout(sess)
	if _, ok := e.svc.Session(sess); ok {
		t.Fatal("session survived logout")
	}
}

func TestCodeRateLimit(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.setup(t, "o@example.com")
	e.clock.add(time.Minute)
	if err := e.svc.RequestCode(ctx, "o@example.com"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RequestCode(ctx, "o@example.com"); !errors.Is(err, ErrTooMany) {
		t.Fatalf("expected rate limit, got %v", err)
	}
	for range maxCodesPerHour - 1 {
		e.clock.add(time.Minute)
		_ = e.svc.RequestCode(ctx, "o@example.com")
	}
	e.clock.add(time.Minute)
	if err := e.svc.RequestCode(ctx, "o@example.com"); !errors.Is(err, ErrTooMany) {
		t.Fatalf("expected hourly limit, got %v", err)
	}
	e.clock.add(time.Hour)
	if err := e.svc.RequestCode(ctx, "o@example.com"); err != nil {
		t.Fatalf("limit did not reset: %v", err)
	}
}

func TestSessionExpiry(t *testing.T) {
	e := newEnv(t)
	sess, _ := e.setup(t, "o@example.com")
	e.clock.add(SessionIdleTimeout + time.Second)
	if _, ok := e.svc.Session(sess); ok {
		t.Fatal("idle session still valid")
	}
	sess, _ = e.login(t, "o@example.com")
	// Kept active every hour, it still ends after SessionTTL.
	for range int(SessionTTL/time.Hour) - 1 {
		e.clock.add(time.Hour)
		if _, ok := e.svc.Session(sess); !ok {
			t.Fatal("active session ended early")
		}
	}
	e.clock.add(time.Hour + time.Second)
	if _, ok := e.svc.Session(sess); ok {
		t.Fatal("session outlived its maximum lifetime")
	}
}

func TestPeekDoesNotRefresh(t *testing.T) {
	e := newEnv(t)
	sess, _ := e.setup(t, "o@example.com")
	// Peeking all along does not keep an idle session alive.
	for range 3 {
		e.clock.add(SessionIdleTimeout / 3)
		if _, ok := e.svc.Peek(sess); !ok {
			t.Fatal("session ended early")
		}
	}
	e.clock.add(time.Second)
	if _, ok := e.svc.Peek(sess); ok {
		t.Fatal("idle session still valid through Peek")
	}
	if _, ok := e.svc.Peek("nope"); ok {
		t.Fatal("unknown token accepted")
	}
}

func TestUserManagement(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, owner := e.setup(t, "o@example.com")

	admin, err := e.svc.Invite(ctx, owner, "A@example.com", Admin)
	if err != nil {
		t.Fatal(err)
	}
	if admin.Email != "a@example.com" || !strings.Contains(e.mail.sent[len(e.mail.sent)-1].Body, "o@example.com invited you") {
		t.Fatalf("unexpected invite %+v", admin)
	}
	if _, err := e.svc.Invite(ctx, owner, "a@example.com", Owner); !errors.Is(err, ErrExists) {
		t.Fatalf("got %v", err)
	}
	if _, err := e.svc.Invite(ctx, owner, "b@example.com", "root"); err == nil {
		t.Fatal("unknown role accepted")
	}

	// Admins manage no users.
	if _, err := e.svc.Invite(ctx, admin, "c@example.com", Admin); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin invited: %v", err)
	}
	if _, err := e.svc.SetRole(ctx, admin, owner.ID, Admin); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin demoted an owner: %v", err)
	}
	if err := e.svc.Remove(ctx, admin, owner.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin removed an owner: %v", err)
	}

	// The last owner stays.
	if _, err := e.svc.SetRole(ctx, owner, owner.ID, Admin); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("last owner demoted: %v", err)
	}
	if err := e.svc.Remove(ctx, owner, owner.ID); !errors.Is(err, ErrLastOwner) {
		t.Fatalf("last owner removed: %v", err)
	}

	// Promote the admin; now the first owner can step down.
	if _, err := e.svc.SetRole(ctx, owner, admin.ID, Owner); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.SetRole(ctx, owner, owner.ID, Admin); err != nil {
		t.Fatal(err)
	}
	// The stale copy of the former owner no longer grants anything.
	if _, err := e.svc.Invite(ctx, owner, "d@example.com", Admin); !errors.Is(err, ErrForbidden) {
		t.Fatalf("stale role used: %v", err)
	}

	// Removing a user ends their sessions.
	sess, _ := e.login(t, "o@example.com")
	newOwner, _ := e.svc.userByIDLocked(admin.ID)
	if err := e.svc.Remove(ctx, newOwner, owner.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.svc.Session(sess); ok {
		t.Fatal("session of a removed user still valid")
	}
	if err := e.svc.Remove(ctx, newOwner, owner.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if got := e.open(t).Users(); len(got) != 1 || got[0].Email != "a@example.com" {
		t.Fatalf("persisted users: %+v", got)
	}

	actions := map[string]bool{}
	for _, ev := range e.audit.events {
		actions[ev.Action] = true
	}
	for _, a := range []string{"setup.completed", "user.invited", "user.role_changed", "user.removed", "login.code"} {
		if !actions[a] {
			t.Errorf("audit lacks %s", a)
		}
	}
}

func TestAuditNeverHoldsCodes(t *testing.T) {
	e := newEnv(t)
	e.setup(t, "o@example.com")
	e.login(t, "o@example.com")
	for _, m := range e.mail.sent {
		code := codeRE.FindString(m.Body)
		for _, ev := range e.audit.events {
			if code != "" && strings.Contains(ev.Detail+ev.Target+ev.Actor, code) {
				t.Fatalf("audit event %+v contains a code", ev)
			}
		}
	}
}

func TestFileAuditor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "audit.jsonl")
	a := &FileAuditor{Path: path}
	a.Record(Event{Action: "one"})
	a.Record(Event{Action: "two", Actor: "o@example.com"})
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[1], `"actor":"o@example.com"`) {
		t.Fatalf("unexpected log:\n%s", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
}

func TestFileStoreVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (FileStore{Path: path}).Load(context.Background()); err == nil {
		t.Fatal("unknown version accepted")
	}
}

func TestNormalizeEmail(t *testing.T) {
	for in, want := range map[string]string{" A@Example.COM ": "a@example.com", "x.y+z@ex.io": "x.y+z@ex.io"} {
		if got, err := NormalizeEmail(in); err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "nope", "A <a@example.com>", "a@example.com\r\nBcc: x@y.z", "<a@example.com>"} {
		if _, err := NormalizeEmail(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}
