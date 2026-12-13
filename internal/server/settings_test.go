package server

import (
	"strings"
	"testing"
	"time"

	"github.com/jgermade/k8smatic/internal/auth"
)

func TestSMTPSettingsAPI(t *testing.T) {
	h := newHarness(t)
	ownerC := h.client()
	h.setup(ownerC, "o@example.com")

	var v auth.SMTPView
	if code := ownerC.do("GET", "/api/settings/smtp", nil, &v); code != 200 || v.Host == "" || v.HasPassword {
		t.Fatalf("get: %d %+v", code, v)
	}
	var raw map[string]any
	ownerC.do("GET", "/api/settings/smtp", nil, &raw)
	if _, ok := raw["password"]; ok {
		t.Fatal("the password field is in the answer")
	}

	// Admins cannot read or change it.
	if code := ownerC.do("POST", "/api/users", map[string]string{"email": "a@example.com", "role": "admin"}, nil); code != 201 {
		t.Fatalf("invite: %d", code)
	}
	adminC := h.client()
	adminC.do("POST", "/api/login/code", map[string]string{"email": "a@example.com"}, nil)
	if code := adminC.do("POST", "/api/login/verify", map[string]string{"email": "a@example.com", "code": h.mail.code(t, "a@example.com")}, nil); code != 200 {
		t.Fatalf("admin sign-in: %d", code)
	}
	if code := adminC.do("GET", "/api/settings/smtp", nil, nil); code != 403 {
		t.Fatalf("admin read: %d", code)
	}
	if code := adminC.do("POST", "/api/settings/smtp", map[string]any{"host": "x", "port": 25, "from": "k@example.com"}, nil); code != 403 {
		t.Fatalf("admin change: %d", code)
	}
	if code := h.client().do("GET", "/api/settings/smtp", nil, nil); code != 401 {
		t.Fatalf("anonymous read: %d", code)
	}

	next := map[string]any{"host": "127.0.0.1", "port": 2525, "from": "k8smatic <k@example.com>", "security": "none"}
	if code := ownerC.do("POST", "/api/settings/smtp", map[string]any{"host": "", "port": 0}, nil); code != 400 {
		t.Fatalf("invalid: %d", code)
	}
	if code := ownerC.do("POST", "/api/settings/smtp", map[string]any{"host": "h", "port": 25, "from": "k@example.com", "nope": 1}, nil); code != 400 {
		t.Fatalf("unknown field: %d", code)
	}
	// Right after the setup code: settings codes have their own budget.
	var sent map[string]string
	if code := ownerC.do("POST", "/api/settings/smtp", next, &sent); code != 202 || sent["sentTo"] != "o@example.com" {
		t.Fatalf("start: %d %v", code, sent)
	}
	if code := ownerC.do("POST", "/api/settings/smtp", next, nil); code != 429 {
		t.Fatalf("a second code at once: %d", code)
	}
	h.later(time.Minute)
	if code := ownerC.do("POST", "/api/settings/smtp", next, nil); code != 202 {
		t.Fatalf("start again: %d", code)
	}
	if code := ownerC.do("POST", "/api/settings/smtp/confirm", map[string]string{"code": "000000"}, nil); code != 401 {
		t.Fatalf("wrong code: %d", code)
	}
	if code := ownerC.do("POST", "/api/settings/smtp/confirm", map[string]string{"code": h.mail.code(t, "o@example.com")}, &v); code != 200 || v.Port != 2525 {
		t.Fatalf("confirm: %d %+v", code, v)
	}
	if ev := h.audit.find("settings.smtp"); len(ev) != 1 || ev[0].Actor != "o@example.com" || !strings.HasSuffix(ev[0].Target, ":2525") {
		t.Fatalf("audit = %+v", ev)
	}
}

func TestSetupSMTPSuggestion(t *testing.T) {
	h := newHarness(t)
	suggested := &SetupSMTP{Host: "127.0.0.1", Port: 1025, Security: "none"}
	h.srv.Config.Handler = New(Options{Auth: h.svc, Cluster: h.cluster, SetupSMTP: suggested})
	c := h.client()
	var st struct {
		SetupRequired bool       `json:"setupRequired"`
		SetupSMTP     *SetupSMTP `json:"setupSmtp"`
	}
	if code := c.do("GET", "/api/state", nil, &st); code != 200 || !st.SetupRequired || st.SetupSMTP == nil || *st.SetupSMTP != *suggested {
		t.Fatalf("during setup: %d %+v", code, st)
	}
	h.setup(c, "o@example.com")
	st.SetupSMTP = nil
	if code := h.client().do("GET", "/api/state", nil, &st); code != 200 || st.SetupRequired || st.SetupSMTP != nil {
		t.Fatalf("after setup: %d %+v", code, st)
	}
}
