package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSMTPChange(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, owner := e.setup(t, "o@example.com")
	admin, err := e.svc.Invite(ctx, owner, "a@example.com", Admin)
	if err != nil {
		t.Fatal(err)
	}

	v, err := e.svc.SMTPSettings(owner)
	if err != nil || v.Host != testSMTP.Host || v.HasPassword {
		t.Fatalf("settings = %+v, %v", v, err)
	}
	if _, err := e.svc.SMTPSettings(admin); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin read the settings: %v", err)
	}
	next := SMTP{Host: "smtp.example.com", Port: 587, Username: "u", Password: "pw1", From: "k8smatic <k@example.com>"}
	if err := e.svc.StartSMTPChange(ctx, admin, next); !errors.Is(err, ErrForbidden) {
		t.Fatalf("admin changed the settings: %v", err)
	}
	if err := e.svc.StartSMTPChange(ctx, owner, SMTP{Host: "x", Port: 0}); !errors.Is(err, ErrInvalidSMTP) {
		t.Fatalf("invalid settings: %v", err)
	}

	// The code goes through the new server, to the owner making the change;
	// nothing changes until it is confirmed.
	e.clock.add(time.Minute)
	if err := e.svc.StartSMTPChange(ctx, owner, next); err != nil {
		t.Fatal(err)
	}
	last := e.mail.sent[len(e.mail.sent)-1]
	if last.To != "o@example.com" || last.SMTP.Host != "smtp.example.com" || last.SMTP.Security != "starttls" {
		t.Fatalf("code mail = %+v", last)
	}
	if v, _ := e.svc.SMTPSettings(owner); v.Host != testSMTP.Host {
		t.Fatal("saved before the code was confirmed")
	}
	if _, err := e.svc.ConfirmSMTPChange(ctx, owner, "000000"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("wrong code: %v", err)
	}
	v, err = e.svc.ConfirmSMTPChange(ctx, owner, e.mail.lastCode(t, "o@example.com"))
	if err != nil || v.Host != "smtp.example.com" || !v.HasPassword {
		t.Fatalf("confirm = %+v, %v", v, err)
	}
	if _, err := e.svc.ConfirmSMTPChange(ctx, owner, e.mail.lastCode(t, "o@example.com")); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("code reused: %v", err)
	}
	// Persisted, and sign-in codes use it.
	reopened := e.open(t)
	if v, _ := reopened.SMTPSettings(owner); v.Host != "smtp.example.com" {
		t.Fatalf("not persisted: %+v", v)
	}
	e.login(t, "a@example.com")
	if got := e.mail.sent[len(e.mail.sent)-1].SMTP; got.Password != "pw1" || got.Host != "smtp.example.com" {
		t.Fatalf("sign-in mail went through %+v", got)
	}

	// An empty password keeps the stored one for the same host and user...
	e.clock.add(time.Minute)
	same := next
	same.Password, same.Port = "", 2525
	if err := e.svc.StartSMTPChange(ctx, owner, same); err != nil {
		t.Fatal(err)
	}
	if got := e.mail.sent[len(e.mail.sent)-1].SMTP; got.Password != "pw1" || got.Port != 2525 {
		t.Fatalf("password not kept: %+v", got)
	}
	// ...but is never sent to another host.
	e.clock.add(time.Minute)
	other := same
	other.Host = "evil.example.com"
	n := len(e.mail.sent)
	if err := e.svc.StartSMTPChange(ctx, owner, other); !errors.Is(err, ErrInvalidSMTP) || !strings.Contains(err.Error(), "password again") {
		t.Fatalf("stored password reused for another host: %v", err)
	}
	if len(e.mail.sent) != n {
		t.Fatal("an email was sent")
	}

	for _, ev := range e.audit.events {
		if strings.Contains(ev.Detail+ev.Target, "pw1") {
			t.Fatalf("audit holds the password: %+v", ev)
		}
	}
}

func TestSMTPChangeMailFailureKeepsSettings(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	_, owner := e.setup(t, "o@example.com")
	e.mail.err = errors.New("535 authentication failed")
	e.clock.add(time.Minute)
	err := e.svc.StartSMTPChange(ctx, owner, SMTP{Host: "smtp.example.com", Port: 587, From: "k@example.com"})
	if !errors.Is(err, ErrMail) || !strings.Contains(err.Error(), "535") {
		t.Fatalf("got %v", err)
	}
	if _, err := e.svc.ConfirmSMTPChange(ctx, owner, "123456"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a failed change is pending: %v", err)
	}
	if v, _ := e.svc.SMTPSettings(owner); v.Host != testSMTP.Host {
		t.Fatalf("settings changed: %+v", v)
	}
}
