// Package bootstrap installs k3s on a host over a remote.Runner.
//
// Init is idempotent: it inspects the host, plans only the steps whose
// result is not already in place, asks before touching the firewall, and
// can be re-run at any time. k3s is installed from a pinned binary verified
// against the checksum compiled into k8smatic, with a k8smatic-owned
// systemd unit and config file.
package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jgermade/k8smatic/internal/k3s"
	"github.com/jgermade/k8smatic/internal/preflight"
	"github.com/jgermade/k8smatic/internal/remote"
)

// Options configures Init.
type Options struct {
	// Host is how this machine reaches the server: it goes into the API
	// certificate (tls-san) and the kubeconfig server URL.
	Host string
	// TLSSANs are extra names for the API server certificate.
	TLSSANs []string
	// K3sVersion is a pinned version; default k3s.DefaultVersion.
	K3sVersion string
	// UpstreamDNS replaces the host's resolv.conf for CoreDNS. Required when
	// the host only lists a local resolver.
	UpstreamDNS []string
	// Confirm is asked before firewall changes; nil or false aborts them.
	Confirm func(prompt string) bool
	// Out receives progress messages.
	Out io.Writer
	// ReadyTimeout bounds the wait for the API server; default 5 minutes.
	ReadyTimeout time.Duration
	// PollInterval between readiness checks; default 3 seconds.
	PollInterval time.Duration
}

// ErrNotReady means preflight failed; the report explains why.
var ErrNotReady = errors.New("host is not ready for k3s: see the preflight report")

// ErrAborted means the user declined a confirmation.
var ErrAborted = errors.New("aborted: firewall changes were not confirmed")

// Result is what Init produced.
type Result struct {
	Report     preflight.Report
	Steps      []string // descriptions of the steps that ran
	Kubeconfig string   // rewritten for use from this machine
}

// host wraps a runner with the privilege prefix the host needs.
type host struct {
	r    remote.Runner
	sudo bool
}

func (h host) cmd(script string) string {
	if h.sudo {
		return "sudo -n sh -c " + shellQuote(script)
	}
	return "sh -c " + shellQuote(script)
}

// run executes a script with privileges and fails on a non-zero exit.
func (h host) run(ctx context.Context, script string) (string, error) {
	return h.runInput(ctx, script, nil)
}

func (h host) runInput(ctx context.Context, script string, input []byte) (string, error) {
	res, err := h.r.RunInput(ctx, h.cmd(script), input)
	if err != nil {
		return "", err
	}
	if !res.OK() {
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = strings.TrimSpace(res.Stdout)
		}
		return res.Stdout, fmt.Errorf("exit status %d: %s", res.ExitCode, msg)
	}
	return res.Stdout, nil
}

// writeFile atomically replaces path with content and mode.
func (h host) writeFile(ctx context.Context, path, mode, content string) error {
	dir := path[:strings.LastIndex(path, "/")]
	script := fmt.Sprintf(`set -e
mkdir -p %[1]s
tmp=$(mktemp %[2]s.XXXXXX)
trap 'rm -f "$tmp"' EXIT
cat > "$tmp"
chmod %[3]s "$tmp"
mv "$tmp" %[2]s
trap - EXIT`, shellQuote(dir), shellQuote(path), mode)
	_, err := h.runInput(ctx, script, []byte(content))
	return err
}

// state is what is already installed on the host.
type state struct {
	binarySHA  string
	config     string
	resolvConf string
	unit       string
	active     bool
	enabled    bool
}

const stateScript = `sha256sum ` + k3s.BinaryPath + ` 2>/dev/null | cut -d' ' -f1
echo '--k8smatic--'
cat ` + k3s.ConfigPath + ` 2>/dev/null
echo '--k8smatic--'
cat ` + k3s.ResolvConfPath + ` 2>/dev/null
echo '--k8smatic--'
cat ` + k3s.UnitPath + ` 2>/dev/null
echo '--k8smatic--'
systemctl is-active k3s 2>/dev/null
echo '--k8smatic--'
systemctl is-enabled k3s 2>/dev/null
true`

func readState(ctx context.Context, h host) (state, error) {
	out, err := h.run(ctx, stateScript)
	if err != nil {
		return state{}, fmt.Errorf("reading k3s state: %w", err)
	}
	parts := strings.Split(out, "--k8smatic--\n")
	if len(parts) != 6 {
		return state{}, errors.New("reading k3s state: unexpected output")
	}
	return state{
		binarySHA:  strings.TrimSpace(parts[0]),
		config:     parts[1],
		resolvConf: parts[2],
		unit:       parts[3],
		active:     strings.TrimSpace(parts[4]) == "active",
		enabled:    strings.TrimSpace(parts[5]) == "enabled",
	}, nil
}

