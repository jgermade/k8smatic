package auth

import (
	"context"
	"strings"
	"testing"
)

func TestSMTPValidate(t *testing.T) {
	ok := SMTP{Host: "smtp.example.com", Port: 587, From: "k8smatic <k@example.com>"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := map[string]SMTP{
		"host":     {Port: 587, From: "k@example.com"},
		"port":     {Host: "h", Port: 0, From: "k@example.com"},
		"from":     {Host: "h", Port: 25, From: "nope"},
		"security": {Host: "h", Port: 25, From: "k@example.com", Security: "ssl"},
		"password": {Host: "smtp.example.com", Port: 25, From: "k@example.com", Security: "none", Username: "u"},
	}
	for name, c := range cases {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	local := SMTP{Host: "127.0.0.1", Port: 1025, From: "k@example.com", Security: "none", Username: "u"}
	if err := local.Validate(); err != nil {
		t.Errorf("local plain auth should be allowed: %v", err)
	}
}

func TestSendPlain(t *testing.T) {
	srv := newFakeSMTP(t, nil)
	cfg := SMTP{Host: "127.0.0.1", Port: srv.port(), From: "k8smatic <k@example.com>", Security: "none"}
	if err := (SMTPMailer{}).Send(context.Background(), cfg, "a@example.com", "Código", "line1\nline2\n"); err != nil {
		t.Fatal(err)
	}
	msgs := srv.messages()
	if len(msgs) != 1 {
		t.Fatalf("got %d messages", len(msgs))
	}
	m := msgs[0]
	if m.From != "k@example.com" || m.To != "a@example.com" || m.TLS {
		t.Errorf("unexpected envelope %+v", m)
	}
	for _, want := range []string{"Subject: =?utf-8?q?C=C3=B3digo?=", "line1\r\nline2\r\n", "Content-Type: text/plain; charset=utf-8"} {
		if !strings.Contains(m.Data, want) {
			t.Errorf("message lacks %q:\n%s", want, m.Data)
		}
	}
}

func TestSendStartTLSWithAuth(t *testing.T) {
	conf, pool := selfSigned(t, "127.0.0.1")
	srv := newFakeSMTP(t, func(s *fakeSMTP) { s.tls, s.user, s.pass = conf, "user", "secret" })
	cfg := SMTP{Host: "127.0.0.1", Port: srv.port(), From: "k@example.com", Username: "user", Password: "secret"}
	if err := (SMTPMailer{RootCAs: pool}).Send(context.Background(), cfg, "a@example.com", "s", "b"); err != nil {
		t.Fatal(err)
	}
	m := srv.messages()[0]
	if !m.TLS || m.Auth != "user" {
		t.Errorf("expected TLS and auth, got %+v", m)
	}

	// Untrusted certificate.
	if err := (SMTPMailer{}).Send(context.Background(), cfg, "a@example.com", "s", "b"); err == nil {
		t.Error("expected a certificate error")
	}
	// Wrong password.
	cfg.Password = "wrong"
	if err := (SMTPMailer{RootCAs: pool}).Send(context.Background(), cfg, "a@example.com", "s", "b"); err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Errorf("expected an authentication error, got %v", err)
	}
}

func TestSendRequiresStartTLS(t *testing.T) {
	srv := newFakeSMTP(t, nil)
	cfg := SMTP{Host: "127.0.0.1", Port: srv.port(), From: "k@example.com", Security: "starttls"}
	err := (SMTPMailer{}).Send(context.Background(), cfg, "a@example.com", "s", "b")
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected a STARTTLS error, got %v", err)
	}
	if len(srv.messages()) != 0 {
		t.Error("message sent without TLS")
	}
}

func TestSendImplicitTLS(t *testing.T) {
	conf, pool := selfSigned(t, "127.0.0.1")
	srv := newFakeSMTP(t, func(s *fakeSMTP) { s.tls, s.implicit = conf, true })
	cfg := SMTP{Host: "127.0.0.1", Port: srv.port(), From: "k@example.com", Security: "tls"}
	if err := (SMTPMailer{RootCAs: pool}).Send(context.Background(), cfg, "a@example.com", "s", "b"); err != nil {
		t.Fatal(err)
	}
	if !srv.messages()[0].TLS {
		t.Error("expected TLS")
	}
}
