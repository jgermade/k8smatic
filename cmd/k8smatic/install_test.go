package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/chart/common"
	"helm.sh/helm/v4/pkg/cli"
	kubefake "helm.sh/helm/v4/pkg/kube/fake"
	release "helm.sh/helm/v4/pkg/release"
	"helm.sh/helm/v4/pkg/storage"
	"helm.sh/helm/v4/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	fakediscovery "k8s.io/client-go/discovery/fake"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/jgermade/k8smatic/internal/apply"
	"github.com/jgermade/k8smatic/internal/auth"
	"github.com/jgermade/k8smatic/internal/install"
)

// setupInstall fakes the cluster (client-go) and Helm (memory storage).
func setupInstall(t *testing.T) (*fake.Clientset, *driver.Memory) {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "local"), 0o700)
	os.WriteFile(filepath.Join(root, "local", "kubeconfig"), []byte("apiVersion: v1\nkind: Config\n"), 0o600)

	kube := fake.NewClientset(&corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: install.ReleaseName, Namespace: install.Namespace},
		Spec:       corev1.ServiceSpec{ClusterIP: "10.43.0.99"},
	})
	mem := driver.NewMemory()
	origKube, origHelm, origDir, origCache, origLookup, origAddrs := kubeFor, newHelm, configDir, cacheDir, lookupHost, localAddrs
	kubeFor = func(string) (kubernetes.Interface, error) { return kube, nil }
	newHelm = func(string, string) (apply.Helm, error) {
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
	configDir = func() (string, error) { return root, nil }
	cacheDir = func() (string, error) { return t.TempDir(), nil }
	lookupHost = func(context.Context, string) ([]string, error) { return []string{"203.0.113.7"}, nil }
	localAddrs = func() ([]net.Addr, error) { return nil, nil }
	t.Cleanup(func() {
		kubeFor, newHelm, configDir, cacheDir, lookupHost, localAddrs = origKube, origHelm, origDir, origCache, origLookup, origAddrs
	})
	return kube, mem
}

func cmdOut(args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestInstallWithoutDomain(t *testing.T) {
	kube, mem := setupInstall(t)
	ctx := context.Background()

	if code, _, errOut := cmdOut("install"); code != 2 || !strings.Contains(errOut, "--image") {
		t.Fatalf("dev build without --image: %d %s", code, errOut)
	}
	code, out, errOut := cmdOut("install", "--image", "ghcr.io/jgermade/k8smatic:test")
	if code != 0 {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "ssh -N -L 7988:10.43.0.99:80") {
		t.Errorf("no tunnel command:\n%s", out)
	}
	m := regexp.MustCompile(`http://localhost:7988/#setup=([A-Za-z0-9_-]+)`).FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("no setup link:\n%s", out)
	}
	hash, _, ok, err := auth.ReadSetupSecret(ctx, kube, install.Namespace, setupSecretName)
	if !ok || err != nil || len(hash) != 32 {
		t.Fatalf("setup secret: %v %v", ok, err)
	}
	rels, _ := mem.List(func(release.Releaser) bool { return true })
	if len(rels) != 1 {
		t.Errorf("releases = %d", len(rels))
	}
	if _, err := kube.RbacV1().ClusterRoleBindings().Get(ctx, "k8smatic:owners", metav1.GetOptions{}); err != nil {
		t.Errorf("bindings: %v", err)
	}
	if rec, ok, _ := install.LoadRecord(ctx, kube); !ok || rec.Image != "ghcr.io/jgermade/k8smatic:test" || rec.Domain != "" {
		t.Errorf("record = %+v", rec)
	}

	// Once there is an owner, no link is printed.
	st := auth.State{Version: 1, Users: []auth.User{{ID: "u", Email: "o@example.com", Role: auth.Owner}}}
	data, _ := json.Marshal(st)
	kube.CoreV1().Secrets(install.Namespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: authSecretName, Namespace: install.Namespace},
		Data:       map[string][]byte{auth.SecretKey: data},
	}, metav1.CreateOptions{})
	if code, out, _ := cmdOut("install", "--image", "ghcr.io/jgermade/k8smatic:test"); code != 0 || strings.Contains(out, "#setup=") {
		t.Errorf("with an owner: %d\n%s", code, out)
	}

	// Uninstall keeping the data, then for good.
	if code, out, errOut := cmdOut("uninstall", "--keep-data"); code != 0 || !strings.Contains(out, "Kept namespace") {
		t.Fatalf("keep data: %d\n%s\n%s", code, out, errOut)
	}
	if _, err := kube.CoreV1().Namespaces().Get(ctx, install.Namespace, metav1.GetOptions{}); err != nil {
		t.Errorf("namespace gone with --keep-data: %v", err)
	}
	if code, out, errOut := cmdOut("uninstall"); code != 0 || !strings.Contains(out, "delete namespace") {
		t.Fatalf("uninstall: %d\n%s\n%s", code, out, errOut)
	}
	if rels, _ := mem.List(func(release.Releaser) bool { return true }); len(rels) != 0 {
		t.Errorf("releases left: %d", len(rels))
	}
	if _, err := kube.RbacV1().ClusterRoleBindings().Get(ctx, "k8smatic:owners", metav1.GetOptions{}); err == nil {
		t.Error("bindings left")
	}
	if code, _, _ := cmdOut("uninstall", "--remove-k3s"); code != 2 {
		t.Error("--remove-k3s without --local accepted")
	}
}

func TestInstallReusesTheClusterIngress(t *testing.T) {
	kube, _ := setupInstall(t)
	kube.NetworkingV1().IngressClasses().Create(context.Background(),
		&networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik"}}, metav1.CreateOptions{})
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "cert-manager.io/v1", APIResources: []metav1.APIResource{{Kind: "ClusterIssuer"}}},
	}
	code, out, errOut := cmdOut("install", "--image", "img", "--domain", "K8s.Example.com.", "--acme-email", "me@example.com")
	if code != 0 {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
	for _, want := range []string{`ingress class "traefik"`, "cluster's cert-manager", "not to an address of this machine",
		"https://k8s.example.com/#setup="} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// A reinstall keeps the domain unless told otherwise.
	code, out, _ = cmdOut("install", "--image", "img")
	if code != 0 || !strings.Contains(out, "https://k8s.example.com/#setup=") {
		t.Errorf("reinstall: %d\n%s", code, out)
	}
	if code, _, errOut := cmdOut("install", "--image", "img", "--domain", "bad/domain"); code != 2 {
		t.Errorf("bad domain: %d %s", code, errOut)
	}
}

func TestUninstallLocalRestoresAnAdoptedK3s(t *testing.T) {
	h, _ := setupInit(t, readyHost, "")
	sep := "--k8smatic--\n"
	h.state = "abc\n" + sep + "# Managed by k8smatic\n# k8smatic: adopted from an existing k3s; the settings it had are kept.\n" +
		sep + sep + "# Managed by k8smatic.\n" + sep + "active\n" + sep + "enabled\n"
	setupInstall(t)
	code, out, errOut := cmdOut("uninstall", "--local", "--remove-k3s")
	if code != 0 || !strings.Contains(out, "restore the original k3s config") {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
	for _, c := range h.commands {
		if strings.Contains(c, "systemctl disable --now k3s") {
			t.Fatal("an adopted k3s must never be removed")
		}
	}
}
