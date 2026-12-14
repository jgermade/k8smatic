package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jgermade/k8smatic/internal/stack"
	"github.com/jgermade/k8smatic/internal/status"
)

// newStatusClients connects to the cluster; replaced in tests.
var newStatusClients = status.NewClients

func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "", "stack file: compare the cluster with it (default: stack.yaml if it exists)")
	name := fs.String("name", "", "cluster name, to find its kubeconfig when no stack file is used")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig (default: the one k8smatic init saved for the cluster)")
	asJSON := fs.Bool("json", false, "print the report as JSON")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic status [flags]\n\n"+
			"Shows the nodes and Helm releases of a cluster with their health. With a stack\n"+
			"file, also reports missing releases, version differences and orphans.\n"+
			"Exit status: 0 all healthy, 1 problems found or cluster unreachable, 2 usage.\n\nFlags:\n")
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

	var s *stack.Stack
	path := *file
	if path == "" && *name == "" {
		if _, err := os.Stat("stack.yaml"); err == nil {
			path = "stack.yaml"
		}
	}
	if path != "" {
		var err error
		if s, err = stack.Load(path); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if *name == "" {
			*name = s.Metadata.Name
		}
	}
	if *kubeconfig == "" {
		if *name == "" {
			fmt.Fprintln(stderr, "error: pass -f stack.yaml, --name or --kubeconfig")
			return 2
		}
		var err error
		if *kubeconfig, err = kubeconfigFor(*name); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
	}
	if _, err := os.Stat(*kubeconfig); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(stderr, "error: no kubeconfig at %s: run k8smatic init or pass --kubeconfig\n", *kubeconfig)
		return 1
	}
	if *name == "" {
		*name = "(kubeconfig)"
	}
	cache, err := cacheDir()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	clients, err := newStatusClients(*kubeconfig, cache)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	report, err := status.Get(ctx, clients, s)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if *asJSON {
		err = status.WriteJSON(stdout, *name, report)
	} else {
		err = status.WriteText(stdout, *name, report)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if !report.OK() {
		return 1
	}
	return 0
}
