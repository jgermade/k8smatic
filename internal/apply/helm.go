package apply

import (
	"fmt"
	"path/filepath"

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
