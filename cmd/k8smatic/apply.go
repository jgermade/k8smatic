package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/stack"
)

// newHelm builds the Helm client; replaced in tests.
var newHelm = apply.NewHelm

// cacheDir is where downloaded charts are kept; replaced in tests.
var cacheDir = func() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "k8smatic", "helm"), nil
}

// kubeconfigFor returns the kubeconfig k8smatic init saved for a cluster.
func kubeconfigFor(name string) (string, error) {
	dir, err := configDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name, "kubeconfig"), nil
}

func runApply(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "stack.yaml", "stack file")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig (default: the one k8smatic init saved for the stack's cluster)")
	prune := fs.Bool("prune", false, "uninstall releases of this stack that are no longer in the file")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic apply [flags]\n\n"+
			"Installs or upgrades the releases of a stack file, in dependency order.\n"+
			"Unchanged releases are skipped. Releases removed from the file are only\n"+
			"reported, unless --prune is given.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fs.Usage()
		return 2
	}

	s, err := stack.Load(*file)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *kubeconfig == "" {
		if *kubeconfig, err = kubeconfigFor(s.Metadata.Name); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}
	if _, err := os.Stat(*kubeconfig); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "error: no kubeconfig at %s: run k8smatic init for cluster %q or pass --kubeconfig\n",
			*kubeconfig, s.Metadata.Name)
		return 1
	}
	cache, err := cacheDir()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	h, err := newHelm(*kubeconfig, cache)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	objs, err := newObjects(*kubeconfig, cache)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Applying stack %q (%d releases)\n", s.Metadata.Name, len(s.Releases))
	if _, err := apply.Apply(ctx, h, s, apply.Options{Prune: *prune, Out: stdout, Objects: &objs}); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
