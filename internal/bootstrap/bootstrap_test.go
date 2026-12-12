package bootstrap

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jgermade/k8smatic/internal/k3s"
	"github.com/jgermade/k8smatic/internal/remote"
)

const readyFacts = `sudo=root
os_id=debian
os_name=Debian GNU/Linux 13
arch=x86_64
init=systemd
cgroup_fs=cgroup2fs
mem_kib=4000000
cpus=2
disk_avail_kib=40000000
tcp_listen=22
udp_listen=
iface=eth0
mtu=1500
nameservers=1.1.1.1
resolve=ok
downloader=curl
reach=ok
ntp_sync=yes
`

const sampleKubeconfig = "apiVersion: v1\nclusters:\n- cluster:\n    server: https://127.0.0.1:6443\n  name: default\n"

// fakeHost answers commands like a host would and records what ran.
type fakeHost struct {
	facts    string
	state    state
	readyz   string // output of the readiness probe
	commands []string
	inputs   map[string]string // command -> stdin
}

func newFakeHost() *fakeHost {
	return &fakeHost{facts: readyFacts, readyz: "ok", inputs: map[string]string{}}
}

func (f *fakeHost) Run(ctx context.Context, cmd string) (remote.Result, error) {
	return f.RunInput(ctx, cmd, nil)
}

func (f *fakeHost) RunInput(_ context.Context, cmd string, input []byte) (remote.Result, error) {
	f.commands = append(f.commands, cmd)
	if input != nil {
		f.inputs[cmd] = string(input)
	}
	switch {
	case cmd == "sh -s": // preflight probe
		return remote.Result{Stdout: f.facts}, nil
	case strings.Contains(cmd, "--k8smatic--"):
		active, enabled := "inactive", "disabled"
		if f.state.active {
			active = "active"
		}
		if f.state.enabled {
			enabled = "enabled"
		}
		sep := "--k8smatic--\n"
		out := f.state.binarySHA + "\n" + sep + f.state.config + sep + f.state.resolvConf + sep +
			f.state.unit + sep + active + "\n" + sep + enabled + "\n"
		return remote.Result{Stdout: out}, nil
	case strings.Contains(cmd, "/readyz"):
		return remote.Result{Stdout: f.readyz}, nil
	case strings.Contains(cmd, "cat "+k3s.KubeconfigPath):
		return remote.Result{Stdout: sampleKubeconfig}, nil
	}
	return remote.Result{}, nil
}

