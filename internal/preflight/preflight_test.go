package preflight

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/remote"
)

// healthy is the probe output of a host where every check passes.
const healthy = `uid=0
sudo=root
os_id=ubuntu
os_version=24.04
os_name=Ubuntu 24.04.1 LTS
arch=x86_64
init=systemd
cgroup_fs=cgroup2fs
mem_kib=4015000
cpus=2
disk_avail_kib=40000000
tcp_listen=22 53 
udp_listen=53 68 
iface=eth0
mtu=1500
nameservers=1.1.1.1 8.8.8.8 
resolve=ok
downloader=curl
reach=ok
k3s_active=inactive
ntp_sync=yes
`

func facts(overrides ...string) Facts {
	f := ParseFacts(healthy)
	for _, o := range overrides {
		k, v, _ := strings.Cut(o, "=")
		if v == "<unset>" {
			delete(f, k)
			continue
		}
		f[k] = v
	}
	return f
}

func find(t *testing.T, r Report, check string) Finding {
	t.Helper()
	for _, f := range r.Findings {
		if f.Check == check {
			return f
		}
	}
	t.Fatalf("no finding for %q", check)
	return Finding{}
}

func TestHealthyHostPasses(t *testing.T) {
	r := Evaluate(facts())
	if r.Failed() {
		t.Fatalf("healthy host failed: %+v", r)
	}
	for _, f := range r.Findings {
		if f.Status != Pass && f.Status != Info {
			t.Errorf("%s = %s (%s)", f.Check, f.Status, f.Detail)
		}
	}
}

func TestRules(t *testing.T) {
	tests := []struct {
		name   string
		check  string
		facts  []string
		want   Status
		detail string // substring expected in Detail
	}{
		{"sudo ok", "privileges", []string{"sudo=yes"}, Pass, "sudo"},
		{"no privileges", "privileges", []string{"sudo=no"}, Fail, "not root"},
		{"unknown os", "os", []string{"os_id=gentoo", "os_name=Gentoo"}, Warn, "Gentoo"},
		{"no os-release", "os", []string{"os_id=<unset>", "os_name=<unset>"}, Warn, "os-release"},
		{"arm64", "arch", []string{"arch=aarch64"}, Pass, "aarch64"},
		{"bad arch", "arch", []string{"arch=i686"}, Fail, "i686"},
		{"openrc", "init", []string{"init=openrc"}, Fail, "openrc"},
		{"no init", "init", []string{"init=unknown"}, Fail, "no systemd"},
		{"cgroup v1", "cgroup", []string{"cgroup_fs=tmpfs"}, Fail, "cgroup v1"},
		{"cgroup unknown", "cgroup", []string{"cgroup_fs="}, Warn, "could not"},
		{"s390x", "arch", []string{"arch=s390x"}, Fail, "s390x"},
		{"selinux enforcing", "selinux", []string{"selinux=Enforcing"}, Fail, "enforcing"},
		{"selinux permissive", "selinux", []string{"selinux=Permissive"}, Pass, "permissive"},
		{"2GB vps", "memory", []string{"mem_kib=1950000"}, Pass, "1.9 GiB"},
		{"1GB vps", "memory", []string{"mem_kib=980000"}, Warn, "0.9 GiB"},
		{"512MB", "memory", []string{"mem_kib=500000"}, Fail, "0.5 GiB"},
		{"no meminfo", "memory", []string{"mem_kib="}, Warn, "meminfo"},
		{"1 cpu", "cpu", []string{"cpus=1"}, Warn, "1 CPU"},
		{"small disk", "disk", []string{"disk_avail_kib=7000000"}, Warn, "6.7 GiB"},
		{"tiny disk", "disk", []string{"disk_avail_kib=3000000"}, Fail, "2.9 GiB"},
		{"port 80 busy", "ports", []string{"tcp_listen=22 80 443"}, Fail, "80/tcp, 443/tcp"},
		{"vxlan busy", "ports", []string{"udp_listen=8472"}, Fail, "8472/udp"},
		{"k3s owns ports", "ports", []string{"tcp_listen=6443 10250", "k3s_version=v1.31.4+k3s1"}, Pass, "already installed"},
		{"no ss", "ports", []string{"ss=missing"}, Warn, "could not list"},
		{"ufw active", "firewall", []string{"ufw=active"}, Warn, "ufw active"},
		{"ufw inactive", "firewall", []string{"ufw=inactive"}, Pass, "no host firewall"},
		{"ufw unreadable", "firewall", []string{"ufw="}, Warn, "could not be read"},
		{"firewalld", "firewall", []string{"firewalld=running"}, Warn, "firewalld active"},
		{"both firewalls", "firewall", []string{"ufw=active", "firewalld=running"}, Warn, "ufw and firewalld"},
		{"firewalld stopped", "firewall", []string{"firewalld=not running"}, Pass, "no host firewall"},
		{"low mtu", "mtu", []string{"mtu=1450"}, Warn, "eth0 mtu 1450"},
		{"tiny mtu", "mtu", []string{"mtu=1200"}, Fail, "1200"},
		{"no route", "mtu", []string{"iface="}, Warn, "no default"},
		{"no ip", "mtu", []string{"ip=missing", "iface=<unset>"}, Warn, "could not read routes"},
		{"resolved stub", "dns", []string{"nameservers=127.0.0.53"}, Pass, "systemd-resolved"},
		{"local resolver", "dns", []string{"nameservers=127.0.0.1"}, Warn, "127.0.0.1"},
		{"no nameservers", "dns", []string{"nameservers="}, Fail, "no nameservers"},
		{"no resolution", "dns", []string{"resolve=fail"}, Fail, "get.k3s.io"},
		{"no downloader", "download", []string{"downloader=none"}, Fail, "curl nor wget"},
		{"unreachable", "download", []string{"reach=fail"}, Fail, "cannot reach"},
		{"wget", "download", []string{"downloader=wget"}, Pass, "wget"},
		{"clock skew", "time", []string{"ntp_sync=no"}, Warn, "not synchronized"},
		{"no timedatectl", "time", []string{"ntp_sync=<unset>"}, Info, "could not"},
		{"k3s installed", "k3s", []string{"k3s_version=v1.31.4+k3s1", "k3s_active=active"}, Info, "v1.31.4+k3s1 (active)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := find(t, Evaluate(facts(tt.facts...)), tt.check)
			if got.Status != tt.want {
				t.Errorf("status = %s, want %s (%s)", got.Status, tt.want, got.Detail)
			}
			if !strings.Contains(got.Detail, tt.detail) {
				t.Errorf("detail = %q, want it to contain %q", got.Detail, tt.detail)
			}
		})
	}
}

