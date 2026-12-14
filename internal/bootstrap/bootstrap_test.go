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
	version  string // output of `k3s --version`
	helm     string // output of the helm CLI state command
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
	case strings.Contains(cmd, "--k8smatic-helm--"):
		return remote.Result{Stdout: f.helm}, nil
	case strings.Contains(cmd, "--version"):
		return remote.Result{Stdout: f.version}, nil
	case strings.Contains(cmd, "cat ") && strings.Contains(cmd, k3s.KubeconfigPath):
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

// upstreamUnit is shaped like the unit of the official k3s install script.
const upstreamUnit = `[Unit]
Description=Lightweight Kubernetes
[Service]
EnvironmentFile=-/etc/systemd/system/k3s.service.env
ExecStart=/usr/local/bin/k3s \
    server \
	'--disable' \
	'servicelb' \
	'--tls-san' \
	'k3s.lan' \
	'--token' \
	'S3cret' \
`

// foreignK3s is a k3s installed by the upstream script, at the version
// k8smatic pins.
func foreignK3s() state {
	st := upToDate()
	st.config = "cluster-cidr: 10.50.0.0/16\n"
	st.unit = upstreamUnit
	return st
}

func TestInitAdoptsAForeignK3s(t *testing.T) {
	refused := func(h *fakeHost, err error) {
		t.Helper()
		var fe *ForeignError
		if !errors.Is(err, ErrForeignK3s) || !errors.As(err, &fe) {
			t.Fatalf("got %v", err)
		}
		if !strings.Contains(err.Error(), "--take-over-k3s") || !strings.Contains(err.Error(), "--kubeconfig") {
			t.Errorf("message: %s", err)
		}
		if h.ran("mktemp") || h.ran("systemctl restart") || h.ran("daemon-reload") {
			t.Error("a foreign k3s was changed without confirmation")
		}
	}

	// No way to ask: refused.
	h := newFakeHost()
	h.state = foreignK3s()
	_, err := Init(context.Background(), h, opts())
	refused(h, err)

	// Asked and declined: refused, and the prompt says what is kept.
	h = newFakeHost()
	h.state = foreignK3s()
	o := opts()
	var prompt string
	o.Confirm = func(p string) bool { prompt = p; return false }
	_, err = Init(context.Background(), h, o)
	refused(h, err)
	for _, want := range []string{k3s.DefaultVersion, `cluster-cidr: "10.50.0.0/16"`, "token: (hidden)", "k3s.lan",
		"Traefik stays enabled", "write " + k3s.ConfigPath, "restart the k3s service", "Adopt it?"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "S3cret") || strings.Contains(prompt, "install k3s") {
		t.Errorf("prompt shows a secret or reinstalls k3s:\n%s", prompt)
	}

	// Accepted: settings, version and Traefik are kept.
	h = newFakeHost()
	h.state = foreignK3s()
	o.Confirm = func(string) bool { return true }
	res, err := Init(context.Background(), h, o)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"back up the original k3s config and unit to " + k3s.BackupDir, "write " + k3s.ConfigPath, "write " + k3s.UnitPath, "restart k3s"}
	if strings.Join(res.Steps, "|") != strings.Join(want, "|") {
		t.Errorf("steps = %q, want %q", res.Steps, want)
	}
	cfg, _ := h.written(k3s.ConfigPath)
	for _, want := range []string{k3s.AdoptedMarker, `"cluster-cidr": "10.50.0.0/16"`, `"disable": "servicelb"`,
		`"token": "S3cret"`, `- "vps.example.com"`, `- "k3s.lan"`} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config lacks %q:\n%s", want, cfg)
		}
	}
	if !h.ran("cp -p "+k3s.ConfigPath, k3s.BackupDir) {
		t.Error("the original config was not backed up")
	}
	if strings.Contains(cfg, "traefik") {
		t.Errorf("adopting must not disable Traefik:\n%s", cfg)
	}

	// The next run sees an adopted k3s: nothing to change, nothing asked.
	h2 := newFakeHost()
	h2.state = upToDate()
	h2.state.config = cfg
	o.Confirm = func(string) bool { t.Error("asked again"); return false }
	res, err = Init(context.Background(), h2, o)
	if err != nil || len(res.Steps) != 0 {
		t.Fatalf("re-run: steps %q, err %v", res.Steps, err)
	}

	// TakeOver adopts without asking.
	h = newFakeHost()
	h.state = foreignK3s()
	o = opts()
	o.TakeOver = true
	if _, err := Init(context.Background(), h, o); err != nil || !h.ran("systemctl restart k3s") {
		t.Fatalf("take over: %v", err)
	}
}

func TestInitAdoptVersions(t *testing.T) {
	unpinned := func(version string) *fakeHost {
		h := newFakeHost()
		h.state = foreignK3s()
		h.state.binarySHA = "0123"
		h.version = version
		return h
	}
	o := opts()
	o.TakeOver = true

	// An unpinned build is never kept as is.
	h := unpinned("k3s version v1.37.1+k3s1 (abc)\n")
	if _, err := Init(context.Background(), h, o); err == nil || !strings.Contains(err.Error(), "not a build this k8smatic pins") {
		t.Fatalf("got %v", err)
	}
	if h.ran("mktemp") {
		t.Error("changed the host")
	}

	// Requesting a pinned version upgrades it, one minor at most.
	o.K3sVersion = k3s.DefaultVersion
	h = unpinned("k3s version v1.36.4+k3s1 (abc)\n")
	res, err := Init(context.Background(), h, o)
	if err != nil || !strings.Contains(strings.Join(res.Steps, "|"), "install k3s "+k3s.DefaultVersion) {
		t.Fatalf("upgrade: %q %v", res.Steps, err)
	}
	for v, want := range map[string]string{
		"k3s version v1.35.0+k3s1": "skips minor versions",
		"k3s version v1.38.0+k3s1": "downgrades are not supported",
		"":                         "cannot tell which k3s version",
	} {
		if _, err := Init(context.Background(), unpinned(v), o); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: got %v", v, err)
		}
	}

	// A binary somewhere else cannot be adopted; an agent neither.
	h = newFakeHost()
	h.state = foreignK3s()
	h.state.binarySHA = ""
	if _, err := Init(context.Background(), h, opts()); err == nil || !strings.Contains(err.Error(), "no k3s binary") {
		t.Errorf("no binary: %v", err)
	}
	h = newFakeHost()
	h.state = foreignK3s()
	h.state.unit = "ExecStart=/usr/local/bin/k3s agent\n"
	if _, err := Init(context.Background(), h, opts()); err == nil || !strings.Contains(err.Error(), "only k3s servers") {
		t.Errorf("agent: %v", err)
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