// ran reports whether any recorded command contains every substring.
func (f *fakeHost) ran(subs ...string) bool {
	for _, c := range f.commands {
		all := true
		for _, s := range subs {
			if !strings.Contains(c, s) {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

// written returns the content written to path, if any.
func (f *fakeHost) written(path string) (string, bool) {
	for cmd, in := range f.inputs {
		if strings.Contains(cmd, "cat > \"$tmp\"") && strings.Contains(cmd, path) {
			return in, true
		}
	}
	return "", false
}

func upToDate() state {
	r, _ := k3s.Lookup(k3s.DefaultVersion)
	return state{
		binarySHA: r.SHA256["x86_64"],
		config:    k3s.Config{TLSSANs: []string{"vps.example.com"}}.ConfigYAML(),
		unit:      k3s.SystemdUnit,
		active:    true,
		enabled:   true,
	}
}

func opts() Options {
	return Options{Host: "vps.example.com", PollInterval: time.Millisecond, ReadyTimeout: time.Second}
}

func TestInitFreshHost(t *testing.T) {
	h := newFakeHost()
	var out bytes.Buffer
	o := opts()
	o.Out = &out
	res, err := Init(context.Background(), h, o)
	if err != nil {
		t.Fatalf("Init: %v\n%s", err, out.String())
	}
	want := []string{"write " + k3s.ConfigPath, "install k3s " + k3s.DefaultVersion + " (sha256 verified)", "write " + k3s.UnitPath, "start k3s"}
	if strings.Join(res.Steps, "|") != strings.Join(want, "|") {
		t.Errorf("steps = %q, want %q", res.Steps, want)
	}
	r, _ := k3s.Lookup(k3s.DefaultVersion)
	a, _ := r.Artifact("x86_64")
	if !h.ran(a.URL, a.SHA256, "sha256sum -c") {
		t.Error("binary must be downloaded and verified against the pinned checksum")
	}
	if cfg, ok := h.written(k3s.ConfigPath); !ok || !strings.Contains(cfg, "- traefik") || !strings.Contains(cfg, `"vps.example.com"`) {
		t.Errorf("config.yaml = %q", cfg)
	}
	if unit, ok := h.written(k3s.UnitPath); !ok || unit != k3s.SystemdUnit {
		t.Error("unit not written")
	}
	if !h.ran("systemctl daemon-reload") || !h.ran("systemctl enable --now k3s") {
		t.Error("service not reloaded and started")
	}
	if h.ran("sudo -n") {
		t.Error("root must not use sudo")
	}
	if res.Kubeconfig != sampleKubeconfig {
		t.Errorf("kubeconfig = %q", res.Kubeconfig)
	}
}

func TestInitUsesSudo(t *testing.T) {
	h := newFakeHost()
	h.facts = strings.Replace(readyFacts, "sudo=root", "sudo=yes", 1)
	if _, err := Init(context.Background(), h, opts()); err != nil {
		t.Fatal(err)
	}
	for _, c := range h.commands[1:] { // every command after the probe
		if !strings.HasPrefix(c, "sudo -n sh -c ") {
			t.Errorf("command without sudo: %.60q", c)
		}
	}
}

func TestInitIsIdempotent(t *testing.T) {
	h := newFakeHost()
	h.state = upToDate()
	var out bytes.Buffer
	o := opts()
	o.Out = &out
	res, err := Init(context.Background(), h, o)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Steps) != 0 || !strings.Contains(out.String(), "Nothing to change") {
		t.Errorf("steps = %q, out = %s", res.Steps, out.String())
	}
	if h.ran("systemctl restart") || h.ran("mktemp") {
		t.Error("an up-to-date host must not be changed")
	}
}

func TestInitRestartsOnChange(t *testing.T) {
	h := newFakeHost()
	h.state = upToDate()
	h.state.config = "# old\n"
	res, err := Init(context.Background(), h, opts())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(res.Steps, "|") != "write "+k3s.ConfigPath+"|restart k3s" {
		t.Errorf("steps = %q", res.Steps)
	}
}

func TestInitEnablesAtBoot(t *testing.T) {
	h := newFakeHost()
	h.state = upToDate()
	h.state.enabled = false
	res, err := Init(context.Background(), h, opts())
	if err != nil || strings.Join(res.Steps, "|") != "enable k3s at boot" {
		t.Fatalf("steps = %q, err = %v", res.Steps, err)
	}
}

func TestInitFirewall(t *testing.T) {
	facts := readyFacts + "ufw=active\nfirewalld=running\n"

	h := newFakeHost()
	h.facts = facts
	var prompt string
	o := opts()
	o.Confirm = func(p string) bool { prompt = p; return false }
	if _, err := Init(context.Background(), h, o); !errors.Is(err, ErrAborted) {
		t.Fatalf("err = %v, want ErrAborted", err)
	}
	if !strings.Contains(prompt, "ufw:") || !strings.Contains(prompt, "firewalld:") {
		t.Errorf("prompt = %q", prompt)
	}
	if h.ran("mktemp") || h.ran("ufw allow") {
		t.Error("nothing may change before the firewall is confirmed")
	}

	h = newFakeHost()
	h.facts = facts
	o.Confirm = func(string) bool { return true }
	res, err := Init(context.Background(), h, o)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Steps[0], "ufw:") || !strings.HasPrefix(res.Steps[1], "firewalld:") {
		t.Errorf("firewall must be configured first: %q", res.Steps)
	}
	if !h.ran("ufw allow 6443/tcp", "ufw allow from 10.42.0.0/16 to any") ||
		!h.ran("firewall-cmd --permanent --zone=trusted --add-source=10.43.0.0/16", "firewall-cmd --reload") {
		t.Error("firewall rules missing")
	}

	h = newFakeHost()
	h.facts = facts
	if _, err := Init(context.Background(), h, opts()); !errors.Is(err, ErrAborted) {
		t.Errorf("no Confirm callback must abort, got %v", err)
	}
}

func TestInitPreflightFailure(t *testing.T) {
	h := newFakeHost()
	h.facts = strings.Replace(readyFacts, "tcp_listen=22", "tcp_listen=22 80", 1)
	res, err := Init(context.Background(), h, opts())
	if !errors.Is(err, ErrNotReady) || !res.Report.Failed() {
		t.Fatalf("err = %v", err)
	}
	if len(h.commands) != 1 {
		t.Errorf("only the probe may run, ran %d commands", len(h.commands))
	}
}

func TestInitLoopbackResolver(t *testing.T) {
	facts := strings.Replace(readyFacts, "nameservers=1.1.1.1", "nameservers=127.0.0.1", 1)

	h := newFakeHost()
	h.facts = facts
	if _, err := Init(context.Background(), h, opts()); err == nil || !strings.Contains(err.Error(), "--upstream-dns") {
		t.Fatalf("err = %v", err)
	}

	h = newFakeHost()
	h.facts = facts
	o := opts()
	o.UpstreamDNS = []string{"1.1.1.1", "9.9.9.9"}
	if _, err := Init(context.Background(), h, o); err != nil {
		t.Fatal(err)
	}
	if rc, _ := h.written(k3s.ResolvConfPath); rc != k3s.ResolvConf(o.UpstreamDNS) {
		t.Errorf("resolv.conf = %q", rc)
	}
	if cfg, _ := h.written(k3s.ConfigPath); !strings.Contains(cfg, "resolv-conf:") {
		t.Errorf("config.yaml must point at the resolv.conf: %q", cfg)
	}
}

func TestInitReadyTimeout(t *testing.T) {
	h := newFakeHost()
	h.readyz = ""
	o := opts()
	o.ReadyTimeout = 20 * time.Millisecond
	if _, err := Init(context.Background(), h, o); err == nil || !strings.Contains(err.Error(), "journalctl") {
		t.Fatalf("err = %v", err)
	}
}

func TestInitUnpinnedVersion(t *testing.T) {
	h := newFakeHost()
	o := opts()
	o.K3sVersion = "v0.0.1+k3s1"
	if _, err := Init(context.Background(), h, o); err == nil || len(h.commands) != 0 {
		t.Fatalf("err = %v, commands = %d", err, len(h.commands))
	}
}

// localRunner runs commands on this machine; used to execute the real
// scripts in a temporary directory.
type localRunner struct{}

func (localRunner) Run(ctx context.Context, cmd string) (remote.Result, error) {
	return localRunner{}.RunInput(ctx, cmd, nil)
}

func (localRunner) RunInput(ctx context.Context, cmd string, input []byte) (remote.Result, error) {
	c := exec.CommandContext(ctx, "sh", "-c", cmd)
	c.Stdin = bytes.NewReader(input)
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	err := c.Run()
	res := remote.Result{Stdout: stdout.String(), Stderr: stderr.String()}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		res.ExitCode = exit.ExitCode()
		err = nil
	}
	return res, err
}

func TestWriteFileScript(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	path := filepath.Join(t.TempDir(), "it's", "config.yaml")
	h := host{r: localRunner{}}
	for _, content := range []string{"first\n", "second: 'quoted'\n$HOME `x`\n"} {
		if err := h.writeFile(context.Background(), path, "0600", content); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if err != nil || string(got) != content {
			t.Fatalf("content = %q, %v", got, err)
		}
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v", info.Mode().Perm())
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("temporary files left behind: %v", entries)
	}
}

func TestScriptsParse(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available")
	}
	h := newFakeHost()
	if _, err := Init(context.Background(), h, opts()); err != nil {
		t.Fatal(err)
	}
	fw := newFakeHost()
	fw.facts = readyFacts + "ufw=active\nfirewalld=running\nnameservers=127.0.0.1\n"
	o := opts()
	o.Confirm = func(string) bool { return true }
	o.UpstreamDNS = []string{"1.1.1.1"}
	if _, err := Init(context.Background(), fw, o); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range append(h.commands[1:], fw.commands[1:]...) {
		// cmd is `sh -c '<script>'`: check that the outer quoting holds and
		// that the inner script parses, without running it.
		c := exec.Command("sh", "-n", "-c", cmd)
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("does not parse: %v\n%s\n%.200s", err, out, cmd)
		}
		inner := strings.TrimPrefix(cmd, "sh -c ")
		c = exec.Command("sh", "-c", "eval \"set -- $1\"; printf %s \"$1\" | sh -n", "x", inner)
		if out, err := c.CombinedOutput(); err != nil {
			t.Errorf("inner script does not parse: %v\n%s\n%.200s", err, out, cmd)
		}
	}
}

func TestShellQuote(t *testing.T) {
	out, err := exec.Command("sh", "-c", "printf %s "+shellQuote(`a'b "c" $d`)).Output()
	if err != nil || string(out) != `a'b "c" $d` {
		t.Errorf("round trip = %q, %v", out, err)
	}
}
