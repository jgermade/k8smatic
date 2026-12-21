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
	"slices"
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

func TestInstallTLSSources(t *testing.T) {
	kube, mem := setupInstall(t)
	ctx := context.Background()
	kube.NetworkingV1().IngressClasses().Create(ctx,
		&networkingv1.IngressClass{ObjectMeta: metav1.ObjectMeta{Name: "traefik"}}, metav1.CreateOptions{})
	releases := func() []string {
		mem.SetNamespace("") // all namespaces
		rels, _ := mem.List(func(release.Releaser) bool { return true })
		var ids []string
		for _, r := range rels {
			if acc, err := release.NewAccessor(r); err == nil {
				ids = append(ids, acc.Namespace()+"/"+acc.Name())
			}
		}
		return ids
	}

	// Traefik's resolver: no email asked, no cert-manager installed.
	code, out, errOut := cmdOut("install", "--image", "img", "--domain", "k8s.example.com", "--tls-certresolver", "letsencrypt")
	if code != 0 {
		t.Fatalf("code %d\n%s\n%s", code, out, errOut)
	}
	if !strings.Contains(out, "Certificate: the Traefik certificate resolver letsencrypt.") {
		t.Errorf("output:\n%s", out)
	}
	if got := releases(); len(got) != 1 || got[0] != "k8smatic/k8smatic" {
		t.Errorf("releases = %v", got)
	}
	if rec, _, _ := install.LoadRecord(ctx, kube); rec.TLS.CertResolver != "letsencrypt" {
		t.Errorf("record = %+v", rec)
	}

	// A reinstall keeps the source.
	if code, out, _ := cmdOut("install", "--image", "img"); code != 0 || !strings.Contains(out, "certificate resolver letsencrypt") {
		t.Errorf("reinstall: %d\n%s", code, out)
	}

	// Another domain does not inherit it: the default issuer needs an email.
	if code, _, errOut := cmdOut("install", "--image", "img", "--domain", "other.example.com"); code != 1 || !strings.Contains(errOut, "email") {
		t.Errorf("new domain: %d %s", code, errOut)
	}

	// A Secret must exist in the namespace and hold a certificate.
	code, _, errOut = cmdOut("install", "--image", "img", "--tls-secret", "wild")
	if code != 1 || !strings.Contains(errOut, "kubectl -n k8smatic create secret tls wild") {
		t.Errorf("missing secret: %d %s", code, errOut)
	}
	kube.CoreV1().Secrets(install.Namespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "opaque", Namespace: install.Namespace},
		Data:       map[string][]byte{"x": []byte("y")},
	}, metav1.CreateOptions{})
	if code, _, errOut := cmdOut("install", "--image", "img", "--tls-secret", "opaque"); code != 1 || !strings.Contains(errOut, "not a kubernetes.io/tls") {
		t.Errorf("opaque secret: %d %s", code, errOut)
	}
	kube.CoreV1().Secrets(install.Namespace).Create(ctx, &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "wild", Namespace: install.Namespace},
		Type:       corev1.SecretTypeTLS,
		Data:       map[string][]byte{corev1.TLSCertKey: []byte("c"), corev1.TLSPrivateKeyKey: []byte("k")},
	}, metav1.CreateOptions{})
	if code, out, errOut := cmdOut("install", "--image", "img", "--tls-secret", "wild"); code != 0 || !strings.Contains(out, "TLS Secret k8smatic/wild") {
		t.Errorf("secret: %d\n%s\n%s", code, out, errOut)
	}
	if rec, _, _ := install.LoadRecord(ctx, kube); rec.TLS != (install.TLS{Secret: "wild"}) {
		t.Errorf("record after switching = %+v", rec)
	}

	// An existing ClusterIssuer needs cert-manager in the cluster.
	if code, _, errOut := cmdOut("install", "--image", "img", "--tls-issuer", "prod"); code != 1 || !strings.Contains(errOut, "needs cert-manager") {
		t.Errorf("issuer without cert-manager: %d %s", code, errOut)
	}

	// Once the cluster has cert-manager, the issuer is accepted and cert-manager
	// is not installed. (Plan's tests cover installing it when missing.)
	kube.Discovery().(*fakediscovery.FakeDiscovery).Resources = []*metav1.APIResourceList{
		{GroupVersion: "cert-manager.io/v1", APIResources: []metav1.APIResource{{Kind: "ClusterIssuer"}}},
	}
	code, out, errOut = cmdOut("install", "--image", "img", "--tls-issuer", "prod")
	if code != 0 || !strings.Contains(out, "ClusterIssuer prod") || !strings.Contains(out, "cluster's cert-manager") {
		t.Errorf("issuer: %d\n%s\n%s", code, out, errOut)
	}

	// Back to k8smatic's own issuer: it needs the email.
	if code, _, errOut := cmdOut("install", "--image", "img", "--tls-letsencrypt"); code != 1 || !strings.Contains(errOut, "email") {
		t.Errorf("letsencrypt without an email: %d %s", code, errOut)
	}
	code, out, errOut = cmdOut("install", "--image", "img", "--tls-letsencrypt", "--acme-email", "me@example.com")
	if code != 0 || !strings.Contains(out, "Certificate: Let's Encrypt") || slices.Contains(releases(), install.CertManager) {
		t.Errorf("letsencrypt: %d %v\n%s\n%s", code, releases(), out, errOut)
	}
	if rec, _, _ := install.LoadRecord(ctx, kube); !rec.TLS.IsZero() || rec.ACMEEmail != "me@example.com" {
		t.Errorf("record after letsencrypt = %+v", rec)
	}
	if code, _, _ := cmdOut("install", "--image", "img", "--tls-letsencrypt", "--tls-secret", "wild"); code != 2 {
		t.Error("--tls-letsencrypt with another source accepted")
	}

	// Without a domain there is no certificate source.
	if code, _, _ := cmdOut("install", "--image", "img", "--no-domain"); code != 0 {
		t.Fatal("no domain")
	}
	if rec, _, _ := install.LoadRecord(ctx, kube); rec.Domain != "" || !rec.TLS.IsZero() {
		t.Errorf("record without a domain = %+v", rec)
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
