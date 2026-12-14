package status

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// WriteText prints the report as two tables, problems indented below.
func WriteText(w io.Writer, name string, r Report) error {
	fmt.Fprintf(w, "Cluster %s  %s  Kubernetes %s\n\n", name, r.Server, r.Version)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NODE\tSTATUS\tROLES\tVERSION")
	for _, n := range r.Nodes {
		state := "Ready"
		if !n.Ready {
			state = "NotReady"
		}
		roles := strings.Join(n.Roles, ",")
		if roles == "" {
			roles = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", n.Name, state, roles, n.Version)
	}
	if len(r.Nodes) == 0 {
		fmt.Fprintln(tw, "(no nodes)\t\t\t")
	}
	fmt.Fprintln(tw, "\t\t\t")
	fmt.Fprintln(tw, "RELEASE\tREVISION\tCHART\tHEALTH")
	for _, rel := range r.Releases {
		rev, chart := "-", "-"
		if rel.Revision > 0 {
			rev = fmt.Sprint(rel.Revision)
		}
		if rel.Chart != "" {
			chart = rel.Chart + "-" + rel.Version
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", rel.ID, rev, chart, rel.Health)
	}
	if len(r.Releases) == 0 {
		fmt.Fprintln(tw, "(no releases)\t\t\t")
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	var problems []string
	for _, n := range r.Nodes {
		for _, p := range n.Problems {
			problems = append(problems, "node "+n.Name+": "+p)
		}
	}
	for _, rel := range r.Releases {
		for _, p := range rel.Problems {
			problems = append(problems, rel.ID+": "+p)
		}
	}
	if len(r.Nodes) == 0 {
		problems = append(problems, "the cluster has no nodes")
	}
	if r.OK() {
		_, err := io.WriteString(w, "\nAll healthy.\n")
		return err
	}
	fmt.Fprintln(w, "\nProblems:")
	for _, p := range problems {
		fmt.Fprintf(w, "  - %s\n", p)
	}
	return nil
}

// WriteJSON prints the report as JSON.
func WriteJSON(w io.Writer, name string, r Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Cluster string `json:"cluster"`
		OK      bool   `json:"ok"`
		Report
	}{name, r.OK(), r})
}
