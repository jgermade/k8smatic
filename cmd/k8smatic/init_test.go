package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/k3s"
	"github.com/jgermade/k8smatic/internal/remote"
)

const k3sKubeconfig = "apiVersion: v1\nclusters:\n- cluster:\n    certificate-authority-data: Q0E=\n" +
	"    server: https://127.0.0.1:6443\n  name: default\ncontexts:\n- context:\n    cluster: default\n" +
	"    user: default\n  name: default\ncurrent-context: default\nkind: Config\npreferences: {}\n" +
	"users:\n- name: default\n  user:\n    client-key-data: S0VZ\n"

// initHost is a minimal fake host for the init command.
type initHost struct {
	facts    string
	state    string // output of the k3s state script; empty means no k3s
	commands []string
	inputs   []string
}

func (h *initHost) Run(ctx context.Context, cmd string) (remote.Result, error) {
	return h.RunInput(ctx, cmd, nil)
}

func (h *initHost) RunInput(_ context.Context, cmd string, input []byte) (remote.Result, error) {
	h.commands = append(h.commands, cmd)
	h.inputs = append(h.inputs, string(input))
	switch {
	case cmd == "sh -s":
		return remote.Result{Stdout: h.facts}, nil
	case strings.Contains(cmd, "--k8smatic--"):
		if h.state != "" {
			return remote.Result{Stdout: h.state}, nil
		}
		return remote.Result{Stdout: strings.Repeat("--k8smatic--\n", 5)}, nil
	case strings.Contains(cmd, "/readyz"):
		return remote.Result{Stdout: "ok"}, nil
	case strings.Contains(cmd, "cat ") && strings.Contains(cmd, "/etc/rancher/k3s/k3s.yaml"):
		return remote.Result{Stdout: k3sKubeconfig}, nil
	}
	return remote.Result{}, nil
}
func (h *initHost) Close() error { return nil }

var lastDial remote.SSHConfig

func setupInit(t *testing.T, facts, input string) (*initHost, string) {
	t.Helper()
	h := &initHost{facts: facts}
	origDial, origLocal, origStdin, origDir := dial, localRunner, stdin, configDir
	dir := t.TempDir()
	dial = func(_ context.Context, cfg remote.SSHConfig) (runner, error) { lastDial = cfg; return h, nil }
	localRunner = func() runner { lastDial = remote.SSHConfig{}; return h }
	stdin = strings.NewReader(input)
	configDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { dial, localRunner, stdin, configDir = origDial, origLocal, origStdin, origDir })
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

func TestInitCommandForeignK3s(t *testing.T) {
	// k3s installed by its upstream script at a pinned version, no marker.
	r, _ := k3s.Lookup(k3s.DefaultVersion)
	sep := "--k8smatic--\n"
	foreign := r.SHA256["aarch64"] + "\n" + sep + "cluster-cidr: 10.50.0.0/16\n" + sep + sep +
		"ExecStart=/usr/local/bin/k3s server --disable servicelb\n" + sep + "active\n" + sep + "enabled\n"
	changed := func(h *initHost) bool {
		for _, c := range h.commands {
			if strings.Contains(c, "mktemp") || strings.Contains(c, "systemctl restart") {
				return true
			}
		}
		return false
	}

	h, _ := setupInit(t, readyHost, "n\n")
	h.state = foreign
	code, out, errOut := initCmd("vps")
	if code != 1 || !strings.Contains(out, "Adopt it?") || !strings.Contains(errOut, "--take-over-k3s") || changed(h) {
		t.Fatalf("declined: code = %d\n%s\n%s", code, out, errOut)
	}

	h, _ = setupInit(t, readyHost, "y\n")
	h.state = foreign
	if code, out, errOut := initCmd("vps"); code != 0 || !changed(h) {
		t.Fatalf("accepted: code = %d\n%s\n%s", code, out, errOut)
	}

	h, _ = setupInit(t, readyHost, "")
	h.state = foreign
	if code, out, errOut := initCmd("--take-over-k3s", "vps"); code != 0 || strings.Contains(out, "Adopt it?") {
		t.Fatalf("take over: code = %d\n%s\n%s", code, out, errOut)
	}
}

func TestInitCommandLocal(t *testing.T) {
	_, dir := setupInit(t, readyHost, "")
	lastDial = remote.SSHConfig{Host: "untouched"}
	code, out, errOut := initCmd("--local")
	if code != 0 || lastDial.Host != "" {
		t.Fatalf("code = %d, dial %+v\n%s\n%s", code, lastDial, out, errOut)
	}
	data, err := os.ReadFile(filepath.Join(dir, "local", "kubeconfig"))
	if err != nil || !strings.Contains(string(data), "server: https://127.0.0.1:6443\n") {
		t.Errorf("kubeconfig %s %v", data, err)
	}
	if code, _, _ := initCmd("--local", "vps"); code != 2 {
		t.Errorf("a target with --local: code %d", code)
	}
}

func TestInitCommandHelmCLI(t *testing.T) {
	h, _ := setupInit(t, readyHost, "")
	if code, out, errOut := initCmd("--local", "--helm-cli"); code != 0 {
		t.Fatalf("code = %d\n%s\n%s", code, out, errOut)
	}
	found := false
	for _, c := range h.commands {
		found = found || strings.Contains(c, "get.helm.sh") && strings.Contains(c, "sha256sum -c")
	}
	if !found {
		t.Error("--helm-cli did not install the verified helm CLI")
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

func TestInitCommandFromStackFile(t *testing.T) {
	h, dir := setupInit(t, readyHost, "")
	stackFile := filepath.Join(t.TempDir(), "stack.yaml")
	os.WriteFile(stackFile, []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\n"+
		"cluster:\n  host: admin@203.0.113.7:2222\n  tlsSANs: [k8s.example.com]\n  upstreamDNS: [9.9.9.9]\n"), 0o600)

	code, out, errOut := initCmd("-f", stackFile)
	if code != 0 {
		t.Fatalf("code = %d\n%s\n%s", code, out, errOut)
	}
	if lastDial.User != "admin" || lastDial.Host != "203.0.113.7" || lastDial.Port != 2222 {
		t.Errorf("dialed %+v", lastDial)
	}
	if _, err := os.Stat(filepath.Join(dir, "home", "kubeconfig")); err != nil {
		t.Errorf("kubeconfig not saved under the stack name: %v", err)
	}
	inputs := strings.Join(h.inputs, "\n")
	if !strings.Contains(inputs, `- "203.0.113.7"`) || !strings.Contains(inputs, `- "k8s.example.com"`) {
		t.Errorf("tls-san missing from config.yaml:\n%s", inputs)
	}
	if !strings.Contains(inputs, "nameserver 9.9.9.9") {
		t.Errorf("upstream DNS not applied:\n%s", inputs)
	}

	// Flags and the positional target win over the file.
	if code, _, errOut := initCmd("-f", stackFile, "--name", "other", "198.51.100.9"); code != 0 {
		t.Fatalf("override: %d %s", code, errOut)
	}
	if lastDial.Host != "198.51.100.9" {
		t.Errorf("positional target must win, dialed %+v", lastDial)
	}
	if _, err := os.Stat(filepath.Join(dir, "other", "kubeconfig")); err != nil {
		t.Errorf("--name must win: %v", err)
	}

	noCluster := filepath.Join(t.TempDir(), "s.yaml")
	os.WriteFile(noCluster, []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\n"), 0o600)
	if code, _, errOut := initCmd("-f", noCluster); code != 1 || !strings.Contains(errOut, "no cluster section") {
		t.Errorf("no cluster: %d %s", code, errOut)
	}
}
