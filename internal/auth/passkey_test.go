package auth

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/jgermade/k8smatic/internal/auth/passkeytest"
)

const testBase = "http://localhost:7979"

func newPasskeyEnv(t *testing.T) *env {
	t.Helper()
	e := &env{mail: &fakeMailer{}, audit: &memAudit{}, clock: &clock{time.Now()}}
	e.path = filepath.Join(t.TempDir(), "auth.json")
	svc, err := New(context.Background(), FileStore{Path: e.path}, Options{Mailer: e.mail, Audit: e.audit, Now: e.clock.now, BaseURL: testBase})
	if err != nil {
		t.Fatal(err)
	}
	e.svc = svc
	return e
}

func register(t *testing.T, e *env, a *passkeytest.Authenticator, u User, name string) Credential {
	t.Helper()
	opts, id, err := e.svc.BeginPasskeyRegistration(u)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(opts)
	resp, err := a.Create(raw)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.svc.FinishPasskeyRegistration(context.Background(), u, id, name, resp)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func passkeyLogin(t *testing.T, e *env, a *passkeytest.Authenticator) (string, User, error) {
	t.Helper()
	opts, id, err := e.svc.BeginPasskeyLogin()
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(opts)
	resp, err := a.Get(raw)
	if err != nil {
		t.Fatal(err)
	}
	return e.svc.FinishPasskeyLogin(context.Background(), id, resp)
}

func TestPasskeyRegisterAndLogin(t *testing.T) {
	e := newPasskeyEnv(t)
	_, owner := e.setup(t, "o@example.com")
	a := &passkeytest.Authenticator{Origin: testBase}

	c := register(t, e, a, owner, " Laptop ")
	if c.Name != "Laptop" || len(c.ID) == 0 {
		t.Fatalf("credential %+v", c)
	}
	// The same authenticator cannot register twice (excludeCredentials).
	opts, _, _ := e.svc.BeginPasskeyRegistration(owner)
	raw, _ := json.Marshal(opts)
	if _, err := a.Create(raw); err == nil {
		t.Fatal("existing passkey not excluded")
	}

	sess, u, err := passkeyLogin(t, e, a)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != owner.ID {
		t.Fatal("wrong user")
	}
	if _, ok := e.svc.Session(sess); !ok {
		t.Fatal("no session")
	}
	if u.Credentials[0].LastUsed.IsZero() {
		t.Error("last use not recorded")
	}
	// Persisted, and usable after a restart.
	e.svc = e.open(t)
	e.svc.wa, _ = newWebAuthn(testBase)
	if _, _, err := passkeyLogin(t, e, a); err != nil {
		t.Fatalf("after reload: %v", err)
	}
}

func TestPasskeyRejections(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	_, owner := e.setup(t, "o@example.com")
	a := &passkeytest.Authenticator{Origin: testBase}
	register(t, e, a, owner, "key")

	// Wrong origin (phishing site relaying the challenge).
	evil := &passkeytest.Authenticator{Origin: "http://localhost:6666"}
	opts, id, _ := e.svc.BeginPasskeyRegistration(owner)
	raw, _ := json.Marshal(opts)
	resp, _ := evil.Create(raw)
	if _, err := e.svc.FinishPasskeyRegistration(ctx, owner, id, "x", resp); !errors.Is(err, ErrPasskeyRejected) {
		t.Fatalf("wrong origin accepted: %v", err)
	}

	// A challenge works once.
	lopts, lid, _ := e.svc.BeginPasskeyLogin()
	raw, _ = json.Marshal(lopts)
	resp, _ = a.Get(raw)
	if _, _, err := e.svc.FinishPasskeyLogin(ctx, lid, resp); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.svc.FinishPasskeyLogin(ctx, lid, resp); !errors.Is(err, ErrPasskeyRejected) {
		t.Fatalf("replay accepted: %v", err)
	}

	// Expired ceremony.
	lopts, lid, _ = e.svc.BeginPasskeyLogin()
	raw, _ = json.Marshal(lopts)
	resp, _ = a.Get(raw)
	e.clock.add(ceremonyTTL + time.Second)
	if _, _, err := e.svc.FinishPasskeyLogin(ctx, lid, resp); !errors.Is(err, ErrPasskeyRejected) {
		t.Fatalf("expired ceremony accepted: %v", err)
	}

	// A cloned authenticator (counter going backwards) is refused.
	a.RollBack()
	if _, _, err := passkeyLogin(t, e, a); !errors.Is(err, ErrPasskeyRejected) {
		t.Fatalf("clone accepted: %v", err)
	}

	// A registration ceremony cannot be finished by another user.
	admin, err := e.svc.Invite(ctx, owner, "a@example.com", Admin)
	if err != nil {
		t.Fatal(err)
	}
	opts, id, _ = e.svc.BeginPasskeyRegistration(owner)
	raw, _ = json.Marshal(opts)
	resp, _ = (&passkeytest.Authenticator{Origin: testBase}).Create(raw)
	if _, err := e.svc.FinishPasskeyRegistration(ctx, admin, id, "x", resp); !errors.Is(err, ErrPasskeyRejected) {
		t.Fatalf("ceremony hijacked: %v", err)
	}

	// Removed users cannot sign in with their passkeys.
	b := &passkeytest.Authenticator{Origin: testBase}
	register(t, e, b, admin, "admin key")
	if err := e.svc.Remove(ctx, owner, admin.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := passkeyLogin(t, e, b); !errors.Is(err, ErrPasskeyRejected) {
		t.Fatalf("removed user signed in: %v", err)
	}
}

func TestRemovePasskey(t *testing.T) {
	e := newPasskeyEnv(t)
	ctx := context.Background()
	_, owner := e.setup(t, "o@example.com")
	admin, _ := e.svc.Invite(ctx, owner, "a@example.com", Admin)
	oc := register(t, e, &passkeytest.Authenticator{Origin: testBase}, owner, "o")
	ac := register(t, e, &passkeytest.Authenticator{Origin: testBase}, admin, "a")

	if err := e.svc.RemovePasskey(ctx, admin, owner.ID, oc.ID); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin removed an owner's passkey: %v", err)
	}
	if err := e.svc.RemovePasskey(ctx, owner, admin.ID, ac.ID); err != nil {
		t.Fatalf("owner could not remove a lost passkey: %v", err)
	}
	if err := e.svc.RemovePasskey(ctx, owner, owner.ID, oc.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RemovePasskey(ctx, owner, owner.ID, oc.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestPasskeysOffWithoutOrigin(t *testing.T) {
	e := newEnv(t)
	_, owner := e.setup(t, "o@example.com")
	if _, _, err := e.svc.BeginPasskeyRegistration(owner); !errors.Is(err, ErrPasskeysOff) {
		t.Fatalf("got %v", err)
	}
}

func TestCeremonyLimit(t *testing.T) {
	e := newPasskeyEnv(t)
	e.setup(t, "o@example.com")
	for range maxCeremonies {
		if _, _, err := e.svc.BeginPasskeyLogin(); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.svc.BeginPasskeyLogin(); !errors.Is(err, ErrTooMany) {
		t.Fatalf("no limit: %v", err)
	}
	e.clock.add(ceremonyTTL + time.Second)
	if _, _, err := e.svc.BeginPasskeyLogin(); err != nil {
		t.Fatalf("expired ceremonies not purged: %v", err)
	}
}
