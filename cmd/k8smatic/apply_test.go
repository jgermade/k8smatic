package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/cli"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"

	"github.com/jgermade/k8smatic/internal/apply"
)

func setupApply(t *testing.T) (stackDir, configRoot string, gotKubeconfig *string) {
	t.Helper()
	stackDir, configRoot = t.TempDir(), t.TempDir()
	chart := filepath.Join(stackDir, "charts", "web")
	os.MkdirAll(filepath.Join(chart, "templates"), 0o755)
	os.WriteFile(filepath.Join(chart, "Chart.yaml"), []byte("apiVersion: v2\nname: web\nversion: 0.1.0\n"), 0o644)
	os.WriteFile(filepath.Join(chart, "templates", "cm.yaml"), []byte("apiVersion: v1\nkind: ConfigMap\nmetadata: {name: web}\n"), 0o644)
	os.WriteFile(filepath.Join(stackDir, "stack.yaml"), []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\n"+
		"releases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: 0.1.0}\n"), 0o644)

	var got string
	mem := driver.NewMemory()
	origHelm, origDir, origCache, origObjects := newHelm, configDir, cacheDir, newObjects
	newObjects = func(string, string) (apply.Objects, error) { return fakeObjects(), nil }
	newHelm = func(kubeconfig, cache string) (apply.Helm, error) {
		got = kubeconfig
		return apply.Helm{
			Settings: cli.New(),
			Config: func(ns string) (*action.Configuration, error) {
				mem.SetNamespace(ns)
				cfg := action.NewConfiguration()
				cfg.Releases = storage.Init(mem)
				cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
				cfg.Capabilities = common.DefaultCapabilities
				return cfg, nil
			},
		}, nil
	}
	configDir = func() (string, error) { return configRoot, nil }
	cacheDir = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { newHelm, configDir, cacheDir, newObjects = origHelm, origDir, origCache, origObjects })
	return stackDir, configRoot, &got
}

// fakeObjects is an empty cluster: the objects Helm's fake client
// "created" are not there, which apply and diff see as drift.
func fakeObjects() apply.Objects {
	mapper := meta.NewDefaultRESTMapper(nil)
	mapper.Add(schema.GroupVersionKind{Version: "v1", Kind: "ConfigMap"}, meta.RESTScopeNamespace)
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		{Version: "v1", Resource: "configmaps"}: "ConfigMapList",
	})
	return apply.Objects{Dynamic: dyn, Mapper: mapper}
}

func applyCmd(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"apply"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestApplyCommand(t *testing.T) {
	stackDir, configRoot, got := setupApply(t)
	stackFile := filepath.Join(stackDir, "stack.yaml")

	// Without a kubeconfig for the cluster, it explains what to do.
	code, _, errOut := applyCmd("-f", stackFile)
	if code != 1 || !strings.Contains(errOut, "k8smatic init") {
		t.Fatalf("missing kubeconfig: %d %s", code, errOut)
	}

	kc := filepath.Join(configRoot, "home", "kubeconfig")
	os.MkdirAll(filepath.Dir(kc), 0o700)
	os.WriteFile(kc, []byte("apiVersion: v1\n"), 0o600)
	code, out, errOut := applyCmd("-f", stackFile)
	if code != 0 || !strings.Contains(out, "apps/web") || !strings.Contains(out, "installed") {
		t.Fatalf("apply: %d\n%s\n%s", code, out, errOut)
	}
	if *got != kc {
		t.Errorf("kubeconfig = %s, want the one saved by init (%s)", *got, kc)
	}

	code, out, errOut = applyCmd("-f", stackFile)
	// Same stack, but the ConfigMap is missing from the cluster: repaired.
	if code != 0 || !strings.Contains(out, "repaired") {
		t.Fatalf("re-apply: %d %s %s", code, out, errOut)
	}

	other := filepath.Join(t.TempDir(), "kc")
	os.WriteFile(other, []byte("apiVersion: v1\n"), 0o600)
	if code, _, _ := applyCmd("-f", stackFile, "--kubeconfig", other); code != 0 || *got != other {
		t.Errorf("--kubeconfig: code = %d, used %s", code, *got)
	}
}

func TestApplyCommandErrors(t *testing.T) {
	stackDir, _, _ := setupApply(t)
	bad := filepath.Join(stackDir, "bad.yaml")
	os.WriteFile(bad, []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\nreleases:\n  - {name: web, namespace: apps, chart: ./charts/web, version: ^0.1.0}\n"), 0o644)
	if code, _, errOut := applyCmd("-f", bad); code != 1 || !strings.Contains(errOut, "exact version") {
		t.Errorf("invalid stack: %d %s", code, errOut)
	}
	if code, _, _ := applyCmd("-f", filepath.Join(stackDir, "missing.yaml")); code != 1 {
		t.Errorf("missing file: %d", code)
	}
	if code, _, _ := applyCmd("extra"); code != 2 {
		t.Errorf("positional args: %d", code)
	}
	if code, _, errOut := applyCmd("-h"); code != 0 || !strings.Contains(errOut, "--prune") {
		t.Errorf("-h: %d", code)
	}
}
