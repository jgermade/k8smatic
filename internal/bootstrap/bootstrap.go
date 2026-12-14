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

	"github.com/jgermade/k8smatic/internal/helmcli"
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
	// K3sVersion is a pinned version. Empty means the installed version for
	// an adopted k3s and k3s.DefaultVersion otherwise.
	K3sVersion string
	// UpstreamDNS replaces the host's resolv.conf for CoreDNS. Required when
	// the host only lists a local resolver.
	UpstreamDNS []string
	// TakeOver adopts a k3s that k8smatic did not install without asking.
	// Without it Init shows what it found and what it would change, and asks
	// Confirm. Adopting keeps the k3s settings, its version and the bundled
	// Traefik; k8smatic writes its own unit and config holding them.
	TakeOver bool
	// HelmCLI installs the helm command line tool (pinned, sha256 verified)
	// for manual use. A helm k8smatic installed before keeps being updated;
	// one installed some other way is never touched.
	HelmCLI bool
	// Confirm is asked before adopting a k3s and before firewall changes;
	// nil or false aborts them.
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

// ErrForeignK3s means the host runs a k3s that k8smatic did not install.
var ErrForeignK3s = errors.New("this host already runs a k3s that k8smatic did not install")

// ForeignError is ErrForeignK3s with the changes Init would have made.
type ForeignError struct {
	Changes []string
}

func (e *ForeignError) Error() string {
	return ErrForeignK3s.Error() + " and adopting it was not confirmed. " +
		"Adopting keeps its settings, version and bundled Traefik; init would:\n  - " +
		strings.Join(e.Changes, "\n  - ") +
		"\nPass --take-over-k3s to adopt it without asking, or leave the host alone and use " +
		"`k8smatic ui` and `k8smatic apply` with --kubeconfig."
}

func (e *ForeignError) Unwrap() error { return ErrForeignK3s }

