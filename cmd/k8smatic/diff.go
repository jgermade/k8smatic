package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/stack"
	"github.com/jgermade/k8smatic/internal/status"
)

// newObjects connects the diff to the cluster; replaced in tests.
var newObjects = func(kubeconfig, cache string) (apply.Objects, error) {
	cl, err := status.NewClients(kubeconfig, cache)
	if err != nil {
		return apply.Objects{}, err
	}
	return apply.Objects{Dynamic: cl.Dynamic, Mapper: cl.Mapper}, nil
}

func runDiff(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "stack.yaml", "stack file")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig (default: the one k8smatic init saved for the stack's cluster)")
	asJSON := fs.Bool("json", false, "print the changes as JSON")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic diff [flags]\n\n"+
			"Shows what `k8smatic apply` would change, object by object: what it would create,\n"+
			"update (including manual edits it would undo) and delete. Charts are rendered as\n"+
			"apply renders them and every change is a server-side dry run: nothing changes.\n"+
			"Secret values are never shown.\n"+
			"Exit status: 0 no changes, 1 changes, 2 error.\n\nFlags:\n")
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
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 2 }

	s, err := stack.Load(*file)
	if err != nil {
		return fail(err)
	}
	if *kubeconfig == "" {
		if *kubeconfig, err = kubeconfigFor(s.Metadata.Name); err != nil {
			return fail(err)
		}
	}
	if _, err := os.Stat(*kubeconfig); errors.Is(err, os.ErrNotExist) {
		return fail(fmt.Errorf("no kubeconfig at %s: run k8smatic init for cluster %q or pass --kubeconfig", *kubeconfig, s.Metadata.Name))
	}
	cache, err := cacheDir()
	if err != nil {
		return fail(err)
	}
	h, err := newHelm(*kubeconfig, cache)
	if err != nil {
		return fail(err)
	}
	objs, err := newObjects(*kubeconfig, cache)
	if err != nil {
		return fail(err)
	}
	diffs, err := apply.Diff(ctx, h, objs, s, apply.DiffOptions{})
	if err != nil {
		return fail(err)
	}
	changed := false
	if *asJSON {
		for _, d := range diffs {
			changed = changed || d.Orphan || len(d.Changes) > 0
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(diffs); err != nil {
			return fail(err)
		}
	} else {
		changed = apply.WriteDiff(stdout, diffs)
	}
	if changed {
		return 1
	}
	return 0
}
