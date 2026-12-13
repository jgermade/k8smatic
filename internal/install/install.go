// Package install deploys k8smatic into its own cluster (in-cluster mode):
// the web UI behind an ingress with a Let's Encrypt certificate, or reached
// through an SSH tunnel when there is no domain. It reuses what the cluster
// already has (an ingress controller such as the bundled Traefik, an
// existing cert-manager) and installs only what is missing.
package install

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/jgermade/k8smatic/internal/stack"
)

// Names in the cluster.
const (
	Namespace   = "k8smatic"
	ReleaseName = "k8smatic"
	RecordName  = "k8smatic-install" // ConfigMap with the install settings
	Image       = "ghcr.io/jgermade/k8smatic"
	StackName   = "k8smatic"
)

// Pinned versions of what install adds when the cluster lacks it.
const (
	CertManagerVersion = "v1.21.3"
	TraefikVersion     = "43.2.0"
)

// Optional releases install manages only when it installed them.
const (
	Traefik     = "traefik/traefik"
	CertManager = "cert-manager/cert-manager"
)

//go:embed all:chart
var chartFS embed.FS

// Options are the installer's choices.
type Options struct {
	// Domain is where the UI is served with HTTPS; empty means SSH tunnel.
	Domain string
	// ACMEEmail is the Let's Encrypt account email; required with Domain.
	ACMEEmail string
	// Image is the full image reference of k8smatic.
	Image string
	// TunnelPort is the local port of the SSH tunnel without a domain.
	TunnelPort string
}

// Record is what an install left, kept in a ConfigMap so reinstall, update
// and uninstall know it.
type Record struct {
	Domain    string
	ACMEEmail string
	Image     string
	// Managed are the optional releases install added (Traefik,
	// CertManager), as opposed to ones the cluster already had.
	Managed []string
}

// Found is what the cluster already has.
type Found struct {
	IngressClass string // "" when there is none
	CertManager  bool
}

// Detect looks for an ingress class (preferring traefik and the default
// class) and for cert-manager.
func Detect(ctx context.Context, kube kubernetes.Interface) (Found, error) {
	var f Found
	classes, err := kube.NetworkingV1().IngressClasses().List(ctx, metav1.ListOptions{})
	if err != nil {
		return f, fmt.Errorf("listing ingress classes: %w", err)
	}
	for _, c := range classes.Items {
		switch {
		case c.Name == "traefik":
			f.IngressClass = c.Name
		case c.Annotations["ingressclass.kubernetes.io/is-default-class"] == "true" && f.IngressClass != "traefik":
			f.IngressClass = c.Name
		case f.IngressClass == "":
			f.IngressClass = c.Name
		}
	}
	// cert-manager is present when its API is served.
	res, err := kube.Discovery().ServerResourcesForGroupVersion("cert-manager.io/v1")
	switch {
	case err == nil:
		f.CertManager = slices.ContainsFunc(res.APIResources, func(r metav1.APIResource) bool { return r.Kind == "ClusterIssuer" })
	case apierrors.IsNotFound(err):
	default:
		return f, fmt.Errorf("looking for cert-manager: %w", err)
	}
	return f, nil
}

// LoadRecord reads the install record; ok is false when k8smatic is not
// installed in the cluster.
func LoadRecord(ctx context.Context, kube kubernetes.Interface) (Record, bool, error) {
	cm, err := kube.CoreV1().ConfigMaps(Namespace).Get(ctx, RecordName, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, err
	}
	r := Record{Domain: cm.Data["domain"], ACMEEmail: cm.Data["acmeEmail"], Image: cm.Data["image"]}
	if m := cm.Data["managed"]; m != "" {
		r.Managed = strings.Split(m, ",")
	}
	return r, true, nil
}

