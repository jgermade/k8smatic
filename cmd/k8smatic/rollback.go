package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/stack"
)

func runRollback(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("rollback", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("f", "stack.yaml", "stack file")
	kubeconfig := fs.String("kubeconfig", "", "kubeconfig (default: the one k8smatic init saved for the stack's cluster)")
	to := fs.Int("to", 0, "revision to go back to (default: the last good one before the current)")
	list := fs.Bool("list", false, "list the release's revisions instead of rolling back")
	asJSON := fs.Bool("json", false, "with --list, print the revisions as JSON")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k8smatic rollback [flags] <namespace/name>\n\n"+
			"Puts a release of the stack back to an earlier revision, for when an upgrade\n"+
			"went wrong. It is temporary: the stack file stays the source of truth, so the\n"+
			"next `k8smatic apply` returns the release to what the file says. To keep the\n"+
			"old version, change the stack file.\n\nFlags:\n")
		fs.PrintDefaults()
	}
	// Flags may come before or after the release.
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			if err == flag.ErrHelp {
				return 0
			}
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if len(pos) != 1 || strings.Count(pos[0], "/") != 1 {
		fs.Usage()
		return 2
	}
	id := pos[0]
	fail := func(err error) int { fmt.Fprintf(stderr, "error: %v\n", err); return 1 }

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

	if *list {
		revs, err := apply.History(h, s, id)
		if err != nil {
			return fail(err)
		}
		if *asJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(revs); err != nil {
				return fail(err)
			}
			return 0
		}
		apply.WriteHistory(stdout, revs)
		return 0
	}

	res, err := apply.Rollback(ctx, h, s, id, apply.RollbackOptions{To: *to})
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "%-40s rolled back from revision %d to revision %d (now revision %d)\n", res.ID, res.From, res.To, res.Revision)
	fmt.Fprintf(stderr, "\nWarning: this rollback is temporary.\n"+
		"The next `k8smatic apply` returns %s to what the stack file says (%s).\n"+
		"To keep this version, change the stack file.\n", res.ID, *file)
	return 0
}
