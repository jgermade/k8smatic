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

func diffCmd(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"diff"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestDiffCommand(t *testing.T) {
	stackDir, configRoot, got := setupApply(t)
	stackFile := filepath.Join(stackDir, "stack.yaml")

	if code, _, errOut := diffCmd("-f", stackFile); code != 2 || !strings.Contains(errOut, "k8smatic init") {
		t.Fatalf("missing kubeconfig: %d %s", code, errOut)
	}
	kc := filepath.Join(configRoot, "home", "kubeconfig")
	os.MkdirAll(filepath.Dir(kc), 0o700)
	os.WriteFile(kc, []byte("apiVersion: v1\n"), 0o600)

	code, out, errOut := diffCmd("-f", stackFile)
	if code != 1 || !strings.Contains(out, "install: 1 to create") || !strings.Contains(out, "# create ConfigMap apps/web") {
		t.Fatalf("diff: %d\n%s\n%s", code, out, errOut)
	}
	if *got != kc {
		t.Errorf("kubeconfig = %s, want %s", *got, kc)
	}

	code, out, _ = diffCmd("-f", stackFile, "--json")
	var diffs []apply.ReleaseDiff
	if err := json.Unmarshal([]byte(out), &diffs); err != nil || code != 1 {
		t.Fatalf("--json: %d %v\n%s", code, err, out)
	}
	if len(diffs) != 1 || diffs[0].ID != "apps/web" || !diffs[0].Install || diffs[0].Changes[0].Action != apply.Create {
		t.Errorf("--json: %+v", diffs)
	}
}

func TestDiffCommandErrors(t *testing.T) {
	stackDir, _, _ := setupApply(t)
	if code, _, _ := diffCmd("-f", filepath.Join(stackDir, "missing.yaml")); code != 2 {
		t.Errorf("missing file: %d", code)
	}
	if code, _, _ := diffCmd("extra"); code != 2 {
		t.Errorf("positional args: %d", code)
	}
	if code, _, errOut := diffCmd("-h"); code != 0 || !strings.Contains(errOut, "Exit status") {
		t.Errorf("-h: %d", code)
	}
}
