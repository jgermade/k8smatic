// Command k8smatic bootstraps and manages Kubernetes clusters.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/jgermade/k8smatic/internal/version"
)

const usage = `k8smatic — from an empty host to a managed Kubernetes cluster.

Usage:
  k8smatic <command> [flags]

Commands:
  preflight   Check whether a host is ready for k3s (read-only)
  init        Install or update k3s on a host (idempotent)
  diff        Show what apply would change, object by object (dry run)
  apply       Install, upgrade or repair the releases of a stack file
  rollback    Put a release back to an earlier revision (until the next apply)
  install     Deploy the web UI into the cluster, or update it
  uninstall   Remove the in-cluster web UI (and undo init --local)
  status      Show nodes and releases with their health
  ui          Serve the web UI on this machine
  serve       Serve the web UI from inside the cluster (used by install)
  version     Print the version
  help        Show this help

Run "k8smatic <command> -h" for the flags of a command.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "preflight":
		return runPreflight(ctx, args[1:], stdout, stderr)
	case "init":
		return runInit(ctx, args[1:], stdout, stderr)
	case "diff":
		return runDiff(ctx, args[1:], stdout, stderr)
	case "apply":
		return runApply(ctx, args[1:], stdout, stderr)
	case "rollback":
		return runRollback(ctx, args[1:], stdout, stderr)
	case "status":
		return runStatus(ctx, args[1:], stdout, stderr)
	case "ui":
		return runUI(ctx, args[1:], stdout, stderr)
	case "install":
		return runInstall(ctx, args[1:], stdout, stderr)
	case "uninstall":
		return runUninstall(ctx, args[1:], stdout, stderr)
	case "serve":
		return runServe(ctx, args[1:], stdout, stderr)
	case "version", "--version":
		fmt.Fprintln(stdout, version.Version)
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}