// step is one planned change.
type step struct {
	desc     string
	firewall bool
	restarts bool // the k3s service must (re)start afterwards
	run      func(ctx context.Context) error
}

// Init prepares the host and installs or updates k3s.
func Init(ctx context.Context, r remote.Runner, opts Options) (Result, error) {
	opts.defaults()
	out := opts.Out
	res := Result{}

	release, err := k3s.Lookup(opts.K3sVersion)
	if err != nil {
		return res, err
	}

	fmt.Fprintln(out, "Running preflight checks...")
	facts, err := preflight.Probe(ctx, r)
	if err != nil {
		return res, err
	}
	res.Report = preflight.Evaluate(facts)
	if res.Report.Failed() {
		return res, ErrNotReady
	}
	artifact, err := release.Artifact(facts["arch"])
	if err != nil {
		return res, err
	}
	if facts.LoopbackResolver() && len(opts.UpstreamDNS) == 0 {
		return res, fmt.Errorf("the host only uses a local DNS resolver (%s), which would make CoreDNS loop: "+
			"pass --upstream-dns with the servers it should forward to", strings.Join(facts.List("nameservers"), ", "))
	}

	h := host{r: r, sudo: facts["sudo"] == "yes"}
	st, err := readState(ctx, h)
	if err != nil {
		return res, err
	}
	steps := plan(h, facts, st, opts, artifact)

	var firewall []string
	for _, s := range steps {
		if s.firewall {
			firewall = append(firewall, s.desc)
		}
	}
	if len(firewall) > 0 {
		prompt := "The host firewall needs these changes:\n  - " + strings.Join(firewall, "\n  - ") + "\nApply them?"
		if opts.Confirm == nil || !opts.Confirm(prompt) {
			return res, ErrAborted
		}
	}

	restart := false
	for _, s := range steps {
		fmt.Fprintf(out, "→ %s\n", s.desc)
		if err := s.run(ctx); err != nil {
			return res, fmt.Errorf("%s: %w", s.desc, err)
		}
		res.Steps = append(res.Steps, s.desc)
		restart = restart || s.restarts
	}

	if err := ensureService(ctx, h, st, restart, out, &res); err != nil {
		return res, err
	}
	if err := waitReady(ctx, h, opts); err != nil {
		return res, err
	}

	raw, err := h.run(ctx, "cat "+k3s.KubeconfigPath)
	if err != nil {
		return res, fmt.Errorf("reading kubeconfig: %w", err)
	}
	res.Kubeconfig = raw
	if len(res.Steps) == 0 {
		fmt.Fprintln(out, "Nothing to change: k3s is installed and up to date.")
	}
	return res, nil
}

