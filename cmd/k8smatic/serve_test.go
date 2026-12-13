package main

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/jgermade/k8smatic/internal/auth"
)

func TestServeBaseURL(t *testing.T) {
	for _, u := range []string{"", "http://example.com", "https://example.com/ui", "ftp://x", "http://127.0.0.1:7988"} {
		var stderr bytes.Buffer
		if code := run(context.Background(), []string{"serve", "--base-url", u}, &bytes.Buffer{}, &stderr); code != 2 {
			t.Errorf("%q: exit %d", u, code)
		}
	}
}

func TestServeSetupFromSecret(t *testing.T) {
	kube := fake.NewClientset()
	started := make(chan string, 1)
	origKube, origStarted, origPoll := inClusterKube, uiStarted, setupPoll
	inClusterKube = func() (kubernetes.Interface, error) { return kube, nil }
	uiStarted = func(addr string) { started <- addr }
	setupPoll = 10 * time.Millisecond
	t.Cleanup(func() { inClusterKube, uiStarted, setupPoll = origKube, origStarted, origPoll })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stdout, stderr := &syncBuffer{}, &syncBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"serve", "--namespace", "k8smatic", "--listen", "127.0.0.1:0",
			"--base-url", "http://localhost:" + tunnelPort, "--cache-dir", t.TempDir()}, stdout, stderr)
	}()
	var addr string
	select {
	case addr = <-started:
	case code := <-done:
		t.Fatalf("exited early with %d: %s", code, stderr.String())
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not start")
	}

	check := func(token string) int {
		req, _ := http.NewRequest("POST", "http://"+addr+"/api/setup/token", strings.NewReader(`{"token":"`+token+`"}`))
		req.Host = "localhost:" + tunnelPort
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://localhost:"+tunnelPort)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}

	// The installer stores the hash of a new token; serve picks it up.
	token := auth.NewSetupTokenValue()
	sec := auth.SetupSecret("k8smatic", setupSecretName, token, time.Now().Add(time.Hour))
	if _, err := kube.CoreV1().Secrets("k8smatic").Create(ctx, sec, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for check(token) != http.StatusNoContent {
		if time.Now().After(deadline) {
			t.Fatal("the setup token from the Secret was not accepted")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Contains(stdout.String()+stderr.String(), token) {
		t.Error("setup token logged")
	}

	// Another Host is refused.
	req, _ := http.NewRequest("GET", "http://"+addr+"/api/state", nil)
	if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("foreign host: %v %v", resp, err)
	}

	cancel()
	if code := <-done; code != 0 {
		t.Errorf("exit %d", code)
	}
}