// foreign reports whether the host has a k3s without k8smatic's marker in
// its unit or config.
func (st state) foreign() bool {
	present := st.binarySHA != "" || st.unit != "" || st.active
	managed := strings.Contains(st.unit, k3s.ManagedMarker) || strings.Contains(st.config, k3s.ManagedMarker)
	return present && !managed
}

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

	if opts.K3sVersion != "" {
		if _, err := k3s.Lookup(opts.K3sVersion); err != nil {
			return res, err
		}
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
	if facts.LoopbackResolver() && len(opts.UpstreamDNS) == 0 {
		return res, fmt.Errorf("the host only uses a local DNS resolver (%s), which would make CoreDNS loop: "+
			"pass --upstream-dns with the servers it should forward to", strings.Join(facts.List("nameservers"), ", "))
	}

	h := host{r: r, sudo: facts["sudo"] == "yes"}
	st, err := readState(ctx, h)
	if err != nil {
		return res, err
	}
	foreign := st.foreign()
	var adopted *k3s.Adopted
	if foreign || strings.Contains(st.config, k3s.AdoptedMarker) {
		a, err := k3s.Adopt(st.config, st.unit)
		if err != nil {
			return res, fmt.Errorf("cannot adopt the installed k3s: %w", err)
		}
		adopted = &a
	}
	version, installed, err := pickVersion(ctx, h, facts["arch"], st, opts.K3sVersion, adopted != nil)
	if err != nil {
		return res, err
	}
	release, err := k3s.Lookup(version)
	if err != nil {
		return res, err
	}
	artifact, err := release.Artifact(facts["arch"])
	if err != nil {
		return res, err
	}
	opts.K3sVersion = version

	steps := plan(h, facts, st, opts, artifact, adopted)
	helmStep, err := planHelmCLI(ctx, h, facts, opts.HelmCLI, out)
	if err != nil {
		return res, err
	}
	if helmStep != nil {
		steps = append(steps, *helmStep)
	}
	if foreign && !opts.TakeOver {
		var changes []string
		for _, s := range steps {
			changes = append(changes, s.desc)
		}
		if opts.Confirm == nil || !opts.Confirm(adoptPrompt(installed, *adopted, changes)) {
			return res, &ForeignError{Changes: changes}
		}
	}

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
	kubeconfigPath := k3s.KubeconfigPath
	if adopted != nil {
		kubeconfigPath = adopted.KubeconfigPath()
	}
	if err := waitReady(ctx, h, opts, kubeconfigPath); err != nil {
		return res, err
	}

	raw, err := h.run(ctx, "cat "+shellQuote(kubeconfigPath))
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
func plan(h host, facts preflight.Facts, st state, opts Options, artifact k3s.Artifact, adopted *k3s.Adopted) []step {
	var steps []step

	steps = append(steps, firewallSteps(h, facts)...)

	if st.foreign() {
		steps = append(steps, step{
			desc: "back up the original k3s config and unit to " + k3s.BackupDir,
			run:  func(ctx context.Context) error { _, err := h.run(ctx, backupScript); return err },
		})
	}

	cfg := k3s.Config{TLSSANs: append([]string{opts.Host}, opts.TLSSANs...), Adopted: adopted}
	if adopted != nil {
		cfg.TLSSANs = dedup(append(cfg.TLSSANs, adopted.TLSSANs...))
		cfg.ResolvConf = adopted.ResolvConf
	}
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

// backupScript copies the config and unit of a foreign k3s once; a backup
// that exists is never overwritten.
var backupScript = `set -e
d=` + k3s.BackupDir + `
if [ ! -e "$d/adopted" ]; then
  mkdir -p "$d"
  chmod 0700 "$d"
  if [ -e ` + k3s.ConfigPath + ` ]; then cp -p ` + k3s.ConfigPath + ` "$d/config.yaml"; fi
  if [ -e ` + k3s.UnitPath + ` ]; then cp -p ` + k3s.UnitPath + ` "$d/k3s.service"; fi
  touch "$d/adopted"
fi`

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
func waitReady(ctx context.Context, h host, opts Options, kubeconfig string) error {
	kubectl := k3s.BinaryPath + " kubectl"
	if kubeconfig != k3s.KubeconfigPath {
		kubectl += " --kubeconfig " + shellQuote(kubeconfig)
	}
	fmt.Fprintln(opts.Out, "Waiting for the API server...")
	ctx, cancel := context.WithTimeout(ctx, opts.ReadyTimeout)
	defer cancel()
	for {
		out, err := h.run(ctx, kubectl+" get --raw=/readyz 2>/dev/null")
		if err == nil && strings.TrimSpace(out) == "ok" {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("k3s API server not ready after %s: check `journalctl -u k3s` on the host", opts.ReadyTimeout)
		case <-time.After(opts.PollInterval):
		}
	}
	if _, err := h.run(ctx, kubectl+" wait --for=condition=Ready nodes --all --timeout=120s"); err != nil {
		return fmt.Errorf("waiting for the node to be Ready: %w", err)
	}
	fmt.Fprintln(opts.Out, "k3s is ready.")
	return nil
}

// shellQuote quotes s for POSIX sh.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// pickVersion decides which k3s version to install and reports the
// installed one ("" when there is none or it is unknown). An adopted k3s
// keeps its version unless one is requested; changes must be upgrades of at
// most one minor.
func pickVersion(ctx context.Context, h host, arch string, st state, requested string, adopted bool) (version, installed string, err error) {
	pinned := false
	if r, ok := k3s.ReleaseFor(arch, st.binarySHA); ok {
		installed, pinned = r.Version, true
	} else if st.binarySHA != "" {
		out, _ := h.run(ctx, k3s.BinaryPath+" --version 2>/dev/null | head -n1")
		if v, ok := k3s.ParseVersion(out); ok {
			installed = fmt.Sprintf("v%d.%d.%d", v.Major, v.Minor, v.Patch)
		}
	}
	switch {
	case requested != "":
		version = requested
	case !adopted:
		version = k3s.DefaultVersion
	case st.binarySHA == "":
		return "", installed, fmt.Errorf("no k3s binary at %s: k8smatic can only adopt a k3s installed there", k3s.BinaryPath)
	case !pinned:
		shown := installed
		if shown == "" {
			shown = "unknown version"
		}
		return "", installed, fmt.Errorf("the installed k3s (%s) is not a build this k8smatic pins (%s): "+
			"pass --k3s-version with one of them to upgrade it, or upgrade k3s to one of them first",
			shown, strings.Join(k3s.Versions(), ", "))
	default:
		version = installed
	}
	if st.binarySHA != "" && version != installed {
		switch {
		case installed != "":
			if err := k3s.CheckUpgrade(installed, version); err != nil {
				return "", installed, err
			}
		case adopted:
			return "", installed, fmt.Errorf("cannot tell which k3s version is installed at %s, "+
				"so k8smatic cannot check that %s is a safe upgrade", k3s.BinaryPath, version)
		}
	}
	return version, installed, nil
}

// adoptPrompt explains what adopting a foreign k3s keeps and changes.
func adoptPrompt(installed string, a k3s.Adopted, changes []string) string {
	var b strings.Builder
	b.WriteString("This host already runs a k3s that k8smatic did not install")
	if installed != "" {
		b.WriteString(" (" + installed + ")")
	}
	b.WriteString(".\nk8smatic can adopt it and keep its settings:\n")
	kept := a.Summary()
	if len(a.TLSSANs) > 0 {
		kept = append(kept, "tls-san: "+strings.Join(a.TLSSANs, ", ")+" (plus k8smatic's)")
	}
	if len(kept) == 0 {
		kept = []string{"(no custom settings)"}
	}
	b.WriteString("  - " + strings.Join(kept, "\n  - ") + "\n")
	if a.KeepsTraefik() {
		b.WriteString("The bundled Traefik stays enabled; the k8smatic stack uses it.\n")
	}
	if len(changes) > 0 {
		b.WriteString("init would:\n  - " + strings.Join(changes, "\n  - ") + "\n")
		b.WriteString("and restart the k3s service (running pods keep running).\n")
	}
	b.WriteString("Adopt it?")
	return b.String()
}

func dedup(items []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, s := range items {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// helmCLIState is what the host has of the helm CLI.
type helmCLIState struct {
	marker  string // version k8smatic recorded when it installed it; "" if it did not
	path    string // `command -v helm`: the helm that runs, wherever it is
	version string // its `helm version --short`
	ours    bool   // helmcli.BinaryPath exists
}

// helmState reads the helm CLI state. It looks for helm in the whole PATH, so
// a helm from a package manager or snap is found too.
func helmState(ctx context.Context, h host) (helmCLIState, error) {
	const sep = "echo '--k8smatic-helm--'; "
	out, err := h.run(ctx, "cat "+helmcli.MarkerPath+" 2>/dev/null; "+sep+
		"command -v helm 2>/dev/null; "+sep+
		"helm version --short 2>/dev/null | head -n 1; "+sep+
		"test -e "+helmcli.BinaryPath+" && echo present; true")
	if err != nil {
		return helmCLIState{}, fmt.Errorf("reading the helm CLI state: %w", err)
	}
	parts := strings.Split(out, "--k8smatic-helm--")
	for len(parts) < 4 {
		parts = append(parts, "")
	}
	return helmCLIState{
		marker:  strings.TrimSpace(parts[0]),
		path:    strings.TrimSpace(parts[1]),
		version: strings.TrimSpace(parts[2]),
		ours:    strings.TrimSpace(parts[3]) == "present",
	}, nil
}

// planHelmCLI returns the step that installs or updates the helm CLI, or nil.
// A helm k8smatic installed (marker present) is kept at the pinned version;
// any other helm, wherever it is, is left alone and nothing is installed
// next to it, so it is never shadowed in the PATH.
func planHelmCLI(ctx context.Context, h host, facts preflight.Facts, want bool, out io.Writer) (*step, error) {
	st, err := helmState(ctx, h)
	if err != nil {
		return nil, err
	}
	mine := st.marker != ""
	switch {
	case !mine && !want:
		return nil, nil
	case !mine && (st.path != "" || st.ours):
		where := st.path
		if where == "" {
			where = helmcli.BinaryPath
		}
		version := st.version
		if version == "" {
			version = "of unknown version"
		}
		fmt.Fprintf(out, "helm %s is already installed at %s (not by k8smatic): leaving it as is. "+
			"It works with k8smatic's releases.\n", version, where)
		return nil, nil
	case mine && st.path != "" && st.path != helmcli.BinaryPath:
		fmt.Fprintf(out, "Note: %s comes before k8smatic's %s in the PATH.\n", st.path, helmcli.BinaryPath)
	}
	if mine && st.marker == helmcli.Version && st.ours {
		return nil, nil
	}
	a, err := helmcli.For(facts["arch"])
	if err != nil {
		return nil, err
	}
	return &step{
		desc: "install the helm CLI " + helmcli.Version + " (sha256 verified)",
		run:  func(ctx context.Context) error { _, err := h.run(ctx, helmScript(facts["downloader"], a)); return err },
	}, nil
}

// helmScript downloads the helm tarball, checks the pinned checksum, puts
// the binary in place and records that k8smatic installed it.
func helmScript(downloader string, a helmcli.Artifact) string {
	fetch := "curl -fsSL --retry 3 -o \"$tmp/helm.tgz\" " + shellQuote(a.URL)
	if downloader == "wget" {
		fetch = "wget -q -O \"$tmp/helm.tgz\" " + shellQuote(a.URL)
	}
	marker := helmcli.MarkerPath
	return `set -e
command -v tar >/dev/null 2>&1 || { echo "tar is needed to install the helm CLI" >&2; exit 1; }
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
` + fetch + `
echo ` + shellQuote(a.SHA256+"  ") + `"$tmp/helm.tgz" | sha256sum -c - >/dev/null
tar -xzf "$tmp/helm.tgz" -C "$tmp" ` + shellQuote(a.Member) + `
chmod 0755 "$tmp/` + a.Member + `"
mv "$tmp/` + a.Member + `" ` + helmcli.BinaryPath + `
mkdir -p ` + marker[:strings.LastIndex(marker, "/")] + `
echo ` + shellQuote(helmcli.Version) + ` > ` + marker
}
