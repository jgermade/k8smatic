package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jgermade/k8smatic/internal/bootstrap"
	"github.com/jgermade/k8smatic/internal/helmcli"
	"github.com/jgermade/k8smatic/internal/k3s"
	"github.com/jgermade/k8smatic/internal/preflight"
	"github.com/jgermade/k8smatic/internal/remote"
	"github.com/jgermade/k8smatic/internal/stack"
)

// stdin is read for confirmations; replaced in tests.
var stdin io.Reader = os.Stdin

// configDir is where cluster files are stored; replaced in tests.
var configDir = func() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "k8smatic"), nil
}

var nameRE = stack.NameRE

// clusterName derives a default cluster name from the host.
func clusterName(host string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(host) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('-')
		}
	}
	name := strings.Trim(b.String(), "-")
	if len(name) > 63 {
		name = strings.Trim(name[:63], "-")
	}
	return name
}

func runInit(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var identities stringList
	fs.Var(&identities, "i", "private key file (repeatable); default: ssh-agent and ~/.ssh/id_*")
	knownHosts := fs.String("known-hosts", "", "known_hosts file (default ~/.ssh/known_hosts)")
	name := fs.String("name", "", "cluster name (default derived from the host)")
	version := fs.String("k3s-version", "", "k3s version to install (pinned: "+strings.Join(k3s.Versions(), ", ")+"; default: the installed one for an adopted k3s, else "+k3s.DefaultVersion+")")
	upstreamDNS := fs.String("upstream-dns", "", "comma-separated DNS servers for CoreDNS, when the host uses a local resolver")
	yes := fs.Bool("yes", false, "apply firewall changes without asking")
	helmCLI := fs.Bool("helm-cli", false, "also install the helm CLI "+helmcli.Version+" (pinned, sha256 verified) for manual use; k8smatic itself embeds Helm")
	local := fs.Bool("local", false, "install on this machine instead of over SSH (run as root on the server)")
	takeOver := fs.Bool("take-over-k3s", false, "adopt a k3s that k8smatic did not install without asking (its settings, version and Traefik are kept)")
	file := fs.String("f", "", "stack file: read the target, name and k3s settings from its cluster section")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic init [flags] [user@]host[:port]\n       k8smatic init -f stack.yaml [flags]\n       k8smatic init --local [flags]\n\n"+
			"Installs or updates k3s on a host over SSH. Idempotent: re-running it changes\n"+
			"only what differs. Runs preflight first and asks before firewall changes.\n"+
			"A k3s installed another way is adopted after asking: its settings, version and\n"+
			"bundled Traefik are kept. To manage such a cluster without touching the host,\n"+
			"use `k8smatic ui --kubeconfig` or `k8smatic apply --kubeconfig` instead.\n"+
			"The kubeconfig is saved under the k8smatic config directory, never in ~/.kube.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })

	target := ""
	var sans []string
	if *file != "" {
		st, err := stack.Load(*file)
		if err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if st.Cluster == nil {
			fmt.Fprintf(stderr, "error: %s has no cluster section\n", *file)
			return 1
		}
		target, sans = st.Cluster.Host, st.Cluster.TLSSANs
		if !set["name"] {
			*name = st.Metadata.Name
		}
		if !set["k3s-version"] && st.Cluster.K3sVersion != "" {
			*version = st.Cluster.K3sVersion
		}
		if !set["upstream-dns"] && len(st.Cluster.UpstreamDNS) > 0 {
			*upstreamDNS = strings.Join(st.Cluster.UpstreamDNS, ",")
		}
	}
	var cfg remote.SSHConfig
	if *local {
		if fs.NArg() != 0 {
			fs.Usage()
			return 2
		}
		// The API server is reached on loopback from this machine.
		cfg.Host = "127.0.0.1"
		if *name == "" {
			*name = "local"
		}
	} else {
		switch {
		case fs.NArg() == 1:
			target = fs.Arg(0) // the command line wins over the stack file
		case fs.NArg() > 1 || target == "":
			fs.Usage()
			return 2
		}
		var err error
		if cfg, err = remote.ParseTarget(target); err != nil {
			fmt.Fprintf(stderr, "invalid target %q: %v\n", target, err)
			return 2
		}
		cfg.IdentityFiles = identities
		cfg.KnownHostsFile = *knownHosts
	}
	if *name == "" {
		*name = clusterName(cfg.Host)
	}
	if !nameRE.MatchString(*name) {
		fmt.Fprintf(stderr, "invalid cluster name %q: use lowercase letters, digits and dashes\n", *name)
		return 2
	}
	var dns []string
	for _, s := range strings.Split(*upstreamDNS, ",") {
		if s = strings.TrimSpace(s); s != "" {
			dns = append(dns, s)
		}
	}

	dir, err := configDir()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	kubeconfigPath := filepath.Join(dir, *name, "kubeconfig")
	if err := checkNameFree(kubeconfigPath, cfg.Host); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	conn := localRunner()
	if !*local {
		conn, err = dial(ctx, cfg)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer conn.Close()

	in := bufio.NewReader(stdin)
	res, err := bootstrap.Init(ctx, conn, bootstrap.Options{
		Host:        cfg.Host,
		TLSSANs:     sans,
		K3sVersion:  *version,
		UpstreamDNS: dns,
		TakeOver:    *takeOver,
		HelmCLI:     *helmCLI,
		Out:         stdout,
		Confirm: func(prompt string) bool {
			fmt.Fprintln(stdout, prompt)
			if *yes {
				fmt.Fprintln(stdout, "yes (--yes)")
				return true
			}
			fmt.Fprint(stdout, "[y/N] ")
			answer, _ := in.ReadString('\n')
			answer = strings.ToLower(strings.TrimSpace(answer))
			return answer == "y" || answer == "yes"
		},
	})
	if errors.Is(err, bootstrap.ErrNotReady) {
		_ = preflight.WriteText(stdout, cfg.Host, res.Report)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	kubeconfig, err := k3s.RewriteKubeconfig(res.Kubeconfig, cfg.Host, *name)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if err := writePrivate(kubeconfigPath, kubeconfig); err != nil {
		fmt.Fprintf(stderr, "error: saving kubeconfig: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "\nCluster %q is ready. Kubeconfig: %s\n\n  export KUBECONFIG=%s\n  kubectl get nodes\n",
		*name, kubeconfigPath, kubeconfigPath)
	return 0
}

// checkNameFree refuses to reuse a cluster name that points to another host.
func checkNameFree(path, host string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.Contains(string(data), "server: "+k3s.ServerURL(host)+"\n") {
		return fmt.Errorf("%s belongs to another server: choose a different --name", path)
	}
	return nil
}

// writePrivate writes a file readable only by the current user.
func writePrivate(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kubeconfig-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
