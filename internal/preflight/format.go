package preflight

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
)

// WriteText prints the report as an aligned table, hints indented below.
func WriteText(w io.Writer, host string, r Report) error {
	fmt.Fprintf(w, "Preflight for %s\n\n", host)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	counts := map[Status]int{}
	for _, f := range r.Findings {
		counts[f.Status]++
		fmt.Fprintf(tw, "%s\t%s\t%s\n", strings.ToUpper(string(f.Status)), f.Check, f.Detail)
		if f.Hint != "" && (f.Status == Fail || f.Status == Warn) {
			fmt.Fprintf(tw, "\t\t↳ %s\n", f.Hint)
		}
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "\n%d passed, %d warnings, %d failed\n", counts[Pass], counts[Warn], counts[Fail])
	return err
}

// WriteJSON prints the report as JSON.
func WriteJSON(w io.Writer, host string, r Report) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(struct {
		Host   string `json:"host"`
		Failed bool   `json:"failed"`
		Report
	}{host, r.Failed(), r})
}