func (o *Options) defaults() {
	if o.K3sVersion == "" {
		o.K3sVersion = k3s.DefaultVersion
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	if o.ReadyTimeout == 0 {
		o.ReadyTimeout = 5 * time.Minute
	}
	if o.PollInterval == 0 {
		o.PollInterval = 3 * time.Second
	}
}

// plan lists the steps whose result is not already in place.
func plan(h host, facts preflight.Facts, st state, opts Options, artifact k3s.Artifact) []step {
	var steps []step

	steps = append(steps, firewallSteps(h, facts)...)

	cfg := k3s.Config{TLSSANs: append([]string{opts.Host}, opts.TLSSANs...)}
	if len(opts.UpstreamDNS) > 0 {
		cfg.ResolvConf = k3s.ResolvConfPath
		resolv := k3s.ResolvConf(opts.UpstreamDNS)
		if st.resolvConf != resolv {
			steps = append(steps, step{
				desc:     "write " + k3s.ResolvConfPath + " (upstream DNS " + strings.Join(opts.UpstreamDNS, ", ") + ")",
				restarts: true,
				run:      func(ctx context.Context) error { return h.writeFile(ctx, k3s.ResolvConfPath, "0644", resolv) },
			})
		}
	}
	if config := cfg.ConfigYAML(); st.config != config {
		steps = append(steps, step{
			desc:     "write " + k3s.ConfigPath,
			restarts: true,
			run:      func(ctx context.Context) error { return h.writeFile(ctx, k3s.ConfigPath, "0600", config) },
		})
	}
	if st.binarySHA != artifact.SHA256 {
		steps = append(steps, step{
			desc:     "install k3s " + opts.K3sVersion + " (sha256 verified)",
			restarts: true,
			run:      func(ctx context.Context) error { return installBinary(ctx, h, facts["downloader"], artifact) },
		})
	}
	if st.unit != k3s.SystemdUnit {
		steps = append(steps, step{
			desc:     "write " + k3s.UnitPath,
			restarts: true,
			run: func(ctx context.Context) error {
				if err := h.writeFile(ctx, k3s.UnitPath, "0644", k3s.SystemdUnit); err != nil {
					return err
				}
				_, err := h.run(ctx, "systemctl daemon-reload")
				return err
			},
		})
	}
	return steps
}

// installBinary downloads the k3s binary next to its destination, verifies
// the pinned checksum and moves it into place.
func installBinary(ctx context.Context, h host, downloader string, a k3s.Artifact) error {
	fetch := "curl -fsSL --retry 3 -o \"$tmp\" " + shellQuote(a.URL)
	if downloader == "wget" {
		fetch = "wget -q -O \"$tmp\" " + shellQuote(a.URL)
	}
	script := `set -e
tmp=$(mktemp ` + k3s.BinaryPath + `.XXXXXX)
trap 'rm -f "$tmp"' EXIT
` + fetch + `
echo ` + shellQuote(a.SHA256+"  ") + `"$tmp" | sha256sum -c - >/dev/null
chmod 0755 "$tmp"
mv "$tmp" ` + k3s.BinaryPath + `
trap - EXIT`
	_, err := h.run(ctx, script)
	return err
}

// Networks k3s uses for pods and services; host firewalls must let them in.
const (
	podCIDR     = "10.42.0.0/16"
	serviceCIDR = "10.43.0.0/16"
)

// firewallSteps opens what a single-node k3s server needs, following the
// k3s documentation for ufw and firewalld. The commands are idempotent.
func firewallSteps(h host, facts preflight.Facts) []step {
	var steps []step
	if facts["ufw"] == "active" {
		rules := []string{
			"ufw allow 6443/tcp",
			"ufw allow 80/tcp",
			"ufw allow 443/tcp",
			"ufw allow from " + podCIDR + " to any",
			"ufw allow from " + serviceCIDR + " to any",
		}
		steps = append(steps, step{
			desc:     "ufw: allow 6443/tcp (API), 80/tcp and 443/tcp (ingress), traffic from " + podCIDR + " and " + serviceCIDR,
			firewall: true,
			run: func(ctx context.Context) error {
				_, err := h.run(ctx, "set -e\n"+strings.Join(rules, "\n"))
				return err
			},
		})
	}
	if facts["firewalld"] == "running" {
		rules := []string{
			"firewall-cmd --permanent --add-port=6443/tcp",
			"firewall-cmd --permanent --add-port=80/tcp",
			"firewall-cmd --permanent --add-port=443/tcp",
			"firewall-cmd --permanent --zone=trusted --add-source=" + podCIDR,
			"firewall-cmd --permanent --zone=trusted --add-source=" + serviceCIDR,
			"firewall-cmd --reload",
		}
		steps = append(steps, step{
			desc:     "firewalld: open 6443/tcp (API), 80/tcp and 443/tcp (ingress), trust " + podCIDR + " and " + serviceCIDR,
			firewall: true,
			run: func(ctx context.Context) error {
				_, err := h.run(ctx, "set -e\n"+strings.Join(rules, "\n"))
				return err
			},
		})
	}
	return steps
}

// ensureService enables k3s and starts it, or restarts it when something it
// depends on changed while it was running.
func ensureService(ctx context.Context, h host, st state, changed bool, out io.Writer, res *Result) error {
	var desc, script string
	switch {
	case st.active && changed:
		desc, script = "restart k3s", "systemctl enable k3s && systemctl restart k3s"
	case !st.active:
		desc, script = "start k3s", "systemctl enable --now k3s"
	case !st.enabled:
		desc, script = "enable k3s at boot", "systemctl enable k3s"
	default:
		return nil
	}
	fmt.Fprintf(out, "→ %s\n", desc)
	if _, err := h.run(ctx, script); err != nil {
		return fmt.Errorf("%s: %w", desc, err)
	}
	res.Steps = append(res.Steps, desc)
	return nil
}

// waitReady polls the API server until it reports ready, then waits for the
// node to become Ready.
func waitReady(ctx context.Context, h host, opts Options) error {
	fmt.Fprintln(opts.Out, "Waiting for the API server...")
	ctx, cancel := context.WithTimeout(ctx, opts.ReadyTimeout)
	defer cancel()
	for {
		out, err := h.run(ctx, k3s.BinaryPath+" kubectl get --raw=/readyz 2>/dev/null")
		if err == nil && strings.TrimSpace(out) == "ok" {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("k3s API server not ready after %s: check `journalctl -u k3s` on the host", opts.ReadyTimeout)
		case <-time.After(opts.PollInterval):
		}
	}
	if _, err := h.run(ctx, k3s.BinaryPath+" kubectl wait --for=condition=Ready nodes --all --timeout=120s"); err != nil {
		return fmt.Errorf("waiting for the node to be Ready: %w", err)
	}
	fmt.Fprintln(opts.Out, "k3s is ready.")
	return nil
}

// shellQuote quotes s for POSIX sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
