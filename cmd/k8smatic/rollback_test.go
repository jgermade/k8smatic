package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jgermade/k8smatic/internal/apply"
)

func rollbackCmd(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"rollback"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestRollbackCommand(t *testing.T) {
	stackDir, configRoot, _ := setupApply(t)
	stackFile := filepath.Join(stackDir, "stack.yaml")
	kc := filepath.Join(configRoot, "home", "kubeconfig")
	os.MkdirAll(filepath.Dir(kc), 0o700)
	os.WriteFile(kc, []byte("apiVersion: v1\n"), 0o600)

	if code, _, errOut := rollbackCmd("-f", stackFile, "apps/web"); code != 1 || !strings.Contains(errOut, "not installed") {
		t.Fatalf("not installed: %d %s", code, errOut)
	}
	if code, _, errOut := applyCmd("-f", stackFile); code != 0 {
		t.Fatal(errOut)
	}
	// Second revision: change the chart's template.
	os.WriteFile(filepath.Join(stackDir, "charts", "web", "templates", "cm.yaml"),
		[]byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: web}\ndata: {v: \"2\"}\n"), 0o644)
	if code, out, errOut := applyCmd("-f", stackFile); code != 0 || !strings.Contains(out, "revision 2") {
		t.Fatal(out, errOut)
	}

	// Flags after the release work too.
	code, out, errOut := rollbackCmd("apps/web", "-f", stackFile)
	if code != 0 || !strings.Contains(out, "rolled back from revision 2 to revision 1 (now revision 3)") {
		t.Fatalf("rollback: %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(errOut, "temporary") || !strings.Contains(errOut, "k8smatic apply") {
		t.Errorf("no warning: %s", errOut)
	}

	code, out, _ = rollbackCmd("-f", stackFile, "--list", "apps/web")
	if code != 0 || !strings.Contains(out, "Rollback to 1") || !strings.HasPrefix(strings.Split(out, "\n")[1], "3 ") {
		t.Errorf("--list: %d\n%s", code, out)
	}
	code, out, _ = rollbackCmd("-f", stackFile, "--list", "--json", "apps/web")
	var revs []apply.Revision
	if err := json.Unmarshal([]byte(out), &revs); err != nil || code != 0 || len(revs) != 3 {
		t.Errorf("--json: %d %v %s", code, err, out)
	}

	if code, _, errOut := rollbackCmd("-f", stackFile, "--to", "3", "apps/web"); code != 1 || !strings.Contains(errOut, "current") {
		t.Errorf("--to current: %d %s", code, errOut)
	}
	if code, _, errOut := rollbackCmd("-f", stackFile, "apps/other"); code != 1 || !strings.Contains(errOut, "not in stack") {
		t.Errorf("unknown release: %d %s", code, errOut)
	}
}

func TestRollbackCommandUsage(t *testing.T) {
	setupApply(t)
	for _, args := range [][]string{{}, {"web"}, {"apps/web", "apps/db"}} {
		if code, _, _ := rollbackCmd(args...); code != 2 {
			t.Errorf("%v: code %d", args, code)
		}
	}
	if code, _, errOut := rollbackCmd("-h"); code != 0 || !strings.Contains(errOut, "temporary") {
		t.Errorf("-h: %d", code)
	}
}