// SaveRecord writes the install record.
func SaveRecord(ctx context.Context, kube kubernetes.Interface, r Record) error {
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name: RecordName, Namespace: Namespace,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "k8smatic"},
		},
		Data: map[string]string{
			"domain": r.Domain, "acmeEmail": r.ACMEEmail, "image": r.Image,
			"managed": strings.Join(r.Managed, ","),
		},
	}
	_, err := kube.CoreV1().ConfigMaps(Namespace).Update(ctx, cm, metav1.UpdateOptions{})
	if apierrors.IsNotFound(err) {
		_, err = kube.CoreV1().ConfigMaps(Namespace).Create(ctx, cm, metav1.CreateOptions{})
	}
	return err
}

// BaseURL is where users reach the UI.
func (o Options) BaseURL() string {
	if o.Domain != "" {
		return "https://" + o.Domain
	}
	return "http://localhost:" + o.TunnelPort
}

// Plan builds the stack install applies: Traefik when there is no ingress
// class, cert-manager when it is missing (both only with a domain), and the
// k8smatic chart. Releases a previous install added stay in the stack so
// they keep being managed. dir is where the embedded chart is written.
func Plan(o Options, found Found, prev Record, dir string) (*stack.Stack, Record, error) {
	if o.Image == "" {
		return nil, Record{}, fmt.Errorf("no image to deploy")
	}
	if o.Domain != "" && o.ACMEEmail == "" {
		return nil, Record{}, fmt.Errorf("a domain needs an email for Let's Encrypt")
	}
	rec := Record{Domain: o.Domain, ACMEEmail: o.ACMEEmail, Image: o.Image}
	s := &stack.Stack{APIVersion: "k8smatic/v1", Kind: "Stack", Metadata: stack.Metadata{Name: StackName}, Dir: dir}
	wait := true
	values := map[string]any{"image": o.Image, "baseURL": o.BaseURL()}
	var needs []string

	if o.Domain != "" || slices.Contains(prev.Managed, Traefik) {
		ingressClass := found.IngressClass
		if ingressClass == "" || slices.Contains(prev.Managed, Traefik) {
			s.Repositories = append(s.Repositories, stack.Repository{Name: "traefik", URL: "https://traefik.github.io/charts"})
			s.Releases = append(s.Releases, stack.Release{
				Name: "traefik", Namespace: "traefik", Chart: "traefik/traefik", Version: TraefikVersion,
				Values: map[string]any{"ingressClass": map[string]any{"name": "traefik"}},
				Wait:   &wait,
			})
			rec.Managed = append(rec.Managed, Traefik)
			needs = append(needs, Traefik)
			if ingressClass == "" {
				ingressClass = "traefik"
			}
		}
		values["ingressClass"] = ingressClass
	}
	if o.Domain != "" || slices.Contains(prev.Managed, CertManager) {
		if !found.CertManager || slices.Contains(prev.Managed, CertManager) {
			s.Repositories = append(s.Repositories, stack.Repository{Name: "jetstack", URL: "https://charts.jetstack.io"})
			s.Releases = append(s.Releases, stack.Release{
				Name: "cert-manager", Namespace: "cert-manager", Chart: "jetstack/cert-manager", Version: CertManagerVersion,
				Values: map[string]any{"crds": map[string]any{"enabled": true, "keep": true}},
				Wait:   &wait,
			})
			rec.Managed = append(rec.Managed, CertManager)
			needs = append(needs, CertManager)
		}
	}
	if o.Domain != "" {
		values["domain"], values["acmeEmail"] = o.Domain, o.ACMEEmail
	}
	s.Releases = append(s.Releases, stack.Release{
		Name: ReleaseName, Namespace: Namespace, Chart: "./chart/k8smatic", Version: chartVersion(),
		Values: values, Needs: needs,
	})
	if err := writeChart(dir); err != nil {
		return nil, Record{}, err
	}
	if err := s.Validate(); err != nil {
		return nil, Record{}, err
	}
	return s, rec, nil
}

// chartVersion reads the embedded Chart.yaml version.
func chartVersion() string {
	data, _ := chartFS.ReadFile("chart/k8smatic/Chart.yaml")
	for _, line := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(line, "version: "); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// writeChart copies the embedded chart under dir/chart.
func writeChart(dir string) error {
	return fs.WalkDir(chartFS, "chart", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dir, filepath.FromSlash(path))
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := chartFS.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}
