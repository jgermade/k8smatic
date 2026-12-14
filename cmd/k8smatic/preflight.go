package main

import (
	"context"
	"flag"
	"fmt"
	"io"

	"github.com/jgermade/k8smatic/internal/preflight"
	"github.com/jgermade/k8smatic/internal/remote"
)

// runner is a remote.Runner that holds a connection.
type runner interface {
	remote.Runner
	Close() error
}

// dial connects to a host; replaced in tests.
var dial = func(ctx context.Context, cfg remote.SSHConfig) (runner, error) {
	return remote.DialSSH(ctx, cfg)
}

// localRunner runs commands on this machine; replaced in tests so they never
// touch the machine running them.
var localRunner = func() runner { return remote.Local{} }

// stringList is a repeatable string flag.
type stringList []string

func (s *stringList) String() string     { return fmt.Sprint(*s) }
func (s *stringList) Set(v string) error { *s = append(*s, v); return nil }

func runPreflight(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("preflight", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var identities stringList
	fs.Var(&identities, "i", "private key file (repeatable); default: ssh-agent and ~/.ssh/id_*")
	knownHosts := fs.String("known-hosts", "", "known_hosts file (default ~/.ssh/known_hosts)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic preflight [flags] [user@]host[:port]\n\n"+
			"Checks whether a host is ready for k3s. Read-only: nothing on the host is changed.\n"+
			"Exit status: 0 ready (warnings allowed), 1 not ready or unreachable, 2 usage.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	target := fs.Arg(0)
	cfg, err := remote.ParseTarget(target)
	if err != nil {
		fmt.Fprintf(stderr, "invalid target %q: %v\n", target, err)
		return 2
	}
	cfg.IdentityFiles = identities
	cfg.KnownHostsFile = *knownHosts

	conn, err := dial(ctx, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	defer conn.Close()

	report, err := preflight.Run(ctx, conn)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		err = preflight.WriteJSON(stdout, cfg.Host, report)
	} else {
		err = preflight.WriteText(stdout, cfg.Host, report)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if report.Failed() {
		return 1
	}
	return 0
}
