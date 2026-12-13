package auth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func TestSecretStore(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientset()
	s := &SecretStore{Client: c, Namespace: "k8smatic", Name: "k8smatic-auth"}

	st, err := s.Load(ctx)
	if err != nil || len(st.Users) != 0 {
		t.Fatalf("empty: %+v %v", st, err)
	}
	st.Users = []User{{ID: "u1", Email: "a@example.com", Role: Owner}}
	st.Key = []byte("k")
	if err := s.Save(ctx, st); err != nil {
		t.Fatal(err)
	}
	st.SMTP = &SMTP{Host: "smtp.example.com"}
	if err := s.Save(ctx, st); err != nil {
		t.Fatalf("second save: %v", err)
	}

	other := &SecretStore{Client: c, Namespace: "k8smatic", Name: "k8smatic-auth"}
	got, err := other.Load(ctx)
	if err != nil || len(got.Users) != 1 || got.SMTP == nil || got.SMTP.Host != "smtp.example.com" {
		t.Fatalf("reload: %+v %v", got, err)
	}
	sec, _ := c.CoreV1().Secrets("k8smatic").Get(ctx, "k8smatic-auth", metav1.GetOptions{})
	if sec.Labels["app.kubernetes.io/managed-by"] != "k8smatic" {
		t.Errorf("labels = %v", sec.Labels)
	}

	// A store that never loaded must not overwrite an existing Secret.
	stale := &SecretStore{Client: c, Namespace: "k8smatic", Name: "k8smatic-auth"}
	if err := stale.Save(ctx, State{}); !errors.Is(err, ErrConflict) {
		t.Errorf("blind create: %v", err)
	}
}

func TestSetupSecret(t *testing.T) {
	ctx := context.Background()
	c := fake.NewClientset()
	if _, _, ok, err := ReadSetupSecret(ctx, c, "k8smatic", "k8smatic-setup"); ok || err != nil {
		t.Fatalf("none: %v %v", ok, err)
	}
	token := NewSetupTokenValue()
	exp := time.Now().Add(time.Hour).Truncate(time.Second)
	if _, err := c.CoreV1().Secrets("k8smatic").Create(ctx, SetupSecret("k8smatic", "k8smatic-setup", token, exp), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	hash, expires, ok, err := ReadSetupSecret(ctx, c, "k8smatic", "k8smatic-setup")
	if !ok || err != nil || !expires.Equal(exp) {
		t.Fatalf("read: %v %v %v", ok, err, expires)
	}
	sec, _ := c.CoreV1().Secrets("k8smatic").Get(ctx, "k8smatic-setup", metav1.GetOptions{})
	if bytes.Contains(sec.Data[SetupSecretHashKey], []byte(token)) {
		t.Error("the Secret must hold only the hash")
	}

	svc, err := New(ctx, &SecretStore{Client: c, Namespace: "k8smatic", Name: "k8smatic-auth"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.CheckSetupToken(token); !errors.Is(err, ErrBadToken) {
		t.Fatalf("before UseSetupToken: %v", err)
	}
	svc.UseSetupToken(hash, expires)
	if err := svc.CheckSetupToken(token); err != nil {
		t.Fatalf("after UseSetupToken: %v", err)
	}
}

func TestWriterAuditor(t *testing.T) {
	var b bytes.Buffer
	(&WriterAuditor{W: &b}).Record(Event{Action: "login", Actor: "a@example.com"})
	if !strings.HasPrefix(b.String(), `{"audit":{`) || !strings.Contains(b.String(), `"action":"login"`) {
		t.Errorf("line = %s", b.String())
	}
}
