package apply

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	rcommon "helm.sh/helm/v4/pkg/release/common"
	release "helm.sh/helm/v4/pkg/release/v1"
)

func TestRollback(t *testing.T) {
	dir := t.TempDir()
	writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate)
	h := newFakeHelm(t)
	doc := header + "releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0, values: {greeting: hi}}\n"
	s1 := parse(t, dir, doc)
	s2 := parse(t, dir, strings.Replace(doc, "greeting: hi", "greeting: hola", 1))
	ctx := context.Background()

	if _, err := Rollback(ctx, h.Helm, s1, "apps/web", RollbackOptions{}); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Errorf("not installed: %v", err)
	}
	if _, err := Rollback(ctx, h.Helm, s1, "apps/other", RollbackOptions{}); err == nil || !strings.Contains(err.Error(), "not in stack") {
		t.Errorf("unknown release: %v", err)
	}
	if _, err := Apply(ctx, h.Helm, s1, Options{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(ctx, h.Helm, s1, "apps/web", RollbackOptions{}); err == nil || !strings.Contains(err.Error(), "no earlier good revision") {
		t.Errorf("single revision: %v", err)
	}
	if _, err := Apply(ctx, h.Helm, s2, Options{}); err != nil {
		t.Fatal(err)
	}
	for _, to := range []int{2, 7} {
		if _, err := Rollback(ctx, h.Helm, s2, "apps/web", RollbackOptions{To: to}); err == nil {
			t.Errorf("--to %d accepted", to)
		}
	}

	res, err := Rollback(ctx, h.Helm, s2, "apps/web", RollbackOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.From != 2 || res.To != 1 || res.Revision != 3 {
		t.Errorf("result = %+v", res)
	}
	rel := h.latest(t, "apps", "web")
	if !strings.Contains(rel.Manifest, `greeting: "hi"`) || rel.Info.Status != rcommon.StatusDeployed {
		t.Errorf("revision 3: %s %s", rel.Info.Status, rel.Manifest)
	}

	// Temporary: the next apply returns the release to the stack file.
	out, err := Apply(ctx, h.Helm, s2, Options{})
	if err != nil || actions(out) != "apps/web=upgraded" || !strings.Contains(h.latest(t, "apps", "web").Manifest, `greeting: "hola"`) {
		t.Fatalf("apply after rollback: %s %v", actions(out), err)
	}

	revs, err := History(h.Helm, s2, "apps/web")
	if err != nil || len(revs) != 4 || revs[2].Description != "Rollback to 1" || !revs[0].Stack || revs[0].Chart != "web-0.1.0" {
		t.Fatalf("history: %+v %v", revs, err)
	}
	var buf bytes.Buffer
	WriteHistory(&buf, revs)
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 5 || !strings.HasPrefix(lines[1], "4 ") || !strings.Contains(buf.String(), "Rollback to 1") {
		t.Errorf("table:\n%s", buf.String())
	}
}

func TestRollbackRefusesForeignRevisions(t *testing.T) {
	dir := t.TempDir()
	writeChart(t, filepath.Join(dir, "charts"), "web", "0.1.0", cmTemplate)
	h := newFakeHelm(t)
	doc := header + "releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0, adopt: true}\n"
	s := parse(t, dir, doc)
	ctx := context.Background()
	if _, err := Apply(ctx, h.Helm, s, Options{}); err != nil {
		t.Fatal(err)
	}
	// Revision 1 now looks like it was made by another tool before adoption,
	// and a failed revision 2 sits on top of it.
	cfg, _ := h.Config("apps")
	first := h.latest(t, "apps", "web")
	first.Labels = nil
	first.Info.Status = rcommon.StatusSuperseded
	cfg.Releases.Update(first)
	failed := &release.Release{Name: "web", Namespace: "apps", Version: 2, Chart: first.Chart,
		Info: &release.Info{Status: rcommon.StatusFailed}, Labels: map[string]string{StackLabel: "home"}}
	cfg.Releases.Create(failed)

	if _, err := Rollback(ctx, h.Helm, s, "apps/web", RollbackOptions{To: 1}); err == nil || !strings.Contains(err.Error(), "not made by stack") {
		t.Errorf("foreign revision: %v", err)
	}
	revs, _ := History(h.Helm, s, "apps/web")
	if revs[0].Stack || !revs[1].Stack {
		t.Errorf("history stack flags: %+v", revs)
	}
	var buf bytes.Buffer
	WriteHistory(&buf, revs)
	if !strings.Contains(buf.String(), "(not from this stack)") {
		t.Errorf("table:\n%s", buf.String())
	}
}
