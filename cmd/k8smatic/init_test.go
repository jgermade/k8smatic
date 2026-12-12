package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/remote"
)

const k3sKubeconfig = "apiVersion: v1\nclusters:\n- cluster:\n    certificate-authority-data: Q0E=\n" +
	"    server: https://127.0.0.1:6443\n  name: default\ncontexts:\n- context:\n    cluster: default\n" +
	"    user: default\n  name: default\ncurrent-context: default\nkind: Config\npreferences: {}\n" +
	"users:\n- name: default\n  user:\n    client-key-data: S0VZ\n"

// initHost is a minimal fake host for the init command.
type initHost struct {
	facts    string
	commands []string
}

func (h *initHost) Run(ctx context.Context, cmd string) (remote.Result, error) {
	return h.RunInput(ctx, cmd, nil)
}

func (h *initHost) RunInput(_ context.Context, cmd string, _ []byte) (remote.Result, error) {
	h.commands = append(h.commands, cmd)
	switch {
	case cmd == "sh -s":
		return remote.Result{Stdout: h.facts}, nil
	case strings.Contains(cmd, "--k8smatic--"):
		return remote.Result{Stdout: strings.Repeat("--k8smatic--\n", 5)}, nil
	case strings.Contains(cmd, "/readyz"):
		return remote.Result{Stdout: "ok"}, nil
	case strings.Contains(cmd, "cat /etc/rancher/k3s/k3s.yaml"):
		return remote.Result{Stdout: k3sKubeconfig}, nil
	}
	return remote.Result{}, nil
}
func (h *initHost) Close() error { return nil }

func setupInit(t *testing.T, facts, input string) (*initHost, string) {
	t.Helper()
	h := &initHost{facts: facts}
	origDial, origStdin, origDir := dial, stdin, configDir
	dir := t.TempDir()
	dial = func(context.Context, remote.SSHConfig) (runner, error) { return h, nil }
	stdin = strings.NewReader(input)
	configDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { dial, stdin, configDir = origDial, origStdin, origDir })
	return h, dir
}

func initCmd(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"init"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestInitCommand(t *testing.T) {
	_, dir := setupInit(t, readyHost, "")
	code, out, errOut := initCmd("root@203.0.113.7")
	if code != 0 {
		t.Fatalf("code = %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	path := filepath.Join(dir, "203-0-113-7", "kubeconfig")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "server: https://203.0.113.7:6443\n") || !strings.Contains(string(data), "current-context: 203-0-113-7\n") {
		t.Errorf("kubeconfig = %s", data)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Errorf("kubeconfig mode = %v", info.Mode().Perm())
	}
	if !strings.Contains(out, "export KUBECONFIG="+path) {
		t.Errorf("stdout = %s", out)
	}

	// Re-running for the same host and name is allowed.
	if code, _, errOut := initCmd("--name", "203-0-113-7", "203.0.113.7"); code != 0 {
		t.Fatalf("re-run: code = %d, %s", code, errOut)
	}
	// The same name for another host is refused before connecting.
	if code, _, errOut := initCmd("--name", "203-0-113-7", "198.51.100.1"); code != 1 || !strings.Contains(errOut, "another server") {
		t.Fatalf("name reuse: code = %d, %s", code, errOut)
	}
}

func TestInitCommandFirewallPrompt(t *testing.T) {
	facts := readyHost + "ufw=active\n"

	h, _ := setupInit(t, facts, "n\n")
	if code, out, _ := initCmd("vps"); code != 1 || !strings.Contains(out, "[y/N]") {
		t.Fatalf("declined: code = %d, out = %s", code, out)
	}
	for _, c := range h.commands {
		if strings.Contains(c, "ufw allow") {
			t.Fatal("ufw changed after declining")
		}
	}

	setupInit(t, facts, "yes\n")
	if code, _, errOut := initCmd("vps"); code != 0 {
		t.Fatalf("accepted: code = %d, %s", code, errOut)
	}

	h, _ = setupInit(t, facts, "")
	if code, out, errOut := initCmd("--yes", "vps"); code != 0 || !strings.Contains(out, "(--yes)") {
		t.Fatalf("--yes: code = %d, %s %s", code, out, errOut)
	}
}

func TestInitCommandPreflightFailure(t *testing.T) {
	setupInit(t, strings.Replace(readyHost, "init=systemd", "init=unknown", 1), "")
	code, out, errOut := initCmd("vps")
	if code != 1 || !strings.Contains(out, "FAIL  init") || !strings.Contains(errOut, "not ready") {
		t.Fatalf("code = %d\n%s\n%s", code, out, errOut)
	}
}

func TestInitCommandUsage(t *testing.T) {
	setupInit(t, readyHost, "")
	for _, args := range [][]string{{}, {"a", "b"}, {"--name", "Bad_Name", "vps"}} {
		if code, _, _ := initCmd(args...); code != 2 {
			t.Errorf("%v: code = %d", args, code)
		}
	}
}

func TestClusterName(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.7":     "203-0-113-7",
		"VPS.Example.com": "vps-example-com",
		"2001:db8::1":     "2001-db8--1",
	} {
		if got := clusterName(in); got != want {
			t.Errorf("clusterName(%q) = %q, want %q", in, got, want)
		}
	}
}
