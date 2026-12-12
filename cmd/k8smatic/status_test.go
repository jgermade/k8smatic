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
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/version"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/jgermade/k8smatic/internal/status"
)

func setupStatus(t *testing.T, ready bool) (configRoot string, gotKubeconfig *string) {
	t.Helper()
	configRoot = t.TempDir()
	cond := corev1.ConditionTrue
	if !ready {
		cond = corev1.ConditionFalse
	}
	var got string
	origClients, origDir, origCache := newStatusClients, configDir, cacheDir
	newStatusClients = func(kubeconfig, _ string) (status.Clients, error) {
		got = kubeconfig
		kube := fake.NewClientset(&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "vps"},
			Status:     corev1.NodeStatus{Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: cond}}},
		})
		kube.Discovery().(*fakediscovery.FakeDiscovery).FakedServerVersion = &version.Info{GitVersion: "v1.37.3+k3s1"}
		mem := driver.NewMemory()
		return status.Clients{
			Kube:    kube,
			Dynamic: dynamicfake.NewSimpleDynamicClient(runtime.NewScheme()),
			Mapper:  meta.NewDefaultRESTMapper(nil),
			Server:  "https://vps:6443",
			Helm: func(ns string) (*action.Configuration, error) {
				mem.SetNamespace(ns)
				cfg := action.NewConfiguration()
				cfg.Releases = storage.Init(mem)
				cfg.KubeClient = &kubefake.PrintingKubeClient{Out: io.Discard}
				return cfg, nil
			},
		}, nil
	}
	configDir = func() (string, error) { return configRoot, nil }
	cacheDir = func() (string, error) { return t.TempDir(), nil }
	t.Cleanup(func() { newStatusClients, configDir, cacheDir = origClients, origDir, origCache })
	return configRoot, &got
}

func statusCmd(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), append([]string{"status"}, args...), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func saveKubeconfig(t *testing.T, root, name string) string {
	t.Helper()
	path := filepath.Join(root, name, "kubeconfig")
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte("apiVersion: v1\n"), 0o600)
	return path
}

func TestStatusCommand(t *testing.T) {
	root, got := setupStatus(t, true)
	kc := saveKubeconfig(t, root, "home")

	code, out, errOut := statusCmd("--name", "home")
	if code != 0 || !strings.Contains(out, "Cluster home") || !strings.Contains(out, "All healthy.") || *got != kc {
		t.Fatalf("code = %d, kubeconfig = %s\n%s\n%s", code, *got, out, errOut)
	}

	stackFile := filepath.Join(t.TempDir(), "stack.yaml")
	os.WriteFile(stackFile, []byte("apiVersion: k8smatic/v1\nkind: Stack\nmetadata: {name: home}\n"+
		"releases:\n  - {name: web, namespace: apps, chart: ./web, version: 1.0.0}\n"), 0o600)
	code, out, _ = statusCmd("-f", stackFile)
	if code != 1 || !strings.Contains(out, "apps/web: declared in the stack but not installed") {
		t.Fatalf("with stack: code = %d\n%s", code, out)
	}

	code, out, _ = statusCmd("--name", "home", "--json")
	if code != 0 || !strings.Contains(out, `"ok": true`) {
		t.Fatalf("json: code = %d\n%s", code, out)
	}
}

func TestStatusCommandUnhealthy(t *testing.T) {
	root, _ := setupStatus(t, false)
	saveKubeconfig(t, root, "home")
	code, out, _ := statusCmd("--name", "home")
	if code != 1 || !strings.Contains(out, "NotReady") {
		t.Fatalf("code = %d\n%s", code, out)
	}
}

func TestStatusCommandErrors(t *testing.T) {
	setupStatus(t, true)
	dir := t.TempDir()
	wd, _ := os.Getwd()
	os.Chdir(dir) // no stack.yaml here
	defer os.Chdir(wd)
	if code, _, errOut := statusCmd(); code != 2 || !strings.Contains(errOut, "--name") {
		t.Errorf("no target: %d %s", code, errOut)
	}
	if code, _, errOut := statusCmd("--name", "nope"); code != 1 || !strings.Contains(errOut, "k8smatic init") {
		t.Errorf("missing kubeconfig: %d %s", code, errOut)
	}
	if code, _, _ := statusCmd("x"); code != 2 {
		t.Errorf("positional: %d", code)
	}
}
