package main

import (
	"bytes"
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestCLIDocsAreComplete keeps docs/cli.md in step with the commands: every
// command of the usage text has a section and every flag of its -h output is
// documented in that section.
func TestCLIDocsAreComplete(t *testing.T) {
	data, err := os.ReadFile("../../docs/cli.md")
	if err != nil {
		t.Fatal(err)
	}
	sections := map[string]string{}
	for _, part := range strings.Split(string(data), "\n## ")[1:] {
		title, body, _ := strings.Cut(part, "\n")
		for _, name := range strings.Split(title, ", ") {
			sections[name] = body
		}
	}
	commandRE := regexp.MustCompile(`(?m)^  ([a-z]+) {2,}`)
	flagRE := regexp.MustCompile(`(?m)^  -([a-z0-9-]+)`)
	for _, m := range commandRE.FindAllStringSubmatch(usage, -1) {
		cmd := m[1]
		body, ok := sections[cmd]
		if !ok {
			t.Errorf("docs/cli.md has no section for %q", cmd)
			continue
		}
		if cmd == "version" || cmd == "help" {
			continue
		}
		var stdout, stderr bytes.Buffer
		run(context.Background(), []string{cmd, "-h"}, &stdout, &stderr)
		flags := flagRE.FindAllStringSubmatch(stderr.String(), -1)
		if len(flags) == 0 {
			t.Errorf("%s -h lists no flags:\n%s", cmd, stderr.String())
		}
		for _, f := range flags {
			if !strings.Contains(body, "`--"+f[1]) {
				t.Errorf("docs/cli.md: %s does not document --%s", cmd, f[1])
			}
		}
	}
}
