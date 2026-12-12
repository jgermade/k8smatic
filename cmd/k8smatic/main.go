// Command k8smatic bootstraps and manages Kubernetes clusters.
package main

import (
	"fmt"
	"io"
	"os"

	"github.com/jgermade/k8smatic/internal/version"
)

const usage = `k8smatic — from an empty host to a managed Kubernetes cluster.

Usage:
  k8smatic <command>

Commands:
  version   Print the version
  help      Show this help
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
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