func TestLoopbackResolver(t *testing.T) {
	for ns, want := range map[string]bool{
		"127.0.0.1":          true,
		"127.0.0.1 ::1":      true,
		"127.0.0.53":         false,
		"127.0.0.1 1.1.1.1":  false,
		"":                   false,
		"10.0.0.2 192.0.2.1": false,
	} {
		if got := facts("nameservers=" + ns).LoopbackResolver(); got != want {
			t.Errorf("LoopbackResolver(%q) = %v", ns, got)
		}
	}
}

func TestParseFacts(t *testing.T) {
	f := ParseFacts("a=1\nnoise line\nb = x\nc=x=y\n=empty\nos_name=Ubuntu 24.04 LTS \na=2\n")
	if f["a"] != "2" || f["c"] != "x=y" || f["os_name"] != "Ubuntu 24.04 LTS" {
		t.Errorf("facts = %v", f)
	}
	if _, ok := f["b "]; ok {
		t.Errorf("keys with spaces must be ignored: %v", f)
	}
}

type fakeRunner struct {
	res   remote.Result
	err   error
	got   string
	input string
}

func (f *fakeRunner) Run(ctx context.Context, cmd string) (remote.Result, error) {
	return f.RunInput(ctx, cmd, nil)
}

func (f *fakeRunner) RunInput(_ context.Context, cmd string, input []byte) (remote.Result, error) {
	f.got, f.input = cmd, string(input)
	return f.res, f.err
}

func TestRun(t *testing.T) {
	fr := &fakeRunner{res: remote.Result{Stdout: healthy}}
	r, err := Run(context.Background(), fr)
	if err != nil || r.Failed() {
		t.Fatalf("Run = %+v, %v", r, err)
	}
	if fr.got != "sh -s" || fr.input != probeScript {
		t.Errorf("probe must be sent on stdin to sh -s, got %q", fr.got)
	}

	if _, err := Run(context.Background(), &fakeRunner{err: errors.New("boom")}); err == nil {
		t.Error("transport errors must propagate")
	}
	if _, err := Run(context.Background(), &fakeRunner{res: remote.Result{ExitCode: 2, Stderr: "bad"}}); err == nil {
		t.Error("a failing probe must be an error")
	}
}

// TestProbeScriptSyntax parses the probe with sh -n; it never executes it.
func TestProbeScriptSyntax(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh not available")
	}
	cmd := exec.Command(sh, "-n")
	cmd.Stdin = strings.NewReader(probeScript)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("probe.sh syntax error: %v\n%s", err, out)
	}
}
