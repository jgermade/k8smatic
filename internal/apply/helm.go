package apply

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"helm.sh/helm/v4/pkg/action"
	"helm.sh/helm/v4/pkg/cli"
	"helm.sh/helm/v4/pkg/registry"
	"k8s.io/client-go/rest"
)

// NewHelm returns a Helm that talks to the cluster in kubeconfig and keeps
// downloaded charts under cacheDir. Classic repositories are reached by URL
// from the stack file, so no `helm repo add` is needed; OCI registries use the
// credentials of `helm registry login`.
func NewHelm(kubeconfig, cacheDir string) (Helm, error) {
	return NewHelmAs(kubeconfig, cacheDir, rest.ImpersonationConfig{})
}

// NewHelmAs is NewHelm acting as another identity through Kubernetes
// impersonation; the web UI uses it so that the cluster sees who asked.
func NewHelmAs(kubeconfig, cacheDir string, as rest.ImpersonationConfig) (Helm, error) {
	settings := cli.New()
	settings.KubeConfig = kubeconfig
	settings.RepositoryCache = filepath.Join(cacheDir, "repository")
	settings.RepositoryConfig = filepath.Join(cacheDir, "repositories.yaml")
	settings.ContentCache = filepath.Join(cacheDir, "content")

	rc, err := registry.NewClient(
		registry.ClientOptCredentialsFile(settings.RegistryConfig),
		registry.ClientOptEnableCache(true),
	)
	if err != nil {
		return Helm{}, fmt.Errorf("creating registry client: %w", err)
	}
	return Helm{
		Settings:       settings,
		RegistryClient: rc,
		Config: func(namespace string) (*action.Configuration, error) {
			s := cli.New()
			s.KubeConfig = kubeconfig
			if kubeconfig == "" {
				inCluster(s)
			}
			s.KubeAsUser, s.KubeAsGroups = as.UserName, as.Groups
			s.SetNamespace(namespace)
			cfg := action.NewConfiguration()
			if err := cfg.Init(s.RESTClientGetter(), namespace, "secret"); err != nil {
				return nil, err
			}
			cfg.RegistryClient = rc
			return cfg, nil
		},
	}, nil
}

// Where a pod finds its service account.
var serviceAccountDir = "/var/run/secrets/kubernetes.io/serviceaccount"

// inCluster points Helm at the API server with the pod's service account.
// client-go only falls back to the in-cluster config when nothing is
// overridden, and impersonation is an override, so it is set explicitly. The
// token is read on every call: the kubelet rotates it.
func inCluster(s *cli.EnvSettings) {
	host, port := os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT")
	if host == "" || port == "" {
		return
	}
	token, err := os.ReadFile(filepath.Join(serviceAccountDir, "token"))
	if err != nil {
		return
	}
	s.KubeAPIServer = "https://" + net.JoinHostPort(host, port)
	s.KubeCaFile = filepath.Join(serviceAccountDir, "ca.crt")
	s.KubeToken = strings.TrimSpace(string(token))
}
