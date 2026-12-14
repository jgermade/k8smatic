// Package preflight inspects a host before k3s is installed on it. It is
// report-only: the probe reads facts and never changes the host.
package preflight

import (
	"context"
	_ "embed"
	"fmt"
	"strconv"
	"strings"

	"github.com/jgermade/k8smatic/internal/remote"
)

//go:embed probe.sh
var probeScript string

// Status is the outcome of one check.
type Status string

const (
	Pass Status = "pass"
	Warn Status = "warn"
	Fail Status = "fail"
	Info Status = "info"
)

// Finding is the result of one check.
type Finding struct {
	Check  string `json:"check"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// Report is the full preflight result for one host.
type Report struct {
	Findings []Finding `json:"findings"`
}

// Failed reports whether any check failed.
func (r Report) Failed() bool {
	for _, f := range r.Findings {
		if f.Status == Fail {
			return true
		}
	}
	return false
}

// Facts are the raw key/value pairs printed by the probe.
type Facts map[string]string

// Run probes the host through runner and evaluates the result.
func Run(ctx context.Context, runner remote.Runner) (Report, error) {
	facts, err := Probe(ctx, runner)
	if err != nil {
		return Report{}, err
	}
	return Evaluate(facts), nil
}

// Probe runs the read-only probe script and returns the raw facts.
func Probe(ctx context.Context, runner remote.Runner) (Facts, error) {
	res, err := runner.RunInput(ctx, "sh -s", []byte(probeScript))
	if err != nil {
		return nil, err
	}
	if !res.OK() {
		return nil, fmt.Errorf("probe exited with status %d: %s", res.ExitCode, strings.TrimSpace(res.Stderr))
	}
	return ParseFacts(res.Stdout), nil
}

// List returns a whitespace-separated fact as a slice.
func (f Facts) List(key string) []string { return f.list(key) }

// LoopbackResolver reports whether every nameserver is a local resolver other
// than the systemd-resolved stub, which would make CoreDNS forward in a loop.
func (f Facts) LoopbackResolver() bool {
	ns := f.list("nameservers")
	if len(ns) == 0 || (len(ns) == 1 && ns[0] == "127.0.0.53") {
		return false
	}
	for _, ip := range ns {
		if !isLoopback(ip) {
			return false
		}
	}
	return true
}

// ParseFacts reads "key=value" lines; later keys win, other lines are ignored.
func ParseFacts(out string) Facts {
	facts := Facts{}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok || k == "" || strings.ContainsAny(k, " \t") {
			continue
		}
		facts[k] = strings.TrimSpace(v)
	}
	return facts
}

func (f Facts) int(key string) (int64, bool) {
	n, err := strconv.ParseInt(f[key], 10, 64)
	return n, err == nil
}

func (f Facts) list(key string) []string { return strings.Fields(f[key]) }

// Evaluate turns facts into findings. It is pure, so every rule is unit-tested.
func Evaluate(f Facts) Report {
	checks := []func(Facts) Finding{
		checkPrivileges, checkOS, checkArch, checkInit, checkCgroup, checkMemory, checkCPU,
		checkDisk, checkPorts, checkFirewall, checkMTU, checkDNS, checkDownload,
		checkSELinux, checkTime, checkK3s,
	}
	r := Report{}
	for _, c := range checks {
		r.Findings = append(r.Findings, c(f))
	}
	return r
}

func checkPrivileges(f Facts) Finding {
	fd := Finding{Check: "privileges"}
	switch f["sudo"] {
	case "root":
		fd.Status, fd.Detail = Pass, "connected as root"
	case "yes":
		fd.Status, fd.Detail = Pass, "passwordless sudo available"
	default:
		fd.Status, fd.Detail = Fail, "not root and no passwordless sudo"
		fd.Hint = "connect as root, or allow passwordless sudo for this user"
	}
	return fd
}

// supportedOS lists distributions covered by the k3s install script.
var supportedOS = map[string]bool{
	"ubuntu": true, "debian": true, "rhel": true, "centos": true, "rocky": true,
	"almalinux": true, "ol": true, "fedora": true, "opensuse-leap": true,
	"sles": true, "alpine": true, "raspbian": true,
}

func checkOS(f Facts) Finding {
	fd := Finding{Check: "os"}
	name := f["os_name"]
	if name == "" {
		name = f["os_id"]
	}
	switch {
	case f["os_id"] == "":
		fd.Status, fd.Detail = Warn, "could not read /etc/os-release"
	case supportedOS[f["os_id"]]:
		fd.Status, fd.Detail = Pass, name
	default:
		fd.Status, fd.Detail = Warn, name+" is not a distribution k8smatic is tested on"
	}
	return fd
}

func checkArch(f Facts) Finding {
	fd := Finding{Check: "arch", Detail: f["arch"]}
	switch f["arch"] {
	case "x86_64", "aarch64", "armv7l":
		fd.Status = Pass
	default:
		fd.Status, fd.Hint = Fail, "k8smatic installs k3s on x86_64, aarch64 and armv7l"
	}
	return fd
}

func checkInit(f Facts) Finding {
	fd := Finding{Check: "init", Detail: f["init"]}
	switch f["init"] {
	case "systemd":
		fd.Status = Pass
	case "openrc":
		fd.Status, fd.Hint = Fail, "k8smatic init supports systemd hosts only for now"
	default:
		fd.Status, fd.Detail, fd.Hint = Fail, "no systemd detected", "k8smatic runs k3s as a systemd service"
	}
	return fd
}

func checkCgroup(f Facts) Finding {
	fd := Finding{Check: "cgroup"}
	switch f["cgroup_fs"] {
	case "cgroup2fs":
		fd.Status, fd.Detail = Pass, "cgroup v2"
	case "tmpfs":
		fd.Status, fd.Detail = Fail, "cgroup v1"
		fd.Hint = "current Kubernetes releases refuse cgroup v1; use a distribution release with cgroup v2 " +
			"(e.g. Ubuntu 22.04+, Debian 11+) or boot with systemd.unified_cgroup_hierarchy=1"
	default:
		fd.Status, fd.Detail = Warn, "could not determine the cgroup version"
	}
	return fd
}

// Memory thresholds. MemTotal is below the nominal size (a "2 GB" VPS reports
// about 1.9 GiB), so the limits leave room for that.
const (
	memFailKiB = 900 * 1024        // below this, k3s + base stack will not fit
	memWarnKiB = 1792 * 1024       // 1.75 GiB: enough for k3s and the base stack
	gib        = 1024 * 1024 * 1.0 // KiB per GiB
)

func checkMemory(f Facts) Finding {
	fd := Finding{Check: "memory"}
	kib, ok := f.int("mem_kib")
	if !ok {
		fd.Status, fd.Detail = Warn, "could not read /proc/meminfo"
		return fd
	}
	fd.Detail = fmt.Sprintf("%.1f GiB total", float64(kib)/gib)
	switch {
	case kib < memFailKiB:
		fd.Status, fd.Hint = Fail, "k3s plus the base stack needs at least 1 GiB; 2 GiB recommended"
	case kib < memWarnKiB:
		fd.Status, fd.Hint = Warn, "workable but tight; 2 GiB recommended"
	default:
		fd.Status = Pass
	}
	return fd
}

func checkCPU(f Facts) Finding {
	fd := Finding{Check: "cpu"}
	n, ok := f.int("cpus")
	switch {
	case !ok:
		fd.Status, fd.Detail = Warn, "could not count CPUs"
	case n < 2:
		fd.Status, fd.Detail, fd.Hint = Warn, "1 CPU", "2 CPUs recommended for a k3s server"
	default:
		fd.Status, fd.Detail = Pass, fmt.Sprintf("%d CPUs", n)
	}
	return fd
}

func checkDisk(f Facts) Finding {
	fd := Finding{Check: "disk"}
	kib, ok := f.int("disk_avail_kib")
	if !ok {
		fd.Status, fd.Detail = Warn, "could not read free space of /var/lib"
		return fd
	}
	fd.Detail = fmt.Sprintf("%.1f GiB free in /var/lib", float64(kib)/gib)
	switch {
	case kib < 5*1024*1024:
		fd.Status, fd.Hint = Fail, "k3s images and data need at least 5 GiB; 10 GiB recommended"
	case kib < 10*1024*1024:
		fd.Status, fd.Hint = Warn, "10 GiB recommended"
	default:
		fd.Status = Pass
	}
	return fd
}

// Ports k3s and the base stack bind on the host.
var (
	requiredTCP = []string{"6443", "10250", "80", "443"} // API, kubelet, Traefik via ServiceLB
	requiredUDP = []string{"8472"}                       // flannel VXLAN
)

func checkPorts(f Facts) Finding {
	fd := Finding{Check: "ports"}
	if f["k3s_version"] != "" {
		fd.Status, fd.Detail = Pass, "k3s already installed; its ports are expected to be in use"
		return fd
	}
	if f["ss"] == "missing" {
		fd.Status, fd.Detail, fd.Hint = Warn, "could not list listening ports", "install iproute2 (ss)"
		return fd
	}
	var busy []string
	busy = append(busy, inUse(f.list("tcp_listen"), requiredTCP, "tcp")...)
	busy = append(busy, inUse(f.list("udp_listen"), requiredUDP, "udp")...)
	if len(busy) > 0 {
		fd.Status, fd.Detail = Fail, "already in use: "+strings.Join(busy, ", ")
		fd.Hint = "stop the services holding these ports (e.g. an existing web server on 80/443)"
		return fd
	}
	fd.Status, fd.Detail = Pass, "6443, 10250, 80, 443/tcp and 8472/udp are free"
	return fd
}

func inUse(listening, required []string, proto string) []string {
	set := map[string]bool{}
	for _, p := range listening {
		set[p] = true
	}
	var busy []string
	for _, p := range required {
		if set[p] {
			busy = append(busy, p+"/"+proto)
		}
	}
	return busy
}

const providerFirewallHint = "provider-level firewalls (cloud security groups) are not visible from the host: " +
	"allow 6443/tcp for the API and 80, 443/tcp for ingress there"

func checkFirewall(f Facts) Finding {
	fd := Finding{Check: "firewall", Hint: providerFirewallHint}
	var active []string
	switch f["ufw"] {
	case "active":
		active = append(active, "ufw")
	case "":
		if _, present := f["ufw"]; present {
			fd.Status, fd.Detail = Warn, "ufw is installed but its status could not be read"
			return fd
		}
	}
	if f["firewalld"] == "running" {
		active = append(active, "firewalld")
	}
	if len(active) > 0 {
		fd.Status = Warn
		fd.Detail = strings.Join(active, " and ") + " active"
		fd.Hint = "k3s needs 6443/tcp, 10250/tcp, 8472/udp and the pod/service networks " +
			"10.42.0.0/16 and 10.43.0.0/16 allowed; init will configure this. " + providerFirewallHint
		return fd
	}
	fd.Status, fd.Detail = Pass, "no host firewall detected (ufw, firewalld)"
	return fd
}

func checkMTU(f Facts) Finding {
	fd := Finding{Check: "mtu"}
	if f["ip"] == "missing" {
		fd.Status, fd.Detail, fd.Hint = Warn, "could not read routes", "install iproute2 (ip)"
		return fd
	}
	if f["iface"] == "" {
		fd.Status, fd.Detail, fd.Hint = Warn, "no default IPv4 route", "k3s needs a default route to pick its node IP"
		return fd
	}
	mtu, ok := f.int("mtu")
	if !ok {
		fd.Status, fd.Detail = Warn, "could not read the MTU of "+f["iface"]
		return fd
	}
	fd.Detail = fmt.Sprintf("%s mtu %d", f["iface"], mtu)
	switch {
	case mtu < 1280:
		fd.Status, fd.Hint = Fail, "MTU too small for flannel VXLAN (needs MTU-50 >= 1230)"
	case mtu < 1500:
		fd.Status = Warn
		fd.Hint = fmt.Sprintf("flannel VXLAN will use %d; if traffic also crosses a tunnel, check the path MTU", mtu-50)
	default:
		fd.Status = Pass
	}
	return fd
}

func isLoopback(ip string) bool { return strings.HasPrefix(ip, "127.") || ip == "::1" }

func checkDNS(f Facts) Finding {
	fd := Finding{Check: "dns"}
	ns := f.list("nameservers")
	loop := f.LoopbackResolver()
	if len(ns) == 0 {
		fd.Status, fd.Detail, fd.Hint = Fail, "no nameservers in /etc/resolv.conf", "configure DNS resolution on the host"
		return fd
	}
	if f["resolve"] != "ok" {
		fd.Status, fd.Detail, fd.Hint = Fail, "cannot resolve get.k3s.io", "check the host's DNS servers ("+strings.Join(ns, ", ")+")"
		return fd
	}
	fd.Detail = "nameservers " + strings.Join(ns, ", ")
	switch {
	case len(ns) == 1 && ns[0] == "127.0.0.53":
		fd.Status, fd.Detail = Pass, "systemd-resolved stub; k3s reads the upstream servers from /run/systemd/resolve/resolv.conf"
	case loop:
		fd.Status = Warn
		fd.Hint = "CoreDNS forwards to the host's resolv.conf; a local resolver makes it loop. " +
			"Run init with --upstream-dns (e.g. 1.1.1.1,9.9.9.9)"
	default:
		fd.Status = Pass
	}
	return fd
}

func checkDownload(f Facts) Finding {
	fd := Finding{Check: "download"}
	switch {
	case f["downloader"] == "none" || f["downloader"] == "":
		fd.Status, fd.Detail, fd.Hint = Fail, "neither curl nor wget is installed", "install curl"
	case f["reach"] != "ok":
		fd.Status, fd.Detail = Fail, "cannot reach https://get.k3s.io with "+f["downloader"]
		fd.Hint = "the host needs outbound HTTPS to get.k3s.io and github.com"
	default:
		fd.Status, fd.Detail = Pass, "https://get.k3s.io reachable with "+f["downloader"]
	}
	return fd
}

func checkSELinux(f Facts) Finding {
	fd := Finding{Check: "selinux"}
	switch f["selinux"] {
	case "":
		fd.Status, fd.Detail = Pass, "not present"
	case "Enforcing":
		fd.Status, fd.Detail = Fail, "enforcing"
		fd.Hint = "k3s needs the k3s-selinux policy, which k8smatic does not install yet"
	default:
		fd.Status, fd.Detail = Pass, strings.ToLower(f["selinux"])
	}
	return fd
}

func checkTime(f Facts) Finding {
	fd := Finding{Check: "time"}
	switch f["ntp_sync"] {
	case "yes":
		fd.Status, fd.Detail = Pass, "clock synchronized (NTP)"
	case "no":
		fd.Status, fd.Detail, fd.Hint = Warn, "clock not synchronized", "TLS certificates fail with a skewed clock; enable NTP (timedatectl set-ntp true)"
	default:
		fd.Status, fd.Detail = Info, "could not determine clock synchronization"
	}
	return fd
}

func checkK3s(f Facts) Finding {
	fd := Finding{Check: "k3s", Status: Info}
	if v := f["k3s_version"]; v != "" {
		state := f["k3s_active"]
		if state == "" {
			state = "unknown state"
		}
		fd.Detail = fmt.Sprintf("already installed: %s (%s)", v, state)
	} else {
		fd.Detail = "not installed"
	}
	return fd
}
